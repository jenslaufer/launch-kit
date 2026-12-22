package tenant_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

type brandingEnv struct {
	srv      *httptest.Server
	store    *tenant.Store
	iamStore *iam.Store
	registry *iam.TokenRegistry
	audit    *audit.Log
	platform *tenant.Tenant
}

func newBrandingEnv(t *testing.T) *brandingEnv {
	t.Helper()
	db := newRoutingDB(t)
	store := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = store.GetTenantSlug
	auditLog, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := store.Create("platform", "Platform")
	if err != nil {
		t.Fatal(err)
	}
	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	iamHandler.PlatformTenantID = platform.ID
	bh := &tenant.BrandingHandler{Store: store, IAMStore: iamStore, Registry: registry, PlatformTenantID: platform.ID, AuditLog: auditLog}

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.Handle("/admin/branding", bh)
	authMux.Handle("/admin/branding/", bh)
	srv := httptest.NewServer(tenant.Middleware(store)(domainRouter(authMux, http.NewServeMux())))
	t.Cleanup(srv.Close)
	return &brandingEnv{srv: srv, store: store, iamStore: iamStore, registry: registry, audit: auditLog, platform: platform}
}

// seed creates a tenant with an admin and a plain user; returns the tenant id.
func (env *brandingEnv) seed(t *testing.T, slug string) string {
	t.Helper()
	tn, err := env.store.GetBySlug(slug)
	if err != nil {
		if tn, err = env.store.Create(slug, slug); err != nil {
			t.Fatal(err)
		}
	}
	scoped := env.iamStore.ForTenant(tn.ID)
	if err := scoped.SeedAdmin("admin@"+slug+".test", "adminpass1-long", "Admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := scoped.CreateUser("user@"+slug+".test", "userpass12", "User"); err != nil {
		t.Fatal(err)
	}
	return tn.ID
}

func (env *brandingEnv) login(t *testing.T, slug, who string) string {
	t.Helper()
	pw := map[string]string{"admin": "adminpass1-long", "user": "userpass12"}[who]
	b, _ := json.Marshal(map[string]string{"email": who + "@" + slug + ".test", "password": pw})
	resp, err := http.Post(env.srv.URL+"/t/"+slug+"/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	if tok.AccessToken == "" {
		t.Fatalf("login %s/%s: status %d", slug, who, resp.StatusCode)
	}
	return tok.AccessToken
}

func (env *brandingEnv) serviceToken(t *testing.T, tenantID, slug string) string {
	t.Helper()
	ts, err := env.registry.ForTenant(tenantID, slug)
	if err != nil {
		t.Fatal(err)
	}
	svc := &iam.Client{ID: "svc", SecretHash: "unused", Name: "svc", RedirectURIs: []string{}, CanUseAdminAPI: true}
	if err := env.iamStore.ForTenant(tenantID).CreateClientWithID(svc); err != nil {
		t.Fatal(err)
	}
	tok, err := ts.CreateServiceToken("svc", "svc", tenantID, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (env *brandingEnv) do(t *testing.T, method, path, token, contentType string, body []byte) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, env.srv.URL+path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

const validBranding = `{"app_name":"Kanban","theme":{"primary":"#0f6b5c","font-sans":"\"DM Sans\", sans-serif"},"imprint_url":"https://example.com/impressum","privacy_url":""}`

func TestBrandingAPIRoundTrip(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")

	code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(validBranding))
	if code != http.StatusOK {
		t.Fatalf("PUT: %d %v", code, body)
	}
	if w, _ := body["warnings"].([]any); len(w) != 1 || !strings.Contains(w[0].(string), "DM Sans") {
		t.Errorf("warnings = %v, want the replaced font", body["warnings"])
	}
	code, body = env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil)
	theme, _ := body["theme"].(map[string]any)
	if code != http.StatusOK || body["app_name"] != "Kanban" || theme["primary"] != "#0f6b5c" || theme["font-sans"] != "system-ui" || body["version"] != float64(1) || body["logo_url"] != "" {
		t.Errorf("GET: %d %v", code, body)
	}
}

