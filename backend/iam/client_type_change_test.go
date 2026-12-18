package iam

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// PUT /admin/clients/{id} changes a client's type and can_create_tenants
// capability (#387): public->confidential mints a secret shown once,
// confidential->public clears it, and the capability follows the create
// rules. A rejected PUT changes nothing.

const (
	typeTestPublic       = `{"name":"SPA","redirect_uris":["http://localhost/cb"],"public":true}`
	typeTestConfidential = `{"name":"Backend","redirect_uris":["http://localhost/cb"]}`
	typeTestCapable      = `{"name":"Provisioner","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`
)

func clientPath(id string) string { return "/admin/clients/" + id }

func putClient(t *testing.T, env *testEnv, tok, id, body string) *http.Response {
	t.Helper()
	return doReq(t, env, "PUT", clientPath(id), tok, body)
}

func wantStatus(t *testing.T, resp *http.Response, want int) map[string]any {
	t.Helper()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, want, b)
	}
	return readJSON(t, resp)
}

// pkceToken runs /authorize + /token with PKCE and no secret, returning the token status.
func pkceToken(t *testing.T, env *testEnv, clientID string) int {
	t.Helper()
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	r := authorize(t, env, clientID, s256Challenge(verifier))
	loc, _ := url.Parse(r.Header.Get("Location"))
	r.Body.Close()
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("no code in redirect: status %d, location %q", r.StatusCode, r.Header.Get("Location"))
	}
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://localhost/cb"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// assertRejectedUnchanged sends body, wants 400 invalid_request with desc and
// the stored row exactly as before.
func assertRejectedUnchanged(t *testing.T, env *testEnv, tok, id, body, desc string) {
	t.Helper()
	before := findClient(t, env, id)
	m := wantStatus(t, putClient(t, env, tok, id, body), http.StatusBadRequest)
	if m["error"] != "invalid_request" || m["error_description"] != desc {
		t.Errorf("error = %v %v, want invalid_request %q", m["error"], m["error_description"], desc)
	}
	if _, ok := m["client_secret"]; ok {
		t.Error("400 response carries a client_secret")
	}
	after := findClient(t, env, id)
	if fmt.Sprintf("%+v", before) != fmt.Sprintf("%+v", after) {
		t.Errorf("rejected PUT changed the row:\nbefore %+v\nafter  %+v", before, after)
	}
}

func withAuditLog(t *testing.T, env *testEnv) *audit.Log {
	t.Helper()
	log, err := audit.NewLog(env.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	env.h.AuditLog = log
	return log
}

func auditEntries(t *testing.T, log *audit.Log, action audit.Action) []audit.Entry {
	t.Helper()
	entries, err := log.Query(harnessTenantID, string(action), 10)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func boolPtr(b bool) *bool { return &b }

func TestChangeClientType_PublicToConfidential_SecretAuthenticates(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	resp := putClient(t, env, tok, id, `{"public":false}`)
	// The body carries a credential: no cache may keep it (RFC 6749 §5.1).
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	m := wantStatus(t, resp, http.StatusOK)
	secret, _ := m["client_secret"].(string)
	if secret == "" {
		t.Fatalf("response = %v, want a client_secret", m)
	}
	if m["client_id"] != id || m["name"] != "SPA" || m["public"] != false {
		t.Errorf("response = %v, want the updated client", m)
	}

	stored := findClient(t, env, id)
	if stored.Public || stored.SecretHash == "" {
		t.Errorf("stored = %+v, want confidential with a secret hash", stored)
	}
	if code, e := clientCredentials(t, env, id, secret); code != http.StatusOK {
		t.Errorf("minted secret: token = %d %v, want 200", code, e)
	}
}

func TestChangeClientType_ConfidentialToPublic_OldSecretFailsPKCEWorks(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, oldSecret := createTestClient(t, env, tok, typeTestConfidential)

	m := wantStatus(t, putClient(t, env, tok, id, `{"public":true}`), http.StatusOK)
	if _, ok := m["client_secret"]; ok {
		t.Errorf("response = %v, want no client_secret", m)
	}
	if m["public"] != true {
		t.Errorf("public = %v, want true", m["public"])
	}

	stored := findClient(t, env, id)
	if !stored.Public || stored.SecretHash != "" {
		t.Errorf("stored = %+v, want public without a secret hash", stored)
	}
	if code, _ := clientCredentials(t, env, id, oldSecret); code == http.StatusOK {
		t.Error("old secret still authenticates")
	}
	if code := pkceToken(t, env, id); code != http.StatusOK {
		t.Errorf("PKCE token status = %d, want 200", code)
	}
}

func TestChangeClientType_CapabilityOnPublicClient_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)
	assertRejectedUnchanged(t, env, tok, id, `{"name":"Renamed","can_create_tenants":true}`, descNeedsConfidential)
}

