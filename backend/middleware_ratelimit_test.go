package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jenslaufer/launch-kit/branding"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/pathutil"
	"github.com/jenslaufer/launch-kit/tenant"
)

func newTestRateLimiter() *RateLimiter {
	return NewRateLimiter(map[string]float64{
		"/login":           10,
		"/register":        5,
		"/forgot-password": 3,
		"/token":           20,
	}, 5*time.Minute)
}

func rateLimitedHandler(rl *RateLimiter) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return rl.Middleware(mux)
}

// hasEntry reports whether an entry exists for key, guarded by the mutex.
func hasEntry(rl *RateLimiter, key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	_, ok := rl.entries[key]
	return ok
}

func TestRateLimitAllowsUnderLimit(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, w.Code)
		}
	}
}

func TestRateLimitBlocksOverLimit(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	// 11th request should be blocked
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "1.2.3.4:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("got %d, want 429", w.Code)
	}

	var body map[string]string
	json.NewDecoder(w.Body).Decode(&body)
	if body["error"] != "too_many_requests" {
		t.Fatalf("got error %q, want too_many_requests", body["error"])
	}
}

func TestRateLimitPerIP(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	// Exhaust limit for IP A
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "1.1.1.1:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	// IP B should still be allowed
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "2.2.2.2:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("different IP got %d, want 200", w.Code)
	}
}

func TestRateLimitRetryAfterHeader(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "1.2.3.4:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("got %d, want 429", w.Code)
	}
	ra := w.Header().Get("Retry-After")
	if ra == "" {
		t.Fatal("missing Retry-After header")
	}
}

func TestRateLimitAutoCleanup(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{
		"/login": 10,
	}, 50*time.Millisecond) // short TTL for testing
	defer rl.Stop()

	// Create an entry
	rl.allow("1.2.3.4", "/login")

	// Verify entry exists
	if !hasEntry(rl, "1.2.3.4|/login") {
		t.Fatal("entry should exist")
	}

	// Wait for the entry to age past the TTL, then trigger the same purge the
	// background ticker performs (we can't wait for the 1-minute ticker in tests).
	time.Sleep(100 * time.Millisecond)
	rl.purgeStale(time.Now())

	if hasEntry(rl, "1.2.3.4|/login") {
		t.Fatal("entry should have been cleaned up")
	}
}

// TestClientIPNoPort verifies clientIP returns the full RemoteAddr string when
// it contains no port (net.SplitHostPort fails on bare IP addresses).
func TestClientIPNoPort(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "1.2.3.4" // no port — SplitHostPort will fail
	got := rl.clientIP(req)
	if got != "1.2.3.4" {
		t.Errorf("clientIP = %q, want %q", got, "1.2.3.4")
	}
}

// TestRateLimitTokenCap verifies that the token bucket cap logic is executed:
// we seed an entry whose lastCheck is 2 minutes in the past so that the
// token refill calculation would exceed the limit, triggering the cap branch.
func TestRateLimitTokenCap(t *testing.T) {
	rl := newTestRateLimiter() // limit for /login = 10
	defer rl.Stop()

	// Inject a stale entry: tokens almost at limit, lastCheck 2 minutes ago.
	// On the next allow() call the refill will overshoot the cap.
	rl.mu.Lock()
	rl.entries["9.8.7.6|/login"] = &rateLimitEntry{
		tokens:    8.0,
		lastCheck: time.Now().Add(-2 * time.Minute),
	}
	rl.mu.Unlock()

	allowed, _ := rl.allow("9.8.7.6", "/login")
	if !allowed {
		t.Error("expected allow=true for a refilled bucket, got false")
	}
}

// TestRateLimitAllowsUnknownPath verifies that allow() returns (true, 0) for
// a path that is not in the limits map — the !ok fast-return branch.
func TestRateLimitAllowsUnknownPath(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	allowed, retry := rl.allow("1.2.3.4", "/not-rate-limited")
	if !allowed {
		t.Error("allow() = false for unknown path, want true")
	}
	if retry != 0 {
		t.Errorf("allow() retryAfter = %d, want 0", retry)
	}
}

// TestRateLimitTenantPathStrip verifies that the Middleware strips the
// /t/{slug}/auth/ prefix before checking rate-limit rules, so
// /t/acme/auth/login is treated as /login and subject to the login rate limit.
func TestRateLimitTenantPathStrip(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/t/acme/auth/login", nil)
		req.RemoteAddr = "5.6.7.8:9999"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	req := httptest.NewRequest(http.MethodPost, "/t/acme/auth/login", nil)
	req.RemoteAddr = "5.6.7.8:9999"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Errorf("tenant path got %d, want 429 after exhausting login limit", w.Code)
	}
}

func TestRateLimitMarketingPathNotLimited(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 50; i++ {
		req := httptest.NewRequest(http.MethodPost, "/t/acme/marketing/admin/contacts", nil)
		req.RemoteAddr = "5.6.7.8:9999"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code == http.StatusTooManyRequests {
			t.Fatal("marketing paths should not be rate-limited")
		}
	}
}

func TestRateLimitIgnoresXFF(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	// Exhaust limit for IP 10.0.0.1
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	// Same IP should be blocked
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("got %d, want 429", w.Code)
	}

	// Different IP should still pass
	req = httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.2:5678"
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("different IP got %d, want 200", w.Code)
	}
}

// --- Item 1: per-account rate limiting ------------------------------------

// bodyEchoHandler routes /login, /forgot-password and /token to a handler that
// reads the request body in full (capturing it via *captured when non-nil) and
// returns 200. It proves the middleware restored the body after peeking.
func bodyEchoHandler(rl *RateLimiter, captured *[]byte) http.Handler {
	mux := http.NewServeMux()
	h := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if captured != nil {
			*captured = b
		}
		w.WriteHeader(http.StatusOK)
	}
	mux.HandleFunc("/login", h)
	mux.HandleFunc("/forgot-password", h)
	mux.HandleFunc("/token", h)
	return rl.Middleware(mux)
}

func postLogin(handler http.Handler, ip, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// TestRateLimitLoginPerAccountManyIPs is the headline item-1 case: the SAME
// account hammered from MANY distinct IPs is throttled once the per-account
// budget is spent, even though every IP has a fresh bucket. Fails before the
// fix — each new IP passes and the account is never throttled.
func TestRateLimitLoginPerAccountManyIPs(t *testing.T) {
	rl := newTestRateLimiter() // /login limit = 10 (IP and account share it)
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	body := `{"email":"victim@example.com"}`
	for i := 0; i < 10; i++ {
		ip := fmt.Sprintf("203.0.113.%d", i+1) // a fresh IP each time
		if code := postLogin(handler, ip, body).Code; code != http.StatusOK {
			t.Fatalf("request %d from %s: got %d, want 200", i+1, ip, code)
		}
	}

	// A brand-new IP: its own bucket is fresh, but the account budget is spent.
	if code := postLogin(handler, "198.51.100.99", body).Code; code != http.StatusTooManyRequests {
		t.Fatalf("account over budget from fresh IP: got %d, want 429", code)
	}
}

// TestRateLimitLoginDifferentEmailsSameIP is the regression guard: distinct
// accounts from the SAME IP still hit the per-IP limit — adding the account
// dimension must not weaken IP limiting.
func TestRateLimitLoginDifferentEmailsSameIP(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		body := fmt.Sprintf(`{"email":"user%d@example.com"}`, i)
		if code := postLogin(handler, "9.9.9.9", body).Code; code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, code)
		}
	}

	// 11th from the same IP (yet another distinct account) is IP-limited.
	if code := postLogin(handler, "9.9.9.9", `{"email":"one-more@example.com"}`).Code; code != http.StatusTooManyRequests {
		t.Fatalf("same IP over budget: got %d, want 429", code)
	}
}

