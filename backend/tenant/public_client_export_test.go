package tenant_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

// A public client (PKCE, no secret) must stay public across export and import.
// Before, ClientConfig had no `public` field: the export dropped it, the empty
// secret hash sent the import into fixed-ID mode, and the SPA came back as a
// confidential client with a fresh secret.
func TestExportImportKeepsPublicClients(t *testing.T) {
	for _, mode := range []string{"seed", "migration"} {
		t.Run(mode, func(t *testing.T) {
			env := newExportEnv(t)
			tn, tok := seedFullTenant(t, env, "pub-"+mode)
			scoped := env.iamStore.ForTenant(tn.ID)
			spa := &iam.Client{Name: "SPA", RedirectURIs: []string{"https://spa.example.com/cb"}, Public: true}
			if _, err := scoped.AddClient(spa); err != nil {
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
			imported, _ := env.iamStore.ForTenant(result.TenantID).ListClients()
			var got *iam.Client
			for i := range imported {
				if imported[i].Name == "SPA" {
					got = &imported[i]
				}
			}
			if got == nil {
				t.Fatalf("SPA missing after import: %+v", imported)
			}
			if !got.Public {
				t.Error("SPA came back confidential")
			}
			for _, c := range result.Clients {
				if c.Name == "SPA" && c.ClientSecret != "" {
					t.Error("import minted a secret for a public client")
				}
			}
			if mode == "migration" && got.ID != spa.ID {
				t.Errorf("migration changed the client id: %s → %s", spa.ID, got.ID)
			}
		})
	}
}

func TestImportPublicClientModes(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{
		Slug: "pub-modes",
		Name: "Pub Modes",
		Clients: []tenant.ClientConfig{
			{Name: "Generated", RedirectURIs: []string{"https://a.example.com/cb"}, Public: true},
			{ClientID: "fixed-spa", Name: "Fixed", RedirectURIs: []string{"https://b.example.com/cb"}, Public: true},
		},
	}
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	for _, c := range result.Clients {
		if c.ClientSecret != "" {
			t.Errorf("%s: secret minted for a public client", c.Name)
		}
		stored, err := env.iamStore.ForTenant(result.TenantID).GetClient(c.ClientID)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if !stored.Public || stored.SecretHash != "" {
			t.Errorf("%s: public=%v hash set=%v", c.Name, stored.Public, stored.SecretHash != "")
		}
	}
}

func TestImportRejectsPublicClientWithSecret(t *testing.T) {
	env := newExportEnv(t)
	for _, c := range []tenant.ClientConfig{
		{ClientID: "spa-1", Secret: "s3cret", Name: "A", RedirectURIs: []string{"https://a.example.com/cb"}, Public: true},
		{ClientID: "spa-2", SecretHash: "hash", Name: "B", RedirectURIs: []string{"https://b.example.com/cb"}, Public: true},
	} {
		cfg := tenant.ImportConfig{Slug: "pub-bad-" + c.ClientID, Name: "Bad", Clients: []tenant.ClientConfig{c}}
		if _, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg); err == nil {
			t.Errorf("%s: public client with a secret was imported", c.ClientID)
		}
		if _, err := env.tenantStore.GetBySlug(cfg.Slug); err == nil {
			t.Errorf("%s: tenant left behind after a rejected import", c.ClientID)
		}
	}
}
