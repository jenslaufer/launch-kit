package marketing

import (
	"database/sql"
	"testing"
)

func newMailTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := newFlowTestDB(t)
	schema := `
	CREATE TABLE IF NOT EXISTS mails (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		slug TEXT NOT NULL,
		subject TEXT NOT NULL,
		html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '',
		from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func newMailTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(newMailTestDB(t))
}

func sp(s string) *string { return &s }

// TestUpdateMail_PartialKeepsOmittedFields pins the merge semantics: a PUT that
// sends only from_email must leave subject/html_body/slug/from_name untouched.
// Fails on the old full-replace UpdateMail, which blanked the omitted fields.
func TestUpdateMail_PartialKeepsOmittedFields(t *testing.T) {
	s := newMailTestStore(t)
	m, _ := s.CreateMail("unterlagen", "Ihre Unterlagen", "<p>Body</p>", "Acme", "old@acme.com", []string{"att-1"})

	updated, err := s.UpdateMail(m.ID, nil, nil, nil, nil, sp("new@acme.com"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.FromEmail != "new@acme.com" {
		t.Errorf("from_email = %q, want new@acme.com", updated.FromEmail)
	}
	if updated.Subject != "Ihre Unterlagen" {
		t.Errorf("subject = %q, want unchanged 'Ihre Unterlagen'", updated.Subject)
	}
	if updated.HTMLBody != "<p>Body</p>" {
		t.Errorf("html_body = %q, want unchanged", updated.HTMLBody)
	}
	if updated.Slug != "unterlagen" {
		t.Errorf("slug = %q, want unchanged 'unterlagen'", updated.Slug)
	}
	if updated.FromName != "Acme" {
		t.Errorf("from_name = %q, want unchanged 'Acme'", updated.FromName)
	}
	if len(updated.AttachmentIDs) != 1 || updated.AttachmentIDs[0] != "att-1" {
		t.Errorf("attachment_ids = %v, want unchanged [att-1]", updated.AttachmentIDs)
	}
}

// TestUpdateMail_ExplicitEmptyClears pins that an explicit "" clears a field,
// while a nil pointer keeps it.
func TestUpdateMail_ExplicitEmptyClears(t *testing.T) {
	s := newMailTestStore(t)
	m, _ := s.CreateMail("clear-me", "Subj", "<p>B</p>", "OldName", "from@acme.com", nil)

	updated, err := s.UpdateMail(m.ID, nil, nil, nil, sp(""), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.FromName != "" {
		t.Errorf("from_name = %q, want cleared (explicit \"\")", updated.FromName)
	}
	if updated.Subject != "Subj" {
		t.Errorf("subject = %q, want unchanged 'Subj'", updated.Subject)
	}
}

func TestCreateMail(t *testing.T) {
	s := newMailTestStore(t)

	m, err := s.CreateMail("welcome-email", "Welcome!", "<p>Hello</p>", "Acme", "hi@acme.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Slug != "welcome-email" {
		t.Errorf("slug = %q, want welcome-email", m.Slug)
	}
	if m.Subject != "Welcome!" {
		t.Errorf("subject = %q", m.Subject)
	}
	if m.HTMLBody != "<p>Hello</p>" {
		t.Errorf("html_body = %q", m.HTMLBody)
	}
	if m.FromName != "Acme" {
		t.Errorf("from_name = %q", m.FromName)
	}
	if m.FromEmail != "hi@acme.com" {
		t.Errorf("from_email = %q", m.FromEmail)
	}
	if m.ID == "" {
		t.Error("id should not be empty")
	}
}

func TestCreateMailSlugUniquenessWithinTenant(t *testing.T) {
	s := newMailTestStore(t)

	_, err := s.CreateMail("welcome", "Sub1", "<p>1</p>", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateMail("welcome", "Sub2", "<p>2</p>", "", "", nil)
	if err == nil {
		t.Error("expected error for duplicate slug within same tenant")
	}
}

func TestCreateMailSlugUniquenessAcrossTenants(t *testing.T) {
	db := newMailTestDB(t)
	s1 := NewStore(db).ForTenant("tenant-a")
	s2 := NewStore(db).ForTenant("tenant-b")

	_, err := s1.CreateMail("welcome", "Sub1", "<p>1</p>", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s2.CreateMail("welcome", "Sub2", "<p>2</p>", "", "", nil)
	if err != nil {
		t.Error("same slug should be allowed in different tenants")
	}
}

func TestGetMailByID(t *testing.T) {
	s := newMailTestStore(t)
	m, _ := s.CreateMail("test-mail", "Test", "<p>Test</p>", "", "", nil)

	got, err := s.GetMailByID(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "test-mail" {
		t.Errorf("slug = %q", got.Slug)
	}
}

func TestGetMailByIDNotFound(t *testing.T) {
	s := newMailTestStore(t)
	_, err := s.GetMailByID("nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent mail")
	}
}

func TestGetMailBySlug(t *testing.T) {
	s := newMailTestStore(t)
	s.CreateMail("welcome-slug", "Welcome", "<p>W</p>", "", "", nil)

	got, err := s.GetMailBySlug("welcome-slug")
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "Welcome" {
		t.Errorf("subject = %q", got.Subject)
	}
}

func TestGetMailBySlugTenantScoped(t *testing.T) {
	db := newMailTestDB(t)
	s1 := NewStore(db).ForTenant("tenant-a")
	s2 := NewStore(db).ForTenant("tenant-b")

	s1.CreateMail("shared-slug", "Tenant A", "<p>A</p>", "", "", nil)
	s2.CreateMail("shared-slug", "Tenant B", "<p>B</p>", "", "", nil)

	got, err := s2.GetMailBySlug("shared-slug")
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "Tenant B" {
		t.Errorf("expected tenant B's mail, got subject = %q", got.Subject)
	}
}

func TestListMails(t *testing.T) {
	s := newMailTestStore(t)
	s.CreateMail("mail-1", "First", "<p>1</p>", "", "", nil)
	s.CreateMail("mail-2", "Second", "<p>2</p>", "", "", nil)

	mails, err := s.ListMails()
	if err != nil {
		t.Fatal(err)
	}
	if len(mails) != 2 {
		t.Fatalf("got %d mails, want 2", len(mails))
	}
}

func TestUpdateMail(t *testing.T) {
	s := newMailTestStore(t)
	m, _ := s.CreateMail("original", "Original", "<p>Old</p>", "", "", nil)

	updated, err := s.UpdateMail(m.ID, sp("updated-slug"), sp("Updated Subject"), sp("<p>New</p>"), sp("NewName"), sp("new@test.com"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Slug != "updated-slug" {
		t.Errorf("slug = %q, want updated-slug", updated.Slug)
	}
	if updated.Subject != "Updated Subject" {
		t.Errorf("subject = %q", updated.Subject)
	}
	if updated.HTMLBody != "<p>New</p>" {
		t.Errorf("html_body = %q", updated.HTMLBody)
	}
}

func TestUpdateMailSlugCollision(t *testing.T) {
	s := newMailTestStore(t)
	s.CreateMail("slug-a", "A", "<p>A</p>", "", "", nil)
	m2, _ := s.CreateMail("slug-b", "B", "<p>B</p>", "", "", nil)

	_, err := s.UpdateMail(m2.ID, sp("slug-a"), sp("B"), sp("<p>B</p>"), sp(""), sp(""), nil)
	if err == nil {
		t.Error("expected error for slug collision on update")
	}
}

func TestDeleteMail(t *testing.T) {
	s := newMailTestStore(t)
	m, _ := s.CreateMail("to-delete", "Del", "<p>Del</p>", "", "", nil)

	err := s.DeleteMail(m.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.GetMailByID(m.ID)
	if err == nil {
		t.Error("expected mail to be deleted")
	}
}

func TestDeleteMailNotFound(t *testing.T) {
	s := newMailTestStore(t)
	err := s.DeleteMail("nonexistent")
	if err == nil {
		t.Error("expected error deleting nonexistent mail")
	}
}

func TestCreateMailWithAttachmentIDs(t *testing.T) {
	s := newMailTestStore(t)
	m, err := s.CreateMail("with-att", "Subject", "<p>Body</p>", "", "", []string{"att-1", "att-2"})
	if err != nil {
		t.Fatal(err)
	}

	got, _ := s.GetMailByID(m.ID)
	if len(got.AttachmentIDs) != 2 {
		t.Fatalf("attachment_ids = %v, want 2 items", got.AttachmentIDs)
	}
	if got.AttachmentIDs[0] != "att-1" || got.AttachmentIDs[1] != "att-2" {
		t.Errorf("attachment_ids = %v", got.AttachmentIDs)
	}
}
