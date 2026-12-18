package marketing

import (
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
)

// TestFlowExecutorStopDrainsInFlightTick verifies that Stop() waits for an
// in-flight Tick to finish its work before returning — the graceful-drain
// requirement of issue #249. A send step is held open inside the background
// loop (via blockingMailer); Stop must block until the send (and the rest of
// the tick) completes.
func TestFlowExecutorStopDrainsInFlightTick(t *testing.T) {
	urlguard.AllowLoopbackForTest(t)
	db := newFlowTestDB(t)
	store := NewStore(db)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)
	yamlDef := "flow: drain\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("drain", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	mailer := newBlockingMailer()
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.tickInterval = time.Millisecond // let the background loop fire immediately
	executor.Start()

	// Wait until the background tick is blocked inside the send — a tick is
	// now genuinely in flight.
	if !mailer.waitForStart(1, 2*time.Second) {
		t.Fatal("background tick never reached the send")
	}

	// Stop() must NOT return while the tick is still in flight.
	stopReturned := make(chan struct{})
	go func() {
		executor.Stop()
		close(stopReturned)
	}()
	select {
	case <-stopReturned:
		t.Fatal("Stop returned before the in-flight tick completed")
	case <-time.After(100 * time.Millisecond):
	}

	// Release the tick; Stop must now return, and the tick's work must be done.
	close(mailer.release)
	select {
	case <-stopReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return after the in-flight tick completed")
	}

	// The enrollment ran to completion (send → stop), proving the tick's work
	// finished before Stop returned rather than being killed mid-flight.
	enr, err := store.GetEnrollmentsByFlow(f.ID)
	if err != nil {
		t.Fatalf("GetEnrollmentsByFlow: %v", err)
	}
	if len(enr) != 1 || enr[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed (drain did not finish the tick)", enr[0].Status)
	}
}

// TestFlowExecutorStopIdempotent verifies Stop() can be called more than once
// without panicking on a close-of-closed channel (issue #249).
func TestFlowExecutorStopIdempotent(t *testing.T) {
	db := newFlowTestDB(t)
	store := NewStore(db)
	executor := NewFlowExecutor(store, &recordMailer{}, "http://test")
	executor.Start()
	executor.Stop()
	executor.Stop()
}
