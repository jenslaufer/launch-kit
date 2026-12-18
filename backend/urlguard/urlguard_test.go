package urlguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestValidateIP(t *testing.T) {
	cases := []struct {
		name    string
		ip      string
		wantErr bool
	}{
		// Blocked
		{"unspecified v4", "0.0.0.0", true},
		{"unspecified v6", "::", true},
		{"loopback v4", "127.0.0.1", true},
		{"loopback v4 range", "127.99.99.99", true},
		{"loopback v6", "::1", true},
		{"rfc1918 10", "10.0.0.1", true},
		{"rfc1918 172.16", "172.16.0.1", true},
		{"rfc1918 172.31", "172.31.255.254", true},
		{"rfc1918 192.168", "192.168.1.1", true},
		{"ula v6", "fc00::1", true},
		{"ula v6 upper", "fd12:3456:789a::1", true},
		{"link-local v4", "169.254.1.1", true},
		{"aws metadata", "169.254.169.254", true},
		{"link-local v6", "fe80::1", true},
		{"cgnat", "100.64.0.1", true},
		{"cgnat upper", "100.127.255.254", true},
		{"multicast v4", "224.0.0.1", true},
		{"multicast v6", "ff02::1", true},

		// Allowed
		{"public v4", "8.8.8.8", false},
		{"public v4 cloudflare", "1.1.1.1", false},
		{"public v6", "2606:4700:4700::1111", false},
		{"cgnat-adjacent public", "100.63.255.255", false},
		{"cgnat-adjacent above", "100.128.0.1", false},
		{"rfc1918-adjacent public", "172.32.0.1", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ip := net.ParseIP(c.ip)
			if ip == nil {
				t.Fatalf("invalid test ip %q", c.ip)
			}
			err := ValidateIP(ip)
			if c.wantErr && err == nil {
				t.Errorf("ValidateIP(%s) = nil, want error", c.ip)
			}
			if !c.wantErr && err != nil {
				t.Errorf("ValidateIP(%s) = %v, want nil", c.ip, err)
			}
			if c.wantErr && err != nil && !errors.Is(err, ErrBlockedIP) {
				t.Errorf("ValidateIP(%s) err = %v, want wraps ErrBlockedIP", c.ip, err)
			}
		})
	}
}

func TestValidate_Scheme(t *testing.T) {
	bad := []string{
		"file:///etc/passwd",
		"ftp://example.com/",
		"gopher://example.com/",
		"javascript:alert(1)",
		"data:text/plain,hi",
		"//example.com/no-scheme",
	}
	for _, u := range bad {
		if err := Validate(u); err == nil {
			t.Errorf("Validate(%q) = nil, want error", u)
		}
	}
}

func TestValidate_EmptyHost(t *testing.T) {
	if err := Validate("http:///path"); !errors.Is(err, ErrEmptyHost) {
		t.Errorf("Validate empty host err = %v, want ErrEmptyHost", err)
	}
}

func TestValidate_LiteralIP(t *testing.T) {
	cases := []struct {
		url     string
		wantErr bool
	}{
		{"http://127.0.0.1/x", true},
		{"http://[::1]/x", true},
		{"http://169.254.169.254/latest/meta-data/", true},
		{"http://10.0.0.1/", true},
		{"http://[fd00::1]/", true},
		{"http://1.1.1.1/", false},
		{"https://8.8.8.8/", false},
	}
	for _, c := range cases {
		err := Validate(c.url)
		if c.wantErr && err == nil {
			t.Errorf("Validate(%q) = nil, want error", c.url)
		}
		if !c.wantErr && err != nil {
			t.Errorf("Validate(%q) = %v, want nil", c.url, err)
		}
	}
}

// fakeResolver implements Resolver and returns preset IPs per host.
type fakeResolver struct {
	m   map[string][]net.IP
	err error
}

func (f *fakeResolver) LookupIP(_ context.Context, _ string, host string) ([]net.IP, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.m[host], nil
}

func TestValidate_RejectsPrivateDNSAnswer(t *testing.T) {
	r := &fakeResolver{m: map[string][]net.IP{
		"attacker.example": {net.ParseIP("127.0.0.1")},
	}}
	err := validateWithResolver(context.Background(), "http://attacker.example/x", r)
	if !errors.Is(err, ErrBlockedIP) {
		t.Errorf("err = %v, want wraps ErrBlockedIP", err)
	}
}

func TestValidate_RejectsMixedPublicAndPrivate(t *testing.T) {
	// Rebinding signal: attacker returns one public + one private.
	r := &fakeResolver{m: map[string][]net.IP{
		"rebind.example": {net.ParseIP("1.1.1.1"), net.ParseIP("127.0.0.1")},
	}}
	err := validateWithResolver(context.Background(), "http://rebind.example/", r)
	if !errors.Is(err, ErrBlockedIP) {
		t.Errorf("mixed-answer err = %v, want wraps ErrBlockedIP", err)
	}
}

