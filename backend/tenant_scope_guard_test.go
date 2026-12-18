package main

// tenant_scope_guard_test.go is the authoritative drift guard for
// tenant.TenantScopedTables. Unlike the old guard (which introspected a
// hand-duplicated CREATE TABLE string), this one builds the REAL production
// schema via migrate()+audit.NewLog() and asserts the deletion list covers every
// tenant_id-bearing table. A tenant-scoped table added only to the production
// migration is therefore caught automatically — the list cannot silently drift.

import (
	"database/sql"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenant"

	_ "modernc.org/sqlite"
)

// tenantIDTables returns every non-internal table in db that carries a
// tenant_id column.
func tenantIDTables(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query(`
		SELECT m.name FROM sqlite_master m
		WHERE m.type = 'table'
		  AND m.name NOT LIKE 'sqlite_%'
		  AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) p WHERE p.name = 'tenant_id')
		ORDER BY m.name`)
	if err != nil {
		t.Fatalf("introspect schema: %v", err)
	}
	defer rows.Close()

	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tables
}

// productionSchemaDB builds the full production table set the way the app boots:
// migrate() plus audit.NewLog() (audit_logs is created by the audit package, not
// migrate()).
func productionSchemaDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := audit.NewLog(db); err != nil {
		t.Fatalf("audit.NewLog: %v", err)
	}
	return db
}

// TestTenantScopedTables_CoverProductionSchema is the drift guard: every
// tenant_id-bearing table in the production schema must be purged on tenant
// delete, and every listed table must actually exist and carry tenant_id.
func TestTenantScopedTables_CoverProductionSchema(t *testing.T) {
	db := productionSchemaDB(t)

	schemaTables := tenantIDTables(t, db)
	if len(schemaTables) == 0 {
		t.Fatal("introspection found no tenant_id tables — schema build is broken")
	}
	// audit_logs is the table #251 added to the purge scope; its presence proves
	// the guard now sees the audit package's table, which the old hand-duplicated
	// schema never did.
	if !schemaTables["audit_logs"] {
		t.Fatal("production schema is missing audit_logs — audit.NewLog() must run in the guard")
	}

	covered := map[string]bool{}
	for _, tbl := range tenant.TenantScopedTables {
		covered[tbl] = true
	}

	for tbl := range schemaTables {
		if !covered[tbl] {
			t.Errorf("table %q has a tenant_id column but is NOT in tenant.TenantScopedTables — tenant.Delete would leak its rows", tbl)
		}
	}
	for _, tbl := range tenant.TenantScopedTables {
		if !schemaTables[tbl] {
			t.Errorf("TenantScopedTables lists %q, which has no tenant_id column in the production schema", tbl)
		}
	}
}

// TestTenantScopedTables_GuardCatchesDrift proves the guard actually fails when a
// tenant-scoped table is added to the production schema but not to
// TenantScopedTables. It adds a throwaway tenant_id table to the built schema and
// asserts the same coverage check the guard uses flags it as uncovered.
func TestTenantScopedTables_GuardCatchesDrift(t *testing.T) {
	db := productionSchemaDB(t)

	if _, err := db.Exec(
		`CREATE TABLE throwaway_scoped (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '')`,
	); err != nil {
		t.Fatalf("create throwaway table: %v", err)
	}

	schemaTables := tenantIDTables(t, db)
	if !schemaTables["throwaway_scoped"] {
		t.Fatal("introspection did not see the throwaway tenant-scoped table")
	}

	covered := map[string]bool{}
	for _, tbl := range tenant.TenantScopedTables {
		covered[tbl] = true
	}

	// The guard's core assertion: an introspected tenant_id table missing from the
	// list is drift. The throwaway table must trip exactly that condition.
	uncovered := []string{}
	for tbl := range schemaTables {
		if !covered[tbl] {
			uncovered = append(uncovered, tbl)
		}
	}
	if len(uncovered) != 1 || uncovered[0] != "throwaway_scoped" {
		t.Fatalf("guard did not flag exactly the throwaway table as drift; uncovered = %v", uncovered)
	}
}
