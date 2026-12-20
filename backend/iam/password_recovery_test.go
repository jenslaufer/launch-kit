package iam

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Self-service password recovery from the hosted login (#340).

const (
	forgotLinkText   = "Passwort vergessen?"
	forgotSentText   = "Falls ein Konto existiert, ist eine E-Mail unterwegs."
	backToLoginText  = "Zurück zur Anmeldung"
	recoveryUser     = "user@example.com"
	recoveryPassword = "oldpass12"
)

// mailCapture records reset mails sent by the handler's async mailer.
type mailCapture struct {
	mu    sync.Mutex
	mails []sentMail
}

type sentMail struct{ tenantID, to, subject, body string }

func (c *mailCapture) send(tenantID, to, subject, body string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mails = append(c.mails, sentMail{tenantID, to, subject, body})
	return nil
}

// settled waits for async sends to land, then returns all mails.
func (c *mailCapture) settled() []sentMail {
	time.Sleep(100 * time.Millisecond)
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]sentMail(nil), c.mails...)
}

func newRecoveryEnv(t *testing.T) (*testEnv, *mailCapture) {
	t.Helper()
	env := newHandlerEnv(t)
	mc := &mailCapture{}
	env.h.Mailer = mc.send
	if _, err := env.store.CreateUser(recoveryUser, recoveryPassword, "User"); err != nil {
		t.Fatal(err)
	}
	return env, mc
}

// linkHref returns the unescaped href of the first <a> whose text is text.
func linkHref(t *testing.T, body, text string) string {
	t.Helper()
	m := regexp.MustCompile(`<a [^>]*href="([^"]*)"[^>]*>` + regexp.QuoteMeta(text) + `</a>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no link %q in body:\n%s", text, body)
	}
	return html.UnescapeString(m[1])
}

// assertAuthorizeQuery fails unless rawURL has path wantPath and carries
// exactly the authorize params of want.
func assertAuthorizeQuery(t *testing.T, rawURL, wantPath string, want url.Values) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	if u.Path != wantPath {
		t.Errorf("path = %q, want %q", u.Path, wantPath)
	}
	got := u.Query()
	for _, k := range authorizeParams {
		if got.Get(k) != want.Get(k) {
			t.Errorf("%s = %q, want %q", k, got.Get(k), want.Get(k))
		}
	}
	for k := range got {
		if want.Get(k) == "" {
			t.Errorf("unexpected param %q in %q", k, rawURL)
		}
	}
}

// postRaw posts body with the given Content-Type and Accept and returns the response.
func postRaw(t *testing.T, env *testEnv, path, ctype, accept, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// --- Login page links ---

func TestAuthorizePageLinksToForgotPassword(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	_, body := getBody(t, env, "/authorize?"+form.Encode())
	assertAuthorizeQuery(t, linkHref(t, body, forgotLinkText), "/forgot-password", form)
}

// GET /authorize renders no form without a valid query (#352), so the bare
// link is only reachable through withAuthorizeQuery itself.
func TestForgotLinkWithoutQuery(t *testing.T) {
	if got := withAuthorizeQuery("http://test-issuer/forgot-password", url.Values{"email": {"x"}}); got != "http://test-issuer/forgot-password" {
		t.Errorf("href = %q, want bare forgot-password URL", got)
	}
}

func TestAuthorizePageForgotLinkEscapesQuery(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	form.Set("state", `"><script>alert(1)</script>`)
	_, body := getBody(t, env, "/authorize?"+form.Encode())
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("state rendered unescaped")
	}
	href := regexp.MustCompile(`href="([^"]*)"[^>]*>` + regexp.QuoteMeta(forgotLinkText)).FindStringSubmatch(body)[1]
	if strings.Contains(href, "&state") || strings.Contains(href, `"`) {
		t.Errorf("href not HTML-escaped: %q", href)
	}
	assertAuthorizeQuery(t, linkHref(t, body, forgotLinkText), "/forgot-password", form)
}

