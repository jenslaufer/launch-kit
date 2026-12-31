package iam

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jenslaufer/launch-kit/audit"
)

// Personal API keys (#50): the hosted page creates and revokes them, the
// app's backend checks them at /introspect.

var keyRe = regexp.MustCompile(`lkp_[A-Za-z0-9_-]{43}`)

// keyEnv is a tfEnv whose client defines two API key scopes, with a signed-in
// browser.
type keyEnv struct {
	*tfEnv
	sess *http.Cookie
}

func newKeyEnv(t *testing.T, twoFactor bool) *keyEnv {
	t.Helper()
	return newKeyEnvOn(t, twoFactor, newTestDB(t))
}

func newKeyEnvOn(t *testing.T, twoFactor bool, db *sql.DB) *keyEnv {
	t.Helper()
	e := &keyEnv{tfEnv: newTFEnvOn(t, twoFactor, db)}
	e.setScopes(t, e.clientID, "orders:read", "orders:write")
	e.sess = e.sessionCookie(t)
	return e
}

func (e *keyEnv) setScopes(t *testing.T, clientID string, scopes ...string) {
	t.Helper()
	if scopes == nil {
		scopes = []string{}
	}
	if _, _, err := e.store.ChangeClient(clientID, ClientUpdate{APIKeyScopes: scopes}); err != nil {
		t.Fatal(err)
	}
}

func (e *keyEnv) pageURL(clientID string) string {
	return e.srv.URL + "/api-keys?client_id=" + url.QueryEscape(clientID)
}

func (e *keyEnv) open(t *testing.T, clientID string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.pageURL(clientID), nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

func (e *keyEnv) post(t *testing.T, clientID string, form url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	resp, err := postLogin(noRedirectClient(), e.pageURL(clientID), form, cookies...)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

func createForm(scopes ...string) url.Values {
	return url.Values{"action": {"create"}, "key_id": {uuid.NewString()}, "name": {"Agent"}, "scope": scopes, "days": {"90"}}
}

// create makes a key on the page and returns it.
func (e *keyEnv) create(t *testing.T, scopes ...string) string {
	t.Helper()
	resp, body := e.post(t, e.clientID, createForm(scopes...), e.sess)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d: %s", resp.StatusCode, body)
	}
	keys := keyRe.FindAllString(body, -1)
	if len(keys) != 1 {
		t.Fatalf("page shows the key %d times, want once: %s", len(keys), body)
	}
	return keys[0]
}

func (e *keyEnv) keys(t *testing.T) []APIKey {
	t.Helper()
	keys, err := e.store.ListAPIKeys(e.user.ID, e.clientID)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// introspect asks as the given client and returns status and raw body.
func (e *keyEnv) introspect(t *testing.T, clientID, secret, token string) (int, string) {
	t.Helper()
	resp, err := http.PostForm(e.srv.URL+"/introspect", url.Values{"token": {token}, "client_id": {clientID}, "client_secret": {secret}})
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, strings.TrimSpace(readBody(t, resp))
}

func (e *keyEnv) wantInactive(t *testing.T, what, clientID, secret, token string) {
	t.Helper()
	if status, body := e.introspect(t, clientID, secret, token); status != http.StatusOK || body != `{"active":false}` {
		t.Errorf("%s: introspection = %d %s, want exactly {\"active\":false}", what, status, body)
	}
}

func (e *keyEnv) wantActive(t *testing.T, token, scope string) map[string]any {
	t.Helper()
	status, body := e.introspect(t, e.clientID, e.secret, token)
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("introspection = %d %s: %v", status, body, err)
	}
	if status != http.StatusOK || m["active"] != true || m["sub"] != e.user.ID || m["client_id"] != e.clientID || m["scope"] != scope {
		t.Fatalf("introspection = %d %s, want active with sub %s, client %s, scope %q", status, body, e.user.ID, e.clientID, scope)
	}
	return m
}

// --- creating ---

func TestAPIKeyIsShownOnceAndIntrospectsActive(t *testing.T) {
	e := newKeyEnv(t, false)
	start := time.Now()
	key := e.create(t, "orders:read")

	m := e.wantActive(t, key, "orders:read")
	exp := time.Unix(int64(m["exp"].(float64)), 0)
	if d := exp.Sub(start.AddDate(0, 0, 90)).Abs(); d > 25*time.Hour {
		t.Errorf("exp = %v, want 90 days from now", exp)
	}
	if len(m) != 5 {
		t.Errorf("introspection fields = %v, want active, sub, client_id, scope, exp only", m)
	}

	resp, body := e.open(t, e.clientID, e.sess)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, key) {
		t.Fatalf("reload = %d, shows the full key: %t", resp.StatusCode, strings.Contains(body, key))
	}
	for _, want := range []string{key[:12], "Agent", "orders:read", "App"} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %q: %s", want, body)
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
}

