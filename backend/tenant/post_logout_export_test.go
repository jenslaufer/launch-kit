package tenant_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// A client's post_logout_redirect_uris (#353) survive export and import in
// both export modes.
func TestExportImportKeepsPostLogoutRedirectURIs(t *testing.T) {
	const bye = "https://app.example.com/logged-out"
	for _, mode := range []string{"seed", "migration"} {
		t.Run(mode, func(t *testing.T) {
			env := newExportEnv(t)
			tn, tok := seedFullTenant(t, env, "plo-"+mode)
			scoped := env.iamStore.ForTenant(tn.ID)
			clients, _ := scoped.ListClients()
			if _, err := scoped.UpdateClient(clients[0].ID, "", nil, []string{bye}); err != nil {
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
			if !strings.Contains(string(body), `"post_logout_redirect_uris":["`+bye+`"]`) {
				t.Fatalf("export lacks post_logout_redirect_uris: %s", body)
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
			imported, _ := env.iamStore.ForTenant(result.TenantID).ListClients()
			if len(imported) != 1 || len(imported[0].PostLogoutRedirectURIs) != 1 || imported[0].PostLogoutRedirectURIs[0] != bye {
				t.Errorf("imported clients = %+v", imported)
			}
		})
	}
}

func TestExportOmitsEmptyPostLogoutRedirectURIs(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "plo-empty")
	resp := doExport(t, env, tn.ID, tok)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "post_logout_redirect_uris") {
		t.Errorf("export carries an empty post_logout_redirect_uris: %s", body)
	}
}

func TestImportRejectsInvalidPostLogoutRedirectURI(t *testing.T) {
	env := newExportEnv(t)
	for i, bad := range []string{"javascript:alert(1)", "/relative", "data:text/html,x"} {
		cfg := tenant.ImportConfig{
			Slug: fmt.Sprintf("plo-bad-%d", i),
			Name: "Bad",
			Clients: []tenant.ClientConfig{{
				Name:                   "App",
				RedirectURIs:           []string{"https://app.example.com/cb"},
				PostLogoutRedirectURIs: []string{bad},
			}},
		}
		if _, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg); err == nil {
			t.Errorf("import accepted post_logout_redirect_uri %q", bad)
		}
	}
}
