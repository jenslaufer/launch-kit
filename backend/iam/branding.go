package iam

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"sync/atomic"

	"github.com/jenslaufer/launch-kit/branding"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// BrandingProvider supplies a tenant's branding to the hosted pages.
// tenant.Store implements it.
type BrandingProvider interface {
	GetBranding(tenantID string) (branding.Branding, error)
	GetLogo(tenantID string) ([]byte, string, error)
}

// brandingSource is package-level because pages are also rendered outside an
// iam.Handler (rate limiter, marketing unsubscribe). nil renders defaults.
var brandingSource atomic.Pointer[BrandingProvider]

// SetBrandingProvider wires the provider at startup; nil removes it.
func SetBrandingProvider(p BrandingProvider) {
	if p == nil {
		brandingSource.Store(nil)
		return
	}
	brandingSource.Store(&p)
}

// currentBranding returns the request tenant's branding. ok is false without
// a provider or tenant; err reports a failed lookup.
func currentBranding(r *http.Request) (b branding.Branding, ok bool, err error) {
	p := brandingSource.Load()
	tid := tenantctx.FromContext(r.Context())
	if p == nil || tid == "" {
		return b, false, nil
	}
	if b, err = (*p).GetBranding(tid); err != nil {
		log.Printf("[iam.branding] tenant=%q: %v", tid, err)
		return b, false, err
	}
	return b, true, nil
}

// brandView is what the layout renders around a page.
type brandView struct {
	AppName, LogoURL, ThemeURL, ImprintURL, PrivacyURL, TermsURL string
}

const defaultAppName = "launch-kit"

func brandFor(r *http.Request) brandView {
	return authCtxFor(r).brand
}

func viewFor(r *http.Request, b branding.Branding) brandView {
	v := brandView{AppName: b.DisplayName(), ImprintURL: b.ImprintURL, PrivacyURL: b.PrivacyURL, TermsURL: b.TermsURL}
	if v.AppName == "" {
		v.AppName = defaultAppName
	}
	base := "/t/" + tenantctx.SlugFromContext(r.Context()) + "/auth/"
	ver := "?v=" + strconv.Itoa(b.Version)
	if b.HasLogo {
		v.LogoURL = base + "logo" + ver
	}
	if len(b.Theme) > 0 {
		// The generated CSS also depends on code (defaults, contrast rules),
		// so its hash joins the version: a deploy busts the immutable cache.
		sum := sha256.Sum256(branding.ThemeCSS(b.Theme))
		v.ThemeURL = base + "theme.css" + ver + "-" + hex.EncodeToString(sum[:])[:8]
	}
	return v
}

// RenderBrandingPreview renders the login page with sample data and the given
// (possibly unsaved) branding. The theme CSS is inlined, so the admin UI can
// show the page in a sandboxed srcdoc iframe without loading anything framed.
func RenderBrandingPreview(w http.ResponseWriter, r *http.Request, b branding.Branding) {
	view := viewFor(r, b)
	view.ThemeURL = ""
	t := textsFor(b.Lang())
	page := loginPageData{Title: t.get("sign_in"), Heading: t.get("sign_in"), ClientName: t.get("preview.client"), Email: t.get("preview.email"), ForgotURL: "#"}
	renderLayout(w, http.StatusOK, layoutData{Title: page.Title, Lang: b.Lang(), Brand: view, Page: page, InlineThemeCSS: template.CSS(branding.ThemeCSS(b.Theme))})
}

// ServeThemeCSS serves the tenant's generated theme.css (empty without a
// theme). The URL carries ?v=<brand_version>, so it caches immutably.
func ServeThemeCSS(w http.ResponseWriter, r *http.Request) {
	b, _, err := currentBranding(r)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(branding.ThemeCSS(b.Theme))
}

// ServeLogo serves the tenant's logo. An SVG opened directly runs under a
// CSP that blocks scripts and any load.
func ServeLogo(w http.ResponseWriter, r *http.Request) {
	p := brandingSource.Load()
	tid := tenantctx.FromContext(r.Context())
	if p == nil || tid == "" {
		http.NotFound(w, r)
		return
	}
	data, typ, err := (*p).GetLogo(tid)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if typ == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	_, _ = w.Write(data)
}