// TestRateLimitLoginBodyReadableByNext is the critical body-restoration check:
// after the middleware peeks the account identifier, the next handler must read
// the FULL original body.
func TestRateLimitLoginBodyReadableByNext(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	var captured []byte
	handler := bodyEchoHandler(rl, &captured)

	body := `{"email":"a@b.com","password":"s3cr3t","extra":"payload"}`
	if code := postLogin(handler, "1.2.3.4", body).Code; code != http.StatusOK {
		t.Fatalf("got %d, want 200", code)
	}
	if string(captured) != body {
		t.Fatalf("handler read body = %q, want %q", string(captured), body)
	}
}

// TestRateLimitLoginMalformedBodyFailsOpen: a malformed JSON body must never be
// rejected by the rate limiter (fail-open on the account dimension), and IP
// limiting must keep working on those requests.
func TestRateLimitLoginMalformedBodyFailsOpen(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	for i := 0; i < 10; i++ {
		if code := postLogin(handler, "7.7.7.7", `{not valid json`).Code; code != http.StatusOK {
			t.Fatalf("malformed request %d: got %d, want 200 (fail-open)", i+1, code)
		}
	}
	// IP dimension still applies even though the account could not be peeked.
	if code := postLogin(handler, "7.7.7.7", `{not valid json`).Code; code != http.StatusTooManyRequests {
		t.Fatalf("IP over budget with malformed bodies: got %d, want 429", code)
	}
}

// TestRateLimitNonAuthPathsNoAccountDimension: /token and /public/lead-capture
// stay IP-only. The same account from many IPs — well past the per-account
// budget — is never throttled, and no account bucket is ever created.
func TestRateLimitNonAuthPathsNoAccountDimension(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{
		"/token":               20,
		"/public/lead-capture": 20,
	}, 5*time.Minute)
	defer rl.Stop()

	mux := http.NewServeMux()
	h := func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}
	mux.HandleFunc("/token", h)
	mux.HandleFunc("/public/lead-capture", h)
	handler := rl.Middleware(mux)

	body := `{"email":"victim@example.com"}`
	for _, path := range []string{"/token", "/public/lead-capture"} {
		for i := 0; i < 25; i++ { // exceeds the per-account budget of 20
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.RemoteAddr = fmt.Sprintf("198.18.0.%d:1234", i+1) // fresh IP each time
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s request %d: got %d, want 200 (no account throttle)", path, i+1, w.Code)
			}
		}
		if hasEntry(rl, "acct:victim@example.com|"+path) {
			t.Fatalf("%s: account bucket must not be created for non-auth path", path)
		}
	}
}

// TestRateLimitForgotPasswordPerAccount confirms the account dimension also
// covers /forgot-password, not just /login.
func TestRateLimitForgotPasswordPerAccount(t *testing.T) {
	rl := newTestRateLimiter() // /forgot-password limit = 3
	defer rl.Stop()
	handler := bodyEchoHandler(rl, nil)

	body := `{"email":"victim@example.com"}`
	post := func(ip string) int {
		req := httptest.NewRequest(http.MethodPost, "/forgot-password", strings.NewReader(body))
		req.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	for i := 0; i < 3; i++ {
		if code := post(fmt.Sprintf("203.0.113.%d", i+1)); code != http.StatusOK {
			t.Fatalf("forgot-password request %d: got %d, want 200", i+1, code)
		}
	}
	// Account budget (3) spent — a fresh IP is still throttled.
	if code := post("198.51.100.42"); code != http.StatusTooManyRequests {
		t.Fatalf("forgot-password account over budget: got %d, want 429", code)
	}
}

// TestRateLimitAccountKeyPurged verifies account entries share the entry store
// and are subject to the same TTL purge as IP entries.
func TestRateLimitAccountKeyPurged(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 10}, 50*time.Millisecond)
	defer rl.Stop()

	rl.allow("acct:victim@example.com", "/login")
	if !hasEntry(rl, "acct:victim@example.com|/login") {
		t.Fatal("account entry should exist")
	}

	time.Sleep(100 * time.Millisecond)
	rl.purgeStale(time.Now())

	if hasEntry(rl, "acct:victim@example.com|/login") {
		t.Fatal("account entry should have been purged after TTL")
	}
}

// --- Data-race coverage ---------------------------------------------------

// TestRateLimitConcurrentAllowCleanup hammers allow() from many goroutines
// while cleanup runs concurrently. The short TTL guarantees the purge loop and
// allow() interleave on the same keys. Run with `go test -race` to detect any
// unsynchronized access to entry state.
func TestRateLimitConcurrentAllowCleanup(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{
		"/login": 1000,
	}, 1*time.Millisecond) // tiny TTL => entries constantly expire mid-flight
	defer rl.Stop()

	const goroutines = 32
	const iterations = 200

	stop := make(chan struct{})
	var purgers sync.WaitGroup
	// A pool of goroutines aggressively purging stale entries, racing allow().
	for p := 0; p < 4; p++ {
		purgers.Add(1)
		go func() {
			defer purgers.Done()
			for {
				select {
				case <-stop:
					return
				default:
					rl.purgeStale(time.Now())
				}
			}
		}()
	}

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			// Rotate over a small key space so allow() and purge contend.
			ips := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"}
			for i := 0; i < iterations; i++ {
				rl.allow(ips[(g+i)%len(ips)], "/login")
			}
		}(g)
	}
	wg.Wait()
	close(stop)
	purgers.Wait()
}

// --- Trusted-proxy client IP ---------------------------------------------

// newProxyTestRateLimiter builds a limiter that trusts the given proxy CIDRs/IPs
// via the TRUSTED_PROXIES env var that NewRateLimiter reads.
func newProxyTestRateLimiter(t *testing.T, trusted string) *RateLimiter {
	t.Setenv("TRUSTED_PROXIES", trusted)
	return newTestRateLimiter()
}

// TestClientIPIgnoresXFFWhenDisabled verifies that with trusted-proxy support
// OFF (default), X-Forwarded-For is ignored and RemoteAddr wins — preserving
// anti-spoofing behavior.
func TestClientIPIgnoresXFFWhenDisabled(t *testing.T) {
	rl := newTestRateLimiter() // TRUSTED_PROXIES unset
	defer rl.Stop()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7") // spoof attempt

	if got := rl.clientIP(req); got != "10.0.0.1" {
		t.Fatalf("clientIP = %q, want %q (XFF must be ignored when disabled)", got, "10.0.0.1")
	}
}

