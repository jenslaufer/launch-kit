package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// testStateNonce is the nonce signedState and buildState put into the state.
const testStateNonce = "n"

// callbackRequest is the Google callback as the browser that started the
// login sends it: with the nonce cookie Start set.
func callbackRequest(state string) *http.Request {
	return googleCallback(state, &http.Cookie{Name: googleNonceCookieName(testStateNonce), Value: testStateNonce})
}

// googleCallback is Google's redirect back to the fixed callback, carrying
// the browser's cookies for that path.
func googleCallback(state string, cookies ...*http.Cookie) *http.Request {
	req := httptest.NewRequest("GET", "/auth/google/callback?code=abc&state="+url.QueryEscape(state), nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

// start runs GET /t/acme/auth/google/start like the login page's Google
// button: e's app params plus extra, with the browser's cookies for
// /t/acme/auth. It returns the recorder and the Google authorization URL.
func (e *fedEnv) start(t *testing.T, extra url.Values, cookies ...*http.Cookie) (*httptest.ResponseRecorder, *url.URL) {
	t.Helper()
	q := url.Values{}
	q.Set("client_id", e.clientID)
	q.Set("redirect_uri", e.redirect)
	q.Set("state", "app-state-xyz")
	q.Set("code_challenge", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
	q.Set("code_challenge_method", "S256")
	for k, v := range extra {
		q[k] = v
	}
	req := httptest.NewRequest("GET", "/t/acme/auth/google/start?"+q.Encode(), nil)
	req = req.WithContext(tenantctx.WithID(tenantctx.WithSlug(req.Context(), "acme"), e.tenantID))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.Start(rec, req)
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return rec, loc
}

// startedState returns the signed state of a successful Start.
func startedState(t *testing.T, rec *httptest.ResponseRecorder, googleURL *url.URL) string {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("start status = %d, want 302; body=%s", rec.Code, rec.Body.String())
	}
	return googleURL.Query().Get("state")
}

// nonceCookieOf returns the nonce cookie a Start set.
func nonceCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, googleNonceCookie+"_") {
			return c
		}
	}
	t.Fatal("Start set no nonce cookie")
	return nil
}

// otherRSAKey is a key Google's JWKS does not publish.
func otherRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// codeOf returns the auth code of a redirect to the app.
func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	assertRedirectWithCode(t, rec)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	return loc.Query().Get("code")
}

func TestStartSetsNonceCookieBoundToState(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec, loc := e.start(t, nil)
	st, err := verifyFederationState(startedState(t, rec, loc))
	if err != nil {
		t.Fatal(err)
	}
	name := googleNonceCookieName(st.Nonce)
	if name != "lk_google_nonce_"+st.Nonce[:8] {
		t.Errorf("cookie name = %q, want lk_google_nonce_ + first 8 nonce chars", name)
	}
	c := findRecorderCookie(rec, name)
	if c == nil {
		t.Fatal("Start set no nonce cookie")
	}
	if c.Value != st.Nonce || c.Value == "" {
		t.Errorf("cookie %q not bound to state nonce %q", c.Value, st.Nonce)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !c.Secure {
		t.Errorf("attributes: HttpOnly=%v SameSite=%v Secure=%v", c.HttpOnly, c.SameSite, c.Secure)
	}
	if c.Path != "/auth/google/callback" {
		t.Errorf("Path = %q, want /auth/google/callback", c.Path)
	}
	if c.MaxAge != int(FederationStateTTL.Seconds()) {
		t.Errorf("Max-Age = %d, want %d", c.MaxAge, int(FederationStateTTL.Seconds()))
	}
}

// Start refuses what /authorize would refuse, before it signs a state (#360).
func TestStartRejectsInvalidAuthorizeParams(t *testing.T) {
	for name, extra := range map[string]url.Values{
		"unregistered redirect_uri":  {"redirect_uri": {"https://evil.example/cb"}},
		"unknown client_id":          {"client_id": {"does-not-exist"}},
		"public client without PKCE": {"code_challenge": {""}},
		"prompt=none with another":   {"prompt": {"none login"}},
		"negative max_age":           {"max_age": {"-1"}},
		"prompt=none":                {"prompt": {"none"}},
	} {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			rec, _ := e.start(t, extra)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "invalid_request" {
				t.Errorf("body = %s, want invalid_request", rec.Body.String())
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("redirected to %q", loc)
			}
			if sc := rec.Header().Values("Set-Cookie"); len(sc) != 0 {
				t.Errorf("cookies set: %v", sc)
			}
		})
	}
}

func TestStartClientLookupFailureIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	dropClients(t, e.store)
	logs := captureLog(t)

	rec, _ := e.start(t, nil)

	assertServerError(t, rec)
	if sc := rec.Header().Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("cookies set: %v", sc)
	}
	assertLogged(t, logs, "[iam.google_start] client lookup", "tenant="+e.tenantID)
}

// The signed state cannot smuggle an invalid redirect_uri past the callback:
// it answers 400 before Google is asked and before any account is touched.
func TestCallbackValidatesAuthorizeBeforeGoogle(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	state := e.buildState(t, e.clientID, "https://evil.example/cb", time.Now().Add(time.Minute))

	rec := e.callbackWithState(t, state)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error_description"] != "invalid redirect_uri" {
		t.Errorf("body = %s, want invalid redirect_uri", rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("redirected to %q", loc)
	}
	if gs.tokenCalls != 0 {
		t.Errorf("Google token calls = %d, want 0", gs.tokenCalls)
	}
	if n := countUsers(t, e.store); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
}

func TestCallbackRejectsStateNotBoundToBrowser(t *testing.T) {
	for name, cookie := range map[string]string{
		"no cookie":    "",
		"other nonce":  "attackers-own-nonce",
		"empty cookie": " ",
	} {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			state := e.signedState(t, time.Now().Add(time.Minute))
			req := googleCallback(state)
			if cookie != "" {
				req.AddCookie(&http.Cookie{Name: googleNonceCookieName(testStateNonce), Value: strings.TrimSpace(cookie)})
			}
			rec := httptest.NewRecorder()
			e.h.Callback(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("redirected to %q", loc)
			}
			if findRecorderCookie(rec, SessionCookie) != nil {
				t.Error("session cookie set")
			}
			if n := countAuthCodes(t, e.store); n != 0 {
				t.Errorf("auth codes = %d, want 0", n)
			}
			if n := countRows(t, e.store, "sessions"); n != 0 {
				t.Errorf("sessions = %d, want 0", n)
			}
			if n := countUsers(t, e.store); n != 0 {
				t.Errorf("users = %d, want 0 (no Google exchange before the nonce check)", n)
			}
		})
	}
}

func TestCallbackStartsTenantSession(t *testing.T) {
	claims := validGoogleClaims()
	signedInAt := time.Now().Add(-time.Minute).Unix()
	claims["auth_time"] = signedInAt
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	e.h.SessionTTL = 3 * time.Hour
	rec := e.callback(t)
	assertRedirectWithCode(t, rec)

	c := findRecorderCookie(rec, SessionCookie)
	if c == nil {
		t.Fatal("Google sign-in set no lk_session cookie")
	}
	if c.Path != "/t/acme/auth" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 3*3600 {
		t.Errorf("cookie = %+v", c)
	}
	sess, err := e.store.GetSession(c.Value)
	if err != nil {
		t.Fatalf("session not stored in the state's tenant: %v", err)
	}
	if sess.AuthTime != signedInAt {
		t.Errorf("auth_time = %d, want Google's %d", sess.AuthTime, signedInAt)
	}
	// The issued code carries the same auth_time.
	loc, _ := url.Parse(rec.Header().Get("Location"))
	ac, err := e.store.ConsumeAuthCode(loc.Query().Get("code"))
	if err != nil {
		t.Fatal(err)
	}
	if ac.AuthTime != sess.AuthTime {
		t.Errorf("code auth_time = %d, session %d", ac.AuthTime, sess.AuthTime)
	}
	// The nonce cookie is single-use.
	if nc := findRecorderCookie(rec, googleNonceCookieName(testStateNonce)); nc == nil || nc.MaxAge >= 0 {
		t.Errorf("nonce cookie not cleared: %+v", nc)
	}
}

