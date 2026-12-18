package marketing

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/urlguard"
)

// fastForwardEnrollment moves an enrollment's next_run_at into the past so the
// next Tick() picks it up immediately. Used to drive the persistence-based
// retry loop without sleeping.
func fastForwardEnrollment(t *testing.T, db *sql.DB, enrollmentID string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Minute)
	if _, err := db.Exec(
		"UPDATE flow_enrollments SET next_run_at = ? WHERE id = ?",
		past, enrollmentID,
	); err != nil {
		t.Fatalf("fast-forward: %v", err)
	}
}

func enrollmentByID(t *testing.T, db *sql.DB, id string) FlowEnrollment {
	t.Helper()
	var e FlowEnrollment
	var nextRunAt, completedAt sql.NullTime
	err := db.QueryRow(
		`SELECT id, flow_id, contact_id, tenant_id, current_step, status,
		        enrolled_at, next_run_at, completed_at,
		        COALESCE(journey_chain, ''), COALESCE(webhook_attempt, 0)
		 FROM flow_enrollments WHERE id = ?`, id,
	).Scan(&e.ID, &e.FlowID, &e.ContactID, &e.TenantID, &e.CurrentStep, &e.Status,
		&e.EnrolledAt, &nextRunAt, &completedAt, &e.JourneyChain, &e.WebhookAttempt)
	if err != nil {
		t.Fatalf("load enrollment %s: %v", id, err)
	}
	if nextRunAt.Valid {
		e.NextRunAt = &nextRunAt.Time
	}
	if completedAt.Valid {
		e.CompletedAt = &completedAt.Time
	}
	return e
}

func webhookLogRowsFor(t *testing.T, db *sql.DB, enrollmentID string) []FlowWebhookLogEntry {
	t.Helper()
	rows, err := db.Query(
		`SELECT id, COALESCE(tenant_id,''), enrollment_id, step_index, url_host,
		        status_code, attempt, error, at
		 FROM flow_webhook_log WHERE enrollment_id = ? ORDER BY attempt ASC`,
		enrollmentID,
	)
	if err != nil {
		t.Fatalf("query webhook log: %v", err)
	}
	defer rows.Close()
	var out []FlowWebhookLogEntry
	for rows.Next() {
		var e FlowWebhookLogEntry
		if err := rows.Scan(&e.ID, &e.TenantID, &e.EnrollmentID, &e.StepIndex,
			&e.URLHost, &e.StatusCode, &e.Attempt, &e.Error, &e.At); err != nil {
			t.Fatalf("scan webhook log: %v", err)
		}
		out = append(out, e)
	}
	return out
}

