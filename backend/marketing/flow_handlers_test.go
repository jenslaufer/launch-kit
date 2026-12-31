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

type flowTestEnv struct {
	srv      *httptest.Server
	store    *Store
	iamStore *iam.Store
}

func newFlowHandlerEnv(t *testing.T) *flowTestEnv {
	t.Helper()

	db := newFlowHandlerDB(t)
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
	mux.HandleFunc("/admin/contacts", mktHandler.AdminContacts)
	mux.HandleFunc("/admin/contacts/", mktHandler.AdminContactByID)
	mux.HandleFunc("/admin/segments", mktHandler.AdminSegments)
	mux.HandleFunc("/admin/segments/", mktHandler.AdminSegmentByID)
	mux.HandleFunc("/admin/campaigns", mktHandler.AdminCampaigns)
	mux.HandleFunc("/admin/campaigns/", mktHandler.AdminCampaignByID)
	mux.HandleFunc("/admin/mails", mktHandler.AdminMails)
	mux.HandleFunc("/admin/mails/", mktHandler.AdminMailByID)
	mux.HandleFunc("/admin/flows", mktHandler.AdminFlows)
	mux.HandleFunc("/admin/flows/", mktHandler.AdminFlowByID)
	mux.HandleFunc("/events", mktHandler.EventTrigger)
	mux.HandleFunc("/admin/contacts/import", mktHandler.AdminImportContacts)
	mux.HandleFunc("/admin/attachments", mktHandler.AdminAttachments)
	mux.HandleFunc("/admin/attachments/", mktHandler.AdminAttachmentByID)
	mux.HandleFunc("/admin/notifications", mktHandler.AdminNotifications)

	srv := httptest.NewServer(injectTenant(mux))
	t.Cleanup(func() { srv.Close(); db.Close() })

	return &flowTestEnv{srv: srv, store: mktStore.ForTenant(harnessTenantID), iamStore: iamStore.ForTenant(harnessTenantID)}
}

func newFlowHandlerDB(t *testing.T) *sql.DB {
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
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		mail_id TEXT, mail_snapshot TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		sent_at DATETIME, created_at DATETIME NOT NULL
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
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func flowAdminToken(t *testing.T, env *flowTestEnv) string {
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

func flowDoReq(t *testing.T, env *flowTestEnv, method, path, token, body string) *http.Response {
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

func flowReadJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return m
}

func TestFlowHandlerCRUD(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	// Create mails referenced by flows
	flowDoReq(t, env, "POST", "/admin/mails", token, `{"slug":"welcome-email","subject":"Welcome","html_body":"<p>W</p>"}`).Body.Close()
	flowDoReq(t, env, "POST", "/admin/mails", token, `{"slug":"updated-email","subject":"Updated","html_body":"<p>U</p>"}`).Body.Close()

	yamlDef := "flow: welcome\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"

	// Create
	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`","description":"Test flow"}`)
	if resp.StatusCode != http.StatusCreated {
		body := flowReadJSON(t, resp)
		t.Fatalf("create: status %d, body %v", resp.StatusCode, body)
	}
	m := flowReadJSON(t, resp)
	flowID := m["id"].(string)
	if m["name"] != "welcome" {
		t.Errorf("name = %v", m["name"])
	}
	if m["status"] != "draft" {
		t.Errorf("status = %v", m["status"])
	}

	// List
	resp = flowDoReq(t, env, "GET", "/admin/flows", token, "")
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
	resp = flowDoReq(t, env, "GET", "/admin/flows/"+flowID, token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status %d", resp.StatusCode)
	}
	detail := flowReadJSON(t, resp)
	flow := detail["flow"].(map[string]any)
	if flow["name"] != "welcome" {
		t.Errorf("get name = %v", flow["name"])
	}

	// Update
	newYaml := "flow: welcome-v2\ntrigger: event(signup)\nsteps:\n  - send: updated-email\n  - stop\n"
	resp = flowDoReq(t, env, "PUT", "/admin/flows/"+flowID, token, `{"yaml_definition":"`+jsonEscape(newYaml)+`"}`)
	if resp.StatusCode != http.StatusOK {
		body := flowReadJSON(t, resp)
		t.Fatalf("update: status %d, body %v", resp.StatusCode, body)
	}
	m = flowReadJSON(t, resp)
	if m["name"] != "welcome-v2" {
		t.Errorf("updated name = %v", m["name"])
	}

	// Delete
	resp = flowDoReq(t, env, "DELETE", "/admin/flows/"+flowID, token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status %d", resp.StatusCode)
	}

	// Verify deleted
	resp = flowDoReq(t, env, "GET", "/admin/flows", token, "")
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 0 {
		t.Errorf("after delete: got %d", len(list))
	}
}

func TestFlowHandlerActivatePause(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - stop\n"
	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	m := flowReadJSON(t, resp)
	flowID := m["id"].(string)

	// Activate
	resp = flowDoReq(t, env, "POST", "/admin/flows/"+flowID+"/activate", token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate: status %d", resp.StatusCode)
	}
	m = flowReadJSON(t, resp)
	if m["status"] != "active" {
		t.Errorf("activate status = %v", m["status"])
	}

	// Cannot delete active flow
	resp = flowDoReq(t, env, "DELETE", "/admin/flows/"+flowID, token, "")
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("delete active: status %d, want 409", resp.StatusCode)
	}
	resp.Body.Close()

	// Pause
	resp = flowDoReq(t, env, "POST", "/admin/flows/"+flowID+"/pause", token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pause: status %d", resp.StatusCode)
	}
	m = flowReadJSON(t, resp)
	if m["status"] != "paused" {
		t.Errorf("pause status = %v", m["status"])
	}
}

