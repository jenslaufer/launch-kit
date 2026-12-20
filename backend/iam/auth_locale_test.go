package iam

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/branding"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// localeFlows drives every hosted auth page through the real handlers and
// returns each body by name. The caller sets the branding provider first.
func localeFlows(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	add := func(name string, resp *http.Response) {
		pages[name] = readBody(t, resp)
	}
	get := func(env *testEnv, path string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+path, nil)
		req.Header.Set("Accept", "text/html")
		resp, err := noRedirectClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	env, mc := newRecoveryEnv(t)
	env.h.GoogleLoginEnabled = true
	q := appQuery(t, env)
	add("login", get(env, "/authorize?"+q.Encode()))
	wrong := url.Values{"email": {recoveryUser}, "password": {"wrongpass1"}}
	for k, v := range q {
		wrong[k] = v
	}
	add("login_failed", postNoRedirect(t, env, "/authorize", wrong))
	add("login_expired", postRawNoRedirect(t, env, "/authorize", wrong))
	add("login_bad_link", get(env, "/authorize?client_id=nope"))
	add("signup", get(env, "/register?"+q.Encode()))
	add("signup_bad_email", postRawNoRedirect(t, env, "/register?"+q.Encode(), signupForm("Neu", "nope")))
	add("signup_no_name", postRawNoRedirect(t, env, "/register?"+q.Encode(), signupForm("", "x@example.com")))
	add("signup_sent", postRawNoRedirect(t, env, "/register?"+q.Encode(), signupForm("Neu", newUser)))
	link := relPath(signupLink(t, mc.settled(), newUser))
	add("verify_form", get(env, link))
	add("verify_invalid", get(env, "/verify-email/no-such-token"))
	add("verify_expired", postRawNoRedirect(t, env, link, passwordForm("newpass12")))
	add("verify_bad_name", postNoRedirect(t, env, link, url.Values{"name": {""}, "password": {"newpass12"}, "confirm": {"newpass12"}}))
	add("verify_mismatch", postNoRedirect(t, env, link, url.Values{"password": {"newpass12"}, "confirm": {"other1234"}}))
	add("verify_done", postNoRedirect(t, env, relPath(link[:strings.Index(link, "?")]), passwordForm("newpass12")))
	add("forgot", get(env, "/forgot-password"))
	add("forgot_sent", postRawNoRedirect(t, env, "/forgot-password", url.Values{"email": {recoveryUser}}))
	token, err := env.store.CreateResetToken("neu@example.com")
	if err != nil {
		t.Fatal(err)
	}
	add("reset_form", get(env, "/reset-password/"+token))
	add("reset_invalid", get(env, "/reset-password/no-such-token"))
	add("reset_short", postRawNoRedirect(t, env, "/reset-password/"+token, url.Values{"password": {"short"}, "confirm": {"short"}}))
	add("reset_long", postRawNoRedirect(t, env, "/reset-password/"+token, passwordForm(strings.Repeat("a", 73))))
	add("reset_done", postRawNoRedirect(t, env, "/reset-password/"+token, passwordForm("newpass34")))
	env.store.DB().Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('c-inv', 'default', 'inv@example.com', 'R', 'unsub-inv', 'inv-tok', 'api', datetime('now'), datetime('now'))`)
	add("activate_form", get(env, "/activate/inv-tok"))
	add("activate_done", postRawNoRedirect(t, env, "/activate/inv-tok", passwordForm("newpass12")))
	add("activate_invalid", get(env, "/activate/inv-tok"))
	env.h.Registration = denyRegistration{}
	add("signup_closed", get(env, "/register"))

	sso := newLogoutEnv(t)
	_, sess := sso.signIn(t)
	_, pages["logout_confirm"] = sso.logout(t, http.MethodGet, url.Values{}, sess)
	_, pages["logout_expired"] = sso.logout(t, http.MethodPost, url.Values{loginCSRFField: {"wrong"}}, sess)
	_, pages["logout_bad_link"] = sso.logout(t, http.MethodGet, url.Values{"client_id": {"nope"}})
	_, pages["logged_out"] = sso.logout(t, http.MethodGet, url.Values{})
	return pages
}

// germanMarkers must not appear in an English page or mail.
var germanMarkers = []string{"anmelden", "konto erstellen", "passwort", "weiter", "e-mail-adresse bestätigen", "bitte", "ä", "ö", "ü", "ß"}

func assertEnglish(t *testing.T, name, body string) {
	t.Helper()
	lower := strings.ToLower(body)
	for _, m := range germanMarkers {
		if strings.Contains(lower, m) {
			i := strings.Index(lower, m)
			t.Errorf("%s: German %q in English output: …%s…", name, m, body[max(0, i-60):min(len(body), i+60)])
		}
	}
}

func englishBrand() branding.Branding {
	b := kanbanBrand
	b.Locale = "en"
	b.TermsURL = "https://example.com/terms"
	b.ImprintURL, b.PrivacyURL = "https://example.com/imprint", "https://example.com/privacy"
	return b
}

func TestHostedPagesRenderEnglish(t *testing.T) {
	useBranding(t, fakeBranding{b: englishBrand()})
	pages := localeFlows(t)
	if len(pages) < 29 {
		t.Fatalf("only %d pages", len(pages))
	}
	for name, body := range pages {
		if !strings.Contains(body, `<html lang="en">`) {
			t.Errorf("%s: not lang=en", name)
		}
		if !strings.Contains(body, `>Imprint</a>`) || !strings.Contains(body, `>Privacy</a>`) || !strings.Contains(body, `href="https://example.com/terms">Terms</a>`) {
			t.Errorf("%s: footer not English or lacks terms", name)
		}
		assertEnglish(t, name, body)
	}
	for name, want := range map[string]string{
		"login": ">Sign in</button>", "signup": "<h1>Create account</h1>", "forgot": "<h1>Forgot password</h1>",
		"reset_form": "<h1>Reset password</h1>", "login_failed": "Email or password is incorrect.",
	} {
		if !strings.Contains(pages[name], want) {
			t.Errorf("%s lacks %q", name, want)
		}
	}
	if !strings.Contains(pages["login"], "Sign in with Google</a>") {
		t.Error("Google button not English")
	}
}

func TestHostedPagesStayGermanWithoutLocale(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	pages := localeFlows(t)
	for name, body := range pages {
		if !strings.Contains(body, `<html lang="de">`) || strings.Contains(body, ">Terms</a>") {
			t.Errorf("%s: not German or shows a terms link without terms_url", name)
		}
	}
	for name, want := range map[string]string{
		"login": ">Anmelden</button>", "signup": "<h1>Konto erstellen</h1>", "forgot": "<h1>Passwort vergessen</h1>",
		"signup_sent": "Wir haben dir eine E-Mail geschickt.", "logout_confirm": "<h1>Abmelden?</h1>",
	} {
		if !strings.Contains(pages[name], want) {
			t.Errorf("%s lacks %q", name, want)
		}
	}
}

func TestSignupPageLinksTerms(t *testing.T) {
	b := kanbanBrand
	b.TermsURL = "https://example.com/agb"
	useBranding(t, fakeBranding{b: b})
	env := newHandlerEnv(t)
	_, body := getBody(t, env, "/register")
	form := body[strings.Index(body, "<form"):strings.Index(body, "</form>")]
	if !strings.Contains(form, `href="https://example.com/agb"`) {
		t.Errorf("sign-up form lacks the terms link:\n%s", form)
	}
	if !strings.Contains(body, `href="https://example.com/agb">Nutzungsbedingungen</a>`) {
		t.Error("footer lacks the German terms link")
	}
}

func TestEnglishAuthMails(t *testing.T) {
	useBranding(t, fakeBranding{b: englishBrand()})
	env, mc := newRecoveryEnv(t)
	postForm(t, env, "/register", signupForm("New", newUser))
	postForm(t, env, "/register", signupForm("Old", recoveryUser))
	postForm(t, env, "/forgot-password", url.Values{"email": {recoveryUser}})
	mails := mc.settled()
	if len(mails) != 3 {
		t.Fatalf("%d mails, want 3", len(mails))
	}
	for _, m := range mails {
		assertEnglish(t, m.subject, m.subject+m.body)
	}
	subjects := map[string]bool{}
	for _, m := range mails {
		subjects[m.subject] = true
	}
	for _, want := range []string{"Confirm your email address", "You already have an account", "Reset your password"} {
		if !subjects[want] {
			t.Errorf("no mail %q in %v", want, subjects)
		}
	}
}

func TestGermanAuthMailsUnchanged(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	env, mc := newRecoveryEnv(t)
	postForm(t, env, "/register", signupForm("Neu", newUser))
	postForm(t, env, "/register", signupForm("Alt", recoveryUser))
	postForm(t, env, "/forgot-password", url.Values{"email": {recoveryUser}})
	subjects := map[string]string{}
	for _, m := range mc.settled() {
		subjects[m.subject] = m.body
	}
	if !strings.Contains(subjects["Bestätige deine E-Mail-Adresse"], "<p>Der Link ist 24 Stunden gültig. Wenn du dich nicht registriert hast, ignoriere diese E-Mail.</p>") ||
		!strings.Contains(subjects["Du hast bereits ein Konto"], ">Passwort zurücksetzen</a>") ||
		!strings.Contains(subjects["Passwort zurücksetzen"], "<p>Der Link ist 1 Stunde gültig.</p>") {
		t.Errorf("German mails changed: %v", subjects)
	}
}

// tenantBranding serves branding per tenant ID.
type tenantBranding map[string]branding.Branding

func (m tenantBranding) GetBranding(id string) (branding.Branding, error) { return m[id], nil }
func (m tenantBranding) GetLogo(string) ([]byte, string, error)           { return nil, "", nil }

// Tenant A's English must not leak into tenant B's pages.
func TestLocaleIsPerTenant(t *testing.T) {
	useBranding(t, tenantBranding{"t1": englishBrand(), "t2": kanbanBrand})
	env := newHandlerEnv(t)
	for id, want := range map[string]string{"t1": `<html lang="en">`, "t2": `<html lang="de">`} {
		r := httptest.NewRequest("GET", "/forgot-password", nil)
		r = r.WithContext(tenantctx.WithSlug(tenantctx.WithID(r.Context(), id), id))
		rec := httptest.NewRecorder()
		env.h.ForgotPassword(rec, r)
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("tenant %s: want %s", id, want)
		}
	}
}

func TestBrandingPreviewFollowsLocale(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderBrandingPreview(rec, tenantRequest("POST", "/admin/branding/preview"), englishBrand())
	body := rec.Body.String()
	if !strings.Contains(body, `<html lang="en">`) || !strings.Contains(body, ">Sign in</button>") {
		t.Error("preview not English")
	}
	assertEnglish(t, "preview", body)
}

func TestLocalesShareKeys(t *testing.T) {
	de, en := authTexts["de"], authTexts["en"]
	for k := range de {
		if _, ok := en[k]; !ok {
			t.Errorf("en lacks %q", k)
		}
	}
	for k := range en {
		if _, ok := de[k]; !ok {
			t.Errorf("de lacks %q", k)
		}
	}
}
