package marketing

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- goto tests ---

func TestFlowExecutorGotoStep(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("onboarding-email", "onboarding-email", "<p>Onboarding!</p>", "", "", nil)

	// Source flow: goto onboarding
	yamlSource := "flow: source\ntrigger: event(signup)\nsteps:\n  - goto: journey.onboarding\n"
	fSource, _ := store.CreateFlow("source", "", "signup", nil, yamlSource, "active")

	// Target flow: send email
	yamlTarget := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: onboarding-email\n  - stop\n"
	store.CreateFlow("onboarding", "", "signup", nil, yamlTarget, "active")

	store.EnrollContact(fSource.ID, c.ID)

	// Tick 1: process source flow → goto completes enrollment, creates new in onboarding
	executor.Tick()

	// Source enrollment should be completed
	enrollments, _ := store.GetEnrollmentsByFlow(fSource.ID)
	if len(enrollments) != 1 || enrollments[0].Status != "completed" {
		t.Fatalf("source enrollment status = %q, want completed", enrollments[0].Status)
	}

	// Tick 2: process onboarding flow
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "onboarding-email" {
		t.Errorf("subject = %q, want onboarding-email", mailer.sent[0].Subject)
	}
}

func TestFlowExecutorGotoNonExistent(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: source\ntrigger: event(signup)\nsteps:\n  - goto: journey.nonexistent\n"
	f, _ := store.CreateFlow("source", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// Should not panic. A goto to a non-existent target errors; goto errors now
	// route through the step retry counter (issue #250), so the enrollment only
	// fails after maxStepAttempts consecutive failing ticks.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	// Enrollment should be marked as failed
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if len(enrollments) != 1 {
		t.Fatalf("enrollments = %d, want 1", len(enrollments))
	}
	if enrollments[0].Status != "failed" {
		t.Errorf("enrollment status = %q, want failed", enrollments[0].Status)
	}
}

func TestFlowExecutorGotoCycleDetection(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	// Flow A → goto B
	yamlA := "flow: flow-a\ntrigger: event(signup)\nsteps:\n  - goto: journey.flow-b\n"
	fA, _ := store.CreateFlow("flow-a", "", "signup", nil, yamlA, "active")

	// Flow B → goto A (creates cycle)
	yamlB := "flow: flow-b\ntrigger: event(signup)\nsteps:\n  - goto: journey.flow-a\n"
	store.CreateFlow("flow-b", "", "signup", nil, yamlB, "active")

	store.EnrollContact(fA.ID, c.ID)

	// Tick 1: A → goto B (succeeds, creates enrollment in B with chain "flow-a")
	executor.Tick()

	enrollments, _ := store.GetEnrollmentsByFlow(fA.ID)
	if enrollments[0].Status != "completed" {
		t.Fatalf("flow-a enrollment status = %q, want completed", enrollments[0].Status)
	}

	// Tick 2+: B → goto A (cycle detected: flow-a already in chain). Goto errors
	// route through the step retry counter (issue #250), so B only fails after
	// maxStepAttempts consecutive failing ticks.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	// The B enrollment should be failed due to cycle detection
	enrollmentsB, _ := store.GetEnrollmentsByContact(c.ID)
	var bEnrollment *FlowEnrollment
	for i := range enrollmentsB {
		if enrollmentsB[i].JourneyChain != "" {
			bEnrollment = &enrollmentsB[i]
			break
		}
	}
	if bEnrollment == nil {
		t.Fatal("expected enrollment with journey chain in flow-b")
	}
	if bEnrollment.Status != "failed" {
		t.Errorf("flow-b enrollment status = %q, want failed (cycle detected)", bEnrollment.Status)
	}
}

func TestFlowExecutorGotoSelfCycle(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := "flow: loop\ntrigger: event(signup)\nsteps:\n  - goto: journey.loop\n"
	f, _ := store.CreateFlow("loop", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	// The self-cycle goto errors; goto errors route through the step retry
	// counter (issue #250), so the enrollment fails after maxStepAttempts ticks.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "failed" {
		t.Errorf("enrollment status = %q, want failed (self-cycle)", enrollments[0].Status)
	}
}

// --- webhook tests ---

func TestFlowExecutorWebhookPost(t *testing.T) {
	var received atomic.Int32
	var lastBody string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		if r.Method != "POST" {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := fmt.Sprintf(`
flow: webhook-test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      name: "test-value"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("webhook-test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if received.Load() != 1 {
		t.Fatalf("webhook received = %d, want 1", received.Load())
	}

	var parsed map[string]string
	json.Unmarshal([]byte(lastBody), &parsed)
	if parsed["name"] != "test-value" {
		t.Errorf("body name = %q, want test-value", parsed["name"])
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorWebhookTemplateVars(t *testing.T) {
	var lastBody string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "lead_score", "42")

	yamlDef := fmt.Sprintf(`
flow: template-test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      email: "{{user.email}}"
      score: "{{user.lead_score}}"
      name: "{{user.name}}"
      plan: "{{user.property(lead_score)}}"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("template-test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	var parsed map[string]string
	json.Unmarshal([]byte(lastBody), &parsed)

	if parsed["email"] != "alice@example.com" {
		t.Errorf("email = %q, want alice@example.com", parsed["email"])
	}
	if parsed["score"] != "42" {
		t.Errorf("score = %q, want 42", parsed["score"])
	}
	if parsed["name"] != "Alice" {
		t.Errorf("name = %q, want Alice", parsed["name"])
	}
	if parsed["plan"] != "42" {
		t.Errorf("plan = %q, want 42", parsed["plan"])
	}
}

func TestFlowExecutorWebhookTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second) // slow server
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, mailer := newFlowExecutorTestEnv(t)
	// Set very short timeout so the test doesn't block
	executor.SetHTTPClient(&http.Client{Timeout: 50 * time.Millisecond})
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.CreateMail("after-webhook", "after-webhook", "<p>After!</p>", "", "", nil)

	yamlDef := fmt.Sprintf(`
flow: timeout-test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      key: "value"
  - send: after-webhook
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("timeout-test", "", "signup", nil, yamlDef, "active")
	enr, _ := store.EnrollContact(f.ID, c.ID)

	// Issue #172 — retries are persisted across ticks. Drive the loop
	// manually so attempts exhaust and the next step (send) runs.
	for i := 0; i < maxWebhookAttempts; i++ {
		executor.Tick()
		fastForwardEnrollment(t, store.db, enr.ID)
	}

	// Webhook attempts exhausted, but flow should continue
	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1 (webhook timeout should not block)", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "after-webhook" {
		t.Errorf("subject = %q, want after-webhook", mailer.sent[0].Subject)
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorWebhookRetryOn500(t *testing.T) {
	var attempts atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := attempts.Add(1)
		if count <= 2 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond) // fast retries for test

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := fmt.Sprintf(`
flow: retry-test
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      key: "value"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("retry-test", "", "signup", nil, yamlDef, "active")
	enr, _ := store.EnrollContact(f.ID, c.ID)

	// Issue #172 — retries are now persisted across ticks. Drive 3 ticks
	// manually: 2 failures (deferred) + 1 success.
	for i := 0; i < 3; i++ {
		executor.Tick()
		fastForwardEnrollment(t, store.db, enr.ID)
	}

	// Should have retried: 2 failures + 1 success = 3 attempts
	if attempts.Load() != 3 {
		t.Errorf("attempts = %d, want 3 (2 failures + 1 success)", attempts.Load())
	}

	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

func TestFlowExecutorFullFlowWithWebhookAndGoto(t *testing.T) {
	var webhookReceived atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookReceived.Add(1)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, mailer := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "plan", "free")
	store.CreateMail("welcome", "welcome", "<p>Welcome!</p>", "", "", nil)
	store.CreateMail("upgrade", "upgrade", "<p>Upgrade!</p>", "", "", nil)

	// Source flow: send → wait → if(free) → webhook → goto onboarding
	yamlSource := fmt.Sprintf(`
flow: source
trigger: event(signup)
steps:
  - send: welcome
  - wait: 30m
  - if: 'user.property(plan) == "free"'
    then:
      - webhook: %s
        method: POST
        body:
          email: "{{user.email}}"
      - goto: journey.onboarding
  - stop
`, ts.URL)
	fSource, _ := store.CreateFlow("source", "", "signup", nil, yamlSource, "active")

	// Target flow
	yamlTarget := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: upgrade\n  - stop\n"
	store.CreateFlow("onboarding", "", "signup", nil, yamlTarget, "active")

	e, _ := store.EnrollContact(fSource.ID, c.ID)

	// Tick 1: send welcome, then wait
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "welcome" {
		t.Fatalf("tick1: sent = %+v", mailer.sent)
	}

	// Simulate wait expiry
	past := time.Now().UTC().Add(-time.Minute)
	store.AdvanceEnrollment(e.ID, 2, &past)

	// Tick 2: if(true) → webhook → goto onboarding
	executor.Tick()

	if webhookReceived.Load() != 1 {
		t.Errorf("webhook received = %d, want 1", webhookReceived.Load())
	}

	// Source enrollment should be completed (by goto)
	enrollments, _ := store.GetEnrollmentsByFlow(fSource.ID)
	if enrollments[0].Status != "completed" {
		t.Errorf("source enrollment status = %q, want completed", enrollments[0].Status)
	}

	// Tick 3: process onboarding
	executor.Tick()

	if len(mailer.sent) != 2 {
		t.Fatalf("total sent = %d, want 2", len(mailer.sent))
	}
	if mailer.sent[1].Subject != "upgrade" {
		t.Errorf("sent[1] = %q, want upgrade", mailer.sent[1].Subject)
	}
}

// --- parse-time validation tests ---

func TestFlowExecutorInvalidGotoSyntaxRejected(t *testing.T) {
	invalids := []string{
		"flow: t\ntrigger: event(signup)\nsteps:\n  - goto: onboarding\n",          // missing journey. prefix
		"flow: t\ntrigger: event(signup)\nsteps:\n  - goto: journey.\n",             // empty slug
		"flow: t\ntrigger: event(signup)\nsteps:\n  - goto: journey.UPPER\n",        // uppercase
		"flow: t\ntrigger: event(signup)\nsteps:\n  - goto: journey.with spaces\n",  // spaces
		"flow: t\ntrigger: event(signup)\nsteps:\n  - goto: \n",                     // empty
	}
	for _, y := range invalids {
		_, err := ParseFlow(y)
		if err == nil {
			t.Errorf("expected parse error for: %s", strings.TrimSpace(y))
		}
	}
}

func TestFlowExecutorInvalidWebhookSyntaxRejected(t *testing.T) {
	invalids := []string{
		// missing URL
		"flow: t\ntrigger: event(signup)\nsteps:\n  - webhook: \n",
		// invalid URL scheme
		"flow: t\ntrigger: event(signup)\nsteps:\n  - webhook: ftp://example.com\n",
		// invalid method
		"flow: t\ntrigger: event(signup)\nsteps:\n  - webhook: http://example.com\n    method: DELETE\n",
	}
	for _, y := range invalids {
		_, err := ParseFlow(y)
		if err == nil {
			t.Errorf("expected parse error for: %s", strings.TrimSpace(y))
		}
	}
}
