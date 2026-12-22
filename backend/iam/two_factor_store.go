package iam

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"strings"
	"time"
)

// Two-factor sign-in with TOTP (#33). The tables carry no tenant_id: every
// row hangs off a user (or an SSO session) by a foreign key with ON DELETE
// CASCADE, so deleting the user or the tenant removes it, like
// campaign_recipients. Every query reaches the tenant through users.tenant_id
// (sessions.tenant_id for session_amr). A migration that rebuilds users or
// sessions must turn foreign keys off, or DROP TABLE cascades into these rows.
// Times are Unix seconds.
const twoFactorSchema = `
CREATE TABLE IF NOT EXISTS two_factor (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	secret TEXT NOT NULL, -- sealed with KEY_ENCRYPTION_KEY, never plaintext
	active INTEGER NOT NULL DEFAULT 0, -- 1 after the first confirming code
	last_step INTEGER NOT NULL DEFAULT 0, -- newest accepted TOTP step (replay guard)
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS two_factor_recovery (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	code_hash TEXT NOT NULL,
	PRIMARY KEY (user_id, code_hash)
);
CREATE TABLE IF NOT EXISTS two_factor_failures (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	failed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_two_factor_failures ON two_factor_failures(user_id, failed_at);
CREATE TABLE IF NOT EXISTS two_factor_pending (
	id_hash TEXT PRIMARY KEY, -- SHA-256 of the lk_2fa cookie
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	failures INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS session_amr (
	session_id TEXT PRIMARY KEY REFERENCES sessions(id_hash) ON DELETE CASCADE,
	amr TEXT NOT NULL -- space-separated; no row = "pwd"
);
`

// EnsureTwoFactorSchema creates the two-factor tables. migrate runs it;
// NewStore runs it too, so every store finds its tables.
func EnsureTwoFactorSchema(db *sql.DB) error {
	_, err := db.Exec(twoFactorSchema)
	return err
}

const (
	pendingSignInTTL     = 5 * time.Minute
	maxPendingFailures   = 5  // wrong codes before a pending sign-in is discarded
	accountFailureLimit  = 10 // more wrong codes than this per window block the account
	accountFailureWindow = time.Hour
	accountBlock         = 15 * time.Minute
	recoveryCodeCount    = 10
)

var (
	// ErrTwoFactorCode is a wrong, used or replayed code.
	ErrTwoFactorCode   = errors.New("wrong two-factor code")
	ErrTwoFactorActive = errors.New("two-factor already active")
	ErrNoPendingSignIn = errors.New("no pending sign-in")
)

// inTenant limits a user_id column to the store's tenant.
const inTenant = "user_id IN (SELECT id FROM users WHERE tenant_id = ?)"

// --- enrollment ---

