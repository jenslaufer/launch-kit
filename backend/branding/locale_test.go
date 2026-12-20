package branding

import "testing"

func TestValidateLocaleAndTerms(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   Settings
		field string
	}{
		{"unknown locale", Settings{Locale: "fr"}, "locale"},
		{"upper-case locale", Settings{Locale: "EN"}, "locale"},
		{"http terms", Settings{TermsURL: "http://x.de/agb"}, "terms_url"},
		{"terms not url", Settings{TermsURL: "javascript:alert(1)"}, "terms_url"},
	} {
		_, _, errs := c.set.Validate()
		if len(errs) != 1 || errs[0].Field != c.field {
			t.Errorf("%s: errs = %v, want one on %s", c.name, errs, c.field)
		}
	}
	for _, loc := range []string{"", "de", "en", " en "} {
		got, _, errs := Settings{Locale: loc, TermsURL: " https://x.de/terms "}.Validate()
		if len(errs) != 0 || got.TermsURL != "https://x.de/terms" {
			t.Errorf("locale %q: errs %v, terms %q", loc, errs, got.TermsURL)
		}
	}
}

func TestLang(t *testing.T) {
	for loc, want := range map[string]string{"": "de", "de": "de", "en": "en", "fr": "de"} {
		if got := (Settings{Locale: loc}).Lang(); got != want {
			t.Errorf("Lang(%q) = %q, want %q", loc, got, want)
		}
	}
}
