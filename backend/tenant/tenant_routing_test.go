package tenant_test

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/pathutil"
	"github.com/jenslaufer/launch-kit/tenant"
	_ "modernc.org/sqlite"
)

// newRoutingDB creates a migrated in-memory SQLite database for routing tests.
func newRoutingDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE IF NOT EXISTS tenants (
		id TEXT PRIMARY KEY, slug TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		registration_enabled INTEGER NOT NULL DEFAULT 0,
		smtp_host TEXT NOT NULL DEFAULT '', smtp_port TEXT NOT NULL DEFAULT '',
		smtp_user TEXT NOT NULL DEFAULT '', smtp_password TEXT NOT NULL DEFAULT '',
		smtp_from TEXT NOT NULL DEFAULT '', smtp_from_name TEXT NOT NULL DEFAULT '',
		smtp_transactional_from TEXT NOT NULL DEFAULT '', smtp_transactional_from_name TEXT NOT NULL DEFAULT '',
		smtp_rate_ms INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS users (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		password_hash TEXT NOT NULL, name TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'user',
		created_at DATETIME NOT NULL, reset_token TEXT, reset_token_expires_at DATETIME,
		email_verified INTEGER NOT NULL DEFAULT 0,
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE IF NOT EXISTS clients (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', secret_hash TEXT NOT NULL,
		name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at DATETIME NOT NULL, public INTEGER NOT NULL DEFAULT 0,
		can_create_tenants INTEGER NOT NULL DEFAULT 0, can_use_admin_api INTEGER NOT NULL DEFAULT 0, post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]', api_key_scopes TEXT NOT NULL DEFAULT '[]'
	);
	CREATE TABLE IF NOT EXISTS auth_codes (
		code TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
		user_id TEXT NOT NULL, redirect_uri TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '',
		nonce TEXT NOT NULL DEFAULT '', code_challenge TEXT NOT NULL DEFAULT '',
		code_challenge_method TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL,
		used INTEGER NOT NULL DEFAULT 0, auth_time INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS refresh_tokens (
		token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL,
		user_id TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0, auth_time INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS signup_tokens (
		token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, email TEXT NOT NULL, name TEXT NOT NULL,
		created_at DATETIME NOT NULL, expires_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS signup_notices (
		tenant_id TEXT NOT NULL, email TEXT NOT NULL, sent_at DATETIME NOT NULL,
		PRIMARY KEY (tenant_id, email)
	);
	CREATE TABLE IF NOT EXISTS api_keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, client_id TEXT NOT NULL, user_id TEXT NOT NULL,
		name TEXT NOT NULL, key_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, scopes TEXT NOT NULL,
		created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_used_on TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS sessions (
		id_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL,
		auth_time INTEGER NOT NULL, expires_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', private_key_pem TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '', user_id TEXT REFERENCES users(id),
		unsubscribed INTEGER NOT NULL DEFAULT 0, unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE, invite_token_expires_at DATETIME, consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL, attributes TEXT NOT NULL DEFAULT '{}', UNIQUE(tenant_id, email)
	);
	CREATE TABLE IF NOT EXISTS segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, name)
	);
	CREATE TABLE IF NOT EXISTS contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE IF NOT EXISTS mails (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		slug TEXT NOT NULL,
		subject TEXT NOT NULL,
		html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '',
		from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	CREATE TABLE IF NOT EXISTS campaigns (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		mail_id TEXT, mail_snapshot TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft', sent_at DATETIME, created_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS attachments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', s3_key TEXT NOT NULL,
		filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
		size_bytes INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, s3_key)
	);
	CREATE TABLE IF NOT EXISTS campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);
	CREATE TABLE IF NOT EXISTS campaign_recipients (
		id TEXT PRIMARY KEY, campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id), status TEXT NOT NULL DEFAULT 'queued',
		error_message TEXT NOT NULL DEFAULT '', sent_at DATETIME, opened_at DATETIME,
		UNIQUE(campaign_id, contact_id)
	);
	CREATE TABLE IF NOT EXISTS flows (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT, yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS flow_enrollments (
		id TEXT PRIMARY KEY, flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active', enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME, completed_at DATETIME, journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS flow_send_log (
		id TEXT PRIMARY KEY, enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, campaign_id TEXT, sent_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS flow_step_log (
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, tenant_id TEXT NOT NULL DEFAULT '',
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (enrollment_id, step_index)
	);
	CREATE TABLE IF NOT EXISTS flow_webhook_log (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, url_host TEXT NOT NULL, status_code INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '', at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL, value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE IF NOT EXISTS tracking_events (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', contact_id TEXT NOT NULL,
		event_type TEXT NOT NULL, email_slug TEXT NOT NULL DEFAULT '', link_url TEXT NOT NULL DEFAULT '',
		timestamp DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		team TEXT NOT NULL, message TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS federated_identities (
		provider TEXT NOT NULL, provider_sub TEXT NOT NULL, user_id TEXT NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
		UNIQUE(provider, provider_sub, tenant_id)
	);
	CREATE TABLE IF NOT EXISTS audit_logs (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, timestamp DATETIME NOT NULL,
		actor TEXT NOT NULL DEFAULT '', actor_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL, target TEXT NOT NULL DEFAULT '', target_id TEXT NOT NULL DEFAULT '',
		result TEXT NOT NULL, detail TEXT NOT NULL DEFAULT ''
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(marketing.LeadConfirmationsSchema); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range tenant.BrandingMigrations {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// routingEnv holds the wired-up server and tenant store for routing tests.
type routingEnv struct {
	srv         *httptest.Server
	tenantStore *tenant.Store
	iamStore    *iam.Store
	iamHandler  *iam.Handler
}

// domainRouter dispatches to authMux or marketingMux based on path prefix.
func domainRouter(authMux, marketingMux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/auth/") || p == "/auth" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/auth")
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			authMux.ServeHTTP(w, r2)
			return
		}
		if strings.HasPrefix(p, "/marketing/") || p == "/marketing" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/marketing")
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			marketingMux.ServeHTTP(w, r2)
			return
		}
		http.NotFound(w, r)
	})
}

func newRoutingEnv(t *testing.T) *routingEnv {
	t.Helper()
	db := newRoutingDB(t)

	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	mktHandler := marketing.NewHandler(mktStore, iamStore, registry)

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/register", iamHandler.Register)
	authMux.HandleFunc("/token", iamHandler.Token)
	authMux.HandleFunc("/.well-known/openid-configuration", iamHandler.Discovery)
	authMux.HandleFunc("/jwks", iamHandler.JWKS)
	authMux.HandleFunc("/userinfo", iamHandler.UserInfo)
	authMux.HandleFunc("/authorize", iamHandler.Authorize)
	authMux.HandleFunc("/revoke", iamHandler.Revoke)
	authMux.HandleFunc("/clients", iamHandler.CreateClient)
	authMux.HandleFunc("/activate/", iamHandler.Activate)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)
	authMux.HandleFunc("/forgot-password", iamHandler.ForgotPassword)
	authMux.HandleFunc("/reset-password/", iamHandler.ResetPassword)

	marketingMux := http.NewServeMux()
	marketingMux.HandleFunc("/admin/contacts/import", mktHandler.AdminImportContacts)
	marketingMux.HandleFunc("/admin/contacts", mktHandler.AdminContacts)
	marketingMux.HandleFunc("/admin/contacts/", mktHandler.AdminContactByID)
	marketingMux.HandleFunc("/admin/segments", mktHandler.AdminSegments)
	marketingMux.HandleFunc("/admin/segments/", mktHandler.AdminSegmentByID)
	marketingMux.HandleFunc("/admin/campaigns", mktHandler.AdminCampaigns)
	marketingMux.HandleFunc("/admin/campaigns/", mktHandler.AdminCampaignByID)
	marketingMux.HandleFunc("/track/", mktHandler.TrackOpen)
	marketingMux.HandleFunc("/unsubscribe/", mktHandler.Unsubscribe)

	handler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter(authMux, marketingMux)))

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &routingEnv{
		srv:         srv,
		tenantStore: tenantStore,
		iamStore:    iamStore,
		iamHandler:  iamHandler,
	}
}

