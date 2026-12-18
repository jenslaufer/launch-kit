package main

import (
	"testing"

	_ "modernc.org/sqlite"
)

// TestMigrateAddsContactsAttributes simulates an upgrade from an install whose
// contacts table predates the attributes column. migrate() must add it via the
// ALTER list so subsequent SELECT/INSERT against attributes succeed, and running
// migrate() a second time must be a no-op (idempotent).
func TestMigrateAddsContactsAttributes(t *testing.T) {
	db := testDB(t)

	// Older contacts table — note: no `attributes` column.
	oldSchema := `
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		user_id TEXT,
		unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE,
		invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL,
		consent_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, email)
	);`
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatalf("create old schema: %v", err)
	}

	// Precondition: attributes must be absent before migrate.
	if _, err := db.Exec("SELECT attributes FROM contacts LIMIT 0"); err == nil {
		t.Fatal("precondition: attributes should not exist before migrate")
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate on older schema: %v", err)
	}

	// After migrate the column must exist and default to '{}'.
	if _, err := db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES ('c1', '', 'a@b.com', 'tok1', 'lead_capture', '2026-10-11T00:00:00Z', '2026-10-11T00:00:00Z')`,
	); err != nil {
		t.Fatalf("insert after migrate: %v", err)
	}
	var attrs string
	if err := db.QueryRow("SELECT attributes FROM contacts WHERE id = 'c1'").Scan(&attrs); err != nil {
		t.Fatalf("select attributes after migrate: %v", err)
	}
	if attrs != "{}" {
		t.Errorf("default attributes = %q, want {}", attrs)
	}

	// Running migrate again must remain safe (idempotent).
	if err := migrate(db); err != nil {
		t.Fatalf("second migrate must be idempotent: %v", err)
	}
	if _, err := db.Exec("SELECT attributes FROM contacts LIMIT 0"); err != nil {
		t.Fatalf("attributes missing after second migrate: %v", err)
	}
}
