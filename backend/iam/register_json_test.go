package iam

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// JSON POST /register runs the hosted sign-up: it mails a verify link and
// answers 202. The account exists only after the link is used, and the answer
// never tells whether the address already has an account.

const registerAccepted = `{"status":"verification_sent"}`

func registerJSON(t *testing.T, env *testEnv, body string) (int, string) {
	t.Helper()
	resp := postJSON(t, env, "/register", body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func TestRegisterJSONSendsVerifyMailAndCreatesNoUser(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	status, body := registerJSON(t, env, `{"email":"neu@example.com","password":"secret12","name":"Neu"}`)
	if status != http.StatusAccepted || body != registerAccepted {
		t.Fatalf("got %d %s, want 202 %s", status, body, registerAccepted)
	}
	if _, err := env.store.GetUserByEmail(newUser); err == nil {
		t.Fatal("user created before the address was verified")
	}

	link := signupLink(t, mc.settled(), newUser)
	resp := postNoRedirect(t, env, relPath(link), passwordForm("password1"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify status = %d, body:\n%s", resp.StatusCode, readBody(t, resp))
	}
	u, err := env.store.GetUserByEmail(newUser)
	if err != nil {
		t.Fatalf("user not created by the verify link: %v", err)
	}
	if !u.EmailVerified || u.Name != "Neu" {
		t.Errorf("user = %+v, want verified and named Neu", u)
	}
}

func TestRegisterJSONExistingEmailIsIndistinguishable(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	newStatus, newBody := registerJSON(t, env, `{"email":"neu@example.com","password":"secret12","name":"Neu"}`)
	start := time.Now()
	// Other capitalisation: the duplicate check ignores case.
	status, body := registerJSON(t, env, `{"email":"`+strings.ToUpper(recoveryUser)+`","password":"secret12","name":"Wer"}`)
	if elapsed := time.Since(start); elapsed < forgotPasswordMinDelay {
		t.Errorf("existing email answered in %v, want >= %v (timing pad)", elapsed, forgotPasswordMinDelay)
	}
	if status != newStatus || body != newBody {
		t.Errorf("existing email answer differs: new %d %s, existing %d %s", newStatus, newBody, status, body)
	}

	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM users WHERE lower(email) = lower(?)", recoveryUser).Scan(&n)
	if n != 1 {
		t.Errorf("%d accounts for the existing address, want 1", n)
	}
	var notices []sentMail
	for _, m := range mc.settled() {
		if strings.EqualFold(m.to, recoveryUser) {
			notices = append(notices, m)
		}
	}
	if len(notices) != 1 || strings.Contains(notices[0].body, "/verify-email/") {
		t.Errorf("existing user mails = %+v, want one notice without verify link", notices)
	}
}

func TestRegisterJSONThrottlesMailsPerEmail(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	body := `{"email":"neu@example.com","password":"secret12","name":"Neu"}`
	registerJSON(t, env, body)
	if status, _ := registerJSON(t, env, body); status != http.StatusAccepted {
		t.Errorf("second register status = %d, want 202", status)
	}
	signupLink(t, mc.settled(), newUser) // fails unless exactly one mail
}

// The JSON flow and the hosted form share one throttle.
func TestRegisterJSONSharesThrottleWithHostedForm(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	postForm(t, env, "/register", signupForm("Neu", newUser))
	registerJSON(t, env, `{"email":"neu@example.com","password":"secret12","name":"Neu"}`)
	signupLink(t, mc.settled(), newUser)
}

// A client may omit the password: it is set behind the mail link.
func TestRegisterJSONWithoutPassword(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	status, body := registerJSON(t, env, `{"email":"neu@example.com","name":"Neu"}`)
	if status != http.StatusAccepted || body != registerAccepted {
		t.Fatalf("got %d %s, want 202", status, body)
	}
	signupLink(t, mc.settled(), newUser)
}

func TestRegisterJSONRejectsInvalidInput(t *testing.T) {
	cases := map[string]string{
		"bad email":      `{"email":"bad","password":"secret12","name":"N"}`,
		"long email":     `{"email":"` + strings.Repeat("a", 250) + `@example.com","password":"secret12","name":"N"}`,
		"short password": `{"email":"neu@example.com","password":"abc","name":"N"}`,
		"long password":  `{"email":"neu@example.com","password":"` + strings.Repeat("p", 73) + `","name":"N"}`,
		"no name":        `{"email":"neu@example.com","password":"secret12"}`,
		"blank name":     `{"email":"neu@example.com","password":"secret12","name":"   "}`,
		"long name":      `{"email":"neu@example.com","password":"secret12","name":"` + strings.Repeat("n", 201) + `"}`,
		"unknown client": `{"email":"neu@example.com","password":"secret12","name":"N","client_id":"nope"}`,
		"invalid JSON":   `{`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			if status, _ := registerJSON(t, env, body); status != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", status)
			}
			if mails := mc.settled(); len(mails) != 0 {
				t.Errorf("%d mails sent for invalid input", len(mails))
			}
		})
	}
}

func TestRegisterJSONRegistrationDisabled(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	env.h.Registration = denyRegistration{}
	if status, _ := registerJSON(t, env, `{"email":"neu@example.com","password":"secret12","name":"Neu"}`); status != http.StatusForbidden {
		t.Errorf("status = %d, want 403", status)
	}
	if mails := mc.settled(); len(mails) != 0 {
		t.Errorf("%d mails sent although registration is off", len(mails))
	}
}

func TestRegisterJSONKnownClientIsAccepted(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	status, _ := registerJSON(t, env, `{"email":"neu@example.com","password":"secret12","name":"Neu","client_id":"`+form.Get("client_id")+`"}`)
	if status != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", status)
	}
	signupLink(t, mc.settled(), newUser)
}
