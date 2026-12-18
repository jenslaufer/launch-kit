package csrf

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func TestExemptPathPOSTAllowed(t *testing.T) {
	handler := Middleware("/login", "/register", "/oauth/token")(okHandler)
	for _, path := range []string{"/login", "/register", "/oauth/token"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("POST %s: expected 200, got %d", path, rr.Code)
		}
	}
}

func TestExemptPathPrefixMatch(t *testing.T) {
	handler := Middleware("/unsubscribe/")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/unsubscribe/abc123", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for exempt prefix, got %d", rr.Code)
	}
}

func TestExemptTenantPrefixedPath(t *testing.T) {
	handler := Middleware("/login", "/register")(okHandler)
	for _, path := range []string{"/t/demo/auth/login", "/t/my-tenant/auth/register"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("POST %s: expected 200, got %d", path, rr.Code)
		}
	}
}

func TestExemptTenantMarketingPath(t *testing.T) {
	handler := Middleware("/unsubscribe/")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/t/demo/marketing/unsubscribe/abc123", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for marketing unsubscribe exempt path, got %d", rr.Code)
	}
}

func TestNonExemptTenantPathStillBlocked(t *testing.T) {
	handler := Middleware("/login")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/t/demo/auth/admin/users", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-exempt tenant path, got %d", rr.Code)
	}
}

func TestNonExemptPathStillBlocked(t *testing.T) {
	handler := Middleware("/login")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/admin/users", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-exempt path, got %d", rr.Code)
	}
}

func TestCSRFTokenSetOnGET(t *testing.T) {
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}

	cookies := rr.Result().Cookies()
	var found bool
	for _, c := range cookies {
		if c.Name == CookieName {
			found = true
			if c.Value == "" {
				t.Fatal("CSRF cookie value is empty")
			}
			if !c.HttpOnly {
				t.Fatal("CSRF cookie must be HttpOnly")
			}
			if c.SameSite != http.SameSiteStrictMode {
				t.Fatal("CSRF cookie must be SameSite=Strict")
			}
		}
	}
	if !found {
		t.Fatal("CSRF cookie not set on GET request")
	}
}

func TestCSRFCookieSecureFlag(t *testing.T) {
	// Default: Secure must be true
	t.Setenv("DISABLE_SECURE_COOKIE", "")
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodGet, "/page", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	for _, c := range rr.Result().Cookies() {
		if c.Name == CookieName {
			if !c.Secure {
				t.Fatal("CSRF cookie must have Secure flag set by default")
			}
			return
		}
	}
	t.Fatal("CSRF cookie not set")
}

func TestCSRFCookieSecureFlagDisabledByEnv(t *testing.T) {
	t.Setenv("DISABLE_SECURE_COOKIE", "true")
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodGet, "/page", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	for _, c := range rr.Result().Cookies() {
		if c.Name == CookieName {
			if c.Secure {
				t.Fatal("CSRF cookie Secure flag should be disabled when DISABLE_SECURE_COOKIE=true")
			}
			return
		}
	}
	t.Fatal("CSRF cookie not set")
}

func TestPOSTWithoutCSRFToken403(t *testing.T) {
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
}

func TestPUTWithoutCSRFToken403(t *testing.T) {
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodPut, "/admin/users/1", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
}

func TestDELETEWithoutCSRFToken403(t *testing.T) {
	handler := Middleware()(okHandler)
	req := httptest.NewRequest(http.MethodDelete, "/admin/users/1", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
}

func TestPOSTWithValidCSRFToken(t *testing.T) {
	handler := Middleware()(okHandler)

	// First GET to obtain CSRF cookie
	getReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRR := httptest.NewRecorder()
	handler.ServeHTTP(getRR, getReq)

	var token string
	for _, c := range getRR.Result().Cookies() {
		if c.Name == CookieName {
			token = c.Value
		}
	}
	if token == "" {
		t.Fatal("no CSRF token from GET")
	}

	// POST with matching header and cookie
	postReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	postReq.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	postReq.Header.Set(HeaderName, token)
	postRR := httptest.NewRecorder()
	handler.ServeHTTP(postRR, postReq)

	if postRR.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", postRR.Code)
	}
}

func TestCSRFTokenMismatch403(t *testing.T) {
	handler := Middleware()(okHandler)

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "token-a"})
	req.Header.Set(HeaderName, "token-b")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
}

func TestBearerTokenExemptFromCSRF(t *testing.T) {
	handler := Middleware()(okHandler)

	req := httptest.NewRequest(http.MethodPost, "/admin/users", nil)
	req.Header.Set("Authorization", "Bearer some-api-token")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for Bearer-authenticated request, got %d", rr.Code)
	}
}

func TestSafeMethodsPassThrough(t *testing.T) {
	handler := Middleware()(okHandler)

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/anything", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", method, rr.Code)
		}
	}
}

