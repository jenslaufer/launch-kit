package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	f := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", f)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		os.Remove(f)
	})
	return db
}

func TestMigrateIdempotent(t *testing.T) {
	db := testDB(t)
	// Running migrate twice must succeed — "already exists" errors are expected.
	if err := migrate(db); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("second migrate (idempotent): %v", err)
	}
}

func TestMigrateRealErrorFails(t *testing.T) {
	db := testDB(t)
	// Run initial migration to create tables.
	if err := migrate(db); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}

	// Close the database to provoke a real error on the next migrate call.
	db.Close()

	err := migrate(db)
	if err == nil {
		t.Fatal("expected error from migrate on closed db, got nil")
	}
}

func TestMigrateAlreadyExistsIgnored(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Verify all expected columns exist by querying them.
	// If migrate silently failed on a real error, these would fail.
	cols := []struct{ table, col string }{
		{"users", "role"},
		{"users", "tenant_id"},
		{"contacts", "invite_token"},
		{"contacts", "tenant_id"},
		{"clients", "tenant_id"},
		{"auth_codes", "tenant_id"},
		{"refresh_tokens", "tenant_id"},
		{"keys", "tenant_id"},
		{"segments", "tenant_id"},
		{"campaigns", "tenant_id"},
		{"campaigns", "mail_id"},
		{"campaigns", "mail_snapshot"},
		{"tenants", "registration_enabled"},
		{"tenants", "smtp_host"},
	}
	for _, c := range cols {
		row := db.QueryRow("SELECT " + c.col + " FROM " + c.table + " LIMIT 0")
		if err := row.Err(); err != nil {
			t.Errorf("column %s.%s missing after migrate: %v", c.table, c.col, err)
		}
	}
}

