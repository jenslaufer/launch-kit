package audit_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
	_ "modernc.org/sqlite"
)

type testEnv struct {
	srv      *httptest.Server
	iamStore *iam.Store
	auditLog *audit.Log
	tenantID string
}

func newIntegrationEnv(t *testing.T) *testEnv {
	t.Helper()
	db := newFullDB(t)

	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	// Create a test tenant
	tn, err := tenantStore.Create("test", "Test Tenant")
	if err != nil {
		t.Fatal(err)
	}

	auditLog, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}

	// Load RSA key for the tenant so token service works
	scopedIAM := iamStore.ForTenant(tn.ID)
	rsaKey, err := scopedIAM.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	_ = rsaKey

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	iamHandler.PlatformTenantID = tn.ID
	iamHandler.AuditLog = auditLog

	exportHandler := tenant.NewExportImportHandler(tenantStore, iamStore, mktStore, registry, tn.ID)
	exportHandler.AuditLog = auditLog

	mktHandler := marketing.NewHandler(mktStore, iamStore, registry)
	mktHandler.PlatformTenantID = tn.ID
	mktHandler.AuditLog = auditLog

	tenantMux := http.NewServeMux()
	tenantMux.HandleFunc("/login", iamHandler.Login)
	tenantMux.HandleFunc("/token", iamHandler.Token)
	tenantMux.HandleFunc("/revoke", iamHandler.Revoke)
	tenantMux.HandleFunc("/forgot-password", iamHandler.ForgotPassword)
	tenantMux.HandleFunc("/reset-password/", iamHandler.ResetPassword)
	tenantMux.HandleFunc("/admin/contacts/import", mktHandler.AdminImportContacts)

	platformMux := http.NewServeMux()
	platformMux.HandleFunc("/admin/tenants", func(w http.ResponseWriter, r *http.Request) {
		admin, ok := iam.CheckAdminCrossTenant(registry, iamStore, tn.ID, w, r)
		if !ok {
			return
		}
		if r.Method == http.MethodPost {
			var req struct {
				Slug string `json:"slug"`
				Name string `json:"name"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			created, err := tenantStore.Create(req.Slug, req.Name)
			if err != nil {
				iam.WriteError(w, http.StatusInternalServerError, "server_error", err.Error())
				return
			}
			auditLog.Record(audit.Entry{
				TenantID: tn.ID,
				Actor:    admin.Email,
				ActorID:  admin.ID,
				Action:   audit.ActionTenantCreate,
				Target:   req.Slug,
				TargetID: created.ID,
				Result:   audit.ResultSuccess,
			})
			iam.WriteJSON(w, http.StatusCreated, created)
		}
	})
	platformMux.HandleFunc("/admin/tenants/import", exportHandler.Import)
	platformMux.HandleFunc("/admin/tenants/", exportHandler.ExportOrDelete)

	tenantHandler := tenant.Middleware(tenantStore)(tenantMux)
	rootHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/admin/tenants" || strings.HasPrefix(p, "/admin/tenants/") {
			platformMux.ServeHTTP(w, r)
			return
		}
		tenantHandler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(rootHandler)
	t.Cleanup(srv.Close)

	return &testEnv{
		srv:      srv,
		iamStore: iamStore,
		auditLog: auditLog,
		tenantID: tn.ID,
	}
}

func newFullDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	PRAGMA foreign_keys = ON;
	CREATE TABLE tenants (
		id TEXT PRIMARY KEY, slug TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		created_at DATETIME NOT NULL, registration_enabled INTEGER NOT NULL DEFAULT 0,
		smtp_host TEXT NOT NULL DEFAULT '', smtp_port TEXT NOT NULL DEFAULT '',
		smtp_user TEXT NOT NULL DEFAULT '', smtp_password TEXT NOT NULL DEFAULT '',
		smtp_from TEXT NOT NULL DEFAULT '', smtp_from_name TEXT NOT NULL DEFAULT '',
		smtp_transactional_from TEXT NOT NULL DEFAULT '', smtp_transactional_from_name TEXT NOT NULL DEFAULT '',
		smtp_rate_ms INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE users (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		password_hash TEXT NOT NULL, name TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'user',
		created_at DATETIME NOT NULL, reset_token TEXT, reset_token_expires_at DATETIME, email_verified INTEGER NOT NULL DEFAULT 0,
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE clients (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', secret_hash TEXT NOT NULL,
		name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at DATETIME NOT NULL, public INTEGER NOT NULL DEFAULT 0,
		can_create_tenants INTEGER NOT NULL DEFAULT 0, can_use_admin_api INTEGER NOT NULL DEFAULT 0, post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]', api_key_scopes TEXT NOT NULL DEFAULT '[]'
	);
	CREATE TABLE auth_codes (
		code TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
		user_id TEXT NOT NULL, redirect_uri TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '',
		nonce TEXT NOT NULL DEFAULT '', code_challenge TEXT NOT NULL DEFAULT '',
		code_challenge_method TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL,
		used INTEGER NOT NULL DEFAULT 0, auth_time INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE refresh_tokens (
		token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
		user_id TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0, auth_time INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS signup_tokens (
		token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, email TEXT NOT NULL, name TEXT NOT NULL,
		created_at DATETIME NOT NULL, expires_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS sessions (
		id_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL,
		auth_time INTEGER NOT NULL, expires_at DATETIME NOT NULL
	);
	CREATE TABLE keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', private_key_pem TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '', user_id TEXT REFERENCES users(id),
		unsubscribed INTEGER NOT NULL DEFAULT 0, unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE campaigns (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL,
		html_body TEXT NOT NULL, from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_url TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'draft',
		sent_at DATETIME, created_at DATETIME NOT NULL
	);
	CREATE TABLE campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);
	CREATE TABLE campaign_recipients (
		id TEXT PRIMARY KEY, campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id), status TEXT NOT NULL DEFAULT 'queued',
		error_message TEXT NOT NULL DEFAULT '', sent_at DATETIME, opened_at DATETIME,
		UNIQUE(campaign_id, contact_id)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func seedAdmin(t *testing.T, env *testEnv) string {
	t.Helper()
	scoped := env.iamStore.ForTenant(env.tenantID)
	if err := scoped.SeedAdmin("admin@test.com", "adminpass1", "Admin"); err != nil {
		t.Fatal(err)
	}
	return loginAndGetToken(t, env, "admin@test.com", "adminpass1")
}

func loginAndGetToken(t *testing.T, env *testEnv, email, password string) string {
	t.Helper()
	body := map[string]string{"email": email, "password": password}
	b, _ := json.Marshal(body)
	resp, err := http.Post(env.srv.URL+"/t/test/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	return tok.AccessToken
}

func TestLoginSuccess_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	resp, _ := http.Post(env.srv.URL+"/t/test/login", "application/json",
		strings.NewReader(`{"email":"user@test.com","password":"password1"}`))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}

	entries, err := env.auditLog.Query(env.tenantID, string(audit.ActionLoginSuccess), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected login_success audit entry")
	}
	e := entries[0]
	if e.Actor != "user@test.com" {
		t.Errorf("Actor = %q", e.Actor)
	}
	if e.Result != audit.ResultSuccess {
		t.Errorf("Result = %q", e.Result)
	}
}

func TestLoginFailed_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	resp, _ := http.Post(env.srv.URL+"/t/test/login", "application/json",
		strings.NewReader(`{"email":"user@test.com","password":"wrongpass"}`))
	resp.Body.Close()

	entries, err := env.auditLog.Query(env.tenantID, string(audit.ActionLoginFailed), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected login_failed audit entry")
	}
	if entries[0].Actor != "user@test.com" {
		t.Errorf("Actor = %q", entries[0].Actor)
	}
	if entries[0].Result != audit.ResultFailure {
		t.Errorf("Result = %q", entries[0].Result)
	}
}

func TestLogout_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	// #215: refresh tokens are issued only when bound to a client_id. Create
	// a client and log in with it so we have a token to revoke.
	client, secret, err := scoped.CreateClient("LogoutApp", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}

	resp, _ := http.Post(env.srv.URL+"/t/test/login", "application/json",
		strings.NewReader(`{"email":"user@test.com","password":"password1","client_id":"`+client.ID+`"}`))
	var loginResp struct {
		RefreshToken string `json:"refresh_token"`
	}
	json.NewDecoder(resp.Body).Decode(&loginResp)
	resp.Body.Close()
	if loginResp.RefreshToken == "" {
		t.Fatal("login did not return a refresh_token despite client_id supplied")
	}

	// Revoke = logout. Confidential client must authenticate.
	form := "token=" + loginResp.RefreshToken +
		"&client_id=" + client.ID +
		"&client_secret=" + secret
	resp, _ = http.Post(env.srv.URL+"/t/test/revoke", "application/x-www-form-urlencoded",
		strings.NewReader(form))
	resp.Body.Close()

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionLogout), 100)
	if len(entries) == 0 {
		t.Fatal("expected logout audit entry")
	}
}

func TestPasswordResetRequest_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	resp, _ := http.Post(env.srv.URL+"/t/test/forgot-password", "application/json",
		strings.NewReader(`{"email":"user@test.com"}`))
	resp.Body.Close()

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionPasswordResetRequest), 100)
	if len(entries) == 0 {
		t.Fatal("expected password_reset_request audit entry")
	}
	if entries[0].Target != "user@test.com" {
		t.Errorf("Target = %q", entries[0].Target)
	}
}

func TestPasswordReset_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	// Create a reset token
	token, err := scoped.CreateResetToken("user@test.com")
	if err != nil {
		t.Fatal(err)
	}

	resp, _ := http.Post(env.srv.URL+"/t/test/reset-password/"+token, "application/json",
		strings.NewReader(`{"password":"newpassword1"}`))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d", resp.StatusCode)
	}

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionPasswordReset), 100)
	if len(entries) == 0 {
		t.Fatal("expected password_reset audit entry")
	}
}

func TestTokenCreate_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	// Create a client for client_credentials flow
	client, secret, err := scoped.CreateClient("test-client", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}

	resp, _ := http.Post(env.srv.URL+"/t/test/token", "application/x-www-form-urlencoded",
		strings.NewReader("grant_type=client_credentials&client_id="+client.ID+"&client_secret="+secret))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d", resp.StatusCode)
	}

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionTokenCreate), 100)
	if len(entries) == 0 {
		t.Fatal("expected token_create audit entry")
	}
}

func TestAuditLogEntryFields(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	resp, _ := http.Post(env.srv.URL+"/t/test/login", "application/json",
		strings.NewReader(`{"email":"user@test.com","password":"password1"}`))
	resp.Body.Close()

	entries, _ := env.auditLog.Query(env.tenantID, "", 100)
	if len(entries) == 0 {
		t.Fatal("expected at least one entry")
	}
	e := entries[0]
	if e.ID == "" {
		t.Error("ID empty")
	}
	if e.Timestamp.IsZero() {
		t.Error("Timestamp zero")
	}
	if e.Actor == "" {
		t.Error("Actor empty")
	}
	if e.Action == "" {
		t.Error("Action empty")
	}
	if e.Result == "" {
		t.Error("Result empty")
	}
}

func TestTenantCreate_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	token := seedAdmin(t, env)

	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants",
		strings.NewReader(`{"slug":"new-tenant","name":"New"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionTenantCreate), 100)
	if len(entries) == 0 {
		t.Fatal("expected tenant_create audit entry")
	}
	if entries[0].Target != "new-tenant" {
		t.Errorf("Target = %q", entries[0].Target)
	}
}

func TestTenantExport_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	token := seedAdmin(t, env)

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants/"+env.tenantID+"/export",
		nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status = %d", resp.StatusCode)
	}

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionTenantExport), 100)
	if len(entries) == 0 {
		t.Fatal("expected tenant_export audit entry")
	}
}

