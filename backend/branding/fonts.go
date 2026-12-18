package branding

import "strings"

// fontFace is one woff2 file under /platform/assets/fonts/ (served by
// iam.ServeFont) and the weight it covers: a range for variable fonts, a
// single weight for static ones.
type fontFace struct{ file, weight string }

// fontFiles lists the self-hosted fonts (fontsource 5.3.0, OFL). auth.css
// asks for 400 (text), 550/600 (labels, buttons) and 650 (headings).
// Barlow ships 400 and 600; 650 resolves to 600. Barlow Condensed ships
// only 700 and is a heading font (see headingOnly).
var fontFiles = map[string][]fontFace{
	"Inter":            {{"inter.woff2", "100 900"}},
	"Nunito":           {{"nunito.woff2", "200 1000"}},
	"Space Grotesk":    {{"space-grotesk.woff2", "300 700"}},
	"IBM Plex Sans":    {{"ibm-plex-sans.woff2", "100 700"}},
	"Barlow":           {{"barlow-400.woff2", "400"}, {"barlow-600.woff2", "600"}},
	"Barlow Condensed": {{"barlow-condensed-700.woff2", "700"}},
}

// headingOnly fonts ship bold only; as body font every text would be bold.
var headingOnly = map[string]bool{"Barlow Condensed": true}

// FontFileNames returns every font file the theme CSS may reference.
func FontFileNames() []string {
	var names []string
	for _, faces := range fontFiles {
		for _, f := range faces {
			names = append(names, f.file)
		}
	}
	return names
}

// ResolveFontStack picks the first self-hosted font named in a CSS font
// stack; a body stack skips heading-only fonts. Without one it returns
// "system-ui" and replaced=true, unless the stack names only generic
// families.
func ResolveFontStack(stack string, body bool) (font string, replaced bool) {
	sawNamed := false
	for _, part := range strings.Split(stack, ",") {
		name := strings.Trim(strings.TrimSpace(part), `"'`)
		for f := range fontFiles {
			if strings.EqualFold(name, f) && !(body && headingOnly[f]) {
				return f, false
			}
		}
		if name != "" && !isGenericFamily(name) {
			sawNamed = true
		}
	}
	return "system-ui", sawNamed
}

func firstFont(stack string) string {
	return strings.Trim(strings.TrimSpace(strings.Split(stack, ",")[0]), `"'`)
}

func isGenericFamily(name string) bool {
	switch strings.ToLower(name) {
	case "system-ui", "ui-sans-serif", "ui-serif", "ui-monospace", "ui-rounded", "-apple-system", "blinkmacsystemfont",
		"sans-serif", "serif", "monospace", "cursive", "fantasy", "segoe ui", "roboto", "helvetica", "helvetica neue", "arial":
		return true
	}
	return false
}
