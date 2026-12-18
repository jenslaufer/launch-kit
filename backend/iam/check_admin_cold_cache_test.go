package iam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jenslaufer/launch-kit/tenantctx"
)

func seedAdminUser(t *testing.T, store *Store, tenantID, email string) *User {
	t.Helper()
	scoped := store.ForTenant(tenantID)
	if err := scoped.SeedAdmin(email, "pw", "Admin"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	u, err := scoped.GetUserByEmail(email)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	return u
}

func newColdRegistry(t *testing.T, store *Store, baseIssuer string, slugFor func(string) (string, error)) *TokenRegistry {
	t.Helper()
	r := NewTokenRegistry(store, baseIssuer)
	r.SlugFor = slugFor
	return r
}

// TestCheckAdmin_ColdCache_TokenWithSluggedIssuer reproduces #218 for the
// same-tenant case: a fresh registry must validate a token whose `iss`
// claim includes the tenant slug. Before the fix, registry.ForTenant was
// called with an empty slug, so the cached TokenService validated against
// the bare baseIssuer and rejected legitimate tokens.
func TestCheckAdmin_ColdCache_TokenWithSluggedIssuer(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	baseIssuer := "http://test-base"

	slugFor := func(tid string) (string, error) {
		if tid == "t1" {
			return "alpha", nil
		}
		return "", nil
	}

	// Mint a token via a (separate) registry with the slugged issuer.
	signReg := newColdRegistry(t, store, baseIssuer, slugFor)
	u := seedAdminUser(t, store, "t1", "admin@test.com")
	ts, err := signReg.ForTenant("t1", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.CreateAccessToken(u, "http://test-base/t/alpha", "t1")
	if err != nil {
		t.Fatal(err)
	}

	// Cold registry — simulates a fresh container where the admin call is
	// the first hit for this tenant. CheckAdmin passes empty slug; the
	// registry's SlugFor must resolve it.
	coldReg := newColdRegistry(t, store, baseIssuer, slugFor)

	req := httptest.NewRequest("GET", "/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	ctx := tenantctx.WithSlug(tenantctx.WithID(context.Background(), "t1"), "alpha")
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	user, ok := CheckAdmin(coldReg, store, "platform-tid", w, req)
	if !ok {
		t.Fatalf("CheckAdmin rejected valid admin token; status=%d body=%s", w.Code, w.Body.String())
	}
	if user == nil || user.Email != "admin@test.com" {
		t.Fatalf("unexpected user: %+v", user)
	}
}

// TestCheckAdmin_RejectsEmptyTidToken is the #261 regression: a token validly
// signed by t1's key but carrying an empty `tid` claim and role=admin must be
// rejected. Before the fix, CheckAdmin fell back to the request-context tenant
// when `tid` was empty, granting tenant-admin for whatever tenant the request
// routed to. It must now fail closed like its sibling auth checks.
func TestCheckAdmin_RejectsEmptyTidToken(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	baseIssuer := "http://test-base"

	slugFor := func(tid string) (string, error) {
		if tid == "t1" {
			return "alpha", nil
		}
		return "", nil
	}

	// Mint a token signed by t1's key but with an EMPTY tid claim (third arg).
	signReg := newColdRegistry(t, store, baseIssuer, slugFor)
	u := seedAdminUser(t, store, "t1", "admin@test.com")
	ts, err := signReg.ForTenant("t1", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.CreateAccessToken(u, "http://test-base/t/alpha", "")
	if err != nil {
		t.Fatal(err)
	}

	coldReg := newColdRegistry(t, store, baseIssuer, slugFor)

	req := httptest.NewRequest("GET", "/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	ctx := tenantctx.WithSlug(tenantctx.WithID(context.Background(), "t1"), "alpha")
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	user, ok := CheckAdmin(coldReg, store, "platform-tid", w, req)
	if ok {
		t.Fatalf("CheckAdmin accepted an empty-tid admin token; must fail closed")
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
	if user != nil {
		t.Fatalf("user = %+v, want nil", user)
	}
}

// TestCheckAdminCrossTenant_ColdCache reproduces the cross-tenant variant of
// #218: a platform-admin token issued by the platform tenant must validate
// even on a cold registry, regardless of which tenant the request is routed
// through.
func TestCheckAdminCrossTenant_ColdCache(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	baseIssuer := "http://test-base"
	platformTID := "platform-tid"

	slugFor := func(tid string) (string, error) {
		if tid == platformTID {
			return "default", nil
		}
		return "", nil
	}

	signReg := newColdRegistry(t, store, baseIssuer, slugFor)
	u := seedAdminUser(t, store, platformTID, "admin@platform.com")
	ts, err := signReg.ForTenant(platformTID, "default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.CreateAccessToken(u, "http://test-base/t/default", platformTID)
	if err != nil {
		t.Fatal(err)
	}

	coldReg := newColdRegistry(t, store, baseIssuer, slugFor)
	req := httptest.NewRequest("GET", "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	ctx := tenantctx.WithSlug(tenantctx.WithID(context.Background(), "other-tid"), "other")
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	if _, ok := CheckAdminCrossTenant(coldReg, store, platformTID, w, req); !ok {
		t.Fatalf("CheckAdminCrossTenant rejected valid platform admin token; status=%d body=%s", w.Code, w.Body.String())
	}
}

// TestForTenant_DifferentSlugsCreateDistinctEntries guards against cache
// poisoning when two callers pass different slugs for the same tenant.
// Before the fix, the second caller received the first caller's cached
// TokenService and thus the wrong issuer.
func TestForTenant_DifferentSlugsCreateDistinctEntries(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := NewTokenRegistry(store, "http://base")

	tsEmpty, err := reg.ForTenant("t1", "")
	if err != nil {
		t.Fatal(err)
	}
	tsSlug, err := reg.ForTenant("t1", "alpha")
	if err != nil {
		t.Fatal(err)
	}

	if tsEmpty.Issuer() != "http://base" {
		t.Errorf("empty-slug issuer = %q, want http://base", tsEmpty.Issuer())
	}
	if tsSlug.Issuer() != "http://base/t/alpha" {
		t.Errorf("alpha-slug issuer = %q, want http://base/t/alpha (cache poisoning?)", tsSlug.Issuer())
	}
}

// TestForTenant_SlugForResolvesEmpty asserts the registry resolves an empty
// slug via SlugFor — the central piece that fixes CheckAdmin on cold cache.
func TestForTenant_SlugForResolvesEmpty(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := newColdRegistry(t, store, "http://base", func(tid string) (string, error) {
		if tid == "t1" {
			return "alpha", nil
		}
		return "", nil
	})

	ts, err := reg.ForTenant("t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if ts.Issuer() != "http://base/t/alpha" {
		t.Errorf("issuer = %q, want http://base/t/alpha (SlugFor not consulted)", ts.Issuer())
	}
}

// TestForTenant_SlugForErrorFailsClosed: when SlugFor cannot confirm the
// tenant (e.g. a DB timeout) the registry returns the error instead of
// creating a key, without panicking and without caching anything.
func TestForTenant_SlugForErrorFailsClosed(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := newColdRegistry(t, store, "http://base", func(tid string) (string, error) {
		return "", context.DeadlineExceeded
	})

	if _, err := reg.ForTenant("t1", ""); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("err = %v, want the DeadlineExceeded cause, not ErrUnknownTenant", err)
	}
	if len(reg.cache) != 0 {
		t.Errorf("cache has %d entries, want 0", len(reg.cache))
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM keys WHERE tenant_id = 't1'").Scan(&n)
	if n != 0 {
		t.Errorf("key rows = %d, want 0", n)
	}
}
