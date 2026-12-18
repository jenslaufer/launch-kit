package marketing

import (
	"database/sql"
	"testing"
	"time"
)

func newFlowTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(newFlowTestDB(t))
}

func newFlowTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := newTestDB(t)
	// Add flow tables
	schema := `
	CREATE TABLE IF NOT EXISTS flows (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT,
		yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS flow_enrollments (
		id TEXT PRIMARY KEY,
		flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME,
		completed_at DATETIME,
		journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME
	);
	CREATE TABLE IF NOT EXISTS flow_send_log (
		id TEXT PRIMARY KEY,
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		campaign_id TEXT,
		mail_id TEXT,
		sent_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS flow_step_log (
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (enrollment_id, step_index)
	);
	CREATE TABLE IF NOT EXISTS flow_webhook_log (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		at DATETIME NOT NULL
	);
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
	CREATE TABLE IF NOT EXISTS contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		team TEXT NOT NULL,
		message TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestFlowCRUD(t *testing.T) {
	s := newFlowTestStore(t)

	// Create
	f, err := s.CreateFlow("welcome", "Welcome flow", "segment_added:newsletter", nil, "flow: welcome\n", "draft")
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "welcome" {
		t.Errorf("name = %q", f.Name)
	}
	if f.Status != "draft" {
		t.Errorf("status = %q", f.Status)
	}

	// Get
	got, err := s.GetFlowByID(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "welcome" {
		t.Errorf("get: name = %q", got.Name)
	}

	// List
	list, err := s.ListFlows()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list: got %d, want 1", len(list))
	}

	// Update
	updated, err := s.UpdateFlow(f.ID, "welcome-v2", "Updated", "segment_added:vip", nil, "flow: welcome-v2\n", "draft")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "welcome-v2" {
		t.Errorf("update: name = %q", updated.Name)
	}

	// Delete
	if err := s.DeleteFlow(f.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListFlows()
	if len(list) != 0 {
		t.Errorf("after delete: got %d", len(list))
	}
}

func TestFlowDeleteActiveBlocked(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "draft")
	s.SetFlowStatus(f.ID, "active")

	err := s.DeleteFlow(f.ID)
	if err == nil {
		t.Error("expected error deleting active flow")
	}
}

func TestFlowSetStatus(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "draft")

	if err := s.SetFlowStatus(f.ID, "active"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetFlowByID(f.ID)
	if got.Status != "active" {
		t.Errorf("status = %q, want active", got.Status)
	}

	if err := s.SetFlowStatus(f.ID, "paused"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetFlowByID(f.ID)
	if got.Status != "paused" {
		t.Errorf("status = %q, want paused", got.Status)
	}
}

func TestFlowEnrollmentLifecycle(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")

	// Enroll
	e, err := s.EnrollContact(f.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != "active" {
		t.Errorf("status = %q", e.Status)
	}
	if e.CurrentStep != 0 {
		t.Errorf("current_step = %d", e.CurrentStep)
	}

	// Advance
	nextRun := time.Now().UTC().Add(time.Hour)
	if err := s.AdvanceEnrollment(e.ID, 1, &nextRun); err != nil {
		t.Fatal(err)
	}

	// Get by flow
	enrollments, err := s.GetEnrollmentsByFlow(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(enrollments) != 1 || enrollments[0].CurrentStep != 1 {
		t.Errorf("enrollments = %+v", enrollments)
	}

	// Get by contact
	enrollments, err = s.GetEnrollmentsByContact(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(enrollments) != 1 {
		t.Errorf("by contact: got %d", len(enrollments))
	}

	// Complete
	if err := s.CompleteEnrollment(e.ID); err != nil {
		t.Fatal(err)
	}
	enrollments, _ = s.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowGetDueEnrollments(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	e, _ := s.EnrollContact(f.ID, c.ID)

	// Should be due now (next_run_at set to enrollment time)
	due, err := s.GetDueEnrollments(time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("due = %d, want 1", len(due))
	}

	// Advance to future
	future := time.Now().UTC().Add(24 * time.Hour)
	s.AdvanceEnrollment(e.ID, 1, &future)

	// Should not be due now
	due, _ = s.GetDueEnrollments(time.Now().UTC())
	if len(due) != 0 {
		t.Errorf("due = %d, want 0", len(due))
	}

	// Should be due after advance time
	due, _ = s.GetDueEnrollments(future.Add(time.Second))
	if len(due) != 1 {
		t.Errorf("due at future = %d, want 1", len(due))
	}
}

func TestFlowStopEnrollment(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	e, _ := s.EnrollContact(f.ID, c.ID)

	if err := s.StopEnrollment(e.ID); err != nil {
		t.Fatal(err)
	}

	enrollments, _ := s.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "stopped" {
		t.Errorf("status = %q, want stopped", enrollments[0].Status)
	}
}

func TestFlowSendLog(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	e, _ := s.EnrollContact(f.ID, c.ID)

	campaignID := "test-campaign-id"
	err := s.LogFlowSend(e.ID, 0, &campaignID)
	if err != nil {
		t.Fatal(err)
	}
}

func TestFlowGetActiveByTrigger(t *testing.T) {
	s := newFlowTestStore(t)

	s.CreateFlow("f1", "", "segment_added:newsletter", nil, "flow: f1\n", "active")
	s.CreateFlow("f2", "", "segment_added:vip", nil, "flow: f2\n", "active")
	s.CreateFlow("f3", "", "segment_added:newsletter", nil, "flow: f3\n", "draft") // draft - should not match

	flows, err := s.GetActiveFlowsByTrigger("segment_added:newsletter")
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 1 {
		t.Fatalf("got %d flows, want 1", len(flows))
	}
	if flows[0].Name != "f1" {
		t.Errorf("name = %q, want f1", flows[0].Name)
	}
}

func TestFlowEnrollmentCount(t *testing.T) {
	s := newFlowTestStore(t)

	f, _ := s.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	c1, _ := s.CreateContact("a@example.com", "A", "api")
	c2, _ := s.CreateContact("b@example.com", "B", "api")

	s.EnrollContact(f.ID, c1.ID)
	s.EnrollContact(f.ID, c2.ID)

	got, _ := s.GetFlowByID(f.ID)
	if got.EnrollmentCount != 2 {
		t.Errorf("enrollment_count = %d, want 2", got.EnrollmentCount)
	}
}