// StartTwoFactorEnrollment returns the base32 secret of the user's pending
// enrollment, creating one when none exists. The secret takes effect only
// after ConfirmTwoFactor. A reload keeps the secret, so a scanned QR code
// stays valid.
func (s *Store) StartTwoFactorEnrollment(userID string) (string, error) {
	if s.encryptionKey == "" {
		return "", ErrNoEncryptionKey
	}
	sealed, err := s.sealTOTPSecret(userID, newTOTPSecret())
	if err != nil {
		return "", err
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO two_factor (user_id, secret, active, last_step, created_at)
		SELECT id, ?, 0, 0, ? FROM users WHERE id = ? AND tenant_id = ?`,
		sealed, timeNow().Unix(), userID, s.tenantID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// A pending or active row exists, or the user is not in this tenant.
		rec, err := s.twoFactorRow(userID)
		if err != nil {
			return "", err
		}
		if rec.active {
			return "", ErrTwoFactorActive
		}
		return encodeBase32Secret(rec.secret), nil
	}
	secret, err := s.openTOTPSecret(userID, sealed)
	if err != nil {
		return "", err
	}
	return encodeBase32Secret(secret), nil
}

type twoFactorRecord struct {
	secret   []byte
	active   bool
	lastStep int64
}

// twoFactorRow reads and opens the user's row; errUserNotFound when the user
// has none in this tenant.
func (s *Store) twoFactorRow(userID string) (*twoFactorRecord, error) {
	var sealed string
	rec := &twoFactorRecord{}
	err := s.db.QueryRow("SELECT secret, active, last_step FROM two_factor WHERE user_id = ? AND "+inTenant,
		userID, s.tenantID).Scan(&sealed, &rec.active, &rec.lastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if rec.secret, err = s.openTOTPSecret(userID, sealed); err != nil {
		return nil, err
	}
	return rec, nil
}

// ConfirmTwoFactor turns the pending enrollment on when code is valid for
// its secret, and returns the recovery codes, shown once.
func (s *Store) ConfirmTwoFactor(userID, code string) ([]string, error) {
	rec, err := s.twoFactorRow(userID)
	if err != nil {
		return nil, err
	}
	if rec.active {
		return nil, ErrTwoFactorActive
	}
	step, ok := matchTOTP(rec.secret, strings.TrimSpace(code), timeNow())
	if !ok {
		return nil, ErrTwoFactorCode
	}
	codes := newRecoveryCodes()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE two_factor SET active = 1, last_step = ? WHERE user_id = ? AND active = 0 AND "+inTenant,
		step, userID, s.tenantID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrTwoFactorActive
	}
	if err := s.replaceRecoveryCodes(tx, userID, hashRecoveryCodes(codes)); err != nil {
		return nil, err
	}
	return codes, tx.Commit()
}

func (s *Store) replaceRecoveryCodes(tx *sql.Tx, userID string, hashes []string) error {
	if _, err := tx.Exec("DELETE FROM two_factor_recovery WHERE user_id = ? AND "+inTenant, userID, s.tenantID); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := tx.Exec(`INSERT INTO two_factor_recovery (user_id, code_hash)
			SELECT id, ? FROM users WHERE id = ? AND tenant_id = ?`, h, userID, s.tenantID); err != nil {
			return err
		}
	}
	return nil
}

// TwoFactorActive reports whether the user signs in with a second factor.
func (s *Store) TwoFactorActive(userID string) (bool, error) {
	var active bool
	err := s.db.QueryRow("SELECT active FROM two_factor WHERE user_id = ? AND "+inTenant, userID, s.tenantID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return active && err == nil, err
}

// VerifySecondFactor checks a TOTP code or a recovery code of a user with
// TOTP on. It returns "totp" or "recovery". A TOTP step is accepted once: a
// code already used, or one older than the last used, fails. A recovery code
// is deleted when used. Wrong codes give ErrTwoFactorCode; other errors are
// store or key failures.
func (s *Store) VerifySecondFactor(userID, code string) (string, error) {
	code = strings.TrimSpace(code)
	if isTOTPCode(code) {
		rec, err := s.twoFactorRow(userID)
		if errors.Is(err, errUserNotFound) {
			return "", ErrTwoFactorCode
		}
		if err != nil {
			return "", err
		}
		step, ok := matchTOTP(rec.secret, code, timeNow())
		if !rec.active || !ok || step <= rec.lastStep {
			return "", ErrTwoFactorCode
		}
		// The conditional write is the single-use claim: of two concurrent
		// uses of one code, only one moves last_step.
		res, err := s.db.Exec("UPDATE two_factor SET last_step = ? WHERE user_id = ? AND active = 1 AND last_step < ? AND "+inTenant,
			step, userID, step, s.tenantID)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return "", ErrTwoFactorCode
		}
		return "totp", nil
	}
	norm := normalizeRecoveryCode(code)
	if len(norm) != recoveryCodeLen {
		return "", ErrTwoFactorCode
	}
	res, err := s.db.Exec(`DELETE FROM two_factor_recovery WHERE user_id = ? AND code_hash = ? AND `+inTenant+`
		AND user_id IN (SELECT user_id FROM two_factor WHERE active = 1)`,
		userID, hashRecoveryCode(norm), s.tenantID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrTwoFactorCode
	}
	return "recovery", nil
}

func isTOTPCode(c string) bool {
	if len(c) != totpDigits {
		return false
	}
	for _, r := range c {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// RemoveTwoFactor deletes the user's secret, recovery codes, failure count
// and pending sign-ins. It reports whether a secret existed.
func (s *Store) RemoveTwoFactor(userID string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var removed int64
	for _, table := range []string{"two_factor", "two_factor_recovery", "two_factor_failures", "two_factor_pending"} {
		res, err := tx.Exec("DELETE FROM "+table+" WHERE user_id = ? AND "+inTenant, userID, s.tenantID)
		if err != nil {
			return false, err
		}
		if table == "two_factor" {
			removed, _ = res.RowsAffected()
		}
	}
	return removed > 0, tx.Commit()
}

// --- recovery codes ---

// A recovery code is 16 base32 characters (80 bits), shown as xxxx-xxxx-
// xxxx-xxxx. 80 bits keep a stolen hash out of brute-force reach, so a fast
// unsalted hash suffices; no salt also lets a migration move the hashes to the
// user's new id.
const recoveryCodeLen = 16

func newRecoveryCodes() []string {
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			panic("iam: crypto/rand failure: " + err.Error())
		}
		c := strings.ToLower(totpBase32.EncodeToString(b))
		codes[i] = c[0:4] + "-" + c[4:8] + "-" + c[8:12] + "-" + c[12:16]
	}
	return codes
}

// normalizeRecoveryCode accepts any case, dashes and spaces.
func normalizeRecoveryCode(c string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(c))
}

func hashRecoveryCode(normalized string) string {
	sum := sha256.Sum256([]byte("launch-kit/recovery-code/v1:" + normalized))
	return hex.EncodeToString(sum[:])
}

func hashRecoveryCodes(codes []string) []string {
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = hashRecoveryCode(normalizeRecoveryCode(c))
	}
	return hashes
}

// --- brute-force guard ---

// ReserveTwoFactorAttempt counts an attempt against the account before its code
// is checked, and reports false when code entry is blocked. Check and count are
// one statement, so parallel requests cannot pass the limit together. A valid
// code clears the count (ClearTwoFactorFailures). Rows older than the window of
// any account are purged on the way.
func (s *Store) ReserveTwoFactorAttempt(userID string) (bool, error) {
	now := timeNow().Unix()
	windowStart := now - int64(accountFailureWindow.Seconds())
	if _, err := s.db.Exec("DELETE FROM two_factor_failures WHERE failed_at <= ?", windowStart); err != nil {
		log.Printf("[iam.two_factor] purge failures tenant=%q: %v", s.tenantID, err)
	}
	res, err := s.db.Exec(`INSERT INTO two_factor_failures (user_id, failed_at)
		SELECT id, ? FROM users WHERE id = ? AND tenant_id = ? AND NOT (
			(SELECT COUNT(*) FROM two_factor_failures WHERE user_id = users.id AND failed_at > ?) > ?
			AND EXISTS (SELECT 1 FROM two_factor_failures WHERE user_id = users.id AND failed_at > ?))`,
		now, userID, s.tenantID, windowStart, accountFailureLimit, now-int64(accountBlock.Seconds()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// TwoFactorBlocked reports whether code entry is blocked for the account:
// more than accountFailureLimit wrong codes within accountFailureWindow, the
// last one less than accountBlock ago.
func (s *Store) TwoFactorBlocked(userID string) (bool, error) {
	now := timeNow().Unix()
	var inWindow, recent int
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(failed_at > ?), 0) FROM two_factor_failures
		WHERE user_id = ? AND failed_at > ? AND `+inTenant,
		now-int64(accountBlock.Seconds()), userID, now-int64(accountFailureWindow.Seconds()), s.tenantID).Scan(&inWindow, &recent)
	return inWindow > accountFailureLimit && recent > 0, err
}

