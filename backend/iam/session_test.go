package iam

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/tenantctx"
)

// --- helpers ---

// testLoginCSRF is the server-signed double-submit pair a browser carries
// after GET /authorize.
var testLoginCSRF = newLoginCSRFToken()

// postLogin posts the hosted login form like a browser that loaded it first:
// the login CSRF cookie plus the matching hidden field. Extra cookies (a
// session) ride along.
func postLogin(c *http.Client, target string, form url.Values, cookies ...*http.Cookie) (*http.Response, error) {
	f := url.Values{}
	for k, v := range form {
		f[k] = v
	}
	f.Set(loginCSRFField, testLoginCSRF)
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(f.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	return c.Do(req)
}

// ssoEnv is a handler env with one user and two confidential clients of the
// same tenant, the setup of "sign in once, open the second app".
type ssoEnv struct {
	*testEnv
	user             *User
	clientA, secretA string
	clientB, secretB string
}

const (
	ssoEmail    = "sso@example.com"
	ssoPassword = "secret12"
	ssoRedirA   = "https://a.example/cb"
	ssoRedirB   = "https://b.example/cb"
)

func newSSOEnv(t *testing.T) *ssoEnv {
	t.Helper()
	env := newHandlerEnv(t)
	u, err := env.store.CreateUser(ssoEmail, ssoPassword, "SSO")
	if err != nil {
		t.Fatal(err)
	}
	a, secA, err := env.store.CreateClient("App A", []string{ssoRedirA})
	if err != nil {
		t.Fatal(err)
	}
	b, secB, err := env.store.CreateClient("App B", []string{ssoRedirB})
	if err != nil {
		t.Fatal(err)
	}
	return &ssoEnv{testEnv: env, user: u, clientA: a.ID, secretA: secA, clientB: b.ID, secretB: secB}
}

func authorizeQuery(clientID, redirectURI string) url.Values {
	return url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"response_type": {"code"},
		"scope":         {"openid"},
		"state":         {"app-state"},
		"nonce":         {"app-nonce"},
	}
}

// signIn posts the password form for clientA and returns the response and the
// lk_session cookie it set (nil when none).
func (e *ssoEnv) signIn(t *testing.T, cookies ...*http.Cookie) (*http.Response, *http.Cookie) {
	t.Helper()
	form := authorizeQuery(e.clientA, ssoRedirA)
	form.Set("email", ssoEmail)
	form.Set("password", ssoPassword)
	resp, err := postLogin(noRedirectClient(), e.srv.URL+"/authorize", form, cookies...)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp, findCookie(resp, SessionCookie)
}

func findCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func findRecorderCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	return findCookie(&http.Response{Header: rec.Header()}, name)
}

// getAuthorize opens GET /authorize with q and the given cookies, never
// following redirects. It returns the response with its body read.
func (e *ssoEnv) getAuthorize(t *testing.T, q url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/authorize?"+q.Encode(), nil)
	req.Header.Set("Accept", "text/html")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

// sessionFor plants a session for e.user with the given auth time and returns
// its cookie.
func (e *ssoEnv) sessionFor(t *testing.T, authTime time.Time) *http.Cookie {
	t.Helper()
	id, err := e.store.CreateSession(e.user.ID, authTime.Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: SessionCookie, Value: id}
}

func redirectParams(t *testing.T, resp *http.Response, wantPrefix string) url.Values {
	t.Helper()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, wantPrefix+"?") {
		t.Fatalf("Location = %q, want prefix %q", loc, wantPrefix)
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func assertLoginForm(t *testing.T, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 login form; Location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if !strings.Contains(body, `name="password"`) {
		t.Fatalf("login form not rendered: %s", body)
	}
}

func assertNoRedirect(t *testing.T, resp *http.Response) {
	t.Helper()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Errorf("redirected to %q, want no redirect", loc)
	}
}

// exchange swaps code at /token for clientID and returns the decoded ID token
// claims plus the refresh token.
func exchange(t *testing.T, env *testEnv, clientID, secret, redirectURI, code string) (map[string]interface{}, string) {
	t.Helper()
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("token exchange: %d %s", resp.StatusCode, b)
	}
	tok := readJSON(t, resp)
	return decodeJWTBody(t, tok["id_token"].(string)), tok["refresh_token"].(string)
}