// TestClientIPUsesXFFWhenTrusted verifies the real client IP is taken from the
// rightmost untrusted hop of X-Forwarded-For when the direct peer is a trusted
// proxy.
func TestClientIPUsesXFFWhenTrusted(t *testing.T) {
	rl := newProxyTestRateLimiter(t, "10.0.0.1")
	defer rl.Stop()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.1:1234" // the trusted proxy
	req.Header.Set("X-Forwarded-For", "203.0.113.9")

	if got := rl.clientIP(req); got != "203.0.113.9" {
		t.Fatalf("clientIP = %q, want %q", got, "203.0.113.9")
	}
}

// TestClientIPRightmostUntrustedHop verifies that with a chain of proxies, the
// rightmost UNTRUSTED hop is selected — so a spoofed leftmost XFF value is
// ignored.
func TestClientIPRightmostUntrustedHop(t *testing.T) {
	// Two trusted proxy layers: 10.0.0.0/24 (edge) trusts everything in subnet.
	rl := newProxyTestRateLimiter(t, "10.0.0.0/24")
	defer rl.Stop()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.1:1234" // inner trusted proxy
	// Attacker tried to spoof "1.2.3.4" as the leftmost entry; the real client
	// IP appended by the edge proxy is 203.0.113.50; 10.0.0.2 is an internal hop.
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.50, 10.0.0.2")

	if got := rl.clientIP(req); got != "203.0.113.50" {
		t.Fatalf("clientIP = %q, want %q (rightmost untrusted hop)", got, "203.0.113.50")
	}
}

// TestClientIPDirectPeerNotTrusted verifies that even with TRUSTED_PROXIES set,
// a client connecting directly (peer not in the trusted set) cannot spoof its
// IP via X-Forwarded-For — RemoteAddr is used.
func TestClientIPDirectPeerNotTrusted(t *testing.T) {
	rl := newProxyTestRateLimiter(t, "10.0.0.1")
	defer rl.Stop()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "198.51.100.5:4444"             // direct, untrusted peer
	req.Header.Set("X-Forwarded-For", "203.0.113.9") // spoof attempt

	if got := rl.clientIP(req); got != "198.51.100.5" {
		t.Fatalf("clientIP = %q, want %q (untrusted peer cannot spoof XFF)", got, "198.51.100.5")
	}
}

// TestRateLimitIndependentBucketsBehindProxy verifies that two distinct real
// clients behind the same trusted proxy get INDEPENDENT rate-limit buckets, and
// that the limit still returns 429 per real client when exceeded.
func TestRateLimitIndependentBucketsBehindProxy(t *testing.T) {
	rl := newProxyTestRateLimiter(t, "10.0.0.1")
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	send := func(clientIP string) int {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "10.0.0.1:1234" // same proxy for everyone
		req.Header.Set("X-Forwarded-For", clientIP)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	// Exhaust client A's /login bucket (limit 10).
	for i := 0; i < 10; i++ {
		if code := send("203.0.113.1"); code != http.StatusOK {
			t.Fatalf("client A request %d: got %d, want 200", i+1, code)
		}
	}

	// Client A's 11th request is blocked.
	if code := send("203.0.113.1"); code != http.StatusTooManyRequests {
		t.Fatalf("client A over limit: got %d, want 429", code)
	}

	// Client B (different real IP, same proxy) is unaffected.
	if code := send("203.0.113.2"); code != http.StatusOK {
		t.Fatalf("client B got %d, want 200 (independent bucket)", code)
	}
}

// TestParseTrustedProxies covers valid IPs, CIDRs, IPv6 and invalid entries
// (invalid entries are skipped with a startup warning).
func TestParseTrustedProxies(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"empty", "", 0},
		{"single ip", "10.0.0.1", 1},
		{"cidr", "172.16.0.0/12", 1},
		{"ipv6", "::1", 1},
		{"mixed valid and invalid", "10.0.0.1, not-an-ip, 10.0.0.0/33, 192.168.1.0/24", 2},
		{"only invalid", "caddy, 10.0.0.256", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(parseTrustedProxies(tc.raw)); got != tc.want {
				t.Fatalf("parseTrustedProxies(%q) = %d nets, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

// TestClientIPAllHopsTrusted verifies the fail-closed fallback: when every hop
// (direct peer and all XFF entries) is inside the trusted network, the direct
// peer is used — NOT the client-supplied leftmost XFF entry, which a caller
// inside the trusted network could otherwise rotate to mint arbitrary buckets
// and evade its own rate limit.
func TestClientIPAllHopsTrusted(t *testing.T) {
	rl := newProxyTestRateLimiter(t, "10.0.0.0/8")
	defer rl.Stop()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "10.9.9.9, 10.0.0.2")

	if got := rl.clientIP(req); got != "10.0.0.1" {
		t.Fatalf("clientIP = %q, want %q (direct peer, fail-closed)", got, "10.0.0.1")
	}
}

// TestRateLimitSpoofedXFFCannotEvadeBucketWhenDisabled verifies at the BUCKET
// level that with TRUSTED_PROXIES unset, a caller cannot escape (or lower) its
// own RemoteAddr bucket by rotating X-Forwarded-For: every request from the same
// direct peer shares one bucket regardless of the spoofed header value.
func TestRateLimitSpoofedXFFCannotEvadeBucketWhenDisabled(t *testing.T) {
	rl := newTestRateLimiter() // TRUSTED_PROXIES unset
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	send := func(spoofXFF string) int {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "198.51.100.9:5555" // same real peer for every request
		req.Header.Set("X-Forwarded-For", spoofXFF)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	// Exhaust the /login bucket (limit 10), rotating the spoofed header each time.
	for i := 0; i < 10; i++ {
		if code := send(fmt.Sprintf("203.0.113.%d", i)); code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, code)
		}
	}

	// A brand-new spoofed XFF value must NOT mint a fresh bucket — the peer stays
	// blocked because its RemoteAddr bucket is the only key that counts.
	if code := send("203.0.113.250"); code != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF evaded RemoteAddr bucket: got %d, want 429", code)
	}
}

// TestWarnIfProxyMisconfigured verifies the startup guardrail: a WARNING is
// emitted only when the deployment looks proxied (https issuer) AND
// TRUSTED_PROXIES is empty. It stays silent when the proxy list is set or the
// issuer is plain http (direct exposure).
func TestWarnIfProxyMisconfigured(t *testing.T) {
	cases := []struct {
		name           string
		issuer         string
		trustedProxies string
		wantWarn       bool
	}{
		{"https and empty warns", "https://auth.example.com", "", true},
		{"https and whitespace-only warns", "https://auth.example.com", "   ", true},
		{"https but configured is silent", "https://auth.example.com", "172.16.0.0/12", false},
		{"http and empty is silent", "http://localhost:8080", "", false},
		{"http and configured is silent", "http://localhost:8080", "10.0.0.1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log.SetOutput(&buf)
			defer log.SetOutput(os.Stderr)

			warnIfProxyMisconfigured(tc.issuer, tc.trustedProxies)

			warned := strings.Contains(buf.String(), "TRUSTED_PROXIES")
			if warned != tc.wantWarn {
				t.Fatalf("warned=%v, want %v (log: %q)", warned, tc.wantWarn, buf.String())
			}
		})
	}
}