// Reloading the page right after creating re-sends the form.
func TestResentCreateFormMakesNoSecondKey(t *testing.T) {
	e := newKeyEnv(t, false)
	form := createForm("orders:read")
	_, first := e.post(t, e.clientID, form, e.sess)
	key := keyRe.FindString(first)
	resp, body := e.post(t, e.clientID, form, e.sess)
	if resp.StatusCode != http.StatusOK || keyRe.MatchString(body) || !strings.Contains(body, key[:12]) {
		t.Errorf("re-sent form = %d, shows a key: %t", resp.StatusCode, keyRe.MatchString(body))
	}
	if n := len(e.keys(t)); n != 1 {
		t.Errorf("%d keys after a re-sent form, want 1", n)
	}
}

func TestAPIKeyExpiryChoices(t *testing.T) {
	for _, days := range []string{"30", "90", "365"} {
		e := newKeyEnv(t, false)
		now := time.Now()
		withNow(t, now)
		form := createForm("orders:read")
		form.Set("days", days)
		e.post(t, e.clientID, form, e.sess)
		keys := e.keys(t)
		if len(keys) != 1 {
			t.Fatalf("%s days: %d keys, want 1", days, len(keys))
		}
		if got := fmt.Sprint(int(keys[0].ExpiresAt.Sub(now).Round(time.Hour).Hours() / 24)); got != days {
			t.Errorf("key expires after %s days, want %s", got, days)
		}
	}
}

func TestInvalidCreateFormMakesNoKey(t *testing.T) {
	e := newKeyEnv(t, false)
	for name, change := range map[string]func(url.Values){
		"no name":          func(f url.Values) { f.Set("name", "  ") },
		"long name":        func(f url.Values) { f.Set("name", strings.Repeat("ä", 101)) },
		"no scope":         func(f url.Values) { f.Del("scope") },
		"undefined scope":  func(f url.Values) { f["scope"] = []string{"orders:read", "orders:delete"} },
		"other expiry":     func(f url.Values) { f.Set("days", "3650") },
		"no expiry":        func(f url.Values) { f.Del("days") },
		"malformed key id": func(f url.Values) { f.Set("key_id", "x") },
		"unknown action":   func(f url.Values) { f.Set("action", "extend") },
	} {
		form := createForm("orders:read")
		change(form)
		resp, body := e.post(t, e.clientID, form, e.sess)
		if resp.StatusCode != http.StatusBadRequest || keyRe.MatchString(body) || !strings.Contains(body, `class="error"`) {
			t.Errorf("%s: %d, want 400 with a message and no key", name, resp.StatusCode)
		}
	}
	if n := len(e.keys(t)); n != 0 {
		t.Errorf("%d keys created", n)
	}
}

func TestInvalidCreateFormKeepsTheEntries(t *testing.T) {
	e := newKeyEnv(t, false)
	form := createForm("orders:write")
	form.Set("name", "Kasse")
	form.Set("days", "7")
	_, body := e.post(t, e.clientID, form, e.sess)
	if !strings.Contains(body, `value="Kasse"`) || !regexp.MustCompile(`value="orders:write"[^>]* checked`).MatchString(body) ||
		regexp.MustCompile(`value="orders:read"[^>]* checked`).MatchString(body) {
		t.Errorf("the form lost its entries: %s", body)
	}
}

