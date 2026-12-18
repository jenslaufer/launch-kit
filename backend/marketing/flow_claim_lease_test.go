package marketing

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/urlguard"
	_ "modernc.org/sqlite"
)

// newFlowLeaseEnv builds a filesystem SQLite DB (WAL) with the same
// flow_enrollments shape production migrate() produces — including the
// claimed_at column added by GH-301 — plus the surrounding tables the
// executor touches.
func newFlowLeaseEnv(t *testing.T) (*Store, *FlowExecutor, *safeRecordMailer) {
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
	CREATE TABLE flow_webhook_log (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL,
		step_index INTEGER NOT NULL,
		url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		at DATETIME NOT NULL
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

// insertActiveEnrollment inserts a bare-minimum active enrollment with the
// given next_run_at and claimed_at. Bypasses helpers so the test can pin
// every column directly.
func insertActiveEnrollment(t *testing.T, db *sql.DB, flowID, contactID string, nextRunAt, claimedAt *time.Time) string {
	t.Helper()
	// GH-303 gates GetDueEnrollments on an active parent flow. Ensure one
	// exists so the claim-lease behaviour under test is actually reachable
	// (mirrors insertDueEnrollment in flow_executor_claim_test.go).
	now := time.Now().UTC()
	if _, err := db.Exec(
		`INSERT OR IGNORE INTO flows (id, tenant_id, name, yaml_definition, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		flowID, "", flowID, "flow: "+flowID+"\n", "active", now, now,
	); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	_, err := db.Exec(
		`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, claimed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, flowID, contactID, "", 0, "active", time.Now().UTC(), nextRunAt, claimedAt,
	)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// getClaimedAt reads the raw claimed_at column for an enrollment. Returns
// nil for NULL.
func getClaimedAt(t *testing.T, db *sql.DB, enrollmentID string) *time.Time {
	t.Helper()
	var claimedAt sql.NullTime
	if err := db.QueryRow(
		"SELECT claimed_at FROM flow_enrollments WHERE id = ?", enrollmentID,
	).Scan(&claimedAt); err != nil {
		t.Fatalf("read claimed_at: %v", err)
	}
	if !claimedAt.Valid {
		return nil
	}
	return &claimedAt.Time
}

// getNextRunAt reads next_run_at. Returns nil for NULL.
func getNextRunAt(t *testing.T, db *sql.DB, enrollmentID string) *time.Time {
	t.Helper()
	var nextRunAt sql.NullTime
	if err := db.QueryRow(
		"SELECT next_run_at FROM flow_enrollments WHERE id = ?", enrollmentID,
	).Scan(&nextRunAt); err != nil {
		t.Fatalf("read next_run_at: %v", err)
	}
	if !nextRunAt.Valid {
		return nil
	}
	return &nextRunAt.Time
}

// sweepStrandedClaimsForTest invokes the executor's sweep entry point.
// Named this way so the test file names the *behavior* it exercises even
// while the production method name shifts during Phase 2 wiring.
func sweepStrandedClaimsForTest(fe *FlowExecutor) error {
	return fe.SweepStrandedClaims()
}

// TestGetDueEnrollments_SetsClaimedAt verifies the claim writes claimed_at
// so the lease can later detect a stale claim.
func TestGetDueEnrollments_SetsClaimedAt(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", &now, nil)

	claimed, err := store.GetDueEnrollments(now)
	if err != nil {
		t.Fatalf("GetDueEnrollments: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed = %d, want 1", len(claimed))
	}
	if claimed[0].ID != id {
		t.Fatalf("claimed id = %q, want %q", claimed[0].ID, id)
	}

	ca := getClaimedAt(t, store.db, id)
	if ca == nil {
		t.Fatal("claimed_at is NULL after claim — lease has no anchor for recovery")
	}
	if delta := ca.Sub(now); delta < -time.Second || delta > time.Second {
		t.Fatalf("claimed_at delta from now = %v, want ~0", delta)
	}

	nr := getNextRunAt(t, store.db, id)
	if nr != nil {
		t.Fatalf("next_run_at = %v, want NULL (issue #257 dedup)", nr)
	}
}

// TestGetDueEnrollments_StaleClaimIsReclaimedAfterLease repros the exact
// crash-on-claim scenario from the ticket: GetDueEnrollments claims a row
// (next_run_at = NULL, claimed_at = t0), the caller crashes before
// AdvanceEnrollment. A second GetDueEnrollments called before the lease
// expires must NOT re-claim (double-drive protection). Called after the
// lease has expired, it MUST re-claim so the enrollment can be recovered.
func TestGetDueEnrollments_StaleClaimIsReclaimedAfterLease(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", &now, nil)

	// First claim: the "crashed" caller.
	first, err := store.GetDueEnrollments(now)
	if err != nil {
		t.Fatalf("first GetDueEnrollments: %v", err)
	}
	if len(first) != 1 || first[0].ID != id {
		t.Fatalf("first claim = %+v, want [%s]", first, id)
	}

	// Within the lease window: no re-claim.
	withinLease := now.Add(1 * time.Minute)
	second, err := store.GetDueEnrollments(withinLease)
	if err != nil {
		t.Fatalf("second GetDueEnrollments: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("within-lease claim = %d rows, want 0 (double-drive)", len(second))
	}

	// After the lease has expired: re-claim so the crashed enrollment can
	// resume. flowClaimLease is 5min; jump 10min to be well past.
	afterLease := now.Add(10 * time.Minute)
	third, err := store.GetDueEnrollments(afterLease)
	if err != nil {
		t.Fatalf("third GetDueEnrollments: %v", err)
	}
	if len(third) != 1 {
		t.Fatalf("post-lease re-claim = %d rows, want 1 (enrollment stranded)", len(third))
	}
	if third[0].ID != id {
		t.Fatalf("post-lease re-claim id = %q, want %q", third[0].ID, id)
	}

	// claimed_at was refreshed to the new claim time so future callers
	// track from the fresh anchor.
	ca := getClaimedAt(t, store.db, id)
	if ca == nil {
		t.Fatal("claimed_at NULL after re-claim")
	}
	if delta := ca.Sub(afterLease); delta < -time.Second || delta > time.Second {
		t.Fatalf("claimed_at after re-claim delta = %v, want ~0", delta)
	}
}

// TestAdvanceEnrollment_ClearsClaimedAt verifies that once processing
// completes the intermediate step, the claim marker is cleared. Without
// this the row would look "stale-claimed" from lease's point of view on
// its very next tick.
func TestAdvanceEnrollment_ClearsClaimedAt(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", &now, &now)

	next := now.Add(time.Hour)
	if err := store.AdvanceEnrollment(id, 1, &next); err != nil {
		t.Fatalf("AdvanceEnrollment: %v", err)
	}
	if ca := getClaimedAt(t, store.db, id); ca != nil {
		t.Fatalf("claimed_at = %v after advance, want NULL", ca)
	}
}

// TestCompleteEnrollment_ClearsClaimedAt is the same guarantee for the
// terminal path.
func TestCompleteEnrollment_ClearsClaimedAt(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", nil, &now)

	if err := store.CompleteEnrollment(id); err != nil {
		t.Fatalf("CompleteEnrollment: %v", err)
	}
	if ca := getClaimedAt(t, store.db, id); ca != nil {
		t.Fatalf("claimed_at = %v after complete, want NULL", ca)
	}
}

// TestStopEnrollment_ClearsClaimedAt covers the stop terminal path.
func TestStopEnrollment_ClearsClaimedAt(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", nil, &now)

	if err := store.StopEnrollment(id); err != nil {
		t.Fatalf("StopEnrollment: %v", err)
	}
	if ca := getClaimedAt(t, store.db, id); ca != nil {
		t.Fatalf("claimed_at = %v after stop, want NULL", ca)
	}
}

// TestFailEnrollment_ClearsClaimedAt covers the fail terminal path.
func TestFailEnrollment_ClearsClaimedAt(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", nil, &now)

	if err := store.FailEnrollment(id); err != nil {
		t.Fatalf("FailEnrollment: %v", err)
	}
	if ca := getClaimedAt(t, store.db, id); ca != nil {
		t.Fatalf("claimed_at = %v after fail, want NULL", ca)
	}
}

// TestGetDueEnrollments_DoesNotPickFreshClaimedRow verifies that a claimed
// row (next_run_at=NULL, claimed_at recent) is NOT returned by a call whose
// `now` is within the lease window — the very guarantee issue #257 relied
// on. Regression pin for the concurrency fix.
func TestGetDueEnrollments_DoesNotPickFreshClaimedRow(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	now := time.Now().UTC()
	// Pre-existing claimed row: next_run_at NULL, fresh claim.
	insertActiveEnrollment(t, store.db, "flow-x", "contact-x", nil, &now)

	claimed, err := store.GetDueEnrollments(now.Add(30 * time.Second))
	if err != nil {
		t.Fatalf("GetDueEnrollments: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("claimed = %d, want 0 (fresh claim must not be re-picked within lease)", len(claimed))
	}
}

// TestGetDueEnrollments_PicksNullClaimNullNext verifies edge case: an
// enrollment with next_run_at=NULL AND claimed_at=NULL (e.g. from a
// pre-migration row, or from requeueClaimed writing NULL then crash) is
// treated as stranded and picked up immediately. Without this branch the
// row cannot recover at all.
func TestGetDueEnrollments_PicksNullClaimNullNext(t *testing.T) {
	store, _, _ := newFlowLeaseEnv(t)

	// Stranded row: next_run_at=NULL, claimed_at=NULL.
	id := insertActiveEnrollment(t, store.db, "flow-x", "contact-x", nil, nil)

	now := time.Now().UTC()
	claimed, err := store.GetDueEnrollments(now)
	if err != nil {
		t.Fatalf("GetDueEnrollments: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != id {
		t.Fatalf("claimed = %+v, want [%s] (stranded rows must be recoverable)", claimed, id)
	}
}

// TestTick_RepicksAfterSimulatedCrash is the end-to-end mirror of the
// bug: an executor claims an enrollment (in-mem simulated via
// GetDueEnrollments + no advance = "process died"), and a later Tick after
// the lease must reprocess it to completion. Mirrors the pattern of
// TestTickRearmSemanticsPreserved but for the crash-and-recover case.
func TestTick_RepicksAfterSimulatedCrash(t *testing.T) {
	store, executor, mailer := newFlowLeaseEnv(t)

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
	e, err := store.EnrollContact(f.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate: caller claims the row then crashes before advancing.
	stale := time.Now().UTC().Add(-15 * time.Minute)
	if _, err := store.db.Exec(
		"UPDATE flow_enrollments SET next_run_at = NULL, claimed_at = ? WHERE id = ?",
		stale, e.ID,
	); err != nil {
		t.Fatalf("simulate stale claim: %v", err)
	}

	// A tick now — well past the 5min lease — must reprocess.
	executor.Tick()

	if got := mailer.count(); got != 1 {
		t.Fatalf("mailer.count = %d, want 1 (crash-recovery did not re-drive)", got)
	}
	enr, err := store.GetEnrollmentsByFlow(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if enr[0].Status != "completed" {
		t.Fatalf("status = %q, want completed", enr[0].Status)
	}
}

// TestFlowExecutorStart_SweepsStrandedOnStartup verifies the startup sweep:
// enrollments left in the crashed state (next_run_at NULL, claimed_at stale
// or NULL) at process start must be re-armed so the very first Tick picks
// them up — not deferred until the lease naturally expires later.
func TestFlowExecutorStart_SweepsStrandedOnStartup(t *testing.T) {
	store, executor, _ := newFlowLeaseEnv(t)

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
	e, err := store.EnrollContact(f.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate: a prior instance crashed mid-claim (10 min ago — beyond
	// the 5 min lease). Row is stranded.
	stale := time.Now().UTC().Add(-10 * time.Minute)
	if _, err := store.db.Exec(
		"UPDATE flow_enrollments SET next_run_at = NULL, claimed_at = ? WHERE id = ?",
		stale, e.ID,
	); err != nil {
		t.Fatalf("simulate stale claim: %v", err)
	}

	// Startup sweep: an instance method callers can invoke before Start's
	// ticker loop. Must re-arm next_run_at so the next Tick sees it as due.
	if err := sweepStrandedClaimsForTest(executor); err != nil {
		t.Fatalf("SweepStrandedClaims: %v", err)
	}

	nr := getNextRunAt(t, store.db, e.ID)
	if nr == nil {
		t.Fatal("next_run_at NULL after sweep — row still stranded")
	}
	ca := getClaimedAt(t, store.db, e.ID)
	if ca != nil {
		t.Fatalf("claimed_at = %v after sweep, want NULL", ca)
	}
}
