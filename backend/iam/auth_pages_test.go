package iam

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// getBody performs a GET and returns the response body as a string.
func getBody(t *testing.T, env *testEnv, path string) (int, string) {
	t.Helper()
	resp := doReq(t, env, "GET", path, "", "")
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// appQuery seeds client "app" without a name (neutral heading) and returns a
// valid authorize query for it: GET /authorize renders the form only for a
// valid request (#352).
func appQuery(t *testing.T, env *testEnv) url.Values {
	t.Helper()
	if err := env.store.CreateClientWithID(&Client{ID: "app", RedirectURIs: []string{"http://localhost/cb", "https://app/cb"}}); err != nil {
		t.Fatal(err)
	}
	return url.Values{"client_id": {"app"}, "redirect_uri": {"http://localhost/cb"}, "response_type": {"code"}}
}

// assertLabelsBound fails if any <label for="X"> lacks a matching id="X".
func assertLabelsBound(t *testing.T, body string) {
	t.Helper()
	forRe := regexp.MustCompile(`<label[^>]*\sfor="([^"]+)"`)
	matches := forRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		t.Fatal("no bound <label for=...> found")
	}
	for _, m := range matches {
		id := m[1]
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("label for=%q has no matching id=%q", id, id)
		}
	}
}

func TestAuthorizePageIsResponsiveAndAccessible(t *testing.T) {
	env := newHandlerEnv(t)
	status, body := getBody(t, env, "/authorize?"+appQuery(t, env).Encode())
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	for _, want := range []string{
		`name="viewport"`,
		`lang="de"`,
		`autocomplete="username"`,
		`autocomplete="current-password"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("authorize page missing %q", want)
		}
	}
	assertLabelsBound(t, body)
}

func TestAuthorizePageUsesGermanStrings(t *testing.T) {
	env := newHandlerEnv(t)
	_, body := getBody(t, env, "/authorize?"+appQuery(t, env).Encode())
	for _, want := range []string{"E-Mail", "Passwort", "Anmelden"} {
		if !strings.Contains(body, want) {
			t.Errorf("authorize page missing German string %q", want)
		}
	}
	for _, bad := range []string{"Sign In", ">Email<", ">Password<"} {
		if strings.Contains(body, bad) {
			t.Errorf("authorize page still contains English string %q", bad)
		}
	}
}

// h1 names the action; the app the user signs into moves to the subtitle.
func TestAuthorizePageShowsClientNameAsSubtitle(t *testing.T) {
	env := newHandlerEnv(t)
	client, _, err := env.store.CreateClient("Kanban", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}
	_, body := getBody(t, env, "/authorize?client_id="+client.ID+"&redirect_uri=http://localhost/cb&response_type=code")
	for _, want := range []string{"<h1>Anmelden</h1>", "weiter zu Kanban"} {
		if !strings.Contains(body, want) {
			t.Errorf("authorize page missing %q", want)
		}
	}
}

func TestAuthorizePageNamelessClientNeutralHeading(t *testing.T) {
	env := newHandlerEnv(t)
	status, body := getBody(t, env, "/authorize?"+appQuery(t, env).Encode())
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !strings.Contains(body, "<h1>Anmelden</h1>") {
		t.Error("client without a name should fall back to neutral heading Anmelden")
	}
	if strings.Contains(body, "weiter zu") {
		t.Error("client without a name must not render an empty subtitle")
	}
}

// Since #352 GET validates the client before anything else: an unknown or
// missing client_id gets the error page, never a form.
func TestAuthorizePageUnknownClientRejected(t *testing.T) {
	env := newHandlerEnv(t)
	for _, path := range []string{
		"/authorize?client_id=does-not-exist&redirect_uri=http://localhost/cb&response_type=code",
		"/authorize",
	} {
		status, body := getBody(t, env, path)
		if status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", path, status)
		}
		if strings.Contains(body, `name="password"`) {
			t.Errorf("%s: login form rendered for an invalid request", path)
		}
	}
}

func TestAuthorizePageKeepsHiddenOIDCFields(t *testing.T) {
	env := newHandlerEnv(t)
	appQuery(t, env)
	q := url.Values{
		"client_id":             {"app"},
		"redirect_uri":          {"http://localhost/cb"},
		"state":                 {"xyz"},
		"scope":                 {"openid email"},
		"nonce":                 {"n-123"},
		"code_challenge":        {"chal"},
		"code_challenge_method": {"S256"},
		"response_type":         {"code"},
	}
	_, body := getBody(t, env, "/authorize?"+q.Encode())
	for name := range q {
		want := `name="` + name + `" value="` + q.Get(name) + `"`
		if !strings.Contains(body, want) {
			t.Errorf("hidden field missing or wrong value: want %s", want)
		}
	}
}

func TestAuthorizePageEscapesState(t *testing.T) {
	env := newHandlerEnv(t)
	q := appQuery(t, env)
	q.Set("state", `"><script>alert(1)</script>`)
	_, body := getBody(t, env, "/authorize?"+q.Encode())
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("state value was not escaped — XSS risk")
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Error("expected escaped state value in output")
	}
}