func createTestTenant(t *testing.T, store *tenant.Store, slug string) *tenant.Tenant {
	t.Helper()
	tn, err := store.Create(slug, slug)
	if err != nil {
		t.Fatalf("create tenant %q: %v", slug, err)
	}
	return tn
}

// --- Tests ---

func TestPathPrefix_LoginResolvesSlug(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	body := `{"email":"x@example.com","password":"wrong"}`
	resp, err := http.Post(env.srv.URL+"/t/my-tenant/auth/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("expected handler to be reached, got 404")
	}
}

func TestPathPrefix_RegisterResolvesSlug(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	body := `{"email":"new@example.com","password":"pass123","name":"New"}`
	resp, err := http.Post(env.srv.URL+"/t/my-tenant/auth/register", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("expected handler to be reached, got 404")
	}
}

func TestPathPrefix_TokenEndpoint(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Post(env.srv.URL+"/t/my-tenant/auth/token", "application/x-www-form-urlencoded",
		strings.NewReader("grant_type=authorization_code&code=bad"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("got 404 — route /t/my-tenant/auth/token not handled")
	}
}

func TestPathPrefix_WellKnownOpenIDConfiguration(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Get(env.srv.URL + "/t/my-tenant/auth/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestPathPrefix_JWKS(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Get(env.srv.URL + "/t/my-tenant/auth/jwks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestPathPrefix_UnknownTenantReturns404(t *testing.T) {
	env := newRoutingEnv(t)

	resp, err := http.Get(env.srv.URL + "/t/ghost/auth/jwks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown tenant, got %d", resp.StatusCode)
	}
}

func TestPathPrefix_TenantIDInjectedIntoContext(t *testing.T) {
	env := newRoutingEnv(t)
	tn := createTestTenant(t, env.tenantStore, "ctx-tenant")

	scopedStore := env.iamStore.ForTenant(tn.ID)
	if err := scopedStore.SeedAdmin("admin@example.com", "secret123", "Admin"); err != nil {
		t.Fatal(err)
	}

	body := `{"email":"admin@example.com","password":"secret123"}`
	resp, err := http.Post(env.srv.URL+"/t/ctx-tenant/auth/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 login, got %d: %s", resp.StatusCode, b)
	}
}

func TestPathPrefix_PathStrippedBeforeHandler(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "strip-test")

	resp, err := http.Get(env.srv.URL + "/t/strip-test/auth/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("path not stripped before handler: got %d (expected 200)", resp.StatusCode)
	}
}

