package iam

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Hosted sign-up from the login page: the form takes name and email, the
// mail proves the address, the password is set behind the mail link, and the
// user lands back in the authorize flow with a code.

const (
	signupLinkText = "Konto erstellen"
	signupSentText = "Wir haben dir eine E-Mail geschickt."
	newUser        = "neu@example.com"
)

// signupLink returns the verify link of the single mail sent to to.
func signupLink(t *testing.T, mails []sentMail, to string) string {
	t.Helper()
	var hits []sentMail
	for _, m := range mails {
		if m.to == to {
			hits = append(hits, m)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%d mails to %s, want 1: %+v", len(hits), to, mails)
	}
	m := regexp.MustCompile(`<a href="([^"]*/verify-email/[^"]*)">`).FindStringSubmatch(hits[0].body)
	if m == nil {
		t.Fatalf("no verify link in mail:\n%s", hits[0].body)
	}
	return html.UnescapeString(m[1])
}

// relPath strips the test issuer from a mail link.
func relPath(link string) string { return strings.TrimPrefix(link, "http://test-issuer") }

func signupForm(name, email string) url.Values {
	return url.Values{"name": {name}, "email": {email}}
}

func passwordForm(pw string) url.Values {
	return url.Values{"password": {pw}, "confirm": {pw}}
}

// startSignup posts the sign-up form with the authorize query of form and
// returns the verify link mailed to email.
func startSignup(t *testing.T, env *testEnv, mc *mailCapture, form url.Values, email string) string {
	t.Helper()
	status, _, body := postForm(t, env, "/register?"+form.Encode(), signupForm("Neu", email))
	if status != http.StatusOK || !strings.Contains(body, signupSentText) {
		t.Fatalf("signup status = %d, body:\n%s", status, body)
	}
	return signupLink(t, mc.settled(), email)
}

// postNoRedirect posts form like the set-password page does: with the login
// CSRF token in cookie and field.
func postNoRedirect(t *testing.T, env *testEnv, path string, form url.Values) *http.Response {
	t.Helper()
	f := url.Values{loginCSRFField: {testLoginCSRF}}
	for k, v := range form {
		f[k] = v
	}
	return postRawNoRedirect(t, env, path, f, &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
}

func postRawNoRedirect(t *testing.T, env *testEnv, path string, form url.Values, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// --- Login page link ---

func TestLoginPageLinksToSignupWhenRegistrationOpen(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	_, body := getBody(t, env, "/authorize?"+form.Encode())
	assertAuthorizeQuery(t, linkHref(t, body, signupLinkText), "/register", form)
}

func TestLoginPageHidesSignupWhenRegistrationDisabled(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.Registration = denyRegistration{}
	form := authorizeFixture(t, env, "Affiliate Web")
	_, body := getBody(t, env, "/authorize?"+form.Encode())
	if strings.Contains(body, signupLinkText) || strings.Contains(body, "/register") {
		t.Errorf("login page links to sign-up although registration is off:\n%s", body)
	}
}

func TestFailedLoginKeepsSignupLink(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	_, _, body := postForm(t, env, "/authorize", withCreds(form, "nobody@example.com", "secret-pw"))
	href := linkHref(t, body, signupLinkText)
	assertAuthorizeQuery(t, href, "/register", form)
	if strings.Contains(href, "secret-pw") || strings.Contains(href, "nobody") {
		t.Errorf("credentials leaked into sign-up link: %q", href)
	}
}

// --- GET /register ---

func TestSignupPage(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	status, body := getBody(t, env, "/register?"+form.Encode())
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	for _, want := range []string{
		`lang="de"`,
		`name="viewport"`,
		`<h1>Konto erstellen</h1>`,
		`weiter zu Affiliate Web`,
		`id="name" name="name"`,
		`type="email" id="email" name="email"`,
		// No action: the form posts back to the page URL, query included.
		`<form method="POST">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, `type="password"`) {
		t.Error("sign-up form asks for a password before the email is verified")
	}
	assertLabelsBound(t, body)
	assertAuthorizeQuery(t, linkHref(t, body, "Anmelden"), "/authorize", form)
}

func TestSignupPageEscapesQuery(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	form.Set("state", `"><script>alert(1)</script>`)
	_, body := getBody(t, env, "/register?"+form.Encode())
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("state rendered unescaped")
	}
}

func TestSignupPageWithoutValidClientHasNoLoginLink(t *testing.T) {
	env := newHandlerEnv(t)
	status, body := getBody(t, env, "/register?client_id=nope&redirect_uri=http://evil/cb")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if strings.Contains(body, "evil") {
		t.Errorf("page vouches for an unregistered redirect_uri:\n%s", body)
	}
}

func TestSignupPageRegistrationDisabled(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.Registration = denyRegistration{}
	status, body := getBody(t, env, "/register")
	if status != http.StatusForbidden {
		t.Errorf("status = %d, want 403", status)
	}
	if strings.Contains(body, `<form`) {
		t.Error("form rendered although registration is off")
	}
	if !strings.Contains(body, "Registrierung nicht möglich") {
		t.Errorf("missing German notice:\n%s", body)
	}
}

func TestSignupPagePolicyErrorIs500(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.Registration = failingRegistration{}
	if status, _ := getBody(t, env, "/register"); status != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", status)
	}
}

// --- POST /register (form) ---

func TestSignupFormSendsVerifyMailWithQuery(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	status, ctype, body := postForm(t, env, "/register?"+form.Encode(), signupForm("Neu", newUser))
	if status != http.StatusOK || ctype != "text/html; charset=utf-8" {
		t.Fatalf("status = %d, Content-Type = %q", status, ctype)
	}
	if !strings.Contains(body, signupSentText) {
		t.Errorf("confirmation missing %q:\n%s", signupSentText, body)
	}
	mails := mc.settled()
	link := signupLink(t, mails, newUser)
	u, _ := url.Parse(link)
	token := strings.TrimPrefix(u.Path, "/verify-email/")
	if len(token) < 32 {
		t.Errorf("token %q too short", token)
	}
	assertAuthorizeQuery(t, link, "/verify-email/"+token, form)
	if mails[0].subject != "Bestätige deine E-Mail-Adresse" {
		t.Errorf("subject = %q", mails[0].subject)
	}
	if mails[0].tenantID != harnessTenantID {
		t.Errorf("tenant = %q, want %q", mails[0].tenantID, harnessTenantID)
	}
	if _, err := env.store.GetUserByEmail(newUser); err == nil {
		t.Error("user created before the email was verified")
	}
	// Only the hash is stored.
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM signup_tokens WHERE token_hash = ?", token).Scan(&n)
	if n != 0 {
		t.Error("raw token stored")
	}
}

func TestSignupFormWithoutValidClientMailsBareLink(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	q := url.Values{"client_id": {"nope"}, "redirect_uri": {"http://evil/cb"}}
	postForm(t, env, "/register?"+q.Encode(), signupForm("Neu", newUser))
	link := signupLink(t, mc.settled(), newUser)
	if strings.Contains(link, "?") {
		t.Errorf("link carries a query for an invalid client: %q", link)
	}
}

func TestSignupFormExistingEmailIsIndistinguishable(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	path := "/register?" + form.Encode()

	newStatus, newType, newBody := postForm(t, env, path, signupForm("Neu", newUser))
	start := time.Now()
	status, ctype, body := postForm(t, env, path, signupForm("Wer", recoveryUser))
	if elapsed := time.Since(start); elapsed < forgotPasswordMinDelay {
		t.Errorf("existing email answered in %v, want >= %v (timing pad)", elapsed, forgotPasswordMinDelay)
	}
	if status != newStatus || ctype != newType || body != newBody {
		t.Errorf("existing email response differs:\nnew      %d %q %q\nexisting %d %q %q", newStatus, newType, newBody, status, ctype, body)
	}

	var existing []sentMail
	for _, m := range mc.settled() {
		if m.to == recoveryUser {
			existing = append(existing, m)
		}
	}
	if len(existing) != 1 {
		t.Fatalf("%d mails to the existing user, want 1", len(existing))
	}
	if strings.Contains(existing[0].body, "/verify-email/") {
		t.Error("existing user got a verify link")
	}
	m := regexp.MustCompile(`<a href="([^"]*)">`).FindStringSubmatch(existing[0].body)
	if m == nil {
		t.Fatalf("no link in mail:\n%s", existing[0].body)
	}
	assertAuthorizeQuery(t, html.UnescapeString(m[1]), "/forgot-password", form)
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM signup_tokens WHERE email = ?", recoveryUser).Scan(&n)
	if n != 0 {
		t.Error("signup token created for an existing user")
	}
}

func TestSignupFormNewEmailIsPadded(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	start := time.Now()
	postForm(t, env, "/register", signupForm("Neu", newUser))
	if elapsed := time.Since(start); elapsed < forgotPasswordMinDelay {
		t.Errorf("answered in %v, want >= %v", elapsed, forgotPasswordMinDelay)
	}
}

func TestSignupFormThrottlesMailsPerEmail(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	postForm(t, env, "/register", signupForm("Neu", newUser))
	status, _, body := postForm(t, env, "/register", signupForm("Neu", newUser))
	if status != http.StatusOK || !strings.Contains(body, signupSentText) {
		t.Errorf("second post: status %d", status)
	}
	signupLink(t, mc.settled(), newUser) // fails unless exactly one mail
}

func TestSignupFormRejectsInvalidInput(t *testing.T) {
	cases := map[string]url.Values{
		"bad email":  signupForm("Neu", "not-an-email"),
		"long email": signupForm("Neu", strings.Repeat("a", 250)+"@example.com"),
		"no name":    signupForm("", newUser),
		"long name":  signupForm(strings.Repeat("n", 201), newUser),
	}
	for name, form := range cases {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			q := authorizeFixture(t, env, "Affiliate Web")
			status, _, body := postForm(t, env, "/register?"+q.Encode(), form)
			if status != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", status)
			}
			if !strings.Contains(body, `<p class="error">`) || !strings.Contains(body, `id="email"`) {
				t.Errorf("form not re-rendered with an error:\n%s", body)
			}
			if mails := mc.settled(); len(mails) != 0 {
				t.Errorf("%d mails sent for invalid input", len(mails))
			}
		})
	}
}

