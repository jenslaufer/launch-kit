package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"sync"
	"testing"
)

// --- NewTokenRegistry ---

func TestNewTokenRegistry(t *testing.T) {
	db := newTestDB(t)
	store := NewStore(db)

	reg := NewTokenRegistry(store, "http://issuer.example.com")

	if reg.store != store {
		t.Error("store not set")
	}
	if reg.baseIssuer != "http://issuer.example.com" {
		t.Errorf("baseIssuer = %q", reg.baseIssuer)
	}
	if reg.cache == nil {
		t.Error("cache should be initialized")
	}
	if reg.fallback != nil {
		t.Error("fallback should be nil for non-static registry")
	}
}

// --- BaseIssuer ---

func TestBaseIssuer(t *testing.T) {
	tests := []struct {
		name   string
		issuer string
	}{
		{"simple URL", "http://example.com"},
		{"with path", "http://example.com/auth"},
		{"empty", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := &TokenRegistry{baseIssuer: tt.issuer, cache: make(map[string]*TokenService)}
			if got := reg.BaseIssuer(); got != tt.issuer {
				t.Errorf("BaseIssuer() = %q, want %q", got, tt.issuer)
			}
		})
	}
}

// --- NewStaticTokenRegistry ---

func TestNewStaticTokenRegistry(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	ts := NewTokenService(key, "http://static.example.com")

	reg := NewStaticTokenRegistry(ts)

	if reg.fallback != ts {
		t.Error("fallback should be set")
	}

	// ForTenant should always return the fallback
	got, err := reg.ForTenant("any-tenant", "any-slug")
	if err != nil {
		t.Fatal(err)
	}
	if got != ts {
		t.Error("ForTenant should return fallback TokenService")
	}
}

// --- ForTenant ---

func TestForTenantCreatesAndCaches(t *testing.T) {
	db := newTestDB(t)
	// Add active column for the registry's LoadOrCreateRSAKey path
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := NewTokenRegistry(store, "http://base.example.com")

	// First call creates a new TokenService
	ts1, err := reg.ForTenant("t1", "slug1")
	if err != nil {
		t.Fatal(err)
	}
	if ts1 == nil {
		t.Fatal("expected non-nil TokenService")
	}
	if ts1.Issuer() != "http://base.example.com/t/slug1" {
		t.Errorf("issuer = %q, want http://base.example.com/t/slug1", ts1.Issuer())
	}

	// Second call returns cached instance
	ts2, err := reg.ForTenant("t1", "slug1")
	if err != nil {
		t.Fatal(err)
	}
	if ts1 != ts2 {
		t.Error("expected cached TokenService on second call")
	}
}

func TestForTenantEmptySlug(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := NewTokenRegistry(store, "http://base.example.com")

	ts, err := reg.ForTenant("t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if ts.Issuer() != "http://base.example.com" {
		t.Errorf("issuer = %q, want http://base.example.com (no slug suffix)", ts.Issuer())
	}
}

func TestForTenantConcurrent(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := NewTokenRegistry(store, "http://base.example.com")

	const goroutines = 20
	results := make([]*TokenService, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := range goroutines {
		go func(i int) {
			defer wg.Done()
			ts, err := reg.ForTenant("t1", "slug1")
			if err != nil {
				t.Errorf("goroutine %d: %v", i, err)
				return
			}
			results[i] = ts
		}(i)
	}
	wg.Wait()

	first := results[0]
	for i, ts := range results {
		if ts != first {
			t.Errorf("goroutine %d returned different TokenService instance", i)
		}
	}
}

func TestForTenantDifferentTenants(t *testing.T) {
	db := newTestDB(t)
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	store := NewStore(db)
	reg := NewTokenRegistry(store, "http://base.example.com")

	ts1, err := reg.ForTenant("t1", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	ts2, err := reg.ForTenant("t2", "beta")
	if err != nil {
		t.Fatal(err)
	}

	if ts1 == ts2 {
		t.Error("different tenants should get different TokenService instances")
	}
	if ts1.Issuer() == ts2.Issuer() {
		t.Error("different tenants should have different issuers")
	}
}