func TestPathPrefix_TrackEndpoint(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Get(env.srv.URL + "/t/my-tenant/marketing/track/some-id")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for track endpoint, got %d", resp.StatusCode)
	}
}

func TestPathPrefix_UnsubscribeEndpoint(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Get(env.srv.URL + "/t/my-tenant/marketing/unsubscribe/some-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound && strings.Contains(string(b), "page not found") {
		t.Fatalf("routing miss for /t/my-tenant/marketing/unsubscribe/: %s", b)
	}
}

func TestPathPrefix_ActivateEndpoint(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	resp, err := http.Get(env.srv.URL + "/t/my-tenant/auth/activate/some-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound && strings.Contains(string(b), "page not found") {
		t.Fatalf("routing miss for /t/my-tenant/auth/activate/: %s", b)
	}
}

func TestPathPrefix_XTenantHeaderRejected(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "header-tenant")

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/users", nil)
	req.Header.Set("X-Tenant", "header-tenant")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("X-Tenant header should be rejected, got %d (want 400)", resp.StatusCode)
	}
}

func TestPathPrefix_SubdomainDoesNotResolveTenant(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "sub-tenant")

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/auth/jwks", nil)
	req.Host = "sub-tenant.example.com"

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(resp.Body)
		json.Unmarshal(b, &e)
		if e.Error == "unknown_tenant" {
			t.Fatal("subdomain still resolves tenant — subdomain logic should be removed")
		}
	}
}

