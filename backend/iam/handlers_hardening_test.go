package iam

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// These tests cover three auth-handler hardening fixes:
//  1. Refresh-token rotation must abort (HTTP 500) when revocation fails,
//     instead of silently issuing a new token while the old one stays valid.
//  2. The PlatformTenantID gate must fail closed: an empty platform id must
//     REJECT any admin / service token rather than waving everyone through.
//  3. ForgotPassword must send mail asynchronously so SMTP latency cannot leak
//     account existence, and must not change its response on a mailer error.

// --- 1. Refresh-token rotation must not silently break ---

// withRevokeFailure swaps revokeRefreshTokenFn for one that always errors and
// restores the original when the test ends.
func withRevokeFailure(t *testing.T) {
	t.Helper()
	orig := revokeRefreshTokenFn
	revokeRefreshTokenFn = func(_ *Store, _ string) error {
		return fmt.Errorf("injected: UPDATE refresh_tokens failed")
	}
	t.Cleanup(func() { revokeRefreshTokenFn = orig })
}

// boundRefreshToken registers a user and logs in with a client_id, returning a
// refresh token bound to that client (rotatable via /token). Also returns the
// client_secret, since confidential-client refresh rotation requires it (GH-295).
func boundRefreshToken(t *testing.T, env *testEnv) (clientID, clientSecret, refreshToken string) {
	t.Helper()
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"RotApp","redirect_uris":["http://localhost/cb"]}`))
	clientID = c["client_id"].(string)
	clientSecret = c["client_secret"].(string)

	postJSON(t, env, "/register", `{"email":"rot@example.com","password":"longpassword","name":"R"}`).Body.Close()
	resp := postJSON(t, env, "/login",
		`{"email":"rot@example.com","password":"longpassword","client_id":"`+clientID+`"}`)
	defer resp.Body.Close()
	m := readJSON(t, resp)
	rt, _ := m["refresh_token"].(string)
	if rt == "" {
		t.Fatal("setup: expected a bound refresh token")
	}
	return clientID, clientSecret, rt
}

func TestTokenRefresh_RevokeFailure_Returns500AndNoNewToken(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, clientSecret, rt := boundRefreshToken(t, env)

	withRevokeFailure(t)

	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when revocation fails", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if at, _ := m["access_token"].(string); at != "" {
		t.Errorf("access_token issued despite failed revocation: %q", at)
	}
	if nrt, _ := m["refresh_token"].(string); nrt != "" {
		t.Errorf("new refresh_token issued despite failed revocation: %q", nrt)
	}
}

// When revocation fails the grant aborts and the old token is NOT consumed —
// once the store recovers, the original token still rotates cleanly. This
// proves the handler did not half-rotate (issue new while leaving old live).
func TestTokenRefresh_RevokeFailure_OldTokenStillUsableAfterRecovery(t *testing.T) {
	env := newHandlerEnv(t)
	clientID, clientSecret, rt := boundRefreshToken(t, env)

	orig := revokeRefreshTokenFn
	revokeRefreshTokenFn = func(_ *Store, _ string) error {
		return fmt.Errorf("injected failure")
	}
	t.Cleanup(func() { revokeRefreshTokenFn = orig })

	failResp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	failResp.Body.Close()
	if failResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", failResp.StatusCode)
	}

	// Recover the store, then the original refresh token must still rotate.
	revokeRefreshTokenFn = orig

	okResp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 after recovery (old token should still be valid)", okResp.StatusCode)
	}
	if nrt, _ := readJSON(t, okResp)["refresh_token"].(string); nrt == "" {
		t.Error("expected a fresh refresh_token after recovery")
	}
}

// The /revoke (RFC 7009) path must surface a revocation failure as 500 rather
// than swallowing it and reporting success.
func TestRevoke_RevokeFailure_Returns500(t *testing.T) {
	env := newHandlerEnv(t)

	// Unbound token (no client_id) — revocable without client credentials.
	token, err := env.store.CreateRefreshToken("", "user-x", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	withRevokeFailure(t)

	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {token}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when revocation fails (must not swallow error)", resp.StatusCode)
	}
}

// Sanity: with a healthy store the /revoke path still returns 200.
func TestRevoke_Success_Returns200(t *testing.T) {
	env := newHandlerEnv(t)
	token, err := env.store.CreateRefreshToken("", "user-y", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {token}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

// An unknown token must remain a 200 no-op (RFC 7009): the new error
// inspection must not turn idempotent revocation into a 500.
func TestRevoke_UnknownToken_StaysIdempotent200(t *testing.T) {
	env := newHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{"token": {"never-existed"}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 for unknown token", resp.StatusCode)
	}
}

// --- 2. PlatformTenantID gate must fail closed ---

// TestPlatformGate_FailsClosedOnEmptyPlatformID asserts that when
// platformTenantID == "" BOTH cross-tenant admin checks reject every caller
// (human admin and capable service token) with 403, instead of granting
// global access.
func TestPlatformGate_FailsClosedOnEmptyPlatformID(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// A non-platform tenant admin user + token.
	adminStore := env.store.ForTenant("t1")
	adminStore.SeedAdmin("admin@t1.com", "pass", "Admin")
	admin, _ := adminStore.GetUserByEmail("admin@t1.com")
	adminTok, _ := env.tokens.CreateAccessToken(admin, env.tokens.Issuer(), "t1")

	// A client_credentials service token carrying tenant:create caps.
	svcTok, err := env.tokens.CreateServiceToken("svc", "svc", "t1", []string{"tenant:create"})
	if err != nil {
		t.Fatal(err)
	}

	check := func(name string, fn func(*TokenRegistry, *Store, string, http.ResponseWriter, *http.Request) (*User, bool), token string) {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rr := httptest.NewRecorder()

			_, ok := fn(registry, env.store, "", rr, req) // platformTenantID == ""
			if ok {
				t.Fatalf("%s: granted access with empty platformTenantID — gate is not fail-closed", name)
			}
			if rr.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d, want 403", name, rr.Code)
			}
		})
	}

	check("CrossTenant_admin", CheckAdminCrossTenant, adminTok)
	check("TenantCreator_admin", CheckPlatformAdminOrTenantCreator, adminTok)
	check("TenantCreator_serviceToken", CheckPlatformAdminOrTenantCreator, svcTok)
}

// Guard: a real deployment with DEFAULT_TENANT=default is NOT locked out — a
// matching non-empty platform id still grants the platform admin.
func TestPlatformGate_NonEmptyPlatformIDStillGrants(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	platStore := env.store.ForTenant("default")
	platStore.SeedAdmin("padmin@default.com", "pass", "PAdmin")
	padmin, _ := platStore.GetUserByEmail("padmin@default.com")
	token, _ := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "default")

	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	if _, ok := CheckAdminCrossTenant(registry, env.store, "default", rr, req); !ok {
		t.Fatalf("real deployment locked out: body=%s", rr.Body.String())
	}
}

// --- 3. ForgotPassword: async send, no existence leak, error-tolerant ---

// slowMailerDelay is far longer than the timing pad (200ms + up to 100ms), so a
// synchronous send would dominate the response time and leak existence.
const slowMailerDelay = 1500 * time.Millisecond

func timeForgotPassword(t *testing.T, env *testEnv, email string) time.Duration {
	t.Helper()
	start := time.Now()
	resp := postJSON(t, env, "/forgot-password", `{"email":"`+email+`"}`)
	elapsed := time.Since(start)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forgot-password(%s): status = %d, want 200", email, resp.StatusCode)
	}
	return elapsed
}

func TestForgotPassword_SlowMailerDoesNotLeakExistenceViaTiming(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"exists@example.com","password":"longpassword","name":"E"}`).Body.Close()

	mailCalled := make(chan struct{}, 1)
	env.h.Mailer = func(_, _, _, _ string) error {
		time.Sleep(slowMailerDelay) // simulate slow SMTP
		select {
		case mailCalled <- struct{}{}:
		default:
		}
		return nil
	}

	existing := timeForgotPassword(t, env, "exists@example.com")
	missing := timeForgotPassword(t, env, "nobody@example.com")

	// The response for an existing user must NOT wait on the slow mailer.
	if existing >= slowMailerDelay {
		t.Errorf("existing-user response took %v (>= mailer delay %v): mail is sent synchronously", existing, slowMailerDelay)
	}
	// Both responses should be dominated by the pad, not by who exists.
	const tolerance = 250 * time.Millisecond
	diff := existing - missing
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		t.Errorf("timing leak: existing=%v missing=%v diff=%v > %v", existing, missing, diff, tolerance)
	}

	// The mail is still actually sent — just asynchronously.
	select {
	case <-mailCalled:
	case <-time.After(slowMailerDelay + time.Second):
		t.Error("mailer was never invoked for an existing user")
	}
}

func TestForgotPassword_MailerErrorDoesNotChangeResponse(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"err@example.com","password":"longpassword","name":"E"}`).Body.Close()

	env.h.Mailer = func(_, _, _, _ string) error {
		return fmt.Errorf("smtp: connection refused")
	}

	resp := postJSON(t, env, "/forgot-password", `{"email":"err@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 even when the mailer errors", resp.StatusCode)
	}
}