func TestSignupFormKeepsTypedValuesOnError(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	_, _, body := postForm(t, env, "/register", signupForm(`<b>Jana</b>`, "not-an-email"))
	if !strings.Contains(body, `value="&lt;b&gt;Jana&lt;/b&gt;"`) {
		t.Errorf("typed name not kept or not escaped:\n%s", body)
	}
	if !strings.Contains(body, `value="not-an-email"`) {
		t.Errorf("typed email not kept:\n%s", body)
	}
}

func TestSignupFormRegistrationDisabled(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	env.h.Registration = denyRegistration{}
	status, _, _ := postForm(t, env, "/register", signupForm("Neu", newUser))
	if status != http.StatusForbidden {
		t.Errorf("status = %d, want 403", status)
	}
	if mails := mc.settled(); len(mails) != 0 {
		t.Errorf("%d mails sent although registration is off", len(mails))
	}
}

func TestSignupFormWithoutMailerStillConfirms(t *testing.T) {
	env := newHandlerEnv(t)
	status, _, body := postForm(t, env, "/register", signupForm("Neu", newUser))
	if status != http.StatusOK || !strings.Contains(body, signupSentText) {
		t.Errorf("status = %d, body:\n%s", status, body)
	}
}

// The JSON API keeps its contract: immediate account, 201.
func TestRegisterJSONUnchanged(t *testing.T) {
	env := newHandlerEnv(t)
	resp := postJSON(t, env, "/register", `{"email":"api@example.com","password":"password1","name":"Api"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d, want 201", resp.StatusCode)
	}
}

// --- GET /verify-email/{token} ---

func TestVerifyEmailPage(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	link := startSignup(t, env, mc, form, newUser)

	resp := doReq(t, env, "GET", relPath(link), "", "")
	defer resp.Body.Close()
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	for _, want := range []string{`<h1>Passwort festlegen</h1>`, newUser, `autocomplete="new-password"`, `Konto erstellen</button>`, `name="csrf_token"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// GET must not consume the token: mail scanners prefetch links.
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusOK {
		t.Errorf("second GET status = %d, want 200", status)
	}
}

func TestVerifyEmailPageInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)
	status, body := getBody(t, env, "/verify-email/nope")
	if status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", status)
	}
	if !strings.Contains(body, "Ungültiger oder abgelaufener Bestätigungslink") {
		t.Errorf("missing German notice:\n%s", body)
	}
}

