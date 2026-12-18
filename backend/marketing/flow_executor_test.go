package marketing

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
)

type recordMailer struct {
	sent []recordedMail
}

type recordedMail struct {
	To      string
	Subject string
	Body    string
	Headers map[string]string
}

func (m *recordMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	m.sent = append(m.sent, recordedMail{To: to, Subject: subject, Body: htmlBody, Headers: headers})
	return nil
}

func newFlowExecutorTestEnv(t *testing.T) (*Store, *FlowExecutor, *recordMailer) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	db := newFlowTestDB(t)
	store := NewStore(db)
	mailer := &recordMailer{}
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.StartSync()
	return store, executor, mailer
}

func newFlowExecutorTestEnvWithTrigger(t *testing.T) (*Store, *FlowExecutor, *FlowTriggerHandler, *recordMailer) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	db := newFlowTestDB(t)
	store := NewStore(db)
	mailer := &recordMailer{}
	trigger := NewFlowTriggerHandler(store)
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.SetTriggerHandler(trigger)
	executor.StartSync()
	return store, executor, trigger, mailer
}

func TestFlowExecutorSendStep(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome-email", "Welcome!", "<p>Welcome!</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")

	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].To != "alice@example.com" {
		t.Errorf("to = %q", mailer.sent[0].To)
	}
	if mailer.sent[0].Subject != "Welcome!" {
		t.Errorf("subject = %q, want Welcome!", mailer.sent[0].Subject)
	}

	// Enrollment should be completed (send + stop)
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if len(enrollments) != 1 || enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorSendInjectsUnsubscribeAndVars(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	mailBody := `<p>Hi {{.Name}} ({{.Email}})</p><a href="{{.UnsubscribeURL}}">unsubscribe</a>`
	store.CreateMail("welcome-email", "Welcome!", mailBody, "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	sent := mailer.sent[0]

	// The unsubscribe placeholder must be substituted, never shipped literally.
	if strings.Contains(sent.Body, "{{.UnsubscribeURL}}") {
		t.Errorf("unsubscribe placeholder left in body: %s", sent.Body)
	}
	// Name/Email substituted (not inside an href, so InjectTracking leaves them).
	if !strings.Contains(sent.Body, "Alice") || !strings.Contains(sent.Body, "alice@example.com") {
		t.Errorf("name/email not substituted: %s", sent.Body)
	}
	// List-Unsubscribe header carries the real, untracked unsubscribe URL.
	cc, _ := store.GetContactByID(c.ID)
	wantSuffix := "/unsubscribe/" + cc.UnsubscribeToken
	lu := sent.Headers["List-Unsubscribe"]
	if cc.UnsubscribeToken == "" || !strings.Contains(lu, wantSuffix) {
		t.Errorf("List-Unsubscribe = %q, want it to contain %q", lu, wantSuffix)
	}
}

func TestFlowExecutorWaitStep(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("email-1", "email-1", "<p>First</p>", "", "", nil)
	store.CreateMail("email-2", "email-2", "<p>Second</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: email-1\n  - wait: 1d\n  - send: email-2\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// First tick: sends email-1, then hits wait
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("after first tick: sent = %d, want 1", len(mailer.sent))
	}

	// Enrollment should be at step 2 with future next_run_at
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].CurrentStep != 2 {
		t.Errorf("current_step = %d, want 2", enrollments[0].CurrentStep)
	}
	if enrollments[0].Status != "active" {
		t.Errorf("status = %q, want active", enrollments[0].Status)
	}

	// Second tick immediately should not send (wait not expired)
	executor.Tick()
	if len(mailer.sent) != 1 {
		t.Errorf("should not have sent more emails yet, got %d", len(mailer.sent))
	}
}