func TestAPIKeyNameIsEscaped(t *testing.T) {
	e := newKeyEnv(t, false)
	form := createForm("orders:read")
	form.Set("name", `<script>alert(1)</script>`)
	e.post(t, e.clientID, form, e.sess)
	if _, body := e.open(t, e.clientID, e.sess); strings.Contains(body, "<script>alert") || !strings.Contains(body, "&lt;script&gt;") {
		t.Error("key name reaches the page unescaped")
	}
}

func TestAtMostTwentyActiveKeysPerUserAndClient(t *testing.T) {
	e := newKeyEnvOn(t, false, newWALTestDB(t))
	for range maxAPIKeys - 1 {
		if _, err := e.store.CreateAPIKey(e.user.ID, e.clientID, NewAPIKey{ID: uuid.NewString(), Name: "k", Scopes: []string{"orders:read"}, Days: 30}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := postLogin(noRedirectClient(), e.pageURL(e.clientID), createForm("orders:read"), e.sess)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()
	}
	wg.Wait()
	if n := len(e.keys(t)); n != 20 {
		t.Fatalf("%d keys after parallel creates at 19, want 20", n)
	}
	resp, body := e.post(t, e.clientID, createForm("orders:read"), e.sess)
	if resp.StatusCode != http.StatusConflict || keyRe.MatchString(body) {
		t.Errorf("21st key = %d, want 409 and no key", resp.StatusCode)
	}

	// Expired keys do not count, and another client has its own 20.
	other := e.addClient(t, e.store, "Other", "orders:read")
	if resp, _ := e.post(t, other.ID, createForm("orders:read"), e.sess); resp.StatusCode != http.StatusOK {
		t.Errorf("key for another client = %d, want 200", resp.StatusCode)
	}
	withNow(t, time.Now().AddDate(0, 0, 31))
	if _, err := e.store.CreateAPIKey(e.user.ID, e.clientID, NewAPIKey{ID: uuid.NewString(), Name: "k", Scopes: []string{"orders:read"}, Days: 30}); err != nil {
		t.Errorf("create after the 20 expired: %v", err)
	}
}

// addClient registers a confidential client; its secret is in SecretHash's
// place of the returned copy.
func (e *keyEnv) addClient(t *testing.T, s *Store, name string, scopes ...string) *Client {
	t.Helper()
	c := &Client{Name: name, RedirectURIs: []string{tfRedirect}, APIKeyScopes: scopes}
	secret, err := s.AddClient(c)
	if err != nil {
		t.Fatal(err)
	}
	out := *c
	out.SecretHash = secret
	return &out
}

// --- two-factor ---

func TestAPIKeyNeedsTheSecondFactor(t *testing.T) {
	e := newKeyEnv(t, true)
	secret, recovery := e.enroll(t)
	if _, body := e.open(t, e.clientID, e.sess); !strings.Contains(body, `name="otp"`) {
		t.Fatal("the page asks a two-factor user for no code")
	}

	for i, code := range []string{"", wrongCode(secret)} {
		form := createForm("orders:read")
		form.Set("otp", code)
		resp, body := e.post(t, e.clientID, form, e.sess)
		if resp.StatusCode != http.StatusUnauthorized || keyRe.MatchString(body) {
			t.Errorf("code %q: %d, want 401 and no key", code, resp.StatusCode)
		}
		var failures int
		e.store.db.QueryRow("SELECT COUNT(*) FROM two_factor_failures WHERE user_id = ?", e.user.ID).Scan(&failures)
		if failures != i+1 {
			t.Errorf("code %q: %d attempts counted, want %d", code, failures, i+1)
		}
	}
	if n := len(e.keys(t)); n != 0 {
		t.Fatalf("%d keys without a valid code", n)
	}

	for what, code := range map[string]string{"TOTP": nextCode(secret), "recovery": recovery[0]} {
		form := createForm("orders:read")
		form.Set("otp", code)
		if resp, body := e.post(t, e.clientID, form, e.sess); resp.StatusCode != http.StatusOK || !keyRe.MatchString(body) {
			t.Errorf("%s code: %d, want 200 and a key", what, resp.StatusCode)
		}
	}
}

func TestAPIKeyCodeSharesTheAccountLimit(t *testing.T) {
	e := newKeyEnv(t, true)
	secret, _ := e.enroll(t)
	e.wrongCodes(t, secret, accountFailureLimit+1)
	form := createForm("orders:read")
	form.Set("otp", nextCode(secret))
	resp, body := e.post(t, e.clientID, form, e.sess)
	if resp.StatusCode != http.StatusTooManyRequests || keyRe.MatchString(body) || len(e.keys(t)) != 0 {
		t.Errorf("create on a blocked account = %d, want 429 and no key", resp.StatusCode)
	}
}

func TestInvalidFormSpendsNoCode(t *testing.T) {
	e := newKeyEnv(t, true)
	secret, _ := e.enroll(t)
	code := nextCode(secret)
	form := createForm()
	form.Set("otp", code)
	e.post(t, e.clientID, form, e.sess)
	form["scope"] = []string{"orders:read"}
	if resp, _ := e.post(t, e.clientID, form, e.sess); resp.StatusCode != http.StatusOK {
		t.Errorf("same code after a form without scope = %d, want 200", resp.StatusCode)
	}
}

func TestRevokingNeedsNoCode(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	e.h.TwoFactorEnabled = true
	e.enroll(t)
	e.revoke(t, e.keys(t)[0].ID)
	e.wantInactive(t, "revoked", e.clientID, e.secret, key)
}

// --- end of a key ---

func (e *keyEnv) revoke(t *testing.T, id string) (*http.Response, string) {
	t.Helper()
	return e.post(t, e.clientID, url.Values{"action": {"revoke"}, "key_id": {id}}, e.sess)
}

func TestRevokedKeyIsInactiveAtOnce(t *testing.T) {
	e := newKeyEnv(t, false)
	key, kept := e.create(t, "orders:read"), e.create(t, "orders:write")
	var id string
	for _, k := range e.keys(t) {
		if k.Prefix == key[:12] {
			id = k.ID
		}
	}
	resp, body := e.revoke(t, id)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, key[:12]) {
		t.Errorf("revoke = %d, key still listed: %t", resp.StatusCode, strings.Contains(body, key[:12]))
	}
	e.wantInactive(t, "revoked", e.clientID, e.secret, key)
	e.wantActive(t, kept, "orders:write")
}

