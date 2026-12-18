package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An existing database gets the segment settings with safe defaults (off, de)
// and the pending-confirmation table.
func TestMigrateAddsDoubleOptIn(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, UNIQUE(tenant_id, name));
		INSERT INTO segments (id, tenant_id, name, created_at) VALUES ('s1', 't1', 'old', '2026-01-01');`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var slug, locale string
	if err := db.QueryRow("SELECT confirm_mail_slug, confirm_locale FROM segments WHERE id = 's1'").Scan(&slug, &locale); err != nil {
		t.Fatal(err)
	}
	if slug != "" || locale != "de" {
		t.Errorf("existing segment = %q %q, want off and de", slug, locale)
	}
	if _, err := db.Exec("SELECT tenant_id, segment_id, email, name, attributes, token_hash, created_at, expires_at, last_mail_at FROM lead_confirmations LIMIT 0"); err != nil {
		t.Errorf("lead_confirmations missing or incomplete: %v", err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

// Every confirm token shares one per-IP bucket, so rotating tokens does not
// buy more guesses; the default is 10 per minute.
func TestRateLimitConfirmPathsShareOneBucket(t *testing.T) {
	t.Setenv("RATE_LIMIT_LEAD_CONFIRM", "")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(limits, 5*time.Minute)
	defer rl.Stop()
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	codes := map[int]int{}
	for i := 0; i < 12; i++ {
		method := http.MethodPost
		if i%2 == 0 {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "/t/acme/marketing/confirm/tok"+string(rune('a'+i)), nil)
		req.RemoteAddr = "9.9.9.9:1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		codes[w.Code]++
	}
	if codes[http.StatusOK] != 10 || codes[http.StatusTooManyRequests] != 2 {
		t.Errorf("codes = %v, want 10 allowed then 429", codes)
	}
}

func TestCSRFExemptsConfirmPath(t *testing.T) {
	for _, p := range csrfExemptPaths {
		if p == "/confirm/" {
			return
		}
	}
	t.Error("csrfExemptPaths lacks /confirm/: the confirm button POST would 403")
}

func TestMigrateAddsConfirmPageURL(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, UNIQUE(tenant_id, name));
		INSERT INTO segments (id, tenant_id, name, created_at) VALUES ('s1', 't1', 'old', '2026-01-01');`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var u string
	if err := db.QueryRow("SELECT confirm_page_url FROM segments WHERE id = 's1'").Scan(&u); err != nil {
		t.Fatal(err)
	}
	if u != "" {
		t.Errorf("existing segment page URL = %q, want empty", u)
	}
}

// The public confirm endpoint spends the same per-IP budget as the hosted
// confirm pages: 6 public POSTs plus 4 hosted GETs exhaust the default 10.
func TestRateLimitPublicConfirmSharesConfirmBucket(t *testing.T) {
	t.Setenv("RATE_LIMIT_LEAD_CONFIRM", "")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(limits, 5*time.Minute)
	defer rl.Stop()
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	send := func(method, path string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"token":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "9.9.9.8:1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for i := 0; i < 6; i++ {
		if c := send(http.MethodPost, "/t/acme/marketing/public/confirm"); c != http.StatusOK {
			t.Fatalf("public POST %d = %d", i+1, c)
		}
	}
	for i := 0; i < 4; i++ {
		if c := send(http.MethodGet, "/t/acme/marketing/confirm/tok"); c != http.StatusOK {
			t.Fatalf("hosted GET %d = %d", i+1, c)
		}
	}
	if c := send(http.MethodPost, "/t/acme/marketing/public/confirm"); c != http.StatusTooManyRequests {
		t.Errorf("11th request = %d, want 429", c)
	}
	if c := send(http.MethodGet, "/t/acme/marketing/confirm/tok"); c != http.StatusTooManyRequests {
		t.Errorf("12th request (hosted) = %d, want 429", c)
	}
}

// A tenant page on another origin posts without a CSRF cookie and reads the
// answer: the path is CSRF-exempt and answers with wildcard CORS.
func TestPublicConfirmIsCSRFExemptAndCrossOrigin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := CORSMiddleware("https://admin.example")(csrfGuard()(ok))
	req := httptest.NewRequest(http.MethodPost, "/t/acme/marketing/public/confirm", strings.NewReader(`{"token":"x"}`))
	req.Header.Set("Origin", "https://qrnomad.example")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (CSRF must not block)", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("ACAO = %q, want *", got)
	}
}