// --- POST /authorize (hosted login form, #339) ---

// authorizeHandler limits /authorize at 3/min and echoes the parsed form email,
// proving the handler still sees the body after the limiter peeked at it.
func authorizeHandler(rl *RateLimiter) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, r.PostFormValue("email"))
	})
	return rl.Middleware(mux)
}

func newAuthorizeLimiter() *RateLimiter {
	return NewRateLimiter(map[string]float64{"/authorize": 3}, 5*time.Minute)
}

func postAuthorizeForm(handler http.Handler, ip, email string) *httptest.ResponseRecorder {
	body := "client_id=app&email=" + email + "&password=pw"
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/authorize", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// Page views of the login form must never eat the sign-in budget.
func TestRateLimitAuthorizeGETNeverConsumes(t *testing.T) {
	rl := newAuthorizeLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/authorize?client_id=app", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %d: got %d, want 200", i+1, w.Code)
		}
	}
	if hasEntry(rl, "1.2.3.4|/authorize") {
		t.Fatal("GET created a rate-limit bucket")
	}
	for i := 0; i < 3; i++ {
		if code := postAuthorizeForm(handler, "1.2.3.4", "a@example.com").Code; code != http.StatusOK {
			t.Fatalf("POST %d after GETs: got %d, want 200 (full budget)", i+1, code)
		}
	}
}

func TestRateLimitAuthorizeFormPOSTOverLimitGetsHTML(t *testing.T) {
	rl := newAuthorizeLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	for i := 0; i < 3; i++ {
		if code := postAuthorizeForm(handler, "5.5.5.5", fmt.Sprintf("u%d@example.com", i)).Code; code != http.StatusOK {
			t.Fatalf("POST %d: got %d, want 200", i+1, code)
		}
	}
	w := postAuthorizeForm(handler, "5.5.5.5", "u9@example.com")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want HTML", ct)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After header")
	}
	body := w.Body.String()
	for _, want := range []string{"Zu viele Versuche. Bitte in einer Minute erneut versuchen.", `lang="de"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, "too_many_requests") {
		t.Error("browser got the JSON error body")
	}
}

func TestRateLimitAuthorizeJSONPOSTOverLimitGetsJSON(t *testing.T) {
	rl := newAuthorizeLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	var w *httptest.ResponseRecorder
	for i := 0; i < 4; i++ {
		req := httptest.NewRequest(http.MethodPost, "/authorize", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "6.6.6.6:1234"
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After header")
	}
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["error"] != "too_many_requests" {
		t.Errorf("body = %q, want JSON too_many_requests", w.Body.String())
	}
}

// The account key also reads urlencoded bodies: one account from many IPs is
// throttled on the hosted login form, case-insensitively.
func TestRateLimitAuthorizePerAccountFormBody(t *testing.T) {
	rl := newAuthorizeLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	for i, email := range []string{"victim@example.com", "Victim@Example.com", "VICTIM@example.com"} {
		if code := postAuthorizeForm(handler, fmt.Sprintf("203.0.113.%d", i+1), email).Code; code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, code)
		}
	}
	if code := postAuthorizeForm(handler, "198.51.100.7", "victim@example.com").Code; code != http.StatusTooManyRequests {
		t.Fatalf("account over budget from fresh IP: got %d, want 429", code)
	}
}

func TestRateLimitAuthorizeFormBodyReadableByNext(t *testing.T) {
	rl := newAuthorizeLimiter()
	defer rl.Stop()
	w := postAuthorizeForm(authorizeHandler(rl), "1.2.3.4", "reader@example.com")
	if w.Code != http.StatusOK || w.Body.String() != "reader@example.com" {
		t.Fatalf("handler saw email %q (status %d), want reader@example.com", w.Body.String(), w.Code)
	}
}

func TestPeekEmail(t *testing.T) {
	cases := []struct{ name, path, ctype, body, want string }{
		{"json", "/login", "application/json", `{"email":"j@example.com"}`, "j@example.com"},
		{"json despite form header", "/login", "application/x-www-form-urlencoded", `{"email":"h@example.com"}`, "h@example.com"},
		{"json trailing bytes", "/login", "application/json", `{"email":"t@example.com"}x`, "t@example.com"},
		{"json malformed", "/login", "application/json", `{nope`, ""},
		{"form", "/authorize", "application/x-www-form-urlencoded", "a=1&email=f%40example.com&password=x", "f@example.com"},
		{"form charset", "/authorize", "application/x-www-form-urlencoded; charset=UTF-8", "email=c@example.com", "c@example.com"},
		{"form malformed", "/authorize", "application/x-www-form-urlencoded", "email=%zz", ""},
		{"authorize json body", "/authorize", "application/json", `{"email":"x@example.com"}`, ""},
		{"json duplicate key keeps last", "/login", "application/json", `{"email":"a@example.com","email":"b@example.com"}`, "b@example.com"},
		{"json key casing", "/login", "application/json", `{"Email":"k@example.com"}`, "k@example.com"},
		// /forgot-password branches on Content-Type like its handler (#340):
		// urlencoded is the HTML form, anything else decodes JSON.
		{"forgot json under form header", "/forgot-password", "application/x-www-form-urlencoded", `{"email":"g@example.com"}`, ""},
		{"forgot form", "/forgot-password", "application/x-www-form-urlencoded; charset=UTF-8", "email=f%40example.com", "f@example.com"},
		{"forgot form duplicate keeps first", "/forgot-password", "application/x-www-form-urlencoded", "email=first@example.com&email=second@example.com", "first@example.com"},
		{"forgot form malformed", "/forgot-password", "application/x-www-form-urlencoded", "email=f@example.com&x=%zz", ""},
		{"forgot form body under json header", "/forgot-password", "application/json", "email=f@example.com", ""},
		{"forgot json no header", "/forgot-password", "", `{"email":"n@example.com"}`, "n@example.com"},
		{"forgot json trailing bytes", "/forgot-password", "application/json", `{"email":"t@example.com"}x`, "t@example.com"},
		{"form duplicate key keeps first", "/authorize", "application/x-www-form-urlencoded", "email=first@example.com&email=second@example.com", "first@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.ctype)
			if got := peekEmail(r, tc.path); got != tc.want {
				t.Errorf("peekEmail = %q, want %q", got, tc.want)
			}
			if rest, _ := io.ReadAll(r.Body); string(rest) != tc.body {
				t.Errorf("body after peek = %q, want %q", rest, tc.body)
			}
		})
	}
}

// main wires /authorize to the /login budget.
func TestAuthRateLimitsIncludeAuthorize(t *testing.T) {
	t.Setenv("RATE_LIMIT_LOGIN", "7")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits["/authorize"] != 7 || limits["/login"] != 7 {
		t.Fatalf("/authorize = %v, /login = %v, want both 7", limits["/authorize"], limits["/login"])
	}
	for _, p := range []string{"/register", "/forgot-password", "/token", "/public/lead-capture"} {
		if _, ok := limits[p]; !ok {
			t.Errorf("limit for %s missing", p)
		}
	}
}

// OAuth clients post /token urlencoded (RFC 6749). A rejected token request
// must keep the JSON error even though it looks like a browser form.
func TestRateLimitTokenFormPOSTOverLimitKeepsJSON(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/token": 1}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	var w *httptest.ResponseRecorder
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader("grant_type=client_credentials"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "7.7.7.7:1234"
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Errorf("body = %q, want OAuth JSON error", w.Body.String())
	}
}

// overLimitLogout spends the /logout budget of 1, then sends one more request
// shaped by set.
func overLimitLogout(method string, set func(*http.Request)) *httptest.ResponseRecorder {
	rl := NewRateLimiter(map[string]float64{"/logout": 1}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(okHandler())

	var w *httptest.ResponseRecorder
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(method, "/t/acme/logout", strings.NewReader("csrf_token=x"))
		set(req)
		req.RemoteAddr = "8.8.8.8:1234"
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
	return w
}

// A browser navigating to a rate-limited /logout gets the message page, not
// raw JSON (#362).
func TestRateLimitLogoutBrowserOverLimitGetsHTML(t *testing.T) {
	for name, tc := range map[string]struct {
		method string
		set    func(*http.Request)
	}{
		"navigation":   {http.MethodGet, func(r *http.Request) { r.Header.Set("Accept", "text/html,application/xhtml+xml") }},
		"confirm form": {http.MethodPost, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }},
	} {
		w := overLimitLogout(tc.method, tc.set)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s over limit: got %d, want 429", name, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s: Content-Type = %q, want text/html", name, ct)
		}
		if !strings.Contains(w.Body.String(), "Bitte kurz warten") {
			t.Errorf("%s: body = %q, want the message page", name, w.Body.String())
		}
		if w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: Retry-After missing", name)
		}
	}
}

func TestRateLimitLogoutAPIOverLimitKeepsJSON(t *testing.T) {
	w := overLimitLogout(http.MethodGet, func(*http.Request) {})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Errorf("body = %q, want JSON error", w.Body.String())
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("Retry-After missing")
	}
}

// /revoke checks client secrets like /token, so it runs on RATE_LIMIT_TOKEN in
// its own bucket and answers OAuth JSON when over the limit (#416).
func TestRateLimitRevokeUsesTokenRateOwnBucket(t *testing.T) {
	t.Setenv("RATE_LIMIT_TOKEN", "2")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(limits, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(okHandler())

	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("token=x&client_id=app&client_secret=s"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "9.9.9.9:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	for i := 0; i < 2; i++ {
		if code := post("/t/acme/auth/revoke").Code; code != http.StatusOK {
			t.Fatalf("revoke %d: got %d, want 200", i+1, code)
		}
	}
	w := post("/t/acme/auth/revoke")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd revoke: got %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("Retry-After missing")
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Errorf("body = %q, want OAuth JSON error", w.Body.String())
	}
	if code := post("/t/acme/auth/token").Code; code != http.StatusOK {
		t.Errorf("/token after spent /revoke budget: got %d, want 200 (own bucket)", code)
	}
}

// /login and /authorize check the same passwords, so one account gets one
// budget across both endpoints, not one per endpoint.
func TestRateLimitAccountBudgetSharedLoginAndAuthorize(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 3, "/authorize": 3}, 5*time.Minute)
	defer rl.Stop()
	handler := authorizeHandler(rl)

	postLogin := func(ip string) int {
		req := httptest.NewRequest(http.MethodPost, "/t/default/auth/login", strings.NewReader(`{"email":"victim@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	for i, code := range []int{
		postLogin("203.0.113.1"),
		postLogin("203.0.113.2"),
		postAuthorizeForm(handler, "203.0.113.3", "victim@example.com").Code,
	} {
		if code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200", i+1, code)
		}
	}
	if code := postAuthorizeForm(handler, "198.51.100.9", "victim@example.com").Code; code != http.StatusTooManyRequests {
		t.Fatalf("4th attempt on the account across /login and /authorize: got %d, want 429", code)
	}
}