func TestPathPrefix_DiscoveryContainsTenantIssuer(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "disco-test")

	resp, err := http.Get(env.srv.URL + "/t/disco-test/auth/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var doc struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		UserinfoEndpoint      string `json:"userinfo_endpoint"`
		JwksURI               string `json:"jwks_uri"`
		RevocationEndpoint    string `json:"revocation_endpoint"`
		RegistrationEndpoint  string `json:"registration_endpoint"`
	}
	json.NewDecoder(resp.Body).Decode(&doc)

	// Issuer must match the JWT `iss` claim — /t/{slug} without /auth so existing tokens stay valid.
	if !strings.HasSuffix(doc.Issuer, "/t/disco-test") {
		t.Errorf("issuer = %q, expected it to end with /t/disco-test", doc.Issuer)
	}
	// Every endpoint URL must resolve to a mounted route: /t/{slug}/auth/<endpoint>.
	cases := []struct{ field, got, suffix string }{
		{"authorization_endpoint", doc.AuthorizationEndpoint, "/t/disco-test/auth/authorize"},
		{"token_endpoint", doc.TokenEndpoint, "/t/disco-test/auth/token"},
		{"userinfo_endpoint", doc.UserinfoEndpoint, "/t/disco-test/auth/userinfo"},
		{"jwks_uri", doc.JwksURI, "/t/disco-test/auth/jwks"},
		{"revocation_endpoint", doc.RevocationEndpoint, "/t/disco-test/auth/revoke"},
		{"registration_endpoint", doc.RegistrationEndpoint, "/t/disco-test/auth/clients"},
	}
	for _, c := range cases {
		if !strings.HasSuffix(c.got, c.suffix) {
			t.Errorf("%s = %q, expected suffix %q", c.field, c.got, c.suffix)
			continue
		}
		// Verify each advertised endpoint resolves on the real server (not 404).
		// The issuer uses a non-routable hostname in tests; swap it for the httptest server.
		probeURL := env.srv.URL + c.suffix
		r, err := http.Get(probeURL)
		if err != nil {
			t.Errorf("GET %s (%s): %v", c.field, probeURL, err)
			continue
		}
		r.Body.Close()
		if r.StatusCode == http.StatusNotFound {
			t.Errorf("%s advertised %q, but %s returns 404 — discovery points at a dead URL", c.field, c.got, probeURL)
		}
	}
}

