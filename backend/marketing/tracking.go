package marketing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// clickSigningKey signs click-tracking URLs to prevent open-redirect abuse.
// Derived once at boot from SMTP_ENCRYPTION_KEY (see SetClickSigningKey).
// When nil, signing and verification are skipped (dev/test without the key).
var clickSigningKey []byte

// SetClickSigningKey configures the HMAC key used to sign click-tracking URLs.
func SetClickSigningKey(k []byte) { clickSigningKey = k }

// clickSig returns the hex HMAC-SHA256 over contactID, emailSlug and rawURL,
// bound with 0x00 separators so a signature cannot be replayed across a
// different url, contact, or email.
func clickSig(contactID, emailSlug, rawURL string) string {
	mac := hmac.New(sha256.New, clickSigningKey)
	mac.Write([]byte(contactID + "\x00" + emailSlug + "\x00" + rawURL))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) hasTrackingConsent(store *Store, contactID string) bool {
	val, err := store.GetContactProperty(contactID, "tracking_consent")
	return err == nil && val == "true"
}

func (h *Handler) TrackPixel(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/px/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		store := h.tenantStore(r)
		if h.hasTrackingConsent(store, parts[0]) {
			store.RecordEvent(parts[0], "open", parts[1], "")
		}
	}
	w.Header().Set("Content-Type", "image/gif")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Write(trackingPixel)
}

func (h *Handler) TrackClick(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/click/")
	parts := strings.SplitN(path, "/", 2)
	targetURL := r.URL.Query().Get("url")

	if targetURL == "" {
		http.Error(w, "missing url parameter", http.StatusBadRequest)
		return
	}

	parsed, err := url.Parse(targetURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		http.Error(w, "invalid redirect url", http.StatusBadRequest)
		return
	}

	// Verify the HMAC signature when signing is enabled. The signature binds
	// contactID + emailSlug + url, so a tampered or unsigned link is rejected
	// before the redirect fires (prevents laundered open-redirect phishing).
	if clickSigningKey != nil {
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			http.Error(w, "invalid signature", http.StatusBadRequest)
			return
		}
		sig := r.URL.Query().Get("sig")
		expected := clickSig(parts[0], parts[1], targetURL)
		if !hmac.Equal([]byte(sig), []byte(expected)) {
			http.Error(w, "invalid signature", http.StatusBadRequest)
			return
		}
	}

	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		store := h.tenantStore(r)
		if h.hasTrackingConsent(store, parts[0]) {
			store.RecordEvent(parts[0], "click", parts[1], targetURL)
		}
	}

	http.Redirect(w, r, targetURL, http.StatusFound)
}

// InjectTracking rewrites links through click tracking and appends a tracking pixel.
func InjectTracking(htmlBody, baseURL, contactID, emailSlug string) string {
	htmlBody = rewriteLinks(htmlBody, baseURL, contactID, emailSlug)
	pixelURL := fmt.Sprintf("%s/px/%s/%s", baseURL, contactID, emailSlug)
	htmlBody += fmt.Sprintf(`<img src="%s" width="1" height="1" alt="" style="display:none">`, pixelURL)
	return htmlBody
}

var linkRe = regexp.MustCompile(`(<a\s[^>]*?href=")([^"]+)(")`)

func rewriteLinks(htmlBody, baseURL, contactID, emailSlug string) string {
	return linkRe.ReplaceAllStringFunc(htmlBody, func(match string) string {
		sub := linkRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		// The href is HTML: "&amp;" means "&". Sign and redirect to the real URL.
		originalURL := html.UnescapeString(sub[2])
		if strings.HasPrefix(originalURL, "mailto:") ||
			strings.HasPrefix(originalURL, "#") ||
			strings.HasPrefix(originalURL, baseURL+"/click/") {
			return match
		}
		clickURL := fmt.Sprintf("%s/click/%s/%s?url=%s", baseURL, contactID, emailSlug, url.QueryEscape(originalURL))
		if clickSigningKey != nil {
			clickURL += "&sig=" + clickSig(contactID, emailSlug, originalURL)
		}
		return sub[1] + clickURL + sub[3]
	})
}