// postLoginRaw posts body to /login with the given Content-Type from ip.
func postLoginRaw(handler http.Handler, ip, contentType, body string) int {
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/login", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w.Code
}

// /login always decodes JSON, whatever the Content-Type says. The limiter
// must read the email the same way, or a misleading header or trailing bytes
// after the JSON skip the per-account budget while the password is checked.
func TestRateLimitLoginAccountKeyMatchesHandlerParsing(t *testing.T) {
	cases := map[string]struct{ contentType, body string }{
		"json body with urlencoded header": {"application/x-www-form-urlencoded", `{"email":"victim@example.com","password":"x"}`},
		"json body with trailing bytes":    {"application/json", `{"email":"victim@example.com","password":"x"}garbage`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rl := NewRateLimiter(map[string]float64{"/login": 3}, 5*time.Minute)
			defer rl.Stop()
			handler := authorizeHandler(rl)
			for i := 0; i < 3; i++ {
				if code := postLoginRaw(handler, fmt.Sprintf("203.0.113.%d", i+1), tc.contentType, tc.body); code != http.StatusOK {
					t.Fatalf("request %d: got %d, want 200", i+1, code)
				}
			}
			if code := postLoginRaw(handler, "198.51.100.9", tc.contentType, tc.body); code != http.StatusTooManyRequests {
				t.Fatalf("account over budget from fresh IP: got %d, want 429", code)
			}
		})
	}
}

// errAfterReader yields data, then a non-EOF error, like a chunked body whose
// next chunk header is malformed.
type errAfterReader struct{ data *strings.Reader }

func (e errAfterReader) Read(p []byte) (int, error) {
	if e.data.Len() == 0 {
		return 0, errors.New("malformed chunk")
	}
	return e.data.Read(p)
}

// A read error must not drop the email: the handler reads the restored
// bytes and still checks the password.
func TestPeekEmailReadErrorStillParses(t *testing.T) {
	body := `{"email":"victim@example.com","password":"x"}`
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.Body = io.NopCloser(errAfterReader{strings.NewReader(body)})
	if got := peekEmail(r, "/login"); got != "victim@example.com" {
		t.Errorf("peekEmail = %q, want victim@example.com", got)
	}
	if rest, _ := io.ReadAll(r.Body); string(rest) != body {
		t.Errorf("body after peek = %q, want %q", rest, body)
	}
}

// --- /forgot-password HTML form (#340) ---

