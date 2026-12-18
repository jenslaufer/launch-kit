package tenant_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

// The admin API grant survives export and import, so a moved tenant's
// automation keeps working.
func TestExportImportKeepsAdminAPIGrant(t *testing.T) {
	for _, mode := range []string{"seed", "migration"} {
		t.Run(mode, func(t *testing.T) {
			env := newExportEnv(t)
			tn, tok := seedFullTenant(t, env, "grant-"+mode)
			bot := &iam.Client{Name: "Bot", RedirectURIs: []string{"https://bot.example.com/cb"}, CanUseAdminAPI: true}
			if _, err := env.iamStore.ForTenant(tn.ID).AddClient(bot); err != nil {
				t.Fatal(err)
			}
			var resp *http.Response
			if mode == "migration" {
				resp = doMigrationExport(t, env, tn.ID, tok)
			} else {
				resp = doExport(t, env, tn.ID, tok)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("export: %d %s", resp.StatusCode, body)
			}
			if err := env.tenantStore.Delete(tn.ID); err != nil {
				t.Fatal(err)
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
				if c.Name == "Bot" && !c.CanUseAdminAPI {
					t.Error("grant lost in export/import")
				}
				if c.Name != "Bot" && c.CanUseAdminAPI {
					t.Errorf("client %q gained the grant", c.Name)
				}
			}
		})
	}
}

// A public client cannot carry the grant; the import drops it with a warning.
func TestImport_DropsAdminAPIGrantOnPublicClient(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{Slug: "pubgrant", Name: "Pub", Clients: []tenant.ClientConfig{
		{Name: "SPA", RedirectURIs: []string{"https://spa.example.com/cb"}, Public: true, CanUseAdminAPI: true},
	}}
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	clients, _ := env.iamStore.ForTenant(result.TenantID).ListClients()
	if len(clients) != 1 || clients[0].CanUseAdminAPI {
		t.Errorf("clients = %+v, want one without the grant", clients)
	}
	found := false
	for _, w := range result.Warnings {
		found = found || strings.Contains(w, "can_use_admin_api")
	}
	if !found {
		t.Errorf("no warning, got %v", result.Warnings)
	}
}