// ClearTwoFactorFailures resets the account's count after a valid code.
func (s *Store) ClearTwoFactorFailures(userID string) error {
	_, err := s.db.Exec("DELETE FROM two_factor_failures WHERE user_id = ? AND "+inTenant, userID, s.tenantID)
	return err
}

// --- pending sign-ins ---

// CreatePendingSignIn records a correct password awaiting its second factor
// and returns the raw id for the lk_2fa cookie; the table keeps its SHA-256.
func (s *Store) CreatePendingSignIn(userID string) (string, error) {
	now := timeNow().Unix()
	if _, err := s.db.Exec("DELETE FROM two_factor_pending WHERE expires_at <= ?", now); err != nil {
		log.Printf("[iam.two_factor] purge pending tenant=%q: %v", s.tenantID, err)
	}
	id := randomToken()
	res, err := s.db.Exec(`INSERT INTO two_factor_pending (id_hash, user_id, failures, expires_at)
		SELECT ?, id, 0, ? FROM users WHERE id = ? AND tenant_id = ?`,
		hashSessionID(id), now+int64(pendingSignInTTL.Seconds()), userID, s.tenantID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", errUserNotFound
	}
	return id, nil
}

// PendingSignIn returns the user of a live pending sign-in of this tenant.
func (s *Store) PendingSignIn(id string) (string, error) {
	var userID string
	err := s.db.QueryRow("SELECT user_id FROM two_factor_pending WHERE id_hash = ? AND expires_at > ? AND "+inTenant,
		hashSessionID(id), timeNow().Unix(), s.tenantID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoPendingSignIn
	}
	return userID, err
}

