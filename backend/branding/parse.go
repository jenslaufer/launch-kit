package branding

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const maxThemeText = 8192

// ParseResult is what a pasted @theme block maps to. Nothing is stored.
type ParseResult struct {
	Roles    Theme    `json:"roles"`
	Unmapped []string `json:"unmapped"`
	Warnings []string `json:"warnings"`
}

// colorSynonyms maps the part after --color- to a role (spec: "Theme roles").
var colorSynonyms = map[string]string{
	"primary": "primary", "accent": "primary", "brand": "primary",
	"primary-hover": "primary-hover", "primary-dark": "primary-hover", "accent-hover": "primary-hover",
	"bg": "bg", "background": "bg", "paper": "bg", "base": "bg",
	"surface": "surface", "card": "surface", "panel": "surface",
	"text": "text", "foreground": "text", "fg": "text", "ink": "text",
	"muted": "muted", "muted-foreground": "muted", "subtle": "muted", "secondary": "muted",
	"border": "border", "line": "border", "rule": "border",
	"danger": "danger", "error": "danger", "destructive": "danger",
}

var (
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	declRe    = regexp.MustCompile(`(--[a-zA-Z0-9-]+)\s*:\s*([^;{}]+?)\s*(;|}|$)`)
	shadeRe   = regexp.MustCompile(`^(.+)-(600|700)$`)
)

// ParseTheme maps the declarations of a pasted @theme block onto the roles.
// Unknown variables land in Unmapped; values that fail validation are
// dropped with a warning. It errors only for text over 8 KB.
func ParseTheme(text string) (ParseResult, error) {
	res := ParseResult{Roles: Theme{}, Unmapped: []string{}, Warnings: []string{}}
	if len(text) > maxThemeText {
		return res, errors.New("theme block larger than 8 KB")
	}
	text = commentRe.ReplaceAllString(text, "")
	// exact names beat shade fallbacks
	type cand struct{ name, value string }
	exact := map[string]cand{}
	shade := map[string]cand{}
	for _, m := range declRe.FindAllStringSubmatch(text, -1) {
		name, value := m[1], strings.TrimSpace(m[2])
		role, isShade := mapName(name)
		if role == "" {
			res.Unmapped = append(res.Unmapped, name)
			continue
		}
		if unsafeValue(value) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: unzulässiger Wert ignoriert", name))
			continue
		}
		target := exact
		if isShade {
			target = shade
		}
		if _, seen := target[role]; !seen {
			target[role] = cand{name, value}
		}
	}
	for role, c := range shade {
		if _, ok := exact[role]; !ok {
			exact[role] = c
		}
	}
	for role, c := range exact {
		norm, warning, err := checkValue(role, c.value)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", c.name, err))
			continue
		}
		if warning != "" {
			res.Warnings = append(res.Warnings, warning)
		}
		res.Roles[role] = norm
	}
	sort.Strings(res.Warnings)
	return res, nil
}

// mapName returns the role for a variable and whether it came from a shade
// scale (-600 → base role, -700 → hover).
func mapName(name string) (role string, shade bool) {
	switch name {
	case "--radius", "--radius-md", "--radius-lg":
		return "radius", false
	case "--font-sans":
		return "font-sans", false
	case "--font-display", "--font-heading":
		return "font-display", false
	}
	key, ok := strings.CutPrefix(name, "--color-")
	if !ok {
		return "", false
	}
	if r, ok := colorSynonyms[key]; ok {
		return r, false
	}
	if m := shadeRe.FindStringSubmatch(key); m != nil {
		if base, ok := colorSynonyms[m[1]]; ok && base == "primary" {
			if m[2] == "600" {
				return "primary", true
			}
			return "primary-hover", true
		}
	}
	return "", false
}