func newForgotLimiter() *RateLimiter {
	return NewRateLimiter(map[string]float64{"/forgot-password": 3}, 5*time.Minute)
}

func postForgot(handler http.Handler, ip, contentType, accept, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/forgot-password", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// Page views of the forgot-password form must never eat the mail budget.
func TestRateLimitForgotPasswordGETNeverConsumes(t *testing.T) {
	rl := newForgotLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/forgot-password?client_id=app", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %d: got %d, want 200", i+1, w.Code)
		}
	}
	if hasEntry(rl, "1.2.3.4|/forgot-password") {
		t.Fatal("GET created a rate-limit bucket")
	}
	for i := 0; i < 3; i++ {
		if code := postForgot(handler, "1.2.3.4", "application/x-www-form-urlencoded", "", fmt.Sprintf("email=u%d@example.com", i)).Code; code != http.StatusOK {
			t.Fatalf("POST %d after GETs: got %d, want 200 (full budget)", i+1, code)
		}
	}
}

func TestRateLimitForgotPasswordFormPOSTOverLimitGetsHTML(t *testing.T) {
	rl := newForgotLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	var w *httptest.ResponseRecorder
	for i := 0; i < 4; i++ {
		w = postForgot(handler, "5.5.5.5", "application/x-www-form-urlencoded", "text/html", fmt.Sprintf("email=u%d@example.com", i))
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want HTML", ct)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After header")
	}
	if body := w.Body.String(); !strings.Contains(body, "Zu viele Versuche.") || strings.Contains(body, "too_many_requests") {
		t.Errorf("body = %q, want the German HTML page", body)
	}
}

// API clients posting JSON keep the JSON 429, even when they accept HTML.
func TestRateLimitForgotPasswordJSONOverLimitKeepsJSON(t *testing.T) {
	rl := newForgotLimiter()
	defer rl.Stop()
	handler := authorizeHandler(rl)

	var w *httptest.ResponseRecorder
	for i := 0; i < 4; i++ {
		w = postForgot(handler, "6.6.6.6", "application/json", "text/html,application/json", fmt.Sprintf(`{"email":"u%d@example.com"}`, i))
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d, want 429", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Errorf("body = %q, want OAuth JSON error", w.Body.String())
	}
}

// forgotMailRecorder records the recipients of the real handler's reset mails.
type forgotMailRecorder struct {
	mu sync.Mutex
	to []string
}

func (m *forgotMailRecorder) send(_, to, _, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.to = append(m.to, to)
	return nil
}

func (m *forgotMailRecorder) recipients() []string {
	time.Sleep(100 * time.Millisecond) // the handler mails asynchronously
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.to...)
}

// The real ForgotPassword handler behind the limiter: whenever it mails an
// account, the limiter must have charged that account's bucket — whatever
// the Content-Type claims or the body carries. A parser mismatch would let
// one account be mailed from many IPs past its budget.
func TestRateLimitForgotPasswordAccountKeyMatchesHandlerParsing(t *testing.T) {
	const victim = "victim@example.com"
	cases := []struct {
		name, contentType, body string
		wantMail                bool
	}{
		{"json body with urlencoded header", "application/x-www-form-urlencoded", `{"email":"victim@example.com"}`, false},
		{"form body with json header", "application/json", "email=victim%40example.com", false},
		{"json trailing bytes", "application/json", `{"email":"victim@example.com"}garbage`, true},
		{"json without content type", "", `{"email":"victim@example.com"}`, true},
		{"form trailing separator", "application/x-www-form-urlencoded", "email=victim%40example.com&", true},
		{"form with charset", "application/x-www-form-urlencoded; charset=UTF-8", "email=victim%40example.com", true},
		{"form duplicate email first wins", "application/x-www-form-urlencoded", "email=victim%40example.com&email=decoy%40example.com", true},
		{"form malformed pair", "application/x-www-form-urlencoded", "email=victim%40example.com&x=%zz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, err := NewStore(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			if _, err := store.ForTenant(harnessTenantID).CreateUser(victim, "password123", "V"); err != nil {
				t.Fatal(err)
			}
			mails := &forgotMailRecorder{}
			h := iam.NewHandler(store.Store, nil, "http://test-issuer")
			h.Mailer = mails.send
			mux := http.NewServeMux()
			mux.HandleFunc("/t/default/auth/forgot-password", h.ForgotPassword)
			rl := newForgotLimiter()
			defer rl.Stop()
			handler := injectTenant(rl.Middleware(mux))

			for i := 0; i < 3; i++ {
				postForgot(handler, fmt.Sprintf("203.0.113.%d", i+1), tc.contentType, "", tc.body)
			}
			got := mails.recipients()
			if mailed := len(got) > 0; mailed != tc.wantMail {
				t.Fatalf("handler mailed %v, want mail %v", got, tc.wantMail)
			}
			for _, to := range got {
				if !hasEntry(rl, accountKey("default", to)+"|/forgot-password") {
					t.Errorf("handler mailed %s but its account bucket was never charged", to)
				}
			}
			if tc.wantMail {
				if code := postForgot(handler, "198.51.100.9", tc.contentType, "", tc.body).Code; code != http.StatusTooManyRequests {
					t.Errorf("account over budget from fresh IP: got %d, want 429", code)
				}
			}
		})
	}
}

// --- #346: tenant-scoped account bucket, legacy paths, full body ---

// tokensOf returns the token count of key, or -1 when the key has no entry.
func tokensOf(rl *RateLimiter, key string) float64 {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if e, ok := rl.entries[key]; ok {
		return e.tokens
	}
	return -1
}

// accountEntries counts the per-account buckets the limiter holds.
func accountEntries(rl *RateLimiter) int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	n := 0
	for key := range rl.entries {
		if strings.HasPrefix(key, "acct:") {
			n++
		}
	}
	return n
}

func postAuthorizeFormTo(handler http.Handler, path, ip, email string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("client_id=app&email="+email+"&password=pw"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
}

// Spending an email's budget in tenant A must not lock the same email out of
// tenant B: tenants are separate user bases.
func TestRateLimitAccountBucketPerTenant(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 3, "/authorize": 3}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(okHandler())

	for i := 0; i < 3; i++ {
		if code := postAuthorizeFormTo(handler, "/t/tenant-a/auth/authorize", fmt.Sprintf("203.0.113.%d", i+1), "victim@example.com").Code; code != http.StatusOK {
			t.Fatalf("tenant A request %d: got %d, want 200", i+1, code)
		}
	}
	if code := postAuthorizeFormTo(handler, "/t/tenant-a/auth/authorize", "203.0.113.50", "victim@example.com").Code; code != http.StatusTooManyRequests {
		t.Fatalf("tenant A over account budget: got %d, want 429", code)
	}
	if code := postAuthorizeFormTo(handler, "/t/tenant-b/auth/authorize", "198.51.100.9", "victim@example.com").Code; code != http.StatusOK {
		t.Fatalf("same email in tenant B: got %d, want 200", code)
	}
}

