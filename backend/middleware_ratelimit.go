package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/pathutil"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// confirmPathPrefix is the double-opt-in confirm route (/confirm/{token}).
const confirmPathPrefix = "/confirm/"

// publicConfirmPath is the JSON confirm endpoint for a tenant's own
// confirmation page (#467); it shares the confirm bucket.
const publicConfirmPath = "/public/confirm"

// mailLinkPath is the shared limiter key of the password forms behind mail
// links (/activate/, /reset-password/, /verify-email/). A valid link stays
// valid after a refused password, and each attempt may ask the breach list.
const mailLinkPath = "#mail-link"

// introspectPath and clientAuthPath are the limiter keys of /introspect. The
// handler charges them (IntrospectAllowed): only it knows whether the caller
// is the app.
const (
	introspectPath = "#introspect"
	clientAuthPath = "#client-auth"
)

func isMailLink(path string) bool {
	return strings.HasPrefix(path, "/activate/") || strings.HasPrefix(path, "/reset-password/") || strings.HasPrefix(path, "/verify-email/")
}

// rateLimitEntry tracks request tokens for a single IP+endpoint key.
type rateLimitEntry struct {
	tokens    float64
	lastCheck time.Time
}

// RateLimiter enforces per-IP+endpoint request limits using a token bucket.
//
// A single mutex guards the entries map and every rateLimitEntry it holds, so
// allow() and the background cleanup never touch entry state concurrently. This
// is intentionally simple — at this request volume a global lock is cheaper
// than the per-key bookkeeping it replaces, and it removes a class of races
// where an entry could be observed or deleted while another goroutine mutated
// it under a different lock.
type RateLimiter struct {
	limits  map[string]float64         // endpoint → requests per minute
	mu      sync.Mutex                 // guards entries and every *rateLimitEntry
	entries map[string]*rateLimitEntry // key (ip|path) → entry
	ttl     time.Duration
	stop    chan struct{}

	// trustedProxies, when non-empty, enables deriving the client IP from
	// X-Forwarded-For. Empty = anti-spoofing default (RemoteAddr only).
	trustedProxies []*net.IPNet

	// TenantExists reports whether a tenant slug resolves. A request whose
	// tenant does not resolve charges no account bucket. nil skips the check.
	TenantExists func(slug string) bool
	// TenantID resolves a slug to its tenant id for the branded 429 page;
	// "" when unknown. nil leaves the page unbranded.
	TenantID func(slug string) string
}

// NewRateLimiter creates a rate limiter with the given per-endpoint limits
// (requests per minute). It starts a background goroutine that purges stale
// entries every minute.
//
// If TRUSTED_PROXIES is set (comma-separated IPs or CIDRs), the limiter trusts
// X-Forwarded-For from those hops and derives the real client IP from the
// rightmost untrusted hop. Unset = spoofing-safe RemoteAddr behavior.
func NewRateLimiter(limits map[string]float64, ttl time.Duration) *RateLimiter {
	rl := &RateLimiter{
		limits:         limits,
		entries:        make(map[string]*rateLimitEntry),
		ttl:            ttl,
		stop:           make(chan struct{}),
		trustedProxies: parseTrustedProxies(os.Getenv("TRUSTED_PROXIES")),
	}
	go rl.cleanup()
	return rl
}

// Stop halts the background cleanup goroutine.
func (rl *RateLimiter) Stop() {
	close(rl.stop)
}

// cleanup removes entries older than ttl every minute.
func (rl *RateLimiter) cleanup() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-rl.stop:
			return
		case <-ticker.C:
			rl.purgeStale(time.Now())
		}
	}
}

// purgeStale deletes every entry whose lastCheck is older than ttl, holding the
// mutex so it never races with allow().
func (rl *RateLimiter) purgeStale(now time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for key, e := range rl.entries {
		if now.Sub(e.lastCheck) > rl.ttl {
			delete(rl.entries, key)
		}
	}
}

// allow checks whether a request from ip to path is allowed.
// Returns (allowed, secondsUntilNextToken).
func (rl *RateLimiter) allow(ip, path string) (bool, int) {
	limit, ok := rl.limits[path]
	if !ok {
		return true, 0
	}

	key := ip + "|" + path
	now := time.Now()
	rate := limit / 60.0 // tokens per second

	rl.mu.Lock()
	defer rl.mu.Unlock()

	e, ok := rl.entries[key]
	if !ok {
		rl.entries[key] = &rateLimitEntry{
			tokens:    limit - 1, // consume one token immediately
			lastCheck: now,
		}
		return true, 0
	}

	elapsed := now.Sub(e.lastCheck).Seconds()
	e.tokens += elapsed * rate
	if e.tokens > limit {
		e.tokens = limit
	}
	e.lastCheck = now

	if e.tokens < 1 {
		retryAfter := int((1-e.tokens)/rate) + 1
		return false, retryAfter
	}

	e.tokens--
	return true, 0
}

// maxEmailLen is the longest address an account can have (RFC 5321 path).
const maxEmailLen = 254

