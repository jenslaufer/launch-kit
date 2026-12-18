package pathutil

import "strings"

var DomainPrefixes = []string{"/auth", "/marketing"}

// StripDomainPrefix removes a domain prefix (/auth, /marketing) from the path.
func StripDomainPrefix(path string) string {
	for _, dp := range DomainPrefixes {
		if strings.HasPrefix(path, dp+"/") || path == dp {
			path = strings.TrimPrefix(path, dp)
			if path == "" {
				path = "/"
			}
			return path
		}
	}
	return path
}

// TenantSlug returns the slug of a /t/{slug}/... path, or "" when the path
// carries no tenant prefix.
func TenantSlug(path string) string {
	if !strings.HasPrefix(path, "/t/") {
		return ""
	}
	rest := path[3:]
	if idx := strings.Index(rest, "/"); idx > 0 {
		return rest[:idx]
	}
	return ""
}

// StripTenantAndDomain strips /t/{slug}/ prefix and then the domain prefix.
func StripTenantAndDomain(path string) string {
	if strings.HasPrefix(path, "/t/") {
		if idx := strings.Index(path[3:], "/"); idx >= 0 {
			path = path[3+idx:]
		}
	}
	return StripDomainPrefix(path)
}
