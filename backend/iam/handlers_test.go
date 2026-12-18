package iam

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/tenantctx"
	_ "modernc.org/sqlite"
)

// harnessTenantID is the tenant the handler test server operates under. Production
// always routes through tenant.Middleware, which sets a non-empty tenant on every
// request; the bare test mux must do the same so admin tokens carry a real `tid`
// (CheckAdmin fails closed on an empty tid — see #261).
const harnessTenantID = "default"

// injectTenant mimics tenant.Middleware for the test mux: every request is scoped
// to harnessTenantID so handlers mint and validate tokens with a non-empty tid.
func injectTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(tenantctx.WithID(r.Context(), harnessTenantID)))
	})
}

type testEnv struct {
	srv    *httptest.Server
	store  *Store
	tokens *TokenService
	h      *Handler
}

func newHandlerEnv(t *testing.T) *testEnv {
	t.Helper()
	db := newTestDB(t)

	// Add contacts table for activate tests
	db.Exec(`CREATE TABLE IF NOT EXISTS contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
		user_id TEXT REFERENCES users(id), unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL, invite_token TEXT UNIQUE,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, email)
	)`)

	store := NewStore(db)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenService(key, "http://test-issuer")
	registry := NewStaticTokenRegistry(tokens)
	h := NewHandler(store, registry, "http://test-issuer")

	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.Health)
	mux.HandleFunc("/register", h.Register)
	mux.HandleFunc("/login", h.Login)
	mux.HandleFunc("/authorize", h.Authorize)
	mux.HandleFunc("/logout", h.Logout)
	mux.HandleFunc("/token", h.Token)
	mux.HandleFunc("/userinfo", h.UserInfo)
	mux.HandleFunc("/jwks", h.JWKS)
	mux.HandleFunc("/.well-known/openid-configuration", h.Discovery)
	mux.HandleFunc("/revoke", h.Revoke)
	mux.HandleFunc("/clients", h.CreateClient)
	mux.HandleFunc("/admin/users", h.AdminListUsers)
	mux.HandleFunc("/admin/users/", h.AdminUserByID)
	mux.HandleFunc("/admin/clients", h.AdminListClients)
	mux.HandleFunc("/admin/clients/", h.AdminClientByID)
	mux.HandleFunc("/activate/", h.Activate)
	mux.HandleFunc("/password", h.ChangePassword)
	mux.HandleFunc("/forgot-password", h.ForgotPassword)
	mux.HandleFunc("/reset-password/", h.ResetPassword)
	mux.HandleFunc("/verify-email/", h.VerifyEmail)

	srv :=httptest.NewServer(injectTenant(mux))
	t.Cleanup(func() { srv.Close() })

	// env.store is scoped to the same tenant the middleware injects, so test
	// setup data and the handlers operate on the same tenant rows.
	return &testEnv{srv: srv, store: store.ForTenant(harnessTenantID), tokens: tokens, h: h}
}

func adminToken(t *testing.T, env *testEnv) string {
	t.Helper()
	env.store.SeedAdmin("admin@test.com", "adminpass", "Admin")
	resp := postJSON(t, env, "/login", `{"email":"admin@test.com","password":"adminpass"}`)
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	return tok.AccessToken
}

func postJSON(t *testing.T, env *testEnv, path, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(env.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func doReq(t *testing.T, env *testEnv, method, path, token, body string) *http.Response {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, env.srv.URL+path, bodyReader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return m
}

// --- Health ---

func TestHealthEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/health", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if m["status"] != "ok" {
		t.Errorf("status = %v", m["status"])
	}
}

// --- Register ---

func TestRegister(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"new@example.com","password":"secret12","name":"New"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["email"] != "new@example.com" {
		t.Errorf("email = %v", m["email"])
	}
}

func TestRegisterDuplicate(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"dup@example.com","password":"secret12","name":"Dup"}`).Body.Close()
	resp := postJSON(t, env, "/register", `{"email":"dup@example.com","password":"secret12","name":"Dup2"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
}

func TestRegisterInvalidEmail(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"bad","password":"secret12","name":"Bad"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestRegisterNoPassword(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"np@example.com","name":"NP"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestRegisterNoName(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"nn@example.com","password":"secret12"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// GET /register is the hosted sign-up form; other methods stay 405.
func TestRegisterMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "PUT", "/register", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- Login ---

func TestLogin(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"LoginApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"login@example.com","password":"secret12","name":"Login"}`).Body.Close()

	// Bound login: with client_id, a refresh token is issued (#215).
	resp := postJSON(t, env, "/login",
		`{"email":"login@example.com","password":"secret12","client_id":"`+clientID+`"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["access_token"] == nil || m["access_token"] == "" {
		t.Error("no access_token")
	}
	if m["refresh_token"] == nil || m["refresh_token"] == "" {
		t.Error("no refresh_token (client_id was provided)")
	}
	if m["id_token"] == nil || m["id_token"] == "" {
		t.Error("no id_token")
	}
}

func TestLoginWrongPassword(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"lw@example.com","password":"secret12","name":"LW"}`).Body.Close()
	resp := postJSON(t, env, "/login", `{"email":"lw@example.com","password":"wrong"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestLoginMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/login", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- UserInfo ---

func TestUserInfo(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"ui@example.com","password":"secret12","name":"UI"}`).Body.Close()
	resp := postJSON(t, env, "/login", `{"email":"ui@example.com","password":"secret12"}`)
	tok := readJSON(t, resp)["access_token"].(string)

	resp = doReq(t, env, "GET", "/userinfo", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if m["email"] != "ui@example.com" {
		t.Errorf("email = %v", m["email"])
	}
}

func TestUserInfoNoToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/userinfo", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestUserInfoInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/userinfo", "bad-token", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- JWKS ---

func TestJWKSEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/jwks", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if m["keys"] == nil {
		t.Error("no keys in JWKS")
	}
}

// --- Discovery ---

func TestDiscovery(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/.well-known/openid-configuration", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if m["issuer"] != "http://test-issuer" {
		t.Errorf("issuer = %v", m["issuer"])
	}
	if m["authorization_endpoint"] == nil {
		t.Error("missing authorization_endpoint")
	}
}

// --- Revoke ---

func TestRevoke(t *testing.T) {
	env := newHandlerEnv(t)
	adm := adminToken(t, env)
	cli := readJSON(t, doReq(t, env, "POST", "/clients", adm,
		`{"name":"RevApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := cli["client_id"].(string)
	secret := cli["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"rev@example.com","password":"secret12","name":"Rev"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"rev@example.com","password":"secret12","client_id":"`+clientID+`"}`)
	tok := readJSON(t, resp)
	rt := tok["refresh_token"].(string)

	// Revoke a client-bound token: client credentials are required.
	resp, _ = http.PostForm(env.srv.URL+"/revoke", url.Values{
		"token":         {rt},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d body=%s", resp.StatusCode, b)
	}
	resp.Body.Close()

	// Revoke nonexistent — should still return 200 per RFC 7009.
	resp, _ = http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {"nonexistent"}})
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestRevokeNoToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestRevokeMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/revoke", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- CreateClient ---

func TestCreateClientEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"MyApp","redirect_uris":["http://localhost/cb"]}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	// The body carries the one-time secret: no cache may keep it.
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	m := readJSON(t, resp)
	if m["client_id"] == nil || m["client_id"] == "" {
		t.Error("no client_id")
	}
	if m["client_secret"] == nil || m["client_secret"] == "" {
		t.Error("no client_secret")
	}
}