func TestKeyDiesWithExpiryUserAndScopes(t *testing.T) {
	t.Run("expiry", func(t *testing.T) {
		e := newKeyEnv(t, false)
		key := e.create(t, "orders:read")
		exp := e.keys(t)[0].ExpiresAt
		withNow(t, exp.Add(-time.Second))
		e.wantActive(t, key, "orders:read")
		withNow(t, exp)
		e.wantInactive(t, "expired", e.clientID, e.secret, key)
	})
	t.Run("user", func(t *testing.T) {
		e := newKeyEnv(t, false)
		key := e.create(t, "orders:read")
		if err := e.store.DeleteUser(e.user.ID); err != nil {
			t.Fatal(err)
		}
		e.wantInactive(t, "user deleted", e.clientID, e.secret, key)
	})
	t.Run("scopes", func(t *testing.T) {
		e := newKeyEnv(t, false)
		key := e.create(t, "orders:read", "orders:write")
		e.setScopes(t, e.clientID, "orders:write", "stock:read")
		e.wantActive(t, key, "orders:write")
		e.setScopes(t, e.clientID, "stock:read")
		e.wantInactive(t, "no scope left", e.clientID, e.secret, key)
	})
	t.Run("client", func(t *testing.T) {
		e := newKeyEnvOn(t, false, newWALTestDB(t)) // foreign keys on, as in production
		key := e.create(t, "orders:read")
		if err := e.store.DeleteClient(e.clientID); err != nil {
			t.Fatal(err)
		}
		if status, _ := e.introspect(t, e.clientID, e.secret, key); status != http.StatusUnauthorized {
			t.Errorf("deleted client introspects: %d, want 401", status)
		}
		var n int
		e.store.db.QueryRow("SELECT COUNT(*) FROM api_keys").Scan(&n)
		if n != 0 {
			t.Errorf("%d keys outlive their client", n)
		}
	})
}