// A Google sign-in replaces the session the browser presented to Start, as a
// password sign-in does: the old row is gone, not just the cookie (#360).
func TestGoogleSignInDeletesPresentedSession(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	s1 := signedIn(t, e.store, "bob@example.com")
	// Bob's session in another browser stays.
	bob, err := e.store.GetUserByEmail("bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := e.store.CreateSession(bob.ID, time.Now().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	rec, loc := e.start(t, nil, &http.Cookie{Name: SessionCookie, Value: s1})
	state := startedState(t, rec, loc)
	nonce := nonceCookieOf(t, rec)
	// lk_session (Path=/t/acme/auth) does not reach the fixed callback.
	cb := httptest.NewRecorder()
	e.h.Callback(cb, googleCallback(state, nonce))
	assertRedirectWithCode(t, cb)

	if _, err := e.store.GetSession(s1); !errors.Is(err, ErrNoSession) {
		t.Errorf("presented session S1 survived the Google sign-in: err=%v", err)
	}
	c := findRecorderCookie(cb, SessionCookie)
	if c == nil || c.Value == s1 {
		t.Fatalf("no new lk_session: %+v", c)
	}
	if _, err := e.store.GetSession(c.Value); err != nil {
		t.Errorf("new session not stored: %v", err)
	}
	if _, err := e.store.GetSession(s2); err != nil {
		t.Errorf("session of another browser deleted: %v", err)
	}
	if n := countRows(t, e.store, "sessions"); n != 2 {
		t.Errorf("sessions = %d, want 2 (new + other browser)", n)
	}
}

// A Google sign-in that fails or is refused keeps the session the browser
// presented: the delete runs only once the new sign-in stands.
func TestFailedGoogleSignInKeepsPresentedSession(t *testing.T) {
	for name, c := range map[string]struct {
		setup func(*googleStub, *fedEnv)
		extra url.Values
		want  int
	}{
		"id_token invalid":      {func(gs *googleStub, _ *fedEnv) { gs.signKey = otherRSAKey(t) }, nil, http.StatusUnauthorized},
		"registration disabled": {func(_ *googleStub, e *fedEnv) { e.h.Registration = denyRegistration{} }, nil, http.StatusForbidden},
		// The old row goes only once the new session stands.
		"session store fails": {func(_ *googleStub, e *fedEnv) {
			if _, err := e.store.db.Exec(`CREATE TRIGGER sessions_full BEFORE INSERT ON sessions
				BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
				t.Fatal(err)
			}
		}, nil, http.StatusInternalServerError},
		"stale sign-in": {func(gs *googleStub, _ *fedEnv) {
			gs.claims["auth_time"] = time.Now().Add(-10 * time.Minute).Unix()
		}, url.Values{"prompt": {"login"}}, http.StatusFound},
	} {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			s1 := signedIn(t, e.store, "bob@example.com")
			c.setup(gs, e)
			logs := captureLog(t)

			cb := e.googleSignIn(t, c.extra, &http.Cookie{Name: SessionCookie, Value: s1})

			if cb.Code != c.want {
				t.Fatalf("status = %d, want %d; body=%s", cb.Code, c.want, cb.Body.String())
			}
			if _, err := e.store.GetSession(s1); err != nil {
				t.Errorf("presented session lost: %v", err)
			}
			switch c.want {
			case http.StatusUnauthorized:
				assertLogged(t, logs, "[iam.google_callback] google verification", "tenant="+e.tenantID)
			case http.StatusInternalServerError:
				assertLogged(t, logs, "[iam.session] create failed", "disk full")
			}
		})
	}
}

// A failed delete of the presented session is logged; the sign-in stands.
func TestGoogleSignInSurvivesPresentedSessionDeleteFailure(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	s1 := signedIn(t, e.store, "bob@example.com")
	if _, err := e.store.db.Exec(`CREATE TRIGGER sessions_keep BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	assertRedirectWithCode(t, e.googleSignIn(t, nil, &http.Cookie{Name: SessionCookie, Value: s1}))
	assertLogged(t, logs, "[iam.google_callback] delete presented session", "tenant="+e.tenantID)
}

// The delete is scoped to the state's tenant: another tenant's session row
// with the presented id survives.
func TestGoogleSignInKeepsOtherTenantsSession(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	other := NewStore(e.store.DB()).ForTenant("tenant-2")
	u, err := other.CreateUser("carol@example.com", "password123", "Carol")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := other.CreateSession(u.ID, time.Now().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	rec, loc := e.start(t, nil, &http.Cookie{Name: SessionCookie, Value: foreign})
	cb := httptest.NewRecorder()
	e.h.Callback(cb, googleCallback(startedState(t, rec, loc), nonceCookieOf(t, rec)))
	assertRedirectWithCode(t, cb)

	if _, err := other.GetSession(foreign); err != nil {
		t.Errorf("tenant-2 session deleted by a tenant-1 sign-in: %v", err)
	}
}

// Google answering with error=... (the user cancelled) clears that login's
// nonce cookie, so cancelled logins do not pile up cookies.
func TestCallbackErrorClearsNonceCookie(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec, loc := e.start(t, nil)
	state := startedState(t, rec, loc)
	nonce := nonceCookieOf(t, rec)

	req := httptest.NewRequest("GET", "/auth/google/callback?error=access_denied&state="+url.QueryEscape(state), nil)
	req.AddCookie(nonce)
	logs := captureLog(t)
	cb := httptest.NewRecorder()
	e.h.Callback(cb, req)

	if cb.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", cb.Code)
	}
	if c := findRecorderCookie(cb, nonce.Name); c == nil || c.MaxAge >= 0 {
		t.Errorf("nonce cookie not cleared: %+v", c)
	}
	assertLogged(t, logs, `[iam.google_callback] google answered error="access_denied"`, "slug=acme")
}

// Two tabs start Google sign-ins before either returns; each state has its
// own nonce cookie, so both callbacks issue a code (#360).
func TestParallelGoogleSignInsBothSucceed(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}

	// jar is the browser's cookie store for the callback path, keyed by name.
	jar := map[string]*http.Cookie{}
	keep := func(rec *httptest.ResponseRecorder) {
		for _, c := range rec.Result().Cookies() {
			if c.Path != googleCallbackPath {
				continue
			}
			if c.MaxAge < 0 {
				delete(jar, c.Name)
			} else {
				jar[c.Name] = c
			}
		}
	}
	send := func(state string) *httptest.ResponseRecorder {
		var cookies []*http.Cookie
		for _, c := range jar {
			cookies = append(cookies, &http.Cookie{Name: c.Name, Value: c.Value})
		}
		rec := httptest.NewRecorder()
		e.h.Callback(rec, googleCallback(state, cookies...))
		keep(rec)
		return rec
	}

	rec1, loc1 := e.start(t, nil)
	keep(rec1)
	rec2, loc2 := e.start(t, nil)
	keep(rec2)
	if len(jar) != 2 {
		t.Fatalf("nonce cookies in the browser = %d, want 2", len(jar))
	}

	code1 := codeOf(t, send(startedState(t, rec1, loc1)))
	code2 := codeOf(t, send(startedState(t, rec2, loc2)))
	if code1 == code2 {
		t.Error("both tabs got the same code")
	}
	if len(jar) != 0 {
		t.Errorf("nonce cookies left after both callbacks: %d", len(jar))
	}
}

// An app's re-authentication demand reaches Google (#360). Google knows no
// prompt=login, so it becomes max_age=0 plus the account chooser. The ID
// token is always asked for auth_time, so a stripped demand cannot hide the
// real sign-in time.
func TestStartForwardsReauthToGoogle(t *testing.T) {
	authTimeClaim := `{"id_token":{"auth_time":{"essential":true}}}`
	for name, c := range map[string]struct {
		extra                  url.Values
		prompt, maxAge, claims string
	}{
		"no demand":            {nil, "", "", authTimeClaim},
		"prompt=login":         {url.Values{"prompt": {"login"}}, "select_account", "0", authTimeClaim},
		"max_age":              {url.Values{"max_age": {"300"}}, "", "300", authTimeClaim},
		"prompt=login max_age": {url.Values{"prompt": {"login"}, "max_age": {"300"}}, "select_account", "0", authTimeClaim},
		"prompt=consent":       {url.Values{"prompt": {"consent"}}, "", "", authTimeClaim},
	} {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			rec, loc := e.start(t, c.extra)
			startedState(t, rec, loc)
			q := loc.Query()
			if got := q.Get("prompt"); got != c.prompt {
				t.Errorf("prompt = %q, want %q", got, c.prompt)
			}
			if got := q.Get("max_age"); got != c.maxAge {
				t.Errorf("max_age = %q, want %q", got, c.maxAge)
			}
			if got := q.Get("claims"); got != c.claims {
				t.Errorf("claims = %q, want %q", got, c.claims)
			}
		})
	}
}

// The session and the code carry Google's auth_time, so a forced
// re-authentication answered by an old Google sign-in shows its real age.
func TestCallbackTakesAuthTimeFromGoogle(t *testing.T) {
	claims := validGoogleClaims()
	googleAuth := time.Now().Add(-10 * time.Minute).Unix()
	claims["auth_time"] = googleAuth
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}

	cb := e.googleSignIn(t, url.Values{"max_age": {"3600"}})
	code := codeOf(t, cb)

	ac, err := e.store.ConsumeAuthCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if ac.AuthTime != googleAuth {
		t.Errorf("code auth_time = %d, want Google's %d", ac.AuthTime, googleAuth)
	}
	sess, err := e.store.GetSession(findRecorderCookie(cb, SessionCookie).Value)
	if err != nil {
		t.Fatal(err)
	}
	if sess.AuthTime != googleAuth {
		t.Errorf("session auth_time = %d, want Google's %d", sess.AuthTime, googleAuth)
	}
}

// signedIn creates a user with email and a session of theirs, and returns the
// session's cookie value.
func signedIn(t *testing.T, s *Store, email string) string {
	t.Helper()
	u, err := s.CreateUser(email, "password123", "User")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateSession(u.ID, time.Now().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// googleSignIn runs Start with extra and the browser's cookies, then Google's
// callback in the same browser, and returns the callback's recorder.
func (e *fedEnv) googleSignIn(t *testing.T, extra url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	rec, loc := e.start(t, extra, cookies...)
	cb := httptest.NewRecorder()
	e.h.Callback(cb, googleCallback(startedState(t, rec, loc), nonceCookieOf(t, rec)))
	return cb
}

// Google proved an older sign-in than the app demanded: the app gets
// error=login_required (OIDC Core 3.1.2.1), and no account or session is
// touched.
func TestCallbackRefusesStaleGoogleSignIn(t *testing.T) {
	for name, extra := range map[string]url.Values{
		"prompt=login": {"prompt": {"login"}},
		"max_age=60":   {"max_age": {"60"}},
		"max_age=0":    {"max_age": {"0"}},
	} {
		t.Run(name, func(t *testing.T) {
			claims := validGoogleClaims()
			claims["auth_time"] = time.Now().Add(-10 * time.Minute).Unix()
			gs := newGoogleStub(t, claims)
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			auditLog := e.withAuditLog(t)
			logs := captureLog(t)

			cb := e.googleSignIn(t, extra)

			if cb.Code != http.StatusFound {
				t.Fatalf("status = %d, want 302; body=%s", cb.Code, cb.Body.String())
			}
			loc, _ := url.Parse(cb.Header().Get("Location"))
			if loc.Scheme+"://"+loc.Host+loc.Path != e.redirect {
				t.Errorf("redirected to %s, want the app", loc)
			}
			if q := loc.Query(); q.Get("error") != "login_required" || q.Get("state") != "app-state-xyz" || q.Get("code") != "" {
				t.Errorf("redirect query = %v, want error=login_required with the app state", q)
			}
			if findRecorderCookie(cb, SessionCookie) != nil {
				t.Error("session cookie set")
			}
			if n := countUsers(t, e.store); n != 0 {
				t.Errorf("users = %d, want 0", n)
			}
			if n := countRows(t, e.store, "sessions"); n != 0 {
				t.Errorf("sessions = %d, want 0", n)
			}
			failed, err := auditLog.Query(e.tenantID, string(audit.ActionLoginFailed), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(failed) != 1 || failed[0].Detail != "provider=google reason=stale_auth_time" {
				t.Errorf("login_failed entries = %+v, want one with reason=stale_auth_time", failed)
			}
			if n := auditCount(t, auditLog, e.tenantID, audit.ActionLoginSuccess); n != 0 {
				t.Errorf("login_success entries = %d, want 0", n)
			}
			assertLogged(t, logs, "[iam.google_callback] refused google sign-in", "tenant="+e.tenantID, "reason=stale_auth_time")
		})
	}
}

// A Google sign-in that happened after Start satisfies prompt=login.
func TestCallbackAcceptsFreshGoogleSignIn(t *testing.T) {
	claims := validGoogleClaims()
	googleAuth := time.Now().Unix()
	claims["auth_time"] = googleAuth
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}

	ac, err := e.store.ConsumeAuthCode(codeOf(t, e.googleSignIn(t, url.Values{"prompt": {"login"}})))
	if err != nil {
		t.Fatal(err)
	}
	if ac.AuthTime != googleAuth {
		t.Errorf("code auth_time = %d, want Google's %d", ac.AuthTime, googleAuth)
	}
}

// A re-authentication demand needs Google's proof of the sign-in time. Without
// auth_time (or with one too far in the future) the app gets login_required,
// audited, and no account, session or code is touched.
func TestCallbackRefusesUnprovenReauth(t *testing.T) {
	for name, c := range map[string]struct {
		extra    url.Values
		authTime any
		reason   string
	}{
		"prompt=login, no auth_time":        {url.Values{"prompt": {"login"}}, nil, "missing_auth_time"},
		"max_age=300, no auth_time":         {url.Values{"max_age": {"300"}}, nil, "missing_auth_time"},
		"max_age=300, auth_time 120s ahead": {url.Values{"max_age": {"300"}}, time.Now().Add(120 * time.Second).Unix(), "invalid_auth_time"},
	} {
		t.Run(name, func(t *testing.T) {
			claims := validGoogleClaims()
			if c.authTime != nil {
				claims["auth_time"] = c.authTime
			}
			gs := newGoogleStub(t, claims)
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			auditLog := e.withAuditLog(t)

			cb := e.googleSignIn(t, c.extra)

			if cb.Code != http.StatusFound {
				t.Fatalf("status = %d, want 302; body=%s", cb.Code, cb.Body.String())
			}
			loc, _ := url.Parse(cb.Header().Get("Location"))
			if loc.Scheme+"://"+loc.Host+loc.Path != e.redirect {
				t.Errorf("redirected to %s, want the app", loc)
			}
			if q := loc.Query(); q.Get("error") != "login_required" || q.Get("state") != "app-state-xyz" || q.Get("code") != "" {
				t.Errorf("redirect query = %v, want error=login_required with the app state", q)
			}
			if findRecorderCookie(cb, SessionCookie) != nil {
				t.Error("session cookie set")
			}
			for _, table := range []string{"users", "sessions", "auth_codes"} {
				if n := countRows(t, e.store, table); n != 0 {
					t.Errorf("%s = %d, want 0", table, n)
				}
			}
			failed, err := auditLog.Query(e.tenantID, string(audit.ActionLoginFailed), 10)
			if err != nil {
				t.Fatal(err)
			}
			if want := "provider=google reason=" + c.reason; len(failed) != 1 || failed[0].Detail != want {
				t.Errorf("login_failed entries = %+v, want one with %q", failed, want)
			}
		})
	}
}

// An auth_time within the clock skew ahead counts, capped at the callback time.
func TestCallbackCapsAuthTimeWithinSkew(t *testing.T) {
	claims := validGoogleClaims()
	claims["auth_time"] = time.Now().Add(30 * time.Second).Unix()
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	before := time.Now().Unix()

	ac, err := e.store.ConsumeAuthCode(codeOf(t, e.googleSignIn(t, url.Values{"max_age": {"300"}})))
	if err != nil {
		t.Fatal(err)
	}
	if ac.AuthTime < before || ac.AuthTime > time.Now().Unix() {
		t.Errorf("code auth_time = %d, want the callback time", ac.AuthTime)
	}
}

// A sign-in without a re-authentication demand does not need auth_time.
func TestCallbackSilentOnMissingAuthTimeWithoutReauth(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	logs := captureLog(t)

	assertRedirectWithCode(t, e.googleSignIn(t, nil))

	if strings.Contains(logs.String(), "auth_time") {
		t.Errorf("log = %q, want no auth_time warning", logs.String())
	}
}

// Without a demand, a missing or future auth_time leaves the sign-in time
// unknown: the ID token omits auth_time, and the SSO session cannot later pass
// an app's max_age check. Stripping prompt/max_age from the Start URL thus
// yields no fresh-looking sign-in.
func TestCallbackLeavesUnprovenAuthTimeUnknown(t *testing.T) {
	for name, authTime := range map[string]any{
		"absent": nil,
		"future": time.Now().Add(time.Hour).Unix(),
	} {
		t.Run(name, func(t *testing.T) {
			claims := validGoogleClaims()
			if authTime != nil {
				claims["auth_time"] = authTime
			}
			gs := newGoogleStub(t, claims)
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}

			cb := e.googleSignIn(t, nil)
			ac, err := e.store.ConsumeAuthCode(codeOf(t, cb))
			if err != nil {
				t.Fatal(err)
			}
			if ac.AuthTime != 0 {
				t.Errorf("code auth_time = %d, want 0 (unknown)", ac.AuthTime)
			}
			sess, err := e.store.GetSession(findRecorderCookie(cb, SessionCookie).Value)
			if err != nil {
				t.Fatal(err)
			}
			if sess.AuthTime != 0 {
				t.Errorf("session auth_time = %d, want 0 (unknown)", sess.AuthTime)
			}
			if (sessionPolicy{maxAge: 3600}).accepts(sess) {
				t.Error("session with unknown auth_time satisfies max_age=3600")
			}
		})
	}
}

func TestGoogleAuthTime(t *testing.T) {
	const now, started = int64(10_000), int64(9_900)
	login := sessionPolicy{login: true, maxAge: -1}
	maxAge := func(n int64) sessionPolicy { return sessionPolicy{maxAge: n} }
	for name, c := range map[string]struct {
		pol        sessionPolicy
		at         int64
		wantTime   int64
		wantReason string
	}{
		"absent, no demand":            {maxAge(-1), 0, 0, ""},
		"future, no demand":            {maxAge(-1), now + 3600, 0, ""},
		"absent, prompt=login":         {login, 0, 0, "missing_auth_time"},
		"absent, max_age=300":          {maxAge(300), 0, 0, "missing_auth_time"},
		"future within skew":           {login, now + authTimeSkew, now, ""},
		"future beyond skew":           {maxAge(300), now + authTimeSkew + 1, 0, "invalid_auth_time"},
		"old, no demand":               {maxAge(-1), 1, 1, ""},
		"prompt=login, after Start":    {login, started + 1, started + 1, ""},
		"prompt=login, within skew":    {login, started - authTimeSkew, started - authTimeSkew, ""},
		"prompt=login, before Start":   {login, started - authTimeSkew - 1, started - authTimeSkew - 1, "stale_auth_time"},
		"max_age=0 is prompt=login":    {maxAge(0), started - authTimeSkew - 1, started - authTimeSkew - 1, "stale_auth_time"},
		"max_age=300, 300s old":        {maxAge(300), now - 300, now - 300, ""},
		"max_age=300, 301s old":        {maxAge(300), now - 301, now - 301, "stale_auth_time"},
		"prompt=login wins on max_age": {sessionPolicy{login: true, maxAge: 3600}, started - 600, started - 600, "stale_auth_time"},
	} {
		t.Run(name, func(t *testing.T) {
			gotTime, gotReason := googleAuthTime(c.pol, c.at, started, now)
			if gotTime != c.wantTime || gotReason != c.wantReason {
				t.Errorf("googleAuthTime = (%d, %q), want (%d, %q)", gotTime, gotReason, c.wantTime, c.wantReason)
			}
		})
	}
}
