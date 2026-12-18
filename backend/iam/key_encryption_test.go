package iam

// key_encryption_test.go covers #435: with KEY_ENCRYPTION_KEY set, plaintext
// RSA signing keys are encrypted once at startup without changing the key, so
// issued tokens keep validating; a key that opens no stored key is refused.

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const testKEK = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func insertPlaintextKey(t *testing.T, s *Store, tenantID string) (string, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	plain := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	id := uuid.NewString()
	if _, err := s.db.Exec(`INSERT INTO keys (id, tenant_id, private_key_pem, created_at, active) VALUES (?, ?, ?, datetime('now'), 1)`,
		id, tenantID, string(plain)); err != nil {
		t.Fatal(err)
	}
	return id, key
}

func TestEncryptPlaintextRSAKeys_EncryptsAllAndKeepsTheKey(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	id1, key1 := insertPlaintextKey(t, s, "t1")
	id2, key2 := insertPlaintextKey(t, s, "t2")
	s.SetEncryptionKey(testKEK)

	n, err := s.EncryptPlaintextRSAKeys()
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("encrypted %d keys, want 2", n)
	}
	for id, want := range map[string]*rsa.PrivateKey{id1: key1, id2: key2} {
		stored := readStoredPEM(t, s, id)
		if strings.Contains(stored, "PRIVATE KEY") || !strings.HasPrefix(stored, "v2.") {
			t.Errorf("key %s not encrypted: %.20q", id, stored)
		}
		got, err := s.decodePEM(stored)
		if err != nil {
			t.Fatalf("decode %s: %v", id, err)
		}
		if got.N.Cmp(want.N) != 0 {
			t.Errorf("key %s changed during encryption", id)
		}
	}
	// The tenant still signs with the same key, so issued tokens keep validating.
	got, err := s.ForTenant("t1").LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	if got.N.Cmp(key1.N) != 0 {
		t.Error("LoadOrCreateRSAKey returned a different key after encryption")
	}
}

func TestEncryptPlaintextRSAKeys_SecondRunIsNoOp(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	id, _ := insertPlaintextKey(t, s, "t1")
	s.SetEncryptionKey(testKEK)
	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}
	before := readStoredPEM(t, s, id)

	n, err := s.EncryptPlaintextRSAKeys()
	if err != nil || n != 0 {
		t.Fatalf("second run: n=%d err=%v, want 0, nil", n, err)
	}
	if readStoredPEM(t, s, id) != before {
		t.Error("second run rewrote an encrypted key")
	}
}

func TestEncryptPlaintextRSAKeys_WrongKeyRefusesAndChangesNothing(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	encID, _ := insertPlaintextKey(t, s, "t1")
	s.SetEncryptionKey(testKEK)
	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}
	plainID, _ := insertPlaintextKey(t, s, "t2")
	encBefore, plainBefore := readStoredPEM(t, s, encID), readStoredPEM(t, s, plainID)

	s.SetEncryptionKey("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
	_, err := s.EncryptPlaintextRSAKeys()
	if err == nil {
		t.Fatal("want an error when the key cannot open a stored signing key")
	}
	if !strings.Contains(err.Error(), "KEY_ENCRYPTION_KEY") {
		t.Errorf("error %q must name KEY_ENCRYPTION_KEY", err)
	}
	if readStoredPEM(t, s, encID) != encBefore || readStoredPEM(t, s, plainID) != plainBefore {
		t.Error("a refused run must leave every row unchanged")
	}
}

func TestEncryptPlaintextRSAKeys_NoKeyIsNoOp(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	id, _ := insertPlaintextKey(t, s, "t1")
	before := readStoredPEM(t, s, id)
	n, err := s.EncryptPlaintextRSAKeys()
	if err != nil || n != 0 || readStoredPEM(t, s, id) != before {
		t.Errorf("without a key: n=%d err=%v changed=%v", n, err, readStoredPEM(t, s, id) != before)
	}
}

