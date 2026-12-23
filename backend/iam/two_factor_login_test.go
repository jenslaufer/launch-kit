package iam

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// POST /login with otp (#47): the admin UI sends email, password and code in
// one request.

func (e *tfEnv) jsonLogin(t *testing.T, fields map[string]string) (int, map[string]interface{}) {
	t.Helper()
	body := map[string]string{"email": tfEmail, "password": tfPassword}
	for k, v := range fields {
		body[k] = v
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp := postJSON(t, &testEnv{srv: e.srv}, "/login", string(b))
	status := resp.StatusCode
	return status, readJSON(t, resp)
}

func assertRefused(t *testing.T, status int, m map[string]interface{}, wantStatus int, wantError string) {
	t.Helper()
	if status != wantStatus || m["error"] != wantError {
		t.Fatalf("/login = %d %v, want %d %s", status, m["error"], wantStatus, wantError)
	}
	for _, k := range []string{"access_token", "id_token", "refresh_token"} {
		if m[k] != nil {
			t.Errorf("%s answer carries %s", wantError, k)
		}
	}
}

func assertSignedIn(t *testing.T, status int, m map[string]interface{}, amr ...string) {
	t.Helper()
	if status != http.StatusOK || m["access_token"] == nil {
		t.Fatalf("/login = %d %v, want tokens", status, m["error"])
	}
	idt, _ := m["id_token"].(string)
	assertAMR(t, decodeJWTBody(t, idt), amr...)
}

// hasDetail reports whether an entry of action carries detail.
func (e *tfEnv) hasDetail(t *testing.T, action audit.Action, detail string) bool {
	t.Helper()
	for _, a := range e.auditEntries(t, action) {
		if a.Detail == detail {
			return true
		}
	}
	return false
}

func TestJSONLoginWithValidCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	code := nextCode(secret)

	status, m := e.jsonLogin(t, map[string]string{"otp": code})
	assertSignedIn(t, status, m, "pwd", "otp")
	if !e.hasDetail(t, audit.ActionLoginSuccess, "2fa=totp") {
		t.Error("no login_success with detail 2fa=totp")
	}

	// The code is spent.
	status, m = e.jsonLogin(t, map[string]string{"otp": code})
	assertRefused(t, status, m, http.StatusUnauthorized, "invalid_otp")
}

func TestJSONLoginRecoveryCodeWorksOnce(t *testing.T) {
	e := newTFEnv(t, true)
	_, codes := e.enroll(t)

	status, m := e.jsonLogin(t, map[string]string{"otp": codes[0]})
	assertSignedIn(t, status, m, "pwd", "otp")
	if !e.hasDetail(t, audit.ActionLoginSuccess, "2fa=recovery") {
		t.Error("no login_success with detail 2fa=recovery")
	}

	status, m = e.jsonLogin(t, map[string]string{"otp": codes[0]})
	assertRefused(t, status, m, http.StatusUnauthorized, "invalid_otp")
}

func TestJSONLoginWrongCodeIsAuditedWithoutTheCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	bad := wrongCode(secret)

	status, m := e.jsonLogin(t, map[string]string{"otp": bad})
	assertRefused(t, status, m, http.StatusUnauthorized, "invalid_otp")
	entries := e.auditEntries(t, audit.ActionLoginFailed)
	if len(entries) != 1 || entries[0].Detail != "2fa=wrong_code" {
		t.Fatalf("login_failed entries = %+v, want one with detail 2fa=wrong_code", entries)
	}
}

func TestJSONLoginEmptyCodeAnswersMFARequired(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)
	for _, otp := range []string{"", "  "} {
		status, m := e.jsonLogin(t, map[string]string{"otp": otp})
		assertRefused(t, status, m, http.StatusUnauthorized, "mfa_required")
	}
	if n := e.evaluated(t); n != 0 {
		t.Errorf("an empty code counted as %d attempts", n)
	}
}

func TestJSONLoginWrongPasswordHidesTOTPAndKeepsTheCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	code := nextCode(secret)

	status, m := e.jsonLogin(t, map[string]string{"password": "wrong-pass", "otp": code})
	assertRefused(t, status, m, http.StatusUnauthorized, "invalid_grant")

	status, m = e.jsonLogin(t, map[string]string{"otp": code})
	assertSignedIn(t, status, m, "pwd", "otp")
}

