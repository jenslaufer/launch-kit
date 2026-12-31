package iam

import (
	"bytes"
	"embed"
	"html/template"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"
)

// templatesFS holds the server-rendered auth pages (login, password forms and
// result messages). They share one responsive, accessible base layout so every
// page rendered here carries the viewport meta, German strings and bound
// labels — see #338.
//
//go:embed templates/*.html
var templatesFS embed.FS

// authPages maps a language ("de", "en") and a page name to its parsed
// template. Each page template defines the "content" block that the shared
// "layout" renders into; "t" looks up the language's texts. Parsed once at
// startup; a broken template panics here rather than per request.
var authPages = func() map[string]map[string]*template.Template {
	pages := []string{"login", "message", "password_form", "forgot_password", "logout_confirm", "unsubscribe", "confirm_form", "signup", "two_factor_login", "two_factor", "api_keys"}
	all := map[string]map[string]*template.Template{}
	for _, lang := range []string{"de", "en"} {
		m := make(map[string]*template.Template, len(pages))
		funcs := template.FuncMap{"cssURL": AuthCSSURL, "jsURL": AuthJSURL, "t": textsFor(lang).get}
		for _, p := range pages {
			t := template.New(p).Funcs(funcs)
			m[p] = template.Must(t.ParseFS(templatesFS, "templates/layout.html", "templates/"+p+".html"))
		}
		all[lang] = m
	}
	return all
}()

// hiddenField is one hidden <input> carried through the login form. Values are
// escaped by html/template in attribute context.
type hiddenField struct{ Name, Value string }

// loginPageData drives templates/login.html. A failed sign-in (#339) fills
// Error and Email to re-render the form with a message and the typed address.
// ForgotURL opens password recovery with the authorize query (#340). CSRF is
// the login CSRF token, echoed in a hidden field (#352).
type loginPageData struct {
	Title      string
	Heading    string
	ClientName string // the OIDC client's name, shown as "weiter zu …"
	Error      string
	Email      string
	Fields     []hiddenField
	CSRF       string
	GoogleURL  string
	ForgotURL  string
	SignupURL  string // set only when the tenant takes registrations
}

// signupPageData drives templates/signup.html, the hosted sign-up form. It
// asks for name and email only; the password follows the mail link.
// LoginURL links back to the app login for a valid authorize query.
type signupPageData struct {
	Title      string
	Heading    string
	ClientName string
	Error      string
	Name       string
	Email      string
	LoginURL   string
	TermsURL   string // the tenant's terms, linked below the submit button
}

// messagePageData drives templates/message.html (result/notice pages).
// RetryURL, when set, links back to the form; LoginURL back to the app's
// hosted login. Both must be real URLs: the CSP (script-src 'self') blocks
// javascript: links.
type messagePageData struct {
	Title    string
	Heading  string
	Body     string
	RetryURL string
	LoginURL string
}

// passwordFormData drives templates/password_form.html (activate, reset and
// sign-up). CSRF, when set, is the login CSRF token of a form whose POST
// signs the browser in.
type passwordFormData struct {
	Title         string
	Heading       string
	Email         string
	NameField     bool // sign-up only: the owner confirms the name
	Name          string
	PasswordLabel string
	SubmitLabel   string
	MinLength     int // characters, by the role of the account
	CSRF          string
}

// forgotPasswordData drives templates/forgot_password.html. The form has no
// action, so it posts back to the page URL and keeps the authorize query.
type forgotPasswordData struct {
	Title   string
	Heading string
}

// logoutConfirmData drives templates/logout_confirm.html (#353). Fields carry
// the validated logout params; CSRF is the double-submit token of the login
// form, checked by the logout handler.
type logoutConfirmData struct {
	Title  string
	Error  string
	Email  string
	Action string
	Fields []hiddenField
	CSRF   string
	// TwoFactorURL links the TOTP enrollment page; set only while
	// TWO_FACTOR_ENABLED is on (#33).
	TwoFactorURL string
}

// twoFactorLoginData drives templates/two_factor_login.html, the code step
// of the hosted login (#33). Fields carry the OIDC params like the login form.
type twoFactorLoginData struct {
	Title      string
	Heading    string
	ClientName string
	Error      string
	Fields     []hiddenField
	CSRF       string
}

