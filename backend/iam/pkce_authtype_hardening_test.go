package iam

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// These tests cover three IAM defense-in-depth hardenings:
//  1. /authorize rejects a public client that omits code_challenge (PKCE is
//     mandatory for token_endpoint_auth_method=none) — closing the gap at
//     authorize-time, not just at the token endpoint.
//  2. VerifyPKCE compares the challenge in constant time (behavior-preserving).
//  3. requireAuth explicitly rejects client_credentials (service) tokens on
//     user endpoints with 403 instead of an incidental "user not found" 401,
//     and the grant side mirrors it: public clients cannot obtain service
//     tokens (explicit unauthorized_client, not an incidental secret miss).

// noRedirectClient returns an http.Client that does not follow redirects, so the
// raw /authorize response (302 with a code, or 400) is observable.
func noRedirectClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// createClient creates an OAuth client (public or confidential) and returns its id.
func createClient(t *testing.T, env *testEnv, public bool) string {
	t.Helper()
	tok := adminToken(t, env)
	body := `{"name":"App","redirect_uris":["http://localhost/cb"]}`
	if public {
		body = `{"name":"App","redirect_uris":["http://localhost/cb"],"public":true}`
	}
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok, body))
	id, _ := c["client_id"].(string)
	if id == "" {
		t.Fatal("setup: no client_id returned")
	}
	return id
}

// s256Challenge derives the S256 code_challenge for a verifier.
func s256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorize posts valid credentials to /authorize for the given client, optionally
// including a code_challenge, and returns the raw (non-followed) response.
func authorize(t *testing.T, env *testEnv, clientID, codeChallenge string) *http.Response {
	t.Helper()
	postJSON(t, env, "/register", `{"email":"user@example.com","password":"longpassword","name":"User"}`).Body.Close()
	form := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"user@example.com"},
		"password":     {"longpassword"},
		"scope":        {"openid"},
	}
	if codeChallenge != "" {
		form.Set("code_challenge", codeChallenge)
		form.Set("code_challenge_method", "S256")
	}
	resp, err := postLogin(noRedirectClient(), env.srv.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// --- Item 1: PKCE enforced at /authorize for public clients ---

// A public client that authenticates but omits code_challenge must be rejected
// with 400 — no auth code is minted. Before the fix, /authorize issued a 302
// redirect carrying a code. The form POST gets the German link-error page
// (#339); JSON callers keep invalid_request (authorize_errors_test.go).
func TestAuthorize_PublicClient_NoPKCE_Rejected400(t *testing.T) {
	env := newHandlerEnv(t)
	clientID := createClient(t, env, true)

	resp := authorize(t, env, clientID, "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (public client without PKCE must be rejected at authorize)", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Errorf("expected no redirect, got Location=%q", loc)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), invalidLinkText) {
		t.Errorf("body = %s, want %q", body, invalidLinkText)
	}
}

// A public client WITH a code_challenge still succeeds: /authorize redirects with a code.
func TestAuthorize_PublicClient_WithPKCE_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	clientID := createClient(t, env, true)

	resp := authorize(t, env, clientID, s256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302 redirect", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("code") == "" {
		t.Errorf("expected an auth code in redirect, got %q", resp.Header.Get("Location"))
	}
}

// Guard against over-enforcement: a CONFIDENTIAL client with no code_challenge
// must still succeed — the new gate applies only to public clients.
func TestAuthorize_ConfidentialClient_NoPKCE_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	clientID := createClient(t, env, false)

	resp := authorize(t, env, clientID, "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302 redirect (confidential clients may omit PKCE)", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("code") == "" {
		t.Errorf("expected an auth code in redirect, got %q", resp.Header.Get("Location"))
	}
}

// --- Item 2: constant-time PKCE compare is behavior-preserving ---

func TestVerifyPKCE_BehaviorPreserved(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := s256Challenge(verifier)

	if !VerifyPKCE(verifier, challenge, "S256") {
		t.Error("matching verifier/challenge must verify true")
	}
	if VerifyPKCE("wrong-verifier", challenge, "S256") {
		t.Error("mismatched verifier must verify false")
	}
	if VerifyPKCE(verifier, challenge, "plain") {
		t.Error("non-S256 method must verify false")
	}
}

// --- Item 3: requireAuth rejects client_credentials tokens ---

// A client_credentials (service) token presented to a requireAuth-protected
// endpoint must be rejected with 403 insufficient_scope (RFC 6750 pairing;
// matches requireAdmin's convention). Before the fix it fell
// through to the user lookup and returned 401 "user not found".
func TestRequireAuth_ClientCredentialsToken_Rejected403(t *testing.T) {
	env := newHandlerEnv(t)
	svcTok, err := env.tokens.CreateServiceToken("svc-client", "svc-client", harnessTenantID, nil)
	if err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "POST", "/password", svcTok,
		`{"current_password":"x","new_password":"newlongpassword"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a client_credentials token on a user endpoint", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if e, _ := m["error"].(string); e != "insufficient_scope" {
		t.Errorf("error = %q, want insufficient_scope", e)
	}
}

// A normal user access token on the same endpoint still succeeds.
func TestRequireAuth_UserToken_StillSucceeds(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"u3@example.com","password":"longpassword","name":"U3"}`).Body.Close()
	resp := postJSON(t, env, "/login", `{"email":"u3@example.com","password":"longpassword"}`)
	userTok, _ := readJSON(t, resp)["access_token"].(string)
	if userTok == "" {
		t.Fatal("setup: no user access token")
	}

	pwResp := doReq(t, env, "POST", "/password", userTok,
		`{"current_password":"longpassword","new_password":"newlongpassword"}`)
	defer pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(pwResp.Body)
		t.Fatalf("status = %d, want 200 for a user token; body=%s", pwResp.StatusCode, b)
	}
}

// --- Item 3, grant side: public clients must not obtain service tokens ---

// A public client presenting any secret to the client_credentials grant is
// rejected explicitly (RFC 6749 §4.4 limits the grant to confidential
// clients), not merely because its empty secret hash fails to validate.
func TestTokenClientCredentials_PublicClient_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	clientID := createClient(t, env, true)

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {clientID},
		"client_secret": {"guessed-or-leaked-value"},
	}
	resp, err := http.PostForm(env.srv.URL+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a public client on client_credentials", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if e, _ := m["error"].(string); e != "unauthorized_client" {
		t.Errorf("error = %q, want unauthorized_client", e)
	}
}
