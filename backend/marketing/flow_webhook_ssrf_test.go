package marketing

import (
	"strings"
	"testing"
)

// TestParseFlow_WebhookRejectsPrivateLiteralIP proves that a webhook pointing
// at a literal internal IP is rejected at parse time — no DNS required.
func TestParseFlow_WebhookRejectsPrivateLiteralIP(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://192.168.1.1/",
		"http://[::1]/",
		"http://[fd00::1]/",
	}
	for _, u := range cases {
		t.Run(u, func(t *testing.T) {
			y := "flow: f\ntrigger: event(signup)\nsteps:\n  - webhook: " + u + "\n  - stop\n"
			_, err := ParseFlow(y)
			if err == nil {
				t.Fatalf("ParseFlow allowed webhook %q", u)
			}
			if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "not allowed") {
				t.Errorf("err = %v, want message mentioning blocked/not allowed", err)
			}
		})
	}
}

// TestParseFlow_WebhookRejectsBadScheme proves non-http(s) schemes are rejected.
func TestParseFlow_WebhookRejectsBadScheme(t *testing.T) {
	cases := []string{
		"file:///etc/passwd",
		"gopher://internal/",
		"ftp://internal.example/",
	}
	for _, u := range cases {
		y := "flow: f\ntrigger: event(signup)\nsteps:\n  - webhook: " + u + "\n  - stop\n"
		if _, err := ParseFlow(y); err == nil {
			t.Errorf("ParseFlow allowed scheme in %q", u)
		}
	}
}

// TestParseFlow_WebhookAcceptsPublicHostname confirms we didn't over-reject.
func TestParseFlow_WebhookAcceptsPublicHostname(t *testing.T) {
	y := `flow: f
trigger: event(signup)
steps:
  - webhook: https://hooks.example.com/api
    body:
      email: "{{user.email}}"
  - stop
`
	if _, err := ParseFlow(y); err != nil {
		t.Errorf("ParseFlow rejected public hostname: %v", err)
	}
}
