package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
	"github.com/jenslaufer/launch-kit/tenantctx"
	"golang.org/x/crypto/bcrypt"
)

// A default (seed) export carries users without passwords. Importing it must
// not leave accounts that accept an empty password on /login or POST /authorize.
func TestImportedSeedUsersRejectEmptyPassword(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	iamStore, mktStore := iam.NewStore(db), marketing.NewStore(db)
	redirect := "http://localhost:3000/callback"
	result, err := tenant.ImportTenantConfig(tenant.NewStore(db), iamStore, mktStore, tenant.ImportConfig{
		Slug: "seed-import",
		Name: "Seed Import",
		Users: []tenant.UserConfig{
			{Email: "admin@seed.test", Name: "Admin", Role: "admin"},
			{Email: "user@seed.test", Name: "User", Role: "user"},
		},
		Clients: []tenant.ClientConfig{{ClientID: "seed-app", Name: "App", RedirectURIs: []string{redirect}}},
	})
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}

	store := (&Store{Store: iamStore, mkt: mktStore}).ForTenant(result.TenantID)
	rsaKey, err := store.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatalf("LoadOrCreateRSAKey: %v", err)
	}
	base := SetupServer(store, NewTokenService(rsaKey, "http://test-issuer"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base.ServeHTTP(w, r.WithContext(tenantctx.WithID(r.Context(), result.TenantID)))
	}))
	t.Cleanup(srv.Close)

	for _, email := range []string{"admin@seed.test", "user@seed.test"} {
		u, err := store.GetUserByEmail(email)
		if err != nil {
			t.Fatalf("GetUserByEmail(%s): %v", email, err)
		}
		if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("")) == nil {
			t.Errorf("%s: import stored bcrypt(\"\")", email)
		}

		resp := doJSON(t, srv, "/login", map[string]any{"email": email, "password": ""})
		assertStatus(t, resp, http.StatusUnauthorized)

		_, challenge := pkceChallenge(t)
		resp = doForm(t, srv, "/authorize", url.Values{
			"email":                 {email},
			"password":              {""},
			"client_id":             {"seed-app"},
			"redirect_uri":          {redirect},
			"response_type":         {"code"},
			"scope":                 {"openid"},
			"state":                 {"s"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
		})
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: POST /authorize with empty password = %d (Location %q), want 401",
				email, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}
