package branding

import (
	"bytes"
	"testing"
)

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n0000")
	jpegMagic = []byte("\xff\xd8\xff\xe00000")
	webpMagic = []byte("RIFF0000WEBPVP8 ")
)

func TestCheckLogo(t *testing.T) {
	ok := []struct {
		data []byte
		typ  string
	}{
		{pngMagic, "image/png"}, {jpegMagic, "image/jpeg"}, {webpMagic, "image/webp"},
		{[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#0f6b5c"/></svg>`), "image/svg+xml"},
	}
	for _, c := range ok {
		if err := CheckLogo(c.data, c.typ); err != nil {
			t.Errorf("%s rejected: %v", c.typ, err)
		}
	}
	bad := []struct {
		name string
		data []byte
		typ  string
	}{
		{"type mismatch", pngMagic, "image/jpeg"},
		{"unknown type", pngMagic, "image/gif"},
		{"too large", append(append([]byte{}, pngMagic...), bytes.Repeat([]byte{0}, 204801)...), "image/png"},
		{"svg script", []byte(`<svg><script>alert(1)</script></svg>`), "image/svg+xml"},
		{"svg onload", []byte(`<svg onload="alert(1)"></svg>`), "image/svg+xml"},
		{"svg javascript", []byte(`<svg><a href="javascript:alert(1)"/></svg>`), "image/svg+xml"},
		{"svg external href", []byte(`<svg><image href="https://evil.example/x.png"/></svg>`), "image/svg+xml"},
		{"svg external xlink", []byte(`<svg><use xlink:href="//evil.example/s.svg#a"/></svg>`), "image/svg+xml"},
		{"svg not svg", []byte(`<html></html>`), "image/svg+xml"},
	}
	for _, c := range bad {
		if err := CheckLogo(c.data, c.typ); err == nil {
			t.Errorf("%s accepted", c.name)
		}
	}
}
