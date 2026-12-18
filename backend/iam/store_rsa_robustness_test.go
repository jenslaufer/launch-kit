package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// insertKeyRow inserts a key row with valid (plain) PEM for the store's tenant
// and returns the underlying RSA key so tests can assert which row was selected.
func insertKeyRow(t *testing.T, s *Store, id string, active int, createdAt time.Time) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemStr, err := s.encodePEM(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(
		"INSERT INTO keys (id, tenant_id, private_key_pem, created_at, active) VALUES (?, ?, ?, ?, ?)",
		id, s.tenantID, pemStr, createdAt, active,
	); err != nil {
		t.Fatal(err)
	}
	return key
}

func countKeyRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM keys").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A non-ErrNoRows error on the key SELECT must propagate and must NOT cause a
// new signing key to be generated. We simulate a transient DB error by storing
// a NULL private_key_pem, which makes the row Scan fail with a non-ErrNoRows
// error — the same control-flow branch a "database is locked" error hits.
func TestLoadOrCreateRSAKey_SelectErrorPropagatesNoNewKey(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	if _, err := db.Exec(`CREATE TABLE keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		private_key_pem TEXT, created_at DATETIME NOT NULL,
		active INTEGER NOT NULL DEFAULT 1, expires_at DATETIME
	)`); err != nil {
		t.Fatal(err)
	}
	// Pre-existing key row whose pem is NULL -> the lookup Scan errors.
	if _, err := db.Exec(
		"INSERT INTO keys (id, tenant_id, private_key_pem, created_at, active) VALUES (?, ?, NULL, ?, 1)",
		"existing-key", "", time.Now().UTC(),
	); err != nil {
		t.Fatal(err)
	}

	s := NewStore(db)
	key, err := s.LoadOrCreateRSAKey()
	if err == nil {
		t.Fatal("expected the SELECT error to propagate, got nil error")
	}
	if key != nil {
		t.Errorf("expected nil key on error, got %v", key)
	}
	// The transient error must not have minted a second key row.
	if n := countKeyRows(t, db); n != 1 {
		t.Errorf("expected 1 key row (no new key generated), got %d", n)
	}
}

// When the lookup genuinely returns no rows, exactly one key is created — and a
// subsequent load reuses it rather than creating another.
func TestLoadOrCreateRSAKey_NoRowsCreatesExactlyOne(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)

	key1, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	if n := countKeyRows(t, s.db); n != 1 {
		t.Fatalf("expected exactly 1 key row after first load, got %d", n)
	}

	key2, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	if n := countKeyRows(t, s.db); n != 1 {
		t.Fatalf("expected still 1 key row after second load, got %d", n)
	}
	if key1.D.Cmp(key2.D) != 0 {
		t.Error("second load should reuse the existing key, not create a new one")
	}
}

// With both an active and an inactive key row present, the active one is chosen
// deterministically on every load.
func TestLoadOrCreateRSAKey_ActiveKeyChosenDeterministically(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)

	t1 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC) // newer, but inactive
	activeKey := insertKeyRow(t, s, "active-key", 1, t1)
	insertKeyRow(t, s, "inactive-key", 0, t2)

	for i := 0; i < 5; i++ {
		got, err := s.LoadOrCreateRSAKey()
		if err != nil {
			t.Fatal(err)
		}
		if got.D.Cmp(activeKey.D) != 0 {
			t.Fatalf("load %d: expected the active key to be selected", i)
		}
	}
	if n := countKeyRows(t, s.db); n != 2 {
		t.Errorf("expected no new keys generated, got %d rows", n)
	}
}

// With duplicate active rows, selection is stable across repeated loads thanks
// to the deterministic ORDER BY (created_at, then id as a tiebreak).
func TestLoadOrCreateRSAKey_DuplicateActiveRowsStableSelection(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)

	sameTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	// "bbb" is inserted FIRST so plain insertion order (no ORDER BY) would
	// return it; only the id tiebreak makes "aaa" win.
	insertKeyRow(t, s, "bbb", 1, sameTime)
	keyA := insertKeyRow(t, s, "aaa", 1, sameTime)

	first, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	// id "aaa" < "bbb" -> the tiebreak resolves to keyA.
	if first.D.Cmp(keyA.D) != 0 {
		t.Fatal("expected the id-tiebreak winner (aaa) to be selected")
	}
	for i := 0; i < 5; i++ {
		got, err := s.LoadOrCreateRSAKey()
		if err != nil {
			t.Fatal(err)
		}
		if got.D.Cmp(first.D) != 0 {
			t.Fatalf("load %d: selection is not deterministic", i)
		}
	}
}

// The oldest created_at wins even when a newer key was inserted first and the
// older key's id sorts last — pins the created_at ASC component of the ORDER BY
// (insertion order would return "newer"; an id-only sort would too).
func TestLoadOrCreateRSAKey_OldestCreatedWinsRegardlessOfInsertionOrder(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)

	insertKeyRow(t, s, "newer", 1, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))
	older := insertKeyRow(t, s, "zzz-older", 1, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))

	got, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	if got.D.Cmp(older.D) != 0 {
		t.Fatal("expected the oldest created_at key to be selected")
	}
}