func TestVerifyEmailExpiredToken(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	env.store.db.Exec("UPDATE signup_tokens SET expires_at = ?", time.Now().UTC().Add(-time.Minute))
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusNotFound {
		t.Errorf("GET status = %d, want 404", status)
	}
	if resp := postNoRedirect(t, env, relPath(link), passwordForm("password1")); resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST status = %d, want 404", resp.StatusCode)
	}
	if _, err := env.store.GetUserByEmail(newUser); err == nil {
		t.Error("expired token created a user")
	}
}

func TestVerifyEmailTokenOfOtherTenant(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	env.store.db.Exec("UPDATE signup_tokens SET tenant_id = 'other'")
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", status)
	}
}

// --- POST /verify-email/{token} ---

func TestVerifyEmailCreatesUserAndRedirectsWithCode(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	link := startSignup(t, env, mc, form, newUser)

	resp := postNoRedirect(t, env, relPath(link), passwordForm("password1"))
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302; body:\n%s", resp.StatusCode, readBody(t, resp))
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Scheme+"://"+loc.Host+loc.Path != "http://localhost/cb" {
		t.Errorf("redirect to %q, want the client's redirect_uri", loc)
	}
	if loc.Query().Get("code") == "" || loc.Query().Get("state") != form.Get("state") {
		t.Errorf("redirect query = %q, want code and state", loc.RawQuery)
	}
	var session bool
	for _, c := range resp.Cookies() {
		session = session || c.Name == SessionCookie && c.Value != ""
	}
	if !session {
		t.Error("no SSO session cookie set")
	}

	u, err := env.store.GetUserByEmail(newUser)
	if err != nil {
		t.Fatalf("user not created: %v", err)
	}
	if !u.EmailVerified || u.Name != "Neu" || u.Role != "user" {
		t.Errorf("user = %+v, want verified role user named Neu", u)
	}
	if _, err := env.store.AuthenticateUser(newUser, "password1"); err != nil {
		t.Errorf("password not set: %v", err)
	}

	// One use only.
	if again := postNoRedirect(t, env, relPath(link), passwordForm("password2")); again.StatusCode != http.StatusNotFound {
		t.Errorf("reused token status = %d, want 404", again.StatusCode)
	}
}

