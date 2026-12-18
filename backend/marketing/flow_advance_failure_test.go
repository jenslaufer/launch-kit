package marketing

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// countNotifications returns the number of notification rows for a team in the
// default test tenant.
func countNotifications(t *testing.T, store *Store, team string) int {
	t.Helper()
	rows, err := store.ListNotificationsByTeam(team)
	if err != nil {
		t.Fatalf("list notifications for %q: %v", team, err)
	}
	return len(rows)
}

// failingAdvance returns an advanceFn that always fails, simulating a
// persistent AdvanceEnrollment error (issue #248). The marketing tests use
// real SQLite stores, so this unexported seam is the only deterministic way to
// force the advance to fail.
func failingAdvance() func(store *Store, id string, nextStep int, nextRunAt *time.Time) error {
	return func(store *Store, id string, nextStep int, nextRunAt *time.Time) error {
		return errors.New("injected advance failure")
	}
}

// TestStepLoopAbortsOnAdvanceFailure covers requirement #1: when the advance
// after a non-idempotent step fails to persist, the step loop must stop for
// this tick — the next step must NOT execute against unpersisted state.
//
// Flow is [notify alpha, notify beta, stop]. With the advance after step 0
// failing, only the alpha notification may be created. On pre-#248 code the
// loop kept running (advance error was only logged), so beta also fired —
// unbounded multi-step replay in miniature.
func TestStepLoopAbortsOnAdvanceFailure(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.advanceFn = failingAdvance()

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - notify: alpha\n  - notify: beta\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if got := countNotifications(t, store, "alpha"); got != 1 {
		t.Errorf("alpha notifications = %d, want 1 (first step must run)", got)
	}
	if got := countNotifications(t, store, "beta"); got != 0 {
		t.Errorf("beta notifications = %d, want 0 (loop must abort after failed advance)", got)
	}

	// The enrollment must not have been completed: the loop aborted before
	// reaching stop, and the advance never persisted.
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status == "completed" {
		t.Errorf("status = completed, want still active (advance failed, tick aborted)")
	}
	if enr[0].CurrentStep != 0 {
		t.Errorf("current_step = %d, want 0 (advance did not persist)", enr[0].CurrentStep)
	}
}

// TestStepLoopAbortAddDoesNotReplaySecondAdd is the segment-membership form of
// requirement #1: a flow [add target1, add target2] whose advance after the
// first add fails must not add the contact to the second segment in the same
// tick.
func TestStepLoopAbortAddDoesNotReplaySecondAdd(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.advanceFn = failingAdvance()

	seg1, _ := store.CreateSegment("target1", "")
	seg2, _ := store.CreateSegment("target2", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - add: segment.target1\n  - add: segment.target2\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	members1, _ := store.GetSegmentContacts(seg1.ID)
	if len(members1) != 1 {
		t.Errorf("target1 members = %d, want 1 (first add must run)", len(members1))
	}
	members2, _ := store.GetSegmentContacts(seg2.ID)
	if len(members2) != 0 {
		t.Errorf("target2 members = %d, want 0 (loop must abort after failed advance)", len(members2))
	}
}

// TestWebhookAbortsLoopOnAdvanceFailure covers requirement #2: a webhook step
// fires successfully, but the advance after it fails to persist. The loop must
// stop for this tick — the step after the webhook must NOT run, and the webhook
// must have fired exactly once.
//
// On pre-#248 code dispatchWebhook logged the advance error and still returned
// advanced=true, so the loop continued (the post-webhook step ran) and the
// webhook would re-fire next tick.
func TestWebhookAbortsLoopOnAdvanceFailure(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.advanceFn = failingAdvance()

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	yamlDef := fmt.Sprintf(`
flow: test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - notify: beta
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if got := hits.Load(); got != 1 {
		t.Errorf("webhook hits = %d, want 1", got)
	}
	if got := countNotifications(t, store, "beta"); got != 0 {
		t.Errorf("beta notifications = %d, want 0 (loop must abort after failed advance)", got)
	}

	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status == "completed" {
		t.Errorf("status = completed, want still active (advance failed, tick aborted)")
	}
}

// TestDispatchWebhookDoesNotReportCleanAdvanceOnFailure is the white-box form
// of requirement #2: when the advance after a successful webhook fails,
// dispatchWebhook must NOT report a clean advance — it returns
// (advanced=false, deferred=true), keeping the caller contract
// "dispatchWebhook always advances or defers" true.
func TestDispatchWebhookDoesNotReportCleanAdvanceOnFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.advanceFn = failingAdvance()

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	yamlDef := fmt.Sprintf(`
flow: test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	parsed, err := ParseFlow(yamlDef)
	if err != nil {
		t.Fatalf("parse flow: %v", err)
	}
	advanced, deferred := executor.dispatchWebhook(store, e, 0, parsed.Steps[0])
	if advanced {
		t.Errorf("advanced = true, want false (advance failed, must not report clean advance)")
	}
	if !deferred {
		t.Errorf("deferred = false, want true (caller must stop this tick)")
	}
}

// TestMultiStepFlowCompletesInOneTick is requirement #3: with no injected
// failure, a multi-step flow still runs to completion in a single tick exactly
// as before. Pins the green-path behavior so the abort fix cannot regress it.
func TestMultiStepFlowCompletesInOneTick(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	target, _ := store.CreateSegment("target", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - notify: alpha\n  - add: segment.target\n  - notify: beta\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if got := countNotifications(t, store, "alpha"); got != 1 {
		t.Errorf("alpha notifications = %d, want 1", got)
	}
	if got := countNotifications(t, store, "beta"); got != 1 {
		t.Errorf("beta notifications = %d, want 1", got)
	}
	members, _ := store.GetSegmentContacts(target.ID)
	if len(members) != 1 {
		t.Errorf("target members = %d, want 1", len(members))
	}
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	if enr[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enr[0].Status)
	}
}
