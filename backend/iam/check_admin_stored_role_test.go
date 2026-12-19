package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jenslaufer/launch-kit/tenantctx"
)

// An admin demoted in the database loses admin access at once, though the
// token still carries role=admin until it expires.
func TestAdminChecksUseStoredRole(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")
	store := NewStore(db)
	const issuer = "http://test-base"
	reg := NewTokenRegistry(store, issuer)

	u := seedAdminUser(t, store, "platform", "admin@test.com")
	ts, err := reg.ForTenant("platform", "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.CreateAccessToken(u, issuer, "platform")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ForTenant("platform").UpdateUser(u.ID, u.Name, "user"); err != nil {
		t.Fatalf("demote: %v", err)
	}

	checks := map[string]func(*TokenRegistry, *Store, string, http.ResponseWriter, *http.Request) (*User, bool){
		"CheckAdmin":                        CheckAdmin,
		"CheckAdminCrossTenant":             CheckAdminCrossTenant,
		"CheckPlatformAdminOrTenantCreator": CheckPlatformAdminOrTenantCreator,
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/admin/users", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			req = req.WithContext(tenantctx.WithID(context.Background(), "platform"))
			w := httptest.NewRecorder()
			if _, ok := check(reg, store, "platform", w, req); ok {
				t.Fatal("demoted admin passed the admin check")
			}
			if w.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403 (body %s)", w.Code, w.Body.String())
			}
		})
	}
}
