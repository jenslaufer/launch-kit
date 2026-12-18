package marketing

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
	_ "modernc.org/sqlite"
)

func mustNoErr(t *testing.T, err error, msg string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", msg, err)
	}
}

// --- Phase 5: set + notify integration tests ---

func TestSetFullLifecycle(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")
	mustNoErr(t, store.SetContactProperty(c.ID, "lead_score", "5"), "init lead_score")

	yamlDef := `
flow: set-lifecycle
trigger: event(signup)
steps:
  - set: tag.hot-lead
  - set: 'status = "qualified"'
  - set: lead_score + 10
  - set: lead_score - 3
  - stop
`
	f, err := store.CreateFlow("set-lifecycle", "", "signup", nil, yamlDef, "active")
	mustNoErr(t, err, "create flow")
	_, err = store.EnrollContact(f.ID, c.ID)
	mustNoErr(t, err, "enroll")

	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "tag:hot-lead")
	mustNoErr(t, err, "get tag")
	if val != "1" {
		t.Errorf("tag:hot-lead = %q, want 1", val)
	}

	val, err = store.GetContactProperty(c.ID, "status")
	mustNoErr(t, err, "get status")
	if val != "qualified" {
		t.Errorf("status = %q, want qualified", val)
	}

	// 5 + 10 - 3 = 12
	val, err = store.GetContactProperty(c.ID, "lead_score")
	mustNoErr(t, err, "get lead_score")
	if val != "12" {
		t.Errorf("lead_score = %q, want 12", val)
	}

	enrollments, err := store.GetEnrollmentsByFlow(f.ID)
	mustNoErr(t, err, "get enrollments")
	if len(enrollments) != 1 || enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}

