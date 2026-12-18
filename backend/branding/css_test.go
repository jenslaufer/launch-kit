package branding

import (
	"strings"
	"testing"
)

func TestThemeCSSFillsAllRolesLight(t *testing.T) {
	css := string(ThemeCSS(Theme{"primary": "#0f6b5c"}))
	for _, want := range []string{
		":root:root{", "--color-primary:#0f6b5c", "--color-bg:" + LightDefaults["bg"], "--color-danger:" + LightDefaults["danger"],
		"--color-on-primary:#ffffff", "color-scheme:light", "@media (prefers-color-scheme:dark)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("theme.css missing %q:\n%s", want, css)
		}
	}
}

func TestThemeCSSDerivesHover(t *testing.T) {
	css := string(ThemeCSS(Theme{"primary": "#0f6b5c"}))
	if !strings.Contains(css, "--color-primary-hover:color-mix(in oklab,var(--color-primary) 85%,var(--color-text))") {
		t.Errorf("no derived hover:\n%s", css)
	}
	css = string(ThemeCSS(Theme{"primary": "#0f6b5c", "primary-hover": "#0a5246"}))
	if !strings.Contains(css, "--color-primary-hover:#0a5246") {
		t.Errorf("explicit hover ignored:\n%s", css)
	}
}

func TestThemeCSSFontFace(t *testing.T) {
	css := string(ThemeCSS(Theme{"font-sans": "Nunito"}))
	for _, want := range []string{`@font-face{font-family:"Nunito"`, `src:url(/platform/assets/fonts/nunito.woff2) format("woff2")`, "font-display:swap", `--font-sans:"Nunito",`} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q:\n%s", want, css)
		}
	}
	if css := string(ThemeCSS(Theme{"font-sans": "system-ui"})); strings.Contains(css, "@font-face") {
		t.Errorf("system-ui must not emit @font-face:\n%s", css)
	}
}

func TestThemeCSSEmptyForEmptyTheme(t *testing.T) {
	if css := ThemeCSS(Theme{}); len(css) != 0 {
		t.Errorf("empty theme gave %q", css)
	}
}

// Links and focus rings use --color-link: the primary when it reads on the
// surface (4.5:1), else the text color.
func TestThemeCSSLinkColorKeepsContrast(t *testing.T) {
	if css := string(ThemeCSS(Theme{"primary": "#0f6b5c"})); !strings.Contains(css, "--color-link:#0f6b5c") {
		t.Errorf("dark primary should be the link color:\n%s", css)
	}
	if css := string(ThemeCSS(Theme{"primary": "#facc15"})); !strings.Contains(css, "--color-link:"+LightDefaults["text"]) {
		t.Errorf("yellow primary must fall back to the text color:\n%s", css)
	}
}

func TestThemeCSSDisplayFontFallsBackToSans(t *testing.T) {
	if css := string(ThemeCSS(Theme{"font-sans": "Inter"})); !strings.Contains(css, `--font-display:"Inter",`) {
		t.Errorf("font-display should follow font-sans:\n%s", css)
	}
}

// Static fonts ship one file per weight; each gets its own @font-face with
// that exact weight, so the browser never synthesizes bold.
func TestThemeCSSStaticFontFaces(t *testing.T) {
	css := string(ThemeCSS(Theme{"font-sans": "Barlow", "font-display": "Barlow Condensed"}))
	for _, want := range []string{
		`@font-face{font-family:"Barlow";src:url(/platform/assets/fonts/barlow-400.woff2) format("woff2");font-weight:400;`,
		`@font-face{font-family:"Barlow";src:url(/platform/assets/fonts/barlow-600.woff2) format("woff2");font-weight:600;`,
		`@font-face{font-family:"Barlow Condensed";src:url(/platform/assets/fonts/barlow-condensed-700.woff2) format("woff2");font-weight:700;`,
		`--font-sans:"Barlow",`, `--font-display:"Barlow Condensed",`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q:\n%s", want, css)
		}
	}
}

// Variable fonts declare their real axis range, not a blanket 100 900.
func TestThemeCSSVariableFontWeightRange(t *testing.T) {
	for font, want := range map[string]string{
		"IBM Plex Sans": `src:url(/platform/assets/fonts/ibm-plex-sans.woff2) format("woff2");font-weight:100 700;`,
		"Nunito":        "font-weight:200 1000;",
		"Space Grotesk": "font-weight:300 700;",
		"Inter":         "font-weight:100 900;",
	} {
		if css := string(ThemeCSS(Theme{"font-sans": font})); !strings.Contains(css, want) {
			t.Errorf("%s: missing %q:\n%s", font, want, css)
		}
	}
}

func TestResolveFontStackNewFonts(t *testing.T) {
	for stack, want := range map[string]string{
		`"IBM Plex Sans", system-ui, sans-serif`:         "IBM Plex Sans",
		`"Barlow Condensed", "Arial Narrow", sans-serif`: "Barlow Condensed",
		`Barlow, system-ui`:                              "Barlow",
	} {
		if got, replaced := ResolveFontStack(stack, false); got != want || replaced {
			t.Errorf("%s → %q, %v; want %q", stack, got, replaced, want)
		}
	}
}

// Every face the CSS references must be a file iam.ServeFont serves.
func TestFontFileNamesListsEveryFace(t *testing.T) {
	names := map[string]bool{}
	for _, n := range FontFileNames() {
		names[n] = true
	}
	for _, n := range []string{"inter.woff2", "nunito.woff2", "space-grotesk.woff2", "ibm-plex-sans.woff2", "barlow-400.woff2", "barlow-600.woff2", "barlow-condensed-700.woff2"} {
		if !names[n] {
			t.Errorf("FontFileNames misses %s", n)
		}
	}
}

// Barlow Condensed ships only its 700 face: as body font every text would
// render bold, so body stacks skip it.
func TestResolveFontStackBodySkipsHeadingOnlyFonts(t *testing.T) {
	cases := []struct {
		stack string
		body  bool
		want  string
		repl  bool
	}{
		{`"Barlow Condensed", Barlow, sans-serif`, true, "Barlow", false},
		{`"Barlow Condensed", sans-serif`, true, "system-ui", true},
		{`"Barlow Condensed", sans-serif`, false, "Barlow Condensed", false},
	}
	for _, c := range cases {
		if got, repl := ResolveFontStack(c.stack, c.body); got != c.want || repl != c.repl {
			t.Errorf("%s (body %v) → %q, %v; want %q, %v", c.stack, c.body, got, repl, c.want, c.repl)
		}
	}
}
