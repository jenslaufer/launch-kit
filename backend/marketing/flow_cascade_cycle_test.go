package marketing

import (
	"testing"
)

// TestCascadeMutualTriggerLoopIsBounded reproduces the mutual-trigger cascade
// loop from GH-300: Flow A adds contact to segment s2 (segment_added:s2
// triggers Flow B), Flow B adds contact to segment s1 (segment_added:s1
// triggers Flow A). Without a chain-depth guard on cascade enrollments, each
// tick re-enrolls the contact into both flows and re-sends unboundedly.
//
// The per-tick cascadeVisited map only blocks same-tick re-entry. Once a
// cascade produces new enrollments that run on later ticks, those enrollments
// cascade again on the next tick, and so on.
//
// Correctness: enrollments per flow and total send count must stay bounded by
// the maxGotoDepth guard (5). We tick many times and assert the bound holds.
func TestCascadeMutualTriggerLoopIsBounded(t *testing.T) {
	store, executor, _, mailer := newFlowExecutorTestEnvWithTrigger(t)

	s1Seg, _ := store.CreateSegment("s1", "")
	s2Seg, _ := store.CreateSegment("s2", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("mail-a", "mail-a", "<p>A</p>", "", "", nil)
	store.CreateMail("mail-b", "mail-b", "<p>B</p>", "", "", nil)

	// Flow A: triggered by segment.added(s1) → sends mail-a → adds to s2.
	yamlA := "flow: flow-a\ntrigger: segment.added(s1)\nsteps:\n  - send: mail-a\n  - add: segment.s2\n  - stop\n"
	fA, _ := store.CreateFlow("flow-a", "", "segment_added:s1", &s1Seg.ID, yamlA, "active")

	// Flow B: triggered by segment.added(s2) → sends mail-b → adds to s1.
	yamlB := "flow: flow-b\ntrigger: segment.added(s2)\nsteps:\n  - send: mail-b\n  - add: segment.s1\n  - stop\n"
	fB, _ := store.CreateFlow("flow-b", "", "segment_added:s2", &s2Seg.ID, yamlB, "active")

	// Kick off the cycle: enroll into A directly.
	store.EnrollContact(fA.ID, c.ID)

	// Tick many times. With a chain-depth guard mirroring executeGoto's
	// maxGotoDepth (5), the total enrollments per flow and total sends must
	// stay bounded. Without the guard, this grows without bound.
	for i := 0; i < 40; i++ {
		executor.Tick()
	}

	enrA, err := store.GetEnrollmentsByFlow(fA.ID)
	if err != nil {
		t.Fatalf("get enrollments A: %v", err)
	}
	enrB, err := store.GetEnrollmentsByFlow(fB.ID)
	if err != nil {
		t.Fatalf("get enrollments B: %v", err)
	}

	// Under the depth cap (maxGotoDepth = 5), the chain can grow at most to
	// depth 5. That bounds the total enrollments per flow to <= maxGotoDepth.
	if len(enrA) > maxGotoDepth {
		t.Errorf("flow-a enrollments = %d, want <= %d (unbounded cascade)", len(enrA), maxGotoDepth)
	}
	if len(enrB) > maxGotoDepth {
		t.Errorf("flow-b enrollments = %d, want <= %d (unbounded cascade)", len(enrB), maxGotoDepth)
	}

	// Total sends must also be bounded: at most maxGotoDepth per flow.
	if len(mailer.sent) > 2*maxGotoDepth {
		t.Errorf("total sends = %d, want <= %d (unbounded resends)", len(mailer.sent), 2*maxGotoDepth)
	}
}
