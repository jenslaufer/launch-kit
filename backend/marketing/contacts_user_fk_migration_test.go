package marketing

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// preMigrationContactsDB builds users + contacts with the OLD user_id FK
// (REFERENCES users(id) with the default NO ACTION rule) and seeds two tenants.
func preMigrationContactsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "c.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE users (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		password_hash TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT 'user', created_at DATETIME NOT NULL DEFAULT '2020-01-01',
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '', user_id TEXT REFERENCES users(id),
		unsubscribed INTEGER NOT NULL DEFAULT 0, unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL DEFAULT 'api', consent_at DATETIME NOT NULL DEFAULT '2020-01-01',
		created_at DATETIME NOT NULL DEFAULT '2020-01-01',
		UNIQUE(tenant_id, email)
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("schema: %v", err)
	}

	seed := []string{
		`INSERT INTO users (id, tenant_id, email) VALUES ('uA', 'tenant-a', 'a@a.com')`,
		`INSERT INTO users (id, tenant_id, email) VALUES ('uB', 'tenant-b', 'b@b.com')`,
		`INSERT INTO contacts (id, tenant_id, email, user_id, unsubscribe_token) VALUES ('cA', 'tenant-a', 'ca@a.com', 'uA', 'tok-ca')`,
		`INSERT INTO contacts (id, tenant_id, email, unsubscribe_token) VALUES ('cPlain', 'tenant-a', 'plain@a.com', 'tok-plain')`,
	}
	for _, s := range seed {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed %q: %v", s, err)
		}
	}
	return db
}

func TestMigrateContactsUserIDFK_SetsNullAndPreservesData(t *testing.T) {
	db := preMigrationContactsDB(t)

	if err := MigrateContactsUserIDFK(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Data preserved: linked and unlinked contacts both survive with their values.
	var uid sql.NullString
	if err := db.QueryRow("SELECT user_id FROM contacts WHERE id='cA'").Scan(&uid); err != nil {
		t.Fatalf("select cA: %v", err)
	}
	if !uid.Valid || uid.String != "uA" {
		t.Errorf("cA.user_id = %v, want uA (data must be preserved)", uid)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM contacts").Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 2 {
		t.Errorf("contacts count = %d, want 2", n)
	}

	// FK is now SET NULL.
	onDelete, found, err := contactsUserIDOnDelete(db)
	if err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if !found || !strings.EqualFold(onDelete, "SET NULL") {
		t.Errorf("user_id ON DELETE = %q (found=%v), want SET NULL", onDelete, found)
	}
}

func TestMigrateContactsUserIDFK_DeleteUserNullsLink(t *testing.T) {
	db := preMigrationContactsDB(t)
	if err := MigrateContactsUserIDFK(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Deleting the referenced user must succeed and NULL the contact link
	// (previously this failed with an FK violation).
	if _, err := db.Exec("DELETE FROM users WHERE id='uA'"); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	var uid sql.NullString
	if err := db.QueryRow("SELECT user_id FROM contacts WHERE id='cA'").Scan(&uid); err != nil {
		t.Fatalf("select cA: %v", err)
	}
	if uid.Valid {
		t.Errorf("cA.user_id = %q after user delete, want NULL (ON DELETE SET NULL)", uid.String)
	}
}

func TestMigrateContactsUserIDFK_SameTenantEnforced(t *testing.T) {
	db := preMigrationContactsDB(t)
	if err := MigrateContactsUserIDFK(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// INSERT: contact in tenant-a linking to a user in tenant-b must be rejected.
	_, err := db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, user_id, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES ('xTenant', 'tenant-a', 'x@a.com', 'uB', 'tok-x', 'api', '2020-01-01', '2020-01-01')`)
	if err == nil {
		t.Error("cross-tenant contact.user_id INSERT was allowed, want rejection")
	}

	// INSERT: same-tenant link is allowed.
	if _, err := db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, user_id, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES ('okTenant', 'tenant-a', 'ok@a.com', 'uA', 'tok-ok', 'api', '2020-01-01', '2020-01-01')`); err != nil {
		t.Errorf("same-tenant contact.user_id INSERT rejected: %v", err)
	}

	// UPDATE: moving a link to another tenant's user must be rejected.
	if _, err := db.Exec("UPDATE contacts SET user_id='uB' WHERE id='cPlain'"); err == nil {
		t.Error("cross-tenant contact.user_id UPDATE was allowed, want rejection")
	}
	// UPDATE: same-tenant link is allowed.
	if _, err := db.Exec("UPDATE contacts SET user_id='uA' WHERE id='cPlain'"); err != nil {
		t.Errorf("same-tenant contact.user_id UPDATE rejected: %v", err)
	}

	// A non-existent user is also rejected (NULL-safe comparison).
	if _, err := db.Exec("UPDATE contacts SET user_id='ghost' WHERE id='cPlain'"); err == nil {
		t.Error("link to non-existent user was allowed, want rejection")
	}
}

func TestMigrateContactsUserIDFK_Idempotent(t *testing.T) {
	db := preMigrationContactsDB(t)

	for i := 0; i < 3; i++ {
		if err := MigrateContactsUserIDFK(db); err != nil {
			t.Fatalf("migrate run %d: %v", i, err)
		}
	}

	onDelete, found, err := contactsUserIDOnDelete(db)
	if err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if !found || !strings.EqualFold(onDelete, "SET NULL") {
		t.Errorf("after repeated runs ON DELETE = %q (found=%v), want SET NULL", onDelete, found)
	}
	// Rows still intact and triggers still enforce after repeated runs.
	var n int
	db.QueryRow("SELECT COUNT(*) FROM contacts").Scan(&n)
	if n != 2 {
		t.Errorf("contacts count = %d, want 2 after idempotent runs", n)
	}
	if _, err := db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, user_id, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES ('z', 'tenant-a', 'z@a.com', 'uB', 'tok-z', 'api', '2020-01-01', '2020-01-01')`); err == nil {
		t.Error("cross-tenant link allowed after idempotent runs, want rejection")
	}
}

// TestMigrateContactsUserIDFK_PreservesAttributes: the table rebuild must keep
// the attributes column and its data, or every contact read fails afterwards.
func TestMigrateContactsUserIDFK_PreservesAttributes(t *testing.T) {
	db := preMigrationContactsDB(t)
	if _, err := db.Exec(`ALTER TABLE contacts ADD COLUMN attributes TEXT NOT NULL DEFAULT '{}'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE contacts SET attributes = '{"score":"9"}' WHERE id = 'cA'`); err != nil {
		t.Fatal(err)
	}

	if err := MigrateContactsUserIDFK(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	c, err := NewStore(db).ForTenant("tenant-a").GetContactByID("cA")
	if err != nil {
		t.Fatalf("read after rebuild: %v", err)
	}
	if c.Attributes["score"] != "9" {
		t.Errorf("attributes after rebuild = %#v, want score=9", c.Attributes)
	}
}
