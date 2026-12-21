package main

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

// GET /authorize with an SSO session mints a code without a password check,
// so it gets its own budget (#352 quality gate). Form views without a session
// stay free.
func TestRateLimitSilentAuthorizeHasBudget(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/authorize": 3, ssoAuthorizePath: 2}, 5*time.Minute)
	defer rl.Stop()
	handler := authorizeHandler(rl)

	get := func(withSession bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/authorize?client_id=app", nil)
		req.Header.Set("Accept", "text/html")
		req.RemoteAddr = "1.2.3.4:1234"
		if withSession {
			req.AddCookie(&http.Cookie{Name: iam.SessionCookie, Value: "any"})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	for i := 0; i < 2; i++ {
		if code := get(true).Code; code != http.StatusOK {
			t.Fatalf("silent GET %d: got %d, want 200", i+1, code)
		}
	}
	w := get(true)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd silent GET: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want the HTML message page", ct)
	}
	for i := 0; i < 5; i++ {
		if code := get(false).Code; code != http.StatusOK {
			t.Fatalf("form GET %d without session: got %d, want 200", i+1, code)
		}
	}
	if code := postAuthorizeForm(handler, "1.2.3.4", "a@example.com").Code; code != http.StatusOK {
		t.Errorf("POST after silent GETs: got %d, want 200 (separate budget)", code)
	}
}

// docs/api.md promises it (#360): prompt=none over the SSO budget answers 429
// and never redirects, so the app gets neither a code nor an error.
func TestRateLimitPromptNoneAnswers429WithoutRedirect(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/authorize": 3, ssoAuthorizePath: 1}, 5*time.Minute)
	defer rl.Stop()
	handler := authorizeHandler(rl)

	var w *httptest.ResponseRecorder
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/authorize?client_id=app&prompt=none&state=s", nil)
		req.Header.Set("Accept", "text/html")
		req.RemoteAddr = "1.2.3.4:1234"
		req.AddCookie(&http.Cookie{Name: iam.SessionCookie, Value: "any"})
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("2nd silent GET: got %d, want 429", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("Location = %q, want no redirect", loc)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After header")
	}
}

// Click links in sent mails and Google states in flight depend on these
// derivations; a refactor must keep them byte-identical (#360).
func TestSubkeyKnownAnswers(t *testing.T) {
	root, _ := hex.DecodeString("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	for label, want := range map[string]string{
		"marketing-click-signing-v1": "27c60e6ecb10be6f161fa13c097408a119902c74418ca6dffd41acf6c87c669b",
		"iam-federation-state-v1":    "4e8d40281d6a83368913b96194f2e0777cc0724b9565f52299c0e1830b86a786",
		"iam-login-csrf-v1":          "2a6c4c2dba2ec856374200c348c464ad254cfacd559544fa5b9d478eaf114d0b",
	} {
		if got := hex.EncodeToString(subkey(label, root)); got != want {
			t.Errorf("subkey(%q) = %s, want %s", label, got, want)
		}
	}
}

func TestAuthRateLimitsSilentAuthorizeUsesTokenRate(t *testing.T) {
	t.Setenv("RATE_LIMIT_TOKEN", "13")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits[ssoAuthorizePath] != 13 {
		t.Errorf("limits[%q] = %v, want 13 (RATE_LIMIT_TOKEN)", ssoAuthorizePath, limits[ssoAuthorizePath])
	}
}

// newIAMHandler is what main uses to build the IAM handler. A missing
// SessionTTL would silently fall back to 12h for password sign-ins.
func TestNewIAMHandlerWiring(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	tenants := tenant.NewStore(db)
	auditLog, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	h := newIAMHandler(iam.NewStore(db), nil, "https://auth.example", "platform-id", tenants, auditLog, nil, nil, 3*time.Hour)

	if h.SessionTTL != 3*time.Hour {
		t.Errorf("SessionTTL = %v, want 3h", h.SessionTTL)
	}
	if h.PlatformTenantID != "platform-id" || h.AuditLog != auditLog || h.Mailer == nil {
		t.Error("PlatformTenantID, AuditLog or Mailer not wired")
	}
	if h.Registration == nil {
		t.Error("Registration not wired")
	}
}

func TestAuthRateLimitsLogoutUsesTokenRate(t *testing.T) {
	t.Setenv("RATE_LIMIT_TOKEN", "11")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits["/logout"] != 11 {
		t.Errorf(`limits["/logout"] = %v, want 11 (RATE_LIMIT_TOKEN)`, limits["/logout"])
	}
}

func TestAuthRateLimitsRevokeUsesTokenRate(t *testing.T) {
	t.Setenv("RATE_LIMIT_TOKEN", "12")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits["/revoke"] != 12 {
		t.Errorf(`limits["/revoke"] = %v, want 12 (RATE_LIMIT_TOKEN)`, limits["/revoke"])
	}
}
