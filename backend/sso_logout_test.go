package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMigrateCreatesLogoutColumns(t *testing.T) {
	db := productionSchemaDB(t)
	for table, col := range map[string]string{
		"auth_codes":     "session_id",
		"refresh_tokens": "session_id",
		"clients":        "post_logout_redirect_uris",
	} {
		if !columnNames(t, db, table)[col] {
			t.Errorf("%s lacks %s", table, col)
		}
	}
}

// A database from before #353 gains the logout columns; old rows get no
// session and an empty post-logout list.
func TestMigrateAddsLogoutColumnsToLegacyTables(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`
		CREATE TABLE clients (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', secret_hash TEXT NOT NULL,
			name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at DATETIME NOT NULL);
		CREATE TABLE refresh_tokens (token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
			user_id TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
		INSERT INTO clients (id, secret_hash, name, redirect_uris, created_at) VALUES ('c', 'h', 'App', '[]', '2026-01-01');
		INSERT INTO refresh_tokens (token, client_id, user_id, expires_at) VALUES ('old', 'c', 'u', '2099-01-01');
	`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	var sid, uris string
	if err := db.QueryRow("SELECT session_id FROM refresh_tokens WHERE token = 'old'").Scan(&sid); err != nil || sid != "" {
		t.Errorf("legacy refresh session_id = %q, %v; want empty", sid, err)
	}
	if err := db.QueryRow("SELECT post_logout_redirect_uris FROM clients WHERE id = 'c'").Scan(&uris); err != nil || uris != "[]" {
		t.Errorf("legacy client post_logout_redirect_uris = %q, %v; want []", uris, err)
	}
}

// The confirmation form posts without the X-CSRF-Token header; the handler
// checks its own double-submit token, so the middleware must let it through.
func TestCSRFLogoutPOSTReachesHandler(t *testing.T) {
	reached := false
	handler := csrfGuard()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
	}))
	form := url.Values{"csrf_token": {"x"}}
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/logout", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if !reached {
		t.Fatalf("CSRF middleware blocked POST /logout: %d %s", rr.Code, rr.Body.String())
	}
}