func TestVerifyEmailWithoutValidQueryShowsSuccessPage(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	resp := postNoRedirect(t, env, relPath(link), passwordForm("password1"))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Konto erstellt") {
		t.Errorf("status = %d, body:\n%s", resp.StatusCode, body)
	}
	if _, err := env.store.GetUserByEmail(newUser); err != nil {
		t.Errorf("user not created: %v", err)
	}
}

func TestVerifyEmailTamperedRedirectURIIsNotFollowed(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	form := authorizeFixture(t, env, "Affiliate Web")
	link := startSignup(t, env, mc, form, newUser)
	u, _ := url.Parse(link)
	q := u.Query()
	q.Set("redirect_uri", "http://evil/cb")
	resp := postNoRedirect(t, env, u.Path+"?"+q.Encode(), passwordForm("password1"))
	if resp.StatusCode == http.StatusFound || strings.Contains(resp.Header.Get("Location"), "evil") {
		t.Errorf("redirected to a tampered redirect_uri: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestVerifyEmailPasswordMismatchKeepsToken(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	resp := postNoRedirect(t, env, relPath(link), url.Values{"password": {"password1"}, "confirm": {"password2"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusOK {
		t.Errorf("token gone after a failed attempt: %d", status)
	}
}

func TestVerifyEmailShortPassword(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	if resp := postNoRedirect(t, env, relPath(link), passwordForm("short")); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestVerifyEmailRegistrationDisabledMeanwhile(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	env.h.Registration = denyRegistration{}
	if status, _ := getBody(t, env, relPath(link)); status != http.StatusForbidden {
		t.Errorf("GET status = %d, want 403", status)
	}
	if resp := postNoRedirect(t, env, relPath(link), passwordForm("password1")); resp.StatusCode != http.StatusForbidden {
		t.Errorf("POST status = %d, want 403", resp.StatusCode)
	}
	if _, err := env.store.GetUserByEmail(newUser); err == nil {
		t.Error("user created although registration is off")
	}
}

// Two pending sign-ups for one address: the first completed one wins, the
// other link is dead afterwards.
func TestVerifyEmailAccountCreatedMeanwhile(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	if _, err := env.store.CreateUser(newUser, "password9", "Other"); err != nil {
		t.Fatal(err)
	}
	resp := postNoRedirect(t, env, relPath(link), passwordForm("password1"))
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
	if _, err := env.store.AuthenticateUser(newUser, "password1"); err == nil {
		t.Error("existing account's password overwritten")
	}
	// The link is spent: the address has an account now.
	u, _ := url.Parse(link)
	if _, _, err := env.store.GetSignupToken(strings.TrimPrefix(u.Path, "/verify-email/")); err == nil {
		t.Error("token still valid after the duplicate")
	}
}

// Login CSRF (#352): another site must not post its own sign-up token from
// the victim's browser and sign it in to the attacker's account.
func TestVerifyEmailRequiresLoginCSRF(t *testing.T) {
	good := &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF}
	cases := map[string]struct {
		field   string
		cookies []*http.Cookie
	}{
		"no token":    {"", nil},
		"no cookie":   {testLoginCSRF, nil},
		"wrong field": {"forged", []*http.Cookie{good}},
		"cookie only": {"", []*http.Cookie{good}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			form := authorizeFixture(t, env, "Affiliate Web")
			link := startSignup(t, env, mc, form, newUser)
			f := passwordForm("password1")
			if c.field != "" {
				f.Set(loginCSRFField, c.field)
			}
			resp := postRawNoRedirect(t, env, relPath(link), f, c.cookies...)
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("status = %d, want 403", resp.StatusCode)
			}
			for _, ck := range resp.Cookies() {
				if ck.Name == SessionCookie && ck.Value != "" {
					t.Error("session started without the CSRF token")
				}
			}
			if _, err := env.store.GetUserByEmail(newUser); err == nil {
				t.Error("user created without the CSRF token")
			}
			if status, _ := getBody(t, env, relPath(link)); status != http.StatusOK {
				t.Errorf("token spent by a rejected post: %d", status)
			}
		})
	}
}

