package marketing

import (
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
)

// panicOnEmailMailer panics when Send is called with a specific recipient
// address and records the rest. Used to prove the executor goroutine survives
// a panic in one enrollment and keeps processing later ones in the same tick
// and on subsequent ticks (issue #302).
type panicOnEmailMailer struct {
	mu        sync.Mutex
	panicOn   string
	sent      []string
	panicHits int
}

func (m *panicOnEmailMailer) Send(to, subject, htmlBody string, headers map[string]string, atts []Attachment) error {
	m.mu.Lock()
	if to == m.panicOn {
		m.panicHits++
		m.mu.Unlock()
		panic("simulated flow send panic for " + to)
	}
	m.sent = append(m.sent, to)
	m.mu.Unlock()
	return nil
}

// newFlowExecutorPanicEnv builds an executor whose mailer panics on a specific
// recipient. Uses the same in-memory SQLite store the other flow-executor
// tests share so behavior is realistic.
func newFlowExecutorPanicEnv(t *testing.T, panicEmail string) (*Store, *FlowExecutor, *panicOnEmailMailer) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	db := newFlowTestDB(t)
	store := NewStore(db)
	mailer := &panicOnEmailMailer{panicOn: panicEmail}
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.StartSync()
	return store, executor, mailer
}

// TestTickRecoversFromPanicAndProcessesRemainingEnrollments is the core
// acceptance case for issue #302: a panic in one enrollment's processing must
// not abort the tick — other enrollments' work in the same tick must still run.
//
// Setup: 3 contacts (alice/bob/carol) enrolled in a `send: welcome` flow. The
// mailer panics for bob@example.com only. Before the fix the panic in bob's
// enrollment unwinds through processEnrollment → Tick → run, killing the
// executor goroutine (or crashing the test binary via runtime.Goexit) and
// leaving alice and carol's enrollments unadvanced.
//
// Assertions cover:
//   (a) the panicking enrollment does not kill the worker (Tick returns and
//       the test does not crash),
//   (b) the panicking mailer was actually invoked once,
//   (c) the surviving enrollments (alice, carol) still send in the same tick,
//   (d) alice's and carol's enrollments complete.
func TestTickRecoversFromPanicAndProcessesRemainingEnrollments(t *testing.T) {
	store, executor, mailer := newFlowExecutorPanicEnv(t, "bob@example.com")

	alice, _ := store.CreateContact("alice@example.com", "Alice", "api")
	bob, _ := store.CreateContact("bob@example.com", "Bob", "api")
	carol, _ := store.CreateContact("carol@example.com", "Carol", "api")
	store.CreateMail("welcome", "Welcome!", "<p>hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")

	// Enroll in a stable order — GetDueEnrollments returns them in insertion
	// order for the in-memory sqlite store, so bob is the middle enrollment.
	store.EnrollContact(f.ID, alice.ID)
	store.EnrollContact(f.ID, bob.ID)
	store.EnrollContact(f.ID, carol.ID)

	// (a) The panic must not kill the goroutine — Tick must return.
	executor.Tick()

	// (b) The panicking mailer was actually invoked.
	if got := mailer.panicHits; got != 1 {
		t.Errorf("panic hits = %d, want 1 (bob's send must have panicked)", got)
	}

	// (c) Surviving enrollments still send in the same tick.
	mailer.mu.Lock()
	sent := append([]string(nil), mailer.sent...)
	mailer.mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("surviving sends = %d (%v), want 2 (alice + carol)", len(sent), sent)
	}
	gotAlice, gotCarol := false, false
	for _, to := range sent {
		if to == "alice@example.com" {
			gotAlice = true
		}
		if to == "carol@example.com" {
			gotCarol = true
		}
	}
	if !gotAlice {
		t.Errorf("alice did not receive a send after bob panicked; sent=%v", sent)
	}
	if !gotCarol {
		t.Errorf("carol did not receive a send after bob panicked; sent=%v", sent)
	}

	// (d) alice's and carol's enrollments complete (send + stop).
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	byContact := map[string]FlowEnrollment{}
	for _, e := range enr {
		byContact[e.ContactID] = e
	}
	if byContact[alice.ID].Status != "completed" {
		t.Errorf("alice status = %q, want completed", byContact[alice.ID].Status)
	}
	if byContact[carol.ID].Status != "completed" {
		t.Errorf("carol status = %q, want completed", byContact[carol.ID].Status)
	}
}