// ReservePendingAttempt counts an attempt against the pending sign-in before its
// code is checked and returns the attempts so far. After maxPendingFailures, or
// once expired, it gives ErrNoPendingSignIn; the conditional write holds that
// limit for parallel requests too.
func (s *Store) ReservePendingAttempt(id string) (int, error) {
	var n int
	err := s.db.QueryRow(`UPDATE two_factor_pending SET failures = failures + 1
		WHERE id_hash = ? AND failures < ? AND expires_at > ? AND `+inTenant+` RETURNING failures`,
		hashSessionID(id), maxPendingFailures, timeNow().Unix(), s.tenantID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoPendingSignIn
	}
	return n, err
}

// DeletePendingSignIn ends a pending sign-in, completed or discarded. It
// reports whether the sign-in still existed: only the request that ends it may
// complete it.
func (s *Store) DeletePendingSignIn(id string) (bool, error) {
	res, err := s.db.Exec("DELETE FROM two_factor_pending WHERE id_hash = ? AND "+inTenant, hashSessionID(id), s.tenantID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// --- authentication methods (OIDC amr) ---

var amrPassword = []string{"pwd"}

// SessionAMR returns the authentication methods of the sign-in behind an SSO
// session (RFC 8176 values). No session or no stored value means a password
// sign-in.
func (s *Store) SessionAMR(sessionID string) ([]string, error) {
	if sessionID == "" {
		return amrPassword, nil
	}
	var amr string
	err := s.db.QueryRow(`SELECT a.amr FROM session_amr a JOIN sessions s ON s.id_hash = a.session_id
		WHERE a.session_id = ? AND s.tenant_id = ?`, sessionID, s.tenantID).Scan(&amr)
	if errors.Is(err, sql.ErrNoRows) {
		return amrPassword, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Fields(amr), nil
}

// --- export / import ---

// TwoFactorExport is a user's active TOTP for a tenant migration: the secret
// in base32 and the recovery code hashes. The export seals it as a whole.
type TwoFactorExport struct {
	Secret         string   `json:"secret"`
	RecoveryHashes []string `json:"recovery_hashes"`
	LastStep       int64    `json:"last_step"`
}

// ExportTwoFactor returns the user's active TOTP, nil when none. An
// unconfirmed enrollment is not exported.
func (s *Store) ExportTwoFactor(userID string) (*TwoFactorExport, error) {
	rec, err := s.twoFactorRow(userID)
	if errors.Is(err, errUserNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !rec.active {
		return nil, nil
	}
	exp := &TwoFactorExport{Secret: encodeBase32Secret(rec.secret), LastStep: rec.lastStep, RecoveryHashes: []string{}}
	rows, err := s.db.Query("SELECT code_hash FROM two_factor_recovery WHERE user_id = ? AND "+inTenant+" ORDER BY code_hash", userID, s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		exp.RecoveryHashes = append(exp.RecoveryHashes, h)
	}
	return exp, rows.Err()
}

// ImportTwoFactor sets an exported TOTP active on a user of this tenant,
// sealed under this instance's key, with the exported recovery code hashes.
func (s *Store) ImportTwoFactor(userID string, e TwoFactorExport) error {
	secret, err := totpBase32.DecodeString(e.Secret)
	if err != nil || len(secret) == 0 {
		return errors.New("two-factor import: invalid secret")
	}
	sealed, err := s.sealTOTPSecret(userID, secret)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR REPLACE INTO two_factor (user_id, secret, active, last_step, created_at)
		SELECT id, ?, 1, ?, ? FROM users WHERE id = ? AND tenant_id = ?`,
		sealed, e.LastStep, timeNow().Unix(), userID, s.tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errUserNotFound
	}
	if err := s.replaceRecoveryCodes(tx, userID, e.RecoveryHashes); err != nil {
		return err
	}
	return tx.Commit()
}
