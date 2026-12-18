package main

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
)

// #477: the test harness wrapped in the production CSRF guard, so these tests
// see what a client of the deployed server sees.
func newCSRFGuardedServer(t *testing.T) *httptest.Server {
	t.Helper()
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store = store.ForTenant(harnessTenantID)
	if err := store.SeedAdmin("admin@test.com", "adminpass123", "Admin"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	srv := httptest.NewServer(csrfGuard()(SetupServer(store, NewTokenService(key, "http://test-issuer"))))
	t.Cleanup(func() { srv.Close(); store.Close() })
	return srv
}

func TestRevokeConfidentialClientBasicAuthPassesCSRF(t *testing.T) {
	srv := newCSRFGuardedServer(t)
	registerUser(t, srv, "rita@example.com", "password123", "Rita")
	client := registerClient(t, srv, "App", []string{"http://localhost:3000/callback"})
	verifier, challenge := pkceChallenge(t)
	code := extractCode(t, authorizeCode(t, srv, "rita@example.com", "password123", client, verifier, challenge))
	tr := exchangeCode(t, srv, code, client.RedirectURIs[0], client.ClientID, client.ClientSecret, verifier)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/revoke",
		strings.NewReader(url.Values{"token": {tr.RefreshToken}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(client.ClientID, client.ClientSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	retry := doForm(t, srv, "/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tr.RefreshToken},
		"client_id":     {client.ClientID},
		"client_secret": {client.ClientSecret},
	})
	assertStatus(t, retry, http.StatusBadRequest)
	assertErrorCode(t, retry, "invalid_grant")
}

func TestRevokePublicClientWithoutCookiesPassesCSRF(t *testing.T) {
	srv := newCSRFGuardedServer(t)
	resp := doForm(t, srv, "/revoke", url.Values{"token": {"unknown-token"}})
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()
}

func TestUnauthenticatedAPICallsGet401NotCSRF403(t *testing.T) {
	srv := newCSRFGuardedServer(t)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodDelete, "/admin/users/00000000-0000-0000-0000-000000000000", ""},
		{http.MethodPut, "/admin/clients/00000000-0000-0000-0000-000000000000", `{}`},
		{http.MethodPost, "/admin/contacts", `{"email":"a@example.com"}`},
		{http.MethodPost, "/clients", `{"name":"x"}`},
	} {
		resp := doRequest(t, srv, c.method, c.path, "", c.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials: status %d, want 401", c.method, c.path, resp.StatusCode)
			resp.Body.Close()
			continue
		}
		assertErrorCode(t, resp, "invalid_token")
	}
}

// A browser that holds an SSO session still needs the double-submit token:
// that cookie is the ambient credential CSRF protects.
func TestSessionCookieRequestStillNeedsCSRFToken(t *testing.T) {
	srv := newCSRFGuardedServer(t)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/contacts", strings.NewReader(`{"email":"a@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: iam.SessionCookie, Value: "s"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST with session cookie and no CSRF token: status %d, want 403", resp.StatusCode)
	}
}