// TestWebhook_NoBlockingSleepInTick proves a single tick over many enrollments
// hitting a failing webhook does NOT sleep through the in-loop backoff. The
// pre-fix in-loop time.Sleep(1s+2s+4s) per enrollment would blow this bound
// for even one enrollment, never mind ten.
func TestWebhook_NoBlockingSleepInTick(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(503)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	yamlDef := fmt.Sprintf(`
flow: bench
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, ts.URL)
	f, err := store.CreateFlow("bench", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatalf("create flow: %v", err)
	}

	var enrollmentIDs []string
	for i := 0; i < 10; i++ {
		c, err := store.CreateContact(fmt.Sprintf("user%d@example.com", i), fmt.Sprintf("U%d", i), "api")
		if err != nil {
			t.Fatalf("create contact: %v", err)
		}
		e, err := store.EnrollContact(f.ID, c.ID)
		if err != nil {
			t.Fatalf("enroll: %v", err)
		}
		enrollmentIDs = append(enrollmentIDs, e.ID)
	}

	start := time.Now().UTC()
	executor.Tick()
	elapsed := time.Since(start)

	if elapsed > 500*time.Millisecond {
		t.Errorf("Tick took %v, want < 500ms (in-loop sleep would be ~7s+)", elapsed)
	}

	for _, id := range enrollmentIDs {
		e := enrollmentByID(t, store.db, id)
		if e.WebhookAttempt != 1 {
			t.Errorf("enrollment %s: webhook_attempt = %d, want 1", id, e.WebhookAttempt)
		}
		// next_run_at must be set (deferred, not advanced) and scheduled
		// after the tick started — proving the backoff was applied rather
		// than immediate re-run.
		if e.NextRunAt == nil || e.NextRunAt.Before(start) {
			t.Errorf("enrollment %s: next_run_at = %v, want >= %v (deferred via backoff)", id, e.NextRunAt, start)
		}
	}
}

// TestWebhook_RetriesAcrossTicks exercises the full retry chain: 4 attempts
// across 4 ticks, each persisted, finally exhausted and step advanced.
func TestWebhook_RetriesAcrossTicks(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(503)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := fmt.Sprintf(`
flow: retry-across-ticks
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("retry-across-ticks", "", "signup", nil, yamlDef, "active")
	enr, _ := store.EnrollContact(f.ID, c.ID)

	for i := 0; i < 4; i++ {
		executor.Tick()
		fastForwardEnrollment(t, store.db, enr.ID)
	}

	if attempts.Load() != 4 {
		t.Errorf("server attempts = %d, want 4", attempts.Load())
	}

	final := enrollmentByID(t, store.db, enr.ID)
	if final.WebhookAttempt != 0 {
		t.Errorf("webhook_attempt = %d, want 0 after exhaustion", final.WebhookAttempt)
	}
	if final.CurrentStep <= 0 && final.Status == "active" {
		t.Errorf("enrollment did not advance past webhook step: step=%d status=%s", final.CurrentStep, final.Status)
	}

	rows := webhookLogRowsFor(t, store.db, enr.ID)
	if len(rows) != 4 {
		t.Fatalf("flow_webhook_log rows = %d, want 4", len(rows))
	}
	for i, row := range rows {
		if row.Attempt != i {
			t.Errorf("row %d: attempt = %d, want %d", i, row.Attempt, i)
		}
	}
}

// TestWebhook_SuccessAfterRetry proves a 500 then 200 sequence concludes
// correctly: step advanced, attempt reset, two log rows.
func TestWebhook_SuccessAfterRetry(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := fmt.Sprintf(`
flow: success-after-retry
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("success-after-retry", "", "signup", nil, yamlDef, "active")
	enr, _ := store.EnrollContact(f.ID, c.ID)

	// Tick 1: 500 → defer
	executor.Tick()
	mid := enrollmentByID(t, store.db, enr.ID)
	if mid.WebhookAttempt != 1 {
		t.Errorf("after tick 1: webhook_attempt = %d, want 1", mid.WebhookAttempt)
	}
	if mid.NextRunAt == nil {
		t.Errorf("after tick 1: next_run_at is nil, want set")
	}

	fastForwardEnrollment(t, store.db, enr.ID)

	// Tick 2: 200 → advance
	executor.Tick()
	final := enrollmentByID(t, store.db, enr.ID)
	if final.WebhookAttempt != 0 {
		t.Errorf("after tick 2: webhook_attempt = %d, want 0 (reset)", final.WebhookAttempt)
	}
	if final.Status != "completed" {
		t.Errorf("after tick 2: status = %q, want completed", final.Status)
	}

	rows := webhookLogRowsFor(t, store.db, enr.ID)
	if len(rows) != 2 {
		t.Fatalf("log rows = %d, want 2", len(rows))
	}
	if rows[0].Attempt != 0 || rows[0].StatusCode != 500 {
		t.Errorf("row 0: attempt=%d status=%d, want 0/500", rows[0].Attempt, rows[0].StatusCode)
	}
	if rows[1].Attempt != 1 || rows[1].StatusCode != 200 {
		t.Errorf("row 1: attempt=%d status=%d, want 1/200", rows[1].Attempt, rows[1].StatusCode)
	}
}

// TestWebhook_BackoffCap verifies the backoff is capped at maxWebhookBackoff
// even with absurdly large baseDelay.
func TestWebhook_BackoffCap(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Hour)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	yamlDef := fmt.Sprintf(`
flow: backoff-cap
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("backoff-cap", "", "signup", nil, yamlDef, "active")
	enr, _ := store.EnrollContact(f.ID, c.ID)

	for i := 0; i < 4; i++ {
		before := time.Now().UTC()
		executor.Tick()
		e := enrollmentByID(t, store.db, enr.ID)
		// On the final (exhausted) attempt next_run_at is nil.
		if e.NextRunAt != nil {
			delta := e.NextRunAt.Sub(before)
			if delta > maxWebhookBackoff+time.Second {
				t.Errorf("tick %d: backoff delta %v exceeds cap %v", i, delta, maxWebhookBackoff)
			}
		}
		fastForwardEnrollment(t, store.db, enr.ID)
	}
}

// TestWebhook_LogDoesNotLeakPath proves only the host is persisted; full URL,
// path, query, and userinfo never appear in any log row column.
func TestWebhook_LogDoesNotLeakPath(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)
	// Default safe client; DNS for .invalid will fail at dial time.
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")

	const target = "https://user:pass@example.invalid/secret/path?token=abc"
	yamlDef := fmt.Sprintf(`
flow: leak-test
trigger: event(signup)
steps:
  - webhook: "%s"
    method: POST
    body:
      k: "v"
  - stop
`, target)
	f, err := store.CreateFlow("leak-test", "", "signup", nil, yamlDef, "active")
	if err != nil {
		t.Fatalf("create flow: %v", err)
	}
	enr, _ := store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	rows := webhookLogRowsFor(t, store.db, enr.ID)
	if len(rows) == 0 {
		t.Fatal("expected at least one webhook log row")
	}
	row := rows[0]
	if row.URLHost != "example.invalid" {
		t.Errorf("url_host = %q, want %q", row.URLHost, "example.invalid")
	}
	banned := []string{"user:pass", "user", "pass", "secret", "/secret/path", "token=", "abc", target}
	allFields := []string{row.URLHost, row.Error}
	for _, b := range banned {
		// host check: "user" appears in some hostnames, but not in "example.invalid"
		for _, f := range allFields {
			if b == "user" || b == "pass" || b == "abc" {
				if strings.Contains(f, b) {
					t.Errorf("column leaked %q: field=%q", b, f)
				}
				continue
			}
			if strings.Contains(f, b) {
				t.Errorf("column leaked %q: field=%q", b, f)
			}
		}
	}
}

// TestWebhook_IsolationOneSlowEndpointDoesNotStallOthers proves a slow
// webhook for one tenant/flow does not delay processing of another.
func TestWebhook_IsolationOneSlowEndpointDoesNotStallOthers(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.WriteHeader(200)
	}))
	defer slow.Close()

	var fastHits atomic.Int32
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fastHits.Add(1)
		w.WriteHeader(200)
	}))
	defer fast.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	// Short per-attempt timeout so the slow endpoint doesn't anchor wall time.
	executor.SetHTTPClient(urlguard.NewSafeHTTPClient(2 * time.Second))
	executor.SetWebhookRetryDelay(time.Millisecond)

	cA, _ := store.CreateContact("a@example.com", "A", "api")
	cB, _ := store.CreateContact("b@example.com", "B", "api")

	yamlA := fmt.Sprintf(`
flow: slow-flow
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, slow.URL)
	yamlB := fmt.Sprintf(`
flow: fast-flow
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      k: "v"
  - stop
`, fast.URL)

	fA, _ := store.CreateFlow("slow-flow", "", "signup", nil, yamlA, "active")
	fB, _ := store.CreateFlow("fast-flow", "", "signup", nil, yamlB, "active")
	store.EnrollContact(fA.ID, cA.ID)
	store.EnrollContact(fB.ID, cB.ID)

	start := time.Now()
	executor.Tick()
	elapsed := time.Since(start)

	if elapsed > 15*time.Second {
		t.Errorf("Tick took %v, want < 15s", elapsed)
	}

	enrollmentsB, _ := store.GetEnrollmentsByFlow(fB.ID)
	if len(enrollmentsB) != 1 || enrollmentsB[0].Status != "completed" {
		t.Errorf("fast-flow enrollment status = %+v, want completed", enrollmentsB)
	}
	if fastHits.Load() != 1 {
		t.Errorf("fast endpoint hits = %d, want 1", fastHits.Load())
	}
}
