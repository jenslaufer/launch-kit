package iam

import (
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const (
	loginErrorText  = "E-Mail oder Passwort ist falsch."
	invalidLinkText = "Dieser Anmeldelink ist ungültig. Bitte starte die Anmeldung in der App neu."
)

// authorizeFixture creates a named client and returns the full authorize form a
// browser would submit (all hidden OIDC fields set) minus the credentials.
func authorizeFixture(t *testing.T, env *testEnv, name string) url.Values {
	t.Helper()
	tok := adminToken(t, env)
	client := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"`+name+`","redirect_uris":["http://localhost/cb"]}`))
	return url.Values{
		"client_id":             {client["client_id"].(string)},
		"redirect_uri":          {"http://localhost/cb"},
		"state":                 {"st-123&x"},
		"scope":                 {"openid email"},
		"nonce":                 {"n-456"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGcSB_SbLE"},
		"code_challenge_method": {"S256"},
		"response_type":         {"code"},
	}
}

func withCreds(form url.Values, email, password string) url.Values {
	v := url.Values{}
	for k, vs := range form {
		v[k] = vs
	}
	v.Set("email", email)
	v.Set("password", password)
	return v
}

var hiddenRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// hiddenFields extracts the hidden inputs of a rendered login form.
func hiddenFields(body string) url.Values {
	v := url.Values{}
	for _, m := range hiddenRe.FindAllStringSubmatch(body, -1) {
		v.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	return v
}

func TestAuthorizePOSTFailedLoginRerendersForm(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	env.store.CreateUser("wp@example.com", "secret12", "WP")

	status, ctype, body := postForm(t, env, "/authorize", withCreds(form, "wp@example.com", "wrong-password"))
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
	if ctype != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ctype)
	}
	wants := []string{
		// The message links to password recovery (#340).
		`<p class="error">` + loginErrorText + ` <a href="`,
		`value="wp@example.com"`,
		"weiter zu Kanban",
		`name="viewport"`,
	}
	for k := range form {
		// html/template escapes "&" in attribute values.
		wants = append(wants, `name="`+k+`" value="`+strings.ReplaceAll(form.Get(k), "&", "&amp;")+`"`)
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, "Invalid credentials") || strings.Contains(body, "javascript:") {
		t.Error("old bare error page still rendered")
	}
	if strings.Contains(body, "wrong-password") {
		t.Error("password echoed back into the page")
	}
}

// #299: unknown email and wrong password must be indistinguishable.
func TestAuthorizePOSTUnknownEmailMatchesWrongPassword(t *testing.T) {
	env := newHandlerEnv(t)
	form := withCreds(authorizeFixture(t, env, "App"), "same@example.com", "wrong-password")

	unknownStatus, _, unknownBody := postForm(t, env, "/authorize", form)
	env.store.CreateUser("same@example.com", "secret12", "Same")
	wrongStatus, _, wrongBody := postForm(t, env, "/authorize", form)

	if unknownStatus != http.StatusUnauthorized || wrongStatus != http.StatusUnauthorized {
		t.Fatalf("status unknown=%d wrong=%d, want 401 both", unknownStatus, wrongStatus)
	}
	if unknownBody != wrongBody {
		t.Errorf("bodies differ:\nunknown: %s\nwrong:   %s", unknownBody, wrongBody)
	}
}

func TestAuthorizePOSTRetryAfterFailureRedirects(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")
	env.store.CreateUser("retry@example.com", "secret12", "Retry")

	_, _, body := postForm(t, env, "/authorize", withCreds(form, "retry@example.com", "wrong-password"))

	// Resubmit exactly what the re-rendered form carries.
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := postLogin(httpClient, env.srv.URL+"/authorize", withCreds(hiddenFields(body), "retry@example.com", "secret12"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Host != "localhost" || loc.Path != "/cb" {
		t.Errorf("redirect = %s, want http://localhost/cb", loc)
	}
	if loc.Query().Get("code") == "" {
		t.Errorf("redirect missing code: %s", loc)
	}
	if got := loc.Query().Get("state"); got != "st-123&x" {
		t.Errorf("state = %q, want original %q", got, "st-123&x")
	}
}

func TestAuthorizePOSTFailedLoginEscapesEmail(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "App")

	_, _, body := postForm(t, env, "/authorize", withCreds(form, `"><script>alert(1)</script>`, "x"))
	// The page has its own <script src> and SVG markup; look for the payload.
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, `"><script>`) {
		t.Fatal("submitted email rendered unescaped")
	}
	if !strings.Contains(body, `value="&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;"`) {
		t.Error("expected escaped email in value attribute")
	}
}

