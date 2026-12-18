package iam

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// #359: a store failure in the auth paths is a 500 with a log line; only a
// missing row (sql.ErrNoRows) keeps the old 400.

// assertHTTPError checks status and the JSON error code of resp.
func assertHTTPError(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, status, b)
	}
	var body map[string]string
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, b)
	}
	if body["error"] != code {
		t.Errorf("error = %q, want %q", body["error"], code)
	}
}

func assertLogged(t *testing.T, logs interface{ String() string }, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(logs.String(), p) {
			t.Errorf("log = %q, want it to contain %q", logs.String(), p)
		}
	}
}

// failUserInserts makes every users INSERT fail with a trigger whose message
// contains UNIQUE, though it is no UNIQUE violation.
func failUserInserts(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := env.store.DB().Exec(`CREATE TRIGGER users_fail BEFORE INSERT ON users
		BEGIN SELECT RAISE(ABORT, 'UNIQUE lookalike'); END`); err != nil {
		t.Fatal(err)
	}
}

func TestAsDuplicateIgnoresUniqueInMessage(t *testing.T) {
	if err := asDuplicate(errors.New("UNIQUE lookalike")); errors.Is(err, ErrDuplicate) {
		t.Errorf("plain error mentioning UNIQUE became ErrDuplicate: %v", err)
	}
}

func TestRegisterUniqueLookalikeIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	failUserInserts(t, env)
	logs := captureLog(t)

	assertHTTPError(t, postJSON(t, env, "/register",
		`{"email":"new@example.com","password":"longpassword","name":"New"}`),
		http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.register] create user", "tenant="+harnessTenantID, "UNIQUE lookalike")
}

func TestRegisterDuplicateEmailIsConflict(t *testing.T) {
	env := newHandlerEnv(t)
	body := `{"email":"dup@example.com","password":"longpassword","name":"Dup"}`
	postJSON(t, env, "/register", body).Body.Close()

	assertHTTPError(t, postJSON(t, env, "/register", body), http.StatusConflict, "invalid_request")
}

func TestRegisterClientLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	logs := captureLog(t)
	env.store.DB().Close()

	assertHTTPError(t, postJSON(t, env, "/register",
		`{"email":"new@example.com","password":"longpassword","name":"New","client_id":"c1"}`),
		http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.register] client lookup", "tenant="+harnessTenantID)
}

func TestRegisterUnknownClientIsBadRequest(t *testing.T) {
	env := newHandlerEnv(t)
	assertHTTPError(t, postJSON(t, env, "/register",
		`{"email":"new@example.com","password":"longpassword","name":"New","client_id":"nope"}`),
		http.StatusBadRequest, "invalid_request")
}

func TestLoginClientLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	logs := captureLog(t)
	env.store.DB().Close()

	assertHTTPError(t, postJSON(t, env, "/login",
		`{"email":"a@example.com","password":"longpassword","client_id":"c1"}`),
		http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.login] client lookup", "tenant="+harnessTenantID)
}

func TestLoginUnknownClientIsBadRequest(t *testing.T) {
	env := newHandlerEnv(t)
	assertHTTPError(t, postJSON(t, env, "/login",
		`{"email":"a@example.com","password":"longpassword","client_id":"nope"}`),
		http.StatusBadRequest, "invalid_request")
}

// dropClients makes every client lookup fail with a non-ErrNoRows error while
// the rest of the database stays usable.
func dropClients(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.DB().Exec("DROP TABLE clients"); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeGETClientLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")
	dropClients(t, env.store)
	logs := captureLog(t)

	resp, err := http.Get(env.srv.URL + "/authorize?" + form.Encode())
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.authorize] client lookup", "tenant="+harnessTenantID)
}

func TestAuthorizePOSTClientLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")
	dropClients(t, env.store)
	logs := captureLog(t)

	resp, err := http.PostForm(env.srv.URL+"/authorize", withCreds(form, "a@example.com", "longpassword"))
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.authorize] client lookup", "tenant="+harnessTenantID)
}

func TestCallbackClientLookupFailureIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	dropClients(t, e.store)
	logs := captureLog(t)

	assertServerError(t, e.callback(t))
	assertLogged(t, logs, "[iam.google_callback] client lookup", "tenant="+e.tenantID)
	if gs.tokenCalls != 0 {
		t.Errorf("Google token calls = %d, want 0 (lookup runs before the exchange)", gs.tokenCalls)
	}
}

func TestCallbackTenantLookupFailureIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.ResolveSlug = func(string) (string, error) { return "", errors.New("sql: database is closed") }
	logs := captureLog(t)

	assertServerError(t, e.callback(t))
	assertLogged(t, logs, "[iam.google_callback] tenant lookup", "tenant=acme", "database is closed")
}

func TestCallbackUnknownTenantIsBadRequest(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	state, err := signFederationState(federationState{Slug: "nope", Nonce: testStateNonce, Exp: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}

	rec := e.callbackWithState(t, state)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown tenant") {
		t.Fatalf("status = %d, body=%s; want 400 unknown tenant", rec.Code, rec.Body.String())
	}
}

// One log line in redirectWithCode covers every caller that mints a code; the
// app gets error=server_error (#360).
func TestCallbackAuthCodeFailureIsLogged(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	failAuthCodes(t, e.store)
	logs := captureLog(t)

	rec := e.callback(t)
	assertServerErrorRedirect(t, &http.Response{StatusCode: rec.Code, Header: rec.Header()}, e.redirect, "app-state-xyz")
	assertLogged(t, logs, "create auth code", "tenant="+e.tenantID, "disk I/O error")
}

func refreshForm(clientID, clientSecret, rt string) url.Values {
	return url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	}
}

func TestRefreshTokenLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, clientSecret, rt := boundRefreshToken(t, env)
	logs := captureLog(t)
	env.store.DB().Close()

	resp, err := http.PostForm(env.srv.URL+"/token", refreshForm(clientID, clientSecret, rt))
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.token] refresh token lookup", "tenant="+harnessTenantID)
}

func TestRefreshUnknownTokenIsInvalidGrant(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, clientSecret, _ := boundRefreshToken(t, env)

	resp, err := http.PostForm(env.srv.URL+"/token", refreshForm(clientID, clientSecret, "no-such-token"))
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusBadRequest, "invalid_grant")
}

// expiredRefreshToken stores a refresh token whose expiry lies in the past.
func expiredRefreshToken(t *testing.T, s *Store) string {
	t.Helper()
	token, err := s.CreateRefreshToken("c1", "u1", "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE refresh_tokens SET expires_at = ? WHERE token = ?",
		time.Now().UTC().Add(-time.Hour), token); err != nil {
		t.Fatal(err)
	}
	return token
}

// An expired token stays 400 invalid_grant at /token and a 200 at /revoke.
func TestExpiredRefreshTokenIsInvalidGrant(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, clientSecret, rt := boundRefreshToken(t, env)
	if _, err := env.store.DB().Exec("UPDATE refresh_tokens SET expires_at = ? WHERE token = ?",
		time.Now().UTC().Add(-time.Hour), rt); err != nil {
		t.Fatal(err)
	}

	resp, err := http.PostForm(env.srv.URL+"/token", refreshForm(clientID, clientSecret, rt))
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusBadRequest, "invalid_grant")

	resp, err = http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {rt}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("revoke status = %d, want 200", resp.StatusCode)
	}
}

func TestValidateRefreshTokenClassifiesErrors(t *testing.T) {
	db := newTestDB(t)
	s := NewStore(db).ForTenant("t1")
	if _, err := s.ValidateRefreshToken("no-such-token"); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("unknown token: err = %v, want ErrInvalidRefreshToken", err)
	}
	revoked, _ := s.CreateRefreshToken("c1", "u1", "openid", 0, "")
	if err := s.RevokeRefreshToken(revoked); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateRefreshToken(revoked); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("revoked token: err = %v, want ErrInvalidRefreshToken", err)
	}
	if _, err := s.ValidateRefreshToken(expiredRefreshToken(t, s)); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("expired token: err = %v, want ErrInvalidRefreshToken", err)
	}
	db.Close()
	if _, err := s.ValidateRefreshToken("no-such-token"); err == nil || errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("closed DB: err = %v, want a store error", err)
	}
}

// /revoke stays an RFC 7009 no-op for unknown tokens; a failed lookup is 500.
func TestRevokeTokenLookupFailureIsServerError(t *testing.T) {
	env := newHandlerEnv(t)
	_, _, rt := boundRefreshToken(t, env)
	logs := captureLog(t)
	env.store.DB().Close()

	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {rt}})
	if err != nil {
		t.Fatal(err)
	}
	assertHTTPError(t, resp, http.StatusInternalServerError, "server_error")
	assertLogged(t, logs, "[iam.revoke] token lookup", "tenant="+harnessTenantID)
}

func TestRevokeUnknownTokenIsOK(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {"no-such-token"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}