func authTimeClaim(t *testing.T, claims map[string]interface{}) int64 {
	t.Helper()
	v, ok := claims["auth_time"].(float64)
	if !ok {
		t.Fatalf("id_token has no numeric auth_time: %v", claims)
	}
	return int64(v)
}

func countRows(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE tenant_id = ?", s.tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// withNow pins the clock the session checks read.
func withNow(t *testing.T, now time.Time) {
	t.Helper()
	prev := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prev })
}

// --- Store ---

func TestSessionStoresOnlySHA256OfID(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("h@example.com", "secret12", "H")
	id, err := s.CreateSession(u.ID, 1000, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRow("SELECT id_hash FROM sessions WHERE tenant_id = 't1'").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(id))
	if stored != hex.EncodeToString(sum[:]) {
		t.Errorf("stored %q, want SHA-256 hex of the id", stored)
	}
	var raw int
	s.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id_hash = ? OR user_id = ?", id, id).Scan(&raw)
	if raw != 0 {
		t.Error("raw session id found in the sessions table")
	}
}

func TestSessionIDsAreRandom(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("r@example.com", "secret12", "R")
	a, _ := s.CreateSession(u.ID, 1, time.Hour)
	b, _ := s.CreateSession(u.ID, 1, time.Hour)
	if a == b {
		t.Fatal("two sessions share an id")
	}
	if len(a) < 43 {
		t.Errorf("id %q shorter than 256 bits base64url", a)
	}
}

func TestGetSessionReturnsUserAndAuthTime(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("g@example.com", "secret12", "G")
	id, _ := s.CreateSession(u.ID, 4242, time.Hour)
	sess, err := s.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if sess.UserID != u.ID || sess.AuthTime != 4242 {
		t.Errorf("session = %+v", sess)
	}
}

func TestGetSessionFiltersOnTenant(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("tenant-a")
	b := NewStore(db).ForTenant("tenant-b")
	u, _ := a.CreateUser("x@example.com", "secret12", "X")
	id, _ := a.CreateSession(u.ID, 1, time.Hour)
	if _, err := b.GetSession(id); err == nil {
		t.Fatal("tenant b resolved tenant a's session")
	}
}

func TestGetSessionRejectsDeletedUser(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("d@example.com", "secret12", "D")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	// Bypass DeleteUser so only the user re-check stands between the row and a login.
	if _, err := s.db.Exec("DELETE FROM users WHERE id = ?", u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(id); err == nil {
		t.Fatal("session of a deleted user resolved")
	}
}

func TestGetSessionRejectsExpired(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("e@example.com", "secret12", "E")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	s.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Second))
	if _, err := s.GetSession(id); err == nil {
		t.Fatal("expired session resolved")
	}
}

func TestGetSessionUnknownID(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.GetSession("planted-cookie-value"); err == nil {
		t.Fatal("unknown id resolved")
	}
	if _, err := s.GetSession(""); err == nil {
		t.Fatal("empty id resolved")
	}
}

func TestCreateSessionPurgesExpiredRows(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("p@example.com", "secret12", "P")
	s.CreateSession(u.ID, 1, time.Hour)
	s.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Minute))
	if _, err := s.CreateSession(u.ID, 2, time.Hour); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "sessions"); n != 1 {
		t.Errorf("sessions = %d, want 1 (expired row purged)", n)
	}
}