// newConcurrentFlowEnv builds a flow executor backed by a file+WAL SQLite DB
// so concurrent writes can run across multiple connections (the default
// :memory: DB is per-connection and cannot be shared safely under concurrency).
func newConcurrentFlowEnv(t *testing.T) (*Store, *FlowExecutor) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	dbPath := filepath.Join(t.TempDir(), "flow.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	mustNoErr(t, err, "open db")
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		user_id TEXT,
		unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL,
		consent_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL,
		attributes TEXT NOT NULL DEFAULT '{}',
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE flows (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT,
		yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE flow_enrollments (
		id TEXT PRIMARY KEY,
		flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME,
		completed_at DATETIME,
		journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME
	);
	CREATE TABLE flow_step_log (
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, tenant_id TEXT NOT NULL DEFAULT '',
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (enrollment_id, step_index)
	);
	CREATE TABLE flow_webhook_log (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0, attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '', at DATETIME NOT NULL
	);
	`
	_, err = db.Exec(schema)
	mustNoErr(t, err, "apply schema")

	store := NewStore(db)
	executor := NewFlowExecutor(store, &recordMailer{}, "http://test")
	executor.StartSync()
	return store, executor
}

// TestSetConcurrentEnrollments spawns N goroutines that each call
// processEnrollment against the same contact property. With -race, this
// detects TOCTOU races in the read-modify-write path; the counter == N
// assertion detects lost updates.
func TestSetConcurrentEnrollments(t *testing.T) {
	store, executor := newConcurrentFlowEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")
	mustNoErr(t, store.SetContactProperty(c.ID, "counter", "0"), "init counter")

	yamlDef := "flow: concurrent-set\ntrigger: event(signup)\nsteps:\n  - set: counter + 1\n  - stop\n"
	f, err := store.CreateFlow("concurrent-set", "", "signup", nil, yamlDef, "active")
	mustNoErr(t, err, "create flow")

	const N = 20
	enrollments := make([]FlowEnrollment, N)
	for i := 0; i < N; i++ {
		e, err := store.EnrollContact(f.ID, c.ID)
		mustNoErr(t, err, "enroll")
		enrollments[i] = *e
	}

	var wg sync.WaitGroup
	wg.Add(N)
	for i := 0; i < N; i++ {
		e := enrollments[i]
		go func() {
			defer wg.Done()
			executor.processEnrollment(e)
		}()
	}
	wg.Wait()

	val, err := store.GetContactProperty(c.ID, "counter")
	mustNoErr(t, err, "get counter")
	if val != strconv.Itoa(N) {
		t.Errorf("counter = %q, want %d (lost updates under concurrency)", val, N)
	}
}

func TestNotifyTenantResolution(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")

	yamlDef := `
flow: notify-test
trigger: event(purchase)
steps:
  - notify: ops-team
  - notify: sales-team
  - stop
`
	f, err := store.CreateFlow("notify-test", "", "purchase", nil, yamlDef, "active")
	mustNoErr(t, err, "create flow")
	_, err = store.EnrollContact(f.ID, c.ID)
	mustNoErr(t, err, "enroll")

	executor.Tick()

	ops, err := store.ListNotificationsByTeam("ops-team")
	mustNoErr(t, err, "list ops notifications")
	if len(ops) != 1 {
		t.Fatalf("ops notifications = %d, want 1", len(ops))
	}
	if ops[0].ContactID != c.ID {
		t.Errorf("ops contact_id = %q, want %q", ops[0].ContactID, c.ID)
	}
	if ops[0].Team != "ops-team" {
		t.Errorf("ops team = %q, want ops-team", ops[0].Team)
	}
	if ops[0].TenantID != store.tenantID {
		t.Errorf("ops tenant_id = %q, want %q", ops[0].TenantID, store.tenantID)
	}

	sales, err := store.ListNotificationsByTeam("sales-team")
	mustNoErr(t, err, "list sales notifications")
	if len(sales) != 1 {
		t.Fatalf("sales notifications = %d, want 1", len(sales))
	}
	if sales[0].Team != "sales-team" {
		t.Errorf("sales team = %q, want sales-team", sales[0].Team)
	}

	enrollments, err := store.GetEnrollmentsByFlow(f.ID)
	mustNoErr(t, err, "get enrollments")
	if enrollments[0].Status != "completed" {
		t.Errorf("status = %q, want completed", enrollments[0].Status)
	}
}

// --- Phase 6: goto integration tests ---

func TestGotoChainLifecycle(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")
	_, err = store.CreateMail("onboard-email", "onboard-email", "<p>Onboard!</p>", "", "", nil)
	mustNoErr(t, err, "create mail")

	yamlA := `
flow: flow-a
trigger: event(signup)
steps:
  - send: onboard-email
  - goto: journey.flow-b
`
	fA, err := store.CreateFlow("flow-a", "", "signup", nil, yamlA, "active")
	mustNoErr(t, err, "create flow-a")

	yamlB := `
flow: flow-b
trigger: event(signup)
steps:
  - set: tag.onboarded
  - stop
`
	fB, err := store.CreateFlow("flow-b", "", "signup", nil, yamlB, "active")
	mustNoErr(t, err, "create flow-b")

	_, err = store.EnrollContact(fA.ID, c.ID)
	mustNoErr(t, err, "enroll")

	// Tick 1: flow A sends email, then goto completes A and enrolls in B
	executor.Tick()

	enrollmentsA, err := store.GetEnrollmentsByFlow(fA.ID)
	mustNoErr(t, err, "get enrollments A")
	if len(enrollmentsA) != 1 || enrollmentsA[0].Status != "completed" {
		t.Fatalf("flow-a enrollment status = %q, want completed", enrollmentsA[0].Status)
	}

	// Tick 2: flow B executes set tag + stop
	executor.Tick()

	enrollmentsB, err := store.GetEnrollmentsByFlow(fB.ID)
	mustNoErr(t, err, "get enrollments B")
	if len(enrollmentsB) != 1 || enrollmentsB[0].Status != "completed" {
		t.Fatalf("flow-b enrollment status = %q, want completed", enrollmentsB[0].Status)
	}

	val, err := store.GetContactProperty(c.ID, "tag:onboarded")
	mustNoErr(t, err, "get tag")
	if val != "1" {
		t.Errorf("tag:onboarded = %q, want 1", val)
	}

	if enrollmentsB[0].JourneyChain != "flow-a" {
		t.Errorf("journey_chain = %q, want flow-a", enrollmentsB[0].JourneyChain)
	}
}

func TestGotoNonexistentTarget(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")

	yamlDef := "flow: source\ntrigger: event(signup)\nsteps:\n  - goto: journey.does-not-exist\n"
	f, err := store.CreateFlow("source", "", "signup", nil, yamlDef, "active")
	mustNoErr(t, err, "create flow")
	_, err = store.EnrollContact(f.ID, c.ID)
	mustNoErr(t, err, "enroll")

	// Should not panic. A goto to a non-existent target errors; goto errors
	// route through the step retry counter (issue #250), so the enrollment only
	// fails after maxStepAttempts consecutive failing ticks.
	for i := 0; i < maxStepAttempts; i++ {
		executor.Tick()
	}

	enrollments, err := store.GetEnrollmentsByFlow(f.ID)
	mustNoErr(t, err, "get enrollments")
	if len(enrollments) != 1 {
		t.Fatalf("enrollments = %d, want 1", len(enrollments))
	}
	if enrollments[0].Status != "failed" {
		t.Errorf("enrollment status = %q, want failed", enrollments[0].Status)
	}
}

// --- Combined multi-step flow test ---

func TestCombinedMultiStepFlow(t *testing.T) {
	var webhookReceived atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookReceived.Add(1)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, mailer := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	mustNoErr(t, err, "create contact")
	mustNoErr(t, store.SetContactProperty(c.ID, "plan", "free"), "init plan")
	_, err = store.CreateMail("welcome", "welcome", "<p>Welcome!</p>", "", "", nil)
	mustNoErr(t, err, "create welcome mail")
	_, err = store.CreateMail("upgrade-email", "upgrade-email", "<p>Upgrade!</p>", "", "", nil)
	mustNoErr(t, err, "create upgrade mail")

	yamlSource := fmt.Sprintf(`
flow: combined-source
trigger: event(signup)
steps:
  - send: welcome
  - wait: 30m
  - if: 'user.property(plan) == "free"'
    then:
      - set: tag.free-user
      - webhook: %s
        method: POST
        body:
          email: "{{user.email}}"
      - goto: journey.combined-target
  - stop
`, ts.URL)
	fSource, err := store.CreateFlow("combined-source", "", "signup", nil, yamlSource, "active")
	mustNoErr(t, err, "create source flow")

	yamlTarget := `
flow: combined-target
trigger: event(signup)
steps:
  - send: upgrade-email
  - set: 'status = "upsell-sent"'
  - stop
`
	fTarget, err := store.CreateFlow("combined-target", "", "signup", nil, yamlTarget, "active")
	mustNoErr(t, err, "create target flow")

	e, err := store.EnrollContact(fSource.ID, c.ID)
	mustNoErr(t, err, "enroll")

	// Tick 1: send welcome → wait
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "welcome" {
		t.Fatalf("tick1: sent = %+v", mailer.sent)
	}

	// Simulate wait expiry
	past := time.Now().UTC().Add(-time.Minute)
	mustNoErr(t, store.AdvanceEnrollment(e.ID, 2, &past), "advance enrollment")

	// Tick 2: if(true) → set tag → webhook → goto target
	executor.Tick()

	val, err := store.GetContactProperty(c.ID, "tag:free-user")
	mustNoErr(t, err, "get tag")
	if val != "1" {
		t.Errorf("tag:free-user = %q, want 1", val)
	}

	if webhookReceived.Load() != 1 {
		t.Errorf("webhook received = %d, want 1", webhookReceived.Load())
	}

	enrollmentsSource, err := store.GetEnrollmentsByFlow(fSource.ID)
	mustNoErr(t, err, "get source enrollments")
	if enrollmentsSource[0].Status != "completed" {
		t.Errorf("source enrollment status = %q, want completed", enrollmentsSource[0].Status)
	}

	// Tick 3: target flow executes send upgrade-email → set status → stop
	executor.Tick()

	if len(mailer.sent) != 2 {
		t.Fatalf("total sent = %d, want 2", len(mailer.sent))
	}
	if mailer.sent[1].Subject != "upgrade-email" {
		t.Errorf("sent[1] = %q, want upgrade-email", mailer.sent[1].Subject)
	}

	val, err = store.GetContactProperty(c.ID, "status")
	mustNoErr(t, err, "get status")
	if val != "upsell-sent" {
		t.Errorf("status = %q, want upsell-sent", val)
	}

	enrollmentsTarget, err := store.GetEnrollmentsByFlow(fTarget.ID)
	mustNoErr(t, err, "get target enrollments")
	if len(enrollmentsTarget) != 1 || enrollmentsTarget[0].Status != "completed" {
		t.Errorf("target enrollment status = %q, want completed", enrollmentsTarget[0].Status)
	}

	if enrollmentsTarget[0].JourneyChain != "combined-source" {
		t.Errorf("journey_chain = %q, want combined-source", enrollmentsTarget[0].JourneyChain)
	}
}