func TestTenantImport_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	token := seedAdmin(t, env)

	importJSON := `{"slug":"imported","name":"Imported","admin":{"email":"a@b.com","password":"testpassword1"}}`
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import",
		strings.NewReader(importJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("import status = %d", resp.StatusCode)
	}

	// Audit log entry should be in the platform tenant, not the imported tenant
	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionTenantImport), 100)
	if len(entries) == 0 {
		t.Fatal("expected tenant_import audit entry")
	}
}

func TestContactImport_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	token := seedAdmin(t, env)

	importJSON := `[{"email":"contact@test.com","name":"Contact","consent_source":"api"}]`
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/t/test/admin/contacts/import",
		strings.NewReader(importJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("contact import status = %d", resp.StatusCode)
	}

	entries, _ := env.auditLog.Query(env.tenantID, string(audit.ActionContactImport), 100)
	if len(entries) == 0 {
		t.Fatal("expected contact_import audit entry")
	}
}

func TestQueryByTenant_AuditLog(t *testing.T) {
	env := newIntegrationEnv(t)
	scoped := env.iamStore.ForTenant(env.tenantID)
	scoped.SeedAdmin("user@test.com", "password1", "User")

	// Generate some audit entries
	http.Post(env.srv.URL+"/t/test/login", "application/json",
		strings.NewReader(`{"email":"user@test.com","password":"password1"}`))

	entries, err := env.auditLog.Query(env.tenantID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected entries for tenant")
	}

	// Different tenant should have no entries
	entries, _ = env.auditLog.Query("nonexistent-tenant", "", 100)
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries for other tenant, got %d", len(entries))
	}
}
