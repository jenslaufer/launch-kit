package marketing

import (
	"testing"
	"time"
)

// countFlowSteps returns the number of flow_step_log rows for an enrollment.
func countFlowSteps(t *testing.T, store *Store, enrollmentID string) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM flow_step_log WHERE enrollment_id = ?", enrollmentID,
	).Scan(&n); err != nil {
		t.Fatalf("count flow_step_log: %v", err)
	}
	return n
}

// rewindEnrollment simulates a re-tick that re-enters an already-executed step:
// a crash between applying the step and persisting the advance, or a downstream
// step re-queuing the enrollment. It rewinds current_step and marks the row
// due-now without touching status, so the next Tick re-runs the step.
func rewindEnrollment(t *testing.T, store *Store, enrollmentID string, step int) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.AdvanceEnrollment(enrollmentID, step, &now); err != nil {
		t.Fatalf("rewind enrollment: %v", err)
	}
}

// TestFlowSetIncrementNotDoubleAppliedOnRetick is the core idempotency fix for
// the `set` step (issue #258): a `set +N` step that is re-ticked must apply the
// delta ONCE, not twice.
func TestFlowSetIncrementNotDoubleAppliedOnRetick(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// A trailing wait parks the enrollment active at step 1 after the set,
	// so we can rewind to step 0 and re-tick it.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score + 10\n  - wait: 1h\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: set applies (+10), enrollment parks at the wait.
	executor.Tick()
	val, _ := store.GetContactProperty(c.ID, "lead_score")
	if val != "10" {
		t.Fatalf("after tick 1: lead_score = %q, want 10", val)
	}

	// Simulate a replay: rewind to the set step, due now.
	rewindEnrollment(t, store, e.ID, 0)

	// Tick 2: the set must be skipped (marker exists), delta not re-applied.
	executor.Tick()
	val, _ = store.GetContactProperty(c.ID, "lead_score")
	if val != "10" {
		t.Errorf("after re-tick: lead_score = %q, want 10 (delta double-applied)", val)
	}
}

// TestFlowNotifyNotDuplicatedOnRetick covers the `notify` step: a re-ticked
// notify must create ONE notification, not two.
func TestFlowNotifyNotDuplicatedOnRetick(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(purchase)\nsteps:\n  - notify: sales-team\n  - wait: 1h\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "purchase", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: notify fires, enrollment parks at the wait.
	executor.Tick()
	notifications, _ := store.ListNotificationsByTeam("sales-team")
	if len(notifications) != 1 {
		t.Fatalf("after tick 1: notifications = %d, want 1", len(notifications))
	}

	// Simulate a replay: rewind to the notify step, due now.
	rewindEnrollment(t, store, e.ID, 0)

	// Tick 2: the notify must be skipped (marker exists), no duplicate.
	executor.Tick()
	notifications, _ = store.ListNotificationsByTeam("sales-team")
	if len(notifications) != 1 {
		t.Errorf("after re-tick: notifications = %d, want 1 (duplicate notification)", len(notifications))
	}
}

// TestFlowStepFreshEnrollmentAppliesOnce verifies the normal path is unaffected:
// a fresh enrollment applies each guarded stateful step exactly once and records
// a marker per applied step.
func TestFlowStepFreshEnrollmentAppliesOnce(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score + 10\n  - notify: sales-team\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	val, _ := store.GetContactProperty(c.ID, "lead_score")
	if val != "10" {
		t.Errorf("lead_score = %q, want 10", val)
	}
	notifications, _ := store.ListNotificationsByTeam("sales-team")
	if len(notifications) != 1 {
		t.Errorf("notifications = %d, want 1", len(notifications))
	}

	// One marker for the set step, one for the notify step.
	if got := countFlowSteps(t, store, e.ID); got != 2 {
		t.Errorf("flow_step_log rows = %d, want 2", got)
	}

	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enr[0].Status)
	}
}

// TestHasFlowStepLogFlowStep unit-tests the store marker methods directly.
func TestHasFlowStepLogFlowStep(t *testing.T) {
	store := newFlowTestStore(t)
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	f, _ := store.CreateFlow("test", "", "signup", nil, "flow: test\n", "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	has, err := store.HasFlowStep(e.ID, 0)
	if err != nil {
		t.Fatalf("HasFlowStep: %v", err)
	}
	if has {
		t.Fatal("HasFlowStep = true before logging, want false")
	}

	if err := store.LogFlowStep(e.ID, 0); err != nil {
		t.Fatalf("LogFlowStep: %v", err)
	}

	has, err = store.HasFlowStep(e.ID, 0)
	if err != nil {
		t.Fatalf("HasFlowStep: %v", err)
	}
	if !has {
		t.Error("HasFlowStep = false after logging, want true")
	}

	// A different step index is independent.
	has, _ = store.HasFlowStep(e.ID, 1)
	if has {
		t.Error("HasFlowStep(step 1) = true, want false")
	}

	// Logging the same (enrollment, step) twice must not error (idempotent).
	if err := store.LogFlowStep(e.ID, 0); err != nil {
		t.Errorf("second LogFlowStep errored: %v", err)
	}
}
