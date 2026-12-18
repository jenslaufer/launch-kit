package marketing

import (
	"testing"
	"time"
)

// countFlowSends returns the number of flow_send_log rows for an enrollment.
func countFlowSends(t *testing.T, store *Store, enrollmentID string) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM flow_send_log WHERE enrollment_id = ?", enrollmentID,
	).Scan(&n); err != nil {
		t.Fatalf("count flow_send_log: %v", err)
	}
	return n
}

// TestFlowSecondSendFailureDoesNotResendFirst is the core re-send-loop fix
// (requirement #1): a flow [send, send] whose 2nd send fails must never re-send
// the 1st on subsequent ticks.
func TestFlowSecondSendFailureDoesNotResendFirst(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("first", "First", "<p>1</p>", "", "", nil)
	// "second" mail intentionally never created → the 2nd send fails.

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: first\n  - send: second\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: first send succeeds, second fails → enrollment re-queued at step 1.
	executor.Tick()
	if len(mailer.sent) != 1 {
		t.Fatalf("after tick 1: sent = %d, want 1", len(mailer.sent))
	}

	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].CurrentStep != 1 {
		t.Errorf("current_step = %d, want 1 (must not replay step 0)", enr[0].CurrentStep)
	}

	// Tick 2: must resume at step 1 (the failing send), NOT re-send step 0.
	executor.Tick()
	if len(mailer.sent) != 1 {
		t.Fatalf("after tick 2: sent = %d, want 1 (first email re-sent!)", len(mailer.sent))
	}
	if got := countFlowSends(t, store, e.ID); got != 1 {
		t.Errorf("flow_send_log rows = %d, want 1", got)
	}
}

// TestFlowSendPersistsCurrentStep verifies current_step is persisted after a
// successful send, even when a later step in the same tick errors (requirement #1).
func TestFlowSendPersistsCurrentStep(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)

	// remove of a non-existent segment fails at runtime, right after the send.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - remove: segment.ghost\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].CurrentStep != 1 {
		t.Errorf("current_step = %d, want 1 (send did not persist progress)", enr[0].CurrentStep)
	}
}

// TestFlowIntermediateAdvanceLeavesDueAndResumes covers the zombie-enrollment
// fix (requirement #2): a non-wait advance must keep next_run_at set so the
// executor resumes the enrollment on the next tick instead of stranding it with
// a NULL next_run_at.
func TestFlowIntermediateAdvanceLeavesDueAndResumes(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	targetSeg, _ := store.CreateSegment("target", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)

	// add (intermediate non-wait advance), then a remove that fails until we
	// create the "ghost" segment, then a send.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - add: segment.target\n  - remove: segment.ghost\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// Tick 1: add succeeds, remove fails → enrollment must remain due (not NULL).
	executor.Tick()

	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status != "active" {
		t.Fatalf("status = %q, want active", enr[0].Status)
	}
	if enr[0].NextRunAt == nil {
		t.Fatalf("next_run_at is NULL — enrollment is a zombie (will never be picked up)")
	}
	if enr[0].CurrentStep != 1 {
		t.Errorf("current_step = %d, want 1", enr[0].CurrentStep)
	}
	// Prove it is actually selectable as due. Use a direct count rather
	// than GetDueEnrollments, which now atomically claims rows (issue #257)
	// — calling it here would consume the enrollment and strand it.
	var dueCount int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM flow_enrollments WHERE next_run_at <= ? AND status = 'active'",
		time.Now().UTC().Add(time.Minute),
	).Scan(&dueCount); err != nil {
		t.Fatalf("count due: %v", err)
	}
	if dueCount != 1 {
		t.Fatalf("due enrollments = %d, want 1 (intermediate advance must stay due)", dueCount)
	}

	// Unblock the remove step (the segment must exist and the contact must be a
	// member for remove to succeed), then the next tick must resume and finish.
	ghostSeg, _ := store.CreateSegment("ghost", "")
	store.AddContactToSegment(c.ID, ghostSeg.ID)
	executor.Tick()

	enr, _ = store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status != "completed" {
		t.Errorf("final status = %q, want completed", enr[0].Status)
	}
	if len(mailer.sent) != 1 {
		t.Errorf("sent = %d, want 1", len(mailer.sent))
	}
	// add must not have been replayed: contact in target exactly once.
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1 (add replayed?)", len(contacts))
	}
}