func TestFlowHandlerInvalidYAML(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"not valid yaml [["}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid yaml: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestFlowHandlerEnrollments(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - stop\n"
	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	m := flowReadJSON(t, resp)
	flowID := m["id"].(string)

	// Get enrollments (should be empty)
	resp = flowDoReq(t, env, "GET", "/admin/flows/"+flowID+"/enrollments", token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enrollments: status %d", resp.StatusCode)
	}
	var enrollments []map[string]any
	json.NewDecoder(resp.Body).Decode(&enrollments)
	resp.Body.Close()
	if len(enrollments) != 0 {
		t.Errorf("enrollments: got %d, want 0", len(enrollments))
	}
}

func TestFlowHandlerMissingYAML(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"description":"no yaml"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing yaml: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestFlowEventTrigger(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	// Create contact
	resp := flowDoReq(t, env, "POST", "/admin/contacts", token, `{"email":"test@example.com","name":"Test"}`)
	cm := flowReadJSON(t, resp)
	contactID := cm["id"].(string)

	// Event trigger with valid contact
	resp = flowDoReq(t, env, "POST", "/events", token, `{"contact_id":"`+contactID+`","event":"signup"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event trigger: status %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Event trigger with invalid contact
	resp = flowDoReq(t, env, "POST", "/events", token, `{"contact_id":"nonexistent","event":"signup"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid contact: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// Event trigger with missing fields
	resp = flowDoReq(t, env, "POST", "/events", token, `{"contact_id":""}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing fields: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestEventTriggerUnauthenticated(t *testing.T) {
	env := newFlowHandlerEnv(t)

	// POST /events without token must return 401
	resp := flowDoReq(t, env, "POST", "/events", "", `{"contact_id":"abc","event":"signup"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated event trigger: status %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestEventTriggerAuthenticated(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	// Create contact
	resp := flowDoReq(t, env, "POST", "/admin/contacts", token, `{"email":"auth@example.com","name":"Auth"}`)
	cm := flowReadJSON(t, resp)
	contactID := cm["id"].(string)

	// Authenticated POST /events must succeed
	resp = flowDoReq(t, env, "POST", "/events", token, `{"contact_id":"`+contactID+`","event":"signup"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated event trigger: status %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestFlowHandlerUnknownMailSlug(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: nonexistent-mail\n  - stop\n"
	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	if resp.StatusCode != http.StatusBadRequest {
		body := flowReadJSON(t, resp)
		t.Fatalf("unknown slug create: status %d, want 400, body %v", resp.StatusCode, body)
	}
	body := flowReadJSON(t, resp)
	if body["error"] != "invalid_request" || body["error_description"] != "unknown mail slugs" {
		t.Errorf("error = %v", body["error"])
	}
	slugs := body["slugs"].([]any)
	if len(slugs) != 1 || slugs[0] != "nonexistent-mail" {
		t.Errorf("slugs = %v", slugs)
	}
}

func TestFlowHandlerActivateUnknownMailSlug(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	// Create a mail, create a flow referencing it, then delete the mail, then try to activate
	resp := flowDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"temp-mail","subject":"Temp","html_body":"<p>T</p>"}`)
	resp.Body.Close()

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: temp-mail\n  - stop\n"
	resp = flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	fm := flowReadJSON(t, resp)
	flowID := fm["id"].(string)

	// Delete the mail
	resp = flowDoReq(t, env, "GET", "/admin/mails", token, "")
	var mails []map[string]any
	json.NewDecoder(resp.Body).Decode(&mails)
	resp.Body.Close()
	mailID := mails[0]["id"].(string)
	resp = flowDoReq(t, env, "DELETE", "/admin/mails/"+mailID, token, "")
	resp.Body.Close()

	// Try to activate → 400 because mail no longer exists
	resp = flowDoReq(t, env, "POST", "/admin/flows/"+flowID+"/activate", token, "")
	if resp.StatusCode != http.StatusBadRequest {
		body := flowReadJSON(t, resp)
		t.Fatalf("activate with deleted mail: status %d, want 400, body %v", resp.StatusCode, body)
	}
	body := flowReadJSON(t, resp)
	if body["error"] != "invalid_request" || body["error_description"] != "unknown mail slugs" {
		t.Errorf("error = %v", body["error"])
	}
}

// jsonEscape escapes a string for embedding in JSON.
func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
