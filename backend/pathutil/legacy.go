package pathutil

import (
	"log"
	"net/http"
	"strings"
)

// LegacyRedirects maps old path segments to their new domain prefix.
// Applied to requests under /t/{slug}/<old>/... when <old> is not already
// a domain prefix (/auth, /marketing).
var LegacyRedirects = map[string]string{
	"/track/":        "/marketing",
	"/px/":           "/marketing",
	"/click/":        "/marketing",
	"/unsubscribe/":  "/marketing",
	"/activate/":     "/auth",
	"/forgot-password": "/auth",
	"/reset-password/": "/auth",
	// IAM endpoints moved to /auth prefix by PR #161
	"/login":          "/auth",
	"/register":       "/auth",
	"/token":          "/auth",
	"/authorize":      "/auth",
	"/userinfo":       "/auth",
	"/jwks":           "/auth",
	"/revoke":         "/auth",
	"/clients":        "/auth",
	"/password":       "/auth",
	"/admin/users":    "/auth",
	"/admin/users/":   "/auth",
	"/admin/clients":  "/auth",
	"/admin/clients/": "/auth",
	"/.well-known/":   "/auth",
}

// LegacyTarget returns the path LegacyRedirectMiddleware redirects path to,
// and false when path is not a legacy path.
func LegacyTarget(p string) (string, bool) {
	if !strings.HasPrefix(p, "/t/") {
		return "", false
	}
	rest := strings.TrimPrefix(p, "/t/")
	idx := strings.Index(rest, "/")
	if idx <= 0 {
		return "", false
	}
	slug := rest[:idx]
	remainder := rest[idx:]
	if strings.HasPrefix(remainder, "/auth/") || strings.HasPrefix(remainder, "/marketing/") {
		return "", false
	}
	for prefix, domain := range LegacyRedirects {
		if strings.HasPrefix(remainder, prefix) {
			return "/t/" + slug + domain + remainder, true
		}
	}
	return "", false
}

// LegacyRedirectMiddleware rewrites /t/{slug}/<old>/... to /t/{slug}/<domain>/<old>/...
// with HTTP 308. Passes through non-matching requests.
func LegacyRedirectMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, ok := LegacyTarget(r.URL.Path)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		log.Printf("DEPRECATED legacy path %s %s → %s; update clients to use new path", r.Method, r.URL.Path, target)
		http.Redirect(w, r, target, http.StatusPermanentRedirect) // 308
	})
}
