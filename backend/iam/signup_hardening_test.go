package iam

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Hardening of the hosted sign-up (#516).

func mailsTo(mails []sentMail, to string) []sentMail {
	var out []sentMail
	for _, m := range mails {
		if strings.EqualFold(m.to, to) {
			out = append(out, m)
		}
	}
	return out
}

// An account under another capitalisation counts as known: the form sends
// the reset hint, no verify link, and stores no sign-up token.
func TestSignupFormKnownEmailIgnoresCase(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	upper := strings.ToUpper(recoveryUser[:1]) + recoveryUser[1:]

	status, _, body := postForm(t, env, "/register", signupForm("Wer", upper))
	if status != http.StatusOK || !strings.Contains(body, signupSentText) {
		t.Fatalf("status %d, body:\n%s", status, body)
	}
	got := mailsTo(mc.settled(), upper)
	if len(got) != 1 {
		t.Fatalf("%d mails, want 1", len(got))
	}
	if strings.Contains(got[0].body, "/verify-email/") {
		t.Error("known address in other case got a verify link")
	}
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM signup_tokens").Scan(&n)
	if n != 0 {
		t.Errorf("%d signup tokens stored, want 0", n)
	}
}

// The "already have an account" mail goes out at most once per window and
// address, whatever the spelling; the answers stay identical.
func TestSignupFormThrottlesKnownEmailMail(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	_, _, first := postForm(t, env, "/register", signupForm("Wer", recoveryUser))
	_, _, second := postForm(t, env, "/register", signupForm("Wer", strings.ToUpper(recoveryUser)))
	if first != second {
		t.Error("second answer differs from the first")
	}
	if got := mailsTo(mc.settled(), recoveryUser); len(got) != 1 {
		t.Fatalf("%d mails within the window, want 1", len(got))
	}

	// After the window the hint goes out again.
	old := time.Now().UTC().Add(-signupMailInterval - time.Minute)
	if _, err := env.store.db.Exec("UPDATE signup_notices SET sent_at = ?", old); err != nil {
		t.Fatal(err)
	}
	postForm(t, env, "/register", signupForm("Wer", recoveryUser))
	if got := mailsTo(mc.settled(), recoveryUser); len(got) != 2 {
		t.Errorf("%d mails after the window, want 2", len(got))
	}
}

// A sign-up in another case than an existing account must not create a
// second account when the link is used.
func TestVerifyEmailRefusesOtherCaseOfExistingAccount(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	if _, err := env.store.CreateUser(strings.ToUpper(newUser), "password9", "Other"); err != nil {
		t.Fatal(err)
	}
	resp := postNoRedirect(t, env, relPath(link), passwordForm("password1"))
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM users WHERE lower(email) = lower(?)", newUser).Scan(&n)
	if n != 1 {
		t.Errorf("%d accounts for the address, want 1", n)
	}
}

// The set-password page shows the name from the form; the owner can change it.
func TestVerifyEmailOwnerConfirmsName(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)

	status, body := getBody(t, env, relPath(link))
	if status != http.StatusOK || !strings.Contains(body, `name="name"`) || !strings.Contains(body, `value="Neu"`) {
		t.Fatalf("page lacks the editable name, status %d:\n%s", status, body)
	}

	form := passwordForm("password1")
	form.Set("name", "  Berta  ")
	resp := postNoRedirect(t, env, relPath(link), form)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d:\n%s", resp.StatusCode, readBody(t, resp))
	}
	u, err := env.store.GetUserByEmail(newUser)
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "Berta" {
		t.Errorf("name = %q, want Berta", u.Name)
	}
}

func TestVerifyEmailRejectsInvalidName(t *testing.T) {
	for _, name := range []string{"   ", strings.Repeat("x", 201)} {
		env, mc := newRecoveryEnv(t)
		link := startSignup(t, env, mc, url.Values{}, newUser)
		form := passwordForm("password1")
		form.Set("name", name)
		resp := postNoRedirect(t, env, relPath(link), form)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("name len %d: status = %d, want 400", len(name), resp.StatusCode)
		}
		if _, err := env.store.GetUserByEmail(newUser); err == nil {
			t.Errorf("name len %d: user created", len(name))
		}
		if status, _ := getBody(t, env, relPath(link)); status != http.StatusOK {
			t.Errorf("name len %d: token spent", len(name))
		}
	}
}

// The verify POST reads at most MaxFormBody, like the login form.
func TestVerifyEmailCapsFormBody(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	form := passwordForm("password1")
	form.Set("pad", strings.Repeat("a", MaxFormBody))
	resp := postNoRedirect(t, env, relPath(link), form)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", resp.StatusCode)
	}
	if body := readBody(t, resp); !strings.Contains(body, "<html") {
		t.Error("413 is not an HTML page")
	}
	if _, err := env.store.GetUserByEmail(newUser); err == nil {
		t.Error("user created from an oversized body")
	}
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusOK {
		t.Error("token spent by an oversized body")
	}
}
