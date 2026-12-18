package audit

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newTestLog(t *testing.T) (*Log, *sql.DB) {
	t.Helper()
	db := newTestDB(t)
	l, err := NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	return l, db
}

func TestNewLog_CreatesTable(t *testing.T) {
	l, db := newTestLog(t)
	_ = l

	var name string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='audit_logs'").Scan(&name)
	if err != nil {
		t.Fatal("audit_logs table not created")
	}
}

func TestRecord_StoresEntry(t *testing.T) {
	l, _ := newTestLog(t)

	err := l.Record(Entry{
		TenantID: "t1",
		Actor:    "admin@test.com",
		ActorID:  "u1",
		Action:   ActionLoginSuccess,
		Target:   "admin@test.com",
		TargetID: "u1",
		Result:   ResultSuccess,
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}

	entries, err := l.Query("t1", "", 100)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}

	e := entries[0]
	if e.TenantID != "t1" {
		t.Errorf("TenantID = %q, want %q", e.TenantID, "t1")
	}
	if e.Actor != "admin@test.com" {
		t.Errorf("Actor = %q, want %q", e.Actor, "admin@test.com")
	}
	if e.Action != ActionLoginSuccess {
		t.Errorf("Action = %q, want %q", e.Action, ActionLoginSuccess)
	}
	if e.Result != ResultSuccess {
		t.Errorf("Result = %q, want %q", e.Result, ResultSuccess)
	}
}

func TestRecord_HasTimestamp(t *testing.T) {
	l, _ := newTestLog(t)

	before := time.Now().UTC().Add(-time.Second)
	l.Record(Entry{
		TenantID: "t1",
		Actor:    "user@test.com",
		Action:   ActionLoginSuccess,
		Result:   ResultSuccess,
	})
	after := time.Now().UTC().Add(time.Second)

	entries, _ := l.Query("t1", "", 100)
	if len(entries) != 1 {
		t.Fatal("expected 1 entry")
	}
	if entries[0].Timestamp.Before(before) || entries[0].Timestamp.After(after) {
		t.Errorf("Timestamp %v not between %v and %v", entries[0].Timestamp, before, after)
	}
}

func TestRecord_HasID(t *testing.T) {
	l, _ := newTestLog(t)

	l.Record(Entry{TenantID: "t1", Actor: "u", Action: ActionLoginSuccess, Result: ResultSuccess})

	entries, _ := l.Query("t1", "", 100)
	if entries[0].ID == "" {
		t.Error("ID should not be empty")
	}
}

func TestRecord_AuthEvents(t *testing.T) {
	l, _ := newTestLog(t)

	tests := []struct {
		name   string
		action Action
		result Result
	}{
		{"login success", ActionLoginSuccess, ResultSuccess},
		{"login failure", ActionLoginFailed, ResultFailure},
		{"logout", ActionLogout, ResultSuccess},
		{"password reset request", ActionPasswordResetRequest, ResultSuccess},
		{"password reset", ActionPasswordReset, ResultSuccess},
		{"token create", ActionTokenCreate, ResultSuccess},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := l.Record(Entry{
				TenantID: "t1",
				Actor:    "user@test.com",
				ActorID:  "u1",
				Action:   tt.action,
				Target:   "user@test.com",
				TargetID: "u1",
				Result:   tt.result,
			})
			if err != nil {
				t.Fatalf("Record(%s): %v", tt.action, err)
			}
		})
	}
}

func TestRecord_AdminActions(t *testing.T) {
	l, _ := newTestLog(t)

	tests := []struct {
		name   string
		action Action
	}{
		{"tenant create", ActionTenantCreate},
		{"tenant update", ActionTenantUpdate},
		{"tenant delete", ActionTenantDelete},
		{"contact import", ActionContactImport},
		{"tenant export", ActionTenantExport},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := l.Record(Entry{
				TenantID: "t1",
				Actor:    "admin@test.com",
				ActorID:  "a1",
				Action:   tt.action,
				Target:   "some-target",
				TargetID: "target-id",
				Result:   ResultSuccess,
			})
			if err != nil {
				t.Fatalf("Record(%s): %v", tt.action, err)
			}
		})
	}
}

