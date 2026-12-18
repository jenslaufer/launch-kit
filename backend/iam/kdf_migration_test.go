package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func newTestStoreFileBackedWithKeyRotation(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := `
	CREATE TABLE keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		private_key_pem TEXT NOT NULL, created_at DATETIME NOT NULL,
		active INTEGER NOT NULL DEFAULT 1, expires_at DATETIME
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return NewStore(db)
}

const testMigrationPassphrase = "migration-test-passphrase-32!!"

func writeLegacyKeyRow(t *testing.T, s *Store, key *rsa.PrivateKey) string {
	t.Helper()
	plainPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	legacy, err := legacyEncrypt(plainPEM, testMigrationPassphrase)
	if err != nil {
		t.Fatalf("legacy encrypt: %v", err)
	}
	id := uuid.NewString()
	_, err = s.db.Exec(
		`INSERT INTO keys (id, tenant_id, private_key_pem, created_at, active) VALUES (?, ?, ?, datetime('now'), 1)`,
		id, s.tenantID, string(legacy),
	)
	if err != nil {
		t.Fatalf("insert legacy key: %v", err)
	}
	return id
}

func readStoredPEM(t *testing.T, s *Store, id string) string {
	t.Helper()
	var stored string
	if err := s.db.QueryRow("SELECT private_key_pem FROM keys WHERE id = ?", id).Scan(&stored); err != nil {
		t.Fatalf("read stored pem: %v", err)
	}
	return stored
}

func TestLoadOrCreateRSAKey_MigratesLegacyCiphertext(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)
	s.SetEncryptionKey(testMigrationPassphrase)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	id := writeLegacyKeyRow(t, s, key)

	// Sanity: stored row is legacy (no v2 prefix).
	before := readStoredPEM(t, s, id)
	if !IsLegacyCiphertext([]byte(before)) {
		t.Fatalf("test setup broken: legacy row unexpectedly has v2 prefix")
	}

	loaded, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.D.Cmp(key.D) != 0 {
		t.Error("decoded key mismatch")
	}

	after := readStoredPEM(t, s, id)
	if !strings.HasPrefix(after, kdfV2Prefix) {
		t.Errorf("expected row to be migrated to v2 after read, got prefix %q", after[:min(len(after), 10)])
	}
	if after == before {
		t.Error("row should have been UPDATEd to new ciphertext")
	}

	// Second read must be a no-op — snapshot ciphertext, read again, verify unchanged.
	snapshot := after
	if _, err := s.LoadOrCreateRSAKey(); err != nil {
		t.Fatalf("second load: %v", err)
	}
	if readStoredPEM(t, s, id) != snapshot {
		t.Error("v2 row should not be rewritten on subsequent reads")
	}
}

func TestLoadOrCreateRSAKey_DoesNotRewriteV2(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)
	s.SetEncryptionKey(testMigrationPassphrase)

	// Fresh key written via the normal path is already v2.
	if _, err := s.LoadOrCreateRSAKey(); err != nil {
		t.Fatal(err)
	}

	var id, before string
	if err := s.db.QueryRow("SELECT id, private_key_pem FROM keys WHERE tenant_id = ? AND active = 1", s.tenantID).Scan(&id, &before); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(before, kdfV2Prefix) {
		t.Fatalf("expected fresh key to be v2, got %q", before[:min(len(before), 10)])
	}

	if _, err := s.LoadOrCreateRSAKey(); err != nil {
		t.Fatal(err)
	}

	if readStoredPEM(t, s, id) != before {
		t.Error("v2 row must not be re-encrypted on read")
	}
}

func TestMigration_DecodeSucceedsEvenIfUpdateFails(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)
	s.SetEncryptionKey(testMigrationPassphrase)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	id := writeLegacyKeyRow(t, s, key)
	before := readStoredPEM(t, s, id)

	// Drop the keys table so the UPDATE fails; decodePEM must still return the key.
	if _, err := s.db.Exec("DROP TABLE keys"); err != nil {
		t.Fatal(err)
	}

	plain, err := s.decodePEM(before)
	if err != nil {
		t.Fatalf("decodePEM should succeed even if re-encrypt persistence fails: %v", err)
	}
	if plain.D.Cmp(key.D) != 0 {
		t.Error("decoded key mismatch")
	}
}

func TestMigration_ConcurrentReadsAreSafe(t *testing.T) {
	// Use a file-backed DB so multiple pool connections see the same tables.
	s := newTestStoreFileBackedWithKeyRotation(t)
	s.SetEncryptionKey(testMigrationPassphrase)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyKeyRow(t, s, key)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := s.LoadOrCreateRSAKey()
			if err != nil {
				errs <- err
				return
			}
			if k.D.Cmp(key.D) != 0 {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Errorf("concurrent load: %v", e)
		}
	}

	// Row count for the tenant should still be exactly one — migration must not insert duplicates.
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM keys WHERE tenant_id = ?", s.tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("expected 1 key row after concurrent migration, got %d", n)
	}
}

