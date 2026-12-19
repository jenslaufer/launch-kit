package iam

import (
	"context"
	"database/sql"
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

// adminCheckStatus mints an admin token for a seeded admin, lets mutate change
// the database, and returns CheckAdmin's status code.
func adminCheckStatus(t *testing.T, mutate func(store *Store, db *sql.DB, u *User)) int {
	t.Helper()
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")
	store := NewStore(db)
	const issuer = "http://test-base"
	reg := NewTokenRegistry(store, issuer)
	u := seedAdminUser(t, store, "t1", "admin@test.com")
	ts, err := reg.ForTenant("t1", "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.CreateAccessToken(u, issuer, "t1")
	if err != nil {
		t.Fatal(err)
	}
	mutate(store, db, u)

	req := httptest.NewRequest("GET", "/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req = req.WithContext(tenantctx.WithID(context.Background(), "t1"))
	w := httptest.NewRecorder()
	if _, ok := CheckAdmin(reg, store, "platform", w, req); ok {
		t.Fatal("CheckAdmin passed")
	}
	return w.Code
}

func TestCheckAdminDeletedUserIs401(t *testing.T) {
	code := adminCheckStatus(t, func(store *Store, _ *sql.DB, u *User) {
		if err := store.ForTenant("t1").DeleteUser(u.ID); err != nil {
			t.Fatalf("DeleteUser: %v", err)
		}
	})
	if code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", code)
	}
}

// A failing user lookup is a server error, not a bad token.
func TestCheckAdminUserLookupErrorIs500(t *testing.T) {
	code := adminCheckStatus(t, func(_ *Store, db *sql.DB, _ *User) {
		// The token key is cached in the registry; break only the users table.
		if _, err := db.Exec("ALTER TABLE users RENAME TO users_gone"); err != nil {
			t.Fatal(err)
		}
	})
	if code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", code)
	}
}