func TestFailedLoginErrorLinksToForgotPassword(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	status, _, body := postForm(t, env, "/authorize", withCreds(form, "nobody@example.com", "secret-pw"))
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
	m := regexp.MustCompile(`<p class="error">[^<]*<a href="([^"]*)">` + regexp.QuoteMeta(forgotLinkText) + `</a>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("error message lacks the forgot-password link:\n%s", body)
	}
	href := html.UnescapeString(m[1])
	assertAuthorizeQuery(t, href, "/forgot-password", form)
	// The re-render reads the whole form; credentials must never reach the link.
	if strings.Contains(href, "secret-pw") || strings.Contains(href, "nobody") {
		t.Errorf("credentials leaked into link: %q", href)
	}
}

// --- GET /forgot-password ---

func TestForgotPasswordPage(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/forgot-password?client_id=app&state=a%26b", "", "")
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	for _, want := range []string{
		`name="viewport"`,
		`lang="de"`,
		`<h1>Passwort vergessen</h1>`,
		`type="email" id="email" name="email"`,
		`autocomplete="username"`,
		// No action: the browser posts back to the page URL, query included.
		`<form method="POST">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	assertLabelsBound(t, body)
}

func TestForgotPasswordRejectsOtherMethods(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "PUT", "/forgot-password", "", `{"email":"x@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT status = %d, want 405", resp.StatusCode)
	}
}

// --- POST /forgot-password (form) ---

func TestForgotPasswordFormExistingEmailSendsMailWithQuery(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")

	status, ctype, body := postForm(t, env, "/forgot-password?"+form.Encode(), url.Values{"email": {recoveryUser}})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if ctype != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ctype)
	}
	for _, want := range []string{`lang="de"`, `name="viewport"`, forgotSentText} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation missing %q", want)
		}
	}

	mails := mc.settled()
	if len(mails) != 1 {
		t.Fatalf("mailer called %d times, want 1", len(mails))
	}
	if mails[0].to != recoveryUser {
		t.Errorf("mail to %q, want %q", mails[0].to, recoveryUser)
	}
	m := regexp.MustCompile(`<a href="([^"]*)">`).FindStringSubmatch(mails[0].body)
	if m == nil {
		t.Fatalf("no link in mail:\n%s", mails[0].body)
	}
	link := html.UnescapeString(m[1])
	token := strings.TrimPrefix(strings.SplitN(link, "?", 2)[0], "http://test-issuer/reset-password/")
	assertAuthorizeQuery(t, link, "/reset-password/"+token, form)
}

func TestForgotPasswordFormUnknownEmailIsIndistinguishable(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	path := "/forgot-password?" + form.Encode()

	knownStatus, knownType, knownBody := postForm(t, env, path, url.Values{"email": {recoveryUser}})
	_ = mc.settled()
	mc.mu.Lock()
	mc.mails = nil
	mc.mu.Unlock()

	start := time.Now()
	status, ctype, body := postForm(t, env, path, url.Values{"email": {"nobody@example.com"}})
	if elapsed := time.Since(start); elapsed < forgotPasswordMinDelay {
		t.Errorf("unknown email answered in %v, want >= %v (timing pad)", elapsed, forgotPasswordMinDelay)
	}
	if status != knownStatus || ctype != knownType || body != knownBody {
		t.Errorf("unknown email response differs:\nknown   %d %q %q\nunknown %d %q %q", knownStatus, knownType, knownBody, status, ctype, body)
	}
	if mails := mc.settled(); len(mails) != 0 {
		t.Errorf("mailer called %d times for unknown email, want 0", len(mails))
	}
}

func TestForgotPasswordFormExistingEmailIsPadded(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	start := time.Now()
	postForm(t, env, "/forgot-password", url.Values{"email": {recoveryUser}})
	if elapsed := time.Since(start); elapsed < forgotPasswordMinDelay {
		t.Errorf("existing email answered in %v, want >= %v", elapsed, forgotPasswordMinDelay)
	}
}

