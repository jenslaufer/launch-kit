package iam

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// Hardening of the SSO session after the #352 quality gate.

func TestGetSessionDatabaseErrorIsNotNoSession(t *testing.T) {
	e := newSSOEnv(t)
	sess := e.sessionFor(t, time.Now())
	if _, err := e.store.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}
	_, err := e.store.GetSession(sess.Value)
	if err == nil || errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want a database error distinct from ErrNoSession", err)
	}
}

func TestBrokenSessionLookupWithPromptNoneIsServerError(t *testing.T) {
	e := newSSOEnv(t)
	sess := e.sessionFor(t, time.Now())
	if _, err := e.store.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}
	q := authorizeQuery(e.clientB, ssoRedirB)
	q.Set("prompt", "none")
	q.Set("state", "keep-me")
	resp, _ := e.getAuthorize(t, q, sess)
	p := redirectParams(t, resp, ssoRedirB)
	if p.Get("error") != "server_error" {
		t.Errorf("error = %q, want server_error (not login_required)", p.Get("error"))
	}
	if p.Get("state") != "keep-me" {
		t.Errorf("state = %q, want keep-me", p.Get("state"))
	}
}

func TestBrokenSessionLookupShowsForm(t *testing.T) {
	e := newSSOEnv(t)
	sess := e.sessionFor(t, time.Now())
	if _, err := e.store.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, resp, body)
}

// A failed session create must not leave the previous user's cookie in place
// (shared browser: B signs in over A's session).
func TestSessionCreateFailureClearsPresentedCookie(t *testing.T) {
	e := newSSOEnv(t)
	old := e.sessionFor(t, time.Now())
	if _, err := e.store.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}
	resp, c := e.signIn(t, old)
	// Without a session the tokens could not be bound to it and would outlive
	// every logout, so the sign-in fails instead of minting a code (#353).
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Errorf("redirected to %q, want no code", loc)
	}
	if c == nil || c.MaxAge >= 0 {
		t.Fatalf("lk_session = %+v, want the presented cookie cleared", c)
	}
}

func TestRefreshWithWrongSecretLeavesEndedSessionTokenAlone(t *testing.T) {
	e := newLogoutEnv(t)
	_, refresh, _ := e.signInTokens(t)
	if _, err := e.store.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Client authentication runs before the session check (GH-295), so a
	// caller without the secret cannot burn the token.
	if code := refreshStatus(t, e.testEnv, e.clientA, "wrong-secret", refresh); code != http.StatusUnauthorized {
		t.Fatalf("refresh with wrong secret = %d, want 401", code)
	}
	assertRevoked(t, e.store, refresh, false)
}

func TestSessionAliveScopedToTenant(t *testing.T) {
	base := newTestStore(t)
	a := base.ForTenant("tenant-a")
	u, err := a.CreateUser("x@example.com", "secret12", "X")
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.CreateSession(u.ID, time.Now().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if alive, err := a.SessionAlive(hashSessionID(id)); err != nil || !alive {
		t.Fatalf("own tenant: alive=%v err=%v, want true", alive, err)
	}
	if alive, err := base.ForTenant("tenant-b").SessionAlive(hashSessionID(id)); err != nil || alive {
		t.Errorf("other tenant: alive=%v err=%v, want false", alive, err)
	}
}

func TestRefreshWithBrokenSessionStoreIsServerError(t *testing.T) {
	e := newLogoutEnv(t)
	_, refresh, _ := e.signInTokens(t)
	if _, err := e.store.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refresh); code != http.StatusInternalServerError {
		t.Errorf("refresh with broken session store = %d, want 500", code)
	}
	assertRevoked(t, e.store, refresh, false)
}

func TestCreateAuthCodePurgesExpiredCodes(t *testing.T) {
	e := newSSOEnv(t)
	past := time.Now().UTC().Add(-time.Hour)
	for _, code := range []string{"expired-1", "expired-2"} {
		if _, err := e.store.db.Exec(
			`INSERT INTO auth_codes (code, tenant_id, client_id, user_id, redirect_uri, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
			code, e.store.tenantID, e.clientA, e.user.ID, ssoRedirA, past,
		); err != nil {
			t.Fatal(err)
		}
	}
	live, err := e.store.CreateAuthCode(e.clientA, e.user.ID, ssoRedirA, "openid", "", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.ConsumeAuthCode(live); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateAuthCode(e.clientA, e.user.ID, ssoRedirA, "openid", "", "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e.store, "auth_codes"); n != 2 {
		t.Errorf("auth_codes = %d, want 2 (expired purged, used-but-live kept)", n)
	}
	if _, err := e.store.ConsumeAuthCode(live); err == nil || err.Error() != "authorization code already used" {
		t.Errorf("replayed live code: err = %v, want already used", err)
	}
}

func TestLoginPageIsNotCached(t *testing.T) {
	e := newSSOEnv(t)
	resp, body := e.getAuthorize(t, authorizeQuery(e.clientA, ssoRedirA))
	assertLoginForm(t, resp, body)
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store (page carries the CSRF token)", got)
	}
}

// The Google callback applies the same authorize validation as /authorize:
// a public client without PKCE gets no code and no session.
func TestCallbackRequiresPKCEForPublicClient(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	rt := url.Values{}
	rt.Set("client_id", e.clientID)
	rt.Set("redirect_uri", e.redirect)
	rt.Set("state", "app-state-xyz")
	signed, err := signFederationState(federationState{Slug: "acme", ReturnTo: rt.Encode(), Nonce: "n", Exp: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.callbackWithState(t, signed)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if c := findRecorderCookie(rec, SessionCookie); c != nil {
		t.Errorf("session cookie set: %+v", c)
	}
	if n := countRows(t, e.store, "auth_codes"); n != 0 {
		t.Errorf("auth_codes = %d, want 0", n)
	}
}
