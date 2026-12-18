package tenant_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
)

// listCreateEnv wires a minimal server with the /admin/tenants route.
type listCreateEnv struct {
	srv         *httptest.Server
	tenantStore *tenant.Store
	iamStore    *iam.Store
	registry    *iam.TokenRegistry
}

func newListCreateEnv(t *testing.T) *listCreateEnv {
	t.Helper()
	db := newRoutingDB(t)

	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)
	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug

	// Fail-closed guards require a real platform tenant; seedAdminToken
	// reuses it via its existing-slug fallback.
	platform, err := tenantStore.Create("platform", "Platform")
	if err != nil {
		t.Fatalf("create platform tenant: %v", err)
	}
	handler := tenant.NewExportImportHandler(tenantStore, iamStore, mktStore, registry, platform.ID)

	mux := http.NewServeMux()
	mux.HandleFunc("/admin/tenants", handler.ListOrCreate)

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	tenantMux := http.NewServeMux()
	tenantMux.HandleFunc("/login", iamHandler.Login)
	tenantMiddleware := tenant.Middleware(tenantStore)(tenantMux)

	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/tenants" {
			mux.ServeHTTP(w, r)
			return
		}
		tenantMiddleware.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(root)
	t.Cleanup(srv.Close)

	return &listCreateEnv{
		srv:         srv,
		tenantStore: tenantStore,
		iamStore:    iamStore,
		registry:    registry,
	}
}

// seedAdminToken creates a tenant + admin user and returns a Bearer token.
func seedAdminToken(t *testing.T, env *listCreateEnv, slug string) string {
	t.Helper()

	tn, err := env.tenantStore.Create(slug, slug)
	if err != nil {
		// The env pre-creates the "platform" tenant — reuse it.
		tn, err = env.tenantStore.GetBySlug(slug)
		if err != nil {
			t.Fatalf("Create tenant: %v", err)
		}
	}

	scopedIAM := env.iamStore.ForTenant(tn.ID)
	if err := scopedIAM.SeedAdmin("admin@example.com", "secret", "Admin"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	if _, err := scopedIAM.LoadOrCreateRSAKey(); err != nil {
		t.Fatalf("LoadOrCreateRSAKey: %v", err)
	}

	body, _ := json.Marshal(map[string]string{"email": "admin@example.com", "password": "secret"})
	req, _ := http.NewRequest(http.MethodPost,
		env.srv.URL+"/t/"+slug+"/login",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status %d", resp.StatusCode)
	}

	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	if tok.AccessToken == "" {
		t.Fatal("empty access_token")
	}
	return tok.AccessToken
}

func doListTenants(t *testing.T, env *listCreateEnv, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	return resp
}

func doCreateTenant(t *testing.T, env *listCreateEnv, token string, body map[string]string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestListOrCreate_GetListsTenants(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	// Create a second tenant to appear in the list.
	env.tenantStore.Create("other-tenant", "Other")

	resp := doListTenants(t, env, tok)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var tenants []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&tenants); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(tenants) < 2 {
		t.Fatalf("expected at least 2 tenants, got %d", len(tenants))
	}
}

func TestListOrCreate_GetSanitizesSMTPPassword(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	resp := doListTenants(t, env, tok)
	defer resp.Body.Close()

	var tenants []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&tenants)

	for _, tn := range tenants {
		if smtp, ok := tn["smtp"].(map[string]interface{}); ok {
			if pw, exists := smtp["password"]; exists && pw != "" {
				t.Errorf("SMTP password exposed in response")
			}
		}
	}
}

func TestListOrCreate_GetRequiresAuth(t *testing.T) {
	env := newListCreateEnv(t)

	resp := doListTenants(t, env, "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestListOrCreate_PostCreatesTenant(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	resp := doCreateTenant(t, env, tok, map[string]string{"slug": "new-tenant", "name": "New Tenant"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	var created map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&created)
	if created["slug"] != "new-tenant" {
		t.Errorf("unexpected slug: %v", created["slug"])
	}
}

func TestListOrCreate_PostDefaultsNameToSlug(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	resp := doCreateTenant(t, env, tok, map[string]string{"slug": "slug-only"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	var created map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&created)
	if created["name"] != "slug-only" {
		t.Errorf("expected name=slug, got %v", created["name"])
	}
}

func TestListOrCreate_PostMissingSlugRejects(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	resp := doCreateTenant(t, env, tok, map[string]string{"name": "No Slug"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestListOrCreate_PostInvalidSlugRejects(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	resp := doCreateTenant(t, env, tok, map[string]string{"slug": "INVALID SLUG!"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestListOrCreate_PostDuplicateSlugConflicts(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	// First create succeeds.
	r1 := doCreateTenant(t, env, tok, map[string]string{"slug": "dup-tenant"})
	r1.Body.Close()
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("first create: expected 201, got %d", r1.StatusCode)
	}

	// Second create with same slug conflicts.
	r2 := doCreateTenant(t, env, tok, map[string]string{"slug": "dup-tenant"})
	defer r2.Body.Close()
	if r2.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate: expected 409, got %d", r2.StatusCode)
	}
}

func TestListOrCreate_PostRequiresAuth(t *testing.T) {
	env := newListCreateEnv(t)

	resp := doCreateTenant(t, env, "", map[string]string{"slug": "no-auth"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestListOrCreate_UnsupportedMethodRejects(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	req, _ := http.NewRequest(http.MethodDelete, env.srv.URL+"/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp.StatusCode)
	}
}

func TestListOrCreate_PostInvalidJSONRejects(t *testing.T) {
	env := newListCreateEnv(t)
	tok := seedAdminToken(t, env, "platform")

	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants",
		strings.NewReader("{not valid json"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}
