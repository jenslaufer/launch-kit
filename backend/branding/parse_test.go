package branding

import (
	"strings"
	"testing"
)

func TestParseThemeSynonyms(t *testing.T) {
	res, err := ParseTheme(`@theme {
  /* model-thinking style */
  --color-accent: #0f6b5c;
  --color-paper: #f2f5f3;
  --color-panel: #fff;
  --color-ink: #0e1a17;
  --radius-md: 6px;
  --font-heading: "Space Grotesk", sans-serif;
  --font-mono: ui-monospace, monospace;
}`)
	if err != nil {
		t.Fatal(err)
	}
	want := Theme{"primary": "#0f6b5c", "bg": "#f2f5f3", "surface": "#fff", "text": "#0e1a17", "radius": "6px", "font-display": "Space Grotesk"}
	for role, v := range want {
		if res.Roles[role] != v {
			t.Errorf("role %s = %q, want %q", role, res.Roles[role], v)
		}
	}
	if len(res.Unmapped) != 1 || res.Unmapped[0] != "--font-mono" {
		t.Errorf("Unmapped = %v, want [--font-mono]", res.Unmapped)
	}
}

func TestParseThemeShadeScale(t *testing.T) {
	res, _ := ParseTheme(`--color-brand-600: oklch(0.55 0.2 260); --color-brand-700: oklch(0.48 0.2 260);`)
	if res.Roles["primary"] != "oklch(0.55 0.2 260)" || res.Roles["primary-hover"] != "oklch(0.48 0.2 260)" {
		t.Errorf("shade scale roles = %v", res.Roles)
	}
	res, _ = ParseTheme(`--color-primary: #111; --color-primary-600: #222;`)
	if res.Roles["primary"] != "#111" {
		t.Errorf("unsuffixed name must win, got %q", res.Roles["primary"])
	}
}

func TestParseThemeRejectsOversize(t *testing.T) {
	if _, err := ParseTheme(strings.Repeat("a", 8193)); err == nil {
		t.Error("8193-byte block accepted")
	}
}

func TestParseThemeDropsUnsafeValues(t *testing.T) {
	res, _ := ParseTheme(`--color-primary: url(https://evil.example/x);`)
	if _, ok := res.Roles["primary"]; ok {
		t.Error("unsafe value mapped to primary")
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, " "), "--color-primary") {
		t.Errorf("warnings %v should name --color-primary", res.Warnings)
	}
}
