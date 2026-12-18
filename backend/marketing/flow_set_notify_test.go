package marketing

import (
	"testing"
	"time"
)

func TestFlowExecutorSetTag(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: tag.hot-lead\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "tag:hot-lead")
	if err != nil {
		t.Fatalf("tag property not found: %v", err)
	}
	if val != "1" {
		t.Errorf("tag value = %q, want 1", val)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorSetRemoveTag(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	// Pre-set the tag
	store.SetContactProperty(c.ID, "tag:hot-lead", "1")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: remove-tag.hot-lead\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "tag:hot-lead")
	if err == nil && val != "" {
		t.Errorf("tag should be removed, got value = %q", val)
	}
}

func TestFlowExecutorSetProperty(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: 'status = \"qualified\"'\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "status")
	if err != nil {
		t.Fatalf("property not found: %v", err)
	}
	if val != "qualified" {
		t.Errorf("status = %q, want qualified", val)
	}
}

func TestFlowExecutorSetIncrementFreshContact(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score + 10\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "lead_score")
	if err != nil {
		t.Fatalf("property not found: %v", err)
	}
	if val != "10" {
		t.Errorf("lead_score = %q, want 10", val)
	}
}

func TestFlowExecutorSetIncrementTwice(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score + 10\n  - set: lead_score + 10\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "lead_score")
	if err != nil {
		t.Fatalf("property not found: %v", err)
	}
	if val != "20" {
		t.Errorf("lead_score = %q, want 20", val)
	}
}

func TestFlowExecutorSetDecrement(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "lead_score", "20")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score - 5\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "lead_score")
	if err != nil {
		t.Fatalf("property not found: %v", err)
	}
	if val != "15" {
		t.Errorf("lead_score = %q, want 15", val)
	}
}

func TestFlowExecutorNotify(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(purchase)\nsteps:\n  - notify: sales-team\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "purchase", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	notifications, err := store.ListNotificationsByTeam("sales-team")
	if err != nil {
		t.Fatalf("error listing notifications: %v", err)
	}
	if len(notifications) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notifications))
	}
	if notifications[0].ContactID != c.ID {
		t.Errorf("contact_id = %q, want %q", notifications[0].ContactID, c.ID)
	}
	if notifications[0].Team != "sales-team" {
		t.Errorf("team = %q, want sales-team", notifications[0].Team)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorFullFlowWithSetAndNotify(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "welcome", "<p>Welcome!</p>", "", "", nil)

	yamlDef := `
flow: full-journey
trigger: event(signup)
steps:
  - send: welcome
  - wait: 30m
  - set: 'status = "engaged"'
  - set: lead_score + 10
  - set: tag.onboarded
  - notify: sales-team
  - stop
`
	f, _ := store.CreateFlow("full-journey", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: send welcome, then wait
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "welcome" {
		t.Fatalf("tick1: sent = %+v", mailer.sent)
	}

	// Simulate wait expiry
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 2, &past)

	// Tick 2: set status, increment score, add tag, notify, stop
	executor.Tick()

	// Verify property set
	val, _ := store.GetContactProperty(c.ID, "status")
	if val != "engaged" {
		t.Errorf("status = %q, want engaged", val)
	}

	// Verify increment
	val, _ = store.GetContactProperty(c.ID, "lead_score")
	if val != "10" {
		t.Errorf("lead_score = %q, want 10", val)
	}

	// Verify tag
	val, _ = store.GetContactProperty(c.ID, "tag:onboarded")
	if val != "1" {
		t.Errorf("tag:onboarded = %q, want 1", val)
	}

	// Verify notification
	notifications, _ := store.ListNotificationsByTeam("sales-team")
	if len(notifications) != 1 {
		t.Errorf("notifications = %d, want 1", len(notifications))
	}

	// Verify enrollment completed
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}
