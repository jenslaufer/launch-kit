package marketing

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

func newConcurrentTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "adjust.db")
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
	return NewStore(db)
}

func TestAdjustContactPropertyConcurrent(t *testing.T) {
	s := newConcurrentTestStore(t)
	c, err := s.CreateContact("a@example.com", "A", "api")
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
			if _, err := s.AdjustContactProperty(c.ID, "counter", 1); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("adjust error: %v", e)
	}

	val, err := s.GetContactProperty(c.ID, "counter")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if val != "50" {
		t.Fatalf("counter = %q, want 50", val)
	}
}

func TestAdjustContactPropertyNonNumericTreatedAsZero(t *testing.T) {
	s := newConcurrentTestStore(t)
	c, _ := s.CreateContact("b@example.com", "B", "api")
	if err := s.SetContactProperty(c.ID, "k", "notanumber"); err != nil {
		t.Fatal(err)
	}
	newVal, err := s.AdjustContactProperty(c.ID, "k", 5)
	if err != nil {
		t.Fatalf("adjust: %v", err)
	}
	if newVal != 5 {
		t.Fatalf("newVal = %d, want 5", newVal)
	}
}

func TestAdjustContactPropertyNegativeDelta(t *testing.T) {
	s := newConcurrentTestStore(t)
	c, _ := s.CreateContact("c@example.com", "C", "api")
	s.SetContactProperty(c.ID, "k", "10")
	newVal, err := s.AdjustContactProperty(c.ID, "k", -3)
	if err != nil {
		t.Fatal(err)
	}
	if newVal != 7 {
		t.Fatalf("newVal = %d, want 7", newVal)
	}
}