func TestPasswordChangeKeepsKeys(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	if _, body := e.open(t, e.clientID, e.sess); !strings.Contains(body, textsFor("de").get("keys.password_note")) {
		t.Error("the page does not say that a password change keeps keys")
	}
	if err := e.store.UpdateUserPassword(e.user.ID, "another-secret-34"); err != nil {
		t.Fatal(err)
	}
	e.wantActive(t, key, "orders:read")
}

// --- isolation ---

func TestKeyIsActiveOnlyForItsClient(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	b := e.addClient(t, e.store, "B", "orders:read")
	e.wantInactive(t, "other client", b.ID, b.SecretHash, key)
	if n := e.keys(t)[0].LastUsedOn; n != "" {
		t.Errorf("another client's request set last used to %q", n)
	}

	// The same client id does not exist in another tenant; its own client
	// asks there and learns nothing.
	foreign := NewStore(e.store.db).ForTenant("tenant-b")
	c := e.addClient(t, foreign, "C", "orders:read")
	if k, err := foreign.IntrospectAPIKey(c, key); err != nil || k != nil {
		t.Errorf("tenant B introspects tenant A's key: %v, %v", k, err)
	}
	own, err := e.store.GetClient(e.clientID)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := foreign.IntrospectAPIKey(own, key); err != nil || k != nil {
		t.Errorf("tenant B introspects with tenant A's client: %v, %v", k, err)
	}
}

func TestTenantBCannotReadOrChangeTenantAKeys(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	id := e.keys(t)[0].ID
	b := NewStore(e.store.db).ForTenant("tenant-b")
	if keys, err := b.ListAPIKeys(e.user.ID, e.clientID); err != nil || len(keys) != 0 {
		t.Errorf("tenant B lists %d keys, %v", len(keys), err)
	}
	if k, err := b.RevokeAPIKey(e.user.ID, e.clientID, id); err != nil || k != nil {
		t.Errorf("tenant B revokes: %v, %v", k, err)
	}
	if _, err := b.CreateAPIKey(e.user.ID, e.clientID, NewAPIKey{ID: uuid.NewString(), Name: "k", Scopes: []string{"orders:read"}, Days: 30}); err == nil {
		t.Error("tenant B creates a key for tenant A's user and client")
	}
	if n := len(e.keys(t)); n != 1 {
		t.Errorf("tenant A has %d keys, want 1", n)
	}
	e.wantActive(t, key, "orders:read")
}

func TestAnotherUserNeitherSeesNorRevokesAKey(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	id := e.keys(t)[0].ID
	other, err := e.store.CreateUser("other@example.com", tfPassword, "Other")
	if err != nil {
		t.Fatal(err)
	}
	sid, err := e.store.CreateSession(other.ID, timeNow().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	e.sess = &http.Cookie{Name: SessionCookie, Value: sid}
	if _, body := e.open(t, e.clientID, e.sess); strings.Contains(body, key[:12]) {
		t.Error("another user sees the key")
	}
	e.revoke(t, id)
	e.wantActive(t, key, "orders:read")
	if n := len(e.auditEntries(t, audit.ActionAPIKeyRevoke)); n != 0 {
		t.Errorf("%d revoke entries for a revocation that did not happen", n)
	}
}

func TestLaunchKitRefusesAPIKeysAsBearer(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	for _, path := range []string{"/userinfo", "/admin/users", "/admin/clients"} {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		readBody(t, resp)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with an API key = %d, want 401", path, resp.StatusCode)
		}
	}
}

