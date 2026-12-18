package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// Hosted sign-up wiring: route, CSRF exemption and rate limits of /register
// and /verify-email/.

func newRegisterLimiter() *RateLimiter {
	return NewRateLimiter(map[string]float64{"/register": 3}, 5*time.Minute)
}

func postRegister(handler http.Handler, ip, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// Page views of the sign-up form must never eat the sign-up budget.
func TestRateLimitRegisterGETNeverConsumes(t *testing.T) {
	rl := newRegisterLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/register?client_id=app", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %d: got %d, want 200", i+1, w.Code)
		}
	}
	if hasEntry(rl, "1.2.3.4|/register") {
		t.Fatal("GET created a rate-limit bucket")
	}
}

func TestRateLimitRegisterFormOverLimitGetsHTML(t *testing.T) {
	rl := newRegisterLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)
	var w *httptest.ResponseRecorder
	for i := 0; i < 4; i++ {
		w = postRegister(handler, "5.5.5.5", "application/x-www-form-urlencoded", fmt.Sprintf("name=n&email=u%d@example.com", i))
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want HTML", ct)
	}
	if !strings.Contains(w.Body.String(), "Zu viele Versuche.") {
		t.Errorf("body = %q, want the German page", w.Body.String())
	}
}

func TestRateLimitRegisterJSONOverLimitKeepsJSON(t *testing.T) {
	rl := newRegisterLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)
	var w *httptest.ResponseRecorder
	for i := 0; i < 4; i++ {
		w = postRegister(handler, "6.6.6.6", "application/json", fmt.Sprintf(`{"email":"u%d@example.com"}`, i))
	}
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Fatalf("got %d %q, want the JSON 429", w.Code, w.Body.String())
	}
}

// Many IPs cannot mail one inbox past the per-account budget.
func TestRateLimitRegisterFormPerAccount(t *testing.T) {
	rl := newRegisterLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)
	for i := 0; i < 3; i++ {
		if code := postRegister(handler, fmt.Sprintf("203.0.113.%d", i+1), "application/x-www-form-urlencoded", "name=n&email=victim@example.com").Code; code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, code)
		}
	}
	if code := postRegister(handler, "198.51.100.42", "application/x-www-form-urlencoded", "name=n&email=Victim@example.com").Code; code != http.StatusTooManyRequests {
		t.Fatalf("account over budget: got %d, want 429", code)
	}
}

func TestCSRFExemptsVerifyEmailPath(t *testing.T) {
	if !slices.Contains(csrfExemptPaths, "/verify-email/") {
		t.Error("csrfExemptPaths lacks /verify-email/: the set-password POST would 403 for a browser with a session")
	}
}

func TestRegisterRateLimitCoversRegister(t *testing.T) {
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := limits["/register"]; !ok {
		t.Error("RATE_LIMIT_REGISTER does not cover /register")
	}
}
