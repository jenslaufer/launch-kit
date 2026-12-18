package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// ---------------------------------------------------------------------------
// compat.Store.ForTenant
// ---------------------------------------------------------------------------

func TestCompatStoreForTenant(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	scoped := store.ForTenant("tenant-abc")
	if scoped == nil {
		t.Fatal("ForTenant returned nil")
	}
	// Scoped store should work — seed an admin in that tenant scope.
	if err := scoped.SeedAdmin("admin@t.com", "pass123", "Admin"); err != nil {
		t.Fatalf("SeedAdmin on scoped store: %v", err)
	}
}

// ---------------------------------------------------------------------------
// envOr
// ---------------------------------------------------------------------------

func TestEnvOrReturnsEnvVar(t *testing.T) {
	t.Setenv("TEST_ENVOR_SET", "from-env")
	if got := envOr("TEST_ENVOR_SET", "fallback"); got != "from-env" {
		t.Errorf("envOr() = %q, want %q", got, "from-env")
	}
}

func TestEnvOrReturnsFallbackWhenUnset(t *testing.T) {
	os.Unsetenv("TEST_ENVOR_UNSET")
	if got := envOr("TEST_ENVOR_UNSET", "default-val"); got != "default-val" {
		t.Errorf("envOr() = %q, want %q", got, "default-val")
	}
}

func TestEnvOrReturnsFallbackWhenEmpty(t *testing.T) {
	t.Setenv("TEST_ENVOR_EMPTY", "")
	if got := envOr("TEST_ENVOR_EMPTY", "fallback"); got != "fallback" {
		t.Errorf("envOr() = %q, want %q", got, "fallback")
	}
}

func TestEnvOrEmptyFallback(t *testing.T) {
	os.Unsetenv("TEST_ENVOR_NOVAL")
	if got := envOr("TEST_ENVOR_NOVAL", ""); got != "" {
		t.Errorf("envOr() = %q, want empty string", got)
	}
}

// ---------------------------------------------------------------------------
// openDB
// ---------------------------------------------------------------------------

func TestOpenDBSuccess(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test-opendb.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB() error = %v", err)
	}
	defer db.Close()

	// Verify WAL mode
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("journal_mode = %q, want %q", journalMode, "wal")
	}

	// Verify foreign keys enabled
	var fk int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Errorf("foreign_keys = %d, want 1", fk)
	}

	// Verify tables were created by migration
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='tenants'").Scan(&count); err != nil {
		t.Fatalf("query: %v", err)
	}
	if count != 1 {
		t.Error("tenants table not created by openDB")
	}
}

// TestOpenDBCorruptedFile verifies that openDB fails gracefully when the file
// is not a valid SQLite database (covers the pragma/exec error paths).
func TestOpenDBCorruptedFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(f, []byte("this is not a sqlite database at all"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := openDB(f)
	if err == nil {
		t.Fatal("expected error for corrupted DB file, got nil")
	}
}

// TestOpenDBMigrateError covers the openDB error path that wraps a migrate
// failure. It seeds a SQLite file with a pre-existing contacts table missing
// the invite_token column. migrate() will then attempt
// "ALTER TABLE contacts ADD COLUMN invite_token TEXT UNIQUE" which SQLite
// rejects ("Cannot add a UNIQUE column"). This is a known migration limitation
// (see TestMigrateDeadCodeBug); the test here only verifies openDB propagates
// the error rather than silently ignoring it.
func TestOpenDBMigrateError(t *testing.T) {
	f := filepath.Join(t.TempDir(), "partial.db")

	// Seed a valid SQLite file with only a contacts table (no invite_token).
	// Use sql.Open directly — bypassing openDB — so we get a valid file that
	// migrate() can open but will fail on.
	seedDB, err := sql.Open("sqlite", f)
	if err != nil {
		t.Fatalf("sql.Open seed: %v", err)
	}
	if _, err := seedDB.Exec("PRAGMA journal_mode=WAL"); err != nil {
		seedDB.Close()
		t.Fatalf("pragma: %v", err)
	}
	if _, err := seedDB.Exec(
		"CREATE TABLE contacts (id TEXT PRIMARY KEY, email TEXT NOT NULL)",
	); err != nil {
		seedDB.Close()
		t.Fatalf("create table: %v", err)
	}
	seedDB.Close()

	_, err = openDB(f)
	if err == nil {
		t.Fatal("expected error when migrate fails on partial schema, got nil")
	}
	if !strings.Contains(err.Error(), "migrate") {
		t.Errorf("error should mention migrate, got: %v", err)
	}
}

func TestOpenDBIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test-opendb-idem.db")

	// First open
	db1, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("first openDB() error = %v", err)
	}
	db1.Close()

	// Second open on same file should succeed (migrations are idempotent)
	db2, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("second openDB() error = %v", err)
	}
	db2.Close()
}
