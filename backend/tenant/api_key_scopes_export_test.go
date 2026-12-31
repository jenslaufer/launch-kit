package tenant_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

// api_key_scopes travel with a tenant like the other client settings; the
// keys of its users do not (#50).
func TestExportImportKeepsAPIKeyScopesButNoKeys(t *testing.T) {
	for _, mode := range []string{"seed", "migration"} {
		t.Run(mode, func(t *testing.T) {
			env := newExportEnv(t)
			tn, tok := seedFullTenant(t, env, "keys-"+mode)
			store := env.iamStore.ForTenant(tn.ID)
			shop := &iam.Client{Name: "Shop", RedirectURIs: []string{"https://shop.example.com/cb"}, APIKeyScopes: []string{"orders:read", "stock:read"}}
			if _, err := store.AddClient(shop); err != nil {
				t.Fatal(err)
			}
			u, err := store.CreateUser("keys@example.com", "secret12", "Keys")
			if err != nil {
				t.Fatal(err)
			}
			key, err := store.CreateAPIKey(u.ID, shop.ID, iam.NewAPIKey{ID: uuid.NewString(), Name: "Agent", Scopes: []string{"orders:read"}, Days: 30})
			if err != nil {
				t.Fatal(err)
			}

			export := doExport
			if mode == "migration" {
				export = doMigrationExport
			}
			resp := export(t, env, tn.ID, tok)
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || strings.Contains(string(body), key[:12]) {
				t.Fatalf("export: %d, carries the key: %t", resp.StatusCode, strings.Contains(string(body), key[:12]))
			}
			// Deleting the tenant takes its keys along.
			if err := env.tenantStore.Delete(tn.ID); err != nil {
				t.Fatal(err)
			}
			if keys, err := store.ListAPIKeys(u.ID, shop.ID); err != nil || len(keys) != 0 {
				t.Errorf("%d keys outlive the tenant, %v", len(keys), err)
			}

			var cfg tenant.ImportConfig
			if err := json.Unmarshal(body, &cfg); err != nil {
				t.Fatal(err)
			}
			result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			clients, _ := env.iamStore.ForTenant(result.TenantID).ListClients()
			for _, c := range clients {
				want := []string{}
				if c.Name == "Shop" {
					want = shop.APIKeyScopes
				}
				if !slices.Equal(c.APIKeyScopes, want) {
					t.Errorf("client %q imported with %v, want %v", c.Name, c.APIKeyScopes, want)
				}
			}
		})
	}
}

func TestImportChecksAPIKeyScopes(t *testing.T) {
	env := newExportEnv(t)
	client := tenant.ClientConfig{Name: "Shop", RedirectURIs: []string{"https://shop.example.com/cb"}, APIKeyScopes: []string{"Not Valid"}}
	if _, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, tenant.ImportConfig{Slug: "bad", Name: "Bad", Clients: []tenant.ClientConfig{client}}); err == nil {
		t.Error("import accepted an invalid scope name")
	}

	client.Public, client.APIKeyScopes = true, []string{"orders:read"}
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, tenant.ImportConfig{Slug: "pub", Name: "Pub", Clients: []tenant.ClientConfig{client}})
	if err != nil {
		t.Fatal(err)
	}
	clients, _ := env.iamStore.ForTenant(result.TenantID).ListClients()
	if len(clients) != 1 || len(clients[0].APIKeyScopes) != 0 {
		t.Errorf("clients = %+v, want one without scopes", clients)
	}
	if !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "api_key_scopes") }) {
		t.Errorf("no warning, got %v", result.Warnings)
	}
}
