package iam

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// #215: /auth/login must bind refresh tokens to a client_id. Without that
// binding, a token stolen via XSS on one origin could be rotated through
// /auth/token by any client_id of the attacker's choosing — the CORS
// wildcard added in #213 made the response globally JS-readable.

func registerAndLogin(t *testing.T, env *testEnv, body string) *http.Response {
	t.Helper()
	postJSON(t, env, "/register", `{"email":"bind@example.com","password":"longpassword","name":"B"}`).Body.Close()
	return postJSON(t, env, "/login", body)
}

func TestLogin_NoClientID_DoesNotIssueRefreshToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp := registerAndLogin(t, env, `{"email":"bind@example.com","password":"longpassword"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login: status=%d body=%s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if _, ok := m["refresh_token"].(string); ok && m["refresh_token"].(string) != "" {
		t.Errorf("expected no refresh_token without client_id (#215); got %v", m["refresh_token"])
	}
	if at, _ := m["access_token"].(string); at == "" {
		t.Error("expected access_token still present")
	}
}

func TestLogin_WithValidClientID_IssuesBoundRefreshToken(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"BindApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)
	clientSecret := c["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"bound@example.com","password":"longpassword","name":"B"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"bound@example.com","password":"longpassword","client_id":"`+clientID+`"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	m := readJSON(t, resp)
	rt, _ := m["refresh_token"].(string)
	if rt == "" {
		t.Fatal("expected refresh_token when client_id provided")
	}

	// Rotating that refresh token with the same client_id must succeed.
	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("refresh rotation with matching client_id failed: status=%d body=%s", r.StatusCode, b)
	}
}

func TestLogin_InvalidClientID_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"bad@example.com","password":"longpassword","name":"B"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"bad@example.com","password":"longpassword","client_id":"does-not-exist"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown client_id: status=%d, want 400", resp.StatusCode)
	}
}

func TestTokenRefresh_StolenTokenCannotBeRotatedByDifferentClient(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	cA := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"AppA","redirect_uris":["http://localhost/cb"]}`))
	cB := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"AppB","redirect_uris":["http://localhost/cb"]}`))
	clientA := cA["client_id"].(string)
	clientB := cB["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"victim@example.com","password":"longpassword","name":"V"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"victim@example.com","password":"longpassword","client_id":"`+clientA+`"}`)
	defer resp.Body.Close()
	m := readJSON(t, resp)
	stolen, _ := m["refresh_token"].(string)
	if stolen == "" {
		t.Fatal("setup: no refresh token")
	}

	// Attacker tries to rotate it with their own client_id.
	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {stolen},
		"client_id":     {clientB},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusOK {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("stolen token accepted under different client_id (#215 bug): body=%s", b)
	}
}

func TestTokenRefresh_LegacyEmptyClientIDToken_Rejected(t *testing.T) {
	// A refresh token already in the DB with empty client_id (from before
	// the fix, or smuggled in by a downgrade attempt) must not be usable.
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"legacy@example.com","password":"longpassword","name":"L"}`).Body.Close()
	u, err := env.store.GetUserByEmail("legacy@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := env.store.CreateRefreshToken("", u.ID, "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {"anything"},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusOK {
		t.Fatalf("legacy empty-client_id refresh token accepted; #215 bypass still open")
	}
}

func TestTokenRefresh_MissingClientID_Rejected(t *testing.T) {
	// Even with the right token, callers must supply client_id on rotation.
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"App","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"miss@example.com","password":"longpassword","name":"M"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"miss@example.com","password":"longpassword","client_id":"`+clientID+`"}`)
	rt, _ := readJSON(t, resp)["refresh_token"].(string)
	resp.Body.Close()

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		// no client_id
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusOK {
		t.Errorf("refresh without client_id accepted; got 200")
	}
}

// --- Audit logging ---

func TestLogin_RejectsBlankBody(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/login", `{}`)
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("blank login accepted: status=%d", resp.StatusCode)
	}
}