// Empty, malformed or JSON-shaped form bodies carry no email: the user still
// sees the neutral confirmation, and no mail goes out.
func TestForgotPasswordFormWithoutEmailSendsNothing(t *testing.T) {
	cases := map[string]string{
		"empty":           "",
		"blank email":     "email=",
		"malformed":       "email=" + recoveryUser + "&x=%zz",
		"json under form": `{"email":"` + recoveryUser + `"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			resp, body := postRaw(t, env, "/forgot-password", "application/x-www-form-urlencoded", "", raw)
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, forgotSentText) {
				t.Errorf("got %d %q, want 200 confirmation", resp.StatusCode, body)
			}
			if mails := mc.settled(); len(mails) != 0 {
				t.Errorf("mailer called %d times, want 0", len(mails))
			}
		})
	}
}

// The form reads the email from the body only, first value wins — the same
// rule the rate limiter's account key uses.
func TestForgotPasswordFormFirstEmailWinsAndIgnoresQuery(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	postRaw(t, env, "/forgot-password?email="+url.QueryEscape(recoveryUser), "application/x-www-form-urlencoded", "", "email=")
	if mails := mc.settled(); len(mails) != 0 {
		t.Errorf("query email triggered %d mails, want 0", len(mails))
	}
	postRaw(t, env, "/forgot-password", "application/x-www-form-urlencoded", "", "email="+url.QueryEscape(recoveryUser)+"&email=other@example.com")
	mails := mc.settled()
	if len(mails) != 1 || mails[0].to != recoveryUser {
		t.Errorf("mails = %+v, want one to %s", mails, recoveryUser)
	}
}

// --- POST /forgot-password (JSON) keeps today's API ---

func TestForgotPasswordJSONUnchanged(t *testing.T) {
	for _, accept := range []string{"", "application/json", "text/html"} {
		t.Run("accept="+accept, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			resp, body := postRaw(t, env, "/forgot-password", "application/json", accept, `{"email":"`+recoveryUser+`"}`)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d, want 200", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			if body != "{\"status\":\"ok\"}\n" {
				t.Errorf("body = %q, want {\"status\":\"ok\"}", body)
			}
			if mails := mc.settled(); len(mails) != 1 {
				t.Errorf("mailer called %d times, want 1", len(mails))
			}
		})
	}
}

// API clients that never sent a Content-Type still get JSON.
func TestForgotPasswordJSONWithoutContentType(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	resp, body := postRaw(t, env, "/forgot-password", "", "", `{"email":"`+recoveryUser+`"}`)
	if resp.StatusCode != http.StatusOK || body != "{\"status\":\"ok\"}\n" {
		t.Errorf("got %d %q, want 200 JSON ok", resp.StatusCode, body)
	}
	if mails := mc.settled(); len(mails) != 1 {
		t.Errorf("mailer called %d times, want 1", len(mails))
	}
}

func TestForgotPasswordJSONMailHasNoQueryWithoutAuthorizeParams(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	postJSON(t, env, "/forgot-password", `{"email":"`+recoveryUser+`"}`).Body.Close()
	mails := mc.settled()
	if len(mails) != 1 {
		t.Fatalf("mailer called %d times, want 1", len(mails))
	}
	if strings.Contains(mails[0].body, "?") {
		t.Errorf("reset link carries a query without authorize params: %s", mails[0].body)
	}
}

// --- Reset success page: return link ---

// resetPath creates a reset token for recoveryUser and returns the reset URL
// path with query q appended.
func resetPath(t *testing.T, env *testEnv, q url.Values) string {
	t.Helper()
	token, err := env.store.CreateResetToken(recoveryUser)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) == 0 {
		return "/reset-password/" + token
	}
	return "/reset-password/" + token + "?" + q.Encode()
}

var newPassword = url.Values{"password": {"newpass12"}, "confirm": {"newpass12"}}

func TestResetSuccessLinksBackToAppLogin(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")

	status, _, body := postForm(t, env, resetPath(t, env, form), newPassword)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200:\n%s", status, body)
	}
	assertAuthorizeQuery(t, linkHref(t, body, backToLoginText), "/authorize", form)

	// The new password signs in through that link's form.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := postLogin(noFollow, env.srv.URL+"/authorize", withCreds(form, recoveryUser, "newpass12"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("sign-in with new password: status = %d, want 302", resp.StatusCode)
	}
}

func TestResetSuccessEscapesReturnLink(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	form.Set("state", `"><script>alert(1)</script>`)

	_, _, body := postForm(t, env, resetPath(t, env, form), newPassword)
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("state rendered unescaped")
	}
	assertAuthorizeQuery(t, linkHref(t, body, backToLoginText), "/authorize", form)
}

func TestResetSuccessWithoutValidClientHasNoAppLink(t *testing.T) {
	cases := map[string]func(*testing.T, *testEnv, url.Values){
		"no query":              func(_ *testing.T, _ *testEnv, q url.Values) { q.Del("client_id"); q.Del("redirect_uri") },
		"unknown client":        func(_ *testing.T, _ *testEnv, q url.Values) { q.Set("client_id", "no-such-client") },
		"unregistered redirect": func(_ *testing.T, _ *testEnv, q url.Values) { q.Set("redirect_uri", "https://evil.example/cb") },
		"javascript redirect":   func(_ *testing.T, _ *testEnv, q url.Values) { q.Set("redirect_uri", "javascript:alert(1)") },
		"missing redirect_uri":  func(_ *testing.T, _ *testEnv, q url.Values) { q.Del("redirect_uri") },
		"redirect of other client": func(t *testing.T, env *testEnv, q url.Values) {
			if _, _, err := env.store.CreateClient("Other", []string{"https://other.example/cb"}); err != nil {
				t.Fatal(err)
			}
			q.Set("redirect_uri", "https://other.example/cb")
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			env, _ := newRecoveryEnv(t)
			form := authorizeFixture(t, env, "Kanban")
			mutate(t, env, form)
			status, _, body := postForm(t, env, resetPath(t, env, form), newPassword)
			if status != http.StatusOK || !strings.Contains(body, "<h1>Passwort zurückgesetzt</h1>") {
				t.Fatalf("got %d, want success page:\n%s", status, body)
			}
			if strings.Contains(body, backToLoginText) || strings.Contains(body, "/authorize") {
				t.Errorf("success page links to the app:\n%s", body)
			}
			if strings.Contains(body, "javascript:") || strings.Contains(body, "evil.example") || strings.Contains(body, "other.example") {
				t.Errorf("untrusted redirect_uri rendered:\n%s", body)
			}
		})
	}
}

