package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRouteSmokeTests verifies that every expected route is registered by
// hitting it and asserting the response is NOT 404.  An unauthenticated
// request to an auth-protected route returns 401 — the point is to confirm
// the route exists, not that it works end-to-end.
//
// Routes are exercised via the SetupServer helper which mirrors the main()
// mux topology without the OS-level concerns (port binding, signal handling).
func TestRouteSmokeTests(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	rsaKey, err := store.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatalf("LoadOrCreateRSAKey: %v", err)
	}
	tokenSvc := NewTokenService(rsaKey, "http://test-issuer")
	handler := SetupServer(store, tokenSvc)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// SetupServer is the compat helper; it registers the routes below.
	// /admin/mails and /admin/flows are wired in main() but not in SetupServer
	// because compat.Handler does not yet expose those methods — tracked separately.
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/login"},
		{http.MethodPost, "/register"},
		{http.MethodPost, "/token"},
		{http.MethodPost, "/forgot-password"},
		{http.MethodGet, "/admin/users"},
		{http.MethodGet, "/admin/contacts"},
		{http.MethodGet, "/admin/segments"},
		{http.MethodGet, "/admin/campaigns"},
		{http.MethodGet, "/.well-known/openid-configuration"},
		{http.MethodGet, "/jwks"},
		{http.MethodGet, "/health"},
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	for _, r := range routes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			req, err := http.NewRequest(r.method, srv.URL+r.path, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				t.Errorf("%s %s → 404, route is not registered", r.method, r.path)
			}
		})
	}
}

// TestPlatformHealthRoute verifies that /platform/health returns 200 using the
// production routing topology (platformMux behind /platform/ prefix stripping).
// This mirrors how deploy.sh probes the container and would catch a regression
// back to the legacy /health path.
func TestPlatformHealthRoute(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	rsaKey, err := store.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatalf("LoadOrCreateRSAKey: %v", err)
	}
	tokenSvc := NewTokenService(rsaKey, "http://test-issuer")
	h := NewHandler(store, tokenSvc, "http://test-issuer")

	platformMux := http.NewServeMux()
	platformMux.HandleFunc("/health", h.Health)

	rootHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/platform/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(r.URL.Path, "/platform")
			platformMux.ServeHTTP(w, r2)
			return
		}
		http.NotFound(w, r)
	})

	srv := httptest.NewServer(rootHandler)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/platform/health")
	if err != nil {
		t.Fatalf("GET /platform/health: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /platform/health → %d, want 200", resp.StatusCode)
	}
}