func TestCreateClientNoName(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok, `{"redirect_uris":["http://localhost/cb"]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestCreateClientNoRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"NoURIs"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestCreateClientMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/clients", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// invalidRedirectURIs are rejected by ValidRedirectTarget (#366).
var invalidRedirectURIs = []string{
	"javascript:alert(1)", "JavaScript://x/%0aalert(1)", "data:text/html,x", "data://x/y",
	"vbscript:msgbox(1)", "vbscript://x/y",
	"/relative/cb", "cb", "https://", "myapp:/callback",
	// #372: fragments, plain http beyond loopback, hostless http(s).
	"https://app.example.com/cb#x", "http://localhost/cb#", "http://app.example.com/cb",
	"http://localhost.evil.com/cb", "http://127.0.0.2/cb", "http:/cb", "https:/cb",
	"com.example.app:/cb#frag",
	// review of #375: empty host behind a port, userinfo, trailing dot, risky schemes.
	"https://:443/cb", "myapp://:1/x", "http://localhost@evil.com/cb", "http://localhost./cb",
	"HTTP://evil.com/cb", "file://host/share", "ws://app/cb", "wss://app/cb", "ftp://app/cb",
	"intent://app/cb", "blob:https://app/x", "com.example.app:cb", "com.example.app:", "com.example.app://", "com.example.app:?x=1",
	// #378: browser-internal schemes with a host, any case.
	"chrome://settings", "CHROME://settings", "edge://x/cb", "brave://settings", "opera://settings",
	"chrome-extension://abcdefghijklmnop/cb.html",
}

// validRedirectURIs must keep working on create and update (#366).
var validRedirectURIs = []string{
	"https://app.example.com/cb", "http://localhost:9999/callback",
	"http://127.0.0.1:8080/cb", "http://[::1]:3000/cb", "http://LOCALHOST/cb", "HTTP://localhost/cb",
	"https://app.example.com/cb?x=1", "com.example.app:/oauth2redirect", "com.example.app:/",
	// #378: exact scheme match only; lookalikes stay valid.
	"chromeapp://callback", "com.chrome.app:/cb",
	"myapp://callback",
}

func TestValidRedirectTarget(t *testing.T) {
	for _, u := range validRedirectURIs {
		if !ValidRedirectTarget(u) {
			t.Errorf("ValidRedirectTarget(%q) = false, want true", u)
		}
	}
	for _, u := range invalidRedirectURIs {
		if ValidRedirectTarget(u) {
			t.Errorf("ValidRedirectTarget(%q) = true, want false", u)
		}
	}
}

func assertInvalidRedirectURI(t *testing.T, resp *http.Response, method, uri string) {
	t.Helper()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("%s %q: status = %d, want 400", method, uri, resp.StatusCode)
		return
	}
	m := readJSON(t, resp)
	if m["error"] != "invalid_request" || m["error_description"] != "invalid redirect_uri: "+uri {
		t.Errorf("%s %q: body = %v", method, uri, m)
	}
}

func TestCreateClientRejectsInvalidRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	before, _ := env.store.ListClients()
	for _, bad := range invalidRedirectURIs {
		for _, public := range []bool{false, true} {
			body, _ := json.Marshal(map[string]any{
				"name": "Bad", "public": public, "redirect_uris": []string{"https://app/cb", bad},
			})
			assertInvalidRedirectURI(t, doReq(t, env, "POST", "/clients", tok, string(body)), "POST", bad)
		}
	}
	after, _ := env.store.ListClients()
	if len(after) != len(before) {
		t.Errorf("client count = %d, want %d", len(after), len(before))
	}
}

func TestUpdateClientRejectsInvalidRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	id := created["client_id"].(string)
	for _, bad := range invalidRedirectURIs {
		body, _ := json.Marshal(map[string]any{"name": "Renamed", "redirect_uris": []string{bad}})
		assertInvalidRedirectURI(t, doReq(t, env, "PUT", "/admin/clients/"+id, tok, string(body)), "PUT", bad)
	}
	c, _ := env.store.GetClient(id)
	if c.Name != "App" || len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "https://app/cb" {
		t.Errorf("rejected PUT changed the client: %+v", c)
	}
}

// An empty list would leave a client no sign-in can complete; create already
// rejects it, so update must too. Omitting the field keeps the stored list.
func TestUpdateClientRejectsEmptyRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	id := created["client_id"].(string)
	resp := doReq(t, env, "PUT", "/admin/clients/"+id, tok, `{"name":"Renamed","redirect_uris":[]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT []: status = %d, want 400", resp.StatusCode)
	}
	if m := readJSON(t, resp); m["error"] != "invalid_request" || m["error_description"] != "at least one redirect_uri required" {
		t.Errorf("PUT []: body = %v", m)
	}
	c, _ := env.store.GetClient(id)
	if c.Name != "App" || len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "https://app/cb" {
		t.Errorf("rejected PUT changed the client: %+v", c)
	}
	resp = doReq(t, env, "PUT", "/admin/clients/"+id, tok, `{"name":"Renamed"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT without redirect_uris: status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
	c, _ = env.store.GetClient(id)
	if c.Name != "Renamed" || len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "https://app/cb" {
		t.Errorf("name-only PUT: %+v", c)
	}
}

func TestClientAPIAcceptsValidRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	body, _ := json.Marshal(map[string]any{"name": "App", "redirect_uris": validRedirectURIs})
	resp := doReq(t, env, "POST", "/clients", tok, string(body))
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST status = %d, body = %s", resp.StatusCode, b)
	}
	id := readJSON(t, resp)["client_id"].(string)
	for _, good := range validRedirectURIs {
		body, _ := json.Marshal(map[string]any{"redirect_uris": []string{good}})
		resp := doReq(t, env, "PUT", "/admin/clients/"+id, tok, string(body))
		if resp.StatusCode != http.StatusOK {
			t.Errorf("PUT %q: status = %d, want 200", good, resp.StatusCode)
		}
		resp.Body.Close()
	}
	c, _ := env.store.GetClient(id)
	if len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "myapp://callback" {
		t.Errorf("stored redirect_uris = %v", c.RedirectURIs)
	}
}

// --- Token Endpoint ---

func TestTokenRefreshTokenGrant(t *testing.T) {
	env := newHandlerEnv(t)
	adm := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", adm,
		`{"name":"RotateApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)
	clientSecret := c["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"tok@example.com","password":"secret12","name":"Tok"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"tok@example.com","password":"secret12","client_id":"`+clientID+`"}`)
	tok := readJSON(t, resp)
	rt := tok["refresh_token"].(string)

	resp, _ = http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["access_token"] == nil {
		t.Error("no access_token")
	}
	if m["refresh_token"] == nil {
		t.Error("no new refresh_token (rotation)")
	}
}

func TestTokenInvalidRefreshToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"invalid"},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestTokenNoRefreshToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type": {"refresh_token"},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestTokenUnsupportedGrant(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type": {"client_credentials"},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestTokenMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/token", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- Authorize ---

func TestAuthorizeGET(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/authorize?"+appQuery(t, env).Encode(), "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "Anmelden") {
		t.Error("login form not rendered")
	}
}

func TestAuthorizePOST(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create client and user
	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"AuthApp","redirect_uris":["http://localhost/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"auth@example.com","password":"secret12","name":"Auth"}`).Body.Close()

	// POST authorize (don't follow redirects)
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	form := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"auth@example.com"},
		"password":     {"secret12"},
		"state":        {"mystate"},
		"scope":        {"openid"},
	}
	resp, err := postLogin(httpClient, env.srv.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.Contains(loc, "code=") {
		t.Errorf("redirect missing code: %s", loc)
	}
	if !strings.Contains(loc, "state=mystate") {
		t.Errorf("redirect missing state: %s", loc)
	}
}

func TestAuthorizePOSTWrongPassword(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["http://localhost/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	postJSON(t, env, "/register", `{"email":"wp@example.com","password":"secret12","name":"WP"}`).Body.Close()

	form := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"wp@example.com"},
		"password":     {"wrong"},
	}
	resp, err := postLogin(http.DefaultClient, env.srv.URL+"/authorize", form)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "E-Mail oder Passwort ist falsch.") {
		t.Errorf("body missing German login error: %s", body)
	}
}

func TestAuthorizeMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "DELETE", "/authorize", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- Full Auth Code Flow with PKCE ---

func TestFullAuthCodeFlowWithPKCE(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create a public client — PKCE-only auth is for public clients (#216).
	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"PKCE","redirect_uris":["http://localhost/cb"],"public":true}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	// Register user
	postJSON(t, env, "/register", `{"email":"pkce@example.com","password":"secret12","name":"PKCE"}`).Body.Close()

	// Generate PKCE
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	h := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(h[:])

	// Authorize
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	form := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"http://localhost/cb"},
		"email":                 {"pkce@example.com"},
		"password":              {"secret12"},
		"scope":                 {"openid"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	resp, _ = postLogin(httpClient, env.srv.URL+"/authorize", form)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatal("no code in redirect")
	}

	// Exchange code for tokens
	resp, _ = http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("token exchange: status = %d, body = %s", resp.StatusCode, b)
	}
	tokenResp := readJSON(t, resp)
	if tokenResp["access_token"] == nil {
		t.Error("no access_token")
	}
	if tokenResp["id_token"] == nil {
		t.Error("no id_token")
	}
}

// --- Admin User Endpoints ---

func TestAdminListUsers(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "GET", "/admin/users", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	var users []any
	json.NewDecoder(resp.Body).Decode(&users)
	if len(users) < 1 {
		t.Error("expected at least 1 user (admin)")
	}
}

