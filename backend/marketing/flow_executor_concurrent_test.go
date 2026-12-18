package marketing

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jenslaufer/launch-kit/urlguard"
	_ "modernc.org/sqlite"
)

// newFlowExecutorConcurrentEnv builds a flow executor backed by a filesystem
// SQLite DB (WAL) so concurrent writes can run across multiple connections.
func newFlowExecutorConcurrentEnv(t *testing.T) (*Store, *FlowExecutor) {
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
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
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
	executor := NewFlowExecutor(store, &recordMailer{}, "http://test")
	return store, executor
}

// TestConcurrentEnrollmentsIncrementCounter mimics N enrollments each running
// a `set: counter + 1` step concurrently on the same contact+key. Without an
// atomic UPSERT the read-modify-write race silently drops increments.
func TestConcurrentEnrollmentsIncrementCounter(t *testing.T) {
	store, executor := newFlowExecutorConcurrentEnv(t)

	c, err := store.CreateContact("alice@example.com", "Alice", "api")
	if err != nil {
		t.Fatal(err)
	}

	const N = 50
	var wg sync.WaitGroup
	errs := make(chan error, N)
	wg.Add(N)
	for i := 0; i < N; i++ {
		go func() {
			defer wg.Done()
			e := &FlowEnrollment{ContactID: c.ID}
			// applySet is the unguarded mutation primitive; this test targets the
			// atomic-UPSERT increment under concurrency, not the flow_step_log
			// idempotency guard (which keys on enrollment_id and would collapse
			// these 50 fake same-ID enrollments to one).
			if err := executor.applySet(store, e, "counter + 1"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("executeSet: %v", e)
	}

	val, err := store.GetContactProperty(c.ID, "counter")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if val != "50" {
		t.Fatalf("counter = %q, want 50 (lost-update race)", val)
	}
}