func TestFlowExecutorStopStep(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorFullFlow(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "welcome", "<p>Welcome!</p>", "", "", nil)
	store.CreateMail("followup", "followup", "<p>Followup!</p>", "", "", nil)

	yamlDef := `
flow: onboarding
trigger: event(signup)
steps:
  - send: welcome
  - wait: 30m
  - send: followup
  - stop
`
	f, _ := store.CreateFlow("onboarding", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: send welcome, then wait
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "welcome" {
		t.Fatalf("tick1: sent = %+v", mailer.sent)
	}

	// Simulate wait expiry by setting next_run_at to past
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 2, &past)

	// Tick 2: send followup, then stop
	executor.Tick()
	if len(mailer.sent) != 2 {
		t.Fatalf("tick2: sent = %d, want 2", len(mailer.sent))
	}
	if mailer.sent[1].Subject != "followup" {
		t.Errorf("tick2: subject = %q", mailer.sent[1].Subject)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("final status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorSkipsUnsubscribed(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.UnsubscribeContact(c.UnsubscribeToken)
	store.CreateMail("email", "email", "<p>Hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 0 {
		t.Errorf("should not send to unsubscribed contact, got %d", len(mailer.sent))
	}
}

func TestFlowExecutorCompletesWithoutStopAtEnd(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("email", "email", "<p>Hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: email\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorMoveStep(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	// Create trigger segment and target segment
	triggerSeg, _ := store.CreateSegment("trial", "")
	targetSeg, _ := store.CreateSegment("active-readers", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, triggerSeg.ID)

	yamlDef := "flow: onboard\ntrigger: segment.added(trial)\nsteps:\n  - move: segment.active-readers\n  - stop\n"
	f, _ := store.CreateFlow("onboard", "", "segment_added:trial", &triggerSeg.ID, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	// Contact should be in target segment
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1", len(contacts))
	}

	// Contact should be removed from trigger segment
	contacts, _ = store.GetSegmentContacts(triggerSeg.ID)
	if len(contacts) != 0 {
		t.Errorf("trigger segment contacts = %d, want 0", len(contacts))
	}
}

func TestFlowExecutorAddStep(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	triggerSeg, _ := store.CreateSegment("newsletter", "")
	targetSeg, _ := store.CreateSegment("buyers", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, triggerSeg.ID)

	yamlDef := "flow: tag\ntrigger: segment.added(newsletter)\nsteps:\n  - add: segment.buyers\n  - stop\n"
	f, _ := store.CreateFlow("tag", "", "segment_added:newsletter", &triggerSeg.ID, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	// Contact should be in target segment
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1", len(contacts))
	}

	// Contact should STILL be in trigger segment (add keeps it)
	contacts, _ = store.GetSegmentContacts(triggerSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("trigger segment contacts = %d, want 1 (add should keep)", len(contacts))
	}
}

func TestFlowExecutorRemoveStep(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	seg, _ := store.CreateSegment("prospects", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, seg.ID)

	yamlDef := "flow: cleanup\ntrigger: event(signup)\nsteps:\n  - remove: segment.prospects\n  - stop\n"
	f, _ := store.CreateFlow("cleanup", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	contacts, _ := store.GetSegmentContacts(seg.ID)
	if len(contacts) != 0 {
		t.Errorf("segment contacts after remove = %d, want 0", len(contacts))
	}
}

func TestFlowExecutorCascadingTrigger(t *testing.T) {
	store, executor, _, mailer := newFlowExecutorTestEnvWithTrigger(t)

	// Flow A moves contact to segment "vip"
	// Flow B triggers on segment.added(vip) and sends an email
	vipSeg, _ := store.CreateSegment("vip", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("vip-welcome", "vip-welcome", "<p>VIP!</p>", "", "", nil)

	yamlA := "flow: promote\ntrigger: event(purchase)\nsteps:\n  - add: segment.vip\n  - stop\n"
	fA, _ := store.CreateFlow("promote", "", "purchase", nil, yamlA, "active")

	yamlB := "flow: vip-onboard\ntrigger: segment.added(vip)\nsteps:\n  - send: vip-welcome\n  - stop\n"
	store.CreateFlow("vip-onboard", "", "segment_added:vip", &vipSeg.ID, yamlB, "active")

	store.EnrollContact(fA.ID, c.ID)

	// First tick: executes flow A (add to vip), which cascades into flow B enrollment
	executor.Tick()

	// Flow B should now have an enrollment
	contacts, _ := store.GetSegmentContacts(vipSeg.ID)
	if len(contacts) != 1 {
		t.Fatalf("vip segment contacts = %d, want 1", len(contacts))
	}

	// Second tick: executes flow B (send vip-welcome)
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "vip-welcome" {
		t.Errorf("subject = %q, want vip-welcome", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorIfConditionTrue(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "free")
	store.CreateMail("upgrade-nudge", "upgrade-nudge", "<p>Upgrade!</p>", "", "", nil)
	store.CreateMail("pro-tips", "pro-tips", "<p>Tips!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
    else:
      - send: pro-tips
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "upgrade-nudge" {
		t.Errorf("subject = %q, want upgrade-nudge", mailer.sent[0].Subject)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorIfConditionFalse(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "pro")
	store.CreateMail("upgrade-nudge", "upgrade-nudge", "<p>Upgrade!</p>", "", "", nil)
	store.CreateMail("pro-tips", "pro-tips", "<p>Tips!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
    else:
      - send: pro-tips
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "pro-tips" {
		t.Errorf("subject = %q, want pro-tips", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorIfThenOnlyFalse(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "pro")
	store.CreateMail("upgrade-nudge", "upgrade-nudge", "<p>Upgrade!</p>", "", "", nil)
	store.CreateMail("generic", "generic", "<p>Generic!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
  - send: generic
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	// Condition false, no else → skip then block, send generic
	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "generic" {
		t.Errorf("subject = %q, want generic", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorIfPropertyInequality(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "pro")
	store.CreateMail("not-free", "not-free", "<p>Not free!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) != "free"'
    then:
      - send: not-free
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "not-free" {
		t.Errorf("subject = %q, want not-free", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorIfSegmentCheck(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	seg, _ := store.CreateSegment("vip", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, seg.ID)
	store.CreateMail("vip-email", "vip-email", "<p>VIP!</p>", "", "", nil)
	store.CreateMail("regular-email", "regular-email", "<p>Regular!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.segment(vip)'
    then:
      - send: vip-email
    else:
      - send: regular-email
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "vip-email" {
		t.Errorf("subject = %q, want vip-email", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorStepsAfterIfBlock(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "free")
	store.CreateMail("upgrade-nudge", "upgrade-nudge", "<p>Upgrade!</p>", "", "", nil)
	store.CreateMail("followup", "followup", "<p>Followup!</p>", "", "", nil)

	yamlDef := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
  - send: followup
  - stop
`
	f, _ := store.CreateFlow("conditional", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	// Should send both: upgrade-nudge (then branch) and followup (after if)
	if len(mailer.sent) != 2 {
		t.Fatalf("sent = %d, want 2", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "upgrade-nudge" {
		t.Errorf("sent[0] = %q, want upgrade-nudge", mailer.sent[0].Subject)
	}
	if mailer.sent[1].Subject != "followup" {
		t.Errorf("sent[1] = %q, want followup", mailer.sent[1].Subject)
	}
}

func TestFlowExecutorFullFlowWithIf(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "free")
	store.CreateMail("welcome", "welcome", "<p>Welcome!</p>", "", "", nil)
	store.CreateMail("upgrade-nudge", "upgrade-nudge", "<p>Upgrade!</p>", "", "", nil)
	store.CreateMail("pro-tips", "pro-tips", "<p>Tips!</p>", "", "", nil)
	store.CreateMail("final", "final", "<p>Final!</p>", "", "", nil)

	yamlDef := `
flow: onboarding
trigger: event(signup)
steps:
  - send: welcome
  - wait: 30m
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
    else:
      - send: pro-tips
  - send: final
  - stop
`
	f, _ := store.CreateFlow("onboarding", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: send welcome, then wait
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "welcome" {
		t.Fatalf("tick1: sent = %+v", mailer.sent)
	}

	// Simulate wait expiry
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 2, &past)

	// Tick 2: evaluate if (true → upgrade-nudge), then send final, then stop
	executor.Tick()
	if len(mailer.sent) != 3 {
		t.Fatalf("tick2: sent = %d, want 3", len(mailer.sent))
	}
	if mailer.sent[1].Subject != "upgrade-nudge" {
		t.Errorf("sent[1] = %q, want upgrade-nudge", mailer.sent[1].Subject)
	}
	if mailer.sent[2].Subject != "final" {
		t.Errorf("sent[2] = %q, want final", mailer.sent[2].Subject)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorCascadingCycleDetection(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	// Flow A: triggered by segment alpha, moves to segment beta
	// Flow B: triggered by segment beta, moves to segment alpha
	// This creates a cycle that must be detected and stopped
	segAlpha, _ := store.CreateSegment("alpha", "")
	segBeta, _ := store.CreateSegment("beta", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, segAlpha.ID)

	yamlA := "flow: a-to-b\ntrigger: segment.added(alpha)\nsteps:\n  - move: segment.beta\n  - stop\n"
	fA, _ := store.CreateFlow("a-to-b", "", "segment_added:alpha", &segAlpha.ID, yamlA, "active")

	yamlB := "flow: b-to-a\ntrigger: segment.added(beta)\nsteps:\n  - move: segment.alpha\n  - stop\n"
	store.CreateFlow("b-to-a", "", "segment_added:beta", &segBeta.ID, yamlB, "active")

	store.EnrollContact(fA.ID, c.ID)

	// Should not panic or loop infinitely
	executor.Tick()
	executor.Tick()
	executor.Tick()

	// The cycle should be broken — contact should not ping-pong forever
	// We just verify it completes without hanging
}

// TestFlowExecutorPicksUpPendingAfterRestart verifies that a freshly constructed
// FlowExecutor picks up enrollments that were left in a waiting state by a previous
// executor instance (simulating a process restart).
func TestFlowExecutorPicksUpPendingAfterRestart(t *testing.T) {
	// Build the initial environment and advance the flow to a waiting state.
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("followup", "followup", "<p>Followup</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - wait: 1d\n  - send: followup\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// First tick: enrollment hits the wait step and sets a future next_run_at.
	executor.Tick()

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "active" || enrollments[0].CurrentStep != 1 {
		t.Fatalf("expected enrollment at step 1 active, got step=%d status=%s",
			enrollments[0].CurrentStep, enrollments[0].Status)
	}

	// Simulate the wait expiring while the original executor is "offline".
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 1, &past)

	// Build a brand-new executor from the same store — simulates a restart.
	freshMailer := &recordMailer{}
	freshExecutor := NewFlowExecutor(store, freshMailer, "http://test")
	freshExecutor.StartSync()

	freshExecutor.Tick()

	if len(freshMailer.sent) != 1 {
		t.Fatalf("fresh executor sent = %d, want 1", len(freshMailer.sent))
	}
	if freshMailer.sent[0].Subject != "followup" {
		t.Errorf("subject = %q, want followup", freshMailer.sent[0].Subject)
	}

	enrollments, _ = store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("final status = %q, want completed", enrollments[0].Status)
	}
}

// TestFlowExecutorMoveToStep covers executeMoveTo (0% before this test).
// The move_to step adds the contact to a named segment (looked up or created).
func TestFlowExecutorMoveToStep(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	// Pre-create the target segment so the lookup branch is exercised.
	targetSeg, _ := store.CreateSegment("premium", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - move_to: premium\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Fatalf("target segment contacts = %d, want 1", len(contacts))
	}
	if contacts[0].ID != c.ID {
		t.Errorf("segment contact = %q, want %q", contacts[0].ID, c.ID)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

// TestFlowExecutorMoveToCreatesSegment covers executeMoveTo's create-segment branch.
func TestFlowExecutorMoveToCreatesSegment(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// "newbies" segment does not exist — executeMoveTo must create it.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - move_to: newbies\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	seg, err := store.GetSegmentByName("newbies")
	if err != nil {
		t.Fatalf("expected segment 'newbies' to be created: %v", err)
	}
	contacts, _ := store.GetSegmentContacts(seg.ID)
	if len(contacts) != 1 {
		t.Fatalf("contacts in created segment = %d, want 1", len(contacts))
	}
}

// TestFlowExecutorSendMissingMailSlot covers executeSend returning an error when
// the mail slug does not exist in the DB, which halts the enrollment.
func TestFlowExecutorSendMissingMailSlot(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// The mail slug "ghost-email" is never created in the store.
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: ghost-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	// Error causes processEnrollment to return early — nothing sent.
	if len(mailer.sent) != 0 {
		t.Errorf("sent = %d, want 0 after missing mail slug", len(mailer.sent))
	}
}

// TestFlowExecutorSetTenantProvider covers SetTenantProvider (0% before this test).
func TestFlowExecutorSetTenantProvider(t *testing.T) {
	_, executor, _ := newFlowExecutorTestEnv(t)

	if executor.tenantProvider != nil {
		t.Fatal("tenantProvider should be nil initially")
	}

	mock := &mockTenantProvider{}
	executor.SetTenantProvider(mock)

	if executor.tenantProvider != mock {
		t.Fatal("tenantProvider not set after SetTenantProvider")
	}
}

// TestFlowExecutorTenantBaseURLWithSlug covers the tenantBaseURL branch that
// produces a /t/{slug} prefixed URL when a tenant provider supplies a slug.
func TestFlowExecutorTenantBaseURLWithSlug(t *testing.T) {
	store, _, mailer := newFlowExecutorTestEnv(t)

	executor := NewFlowExecutor(store, mailer, "https://app.example.com")
	executor.StartSync()
	executor.SetTenantProvider(&mockTenantProvider{slug: "acme"})

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("hello", "Hello", "<p>Hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: hello\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if !strings.Contains(mailer.sent[0].Body, "https://app.example.com/t/acme/marketing") {
		t.Errorf("body does not contain tenant marketing URL; body = %q", mailer.sent[0].Body)
	}
}

// TestFlowExecutorHandlesCorruptedFlowYAML covers the ParseFlow error path in
// processEnrollment when the YAML stored in the DB is invalid.
func TestFlowExecutorHandlesCorruptedFlowYAML(t *testing.T) {
	db := newFlowTestDB(t)
	store := NewStore(db)
	mailer := &recordMailer{}
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.StartSync()

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("hello", "Hello", "<p>Hi</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: hello\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// Corrupt the YAML after enrollment to simulate bad state in DB.
	db.Exec("UPDATE flows SET yaml_definition = 'invalid: [yaml: {broken' WHERE id = ?", f.ID)

	executor.Tick()

	// ParseFlow fails → processEnrollment returns early, no send.
	if len(mailer.sent) != 0 {
		t.Errorf("sent = %d, want 0 after corrupt YAML", len(mailer.sent))
	}
}

// TestProcessEnrollment_SetIncrementIdempotentOnRetry verifies that a set+N step is not
// replayed when the enrollment is retried after a downstream step error.
func TestProcessEnrollment_SetIncrementIdempotentOnRetry(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// remove: nonexistent always fails at runtime (segment not found), simulating a downstream error after set.
	yamlDef := `
flow: test
trigger: event(signup)
steps:
  - wait: 1m
  - set: lead_score + 10
  - remove: segment.nonexistent
  - stop
`
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// First tick hits wait, advances to step 1.
	executor.Tick()

	// Simulate wait expiry.
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 1, &past)

	// Tick once: set executes (lead_score=10), remove fails → return.
	executor.Tick()
	// Tick again: replay starts at persisted step (remove), set must NOT run again.
	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "lead_score")
	if err != nil {
		t.Fatalf("lead_score property not found: %v", err)
	}
	if val != "10" {
		t.Errorf("lead_score = %q, want 10 (set replayed if != 10)", val)
	}
}

// TestProcessEnrollment_NotifyIdempotentOnRetry verifies that a notify step is not
// replayed when the enrollment is retried after a downstream step error.
func TestProcessEnrollment_NotifyIdempotentOnRetry(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// remove: nonexistent always fails at runtime (segment not found), simulating a downstream error after notify.
	yamlDef := `
flow: test
trigger: event(signup)
steps:
  - wait: 1m
  - notify: sales-team
  - remove: segment.nonexistent
  - stop
`
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	e, _ := store.EnrollContact(f.ID, c.ID)

	// First tick hits wait, advances to step 1.
	executor.Tick()

	// Simulate wait expiry.
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 1, &past)

	// Tick once: notify fires (1 row), remove fails → return.
	executor.Tick()
	// Tick again: replay starts at persisted step (remove), notify must NOT fire again.
	executor.Tick()

	notifications, err := store.ListNotificationsByTeam("sales-team")
	if err != nil {
		t.Fatalf("ListNotificationsByTeam error: %v", err)
	}
	if len(notifications) != 1 {
		t.Errorf("notification count = %d, want 1 (notify replayed if != 1)", len(notifications))
	}
}

// TestExecuteSegmentOperationAdd verifies the shared helper adds a contact to a segment
// without removing from any trigger segment when triggerSegmentID is nil.
func TestExecuteSegmentOperationAdd(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	triggerSeg, _ := store.CreateSegment("source", "")
	targetSeg, _ := store.CreateSegment("destination", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, triggerSeg.ID)

	e := &FlowEnrollment{
		ID:        "enroll-1",
		TenantID:  store.tenantID,
		ContactID: c.ID,
	}
	flow := &FlowRecord{ID: "flow-1", Name: "test-flow"}

	err := executor.executeSegmentOperation(store, flow, e, targetSeg.Name, nil)
	if err != nil {
		t.Fatalf("executeSegmentOperation returned error: %v", err)
	}

	// Contact should be in target segment.
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1", len(contacts))
	}

	// Contact should still be in trigger segment (nil triggerSegmentID → no removal).
	contacts, _ = store.GetSegmentContacts(triggerSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("source segment contacts = %d, want 1 (should not be removed)", len(contacts))
	}
}

// TestExecuteSegmentOperationMove verifies the shared helper removes the contact from
// the trigger segment when a non-nil triggerSegmentID is supplied.
func TestExecuteSegmentOperationMove(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	triggerSeg, _ := store.CreateSegment("old-segment", "")
	targetSeg, _ := store.CreateSegment("new-segment", "")

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.AddContactToSegment(c.ID, triggerSeg.ID)

	e := &FlowEnrollment{
		ID:        "enroll-2",
		TenantID:  store.tenantID,
		ContactID: c.ID,
	}
	flow := &FlowRecord{ID: "flow-2", Name: "test-flow"}

	err := executor.executeSegmentOperation(store, flow, e, targetSeg.Name, &triggerSeg.ID)
	if err != nil {
		t.Fatalf("executeSegmentOperation returned error: %v", err)
	}

	// Contact should be in target segment.
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1", len(contacts))
	}

	// Contact should be removed from trigger segment.
	contacts, _ = store.GetSegmentContacts(triggerSeg.ID)
	if len(contacts) != 0 {
		t.Errorf("source segment contacts = %d, want 0 (should be removed)", len(contacts))
	}
}

// TestExecuteSegmentOperationRemoveError verifies that an error from
// RemoveContactFromSegment is logged but does not cause the operation to fail.
func TestExecuteSegmentOperationRemoveError(t *testing.T) {
	store, executor, _, _ := newFlowExecutorTestEnvWithTrigger(t)

	targetSeg, _ := store.CreateSegment("target", "")
	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	e := &FlowEnrollment{
		ID:        "enroll-3",
		TenantID:  store.tenantID,
		ContactID: c.ID,
	}
	flow := &FlowRecord{ID: "flow-3", Name: "test-flow"}

	// Use a non-existent segment ID to provoke a RemoveContactFromSegment error.
	nonExistentID := "00000000-0000-0000-0000-000000000000"

	err := executor.executeSegmentOperation(store, flow, e, targetSeg.Name, &nonExistentID)
	// The remove error is logged, not returned — operation should still succeed.
	if err != nil {
		t.Fatalf("executeSegmentOperation should not return error on remove failure, got: %v", err)
	}

	// Contact should be in target segment despite the failed removal.
	contacts, _ := store.GetSegmentContacts(targetSeg.ID)
	if len(contacts) != 1 {
		t.Errorf("target segment contacts = %d, want 1", len(contacts))
	}
}

func TestWebhookErrorLog_SanitizesURL(t *testing.T) {
	urlguard.AllowLoopbackForTest(t)
	db := newFlowTestDB(t)
	store := NewStore(db)
	mailer := &recordMailer{}
	executor := NewFlowExecutor(store, mailer, "http://test")
	executor.SetWebhookRetryDelay(1 * time.Millisecond)
	executor.StartSync()

	c, _ := store.CreateContact("bob@example.com", "Bob", "api")

	yamlDef := "flow: wh-test\ntrigger: event(buy)\nsteps:\n  - webhook: \"http://user:sekret@127.0.0.1:1/hook?token=TOPSECRET\"\n    method: POST\n  - stop\n"
	f, err := store.CreateFlow("wh-test", "", "buy", nil, yamlDef, "active")
	if err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	store.EnrollContact(f.ID, c.ID)

	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		executor.Tick()
		if strings.Contains(buf.String(), "attempts exhausted") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	logged := buf.String()
	if !strings.Contains(logged, "127.0.0.1:1") {
		t.Errorf("log missing host: %q", logged)
	}
	for _, banned := range []string{"sekret", "TOPSECRET", "token=", "user:"} {
		if strings.Contains(logged, banned) {
			t.Errorf("log contains sensitive string %q: %q", banned, logged)
		}
	}
}

// ---------------------------------------------------------------------------
// Per-tenant SMTP routing for flow sends
// ---------------------------------------------------------------------------

// fakeTenantProvider implements TenantProvider with configurable SMTP data.
type fakeTenantProvider struct {
	host, port, user, pass, from, fromName string
	rateMS                                 int
	err                                    error
}

func (f *fakeTenantProvider) GetSMTPConfig(tenantID string) (string, string, string, string, string, string, int, error) {
	return f.host, f.port, f.user, f.pass, f.from, f.fromName, f.rateMS, f.err
}

func (f *fakeTenantProvider) GetTenantSlug(tenantID string) (string, error) {
	return "tenant", nil
}

// builtMailer records the SMTP config the executor passed to the builder.
// Send() captures the outbound mail so tests can verify routing went through
// the tenant-specific mailer (and not the global fallback).
type builtMailer struct {
	host, port, user, pass, from, fromName string
	sent                                   []recordedMail
}

func (b *builtMailer) Send(to, subject, htmlBody string, headers map[string]string, atts []Attachment) error {
	b.sent = append(b.sent, recordedMail{To: to, Subject: subject, Body: htmlBody})
	return nil
}

// TestFlowExecutor_SendUsesTenantSMTPWhenConfigured pins the core fix: when
// the tenant has a configured SMTP From (e.g. news@acme.example.com),
// flow-driven sends must build a per-tenant mailer using those creds — not
// fall back to the platform mailer (which would send as noreply@example.com).
func TestFlowExecutor_SendUsesTenantSMTPWhenConfigured(t *testing.T) {
	store, executor, fallback := newFlowExecutorTestEnv(t)
	provider := &fakeTenantProvider{
		host: "email-smtp.us-east-1.amazonaws.com", port: "587",
		user: "AKIA", pass: "secret",
		from: "news@acme.example.com", fromName: "Acme",
		rateMS: 100,
	}
	executor.SetTenantProvider(provider)

	built := &builtMailer{}
	executor.SetMailerBuilder(func(host, port, user, pass, from, fromName string) Mailer {
		built.host, built.port, built.user, built.pass = host, port, user, pass
		built.from, built.fromName = from, fromName
		return built
	})

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("welcome", "Your guide", "<p>Hi {{.Name}}</p>", "", "", nil)
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if built.from != "news@acme.example.com" {
		t.Errorf("per-tenant mailer From = %q, want news@acme.example.com", built.from)
	}
	if built.fromName != "Acme" {
		t.Errorf("per-tenant mailer FromName = %q, want Acme", built.fromName)
	}
	if built.host != "email-smtp.us-east-1.amazonaws.com" || built.port != "587" || built.user != "AKIA" || built.pass != "secret" {
		t.Errorf("per-tenant mailer SMTP creds wrong: %+v", built)
	}
	if len(built.sent) != 1 {
		t.Fatalf("tenant mailer received %d sends, want 1", len(built.sent))
	}
	if len(fallback.sent) != 0 {
		t.Errorf("global fallback mailer was used (should not be): %+v", fallback.sent)
	}
}

// TestFlowExecutor_SendFallsBackWhenTenantHasNoSMTP covers the default case:
// a tenant without its own SMTP config inherits the platform mailer. Without
// this fallback, new tenants would silently fail to send.
func TestFlowExecutor_SendFallsBackWhenTenantHasNoSMTP(t *testing.T) {
	store, executor, fallback := newFlowExecutorTestEnv(t)
	executor.SetTenantProvider(&fakeTenantProvider{}) // host == ""
	builderCalled := false
	executor.SetMailerBuilder(func(string, string, string, string, string, string) Mailer {
		builderCalled = true
		return nil
	})

	c, _ := store.CreateContact("bob@example.com", "Bob", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if builderCalled {
		t.Error("mailer builder must not be called when tenant has no SMTP host")
	}
	if len(fallback.sent) != 1 {
		t.Errorf("global fallback should have sent exactly 1 mail; got %d", len(fallback.sent))
	}
}

// TestFlowExecutor_SendFallsBackOnProviderError protects deliverability when
// the tenant store is transiently unavailable — flows must still send via
// the platform mailer rather than dropping the message.
func TestFlowExecutor_SendFallsBackOnProviderError(t *testing.T) {
	store, executor, fallback := newFlowExecutorTestEnv(t)
	executor.SetTenantProvider(&fakeTenantProvider{err: errors.New("db gone")})
	executor.SetMailerBuilder(func(string, string, string, string, string, string) Mailer {
		t.Fatal("builder must not be called on provider error")
		return nil
	})

	c, _ := store.CreateContact("carol@example.com", "Carol", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(fallback.sent) != 1 {
		t.Errorf("fallback should deliver despite provider error; got %d sends", len(fallback.sent))
	}
}

// TestFlowExecutor_SendFallsBackWhenNoProvider — the default wiring (no
// TenantProvider set, e.g. in single-tenant tests) must keep working.
func TestFlowExecutor_SendFallsBackWhenNoProvider(t *testing.T) {
	store, executor, fallback := newFlowExecutorTestEnv(t)
	// No SetTenantProvider call.
	executor.SetMailerBuilder(func(string, string, string, string, string, string) Mailer {
		t.Fatal("builder must not be called when no provider is wired")
		return nil
	})

	c, _ := store.CreateContact("dave@example.com", "Dave", "api")
	store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil)
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(fallback.sent) != 1 {
		t.Errorf("fallback should deliver without provider; got %d sends", len(fallback.sent))
	}
}

