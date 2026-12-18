package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"testing"
)

// budgetHook allows the first n calls, then denies with retryAfter 42. It
// records every call so tests can assert who was charged.
type budgetHook struct {
	n     int
	calls []string // tenantID + "/" + userID
}

func (b *budgetHook) allow(tenantID, userID string) (bool, int) {
	b.calls = append(b.calls, tenantID+"/"+userID)
	if len(b.calls) > b.n {
		return false, 42
	}
	return true, 0
}

const wrongPwdBody = `{"current_password":"incorrect","new_password":"newpass12"}`

func TestChangePasswordHookDeniesAfterBudget(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "budget@example.com", "correct1")
	user, _ := env.store.GetUserByEmail("budget@example.com")
	hook := &budgetHook{n: 5}
	env.h.PasswordAttemptAllowed = hook.allow

	for i := 0; i < 5; i++ {
		resp := doReq(t, env, "POST", "/password", tok, wrongPwdBody)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, resp.StatusCode)
		}
	}

	// The 6th attempt carries the right password: a denied request must not
	// reach the password check, or the budget throttles nothing.
	resp := doReq(t, env, "POST", "/password", tok, `{"current_password":"correct1","new_password":"newpass12"}`)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: status = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get("Retry-After"); got != "42" {
		t.Errorf("Retry-After = %q, want 42", got)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	body := readJSON(t, resp)
	if body["error"] != "too_many_requests" || body["error_description"] != "rate limit exceeded" {
		t.Errorf("body = %v, want the limiter's 429 body", body)
	}
	if _, err := env.store.AuthenticateUser("budget@example.com", "correct1"); err != nil {
		t.Error("denied request changed the password")
	}

	for _, c := range hook.calls {
		if c != harnessTenantID+"/"+user.ID {
			t.Fatalf("hook charged %q, want %q", c, harnessTenantID+"/"+user.ID)
		}
	}
}

func TestChangePasswordHookAllowsCorrectPasswordUnderBudget(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "under@example.com", "correct1")
	hook := &budgetHook{n: 5}
	env.h.PasswordAttemptAllowed = hook.allow

	doReq(t, env, "POST", "/password", tok, wrongPwdBody).Body.Close()
	resp := doReq(t, env, "POST", "/password", tok, `{"current_password":"correct1","new_password":"newpass12"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()
	if len(hook.calls) != 2 {
		t.Errorf("hook calls = %d, want 2", len(hook.calls))
	}
}

// A forged or invalid token fails in requireAuth and never touches the
// budget of the user it names.
func TestChangePasswordBadTokenSkipsHook(t *testing.T) {
	env := newHandlerEnv(t)
	userToken(t, env, "victim@example.com", "correct1")
	victim, _ := env.store.GetUserByEmail("victim@example.com")
	hook := &budgetHook{n: 5}
	env.h.PasswordAttemptAllowed = hook.allow

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := NewTokenService(otherKey, "http://test-issuer").CreateAccessToken(victim, "", harnessTenantID)
	if err != nil {
		t.Fatal(err)
	}

	for name, tok := range map[string]string{
		"forged":  forged,
		"garbage": "not-a-jwt",
		"none":    "",
	} {
		for i := 0; i < 10; i++ {
			resp := doReq(t, env, "POST", "/password", tok, wrongPwdBody)
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s token: status = %d, want 401", name, resp.StatusCode)
			}
		}
	}
	if len(hook.calls) != 0 {
		t.Fatalf("hook called %d times for unauthenticated requests", len(hook.calls))
	}
}

// Unit tests and setups without a limiter leave the hook nil: no limit.
func TestChangePasswordNilHookUnlimited(t *testing.T) {
	env := newHandlerEnv(t)
	tok := userToken(t, env, "nolimit@example.com", "correct1")
	for i := 0; i < 20; i++ {
		resp := doReq(t, env, "POST", "/password", tok, wrongPwdBody)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, resp.StatusCode)
		}
	}
}