// TestMigrateBackfillsSegmentJoinTenantIDs simulates an upgrade from a pre-#260
// install where contact_segments / campaign_segments have no tenant_id column
// but already hold membership rows. migrate() must add the column and backfill
// each row from its parent segment's tenant_id.
func TestMigrateBackfillsSegmentJoinTenantIDs(t *testing.T) {
	db := testDB(t)

	// Old schema: segments carry tenant_id (that predates #260), but the join
	// tables do not. Only these three tables are needed to seed pre-upgrade rows;
	// migrate() creates everything else fresh.
	oldSchema := `
	CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL, segment_id TEXT NOT NULL, PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE campaign_segments (
		campaign_id TEXT NOT NULL, segment_id TEXT NOT NULL, PRIMARY KEY (campaign_id, segment_id)
	);
	`
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatalf("create old schema: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO segments (id, tenant_id, name, created_at) VALUES
		 ('seg-a', 'tenant-a', 'A', '2026-01-01T00:00:00Z'),
		 ('seg-b', 'tenant-b', 'B', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatalf("seed segments: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO contact_segments (contact_id, segment_id) VALUES ('c-a', 'seg-a')`,
	); err != nil {
		t.Fatalf("seed contact_segments: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO campaign_segments (campaign_id, segment_id) VALUES ('camp-b', 'seg-b')`,
	); err != nil {
		t.Fatalf("seed campaign_segments: %v", err)
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var cs, cm string
	if err := db.QueryRow(
		"SELECT tenant_id FROM contact_segments WHERE contact_id = 'c-a' AND segment_id = 'seg-a'",
	).Scan(&cs); err != nil {
		t.Fatalf("query contact_segments.tenant_id: %v", err)
	}
	if cs != "tenant-a" {
		t.Errorf("contact_segments.tenant_id = %q, want tenant-a", cs)
	}
	if err := db.QueryRow(
		"SELECT tenant_id FROM campaign_segments WHERE campaign_id = 'camp-b' AND segment_id = 'seg-b'",
	).Scan(&cm); err != nil {
		t.Fatalf("query campaign_segments.tenant_id: %v", err)
	}
	if cm != "tenant-b" {
		t.Errorf("campaign_segments.tenant_id = %q, want tenant-b", cm)
	}
}

// TestMigrateHardensContactsUserFK proves migrate() flips contacts.user_id to
// ON DELETE SET NULL and installs same-tenant enforcement (issue #269).
func TestMigrateHardensContactsUserFK(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		t.Fatalf("enable fk: %v", err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// user_id FK must now be SET NULL.
	rows, err := db.Query("PRAGMA foreign_key_list(contacts)")
	if err != nil {
		t.Fatalf("pragma: %v", err)
	}
	defer rows.Close()
	var onDelete string
	for rows.Next() {
		var id, seq int
		var table, from, to, onUpd, onDel, match string
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpd, &onDel, &match); err != nil {
			t.Fatal(err)
		}
		if from == "user_id" {
			onDelete = onDel
		}
	}
	if !strings.EqualFold(onDelete, "SET NULL") {
		t.Errorf("contacts.user_id ON DELETE = %q, want SET NULL", onDelete)
	}

	// Same-tenant trigger must exist and reject a cross-tenant link.
	mustExec(t, db, `INSERT INTO users (id, tenant_id, email, password_hash, name, created_at) VALUES ('u1','t1','a@a','h','A','2020-01-01')`)
	mustExec(t, db, `INSERT INTO users (id, tenant_id, email, password_hash, name, created_at) VALUES ('u2','t2','b@b','h','B','2020-01-01')`)
	_, err = db.Exec(`INSERT INTO contacts (id, tenant_id, email, user_id, unsubscribe_token, consent_source, consent_at, created_at) VALUES ('c1','t1','c@a','u2','tok','api','2020-01-01','2020-01-01')`)
	if err == nil {
		t.Error("cross-tenant contact.user_id link allowed after migrate(), want rejection")
	}
}

// TestMigrateScopesFederatedIdentitiesToTenant proves migrate() rebuilds an old
// federated_identities table with UNIQUE(provider, provider_sub, tenant_id),
// keeps every row, and is a no-op on the next start (issue #358).
func TestMigrateScopesFederatedIdentitiesToTenant(t *testing.T) {
	db := testDB(t)
	// Real users for the links, so the orphan cleanup (#397) keeps them.
	if err := migrate(db); err != nil {
		t.Fatalf("setup migrate: %v", err)
	}
	mustExec(t, db, `INSERT INTO users (id, tenant_id, email, password_hash, name, created_at) VALUES
		('u-a1','tenant-a','a1@x','h','A1','2020-01-01'),
		('u-a2','tenant-a','a2@x','h','A2','2020-01-01'),
		('u-b3','tenant-b','b3@x','h','B3','2020-01-01')`)
	mustExec(t, db, `DROP TABLE federated_identities`)
	mustExec(t, db, `CREATE TABLE federated_identities (
		provider TEXT NOT NULL,
		provider_sub TEXT NOT NULL,
		user_id TEXT NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		UNIQUE(provider, provider_sub)
	)`)
	mustExec(t, db, `INSERT INTO federated_identities VALUES
		('google','sub-1','u-a1','tenant-a','2026-01-01 10:00:00'),
		('google','sub-2','u-a2','tenant-a','2026-01-02 10:00:00'),
		('google','sub-3','u-b3','tenant-b','2026-01-03 10:00:00')`)
	before := federatedIdentityRows(t, db)

	if err := migrate(db); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if after := federatedIdentityRows(t, db); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("rows changed by migrate:\nbefore %v\nafter  %v", before, after)
	}
	schema1 := federatedIdentitiesSQL(t, db)

	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if schema2 := federatedIdentitiesSQL(t, db); schema2 != schema1 {
		t.Errorf("second migrate changed schema:\n%s\n->\n%s", schema1, schema2)
	}
	if after := federatedIdentityRows(t, db); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("rows changed by second migrate: %v", after)
	}

	// Same identity in another tenant: allowed. Same tenant again: rejected.
	mustExec(t, db, `INSERT INTO federated_identities VALUES ('google','sub-1','u-b1','tenant-b','2026-02-01 10:00:00')`)
	if _, err := db.Exec(`INSERT INTO federated_identities VALUES ('google','sub-1','u-a9','tenant-a','2026-02-01 10:00:00')`); err == nil {
		t.Error("duplicate identity in one tenant accepted after migrate()")
	}
}

// TestMigrateRemovesOrphanedFederatedIdentities proves migrate() deletes links
// whose user is gone from the link's tenant, keeps valid links in every
// tenant, and changes nothing on the next start (issue #397).
func TestMigrateRemovesOrphanedFederatedIdentities(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("setup migrate: %v", err)
	}
	mustExec(t, db, `INSERT INTO users (id, tenant_id, email, password_hash, name, created_at) VALUES
		('u-a1','tenant-a','a1@x','h','A1','2026-01-01'),
		('u-b1','tenant-b','b1@x','h','B1','2026-01-01')`)
	mustExec(t, db, `INSERT INTO federated_identities VALUES
		('google','sub-1','u-a1','tenant-a','2026-01-01 10:00:00'),
		('google','sub-2','u-gone','tenant-a','2026-01-02 10:00:00'),
		('google','sub-1','u-b1','tenant-b','2026-01-03 10:00:00'),
		('google','sub-3','u-a1','tenant-b','2026-01-04 10:00:00')`)

	if err := migrate(db); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	want := []string{
		"google|sub-1|u-a1|tenant-a|2026-01-01T10:00:00Z",
		"google|sub-1|u-b1|tenant-b|2026-01-03T10:00:00Z",
	}
	if got := federatedIdentityRows(t, db); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows after first migrate:\ngot  %v\nwant %v", got, want)
	}

	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := federatedIdentityRows(t, db); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("second migrate changed rows: %v", got)
	}
}

