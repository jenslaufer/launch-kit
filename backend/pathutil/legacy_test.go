package pathutil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegacyRedirectMiddleware_POST_Preserves308(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := LegacyRedirectMiddleware(next)
	req := httptest.NewRequest(http.MethodPost, "/t/acme/forgot-password", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rr.Code)
	}
	if got := rr.Header().Get("Location"); got != "/t/acme/auth/forgot-password" {
		t.Errorf("Location = %q, want /t/acme/auth/forgot-password", got)
	}
}

func TestLegacyRedirectMiddleware_GET_Returns308(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := LegacyRedirectMiddleware(next)
	req := httptest.NewRequest(http.MethodGet, "/t/acme/activate/abc", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rr.Code)
	}
}

func TestLegacyRedirectMiddleware_PUT_Preserves308(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := LegacyRedirectMiddleware(next)
	req := httptest.NewRequest(http.MethodPut, "/t/acme/reset-password/tok", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rr.Code)
	}
	if got := rr.Header().Get("Location"); got != "/t/acme/auth/reset-password/tok" {
		t.Errorf("Location = %q, want /t/acme/auth/reset-password/tok", got)
	}
}

func TestLegacyRedirects_AuthEndpoints(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := LegacyRedirectMiddleware(next)

	cases := []struct {
		method   string
		path     string
		wantLoc  string
	}{
		{"POST", "/t/demo/login", "/t/demo/auth/login"},
		{"POST", "/t/demo/register", "/t/demo/auth/register"},
		{"POST", "/t/demo/token", "/t/demo/auth/token"},
		{"GET", "/t/demo/authorize", "/t/demo/auth/authorize"},
		{"GET", "/t/demo/userinfo", "/t/demo/auth/userinfo"},
		{"GET", "/t/demo/jwks", "/t/demo/auth/jwks"},
		{"POST", "/t/demo/revoke", "/t/demo/auth/revoke"},
		{"GET", "/t/demo/clients", "/t/demo/auth/clients"},
		{"POST", "/t/demo/password", "/t/demo/auth/password"},
		{"GET", "/t/demo/admin/users", "/t/demo/auth/admin/users"},
		{"GET", "/t/demo/admin/users/42", "/t/demo/auth/admin/users/42"},
		{"GET", "/t/demo/admin/clients", "/t/demo/auth/admin/clients"},
		{"GET", "/t/demo/admin/clients/abc", "/t/demo/auth/admin/clients/abc"},
		{"GET", "/t/demo/.well-known/openid-configuration", "/t/demo/auth/.well-known/openid-configuration"},
	}
	for _, c := range cases {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.path, nil)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusPermanentRedirect {
				t.Fatalf("status = %d, want 308", rr.Code)
			}
			if got := rr.Header().Get("Location"); got != c.wantLoc {
				t.Errorf("Location = %q, want %q", got, c.wantLoc)
			}
		})
	}
}

func TestLegacyRedirects_MarketingAdminNotCaught(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := LegacyRedirectMiddleware(next)

	cases := []string{
		"/t/demo/admin/contacts",
		"/t/demo/admin/campaigns",
	}
	for _, path := range cases {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code == http.StatusPermanentRedirect {
				loc := rr.Header().Get("Location")
				if loc != "" && strings.HasPrefix(loc, "/t/demo/auth/") {
					t.Errorf("marketing admin path %s was incorrectly redirected to auth: %s", path, loc)
				}
			}
		})
	}
}

func TestLegacyRedirectMiddleware(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Passed", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	})
	h := LegacyRedirectMiddleware(next)

	cases := []struct {
		name       string
		method     string
		path       string
		query      string
		wantStatus int
		wantLoc    string
	}{
		{"activate", "GET", "/t/acme/activate/abc", "", http.StatusPermanentRedirect, "/t/acme/auth/activate/abc"},
		{"track with query", "GET", "/t/acme/track/x", "m=1", http.StatusPermanentRedirect, "/t/acme/marketing/track/x?m=1"},
		{"unsubscribe", "GET", "/t/acme/unsubscribe/tok", "", http.StatusPermanentRedirect, "/t/acme/marketing/unsubscribe/tok"},
		{"click", "GET", "/t/acme/click/abc", "", http.StatusPermanentRedirect, "/t/acme/marketing/click/abc"},
		{"px pixel", "GET", "/t/acme/px/abc", "", http.StatusPermanentRedirect, "/t/acme/marketing/px/abc"},
		{"forgot-password no slash", "POST", "/t/acme/forgot-password", "", http.StatusPermanentRedirect, "/t/acme/auth/forgot-password"},
		{"reset-password token", "GET", "/t/acme/reset-password/tok", "", http.StatusPermanentRedirect, "/t/acme/auth/reset-password/tok"},
		{"already /auth/ passes through", "GET", "/t/acme/auth/login", "", http.StatusOK, ""},
		{"already /marketing/ passes through", "GET", "/t/acme/marketing/track/x", "", http.StatusOK, ""},
		{"unknown path passes through", "GET", "/t/acme/unknown/x", "", http.StatusOK, ""},
		{"non-tenant path passes through", "GET", "/platform/health", "", http.StatusOK, ""},
		{"root-only /t/ passes through", "GET", "/t/acme", "", http.StatusOK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := c.path
			if c.query != "" {
				u += "?" + c.query
			}
			req := httptest.NewRequest(c.method, u, nil)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != c.wantStatus {
				t.Fatalf("status = %d, want %d", rr.Code, c.wantStatus)
			}
			if c.wantLoc != "" && rr.Header().Get("Location") != c.wantLoc {
				t.Errorf("Location = %q, want %q", rr.Header().Get("Location"), c.wantLoc)
			}
		})
	}
}

func TestLegacyTarget(t *testing.T) {
	cases := []struct {
		path, want string
		ok         bool
	}{
		{"/t/default/authorize", "/t/default/auth/authorize", true},
		{"/t/default/login", "/t/default/auth/login", true},
		{"/t/default/forgot-password", "/t/default/auth/forgot-password", true},
		{"/t/default/track/abc", "/t/default/marketing/track/abc", true},
		{"/t/default/auth/authorize", "", false},
		{"/t/default/marketing/track/abc", "", false},
		{"/t/default/unknown", "", false},
		{"/authorize", "", false},
		{"/t/", "", false},
	}
	for _, tc := range cases {
		got, ok := LegacyTarget(tc.path)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LegacyTarget(%q) = %q, %v; want %q, %v", tc.path, got, ok, tc.want, tc.ok)
		}
	}
}
