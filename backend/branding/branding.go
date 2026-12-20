// Package branding holds a tenant's look for the hosted auth pages: the
// theme roles the templates use, validation of tenant input, the @theme
// parser and the generated theme.css. It has no dependencies on other
// launch-kit packages.
package branding

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Roles are the theme tokens the templates use. Colors map to --color-<role>;
// radius and the fonts map to --<role>.
var Roles = []string{"primary", "primary-hover", "bg", "surface", "text", "muted", "border", "danger", "radius", "font-sans", "font-display"}

const systemStack = `ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif`

// LightDefaults is the default theme of backend/iam/styles/auth.css. It fills
// roles a tenant leaves out (a test keeps both in sync).
var LightDefaults = Theme{
	"primary":       "#1d1f24",
	"primary-hover": "#3a3d45",
	"bg":            "#f6f6f7",
	"surface":       "#ffffff",
	"text":          "#17181c",
	"muted":         "#63656f",
	"border":        "#dcdde2",
	"danger":        "#c4302a",
	"radius":        "0.5rem",
	"font-sans":     systemStack,
	"font-display":  systemStack,
}

// Theme maps a role to its validated value.
type Theme map[string]string

// Settings is what a tenant sets. Locale ("de", "en" or empty for German)
// picks the language of the hosted auth pages and auth mails.
type Settings struct {
	AppName    string `json:"app_name"`
	ImprintURL string `json:"imprint_url"`
	PrivacyURL string `json:"privacy_url"`
	TermsURL   string `json:"terms_url"`
	Locale     string `json:"locale"`
	Theme      Theme  `json:"theme"`
}

// Lang is the page language: "en" or German.
func (s Settings) Lang() string {
	if s.Locale == "en" {
		return "en"
	}
	return "de"
}

// Branding is a tenant's stored branding as the pages need it.
type Branding struct {
	Settings
	TenantName string
	HasLogo    bool
	LogoType   string
	Version    int
}

// DisplayName is the app name, falling back to the tenant name.
func (b Branding) DisplayName() string {
	if b.AppName != "" {
		return b.AppName
	}
	return b.TenantName
}

// FieldError names an invalid field, e.g. "theme.primary".
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

const maxAppName = 60
const maxURL = 500

func isColorRole(role string) bool {
	return role != "radius" && !strings.HasPrefix(role, "font-")
}

func isRole(role string) bool {
	for _, r := range Roles {
		if r == role {
			return true
		}
	}
	return false
}

var radiusRe = regexp.MustCompile(`^(\d+(\.\d+)?|\.\d+)(px|rem)$`)

// unsafeValue reports text that could escape a CSS declaration or load
// something. Such values never reach theme.css.
func unsafeValue(v string) bool {
	lower := strings.ToLower(v)
	for _, bad := range []string{"url(", "@import", "</", `\`, ";", "{", "}"} {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	return false
}

// checkValue validates one role value and returns its normalized form.
func checkValue(role, v string) (string, string, error) {
	v = strings.TrimSpace(v)
	switch {
	case unsafeValue(v):
		return "", "", fmt.Errorf("unzulässiger Wert")
	case role == "radius":
		if !radiusRe.MatchString(v) {
			return "", "", fmt.Errorf("Rundung als px oder rem angeben, z. B. 8px")
		}
		return v, "", nil
	case strings.HasPrefix(role, "font-"):
		font, replaced := ResolveFontStack(v, role == "font-sans")
		if replaced {
			first := firstFont(v)
			if role == "font-sans" && headingOnly[first] {
				return font, fmt.Sprintf("Schrift %s gibt es nur für Überschriften, verwendet wird die Systemschrift", first), nil
			}
			return font, fmt.Sprintf("Schrift %s ist nicht verfügbar, verwendet wird die Systemschrift", first), nil
		}
		return font, "", nil
	default:
		if _, ok := parseColor(v); !ok {
			return "", "", fmt.Errorf("Farbe als Hex, rgb(), hsl() oder oklch() angeben")
		}
		return v, "", nil
	}
}

func checkURL(raw string) error {
	if len(raw) > maxURL {
		return fmt.Errorf("höchstens %d Zeichen", maxURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("eine https://-Adresse angeben")
	}
	return nil
}

// Validate checks tenant input and returns the normalized settings, warnings
// (e.g. a replaced font) and field errors. Callers store only error-free input.
func (s Settings) Validate() (Settings, []string, []FieldError) {
	out := Settings{AppName: strings.TrimSpace(s.AppName), ImprintURL: strings.TrimSpace(s.ImprintURL), PrivacyURL: strings.TrimSpace(s.PrivacyURL),
		TermsURL: strings.TrimSpace(s.TermsURL), Locale: strings.TrimSpace(s.Locale), Theme: Theme{}}
	var warnings []string
	var errs []FieldError
	if utf8.RuneCountInString(out.AppName) > maxAppName {
		errs = append(errs, FieldError{"app_name", fmt.Sprintf("höchstens %d Zeichen", maxAppName)})
	}
	if out.Locale != "" && out.Locale != "de" && out.Locale != "en" {
		errs = append(errs, FieldError{"locale", `"de" oder "en" angeben`})
	}
	for field, v := range map[string]string{"imprint_url": out.ImprintURL, "privacy_url": out.PrivacyURL, "terms_url": out.TermsURL} {
		if v == "" {
			continue
		}
		if err := checkURL(v); err != nil {
			errs = append(errs, FieldError{field, err.Error()})
		}
	}
	for role, v := range s.Theme {
		if !isRole(role) {
			errs = append(errs, FieldError{"theme." + role, "unbekannte Rolle"})
			continue
		}
		norm, warning, err := checkValue(role, v)
		if err != nil {
			errs = append(errs, FieldError{"theme." + role, err.Error()})
			continue
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		out.Theme[role] = norm
	}
	return out, warnings, errs
}