// TestExemptDomainPrefixedPath covers item 3: a domain-prefixed request whose
// stripped form matches an exempt entry must pass. StripTenantAndDomain removes
// the /marketing prefix, so "/marketing/public/lead-capture" strips to
// "/public/lead-capture" and matches. Fails before the fix (raw path only).
func TestExemptDomainPrefixedPath(t *testing.T) {
	handler := Middleware("/public/lead-capture")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/marketing/public/lead-capture", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for domain-prefixed exempt path, got %d", rr.Code)
	}
}

// TestExemptTenantDomainPrefixedPathStillWorks guards existing /t/ behavior:
// the tenant+domain-prefixed variant must still strip to the exempt entry.
func TestExemptTenantDomainPrefixedPathStillWorks(t *testing.T) {
	handler := Middleware("/public/lead-capture")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/t/acme/marketing/public/lead-capture", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for tenant+domain-prefixed exempt path, got %d", rr.Code)
	}
}

// TestNonExemptDomainPrefixedPathStillBlocked ensures the broader matching did
// not turn into a blanket bypass: a non-exempt domain-prefixed POST without a
// token still gets 403.
func TestNonExemptDomainPrefixedPathStillBlocked(t *testing.T) {
	handler := Middleware("/public/lead-capture")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/marketing/admin/contacts", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-exempt domain-prefixed path, got %d", rr.Code)
	}
}

// TestGenerateTokenFormat covers item 4: behavior is preserved — a token is 64
// lowercase hex chars and two calls differ. The rand.Read error is now checked
// (panics on CSPRNG failure) but the happy path is unchanged.
func TestGenerateTokenFormat(t *testing.T) {
	tok := generateToken()
	if len(tok) != 64 {
		t.Fatalf("token length = %d, want 64", len(tok))
	}
	for _, c := range tok {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("token contains non-lowercase-hex char %q", c)
		}
	}
	if tok == generateToken() {
		t.Fatal("two generated tokens must differ")
	}
}

func TestConstantTimeComparison(t *testing.T) {
	handler := Middleware()(okHandler)

	tests := []struct {
		name       string
		cookie     *http.Cookie
		header     string
		wantStatus int
	}{
		{
			name:       "valid token match",
			cookie:     &http.Cookie{Name: CookieName, Value: "abc123"},
			header:     "abc123",
			wantStatus: http.StatusOK,
		},
		{
			name:       "invalid token mismatch",
			cookie:     &http.Cookie{Name: CookieName, Value: "abc123"},
			header:     "wrong-token",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "empty header token",
			cookie:     &http.Cookie{Name: CookieName, Value: "abc123"},
			header:     "",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "missing cookie",
			cookie:     nil,
			header:     "abc123",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "empty cookie value",
			cookie:     &http.Cookie{Name: CookieName, Value: ""},
			header:     "",
			wantStatus: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/action", nil)
			if tt.cookie != nil {
				req.AddCookie(tt.cookie)
			}
			if tt.header != "" {
				req.Header.Set(HeaderName, tt.header)
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.wantStatus {
				t.Fatalf("expected %d, got %d", tt.wantStatus, rr.Code)
			}
		})
	}
}

// #477: Guard checks the double-submit token only when the request carries the
// session cookie. Without it the browser sends no ambient credential, so a
// forged request has nothing to ride on and reaches the handler's own auth.
func TestGuardSkipsCheckWithoutSessionCookie(t *testing.T) {
	handler := Guard("lk_session")(okHandler)
	for _, c := range []*http.Cookie{nil, {Name: CookieName, Value: "x"}, {Name: "other", Value: "y"}} {
		req := httptest.NewRequest(http.MethodPost, "/admin/users", nil)
		if c != nil {
			req.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("POST without session cookie (cookie %v): got %d, want 200", c, rr.Code)
		}
	}
}

func TestGuardChecksWithSessionCookie(t *testing.T) {
	handler := Guard("lk_session")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/admin/users", nil)
	req.AddCookie(&http.Cookie{Name: "lk_session", Value: "s"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("POST with session cookie, no token: got %d, want 403", rr.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/users", nil)
	req.AddCookie(&http.Cookie{Name: "lk_session", Value: "s"})
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "tok"})
	req.Header.Set(HeaderName, "tok")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST with session cookie and matching token: got %d, want 200", rr.Code)
	}
}

func TestGuardHonoursExemptPaths(t *testing.T) {
	handler := Guard("lk_session", "/revoke")(okHandler)
	req := httptest.NewRequest(http.MethodPost, "/t/demo/auth/revoke", nil)
	req.AddCookie(&http.Cookie{Name: "lk_session", Value: "s"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("exempt path with session cookie: got %d, want 200", rr.Code)
	}
}