// twoFactorPageData drives templates/two_factor.html, the enrollment page.
// Mode "setup" shows the QR code and the secret, "codes" the recovery codes
// once after enabling, "active" the turn-off form. QR is SVG built by qrSVG
// from numbers only.
type twoFactorPageData struct {
	Title         string
	Heading       string
	Intro         string
	Error         string
	Mode          string
	QR            template.HTML
	Secret        string
	RecoveryCodes []string
	CSRF          string
}

// apiKeysPageData drives templates/api_keys.html (#50): the user's keys for
// one client and the create form, or, right after creating, the new key.
type apiKeysPageData struct {
	Title     string
	Intro     string
	Self      string // the page's own query, for the link back to the list
	NewKey    string
	Error     string
	Notice    string
	Keys      []apiKeyRow
	KeyID     string // id of the next key; makes a re-sent form harmless
	Name      string
	Scopes    []apiKeyChoice
	Days      []apiKeyChoice
	NeedsCode bool
	CSRF      string
}

type apiKeyRow struct {
	ID, Name, Prefix, Created, Expires, LastUsed string
	Scopes                                       []string
	Expired                                      bool
}

type apiKeyChoice struct {
	Value   string
	Checked bool
}

// unsubscribeData drives templates/unsubscribe.html, the confirm step of the
// mail unsubscribe link. The form posts back to the page URL.
type unsubscribeData struct {
	Title string
	Email string
}

// ConfirmForm drives templates/confirm_form.html: one heading, one line, one
// button that posts back to the page URL. Lang is "de" or "en".
type ConfirmForm struct {
	Lang, Heading, Body, Button string
}

// authPage is implemented by each page's data struct, so a page name can
// never be paired with the wrong data.
type authPage interface {
	page() string
	pageTitle() string // the action, e.g. "Anmelden"; the layout appends the app name
}

func (loginPageData) page() string      { return "login" }
func (messagePageData) page() string    { return "message" }
func (passwordFormData) page() string   { return "password_form" }
func (forgotPasswordData) page() string { return "forgot_password" }
func (logoutConfirmData) page() string  { return "logout_confirm" }
func (unsubscribeData) page() string    { return "unsubscribe" }
func (ConfirmForm) page() string        { return "confirm_form" }
func (signupPageData) page() string     { return "signup" }
func (twoFactorLoginData) page() string { return "two_factor_login" }
func (twoFactorPageData) page() string  { return "two_factor" }
func (apiKeysPageData) page() string    { return "api_keys" }

func (d loginPageData) pageTitle() string      { return d.Title }
func (d messagePageData) pageTitle() string    { return d.Title }
func (d passwordFormData) pageTitle() string   { return d.Title }
func (d forgotPasswordData) pageTitle() string { return d.Title }
func (d logoutConfirmData) pageTitle() string  { return d.Title }
func (d unsubscribeData) pageTitle() string    { return d.Title }
func (d ConfirmForm) pageTitle() string        { return d.Heading }
func (d signupPageData) pageTitle() string     { return d.Title }
func (d twoFactorLoginData) pageTitle() string { return d.Title }
func (d twoFactorPageData) pageTitle() string  { return d.Title }
func (d apiKeysPageData) pageTitle() string    { return d.Title }

// layoutData wraps a page: the layout reads Title and Brand, the page's own
// template keeps the page data as its dot.
type layoutData struct {
	Title string
	Lang  string // "en" or German by default
	Brand brandView
	Page  authPage
	// InlineThemeCSS replaces the theme.css link (preview only). It is built
	// from validated roles by branding.ThemeCSS.
	InlineThemeCSS template.CSS
}

// authCtx is what a hosted page needs from the tenant's branding: its look
// and its language. Load it once per response with authCtxFor.
type authCtx struct {
	lang  string
	brand brandView
	t     texts
}