func TestLoadOrCreateRSAKey_NewTenantKeyIsStoredEncrypted(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	s.SetEncryptionKey(testKEK)
	if _, err := s.ForTenant("fresh").LoadOrCreateRSAKey(); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRow(`SELECT private_key_pem FROM keys WHERE tenant_id = 'fresh'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "v2.") {
		t.Errorf("new key stored as %.20q, want v2 ciphertext", stored)
	}
}

// The UPDATE leaves the old PEM in free pages; the migration must purge them so
// the database file, and every backup copied from it, holds no plaintext key.
// newFileKeyStore opens a WAL database file with a keys table, so a test can
// read what is left in the raw files.
func newFileKeyStore(t *testing.T) (*Store, *sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE keys (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', private_key_pem TEXT NOT NULL, created_at DATETIME NOT NULL, active INTEGER NOT NULL DEFAULT 1, expires_at DATETIME)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return NewStore(db), db, path
}

func TestEncryptPlaintextRSAKeys_PurgesPlaintextFromTheFile(t *testing.T) {
	s, db, path := newFileKeyStore(t)
	var bodies []string
	for _, tid := range []string{"t1", "t2", "t3"} {
		id, _ := insertPlaintextKey(t, s, tid)
		stored := readStoredPEM(t, s, id)
		lines := strings.Split(stored, "\n")
		bodies = append(bodies, lines[3]) // a base64 line from the middle of the key
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}

	s.SetEncryptionKey(testKEK)
	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}

	assertNoPlaintextInFiles(t, path, bodies)
}

func assertNoPlaintextInFiles(t *testing.T, path string, bodies []string) {
	t.Helper()
	for _, f := range []string{path, path + "-wal"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue // no WAL file left is fine
		}
		if bytes.Contains(raw, []byte("PRIVATE KEY")) {
			t.Errorf("%s still contains a PEM header", filepath.Base(f))
		}
		for _, b := range bodies {
			if bytes.Contains(raw, []byte(b)) {
				t.Errorf("%s still contains plaintext key material", filepath.Base(f))
				break
			}
		}
	}
}

// A purge that failed after the commit (disk full during VACUUM) leaves no
// plaintext rows but old PEM in free pages. The next start must finish it.
func TestEncryptPlaintextRSAKeys_RetriesAFailedPurge(t *testing.T) {
	s, db, path := newFileKeyStore(t)
	s.SetEncryptionKey(testKEK)
	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}
	// State after a failed VACUUM: plaintext deleted but still in a free page,
	// purge marker committed.
	const leftover = "-----BEGIN RSA PRIVATE KEY-----leftover-key-material"
	for _, q := range []string{
		`CREATE TABLE scratch (v TEXT)`,
		`INSERT INTO scratch VALUES ('` + strings.Repeat(leftover, 50) + `')`,
		`DROP TABLE scratch`,
		`CREATE TABLE ` + purgeMarkerTable + ` (id INTEGER)`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}

	assertNoPlaintextInFiles(t, path, []string{"leftover-key-material"})
	var n int
	db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, purgeMarkerTable).Scan(&n)
	if n != 0 {
		t.Error("purge marker still present after a successful purge")
	}
}

func TestLoadOrCreateRSAKey_EncryptedKeyWithoutKeyNamesTheVariable(t *testing.T) {
	s := newTestStoreFileBackedWithKeyRotation(t)
	insertPlaintextKey(t, s, "t1")
	s.SetEncryptionKey(testKEK)
	if _, err := s.EncryptPlaintextRSAKeys(); err != nil {
		t.Fatal(err)
	}
	s.SetEncryptionKey("")
	_, err := s.ForTenant("t1").LoadOrCreateRSAKey()
	if err == nil || !strings.Contains(err.Error(), "KEY_ENCRYPTION_KEY") {
		t.Fatalf("got %v, want an error naming KEY_ENCRYPTION_KEY", err)
	}
}