// --- the page's gates ---

func TestAPIKeyPageNeedsSessionScopesAndCSRF(t *testing.T) {
	e := newKeyEnv(t, false)
	if resp, _ := e.open(t, e.clientID); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no session: %d, want 401", resp.StatusCode)
	}
	if resp, _ := e.post(t, e.clientID, createForm("orders:read")); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("create without session: %d, want 401", resp.StatusCode)
	}

	plain := e.addClient(t, e.store, "Plain")
	for _, id := range []string{plain.ID, "unknown", ""} {
		if resp, _ := e.open(t, id, e.sess); resp.StatusCode != http.StatusNotFound {
			t.Errorf("page for client %q = %d, want 404", id, resp.StatusCode)
		}
		if resp, body := e.post(t, id, createForm("orders:read"), e.sess); resp.StatusCode != http.StatusNotFound || keyRe.MatchString(body) {
			t.Errorf("create for client %q = %d, want 404", id, resp.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodPost, e.pageURL(e.clientID), strings.NewReader(createForm("orders:read").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(e.sess)
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("create without form token = %d, want 403", resp.StatusCode)
	}
	if n := len(e.keys(t)); n != 0 {
		t.Errorf("%d keys created", n)
	}

	req, _ = http.NewRequest(http.MethodDelete, e.pageURL(e.clientID), nil)
	if resp, err = noRedirectClient().Do(req); err != nil {
		t.Fatal(err)
	}
	readBody(t, resp)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE = %d, want 405", resp.StatusCode)
	}
}

// --- introspection ---

func TestIntrospectionAuthenticatesTheClient(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	public := &Client{Name: "SPA", RedirectURIs: []string{tfRedirect}, Public: true}
	if _, err := e.store.AddClient(public); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"wrong secret":   {e.clientID, "wrong"},
		"no secret":      {e.clientID, ""},
		"unknown client": {"unknown", e.secret},
		"nothing":        {"", ""},
		"public client":  {public.ID, ""},
		"public, secret": {public.ID, "x"},
	} {
		status, body := e.introspect(t, c[0], c[1], key)
		if status != http.StatusUnauthorized || !strings.Contains(body, "invalid_client") {
			t.Errorf("%s: %d %s, want 401 invalid_client", name, status, body)
		}
	}

	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/introspect", strings.NewReader(url.Values{"token": {key}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(e.clientID, e.secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"active":true`) {
		t.Errorf("HTTP Basic: %d %s, want active", resp.StatusCode, body)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}

	if status, _ := e.introspect(t, e.clientID, e.secret, ""); status != http.StatusBadRequest {
		t.Errorf("no token: %d, want 400", status)
	}
	resp, err = http.Get(e.srv.URL + "/introspect?token=" + key)
	if err != nil {
		t.Fatal(err)
	}
	readBody(t, resp)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d, want 405", resp.StatusCode)
	}
}