func TestChangeClientType_CapabilityOutsidePlatformTenant_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	assertRejectedUnchanged(t, env, tok, id,
		`{"name":"Renamed","redirect_uris":["https://other/cb"],"can_create_tenants":true}`, descPlatformOnly)
}

// Fail closed: an unset platform tenant id never matches.
func TestChangeClientType_CapabilityUnsetPlatformTenant_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	assertRejectedUnchanged(t, env, tok, id, `{"can_create_tenants":true}`, descPlatformOnly)
}

// Making a public client confidential and capable in one PUT is allowed, but
// not outside the platform tenant: then neither the type nor a secret changes.
func TestChangeClientType_PublicToCapableOutsidePlatform_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)
	assertRejectedUnchanged(t, env, tok, id, `{"public":false,"can_create_tenants":true}`, descPlatformOnly)
}

func TestChangeClientType_ToPublicKeepingCapability_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, secret := createTestClient(t, env, tok, typeTestCapable)
	assertRejectedUnchanged(t, env, tok, id, `{"name":"Renamed","public":true}`, descNeedsConfidential)
	if code, _ := clientCredentials(t, env, id, secret); code != http.StatusOK {
		t.Errorf("secret after rejected PUT: token status = %d, want 200", code)
	}
}

func TestChangeClientType_ToPublicDroppingCapability_OK(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestCapable)

	m := wantStatus(t, putClient(t, env, tok, id, `{"public":true,"can_create_tenants":false}`), http.StatusOK)
	if m["public"] != true || m["can_create_tenants"] != false {
		t.Errorf("response = %v, want public without capability", m)
	}
	stored := findClient(t, env, id)
	if !stored.Public || stored.CanCreateTenants || stored.SecretHash != "" {
		t.Errorf("stored = %+v, want public, no capability, no hash", stored)
	}
}

func TestChangeClientType_GrantAndRevokeCapability(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, secret := createTestClient(t, env, tok, typeTestConfidential)
	hash := secretHash(t, env, id)

	m := wantStatus(t, putClient(t, env, tok, id, `{"can_create_tenants":true}`), http.StatusOK)
	if _, ok := m["client_secret"]; ok {
		t.Errorf("capability change minted a secret: %v", m)
	}
	if m["can_create_tenants"] != true {
		t.Errorf("can_create_tenants = %v, want true", m["can_create_tenants"])
	}
	if c := findClient(t, env, id); !c.CanCreateTenants || c.SecretHash != hash {
		t.Errorf("stored = %+v, want capability with the same hash", c)
	}

	wantStatus(t, putClient(t, env, tok, id, `{"can_create_tenants":false}`), http.StatusOK)
	if c := findClient(t, env, id); c.CanCreateTenants || c.Public {
		t.Errorf("stored = %+v, want confidential without capability", c)
	}
	if code, _ := clientCredentials(t, env, id, secret); code != http.StatusOK {
		t.Errorf("secret after capability changes: token status = %d, want 200", code)
	}
}

func TestChangeClientType_PublicToCapableConfidential_OK(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	m := wantStatus(t, putClient(t, env, tok, id, `{"public":false,"can_create_tenants":true}`), http.StatusOK)
	secret, _ := m["client_secret"].(string)
	if secret == "" || m["can_create_tenants"] != true {
		t.Fatalf("response = %v, want a secret and the capability", m)
	}
	if c := findClient(t, env, id); c.Public || !c.CanCreateTenants || c.SecretHash == "" {
		t.Errorf("stored = %+v, want confidential, capable, hashed", c)
	}
	if code, _ := clientCredentials(t, env, id, secret); code != http.StatusOK {
		t.Errorf("minted secret: token status = %d, want 200", code)
	}
}