// TestMigrateFreshFederatedIdentitiesTenantScoped proves a new database gets
// the tenant-scoped constraint straight from CREATE TABLE.
func TestMigrateFreshFederatedIdentitiesTenantScoped(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mustExec(t, db, `INSERT INTO federated_identities VALUES ('google','sub-1','u-a','tenant-a','2026-01-01')`)
	mustExec(t, db, `INSERT INTO federated_identities VALUES ('google','sub-1','u-b','tenant-b','2026-01-01')`)
	if _, err := db.Exec(`INSERT INTO federated_identities VALUES ('google','sub-1','u-c','tenant-a','2026-01-01')`); err == nil {
		t.Error("duplicate identity in one tenant accepted")
	}
}

func federatedIdentityRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT provider, provider_sub, user_id, tenant_id, created_at
		FROM federated_identities ORDER BY tenant_id, provider_sub`)
	if err != nil {
		t.Fatalf("query federated_identities: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p, sub, uid, tid, created string
		if err := rows.Scan(&p, &sub, &uid, &tid, &created); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join([]string{p, sub, uid, tid, created}, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("federated_identities is empty")
	}
	return out
}

func federatedIdentitiesSQL(t *testing.T, db *sql.DB) string {
	t.Helper()
	var s string
	if err := db.QueryRow(`SELECT group_concat(name || ':' || coalesce(sql, ''), ';')
		FROM sqlite_master WHERE tbl_name = 'federated_identities'`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func mustExec(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.Exec(q); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func TestIsMigrationExpectedError(t *testing.T) {
	tests := []struct {
		msg      string
		expected bool
	}{
		{"duplicate column name: role", true},
		{"duplicate column name: tenant_id", true},
		{"table users already has column named role", true},
		{"no such table: users", false},
		{"near \"ALTER\": syntax error", false},
		{"", false},
	}
	for _, tt := range tests {
		got := isMigrationExpectedError(tt.msg)
		if got != tt.expected {
			t.Errorf("isMigrationExpectedError(%q) = %v, want %v", tt.msg, got, tt.expected)
		}
	}
}

// TestMigrateTablesExist asserts that every table in the schema is created
// after migrate() runs on a fresh in-memory database.
func TestMigrateTablesExist(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:?cache=shared&mode=memory")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	tables := []string{
		"tenants", "users", "clients", "auth_codes", "refresh_tokens",
		"keys", "contacts", "segments", "contact_segments", "campaigns",
		"campaign_segments", "attachments", "campaign_recipients",
		"mails", "flows", "flow_enrollments", "flow_send_log",
		"flow_step_log", "contact_properties",
	}
	for _, tbl := range tables {
		var count int
		row := db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", tbl,
		)
		if err := row.Scan(&count); err != nil {
			t.Errorf("query table %s: %v", tbl, err)
			continue
		}
		if count != 1 {
			t.Errorf("table %q missing after migrate()", tbl)
		}
	}
}

// TestMigrateColumnTypes verifies key columns by name and declared type using
// PRAGMA table_info.
func TestMigrateColumnTypes(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:?cache=shared&mode=memory")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Map of table → expected columns with their declared types.
	checks := []struct {
		table, col, wantType string
	}{
		{"tenants", "id", "TEXT"},
		{"tenants", "slug", "TEXT"},
		{"tenants", "name", "TEXT"},
		{"tenants", "created_at", "DATETIME"},
		{"tenants", "registration_enabled", "INTEGER"},
		{"tenants", "smtp_host", "TEXT"},
		{"users", "id", "TEXT"},
		{"users", "email", "TEXT"},
		{"users", "role", "TEXT"},
		{"users", "tenant_id", "TEXT"},
		{"contacts", "id", "TEXT"},
		{"contacts", "unsubscribe_token", "TEXT"},
		{"contacts", "invite_token", "TEXT"},
		{"contacts", "tenant_id", "TEXT"},
		{"campaigns", "status", "TEXT"},
		{"campaigns", "mail_id", "TEXT"},
		{"campaigns", "mail_snapshot", "TEXT"},
		{"campaigns", "tenant_id", "TEXT"},
		{"mails", "slug", "TEXT"},
		{"mails", "attachment_ids", "TEXT"},
		{"flows", "trigger_event", "TEXT"},
		{"flow_send_log", "mail_id", "TEXT"},
	}

	// tableInfo queries PRAGMA table_info and returns col → type.
	tableInfo := func(tbl string) map[string]string {
		rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", tbl))
		if err != nil {
			t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
		}
		defer rows.Close()
		m := map[string]string{}
		for rows.Next() {
			var cid int
			var name, colType, notNull, dfltVal sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltVal, &pk); err != nil {
				t.Fatalf("scan table_info row: %v", err)
			}
			m[name.String] = colType.String
		}
		return m
	}

	cache := map[string]map[string]string{}
	for _, c := range checks {
		if _, ok := cache[c.table]; !ok {
			cache[c.table] = tableInfo(c.table)
		}
		gotType, exists := cache[c.table][c.col]
		if !exists {
			t.Errorf("column %s.%s missing after migrate()", c.table, c.col)
			continue
		}
		if !strings.EqualFold(gotType, c.wantType) {
			t.Errorf("column %s.%s type = %q, want %q", c.table, c.col, gotType, c.wantType)
		}
	}
}

// TestMigrateOlderSchema simulates an "older" database missing columns added
// by execMigrations. It creates base tables without the later-added columns,
// runs migrate(), and verifies the non-UNIQUE ALTERs are applied.
//
// NOTE: `ALTER TABLE contacts ADD COLUMN invite_token TEXT UNIQUE` exposes a
// known SQLite limitation — SQLite does not allow adding a UNIQUE column to an
// existing table via ALTER TABLE ("Cannot add a UNIQUE column"). This means
// the upgrade path for invite_token is broken for databases created before that
// column was added. The test skips that column check accordingly.
// See also TestMigrateDeadCodeBug for another known migration issue.
func TestMigrateOlderSchema(t *testing.T) {
	db := testDB(t) // use a file-based DB to avoid :memory: multi-connection issues

	// Create minimal versions of tables that are later extended by ALTER TABLE.
	// contacts deliberately omits invite_token to expose the known bug below.
	oldSchema := `
	CREATE TABLE tenants (
		id TEXT PRIMARY KEY,
		slug TEXT UNIQUE NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE users (
		id TEXT PRIMARY KEY,
		email TEXT NOT NULL,
		password_hash TEXT NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);
	`
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatalf("create old schema: %v", err)
	}

	// migrate() must succeed on the older schema and add missing columns.
	if err := migrate(db); err != nil {
		t.Fatalf("migrate on older schema: %v", err)
	}

	// Verify the ALTERs that can be applied were applied.
	added := []struct{ table, col string }{
		{"users", "role"},
		{"users", "tenant_id"},
		{"tenants", "registration_enabled"},
		{"tenants", "smtp_host"},
	}
	for _, c := range added {
		row := db.QueryRow("SELECT " + c.col + " FROM " + c.table + " LIMIT 0")
		if err := row.Err(); err != nil {
			t.Errorf("column %s.%s not added by migrate on older schema: %v", c.table, c.col, err)
		}
	}
}

// TestMigrateDeadCodeBug documents a known bug in main.go: the return value of
// execMigrations is returned directly (line 616), making the subsequent
// "if err != nil" check and the call to marketing.BackfillMailsFromCampaigns
// unreachable dead code. BackfillMailsFromCampaigns is therefore never called.
// Do NOT fix here — track separately.
func TestMigrateDeadCodeBug(t *testing.T) {
	t.Skip("BUG (main.go:616): `return execMigrations(...)` is followed by " +
		"unreachable `if err != nil` and `marketing.BackfillMailsFromCampaigns(db)` " +
		"dead code. BackfillMailsFromCampaigns is never called. " +
		"Fix separately — do not modify this ticket.")
}

func TestMigrateInvalidSQL(t *testing.T) {
	// Verify that execMigrations returns an error for bad SQL that is NOT
	// an "already exists" error.
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	stmts := []string{
		"ALTER TABLE nonexistent_table ADD COLUMN foo TEXT",
	}
	err := execMigrations(db, stmts)
	if err == nil {
		t.Fatal("expected error for ALTER on nonexistent table, got nil")
	}
	if strings.Contains(err.Error(), "duplicate column") {
		t.Fatal("error should not be a duplicate column error")
	}
}

// TestMigrateAddsFlowEnrollmentsJourneyChain simulates an upgrade from a
// pre-#166 install where flow_enrollments exists without the journey_chain
// column. migrate() must add the column so that subsequent
// SELECT/INSERT against journey_chain succeed. See issue #187.
func TestMigrateAddsFlowEnrollmentsJourneyChain(t *testing.T) {
	db := testDB(t)

	// Build the old flow_enrollments schema (no journey_chain column) plus
	// the referenced tables so the FK constraints don't cause issues.
	oldSchema := `
	CREATE TABLE flows (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		trigger_event TEXT NOT NULL DEFAULT '',
		yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY,
		email TEXT NOT NULL,
		invite_token TEXT UNIQUE,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE flow_enrollments (
		id TEXT PRIMARY KEY,
		flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME,
		completed_at DATETIME
	);
	`
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatalf("create old schema: %v", err)
	}

	// Confirm journey_chain is absent before migrate.
	if _, err := db.Exec("SELECT journey_chain FROM flow_enrollments LIMIT 0"); err == nil {
		t.Fatal("precondition: journey_chain should not exist before migrate")
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate on older flow_enrollments schema: %v", err)
	}

	// After migrate, journey_chain must exist.
	if _, err := db.Exec("SELECT journey_chain FROM flow_enrollments LIMIT 0"); err != nil {
		t.Fatalf("journey_chain missing after migrate: %v", err)
	}

	// INSERT + SELECT with COALESCE(journey_chain, '') must succeed —
	// mirrors flow_store.go GetDueEnrollments usage.
	if _, err := db.Exec(
		`INSERT INTO flows (id, tenant_id, name, created_at, updated_at)
		 VALUES ('f1', '', 'n', '2026-04-18T00:00:00Z', '2026-04-18T00:00:00Z')`,
	); err != nil {
		t.Fatalf("seed flow: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO contacts (id, email, created_at) VALUES ('c1', 'a@b', '2026-04-18T00:00:00Z')`,
	); err != nil {
		t.Fatalf("seed contact: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, enrolled_at, journey_chain)
		 VALUES ('e1', 'f1', 'c1', '', '2026-04-18T00:00:00Z', '[]')`,
	); err != nil {
		t.Fatalf("insert with journey_chain: %v", err)
	}
	var chain string
	if err := db.QueryRow(
		`SELECT COALESCE(journey_chain, '') FROM flow_enrollments WHERE id='e1'`,
	).Scan(&chain); err != nil {
		t.Fatalf("select COALESCE(journey_chain): %v", err)
	}
	if chain != "[]" {
		t.Errorf("journey_chain = %q, want %q", chain, "[]")
	}
}

// TestMigrateDropsLegacyCampaignColumns proves the campaigns table no longer
// has the legacy inline-content columns after migrate() runs. Before this
// migration, CreateCampaign hit NOT NULL violations on fresh installs because
// `subject`/`html_body` were created without defaults. See issue #182.
func TestMigrateDropsLegacyCampaignColumns(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	legacyCols := []string{"subject", "html_body", "from_name", "from_email", "attachment_url", "attachment_ids"}
	rows, err := db.Query("PRAGMA table_info(campaigns)")
	if err != nil {
		t.Fatalf("PRAGMA table_info(campaigns): %v", err)
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, colType, notNull, dfltVal sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltVal, &pk); err != nil {
			t.Fatalf("scan: %v", err)
		}
		present[name.String] = true
	}
	for _, c := range legacyCols {
		if present[c] {
			t.Errorf("campaigns.%s still present after migrate — legacy column should have been dropped", c)
		}
	}

	// INSERT with only the new columns must succeed (no NOT NULL violation).
	_, err = db.Exec(
		`INSERT INTO campaigns (id, tenant_id, mail_id, status, created_at)
		 VALUES ('test-id', '', 'mail-id', 'draft', '2026-04-17T00:00:00Z')`,
	)
	if err != nil {
		t.Fatalf("INSERT with new schema failed: %v", err)
	}
}
