package marketing

import (
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	_ "modernc.org/sqlite"
)

type mailTestEnv struct {
	srv      *httptest.Server
	store    *Store
	iamStore *iam.Store
}

func newMailHandlerEnv(t *testing.T) *mailTestEnv {
	t.Helper()

	db := newMailHandlerDB(t)
	iamStore := iam.NewStore(db)
	mktStore := NewStore(db)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := iam.NewTokenService(key, "http://test-issuer")
	registry := iam.NewStaticTokenRegistry(tokens)

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")
	mktHandler := NewHandler(mktStore, iamStore, registry)

	sender := NewCampaignSender(mktStore, &LogMailer{}, "http://test-issuer", 0)
	sender.StartSync()
	mktHandler.SetSender(sender)

	flowTrigger := NewFlowTriggerHandler(mktStore)
	mktHandler.SetFlowTrigger(flowTrigger)

	flowExecutor := NewFlowExecutor(mktStore, &LogMailer{}, "http://test-issuer")
	flowExecutor.StartSync()
	mktHandler.SetFlowExecutor(flowExecutor)

	mux := http.NewServeMux()
	mux.HandleFunc("/login", iamHandler.Login)
	mux.HandleFunc("/admin/mails", mktHandler.AdminMails)
	mux.HandleFunc("/admin/mails/", mktHandler.AdminMailByID)
	mux.HandleFunc("/admin/flows", mktHandler.AdminFlows)
	mux.HandleFunc("/admin/flows/", mktHandler.AdminFlowByID)

	srv := httptest.NewServer(injectTenant(mux))
	t.Cleanup(func() { srv.Close(); db.Close() })

	return &mailTestEnv{srv: srv, store: mktStore.ForTenant(harnessTenantID), iamStore: iamStore.ForTenant(harnessTenantID)}
}

func newMailHandlerDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}

	schema := `
	PRAGMA foreign_keys = ON;
	CREATE TABLE users (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, password_hash TEXT NOT NULL,
		name TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'user', created_at DATETIME NOT NULL,
		reset_token TEXT, reset_token_expires_at DATETIME, email_verified INTEGER NOT NULL DEFAULT 0, UNIQUE(tenant_id, email)
	);
	CREATE TABLE clients (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', secret_hash TEXT NOT NULL, name TEXT NOT NULL,
		redirect_uris TEXT NOT NULL, created_at DATETIME NOT NULL, public INTEGER NOT NULL DEFAULT 0, can_create_tenants INTEGER NOT NULL DEFAULT 0, can_use_admin_api INTEGER NOT NULL DEFAULT 0, post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]', api_key_scopes TEXT NOT NULL DEFAULT '[]'
	);
	CREATE TABLE auth_codes (
		code TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL, user_id TEXT NOT NULL,
		redirect_uri TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '', nonce TEXT NOT NULL DEFAULT '',
		code_challenge TEXT NOT NULL DEFAULT '', code_challenge_method TEXT NOT NULL DEFAULT '',
		expires_at DATETIME NOT NULL, used INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE refresh_tokens (
		token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL, user_id TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL, revoked INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE keys (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', private_key_pem TEXT NOT NULL, created_at DATETIME NOT NULL
	);
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
		user_id TEXT REFERENCES users(id), unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL, invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		attributes TEXT NOT NULL DEFAULT '{}',
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL, UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE campaigns (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_url TEXT NOT NULL DEFAULT '', attachment_ids TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL DEFAULT 'draft', sent_at DATETIME, created_at DATETIME NOT NULL
	);
	CREATE TABLE attachments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', s3_key TEXT NOT NULL,
		filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
		size_bytes INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, UNIQUE(tenant_id, s3_key)
	);
	CREATE TABLE campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);
	CREATE TABLE campaign_recipients (
		id TEXT PRIMARY KEY, campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id),
		status TEXT NOT NULL DEFAULT 'queued', error_message TEXT NOT NULL DEFAULT '',
		sent_at DATETIME, opened_at DATETIME, UNIQUE(campaign_id, contact_id)
	);
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	CREATE TABLE flows (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT, yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
	);
	CREATE TABLE flow_enrollments (
		id TEXT PRIMARY KEY, flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active', enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME, completed_at DATETIME,
		journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME
	);
	CREATE TABLE flow_send_log (
		id TEXT PRIMARY KEY, enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, campaign_id TEXT, mail_id TEXT, sent_at DATETIME NOT NULL
	);
	CREATE TABLE flow_webhook_log (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0, attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '', at DATETIME NOT NULL
	);
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '', PRIMARY KEY (contact_id, key)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func mailAdminToken(t *testing.T, env *mailTestEnv) string {
	t.Helper()
	if err := env.iamStore.SeedAdmin("admin@test.com", "adminpass", "Admin"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(env.srv.URL+"/login", "application/json",
		strings.NewReader(`{"email":"admin@test.com","password":"adminpass"}`))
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

func mailDoReq(t *testing.T, env *mailTestEnv, method, path, token, body string) *http.Response {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, env.srv.URL+path, bodyReader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func mailReadJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return m
}

func TestMailHandlerCRUD(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)

	// Create
	resp := mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"welcome","subject":"Welcome!","html_body":"<p>Hello</p>","from_name":"Acme","from_email":"hi@acme.com"}`)
	if resp.StatusCode != http.StatusCreated {
		body := mailReadJSON(t, resp)
		t.Fatalf("create: status %d, body %v", resp.StatusCode, body)
	}
	m := mailReadJSON(t, resp)
	mailID := m["id"].(string)
	if m["slug"] != "welcome" {
		t.Errorf("slug = %v", m["slug"])
	}

	// List
	resp = mailDoReq(t, env, "GET", "/admin/mails", token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status %d", resp.StatusCode)
	}
	var list []map[string]any
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 1 {
		t.Fatalf("list: got %d", len(list))
	}

	// Get
	resp = mailDoReq(t, env, "GET", "/admin/mails/"+mailID, token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status %d", resp.StatusCode)
	}
	m = mailReadJSON(t, resp)
	if m["slug"] != "welcome" {
		t.Errorf("get slug = %v", m["slug"])
	}

	// Update
	resp = mailDoReq(t, env, "PUT", "/admin/mails/"+mailID, token,
		`{"slug":"welcome-v2","subject":"Welcome v2!","html_body":"<p>Hello v2</p>"}`)
	if resp.StatusCode != http.StatusOK {
		body := mailReadJSON(t, resp)
		t.Fatalf("update: status %d, body %v", resp.StatusCode, body)
	}
	m = mailReadJSON(t, resp)
	if m["slug"] != "welcome-v2" {
		t.Errorf("updated slug = %v", m["slug"])
	}

	// Delete
	resp = mailDoReq(t, env, "DELETE", "/admin/mails/"+mailID, token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status %d", resp.StatusCode)
	}

	// Verify deleted
	resp = mailDoReq(t, env, "GET", "/admin/mails", token, "")
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 0 {
		t.Errorf("after delete: got %d", len(list))
	}
}

