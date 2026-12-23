package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSecurityHeaders(t *testing.T) {
	handler := SecurityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))

	expected := map[string]string{
		"X-Content-Type-Options":            "nosniff",
		"X-Frame-Options":                   "DENY",
		"Strict-Transport-Security":         "max-age=63072000; includeSubDomains",
		"Content-Security-Policy":           "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'",
		"Referrer-Policy":                   "strict-origin-when-cross-origin",
		"Permissions-Policy":                "camera=(), microphone=(), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy":        "same-origin",
		"X-Permitted-Cross-Domain-Policies": "none",
	}
	for header, want := range expected {
		if got := rr.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestSecurityHeadersOnAPIResponse(t *testing.T) {
	handler := SecurityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.Write([]byte(`{"ok":true}`))
	}))
	srv := httptest.NewServer(handler)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	expected := map[string]string{
		"X-Content-Type-Options":            "nosniff",
		"X-Frame-Options":                   "DENY",
		"Strict-Transport-Security":         "max-age=63072000; includeSubDomains",
		"Content-Security-Policy":           "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'",
		"Referrer-Policy":                   "strict-origin-when-cross-origin",
		"Permissions-Policy":                "camera=(), microphone=(), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy":        "same-origin",
		"X-Permitted-Cross-Domain-Policies": "none",
	}
	for header, want := range expected {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestCORSEmptyRejectsUnknownOrigin(t *testing.T) {
	handler := CORSMiddleware("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("OPTIONS", "/token", nil)
	req.Header.Set("Origin", "http://evil.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("ACAO = %q, want empty for unknown origin with empty allowlist", got)
	}
}

func TestCORSAllowlistMatchesOrigin(t *testing.T) {
	handler := CORSMiddleware("http://app.example.com,http://localhost:3000")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("ACAO = %q, want http://localhost:3000", got)
	}
}

func TestCORSAllowlistRejectsNonMatchingOrigin(t *testing.T) {
	handler := CORSMiddleware("http://app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "http://evil.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("ACAO = %q, want empty for non-matching origin", got)
	}
}

func TestCORSDefaultDenyAll(t *testing.T) {
	orig, wasSet := os.LookupEnv("CORS_ORIGINS")
	os.Unsetenv("CORS_ORIGINS")
	defer func() {
		if wasSet {
			os.Setenv("CORS_ORIGINS", orig)
		} else {
			os.Unsetenv("CORS_ORIGINS")
		}
	}()

	corsOrigins := envOr("CORS_ORIGINS", "")
	handler := CORSMiddleware(corsOrigins)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))

	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "http://attacker.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("ACAO = %q, want empty when CORS_ORIGINS is unset (deny-all default)", got)
	}
}

func TestCORSMultipleAllowedOrigins(t *testing.T) {
	handler := CORSMiddleware("http://app.example.com,http://admin.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))

	for _, origin := range []string{"http://app.example.com", "http://admin.example.com"} {
		req := httptest.NewRequest("GET", "/health", nil)
		req.Header.Set("Origin", origin)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if got := rr.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Errorf("ACAO = %q, want %q for allowed origin", got, origin)
		}
	}

	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "http://evil.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("ACAO = %q, want empty for unlisted origin", got)
	}
}

func TestCORSWildcardStillWorks(t *testing.T) {
	handler := CORSMiddleware("*")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "http://anything.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("ACAO = %q, want * for wildcard mode", got)
	}
}

// TestCORSPreflightWildcardsForPublicMarketingPaths protects the real-world
// browser flow: a static page on https://acme.example.com calls fetch() to the
// lead-capture endpoint. The browser sends an OPTIONS preflight with an
// Origin header set to a domain we don't know in advance. Without an explicit
// Access-Control-Allow-Origin on that preflight, the browser refuses to send
// the POST — and the lead is lost.
func TestCORSPreflightWildcardsForPublicMarketingPaths(t *testing.T) {
	// Configured origins explicitly exclude acme.example.com — wildcarding is the
	// expected behavior for /marketing/public/ paths regardless.
	handler := CORSMiddleware("https://other-app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("middleware must short-circuit OPTIONS — handler should not be reached")
	}))
	req := httptest.NewRequest("OPTIONS", "/t/acme/marketing/public/lead-capture", nil)
	req.Header.Set("Origin", "https://acme.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d, want 204", rr.Code)
	}
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want * on public lead-capture preflight", got)
	}
}

// TestCORSPOSTWildcardsForPublicMarketingPaths covers the actual POST: the
// browser also checks ACAO on the response itself before allowing JS to read
// it. The middleware must set wildcard for /marketing/public/ paths.
func TestCORSPOSTWildcardsForPublicMarketingPaths(t *testing.T) {
	handler := CORSMiddleware("https://other-app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("POST", "/t/acme/marketing/public/lead-capture", nil)
	req.Header.Set("Origin", "https://acme.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin on POST = %q, want * for /marketing/public/", got)
	}
}

