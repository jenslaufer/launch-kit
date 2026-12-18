package branding

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name  string
		set   Settings
		field string
	}{
		{"named color", Settings{Theme: Theme{"primary": "red"}}, "theme.primary"},
		{"var in rgb", Settings{Theme: Theme{"primary": "rgb(1,2,var(--x))"}}, "theme.primary"},
		{"short hex", Settings{Theme: Theme{"bg": "#12"}}, "theme.bg"},
		{"expression", Settings{Theme: Theme{"text": "expression(1)"}}, "theme.text"},
		{"em radius", Settings{Theme: Theme{"radius": "1em"}}, "theme.radius"},
		{"negative radius", Settings{Theme: Theme{"radius": "-1px"}}, "theme.radius"},
		{"unknown role", Settings{Theme: Theme{"shadow": "#000"}}, "theme.shadow"},
		{"http imprint", Settings{ImprintURL: "http://x.de/impressum"}, "imprint_url"},
		{"privacy not url", Settings{PrivacyURL: "javascript:alert(1)"}, "privacy_url"},
		{"long app name", Settings{AppName: strings.Repeat("a", 61)}, "app_name"},
	}
	for _, c := range cases {
		_, _, errs := c.set.Validate()
		if len(errs) != 1 || errs[0].Field != c.field {
			t.Errorf("%s: errs = %v, want one on %s", c.name, errs, c.field)
		}
	}
}

func TestValidateAcceptsAndTrims(t *testing.T) {
	set := Settings{AppName: "  Kanban  ", ImprintURL: "https://example.com/impressum", Theme: Theme{
		"primary": "#0F6B5C", "bg": "rgb(242 245 243)", "surface": "hsl(0 0% 100%)", "text": "oklch(0.2 0.02 180)", "radius": "0.5rem",
	}}
	got, warnings, errs := set.Validate()
	if len(errs) != 0 || len(warnings) != 0 {
		t.Fatalf("errs %v warnings %v", errs, warnings)
	}
	if got.AppName != "Kanban" {
		t.Errorf("AppName = %q", got.AppName)
	}
}

func TestValidateNormalizesFontStack(t *testing.T) {
	got, warnings, errs := Settings{Theme: Theme{"font-sans": `"Public Sans", "Inter", sans-serif`}}.Validate()
	if len(errs) != 0 || got.Theme["font-sans"] != "Inter" || len(warnings) != 0 {
		t.Errorf("font-sans = %q, warnings %v, errs %v", got.Theme["font-sans"], warnings, errs)
	}
	got, warnings, _ = Settings{Theme: Theme{"font-display": `"DM Sans", sans-serif`}}.Validate()
	if got.Theme["font-display"] != "system-ui" || len(warnings) != 1 || !strings.Contains(warnings[0], "DM Sans") {
		t.Errorf("font-display = %q, warnings %v", got.Theme["font-display"], warnings)
	}
}

// LightDefaults fill roles a tenant leaves out; they must equal the default
// theme the compiled stylesheet ships, or a branded page drifts from it.
func TestLightDefaultsMatchAuthCSS(t *testing.T) {
	src, err := os.ReadFile("../iam/styles/auth.css")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)@theme static \{(.*?)\n\}`).FindSubmatch(src)
	if block == nil {
		t.Fatal("no @theme static block")
	}
	for _, role := range Roles {
		name := "--color-" + role
		if strings.HasPrefix(role, "font-") || role == "radius" {
			name = "--" + role
		}
		m := regexp.MustCompile(regexp.QuoteMeta(name) + `:\s*([^;]+);`).FindSubmatch(block[1])
		if m == nil {
			t.Errorf("%s missing in auth.css", name)
			continue
		}
		if got := LightDefaults[role]; got != string(m[1]) {
			t.Errorf("LightDefaults[%s] = %q, auth.css has %q", role, got, m[1])
		}
	}
}

func TestValidateRejectsHeadingOnlyFontAsBody(t *testing.T) {
	got, warnings, errs := Settings{Theme: Theme{"font-sans": "Barlow Condensed", "font-display": "Barlow Condensed"}}.Validate()
	if len(errs) != 0 || got.Theme["font-sans"] != "system-ui" || got.Theme["font-display"] != "Barlow Condensed" {
		t.Fatalf("theme %v, errs %v", got.Theme, errs)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "nur für Überschriften") {
		t.Errorf("warnings %v", warnings)
	}
}
