package marketing

import (
	"testing"
)

// countByStatus returns how many of the enrollments have the given status.
func countByStatus(enrollments []FlowEnrollment, status string) int {
	n := 0
	for _, e := range enrollments {
		if e.Status == status {
			n++
		}
	}
	return n
}

// --- #265: duplicate-enrollment guard ---

// TestGoto_SkipsDuplicateActiveTargetEnrollment verifies that a goto into a
// flow the contact is ALREADY actively enrolled in does not create a second
// enrollment. The source is still completed, but the target keeps exactly one
// active enrollment (issue #265).
func TestGoto_SkipsDuplicateActiveTargetEnrollment(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// Source flow A → goto b.
	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")

	// Target flow B waits, so its pre-existing enrollment stays active across
	// the tick (independent of A/B processing order within the tick).
	yamlB := "flow: b\ntrigger: event(signup)\nsteps:\n  - wait: 1h\n  - stop\n"
	fB, _ := store.CreateFlow("b", "", "signup", nil, yamlB, "active")

	// Contact is already actively enrolled in B.
	store.EnrollContact(fB.ID, c.ID)

	// Now enroll into A; its goto targets B.
	store.EnrollContact(fA.ID, c.ID)

	executor.Tick()

	// Source A must be completed.
	enrA, _ := store.GetEnrollmentsByFlow(fA.ID)
	if len(enrA) != 1 || enrA[0].Status != "completed" {
		t.Fatalf("flow-a enrollment status = %q, want completed", enrA[0].Status)
	}

	// Target B must have exactly ONE active enrollment (no duplicate).
	enrB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if got := len(enrB); got != 1 {
		t.Fatalf("flow-b enrollments = %d, want 1 (no duplicate)", got)
	}
	if active := countByStatus(enrB, "active"); active != 1 {
		t.Errorf("flow-b active enrollments = %d, want 1", active)
	}
}

// --- #266: atomic complete-source + enroll-target ---

// TestGoto_AtomicHappyPath verifies the happy path leaves exactly one
// completed source enrollment and one active target enrollment (issue #266).
func TestGoto_AtomicHappyPath(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")

	yamlB := "flow: b\ntrigger: event(signup)\nsteps:\n  - stop\n"
	fB, _ := store.CreateFlow("b", "", "signup", nil, yamlB, "active")

	store.EnrollContact(fA.ID, c.ID)

	executor.Tick()

	enrA, _ := store.GetEnrollmentsByFlow(fA.ID)
	if len(enrA) != 1 || enrA[0].Status != "completed" {
		t.Fatalf("flow-a enrollment status = %q, want completed", enrA[0].Status)
	}

	enrB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if len(enrB) != 1 {
		t.Fatalf("flow-b enrollments = %d, want 1", len(enrB))
	}
	if enrB[0].Status != "active" {
		t.Errorf("flow-b enrollment status = %q, want active", enrB[0].Status)
	}
	if enrB[0].JourneyChain != "a" {
		t.Errorf("flow-b journey_chain = %q, want a", enrB[0].JourneyChain)
	}
}

// TestGoto_RollbackOnEnrollFailure forces the enroll half of the transaction
// to fail (a target flow id that violates the flow_id foreign key) and asserts
// the source enrollment is NOT left 'completed' — the whole transaction rolls
// back so nothing is persisted (issue #266).
func TestGoto_RollbackOnEnrollFailure(t *testing.T) {
	// A single connection with foreign keys enforced makes the FK violation
	// (and thus the rollback) deterministic regardless of pool behavior.
	db := newFlowTestDB(t)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}
	store := NewStore(db)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")
	src, err := store.EnrollContact(fA.ID, c.ID)
	if err != nil {
		t.Fatalf("enroll source: %v", err)
	}

	// Target flow id does not exist → INSERT violates the flow_id FK.
	err = store.CompleteEnrollmentAndGoto(src.ID, "no-such-flow-id", c.ID, "a")
	if err == nil {
		t.Fatal("CompleteEnrollmentAndGoto: want error from FK violation, got nil")
	}

	// The source enrollment must NOT be completed — the tx rolled back.
	enrA, _ := store.GetEnrollmentsByFlow(fA.ID)
	if len(enrA) != 1 {
		t.Fatalf("flow-a enrollments = %d, want 1", len(enrA))
	}
	if enrA[0].Status == "completed" {
		t.Error("source enrollment left 'completed'; transaction did not roll back")
	}
	if enrA[0].Status != "active" {
		t.Errorf("source enrollment status = %q, want active (unchanged)", enrA[0].Status)
	}
}

// --- #250: goto failures routed through the step retry counter ---

// TestGoto_RoutesThroughRetryCounter verifies a failing goto (inactive target)
// is not failed on the first error: step_attempt increments and the enrollment
// stays active/due, then fails only after maxStepAttempts consecutive failures
// — exactly like every other step type (issue #250).
func TestGoto_RoutesThroughRetryCounter(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")

	// Target paused → goto errors ("not active").
	yamlB := "flow: b\ntrigger: event(signup)\nsteps:\n  - stop\n"
	store.CreateFlow("b", "", "signup", nil, yamlB, "paused")

	store.EnrollContact(fA.ID, c.ID)

	// First failure: NOT failed, step_attempt incremented, still active/due.
	executor.Tick()
	enr, _ := store.GetEnrollmentsByFlow(fA.ID)
	if enr[0].Status != "active" {
		t.Fatalf("after 1st failure status = %q, want active", enr[0].Status)
	}
	if enr[0].StepAttempt != 1 {
		t.Errorf("after 1st failure step_attempt = %d, want 1", enr[0].StepAttempt)
	}
	if enr[0].NextRunAt == nil {
		t.Error("after 1st failure next_run_at is nil, want due (non-nil)")
	}

	// Remaining failures up to the cap. maxStepAttempts total attempts → failed.
	for i := 1; i < maxStepAttempts; i++ {
		executor.Tick()
	}
	enr, _ = store.GetEnrollmentsByFlow(fA.ID)
	if enr[0].Status != "failed" {
		t.Errorf("after %d failures status = %q, want failed", maxStepAttempts, enr[0].Status)
	}
}

// TestGoto_RetryThenSucceedsAfterTargetActivated verifies that a goto which
// failed (inactive target) but has not yet hit the retry cap succeeds once the
// target is activated — the retried goto starts from a clean, non-completed
// source (issues #250 + #266).
func TestGoto_RetryThenSucceedsAfterTargetActivated(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")

	yamlB := "flow: b\ntrigger: event(signup)\nsteps:\n  - stop\n"
	fB, _ := store.CreateFlow("b", "", "signup", nil, yamlB, "paused")

	store.EnrollContact(fA.ID, c.ID)

	// First tick fails (target paused); source stays active.
	executor.Tick()
	enr, _ := store.GetEnrollmentsByFlow(fA.ID)
	if enr[0].Status != "active" {
		t.Fatalf("after failure status = %q, want active", enr[0].Status)
	}

	// Activate the target and tick again: goto now succeeds.
	if err := store.SetFlowStatus(fB.ID, "active"); err != nil {
		t.Fatalf("activate target: %v", err)
	}
	executor.Tick()

	enrA, _ := store.GetEnrollmentsByFlow(fA.ID)
	if enrA[0].Status != "completed" {
		t.Errorf("source status = %q, want completed after successful retry", enrA[0].Status)
	}
	enrB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if len(enrB) != 1 || enrB[0].Status != "active" {
		t.Fatalf("flow-b enrollments = %d (want 1 active)", len(enrB))
	}
}
