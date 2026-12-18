package branding

import (
	"bytes"
	"errors"
	"regexp"
)

// MaxLogoBytes caps an uploaded logo.
const MaxLogoBytes = 204800

var (
	svgScriptRe   = regexp.MustCompile(`(?i)<script|javascript:|\son[a-z]+\s*=`)
	svgExternalRe = regexp.MustCompile(`(?i)(xlink:)?href\s*=\s*["']?\s*(https?:|//)`)
	svgRootRe     = regexp.MustCompile(`(?is)^\s*(<\?xml[^>]*>\s*)?(<!--.*?-->\s*)*(<!doctype[^>]*>\s*)?<svg[\s>]`)
)

// CheckLogo accepts PNG, JPEG, WebP and SVG up to MaxLogoBytes. The content
// type must match the file's signature. SVGs with scripts, event handlers or
// external references are rejected rather than sanitized.
func CheckLogo(data []byte, contentType string) error {
	if len(data) > MaxLogoBytes {
		return errors.New("Logo ist größer als 200 KB")
	}
	switch contentType {
	case "image/png":
		if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return errors.New("Datei ist kein PNG")
		}
	case "image/jpeg":
		if !bytes.HasPrefix(data, []byte("\xff\xd8\xff")) {
			return errors.New("Datei ist kein JPEG")
		}
	case "image/webp":
		if len(data) < 12 || !bytes.HasPrefix(data, []byte("RIFF")) || string(data[8:12]) != "WEBP" {
			return errors.New("Datei ist kein WebP")
		}
	case "image/svg+xml":
		if !svgRootRe.Match(data) {
			return errors.New("Datei ist kein SVG")
		}
		if svgScriptRe.Match(data) || svgExternalRe.Match(data) {
			return errors.New("SVG enthält Skripte oder externe Verweise")
		}
	default:
		return errors.New("erlaubt sind PNG, JPEG, WebP und SVG")
	}
	return nil
}