func TestRecord_EntryFields(t *testing.T) {
	l, _ := newTestLog(t)

	l.Record(Entry{
		TenantID: "t1",
		Actor:    "admin@test.com",
		ActorID:  "uid-1",
		Action:   ActionTenantCreate,
		Target:   "new-tenant",
		TargetID: "tid-2",
		Result:   ResultSuccess,
		Detail:   "slug=demo",
	})

	entries, _ := l.Query("t1", "", 100)
	e := entries[0]

	if e.TenantID != "t1" {
		t.Errorf("TenantID = %q", e.TenantID)
	}
	if e.Actor != "admin@test.com" {
		t.Errorf("Actor = %q", e.Actor)
	}
	if e.ActorID != "uid-1" {
		t.Errorf("ActorID = %q", e.ActorID)
	}
	if e.Action != ActionTenantCreate {
		t.Errorf("Action = %q", e.Action)
	}
	if e.Target != "new-tenant" {
		t.Errorf("Target = %q", e.Target)
	}
	if e.TargetID != "tid-2" {
		t.Errorf("TargetID = %q", e.TargetID)
	}
	if e.Result != ResultSuccess {
		t.Errorf("Result = %q", e.Result)
	}
	if e.Detail != "slug=demo" {
		t.Errorf("Detail = %q", e.Detail)
	}
}

func TestQuery_FiltersByTenant(t *testing.T) {
	l, _ := newTestLog(t)

	l.Record(Entry{TenantID: "t1", Actor: "a", Action: ActionLoginSuccess, Result: ResultSuccess})
	l.Record(Entry{TenantID: "t2", Actor: "b", Action: ActionLoginSuccess, Result: ResultSuccess})
	l.Record(Entry{TenantID: "t1", Actor: "c", Action: ActionLogout, Result: ResultSuccess})

	entries, err := l.Query("t1", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries for t1, want 2", len(entries))
	}

	entries, err = l.Query("t2", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries for t2, want 1", len(entries))
	}
}

func TestQuery_FiltersByAction(t *testing.T) {
	l, _ := newTestLog(t)

	l.Record(Entry{TenantID: "t1", Actor: "a", Action: ActionLoginSuccess, Result: ResultSuccess})
	l.Record(Entry{TenantID: "t1", Actor: "b", Action: ActionLoginFailed, Result: ResultFailure})
	l.Record(Entry{TenantID: "t1", Actor: "c", Action: ActionLogout, Result: ResultSuccess})

	entries, err := l.Query("t1", string(ActionLoginFailed), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	if entries[0].Action != ActionLoginFailed {
		t.Errorf("Action = %q, want %q", entries[0].Action, ActionLoginFailed)
	}
}

func TestQuery_LimitsResults(t *testing.T) {
	l, _ := newTestLog(t)

	for i := 0; i < 10; i++ {
		l.Record(Entry{TenantID: "t1", Actor: "a", Action: ActionLoginSuccess, Result: ResultSuccess})
	}

	entries, _ := l.Query("t1", "", 3)
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
}

func TestQuery_OrdersByTimestampDesc(t *testing.T) {
	l, _ := newTestLog(t)

	l.Record(Entry{TenantID: "t1", Actor: "first", Action: ActionLoginSuccess, Result: ResultSuccess})
	l.Record(Entry{TenantID: "t1", Actor: "second", Action: ActionLoginSuccess, Result: ResultSuccess})

	entries, _ := l.Query("t1", "", 100)
	if entries[0].Actor != "second" {
		t.Errorf("expected most recent first, got Actor=%q", entries[0].Actor)
	}
}
