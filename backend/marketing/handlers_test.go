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
	"time"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenantctx"
	_ "modernc.org/sqlite"
)

// harnessTenantID is the tenant every marketing handler test server operates
// under. Production always routes through tenant.Middleware, which sets a
// non-empty tenant on each request; the bare test mux must do the same so admin
// tokens minted by /login carry a real `tid` (CheckAdmin fails closed on an
// empty tid — see #261).
const harnessTenantID = "default"

// injectTenant mimics tenant.Middleware for the test mux: every request is
// scoped to harnessTenantID so handlers mint and validate tokens with a
// non-empty tid. Shared across all marketing handler test envs.
func injectTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(tenantctx.WithID(r.Context(), harnessTenantID)))
	})
}

// testHandlerEnv bundles everything needed for handler tests.
type testHandlerEnv struct {
	srv        *httptest.Server
	store      *Store
	iamStore   *iam.Store
	tokens     *iam.TokenService
	mktHandler *Handler
	mux        *http.ServeMux
}

func newHandlerEnv(t *testing.T) *testHandlerEnv {
	t.Helper()

	db := newTestHandlerDB(t)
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

	mux := http.NewServeMux()
	// IAM routes needed for login
	mux.HandleFunc("/login", iamHandler.Login)
	// Marketing routes
	mux.HandleFunc("/admin/contacts/import", mktHandler.AdminImportContacts)
	mux.HandleFunc("/admin/contacts", mktHandler.AdminContacts)
	mux.HandleFunc("/admin/contacts/", mktHandler.AdminContactByID)
	mux.HandleFunc("/admin/segments", mktHandler.AdminSegments)
	mux.HandleFunc("/admin/segments/", mktHandler.AdminSegmentByID)
	mux.HandleFunc("/admin/mails", mktHandler.AdminMails)
	mux.HandleFunc("/admin/mails/", mktHandler.AdminMailByID)
	mux.HandleFunc("/admin/campaigns", mktHandler.AdminCampaigns)
	mux.HandleFunc("/admin/campaigns/", mktHandler.AdminCampaignByID)
	mux.HandleFunc("/admin/attachments", mktHandler.AdminAttachments)
	mux.HandleFunc("/admin/attachments/", mktHandler.AdminAttachmentByID)
	mux.HandleFunc("/track/", mktHandler.TrackOpen)
	mux.HandleFunc("/unsubscribe/", mktHandler.Unsubscribe)

	srv := httptest.NewServer(injectTenant(mux))
	t.Cleanup(func() { srv.Close(); db.Close() })

	// Scope the directly-exposed stores to the harness tenant so test-side data
	// setup lands in the same tenant the admin API reads/writes under.
	return &testHandlerEnv{srv: srv, store: mktStore.ForTenant(harnessTenantID), iamStore: iamStore.ForTenant(harnessTenantID), tokens: tokens, mktHandler: mktHandler, mux: mux}
}

func newTestHandlerDB(t *testing.T) *sql.DB {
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
		reset_token TEXT, reset_token_expires_at DATETIME, email_verified INTEGER NOT NULL DEFAULT 0,
		UNIQUE(tenant_id, email)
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
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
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
		size_bytes INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, s3_key)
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
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '', PRIMARY KEY (contact_id, key)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(LeadConfirmationsSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

func adminToken(t *testing.T, env *testHandlerEnv) string {
	t.Helper()
	if err := env.iamStore.SeedAdmin("admin@test.com", "adminpass", "Admin"); err != nil {
		t.Fatal(err)
	}
	body := `{"email":"admin@test.com","password":"adminpass"}`
	resp, err := http.Post(env.srv.URL+"/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login failed: %d %s", resp.StatusCode, b)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	return tok.AccessToken
}

func doReq(t *testing.T, env *testHandlerEnv, method, path, token, body string) *http.Response {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, env.srv.URL+path, bodyReader)
	if err != nil {
		t.Fatal(err)
	}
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

func readJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return m
}

func readJSONArray(t *testing.T, resp *http.Response) []any {
	t.Helper()
	defer resp.Body.Close()
	var a []any
	json.NewDecoder(resp.Body).Decode(&a)
	return a
}

