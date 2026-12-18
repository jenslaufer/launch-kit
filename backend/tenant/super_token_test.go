package tenant_test

// Tests for the machine-to-machine "super-token" capability (#228):
// a capable platform-tenant client_credentials token can CREATE (and import)
// tenants but cannot delete or export them.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
)

// superEnv wires a server with a real platformTenantID so the gate can
// distinguish platform tokens from tenant tokens.
type superEnv struct {
	srv              *httptest.Server
	tenantStore      *tenant.Store
	iamStore         *iam.Store
	mktStore         *marketing.Store
	registry         *iam.TokenRegistry
	platformTenantID string
	platformSlug     string
}

func newSuperTokenEnv(t *testing.T) *superEnv {
	t.Helper()
	db := newRoutingDB(t)

	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug

	platTn, err := tenantStore.Create("platform", "Platform")
	if err != nil {
		t.Fatalf("create platform tenant: %v", err)
	}
	if _, err := iamStore.ForTenant(platTn.ID).LoadOrCreateRSAKey(); err != nil {
		t.Fatalf("load platform key: %v", err)
	}

	exportHandler := tenant.NewExportImportHandler(tenantStore, iamStore, mktStore, registry, platTn.ID)

	platformMux := http.NewServeMux()
	platformMux.HandleFunc("/admin/tenants", exportHandler.ListOrCreate)
	platformMux.HandleFunc("/admin/tenants/import", exportHandler.Import)
	platformMux.HandleFunc("/admin/tenants/import-batch", exportHandler.ImportBatch)
	platformMux.HandleFunc("/admin/tenants/", exportHandler.ExportOrDelete)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/admin/tenants") {
			platformMux.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &superEnv{
		srv:              srv,
		tenantStore:      tenantStore,
		iamStore:         iamStore,
		mktStore:         mktStore,
		registry:         registry,
		platformTenantID: platTn.ID,
		platformSlug:     platTn.Slug,
	}
}

// mintServiceToken signs a client_credentials token for clientID in tenantID
// with the given caps slice. caps==nil suppresses the claim.
func (env *superEnv) mintServiceToken(t *testing.T, clientID, tenantID string, caps []string) string {
	t.Helper()
	ts, err := env.registry.ForTenant(tenantID, "")
	if err != nil {
		t.Fatalf("registry.ForTenant: %v", err)
	}
	token, err := ts.CreateServiceToken(clientID, clientID, tenantID, caps)
	if err != nil {
		t.Fatalf("CreateServiceToken: %v", err)
	}
	return token
}

