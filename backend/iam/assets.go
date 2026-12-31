package iam

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/jenslaufer/launch-kit/branding"
)

// authCSS is the compiled stylesheet of the hosted auth pages, built from
// styles/auth.css by scripts/build-css.sh. authJS adds the password toggle
// and keeps the API key form from being sent twice.
// Both are the same for every tenant, so they live on the platform path,
// which every page links absolutely.
//
//go:embed static/auth.css
var authCSS []byte

//go:embed static/auth.js
var authJS []byte

var (
	authCSSURL = versionedURL("/platform/assets/auth.css", authCSS)
	authJSURL  = versionedURL("/platform/assets/auth.js", authJS)
)

// versionedURL appends a content hash, so a deploy busts caches without a
// cache lifetime trade-off.
func versionedURL(path string, body []byte) string {
	sum := sha256.Sum256(body)
	return path + "?v=" + hex.EncodeToString(sum[:])[:12]
}

// AuthCSSURL returns the stylesheet URL with its content hash.
func AuthCSSURL() string { return authCSSURL }

// AuthJSURL returns the script URL with its content hash.
func AuthJSURL() string { return authJSURL }

// ServeAuthCSS and ServeAuthJS serve the embedded assets. The ?v= parameter
// is ignored: a page cached before a deploy still gets current files.
var (
	ServeAuthCSS = serveAsset("text/css; charset=utf-8", authCSS)
	ServeAuthJS  = serveAsset("text/javascript; charset=utf-8", authJS)
)

func serveAsset(contentType string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(body)
	}
}

// fonts are the self-hosted woff2 files tenant themes may use (see
// branding.ResolveFontStack). OFL license texts sit next to them.
//
//go:embed static/fonts/*.woff2
var fontsFS embed.FS

var fontNames = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range branding.FontFileNames() {
		m[n] = true
	}
	return m
}()

// ServeFont serves /assets/fonts/<name>.woff2 for the names the branding
// font registry lists, nothing else.
func ServeFont(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/assets/fonts/")
	if !fontNames[name] {
		http.NotFound(w, r)
		return
	}
	data, err := fontsFS.ReadFile("static/fonts/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	// The admin preview is a sandboxed srcdoc iframe with an opaque origin;
	// its @font-face loads are CORS requests. Fonts are public and static.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}
