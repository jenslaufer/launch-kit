package iam

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"testing"
)

// pkceFlow runs a /authorize + /token exchange and returns the token-endpoint response.
// Pass empty clientSecret to omit it; pass publicClient=true to create a public client.
type pkceParams struct {
	publicClient  bool
	withPKCE      bool
	wrongVerifier bool
	omitVerifier  bool   // send code_challenge at /authorize but no code_verifier at /token
	clientSecret  string // "" = don't send
}

func runAuthCodeFlow(t *testing.T, env *testEnv, p pkceParams) *http.Response {
	t.Helper()
	tok := adminToken(t, env)

	body := `{"name":"App","redirect_uris":["http://localhost/cb"]}`
	if p.publicClient {
		body = `{"name":"App","redirect_uris":["http://localhost/cb"],"public":true}`
	}
	resp := doReq(t, env, "POST", "/clients", tok, body)
	c := readJSON(t, resp)
	clientID := c["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"user@example.com","password":"longpassword","name":"User"}`).Body.Close()

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	form := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"user@example.com"},
		"password":     {"longpassword"},
		"scope":        {"openid"},
	}
	if p.withPKCE {
		form.Set("code_challenge", challenge)
		form.Set("code_challenge_method", "S256")
	}
	r, _ := postLogin(httpClient, env.srv.URL+"/authorize", form)
	loc, _ := url.Parse(r.Header.Get("Location"))
	r.Body.Close()
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("no code in redirect: %s", r.Header.Get("Location"))
	}

	exchange := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {"http://localhost/cb"},
		"client_id":    {clientID},
	}
	if p.withPKCE && !p.omitVerifier {
		if p.wrongVerifier {
			exchange.Set("code_verifier", "ZZZWRONGZZZ-bUJU1p1r_wW1gFWFOEjXk")
		} else {
			exchange.Set("code_verifier", verifier)
		}
	}
	if p.clientSecret != "" {
		exchange.Set("client_secret", p.clientSecret)
	}
	out, _ := http.PostForm(env.srv.URL+"/token", exchange)
	return out
}

// secretFromCreate creates a confidential client and returns its secret.
func secretFromCreate(t *testing.T, env *testEnv, tok string) string {
	t.Helper()
	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"Conf","redirect_uris":["http://localhost/cb"]}`)
	c := readJSON(t, resp)
	return c["client_secret"].(string)
}

// --- #216: confidential client must require client_secret regardless of PKCE ---

func TestTokenAuthCode_ConfidentialClient_PKCEWithoutSecret_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	resp := runAuthCodeFlow(t, env, pkceParams{
		publicClient: false,
		withPKCE:     true,
		clientSecret: "", // <- missing
	})
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("confidential+PKCE without secret was accepted (#216 bug); body=%s", b)
	}
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status=%d, want 400 or 401", resp.StatusCode)
	}
}

func TestTokenAuthCode_ConfidentialClient_PKCEWithSecret_Accepted(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	body := `{"name":"App","redirect_uris":["http://localhost/cb"]}`
	resp := doReq(t, env, "POST", "/clients", tok, body)
	c := readJSON(t, resp)
	clientID := c["client_id"].(string)
	secret := c["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"u@example.com","password":"longpassword","name":"U"}`).Body.Close()

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	r, _ := postLogin(httpClient, env.srv.URL+"/authorize", url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"http://localhost/cb"},
		"email":                 {"u@example.com"},
		"password":              {"longpassword"},
		"scope":                 {"openid"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	})
	loc, _ := url.Parse(r.Header.Get("Location"))
	r.Body.Close()
	code := loc.Query().Get("code")

	out, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"client_secret": {secret},
		"code_verifier": {verifier},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer out.Body.Close()
	if out.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(out.Body)
		t.Fatalf("confidential+PKCE+secret: status=%d body=%s", out.StatusCode, b)
	}
}

func TestTokenAuthCode_ConfidentialClient_PKCEWithWrongSecret_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	resp := runAuthCodeFlow(t, env, pkceParams{
		publicClient: false,
		withPKCE:     true,
		clientSecret: "totally-wrong-secret",
	})
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("wrong secret was accepted; status=%d", resp.StatusCode)
	}
}

// --- Public clients (token_endpoint_auth_method=none) ---

func TestTokenAuthCode_PublicClient_PKCEWithoutSecret_Accepted(t *testing.T) {
	env := newHandlerEnv(t)
	resp := runAuthCodeFlow(t, env, pkceParams{
		publicClient: true,
		withPKCE:     true,
		clientSecret: "",
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("public+PKCE: status=%d body=%s", resp.StatusCode, b)
	}
}

func TestTokenAuthCode_PublicClient_WrongVerifier_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	resp := runAuthCodeFlow(t, env, pkceParams{
		publicClient:  true,
		withPKCE:      true,
		wrongVerifier: true,
	})
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("wrong verifier accepted; status=%d", resp.StatusCode)
	}
}

// The no-challenge case is now rejected earlier, at /authorize (see
// TestAuthorize_PublicClient_NoPKCE_Rejected400), so token-time enforcement
// is exercised via a code minted WITH a challenge but redeemed WITHOUT a
// verifier.
func TestTokenAuthCode_PublicClient_NoPKCE_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	resp := runAuthCodeFlow(t, env, pkceParams{
		publicClient: true,
		withPKCE:     true,
		omitVerifier: true,
	})
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("public client without code_verifier was accepted; PKCE is mandatory for public clients")
	}
}

// --- Public-client response shape ---

func TestCreateClient_PublicFlag_ReturnsNoSecret(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"PubApp","redirect_uris":["http://localhost/cb"],"public":true}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["client_id"] == nil || m["client_id"].(string) == "" {
		t.Error("missing client_id")
	}
	if s, _ := m["client_secret"].(string); s != "" {
		t.Errorf("public client must not return a secret; got %q", s)
	}
}
