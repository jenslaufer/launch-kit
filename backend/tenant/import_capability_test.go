package tenant_test

// import_capability_test.go pins #368: tenant import never grants
// can_create_tenants. Import always creates a new, non-platform tenant, where
// the capability is inert, so the flag is dropped and reported as a warning.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

func importAndLoadClient(t *testing.T, env *exportEnv, cfg tenant.ImportConfig, clientID string) (*tenant.ImportResult, bool) {
	t.Helper()
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}
	loaded, err := env.iamStore.ForTenant(result.TenantID).GetClient(clientID)
	if err != nil {
		t.Fatalf("GetClient(%s): %v", clientID, err)
	}
	return result, loaded.CanCreateTenants
}

func TestImport_DropsCanCreateTenantsWithWarning(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{
		Slug: "cap-drop",
		Name: "Cap Drop",
		Clients: []tenant.ClientConfig{{
			ClientID:         "cap-m2m",
			Secret:           "cap-secret-value",
			Name:             "Cap M2M",
			RedirectURIs:     []string{"https://cap/cb"},
			CanCreateTenants: true,
		}},
	}

	result, capable := importAndLoadClient(t, env, cfg, "cap-m2m")

	if capable {
		t.Error("imported client stored with can_create_tenants true, want false")
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", result.Warnings)
	}
	w := result.Warnings[0]
	if !strings.Contains(w, "Cap M2M") || !strings.Contains(w, "cap-m2m") || !strings.Contains(w, "can_create_tenants") {
		t.Errorf("warning %q must name the client and the dropped flag", w)
	}
	if strings.Contains(w, "cap-secret-value") {
		t.Errorf("warning %q leaks the client secret", w)
	}
}

func TestImport_DropsCanCreateTenantsForGeneratedClientID(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{
		Slug: "cap-generated",
		Name: "Cap Generated",
		Clients: []tenant.ClientConfig{{
			Name:             "Generated App",
			RedirectURIs:     []string{"https://gen/cb"},
			CanCreateTenants: true,
		}},
	}

	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}
	if len(result.Clients) != 1 {
		t.Fatalf("clients = %v, want one", result.Clients)
	}
	created := result.Clients[0]
	loaded, err := env.iamStore.ForTenant(result.TenantID).GetClient(created.ClientID)
	if err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	if loaded.CanCreateTenants {
		t.Error("generated client stored with can_create_tenants true, want false")
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Generated App") {
		t.Fatalf("warnings = %v, want one naming Generated App", result.Warnings)
	}
	if strings.Contains(result.Warnings[0], created.ClientSecret) {
		t.Errorf("warning %q leaks the generated client secret", result.Warnings[0])
	}
}

func TestImport_WarnsOnlyForFlaggedClients(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{
		Slug: "cap-mixed",
		Name: "Cap Mixed",
		Clients: []tenant.ClientConfig{
			{ClientID: "plain-app", Secret: "s1", Name: "Plain App", RedirectURIs: []string{"https://plain/cb"}},
			{ClientID: "flag-a", Secret: "s2", Name: "Flag A", RedirectURIs: []string{"https://a/cb"}, CanCreateTenants: true},
			{ClientID: "flag-b", Secret: "s3", Name: "Flag B", RedirectURIs: []string{"https://b/cb"}, CanCreateTenants: true},
		},
	}

	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}
	scoped := env.iamStore.ForTenant(result.TenantID)
	for _, id := range []string{"plain-app", "flag-a", "flag-b"} {
		c, err := scoped.GetClient(id)
		if err != nil {
			t.Fatalf("GetClient(%s): %v", id, err)
		}
		if c.CanCreateTenants {
			t.Errorf("client %s stored with can_create_tenants true", id)
		}
	}
	if len(result.Warnings) != 2 {
		t.Fatalf("warnings = %v, want two", result.Warnings)
	}
	if !strings.Contains(result.Warnings[0], "flag-a") || !strings.Contains(result.Warnings[1], "flag-b") {
		t.Errorf("warnings = %v, want flag-a then flag-b", result.Warnings)
	}
	for _, w := range result.Warnings {
		if strings.Contains(w, "plain-app") {
			t.Errorf("warning %q names an unflagged client", w)
		}
	}
}

func TestImport_WithoutCapabilityFlagHasNoWarnings(t *testing.T) {
	env := newExportEnv(t)
	cfg := tenant.ImportConfig{
		Slug: "cap-none",
		Name: "Cap None",
		Clients: []tenant.ClientConfig{{
			ClientID:     "none-app",
			Secret:       "none-secret",
			Name:         "None App",
			RedirectURIs: []string{"https://none/cb"},
		}},
	}

	result, capable := importAndLoadClient(t, env, cfg, "none-app")

	if capable {
		t.Error("client stored with can_create_tenants true, want false")
	}
	if result.Warnings != nil {
		t.Errorf("warnings = %v, want none", result.Warnings)
	}
	if len(result.Clients) != 1 || result.Clients[0].ClientID != "none-app" || result.Clients[0].Name != "None App" {
		t.Errorf("clients = %+v, want the single none-app client", result.Clients)
	}
}

func TestImportEndpoint_ReturnsCapabilityWarning(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	body := `{"slug":"cap-http","name":"Cap HTTP","clients":[{"client_id":"http-m2m","secret":"http-secret","name":"HTTP M2M","redirect_uris":["https://http/cb"],"can_create_tenants":true}]}`
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("import request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var out struct {
		TenantID string   `json:"tenant_id"`
		Warnings []string `json:"warnings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "http-m2m") {
		t.Errorf("warnings = %v, want one naming http-m2m", out.Warnings)
	}
	c, err := env.iamStore.ForTenant(out.TenantID).GetClient("http-m2m")
	if err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	if c.CanCreateTenants {
		t.Error("client stored with can_create_tenants true, want false")
	}
}

// The batch endpoint returns one result per tenant; each must carry its
// dropped-flag warnings like the single import does (#368).
func TestImportBatchEndpoint_ReturnsCapabilityWarning(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	body := `[{"slug":"cap-batch","name":"Cap Batch","clients":[{"client_id":"batch-m2m","secret":"batch-secret","name":"Batch M2M","redirect_uris":["https://batch/cb"],"can_create_tenants":true}]},` +
		`{"slug":"plain-batch","name":"Plain Batch","clients":[{"client_id":"plain-m2m","secret":"plain-secret","name":"Plain M2M","redirect_uris":["https://plain/cb"]}]}]`
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import-batch", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("batch request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var out []struct {
		Slug     string   `json:"slug"`
		Warnings []string `json:"warnings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("results = %d, want 2", len(out))
	}
	if w := out[0].Warnings; len(w) != 1 || !strings.Contains(w[0], "batch-m2m") || strings.Contains(w[0], "batch-secret") {
		t.Errorf("cap-batch warnings = %v, want one naming batch-m2m without its secret", w)
	}
	if w := out[1].Warnings; len(w) != 0 {
		t.Errorf("plain-batch warnings = %v, want none", w)
	}
}