func TestPathPrefix_LegacyForgotPasswordRedirects(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "my-tenant")

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	cases := []struct{ oldPath, newPath string }{
		{"/t/my-tenant/forgot-password", "/t/my-tenant/auth/forgot-password"},
		{"/t/my-tenant/reset-password/sometoken", "/t/my-tenant/auth/reset-password/sometoken"},
	}
	for _, c := range cases {
		resp, err := client.Get(env.srv.URL + c.oldPath)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusPermanentRedirect {
			t.Errorf("%s: status = %d, want 308", c.oldPath, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != c.newPath {
			t.Errorf("%s: Location = %q, want %q", c.oldPath, loc, c.newPath)
		}
	}
}

func TestPathPrefix_ForgotPasswordEmailLinksToAuthPrefix(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "mail-test")

	tenantIAM := env.iamStore.ForTenant(lookupTenantID(t, env.tenantStore, "mail-test"))
	if _, err := tenantIAM.CreateUser("user@example.com", "password123", "Test User"); err != nil {
		t.Fatalf("create user: %v", err)
	}

	var mu sync.Mutex
	var sentBody, sentTenantID string
	env.iamHandler.Mailer = func(tenantID, to, subject, htmlBody string) error {
		mu.Lock()
		defer mu.Unlock()
		sentTenantID = tenantID
		sentBody = htmlBody
		return nil
	}

	resp, err := http.Post(
		env.srv.URL+"/t/mail-test/auth/forgot-password",
		"application/json",
		strings.NewReader(`{"email":"user@example.com"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	time.Sleep(1100 * time.Millisecond) // ForgotPassword enforces a ~1s min delay

	mu.Lock()
	defer mu.Unlock()
	if sentBody == "" {
		t.Fatal("no password reset email captured")
	}
	if !strings.Contains(sentBody, "/t/mail-test/auth/reset-password/") {
		t.Errorf("reset email does not contain /t/mail-test/auth/reset-password/; body = %q", sentBody)
	}
	wantTID := lookupTenantID(t, env.tenantStore, "mail-test")
	if sentTenantID != wantTID {
		t.Errorf("Mailer received tenantID = %q, want %q (mail-test tenant) — per-tenant SMTP routing depends on this", sentTenantID, wantTID)
	}
}

func lookupTenantID(t *testing.T, store *tenant.Store, slug string) string {
	t.Helper()
	tn, err := store.GetBySlug(slug)
	if err != nil {
		t.Fatalf("lookup tenant %q: %v", slug, err)
	}
	return tn.ID
}

func TestPathPrefix_PerTenantJWKSDifferentKeys(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "tenant-a")
	createTestTenant(t, env.tenantStore, "tenant-b")

	getJWKSModulus := func(slug string) string {
		resp, err := http.Get(env.srv.URL + "/t/" + slug + "/auth/jwks")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var jwks struct {
			Keys []map[string]interface{} `json:"keys"`
		}
		json.NewDecoder(resp.Body).Decode(&jwks)
		if len(jwks.Keys) == 0 {
			t.Fatalf("no keys for tenant %s", slug)
		}
		return jwks.Keys[0]["n"].(string)
	}

	nA := getJWKSModulus("tenant-a")
	nB := getJWKSModulus("tenant-b")

	if nA == nB {
		t.Fatal("tenant-a and tenant-b have the same JWKS public key; expected distinct per-tenant keys")
	}
}

func TestPlatformAdminCanAccessOtherTenantUsers(t *testing.T) {
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)

	platformTn, _ := tenantStore.Create("platform", "platform")
	otherTn, _ := tenantStore.Create("other-app", "Other App")

	platformIAM := iamStore.ForTenant(platformTn.ID)
	platformIAM.SeedAdmin("admin@platform.com", "adminpass123", "Platform Admin")

	otherIAM := iamStore.ForTenant(otherTn.ID)
	otherIAM.CreateUser("user@other.com", "password123", "Other User")

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug
	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	iamHandler.PlatformTenantID = platformTn.ID

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)

	handler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter(authMux, http.NewServeMux())))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	loginBody := `{"email":"admin@platform.com","password":"adminpass123"}`
	resp, err := http.Post(srv.URL+"/t/platform/auth/login", "application/json", strings.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if tok.AccessToken == "" {
		t.Fatal("platform admin login failed")
	}

	req, _ := http.NewRequest("GET", srv.URL+"/t/other-app/auth/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Errorf("platform admin accessing other tenant users: status = %d, want 200, body = %s", resp.StatusCode, b)
	}
}

// marketingTenantEnv creates two tenants with admin users and a wired server
// for marketing endpoint routing tests.
func marketingTenantEnv(t *testing.T) (srv *httptest.Server, slugA, slugB, tokenA, tokenB string) {
	t.Helper()
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	tnA, _ := tenantStore.Create("tenant-a", "Tenant A")
	tnB, _ := tenantStore.Create("tenant-b", "Tenant B")

	iamStore.ForTenant(tnA.ID).SeedAdmin("admin-a@test.com", "pass123", "Admin A")
	iamStore.ForTenant(tnB.ID).SeedAdmin("admin-b@test.com", "pass123", "Admin B")

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug
	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	mktHandler := marketing.NewHandler(mktStore, iamStore, registry)

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)

	marketingMux := http.NewServeMux()
	marketingMux.HandleFunc("/admin/contacts", mktHandler.AdminContacts)
	marketingMux.HandleFunc("/admin/segments", mktHandler.AdminSegments)
	marketingMux.HandleFunc("/admin/campaigns", mktHandler.AdminCampaigns)

	handler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter(authMux, marketingMux)))
	srv = httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	login := func(slug, email string) string {
		body := `{"email":"` + email + `","password":"pass123"}`
		resp, err := http.Post(srv.URL+"/t/"+slug+"/auth/login", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		json.NewDecoder(resp.Body).Decode(&tok)
		if tok.AccessToken == "" {
			t.Fatalf("login failed for %s on %s", email, slug)
		}
		return tok.AccessToken
	}

	tokenA = login("tenant-a", "admin-a@test.com")
	tokenB = login("tenant-b", "admin-b@test.com")
	return srv, "tenant-a", "tenant-b", tokenA, tokenB
}

func TestMarketingEndpointsTenantRouting(t *testing.T) {
	srv, slugA, slugB, tokenA, tokenB := marketingTenantEnv(t)

	createContact := func(slug, token, email string) {
		body := `{"email":"` + email + `","name":"Test"}`
		req, _ := http.NewRequest("POST", srv.URL+"/t/"+slug+"/marketing/admin/contacts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("create contact on %s: status %d, body %s", slug, resp.StatusCode, b)
		}
	}

	createContact(slugA, tokenA, "alice@a.com")
	createContact(slugA, tokenA, "bob@a.com")
	createContact(slugB, tokenB, "carol@b.com")

	listContacts := func(slug, token string) []map[string]interface{} {
		req, _ := http.NewRequest("GET", srv.URL+"/t/"+slug+"/marketing/admin/contacts", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("list contacts on %s: status %d, body %s", slug, resp.StatusCode, b)
		}
		var contacts []map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&contacts)
		return contacts
	}

	contactsA := listContacts(slugA, tokenA)
	if len(contactsA) != 2 {
		t.Errorf("tenant-a contacts: got %d, want 2", len(contactsA))
	}

	contactsB := listContacts(slugB, tokenB)
	if len(contactsB) != 1 {
		t.Errorf("tenant-b contacts: got %d, want 1", len(contactsB))
	}

	emails := map[string]bool{}
	for _, c := range contactsA {
		emails[c["email"].(string)] = true
	}
	if !emails["alice@a.com"] || !emails["bob@a.com"] {
		t.Errorf("tenant-a contacts missing expected emails: %v", emails)
	}

	if contactsB[0]["email"] != "carol@b.com" {
		t.Errorf("tenant-b contact email = %v, want carol@b.com", contactsB[0]["email"])
	}
}

func TestMarketingCrossTenantIsolation(t *testing.T) {
	srv, _, slugB, tokenA, _ := marketingTenantEnv(t)

	req, _ := http.NewRequest("GET", srv.URL+"/t/"+slugB+"/marketing/admin/contacts", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("cross-tenant access: got status %d, want 403, body: %s", resp.StatusCode, b)
	}

	body := `{"email":"evil@attacker.com","name":"Evil"}`
	req, _ = http.NewRequest("POST", srv.URL+"/t/"+slugB+"/marketing/admin/contacts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tokenA)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("cross-tenant create: got status %d, want 403, body: %s", resp.StatusCode, b)
	}
}

// --- Missing tenant rejection ---

func TestMissingTenant_Returns400(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "existing")

	resp, err := http.Get(env.srv.URL + "/auth/jwks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing tenant, got %d", resp.StatusCode)
	}
	var e struct {
		Error string `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&e)
	if e.Error != "missing_tenant" {
		t.Errorf("error = %q, want missing_tenant", e.Error)
	}
}

func TestMissingTenant_PostAlsoRejected(t *testing.T) {
	env := newRoutingEnv(t)

	body := `{"email":"x@example.com","password":"wrong"}`
	resp, err := http.Post(env.srv.URL+"/auth/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing tenant on POST, got %d", resp.StatusCode)
	}
}

