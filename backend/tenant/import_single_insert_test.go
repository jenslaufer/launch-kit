package tenant_test

// import_single_insert_test.go pins #376: tenant import stores each client
// with its post_logout_redirect_uris in one INSERT, in every creation mode.

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

const singleInsertBye = "https://app.example.com/logged-out"

func failClientUpdates(t *testing.T, env *exportEnv) {
	t.Helper()
	if _, err := env.db.Exec(`CREATE TRIGGER update_fail BEFORE UPDATE ON clients
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
}

func assertPostLogout(t *testing.T, env *exportEnv, tenantID, clientID string, want []string) {
	t.Helper()
	c, err := env.iamStore.ForTenant(tenantID).GetClient(clientID)
	if err != nil {
		t.Fatalf("GetClient(%s): %v", clientID, err)
	}
	if len(c.PostLogoutRedirectURIs) != len(want) || (len(want) > 0 && c.PostLogoutRedirectURIs[0] != want[0]) {
		t.Errorf("client %s post_logout_redirect_uris = %#v, want %v", clientID, c.PostLogoutRedirectURIs, want)
	}
}

func TestImport_PostLogoutStoredByInsert_AllModes(t *testing.T) {
	env := newExportEnv(t)
	failClientUpdates(t, env)
	bye := []string{singleInsertBye}
	cfg := tenant.ImportConfig{
		Slug: "single-insert",
		Name: "Single Insert",
		Clients: []tenant.ClientConfig{
			{ClientID: "seed-app", Secret: "seed-secret", Name: "Seed", RedirectURIs: []string{"https://app.example.com/cb"}, PostLogoutRedirectURIs: bye},
			{ClientID: "fixed-app", Name: "Fixed", RedirectURIs: []string{"https://app.example.com/cb"}, PostLogoutRedirectURIs: bye},
			{Name: "Generated", RedirectURIs: []string{"https://app.example.com/cb"}, PostLogoutRedirectURIs: bye},
			{ClientID: "plain-app", Name: "Plain", RedirectURIs: []string{"https://app.example.com/cb"}},
		},
	}

	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("import with failing client updates: %v", err)
	}
	if len(result.Clients) != 4 || len(result.Warnings) != 0 {
		t.Fatalf("result = %+v", result)
	}
	for i, want := range []struct {
		name, id     string
		secretInResp bool
	}{
		{"Seed", "seed-app", false},
		{"Fixed", "fixed-app", true},
		{"Generated", "", true},
		{"Plain", "plain-app", true},
	} {
		got := result.Clients[i]
		if got.Name != want.name || (want.id != "" && got.ClientID != want.id) || got.ClientID == "" {
			t.Errorf("client %d = %+v, want name %s id %s", i, got, want.name, want.id)
		}
		if (got.ClientSecret != "") != want.secretInResp {
			t.Errorf("client %s secret in response = %v, want %v", want.name, got.ClientSecret != "", want.secretInResp)
		}
		if len(got.RedirectURIs) != 1 {
			t.Errorf("client %s redirect_uris = %v", want.name, got.RedirectURIs)
		}
	}
	scoped := env.iamStore.ForTenant(result.TenantID)
	for _, c := range result.Clients[:3] {
		assertPostLogout(t, env, result.TenantID, c.ClientID, bye)
	}
	assertPostLogout(t, env, result.TenantID, "plain-app", []string{})

	seed, _ := scoped.GetClient("seed-app")
	if !scoped.ValidateClientSecret(seed, "seed-secret") {
		t.Error("seed secret does not validate")
	}
	for _, c := range result.Clients[1:] {
		stored, _ := scoped.GetClient(c.ClientID)
		if !scoped.ValidateClientSecret(stored, c.ClientSecret) {
			t.Errorf("returned secret for %s does not validate", c.Name)
		}
	}
}

func TestImport_MigrationModePostLogoutStoredByInsert(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "single-insert-mig")
	scoped := env.iamStore.ForTenant(tn.ID)
	clients, _ := scoped.ListClients()
	if _, err := scoped.UpdateClient(clients[0].ID, "", nil, []string{singleInsertBye}); err != nil {
		t.Fatal(err)
	}
	resp := doMigrationExport(t, env, tn.ID, tok)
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
	failClientUpdates(t, env)

	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("import with failing client updates: %v", err)
	}
	if len(result.Clients) != 1 || result.Clients[0].ClientID != clients[0].ID || result.Clients[0].ClientSecret != "" {
		t.Fatalf("result clients = %+v", result.Clients)
	}
	assertPostLogout(t, env, result.TenantID, clients[0].ID, []string{singleInsertBye})
}