// TestFlowRetryCapMarksFailed covers requirement #3: a permanently-failing step
// must not loop forever — after maxStepAttempts the enrollment is marked failed.
func TestFlowRetryCapMarksFailed(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	// "ghost" mail never created → send fails on every tick.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: ghost\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// First maxStepAttempts-1 ticks: still active, retrying.
	for i := 0; i < maxStepAttempts-1; i++ {
		executor.Tick()
		enr, _ := store.GetEnrollmentsByFlow(f.ID)
		if enr[0].Status != "active" {
			t.Fatalf("after tick %d: status = %q, want active", i+1, enr[0].Status)
		}
	}

	// Final attempt: enrollment must be marked failed.
	executor.Tick()
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status != "failed" {
		t.Errorf("status = %q, want failed after %d attempts", enr[0].Status, maxStepAttempts)
	}

	// Further ticks must not resurrect or send anything.
	executor.Tick()
	if len(mailer.sent) != 0 {
		t.Errorf("sent = %d, want 0", len(mailer.sent))
	}
}

// TestExecutorCascadeViaTriggerHandler covers requirement #4: with the trigger
// handler wired, an add step that drops a contact into a segment cascades into a
// segment_added flow.
func TestExecutorCascadeViaTriggerHandler(t *testing.T) {
	store, executor, _, mailer := newFlowExecutorTestEnvWithTrigger(t)

	vipSeg, _ := store.CreateSegment("vip", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("vip-welcome", "vip-welcome", "<p>VIP</p>", "", "", nil)

	yamlA := "flow: promote\ntrigger: event(purchase)\nsteps:\n  - add: segment.vip\n  - stop\n"
	fA, _ := store.CreateFlow("promote", "", "purchase", nil, yamlA, "active")
	yamlB := "flow: vip-onboard\ntrigger: segment.added(vip)\nsteps:\n  - send: vip-welcome\n  - stop\n"
	fB, _ := store.CreateFlow("vip-onboard", "", "segment_added:vip", &vipSeg.ID, yamlB, "active")

	store.EnrollContact(fA.ID, c.ID)

	executor.Tick() // A runs, cascades into a B enrollment
	enrB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if len(enrB) != 1 {
		t.Fatalf("flow B enrollments = %d, want 1 (cascade did not fire)", len(enrB))
	}

	executor.Tick() // B runs, sends
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "vip-welcome" {
		t.Fatalf("sent = %+v, want one vip-welcome", mailer.sent)
	}
}

// TestCascadeVisitedResetsPerTick covers requirement #5: the cascade-visited
// set must reset every tick so the same contact:segment pair can trigger again
// on a later tick (and cannot be permanently blocked).
func TestCascadeVisitedResetsPerTick(t *testing.T) {
	store, executor, trigger, _ := newFlowExecutorTestEnvWithTrigger(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	if !trigger.TriggerSegmentAdded("", c.ID, "vip", "") {
		t.Fatal("first trigger should succeed")
	}
	// Same cascade chain → blocked (cycle protection within one tick).
	if trigger.TriggerSegmentAdded("", c.ID, "vip", "") {
		t.Fatal("second trigger in the same cascade should be blocked")
	}

	// A tick resets the visited set.
	executor.Tick()

	// On the new tick, the same contact:segment may trigger again.
	if !trigger.TriggerSegmentAdded("", c.ID, "vip", "") {
		t.Fatal("trigger after tick reset should succeed (contact permanently blocked!)")
	}
}

// TestCascadeReEnrollsSameContactSegmentOnLaterTick is the end-to-end form of
// requirements #4 + #5: the same contact:segment cascades into the segment_added
// flow on two separate ticks.
func TestCascadeReEnrollsSameContactSegmentOnLaterTick(t *testing.T) {
	store, executor, _, mailer := newFlowExecutorTestEnvWithTrigger(t)

	vipSeg, _ := store.CreateSegment("vip", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("vip-welcome", "vip-welcome", "<p>VIP</p>", "", "", nil)

	yamlA := "flow: promote\ntrigger: event(purchase)\nsteps:\n  - add: segment.vip\n  - stop\n"
	fA, _ := store.CreateFlow("promote", "", "purchase", nil, yamlA, "active")
	yamlB := "flow: vip-onboard\ntrigger: segment.added(vip)\nsteps:\n  - send: vip-welcome\n  - stop\n"
	store.CreateFlow("vip-onboard", "", "segment_added:vip", &vipSeg.ID, yamlB, "active")

	// First journey: enroll → cascade → send.
	store.EnrollContact(fA.ID, c.ID)
	executor.Tick() // A cascades into B
	executor.Tick() // B sends
	if len(mailer.sent) != 1 {
		t.Fatalf("after first journey: sent = %d, want 1", len(mailer.sent))
	}

	// Second journey on a later tick: the same contact:segment must cascade
	// again (proves cascadeVisited did not permanently block it).
	store.EnrollContact(fA.ID, c.ID)
	executor.Tick() // A cascades into B again
	executor.Tick() // B sends again
	if len(mailer.sent) != 2 {
		t.Fatalf("after second journey: sent = %d, want 2 (cascade blocked across ticks)", len(mailer.sent))
	}
}