func TestChangeClientType_OmittedFieldsKeepValues(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	capable, _ := createTestClient(t, env, tok, typeTestCapable)
	public, _ := createTestClient(t, env, tok, typeTestPublic)
	hash := secretHash(t, env, capable)

	wantStatus(t, putClient(t, env, tok, capable, `{"name":"Renamed"}`), http.StatusOK)
	if c := findClient(t, env, capable); c.Name != "Renamed" || c.Public || !c.CanCreateTenants || c.SecretHash != hash {
		t.Errorf("capable client = %+v, want only the name changed", c)
	}
	wantStatus(t, putClient(t, env, tok, public, `{"name":"Renamed"}`), http.StatusOK)
	if c := findClient(t, env, public); c.Name != "Renamed" || !c.Public || c.CanCreateTenants || c.SecretHash != "" {
		t.Errorf("public client = %+v, want only the name changed", c)
	}
}

// Sending the stored values mints nothing and logs nothing.
func TestChangeClientType_NoOpMintsAndLogsNothing(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	conf, _ := createTestClient(t, env, tok, typeTestCapable)
	pub, _ := createTestClient(t, env, tok, typeTestPublic)
	hash := secretHash(t, env, conf)

	for id, body := range map[string]string{
		conf: `{"public":false,"can_create_tenants":true}`,
		pub:  `{"public":true,"can_create_tenants":false}`,
	} {
		resp := putClient(t, env, tok, id, body)
		m := wantStatus(t, resp, http.StatusOK)
		if _, ok := m["client_secret"]; ok {
			t.Errorf("no-op PUT minted a secret: %v", m)
		}
	}
	if secretHash(t, env, conf) != hash || secretHash(t, env, pub) != "" {
		t.Error("no-op PUT changed a secret hash")
	}
	for _, action := range []audit.Action{audit.ActionClientTypeChange, audit.ActionClientCapabilityChange} {
		if n := len(auditEntries(t, log, action)); n != 0 {
			t.Errorf("%s entries = %d, want 0 for a no-op", action, n)
		}
	}
}

func TestChangeClientType_AuditNamesChangeNotSecret(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	admin, _ := env.store.GetUserByEmail("admin@test.com")
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	m := wantStatus(t, putClient(t, env, tok, id, `{"public":false,"can_create_tenants":true}`), http.StatusOK)
	secret, _ := m["client_secret"].(string)
	hash := secretHash(t, env, id)

	for action, detail := range map[audit.Action]string{
		audit.ActionClientTypeChange:       "public -> confidential",
		audit.ActionClientCapabilityChange: "can_create_tenants false -> true",
	} {
		entries := auditEntries(t, log, action)
		if len(entries) != 1 {
			t.Fatalf("%s entries = %d, want 1", action, len(entries))
		}
		got := entries[0]
		if got.Actor != "admin@test.com" || got.ActorID != admin.ID || got.TargetID != id || got.Target != "SPA" ||
			got.Result != audit.ResultSuccess || got.Detail != detail {
			t.Errorf("%s entry = %+v, want admin, the client and detail %q", action, got, detail)
		}
		dump := fmt.Sprintf("%+v", got)
		if strings.Contains(dump, secret) || strings.Contains(dump, hash) {
			t.Errorf("audit entry leaks the secret or its hash: %s", dump)
		}
	}
}

func TestChangeClientType_RejectedWritesNoAudit(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	wantStatus(t, putClient(t, env, tok, id, `{"public":false,"can_create_tenants":true}`), http.StatusBadRequest)
	for _, action := range []audit.Action{audit.ActionClientTypeChange, audit.ActionClientCapabilityChange} {
		if n := len(auditEntries(t, log, action)); n != 0 {
			t.Errorf("%s entries = %d, want 0 for a rejected PUT", action, n)
		}
	}
}

