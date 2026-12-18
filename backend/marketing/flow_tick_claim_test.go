package marketing

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
	_ "modernc.org/sqlite"
)

// blockingMailer pins the executor's processEnrollment inside Send so the
// test can force a real concurrent overlap of two ticks. Without this,
// repro tests serialize at the SQLite write lock and the bug fails to fire.
type blockingMailer struct {
	mu      sync.Mutex
	cond    *sync.Cond
	started int
	release chan struct{}
	count   int
}

func newBlockingMailer() *blockingMailer {
	m := &blockingMailer{release: make(chan struct{})}
	m.cond = sync.NewCond(&m.mu)
	return m
}

func (m *blockingMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	m.mu.Lock()
	m.started++
	m.cond.Broadcast()
	m.mu.Unlock()
	<-m.release
	m.mu.Lock()
	m.count++
	m.mu.Unlock()
	return nil
}

func (m *blockingMailer) waitForStart(n int, timeout time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	deadline := time.Now().Add(timeout)
	for m.started < n {
		// Cond.Wait can't take a timeout — poll the deadline by broadcasting
		// from a parallel goroutine.
		done := make(chan struct{})
		go func() {
			select {
			case <-time.After(time.Until(deadline)):
				m.mu.Lock()
				m.cond.Broadcast()
				m.mu.Unlock()
			case <-done:
			}
		}()
		m.cond.Wait()
		close(done)
		if time.Now().After(deadline) {
			return m.started >= n
		}
	}
	return true
}

func (m *blockingMailer) sends() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.count
}

// newFlowExecutorWALEnv builds a flow executor backed by a filesystem
// SQLite DB in WAL mode so concurrent writes can run across multiple
// connections (":memory:" is single-connection and would serialize ticks
// at the driver level, masking the race).
func newFlowExecutorWALEnv(t *testing.T) (*Store, *FlowExecutor, *blockingMailer) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	dbPath := filepath.Join(t.TempDir(), "flow.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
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
	CREATE TABLE flow_send_log (
		id TEXT PRIMARY KEY,
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		campaign_id TEXT,
		mail_id TEXT,
		sent_at DATETIME NOT NULL
	);
	CREATE TABLE flow_step_log (
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (enrollment_id, step_index)
	);
	CREATE TABLE flow_webhook_log (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		at DATETIME NOT NULL
	);
	CREATE TABLE mails (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		slug TEXT NOT NULL,
		subject TEXT NOT NULL,
		html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '',
		from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE notifications (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		team TEXT NOT NULL,
		message TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);
	CREATE TABLE segments (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	mailer := newBlockingMailer()
	executor := NewFlowExecutor(store, mailer, "http://test")
	return store, executor, mailer
}

// countSendLogRows returns the number of flow_send_log rows for an enrollment.
func countSendLogRows(t *testing.T, store *Store, enrollmentID string) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM flow_send_log WHERE enrollment_id = ?", enrollmentID,
	).Scan(&n); err != nil {
		t.Fatalf("count send log: %v", err)
	}
	return n
}