// accountKey is the bucket key for one email within one tenant, so tenants
// never share an account budget. Slugs contain no ":", so keys cannot collide.
func accountKey(slug, email string) string {
	return "acct:" + slug + ":" + strings.ToLower(email)
}

// PasswordAttemptAllowed charges one password-change attempt to the account
// (tenant + user) at the /password rate. ChangePassword calls it after the
// token is verified; the middleware cannot, as it runs before that.
func (rl *RateLimiter) PasswordAttemptAllowed(tenantID, userID string) (bool, int) {
	return rl.allow("pwd:"+tenantID+":"+userID, "/password")
}

// IntrospectAllowed charges an authenticated call to the app, wherever it
// comes from, so apps on one server do not share a budget. Any other call is
// charged to its IP and the client it names, at the /token rate: checking a
// secret is slow, and nobody should get many guesses.
func (rl *RateLimiter) IntrospectAllowed(r *http.Request, clientID string, authenticated bool) (bool, int) {
	if authenticated {
		return rl.allow("client:"+clientID, introspectPath)
	}
	return rl.allow(rl.clientIP(r)+"|"+clientID, clientAuthPath)
}

// accountPath picks the bucket for the per-account dimension. /login and
// /authorize check the same passwords, so they share one account budget.
// ssoAuthorizePath is the limiter key of GET /authorize with an SSO session.
const ssoAuthorizePath = "/authorize#sso"

func hasSessionCookie(r *http.Request) bool {
	c, err := r.Cookie(iam.SessionCookie)
	return err == nil && c.Value != ""
}

func (rl *RateLimiter) accountPath(path string) string {
	if _, ok := rl.limits["/login"]; ok && path == "/authorize" {
		return "/login"
	}
	return path
}

// parseTrustedProxies parses a comma-separated list of IPs and CIDRs into
// networks. Bare IPs become single-address networks. Invalid entries are
// skipped with a startup warning — a silently dropped entry would otherwise
// disable per-client limiting behind the proxy with no signal.
func parseTrustedProxies(raw string) []*net.IPNet {
	var nets []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "/") {
			if _, n, err := net.ParseCIDR(part); err == nil {
				nets = append(nets, n)
			} else {
				log.Printf("WARNING: TRUSTED_PROXIES entry %q is not a valid CIDR, skipped", part)
			}
			continue
		}
		if ip := net.ParseIP(part); ip != nil {
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
		} else {
			log.Printf("WARNING: TRUSTED_PROXIES entry %q is not a valid IP, skipped", part)
		}
	}
	return nets
}

// isTrustedProxy reports whether ipStr falls within any configured trusted
// proxy network.
func (rl *RateLimiter) isTrustedProxy(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	for _, n := range rl.trustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP extracts the client IP used for rate limiting.
//
// With no trusted proxies configured it returns the direct peer (RemoteAddr)
// and ignores X-Forwarded-For, so a client cannot raise its own limits by
// spoofing the header. When TRUSTED_PROXIES is configured and the direct peer
// is one of them, it walks the X-Forwarded-For chain from right to left and
// returns the first untrusted hop — the real client. Spoofed leftmost entries
// are ignored because a trusted proxy always appends the true peer on the right.
func (rl *RateLimiter) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	if len(rl.trustedProxies) == 0 {
		return host
	}

	// Chain as seen by the server: XFF entries (left→right), then the direct
	// peer. Walk from the right, skipping trusted hops; the first untrusted hop
	// is the real client.
	chain := parseForwardedFor(r.Header.Get("X-Forwarded-For"))
	chain = append(chain, host)
	for i := len(chain) - 1; i >= 0; i-- {
		if !rl.isTrustedProxy(chain[i]) {
			return chain[i]
		}
	}

	// Every hop is trusted (e.g. a caller inside the trusted network itself).
	// Fail closed: use the direct peer, NOT the leftmost XFF entry — that one
	// is client-supplied, and a trusted-network caller could rotate it to mint
	// arbitrary buckets and evade its own rate limit.
	return host
}

// parseForwardedFor splits an X-Forwarded-For header into trimmed IP strings.
// Entries that are not IPs are dropped: the header is client-supplied, and a
// value like "pwd:<tenant>:<user>" must never become a rate-limit bucket key.
func parseForwardedFor(header string) []string {
	if header == "" {
		return nil
	}
	parts := strings.Split(header, ",")
	ips := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); net.ParseIP(p) != nil {
			ips = append(ips, p)
		}
	}
	return ips
}

