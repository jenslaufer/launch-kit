package iam

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/branding"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

type fakeBranding struct {
	b       branding.Branding
	logo    []byte
	logoTyp string
	err     error
}

func (f fakeBranding) GetBranding(string) (branding.Branding, error) { return f.b, f.err }
func (f fakeBranding) GetLogo(string) ([]byte, string, error) {
	if f.logo == nil {
		return nil, "", sql.ErrNoRows
	}
	return f.logo, f.logoTyp, nil
}

func useBranding(t *testing.T, p BrandingProvider) {
	t.Helper()
	SetBrandingProvider(p)
	t.Cleanup(func() { SetBrandingProvider(nil) })
}

func tenantRequest(method, target string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	ctx := tenantctx.WithSlug(tenantctx.WithID(r.Context(), "t1"), "kanban")
	return r.WithContext(ctx)
}

var kanbanBrand = branding.Branding{
	Settings: branding.Settings{AppName: "Kanban", ImprintURL: "https://example.com/impressum", PrivacyURL: "https://example.com/datenschutz",
		Theme: branding.Theme{"primary": "#0f6b5c"}},
	TenantName: "Acme", HasLogo: true, LogoType: "image/png", Version: 3,
}

func renderWith(t *testing.T, r *http.Request, d authPage) string {
	t.Helper()
	rec := httptest.NewRecorder()
	renderAuthPage(rec, r, http.StatusOK, d)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func TestLayoutRendersBrand(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	body := renderWith(t, tenantRequest("GET", "/authorize"), loginPageData{Title: "Anmelden", Heading: "Anmelden"})
	for _, want := range []string{
		"<title>Anmelden – Kanban</title>",
		`src="/t/kanban/auth/logo?v=3"`,
		`href="https://example.com/impressum">Impressum</a>`,
		`href="https://example.com/datenschutz">Datenschutz</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	css := strings.Index(body, AuthCSSURL())
	theme := strings.Index(body, `href="/t/kanban/auth/theme.css?v=3-`)
	if css < 0 || theme < css {
		t.Errorf("theme.css link must follow auth.css (auth %d, theme %d)", css, theme)
	}
	header := body[strings.Index(body, "<header"):strings.Index(body, "</header>")]
	if !strings.Contains(header, "Kanban") {
		t.Errorf("header lacks app name: %s", header)
	}
}

func TestLayoutFallsBackToTenantName(t *testing.T) {
	b := kanbanBrand
	b.AppName, b.HasLogo, b.Theme = "", false, branding.Theme{}
	useBranding(t, fakeBranding{b: b})
	body := renderWith(t, tenantRequest("GET", "/authorize"), loginPageData{Title: "Anmelden", Heading: "Anmelden"})
	if !strings.Contains(body, "<title>Anmelden – Acme</title>") {
		t.Error("no tenant-name fallback in title")
	}
	if strings.Contains(body, "theme.css") || strings.Contains(body, "<img") {
		t.Error("empty theme or missing logo must not be linked")
	}
}

func TestLayoutWithoutBrandingUsesDefaults(t *testing.T) {
	for name, setup := range map[string]func(){
		"no provider": func() { useBranding(t, nil) },
		"provider error": func() {
			useBranding(t, fakeBranding{err: errors.New("db down")})
		},
	} {
		setup()
		body := renderWith(t, tenantRequest("GET", "/authorize"), loginPageData{Title: "Anmelden", Heading: "Anmelden"})
		if !strings.Contains(body, "<title>Anmelden – launch-kit</title>") || strings.Contains(body, "theme.css") || strings.Contains(body, "Impressum") {
			t.Errorf("%s: defaults not used", name)
		}
	}
	useBranding(t, fakeBranding{b: kanbanBrand})
	body := renderWith(t, httptest.NewRequest("GET", "/x", nil), messagePageData{Heading: "Bitte kurz warten"})
	if !strings.Contains(body, "<title>launch-kit</title>") {
		t.Error("request without tenant must render the launch-kit default")
	}
}

func TestLayoutEscapesAppName(t *testing.T) {
	b := kanbanBrand
	b.AppName = "<b>X</b>"
	useBranding(t, fakeBranding{b: b})
	body := renderWith(t, tenantRequest("GET", "/authorize"), loginPageData{Title: "Anmelden", Heading: "Anmelden"})
	if strings.Contains(body, "<b>X</b>") || !strings.Contains(body, "&lt;b&gt;X&lt;/b&gt;") {
		t.Error("app name not escaped")
	}
}

func TestServeThemeCSS(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	rec := httptest.NewRecorder()
	ServeThemeCSS(rec, tenantRequest("GET", "/theme.css?v=3"))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("theme.css: %d %v", rec.Code, rec.Header())
	}
	if rec.Body.String() != string(branding.ThemeCSS(kanbanBrand.Theme)) {
		t.Errorf("body differs from branding.ThemeCSS")
	}
}

func TestServeLogoSVGHeaders(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand, logo: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), logoTyp: "image/svg+xml"})
	rec := httptest.NewRecorder()
	ServeLogo(rec, tenantRequest("GET", "/logo?v=3"))
	h := rec.Header()
	if rec.Code != http.StatusOK || h.Get("Content-Type") != "image/svg+xml" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("svg logo: %d %v", rec.Code, h)
	}
}

func TestServeLogoMissing(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	rec := httptest.NewRecorder()
	ServeLogo(rec, tenantRequest("GET", "/logo"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing logo: %d", rec.Code)
	}
}

// theme.css also depends on code (defaults, contrast); its URL must change
// with the generated output, not only with the tenant's edits.
func TestThemeURLCarriesContentHash(t *testing.T) {
	useBranding(t, fakeBranding{b: kanbanBrand})
	body := renderWith(t, tenantRequest("GET", "/authorize"), loginPageData{Title: "Anmelden", Heading: "Anmelden"})
	sum := sha256.Sum256(branding.ThemeCSS(kanbanBrand.Theme))
	if want := `/t/kanban/auth/theme.css?v=3-` + hex.EncodeToString(sum[:])[:8]; !strings.Contains(body, want) {
		t.Errorf("theme URL lacks content hash, want %s", want)
	}
}

// A provider error must not be cached as an empty theme.
func TestServeThemeCSSProviderErrorIsNotCached(t *testing.T) {
	useBranding(t, fakeBranding{err: errors.New("db down")})
	rec := httptest.NewRecorder()
	ServeThemeCSS(rec, tenantRequest("GET", "/theme.css?v=3"))
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("provider error: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestRenderBrandingPreviewInlinesTheme(t *testing.T) {
	rec := httptest.NewRecorder()
	RenderBrandingPreview(rec, tenantRequest("POST", "/admin/branding/preview"), kanbanBrand)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("preview: %d %v", rec.Code, rec.Header())
	}
	for _, want := range []string{"<style>", "--color-primary:#0f6b5c", "<title>Anmelden – Kanban</title>", "weiter zu Beispiel-App", `name="csrf_token" value=""`, `src="/t/kanban/auth/logo?v=3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("preview missing %q", want)
		}
	}
	if strings.Contains(body, "theme.css") {
		t.Error("preview must inline the theme, not link theme.css")
	}
}
