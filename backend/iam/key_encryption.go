package iam

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// EncryptPlaintextRSAKeys encrypts every plaintext signing key in the keys
// table, across all tenants, with the store's encryption key (#435). The key
// material does not change, so issued tokens keep validating. It runs in one
// transaction and refuses, changing nothing, when the first stored encrypted
// key does not open with the configured key: that is a wrong key. Only one row
// is checked because each decrypt costs an Argon2 run; a corrupt row elsewhere
// fails when its tenant loads it. After encrypting it vacuums the database so
// the old plaintext leaves the file and every later backup. A marker table,
// committed with the encryption, keeps the purge pending until it succeeds,
// so a VACUUM that failed (disk full) runs again on the next start. No-op
// without a key. Returns the number of keys encrypted.
func (s *Store) EncryptPlaintextRSAKeys() (int, error) {
	if s.encryptionKey == "" {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query("SELECT id, private_key_pem FROM keys")
	if err != nil {
		return 0, err
	}
	plain := map[string]string{}
	var checkErr error
	checked := false
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			rows.Close()
			return 0, err
		}
		if strings.HasPrefix(stored, "-----BEGIN") {
			plain[id] = stored
		} else if !checked {
			checked = true
			if _, err := s.decodePEM(stored); err != nil {
				checkErr = err
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if checkErr != nil {
		return 0, fmt.Errorf("KEY_ENCRYPTION_KEY cannot decrypt the stored signing keys: the key is wrong or the data is corrupt; refusing to start")
	}

	for id, stored := range plain {
		block, _ := pem.Decode([]byte(stored))
		if block == nil {
			return 0, fmt.Errorf("signing key %s: invalid PEM block", id)
		}
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return 0, fmt.Errorf("signing key %s: %w", id, err)
		}
		enc, err := s.encodePEM(key)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec("UPDATE keys SET private_key_pem = ? WHERE id = ?", enc, id); err != nil {
			return 0, err
		}
	}
	if len(plain) > 0 {
		if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS " + purgeMarkerTable + " (id INTEGER)"); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(plain), s.purgePlaintextKeys()
}

// purgeMarkerTable exists while old plaintext keys may remain in free pages.
const purgeMarkerTable = "key_purge_pending"

// purgePlaintextKeys vacuums the database when the purge marker exists: the
// UPDATEs left the old PEM in free pages and the WAL. Disk use peaks at about
// twice the database size.
func (s *Store) purgePlaintextKeys() error {
	var pending int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", purgeMarkerTable).Scan(&pending); err != nil {
		return err
	}
	if pending == 0 {
		return nil
	}
	for _, q := range []string{"VACUUM", "PRAGMA wal_checkpoint(TRUNCATE)", "DROP TABLE " + purgeMarkerTable} {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("purge plaintext signing keys (%s): %w; the next start retries", q, err)
		}
	}
	return nil
}

// --- TOTP secrets (#33) ---

// ErrNoEncryptionKey refuses to store a TOTP secret without
// KEY_ENCRYPTION_KEY: the secret is never written in plaintext.
var ErrNoEncryptionKey = errors.New("two-factor secrets need KEY_ENCRYPTION_KEY")

// sealedSecretPrefix marks a TOTP secret sealed with AES-256-GCM under a key
// derived from KEY_ENCRYPTION_KEY.
const sealedSecretPrefix = "t1:"

// totpKeySalt separates the TOTP key from every other use of the passphrase.
// It is fixed, so the Argon2 derivation runs once per process instead of on
// every sign-in; Argon2 still stretches a weak passphrase.
var totpKeySalt = []byte("launch-kit/totp-secret/v1")

var totpKeys sync.Map // passphrase -> AES key

func totpSealKey(passphrase string) []byte {
	if k, ok := totpKeys.Load(passphrase); ok {
		return k.([]byte)
	}
	k := deriveKey(passphrase, totpKeySalt, argon2Versions[1])
	totpKeys.Store(passphrase, k)
	return k
}

// secretAAD binds a sealed secret to its tenant and user: copied onto another
// row it does not open.
func (s *Store) secretAAD(userID string) []byte { return []byte(s.tenantID + "/" + userID) }

func (s *Store) totpGCM() (cipher.AEAD, error) {
	if s.encryptionKey == "" {
		return nil, ErrNoEncryptionKey
	}
	block, err := aes.NewCipher(totpSealKey(s.encryptionKey))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealTOTPSecret encrypts a user's TOTP secret for storage.
func (s *Store) sealTOTPSecret(userID string, secret []byte) (string, error) {
	gcm, err := s.totpGCM()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedSecretPrefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, secret, s.secretAAD(userID))), nil
}

// openTOTPSecret reverses sealTOTPSecret.
func (s *Store) openTOTPSecret(userID, sealed string) ([]byte, error) {
	gcm, err := s.totpGCM()
	if err != nil {
		return nil, err
	}
	rest, ok := strings.CutPrefix(sealed, sealedSecretPrefix)
	if !ok {
		return nil, fmt.Errorf("two-factor secret: unknown format")
	}
	data, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(data) < gcm.NonceSize() {
		return nil, fmt.Errorf("two-factor secret: malformed")
	}
	secret, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], s.secretAAD(userID))
	if err != nil {
		return nil, fmt.Errorf("two-factor secret: KEY_ENCRYPTION_KEY cannot open it: %w", err)
	}
	return secret, nil
}
