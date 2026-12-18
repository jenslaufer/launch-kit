package branding

import (
	"bytes"
	"fmt"
)

// ThemeCSS renders a tenant theme as CSS custom properties. Every color role
// is set (missing ones from LightDefaults) and color-scheme is light, so a
// dark OS setting never mixes the dark defaults of auth.css with tenant
// colors. :root:root outranks the unlayered dark block in auth.css. An empty
// theme yields an empty stylesheet.
func ThemeCSS(t Theme) []byte {
	if len(t) == 0 {
		return nil
	}
	val := func(role string) string {
		if v, ok := t[role]; ok {
			return v
		}
		if role == "font-display" {
			if v, ok := t["font-sans"]; ok {
				return v // spec: headings follow the body font
			}
		}
		return LightDefaults[role]
	}
	var b bytes.Buffer
	for _, role := range []string{"font-sans", "font-display"} {
		if role == "font-display" && t["font-display"] == t["font-sans"] {
			continue
		}
		for _, f := range fontFiles[t[role]] {
			fmt.Fprintf(&b, `@font-face{font-family:"%s";src:url(/platform/assets/fonts/%s) format("woff2");font-weight:%s;font-style:normal;font-display:swap}`, t[role], f.file, f.weight)
		}
	}
	var decl bytes.Buffer
	for _, role := range Roles {
		switch {
		case role == "primary-hover" && t[role] == "":
			decl.WriteString("--color-primary-hover:color-mix(in oklab,var(--color-primary) 85%,var(--color-text));")
		case role == "radius":
			fmt.Fprintf(&decl, "--radius:%s;", val(role))
		case role == "font-sans" || role == "font-display":
			fmt.Fprintf(&decl, "--%s:%s;", role, fontValue(val(role)))
		default:
			fmt.Fprintf(&decl, "--color-%s:%s;", role, val(role))
		}
	}
	link := val("primary")
	if contrastRatio(link, val("surface")) < 4.5 {
		link = val("text")
	}
	fmt.Fprintf(&decl, "--color-link:%s;--color-on-primary:%s;color-scheme:light", link, OnPrimary(val("primary")))
	fmt.Fprintf(&b, ":root:root{%s}@media (prefers-color-scheme:dark){:root:root{%s}}", decl.String(), decl.String())
	return b.Bytes()
}

// fontValue turns a resolved font into a stack with system fallback.
func fontValue(font string) string {
	if _, ok := fontFiles[font]; ok {
		return `"` + font + `",` + systemStack
	}
	return systemStack
}
