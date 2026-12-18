package marketing

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestGoto_DepthCapRejectsDeepChain creates a linear chain a→b→c→d→e→f.
// The depth cap counts the DESTINATION flow (issue #271), so with
// maxGotoDepth=5 the journey may traverse at most 5 flows (a..e). The goto
// out of the 5th flow (e→f) would make f the 6th flow, so it is rejected and
// e's enrollment is marked failed. f is never enrolled.
func TestGoto_DepthCapRejectsDeepChain(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	names := []string{"a", "b", "c", "d", "e", "f"}
	targets := []string{"b", "c", "d", "e", "f", "g"} // e→f is the goto that trips the cap; f exists, g need not
	flowIDs := make(map[string]string)
	for i, n := range names {
		yamlDef := "flow: " + n + "\ntrigger: event(signup)\nsteps:\n  - goto: journey." + targets[i] + "\n"
		f, err := store.CreateFlow(n, "", "signup", nil, yamlDef, "active")
		if err != nil {
			t.Fatalf("CreateFlow %s: %v", n, err)
		}
		flowIDs[n] = f.ID
	}

	store.EnrollContact(flowIDs["a"], c.ID)

	// Walk the chain. Four successful gotos (a→b→c→d→e) land us on e with
	// chain "a,b,c,d" (length 4). The 5th goto (e→f) would make f the 6th
	// flow, tripping the depth cap. goto errors route through the step retry
	// counter (issue #250), so e's enrollment fails only after maxStepAttempts
	// consecutive failing ticks. Four ticks walk a→e, then maxStepAttempts
	// ticks exhaust e's goto retries.
	for i := 0; i < 4+maxStepAttempts; i++ {
		executor.Tick()
	}

	// e's enrollment should be marked failed (depth cap hit on its goto to f).
	enrollmentsE, _ := store.GetEnrollmentsByFlow(flowIDs["e"])
	if len(enrollmentsE) != 1 {
		t.Fatalf("flow e enrollments = %d, want 1", len(enrollmentsE))
	}
	if enrollmentsE[0].Status != "failed" {
		t.Errorf("flow e enrollment status = %q, want failed", enrollmentsE[0].Status)
	}
	chain := enrollmentsE[0].JourneyChain
	if got := len(strings.Split(chain, ",")); got != 4 {
		t.Errorf("chain length at e = %d (chain=%q), want 4", got, chain)
	}

	// The destination beyond the cap (f) must never have been enrolled.
	enrollmentsF, _ := store.GetEnrollmentsByFlow(flowIDs["f"])
	if len(enrollmentsF) != 0 {
		t.Errorf("flow f enrollments = %d, want 0 (depth cap should block e→f)", len(enrollmentsF))
	}
}

func TestGoto_RejectsInactiveTarget(t *testing.T) {
	assertGotoRejectsTargetStatus(t, "paused")
}

func TestGoto_RejectsArchivedTarget(t *testing.T) {
	assertGotoRejectsTargetStatus(t, "archived")
}

func assertGotoRejectsTargetStatus(t *testing.T, targetStatus string) {
	t.Helper()
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlA := "flow: a\ntrigger: event(signup)\nsteps:\n  - goto: journey.b\n"
	fA, _ := store.CreateFlow("a", "", "signup", nil, yamlA, "active")

	yamlB := "flow: b\ntrigger: event(signup)\nsteps:\n  - stop\n"
	fB, _ := store.CreateFlow("b", "", "signup", nil, yamlB, targetStatus)

	store.EnrollContact(fA.ID, c.ID)

	// The goto to an inactive target errors; goto errors route through the step
	// retry counter (issue #250), so the enrollment only fails after
	// maxStepAttempts consecutive failing ticks.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	enrollmentsA, _ := store.GetEnrollmentsByFlow(fA.ID)
	if len(enrollmentsA) != 1 || enrollmentsA[0].Status != "failed" {
		t.Fatalf("flow a enrollment status = %q, want failed", enrollmentsA[0].Status)
	}

	// No enrollment created in B.
	enrollmentsB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if len(enrollmentsB) != 0 {
		t.Errorf("flow b enrollments = %d, want 0", len(enrollmentsB))
	}
}