// --- Tenant-token mismatch ---

func TestTenantTokenMismatch_Returns403(t *testing.T) {
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)

	tnA, _ := tenantStore.Create("tenant-a", "Tenant A")
	tnB, _ := tenantStore.Create("tenant-b", "Tenant B")

	iamStore.ForTenant(tnA.ID).SeedAdmin("admin-a@test.com", "pass123", "Admin A")
	iamStore.ForTenant(tnB.ID).SeedAdmin("admin-b@test.com", "pass123", "Admin B")

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug
	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)

	handler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter(authMux, http.NewServeMux())))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	loginBody := `{"email":"admin-a@test.com","password":"pass123"}`
	resp, err := http.Post(srv.URL+"/t/tenant-a/auth/login", "application/json", strings.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if tok.AccessToken == "" {
		t.Fatal("tenant-A admin login failed")
	}

	req, _ := http.NewRequest("GET", srv.URL+"/t/tenant-b/auth/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("tenant-token mismatch: got %d, want 403, body: %s", resp.StatusCode, b)
	}
}

func TestPlatformAdminCrossTenant_Allowed(t *testing.T) {
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)

	platformTn, _ := tenantStore.Create("platform", "Platform")
	tenantStore.Create("other", "Other")

	iamStore.ForTenant(platformTn.ID).SeedAdmin("admin@platform.com", "pass123", "Platform Admin")

	registry := iam.NewTokenRegistry(iamStore, "http://test-issuer")
	registry.SlugFor = tenantStore.GetTenantSlug
	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	iamHandler.PlatformTenantID = platformTn.ID

	authMux := http.NewServeMux()
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)

	handler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter(authMux, http.NewServeMux())))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	loginBody := `{"email":"admin@platform.com","password":"pass123"}`
	resp, err := http.Post(srv.URL+"/t/platform/auth/login", "application/json", strings.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if tok.AccessToken == "" {
		t.Fatal("platform admin login failed")
	}

	req, _ := http.NewRequest("GET", srv.URL+"/t/other/auth/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("platform admin cross-tenant: got %d, want 200, body: %s", resp.StatusCode, b)
	}
}