func TestResetPasswordPageUsesLayout(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.CreateUser("layout-reset@example.com", "oldpass12", "Reset")
	token, err := env.store.CreateResetToken("layout-reset@example.com")
	if err != nil {
		t.Fatal(err)
	}
	status, body := getBody(t, env, "/reset-password/"+token)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	for _, want := range []string{
		`name="viewport"`,
		`lang="de"`,
		`autocomplete="new-password"`,
		"layout-reset@example.com",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("reset-password page missing %q", want)
		}
	}
	assertLabelsBound(t, body)
}

func TestActivatePageUsesLayout(t *testing.T) {
	env := newHandlerEnv(t)
	db := env.store.DB()
	db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('ap1', 'default', 'activate-layout@example.com', 'Act', 'unsub-ap1', 'activate-layout-token', 'api', datetime('now'), datetime('now'))`)

	status, body := getBody(t, env, "/activate/activate-layout-token")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	for _, want := range []string{
		`name="viewport"`,
		`lang="de"`,
		`autocomplete="new-password"`,
		"activate-layout@example.com",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activate page missing %q", want)
		}
	}
	assertLabelsBound(t, body)
}

func TestAuthorizePageEscapesClientName(t *testing.T) {
	env := newHandlerEnv(t)
	client, _, err := env.store.CreateClient("<b>X</b>", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}
	_, body := getBody(t, env, "/authorize?client_id="+client.ID+"&redirect_uri=http://localhost/cb&response_type=code")
	if strings.Contains(body, "<b>X</b>") {
		t.Error("client name was not escaped")
	}
	if !strings.Contains(body, "weiter zu &lt;b&gt;X&lt;/b&gt;") {
		t.Error("expected escaped client name in the subtitle")
	}
}

func TestActivatePageEscapesEmail(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.DB().Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('esc1', 'default', '<i>x</i>@example.com', 'Esc', 'unsub-esc1', 'escape-token', 'api', datetime('now'), datetime('now'))`)
	_, body := getBody(t, env, "/activate/escape-token")
	if strings.Contains(body, "<i>x</i>") {
		t.Error("email was not escaped")
	}
	if !strings.Contains(body, "&lt;i&gt;x&lt;/i&gt;@example.com") {
		t.Error("expected escaped email on activate page")
	}
}