func TestFlows_UniqueTenantNameConstraint(t *testing.T) {
	db := newFlowTestDB(t)
	if err := EnsureFlowsUniqueIndex(db); err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)

	_, err := store.CreateFlow("dup", "", "signup", nil, "flow: dup\n", "draft")
	if err != nil {
		t.Fatalf("first CreateFlow: %v", err)
	}
	_, err = store.CreateFlow("dup", "", "signup", nil, "flow: dup\n", "draft")
	if err == nil {
		t.Fatal("second CreateFlow with duplicate name: want error, got nil")
	}
	if !errors.Is(err, ErrFlowNameTaken) {
		t.Errorf("error = %v, want ErrFlowNameTaken", err)
	}
}

func TestFlows_CrossTenantSameNameAllowed(t *testing.T) {
	db := newFlowTestDB(t)
	if err := EnsureFlowsUniqueIndex(db); err != nil {
		t.Fatal(err)
	}
	base := NewStore(db)
	t1 := base.ForTenant("tenant-1")
	t2 := base.ForTenant("tenant-2")

	if _, err := t1.CreateFlow("shared", "", "signup", nil, "flow: shared\n", "draft"); err != nil {
		t.Fatalf("tenant-1 CreateFlow: %v", err)
	}
	if _, err := t2.CreateFlow("shared", "", "signup", nil, "flow: shared\n", "draft"); err != nil {
		t.Fatalf("tenant-2 CreateFlow with same name: %v", err)
	}
}

func TestInitSchema_DedupesFlowsOnStartup(t *testing.T) {
	db := newFlowTestDB(t)

	// Insert two flows with the same (tenant_id, name); the second is newer.
	older := uuid.NewString()
	newer := uuid.NewString()
	now := time.Now().UTC()
	earlier := now.Add(-time.Hour)
	_, err := db.Exec(
		`INSERT INTO flows (id, tenant_id, name, description, trigger_event, trigger_segment_id, yaml_definition, status, created_at, updated_at)
		 VALUES (?, 'tenant-x', 'dup', '', 'signup', NULL, 'flow: dup\n', 'active', ?, ?)`,
		older, earlier, earlier,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(
		`INSERT INTO flows (id, tenant_id, name, description, trigger_event, trigger_segment_id, yaml_definition, status, created_at, updated_at)
		 VALUES (?, 'tenant-x', 'dup', '', 'signup', NULL, 'flow: dup\n', 'active', ?, ?)`,
		newer, now, now,
	)
	if err != nil {
		t.Fatal(err)
	}

	// Add an enrollment under each flow (need a contact first).
	store := NewStore(db).ForTenant("tenant-x")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	insertEnroll := func(flowID string) string {
		id := uuid.NewString()
		_, err := db.Exec(
			`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, journey_chain)
			 VALUES (?, ?, ?, 'tenant-x', 0, 'active', ?, ?, '')`,
			id, flowID, c.ID, now, now,
		)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	olderEnroll := insertEnroll(older)
	newerEnroll := insertEnroll(newer)

	if err := DedupFlowsBeforeUniqueIndex(db); err != nil {
		t.Fatalf("DedupFlowsBeforeUniqueIndex: %v", err)
	}

	// Older flow gone.
	var olderCount int
	db.QueryRow("SELECT COUNT(*) FROM flows WHERE id = ?", older).Scan(&olderCount)
	if olderCount != 0 {
		t.Errorf("older flow not deleted (count=%d)", olderCount)
	}

	// Newer flow survives.
	var newerCount int
	db.QueryRow("SELECT COUNT(*) FROM flows WHERE id = ?", newer).Scan(&newerCount)
	if newerCount != 1 {
		t.Errorf("newer flow missing (count=%d)", newerCount)
	}

	// Older enrollment cascade-deleted; newer enrollment preserved.
	var olderEnrollCount, newerEnrollCount int
	db.QueryRow("SELECT COUNT(*) FROM flow_enrollments WHERE id = ?", olderEnroll).Scan(&olderEnrollCount)
	db.QueryRow("SELECT COUNT(*) FROM flow_enrollments WHERE id = ?", newerEnroll).Scan(&newerEnrollCount)
	if olderEnrollCount != 0 {
		t.Errorf("older enrollment not removed (count=%d)", olderEnrollCount)
	}
	if newerEnrollCount != 1 {
		t.Errorf("newer enrollment missing (count=%d)", newerEnrollCount)
	}
}
