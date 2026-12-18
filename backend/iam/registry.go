package iam

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
)

// TokenRegistry manages per-tenant TokenService instances with lazy key loading.
//
// Cache keys are (tenantID, slug) so callers that pass a stale or empty slug
// can't poison the entry used by callers with the correct slug. SlugFor is an
// optional callback the registry consults when the caller passes an empty
// slug — this lets CheckAdmin / CheckAdminCrossTenant validate tokens whose
// `iss` claim contains a slug, without forcing them to know it upfront.
type TokenRegistry struct {
	store      *Store
	baseIssuer string
	SlugFor    func(tenantID string) (string, error)
	mu         sync.RWMutex
	cache      map[string]*TokenService
	fallback   *TokenService
}

// NewTokenRegistry creates a registry that loads RSA keys from the store per tenant.
func NewTokenRegistry(store *Store, baseIssuer string) *TokenRegistry {
	return &TokenRegistry{
		store:      store,
		baseIssuer: baseIssuer,
		cache:      make(map[string]*TokenService),
	}
}

// NewStaticTokenRegistry creates a registry that always returns the same TokenService.
// Used in tests that don't need per-tenant key isolation.
func NewStaticTokenRegistry(ts *TokenService) *TokenRegistry {
	return &TokenRegistry{
		fallback: ts,
		cache:    make(map[string]*TokenService),
	}
}

// ErrUnknownTenant means the tenant ID names no tenant, so no keys exist or
// may be created for it.
var ErrUnknownTenant = errors.New("unknown tenant")

// ForTenant returns a TokenService for the given tenant. Keys are lazily loaded and cached.
// The slug is used to compute the per-tenant issuer URL (baseIssuer + "/t/" + slug).
// When slug is empty, the registry tries SlugFor to resolve it (fixes #218 cold-cache).
func (tr *TokenRegistry) ForTenant(tenantID, slug string) (*TokenService, error) {
	if tr.fallback != nil {
		return tr.fallback, nil
	}

	if slug == "" && tr.SlugFor != nil {
		if resolved, err := tr.SlugFor(tenantID); err == nil {
			slug = resolved
		}
	}

	cacheKey := tenantID + "|" + slug

	tr.mu.RLock()
	ts, ok := tr.cache[cacheKey]
	tr.mu.RUnlock()
	if ok {
		return ts, nil
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()

	if ts, ok = tr.cache[cacheKey]; ok {
		return ts, nil
	}

	// Never create a key for a tenant that does not exist: the admin guards
	// pass the unverified tid of a bearer token, so without this check any
	// caller could make the server generate and cache keys without bound.
	if tr.SlugFor != nil {
		if _, err := tr.SlugFor(tenantID); errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUnknownTenant
		} else if err != nil {
			return nil, fmt.Errorf("resolve tenant %q: %w", tenantID, err)
		}
	}

	scopedStore := tr.store.ForTenant(tenantID)
	key, err := scopedStore.LoadOrCreateRSAKey()
	if err != nil {
		return nil, err
	}

	issuer := tr.baseIssuer
	if slug != "" {
		issuer = tr.baseIssuer + "/t/" + slug
	}

	ts = NewTokenService(key, issuer)
	tr.cache[cacheKey] = ts
	return ts, nil
}

// BaseIssuer returns the base issuer URL.
func (tr *TokenRegistry) BaseIssuer() string {
	return tr.baseIssuer
}