// postForm submits a browser form (urlencoded) and returns status, Content-Type
// and body. The hosted login form goes in with its CSRF pair, like a browser
// that loaded it.
func postForm(t *testing.T, env *testEnv, path string, form url.Values) (int, string, string) {
	t.Helper()
	var resp *http.Response
	var err error
	if path == "/authorize" {
		resp, err = postLogin(http.DefaultClient, env.srv.URL+path, form)
	} else {
		resp, err = http.Post(env.srv.URL+path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	}
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

// TestAuthResultPagesUseLayout covers every browser-form result page of the
// activate and reset flows: status, charset, layout markers and German heading.
func TestAuthResultPagesUseLayout(t *testing.T) {
	invite := func(env *testEnv, token string) string {
		env.store.DB().Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
			VALUES (?, 'default', ?, 'R', ?, ?, 'api', datetime('now'), datetime('now'))`,
			"c-"+token, token+"@example.com", "unsub-"+token, token)
		return "/activate/" + token
	}
	reset := func(env *testEnv, email string) string {
		env.store.CreateUser(email, "oldpass12", "R")
		token, err := env.store.CreateResetToken(email)
		if err != nil {
			panic(err)
		}
		return "/reset-password/" + token
	}
	pw := func(p, c string) url.Values { return url.Values{"password": {p}, "confirm": {c}} }

	cases := []struct {
		name    string
		path    func(*testEnv) string
		form    url.Values
		status  int
		heading string
	}{
		{"activate mismatch", func(e *testEnv) string { return invite(e, "inv-mismatch") }, pw("newpass12", "different"), 400, "Passwörter stimmen nicht überein"},
		{"reset too short", func(e *testEnv) string { return reset(e, "short@example.com") }, pw("short", "short"), 400, "Passwort zu kurz"},
		{"reset too long", func(e *testEnv) string { return reset(e, "long@example.com") }, pw(strings.Repeat("a", 73), strings.Repeat("a", 73)), 400, "Passwort zu lang"},
		{"activate invalid token", func(*testEnv) string { return "/activate/no-such-token" }, pw("newpass12", "newpass12"), 404, "Ungültiger oder abgelaufener Einladungslink."},
		{"reset invalid token", func(*testEnv) string { return "/reset-password/no-such-token" }, pw("newpass12", "newpass12"), 404, "Ungültiger oder abgelaufener Link zum Zurücksetzen."},
		{"activate success", func(e *testEnv) string { return invite(e, "inv-ok") }, pw("newpass12", "newpass12"), 200, "Konto aktiviert"},
		{"reset success", func(e *testEnv) string { return reset(e, "ok@example.com") }, pw("newpass12", "newpass12"), 200, "Passwort zurückgesetzt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newHandlerEnv(t)
			path := tc.path(env)
			status, ctype, body := postForm(t, env, path, tc.form)
			if status != tc.status {
				t.Errorf("status = %d, want %d", status, tc.status)
			}
			if ctype != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", ctype)
			}
			wants := []string{`name="viewport"`, `lang="de"`, "<h1>" + tc.heading + "</h1>"}
			if tc.status == http.StatusBadRequest {
				// A real link back to the form: the CSP blocks javascript: URLs.
				wants = append(wants, `<a href="http://test-issuer`+path+`">Erneut versuchen</a>`)
			}
			if strings.Contains(body, "javascript:") {
				t.Error("javascript: link is dead under the CSP")
			}
			for _, want := range wants {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q", want)
				}
			}
		})
	}
}

// brokenPage names a real template but lacks the fields it needs.
type brokenPage struct{}

func (brokenPage) page() string      { return "message" }
func (brokenPage) pageTitle() string { return "" }

func TestRenderAuthPageTemplateErrorReturns500(t *testing.T) {
	rec := httptest.NewRecorder()
	renderAuthPage(rec, httptest.NewRequest("GET", "/", nil), http.StatusBadRequest, brokenPage{})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<html") {
		t.Error("partial page written on template error")
	}
}

func TestEveryAuthPageTypeHasTemplate(t *testing.T) {
	for _, d := range []authPage{loginPageData{}, messagePageData{}, passwordFormData{}, forgotPasswordData{}, logoutConfirmData{}} {
		for _, lang := range []string{"de", "en"} {
			if authPages[lang][d.page()] == nil {
				t.Errorf("no %s template registered for page %q", lang, d.page())
			}
		}
	}
}

type unknownPage struct{}

func (unknownPage) page() string      { return "no-such-page" }
func (unknownPage) pageTitle() string { return "" }

func TestRenderAuthPageUnknownPageReturns500(t *testing.T) {
	rec := httptest.NewRecorder()
	renderAuthPage(rec, httptest.NewRequest("GET", "/", nil), http.StatusOK, unknownPage{})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// allPages renders every auth page type with minimal data.
func allPages() []authPage {
	return []authPage{
		loginPageData{Title: "t", Heading: "h"},
		messagePageData{Title: "t", Heading: "h"},
		passwordFormData{Title: "t", Heading: "h"},
		forgotPasswordData{Title: "t", Heading: "h"},
		logoutConfirmData{Title: "t"},
		unsubscribeData{Title: "t", Email: "a@b.de"},
	}
}

func renderToString(t *testing.T, d authPage) string {
	t.Helper()
	rec := httptest.NewRecorder()
	renderAuthPage(rec, httptest.NewRequest("GET", "/", nil), http.StatusOK, d)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d", d.page(), rec.Code)
	}
	return rec.Body.String()
}

func TestEveryAuthPageRendersOnLayout(t *testing.T) {
	for _, d := range allPages() {
		body := renderToString(t, d)
		for _, want := range []string{`lang="de"`, `name="viewport"`, `<link rel="stylesheet" href="` + AuthCSSURL() + `">`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", d.page(), want)
			}
		}
	}
}

func TestRenderUnsubscribeConfirm(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderUnsubscribeConfirm(rec, httptest.NewRequest("GET", "/", nil), `x"<b>@example.com`)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	for _, want := range []string{"<h1>E-Mails abbestellen</h1>", "x&#34;&lt;b&gt;@example.com", `<form method="POST">`, "bg-danger", "Abbestellen"} {
		if !strings.Contains(body, want) {
			t.Errorf("unsubscribe page missing %q", want)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("unsubscribe page must not be cached")
	}
}

// Every page, also those rendered outside a tenant path (rate limiter), links
// the absolute stylesheet URL and carries no inline <style>.
func TestEveryAuthPageLinksStylesheet(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderMessage(rec, httptest.NewRequest("GET", "/", nil), http.StatusTooManyRequests, "Bitte kurz warten", "x")
	bodies := map[string]string{"RenderMessage": rec.Body.String()}
	for _, d := range allPages() {
		bodies[d.page()] = renderToString(t, d)
	}
	for name, body := range bodies {
		if !strings.Contains(body, `<link rel="stylesheet" href="`+AuthCSSURL()+`">`) {
			t.Errorf("%s: no stylesheet link", name)
		}
		if strings.Contains(body, "<style") {
			t.Errorf("%s: inline <style> left", name)
		}
	}
}

func readTemplates(t *testing.T) map[string]string {
	t.Helper()
	entries, err := templatesFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := templatesFS.ReadFile("templates/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// outline-none removes the outline that forced-colors mode relies on;
// outline-hidden keeps it there.
func TestAuthTemplatesKeepForcedColorsOutline(t *testing.T) {
	for name, src := range readTemplates(t) {
		if strings.Contains(src, "outline-none") {
			t.Errorf("%s uses outline-none", name)
		}
	}
}

// Tenant themes override the role tokens; a hard-coded color would ignore them.
func TestAuthTemplatesUseOnlyRoleColors(t *testing.T) {
	palette := regexp.MustCompile(`\b(bg|text|border|ring|outline)-(slate|gray|zinc|neutral|stone|red|orange|amber|green|blue|indigo|violet|white|black)\b`)
	for name, src := range readTemplates(t) {
		if strings.Contains(src, "style=") || strings.Contains(src, "-[#") {
			t.Errorf("%s has an inline style or arbitrary color", name)
		}
		if m := palette.FindString(src); m != "" {
			t.Errorf("%s uses palette color %s instead of a role token", name, m)
		}
	}
}

// Long names and emails must wrap instead of widening the page on phones.
func TestAuthPagesWrapLongText(t *testing.T) {
	long := strings.Repeat("x", 120)
	cases := map[string]authPage{
		"login client name":   loginPageData{Title: "t", Heading: "Anmelden", ClientName: long},
		"password form email": passwordFormData{Title: "t", Heading: "h", Email: long + "@example.com"},
		"logout email":        logoutConfirmData{Title: "t", Email: long + "@example.com"},
		"unsubscribe email":   unsubscribeData{Title: "t", Email: long + "@example.com"},
	}
	for name, d := range cases {
		body := renderToString(t, d)
		re := regexp.MustCompile(`<[^>]*class="[^"]*\bbreak-words\b[^"]*"[^>]*>[^<]*(<strong[^>]*>)?[^<]*` + long)
		if !re.MatchString(body) {
			t.Errorf("%s: element holding the long value lacks break-words", name)
		}
	}
}

// Keyboard flow: email, Tab, password, Enter. The forgot-password link may
// sit visually in the label row but must follow the password input in the DOM.
func TestLoginPasswordFollowsEmailInTabOrder(t *testing.T) {
	body := renderToString(t, loginPageData{Title: "t", Heading: "Anmelden", ForgotURL: "/forgot"})
	email := strings.Index(body, `id="email"`)
	password := strings.Index(body, `id="password"`)
	link := strings.Index(body, `>Passwort vergessen?</a>`)
	if email < 0 || password < 0 || link < 0 {
		t.Fatalf("missing element: email %d, password %d, link %d", email, password, link)
	}
	if !(email < password && password < link) {
		t.Errorf("DOM order email=%d password=%d link=%d, want email < password < link", email, password, link)
	}
}

// Every password input gets an eye button that reveals it. The button ships
// hidden; auth.js shows it, so pages without the script (sandboxed admin
// preview) show no dead control.
func TestPasswordInputsHaveVisibilityToggle(t *testing.T) {
	pages := map[string]authPage{
		"login":         loginPageData{Title: "t", Heading: "Anmelden", ForgotURL: "/forgot"},
		"password form": passwordFormData{Title: "t", Heading: "h", PasswordLabel: "Neues Passwort", SubmitLabel: "Speichern"},
	}
	// Each toggle names its own field, so a screen reader's button list
	// tells the two on the password form apart.
	toggleLabels := map[string]string{"password": "Passwort anzeigen", "confirm": "Passwortbestätigung anzeigen"}
	inputRe := regexp.MustCompile(`<input[^>]*type="password"[^>]*id="([^"]+)"`)
	for name, d := range pages {
		body := renderToString(t, d)
		ids := inputRe.FindAllStringSubmatch(body, -1)
		if len(ids) == 0 {
			t.Fatalf("%s: no password input", name)
		}
		for _, m := range ids {
			label, ok := toggleLabels[m[1]]
			if !ok {
				t.Fatalf("%s: no toggle label expected for #%s", name, m[1])
			}
			btn := regexp.MustCompile(`<button type="button" class="pw-toggle" aria-controls="` + m[1] + `" aria-label="` + label + `" aria-pressed="false" hidden>`)
			if !btn.MatchString(body) {
				t.Errorf("%s: no hidden toggle %q for #%s", name, label, m[1])
			}
		}
	}
}

func TestEveryAuthPageLoadsScript(t *testing.T) {
	for _, d := range allPages() {
		if body := renderToString(t, d); !strings.Contains(body, `<script src="`+AuthJSURL()+`" defer></script>`) {
			t.Errorf("%s: no auth.js", d.page())
		}
	}
}

func TestRenderConfirmForm_English(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderConfirmForm(rec, httptest.NewRequest("GET", "/", nil), ConfirmForm{
		Lang: "en", Heading: "Confirm your subscription", Body: `Send mail to x"<b>@example.com?`, Button: "Confirm",
	})
	body := rec.Body.String()
	for _, want := range []string{`<html lang="en">`, "<h1>Confirm your subscription</h1>", "x&#34;&lt;b&gt;@example.com", `<form method="POST">`, ">Confirm</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirm form missing %q", want)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("confirm form must not be cached")
	}
}

func TestRenderLocalizedMessage_Lang(t *testing.T) {
	for lang, want := range map[string]string{"en": `<html lang="en">`, "de": `<html lang="de">`, "": `<html lang="de">`, "xx": `<html lang="de">`} {
		rec := httptest.NewRecorder()
		RenderLocalizedMessage(rec, httptest.NewRequest("GET", "/", nil), http.StatusNotFound, lang, "Heading", "Body")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("lang %q: code %d, body lacks %q", lang, rec.Code, want)
		}
	}
}

// The footer speaks the page language.
func TestLayoutFooterFollowsLang(t *testing.T) {
	for lang, want := range map[string][]string{"en": {"Imprint", "Privacy"}, "de": {"Impressum", "Datenschutz"}} {
		rec := httptest.NewRecorder()
		renderLayout(rec, http.StatusOK, layoutData{
			Lang:  lang,
			Brand: brandView{AppName: "x", ImprintURL: "https://example.com/i", PrivacyURL: "https://example.com/p"},
			Page:  messagePageData{Heading: "h", Body: "b"},
		})
		for _, w := range want {
			if !strings.Contains(rec.Body.String(), w) {
				t.Errorf("lang %q footer lacks %q", lang, w)
			}
		}
	}
}