func TestVerifyEmailRejectsCrossSitePost(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, url.Values{}, newUser)
	f := passwordForm("password1")
	f.Set(loginCSRFField, testLoginCSRF)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+relPath(link), strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
}

// One mailbox, many spellings: the throttle and the token cleanup ignore case.
func TestSignupThrottleIgnoresCase(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	postForm(t, env, "/register", signupForm("Neu", newUser))
	postForm(t, env, "/register", signupForm("Neu", strings.ToUpper(newUser)))
	if n := len(mc.settled()); n != 1 {
		t.Errorf("%d mails, want 1", n)
	}
}

func TestConsumeSignupTokenDropsOtherSpellings(t *testing.T) {
	env := newHandlerEnv(t)
	a, _ := env.store.CreateSignupToken(newUser, "A")
	b, _ := env.store.CreateSignupToken(strings.ToUpper(newUser), "B")
	if _, err := env.store.ConsumeSignupToken(a, "password1", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.store.GetSignupToken(b); err == nil {
		t.Error("token of another spelling still valid")
	}
}

func TestConsumeSignupTokenDropsOtherPendingTokens(t *testing.T) {
	env := newHandlerEnv(t)
	a, err := env.store.CreateSignupToken(newUser, "A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := env.store.CreateSignupToken(newUser, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ConsumeSignupToken(a, "password1", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.store.GetSignupToken(b); err == nil {
		t.Error("second pending token still valid after the account exists")
	}
}

func TestVerifyEmailEmptyToken(t *testing.T) {
	env := newHandlerEnv(t)
	if status, _ := getBody(t, env, "/verify-email/"); status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", status)
	}
}

func TestVerifyEmailRejectsOtherMethods(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "PUT", "/verify-email/x", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
}
