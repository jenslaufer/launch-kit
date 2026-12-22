package tenant

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/jenslaufer/launch-kit/iam"
)

// encryptionKey holds the AES-256 key for SMTP password encryption.
// Set via SetEncryptionKey at startup; nil means encryption is disabled.
var encryptionKey []byte

// smtpCryptoVersion prefixes every value this package newly encrypts. It makes
// ciphertext unambiguously distinguishable from legacy plaintext: a value that
// carries the prefix MUST decrypt — a failure means key rotation, tampering, or
// corruption and is surfaced loudly instead of being handed back verbatim.
// Mirrors the versioned scheme in backend/iam/crypto.go.
const smtpCryptoVersion = "v1:"

// SetEncryptionKey configures the global SMTP password encryption key.
// The key must be exactly 32 bytes (AES-256).
func SetEncryptionKey(key []byte) error {
	if len(key) != 32 {
		return fmt.Errorf("encryption key must be 32 bytes, got %d", len(key))
	}
	encryptionKey = key
	return nil
}

// previousEncryptionKey holds the key SMTP_ENCRYPTION_KEY had before a
// rotation (SMTP_ENCRYPTION_KEY_PREVIOUS). RotateSMTPPasswords reads stored
// passwords with it, and unsealExportSecret falls back to it. Nil outside a
// rotation.
var previousEncryptionKey []byte

// SetPreviousEncryptionKey configures the pre-rotation key. It must be exactly
// 32 bytes (AES-256).
func SetPreviousEncryptionKey(key []byte) error {
	if len(key) != 32 {
		return fmt.Errorf("previous encryption key must be 32 bytes, got %d", len(key))
	}
	previousEncryptionKey = key
	return nil
}

// RotationReport counts what RotateSMTPPasswords did. It holds no stored
// values, so it is safe to log.
type RotationReport struct {
	Rotated    int // v1 values re-encrypted from the previous to the current key
	Current    int // v1 values the current key already opens
	Unreadable int // v1 values neither key opens
}

// RotateSMTPPasswords re-encrypts every stored v1 SMTP password that only the
// previous key opens under the current key, in one transaction. Values the
// current key opens stay untouched, so a second run changes nothing. No-op
// without both keys. Unprefixed legacy values are left to
// EncryptLegacySMTPPasswords.
func RotateSMTPPasswords(db *sql.DB) (RotationReport, error) {
	var r RotationReport
	if encryptionKey == nil || previousEncryptionKey == nil {
		return r, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return r, err
	}
	defer tx.Rollback()

	rows, err := tx.Query("SELECT id, smtp_password FROM tenants WHERE smtp_password LIKE 'v1:%'")
	if err != nil {
		return r, err
	}
	rotate := map[string]string{}
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			rows.Close()
			return r, err
		}
		if _, err := DecryptGraceful(stored, encryptionKey); err == nil {
			r.Current++
			continue
		}
		plain, err := DecryptGraceful(stored, previousEncryptionKey)
		if err != nil {
			r.Unreadable++
			continue
		}
		rotate[id] = plain
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	for id, plain := range rotate {
		enc, err := EncryptSMTPPassword(plain)
		if err != nil {
			return r, err
		}
		if _, err := tx.Exec("UPDATE tenants SET smtp_password = ? WHERE id = ?", enc, id); err != nil {
			return r, err
		}
		r.Rotated++
	}
	if err := tx.Commit(); err != nil {
		return RotationReport{}, err
	}
	return r, nil
}

// GenerateEncryptionKey returns a random 32-byte key for AES-256-GCM.
func GenerateEncryptionKey() []byte {
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		panic("failed to generate encryption key: " + err.Error())
	}
	return key
}

// Encrypt encrypts plaintext using AES-256-GCM. Returns base64-encoded ciphertext.
// Empty plaintext is returned as-is.
func Encrypt(plaintext string, key []byte) (string, error) {
	return encryptBound(plaintext, key, nil)
}

// encryptBound is Encrypt with additional data: decryptBound opens the result
// only with the same aad.
func encryptBound(plaintext string, key, aad []byte) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), aad)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// Decrypt decrypts base64-encoded AES-256-GCM ciphertext.
func Decrypt(encoded string, key []byte) (string, error) {
	return decryptBound(encoded, key, nil)
}

// decryptBound opens what encryptBound sealed with the same aad.
func decryptBound(encoded string, key, aad []byte) (string, error) {
	if encoded == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", errors.New("ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, data[:nonceSize], data[nonceSize:], aad)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// DecryptGraceful decrypts a stored value, transparently reading genuine legacy