// --- Domain routing tests ---

func TestDomainRouting_AuthLoginReachesHandler(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "test")

	body := `{"email":"x@test.com","password":"wrong"}`
	resp, err := http.Post(env.srv.URL+"/t/test/auth/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Fatal("/t/test/auth/login should reach IAM handler, got 404")
	}
}

func TestDomainRouting_MarketingContactsReachesHandler(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "test")

	req, _ := http.NewRequest("GET", env.srv.URL+"/t/test/marketing/admin/contacts", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// 401 means the route was found but no auth token — not 404
	if resp.StatusCode == http.StatusNotFound {
		t.Fatal("/t/test/marketing/admin/contacts should reach marketing handler, got 404")
	}
}

func TestDomainRouting_AuthContactsReturns404(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "test")

	req, _ := http.NewRequest("GET", env.srv.URL+"/t/test/auth/admin/contacts", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/t/test/auth/admin/contacts should be 404 (contacts is marketing), got %d", resp.StatusCode)
	}
}

func TestDomainRouting_MarketingLoginReturns404(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "test")

	body := `{"email":"x@test.com","password":"wrong"}`
	resp, err := http.Post(env.srv.URL+"/t/test/marketing/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/t/test/marketing/login should be 404 (login is auth), got %d", resp.StatusCode)
	}
}

func TestDomainRouting_UnknownDomainReturns404(t *testing.T) {
	env := newRoutingEnv(t)
	createTestTenant(t, env.tenantStore, "test")

	resp, err := http.Get(env.srv.URL + "/t/test/unknown/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/t/test/unknown/login should be 404, got %d", resp.StatusCode)
	}
}

// --- Slug validation tests ---

func TestRouting_SlugRejectsTraversalAttempt(t *testing.T) {
	env := newRoutingEnv(t)

	resp, err := http.Get(env.srv.URL + "/t/x%2f..%2f/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("path traversal slug: got %d, want 400 or 404", resp.StatusCode)
	}
}

func TestRouting_SlugRejectsEmptySegment(t *testing.T) {
	env := newRoutingEnv(t)

	resp, err := http.Get(env.srv.URL + "/t//auth/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("empty slug: got %d, want 400 or 404", resp.StatusCode)
	}
}

func TestRouting_SlugRejectsSpecialChars(t *testing.T) {
	env := newRoutingEnv(t)

	for _, slug := range []string{"a<script>", "UPPER", "under_score", "a b", "a.b"} {
		resp, err := http.Get(env.srv.URL + "/t/" + slug + "/auth/login")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("slug %q: got %d, want 400", slug, resp.StatusCode)
		}
	}
}

func TestRouting_SlugRejectsVeryLongSlug(t *testing.T) {
	env := newRoutingEnv(t)

	longSlug := strings.Repeat("a", 100)
	resp, err := http.Get(env.srv.URL + "/t/" + longSlug + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("long slug: got %d, want 400", resp.StatusCode)
	}
}

func TestRouting_SlugAcceptsValidSlugs(t *testing.T) {
	env := newRoutingEnv(t)

	for _, slug := range []string{"demo", "my-tenant", "a", "tenant-123"} {
		createTestTenant(t, env.tenantStore, slug)
		resp, err := http.Get(env.srv.URL + "/t/" + slug + "/auth/jwks")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusBadRequest {
			t.Errorf("valid slug %q rejected", slug)
		}
	}
}
