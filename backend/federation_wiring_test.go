package main

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

// newFederationHandler is what main uses to build Google login. A missing
// Registration would silently let Google create users in tenants with
// registration off (#351).
func TestNewFederationHandlerWiring(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	tenants := tenant.NewStore(db)
	closed, err := tenants.Create("closed", "Closed")
	if err != nil {
		t.Fatal(err)
	}
	open, err := tenants.Create("open", "Open")
	if err != nil {
		t.Fatal(err)
	}
	if err := tenants.UpdateRegistrationEnabled(open.ID, true); err != nil {
		t.Fatal(err)
	}
	iamStore := iam.NewStore(db)
	auditLog, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}

	h := newFederationHandler("cid", "secret", "https://auth.example", iamStore, tenants, auditLog, iam.DefaultSessionTTL)

	if h == nil || !h.Enabled() {
		t.Fatal("handler not built for a configured client id")
	}
	if h.Fed.RedirectURL != "https://auth.example/auth/google/callback" {
		t.Errorf("RedirectURL = %q", h.Fed.RedirectURL)
	}
	if h.Store != iamStore || h.AuditLog != auditLog {
		t.Error("Store or AuditLog not wired")
	}
	if h.Registration == nil {
		t.Fatal("Registration not wired: Google login would ignore registration_enabled")
	}
	if ok, err := h.Registration.IsRegistrationEnabled(closed.ID); ok || err != nil {
		t.Errorf("closed tenant = %v, %v; want false, nil", ok, err)
	}
	if ok, err := h.Registration.IsRegistrationEnabled(open.ID); !ok || err != nil {
		t.Errorf("open tenant = %v, %v; want true, nil", ok, err)
	}
	if id, err := h.ResolveSlug("closed"); err != nil || id != closed.ID {
		t.Errorf("ResolveSlug(closed) = %q, %v; want %q", id, err, closed.ID)
	}
	// The callback answers 400 only for sql.ErrNoRows (#359).
	if _, err := h.ResolveSlug("nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("ResolveSlug(nope) err = %v, want sql.ErrNoRows", err)
	}
}

func TestNewFederationHandlerDisabledWithoutClientID(t *testing.T) {
	if h := newFederationHandler("", "", "https://auth.example", nil, nil, nil, 0); h != nil {
		t.Error("handler built without client id, want nil (Google login off)")
	}
}