func TestDeleteSessionRemovesRow(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("ds@example.com", "secret12", "DS")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	if err := s.DeleteSession(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(id); err == nil {
		t.Fatal("deleted session still resolves")
	}
}

func TestDeleteUserSessionsScopedToUserAndTenant(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("tenant-a")
	b := NewStore(db).ForTenant("tenant-b")
	u1, _ := a.CreateUser("u1@example.com", "secret12", "U1")
	u2, _ := a.CreateUser("u2@example.com", "secret12", "U2")
	ub, _ := b.CreateUser("u1@example.com", "secret12", "U1b")
	a.CreateSession(u1.ID, 1, time.Hour)
	keep, _ := a.CreateSession(u2.ID, 1, time.Hour)
	keepB, _ := b.CreateSession(ub.ID, 1, time.Hour)
	db.Exec("UPDATE sessions SET user_id = ? WHERE tenant_id = 'tenant-b'", u1.ID) // same user id, other tenant

	if err := a.DeleteUserSessions(u1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetSession(keep); err != nil {
		t.Error("other user's session deleted")
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM sessions WHERE tenant_id = 'tenant-b'").Scan(&n)
	if n != 1 {
		t.Errorf("tenant b sessions = %d, want 1 (%s untouched)", n, keepB)
	}
	if n := countRows(t, a, "sessions"); n != 1 {
		t.Errorf("tenant a sessions = %d, want 1", n)
	}
}

func TestUpdateUserPasswordDeletesSessions(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("pw@example.com", "secret12", "PW")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	if err := s.UpdateUserPassword(u.ID, "newpass12"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(id); err == nil {
		t.Fatal("session survived a password change")
	}
}

func TestConsumeResetTokenDeletesSessions(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("rs@example.com", "secret12", "RS")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	tok, _ := s.CreateResetToken(u.Email)
	if _, err := s.ConsumeResetToken(tok, "newpass12"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(id); err == nil {
		t.Fatal("session survived a password reset")
	}
}

func TestDeleteUserDeletesSessions(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("du@example.com", "secret12", "DU")
	s.CreateSession(u.ID, 1, time.Hour)
	if err := s.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "sessions"); n != 0 {
		t.Errorf("sessions = %d after user deletion, want 0", n)
	}
}

func TestAuthCodeAndRefreshTokenCarryAuthTime(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("at@example.com", "secret12", "AT")
	code, err := s.CreateAuthCode("c", u.ID, "https://a/cb", "openid", "", "", "", 777, "")
	if err != nil {
		t.Fatal(err)
	}
	ac, err := s.ConsumeAuthCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if ac.AuthTime != 777 {
		t.Errorf("auth code auth_time = %d, want 777", ac.AuthTime)
	}
	rt, _ := s.CreateRefreshToken("c", u.ID, "openid", 888, "")
	got, err := s.ValidateRefreshToken(rt)
	if err != nil {
		t.Fatal(err)
	}
	if got.AuthTime != 888 {
		t.Errorf("refresh token auth_time = %d, want 888", got.AuthTime)
	}
}

func TestIDTokenCarriesAuthTime(t *testing.T) {
	ts := newTestTokenService(t)
	u := &User{ID: "u", Email: "e@example.com"}
	tok, _ := ts.CreateIDToken(u, "aud", "", "t1", 1234)
	if got := authTimeClaim(t, decodeJWTBody(t, tok)); got != 1234 {
		t.Errorf("auth_time = %d, want 1234", got)
	}
}

// --- Acceptance: one sign-in covers every app of the tenant ---

func TestSSOSecondClientGetsCodeWithoutForm(t *testing.T) {
	e := newSSOEnv(t)
	before := time.Now().Unix()
	resp, sess := e.signIn(t)
	if sess == nil {
		t.Fatal("password sign-in set no lk_session cookie")
	}
	codeA := redirectParams(t, resp, ssoRedirA).Get("code")
	claimsA, _ := exchange(t, e.testEnv, e.clientA, e.secretA, ssoRedirA, codeA)
	signInTime := authTimeClaim(t, claimsA)
	if signInTime < before || signInTime > time.Now().Unix() {
		t.Fatalf("auth_time %d outside the sign-in window", signInTime)
	}

	resp, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	if strings.Contains(body, `name="password"`) {
		t.Fatal("second client got the login form despite a session")
	}
	q := redirectParams(t, resp, ssoRedirB)
	if q.Get("state") != "app-state" {
		t.Errorf("state = %q, want app-state", q.Get("state"))
	}
	claimsB, _ := exchange(t, e.testEnv, e.clientB, e.secretB, ssoRedirB, q.Get("code"))
	if got := authTimeClaim(t, claimsB); got != signInTime {
		t.Errorf("client B auth_time = %d, want password sign-in time %d", got, signInTime)
	}
	if claimsB["nonce"] != "app-nonce" {
		t.Errorf("nonce = %v, want app-nonce", claimsB["nonce"])
	}
	if claimsB["aud"] != e.clientB {
		t.Errorf("aud = %v, want client B", claimsB["aud"])
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		disable    string
		ttl        time.Duration
		wantSecure bool
		wantMaxAge int
	}{
		{"default", "", 0, true, int((12 * time.Hour).Seconds())},
		{"custom ttl", "", 2 * time.Hour, true, 7200},
		{"secure disabled", "true", 0, false, int((12 * time.Hour).Seconds())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISABLE_SECURE_COOKIE", tc.disable)
			e := newSSOEnv(t)
			e.h.SessionTTL = tc.ttl
			form := authorizeQuery(e.clientA, ssoRedirA)
			form.Set("email", ssoEmail)
			form.Set("password", ssoPassword)
			form.Set(loginCSRFField, testLoginCSRF)
			req := httptest.NewRequest(http.MethodPost, "/authorize", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
			ctx := tenantctx.WithSlug(tenantctx.WithID(req.Context(), harnessTenantID), "acme")
			rec := httptest.NewRecorder()
			e.h.Authorize(rec, req.WithContext(ctx))

			if rec.Code != http.StatusFound {
				t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
			}
			c := findRecorderCookie(rec, SessionCookie)
			if c == nil {
				t.Fatal("no lk_session cookie")
			}
			if !c.HttpOnly {
				t.Error("cookie not HttpOnly")
			}
			if c.Secure != tc.wantSecure {
				t.Errorf("Secure = %v, want %v", c.Secure, tc.wantSecure)
			}
			if c.SameSite != http.SameSiteLaxMode {
				t.Errorf("SameSite = %v, want Lax", c.SameSite)
			}
			if c.Path != "/t/acme/auth" {
				t.Errorf("Path = %q, want /t/acme/auth", c.Path)
			}
			if c.MaxAge != tc.wantMaxAge {
				t.Errorf("Max-Age = %d, want %d", c.MaxAge, tc.wantMaxAge)
			}
			// Absolute TTL: the stored expiry matches Max-Age, so it never slides.
			var exp time.Time
			e.store.db.QueryRow("SELECT expires_at FROM sessions WHERE tenant_id = ?", harnessTenantID).Scan(&exp)
			if d := time.Until(exp) - time.Duration(tc.wantMaxAge)*time.Second; d > 5*time.Second || d < -5*time.Second {
				t.Errorf("expires_at %v does not match Max-Age %d", exp, tc.wantMaxAge)
			}
		})
	}
}

func TestSilentAuthorizeDoesNotExtendSession(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	var before time.Time
	e.store.db.QueryRow("SELECT expires_at FROM sessions").Scan(&before)
	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	if findCookie(resp, SessionCookie) != nil {
		t.Error("silent authorize re-set the session cookie (sliding TTL)")
	}
	var after time.Time
	e.store.db.QueryRow("SELECT expires_at FROM sessions").Scan(&after)
	if !after.Equal(before) {
		t.Errorf("expires_at moved from %v to %v", before, after)
	}
}

func TestSignInIssuesNewSessionIDAndDropsPresentedOne(t *testing.T) {
	e := newSSOEnv(t)
	planted := e.sessionFor(t, time.Now())
	_, sess := e.signIn(t, planted)
	if sess == nil {
		t.Fatal("no session cookie")
	}
	if sess.Value == planted.Value {
		t.Fatal("sign-in reused the presented session id (fixation)")
	}
	if _, err := e.store.GetSession(planted.Value); err == nil {
		t.Error("presented session row survived the new sign-in")
	}
	_, again := e.signIn(t, sess)
	if again.Value == sess.Value {
		t.Error("second sign-in reused the session id")
	}
}

// --- Acceptance: the session never crosses tenants ---

func TestForeignTenantSessionShowsForm(t *testing.T) {
	e := newSSOEnv(t)
	other := e.store.ForTenant("tenant-u")
	ou, _ := other.CreateUser(ssoEmail, ssoPassword, "Other")
	foreign, _ := other.CreateSession(ou.ID, time.Now().Unix(), time.Hour)

	for name, c := range map[string]*http.Cookie{
		"other tenant's session": {Name: SessionCookie, Value: foreign},
		"planted garbage":        {Name: SessionCookie, Value: "attacker-chosen"},
	} {
		t.Run(name, func(t *testing.T) {
			resp, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), c)
			assertLoginForm(t, resp, body)
		})
	}
}

// --- Acceptance: expiry and credential changes end the session ---

func TestExpiredSessionShowsForm(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	e.store.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Second))
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, resp, body)
}