// guard: ensure the legacy /token refresh-grant test still passes — i.e. we
// didn't break the standard authorization_code → refresh_token flow.
func TestTokenRefresh_AuthCodeIssuedRefreshTokenRotates(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"App","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)
	secret := c["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"flow@example.com","password":"longpassword","name":"F"}`).Body.Close()
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	auth, _ := postLogin(httpClient, env.srv.URL+"/authorize", url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"flow@example.com"},
		"password":     {"longpassword"},
		"scope":        {"openid"},
	})
	loc, _ := url.Parse(auth.Header.Get("Location"))
	auth.Body.Close()
	code := loc.Query().Get("code")

	tokenResp, _ := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	body, _ := io.ReadAll(tokenResp.Body)
	tokenResp.Body.Close()
	var first map[string]any
	if err := json.NewDecoder(strings.NewReader(string(body))).Decode(&first); err != nil {
		t.Fatal(err)
	}
	rt, _ := first["refresh_token"].(string)
	if rt == "" {
		t.Fatalf("setup missing refresh_token; body=%s", body)
	}

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("standard rotation broke: status=%d body=%s", r.StatusCode, b)
	}
}

// GH-295: /token refresh_token grant must authenticate confidential clients.
// Without client_secret, a stolen refresh token could be rotated by anyone who
// also learned the (public) client_id.

// issueConfidentialClientRefreshToken sets up a confidential client, runs the
// authorization_code flow, and returns (clientID, clientSecret, refreshToken).
func issueConfidentialClientRefreshToken(t *testing.T, env *testEnv, email string) (string, string, string) {
	t.Helper()
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"App","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)
	secret := c["client_secret"].(string)

	postJSON(t, env, "/register",
		`{"email":"`+email+`","password":"longpassword","name":"F"}`).Body.Close()
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	auth, err := postLogin(httpClient, env.srv.URL+"/authorize", url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {email},
		"password":     {"longpassword"},
		"scope":        {"openid"},
	})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	loc, _ := url.Parse(auth.Header.Get("Location"))
	auth.Body.Close()
	code := loc.Query().Get("code")

	tokenResp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatalf("token failed: %v", err)
	}
	body, _ := io.ReadAll(tokenResp.Body)
	tokenResp.Body.Close()
	var first map[string]any
	if err := json.NewDecoder(strings.NewReader(string(body))).Decode(&first); err != nil {
		t.Fatalf("decode token response: %v (body=%s)", err, body)
	}
	rt, _ := first["refresh_token"].(string)
	if rt == "" {
		t.Fatalf("setup missing refresh_token; body=%s", body)
	}
	return clientID, secret, rt
}

// A confidential client MUST present client_secret when rotating a refresh
// token. Without it, the request is rejected with 401 invalid_client — the
// same status/error tokenAuthorizationCode returns for missing credentials.
func TestTokenRefresh_ConfidentialClient_NoSecret_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, _, rt := issueConfidentialClientRefreshToken(t, env, "conf-nosec@example.com")

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		// no client_secret
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("confidential rotation without secret: status=%d body=%s, want 401", r.StatusCode, b)
	}
	m := readJSON(t, r)
	if e, _ := m["error"].(string); e != "invalid_client" {
		t.Errorf("error=%q, want invalid_client", e)
	}
}

// A confidential client with the correct client_secret rotates successfully.
func TestTokenRefresh_ConfidentialClient_WithSecret_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, secret, rt := issueConfidentialClientRefreshToken(t, env, "conf-ok@example.com")

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("confidential rotation with secret failed: status=%d body=%s", r.StatusCode, b)
	}
}

// A public client (token_endpoint_auth_method=none) has no secret. It must
// still be able to rotate its refresh token with only client_id.
func TestTokenRefresh_PublicClient_NoSecret_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"PubApp","redirect_uris":["http://localhost/cb"],"public":true}`))
	clientID := c["client_id"].(string)
	if s, _ := c["client_secret"].(string); s != "" {
		t.Fatalf("setup: public client returned a secret: %q", s)
	}

	postJSON(t, env, "/register",
		`{"email":"pub@example.com","password":"longpassword","name":"P"}`).Body.Close()
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := s256Challenge(verifier)
	auth, err := postLogin(httpClient, env.srv.URL+"/authorize", url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"http://localhost/cb"},
		"email":                 {"pub@example.com"},
		"password":              {"longpassword"},
		"scope":                 {"openid"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	loc, _ := url.Parse(auth.Header.Get("Location"))
	auth.Body.Close()
	code := loc.Query().Get("code")

	tokenResp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if err != nil {
		t.Fatalf("token failed: %v", err)
	}
	body, _ := io.ReadAll(tokenResp.Body)
	tokenResp.Body.Close()
	var first map[string]any
	if err := json.NewDecoder(strings.NewReader(string(body))).Decode(&first); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, body)
	}
	rt, _ := first["refresh_token"].(string)
	if rt == "" {
		t.Fatalf("setup missing refresh_token; body=%s", body)
	}

	r, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("public rotation without secret failed: status=%d body=%s", r.StatusCode, b)
	}
}