// plaintext while refusing to mask failures of versioned ciphertext.
//
//   - Versioned ("v1:" prefix): MUST decrypt. A failure (key rotation, tampering,
//     corruption) returns an error — never the raw column value. This closes the
//     hole where an attacker-controlled ciphertext was handed back as plaintext.
//   - Unversioned: a legacy value written before versioning. We try to decrypt it
//     (it may be an old unprefixed ciphertext); if that fails it is genuine legacy
//     plaintext and is returned as-is.
func DecryptGraceful(encoded string, key []byte) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if rest, ok := strings.CutPrefix(encoded, smtpCryptoVersion); ok {
		plain, err := Decrypt(rest, key)
		if err != nil {
			return "", fmt.Errorf("decrypt versioned SMTP password: %w", err)
		}
		return plain, nil
	}
	// No version prefix: legacy value. Either an old unprefixed ciphertext or
	// genuine plaintext. Decryption success means the former; failure the latter.
	if plain, err := Decrypt(encoded, key); err == nil {
		return plain, nil
	}
	return encoded, nil
}

// EncryptSMTPPassword encrypts the SMTP password using the global key and tags
// the result with the version prefix. No-op if the key is unset or password is
// empty.
func EncryptSMTPPassword(password string) (string, error) {
	if encryptionKey == nil || password == "" {
		return password, nil
	}
	ciphertext, err := Encrypt(password, encryptionKey)
	if err != nil {
		return "", err
	}
	return smtpCryptoVersion + ciphertext, nil
}

// DecryptSMTPPassword decrypts the SMTP password using the global key.
// Falls back gracefully for unencrypted passwords.
func DecryptSMTPPassword(password string) (string, error) {
	if encryptionKey == nil || password == "" {
		return password, nil
	}
	return DecryptGraceful(password, encryptionKey)
}

// LegacySMTPReport counts what EncryptLegacySMTPPasswords did. It holds no
// stored values, so it is safe to log.
type LegacySMTPReport struct {
	Encrypted  int // legacy values rewritten as v1
	Skipped    int // unprefixed base64 values of ciphertext length the key cannot open
	Unreadable int // v1 values the key cannot open
}

// EncryptLegacySMTPPasswords re-encrypts every stored SMTP password that lacks
// the version prefix — legacy plaintext or old unprefixed ciphertext — into the
// current "v1:" format, in one transaction. A second run finds nothing to do.
// No-op without a key.
//
// It refuses to start when stored v1 values exist and none of them decrypts:
// a wrong key or corrupt data, and starting would fail every send. An
// unprefixed value that looks like ciphertext but does not decrypt is left
// alone, because wrapping it would make it unreadable for the right key too.
// Base64 plaintext of that length is left alone as well; the shapes are
// indistinguishable.
func EncryptLegacySMTPPasswords(db *sql.DB) (LegacySMTPReport, error) {
	var r LegacySMTPReport
	if encryptionKey == nil {
		return r, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return r, err
	}
	defer tx.Rollback()

	rows, err := tx.Query("SELECT id, smtp_password FROM tenants WHERE smtp_password != ''")
	if err != nil {
		return r, err
	}
	versioned := 0
	legacy := map[string]string{}
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			rows.Close()
			return r, err
		}
		if !strings.HasPrefix(stored, smtpCryptoVersion) {
			legacy[id] = stored
			continue
		}
		versioned++
		if _, err := DecryptGraceful(stored, encryptionKey); err != nil {
			r.Unreadable++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	if versioned > 0 && r.Unreadable == versioned {
		return r, errors.New("SMTP_ENCRYPTION_KEY decrypts none of the stored v1 SMTP passwords: the key is wrong or the stored data is corrupt; refusing to start")
	}

	for id, stored := range legacy {
		plain, err := Decrypt(stored, encryptionKey)
		if err != nil {
			if looksLikeCiphertext(stored) {
				r.Skipped++
				continue
			}
			plain = stored
		}
		enc, err := EncryptSMTPPassword(plain)
		if err != nil {
			return r, err
		}
		if _, err := tx.Exec("UPDATE tenants SET smtp_password = ? WHERE id = ?", enc, id); err != nil {
			return r, err
		}
		r.Encrypted++
	}
	if err := tx.Commit(); err != nil {
		return LegacySMTPReport{}, err
	}
	return r, nil
}

// looksLikeCiphertext reports whether s is base64 long enough to hold a GCM
// nonce and tag, the shape Encrypt produces.
func looksLikeCiphertext(s string) bool {
	data, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(data) >= 12+16
}

// exportSealPrefix tags a value sealed for a migration export. It is distinct
// from smtpCryptoVersion so a sealed export secret can never be mistaken for an
// at-rest SMTP ciphertext (they may use the same key but travel different paths).
// exportSealPrefixV1 marks exports from before values were bound to their field.
const (
	exportSealPrefix   = "sealed:v2:"
	exportSealPrefixV1 = "sealed:v1:"
)

