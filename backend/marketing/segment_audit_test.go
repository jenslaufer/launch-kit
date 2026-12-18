package marketing

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// Issue #520: every path that deletes a segment or removes a contact from one
// writes an audit entry naming who, which segment and how many contacts.

func withAuditLog(t *testing.T, env *testHandlerEnv) *audit.Log {
	t.Helper()
	log, err := audit.NewLog(env.store.db)
	if err != nil {
		t.Fatal(err)
	}
	env.mktHandler.AuditLog = log
	return log
}

func auditEntries(t *testing.T, log *audit.Log, action audit.Action) []audit.Entry {
	t.Helper()
	entries, err := log.Query(harnessTenantID, string(action), 10)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestAuditSegmentDeleteCountsCascade(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	log := withAuditLog(t, env)

	seg, _ := env.store.CreateSegment("live-followup", "")
	for _, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		c, _ := env.store.CreateContact(email, "", "api")
		env.store.AddContactToSegment(c.ID, seg.ID)
	}
	mail, _ := env.store.CreateMail("m", "S", "<p>b</p>", "", "", nil)
	if _, err := env.store.CreateCampaign(mail.ID, []string{seg.ID}); err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "DELETE", "/admin/segments/"+seg.ID, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d", resp.StatusCode)
	}

	entries := auditEntries(t, log, audit.ActionSegmentDelete)
	if len(entries) != 1 {
		t.Fatalf("segment_delete entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Actor != "admin@test.com" || e.ActorID == "" {
		t.Errorf("actor = %q/%q, want admin@test.com and an id", e.Actor, e.ActorID)
	}
	if e.Target != "live-followup" || e.TargetID != seg.ID || e.Result != audit.ResultSuccess {
		t.Errorf("entry = %+v, want target live-followup/%s success", e, seg.ID)
	}
	if !strings.Contains(e.Detail, "memberships=3") || !strings.Contains(e.Detail, "campaign_targets=1") {
		t.Errorf("detail = %q, want memberships=3 and campaign_targets=1", e.Detail)
	}
}

func TestAuditSegmentDeleteMissingWritesNothing(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	log := withAuditLog(t, env)

	resp := doReq(t, env, "DELETE", "/admin/segments/00000000-0000-0000-0000-000000000000", tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if n := len(auditEntries(t, log, audit.ActionSegmentDelete)); n != 0 {
		t.Errorf("segment_delete entries = %d, want 0", n)
	}
}

func TestAuditSegmentContactRemove(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	log := withAuditLog(t, env)

	seg, _ := env.store.CreateSegment("waitlist", "")
	c, _ := env.store.CreateContact("a@example.com", "", "api")
	env.store.AddContactToSegment(c.ID, seg.ID)

	resp := doReq(t, env, "DELETE", "/admin/segments/"+seg.ID+"/contacts/"+c.ID, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	entries := auditEntries(t, log, audit.ActionSegmentContactRemove)
	if len(entries) != 1 {
		t.Fatalf("segment_contact_remove entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Actor != "admin@test.com" || e.Target != "waitlist" || e.TargetID != seg.ID {
		t.Errorf("entry = %+v, want admin@test.com on waitlist/%s", e, seg.ID)
	}
	if !strings.Contains(e.Detail, "contact="+c.ID) {
		t.Errorf("detail = %q, want contact=%s", e.Detail, c.ID)
	}
}

func TestAuditSegmentContactRemoveNonMemberWritesNothing(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	log := withAuditLog(t, env)

	seg, _ := env.store.CreateSegment("waitlist", "")
	c, _ := env.store.CreateContact("a@example.com", "", "api")

	resp := doReq(t, env, "DELETE", "/admin/segments/"+seg.ID+"/contacts/"+c.ID, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if n := len(auditEntries(t, log, audit.ActionSegmentContactRemove)); n != 0 {
		t.Errorf("segment_contact_remove entries = %d, want 0", n)
	}
}

// runFlowWithAudit runs a flow whose trigger is event(signup) for one contact
// and returns the flow-removal audit entries.
func runFlowWithAudit(t *testing.T, steps string, setup func(*Store, string)) ([]audit.Entry, string) {
	t.Helper()
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)
	log, err := audit.NewLog(store.db)
	if err != nil {
		t.Fatal(err)
	}
	executor.SetAuditLog(log)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	setup(store, c.ID)
	f, err := store.CreateFlow("cleanup", "", "signup", nil, "flow: cleanup\ntrigger: event(signup)\nsteps:\n"+steps+"  - stop\n", "active")
	if err != nil {
		t.Fatal(err)
	}
	store.EnrollContact(f.ID, c.ID)
	executor.Tick()

	entries, err := log.Query(store.tenantID, string(audit.ActionFlowSegmentRemove), 10)
	if err != nil {
		t.Fatal(err)
	}
	return entries, c.ID
}

func TestAuditFlowRemoveStep(t *testing.T) {
	var segID string
	entries, contactID := runFlowWithAudit(t, "  - remove: segment.x\n", func(s *Store, cid string) {
		seg, _ := s.CreateSegment("x", "")
		segID = seg.ID
		s.AddContactToSegment(cid, seg.ID)
	})

	if len(entries) != 1 {
		t.Fatalf("flow_segment_remove entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Target != "x" || e.TargetID != segID || e.Result != audit.ResultSuccess {
		t.Errorf("entry = %+v, want target x/%s success", e, segID)
	}
	if !strings.Contains(e.Detail, "flow=cleanup") || !strings.Contains(e.Detail, "contact="+contactID) {
		t.Errorf("detail = %q, want flow=cleanup and contact=%s", e.Detail, contactID)
	}
}

func TestAuditFlowRemoveNonMemberWritesNothing(t *testing.T) {
	entries, _ := runFlowWithAudit(t, "  - remove: segment.x\n", func(s *Store, _ string) {
		s.CreateSegment("x", "")
	})
	if len(entries) != 0 {
		t.Errorf("flow_segment_remove entries = %d, want 0 (nothing removed)", len(entries))
	}
}

func TestAuditFlowMoveRemovesTriggerMembership(t *testing.T) {
	store, executor, trigger, _ := newFlowExecutorTestEnvWithTrigger(t)
	log, _ := audit.NewLog(store.db)
	executor.SetAuditLog(log)

	src, _ := store.CreateSegment("waitlist", "")
	store.CreateSegment("customers", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	yamlDef := "flow: promote\ntrigger: segment.added(waitlist)\nsteps:\n  - move: segment.customers\n  - stop\n"
	if _, err := store.CreateFlow("promote", "", "segment_added:waitlist", &src.ID, yamlDef, "active"); err != nil {
		t.Fatal(err)
	}
	store.AddContactToSegment(c.ID, src.ID)
	trigger.TriggerSegmentAdded("", c.ID, "waitlist", "")
	executor.Tick()

	entries, _ := log.Query(store.tenantID, string(audit.ActionFlowSegmentRemove), 10)
	if len(entries) != 1 {
		t.Fatalf("flow_segment_remove entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Target != "waitlist" || e.TargetID != src.ID || !strings.Contains(e.Detail, "flow=promote") || !strings.Contains(e.Detail, "contact="+c.ID) {
		t.Errorf("entry = %+v, want waitlist removal by flow promote for %s", e, c.ID)
	}
}