// Posts to a tenant that does not exist must not charge any account bucket,
// or an attacker could fill the limiter with junk keys or, before #346, lock
// a victim out through a made-up slug.
func TestRateLimitUnknownTenantChargesNoAccountBucket(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 10, "/authorize": 10}, 5*time.Minute)
	defer rl.Stop()
	rl.TenantExists = func(slug string) bool { return slug == "default" }
	handler := rl.Middleware(okHandler())

	for i := 0; i < 11; i++ {
		postAuthorizeFormTo(handler, "/t/does-not-exist/auth/authorize", fmt.Sprintf("203.0.113.%d", i+1), "victim@example.com")
	}
	if n := accountEntries(rl); n != 0 {
		t.Fatalf("unknown tenant created %d account buckets, want 0", n)
	}
	if code := postAuthorizeFormTo(handler, "/t/default/auth/authorize", "198.51.100.9", "victim@example.com").Code; code != http.StatusOK {
		t.Fatalf("victim in existing tenant: got %d, want 200", code)
	}
	if tokensOf(rl, accountKey("default", "victim@example.com")+"|/login") != 9 {
		t.Fatalf("existing tenant must charge its account bucket once")
	}
}

// Without a tenant prefix there is no tenant, so no account bucket either.
func TestRateLimitNoTenantPrefixChargesNoAccountBucket(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 10}, 5*time.Minute)
	defer rl.Stop()
	rl.TenantExists = func(slug string) bool { return slug == "default" }
	handler := rl.Middleware(okHandler())

	postLogin(handler, "1.2.3.4", `{"email":"victim@example.com"}`)
	if n := accountEntries(rl); n != 0 {
		t.Fatalf("got %d account buckets, want 0", n)
	}
}

// A legacy path answers 308 and the client repeats the request on the new
// path. Only that second request may spend budget.
func TestRateLimitLegacyPathChargedOnce(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 10, "/authorize": 10}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(pathutil.LegacyRedirectMiddleware(okHandler()))

	w := postAuthorizeFormTo(handler, "/t/default/authorize", "1.2.3.4", "victim@example.com")
	if w.Code != http.StatusPermanentRedirect {
		t.Fatalf("legacy path: got %d, want 308", w.Code)
	}
	if code := postAuthorizeFormTo(handler, w.Header().Get("Location"), "1.2.3.4", "victim@example.com").Code; code != http.StatusOK {
		t.Fatalf("redirect target: got %d, want 200", code)
	}

	for _, key := range []string{"1.2.3.4|/authorize", accountKey("default", "victim@example.com") + "|/login"} {
		if got := tokensOf(rl, key); got < 9 || got >= 9.5 {
			t.Errorf("%s: tokens = %v, want 9 (charged exactly once)", key, got)
		}
	}
}

// Every legacy rewrite of a limited endpoint is skipped; the new path is not.
func TestRateLimitSkipsAllLegacyLimitedPaths(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 1, "/register": 1, "/token": 1, "/forgot-password": 1, "/authorize": 1}, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(okHandler())

	for _, p := range []string{"/t/default/login", "/t/default/register", "/t/default/token", "/t/default/forgot-password", "/t/default/authorize"} {
		for i := 0; i < 3; i++ {
			if code := postAuthorizeFormTo(handler, p, "5.5.5.5", "x@example.com").Code; code != http.StatusOK {
				t.Fatalf("%s request %d: got %d, want pass-through", p, i+1, code)
			}
		}
	}
	postAuthorizeFormTo(handler, "/t/default/auth/token", "5.5.5.5", "x@example.com")
	if code := postAuthorizeFormTo(handler, "/t/default/auth/token", "5.5.5.5", "x@example.com").Code; code != http.StatusTooManyRequests {
		t.Fatalf("new path still limited: got %d, want 429", code)
	}
}

// The handler must read the whole body, not only the peeked part, so its own
// size limits (MaxBytesReader → 413) apply as before.
func TestRateLimitBodyOverPeekLimitReachesHandlerComplete(t *testing.T) {
	cases := []struct{ path, ctype, body string }{
		{"/t/default/auth/authorize", "application/x-www-form-urlencoded", "email=big%40example.com&pad=" + strings.Repeat("a", 2<<20)},
		{"/t/default/auth/login", "application/json", `{"email":"big@example.com"}` + strings.Repeat(" ", 2<<20)},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rl := NewRateLimiter(map[string]float64{"/login": 10, "/authorize": 10}, 5*time.Minute)
			defer rl.Stop()
			var got int
			handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = len(b)
				r.Body.Close()
			}))
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.ctype)
			req.RemoteAddr = "1.2.3.4:1234"
			handler.ServeHTTP(httptest.NewRecorder(), req)
			if got != len(tc.body) {
				t.Fatalf("handler read %d bytes, want %d", got, len(tc.body))
			}
			if accountEntries(rl) != 1 {
				t.Fatalf("email inside the peek must still charge the account bucket")
			}
		})
	}
}

// AuthorizePOST parses forms up to iam.MaxFormBody. An email at the very end
// of a padded form that size reaches the password check, so the peek must see
// it too; one byte more and the handler rejects the form unparsed. Together:
// no email the handler sees lies past the peek.
func TestRateLimitAuthorizeEmailAfterPaddingChargesAccount(t *testing.T) {
	tail := "&email=victim%40example.com&password=x"
	for _, tc := range []struct {
		name      string
		size      int
		wantEmail string
	}{
		{"at cap", iam.MaxFormBody, "victim@example.com"},
		{"over cap", iam.MaxFormBody + 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rl := NewRateLimiter(map[string]float64{"/login": 10, "/authorize": 10}, 5*time.Minute)
			defer rl.Stop()
			var email string
			// Parses like AuthorizePOST: capped body, then ParseForm.
			handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Body = http.MaxBytesReader(w, r.Body, iam.MaxFormBody)
				if r.ParseForm() == nil {
					email = r.PostFormValue("email")
				}
			}))
			body := "pad=" + strings.Repeat("a", tc.size-len("pad=")-len(tail)) + tail
			req := httptest.NewRequest(http.MethodPost, "/t/default/auth/authorize", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.RemoteAddr = "1.2.3.4:1234"
			handler.ServeHTTP(httptest.NewRecorder(), req)
			if email != tc.wantEmail {
				t.Fatalf("handler saw email %q, want %q", email, tc.wantEmail)
			}
			if email != "" && !hasEntry(rl, accountKey("default", email)+"|/login") {
				t.Fatal("handler checked the password but the account bucket was never charged")
			}
		})
	}
}

// The JSON handler caps its body with MaxBytesReader; with the full body
// restored an oversized request reaches that cap instead of a truncated 400.
func TestRateLimitOversizedJSONHitsHandlerLimit(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 10}, 5*time.Minute)
	defer rl.Stop()
	// The real JSON decoder of /login, so a change to its size handling shows here.
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		iam.DecodeJSON(w, r, &v)
	}))
	body := `{"email":"big@example.com","pad":"` + strings.Repeat("a", 2<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/login", strings.NewReader(body))
	req.RemoteAddr = "1.2.3.4:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d, want 413", w.Code)
	}
}

