package iam

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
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