func TestJSONLoginSharesTheBlockOfTheHostedLogin(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	e.wrongCodes(t, secret, accountFailureLimit+1) // hosted login

	status, m := e.jsonLogin(t, map[string]string{"otp": nextCode(secret)})
	assertRefused(t, status, m, http.StatusTooManyRequests, "mfa_blocked")
	if !e.hasDetail(t, audit.ActionLoginFailed, "2fa=blocked") {
		t.Error("no login_failed with detail 2fa=blocked")
	}
}

func TestJSONLoginWrongCodesBlockTheHostedLogin(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	for i := 0; i <= accountFailureLimit; i++ {
		status, m := e.jsonLogin(t, map[string]string{"otp": wrongCode(secret)})
		assertRefused(t, status, m, http.StatusUnauthorized, "invalid_otp")
	}
	resp, _ := e.signInWithCode(t, nextCode(secret))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("hosted code step = %d, want 429", resp.StatusCode)
	}
}

func TestJSONLoginValidCodeClearsTheCount(t *testing.T) {
	e := newTFEnv(t, true)
	secret, codes := e.enroll(t)
	for round := 0; round < 2; round++ {
		for i := 0; i < accountFailureLimit; i++ {
			e.jsonLogin(t, map[string]string{"otp": wrongCode(secret)})
		}
		status, m := e.jsonLogin(t, map[string]string{"otp": codes[round]})
		assertSignedIn(t, status, m, "pwd", "otp")
	}
}

func TestJSONLoginParallelCodesStayWithinTheLimits(t *testing.T) {
	run := func(e *tfEnv, code string) (signedIn, wrong int32) {
		var wg sync.WaitGroup
		for i := 0; i < 30; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				switch status, m := e.jsonLogin(t, map[string]string{"otp": code}); {
				case status == http.StatusOK:
					atomic.AddInt32(&signedIn, 1)
				case m["error"] == "invalid_otp":
					atomic.AddInt32(&wrong, 1)
				}
			}()
		}
		wg.Wait()
		return
	}

	e := newTFEnvOn(t, true, newWALTestDB(t))
	secret, _ := e.enroll(t)
	if _, wrong := run(e, wrongCode(secret)); wrong != accountFailureLimit+1 {
		t.Errorf("%d of 30 parallel wrong codes evaluated, want %d", wrong, accountFailureLimit+1)
	}

	e = newTFEnvOn(t, true, newWALTestDB(t))
	secret, _ = e.enroll(t)
	if signedIn, _ := run(e, nextCode(secret)); signedIn != 1 {
		t.Errorf("one code signed in %d times", signedIn)
	}
}

func TestJSONLoginRefusesCodeWithClientID(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	code := nextCode(secret)
	for _, id := range []string{e.clientID, "unknown"} {
		status, m := e.jsonLogin(t, map[string]string{"otp": code, "client_id": id, "password": "wrong-pass"})
		assertRefused(t, status, m, http.StatusBadRequest, "invalid_request")
		if m["error_description"] == "unknown client_id" {
			t.Error("the client was looked up")
		}
	}
	if n := len(e.auditEntries(t, audit.ActionLoginFailed)); n != 0 {
		t.Errorf("%d login_failed entries: the password was checked", n)
	}
}

func TestJSONLoginIgnoresCodeWithoutSecondFactor(t *testing.T) {
	t.Run("user without TOTP", func(t *testing.T) {
		e := newTFEnv(t, true)
		status, m := e.jsonLogin(t, map[string]string{"otp": "123456"})
		assertSignedIn(t, status, m, "pwd")
	})
	t.Run("switch off", func(t *testing.T) {
		e := newTFEnv(t, false)
		e.enroll(t)
		status, m := e.jsonLogin(t, map[string]string{"otp": "123456"})
		assertSignedIn(t, status, m, "pwd")
	})
}

func TestJSONLoginRefusesCodeOfAnotherTenant(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)
	other := e.h.Store.ForTenant("tenant-b")
	twin, err := other.CreateUser(tfEmail, tfPassword, "Twin")
	if err != nil {
		t.Fatal(err)
	}
	secret, codes := enrollUser(t, other, twin.ID)

	for _, code := range []string{nextCode(secret), codes[0]} {
		status, m := e.jsonLogin(t, map[string]string{"otp": code})
		assertRefused(t, status, m, http.StatusUnauthorized, "invalid_otp")
		// Tenant A's attempt does not spend tenant B's code.
		if _, err := other.VerifySecondFactor(twin.ID, code); err != nil {
			t.Errorf("tenant B's own code: %v", err)
		}
	}
}