func (env *superEnv) mintPlatformAdminToken(t *testing.T) string {
	t.Helper()
	platStore := env.iamStore.ForTenant(env.platformTenantID)
	if err := platStore.SeedAdmin("padmin@x.com", "padminpass", "Plat Admin"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	user, err := platStore.GetUserByEmail("padmin@x.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	ts, err := env.registry.ForTenant(env.platformTenantID, "")
	if err != nil {
		t.Fatalf("registry.ForTenant: %v", err)
	}
	token, err := ts.CreateAccessToken(user, ts.Issuer(), env.platformTenantID)
	if err != nil {
		t.Fatalf("CreateAccessToken: %v", err)
	}
	return token
}

// --- POST /admin/tenants ---

func TestSuperToken_CapableClientCanCreateTenant(t *testing.T) {
	env := newSuperTokenEnv(t)

	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, err := scopedIAM.CreateClient("supertoken-m2m", []string{"https://m2m/cb"})
	if err != nil {
		t.Fatalf("CreateClient: %v", err)
	}
	if err := scopedIAM.SetClientCanCreateTenants(client.ID, true); err != nil {
		t.Fatalf("SetClientCanCreateTenants: %v", err)
	}
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, []string{"tenant:create"})

	resp := postTenants(t, env, token, `{"slug":"new-by-m2m","name":"New"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, raw)
	}
}

func TestSuperToken_NonCapableClientCannotCreate(t *testing.T) {
	env := newSuperTokenEnv(t)

	// Default flag → no caps. Mirrors today's kanban-m2m client.
	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, err := scopedIAM.CreateClient("kanban-m2m", []string{"https://kanban/cb"})
	if err != nil {
		t.Fatal(err)
	}
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, nil)

	resp := postTenants(t, env, token, `{"slug":"forbidden","name":"X"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403, body = %s", resp.StatusCode, raw)
	}
}

func TestSuperToken_CapableClientWrongTenant(t *testing.T) {
	env := newSuperTokenEnv(t)

	// Create a second tenant and a capable client there.
	other, err := env.tenantStore.Create("other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	otherIAM := env.iamStore.ForTenant(other.ID)
	if _, err := otherIAM.LoadOrCreateRSAKey(); err != nil {
		t.Fatal(err)
	}
	client, _, err := otherIAM.CreateClient("rogue", []string{"https://rogue/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if err := otherIAM.SetClientCanCreateTenants(client.ID, true); err != nil {
		t.Fatal(err)
	}
	token := env.mintServiceToken(t, client.ID, other.ID, []string{"tenant:create"})

	resp := postTenants(t, env, token, `{"slug":"rogue-create","name":"X"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403, body = %s", resp.StatusCode, raw)
	}
}

// --- GET /admin/tenants (#432) ---

// A tenant:create service token may create tenants but never read the tenant
// directory: a leaked onboarding secret must not expose every tenant's SMTP
// settings.
func TestSuperToken_CapableClientCannotListTenants(t *testing.T) {
	env := newSuperTokenEnv(t)
	if _, err := env.tenantStore.Create("secret-co", "Secret Co"); err != nil {
		t.Fatal(err)
	}

	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, _ := scopedIAM.CreateClient("supertoken", []string{"https://m2m/cb"})
	scopedIAM.SetClientCanCreateTenants(client.ID, true)
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, []string{"tenant:create"})

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403, body = %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "secret-co") {
		t.Errorf("403 body leaks tenant data: %s", raw)
	}
}

func TestSuperToken_HumanAdminStillListsTenants(t *testing.T) {
	env := newSuperTokenEnv(t)
	if _, err := env.tenantStore.Create("listed-co", "Listed Co"); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+env.mintPlatformAdminToken(t))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "listed-co") {
		t.Fatalf("status = %d, body = %s; want 200 with the tenant list", resp.StatusCode, raw)
	}
}

// --- DELETE /admin/tenants/{id} ---

func TestSuperToken_CapableClientCannotDelete(t *testing.T) {
	env := newSuperTokenEnv(t)

	target, err := env.tenantStore.Create("doomed", "Doomed")
	if err != nil {
		t.Fatal(err)
	}

	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, _ := scopedIAM.CreateClient("supertoken", []string{"https://m2m/cb"})
	scopedIAM.SetClientCanCreateTenants(client.ID, true)
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, []string{"tenant:create"})

	req, _ := http.NewRequest(http.MethodDelete, env.srv.URL+"/admin/tenants/"+target.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403, body = %s", resp.StatusCode, raw)
	}
	// Tenant must still exist.
	if _, err := env.tenantStore.GetByID(target.ID); err != nil {
		t.Errorf("tenant got deleted despite 403: %v", err)
	}
}

// --- GET /admin/tenants/{id}/export ---

func TestSuperToken_CapableClientCannotExport(t *testing.T) {
	env := newSuperTokenEnv(t)

	target, err := env.tenantStore.Create("hidden", "Hidden")
	if err != nil {
		t.Fatal(err)
	}

	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, _ := scopedIAM.CreateClient("supertoken", []string{"https://m2m/cb"})
	scopedIAM.SetClientCanCreateTenants(client.ID, true)
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, []string{"tenant:create"})

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants/"+target.ID+"/export", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403, body = %s", resp.StatusCode, raw)
	}
}

// --- Human admin regression ---

func TestSuperToken_HumanAdminStillCanCreate(t *testing.T) {
	env := newSuperTokenEnv(t)

	token := env.mintPlatformAdminToken(t)

	resp := postTenants(t, env, token, `{"slug":"by-human","name":"By Human"}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, raw)
	}
}

// --- TENANT_CONFIG seeding round-trip ---

// Import never grants the capability (#368): the imported tenant is never the
// platform tenant, so the flag is dropped with a warning.
func TestSuperToken_ImportConfigDropsCapability(t *testing.T) {
	env := newSuperTokenEnv(t)

	cfg := tenant.ImportConfig{
		Slug: "seeded",
		Name: "Seeded",
		Clients: []tenant.ClientConfig{
			{
				ClientID:         "seeded-m2m",
				Secret:           "seeded-secret",
				Name:             "Seeded M2M",
				RedirectURIs:     []string{"https://seeded/cb"},
				CanCreateTenants: true,
			},
		},
	}
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}
	if len(result.Warnings) != 1 {
		t.Errorf("warnings = %v, want one for the dropped flag", result.Warnings)
	}

	tn, err := env.tenantStore.GetBySlug("seeded")
	if err != nil {
		t.Fatalf("GetBySlug: %v", err)
	}
	loaded, err := env.iamStore.ForTenant(tn.ID).GetClient("seeded-m2m")
	if err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	if loaded.CanCreateTenants {
		t.Error("imported client kept CanCreateTenants=true, want false")
	}
}

// --- helpers ---

func postTenants(t *testing.T, env *superEnv, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /admin/tenants: %v", err)
	}
	return resp
}

// silence "json" unused if no other test uses it from this file.
var _ = json.Marshal

// --- POST /admin/tenants/import-batch ---

// postImportBatch imports one already-existing slug and returns the raw body.
func postImportBatch(t *testing.T, env *superEnv, token, slug string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import-batch",
		strings.NewReader(`[{"slug":"`+slug+`","name":"X"}]`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated || !strings.Contains(string(raw), `"skipped":true`) {
		t.Fatalf("status = %d, body = %s; want 200 with a skipped entry", resp.StatusCode, raw)
	}
	return string(raw)
}

// A tenant:create token may learn that a slug exists (it cannot create it),
// but not the tenant's internal ID: single import answers 409 without an ID.
func TestSuperToken_ImportBatchHidesExistingTenantID(t *testing.T) {
	env := newSuperTokenEnv(t)
	existing, err := env.tenantStore.Create("secret-co", "Secret Co")
	if err != nil {
		t.Fatal(err)
	}
	scopedIAM := env.iamStore.ForTenant(env.platformTenantID)
	client, _, _ := scopedIAM.CreateClient("supertoken", []string{"https://m2m/cb"})
	scopedIAM.SetClientCanCreateTenants(client.ID, true)
	token := env.mintServiceToken(t, client.ID, env.platformTenantID, []string{"tenant:create"})

	if raw := postImportBatch(t, env, token, "secret-co"); strings.Contains(raw, existing.ID) {
		t.Errorf("import-batch leaks the existing tenant ID to a service token: %s", raw)
	}
}

func TestSuperToken_ImportBatchShowsExistingTenantIDToAdmin(t *testing.T) {
	env := newSuperTokenEnv(t)
	existing, err := env.tenantStore.Create("listed-co", "Listed Co")
	if err != nil {
		t.Fatal(err)
	}
	if raw := postImportBatch(t, env, env.mintPlatformAdminToken(t), "listed-co"); !strings.Contains(raw, existing.ID) {
		t.Errorf("platform admin should see the existing tenant ID: %s", raw)
	}
}
