package csrf

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"os"
	"strings"

	"github.com/jenslaufer/launch-kit/pathutil"
)

const (
	CookieName = "csrf_token"
	HeaderName = "X-CSRF-Token"
)

func generateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("csrf: crypto/rand failure: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Middleware enforces CSRF protection for state-changing requests.
// Safe methods (GET, HEAD, OPTIONS) get a CSRF cookie set.
// Unsafe methods require the X-CSRF-Token header to match the cookie.
// Bearer-authenticated requests are exempt (API clients, not browsers).
// Paths in exempt are skipped (exact match or prefix match).
func Middleware(exempt ...string) func(http.Handler) http.Handler {
	return Guard("", exempt...)
}

// Guard is Middleware that checks the token only on requests carrying the
// sessionCookie. Without it the browser sends no ambient credential, so a
// forged request gains nothing; the handler's own auth answers instead (a
// credential-less API call gets 401, not a CSRF 403). "" checks every request.
func Guard(sessionCookie string, exempt ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Safe methods: set token cookie and pass through
			if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
				if _, err := r.Cookie(CookieName); err != nil {
					http.SetCookie(w, &http.Cookie{
						Name:     CookieName,
						Value:    generateToken(),
						Path:     "/",
						HttpOnly: true,
						Secure:   os.Getenv("DISABLE_SECURE_COOKIE") != "true",
						SameSite: http.SameSiteStrictMode,
					})
				}
				next.ServeHTTP(w, r)
				return
			}

			// Bearer-authenticated requests are exempt (API tokens, not browser sessions)
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				next.ServeHTTP(w, r)
				return
			}

			// Exempt paths skip CSRF validation. Match against both the raw path
			// and its tenant/domain-stripped form so a domain-prefixed request
			// like /marketing/public/lead-capture (or /t/{slug}/marketing/...)
			// matches an exempt entry registered as /public/lead-capture.
			path := r.URL.Path
			stripped := pathutil.StripTenantAndDomain(path)
			for _, prefix := range exempt {
				if path == prefix || strings.HasPrefix(path, prefix) ||
					stripped == prefix || strings.HasPrefix(stripped, prefix) {
					next.ServeHTTP(w, r)
					return
				}
			}

			if sessionCookie != "" {
				if c, err := r.Cookie(sessionCookie); err != nil || c.Value == "" {
					next.ServeHTTP(w, r)
					return
				}
			}

			// Unsafe methods: validate CSRF token
			cookie, err := r.Cookie(CookieName)
			if err != nil || cookie.Value == "" {
				http.Error(w, "CSRF token missing", http.StatusForbidden)
				return
			}

			headerToken := r.Header.Get(HeaderName)
			if headerToken == "" || subtle.ConstantTimeCompare([]byte(headerToken), []byte(cookie.Value)) != 1 {
				http.Error(w, "CSRF token invalid", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
