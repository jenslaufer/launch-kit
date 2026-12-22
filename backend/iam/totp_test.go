package iam

import (
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfc6238Secret is the SHA1 seed of RFC 6238 Appendix B.
var rfc6238Secret = []byte("12345678901234567890")

// RFC 6238 Appendix B lists 8-digit SHA1 codes; a 6-digit code is the same
// value mod 10^6, i.e. its last six digits.
func TestTOTPMatchesRFC6238Vectors(t *testing.T) {
	for _, tc := range []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	} {
		step := totpStep(time.Unix(tc.unix, 0))
		if got := totpCode(rfc6238Secret, step); got != tc.want {
			t.Errorf("T=%d: code = %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestTOTPStepIsThirtySeconds(t *testing.T) {
	if totpStep(time.Unix(59, 0)) != 1 || totpStep(time.Unix(60, 0)) != 2 || totpStep(time.Unix(29, 0)) != 0 {
		t.Fatal("totpStep must be floor(unix / 30)")
	}
}

func TestMatchTOTPAcceptsCurrentStepPlusMinusOne(t *testing.T) {
	now := time.Unix(1234567890, 0)
	step := totpStep(now)
	for _, d := range []int64{-1, 0, 1} {
		got, ok := matchTOTP(rfc6238Secret, totpCode(rfc6238Secret, step+d), now)
		if !ok || got != step+d {
			t.Errorf("step %+d: got (%d, %v), want (%d, true)", d, got, ok, step+d)
		}
	}
	for _, d := range []int64{-3, -2, 2, 3} {
		if _, ok := matchTOTP(rfc6238Secret, totpCode(rfc6238Secret, step+d), now); ok {
			t.Errorf("step %+d accepted, want only the current step ±1", d)
		}
	}
}

func TestMatchTOTPRejectsMalformedCodes(t *testing.T) {
	now := time.Unix(1234567890, 0)
	good := totpCode(rfc6238Secret, totpStep(now))
	for _, c := range []string{"", "12345", "1234567", "abcdef", good + " ", "-" + good[1:]} {
		if _, ok := matchTOTP(rfc6238Secret, c, now); ok {
			t.Errorf("code %q accepted", c)
		}
	}
}

func TestNewTOTPSecretIs20RandomBytes(t *testing.T) {
	a, b := newTOTPSecret(), newTOTPSecret()
	if len(a) != 20 || len(b) != 20 {
		t.Fatalf("secret lengths = %d, %d; want 20 (RFC 4226 recommends 160 bits)", len(a), len(b))
	}
	if string(a) == string(b) {
		t.Fatal("two secrets are equal")
	}
}

func TestBase32SecretRoundTripsWithoutPadding(t *testing.T) {
	s := encodeBase32Secret(rfc6238Secret)
	if strings.Contains(s, "=") {
		t.Fatalf("secret %q has padding; authenticator apps expect none", s)
	}
	got, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
	if err != nil || string(got) != string(rfc6238Secret) {
		t.Fatalf("decode %q = %q, %v", s, got, err)
	}
}

func TestOTPAuthURICarriesIssuerAccountAndParameters(t *testing.T) {
	raw := otpauthURI("Acme App", "alice@example.com", "JBSWY3DPEHPK3PXP")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("uri = %q, want otpauth://totp/...", raw)
	}
	if label, _ := url.PathUnescape(u.EscapedPath()); label != "/Acme App:alice@example.com" {
		t.Errorf("label = %q, want /Acme App:alice@example.com", label)
	}
	q := u.Query()
	for k, want := range map[string]string{"secret": "JBSWY3DPEHPK3PXP", "issuer": "Acme App", "algorithm": "SHA1", "digits": "6", "period": "30"} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
}
