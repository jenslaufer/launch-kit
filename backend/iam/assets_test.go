package iam

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/branding"
)

func serveCSS(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	ServeAuthCSS(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestServeAuthCSS(t *testing.T) {
	rec := serveCSS(t, "GET", "/assets/auth.css")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", cc)
	}
	body := rec.Body.String()
	// The role tokens are the contract tenant themes override (PR 2).
	for _, token := range []string{"--color-primary:", "--color-primary-hover:", "--color-bg:", "--color-surface:", "--color-text:", "--color-muted:", "--color-border:", "--color-danger:", "--radius:", "--font-sans:", "--font-display:"} {
		if !strings.Contains(body, token) {
			t.Errorf("auth.css does not define %s", token)
		}
	}
	for _, want := range []string{"prefers-color-scheme:dark", "min-height:100vh", "min-height:100dvh"} {
		if !strings.Contains(body, want) {
			t.Errorf("auth.css missing %q", want)
		}
	}
}

// A page cached before a deploy carries an old ?v=; it must still get styles.
func TestServeAuthCSSIgnoresVersionParam(t *testing.T) {
	plain := serveCSS(t, "GET", "/assets/auth.css")
	stale := serveCSS(t, "GET", "/assets/auth.css?v=000000000000")
	if stale.Code != http.StatusOK || stale.Body.String() != plain.Body.String() {
		t.Errorf("stale version: status %d, same body %v", stale.Code, stale.Body.String() == plain.Body.String())
	}
}

func TestServeAuthCSSRejectsPost(t *testing.T) {
	if rec := serveCSS(t, "POST", "/assets/auth.css"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestAuthCSSURL(t *testing.T) {
	if u := AuthCSSURL(); !regexp.MustCompile(`^/platform/assets/auth\.css\?v=[0-9a-f]{12}$`).MatchString(u) {
		t.Errorf("AuthCSSURL() = %q", u)
	}
}

// The CSP allows only same-origin loads; the stylesheet must not reach out.
// (Tailwind's license banner names its homepage in a comment; that loads nothing.)
func TestAuthCSSHasNoExternalURLs(t *testing.T) {
	body := serveCSS(t, "GET", "/assets/auth.css").Body.String()
	for _, bad := range []string{"url(", "@import"} {
		if strings.Contains(body, bad) {
			t.Errorf("auth.css contains %q", bad)
		}
	}
}

func TestServeFont(t *testing.T) {
	// Every registry file must be embedded, or the font 404s in production.
	for _, name := range branding.FontFileNames() {
		rec := httptest.NewRecorder()
		ServeFont(rec, httptest.NewRequest("GET", "/assets/fonts/"+name, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "font/woff2" {
			t.Errorf("%s: Content-Type %q", name, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Errorf("%s: Cache-Control %q", name, cc)
		}
		if !strings.HasPrefix(rec.Body.String(), "wOF2") {
			t.Errorf("%s: body is not woff2", name)
		}
	}
}

func TestServeFontRejectsUnknownAndTraversal(t *testing.T) {
	for _, p := range []string{"/assets/fonts/x.woff2", "/assets/fonts/../auth.css", "/assets/fonts/OFL-inter.txt", "/assets/fonts/"} {
		rec := httptest.NewRecorder()
		ServeFont(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", p, rec.Code)
		}
	}
}

// Links and focus outlines read --color-link, which theme.css derives for
// contrast; the primary color alone may be unreadable on white.
func TestAuthCSSLinksUseLinkColor(t *testing.T) {
	body := serveCSS(t, "GET", "/assets/auth.css").Body.String()
	for _, want := range []string{"--color-link:", "a{color:var(--color-link)", "outline:2px solid var(--color-link)"} {
		if !strings.Contains(body, want) {
			t.Errorf("auth.css missing %q", want)
		}
	}
}

// The admin preview is a sandboxed srcdoc iframe (opaque origin): fonts load
// as CORS requests with Origin: null and need an allow-origin header.
func TestServeFontAllowsCrossOrigin(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeFont(rec, httptest.NewRequest("GET", "/assets/fonts/inter.woff2", nil))
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
}

func TestServeAuthJS(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeAuthJS(rec, httptest.NewRequest("GET", "/assets/auth.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control %q", cc)
	}
	for _, want := range []string{"aria-controls", "aria-pressed", "data-once"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("auth.js lacks %q", want)
		}
	}
	if !regexp.MustCompile(`^/platform/assets/auth\.js\?v=[0-9a-f]{12}$`).MatchString(AuthJSURL()) {
		t.Errorf("AuthJSURL %q", AuthJSURL())
	}
	rec = httptest.NewRecorder()
	ServeAuthJS(rec, httptest.NewRequest("POST", "/assets/auth.js", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status %d", rec.Code)
	}
}