func TestAdminListUsersUnauthorized(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/admin/users", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestAdminListUsersForbiddenForNonAdmin(t *testing.T) {
	env := newHandlerEnv(t)

	postJSON(t, env, "/register", `{"email":"regular@example.com","password":"secret12","name":"Regular"}`).Body.Close()
	resp := postJSON(t, env, "/login", `{"email":"regular@example.com","password":"secret12"}`)
	tok := readJSON(t, resp)["access_token"].(string)

	resp = doReq(t, env, "GET", "/admin/users", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
}

func TestAdminGetUserByID(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Register a user
	resp := postJSON(t, env, "/register", `{"email":"get@example.com","password":"secret12","name":"Get"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	resp = doReq(t, env, "GET", "/admin/users/"+id, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	got := readJSON(t, resp)
	if got["email"] != "get@example.com" {
		t.Errorf("email = %v", got["email"])
	}
}

func TestAdminUpdateUser(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := postJSON(t, env, "/register", `{"email":"upd@example.com","password":"secret12","name":"Old"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	resp = doReq(t, env, "PUT", "/admin/users/"+id, tok, `{"name":"New","role":"admin"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	updated := readJSON(t, resp)
	if updated["name"] != "New" {
		t.Errorf("name = %v", updated["name"])
	}
	if updated["role"] != "admin" {
		t.Errorf("role = %v", updated["role"])
	}
}

func TestAdminUpdateUserInvalidRole(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := postJSON(t, env, "/register", `{"email":"role@example.com","password":"secret12","name":"Role"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	resp = doReq(t, env, "PUT", "/admin/users/"+id, tok, `{"role":"superadmin"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestAdminDeleteUser(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := postJSON(t, env, "/register", `{"email":"del@example.com","password":"secret12","name":"Del"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	resp = doReq(t, env, "DELETE", "/admin/users/"+id, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doReq(t, env, "GET", "/admin/users/"+id, tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("after delete: status = %d", resp.StatusCode)
	}
}

func TestAdminDeleteSelf(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	admin, _ := env.store.GetUserByEmail("admin@test.com")
	resp := doReq(t, env, "DELETE", "/admin/users/"+admin.ID, tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (cannot delete yourself)", resp.StatusCode)
	}
}

// --- Admin Client Endpoints ---

func TestAdminListClients(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "GET", "/admin/clients", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminDeleteClientEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"DelApp","redirect_uris":["https://del/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	resp = doReq(t, env, "DELETE", "/admin/clients/"+clientID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminDeleteClientNotFound(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "DELETE", "/admin/clients/00000000-0000-0000-0000-000000000000", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// --- Admin Update Client ---

func TestUpdateClient(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create client
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"OrigApp","redirect_uris":["https://orig/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	// Update
	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, tok,
		`{"name":"NewApp","redirect_uris":["https://new/cb"]}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	updated := readJSON(t, resp)
	if updated["name"] != "NewApp" {
		t.Errorf("name = %v, want NewApp", updated["name"])
	}
	uris := updated["redirect_uris"].([]any)
	if len(uris) != 1 || uris[0] != "https://new/cb" {
		t.Errorf("redirect_uris = %v", uris)
	}

	// GET to verify persistence
	resp = doReq(t, env, "GET", "/admin/clients/"+clientID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d", resp.StatusCode)
	}
	got := readJSON(t, resp)
	if got["name"] != "NewApp" {
		t.Errorf("after get: name = %v", got["name"])
	}
}

func TestUpdateClientNotFound(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "PUT", "/admin/clients/00000000-0000-0000-0000-000000000000", tok,
		`{"name":"X","redirect_uris":["https://x/cb"]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestUpdateClientPartial(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"Partial","redirect_uris":["https://a/cb","https://b/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	// Update only name
	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, tok,
		`{"name":"Renamed"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("name-only: status = %d, body = %s", resp.StatusCode, b)
	}
	updated := readJSON(t, resp)
	if updated["name"] != "Renamed" {
		t.Errorf("name = %v", updated["name"])
	}
	uris := updated["redirect_uris"].([]any)
	if len(uris) != 2 {
		t.Errorf("redirect_uris should be preserved, got %v", uris)
	}

	// Update only redirect_uris
	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, tok,
		`{"redirect_uris":["https://only/cb"]}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("uris-only: status = %d, body = %s", resp.StatusCode, b)
	}
	updated = readJSON(t, resp)
	if updated["name"] != "Renamed" {
		t.Errorf("name should be preserved, got %v", updated["name"])
	}
	uris = updated["redirect_uris"].([]any)
	if len(uris) != 1 || uris[0] != "https://only/cb" {
		t.Errorf("redirect_uris = %v", uris)
	}
}

func TestUpdateClientSecretUnchanged(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"SecretApp","redirect_uris":["https://s/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)
	originalSecret := client["client_secret"].(string)

	// Update client
	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, tok,
		`{"name":"Updated"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	updated := readJSON(t, resp)
	// Response should not contain secret
	if updated["client_secret"] != nil {
		t.Error("update response should not expose client_secret")
	}

	// Original secret should still work
	c, err := env.store.GetClient(clientID)
	if err != nil {
		t.Fatal(err)
	}
	if !env.store.ValidateClientSecret(c, originalSecret) {
		t.Error("original secret no longer valid after update")
	}
}

func TestUpdateClientRequiresAdmin(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"AdminOnly","redirect_uris":["https://a/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	// Without token
	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, "",
		`{"name":"Hacked"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: status = %d, want 401", resp.StatusCode)
	}

	// Non-admin token
	postJSON(t, env, "/register", `{"email":"regular@example.com","password":"longpassword","name":"Reg"}`).Body.Close()
	loginResp := postJSON(t, env, "/login", `{"email":"regular@example.com","password":"longpassword"}`)
	userTok := readJSON(t, loginResp)["access_token"].(string)

	resp = doReq(t, env, "PUT", "/admin/clients/"+clientID, userTok,
		`{"name":"Hacked"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin: status = %d, want 403", resp.StatusCode)
	}
}

// --- Activate Endpoint ---

func TestActivateGET(t *testing.T) {
	env := newHandlerEnv(t)
	db := env.store.DB()
	db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('c1', 'default', 'act@example.com', 'Act', 'unsub1', 'act-token', 'api', datetime('now'), datetime('now'))`)

	resp := doReq(t, env, "GET", "/activate/act-token", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "act@example.com") {
		t.Error("activation form should show email")
	}
}

func TestActivateGETInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/activate/bad-token", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestActivatePOSTJSON(t *testing.T) {
	env := newHandlerEnv(t)
	db := env.store.DB()
	db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('c2', 'default', 'actpost@example.com', 'ActPost', 'unsub2', 'act-post-token', 'api', datetime('now'), datetime('now'))`)

	resp := doReq(t, env, "POST", "/activate/act-post-token", "", `{"password":"longpassword"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["status"] != "activated" {
		t.Errorf("status = %v", m["status"])
	}
}

func TestActivatePOSTShortPassword(t *testing.T) {
	env := newHandlerEnv(t)
	db := env.store.DB()
	db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('c3', 'default', 'short@example.com', 'Short', 'unsub3', 'act-short-token', 'api', datetime('now'), datetime('now'))`)

	resp := doReq(t, env, "POST", "/activate/act-short-token", "", `{"password":"short"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// --- C-2: Password minimum on /register ---

func TestRegisterShortPassword(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"short@example.com","password":"abc","name":"Short"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("short password: status = %d, want 400", resp.StatusCode)
	}
}

// --- M-4: Cache-Control on token responses ---

func TestLoginResponseCacheHeaders(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"cache@example.com","password":"longpassword","name":"Cache"}`).Body.Close()
	resp := postJSON(t, env, "/login", `{"email":"cache@example.com","password":"longpassword"}`)
	defer resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("Pragma") != "no-cache" {
		t.Errorf("Pragma = %q, want no-cache", resp.Header.Get("Pragma"))
	}
}

func TestTokenResponseCacheHeaders(t *testing.T) {
	env := newHandlerEnv(t)
	adm := adminToken(t, env)
	cli := readJSON(t, doReq(t, env, "POST", "/clients", adm,
		`{"name":"CacheApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := cli["client_id"].(string)
	clientSecret := cli["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"tcache@example.com","password":"longpassword","name":"TC"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"tcache@example.com","password":"longpassword","client_id":"`+clientID+`"}`)
	tok := readJSON(t, resp)
	rt := tok["refresh_token"].(string)

	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
}

// --- M-7: Email length validation ---

func TestRegisterEmailTooLong(t *testing.T) {
	env := newHandlerEnv(t)
	long := strings.Repeat("a", 250) + "@b.co" // 255 chars > 254 limit
	body := fmt.Sprintf(`{"email":"%s","password":"longpassword","name":"Long"}`, long)
	resp := postJSON(t, env, "/register", body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("long email: status = %d, want 400", resp.StatusCode)
	}
}

// --- H-1: PKCE enforcement (no PKCE, no client_secret = must be rejected) ---

func TestTokenAuthCodeNoPKCENoSecret(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create client
	resp := doReq(t, env, "POST", "/clients", tok, `{"name":"NoPKCE","redirect_uris":["http://localhost/cb"]}`)
	client := readJSON(t, resp)
	clientID := client["client_id"].(string)

	// Register user
	postJSON(t, env, "/register", `{"email":"nopkce@example.com","password":"longpassword","name":"NP"}`).Body.Close()

	// Authorize WITHOUT code_challenge
	httpClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	form := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {"http://localhost/cb"},
		"email":        {"nopkce@example.com"},
		"password":     {"longpassword"},
		"scope":        {"openid"},
	}
	resp, _ = postLogin(httpClient, env.srv.URL+"/authorize", form)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	code := loc.Query().Get("code")

	// Exchange WITHOUT code_verifier AND WITHOUT client_secret.
	// Confidential clients must present client_secret unconditionally (#216),
	// so this must be rejected. 401 = invalid_client per OAuth2 §5.2.
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {"http://localhost/cb"},
		"client_id":    {clientID},
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
		t.Errorf("no PKCE, no secret: status = %d, want 400 or 401", resp.StatusCode)
	}
}

// --- Registration policy ---

type denyRegistration struct{}

func (denyRegistration) IsRegistrationEnabled(string) (bool, error) { return false, nil }

// failingRegistration models a policy whose tenant lookup hits a DB failure.
type failingRegistration struct{}

func (failingRegistration) IsRegistrationEnabled(string) (bool, error) {
	return false, errors.New("database is locked")
}

// captureLog redirects the standard logger into a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// A failed policy lookup is a server error, not a refusal (#355).
func TestRegisterPolicyErrorIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	store := NewStore(env.store.DB())
	h := NewHandler(store, NewStaticTokenRegistry(env.tokens), "http://test-issuer")
	h.Registration = failingRegistration{}
	logs := captureLog(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/register",
		strings.NewReader(`{"email":"new@example.com","password":"longpassword","name":"New"}`))
	req = req.WithContext(tenantctx.WithID(req.Context(), harnessTenantID))
	h.Register(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "server_error" {
		t.Errorf("error = %q, want server_error", body["error"])
	}
	want := "registration policy tenant=" + harnessTenantID + ": database is locked"
	if !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want it to contain %q", logs.String(), want)
	}
	if u, _ := store.ForTenant(harnessTenantID).GetUserByEmail("new@example.com"); u != nil {
		t.Error("user created despite policy error")
	}
}

func TestRegisterDisabledByPolicy(t *testing.T) {
	env := newHandlerEnv(t)
	// Patch handler to deny registration
	// We need to reach the handler — recreate with policy
	db := env.store.DB()
	store := NewStore(db)
	key := env.tokens
	registry := NewStaticTokenRegistry(key)
	h := NewHandler(store, registry, "http://test-issuer")
	h.Registration = denyRegistration{}

	mux := http.NewServeMux()
	mux.HandleFunc("/register", h.Register)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/register", "application/json",
		strings.NewReader(`{"email":"blocked@example.com","password":"longpassword","name":"Blocked"}`))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("registration disabled: status = %d, want 403", resp.StatusCode)
	}
}

// --- ChangePassword ---

func userToken(t *testing.T, env *testEnv, email, password string) string {
	t.Helper()
	postJSON(t, env, "/register", fmt.Sprintf(`{"email":"%s","password":"%s","name":"User"}`, email, password)).Body.Close()
	resp := postJSON(t, env, "/login", fmt.Sprintf(`{"email":"%s","password":"%s"}`, email, password))
	tok := readJSON(t, resp)["access_token"].(string)
	return tok
}

func TestChangePasswordSuccess(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "chpw@example.com", "oldpass12")

	resp := doReq(t, env, "POST", "/password", tok,
		`{"current_password":"oldpass12","new_password":"newpass12"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["status"] != "password_changed" {
		t.Errorf("status = %v", m["status"])
	}

	// Old password should fail login
	resp = postJSON(t, env, "/login", `{"email":"chpw@example.com","password":"oldpass12"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("old password login: status = %d, want 401", resp.StatusCode)
	}

	// New password should work
	resp = postJSON(t, env, "/login", `{"email":"chpw@example.com","password":"newpass12"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("new password login: status = %d, want 200", resp.StatusCode)
	}
}

func TestChangePasswordWrongCurrent(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "wrong@example.com", "correct1")

	resp := doReq(t, env, "POST", "/password", tok,
		`{"current_password":"incorrect","new_password":"newpass12"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong current password: status = %d, want 401", resp.StatusCode)
	}
}

func TestChangePasswordTooShort(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "short@example.com", "oldpass12")

	resp := doReq(t, env, "POST", "/password", tok,
		`{"current_password":"oldpass12","new_password":"short"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("too short: status = %d, want 400", resp.StatusCode)
	}
}

func TestChangePasswordTooLong(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "toolong@example.com", "oldpass12")
	tooLong := strings.Repeat("a", 73)

	resp := doReq(t, env, "POST", "/password", tok,
		fmt.Sprintf(`{"current_password":"oldpass12","new_password":"%s"}`, tooLong))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("too long: status = %d, want 400", resp.StatusCode)
	}
}

func TestChangePasswordNoAuth(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "POST", "/password", "",
		`{"current_password":"x","new_password":"newpass12"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no auth: status = %d, want 401", resp.StatusCode)
	}
}

func TestChangePasswordMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/password", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: status = %d, want 405", resp.StatusCode)
	}
}

func TestForgotPasswordExistingUser(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.CreateUser("test@example.com", "password123", "Test User")

	resp := postJSON(t, env, "/forgot-password", `{"email":"test@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	body := readJSON(t, resp)
	if body["status"] != "ok" {
		t.Errorf("body = %v, want status ok", body)
	}
}

func TestForgotPasswordNonExistingUser(t *testing.T) {
	env := newHandlerEnv(t)

	resp := postJSON(t, env, "/forgot-password", `{"email":"nobody@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	body := readJSON(t, resp)
	if body["status"] != "ok" {
		t.Errorf("body = %v, want status ok", body)
	}
}

func TestForgotPasswordTimingOracle(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.CreateUser("exists@example.com", "password123", "Test User")

	measure := func(email string) time.Duration {
		start := time.Now()
		resp := postJSON(t, env, "/forgot-password", fmt.Sprintf(`{"email":"%s"}`, email))
		elapsed := time.Since(start)
		resp.Body.Close()
		return elapsed
	}

	// Warm up
	measure("warmup@example.com")
	measure("exists@example.com")
	// Clear rate limit by resetting the token
	env.store.db.Exec("UPDATE users SET reset_token = NULL, reset_token_expires_at = NULL")

	const runs = 5
	var existsTotal, missingTotal time.Duration
	for i := 0; i < runs; i++ {
		// Reset token each iteration to avoid rate limiting
		env.store.db.Exec("UPDATE users SET reset_token = NULL, reset_token_expires_at = NULL")
		existsTotal += measure("exists@example.com")
		missingTotal += measure("missing@example.com")
	}

	existsAvg := existsTotal / runs
	missingAvg := missingTotal / runs

	// Both paths must take at least forgotPasswordMinDelay
	if missingAvg < forgotPasswordMinDelay {
		t.Errorf("non-existing path too fast: avg=%v, want >= %v", missingAvg, forgotPasswordMinDelay)
	}
	if existsAvg < forgotPasswordMinDelay {
		t.Errorf("existing path too fast: avg=%v, want >= %v", existsAvg, forgotPasswordMinDelay)
	}

	// Both paths should have similar timing. Allow up to 3x difference.
	if missingAvg*3 < existsAvg {
		t.Errorf("timing oracle: non-existing avg=%v, existing avg=%v — non-existing path is too fast", missingAvg, existsAvg)
	}
}

func TestForgotPasswordSendsEmail(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.CreateUser("user@example.com", "password123", "Test User")

	var mu sync.Mutex
	var sentTo, sentSubject string
	env.store.db.Exec("UPDATE users SET reset_token = NULL, reset_token_expires_at = NULL")

	// Set up mailer on handler — need access to the handler
	// Re-create env with mailer
	db := newTestDB(t)
	db.Exec(`CREATE TABLE IF NOT EXISTS contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
		user_id TEXT REFERENCES users(id), unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL, invite_token TEXT UNIQUE,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, email)
	)`)
	store := NewStore(db)
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tokens := NewTokenService(key, "http://test-issuer")
	registry := NewStaticTokenRegistry(tokens)
	h := NewHandler(store, registry, "http://test-issuer")
	var sentTenantID string
	h.Mailer = func(tenantID, to, subject, htmlBody string) error {
		mu.Lock()
		defer mu.Unlock()
		sentTenantID = tenantID
		sentTo = to
		sentSubject = subject
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/forgot-password", h.ForgotPassword)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Close() })

	store.CreateUser("user@example.com", "password123", "Test User")

	resp, err := http.Post(srv.URL+"/forgot-password", "application/json", strings.NewReader(`{"email":"user@example.com"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}

	// Wait briefly for any async processing
	time.Sleep(100 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if sentTo != "user@example.com" {
		t.Errorf("email sent to %q, want user@example.com", sentTo)
	}
	if sentSubject != "Reset your password" {
		t.Errorf("subject = %q, want 'Reset your password'", sentSubject)
	}
	// Without a tenant middleware in this test wiring, tenantctx is empty —
	// document that the mailer still receives a (possibly empty) tenantID so
	// callers can route per-tenant when available.
	if sentTenantID != "" {
		t.Errorf("tenantID = %q, want \"\" in untenanted test wiring", sentTenantID)
	}
}

// --- CheckAdminCrossTenant ---

func TestCheckAdminCrossTenantMissingAuth(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "", rr, req)
	if ok {
		t.Error("expected false for missing auth header")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "Bearer token required") {
		t.Errorf("body = %s, want 'Bearer token required'", rr.Body.String())
	}
}

func TestCheckAdminCrossTenantMalformedToken(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer not-a-jwt")
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "", rr, req)
	if ok {
		t.Error("expected false for malformed token")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
}

func TestCheckAdminCrossTenantNoTidClaim(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// Create a token with empty tid
	user := &User{ID: "u1", Email: "test@test.com", Name: "Test", Role: "admin"}
	token, _ := env.tokens.CreateAccessToken(user, "aud", "")
	// The token has tid="" which should trigger "token has no tenant claim"

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "", rr, req)
	if ok {
		t.Error("expected false for empty tid")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "token has no tenant claim") {
		t.Errorf("body = %s", rr.Body.String())
	}
}

func TestCheckAdminCrossTenantNonAdmin(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	user := &User{ID: "u1", Email: "test@test.com", Name: "Test", Role: "user"}
	token, _ := env.tokens.CreateAccessToken(user, env.tokens.Issuer(), "default")

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "", rr, req)
	if ok {
		t.Error("expected false for non-admin")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "admin role required") {
		t.Errorf("body = %s", rr.Body.String())
	}
}

func TestCheckAdminCrossTenantWrongTenant(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// Create admin user in store
	env.store.SeedAdmin("admin@test.com", "pass", "Admin")
	user := &User{ID: "u1", Email: "admin@test.com", Name: "Admin", Role: "admin"}
	token, _ := env.tokens.CreateAccessToken(user, env.tokens.Issuer(), "other-tenant")

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "platform-tenant", rr, req)
	if ok {
		t.Error("expected false for wrong tenant")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "platform admin required") {
		t.Errorf("body = %s", rr.Body.String())
	}
}

func TestCheckAdminCrossTenantValid(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	platStore := env.store.ForTenant("plat")
	platStore.SeedAdmin("padmin@test.com", "pass", "PAdmin")
	padmin, _ := platStore.GetUserByEmail("padmin@test.com")
	token, _ := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "plat")

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	user, ok := CheckAdminCrossTenant(registry, env.store, "plat", rr, req)
	if !ok {
		t.Fatalf("expected true for valid platform admin, body = %s", rr.Body.String())
	}
	if user.Email != "padmin@test.com" {
		t.Errorf("email = %q, want padmin@test.com", user.Email)
	}
}

func TestCheckAdminCrossTenantUserNotFound(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// Create a token for a user that does NOT exist in the store
	fakeUser := &User{ID: "nonexistent-id", Email: "ghost@test.com", Name: "Ghost", Role: "admin"}
	token, _ := env.tokens.CreateAccessToken(fakeUser, env.tokens.Issuer(), "plat")

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckAdminCrossTenant(registry, env.store, "plat", rr, req)
	if ok {
		t.Error("expected false for user not found in DB")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "user not found") {
		t.Errorf("body = %s", rr.Body.String())
	}
}

// --- tokenClientCredentials ---

func TestTokenClientCredentialsValid(t *testing.T) {
	env := newHandlerEnv(t)

	client, secret, err := env.store.CreateClient("TestApp", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", client.ID, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}

	var tok map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&tok)
	if tok["token_type"] != "Bearer" {
		t.Errorf("token_type = %v, want Bearer", tok["token_type"])
	}
	if tok["access_token"] == nil || tok["access_token"] == "" {
		t.Error("access_token missing")
	}
	if _, hasRefresh := tok["refresh_token"]; hasRefresh {
		t.Error("service tokens should not have refresh_token")
	}
	if tok["expires_in"] != float64(3600) {
		t.Errorf("expires_in = %v, want 3600", tok["expires_in"])
	}
}

func TestTokenClientCredentialsMissingClientID(t *testing.T) {
	env := newHandlerEnv(t)

	body := "grant_type=client_credentials&client_secret=some-secret"
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestTokenClientCredentialsUnknownClient(t *testing.T) {
	env := newHandlerEnv(t)

	body := "grant_type=client_credentials&client_id=unknown&client_secret=secret"
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestTokenClientCredentialsWrongSecret(t *testing.T) {
	env := newHandlerEnv(t)

	client, _, _ := env.store.CreateClient("TestApp", []string{"http://localhost/cb"})

	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=wrong", client.ID)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestTokenClientCredentialsNoRefreshToken(t *testing.T) {
	env := newHandlerEnv(t)

	client, secret, _ := env.store.CreateClient("TestApp", []string{"http://localhost/cb"})

	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", client.ID, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var tok map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&tok)
	if _, hasRefresh := tok["refresh_token"]; hasRefresh && tok["refresh_token"] != "" {
		t.Error("client_credentials response must NOT contain refresh_token")
	}
}

// --- ResetPassword ---

func TestResetPasswordGETValid(t *testing.T) {
	env := newHandlerEnv(t)

	env.store.CreateUser("reset@example.com", "oldpass12", "Reset")
	token, err := env.store.CreateResetToken("reset@example.com")
	if err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "GET", "/reset-password/"+token, "", "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "reset@example.com") {
		t.Error("HTML form should contain the user email")
	}
}

func TestResetPasswordGETInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/reset-password/invalid-token", "", "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "Ungültiger oder abgelaufener Link") {
		t.Errorf("body should contain the German invalid-link message, got: %s", string(body))
	}
}

func TestResetPasswordPOSTValid(t *testing.T) {
	env := newHandlerEnv(t)

	env.store.CreateUser("reset2@example.com", "oldpass12", "Reset")
	token, _ := env.store.CreateResetToken("reset2@example.com")

	resp := doReq(t, env, "POST", "/reset-password/"+token, "", `{"password":"newpass12"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}

	// Old password should fail
	_, err := env.store.AuthenticateUser("reset2@example.com", "oldpass12")
	if err == nil {
		t.Error("old password should fail after reset")
	}

	// New password should work
	_, err = env.store.AuthenticateUser("reset2@example.com", "newpass12")
	if err != nil {
		t.Errorf("new password should work: %v", err)
	}
}

func TestResetPasswordPOSTShortPassword(t *testing.T) {
	env := newHandlerEnv(t)

	env.store.CreateUser("short@example.com", "oldpass12", "Short")
	token, _ := env.store.CreateResetToken("short@example.com")

	resp := doReq(t, env, "POST", "/reset-password/"+token, "", `{"password":"short"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestResetPasswordPOSTFormMismatch(t *testing.T) {
	env := newHandlerEnv(t)

	env.store.CreateUser("mismatch@example.com", "oldpass12", "Mismatch")
	token, _ := env.store.CreateResetToken("mismatch@example.com")

	formData := url.Values{
		"password": {"newpass12"},
		"confirm":  {"different"},
	}
	resp, err := http.Post(env.srv.URL+"/reset-password/"+token, "application/x-www-form-urlencoded", strings.NewReader(formData.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestResetPasswordTokenSingleUse(t *testing.T) {
	env := newHandlerEnv(t)

	env.store.CreateUser("once@example.com", "oldpass12", "Once")
	token, _ := env.store.CreateResetToken("once@example.com")

	// First use succeeds
	resp := doReq(t, env, "POST", "/reset-password/"+token, "", `{"password":"newpass12"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first reset status = %d", resp.StatusCode)
	}

	// Second use fails
	resp2 := doReq(t, env, "POST", "/reset-password/"+token, "", `{"password":"another1"}`)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Errorf("second reset status = %d, want 404", resp2.StatusCode)
	}
}

func TestResetPasswordNoToken(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/reset-password/", "", "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// --- #296: refresh tokens must not survive password change/reset ---

// exchangeRefreshToken posts to /token with grant_type=refresh_token and
// returns the response so the caller can assert error classification.
func exchangeRefreshToken(t *testing.T, env *testEnv, refreshToken, clientID string) *http.Response {
	t.Helper()
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestChangePasswordRevokesExistingRefreshTokens: after POST /password succeeds,
// a pre-existing refresh token issued to the same user must fail rotation at
// /token with invalid_grant. A hijacked session cannot survive the change.
func TestChangePasswordRevokesExistingRefreshTokens(t *testing.T) {
	env := newHandlerEnv(t)

	const clientID = "client-296-change"
	postJSON(t, env, "/register",
		`{"email":"revoke-change@example.com","password":"oldpass12","name":"User"}`).Body.Close()
	loginResp := postJSON(t, env, "/login",
		`{"email":"revoke-change@example.com","password":"oldpass12"}`)
	loginBody := readJSON(t, loginResp)
	access := loginBody["access_token"].(string)

	// Pre-existing refresh token bound to a client — mirror rotation harness.
	user, err := env.store.GetUserByEmail("revoke-change@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := env.store.CreateRefreshToken(clientID, user.ID, "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "POST", "/password", access,
		`{"current_password":"oldpass12","new_password":"newpass12"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("change password status = %d, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	// The pre-existing refresh token must be dead now.
	rtResp := exchangeRefreshToken(t, env, rt, clientID)
	defer rtResp.Body.Close()
	if rtResp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(rtResp.Body)
		t.Fatalf("refresh after password change: status = %d, body = %s, want 400", rtResp.StatusCode, b)
	}
	var body map[string]any
	json.NewDecoder(rtResp.Body).Decode(&body)
	if body["error"] != "invalid_grant" {
		t.Errorf("refresh after password change: error = %v, want invalid_grant", body["error"])
	}
}

// TestResetPasswordRevokesExistingRefreshTokens: after POST /reset-password/{token}
// succeeds, a pre-existing refresh token issued to the same user must fail rotation
// at /token with invalid_grant.
func TestResetPasswordRevokesExistingRefreshTokens(t *testing.T) {
	env := newHandlerEnv(t)

	const clientID = "client-296-reset"
	if _, err := env.store.CreateUser("revoke-reset@example.com", "oldpass12", "Reset"); err != nil {
		t.Fatal(err)
	}
	user, err := env.store.GetUserByEmail("revoke-reset@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := env.store.CreateRefreshToken(clientID, user.ID, "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := env.store.CreateResetToken("revoke-reset@example.com")
	if err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "POST", "/reset-password/"+token, "", `{"password":"newpass12"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("reset password status = %d, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	rtResp := exchangeRefreshToken(t, env, rt, clientID)
	defer rtResp.Body.Close()
	if rtResp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(rtResp.Body)
		t.Fatalf("refresh after password reset: status = %d, body = %s, want 400", rtResp.StatusCode, b)
	}
	var body map[string]any
	json.NewDecoder(rtResp.Body).Decode(&body)
	if body["error"] != "invalid_grant" {
		t.Errorf("refresh after password reset: error = %v, want invalid_grant", body["error"])
	}
}