// --- Contact Handler Tests ---

func TestAdminContactsUnauthorized(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/admin/contacts", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestAdminContactsCRUD(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create contact
	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"test@example.com","name":"Test"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create: status = %d, body = %s", resp.StatusCode, b)
	}
	created := readJSON(t, resp)
	id := created["id"].(string)
	if created["email"] != "test@example.com" {
		t.Errorf("email = %v", created["email"])
	}
	if created["invite_token"] == nil || created["invite_token"] == "" {
		t.Error("invite_token should be returned on create")
	}

	// List contacts
	resp = doReq(t, env, "GET", "/admin/contacts", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status = %d", resp.StatusCode)
	}
	contacts := readJSONArray(t, resp)
	if len(contacts) != 1 {
		t.Errorf("got %d contacts, want 1", len(contacts))
	}

	// Get by ID
	resp = doReq(t, env, "GET", "/admin/contacts/"+id, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d", resp.StatusCode)
	}
	got := readJSON(t, resp)
	if got["email"] != "test@example.com" {
		t.Errorf("email = %v", got["email"])
	}

	// Delete
	resp = doReq(t, env, "DELETE", "/admin/contacts/"+id, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status = %d", resp.StatusCode)
	}
	readJSON(t, resp)

	// Verify deleted
	resp = doReq(t, env, "GET", "/admin/contacts/"+id, tok, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("after delete: status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminCreateContactDuplicate(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"dup@example.com","name":"Dup"}`).Body.Close()

	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"dup@example.com","name":"Dup2"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
}

func TestAdminCreateContactInvalidEmail(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"not-an-email","name":"Bad"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestAdminCreateContactInvalidJSON(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/contacts", tok, `{bad json}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// --- Contact Update Tests ---

func TestUpdateContact(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create contact
	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"upd@example.com","name":"Original"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	// Update
	resp = doReq(t, env, "PUT", "/admin/contacts/"+id, tok,
		`{"name":"Updated","email":"new@example.com"}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("update: status = %d, body = %s", resp.StatusCode, b)
	}
	updated := readJSON(t, resp)
	if updated["name"] != "Updated" {
		t.Errorf("name = %v, want Updated", updated["name"])
	}
	if updated["email"] != "new@example.com" {
		t.Errorf("email = %v, want new@example.com", updated["email"])
	}

	// GET to verify persistence
	resp = doReq(t, env, "GET", "/admin/contacts/"+id, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d", resp.StatusCode)
	}
	got := readJSON(t, resp)
	if got["name"] != "Updated" {
		t.Errorf("after get: name = %v", got["name"])
	}
	if got["email"] != "new@example.com" {
		t.Errorf("after get: email = %v", got["email"])
	}
}

func TestUpdateContactNotFound(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "PUT", "/admin/contacts/00000000-0000-0000-0000-000000000000", tok,
		`{"name":"X","email":"x@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestUpdateContactDuplicateEmail(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create two contacts
	doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"a@example.com","name":"A"}`).Body.Close()
	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"b@example.com","name":"B"}`)
	created := readJSON(t, resp)
	idB := created["id"].(string)

	// Try to update B's email to A's email
	resp = doReq(t, env, "PUT", "/admin/contacts/"+idB, tok,
		`{"name":"B","email":"a@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
}

func TestUpdateContactRequiresAdmin(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"auth@example.com","name":"Auth"}`)
	created := readJSON(t, resp)
	id := created["id"].(string)

	// Without token
	resp = doReq(t, env, "PUT", "/admin/contacts/"+id, "",
		`{"name":"Hacked","email":"hack@example.com"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: status = %d, want 401", resp.StatusCode)
	}
}

// --- Import Handler Tests ---

func TestAdminImportContacts(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/contacts/import", tok,
		`[{"email":"imp1@example.com","name":"Imp1"},{"email":"imp2@example.com","name":"Imp2"}]`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("import: status = %d, body = %s", resp.StatusCode, b)
	}
	result := readJSON(t, resp)
	if result["imported"] != float64(2) {
		t.Errorf("imported = %v, want 2", result["imported"])
	}
}

func TestAdminImportContacts_TriggerFlowsOptIn(t *testing.T) {
	env := newLeadCaptureEnv(t)
	tok := adminToken(t, env.testHandlerEnv)

	now := time.Now()
	flowID := "f-import"
	if _, err := env.store.db.Exec(
		`INSERT INTO flows(id, tenant_id, name, description, trigger_event, yaml_definition, status, created_at, updated_at) VALUES(?, ?, 'welcome', '', ?, 'flow: welcome\n', 'active', ?, ?)`,
		flowID, harnessTenantID, "segment_added:"+env.segName, now, now,
	); err != nil {
		t.Fatal(err)
	}

	// Default import (no trigger_flows): assigns the segment but fires no flow.
	doReq(t, env.testHandlerEnv, "POST", "/admin/contacts/import", tok,
		`{"contacts":[{"email":"noflow@example.com"}],"segment_ids":["`+env.segID+`"]}`).Body.Close()
	c1, err := env.store.GetContactByEmail("noflow@example.com")
	if err != nil {
		t.Fatalf("noflow contact not created: %v", err)
	}
	if en, _ := env.store.GetEnrollmentsByContact(c1.ID); len(en) != 0 {
		t.Errorf("default import must not enroll; got %d", len(en))
	}

	// trigger_flows:true fires segment_added and enrolls the contact.
	doReq(t, env.testHandlerEnv, "POST", "/admin/contacts/import", tok,
		`{"contacts":[{"email":"withflow@example.com"}],"segment_ids":["`+env.segID+`"],"trigger_flows":true}`).Body.Close()
	c2, err := env.store.GetContactByEmail("withflow@example.com")
	if err != nil {
		t.Fatalf("withflow contact not created: %v", err)
	}
	en, _ := env.store.GetEnrollmentsByContact(c2.ID)
	if len(en) != 1 || en[0].FlowID != flowID {
		t.Errorf("trigger_flows import should enroll in %q; got %+v", flowID, en)
	}
}

func TestAdminImportContactsUnauthorized(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "POST", "/admin/contacts/import", "", `[]`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

// --- Segment Handler Tests ---

func TestAdminSegmentsCRUD(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create
	resp := doReq(t, env, "POST", "/admin/segments", tok,
		`{"name":"Newsletter","description":"Monthly updates"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create: status = %d, body = %s", resp.StatusCode, b)
	}
	created := readJSON(t, resp)
	segID := created["id"].(string)

	// List
	resp = doReq(t, env, "GET", "/admin/segments", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status = %d", resp.StatusCode)
	}
	segs := readJSONArray(t, resp)
	if len(segs) != 1 {
		t.Errorf("got %d segments, want 1", len(segs))
	}

	// Get by ID
	resp = doReq(t, env, "GET", "/admin/segments/"+segID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d", resp.StatusCode)
	}
	readJSON(t, resp)

	// Update
	resp = doReq(t, env, "PUT", "/admin/segments/"+segID, tok,
		`{"name":"Updated","description":"New desc"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: status = %d", resp.StatusCode)
	}
	updated := readJSON(t, resp)
	if updated["name"] != "Updated" {
		t.Errorf("name = %v, want Updated", updated["name"])
	}

	// Delete
	resp = doReq(t, env, "DELETE", "/admin/segments/"+segID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminSegmentCreateNoName(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/segments", tok, `{"description":"no name"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestAdminSegmentContactManagement(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create segment and contact
	resp := doReq(t, env, "POST", "/admin/segments", tok, `{"name":"VIP"}`)
	seg := readJSON(t, resp)
	segID := seg["id"].(string)

	resp = doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"vip@example.com","name":"VIP User"}`)
	contact := readJSON(t, resp)
	contactID := contact["id"].(string)

	// Add contact to segment
	resp = doReq(t, env, "POST", "/admin/segments/"+segID+"/contacts", tok,
		`{"contact_id":"`+contactID+`"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("add: status = %d, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	// Get segment with contacts
	resp = doReq(t, env, "GET", "/admin/segments/"+segID, tok, "")
	detail := readJSON(t, resp)
	contacts := detail["contacts"].([]any)
	if len(contacts) != 1 {
		t.Errorf("got %d contacts in segment, want 1", len(contacts))
	}

	// Remove contact from segment
	resp = doReq(t, env, "DELETE", "/admin/segments/"+segID+"/contacts/"+contactID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove: status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminSegmentAddContactNoID(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/segments", tok, `{"name":"S"}`)
	seg := readJSON(t, resp)
	segID := seg["id"].(string)

	resp = doReq(t, env, "POST", "/admin/segments/"+segID+"/contacts", tok, `{}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// --- Campaign Handler Tests ---

func TestAdminCampaignsCRUD(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create mail first
	resp := doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"welcome","subject":"Welcome","html_body":"<h1>Hi</h1>","from_name":"Test","from_email":"test@example.com"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create mail: status = %d, body = %s", resp.StatusCode, b)
	}
	mailData := readJSON(t, resp)
	mailID := mailData["id"].(string)

	// Create campaign referencing mail
	resp = doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"mail_id":"`+mailID+`"}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create: status = %d, body = %s", resp.StatusCode, b)
	}
	created := readJSON(t, resp)
	campID := created["id"].(string)
	if created["status"] != "draft" {
		t.Errorf("status = %v, want draft", created["status"])
	}

	// List
	resp = doReq(t, env, "GET", "/admin/campaigns", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status = %d", resp.StatusCode)
	}
	camps := readJSONArray(t, resp)
	if len(camps) != 1 {
		t.Errorf("got %d campaigns, want 1", len(camps))
	}

	// Get by ID
	resp = doReq(t, env, "GET", "/admin/campaigns/"+campID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d", resp.StatusCode)
	}
	detail := readJSON(t, resp)
	campaign := detail["campaign"].(map[string]any)
	if campaign["mail_id"] != mailID {
		t.Errorf("mail_id = %v, want %s", campaign["mail_id"], mailID)
	}

	// Update (only segment_ids)
	resp = doReq(t, env, "PUT", "/admin/campaigns/"+campID, tok,
		`{"segment_ids":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: status = %d", resp.StatusCode)
	}
	updated := readJSON(t, resp)
	if updated["mail_id"] != mailID {
		t.Errorf("mail_id after update = %v, want %s", updated["mail_id"], mailID)
	}

	// Delete
	resp = doReq(t, env, "DELETE", "/admin/campaigns/"+campID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminCampaignCreateNoMailID(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"segment_ids":[]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestAdminCampaignSend(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create segment, contact, mail, campaign
	resp := doReq(t, env, "POST", "/admin/segments", tok, `{"name":"Send"}`)
	seg := readJSON(t, resp)
	segID := seg["id"].(string)

	resp = doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"send@example.com","name":"Send"}`)
	contact := readJSON(t, resp)
	contactID := contact["id"].(string)

	doReq(t, env, "POST", "/admin/segments/"+segID+"/contacts", tok,
		`{"contact_id":"`+contactID+`"}`).Body.Close()

	resp = doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"test-send","subject":"Test","html_body":"<p>Hi {{.Name}}</p>","from_name":"N","from_email":"n@example.com"}`)
	mailData := readJSON(t, resp)
	mailID := mailData["id"].(string)

	resp = doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"mail_id":"`+mailID+`","segment_ids":["`+segID+`"]}`)
	camp := readJSON(t, resp)
	campID := camp["id"].(string)

	// Send
	resp = doReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, "")
	if resp.StatusCode != http.StatusAccepted {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("send: status = %d, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	// Check stats
	resp = doReq(t, env, "GET", "/admin/campaigns/"+campID+"/stats", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats: status = %d", resp.StatusCode)
	}
	stats := readJSON(t, resp)
	if stats["sent"] != float64(1) {
		t.Errorf("sent = %v, want 1", stats["sent"])
	}
}

func TestAdminCampaignSendNonDraft(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"send-nondraft","subject":"S","html_body":"<p>x</p>"}`)
	mailData := readJSON(t, resp)
	mailID := mailData["id"].(string)

	resp = doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"mail_id":"`+mailID+`"}`)
	camp := readJSON(t, resp)
	campID := camp["id"].(string)

	// Send it once
	doReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, "").Body.Close()

	// Try to send again
	resp = doReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
}

func TestAdminCampaignDeleteNonDraft(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"delete-nondraft","subject":"S","html_body":"<p>x</p>"}`)
	mailData := readJSON(t, resp)
	mailID := mailData["id"].(string)

	resp = doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"mail_id":"`+mailID+`"}`)
	camp := readJSON(t, resp)
	campID := camp["id"].(string)

	doReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, "").Body.Close()

	resp = doReq(t, env, "DELETE", "/admin/campaigns/"+campID, tok, "")
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("should not be able to delete non-draft campaign")
	}
}

func TestAdminCampaignUpdateNonDraft(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"update-nondraft","subject":"S","html_body":"<p>x</p>"}`)
	mailData := readJSON(t, resp)
	mailID := mailData["id"].(string)

	resp = doReq(t, env, "POST", "/admin/campaigns", tok,
		`{"mail_id":"`+mailID+`"}`)
	camp := readJSON(t, resp)
	campID := camp["id"].(string)

	doReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, "").Body.Close()

	resp = doReq(t, env, "PUT", "/admin/campaigns/"+campID, tok,
		`{"segment_ids":[]}`)
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("should not be able to update non-draft campaign")
	}
}

// --- Public Endpoint Tests ---

func TestTrackOpenReturnsGIF(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/track/some-id", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "image/gif" {
		t.Errorf("content-type = %q, want image/gif", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) == 0 {
		t.Error("empty body")
	}
}

func TestUnsubscribeGetInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/unsubscribe/bad-token", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestUnsubscribeFlow(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create contact
	resp := doReq(t, env, "POST", "/admin/contacts", tok,
		`{"email":"unsub@example.com","name":"Unsub"}`)
	readJSON(t, resp)

	// Get the unsubscribe token from the store
	contact, err := env.store.GetContactByEmail("unsub@example.com")
	if err != nil {
		t.Fatal(err)
	}

	// GET unsubscribe page
	resp = doReq(t, env, "GET", "/unsubscribe/"+contact.UnsubscribeToken, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get unsub page: status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "unsub@example.com") {
		t.Error("unsubscribe page should show email")
	}

	// POST unsubscribe
	resp = doReq(t, env, "POST", "/unsubscribe/"+contact.UnsubscribeToken, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post unsub: status = %d", resp.StatusCode)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "<h1>Abbestellt</h1>") {
		t.Error("confirmation page should confirm unsubscription")
	}

	// Verify contact is unsubscribed
	contact, _ = env.store.GetContactByEmail("unsub@example.com")
	if !contact.Unsubscribed {
		t.Error("contact should be unsubscribed")
	}
}

func TestUnsubscribePostInvalidToken(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "POST", "/unsubscribe/invalid", "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

// --- Method Not Allowed Tests ---

func TestContactsMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "PUT", "/admin/contacts", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
}

func TestImportMethodNotAllowed(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "GET", "/admin/contacts/import", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
}

// --- Attachment Handler Tests ---

func TestAdminAttachmentsCRUD(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create
	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"tenants/default/docs/guide.pdf","filename":"guide.pdf","content_type":"application/pdf","size_bytes":2048}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create: status = %d, body = %s", resp.StatusCode, b)
	}
	created := readJSON(t, resp)
	attID := created["id"].(string)
	if created["s3_key"] != "tenants/default/docs/guide.pdf" {
		t.Errorf("s3_key = %v, want tenants/default/docs/guide.pdf", created["s3_key"])
	}
	if created["filename"] != "guide.pdf" {
		t.Errorf("filename = %v, want guide.pdf", created["filename"])
	}

	// List
	resp = doReq(t, env, "GET", "/admin/attachments", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status = %d", resp.StatusCode)
	}
	atts := readJSONArray(t, resp)
	if len(atts) != 1 {
		t.Errorf("got %d attachments, want 1", len(atts))
	}

	// Delete
	resp = doReq(t, env, "DELETE", "/admin/attachments/"+attID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Verify deleted
	resp = doReq(t, env, "GET", "/admin/attachments", tok, "")
	atts = readJSONArray(t, resp)
	if len(atts) != 0 {
		t.Errorf("got %d attachments after delete, want 0", len(atts))
	}
}

func TestAdminAttachmentCreateMissingFields(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Missing s3_key
	resp := doReq(t, env, "POST", "/admin/attachments", tok, `{"filename":"a.pdf"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing s3_key: status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// Missing filename
	resp = doReq(t, env, "POST", "/admin/attachments", tok, `{"s3_key":"a.pdf"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing filename: status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminAttachmentDeleteNotFound(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "DELETE", "/admin/attachments/00000000-0000-0000-0000-000000000000", tok, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAdminAttachmentDeleteInvalidUUID(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	for _, id := range []string{"not-a-uuid", "abc123", "'; DROP TABLE attachments;--"} {
		resp := doReq(t, env, "DELETE", "/admin/attachments/"+id, tok, "")
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("DELETE %q: status = %d, want 400", id, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestAdminAttachmentDeleteValidUUID(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	// Create attachment, then delete with its valid UUID
	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"tenants/default/test/file.pdf","filename":"file.pdf","content_type":"application/pdf","size_bytes":100}`)
	created := readJSON(t, resp)
	attID := created["id"].(string)

	resp = doReq(t, env, "DELETE", "/admin/attachments/"+attID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("DELETE valid UUID: status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

// ---------------------------------------------------------------------------
// Public lead-capture (POST /public/lead-capture) — anonymous form intake
// ---------------------------------------------------------------------------

// leadCaptureEnv wires the handler with a flowTrigger so we can verify (via
// enrollment side-effects) that segment.added triggers fire end-to-end.
type leadCaptureEnv struct {
	*testHandlerEnv
	trigger *FlowTriggerHandler
	segID   string
	segName string
}

func newLeadCaptureEnv(t *testing.T) *leadCaptureEnv {
	t.Helper()
	env := newHandlerEnv(t)

	// Add flow tables — newTestHandlerDB doesn't create them.
	flowSchema := `
	CREATE TABLE flows (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
		trigger_event TEXT NOT NULL DEFAULT '', trigger_segment_id TEXT,
		yaml_definition TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, name)
	);
	CREATE TABLE flow_enrollments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		flow_id TEXT NOT NULL, contact_id TEXT NOT NULL,
		current_step INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active',
		next_run_at DATETIME, journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME,
		enrolled_at DATETIME NOT NULL, completed_at DATETIME
	);
	CREATE TABLE flow_send_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL, step_index INTEGER NOT NULL,
		mail_slug TEXT, mail_id TEXT, sent_at DATETIME NOT NULL
	);`
	if _, err := env.store.db.Exec(flowSchema); err != nil {
		t.Fatal(err)
	}

	// Create a segment that lead-capture targets.
	seg, err := env.store.CreateSegment("leads", "PDF download leads")
	if err != nil {
		t.Fatal(err)
	}

	// Wire flowTrigger so we can assert enrollments later.
	trigger := NewFlowTriggerHandler(env.store)
	env.mktHandler.SetFlowTrigger(trigger)

	// Register the public route on the test mux.
	env.mux.HandleFunc("/public/lead-capture", env.mktHandler.PublicLeadCapture)

	return &leadCaptureEnv{testHandlerEnv: env, trigger: trigger, segID: seg.ID, segName: seg.Name}
}

// post submits a public lead-capture POST with no auth (mimics a browser form).
func (e *leadCaptureEnv) post(t *testing.T, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(e.srv.URL+"/public/lead-capture", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestPublicLeadCapture_HappyPathCreatesContactAndAssignsSegment is the
// canonical lead-magnet flow: a new visitor's email lands on a segment.
func TestPublicLeadCapture_HappyPathCreatesContactAndAssignsSegment(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"alice@example.com","name":"Alice","segment":"leads"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body = %s", resp.StatusCode, b)
	}
	c, err := env.store.GetContactByEmail("alice@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	if c.Name != "Alice" {
		t.Errorf("name = %q, want Alice", c.Name)
	}
	if c.ConsentSource != "lead_capture" {
		t.Errorf("consent_source = %q, want lead_capture", c.ConsentSource)
	}
	segs, _ := env.store.GetContactSegments(c.ID)
	hasSeg := false
	for _, s := range segs {
		if s.ID == env.segID {
			hasSeg = true
		}
	}
	if !hasSeg {
		t.Errorf("contact not assigned to leads segment; got segments: %+v", segs)
	}
}

// TestPublicLeadCapture_ExistingContactReusedNotDuplicated guards against
// "new entry per submission" — repeat submitters must not multiply.
func TestPublicLeadCapture_ExistingContactReusedNotDuplicated(t *testing.T) {
	env := newLeadCaptureEnv(t)
	// Pre-create the contact (e.g. they signed up via another channel earlier).
	pre, err := env.store.CreateContact("bob@example.com", "Bob", "import")
	if err != nil {
		t.Fatal(err)
	}
	resp := env.post(t, `{"email":"bob@example.com","name":"Bobby","segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	c, _ := env.store.GetContactByEmail("bob@example.com")
	if c.ID != pre.ID {
		t.Errorf("contact ID changed: was %s, now %s — must reuse existing record", pre.ID, c.ID)
	}
	// consent_source must remain the original — lead-capture is not a re-consent.
	if c.ConsentSource != "import" {
		t.Errorf("consent_source = %q, want import (original) — lead-capture must not overwrite", c.ConsentSource)
	}
}

// TestPublicLeadCapture_IdempotentOnRepeatedSubmit ensures double-clicks and
// retries don't 409 or 500 — the second POST must succeed.
func TestPublicLeadCapture_IdempotentOnRepeatedSubmit(t *testing.T) {
	env := newLeadCaptureEnv(t)
	body := `{"email":"carol@example.com","name":"Carol","segment":"leads"}`
	r1 := env.post(t, body)
	r1.Body.Close()
	r2 := env.post(t, body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Errorf("second submit status = %d, want 200", r2.StatusCode)
	}
}

// TestPublicLeadCapture_UnsubscribedContactNotReassigned protects the
// unsubscribe contract: a contact who opted out must not be re-segmented by
// filling a public form (which could be an adversary forging the email).
func TestPublicLeadCapture_UnsubscribedContactNotReassigned(t *testing.T) {
	env := newLeadCaptureEnv(t)
	c, _ := env.store.CreateContact("dave@example.com", "Dave", "import")
	if _, err := env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", c.ID); err != nil {
		t.Fatal(err)
	}
	resp := env.post(t, `{"email":"dave@example.com","name":"Dave","segment":"leads"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200 (silent)", resp.StatusCode)
	}
	segs, _ := env.store.GetContactSegments(c.ID)
	for _, s := range segs {
		if s.ID == env.segID {
			t.Errorf("unsubscribed contact must not be re-added to segments")
		}
	}
}

// TestPublicLeadCapture_HoneypotSilentlyDropsRequest verifies the bot trap:
// bots fill every field including hidden ones, so a non-empty hp triggers a
// silent 200 and no contact is created.
func TestPublicLeadCapture_HoneypotSilentlyDropsRequest(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"bot@example.com","name":"Bot","segment":"leads","hp":"got-you"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200 (silent honeypot)", resp.StatusCode)
	}
	if _, err := env.store.GetContactByEmail("bot@example.com"); err == nil {
		t.Errorf("honeypot-triggered request must NOT create a contact")
	}
}

// TestPublicLeadCapture_InvalidEmailFormat returns 400, but does not leak that
// the address parsed-but-doesn't-exist (no enumeration on public endpoint).
func TestPublicLeadCapture_InvalidEmailFormat(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"not-an-email","segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for malformed email", resp.StatusCode)
	}
}

// TestPublicLeadCapture_MissingEmail returns 400 — email is the primary key
// of the intake; without it there's nothing to do.
func TestPublicLeadCapture_MissingEmail(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for missing email", resp.StatusCode)
	}
}

// TestPublicLeadCapture_MissingSegment returns 400 — without a segment the
// flow trigger has nothing to bind to, so the lead would be orphaned.
func TestPublicLeadCapture_MissingSegment(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"eve@example.com"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for missing segment", resp.StatusCode)
	}
}

// TestPublicLeadCapture_UnknownSegment returns a uniform 200 — an unknown
// segment must be indistinguishable from success so this unauthenticated
// endpoint can't be used to enumerate segment names. Typos are surfaced
// server-side via an audit entry instead. See TestLeadCapture_UnknownSegmentUniform.
func TestPublicLeadCapture_UnknownSegment(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"frank@example.com","segment":"does-not-exist"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200 (uniform, no enumeration oracle)", resp.StatusCode)
	}
}

// TestPublicLeadCapture_GETReturns405 — read attempts on this write-only
// endpoint must be rejected (defense against accidental link-preview crawls).
func TestPublicLeadCapture_GETReturns405(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp, err := http.Get(env.srv.URL + "/public/lead-capture")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", resp.StatusCode)
	}
}

// TestPublicLeadCapture_OptionsPreflightReturnsCORS — browser preflight for a
// cross-origin POST must succeed without auth.
func TestPublicLeadCapture_OptionsPreflightReturnsCORS(t *testing.T) {
	env := newLeadCaptureEnv(t)
	req, _ := http.NewRequest(http.MethodOptions, env.srv.URL+"/public/lead-capture", nil)
	req.Header.Set("Origin", "https://acme.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
	if !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), "POST") {
		t.Errorf("Access-Control-Allow-Methods missing POST: %q", resp.Header.Get("Access-Control-Allow-Methods"))
	}
}

// TestPublicLeadCapture_POSTSetsAllowOriginWildcard verifies that a successful
// POST also carries the cross-origin header — without it, the browser drops
// the response and the form thinks the submit failed.
func TestPublicLeadCapture_POSTSetsAllowOriginWildcard(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"gina@example.com","segment":"leads"}`)
	defer resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin on POST = %q, want *", got)
	}
}

// TestPublicLeadCapture_NoAuthRequired distinguishes this endpoint from
// /admin/contacts — the public form must work without a Bearer token.
func TestPublicLeadCapture_NoAuthRequired(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp, err := http.Post(env.srv.URL+"/public/lead-capture", "application/json",
		strings.NewReader(`{"email":"henry@example.com","segment":"leads"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		t.Errorf("public endpoint must NOT require auth; got 401")
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Errorf("status = %d, want 200; body = %s", resp.StatusCode, b)
	}
}

// TestPublicLeadCapture_TriggersFlowEnrollment is the end-to-end integration:
// posting a lead must enroll the contact in any active flow listening for
// segment.added on the target segment.
func TestPublicLeadCapture_TriggersFlowEnrollment(t *testing.T) {
	env := newLeadCaptureEnv(t)
	// Seed an active flow that listens for segment_added:leads
	now := time.Now()
	flowID := "f-1"
	_, err := env.store.db.Exec(
		`INSERT INTO flows(id, tenant_id, name, description, trigger_event, yaml_definition, status, created_at, updated_at) VALUES(?, ?, 'welcome', '', ?, 'flow: welcome\n', 'active', ?, ?)`,
		flowID, harnessTenantID, "segment_added:leads", now, now,
	)
	if err != nil {
		t.Fatal(err)
	}
	resp := env.post(t, `{"email":"ivy@example.com","segment":"leads"}`)
	resp.Body.Close()

	c, err := env.store.GetContactByEmail("ivy@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	enrollments, err := env.store.GetEnrollmentsByContact(c.ID)
	if err != nil {
		t.Fatalf("get enrollments: %v", err)
	}
	if len(enrollments) != 1 || enrollments[0].FlowID != flowID {
		t.Errorf("expected exactly one enrollment in flow %q; got %+v", flowID, enrollments)
	}
}
