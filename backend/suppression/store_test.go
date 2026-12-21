package suppression

import (
	"errors"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

func TestNormalize(t *testing.T) {
	if got := Normalize("  X@Example.COM \n"); got != "x@example.com" {
		t.Errorf("Normalize = %q, want x@example.com", got)
	}
}

func TestStore_AddIsIdempotentAndNormalized(t *testing.T) {
	s := newTestStore(t)
	added, err := s.Add(Entry{Email: "X@Example.COM ", Reason: ReasonBounce, Source: SourceSES, MessageID: "m1"})
	if err != nil || !added {
		t.Fatalf("first add = %v, %v; want true", added, err)
	}
	added, err = s.Add(Entry{Email: "x@example.com", Reason: ReasonComplaint, Source: SourceSES, MessageID: "m2"})
	if err != nil || added {
		t.Fatalf("second add = %v, %v; want false", added, err)
	}
	got, err := s.Get("x@example.com")
	if err != nil || got == nil {
		t.Fatalf("Get: %v %v", got, err)
	}
	if got.Email != "x@example.com" || got.Reason != ReasonBounce || got.MessageID != "m1" || got.Source != SourceSES {
		t.Errorf("entry = %+v, want the first report kept", got)
	}
	if got, _ := s.Get(" X@EXAMPLE.com"); got == nil {
		t.Error("lookup is not normalized")
	}
	if got, err := s.Get("other@example.com"); got != nil || err != nil {
		t.Errorf("unknown address = %v, %v; want nil, nil", got, err)
	}
}

func TestStore_AddRejectsBadInput(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add(Entry{Email: " ", Reason: ReasonBounce}); err == nil {
		t.Error("empty email accepted")
	}
	if _, err := s.Add(Entry{Email: "a@example.com", Reason: "soft"}); err == nil {
		t.Error("unknown reason accepted")
	}
}

func TestStore_ListPagedAndDelete(t *testing.T) {
	s := newTestStore(t)
	for _, a := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		if _, err := s.Add(Entry{Email: a, Reason: ReasonBounce}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.List(2, 0)
	if err != nil || len(page) != 2 {
		t.Fatalf("page 1 = %v, %v; want 2 entries", page, err)
	}
	rest, err := s.List(2, 2)
	if err != nil || len(rest) != 1 {
		t.Fatalf("page 2 = %v, %v; want 1 entry", rest, err)
	}
	seen := map[string]bool{}
	for _, e := range append(page, rest...) {
		seen[e.Email] = true
	}
	if len(seen) != 3 {
		t.Errorf("pages overlap: %v", seen)
	}

	del, err := s.Delete(" B@Example.com")
	if err != nil || del == nil || del.Email != "b@example.com" {
		t.Fatalf("Delete = %+v, %v", del, err)
	}
	if got, _ := s.Get("b@example.com"); got != nil {
		t.Error("still suppressed after delete")
	}
	if _, err := s.Delete("b@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete err = %v, want ErrNotFound", err)
	}
	if empty, _ := s.List(10, 10); empty == nil || len(empty) != 0 {
		t.Errorf("past the end = %#v, want empty non-nil", empty)
	}
}

// --- Guard ---

func TestGuard_SkipsSuppressedAndAudits(t *testing.T) {
	db := newTestDB(t)
	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	log := newAuditLog(t, db)
	g := &Guard{Store: s, Audit: log}
	if _, err := s.Add(Entry{Email: "x@example.com", Reason: ReasonBounce, Source: SourceSES, MessageID: "ses-77"}); err != nil {
		t.Fatal(err)
	}
	entry, _ := s.Get("x@example.com")

	skip, err := g.Suppressed("tenant-a", "X@Example.COM ")
	if err != nil || !skip {
		t.Fatalf("Suppressed = %v, %v; want true", skip, err)
	}
	got, _ := log.Query("tenant-a", string(audit.ActionMailSuppressed), 10)
	if len(got) != 1 {
		t.Fatalf("%d audit entries, want 1", len(got))
	}
	a := got[0]
	// The entry lands in the sending tenant's log, which may be another
	// tenant than the one whose mail was reported: no message id there.
	if a.TargetID != entry.ID || strings.Contains(a.Detail, "ses-77") || !strings.Contains(a.Detail, "reason="+ReasonBounce) || !strings.Contains(a.Detail, "source="+SourceSES) {
		t.Errorf("audit = %+v, want target id %s, reason and source, no message id", a, entry.ID)
	}
	if strings.Contains(a.Actor+a.Target+a.Detail, "x@example.com") {
		t.Errorf("audit entry names the address: %+v", a)
	}

	skip, err = g.Suppressed("tenant-a", "ok@example.com")
	if err != nil || skip {
		t.Errorf("unlisted address: %v, %v; want false", skip, err)
	}
	if got, _ := log.Query("tenant-a", string(audit.ActionMailSuppressed), 10); len(got) != 1 {
		t.Errorf("%d audit entries after an allowed send, want still 1", len(got))
	}
}

// A failed lookup is returned, so the caller sends nothing.
func TestGuard_LookupErrorReturned(t *testing.T) {
	db := newTestDB(t)
	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := (&Guard{Store: s}).Suppressed("t", "x@example.com"); err == nil {
		t.Error("lookup on a closed DB returned no error")
	}
}

func TestStore_ManualReasonAndDefaultSource(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add(Entry{Email: "m@example.com", Reason: ReasonManual}); err != nil {
		t.Fatalf("manual reason rejected: %v", err)
	}
	got, _ := s.Get("m@example.com")
	if got == nil || got.Reason != ReasonManual || got.Source != SourceManual || got.MessageID != "" {
		t.Errorf("entry = %+v, want reason and source manual, no message id", got)
	}
}

// A table from the first release has ses_message_id and no source column.
// NewStore renames the column and marks the old rows as SES reports.
func TestNewStore_MigratesSESColumn(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec(`CREATE TABLE email_suppressions (
		email TEXT PRIMARY KEY, id TEXT NOT NULL UNIQUE, reason TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT '', ses_message_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO email_suppressions VALUES ('old@example.com', 'id-1', 'bounce', 'General', 'ses-old', '2026-12-21 08:00:00')`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the second run must change nothing
		if _, err := NewStore(db); err != nil {
			t.Fatalf("NewStore run %d: %v", i+1, err)
		}
	}
	s, _ := NewStore(db)
	got, err := s.Get("old@example.com")
	if err != nil || got == nil {
		t.Fatalf("old row lost: %v %v", got, err)
	}
	if got.MessageID != "ses-old" || got.Source != SourceSES || got.Detail != "General" {
		t.Errorf("migrated row = %+v, want message id ses-old, source ses", got)
	}
	if _, err := s.Add(Entry{Email: "new@example.com", Reason: ReasonManual}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("new@example.com"); got == nil || got.Source != SourceManual {
		t.Errorf("new row after migration = %+v, want source manual", got)
	}

	// A rollback to the first release must keep working: its queries name
	// ses_message_id and know nothing of source and message_id.
	var old string
	if err := db.QueryRow(`SELECT ses_message_id FROM email_suppressions WHERE email = 'old@example.com'`).Scan(&old); err != nil || old != "ses-old" {
		t.Errorf("old release read = %q, %v; want ses-old", old, err)
	}
	if _, err := db.Exec(`INSERT INTO email_suppressions (email, id, reason, detail, ses_message_id, created_at)
		VALUES ('rollback@example.com', 'id-2', 'bounce', '', 'ses-rb', '2026-12-21 09:00:00')`); err != nil {
		t.Errorf("old release insert: %v", err)
	}
}
