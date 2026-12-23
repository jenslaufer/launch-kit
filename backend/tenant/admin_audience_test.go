package tenant_test

// #429 over real routes: platform-admin and tenant-admin endpoints refuse an
// admin's token that was issued to an app (login with client_id, aud =
// client_id) and accept the admin UI token (login without client_id, aud =
// tenant issuer). Tokens come from the real login handler behind
// tenant.Middleware, so issuers carry the tenant slug as in production.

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

type audienceEnv struct {
	srv         *httptest.Server
	tenantStore *tenant.Store
	iamStore    *iam.Store
	mktStore    *marketing.Store
	platform    *tenant.Tenant
}

func newAudienceEnv(t *testing.T) *audienceEnv {
	t.Helper()
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)
	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug

	platform, err := tenantStore.Create("platform", "Platform")
	if err != nil {
		t.Fatal(err)
	}

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	iamHandler.PlatformTenantID = platform.ID
	mktHandler := marketing.NewHandler(mktStore, iamStore, registry)
	mktHandler.PlatformTenantID = platform.ID
	exportHandler := tenant.NewExportImportHandler(tenantStore, iamStore, mktStore, registry, platform.ID)

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)
	marketingMux := http.NewServeMux()
	marketingMux.HandleFunc("/admin/contacts", mktHandler.AdminContacts)

	platformMux := http.NewServeMux()
	platformMux.HandleFunc("/admin/tenants", exportHandler.ListOrCreate)
	platformMux.HandleFunc("/admin/tenants/import", exportHandler.Import)
	platformMux.HandleFunc("/admin/tenants/", exportHandler.ExportOrDelete)

	tenantHandler := tenant.Middleware(tenantStore)(domainRouter(authMux, marketingMux))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := strings.CutPrefix(r.URL.Path, "/platform"); ok {
			r2 := r.Clone(r.Context())
			r2.URL.Path = p
			platformMux.ServeHTTP(w, r2)
			return
		}
		tenantHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return &audienceEnv{srv: srv, tenantStore: tenantStore, iamStore: iamStore, mktStore: mktStore, platform: platform}
}

