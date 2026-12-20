package tenant

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jenslaufer/launch-kit/branding"
)

// BrandingMigrations adds the branding columns to tenants. main.go runs them
// with the other column migrations; tests reuse them.
var BrandingMigrations = []string{
	"ALTER TABLE tenants ADD COLUMN brand_app_name TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE tenants ADD COLUMN brand_theme TEXT NOT NULL DEFAULT '{}'",
	"ALTER TABLE tenants ADD COLUMN brand_logo BLOB",
	"ALTER TABLE tenants ADD COLUMN brand_logo_type TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE tenants ADD COLUMN brand_imprint_url TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE tenants ADD COLUMN brand_privacy_url TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE tenants ADD COLUMN brand_version INTEGER NOT NULL DEFAULT 0",
	"ALTER TABLE tenants ADD COLUMN brand_terms_url TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE tenants ADD COLUMN brand_locale TEXT NOT NULL DEFAULT ''",
}

var errTenantNotFound = errors.New("tenant not found")

// GetBranding returns a tenant's branding without the logo bytes. It
// implements iam.BrandingProvider together with GetLogo.
func (s *Store) GetBranding(tenantID string) (branding.Branding, error) {
	var b branding.Branding
	var theme string
	err := s.db.QueryRow(`SELECT name, brand_app_name, brand_theme, brand_logo IS NOT NULL, brand_logo_type, brand_imprint_url, brand_privacy_url, brand_terms_url, brand_locale, brand_version
		FROM tenants WHERE id = ?`, tenantID).
		Scan(&b.TenantName, &b.AppName, &theme, &b.HasLogo, &b.LogoType, &b.ImprintURL, &b.PrivacyURL, &b.TermsURL, &b.Locale, &b.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return b, errTenantNotFound
	}
	if err != nil {
		return b, err
	}
	b.Theme = branding.Theme{}
	if err := json.Unmarshal([]byte(theme), &b.Theme); err != nil {
		return b, fmt.Errorf("decode brand_theme: %w", err)
	}
	return b, nil
}

// UpdateBranding stores validated settings and returns the new version.
func (s *Store) UpdateBranding(tenantID string, set branding.Settings) (int, error) {
	theme := set.Theme
	if theme == nil {
		theme = branding.Theme{}
	}
	raw, err := json.Marshal(theme)
	if err != nil {
		return 0, err
	}
	return s.bump(`UPDATE tenants SET brand_app_name = ?, brand_theme = ?, brand_imprint_url = ?, brand_privacy_url = ?, brand_terms_url = ?, brand_locale = ?,
		brand_version = brand_version + 1 WHERE id = ? RETURNING brand_version`, set.AppName, string(raw), set.ImprintURL, set.PrivacyURL, set.TermsURL, set.Locale, tenantID)
}

// SetLogo stores a checked logo and returns the new version.
func (s *Store) SetLogo(tenantID string, data []byte, contentType string) (int, error) {
	return s.bump(`UPDATE tenants SET brand_logo = ?, brand_logo_type = ?, brand_version = brand_version + 1 WHERE id = ? RETURNING brand_version`,
		data, contentType, tenantID)
}

// DeleteLogo removes the logo and returns the new version.
func (s *Store) DeleteLogo(tenantID string) (int, error) {
	return s.bump(`UPDATE tenants SET brand_logo = NULL, brand_logo_type = '', brand_version = brand_version + 1 WHERE id = ? RETURNING brand_version`, tenantID)
}

// GetLogo returns the logo bytes and type; sql.ErrNoRows when there is none.
func (s *Store) GetLogo(tenantID string) ([]byte, string, error) {
	var data []byte
	var typ string
	err := s.db.QueryRow(`SELECT brand_logo, brand_logo_type FROM tenants WHERE id = ? AND brand_logo IS NOT NULL`, tenantID).Scan(&data, &typ)
	return data, typ, err
}

func (s *Store) bump(query string, args ...any) (int, error) {
	var v int
	err := s.db.QueryRow(query, args...).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errTenantNotFound
	}
	return v, err
}
