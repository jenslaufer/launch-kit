package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// TestForeignKeysEnforcedAcrossConnections proves the openDB fix for
// requirement #6: foreign keys are enforced on EVERY pooled connection, not just
// the one that happened to run `PRAGMA foreign_keys=ON`. It inserts data on one
// connection and deletes the parent row on a SECOND, independent connection —
// the ON DELETE CASCADE must still fire. With the old db.Exec-based pragma the
// cascade would silently not fire on the second connection.
func TestForeignKeysEnforcedAcrossConnections(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fk.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	// Grab two distinct underlying connections from the pool.
	conn1, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn1: %v", err)
	}
	defer conn1.Close()
	conn2, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn2: %v", err)
	}
	defer conn2.Close()

	// Both connections must report foreign_keys enabled.
	for i, c := range []*sql.Conn{conn1, conn2} {
		var fk int
		if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatalf("conn%d pragma: %v", i+1, err)
		}
		if fk != 1 {
			t.Fatalf("conn%d foreign_keys = %d, want 1", i+1, fk)
		}
	}

	now := time.Now().UTC()
	const cid, sid = "contact-fk", "segment-fk"

	// Insert contact + segment + link on conn1.
	if _, err := conn1.ExecContext(ctx,
		`INSERT INTO contacts (id, tenant_id, email, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES (?, '', 'fk@example.com', 'tok-fk', 'api', ?, ?)`, cid, now, now); err != nil {
		t.Fatalf("insert contact: %v", err)
	}
	if _, err := conn1.ExecContext(ctx,
		`INSERT INTO segments (id, tenant_id, name, created_at) VALUES (?, '', 'fk-seg', ?)`, sid, now); err != nil {
		t.Fatalf("insert segment: %v", err)
	}
	if _, err := conn1.ExecContext(ctx,
		`INSERT INTO contact_segments (contact_id, segment_id) VALUES (?, ?)`, cid, sid); err != nil {
		t.Fatalf("insert link: %v", err)
	}

	// Delete the contact on conn2 — the cascade must fire here, on a connection
	// that never ran a foreign_keys pragma itself.
	if _, err := conn2.ExecContext(ctx, `DELETE FROM contacts WHERE id = ?`, cid); err != nil {
		t.Fatalf("delete contact on conn2: %v", err)
	}

	var n int
	if err := conn1.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM contact_segments WHERE contact_id = ?`, cid).Scan(&n); err != nil {
		t.Fatalf("count link: %v", err)
	}
	if n != 0 {
		t.Errorf("contact_segments rows = %d, want 0 — ON DELETE CASCADE did not fire across connections", n)
	}
}