func TestBrandingAPIValidationErrors(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(`{"theme":{"primary":"red"}}`))
	fields, _ := body["fields"].([]any)
	if code != http.StatusBadRequest || len(fields) != 1 || fields[0].(map[string]any)["field"] != "theme.primary" {
		t.Errorf("bad color: %d %v", code, body)
	}
	if _, b := env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil); b["version"] != float64(0) {
		t.Errorf("invalid PUT must store nothing, version = %v", b["version"])
	}
}

func TestBrandingAPIServiceTokenOwnTenant(t *testing.T) {
	env := newBrandingEnv(t)
	id := env.seed(t, "acme")
	code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding", env.serviceToken(t, id, "acme"), "application/json", []byte(validBranding))
	if code != http.StatusOK {
		t.Errorf("service token own tenant: %d %v", code, body)
	}
}

func TestBrandingAPIRejectsOtherTenant(t *testing.T) {
	env := newBrandingEnv(t)
	acme := env.seed(t, "acme")
	env.seed(t, "beta")
	for name, tok := range map[string]string{
		"tenant admin": env.login(t, "acme", "admin"),
		"service":      env.serviceToken(t, acme, "acme"),
	} {
		if code, body := env.do(t, "PUT", "/t/beta/auth/admin/branding", tok, "application/json", []byte(validBranding)); code != http.StatusForbidden && code != http.StatusUnauthorized {
			t.Errorf("%s on other tenant: %d %v", name, code, body)
		}
	}
}

func TestBrandingAPIPlatformAdminCrossTenant(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "platform")
	env.seed(t, "acme")
	if code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding", env.login(t, "platform", "admin"), "application/json", []byte(validBranding)); code != http.StatusOK {
		t.Errorf("platform admin cross-tenant: %d %v", code, body)
	}
}

func TestBrandingAPIRequiresAdmin(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	if code, _ := env.do(t, "GET", "/t/acme/auth/admin/branding", "", "", nil); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, _ := env.do(t, "PUT", "/t/acme/auth/admin/branding", env.login(t, "acme", "user"), "application/json", []byte(validBranding)); code != http.StatusForbidden {
		t.Errorf("user role: %d", code)
	}
}

func TestBrandingLogoUploadAndDelete(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	png := []byte("\x89PNG\r\n\x1a\n0000")

	code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding/logo", tok, "image/png", png)
	if code != http.StatusOK || !strings.HasPrefix(body["logo_url"].(string), "/t/acme/auth/logo?v=") {
		t.Fatalf("PUT logo: %d %v", code, body)
	}
	if code, _ := env.do(t, "PUT", "/t/acme/auth/admin/branding/logo", tok, "image/svg+xml", []byte(`<svg><script>alert(1)</script></svg>`)); code != http.StatusBadRequest {
		t.Errorf("svg with script: %d, want 400", code)
	}
	if code, _ := env.do(t, "PUT", "/t/acme/auth/admin/branding/logo", tok, "image/png", append(png, make([]byte, 204800)...)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize: %d, want 413", code)
	}
	if code, _ := env.do(t, "DELETE", "/t/acme/auth/admin/branding/logo", tok, "", nil); code != http.StatusOK {
		t.Errorf("DELETE logo: %d", code)
	}
	if _, body := env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil); body["logo_url"] != "" {
		t.Errorf("logo_url after delete = %v", body["logo_url"])
	}
}

func TestParseThemeEndpointStoresNothing(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	code, body := env.do(t, "POST", "/t/acme/auth/admin/branding/parse-theme", tok, "application/json", []byte(`{"text":"--color-accent: #0f6b5c; --font-mono: x;"}`))
	roles, _ := body["roles"].(map[string]any)
	if code != http.StatusOK || roles["primary"] != "#0f6b5c" || len(body["unmapped"].([]any)) != 1 {
		t.Errorf("parse-theme: %d %v", code, body)
	}
	if _, b := env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil); b["version"] != float64(0) {
		t.Errorf("parse-theme stored something, version = %v", b["version"])
	}
}