// The reset form posts back to its own URL; a failed attempt's retry link
// must keep the authorize query so the return link survives a typo.
func TestResetRetryLinkKeepsAuthorizeQuery(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	path := resetPath(t, env, form)

	status, _, body := postForm(t, env, path, url.Values{"password": {"newpass12"}, "confirm": {"different"}})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", status)
	}
	token := strings.TrimPrefix(strings.SplitN(path, "?", 2)[0], "/reset-password/")
	assertAuthorizeQuery(t, linkHref(t, body, "Erneut versuchen"), "/reset-password/"+token, form)
}

// The reset form renders without an action, so it posts to the mail link URL
// and keeps its query.
func TestResetFormPostsBackToItsURL(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	_, body := getBody(t, env, resetPath(t, env, form))
	if !strings.Contains(body, `<form method="POST">`) {
		t.Errorf("reset form should post back to its own URL:\n%s", body)
	}
}

// --- QG hardening ---

// mailLink returns the unescaped href of the reset link in a mail body.
func mailLink(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`<a href="([^"]*)">`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no link in mail:\n%s", body)
	}
	return html.UnescapeString(m[1])
}

// A malformed URL query (e.g. ";") must not block the mail: the form reads
// the body only, like the rate limiter does.
func TestForgotPasswordFormIgnoresMalformedQuery(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	resp, _ := postRaw(t, env, "/forgot-password?state=a;b", "application/x-www-form-urlencoded", "", "email="+url.QueryEscape(recoveryUser))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if mails := mc.settled(); len(mails) != 1 {
		t.Fatalf("mailer called %d times, want 1", len(mails))
	}
}

// The mail carries the authorize query only for a valid client and
// registered redirect_uri, so nobody can inject text into a trusted mail.
func TestForgotPasswordMailDropsQueryOfInvalidClient(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	q := url.Values{"client_id": {"no-such-client"}, "redirect_uri": {"https://evil.example/cb"}, "state": {"Ihr Konto wurde gesperrt"}}
	postForm(t, env, "/forgot-password?"+q.Encode(), url.Values{"email": {recoveryUser}})
	mails := mc.settled()
	if len(mails) != 1 {
		t.Fatalf("mailer called %d times, want 1", len(mails))
	}
	if link := mailLink(t, mails[0].body); strings.Contains(link, "?") {
		t.Errorf("mail link carries the query of an invalid client: %s", link)
	}
	if strings.Contains(mails[0].body, "gesperrt") {
		t.Error("attacker-chosen state text reached the mail")
	}
}

// The visible link text is fixed; the raw URL (with its query) is not shown.
func TestForgotPasswordMailUsesFixedLinkText(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	postForm(t, env, "/forgot-password?"+form.Encode(), url.Values{"email": {recoveryUser}})
	mails := mc.settled()
	if len(mails) != 1 {
		t.Fatalf("mailer called %d times, want 1", len(mails))
	}
	if !regexp.MustCompile(`<a href="[^"]*">Passwort zurücksetzen</a>`).MatchString(mails[0].body) {
		t.Errorf("mail link text is not the fixed text:\n%s", mails[0].body)
	}
}

// The reset form URL holds the token: keep it out of caches and Referer.
func TestResetPasswordPageIsNotCachedOrReferred(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	token, err := env.store.CreateResetToken(recoveryUser)
	if err != nil {
		t.Fatal(err)
	}
	resp := doReq(t, env, "GET", "/reset-password/"+token, "", "")
	defer resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	// A meta tag, not a header: the production proxy sets Referrer-Policy
	// for every response and would override a handler header.
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), `<meta name="referrer" content="no-referrer">`) {
		t.Error("reset page lacks the no-referrer meta tag")
	}
}
