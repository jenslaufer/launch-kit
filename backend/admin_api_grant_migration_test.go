package main

import (
	"testing"
	"time"
)

// clients.can_use_admin_api: confidential clients that exist when the column
// arrives keep their service tokens' admin access; public clients and
// clients created afterwards start without it.

func TestMigrateGrantsAdminAPIToExistingConfidentialClients(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ALTER TABLE clients DROP COLUMN can_use_admin_api"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, c := range []struct {
		id     string
		public int
	}{{"m2m", 0}, {"spa", 1}} {
		if _, err := db.Exec("INSERT INTO clients (id, tenant_id, secret_hash, name, redirect_uris, created_at, public) VALUES (?, 't1', 'h', ?, '[]', ?, ?)", c.id, c.id, now, c.public); err != nil {
			t.Fatal(err)
		}
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	grant := func(id string) bool {
		var v bool
		if err := db.QueryRow("SELECT can_use_admin_api FROM clients WHERE id = ?", id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if !grant("m2m") {
		t.Error("existing confidential client lost admin API access")
	}
	if grant("spa") {
		t.Error("public client got the grant")
	}

	// A later start must not grant clients created in between.
	if _, err := db.Exec("INSERT INTO clients (id, tenant_id, secret_hash, name, redirect_uris, created_at) VALUES ('new', 't1', 'h', 'new', '[]', ?)", now); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	if grant("new") {
		t.Error("client created after the migration got the grant on restart")
	}
}
