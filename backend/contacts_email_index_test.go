package main

import (
	"strings"
	"testing"
)

// Lead capture looks contacts up by lower(email); the index keeps that from
// scanning every contact of a tenant, and survives a second migrate.
func TestMigrateIndexesContactsByLowerEmail(t *testing.T) {
	db := testDB(t)
	for i := 0; i < 2; i++ {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query("EXPLAIN QUERY PLAN SELECT id FROM contacts WHERE tenant_id = ? AND lower(email) = lower(?)", "t1", "A@x.de")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if got := strings.Join(plan, "; "); !strings.Contains(got, "idx_contacts_email_lower") {
		t.Errorf("query plan %q does not use idx_contacts_email_lower", got)
	}
}