func TestPasswordChangeEndsSession(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	login := readJSON(t, postJSON(t, e.testEnv, "/login", fmt.Sprintf(`{"email":%q,"password":%q}`, ssoEmail, ssoPassword)))
	resp := doReq(t, e.testEnv, "POST", "/password", login["access_token"].(string), `{"current_password":"secret12","new_password":"newpass12"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("password change: %d", resp.StatusCode)
	}
	r, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, r, body)
}

func TestPasswordResetEndsSession(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	tok, _ := e.store.CreateResetToken(ssoEmail)
	resp := postJSON(t, e.testEnv, "/reset-password/"+tok, `{"password":"newpass12"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset: %d", resp.StatusCode)
	}
	r, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, r, body)
}

func TestDeletedUserSessionShowsForm(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	tok := adminToken(t, e.testEnv)
	resp := doReq(t, e.testEnv, "DELETE", "/admin/users/"+e.user.ID, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete user: %d", resp.StatusCode)
	}
	r, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, r, body)
}

// --- Acceptance: prompt=none and request validation ---

func TestPromptNoneWithoutSessionRedirectsLoginRequired(t *testing.T) {
	e := newSSOEnv(t)
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "none")
	q.Set("state", "keep-me")
	resp, _ := e.getAuthorize(t, q)
	p := redirectParams(t, resp, ssoRedirB)
	if p.Get("error") != "login_required" {
		t.Errorf("error = %q, want login_required", p.Get("error"))
	}
	if p.Get("state") != "keep-me" {
		t.Errorf("state = %q, want keep-me", p.Get("state"))
	}
	if p.Get("code") != "" {
		t.Error("code issued without a session")
	}
}

