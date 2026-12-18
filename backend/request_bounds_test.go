package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
)

// main charges POST /password per IP at the /login rate.
func TestAuthRateLimitsIncludePassword(t *testing.T) {
	t.Setenv("RATE_LIMIT_LOGIN", "7")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits["/password"] != 7 {
		t.Fatalf("/password = %v, want 7", limits["/password"])
	}
}

func TestRateLimitPasswordPerIPOnlyPOST(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/password": 5}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	send := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/t/default/auth/password", strings.NewReader("{}"))
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	for i := 0; i < 10; i++ {
		if code := send(http.MethodGet).Code; code == http.StatusTooManyRequests {
			t.Fatalf("GET %d was charged", i+1)
		}
	}
	for i := 0; i < 5; i++ {
		if code := send(http.MethodPost).Code; code != http.StatusUnauthorized {
			t.Fatalf("POST %d: got %d, want 401", i+1, code)
		}
	}
	w := send(http.MethodPost)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th POST: got %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After")
	}
	if !strings.Contains(w.Body.String(), `"too_many_requests"`) {
		t.Errorf("body = %s, want the JSON 429 body", w.Body)
	}
}

func TestPasswordAttemptAllowedPerTenantAndUser(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/password": 3}, 5*time.Minute)
	defer rl.Stop()

	for i := 0; i < 3; i++ {
		if ok, _ := rl.PasswordAttemptAllowed("t1", "alice"); !ok {
			t.Fatalf("attempt %d denied", i+1)
		}
	}
	ok, retryAfter := rl.PasswordAttemptAllowed("t1", "alice")
	if ok || retryAfter < 1 {
		t.Fatalf("4th attempt: allowed=%v retryAfter=%d, want denied with Retry-After", ok, retryAfter)
	}
	if ok, _ := rl.PasswordAttemptAllowed("t1", "bob"); !ok {
		t.Error("bob shares alice's budget")
	}
	if ok, _ := rl.PasswordAttemptAllowed("t2", "alice"); !ok {
		t.Error("the same user ID in another tenant shares the budget")
	}
	// The account bucket must not drain the per-IP bucket of the same path.
	if hasEntry(rl, "t1|/password") || !hasEntry(rl, "pwd:t1:alice|/password") {
		t.Error("unexpected bucket key")
	}
}

// passwordServer wires /login and /password like main does: the real
// RateLimiter in front, and its PasswordAttemptAllowed as the handler hook.
func passwordServer(t *testing.T, rate float64) (http.Handler, *Store, *TokenService) {
	t.Helper()
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	store = store.ForTenant(harnessTenantID)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenService(key, "http://test-issuer")
	h := NewHandler(store, tokens, "http://test-issuer")
	rl := NewRateLimiter(map[string]float64{"/password": rate}, 5*time.Minute)
	t.Cleanup(rl.Stop)
	h.iam.PasswordAttemptAllowed = rl.PasswordAttemptAllowed

	mux := http.NewServeMux()
	mux.HandleFunc("/login", h.Login)
	mux.HandleFunc("/password", h.ChangePassword)
	return rl.Middleware(injectTenant(mux)), store, tokens
}

func serveJSON(handler http.Handler, path, ip, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func accessToken(t *testing.T, handler http.Handler, email, password string) string {
	t.Helper()
	w := serveJSON(handler, "/login", "9.9.9.9", "", `{"email":"`+email+`","password":"`+password+`"}`)
	var tr TokenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil || tr.AccessToken == "" {
		t.Fatalf("login %s: %d %s", email, w.Code, w.Body)
	}
	return tr.AccessToken
}

const wrongCurrentPassword = `{"current_password":"incorrect","new_password":"newpass12"}`

// A stolen token used from many IPs still hits the per-account limit.
func TestChangePasswordPerAccountLimitAcrossIPs(t *testing.T) {
	handler, store, _ := passwordServer(t, 5)
	store.CreateUser("u@example.com", "correct1", "U")
	store.CreateUser("other@example.com", "correct1", "Other")
	tok := accessToken(t, handler, "u@example.com", "correct1")
	otherTok := accessToken(t, handler, "other@example.com", "correct1")

	for i := 1; i <= 5; i++ {
		if w := serveJSON(handler, "/password", fmt.Sprintf("10.0.0.%d", i), tok, wrongCurrentPassword); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i, w.Code)
		}
	}
	w := serveJSON(handler, "/password", "10.0.0.6", tok, wrongCurrentPassword)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt from a fresh IP: got %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After")
	}

	// Another user's budget is untouched.
	if w := serveJSON(handler, "/password", "10.0.0.7", otherTok, `{"current_password":"correct1","new_password":"newpass12"}`); w.Code != http.StatusOK {
		t.Fatalf("other user: got %d, want 200 (%s)", w.Code, w.Body)
	}
}

// Requests with a forged token naming U fail before the account check, so
// they leave U's budget intact.
func TestChangePasswordForgedTokenKeepsAccountBudget(t *testing.T) {
	handler, store, _ := passwordServer(t, 5)
	victim, err := store.CreateUser("victim@example.com", "correct1", "Victim")
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := iam.NewTokenService(otherKey, "http://test-issuer").CreateAccessToken(victim, "", harnessTenantID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		ip := fmt.Sprintf("172.16.0.%d", i) // a fresh per-IP bucket each time
		if w := serveJSON(handler, "/password", ip, forged, wrongCurrentPassword); w.Code != http.StatusUnauthorized {
			t.Fatalf("forged %d: got %d, want 401", i+1, w.Code)
		}
	}

	tok := accessToken(t, handler, "victim@example.com", "correct1")
	for i := 0; i < 4; i++ {
		if w := serveJSON(handler, "/password", "10.1.0.1", tok, wrongCurrentPassword); w.Code != http.StatusUnauthorized {
			t.Fatalf("own attempt %d: got %d, want 401", i+1, w.Code)
		}
	}
	if w := serveJSON(handler, "/password", "10.1.0.2", tok, `{"current_password":"correct1","new_password":"newpass12"}`); w.Code != http.StatusOK {
		t.Fatalf("5th attempt with the right password: got %d, want 200 (%s)", w.Code, w.Body)
	}
}

func TestNewServerTimeouts(t *testing.T) {
	h := http.NewServeMux()
	srv := newServer(":1234", h)
	if srv.Addr != ":1234" || srv.Handler != h {
		t.Fatalf("addr/handler not set: %q", srv.Addr)
	}
	for _, c := range []struct {
		name      string
		got, want time.Duration
	}{
		{"ReadHeaderTimeout", srv.ReadHeaderTimeout, 10 * time.Second},
		{"ReadTimeout", srv.ReadTimeout, 30 * time.Second},
		{"WriteTimeout", srv.WriteTimeout, 60 * time.Second},
		{"IdleTimeout", srv.IdleTimeout, 120 * time.Second},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}