// seedTenant creates a tenant with an admin, an app client and one contact.
func (env *audienceEnv) seedTenant(t *testing.T, slug string) (tn *tenant.Tenant, clientID string) {
	t.Helper()
	tn, err := env.tenantStore.GetBySlug(slug)
	if err != nil {
		if tn, err = env.tenantStore.Create(slug, slug); err != nil {
			t.Fatal(err)
		}
	}
	scoped := env.iamStore.ForTenant(tn.ID)
	if err := scoped.SeedAdmin("admin@"+slug+".test", "adminpass1-long", "Admin"); err != nil {
		t.Fatal(err)
	}
	client, _, err := scoped.CreateClient(slug+" app", []string{"https://" + slug + ".test/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.mktStore.ForTenant(tn.ID).CreateContact("lead@"+slug+".test", "Lead", "api"); err != nil {
		t.Fatal(err)
	}
	return tn, client.ID
}

// login signs in the slug's admin; clientID "" is the admin UI login.
func (env *audienceEnv) login(t *testing.T, slug, clientID string) string {
	t.Helper()
	body := map[string]string{"email": "admin@" + slug + ".test", "password": "adminpass1-long"}
	if clientID != "" {
		body["client_id"] = clientID
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(env.srv.URL+"/t/"+slug+"/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	if resp.StatusCode != http.StatusOK || tok.AccessToken == "" {
		t.Fatalf("login %s client=%q: status %d", slug, clientID, resp.StatusCode)
	}
	return tok.AccessToken
}

func (env *audienceEnv) do(t *testing.T, method, path, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, env.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// The issue's repro: a platform admin signed in to app-x of the platform
// tenant. Its token lists, exports, imports and deletes nothing.
func TestPlatformAdminRoutes_RejectAppToken(t *testing.T) {
	env := newAudienceEnv(t)
	_, appX := env.seedTenant(t, "platform")
	victim, _ := env.seedTenant(t, "victim")
	appTok := env.login(t, "platform", appX)

	for _, rq := range []struct{ method, path, body string }{
		{"GET", "/platform/admin/tenants", ""},
		{"GET", "/platform/admin/tenants/" + victim.ID + "/export", ""},
		{"GET", "/platform/admin/tenants/" + victim.ID + "/export?mode=migration", ""},
		{"POST", "/platform/admin/tenants", `{"slug":"evil","name":"Evil"}`},
		{"POST", "/platform/admin/tenants/import", `{"slug":"evil-import","name":"Evil"}`},
		{"DELETE", "/platform/admin/tenants/" + victim.ID, ""},
	} {
		code, body := env.do(t, rq.method, rq.path, appTok, rq.body)
		if code != http.StatusUnauthorized || !strings.Contains(body, "invalid_token") {
			t.Errorf("%s %s: %d %s, want 401 invalid_token", rq.method, rq.path, code, body)
		}
		for _, leak := range []string{"victim", "admin@", "lead@", "password"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s %s leaked %q: %s", rq.method, rq.path, leak, body)
			}
		}
	}

	if _, err := env.tenantStore.GetByID(victim.ID); err != nil {
		t.Errorf("victim tenant deleted by app token: %v", err)
	}
	for _, slug := range []string{"evil", "evil-import"} {
		if _, err := env.tenantStore.GetBySlug(slug); err == nil {
			t.Errorf("tenant %q created by app token", slug)
		}
	}
}

// The admin UI token of the same platform admin lists, exports and deletes.
func TestPlatformAdminRoutes_AcceptAdminUIToken(t *testing.T) {
	env := newAudienceEnv(t)
	env.seedTenant(t, "platform")
	victim, _ := env.seedTenant(t, "victim")
	tok := env.login(t, "platform", "")

	if code, body := env.do(t, "GET", "/platform/admin/tenants", tok, ""); code != http.StatusOK || !strings.Contains(body, "victim") {
		t.Errorf("list: %d %s", code, body)
	}
	if code, body := env.do(t, "GET", "/platform/admin/tenants/"+victim.ID+"/export", tok, ""); code != http.StatusOK || !strings.Contains(body, "victim") {
		t.Errorf("export: %d %s", code, body)
	}
	if code, body := env.do(t, "POST", "/platform/admin/tenants", tok, `{"slug":"fresh","name":"Fresh"}`); code != http.StatusCreated {
		t.Errorf("create: %d %s", code, body)
	}
	if code, body := env.do(t, "DELETE", "/platform/admin/tenants/"+victim.ID, tok, ""); code != http.StatusOK && code != http.StatusNoContent {
		t.Errorf("delete: %d %s", code, body)
	}
	if _, err := env.tenantStore.GetByID(victim.ID); err == nil {
		t.Error("tenant still exists after delete with admin UI token")
	}
}

// A tenant admin's token for the tenant's own app is refused by the tenant's
// /admin endpoints (IAM and marketing); the admin UI token is accepted.
func TestTenantAdminRoutes_RejectOwnAppToken(t *testing.T) {
	env := newAudienceEnv(t)
	env.seedTenant(t, "platform")
	_, app := env.seedTenant(t, "acme")
	paths := []string{"/t/acme/auth/admin/users", "/t/acme/marketing/admin/contacts"}

	appTok := env.login(t, "acme", app)
	for _, p := range paths {
		code, body := env.do(t, "GET", p, appTok, "")
		if code != http.StatusUnauthorized || !strings.Contains(body, "invalid_token") {
			t.Errorf("GET %s with app token: %d %s, want 401", p, code, body)
		}
		if strings.Contains(body, "@acme.test") {
			t.Errorf("GET %s leaked data: %s", p, body)
		}
	}
	if code, body := env.do(t, "POST", "/t/acme/marketing/admin/contacts", appTok, `{"email":"x@acme.test","name":"X"}`); code != http.StatusUnauthorized {
		t.Errorf("POST contacts with app token: %d %s, want 401", code, body)
	}

	uiTok := env.login(t, "acme", "")
	for _, p := range paths {
		if code, body := env.do(t, "GET", p, uiTok, ""); code != http.StatusOK || !strings.Contains(body, "@acme.test") {
			t.Errorf("GET %s with admin UI token: %d %s, want 200", p, code, body)
		}
	}
}

// A platform admin's admin UI token keeps cross-tenant access to a tenant's
// /admin endpoints; the same admin's app token does not get it.
func TestTenantAdminRoutes_PlatformAdminCrossTenant(t *testing.T) {
	env := newAudienceEnv(t)
	_, appX := env.seedTenant(t, "platform")
	env.seedTenant(t, "acme")

	ui := env.login(t, "platform", "")
	if code, body := env.do(t, "GET", "/t/acme/marketing/admin/contacts", ui, ""); code != http.StatusOK {
		t.Errorf("cross-tenant with admin UI token: %d %s, want 200", code, body)
	}
	app := env.login(t, "platform", appX)
	if code, body := env.do(t, "GET", "/t/acme/marketing/admin/contacts", app, ""); code != http.StatusUnauthorized {
		t.Errorf("cross-tenant with app token: %d %s, want 401", code, body)
	}
}