func TestBrandingAuditEntries(t *testing.T) {
	env := newBrandingEnv(t)
	id := env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(validBranding))
	env.do(t, "PUT", "/t/acme/auth/admin/branding/logo", tok, "image/png", []byte("\x89PNG\r\n\x1a\n0000"))
	env.do(t, "DELETE", "/t/acme/auth/admin/branding/logo", tok, "", nil)
	for _, action := range []audit.Action{audit.ActionBrandingUpdate, audit.ActionBrandingLogoSet, audit.ActionBrandingLogoDelete} {
		entries, err := env.audit.Query(id, string(action), 10)
		if err != nil || len(entries) != 1 || entries[0].ActorID == "" {
			t.Errorf("%s: %d entries, err %v", action, len(entries), err)
		}
	}
}

func (env *brandingEnv) preview(t *testing.T, slug, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", env.srv.URL+"/t/"+slug+"/auth/admin/branding/preview", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestBrandingPreviewEndpoint(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(validBranding))
	code, html := env.preview(t, "acme", tok, `{"app_name":"Unsaved Name","theme":{"primary":"#123456"}}`)
	if code != http.StatusOK || !strings.Contains(html, "Unsaved Name") || !strings.Contains(html, "--color-primary:#123456") {
		t.Errorf("preview: %d", code)
	}
	if _, b := env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil); b["app_name"] != "Kanban" || b["version"] != float64(1) {
		t.Errorf("preview changed stored branding: %v", b)
	}
}

func TestBrandingPreviewValidation(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	code, body := env.preview(t, "acme", env.login(t, "acme", "admin"), `{"theme":{"primary":"red"}}`)
	if code != http.StatusBadRequest || !strings.Contains(body, `"theme.primary"`) {
		t.Errorf("invalid preview: %d %s", code, body)
	}
}

func TestBrandingPreviewRequiresAdmin(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	if code, _ := env.preview(t, "acme", env.login(t, "acme", "user"), `{}`); code != http.StatusForbidden {
		t.Errorf("user role: %d", code)
	}
}

func TestBrandingAPILocaleAndTerms(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	env.seed(t, "beta")
	tok := env.login(t, "acme", "admin")
	code, body := env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(`{"locale":"en","terms_url":"https://acme.example/terms"}`))
	if code != http.StatusOK || body["locale"] != "en" || body["terms_url"] != "https://acme.example/terms" {
		t.Fatalf("PUT: %d %v", code, body)
	}
	if _, b := env.do(t, "GET", "/t/acme/auth/admin/branding", tok, "", nil); b["locale"] != "en" || b["terms_url"] != "https://acme.example/terms" {
		t.Errorf("GET acme = %v", b)
	}
	betaTok := env.login(t, "beta", "admin")
	if _, b := env.do(t, "GET", "/t/beta/auth/admin/branding", betaTok, "", nil); b["locale"] != "" || b["terms_url"] != "" {
		t.Errorf("beta sees acme's settings: %v", b)
	}
}

func TestBrandingAPIRejectsLocaleAndTerms(t *testing.T) {
	env := newBrandingEnv(t)
	env.seed(t, "acme")
	tok := env.login(t, "acme", "admin")
	for body, field := range map[string]string{
		`{"locale":"fr"}`:                       "locale",
		`{"terms_url":"http://acme.example/t"}`: "terms_url",
	} {
		code, resp := env.do(t, "PUT", "/t/acme/auth/admin/branding", tok, "application/json", []byte(body))
		fields, _ := resp["fields"].([]any)
		if code != http.StatusBadRequest || resp["error"] != "invalid_request" || len(fields) != 1 || fields[0].(map[string]any)["field"] != field {
			t.Errorf("%s: %d %v", body, code, resp)
		}
	}
}
