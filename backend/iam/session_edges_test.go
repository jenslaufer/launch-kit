package iam

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
)

// SSO session edges of #360 (part B): silent path errors, server-bound login
// CSRF token, audit of silent sign-ins.

// failAuthCodes makes every auth code insert of s fail.
func failAuthCodes(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.DB().Exec(`CREATE TRIGGER codes_fail BEFORE INSERT ON auth_codes
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
}

// assertServerErrorRedirect checks a redirect to wantPrefix with
// error=server_error, the app's state and no code.
func assertServerErrorRedirect(t *testing.T, resp *http.Response, wantPrefix, wantState string) {
	t.Helper()
	p := redirectParams(t, resp, wantPrefix)
	if p.Get("error") != "server_error" {
		t.Errorf("error = %q, want server_error", p.Get("error"))
	}
	if p.Get("state") != wantState {
		t.Errorf("state = %q, want %q", p.Get("state"), wantState)
	}
	if p.Get("code") != "" {
		t.Errorf("code = %q, want none", p.Get("code"))
	}
}

// --- silent path errors redirect ---

func TestPromptNoneAuthCodeFailureRedirectsServerError(t *testing.T) {
	e := newSSOEnv(t)
	sess := e.sessionFor(t, time.Now())
	failAuthCodes(t, e.store)
	logs := captureLog(t)

	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "none")
	q.Set("state", "keep-me")
	resp, _ := e.getAuthorize(t, q, sess)

	assertServerErrorRedirect(t, resp, ssoRedirB, "keep-me")
	assertLogged(t, logs, "create auth code", "tenant="+harnessTenantID, "disk I/O error")
}

func TestSessionAuthCodeFailureWithoutPromptRedirectsServerError(t *testing.T) {
	e := newSSOEnv(t)
	sess := e.sessionFor(t, time.Now())
	failAuthCodes(t, e.store)

	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertServerErrorRedirect(t, resp, ssoRedirB, "app-state")
}

func TestPasswordSignInAuthCodeFailureRedirectsServerError(t *testing.T) {
	e := newSSOEnv(t)
	failAuthCodes(t, e.store)
	resp, _ := e.signIn(t)
	assertServerErrorRedirect(t, resp, ssoRedirA, "app-state")
}

// --- login CSRF token bound to the server ---

// assertNoSignIn checks a 403 that signed nobody in: no redirect, no session
// cookie, no session row, no code.
func assertNoSignIn(t *testing.T, s *Store, resp *http.Response) {
	t.Helper()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Errorf("redirected to %q", loc)
	}
	if findCookie(resp, SessionCookie) != nil {
		t.Error("session cookie set")
	}
	if n := countRows(t, s, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
	if n := countAuthCodes(t, s); n != 0 {
		t.Errorf("auth codes = %d, want 0", n)
	}
}

// postLoginWithCSRF posts e's password form with token as cookie and field.
// site, when set, is the browser's Sec-Fetch-Site header.
func (e *ssoEnv) postLoginWithCSRF(t *testing.T, token, site string) (*http.Response, string) {
	t.Helper()
	form := authorizeQuery(e.clientA, ssoRedirA)
	form.Set("email", ssoEmail)
	form.Set("password", ssoPassword)
	form.Set(loginCSRFField, token)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if site != "" {
		req.Header.Set("Sec-Fetch-Site", site)
	}
	req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: token})
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

// foreignLoginCSRF returns a token signed with another key.
func foreignLoginCSRF(t *testing.T) string {
	t.Helper()
	prev := loginCSRFKey
	SetLoginCSRFKey([]byte("another-server-key"))
	defer SetLoginCSRFKey(prev)
	return newLoginCSRFToken()
}

func TestLoginCSRFCookieNotSignedByServerIsRejected(t *testing.T) {
	own := newLoginCSRFToken()
	nonce, sig, _ := strings.Cut(own, ".")
	cases := map[string]string{
		"unsigned random token": randomToken(),
		"signed by another key": foreignLoginCSRF(t),
		"signature of another":  randomToken() + "." + sig,
		"nonce without sig":     nonce + ".",
		"bare signature":        "." + sig,
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSSOEnv(t)
			resp, body := e.postLoginWithCSRF(t, token, "")

			assertNoSignIn(t, e.store, resp)
			// The forged cookie is replaced, so the next try works.
			c := findCookie(resp, loginCSRFCookie)
			if c == nil || c.Value == token || !signedLoginCSRF(c.Value) {
				t.Fatalf("lk_login_csrf = %+v, want a fresh server-signed token", c)
			}
			if got := hiddenFields(body).Get(loginCSRFField); got != c.Value {
				t.Errorf("hidden %s = %q, want new cookie value", loginCSRFField, got)
			}
		})
	}
}

func TestServerIssuedLoginCSRFTokenSignsIn(t *testing.T) {
	for _, disable := range []string{"", "true"} {
		t.Run("DISABLE_SECURE_COOKIE="+disable, func(t *testing.T) {
			t.Setenv("DISABLE_SECURE_COOKIE", disable)
			e := newSSOEnv(t)
			resp, _ := e.getAuthorize(t, authorizeQuery(e.clientA, ssoRedirA))
			c := findCookie(resp, loginCSRFCookie)
			if c == nil || !signedLoginCSRF(c.Value) {
				t.Fatalf("lk_login_csrf = %+v, want a server-signed token", c)
			}
			resp, _ = e.postLoginWithCSRF(t, c.Value, "same-origin")
			if p := redirectParams(t, resp, ssoRedirA); p.Get("code") == "" {
				t.Errorf("no code in redirect: %v", p)
			}
		})
	}
}

// A signed token is free for anyone to fetch, so the signature alone does not
// stop a token planted from a sibling subdomain (same site, so SameSite=Lax
// sends the cookie) or another site. The browser's Sec-Fetch-Site does.
func TestLoginFromForeignSiteIsRejected(t *testing.T) {
	for _, site := range []string{"same-site", "cross-site"} {
		t.Run(site, func(t *testing.T) {
			e := newSSOEnv(t)
			resp, body := e.postLoginWithCSRF(t, newLoginCSRFToken(), site)
			assertNoSignIn(t, e.store, resp)
			if !strings.Contains(body, `name="password"`) {
				t.Errorf("form not re-rendered: %s", body)
			}
		})
	}
}

// Same-origin posts, user-initiated ones and clients without the header
// (older browsers, API callers) fall back to the token check.
func TestValidLoginCSRFBySecFetchSite(t *testing.T) {
	token := newLoginCSRFToken()
	for site, want := range map[string]bool{
		"":            true,
		"same-origin": true,
		"none":        true,
		"same-site":   false,
		"cross-site":  false,
	} {
		t.Run("site="+site, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/authorize", strings.NewReader(url.Values{loginCSRFField: {token}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if site != "" {
				r.Header.Set("Sec-Fetch-Site", site)
			}
			r.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: token})
			if got := validLoginCSRF(r); got != want {
				t.Errorf("validLoginCSRF = %v, want %v", got, want)
			}
		})
	}
}

// The logout confirmation shares the token: an unsigned pair logs nobody out.
func TestLogoutConfirmationRejectsUnsignedCSRFToken(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	unsigned := randomToken()
	q := url.Values{"client_id": {e.clientA}, "post_logout_redirect_uri": {ssoLogoutA}, loginCSRFField: {unsigned}}
	resp, _ := e.logout(t, http.MethodPost, q, sess, &http.Cookie{Name: loginCSRFCookie, Value: unsigned})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
	if n := countRows(t, e.store, "sessions"); n != 1 {
		t.Errorf("sessions = %d, want 1 (still signed in)", n)
	}
	if c := findCookie(resp, loginCSRFCookie); c == nil || !signedLoginCSRF(c.Value) {
		t.Errorf("lk_login_csrf = %+v, want a fresh server-signed token", c)
	}
}

// A browser holding an unsigned cookie from before the deploy gets a signed
// token on the next form, instead of a 403 loop.
func TestLoginFormReplacesUnsignedCSRFCookie(t *testing.T) {
	e := newSSOEnv(t)
	legacy := &http.Cookie{Name: loginCSRFCookie, Value: randomToken()}
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientA, ssoRedirA), legacy)
	c := findCookie(resp, loginCSRFCookie)
	if c == nil || c.Value == legacy.Value || !signedLoginCSRF(c.Value) {
		t.Fatalf("lk_login_csrf = %+v, want a fresh server-signed token", c)
	}
	if got := hiddenFields(body).Get(loginCSRFField); got != c.Value {
		t.Errorf("hidden %s = %q, want new cookie value", loginCSRFField, got)
	}
}

func TestLoginCSRFTokensAreRandom(t *testing.T) {
	a, b := newLoginCSRFToken(), newLoginCSRFToken()
	if a == b || !signedLoginCSRF(a) || !signedLoginCSRF(b) {
		t.Errorf("tokens %q, %q: want distinct, both signed", a, b)
	}
}

// --- audit of silent sign-ins ---

func TestSilentSSOSignInIsAudited(t *testing.T) {
	for name, prompt := range map[string]string{"prompt=none": "none", "no prompt": ""} {
		t.Run(name, func(t *testing.T) {
			e := newSSOEnv(t)
			log := withAuditLog(t, e.testEnv)
			sess := e.sessionFor(t, time.Now())
			q := authorizeQuery(e.clientB, ssoRedirB)
			if prompt != "" {
				q.Set("prompt", prompt)
			}
			resp, _ := e.getAuthorize(t, q, sess)
			if p := redirectParams(t, resp, ssoRedirB); p.Get("code") == "" {
				t.Fatalf("no code in redirect: %v", p)
			}

			entries := auditEntries(t, log, audit.ActionLoginSuccess)
			if len(entries) != 1 {
				t.Fatalf("login_success entries = %d, want 1", len(entries))
			}
			got := entries[0]
			if got.Detail != "sso=session" {
				t.Errorf("detail = %q, want sso=session", got.Detail)
			}
			if got.Actor != ssoEmail || got.ActorID != e.user.ID || got.Target != ssoEmail || got.TargetID != e.user.ID {
				t.Errorf("entry = %+v, want actor/target = the user (email + id)", got)
			}
			if got.Result != audit.ResultSuccess {
				t.Errorf("result = %q, want success", got.Result)
			}
		})
	}
}

func TestSilentSSOWithoutCodeIsNotAudited(t *testing.T) {
	cases := map[string]func(t *testing.T, e *ssoEnv) (url.Values, []*http.Cookie){
		"login_required": func(t *testing.T, e *ssoEnv) (url.Values, []*http.Cookie) {
			q := authorizeQuery(e.clientB, ssoRedirB)
			q.Set("prompt", "none")
			return q, nil
		},
		"auth code failure": func(t *testing.T, e *ssoEnv) (url.Values, []*http.Cookie) {
			sess := e.sessionFor(t, time.Now())
			failAuthCodes(t, e.store)
			q := authorizeQuery(e.clientB, ssoRedirB)
			q.Set("prompt", "none")
			return q, []*http.Cookie{sess}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSSOEnv(t)
			log := withAuditLog(t, e.testEnv)
			q, cookies := setup(t, e)
			resp, _ := e.getAuthorize(t, q, cookies...)
			if resp.StatusCode != http.StatusFound {
				t.Fatalf("status = %d, want 302", resp.StatusCode)
			}
			if n := len(auditEntries(t, log, audit.ActionLoginSuccess)); n != 0 {
				t.Errorf("login_success entries = %d, want 0", n)
			}
		})
	}
}

// The hosted form audits its password sign-in too, so the session a silent
// sign-in reuses has a recorded origin.
func TestPasswordFormSignInIsAudited(t *testing.T) {
	e := newSSOEnv(t)
	log := withAuditLog(t, e.testEnv)
	resp, _ := e.signIn(t)
	if p := redirectParams(t, resp, ssoRedirA); p.Get("code") == "" {
		t.Fatalf("no code in redirect: %v", p)
	}
	entries := auditEntries(t, log, audit.ActionLoginSuccess)
	if len(entries) != 1 {
		t.Fatalf("login_success entries = %d, want 1", len(entries))
	}
	if got := entries[0]; got.Actor != ssoEmail || got.ActorID != e.user.ID || got.Detail != "" {
		t.Errorf("entry = %+v, want the user, no detail (like POST /login)", got)
	}
}

func TestPasswordFormAuthCodeFailureIsNotAudited(t *testing.T) {
	e := newSSOEnv(t)
	log := withAuditLog(t, e.testEnv)
	failAuthCodes(t, e.store)
	e.signIn(t)
	if n := len(auditEntries(t, log, audit.ActionLoginSuccess)); n != 0 {
		t.Errorf("login_success entries = %d, want 0", n)
	}
}

// A wrong password on the hosted form leaves the same trail as POST /login.
func TestPasswordFormWrongPasswordIsAudited(t *testing.T) {
	e := newSSOEnv(t)
	log := withAuditLog(t, e.testEnv)
	form := authorizeQuery(e.clientA, ssoRedirA)
	form.Set("email", ssoEmail)
	form.Set("password", "wrong-password")
	resp, err := postLogin(noRedirectClient(), e.srv.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	entries := auditEntries(t, log, audit.ActionLoginFailed)
	if len(entries) != 1 {
		t.Fatalf("login_failed entries = %d, want 1", len(entries))
	}
	if got := entries[0]; got.Actor != ssoEmail || got.Target != ssoEmail || got.Result != audit.ResultFailure {
		t.Errorf("entry = %+v, want the typed email, failure", got)
	}
	if n := len(auditEntries(t, log, audit.ActionLoginSuccess)); n != 0 {
		t.Errorf("login_success entries = %d, want 0", n)
	}
}

// A broken audit log is logged and does not block the sign-in.
func TestSignInAuditFailureIsLogged(t *testing.T) {
	e := newSSOEnv(t)
	withAuditLog(t, e.testEnv)
	if _, err := e.store.DB().Exec("DROP TABLE audit_logs"); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	resp, _ := e.signIn(t)
	if p := redirectParams(t, resp, ssoRedirA); p.Get("code") == "" {
		t.Fatalf("no code in redirect: %v", p)
	}
	assertLogged(t, logs, "audit", "tenant=\""+harnessTenantID+"\"", "audit_logs")
}

// The logout confirmation shares the Sec-Fetch-Site check: a valid token
// posted from a sibling subdomain or another site logs nobody out.
func TestLogoutConfirmationBySecFetchSite(t *testing.T) {
	for site, wantOut := range map[string]bool{"same-site": false, "cross-site": false, "same-origin": true} {
		t.Run(site, func(t *testing.T) {
			e := newLogoutEnv(t)
			sess := e.sessionFor(t, time.Now())
			q := url.Values{"client_id": {e.clientA}, "post_logout_redirect_uri": {ssoLogoutA}, loginCSRFField: {testLoginCSRF}}
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/logout", strings.NewReader(q.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Sec-Fetch-Site", site)
			req.AddCookie(sess)
			req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
			resp, err := noRedirectClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			sessions := countRows(t, e.store, "sessions")
			if wantOut && (resp.StatusCode != http.StatusFound || sessions != 0) {
				t.Errorf("status = %d, sessions = %d; want 302 and logged out", resp.StatusCode, sessions)
			}
			if !wantOut && (resp.StatusCode != http.StatusForbidden || sessions != 1) {
				t.Errorf("status = %d, sessions = %d; want 403 and still signed in", resp.StatusCode, sessions)
			}
		})
	}
}