// The bcrypt check costs tens of milliseconds, so a caller must not get many of
// them: a secret that passed is remembered, any other call is charged first.
func TestIntrospectionChargesUncheckedSecretsApart(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	var charged []string
	deny := false
	e.h.IntrospectAllowed = func(_ *http.Request, clientID string, authenticated bool) (bool, int) {
		charged = append(charged, fmt.Sprintf("%s %v", clientID, authenticated))
		return authenticated || !deny, 7
	}
	want := func(what string, status, wantStatus int, wantCharged ...string) {
		t.Helper()
		if status != wantStatus || !slices.Equal(charged, wantCharged) {
			t.Errorf("%s: %d charged %q, want %d charged %q", what, status, charged, wantStatus, wantCharged)
		}
		charged = nil
	}
	unchecked, authenticated := e.clientID+" false", e.clientID+" true"

	status, _ := e.introspect(t, e.clientID, e.secret, key)
	want("first call", status, http.StatusOK, unchecked, authenticated)
	status, _ = e.introspect(t, e.clientID, e.secret, key)
	want("known secret", status, http.StatusOK, authenticated)
	status, _ = e.introspect(t, "made-up", e.secret, key)
	want("unknown client", status, http.StatusUnauthorized, " false")

	deny = true
	status, body := e.introspect(t, e.clientID, "wrong", key)
	want("wrong secret over the limit", status, http.StatusTooManyRequests, unchecked)
	if !strings.Contains(body, "too_many_requests") {
		t.Errorf("body = %s, want too_many_requests", body)
	}
	status, _ = e.introspect(t, e.clientID, e.secret, key)
	want("known secret while guesses are blocked", status, http.StatusOK, authenticated)

	deny = false
	secret, err := e.store.RotateClientSecret(e.clientID)
	if err != nil {
		t.Fatal(err)
	}
	status, _ = e.introspect(t, e.clientID, e.secret, key)
	want("rotated secret", status, http.StatusUnauthorized, unchecked)
	status, _ = e.introspect(t, e.clientID, secret, key)
	want("new secret", status, http.StatusOK, unchecked, authenticated)
}

// After a restart a busy app sends many calls before the first check is done.
// They share that check and its charge, or the app would answer 503.
func TestParallelFirstIntrospectionsShareOneCheck(t *testing.T) {
	e := newKeyEnvOn(t, false, newWALTestDB(t))
	key := e.create(t, "orders:read")
	var unchecked atomic.Int32
	e.h.IntrospectAllowed = func(_ *http.Request, _ string, authenticated bool) (bool, int) {
		return authenticated || unchecked.Add(1) <= 5, 1
	}
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if status, body := e.introspect(t, e.clientID, e.secret, key); status != http.StatusOK {
				t.Errorf("%d %s, want 200", status, body)
			}
		})
	}
	wg.Wait()
	if n := unchecked.Load(); n != 1 {
		t.Errorf("%d checks charged, want 1", n)
	}
}

type keyMail struct{ tenantID, to, subject, body string }

func (e *keyEnv) catchMail() chan keyMail {
	mails := make(chan keyMail, 5)
	e.h.Mailer = func(tenantID, to, subject, body string) error {
		mails <- keyMail{tenantID, to, subject, body}
		return nil
	}
	return mails
}