// tenantExistsFunc is what main wires into RateLimiter.TenantExists. Only a
// tenant that is definitely absent skips the account bucket; a lookup error
// (locked or closed DB) must still charge it.
func TestTenantExistsFunc(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	store := tenant.NewStore(db)
	if _, err := store.Create("acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	exists := tenantExistsFunc(store)
	if !exists("acme") {
		t.Error("existing tenant reported missing")
	}
	if exists("does-not-exist") {
		t.Error("unknown tenant reported existing")
	}
	db.Close()
	if !exists("acme") {
		t.Error("lookup error must count as existing so the account bucket is charged")
	}
}

// X-Forwarded-For is client-supplied. An entry that is not an IP must never
// become a bucket key: "pwd:<tenant>:<user>" or "acct:..." would otherwise
// drain another account's budget from inside the trusted network.
func TestParseForwardedForKeepsOnlyIPs(t *testing.T) {
	got := parseForwardedFor("pwd:t1:u1, 203.0.113.7, acct:x:victim@example.com, ::1, , not-an-ip")
	want := []string{"203.0.113.7", "::1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("parseForwardedFor = %q, want %q", got, want)
	}
}

func TestClientIPIgnoresNonIPForwardedFor(t *testing.T) {
	rl := NewRateLimiter(map[string]float64{"/login": 5}, 5*time.Minute)
	defer rl.Stop()
	rl.trustedProxies = parseTrustedProxies("10.0.0.0/8")
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/password", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "pwd:t1:victim")
	if got := rl.clientIP(req); got != "10.0.0.5" {
		t.Errorf("clientIP = %q, want the direct peer 10.0.0.5", got)
	}
}

// wireRateLimiter is what main uses to hook the limiter into the handlers. A
// missing assignment would silently drop the /password or /introspect limits.
func TestWireRateLimiter(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	store := tenant.NewStore(db)
	if _, err := store.Create("acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(map[string]float64{"/password": 2, introspectPath: 1, clientAuthPath: 1}, 5*time.Minute)
	defer rl.Stop()
	h := &iam.Handler{}
	wireRateLimiter(rl, h, store)

	if rl.TenantExists == nil || !rl.TenantExists("acme") || rl.TenantExists("nope") {
		t.Error("TenantExists not wired to the tenant store")
	}
	if h.PasswordAttemptAllowed == nil {
		t.Fatal("PasswordAttemptAllowed not wired")
	}
	for i := 0; i < 2; i++ {
		if ok, _ := h.PasswordAttemptAllowed("t1", "u1"); !ok {
			t.Fatalf("attempt %d denied, want allowed", i+1)
		}
	}
	if ok, _ := h.PasswordAttemptAllowed("t1", "u1"); ok {
		t.Error("3rd attempt allowed, want the /password budget enforced")
	}
	if ok, _ := h.PasswordAttemptAllowed("t1", "u2"); !ok {
		t.Error("another user shares the budget, want per-user buckets")
	}
	if h.IntrospectAllowed == nil {
		t.Fatal("IntrospectAllowed not wired")
	}
	req := httptest.NewRequest(http.MethodPost, "/t/acme/auth/introspect", nil)
	for _, authenticated := range []bool{true, false} {
		first, _ := h.IntrospectAllowed(req, "c1", authenticated)
		second, _ := h.IntrospectAllowed(req, "c1", authenticated)
		if !first || second {
			t.Errorf("authenticated=%v: %v then %v, want true then false", authenticated, first, second)
		}
	}
}

type rlBranding struct{}

func (rlBranding) GetBranding(id string) (branding.Branding, error) {
	if id != "tid-acme" {
		return branding.Branding{}, errors.New("unknown")
	}
	return branding.Branding{Settings: branding.Settings{AppName: "Acme"}, TenantName: "acme"}, nil
}
func (rlBranding) GetLogo(string) ([]byte, string, error) { return nil, "", sql.ErrNoRows }

// The limiter runs before tenant.Middleware; its 429 page must still carry
// the tenant's branding.
func TestRateLimitPageIsBranded(t *testing.T) {
	iam.SetBrandingProvider(rlBranding{})
	t.Cleanup(func() { iam.SetBrandingProvider(nil) })
	rl := NewRateLimiter(map[string]float64{"/logout": 1}, 5*time.Minute)
	defer rl.Stop()
	rl.TenantID = func(slug string) string {
		if slug == "acme" {
			return "tid-acme"
		}
		return ""
	}
	handler := rl.Middleware(okHandler())
	var w *httptest.ResponseRecorder
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/acme/logout", nil)
		req.Header.Set("Accept", "text/html")
		req.RemoteAddr = "8.8.8.8:1234"
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
	if !strings.Contains(w.Body.String(), "<title>Acme</title>") {
		t.Errorf("429 page not branded: %s", w.Body.String())
	}
}

func postMailLink(handler http.Handler, path, ip, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("password=x"))
	req.Header.Set("Content-Type", contentType)
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// The password forms behind mail links share one per-IP budget (/login rate):
// another path or token buys no attempts, opening the link is free.
func TestRateLimitMailLinksShareOneBudget(t *testing.T) {
	t.Setenv("RATE_LIMIT_LOGIN", "3")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(limits, 5*time.Minute)
	defer rl.Stop()
	handler := rl.Middleware(okHandler())
	const form = "application/x-www-form-urlencoded"

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/t/default/auth/reset-password/tok", nil)
		req.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %d: got %d, want 200", i+1, w.Code)
		}
	}
	for _, p := range []string{"activate/a", "reset-password/b", "verify-email/c"} {
		if code := postMailLink(handler, "/t/default/auth/"+p, "1.2.3.4", form).Code; code != http.StatusOK {
			t.Fatalf("%s: got %d, want 200", p, code)
		}
	}
	for _, p := range []string{"activate/d", "reset-password/e", "verify-email/f"} {
		w := postMailLink(handler, "/t/default/auth/"+p, "1.2.3.4", form)
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: got %d, want 429 with Retry-After", p, w.Code)
		}
		if !strings.Contains(w.Body.String(), "Zu viele Versuche.") {
			t.Errorf("%s: form post got no page: %q", p, w.Body.String())
		}
	}
	if body := postMailLink(handler, "/t/default/auth/activate/g", "1.2.3.4", "application/json").Body.String(); !strings.Contains(body, "too_many_requests") {
		t.Errorf("JSON post body = %q, want the JSON error", body)
	}
	if code := postMailLink(handler, "/t/default/auth/activate/a", "5.6.7.8", form).Code; code != http.StatusOK {
		t.Errorf("other IP: got %d, want 200", code)
	}
	if code := postAuthorizeFormTo(handler, "/t/default/auth/login", "1.2.3.4", "x@example.com").Code; code != http.StatusOK {
		t.Errorf("/login shares the mail link bucket: got %d", code)
	}
}