// peekEmail extracts the "email" field for account-dimension rate limiting,
// then restores r.Body so the downstream handler can still read it in full.
// It must parse the body exactly like the handler of path does, or a request
// shaped for one parser and not the other skips the account budget:
// /authorize reads a urlencoded form (PostFormValue); /forgot-password and
// /register read that form when iam.IsFormPost, else JSON; /login always decodes JSON
// (DecodeJSON), whatever the Content-Type says. JSON ignores trailing bytes;
// the form takes the first email.
//
// It reads as far as the handler does — iam.MaxFormBody for the /authorize
// form, iam.MaxBodySize otherwise — so no email the handler sees lies past the
// peek.
//
// It fails open on the account dimension: a parse error or an empty email
// returns "" and the caller falls back to IP-only limiting. A malformed body
// is the handler's error to report — never a reason to reject here. The body
// is restored on every path: the handler reads the peeked bytes followed by
// the unread rest, so its own size limits apply as if nothing had peeked.
func peekEmail(r *http.Request, path string) string {
	if r.Body == nil || path == "/authorize" && !iam.IsFormPost(r) {
		return "" // a non-form /authorize: the handler sees no credentials either
	}
	// Parse buf even after a read error: the handler reads these bytes too,
	// then hits the same error.
	limit := int64(iam.MaxBodySize)
	if path == "/authorize" {
		limit = iam.MaxFormBody
	}
	buf, _ := io.ReadAll(io.LimitReader(r.Body, limit))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
	if path == "/authorize" || (path == "/forgot-password" || path == "/register") && iam.IsFormPost(r) {
		form, err := url.ParseQuery(string(buf))
		if err != nil {
			return ""
		}
		return form.Get("email")
	}
	var payload struct {
		Email string `json:"email"`
	}
	if json.NewDecoder(bytes.NewReader(buf)).Decode(&payload) != nil {
		return ""
	}
	return payload.Email
}

// Middleware returns an http.Handler that enforces rate limits on configured
// endpoints and passes all other requests through unchanged.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A legacy path only answers 308; the client's request to the
		// target is charged, so charging this one too would halve the budget.
		if _, legacy := pathutil.LegacyTarget(r.URL.Path); legacy {
			next.ServeHTTP(w, r)
			return
		}
		path := pathutil.StripTenantAndDomain(r.URL.Path)
		// Every confirm token shares one bucket, hosted page or public
		// endpoint alike: a fresh token or another path buys no guesses.
		if strings.HasPrefix(path, confirmPathPrefix) || path == publicConfirmPath {
			path = confirmPathPrefix
		}
		if isMailLink(path) {
			path = mailLinkPath
		}

		// GET /authorize with an SSO session mints a code without a password
		// check, so it spends its own budget (rate of /token).
		if path == "/authorize" && r.Method == http.MethodGet && hasSessionCookie(r) {
			path = ssoAuthorizePath
		}
		// GET /authorize without a session, GET /forgot-password, GET
		// /register and GET on a mail link only render a form, GET /password
		// is a 405; just the POST spends the budget.
		postOnly := path == "/authorize" || path == "/forgot-password" || path == "/register" || path == "/password" || path == "/two-factor" || path == "/api-keys" || path == mailLinkPath
		if _, isLimited := rl.limits[path]; isLimited && (!postOnly || r.Method == http.MethodPost) {
			ip := rl.clientIP(r)
			allowed, retryAfter := rl.allow(ip, path)

			// Auth endpoints get a second, account-keyed budget so distributed
			// credential stuffing (many IPs, one account) is throttled even when
			// every IP has a fresh bucket. Only when the IP dimension already
			// passed — a failed IP check is rejected regardless — and only for
			// a tenant that exists, so made-up slugs spend no account budget.
			// The sign-up form mails the address it names, so it gets the
			// account budget too; the JSON /register keeps IP-only limiting.
			accountLimited := path == "/login" || path == "/authorize" || path == "/forgot-password" || path == "/register" && iam.IsFormPost(r)
			if allowed && r.Method == http.MethodPost && accountLimited {
				slug := pathutil.TenantSlug(r.URL.Path)
				if rl.TenantExists == nil || rl.TenantExists(slug) {
					// An email past 254 bytes matches no account; keying a
					// bucket on it would pin up to 1 MB per request.
					if email := peekEmail(r, path); email != "" && len(email) <= maxEmailLen {
						allowed, retryAfter = rl.allow(accountKey(slug, email), rl.accountPath(path))
					}
				}
			}

			if !allowed {
				w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
				// Only the hosted forms and the logout navigation are browser
				// pages. /token is urlencoded too (RFC 6749) but its clients
				// expect OAuth JSON; so do JSON posts to /forgot-password.
				browserPath := path == "/authorize" || path == ssoAuthorizePath || path == "/logout" || path == confirmPathPrefix || path == "/two-factor" || path == "/api-keys"
				formPath := path == "/forgot-password" || path == "/register" || path == mailLinkPath
				if browserPath && iam.IsBrowserForm(r) || formPath && iam.IsFormPost(r) {
					iam.RenderTooManyRequests(w, rl.withTenant(r))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				json.NewEncoder(w).Encode(map[string]string{
					"error":             "too_many_requests",
					"error_description": "rate limit exceeded",
				})
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// withTenant puts the path's tenant into the context, so the 429 page renders
// with its branding: the limiter runs before tenant.Middleware.
func (rl *RateLimiter) withTenant(r *http.Request) *http.Request {
	slug := pathutil.TenantSlug(r.URL.Path)
	if rl.TenantID == nil || slug == "" {
		return r
	}
	id := rl.TenantID(slug)
	if id == "" {
		return r
	}
	return r.WithContext(tenantctx.WithSlug(tenantctx.WithID(r.Context(), id), slug))
}