// authCtxFor loads the request tenant's branding; without one the page is
// German with the default brand.
func authCtxFor(r *http.Request) authCtx {
	b, ok, _ := currentBranding(r)
	if !ok {
		return authCtx{lang: "de", brand: brandView{AppName: defaultAppName}, t: textsFor("de")}
	}
	return authCtx{lang: b.Lang(), brand: viewFor(r, b), t: textsFor(b.Lang())}
}

// render writes a hosted page in the tenant's language.
func (c authCtx) render(w http.ResponseWriter, status int, data authPage) {
	renderLayout(w, status, layoutData{Title: data.pageTitle(), Lang: c.lang, Brand: c.brand, Page: data})
}

// day formats a date in the page's language, in UTC.
func (c authCtx) day(t time.Time) string {
	if pageLang(c.lang) == "en" {
		return t.UTC().Format("2 Jan 2006")
	}
	return t.UTC().Format("02.01.2006")
}

// message writes a message page; heading and body are text keys.
func (c authCtx) message(w http.ResponseWriter, status int, heading, body string) {
	c.render(w, status, messagePageData{Heading: c.t.get(heading), Body: c.t.get(body)})
}

// renderAuthPage writes a German page. It renders into a buffer first, so a
// template error yields a clean 500 instead of half a page. html/template
// escapes all data values.
func renderAuthPage(w http.ResponseWriter, r *http.Request, status int, data authPage) {
	renderLocalized(w, r, status, "de", data)
}

func renderLocalized(w http.ResponseWriter, r *http.Request, status int, lang string, data authPage) {
	renderLayout(w, status, layoutData{Title: data.pageTitle(), Lang: lang, Brand: brandFor(r), Page: data})
}

func renderLayout(w http.ResponseWriter, status int, ld layoutData) {
	var buf bytes.Buffer
	data := ld.Page
	tmpl, ok := authPages[pageLang(ld.Lang)][data.page()]
	if !ok {
		log.Printf("[iam.auth_pages] no template for page %q", data.page())
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := tmpl.ExecuteTemplate(&buf, "layout", ld); err != nil {
		log.Printf("[iam.auth_pages] render %q failed: %v", data.page(), err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Auth pages carry CSRF tokens and typed emails; never cache them.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// RenderMessage writes a message page on the shared layout. It lets callers
// outside this package (the rate limiter) answer browsers without their own
// templates.
func RenderMessage(w http.ResponseWriter, r *http.Request, status int, heading, body string) {
	renderAuthPage(w, r, status, messagePageData{Heading: heading, Body: body})
}

// RenderTooManyRequests writes the rate limiter's page in the tenant's
// language.
func RenderTooManyRequests(w http.ResponseWriter, r *http.Request) {
	authCtxFor(r).message(w, http.StatusTooManyRequests, "rate.heading", "rate.body")
}

// RenderLocalizedMessage writes a message page in lang ("en", else German).
func RenderLocalizedMessage(w http.ResponseWriter, r *http.Request, status int, lang, heading, body string) {
	renderLocalized(w, r, status, lang, messagePageData{Title: heading, Heading: heading, Body: body})
}

// RenderConfirmForm writes the double-opt-in confirm page.
func RenderConfirmForm(w http.ResponseWriter, r *http.Request, f ConfirmForm) {
	renderLocalized(w, r, http.StatusOK, f.Lang, f)
}

// RenderUnsubscribeConfirm writes the unsubscribe confirm page for email, so
// the marketing package shares the auth pages' layout.
func RenderUnsubscribeConfirm(w http.ResponseWriter, r *http.Request, email string) {
	renderAuthPage(w, r, http.StatusOK, unsubscribeData{Title: "E-Mails abbestellen", Email: email})
}

// IsBrowserForm reports whether a request comes from an HTML form or browser
// navigation, which should get an HTML page instead of a JSON error.
func IsBrowserForm(r *http.Request) bool {
	return IsFormPost(r) || strings.Contains(r.Header.Get("Accept"), "text/html")
}

// IsFormPost reports whether r carries an urlencoded HTML form body.
// ForgotPassword picks its parser by this rule, and the rate limiter's account
// key must pick the same one.
func IsFormPost(r *http.Request) bool {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return ct == "application/x-www-form-urlencoded"
}