// sealField names the export field a sealed value belongs to. It is part of
// the authenticated data, so a value opens only in its own field: a password
// hash moved into the SMTP password would otherwise be sent out in plaintext.
// Each value is bound to its owner as well: a password hash and a TOTP secret
// to the user (UserConfig.sealContext), a secret hash to the client ID, the
// SMTP password to its server (SMTPConfig.sealContext). An edited export can
// neither hand a hash to another account nor send the password to another
// host. Values sealed as v1 lack both bindings, see fits.
type sealField string

const (
	sealSMTPPassword sealField = "smtp_password"
	sealPasswordHash sealField = "password_hash"
	sealSecretHash   sealField = "secret_hash"
	sealTwoFactor    sealField = "two_factor"
)

func (f sealField) aad(context []string) []byte {
	b, _ := json.Marshal(append([]string{"launch-kit export", string(f)}, context...)) // strings always marshal
	return b
}

// sealContext names the server the sealed SMTP password belongs to.
func (c SMTPConfig) sealContext() []string { return []string{c.Host, c.Port, c.User} }

// sealContext names the user a sealed password hash or TOTP secret belongs to.
func (u UserConfig) sealContext() string { return strings.ToLower(u.Email) }

// errSealed marks a sealed value the import refuses. Its message is safe to
// return: it never holds the value.
var errSealed = errors.New("sealed value refused")

// fits reports whether plain has the shape of the field. It guards v1 values,
// which carry no binding.
func (f sealField) fits(plain string) bool {
	_, err := bcrypt.Cost([]byte(plain))
	isHash := err == nil
	var tf iam.TwoFactorExport
	isTwoFactor := json.Unmarshal([]byte(plain), &tf) == nil && tf.Secret != ""
	switch f {
	case sealPasswordHash, sealSecretHash:
		return isHash
	case sealTwoFactor:
		return isTwoFactor
	default:
		return !isHash && !isTwoFactor
	}
}

// sealExportSecret encrypts a secret for inclusion in a migration export so the
// export body never carries a plaintext credential (SMTP password) or an
// offline-crackable hash (password_hash, secret_hash). Import reverses it with
// unsealExportSecret using the same instance key, field and context.
//
// No-op when the value is empty or no encryption key is configured — a keyless
// deployment already stores these secrets in the clear at rest, so there is
// nothing stronger to seal them with. Sealing is only as strong as the instance
// key; production sets SMTP_ENCRYPTION_KEY.
func sealExportSecret(field sealField, plain string, context ...string) (string, error) {
	if encryptionKey == nil || plain == "" {
		return plain, nil
	}
	ciphertext, err := encryptBound(plain, encryptionKey, field.aad(context))
	if err != nil {
		return "", err
	}
	return exportSealPrefix + ciphertext, nil
}

// unsealExportSecret reverses sealExportSecret. A value without a seal prefix
// is returned verbatim (a legacy plaintext export, or one produced by a keyless
// instance). A sealed value MUST decrypt in its field: a missing key, a
// decrypt failure, an unknown seal version or a v1 value without the shape of
// the field is surfaced loudly rather than handing back a value.
func unsealExportSecret(field sealField, sealed string, context ...string) (string, error) {
	if !strings.HasPrefix(sealed, "sealed:v") {
		return sealed, nil
	}
	rest, bound := strings.CutPrefix(sealed, exportSealPrefix)
	aad := field.aad(context)
	if !bound {
		var v1 bool
		if rest, v1 = strings.CutPrefix(sealed, exportSealPrefixV1); !v1 {
			return "", fmt.Errorf("%w: unknown seal version, the export is from a newer Launch Kit", errSealed)
		}
		aad = nil
	}
	if encryptionKey == nil {
		return "", fmt.Errorf("%w: this instance has no SMTP_ENCRYPTION_KEY", errSealed)
	}
	plain, err := decryptBound(rest, encryptionKey, aad)
	if err != nil && previousEncryptionKey != nil {
		// An export sealed before a key rotation.
		plain, err = decryptBound(rest, previousEncryptionKey, aad)
	}
	if err != nil {
		return "", fmt.Errorf("%w: it opens only with the SMTP_ENCRYPTION_KEY of the exporting instance and the email, client_id or SMTP server it was exported with", errSealed)
	}
	if !bound && !field.fits(plain) {
		return "", fmt.Errorf("%w: it does not fit the field %s", errSealed, field)
	}
	return plain, nil
}

// ValidateSMTPSecurity validates that the SMTP config uses a secure port.
// Port 25 is rejected because it does not support STARTTLS by default.
func ValidateSMTPSecurity(cfg SMTPConfig) error {
	if cfg.Host == "" {
		return nil // no SMTP configured
	}
	if cfg.Port == "25" {
		return fmt.Errorf("SMTP port 25 is not allowed: use port 465 (TLS) or 587 (STARTTLS)")
	}
	return nil
}
