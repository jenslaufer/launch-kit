package marketing

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestFlowExecutor_PausedFlowDoesNotSendEnrollment verifies that once a flow is
// paused, an in-flight enrollment that was already due (or claimed) does NOT
// fire its next side-effecting step on the following tick. current_step must
// remain at the pre-pause index so processing can resume cleanly on resume.
func TestFlowExecutor_PausedFlowDoesNotSendEnrollment(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome-email", "Welcome!", "<p>Welcome!</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")

	if _, err := store.EnrollContact(f.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	// Pause the flow BEFORE the tick — the enrollment is still active and due.
	if err := store.SetFlowStatus(f.ID, "paused"); err != nil {
		t.Fatal(err)
	}

	executor.Tick()

	if len(mailer.sent) != 0 {
		t.Fatalf("paused flow: sent = %d, want 0", len(mailer.sent))
	}

	// current_step must NOT have advanced past the send.
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if len(enrollments) != 1 {
		t.Fatalf("enrollments = %d, want 1", len(enrollments))
	}
	if enrollments[0].CurrentStep != 0 {
		t.Errorf("current_step = %d, want 0 (unchanged)", enrollments[0].CurrentStep)
	}
	if enrollments[0].Status != "active" {
		t.Errorf("status = %q, want active (unchanged)", enrollments[0].Status)
	}
}

// TestFlowExecutor_PausedFlowResumesOnActivate proves that once the flow is
// reactivated, the same enrollment picks up from its unchanged current_step
// on the next tick and fires the previously-halted send.
func TestFlowExecutor_PausedFlowResumesOnActivate(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome-email", "Welcome!", "<p>Welcome!</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")

	store.EnrollContact(f.ID, c.ID)

	store.SetFlowStatus(f.ID, "paused")
	executor.Tick()
	if len(mailer.sent) != 0 {
		t.Fatalf("paused: sent = %d, want 0", len(mailer.sent))
	}

	// Reactivate — enrollment must resume from step 0 and fire the send.
	store.SetFlowStatus(f.ID, "active")
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("after resume: sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "Welcome!" {
		t.Errorf("subject = %q, want Welcome!", mailer.sent[0].Subject)
	}
}

// TestGetDueEnrollments_SkipsPausedFlows verifies the store-level gate: due
// enrollments whose parent flow is not active are never returned by the
// atomic claim. This is the primary defence (see #257 for the claim shape).
func TestGetDueEnrollments_SkipsPausedFlows(t *testing.T) {
	s := newFlowTestStore(t)

	fActive, _ := s.CreateFlow("active-flow", "", "signup", nil, "flow: active-flow\n", "active")
	fPaused, _ := s.CreateFlow("paused-flow", "", "signup", nil, "flow: paused-flow\n", "paused")
	fDraft, _ := s.CreateFlow("draft-flow", "", "signup", nil, "flow: draft-flow\n", "draft")

	cA, _ := s.CreateContact("a@example.com", "A", "api")
	cB, _ := s.CreateContact("b@example.com", "B", "api")
	cC, _ := s.CreateContact("c@example.com", "C", "api")

	eA, _ := s.EnrollContact(fActive.ID, cA.ID)
	eB, _ := s.EnrollContact(fPaused.ID, cB.ID)
	eC, _ := s.EnrollContact(fDraft.ID, cC.ID)

	due, err := s.GetDueEnrollments(time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("due = %d, want 1 (only the active-flow enrollment)", len(due))
	}
	if due[0].ID != eA.ID {
		t.Errorf("claimed enrollment = %s, want %s (active flow)", due[0].ID, eA.ID)
	}

	// The paused and draft enrollments must still be next_run_at-set (not
	// stranded to NULL by a broken claim). Reload and check.
	rows, _ := s.GetEnrollmentsByFlow(fPaused.ID)
	if len(rows) != 1 || rows[0].NextRunAt == nil {
		t.Errorf("paused-flow enrollment next_run_at cleared unexpectedly: %+v", rows)
	}
	rows, _ = s.GetEnrollmentsByFlow(fDraft.ID)
	if len(rows) != 1 || rows[0].NextRunAt == nil {
		t.Errorf("draft-flow enrollment next_run_at cleared unexpectedly: %+v", rows)
	}

	// Reference the unused enrollments so the compiler stays happy.
	_ = eB
	_ = eC
}

// TestUpdateFlow_StructuralChangeWithActiveEnrollmentsBlocked verifies the
// guard: editing the YAML in a way that changes step count or per-step
// type/value while an active enrollment exists must return
// ErrFlowHasActiveEnrollments and leave the stored YAML unchanged.
func TestUpdateFlow_StructuralChangeWithActiveEnrollmentsBlocked(t *testing.T) {
	s := newFlowTestStore(t)

	origYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - wait: 1d\n  - send: followup\n  - stop\n"
	f, err := s.CreateFlow("onboarding", "orig", "signup", nil, origYAML, "active")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	if _, err := s.EnrollContact(f.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	// Structural change: drop a step and change a value.
	newYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - send: replaced\n  - stop\n"
	_, err = s.UpdateFlow(f.ID, "onboarding", "new desc", "signup", nil, newYAML, "active")
	if !errors.Is(err, ErrFlowHasActiveEnrollments) {
		t.Fatalf("UpdateFlow err = %v, want ErrFlowHasActiveEnrollments", err)
	}

	// Stored YAML must be unchanged.
	got, _ := s.GetFlowByID(f.ID)
	if got.YAMLDefinition != origYAML {
		t.Errorf("YAMLDefinition changed:\n got: %q\nwant: %q", got.YAMLDefinition, origYAML)
	}
	// Description must also be unchanged (whole update rolled back).
	if got.Description != "orig" {
		t.Errorf("Description = %q, want unchanged 'orig'", got.Description)
	}
}

// TestUpdateFlow_NonStructuralEditsSucceed verifies that name/description/
// trigger changes and whitespace/comment-only YAML edits are permitted even
// while an active enrollment exists, because they do not shift current_step.
func TestUpdateFlow_NonStructuralEditsSucceed(t *testing.T) {
	s := newFlowTestStore(t)

	origYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - wait: 1d\n  - send: followup\n  - stop\n"
	f, err := s.CreateFlow("onboarding", "orig", "signup", nil, origYAML, "active")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	if _, err := s.EnrollContact(f.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	// Whitespace/comment-only YAML variant (same parsed step structure).
	whitespaceYAML := "# leading comment\nflow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome    # inline comment\n  - wait: 1d\n  - send: followup\n  - stop\n"
	updated, err := s.UpdateFlow(f.ID, "onboarding", "new desc", "signup", nil, whitespaceYAML, "active")
	if err != nil {
		t.Fatalf("whitespace-only update returned err = %v, want nil", err)
	}
	if updated.Description != "new desc" {
		t.Errorf("Description = %q, want %q", updated.Description, "new desc")
	}

	// Reload and confirm YAML is now the whitespace variant.
	got, _ := s.GetFlowByID(f.ID)
	if got.YAMLDefinition != whitespaceYAML {
		t.Errorf("YAMLDefinition not persisted, got %q", got.YAMLDefinition)
	}
}

// TestUpdateFlow_StructuralChangeWithNoActiveEnrollmentsSucceeds proves the
// guard only fires when there is at least one active enrollment. Structural
// edits to a flow with only completed/stopped enrollments (or none) must
// succeed as before.
func TestUpdateFlow_StructuralChangeWithNoActiveEnrollmentsSucceeds(t *testing.T) {
	s := newFlowTestStore(t)

	origYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, err := s.CreateFlow("onboarding", "orig", "signup", nil, origYAML, "active")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateContact("alice@example.com", "Alice", "api")
	enr, _ := s.EnrollContact(f.ID, c.ID)
	// Complete the enrollment so no active enrollments remain.
	if err := s.CompleteEnrollment(enr.ID); err != nil {
		t.Fatal(err)
	}

	newYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - send: added-step\n  - stop\n"
	updated, err := s.UpdateFlow(f.ID, "onboarding", "orig", "signup", nil, newYAML, "active")
	if err != nil {
		t.Fatalf("update with no active enrollments err = %v, want nil", err)
	}
	if updated.YAMLDefinition != newYAML {
		t.Errorf("YAMLDefinition not persisted")
	}
}

// TestFlowHandlerUpdate_StructuralChangeOnActiveEnrollmentReturns409 verifies
// the HTTP layer maps ErrFlowHasActiveEnrollments to 409 with a clear message
// and does NOT mutate the stored YAML.
func TestFlowHandlerUpdate_StructuralChangeOnActiveEnrollmentReturns409(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	// Set up mails referenced by both YAMLs.
	flowDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"welcome-email","subject":"Welcome","html_body":"<p>W</p>"}`).Body.Close()
	flowDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"followup-email","subject":"Followup","html_body":"<p>F</p>"}`).Body.Close()
	flowDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"added-email","subject":"Added","html_body":"<p>A</p>"}`).Body.Close()

	origYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - send: followup-email\n  - stop\n"
	resp := flowDoReq(t, env, "POST", "/admin/flows", token,
		`{"yaml_definition":"`+jsonEscape(origYAML)+`","description":"orig"}`)
	if resp.StatusCode != 201 {
		body := flowReadJSON(t, resp)
		t.Fatalf("create: status %d, body %v", resp.StatusCode, body)
	}
	m := flowReadJSON(t, resp)
	flowID := m["id"].(string)

	// Activate.
	resp = flowDoReq(t, env, "POST", "/admin/flows/"+flowID+"/activate", token, "")
	resp.Body.Close()

	// Enroll a contact directly via the store so the flow has an in-flight
	// active enrollment.
	c, _ := env.store.CreateContact("alice@example.com", "Alice", "api")
	if _, err := env.store.EnrollContact(flowID, c.ID); err != nil {
		t.Fatal(err)
	}

	// Attempt a structural update: add an "added-email" send step.
	newYAML := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - send: added-email\n  - send: followup-email\n  - stop\n"
	resp = flowDoReq(t, env, "PUT", "/admin/flows/"+flowID, token,
		`{"yaml_definition":"`+jsonEscape(newYAML)+`","description":"updated"}`)

	if resp.StatusCode != 409 {
		body := flowReadJSON(t, resp)
		t.Fatalf("update: status %d, want 409, body %v", resp.StatusCode, body)
	}
	body := flowReadJSON(t, resp)
	errStr, _ := body["error_description"].(string)
	if !strings.Contains(strings.ToLower(errStr), "active enrollments") {
		t.Errorf("error message = %q, want it to mention active enrollments", errStr)
	}

	// Stored YAML must be unchanged.
	got, _ := env.store.GetFlowByID(flowID)
	if got.YAMLDefinition != origYAML {
		t.Errorf("YAMLDefinition changed after 409:\n got: %q\nwant: %q", got.YAMLDefinition, origYAML)
	}
}
