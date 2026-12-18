package marketing

import (
	"errors"
	"net/http"
	"testing"
)

// Issue #521: a flow `remove:` step on a contact that is not in the segment
// must be a no-op, so the flow continues with the next step.

func runRemoveFlow(t *testing.T, removeSegment string, contactInB bool) (*Store, string, []FlowEnrollment) {
	t.Helper()
	store, executor, trigger, _ := newFlowExecutorTestEnvWithTrigger(t)

	segA, _ := store.CreateSegment("a", "")
	segB, _ := store.CreateSegment("b", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	if contactInB {
		store.AddContactToSegment(c.ID, segB.ID)
	}

	yamlDef := "flow: cleanup\ntrigger: segment.added(a)\nsteps:\n  - remove: segment." + removeSegment + "\n  - set: tag.done\n  - stop\n"
	f, err := store.CreateFlow("cleanup", "", "segment_added:a", &segA.ID, yamlDef, "active")
	if err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	store.AddContactToSegment(c.ID, segA.ID)
	if !trigger.TriggerSegmentAdded("", c.ID, "a", "") {
		t.Fatal("segment.added(a) trigger did not enroll the contact")
	}
	// A failing step is retried up to maxStepAttempts ticks before the
	// enrollment ends failed; a completing flow is done after the first.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if len(enrollments) != 1 {
		t.Fatalf("enrollments = %d, want 1", len(enrollments))
	}
	return store, c.ID, enrollments
}

func TestFlowRemoveNonMemberCompletes(t *testing.T) {
	store, contactID, enrollments := runRemoveFlow(t, "b", false)

	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
	if v, err := store.GetContactProperty(contactID, "tag:done"); err != nil || v != "1" {
		t.Errorf("tag done = %q (err %v), want 1", v, err)
	}
}

func TestFlowRemoveMemberCompletes(t *testing.T) {
	store, contactID, enrollments := runRemoveFlow(t, "b", true)

	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
	segB, _ := store.GetSegmentByName("b")
	if contacts, _ := store.GetSegmentContacts(segB.ID); len(contacts) != 0 {
		t.Errorf("segment b contacts = %d, want 0", len(contacts))
	}
	if v, err := store.GetContactProperty(contactID, "tag:done"); err != nil || v != "1" {
		t.Errorf("tag done = %q (err %v), want 1", v, err)
	}
}

func TestFlowRemoveMissingSegmentFails(t *testing.T) {
	_, _, enrollments := runRemoveFlow(t, "missing", false)

	if enrollments[0].Status != "failed" {
		t.Errorf("enrollment status = %q, want failed", enrollments[0].Status)
	}
}

func TestRemoveContactFromSegmentNonMemberIsErrNotInSegment(t *testing.T) {
	s := newTestStore(t)
	seg, _ := s.CreateSegment("b", "")
	c, _ := s.CreateContact("bob@example.com", "Bob", "api")

	if err := s.RemoveContactFromSegment(c.ID, seg.ID); !errors.Is(err, ErrNotInSegment) {
		t.Errorf("err = %v, want ErrNotInSegment", err)
	}
}

func TestAdminRemoveNonMemberStill404(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	seg := readJSON(t, doReq(t, env, "POST", "/admin/segments", tok, `{"name":"b"}`))
	contact := readJSON(t, doReq(t, env, "POST", "/admin/contacts", tok, `{"email":"bob@example.com","name":"Bob"}`))

	resp := doReq(t, env, "DELETE", "/admin/segments/"+seg["id"].(string)+"/contacts/"+contact["id"].(string), tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}
