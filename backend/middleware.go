package main

import (
	"log"
	"net/http"
	"runtime/debug"
	"strings"
)

// RecoveryMiddleware is the outermost layer of the HTTP chain. It recovers from
// any panic in a downstream handler or middleware, logs the panic value + stack
// (with the request method and path for diagnosability), and writes a clean 500
// instead of dropping the connection. Without it, a panic in any reachable
// handler skips the response and the security headers — a cheap availability/DoS
// hazard. Because it wraps SecurityHeadersMiddleware, the recovered 500 still
// carries the security headers already written before the panic.
func RecoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &recoveryWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recovered: %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				// Guard against a double-write: if the handler already began
				// writing a response before panicking, WriteHeader on an
				// already-committed response only logs a superfluous-call
				// warning, so write the 500 only when nothing has been sent.
				if !rw.wroteHeader {
					http.Error(rw, "internal server error", http.StatusInternalServerError)
				}
			}
		}()
		next.ServeHTTP(rw, r)
	})
}

// recoveryWriter wraps http.ResponseWriter to record whether the response has
// been committed, so RecoveryMiddleware can avoid a superfluous WriteHeader.
type recoveryWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *recoveryWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *recoveryWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("X-Permitted-Cross-Domain-Policies", "none")
		next.ServeHTTP(w, r)
	})
}

func CORSMiddleware(origins string) func(http.Handler) http.Handler {
	allowed := map[string]bool{}
	wildcard := origins == "*"
	if !wildcard {
		for _, o := range strings.Split(origins, ",") {
			o = strings.TrimSpace(o)
			if o != "" {
				allowed[o] = true
			}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			// The response varies by Origin on every branch — including the
			// denied branch that writes no ACAO — so shared caches never serve
			// one origin's decision to another.
			w.Header().Set("Vary", "Origin")
			// Public marketing endpoints are intentionally cross-origin (form
			// embeds on arbitrary tenant websites) and accept no credentials —
			// wildcard regardless of configured origins.
			//
			// OIDC token/discovery endpoints (/auth/token, /auth/jwks,
			// /auth/userinfo, /auth/revoke, /auth/.well-known/*) are called by
			// SPA OIDC clients from arbitrary registered redirect_uri origins.
			// Bearer/PKCE replaces same-origin as the auth boundary — wildcard
			// CORS is the spec-correct behavior.
			if isPublicMarketingPath(r.URL.Path) || isPublicOIDCPath(r.URL.Path) {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else if wildcard {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else if allowed[origin] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CSRF-Token")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// isPublicMarketingPath returns true for paths intended to accept anonymous
// cross-origin requests (e.g. /marketing/public/lead-capture, with or without
// a /t/{slug} tenant prefix).
func isPublicMarketingPath(path string) bool {
	return strings.Contains(path, "/marketing/public/")
}

// isPublicOIDCPath returns true for OIDC endpoints that SPA clients must reach
// from any registered redirect_uri origin. These endpoints are token-protected
// or stateless (no cookies) — same-origin is not the security boundary.
//
// Matches per RFC 8414 / OIDC Core: token exchange, key set, userinfo,
// revocation, and discovery. Does NOT include /authorize, /login, /register
// which are user-facing HTML forms reached via navigation (not fetch).
func isPublicOIDCPath(path string) bool {
	return strings.HasSuffix(path, "/auth/token") ||
		strings.HasSuffix(path, "/auth/jwks") ||
		strings.HasSuffix(path, "/auth/userinfo") ||
		strings.HasSuffix(path, "/auth/revoke") ||
		strings.Contains(path, "/auth/.well-known/")
}