// TestSubsequentTickRunsAfterPanic covers the "next tick still runs" behavior:
// after a panic-triggered recovery, calling Tick() again processes newly-due
// enrollments. Before the fix, a panic in the goroutine version of the loop
// killed run() outright — no further ticker fire had any effect.
func TestSubsequentTickRunsAfterPanic(t *testing.T) {
	store, executor, mailer := newFlowExecutorPanicEnv(t, "bob@example.com")

	bob, _ := store.CreateContact("bob@example.com", "Bob", "api")
	store.CreateMail("welcome", "Welcome!", "<p>hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, bob.ID)

	// Tick 1: bob panics; the tick returns.
	executor.Tick()
	if got := mailer.panicHits; got != 1 {
		t.Fatalf("after tick 1: panic hits = %d, want 1", got)
	}

	// Enroll a fresh contact whose send does NOT panic. The executor must
	// still be alive and its next Tick() must process her.
	dana, _ := store.CreateContact("dana@example.com", "Dana", "api")
	store.EnrollContact(f.ID, dana.ID)

	executor.Tick()

	mailer.mu.Lock()
	sent := append([]string(nil), mailer.sent...)
	mailer.mu.Unlock()
	danaGot := false
	for _, to := range sent {
		if to == "dana@example.com" {
			danaGot = true
			break
		}
	}
	if !danaGot {
		t.Errorf("dana did not receive send on tick 2 after panic; sent=%v", sent)
	}
}

// TestPanickedEnrollmentIsRequeuedNotStranded is the poisoned-row half of the
// fix (see plan risks). GetDueEnrollments claims a row by clearing next_run_at.
// If the enrollment's step then panics, the recover handler must call
// requeueClaimed so the row is retried on a later tick (or eventually fails
// via maxStepAttempts) — otherwise the enrollment is stranded with
// status='active' AND next_run_at=NULL and GetDueEnrollments will never
// return it again.
func TestPanickedEnrollmentIsRequeuedNotStranded(t *testing.T) {
	store, executor, _ := newFlowExecutorPanicEnv(t, "bob@example.com")

	bob, _ := store.CreateContact("bob@example.com", "Bob", "api")
	store.CreateMail("welcome", "Welcome!", "<p>hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, bob.ID)

	executor.Tick()

	// The panicked enrollment must still be in a re-queueable state: status
	// should remain active (not stranded as failed on the first attempt) AND
	// next_run_at must be non-nil so GetDueEnrollments will pick it up again.
	enr, _ := store.GetEnrollmentsByFlow(f.ID)
	var got *FlowEnrollment
	for i := range enr {
		if enr[i].ID == e.ID {
			got = &enr[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("enrollment %s not found after panic tick", e.ID)
	}
	if got.Status != "active" {
		t.Errorf("status = %q, want active (poisoned row must be re-queueable, not stranded)", got.Status)
	}
	if got.NextRunAt == nil {
		t.Errorf("next_run_at = nil (STRANDED: row is claimed but never re-eligible for GetDueEnrollments)")
	}

	// Belt-and-braces: a fresh GetDueEnrollments call on a future timestamp
	// must actually return this enrollment, proving the requeue is effective.
	future := time.Now().UTC().Add(time.Minute)
	due, err := store.GetDueEnrollments(future)
	if err != nil {
		t.Fatalf("GetDueEnrollments: %v", err)
	}
	found := false
	for _, d := range due {
		if d.ID == e.ID {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("panicked enrollment %s not returned by GetDueEnrollments — stranded", e.ID)
	}
}
