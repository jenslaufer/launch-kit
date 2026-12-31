package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
)

// Wiring of the personal API keys (#50): routes, CSRF exemption, rate limits,
// migration and the documented setting.

func TestAPIKeyRoutesAreRegistered(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`authMux.HandleFunc("/api-keys", iamHandler.APIKeys)`, `authMux.HandleFunc("/introspect", iamHandler.Introspect)`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("main.go lacks %s", want)
		}
	}
}

// The page checks its own form token; introspection authenticates the client.
func TestAPIKeyPostsPassCSRFGuard(t *testing.T) {
	for _, path := range []string{"/api-keys", "/introspect"} {
		if !slices.Contains(csrfExemptPaths, path) {
			t.Errorf("csrfExemptPaths lacks %s", path)
		}
		reached := false
		h := csrfGuard()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
		req := httptest.NewRequest(http.MethodPost, "/t/default/auth"+path, strings.NewReader("a=b"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: iam.SessionCookie, Value: "s"})
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !reached {
			t.Errorf("CSRF guard blocked POST %s", path)
		}
	}
}

func TestAPIKeyRateLimits(t *testing.T) {
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits[introspectPath] != 6000 || limits[clientAuthPath] != 20 {
		t.Errorf("defaults = %v and %v, want 6000 and 20", limits[introspectPath], limits[clientAuthPath])
	}
	t.Setenv("RATE_LIMIT_LOGIN", "7")
	t.Setenv("RATE_LIMIT_TOKEN", "9")
	t.Setenv("RATE_LIMIT_INTROSPECT", "50")
	if limits, err = authRateLimits(); err != nil {
		t.Fatal(err)
	}
	if limits["/api-keys"] != 7 || limits[clientAuthPath] != 9 || limits[introspectPath] != 50 {
		t.Errorf("limits = %v, want 7, 9 and 50", limits)
	}

	rl := NewRateLimiter(map[string]float64{"/api-keys": 1}, time.Minute)
	defer rl.Stop()
	do := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/t/default/auth/api-keys", strings.NewReader("a=b"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		rl.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, req)
		return rec
	}
	for i := range 3 {
		if rec := do(http.MethodGet); rec.Code != http.StatusOK {
			t.Fatalf("GET %d of the page limited: %d", i, rec.Code)
		}
	}
	do(http.MethodPost)
	if rec := do(http.MethodPost); rec.Code != http.StatusTooManyRequests || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("second POST = %d %s, want 429 text/html", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// An app has its own budget wherever it runs. Calls without a checked secret
// are counted per IP and client, so one caller's guesses block nobody else.
func TestIntrospectBudgets(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{introspectPath: 2, clientAuthPath: 1}, time.Minute)
	defer rl.Stop()
	from := func(ip string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/t/default/auth/introspect", nil)
		r.RemoteAddr = ip + ":1234"
		return r
	}
	for i, c := range []struct {
		ip, client    string
		authenticated bool
		want          bool
	}{
		{"192.0.2.1", "a", true, true},
		{"192.0.2.2", "a", true, true},
		{"192.0.2.3", "a", true, false}, // the app's budget, whatever the IP
		{"192.0.2.1", "b", true, true},  // another app on the same IP
		{"192.0.2.1", "a", false, true},
		{"192.0.2.1", "a", false, false},
		{"192.0.2.1", "b", false, true},
		{"192.0.2.2", "a", false, true},
		{"192.0.2.1", "", false, true},
		{"192.0.2.1", "", false, false},
	} {
		if got, _ := rl.IntrospectAllowed(from(c.ip), c.client, c.authenticated); got != c.want {
			t.Errorf("call %d %+v = %v", i, c, got)
		}
	}
}

func TestIntrospectLimitIsDocumentedAndPassedOn(t *testing.T) {
	for _, f := range []string{"docker-compose.yml", "deploy/docker-compose.prod.yml", "example/docker-compose.yml"} {
		if !strings.Contains(readRepoFile(t, f), "RATE_LIMIT_INTROSPECT:") {
			t.Errorf("%s does not pass RATE_LIMIT_INTROSPECT to the backend", f)
		}
	}
	for _, f := range []string{".env.example", "deploy/.env.example", "docs/api.md", "docs/deployment.md"} {
		if !strings.Contains(readRepoFile(t, f), "RATE_LIMIT_INTROSPECT") {
			t.Errorf("%s does not document RATE_LIMIT_INTROSPECT", f)
		}
	}
}

// A database from before the feature gains the setting, empty.
func TestMigrateAddsAPIKeyScopes(t *testing.T) {
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DROP TABLE api_keys",
		"ALTER TABLE clients DROP COLUMN api_key_scopes",
		"INSERT INTO clients (id, tenant_id, secret_hash, name, redirect_uris, created_at) VALUES ('c', 't1', 'h', 'App', '[]', CURRENT_TIMESTAMP)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for range 2 {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
	}
	c, err := iam.NewStore(db).ForTenant("t1").GetClient("c")
	if err != nil || c.APIKeyScopes == nil || len(c.APIKeyScopes) != 0 {
		t.Errorf("migrated client = %+v, %v; want empty api_key_scopes", c, err)
	}
	if _, err := db.Exec("SELECT 1 FROM api_keys"); err != nil {
		t.Error(err)
	}
}
