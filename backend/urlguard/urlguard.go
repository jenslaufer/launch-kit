// Package urlguard protects outbound HTTP calls from SSRF by rejecting URLs
// whose hostname resolves to loopback, private, link-local, metadata, or
// otherwise non-routable IP addresses. Use NewSafeHTTPClient for tenant-
// supplied URLs (webhooks, callbacks) so DNS rebinding is caught at dial time.
package urlguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// allowLoopback, when true, skips the loopback check. Set only via
// AllowLoopbackForTest from test code; production stays false.
var allowLoopback atomic.Bool

// AllowLoopbackForTest disables the loopback block for the duration of t.
// Needed for tests that bind to 127.0.0.1 via httptest.Server. Never call
// this from production code.
func AllowLoopbackForTest(t testing.TB) {
	t.Helper()
	prev := allowLoopback.Swap(true)
	t.Cleanup(func() { allowLoopback.Store(prev) })
}

var (
	ErrBadScheme    = errors.New("url scheme must be http or https")
	ErrEmptyHost    = errors.New("url host is empty")
	ErrBlockedIP    = errors.New("url resolves to a blocked ip range")
	ErrLookupFailed = errors.New("url host dns lookup failed")
)

// Resolver looks up a hostname to IP addresses. net.DefaultResolver satisfies it.
type Resolver interface {
	LookupIP(ctx context.Context, network, host string) ([]net.IP, error)
}

// Validate rejects rawURL if the scheme is not http(s), the host is empty,
// or the host is a literal IP in a blocked range. Hostnames are not resolved
// here — DNS happens at dial time in NewSafeHTTPClient, which is the actual
// gate. This keeps Validate free of network side-effects so it can run safely
// at parse time.
func Validate(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrBadScheme
	}
	host := u.Hostname()
	if host == "" {
		return ErrEmptyHost
	}
	if ip := net.ParseIP(host); ip != nil {
		return ValidateIP(ip)
	}
	return nil
}

// redirectResolver resolves redirect target hostnames for checkRedirect's
// DNS-aware re-validation. Defaults to the system resolver; overridable in
// tests to make redirect resolution deterministic.
var redirectResolver Resolver = net.DefaultResolver

// validateWithResolver enforces the full DNS-aware check: it runs the literal
// checks in Validate, then resolves the hostname and validates every answer.
// Used by checkRedirect so a redirect target that resolves to a private,
// loopback, or link-local address is rejected (DNS-rebind defense).
func validateWithResolver(ctx context.Context, rawURL string, r Resolver) error {
	if err := Validate(rawURL); err != nil {
		return err
	}
	u, _ := url.Parse(rawURL)
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return nil
	}
	ips, err := r.LookupIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLookupFailed, err)
	}
	if len(ips) == 0 {
		return ErrLookupFailed
	}
	for _, ip := range ips {
		if err := ValidateIP(ip); err != nil {
			return err
		}
	}
	return nil
}

// ValidateIP returns nil iff ip is globally routable and not in a blocked range.
// Blocked: unspecified (0.0.0.0, ::), loopback (127/8, ::1), private (RFC 1918,
// fc00::/7), link-local (169.254/16 — includes cloud metadata — and fe80::/10),
// multicast, and RFC 6598 shared address space (100.64/10).
func ValidateIP(ip net.IP) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: not a valid ip", ErrBlockedIP)
	}
	addr = addr.Unmap()

	switch {
	case addr.IsUnspecified():
		return fmt.Errorf("%w: unspecified (%s)", ErrBlockedIP, addr)
	case addr.IsLoopback():
		if allowLoopback.Load() {
			return nil
		}
		return fmt.Errorf("%w: loopback (%s)", ErrBlockedIP, addr)
	case addr.IsPrivate():
		return fmt.Errorf("%w: private (%s)", ErrBlockedIP, addr)
	case addr.IsLinkLocalUnicast():
		return fmt.Errorf("%w: link-local (%s)", ErrBlockedIP, addr)
	case addr.IsLinkLocalMulticast(), addr.IsInterfaceLocalMulticast(), addr.IsMulticast():
		return fmt.Errorf("%w: multicast (%s)", ErrBlockedIP, addr)
	}
	// RFC 6598 carrier-grade NAT (100.64.0.0/10).
	if addr.Is4() {
		v4 := addr.As4()
		if v4[0] == 100 && v4[1]&0xc0 == 64 {
			return fmt.Errorf("%w: shared address space (%s)", ErrBlockedIP, addr)
		}
	}
	return nil
}

// NewSafeHTTPClient returns an http.Client suitable for tenant-supplied URLs.
// It re-resolves DNS at dial time and validates every candidate IP, so DNS
// rebinding is caught even after a URL passed Validate. Redirects are also
// re-validated.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext:           safeDialContext(dialer, net.DefaultResolver),
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}
}

// safeDialContext resolves addr at dial time, validates every IP, and only
// dials the first that passes. If any resolved IP is blocked, it refuses
// the whole connection.
func safeDialContext(dialer *net.Dialer, resolver Resolver) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else {
			ips, err = resolver.LookupIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrLookupFailed, err)
			}
		}
		if len(ips) == 0 {
			return nil, ErrLookupFailed
		}
		for _, ip := range ips {
			if err := ValidateIP(ip); err != nil {
				return nil, err
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	// DNS-aware re-validation: a redirect target host that resolves to a
	// private/loopback/link-local address is rejected here, before the dial,
	// defending against DNS-rebind style redirect SSRF. safeDialContext still
	// re-resolves and validates at dial time as a second layer.
	if err := validateWithResolver(req.Context(), req.URL.String(), redirectResolver); err != nil {
		return fmt.Errorf("redirect to blocked url %q: %w", req.URL.Redacted(), err)
	}
	return nil
}