func TestPromptNoneWithSessionIssuesCode(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "none")
	resp, _ := e.getAuthorize(t, q, sess)
	if redirectParams(t, resp, ssoRedirB).Get("code") == "" {
		t.Error("prompt=none with a session issued no code")
	}
}

func TestInvalidAuthorizeRequestNeverRedirects(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	pub := &Client{Name: "SPA", RedirectURIs: []string{"https://spa.example/cb"}, Public: true}
	e.store.AddClient(pub)

	cases := map[string]url.Values{
		"unregistered redirect_uri":  authorizeQuery(e.clientB, "https://evil.example/cb"),
		"unknown client_id":          authorizeQuery("no-such-client", ssoRedirB),
		"missing client_id":          authorizeQuery("", ssoRedirB),
		"public client without PKCE": authorizeQuery(pub.ID, "https://spa.example/cb"),
	}
	missingRT := authorizeQuery(e.clientB, ssoRedirB)
	missingRT.Del("response_type")
	cases["missing response_type"] = missingRT
	tokenRT := authorizeQuery(e.clientB, ssoRedirB)
	tokenRT.Set("response_type", "token")
	cases["response_type=token"] = tokenRT

	for name, q := range cases {
		for _, prompt := range []string{"", "none"} {
			for _, withSession := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s prompt=%q session=%v", name, prompt, withSession), func(t *testing.T) {
					q2 := url.Values{}
					for k, v := range q {
						q2[k] = v
					}
					if prompt != "" {
						q2.Set("prompt", prompt)
					}
					var cookies []*http.Cookie
					if withSession {
						cookies = append(cookies, sess)
					}
					resp, body := e.getAuthorize(t, q2, cookies...)
					assertNoRedirect(t, resp)
					if !strings.Contains(body, "Dieser Anmeldelink ist ungültig") {
						t.Errorf("error page not rendered: %s", body)
					}
				})
			}
		}
	}
}

