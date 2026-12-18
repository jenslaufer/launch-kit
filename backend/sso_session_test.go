package main

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

func TestSSOSessionTTL(t *testing.T) {
	for _, tc := range []struct {
		env     string
		want    time.Duration
		wantErr bool
	}{
		{"", 12 * time.Hour, false},
		{"30m", 30 * time.Minute, false},
		{"8h", 8 * time.Hour, false},
		{"abc", 0, true},
		{"12", 0, true}, // a bare number has no unit
		{"0s", 0, true},
		{"-1h", 0, true},
	} {
		t.Setenv("SSO_SESSION_TTL", tc.env)
		got, err := ssoSessionTTL()
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), "SSO_SESSION_TTL") {
				t.Errorf("SSO_SESSION_TTL=%q: err = %v, want an error naming the variable", tc.env, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("SSO_SESSION_TTL=%q: got %v, %v; want %v", tc.env, got, err, tc.want)
		}
	}
}

func TestNewFederationHandlerWiresSessionTTL(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	h := newFederationHandler("cid", "secret", "https://auth.example", iam.NewStore(db), tenant.NewStore(db), nil, 90*time.Minute)
	if h.SessionTTL != 90*time.Minute {
		t.Errorf("SessionTTL = %v, want 90m", h.SessionTTL)
	}
}

func columnNames(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		rows.Scan(&n)
		cols[n] = true
	}
	return cols
}

func TestMigrateCreatesSessionsAndAuthTime(t *testing.T) {
	db := productionSchemaDB(t)
	for _, c := range []string{"id_hash", "tenant_id", "user_id", "auth_time", "expires_at"} {
		if !columnNames(t, db, "sessions")[c] {
			t.Errorf("sessions lacks column %q", c)
		}
	}
	for _, table := range []string{"auth_codes", "refresh_tokens"} {
		if !columnNames(t, db, table)["auth_time"] {
			t.Errorf("%s lacks auth_time", table)
		}
	}
}

// An existing database from before #352 gains auth_time on both tables.
func TestMigrateAddsAuthTimeToLegacyTables(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`
		CREATE TABLE auth_codes (code TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
			user_id TEXT NOT NULL, redirect_uri TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', nonce TEXT NOT NULL DEFAULT '',
			code_challenge TEXT NOT NULL DEFAULT '', code_challenge_method TEXT NOT NULL DEFAULT '',
			expires_at DATETIME NOT NULL, used INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE refresh_tokens (token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
			user_id TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
		INSERT INTO refresh_tokens (token, client_id, user_id, expires_at) VALUES ('old', 'c', 'u', '2099-01-01');
	`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"auth_codes", "refresh_tokens"} {
		if !columnNames(t, db, table)["auth_time"] {
			t.Errorf("%s lacks auth_time after migrate", table)
		}
	}
	var at int64
	if err := db.QueryRow("SELECT auth_time FROM refresh_tokens WHERE token = 'old'").Scan(&at); err != nil || at != 0 {
		t.Errorf("legacy row auth_time = %d, %v; want 0", at, err)
	}
}

func TestTenantDeleteRemovesSessions(t *testing.T) {
	db := productionSchemaDB(t)
	tenants := tenant.NewStore(db)
	doomed, err := tenants.Create("doomed", "Doomed")
	if err != nil {
		t.Fatal(err)
	}
	kept, err := tenants.Create("kept", "Kept")
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range []*tenant.Tenant{doomed, kept} {
		s := iam.NewStore(db).ForTenant(tn.ID)
		u, err := s.CreateUser("u@example.com", "secret12", "U")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateSession(u.ID, time.Now().Unix(), time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if err := tenants.Delete(doomed.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM sessions WHERE tenant_id = ?", doomed.ID).Scan(&n)
	if n != 0 {
		t.Errorf("deleted tenant keeps %d sessions", n)
	}
	db.QueryRow("SELECT COUNT(*) FROM sessions WHERE tenant_id = ?", kept.ID).Scan(&n)
	if n != 1 {
		t.Errorf("other tenant sessions = %d, want 1", n)
	}
}
