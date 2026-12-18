package iam

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A login form is a few hundred bytes. A body over MaxFormBody is rejected
// with 413 before any password check, even with valid credentials up front.
func TestAuthorizePOSTOversizedBodyRejected(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")
	env.store.CreateUser("big@example.com", "secret12", "Big")
	body := withCreds(form, "big@example.com", "secret12").Encode() + "&pad="
	body += strings.Repeat("a", MaxFormBody+1-len(body))

	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := httpClient.Post(env.srv.URL+"/authorize", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("oversized body was authenticated and redirected to %s", loc)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want the German HTML page", ct)
	}
}

func TestAuthorizePOSTOversizedBodyBrowserGetsGermanPage(t *testing.T) {
	env := newHandlerEnv(t)
	form := withCreds(authorizeFixture(t, env, "App"), "x@example.com", "wrong-password")
	form.Set("pad", strings.Repeat("a", 65<<10))

	status, ctype, body := postForm(t, env, "/authorize", form)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", status)
	}
	if ctype != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ctype)
	}
	for _, want := range []string{"Anmeldung nicht möglich", "zu groß", `name="viewport"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, loginErrorText) {
		t.Error("oversized body reached the password check")
	}
}

// The cap is inclusive: a body of exactly MaxFormBody bytes still logs in.
func TestAuthorizePOSTBodyAtCapStillLogsIn(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")
	env.store.CreateUser("edge@example.com", "secret12", "Edge")
	form.Set(loginCSRFField, testLoginCSRF)
	body := withCreds(form, "edge@example.com", "secret12").Encode() + "&pad="
	body += strings.Repeat("a", MaxFormBody-len(body))

	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/authorize", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("code") == "" {
		t.Errorf("redirect missing code: %s", loc)
	}
}