// TestTickConcurrentSendNotDuplicated repros issue #257: two concurrent Ticks
// must not each send the same `send` step. The blockingMailer pins tick A
// inside Send so tick B has a real window to read the same due row before A
// can advance it; without claiming + serialization, both ticks call Send.
//
// On main this fails with sends=2 because GetDueEnrollments has no claim and
// FlowExecutor has no mutex, so both ticks bypass HasFlowSend's check-then-act.
func TestTickConcurrentSendNotDuplicated(t *testing.T) {
	store, executor, mailer := newFlowExecutorWALEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, err := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := store.EnrollContact(f.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}

	t1Done := make(chan struct{})
	t2Done := make(chan struct{})
	go func() { executor.Tick(); close(t1Done) }()

	// Wait until the first tick has entered Send. At this point it has
	// claimed the row (with the fix) or is just inside processEnrollment
	// (without the fix). Either way, a second tick now races.
	if !mailer.waitForStart(1, 3*time.Second) {
		t.Fatal("first tick never entered Send")
	}

	go func() { executor.Tick(); close(t2Done) }()

	// Give the second tick a window to either also enter Send (main) or
	// short-circuit on an empty due list (fix).
	time.Sleep(150 * time.Millisecond)

	close(mailer.release)

	select {
	case <-t1Done:
	case <-time.After(3 * time.Second):
		t.Fatal("tick A stuck")
	}
	select {
	case <-t2Done:
	case <-time.After(3 * time.Second):
		t.Fatal("tick B stuck")
	}

	if got := mailer.sends(); got != 1 {
		t.Fatalf("mails sent = %d, want 1 (concurrent ticks both sent)", got)
	}
	if got := countSendLogRows(t, store, enrollment.ID); got != 1 {
		t.Fatalf("flow_send_log rows = %d, want 1", got)
	}
	enrollments, err := store.GetEnrollmentsByFlow(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if enrollments[0].Status != "completed" {
		t.Fatalf("status = %q, want completed", enrollments[0].Status)
	}
}

// TestTickConcurrentSetIncrementOnce repros the set ±N double-increment race:
// a flow whose current step is `set: counter + 1` must increment by exactly 1
// no matter how many concurrent ticks fire. The blockingMailer pins tick A
// inside the leading send step so tick B genuinely overlaps.
//
// On main: tick B also reads the row, runs executeSet, counter = 2.
// On fix: tick B's GetDueEnrollments returns empty (or the Tick mutex blocks
// tick B until A completes), counter = 1.
func TestTickConcurrentSetIncrementOnce(t *testing.T) {
	store, executor, mailer := newFlowExecutorWALEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - set: counter + 1\n  - stop\n"
	f, err := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnrollContact(f.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	t1Done := make(chan struct{})
	t2Done := make(chan struct{})
	go func() { executor.Tick(); close(t1Done) }()

	if !mailer.waitForStart(1, 3*time.Second) {
		t.Fatal("first tick never entered Send")
	}
	go func() { executor.Tick(); close(t2Done) }()
	time.Sleep(150 * time.Millisecond)

	close(mailer.release)

	select {
	case <-t1Done:
	case <-time.After(3 * time.Second):
		t.Fatal("tick A stuck")
	}
	select {
	case <-t2Done:
	case <-time.After(3 * time.Second):
		t.Fatal("tick B stuck")
	}

	val, err := store.GetContactProperty(c.ID, "counter")
	if err != nil {
		t.Fatalf("get counter: %v", err)
	}
	if val != "1" {
		t.Fatalf("counter = %q, want 1 (concurrent ticks reapplied the set step)", val)
	}
}

// TestDebugTickDoesNotOverlapBackgroundTick maps to the issue's debug-vs-
// background concern: debug.go:55 calls Tick() synchronously on the request
// goroutine while the 30s ticker runs Tick() too. The fix's serialization
// must prevent the debug tick from running in parallel with a background
// tick that's still inside processEnrollment.
func TestDebugTickDoesNotOverlapBackgroundTick(t *testing.T) {
	store, executor, mailer := newFlowExecutorWALEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, err := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatal(err)
	}
	enr, err := store.EnrollContact(f.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}

	bgDone := make(chan struct{})
	go func() { executor.Tick(); close(bgDone) }() // background ticker
	if !mailer.waitForStart(1, 3*time.Second) {
		t.Fatal("background tick never entered Send")
	}

	debugDone := make(chan struct{})
	go func() { executor.Tick(); close(debugDone) }() // simulates DebugFlowTick

	// 150ms is enough for the debug tick to attempt processing on main
	// (which would call Send again) or to short-circuit on the fix.
	time.Sleep(150 * time.Millisecond)
	close(mailer.release)

	select {
	case <-bgDone:
	case <-time.After(3 * time.Second):
		t.Fatal("background tick stuck")
	}
	select {
	case <-debugDone:
	case <-time.After(3 * time.Second):
		t.Fatal("debug tick stuck (mutex deadlock?)")
	}

	if got := mailer.sends(); got != 1 {
		t.Fatalf("sends = %d, want 1 (debug tick ran in parallel with background)", got)
	}
	if got := countSendLogRows(t, store, enr.ID); got != 1 {
		t.Fatalf("flow_send_log rows = %d, want 1", got)
	}
}

// TestTickRearmSemanticsPreserved is the regression pin for the claim's
// invariant (flow_executor.go:185-188): after the claim sets next_run_at to
// NULL, the processing path must restore it for intermediate steps (now),
// wait (deadline), and completion (NULL). If the fix forgets to re-arm,
// enrollments are stranded — GetDueEnrollments only sees non-NULL <= now.
func TestTickRearmSemanticsPreserved(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("welcome", "Welcome", "<p>Hi</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("followup", "Followup", "<p>Hi</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}

	// Case A: send → wait → ... — first tick should leave next_run_at set
	// to (approximately) the wait deadline so the next tick can resume.
	yamlWait := "flow: wflow\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - wait: 1d\n  - send: followup\n  - stop\n"
	fw, err := store.CreateFlow("wflow", "", "signup", nil, yamlWait, "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnrollContact(fw.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC()
	executor.Tick()
	enrollments, err := store.GetEnrollmentsByFlow(fw.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(enrollments) != 1 {
		t.Fatalf("wait enrollments = %d, want 1", len(enrollments))
	}
	if enrollments[0].Status != "active" {
		t.Fatalf("wait status = %q, want active", enrollments[0].Status)
	}
	if enrollments[0].NextRunAt == nil {
		t.Fatal("wait next_run_at = nil — enrollment stranded by the claim")
	}
	delta := enrollments[0].NextRunAt.Sub(before)
	if delta < 23*time.Hour || delta > 25*time.Hour {
		t.Fatalf("wait next_run_at offset = %v, want ~24h", delta)
	}

	// Case B: send → stop — completion clears next_run_at.
	c2, err := store.CreateContact("bob@example.com", "Bob", "api")
	if err != nil {
		t.Fatal(err)
	}
	yamlStop := "flow: sflow\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	fs, err := store.CreateFlow("sflow", "", "signup", nil, yamlStop, "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnrollContact(fs.ID, c2.ID); err != nil {
		t.Fatal(err)
	}
	executor.Tick()
	stopEnr, err := store.GetEnrollmentsByFlow(fs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopEnr[0].Status != "completed" {
		t.Fatalf("stop status = %q, want completed", stopEnr[0].Status)
	}
	if stopEnr[0].NextRunAt != nil {
		t.Fatalf("stop next_run_at = %v, want nil after completion", stopEnr[0].NextRunAt)
	}

	// Case C: send → set → wait — the intermediate set advances to a wait;
	// the executor must have re-armed next_run_at to the wait deadline even
	// though set went through markProgress (the intermediate path).
	c3, err := store.CreateContact("carol@example.com", "Carol", "api")
	if err != nil {
		t.Fatal(err)
	}
	yamlMid := "flow: mflow\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - set: status = \"active\"\n  - wait: 2h\n  - stop\n"
	fm, err := store.CreateFlow("mflow", "", "signup", nil, yamlMid, "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnrollContact(fm.ID, c3.ID); err != nil {
		t.Fatal(err)
	}
	beforeMid := time.Now().UTC()
	executor.Tick()
	midEnr, err := store.GetEnrollmentsByFlow(fm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if midEnr[0].Status != "active" {
		t.Fatalf("mid status = %q, want active", midEnr[0].Status)
	}
	if midEnr[0].NextRunAt == nil {
		t.Fatal("mid next_run_at = nil after wait — enrollment stranded")
	}
	midDelta := midEnr[0].NextRunAt.Sub(beforeMid)
	if midDelta < time.Hour || midDelta > 3*time.Hour {
		t.Fatalf("mid next_run_at offset = %v, want ~2h", midDelta)
	}
}
