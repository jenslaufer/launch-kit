package marketing

import (
	"testing"
)

// #260: BackfillSegmentTenantIDs must stamp pre-existing join rows (tenant_id
// empty) with their parent segment's tenant_id, and be safe to re-run.
func TestBackfillSegmentTenantIDs(t *testing.T) {
	db := newTestDB(t)

	// Seed segments owned by two tenants plus a contact and a campaign, then
	// insert join rows the OLD way (tenant_id left at its '' default).
	if _, err := db.Exec(
		`INSERT INTO segments (id, tenant_id, name, created_at) VALUES
		 ('seg-a', 'tenant-a', 'A', '2026-01-01T00:00:00Z'),
		 ('seg-b', 'tenant-b', 'B', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, unsubscribe_token, consent_source, consent_at, created_at)
		 VALUES ('c-a', 'tenant-a', 'a@x', 'tok-a', 'api', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO campaigns (id, tenant_id, status, created_at)
		 VALUES ('camp-b', 'tenant-b', 'draft', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO contact_segments (contact_id, segment_id, tenant_id) VALUES ('c-a', 'seg-a', '')`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO campaign_segments (campaign_id, segment_id, tenant_id) VALUES ('camp-b', 'seg-b', '')`,
	); err != nil {
		t.Fatal(err)
	}

	// Run twice to prove idempotency.
	for i := 0; i < 2; i++ {
		if err := BackfillSegmentTenantIDs(db); err != nil {
			t.Fatalf("backfill run %d: %v", i, err)
		}
	}

	var cs, cm string
	if err := db.QueryRow(
		"SELECT tenant_id FROM contact_segments WHERE contact_id = 'c-a' AND segment_id = 'seg-a'",
	).Scan(&cs); err != nil {
		t.Fatal(err)
	}
	if cs != "tenant-a" {
		t.Errorf("contact_segments.tenant_id = %q, want tenant-a", cs)
	}
	if err := db.QueryRow(
		"SELECT tenant_id FROM campaign_segments WHERE campaign_id = 'camp-b' AND segment_id = 'seg-b'",
	).Scan(&cm); err != nil {
		t.Fatal(err)
	}
	if cm != "tenant-b" {
		t.Errorf("campaign_segments.tenant_id = %q, want tenant-b", cm)
	}
}
