package main

import (
	"database/sql"
	"testing"
	"time"
)

// users.email_verified backfill (#430): existing admins, federated and
// invite-activated users count as verified; plain registered users do not.

func hasUsersColumn(t *testing.T, db *sql.DB, col string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = ?", col).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func insertUser(t *testing.T, db *sql.DB, id, tenantID, role string) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at) VALUES (?, ?, ?, 'h', 'N', ?, ?)",
		id, tenantID, id+"@example.com", role, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

func emailVerified(t *testing.T, db *sql.DB, id string) bool {
	t.Helper()
	var v bool
	if err := db.QueryRow("SELECT email_verified FROM users WHERE id = ?", id).Scan(&v); err != nil {
		t.Fatalf("read email_verified of %s: %v", id, err)
	}
	return v
}

// preEmailVerifiedDB returns a DB as it stood before #430: the full schema
// without users.email_verified, holding one user of each kind.
func preEmailVerifiedDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if hasUsersColumn(t, db, "email_verified") {
		if _, err := db.Exec("ALTER TABLE users DROP COLUMN email_verified"); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	insertUser(t, db, "admin", "t1", "admin")
	insertUser(t, db, "federated", "t1", "user")
	insertUser(t, db, "invited", "t1", "user")
	insertUser(t, db, "registered", "t1", "user")
	insertUser(t, db, "other-federated", "t2", "user")
	if _, err := db.Exec("INSERT INTO federated_identities (provider, provider_sub, user_id, tenant_id, created_at) VALUES ('google', 's1', 'federated', 't1', ?), ('google', 's2', 'other-federated', 't2', ?)", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, user_id, unsubscribe_token, consent_source, consent_at, created_at)
		VALUES ('c1', 't1', 'invited@example.com', 'N', 'invited', 'u1', 'test', ?, ?),
		       ('c2', 't1', 'registered@example.com', 'N', NULL, 'u2', 'test', ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestMigrateBackfillsEmailVerified(t *testing.T) {
	db := preEmailVerifiedDB(t)

	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	want := map[string]bool{"admin": true, "federated": true, "invited": true, "other-federated": true, "registered": false}
	for id, v := range want {
		if got := emailVerified(t, db, id); got != v {
			t.Errorf("%s: email_verified = %v, want %v", id, got, v)
		}
	}
}

// The backfill runs once, when the column appears: a later startup must not
// verify users created since, even if they match the backfill rules.
func TestMigrateEmailVerifiedBackfillRunsOnce(t *testing.T) {
	db := preEmailVerifiedDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	insertUser(t, db, "later-admin", "t1", "admin")
	insertUser(t, db, "later-federated", "t1", "user")
	if _, err := db.Exec("INSERT INTO federated_identities (provider, provider_sub, user_id, tenant_id, created_at) VALUES ('google', 's3', 'later-federated', 't1', ?)", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}

	want := map[string]bool{"admin": true, "federated": true, "invited": true, "registered": false, "later-admin": false, "later-federated": false}
	for id, v := range want {
		if got := emailVerified(t, db, id); got != v {
			t.Errorf("%s: email_verified = %v, want %v", id, got, v)
		}
	}
}

func TestMigrateFreshDBHasEmailVerified(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	insertUser(t, db, "new", "t1", "user")
	if emailVerified(t, db, "new") {
		t.Error("new user defaults to verified")
	}
}
