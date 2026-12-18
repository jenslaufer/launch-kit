package pathutil

import "testing"

func TestStripDomainPrefix(t *testing.T) {
	tests := []struct {
		input, want string
	}{
		{"/auth/login", "/login"},
		{"/auth", "/"},
		{"/marketing/admin/contacts", "/admin/contacts"},
		{"/marketing", "/"},
		{"/unknown/path", "/unknown/path"},
		{"/login", "/login"},
		{"/", "/"},
	}
	for _, tt := range tests {
		if got := StripDomainPrefix(tt.input); got != tt.want {
			t.Errorf("StripDomainPrefix(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestStripTenantAndDomain(t *testing.T) {
	tests := []struct {
		input, want string
	}{
		{"/t/demo/auth/login", "/login"},
		{"/t/demo/marketing/track/123", "/track/123"},
		{"/t/demo/auth", "/"},
		{"/login", "/login"},
		{"/t/demo/unknown", "/unknown"},
	}
	for _, tt := range tests {
		if got := StripTenantAndDomain(tt.input); got != tt.want {
			t.Errorf("StripTenantAndDomain(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestTenantSlug(t *testing.T) {
	cases := map[string]string{
		"/t/default/auth/login": "default",
		"/t/acme/authorize":     "acme",
		"/t//auth/login":        "",
		"/t/noslash":            "",
		"/auth/login":           "",
		"/login":                "",
	}
	for path, want := range cases {
		if got := TenantSlug(path); got != want {
			t.Errorf("TenantSlug(%q) = %q, want %q", path, got, want)
		}
	}
}
