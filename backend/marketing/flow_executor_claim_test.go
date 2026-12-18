package marketing

import (
	"database/sql"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/urlguard"
	_ "modernc.org/sqlite"
)

// safeRecordMailer is a thread-safe Mailer for concurrent send assertions.
// The plain recordMailer in flow_executor_test.go appends without a mutex,
// which races under -race when two Tick() goroutines fire.
//
// `delay` is held inside Send before recording. Tests use it to widen the
// race window between HasFlowSend (which would otherwise suppress the
// duplicate purely by luck of write ordering): both ticks read the empty
// log first, then both proceed to call Send.
type safeRecordMailer struct {
	mu    sync.Mutex
	sent  []recordedMail
	delay time.Duration
}

func (m *safeRecordMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, recordedMail{To: to, Subject: subject, Body: htmlBody})
	return nil
}

func (m *safeRecordMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

// newFlowExecutorClaimEnv builds a flow executor backed by a filesystem SQLite
// DB (WAL) so concurrent ticks can issue writes across multiple connections.
// Schema mirrors newFlowTestDB so the existing flow store queries work as-is.
func newFlowExecutorClaimEnv(t *testing.T) (*Store, *FlowExecutor, *safeRecordMailer) {
	t.Helper()
	urlguard.AllowLoopbackForTest(t)
	dbPath := filepath.Join(t.TempDir(), "flow.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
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
		flow_id TEXT NOT NULL,
		contact_id TEXT NOT NULL,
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
		enrollment_id TEXT NOT NULL,
		step_index INTEGER NOT NULL,
		campaign_id TEXT,
		mail_id TEXT,
		sent_at DATETIME NOT NULL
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
		contact_id TEXT NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	mailer := &safeRecordMailer{}
	executor := NewFlowExecutor(store, mailer, "http://test")
	return store, executor, mailer
}

// insertDueEnrollment inserts a bare-minimum active enrollment due at `now`
// directly via SQL. Ensures the "flow-x" parent row exists with status='active'
// so the claim query (which now gates on flow status — GH-303) can see it.
func insertDueEnrollment(t *testing.T, db *sql.DB, now time.Time) string {
	t.Helper()
	if _, err := db.Exec(
		`INSERT OR IGNORE INTO flows (id, tenant_id, name, yaml_definition, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"flow-x", "", "flow-x", "flow: flow-x\n", "active", now, now,
	); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	_, err := db.Exec(
		`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, "flow-x", "contact-x", "", 0, "active", now, now,
	)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestGetDueEnrollments_AtomicClaim_EachRowReturnedToExactlyOneCaller verifies
// that two concurrent callers of GetDueEnrollments partition the due set —
// every inserted row appears in exactly one caller's result, never both.
//
// Without atomic claiming both callers see every row, which is the root
// cause of duplicate flow sends when 30s tick and DebugFlowTick overlap.
func TestGetDueEnrollments_AtomicClaim_EachRowReturnedToExactlyOneCaller(t *testing.T) {
	store, _, _ := newFlowExecutorClaimEnv(t)

	const N = 20
	now := time.Now().UTC()
	want := make(map[string]bool, N)
	for i := 0; i < N; i++ {
		id := insertDueEnrollment(t, store.db, now)
		want[id] = true
	}

	var wg sync.WaitGroup
	results := make([][]FlowEnrollment, 2)
	wg.Add(2)
	for i := 0; i < 2; i++ {
		i := i
		go func() {
			defer wg.Done()
			rows, err := store.GetDueEnrollments(now)
			if err != nil {
				t.Errorf("GetDueEnrollments[%d]: %v", i, err)
				return
			}
			results[i] = rows
		}()
	}
	wg.Wait()

	seen := make(map[string]int, N)
	for _, batch := range results {
		for _, e := range batch {
			seen[e.ID]++
		}
	}
	// Every inserted row must appear exactly once across the two callers.
	if len(seen) != N {
		var got []string
		for id := range seen {
			got = append(got, id)
		}
		sort.Strings(got)
		t.Fatalf("distinct claimed rows = %d, want %d (got %v)", len(seen), N, got)
	}
	for id, c := range seen {
		if c != 1 {
			t.Errorf("enrollment %s returned %d times across concurrent callers, want exactly 1", id, c)
		}
	}
	for id := range want {
		if seen[id] == 0 {
			t.Errorf("enrollment %s was never returned by either caller", id)
		}
	}
}

// TestTick_ConcurrentTicksSendExactlyOnce reproduces the race that motivates
// this ticket: two FlowExecutor.Tick() invocations run in parallel (mirroring
// the 30s background loop overlapping a DebugFlowTick call). Without per-tick
// row claiming + a Tick mutex, both ticks load the same due enrollment and
// each fires a send, producing duplicates. With the fix, exactly one send
// reaches the mailer.
func TestTick_ConcurrentTicksSendExactlyOnce(t *testing.T) {
	store, executor, mailer := newFlowExecutorClaimEnv(t)

	// Hold the mailer briefly so two concurrent Ticks reliably overlap
	// inside executeSend; otherwise the at-least-once HasFlowSend guard
	// can mask the race purely by write ordering on a fast machine.
	mailer.delay = 50 * time.Millisecond

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMail("welcome", "Welcome!", "<p>Welcome!</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome\n  - stop\n"
	f, err := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnrollContact(f.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			executor.Tick()
		}()
	}
	wg.Wait()

	if got := mailer.count(); got != 1 {
		t.Fatalf("mailer.sent = %d, want exactly 1 (concurrent Ticks must not duplicate sends)", got)
	}

	enrollments, err := store.GetEnrollmentsByFlow(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(enrollments) != 1 {
		t.Fatalf("enrollments = %d, want 1", len(enrollments))
	}
	if enrollments[0].Status != "completed" {
		t.Errorf("enrollment status = %q, want completed", enrollments[0].Status)
	}
}
