package marketing

import (
	"database/sql"
	"testing"
)

// #260: contact_segments and campaign_segments carry no tenant scope, so a
// tenant could reference another tenant's segment/contact rows. These tests
// pin the tenant-scoped membership + campaign-attach behaviour.

func countContactSegment(t *testing.T, db *sql.DB, contactID, segmentID string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(
		"SELECT COUNT(*) FROM contact_segments WHERE contact_id = ? AND segment_id = ?",
		contactID, segmentID,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// AddContactToSegment must reject a segment owned by another tenant and must not
// create a membership row.
func TestAddContactToSegment_CrossTenantSegmentRejected(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")

	segB, _ := storeB.CreateSegment("B-seg", "")
	contactA, _ := storeA.CreateContact("a@example.com", "A", "api")

	if err := storeA.AddContactToSegment(contactA.ID, segB.ID); err == nil {
		t.Error("expected error adding contact to another tenant's segment")
	}
	if n := countContactSegment(t, db, contactA.ID, segB.ID); n != 0 {
		t.Errorf("cross-tenant membership row created (%d rows)", n)
	}
}

// AddContactToSegment must reject a contact owned by another tenant.
func TestAddContactToSegment_CrossTenantContactRejected(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")

	segA, _ := storeA.CreateSegment("A-seg", "")
	contactB, _ := storeB.CreateContact("b@example.com", "B", "api")

	if err := storeA.AddContactToSegment(contactB.ID, segA.ID); err == nil {
		t.Error("expected error adding another tenant's contact to own segment")
	}
	if n := countContactSegment(t, db, contactB.ID, segA.ID); n != 0 {
		t.Errorf("cross-tenant membership row created (%d rows)", n)
	}
}

// Same-tenant membership still works and stamps the tenant_id column.
func TestAddContactToSegment_SameTenantWritesTenantID(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")

	segA, _ := storeA.CreateSegment("A-seg", "")
	contactA, _ := storeA.CreateContact("a@example.com", "A", "api")

	if err := storeA.AddContactToSegment(contactA.ID, segA.ID); err != nil {
		t.Fatalf("same-tenant AddContactToSegment failed: %v", err)
	}

	var tid string
	if err := db.QueryRow(
		"SELECT tenant_id FROM contact_segments WHERE contact_id = ? AND segment_id = ?",
		contactA.ID, segA.ID,
	).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if tid != "tenant-a" {
		t.Errorf("contact_segments.tenant_id = %q, want tenant-a", tid)
	}

	// And the contact shows up in the segment for its own tenant.
	contacts, _ := storeA.GetSegmentContacts(segA.ID)
	if len(contacts) != 1 {
		t.Errorf("expected 1 contact in segment, got %d", len(contacts))
	}
}

// RemoveContactFromSegment must be scoped by tenant: tenant B cannot delete a
// membership owned by tenant A.
func TestRemoveContactFromSegment_CrossTenantNoEffect(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")

	segA, _ := storeA.CreateSegment("A-seg", "")
	contactA, _ := storeA.CreateContact("a@example.com", "A", "api")
	if err := storeA.AddContactToSegment(contactA.ID, segA.ID); err != nil {
		t.Fatal(err)
	}

	// tenant-b attempts to remove tenant-a's membership — must not affect the row.
	_ = storeB.RemoveContactFromSegment(contactA.ID, segA.ID)

	if n := countContactSegment(t, db, contactA.ID, segA.ID); n != 1 {
		t.Errorf("cross-tenant RemoveContactFromSegment deleted the membership (rows=%d)", n)
	}

	// The owner can still remove it.
	if err := storeA.RemoveContactFromSegment(contactA.ID, segA.ID); err != nil {
		t.Errorf("owner RemoveContactFromSegment failed: %v", err)
	}
}

// CreateCampaign must reject a referenced segment owned by another tenant, and
// must not create the campaign (transaction rolled back).
func TestCreateCampaign_CrossTenantSegmentRejected(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")

	segB, _ := storeB.CreateSegment("B-seg", "")
	mailA, _ := storeA.CreateMail("a-mail", "Subj", "<p>hi</p>", "N", "n@example.com", nil)

	if _, err := storeA.CreateCampaign(mailA.ID, []string{segB.ID}); err == nil {
		t.Error("expected error creating campaign referencing another tenant's segment")
	}

	camps, _ := storeA.ListCampaigns()
	if len(camps) != 0 {
		t.Errorf("campaign persisted despite cross-tenant segment (got %d)", len(camps))
	}
}

// CreateCampaign with an own-tenant segment works and stamps tenant_id.
func TestCreateCampaign_SameTenantWritesTenantID(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")

	segA, _ := storeA.CreateSegment("A-seg", "")
	mailA, _ := storeA.CreateMail("a-mail", "Subj", "<p>hi</p>", "N", "n@example.com", nil)

	camp, err := storeA.CreateCampaign(mailA.ID, []string{segA.ID})
	if err != nil {
		t.Fatalf("same-tenant CreateCampaign failed: %v", err)
	}

	var tid string
	if err := db.QueryRow(
		"SELECT tenant_id FROM campaign_segments WHERE campaign_id = ? AND segment_id = ?",
		camp.ID, segA.ID,
	).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if tid != "tenant-a" {
		t.Errorf("campaign_segments.tenant_id = %q, want tenant-a", tid)
	}
}

// UpdateCampaign must reject a cross-tenant segment and leave existing segments
// untouched.
func TestUpdateCampaign_CrossTenantSegmentRejected(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")

	segA, _ := storeA.CreateSegment("A-seg", "")
	segB, _ := storeB.CreateSegment("B-seg", "")
	mailA, _ := storeA.CreateMail("a-mail", "Subj", "<p>hi</p>", "N", "n@example.com", nil)

	camp, err := storeA.CreateCampaign(mailA.ID, []string{segA.ID})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := storeA.UpdateCampaign(camp.ID, []string{segB.ID}); err == nil {
		t.Error("expected error updating campaign with another tenant's segment")
	}

	// The original own-tenant segment must remain attached (update rolled back).
	got, _ := storeA.GetCampaignByID(camp.ID)
	if len(got.SegmentIDs) != 1 || got.SegmentIDs[0] != segA.ID {
		t.Errorf("segments changed after rejected update: %v", got.SegmentIDs)
	}
}