func TestPublicClientWithPKCEGetsSilentCode(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	pub := &Client{Name: "SPA", RedirectURIs: []string{"https://spa.example/cb"}, Public: true}
	e.store.AddClient(pub)
	q := authorizeQuery(pub.ID, "https://spa.example/cb")
	q.Set("code_challenge", s256Challenge("verifier-verifier-verifier-verifier-1234"))
	q.Set("code_challenge_method", "S256")
	resp, _ := e.getAuthorize(t, q, sess)
	if redirectParams(t, resp, "https://spa.example/cb").Get("code") == "" {
		t.Error("no code for a PKCE public client with a session")
	}
}

func TestPromptLoginForcesForm(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "login")
	resp, body := e.getAuthorize(t, q, sess)
	assertLoginForm(t, resp, body)
}

func TestPromptNoneCombinedIsInvalidRequest(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "none login")
	resp, _ := e.getAuthorize(t, q, sess)
	p := redirectParams(t, resp, ssoRedirB)
	if p.Get("error") != "invalid_request" || p.Get("state") != "app-state" {
		t.Errorf("redirect params = %v, want error=invalid_request with state", p)
	}
	if p.Get("code") != "" {
		t.Error("code issued for a contradictory prompt")
	}
}

func TestMaxAgeZeroForcesForm(t *testing.T) {
	e := newSSOEnv(t)
	_, sess := e.signIn(t)
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("max_age", "0")
	resp, body := e.getAuthorize(t, q, sess)
	assertLoginForm(t, resp, body)

	q.Set("prompt", "none")
	resp, _ = e.getAuthorize(t, q, sess)
	if got := redirectParams(t, resp, ssoRedirB).Get("error"); got != "login_required" {
		t.Errorf("prompt=none&max_age=0: error = %q, want login_required", got)
	}
}

func TestMaxAgeBoundary(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	withNow(t, now)
	e := newSSOEnv(t)
	sess := e.sessionFor(t, now.Add(-100*time.Second))

	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("max_age", "100") // exactly 100s old: not exceeded
	resp, _ := e.getAuthorize(t, q, sess)
	if redirectParams(t, resp, ssoRedirB).Get("code") == "" {
		t.Error("max_age equal to the session age refused the session")
	}

	q.Set("max_age", "99") // one second over
	resp, body := e.getAuthorize(t, q, sess)
	assertLoginForm(t, resp, body)

	q.Set("prompt", "none")
	resp, _ = e.getAuthorize(t, q, sess)
	if got := redirectParams(t, resp, ssoRedirB).Get("error"); got != "login_required" {
		t.Errorf("prompt=none with max_age exceeded: error = %q, want login_required", got)
	}
}

func TestMalformedMaxAgeIsInvalidRequest(t *testing.T) {
	e := newSSOEnv(t)
	for _, v := range []string{"abc", "-1", "1.5"} {
		q := authorizeQuery(e.clientB, ssoRedirB)
		q.Set("max_age", v)
		resp, _ := e.getAuthorize(t, q)
		if got := redirectParams(t, resp, ssoRedirB).Get("error"); got != "invalid_request" {
			t.Errorf("max_age=%q: error = %q, want invalid_request", v, got)
		}
	}
}