// TestCORSPrivatePathsStillRespectAllowlist proves we did NOT loosen CORS for
// non-public paths. /admin/contacts must still reject unknown origins.
func TestCORSPrivatePathsStillRespectAllowlist(t *testing.T) {
	handler := CORSMiddleware("https://app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("POST", "/t/acme/marketing/admin/contacts", nil)
	req.Header.Set("Origin", "https://acme.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("admin path: Access-Control-Allow-Origin = %q, want empty (only allowlisted origins)", got)
	}
}

// TestCORSPOSTWildcardsForOIDCTokenEndpoint protects the real-world SPA OIDC
// PKCE flow: app.example.com's frontend exchanges the auth code at
// https://auth.example.com/t/default/auth/token. Without ACAO on the response,
// the browser blocks the JS read — code is consumed server-side, but the SPA
// sees an opaque error and falls into a login-redirect loop.
//
// Reproduces the bug behind PR-fixing-CORS: launch-kit issued the token but
// shipped no Access-Control-Allow-Origin, so app.example.com could not
// complete login despite a valid token being minted.
func TestCORSPOSTWildcardsForOIDCTokenEndpoint(t *testing.T) {
	handler := CORSMiddleware("https://auth.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("POST", "/t/default/auth/token", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin on /auth/token POST = %q, want * (SPA OIDC clients reach token endpoint from any registered redirect_uri origin)", got)
	}
}

// TestCORSPreflightWildcardsForOIDCTokenEndpoint covers the OPTIONS preflight
// the browser sends before POSTing with a Content-Type the server requires.
// Without ACAO on preflight, the POST is never sent.
func TestCORSPreflightWildcardsForOIDCTokenEndpoint(t *testing.T) {
	handler := CORSMiddleware("https://auth.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("middleware must short-circuit OPTIONS — handler should not be reached")
	}))
	req := httptest.NewRequest("OPTIONS", "/t/default/auth/token", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d, want 204", rr.Code)
	}
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin on /auth/token preflight = %q, want *", got)
	}
}

// TestCORSWildcardsForOIDCDiscoveryAndJWKS — SPA clients also call jwks_uri and
// the discovery document from arbitrary origins.
func TestCORSWildcardsForOIDCDiscoveryAndJWKS(t *testing.T) {
	handler := CORSMiddleware("https://auth.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	paths := []string{
		"/t/default/auth/jwks",
		"/t/default/auth/userinfo",
		"/t/default/auth/revoke",
		"/t/default/auth/.well-known/openid-configuration",
	}
	for _, p := range paths {
		req := httptest.NewRequest("GET", p, nil)
		req.Header.Set("Origin", "https://app.example.com")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("Access-Control-Allow-Origin on %s = %q, want *", p, got)
		}
	}
}

// TestCORSAuthorizeEndpointStillRespectsAllowlist proves we did NOT loosen CORS
// on /authorize — that endpoint serves an HTML login form reached via browser
// navigation, not cross-origin fetch. Loosening here would weaken CSRF posture.
func TestCORSAuthorizeEndpointStillRespectsAllowlist(t *testing.T) {
	handler := CORSMiddleware("https://auth.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("POST", "/t/default/auth/authorize", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("/authorize POST: ACAO = %q, want empty for non-allowlisted origin (authorize is navigation-only)", got)
	}
}

// TestCORSVaryOnDeniedOrigin covers item 5: a disallowed origin must still
// carry Vary: Origin (and no ACAO) so a shared cache never serves this denied
// decision to a different origin. Fails before the fix — Vary was set only in
// the allow-list branch.
func TestCORSVaryOnDeniedOrigin(t *testing.T) {
	handler := CORSMiddleware("https://app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "https://evil.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("ACAO = %q, want empty for denied origin", got)
	}
	if got := rr.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin on denied origin", got)
	}
}

// TestCORSVaryOnWildcard covers the wildcard branch: Vary: Origin must be set.
func TestCORSVaryOnWildcard(t *testing.T) {
	handler := CORSMiddleware("*")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "https://anything.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("ACAO = %q, want * for wildcard mode", got)
	}
	if got := rr.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin on wildcard branch", got)
	}
}

// TestCORSVaryOnPublicMarketingBranch covers the public-path wildcard branch.
func TestCORSVaryOnPublicMarketingBranch(t *testing.T) {
	handler := CORSMiddleware("https://other-app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("POST", "/t/acme/marketing/public/lead-capture", nil)
	req.Header.Set("Origin", "https://acme.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("ACAO = %q, want * for public marketing path", got)
	}
	if got := rr.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin on public marketing branch", got)
	}
}

// TestCORSVaryOnAllowlistBranch confirms the allow-list branch still emits Vary
// after the redundant per-branch Set was removed.
func TestCORSVaryOnAllowlistBranch(t *testing.T) {
	handler := CORSMiddleware("https://app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("GET", "/health", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("ACAO = %q, want https://app.example.com", got)
	}
	if got := rr.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin on allow-list branch", got)
	}
}

func TestCORS_DoesNotAdvertiseXTenant(t *testing.T) {
	handler := CORSMiddleware("http://app.example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("OPTIONS", "/login", nil)
	req.Header.Set("Origin", "http://app.example.com")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	allowHeaders := rr.Header().Get("Access-Control-Allow-Headers")
	if strings.Contains(allowHeaders, "X-Tenant") {
		t.Errorf("Access-Control-Allow-Headers must not contain X-Tenant, got: %q", allowHeaders)
	}
	for _, required := range []string{"Authorization", "Content-Type", "X-CSRF-Token"} {
		if !strings.Contains(allowHeaders, required) {
			t.Errorf("Access-Control-Allow-Headers must contain %q, got: %q", required, allowHeaders)
		}
	}
}
