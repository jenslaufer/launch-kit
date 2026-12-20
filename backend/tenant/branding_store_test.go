package tenant

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/jenslaufer/launch-kit/branding"
)

func newBrandingStore(t *testing.T) (*Store, *Tenant) {
	t.Helper()
	db := newCoverageDB(t)
	for _, stmt := range BrandingMigrations {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := NewStore(db)
	tn, err := s.Create("kanban", "Kanban Tenant")
	if err != nil {
		t.Fatal(err)
	}
	return s, tn
}

func TestBrandingDefaultsForNewTenant(t *testing.T) {
	s, tn := newBrandingStore(t)
	b, err := s.GetBranding(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.TenantName != "Kanban Tenant" || b.Version != 0 || b.HasLogo || b.AppName != "" || len(b.Theme) != 0 || b.Theme == nil {
		t.Errorf("defaults = %+v", b)
	}
}

func TestBrandingRoundTrip(t *testing.T) {
	s, tn := newBrandingStore(t)
	set := branding.Settings{AppName: "Kanban", ImprintURL: "https://example.com/impressum", PrivacyURL: "https://example.com/datenschutz",
		Theme: branding.Theme{"primary": "#0f6b5c", "font-sans": "Inter"}}
	v, err := s.UpdateBranding(tn.ID, set)
	if err != nil || v != 1 {
		t.Fatalf("UpdateBranding v=%d err=%v", v, err)
	}
	b, _ := s.GetBranding(tn.ID)
	if b.AppName != "Kanban" || b.ImprintURL != set.ImprintURL || b.PrivacyURL != set.PrivacyURL || b.Theme["primary"] != "#0f6b5c" || b.Theme["font-sans"] != "Inter" || b.Version != 1 {
		t.Errorf("got %+v", b)
	}
	if v, _ := s.UpdateBranding(tn.ID, set); v != 2 {
		t.Errorf("second update version = %d, want 2", v)
	}
}

func TestLogoSetGetDelete(t *testing.T) {
	s, tn := newBrandingStore(t)
	png := []byte("\x89PNG\r\n\x1a\nxx")
	if v, err := s.SetLogo(tn.ID, png, "image/png"); err != nil || v != 1 {
		t.Fatalf("SetLogo v=%d err=%v", v, err)
	}
	data, typ, err := s.GetLogo(tn.ID)
	if err != nil || string(data) != string(png) || typ != "image/png" {
		t.Errorf("GetLogo = %q %q %v", data, typ, err)
	}
	b, _ := s.GetBranding(tn.ID)
	if !b.HasLogo || b.LogoType != "image/png" || b.Version != 1 {
		t.Errorf("branding after logo = %+v", b)
	}
	if v, err := s.DeleteLogo(tn.ID); err != nil || v != 2 {
		t.Fatalf("DeleteLogo v=%d err=%v", v, err)
	}
	if _, _, err := s.GetLogo(tn.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetLogo after delete err = %v, want sql.ErrNoRows", err)
	}
}

func TestBrandingUnknownTenant(t *testing.T) {
	s, _ := newBrandingStore(t)
	if _, err := s.GetBranding("nope"); err == nil {
		t.Error("GetBranding unknown tenant: no error")
	}
	if _, err := s.UpdateBranding("nope", branding.Settings{}); err == nil {
		t.Error("UpdateBranding unknown tenant: no error")
	}
	if _, err := s.SetLogo("nope", []byte("x"), "image/png"); err == nil {
		t.Error("SetLogo unknown tenant: no error")
	}
}

func TestBrandingLocaleAndTermsRoundTrip(t *testing.T) {
	s, tn := newBrandingStore(t)
	other, err := s.Create("other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateBranding(tn.ID, branding.Settings{Locale: "en", TermsURL: "https://example.com/terms"}); err != nil {
		t.Fatal(err)
	}
	b, _ := s.GetBranding(tn.ID)
	if b.Locale != "en" || b.TermsURL != "https://example.com/terms" {
		t.Errorf("got %+v", b.Settings)
	}
	// Tenant isolation: A's locale and terms never reach B.
	if ob, _ := s.GetBranding(other.ID); ob.Locale != "" || ob.TermsURL != "" || ob.Lang() != "de" {
		t.Errorf("other tenant = %+v", ob.Settings)
	}
}