func TestNoSessionShowsFormUnchanged(t *testing.T) {
	e := newSSOEnv(t)
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB))
	assertLoginForm(t, resp, body)
	if !strings.Contains(body, "App B") {
		t.Error("heading does not name the client")
	}
}

// --- auth_time through refresh ---

func TestRefreshIssuedIDTokenKeepsOriginalAuthTime(t *testing.T) {
	e := newSSOEnv(t)
	original := time.Now().Add(-time.Hour).Truncate(time.Second)
	sess := e.sessionFor(t, original)
	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	code := redirectParams(t, resp, ssoRedirB).Get("code")
	_, refresh := exchange(t, e.testEnv, e.clientB, e.secretB, ssoRedirB, code)

	for i := 0; i < 2; i++ { // the rotated token keeps it too
		r, err := http.PostForm(e.srv.URL+"/token", url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refresh},
			"client_id":     {e.clientB},
			"client_secret": {e.secretB},
		})
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("refresh %d: %d %s", i, r.StatusCode, b)
		}
		tok := readJSON(t, r)
		if got := authTimeClaim(t, decodeJWTBody(t, tok["id_token"].(string))); got != original.Unix() {
			t.Errorf("refresh %d: auth_time = %d, want original %d", i, got, original.Unix())
		}
		refresh = tok["refresh_token"].(string)
	}
}

func TestLoginEndpointIDTokenCarriesAuthTime(t *testing.T) {
	e := newSSOEnv(t)
	before := time.Now().Unix()
	tok := readJSON(t, postJSON(t, e.testEnv, "/login", fmt.Sprintf(`{"email":%q,"password":%q,"client_id":%q}`, ssoEmail, ssoPassword, e.clientA)))
	got := authTimeClaim(t, decodeJWTBody(t, tok["id_token"].(string)))
	if got < before || got > time.Now().Unix() {
		t.Errorf("auth_time = %d, want sign-in time", got)
	}
}

// --- Acceptance: login CSRF ---

func TestLoginFormCarriesCSRFTokenMatchingCookie(t *testing.T) {
	e := newSSOEnv(t)
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientA, ssoRedirA))
	c := findCookie(resp, loginCSRFCookie)
	if c == nil || c.Value == "" {
		t.Fatal("GET /authorize set no login CSRF cookie")
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("CSRF cookie attributes: HttpOnly=%v SameSite=%v", c.HttpOnly, c.SameSite)
	}
	if got := hiddenFields(body).Get(loginCSRFField); got != c.Value {
		t.Errorf("hidden %s = %q, want cookie value %q", loginCSRFField, got, c.Value)
	}
	// A browser that already holds the cookie keeps its token.
	_, body = e.getAuthorize(t, authorizeQuery(e.clientA, ssoRedirA), c)
	if got := hiddenFields(body).Get(loginCSRFField); got != c.Value {
		t.Errorf("second GET rotated the token: %q", got)
	}
}

func TestLoginWithoutCSRFTokenCreatesNothing(t *testing.T) {
	cases := map[string]struct {
		cookie, field string
	}{
		"no token at all":     {"", ""},
		"cookie without form": {testLoginCSRF, ""},
		"form without cookie": {"", testLoginCSRF},
		"mismatch":            {testLoginCSRF, newLoginCSRFToken()},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSSOEnv(t)
			form := authorizeQuery(e.clientA, ssoRedirA)
			form.Set("email", ssoEmail)
			form.Set("password", ssoPassword)
			if tc.field != "" {
				form.Set(loginCSRFField, tc.field)
			}
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/authorize", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: tc.cookie})
			}
			resp, err := noRedirectClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()

			assertNoSignIn(t, e.store, resp)
			// The user gets the form back with a fresh, working token.
			if !strings.Contains(string(body), `name="password"`) {
				t.Errorf("form not re-rendered: %s", body)
			}
			c := findCookie(resp, loginCSRFCookie)
			if tc.cookie == "" && (c == nil || hiddenFields(string(body)).Get(loginCSRFField) != c.Value) {
				t.Error("re-rendered form carries no token matching a new cookie")
			}
		})
	}
}