func TestValidate_AcceptsPublicOnlyAnswer(t *testing.T) {
	r := &fakeResolver{m: map[string][]net.IP{
		"good.example": {net.ParseIP("1.1.1.1"), net.ParseIP("8.8.8.8")},
	}}
	if err := validateWithResolver(context.Background(), "http://good.example/", r); err != nil {
		t.Errorf("public-only err = %v, want nil", err)
	}
}

func TestValidate_RejectsLookupFailure(t *testing.T) {
	r := &fakeResolver{err: errors.New("nxdomain")}
	err := validateWithResolver(context.Background(), "http://nope.example/", r)
	if !errors.Is(err, ErrLookupFailed) {
		t.Errorf("err = %v, want wraps ErrLookupFailed", err)
	}
}

func TestCheckRedirect_BlocksPrivate(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1/admin")
	req := &http.Request{URL: u}
	err := checkRedirect(req, nil)
	if err == nil {
		t.Fatal("checkRedirect to loopback returned nil, want error")
	}
	if !strings.Contains(err.Error(), "blocked url") {
		t.Errorf("err = %v, want 'blocked url' message", err)
	}
}

func TestCheckRedirect_AllowsPublic(t *testing.T) {
	u, _ := url.Parse("http://1.1.1.1/")
	req := &http.Request{URL: u}
	if err := checkRedirect(req, nil); err != nil {
		t.Errorf("public redirect blocked: %v", err)
	}
}

// TestCheckRedirect_RejectsHostResolvingToPrivate proves redirect targets are
// re-validated with DNS awareness: a redirect to a hostname that resolves to a
// private address is rejected, defending against DNS-rebind style redirect
// SSRF (issue #271).
func TestCheckRedirect_RejectsHostResolvingToPrivate(t *testing.T) {
	prev := redirectResolver
	redirectResolver = &fakeResolver{m: map[string][]net.IP{
		"rebind.example": {net.ParseIP("10.0.0.1")},
	}}
	defer func() { redirectResolver = prev }()

	req, _ := http.NewRequest("GET", "http://rebind.example/x", nil)
	err := checkRedirect(req, nil)
	if err == nil {
		t.Fatal("checkRedirect allowed redirect to host resolving to a private IP")
	}
	if !errors.Is(err, ErrBlockedIP) {
		t.Errorf("err = %v, want wraps ErrBlockedIP", err)
	}
}

// TestCheckRedirect_RejectsHostResolvingToLoopback covers a redirect to a
// hostname resolving to loopback (e.g. localhost aliases).
func TestCheckRedirect_RejectsHostResolvingToLoopback(t *testing.T) {
	prev := redirectResolver
	redirectResolver = &fakeResolver{m: map[string][]net.IP{
		"sneaky.example": {net.ParseIP("127.0.0.1")},
	}}
	defer func() { redirectResolver = prev }()

	req, _ := http.NewRequest("GET", "http://sneaky.example/admin", nil)
	if err := checkRedirect(req, nil); err == nil {
		t.Fatal("checkRedirect allowed redirect to host resolving to loopback")
	}
}

// TestCheckRedirect_AllowsHostResolvingToPublic confirms the DNS-aware check
// does not over-reject a redirect to a hostname that resolves to a public IP.
func TestCheckRedirect_AllowsHostResolvingToPublic(t *testing.T) {
	prev := redirectResolver
	redirectResolver = &fakeResolver{m: map[string][]net.IP{
		"legit.example": {net.ParseIP("93.184.216.34")},
	}}
	defer func() { redirectResolver = prev }()

	req, _ := http.NewRequest("GET", "http://legit.example/ok", nil)
	if err := checkRedirect(req, nil); err != nil {
		t.Errorf("checkRedirect rejected a public redirect target: %v", err)
	}
}

func TestCheckRedirect_CapsRedirectCount(t *testing.T) {
	u, _ := url.Parse("http://1.1.1.1/")
	req := &http.Request{URL: u}
	via := make([]*http.Request, 10)
	if err := checkRedirect(req, via); err == nil {
		t.Error("10 redirects returned nil, want error")
	}
}

func TestSafeDialContext_RejectsPrivateResolution(t *testing.T) {
	r := &fakeResolver{m: map[string][]net.IP{
		"rebind.example": {net.ParseIP("127.0.0.1")},
	}}
	dialer := &net.Dialer{}
	dc := safeDialContext(dialer, r)
	_, err := dc(context.Background(), "tcp", "rebind.example:80")
	if !errors.Is(err, ErrBlockedIP) {
		t.Errorf("dial to private err = %v, want wraps ErrBlockedIP", err)
	}
}

func TestSafeDialContext_RejectsLiteralLoopback(t *testing.T) {
	dc := safeDialContext(&net.Dialer{}, nil)
	_, err := dc(context.Background(), "tcp", "127.0.0.1:80")
	if !errors.Is(err, ErrBlockedIP) {
		t.Errorf("dial to literal loopback err = %v, want wraps ErrBlockedIP", err)
	}
}