// invalidAuthorizeCases builds the three link-level failures of POST /authorize.
func invalidAuthorizeCases(t *testing.T, env *testEnv) map[string]url.Values {
	t.Helper()
	env.store.CreateUser("ok@example.com", "secret12", "OK")
	confidential := withCreds(authorizeFixture(t, env, "Conf"), "ok@example.com", "secret12")

	unknownClient := withCreds(confidential, "ok@example.com", "secret12")
	unknownClient.Set("client_id", "no-such-client")

	badRedirect := withCreds(confidential, "ok@example.com", "secret12")
	badRedirect.Set("redirect_uri", "http://evil.example/steal")

	tok := adminToken(t, env)
	pub := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"Pub","redirect_uris":["http://localhost/cb"],"public":true}`))
	noPKCE := withCreds(confidential, "ok@example.com", "secret12")
	noPKCE.Set("client_id", pub["client_id"].(string))
	noPKCE.Del("code_challenge")
	noPKCE.Del("code_challenge_method")

	return map[string]url.Values{
		"unknown client_id":     unknownClient,
		"invalid redirect_uri":  badRedirect,
		"public client no PKCE": noPKCE,
	}
}

func TestAuthorizePOSTInvalidLinkBrowserGetsHTML(t *testing.T) {
	env := newHandlerEnv(t)
	for name, form := range invalidAuthorizeCases(t, env) {
		t.Run(name, func(t *testing.T) {
			status, ctype, body := postForm(t, env, "/authorize", form)
			if status != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", status)
			}
			if ctype != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", ctype)
			}
			if !strings.Contains(body, invalidLinkText) {
				t.Errorf("body missing %q", invalidLinkText)
			}
			if !strings.Contains(body, `lang="de"`) {
				t.Error("body not on shared layout")
			}
			if strings.Contains(body, `"error"`) || strings.Contains(body, "invalid_request") {
				t.Errorf("body leaks JSON: %s", body)
			}
		})
	}
}

// A form POST that says Accept: text/html is a browser even without the
// urlencoded Content-Type (e.g. multipart).
func TestAuthorizePOSTInvalidLinkAcceptHTMLGetsHTML(t *testing.T) {
	env := newHandlerEnv(t)
	req, _ := http.NewRequest("POST", env.srv.URL+"/authorize?client_id=no-such-client", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), invalidLinkText) {
		t.Errorf("status = %d, body = %s", resp.StatusCode, b)
	}
}

// Non-browser callers keep the OAuth JSON errors unchanged.
func TestAuthorizePOSTInvalidLinkAPIGetsJSON(t *testing.T) {
	env := newHandlerEnv(t)
	wantDesc := map[string]string{
		"unknown client_id":     "unknown client_id",
		"invalid redirect_uri":  "invalid redirect_uri",
		"public client no PKCE": "PKCE required for public clients",
	}
	for name, form := range invalidAuthorizeCases(t, env) {
		t.Run(name, func(t *testing.T) {
			req, _ := http.NewRequest("POST", env.srv.URL+"/authorize?"+form.Encode(), strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			got := readJSON(t, resp)
			if got["error"] != "invalid_request" || got["error_description"] != wantDesc[name] {
				t.Errorf("body = %v", got)
			}
		})
	}
}

func TestIsBrowserForm(t *testing.T) {
	cases := []struct {
		ctype, accept string
		want          bool
	}{
		{"application/x-www-form-urlencoded", "", true},
		{"application/x-www-form-urlencoded; charset=UTF-8", "*/*", true},
		{"multipart/form-data; boundary=x", "text/html,application/xhtml+xml", true},
		{"application/json", "", false},
		{"application/json", "application/json", false},
		{"", "*/*", false},
	}
	for _, tc := range cases {
		r, _ := http.NewRequest("POST", "/", nil)
		r.Header.Set("Content-Type", tc.ctype)
		r.Header.Set("Accept", tc.accept)
		if got := IsBrowserForm(r); got != tc.want {
			t.Errorf("IsBrowserForm(ct=%q, accept=%q) = %v, want %v", tc.ctype, tc.accept, got, tc.want)
		}
	}
}

func TestRenderMessage(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderMessage(rec, httptest.NewRequest("GET", "/", nil), http.StatusTooManyRequests, "Bitte kurz warten", "Zu <viele> Versuche.")
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`lang="de"`, "<h1>Bitte kurz warten</h1>", "Zu &lt;viele&gt; Versuche."} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, "Erneut versuchen") {
		t.Error("RenderMessage must not render a retry link")
	}
}

// Credentials must come from the POST body. Read from the URL query they
// would bypass the per-account rate limit (which inspects the body) and end
// up in access logs.
func TestAuthorizePOSTIgnoresCredentialsInQuery(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	postJSON(t, env, "/register", `{"email":"query@example.com","password":"secret12","name":"Q"}`).Body.Close()

	creds := url.Values{"email": {"query@example.com"}, "password": {"secret12"}}
	form.Set(loginCSRFField, testLoginCSRF)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/authorize?"+creds.Encode(), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (query credentials must be ignored)", resp.StatusCode)
	}
}

func TestAuthorizePOSTFailedLoginEscapesState(t *testing.T) {
	env := newHandlerEnv(t)
	form := authorizeFixture(t, env, "Kanban")
	form.Set("state", `"><script>alert(1)</script>`)
	resp, err := postLogin(http.DefaultClient, env.srv.URL+"/authorize", withCreds(form, "nobody@example.com", "wrong-pass"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "<script>alert(1)</script>") {
		t.Error("state echoed unescaped in the re-rendered form")
	}
	if hiddenFields(string(b)).Get("state") != `"><script>alert(1)</script>` {
		t.Error("state not preserved in the re-rendered form")
	}
}