func TestMailHandlerInvalidSlugFormat(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)

	tests := []struct {
		slug string
	}{
		{"Invalid Subject"},
		{"UPPERCASE"},
		{"with spaces"},
		{"with_underscores"},
		{"-leading-dash"},
		{"trailing-dash-"},
		{"double--dash"},
		{""},
	}

	for _, tt := range tests {
		resp := mailDoReq(t, env, "POST", "/admin/mails", token,
			`{"slug":"`+tt.slug+`","subject":"Test","html_body":"<p>Test</p>"}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("slug %q: status %d, want 400", tt.slug, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestMailHandlerSlugTooLong(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)

	longSlug := strings.Repeat("a", 65)
	resp := mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"`+longSlug+`","subject":"Test","html_body":"<p>Test</p>"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("long slug: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestMailHandlerSlugCollision409(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)

	resp := mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"unique-mail","subject":"First","html_body":"<p>1</p>"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first create: status %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"unique-mail","subject":"Second","html_body":"<p>2</p>"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("duplicate slug: status %d, want 409", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestMailDeleteProtection409(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)

	// Create mail
	resp := mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"protected-mail","subject":"Protected","html_body":"<p>Body</p>"}`)
	m := mailReadJSON(t, resp)
	mailID := m["id"].(string)

	// Create flow referencing the mail slug
	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: protected-mail\n  - stop\n"
	resp = mailDoReq(t, env, "POST", "/admin/flows", token,
		`{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	fm := mailReadJSON(t, resp)
	flowID := fm["id"].(string)

	// Activate flow
	resp = mailDoReq(t, env, "POST", "/admin/flows/"+flowID+"/activate", token, "")
	resp.Body.Close()

	// Try to delete mail → 409
	resp = mailDoReq(t, env, "DELETE", "/admin/mails/"+mailID, token, "")
	if resp.StatusCode != http.StatusConflict {
		body := mailReadJSON(t, resp)
		t.Fatalf("delete protected mail: status %d, want 409, body %v", resp.StatusCode, body)
	}
	body := mailReadJSON(t, resp)
	if body["error"] != "conflict" || body["error_description"] != "mail referenced by active flows" {
		t.Errorf("error = %v", body["error"])
	}
}