// A key outlives a password reset, so its owner must hear of one that somebody
// else made in their session.
func TestCreatingAKeyMailsItsOwner(t *testing.T) {
	e := newKeyEnv(t, false)
	mails := e.catchMail()
	form := createForm("orders:read")
	form.Set("name", "<b>Agent</b>")
	_, page := e.post(t, e.clientID, form, e.sess)
	key := keyRe.FindString(page)
	select {
	case m := <-mails:
		if m.to != e.user.Email || m.tenantID != e.store.TenantID() {
			t.Errorf("mail to %q of tenant %q", m.to, m.tenantID)
		}
		for _, want := range []string{"&lt;b&gt;Agent&lt;/b&gt;", "orders:read", "/api-keys?client_id=" + e.clientID} {
			if !strings.Contains(m.body, want) {
				t.Errorf("mail lacks %q: %s", want, m.body)
			}
		}
		if key == "" || strings.Contains(m.body+m.subject, key) || strings.Contains(m.body, "<b>") {
			t.Error("mail shows the key or raw HTML, or no key was made")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no mail")
	}
	e.post(t, e.clientID, form, e.sess) // re-sent: no second key, no second mail
	form = createForm()
	e.post(t, e.clientID, form, e.sess) // refused
	select {
	case m := <-mails:
		t.Errorf("mail without a new key: %s", m.subject)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestOtherTokensIntrospectInactive(t *testing.T) {
	e := newKeyEnv(t, false)
	resp, _, _ := e.passwordStep(t, tfPassword)
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {e.clientID}, "client_secret": {e.secret},
		"redirect_uri": {tfRedirect}, "code": {redirectParams(t, resp, tfRedirect).Get("code")}}
	tr, err := http.PostForm(e.srv.URL+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	var tokens map[string]any
	if err := json.Unmarshal([]byte(readBody(t, tr)), &tokens); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"access_token", "id_token", "refresh_token"} {
		tok, _ := tokens[k].(string)
		if tok == "" {
			t.Fatalf("no %s in %v", k, tokens)
		}
		e.wantInactive(t, k, e.clientID, e.secret, tok)
	}
	e.wantInactive(t, "made-up key", e.clientID, e.secret, "lkp_"+strings.Repeat("A", 43))
	key := e.create(t, "orders:read")
	e.wantInactive(t, "stored hash", e.clientID, e.secret, hashAPIKey(key))
}

func TestLastUsedIsStoredPerDay(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	if got := e.keys(t)[0].LastUsedOn; got != "" {
		t.Errorf("last used before any use = %q", got)
	}
	day := time.Now().UTC().AddDate(0, 0, 1)
	withNow(t, day)
	e.wantActive(t, key, "orders:read")
	if got := e.keys(t)[0].LastUsedOn; got != day.Format("2006-01-02") {
		t.Errorf("last used = %q, want %s", got, day.Format("2006-01-02"))
	}
	if _, body := e.open(t, e.clientID, e.sessionCookie(t)); !strings.Contains(body, "Zuletzt benutzt am "+day.Format("02.01.2006")) {
		t.Error("the page does not show the last use")
	}
}

// --- traces ---

func TestAPIKeyIsNowhereInClearText(t *testing.T) {
	e := newKeyEnv(t, false)
	key := e.create(t, "orders:read")
	e.wantActive(t, key, "orders:read")
	e.revoke(t, e.keys(t)[0].ID)
	key2 := e.create(t, "orders:read")

	created, revoked := e.auditEntries(t, audit.ActionAPIKeyCreate), e.auditEntries(t, audit.ActionAPIKeyRevoke)
	if len(created) != 2 || len(revoked) != 1 || created[0].ActorID != e.user.ID || !strings.Contains(created[0].Detail, "orders:read") {
		t.Errorf("audit entries: created %+v, revoked %+v", created, revoked)
	}

	rows, err := e.store.db.Query("SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	seen := false
	for _, table := range tables {
		rows, err := e.store.db.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			row := fmt.Sprintf("%s", vals)
			seen = seen || strings.Contains(row, key2[:12])
			for _, k := range []string{key, key2} {
				if strings.Contains(row, k[13:]) {
					t.Errorf("table %s holds the key in clear text", table)
				}
			}
		}
		rows.Close()
	}
	if !seen {
		t.Error("the scan never met the key's first characters: it reads nothing")
	}
}

func TestExportCarriesNoKeys(t *testing.T) {
	e := newKeyEnv(t, false)
	e.create(t, "orders:read")
	clients, err := e.store.ExportClients()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(clients)
	if !strings.Contains(string(raw), `"api_key_scopes":["orders:read","orders:write"]`) || strings.Contains(string(raw), "lkp_") {
		t.Errorf("export = %s, want the scopes and no key", raw)
	}
}

func TestDiscoveryNamesTheIntrospectionEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	m := readJSON(t, doReq(t, env, "GET", "/.well-known/openid-configuration", "", ""))
	rev, _ := m["revocation_endpoint"].(string)
	if got := m["introspection_endpoint"]; rev == "" || got != strings.TrimSuffix(rev, "/revoke")+"/introspect" {
		t.Errorf("introspection_endpoint = %v next to %q", got, rev)
	}
	if got := fmt.Sprint(m["introspection_endpoint_auth_methods_supported"]); got != "[client_secret_post client_secret_basic]" {
		t.Errorf("introspection auth methods = %s", got)
	}
}