// A failed write answers 500 without a secret and leaves the row as it was.
func TestChangeClientType_UpdateFailureIs500(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)
	failOn(t, env, `CREATE TRIGGER fail_change BEFORE UPDATE ON clients BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	m := wantStatus(t, putClient(t, env, tok, id, `{"public":false}`), http.StatusInternalServerError)
	if _, ok := m["client_secret"]; ok {
		t.Error("500 response carries a client_secret")
	}
	if c := findClient(t, env, id); !c.Public || c.SecretHash != "" {
		t.Errorf("stored = %+v, want unchanged public client", c)
	}
}

func TestChangeClientType_InvalidJSONTypeIs400(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)
	wantStatus(t, putClient(t, env, tok, id, `{"public":"no"}`), http.StatusBadRequest)
	if c := findClient(t, env, id); !c.Public {
		t.Error("malformed PUT changed the type")
	}
}

// The store itself refuses a public client with can_create_tenants on update,
// not only the handler.
func TestStoreChangeClient_PublicWithCapabilityRejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	capable, _ := createTestClient(t, env, tok, typeTestCapable)
	public, _ := createTestClient(t, env, tok, typeTestPublic)

	for id, u := range map[string]ClientUpdate{
		capable: {Public: boolPtr(true)},
		public:  {CanCreateTenants: boolPtr(true)},
	} {
		before := findClient(t, env, id)
		if _, _, err := env.store.ChangeClient(id, u); err == nil {
			t.Errorf("%s: err = nil, want rejection", before.Name)
		}
		if after := findClient(t, env, id); fmt.Sprintf("%+v", before) != fmt.Sprintf("%+v", after) {
			t.Errorf("%s: row changed: before %+v, after %+v", before.Name, before, after)
		}
	}
}

func TestStoreChangeClient_TenantScoped(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	hash := secretHash(t, env, id)

	if _, _, err := env.store.ForTenant("t1").ChangeClient(id, ClientUpdate{Public: boolPtr(true)}); !isNoRows(err) {
		t.Errorf("foreign tenant: err = %v, want sql.ErrNoRows", err)
	}
	if c := findClient(t, env, id); c.Public || c.SecretHash != hash {
		t.Errorf("foreign tenant changed the client: %+v", c)
	}
}

// The minted secret is returned raw once; the store keeps only its hash.
func TestStoreChangeClient_MintsOnlyOnTypeChange(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	if _, secret, err := env.store.ChangeClient(id, ClientUpdate{Public: boolPtr(true)}); err != nil || secret != "" {
		t.Errorf("no-op: secret = %q, err = %v, want none", secret, err)
	}
	c, secret, err := env.store.ChangeClient(id, ClientUpdate{Public: boolPtr(false)})
	if err != nil || secret == "" {
		t.Fatalf("to confidential: secret = %q, err = %v", secret, err)
	}
	if c.Public || c.SecretHash == "" || c.SecretHash == secret {
		t.Errorf("client = %+v, want confidential with a hash, not the raw secret", c)
	}
}

// An edit that read the row before a concurrent rotation or type change must
// not write the stale type, capability or secret back.
func TestStoreSaveClient_NameEditKeepsConcurrentRotation(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	read, err := env.store.GetClient(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RotateClientSecret(id); err != nil {
		t.Fatal(err)
	}
	rotated := secretHash(t, env, id)

	changed := *read
	changed.Name = "Renamed"
	if err := env.store.saveClient(read, &changed); err != nil {
		t.Fatalf("saveClient: %v", err)
	}
	c := findClient(t, env, id)
	if c.Name != "Renamed" || c.SecretHash != rotated {
		t.Errorf("client = %+v, want the new name and the rotated hash", c)
	}
}

func TestStoreSaveClient_TypeChangeAfterConcurrentRotationConflicts(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	read, err := env.store.GetClient(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RotateClientSecret(id); err != nil {
		t.Fatal(err)
	}
	rotated := secretHash(t, env, id)

	changed := *read
	changed.Name = "Renamed"
	changed.Public, changed.SecretHash = true, ""
	if err := env.store.saveClient(read, &changed); !errors.Is(err, ErrClientChanged) {
		t.Fatalf("err = %v, want ErrClientChanged", err)
	}
	if c := findClient(t, env, id); c.Public || c.Name == "Renamed" || c.SecretHash != rotated {
		t.Errorf("conflicting write changed the client: %+v", c)
	}
}

func TestWriteClientStoreError_ConflictIs409(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "/admin/clients/x", nil)
	writeClientStoreError(w, r, "x", fmt.Errorf("save: %w", ErrClientChanged))
	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", w.Code)
	}
}
