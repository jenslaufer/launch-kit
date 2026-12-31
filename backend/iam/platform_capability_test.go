package iam

// Tests for scoped platform tokens (#35): a confidential client of the platform
// tenant may carry platform:admin (every platform operation, across tenants) or
// suppression:write (createSuppression only). The capability is read from the
// stored client on every request, so revoking it works at once.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

const capPlatform = "platform-tid"

func capEnv(t *testing.T) (*testEnv, *TokenRegistry) {
	t.Helper()
	env := newHandlerEnv(t)
	return env, NewStaticTokenRegistry(env.tokens)
}

// confidentialClient stores a confidential client in tenantID with the given
// capabilities and returns its id.
func confidentialClient(t *testing.T, store *Store, tenantID string, caps ...string) string {
	t.Helper()
	ts := store.ForTenant(tenantID)
	c, _, err := ts.CreateClient("svc", []string{})
	if err != nil {
		t.Fatal(err)
	}
	if len(caps) > 0 {
		if err := ts.SetClientCapabilities(c.ID, caps); err != nil {
			t.Fatal(err)
		}
	}
	return c.ID
}

func serviceToken(t *testing.T, env *testEnv, clientID, tenantID string) string {
	t.Helper()
	tok, err := env.tokens.CreateServiceToken(clientID, clientID, tenantID, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// --- store ---

func TestClientCapabilities_RoundTripSortedAndDeduplicated(t *testing.T) {
	env, _ := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform)
	s := env.store.ForTenant(capPlatform)

	if err := s.SetClientCapabilities(id, []string{CapSuppressionWrite, CapPlatformAdmin, CapSuppressionWrite}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ClientCapabilities(id)
	if err != nil || !slices.Equal(got, []string{CapPlatformAdmin, CapSuppressionWrite}) {
		t.Fatalf("caps = %v, %v; want [platform:admin suppression:write]", got, err)
	}
	if err := s.SetClientCapabilities(id, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps after clearing = %v, want none", got)
	}
}

func TestClientCapabilities_RejectsUnknownPublicAndForeign(t *testing.T) {
	env, _ := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform)
	s := env.store.ForTenant(capPlatform)

	if err := s.SetClientCapabilities(id, []string{"tenant:delete"}); !errors.Is(err, ErrUnknownCapability) {
		t.Errorf("unknown capability: err = %v, want ErrUnknownCapability", err)
	}
	pub := &Client{ID: "11111111-1111-4111-8111-111111111111", Name: "spa", RedirectURIs: []string{}, Public: true}
	if err := s.CreateClientWithID(pub); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientCapabilities(pub.ID, []string{CapPlatformAdmin}); !errors.Is(err, ErrPublicClientCapability) {
		t.Errorf("public client: err = %v, want ErrPublicClientCapability", err)
	}
	// Tenant B's store cannot reach tenant A's client.
	if err := env.store.ForTenant("other").SetClientCapabilities(id, []string{CapPlatformAdmin}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("foreign tenant: err = %v, want sql.ErrNoRows", err)
	}
	if got, _ := env.store.ForTenant("other").ClientCapabilities(id); len(got) != 0 {
		t.Errorf("foreign tenant read caps %v", got)
	}
	if got, _ := s.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps = %v after refused writes, want none", got)
	}
}

func TestClientCapabilities_GoWithTheClient(t *testing.T) {
	env, _ := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	s := env.store.ForTenant(capPlatform)
	if err := s.DeleteClient(id); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := env.store.db.QueryRow("SELECT COUNT(*) FROM client_capabilities WHERE client_id = ?", id).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d capability rows left after the client was deleted (err %v)", n, err)
	}
}

// --- checks ---

func TestCheckAdminCrossTenant_PlatformAdminServiceToken(t *testing.T) {
	env, registry := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	rr := httptest.NewRecorder()

	user, ok := CheckAdminCrossTenant(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, id, capPlatform), capPlatform))
	if !ok {
		t.Fatalf("platform:admin client refused: %d %s", rr.Code, rr.Body)
	}
	if user == nil || !user.Service || user.ID != id || user.Email != "" || user.Role != "admin" {
		t.Errorf("user = %+v, want a service principal named by the client id, no email", user)
	}
}

func TestCheckAdminCrossTenant_ServiceTokensWithoutPlatformAdminRefused(t *testing.T) {
	env, registry := capEnv(t)
	cases := map[string]struct{ tenant, client string }{
		"suppression:write only": {capPlatform, confidentialClient(t, env.store, capPlatform, CapSuppressionWrite)},
		"can_use_admin_api only": {capPlatform, confidentialClient(t, env.store, capPlatform)},
		"unknown client":         {capPlatform, "22222222-2222-4222-8222-222222222222"},
	}
	// A client of another tenant with a capability row (written behind the
	// API's back) still gets nothing: only the platform tenant counts.
	foreign := confidentialClient(t, env.store, "acme")
	if _, err := env.store.db.Exec("INSERT INTO client_capabilities (client_id, capability) VALUES (?, ?)", foreign, CapPlatformAdmin); err != nil {
		t.Fatal(err)
	}
	cases["other tenant's client"] = struct{ tenant, client string }{"acme", foreign}

	for name, c := range cases {
		rr := httptest.NewRecorder()
		if _, ok := CheckAdminCrossTenant(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, c.client, c.tenant), capPlatform)); ok || rr.Code != http.StatusForbidden {
			t.Errorf("%s: ok=%v status=%d, want 403", name, ok, rr.Code)
		}
	}
}

func TestCheckAdminCrossTenant_RevokedCapabilityStopsIssuedToken(t *testing.T) {
	env, registry := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	tok := serviceToken(t, env, id, capPlatform)
	if err := env.store.ForTenant(capPlatform).SetClientCapabilities(id, nil); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	if _, ok := CheckAdminCrossTenant(registry, env.store, capPlatform, rr, routedReq(tok, capPlatform)); ok || rr.Code != http.StatusForbidden {
		t.Errorf("revoked platform:admin: ok=%v status=%d, want 403", ok, rr.Code)
	}
}

func TestCheckAdmin_PlatformAdminServiceTokenReachesEveryTenant(t *testing.T) {
	env, registry := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	tok := serviceToken(t, env, id, capPlatform)
	for _, routed := range []string{capPlatform, "acme"} {
		rr := httptest.NewRecorder()
		user, ok := CheckAdmin(registry, env.store, capPlatform, rr, routedReq(tok, routed))
		if !ok || user == nil || !user.Service || user.ID != id {
			t.Errorf("routed %s: ok=%v user=%+v status=%d, want the service principal", routed, ok, user, rr.Code)
		}
	}
	// suppression:write is no key to tenant admin endpoints.
	narrow := confidentialClient(t, env.store, capPlatform, CapSuppressionWrite)
	rr := httptest.NewRecorder()
	if _, ok := CheckAdmin(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, narrow, capPlatform), "acme")); ok || rr.Code != http.StatusForbidden {
		t.Errorf("suppression:write on tenant admin: ok=%v status=%d, want 403", ok, rr.Code)
	}
}

func TestCheckPlatformAdminOrCapability(t *testing.T) {
	env, registry := capEnv(t)
	narrow := confidentialClient(t, env.store, capPlatform, CapSuppressionWrite)
	full := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	plain := confidentialClient(t, env.store, capPlatform)

	for _, c := range []struct {
		name, client string
		ok           bool
	}{
		{"suppression:write", narrow, true},
		{"platform:admin", full, true},
		{"no capability", plain, false},
	} {
		rr := httptest.NewRecorder()
		user, ok := CheckPlatformAdminOrCapability(registry, env.store, capPlatform, CapSuppressionWrite, rr, routedReq(serviceToken(t, env, c.client, capPlatform), capPlatform))
		if ok != c.ok {
			t.Errorf("%s: ok=%v status=%d, want %v", c.name, ok, rr.Code, c.ok)
			continue
		}
		if ok && (user == nil || user.ID != c.client || !user.Service) {
			t.Errorf("%s: user = %+v, want the client as principal", c.name, user)
		}
	}
}

func TestCheckPlatformAdminOrTenantCreator_AcceptsPlatformAdmin(t *testing.T) {
	env, registry := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapPlatformAdmin)
	rr := httptest.NewRecorder()
	user, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, id, capPlatform), capPlatform))
	if !ok || user == nil || user.ID != id {
		t.Errorf("platform:admin on tenant create: ok=%v user=%+v status=%d", ok, user, rr.Code)
	}
}

// --- token ---

func TestTokenClientCredentials_CarriesStoredCapabilitiesInPlatformTenantOnly(t *testing.T) {
	env, _ := capEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	c, secret, err := env.store.ForTenant(harnessTenantID).CreateClient("relay", []string{})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.ForTenant(harnessTenantID).SetClientCapabilities(c.ID, []string{CapSuppressionWrite}); err != nil {
		t.Fatal(err)
	}
	mint := func() []string {
		body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", c.ID, secret)
		resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&tok) != nil {
			t.Fatalf("token status %d", resp.StatusCode)
		}
		caps, _ := decodeJWTBody(t, tok.AccessToken)["caps"].([]interface{})
		out := []string{}
		for _, v := range caps {
			out = append(out, v.(string))
		}
		return out
	}
	if got := mint(); !slices.Equal(got, []string{CapSuppressionWrite}) {
		t.Errorf("platform tenant caps = %v, want [suppression:write]", got)
	}
	env.h.PlatformTenantID = "somewhere-else"
	if got := mint(); len(got) != 0 {
		t.Errorf("caps outside the platform tenant = %v, want none", got)
	}
}

// --- PUT /admin/clients/{id}/capabilities ---

func capabilityAPIEnv(t *testing.T) (*testEnv, string, *audit.Log) {
	t.Helper()
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	log, err := audit.NewLog(env.store.db)
	if err != nil {
		t.Fatal(err)
	}
	env.h.AuditLog = log
	return env, adminToken(t, env), log
}

func putCaps(t *testing.T, env *testEnv, token, id, body string) (*http.Response, string) {
	t.Helper()
	resp := doReq(t, env, http.MethodPut, "/admin/clients/"+id+"/capabilities", token, body)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func TestCapabilityAPI_PlatformAdminSetsAndAudits(t *testing.T) {
	env, tok, log := capabilityAPIEnv(t)
	id := confidentialClient(t, env.store, harnessTenantID)

	resp, body := putCaps(t, env, tok, id, `{"capabilities":["suppression:write"]}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"capabilities":["suppression:write"]`) {
		t.Fatalf("set = %d %s, want 200 with the new set", resp.StatusCode, body)
	}
	resp, body = putCaps(t, env, tok, id, `{"capabilities":[]}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"capabilities":[]`) {
		t.Fatalf("clear = %d %s, want 200 with an empty set", resp.StatusCode, body)
	}
	entries, err := log.Query(harnessTenantID, string(audit.ActionClientCapabilityChange), 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("audit = %v %v, want two capability changes", entries, err)
	}
	details := []string{}
	for _, e := range entries {
		if e.Actor != "admin@test.com" || e.TargetID != id {
			t.Errorf("audit entry = %+v, want actor admin@test.com and the client as target", e)
		}
		details = append(details, e.Detail)
	}
	slices.Sort(details)
	if !slices.Equal(details, []string{"capabilities [] -> [suppression:write]", "capabilities [suppression:write] -> []"}) {
		t.Errorf("audit details = %v", details)
	}
}

func TestCapabilityAPI_Refusals(t *testing.T) {
	env, tok, _ := capabilityAPIEnv(t)
	id := confidentialClient(t, env.store, harnessTenantID)
	pub := &Client{ID: "33333333-3333-4333-8333-333333333333", Name: "spa", RedirectURIs: []string{}, Public: true}
	if err := env.store.CreateClientWithID(pub); err != nil {
		t.Fatal(err)
	}
	full := confidentialClient(t, env.store, harnessTenantID, CapPlatformAdmin)
	svc := serviceToken(t, env, full, harnessTenantID)

	for _, c := range []struct {
		name, token, id, body string
		want                  int
	}{
		{"no token", "", id, `{"capabilities":["platform:admin"]}`, http.StatusUnauthorized},
		{"unknown capability", tok, id, `{"capabilities":["tenant:delete"]}`, http.StatusBadRequest},
		{"public client", tok, pub.ID, `{"capabilities":["platform:admin"]}`, http.StatusBadRequest},
		{"unknown client", tok, "44444444-4444-4444-8444-444444444444", `{"capabilities":[]}`, http.StatusNotFound},
		{"missing field", tok, id, `{}`, http.StatusBadRequest},
		{"service token cannot grant", svc, id, `{"capabilities":["platform:admin"]}`, http.StatusForbidden},
	} {
		if resp, body := putCaps(t, env, c.token, c.id, c.body); resp.StatusCode != c.want {
			t.Errorf("%s: status = %d %s, want %d", c.name, resp.StatusCode, body, c.want)
		}
	}
	if got, _ := env.store.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps = %v after refused requests, want none", got)
	}
	if resp, _ := putCaps(t, env, tok, id, `{"capabilities":["platform:admin"]}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("baseline set failed: %d", resp.StatusCode)
	}
	resp := doReq(t, env, http.MethodGet, "/admin/clients/"+id+"/capabilities", tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET capabilities = %d, want 405", resp.StatusCode)
	}
}

// Outside the platform tenant the capabilities mean nothing, so a tenant admin
// cannot set them.
func TestCapabilityAPI_OnlyInPlatformTenant(t *testing.T) {
	env, tok, _ := capabilityAPIEnv(t)
	env.h.PlatformTenantID = "somewhere-else"
	id := confidentialClient(t, env.store, harnessTenantID)
	if resp, body := putCaps(t, env, tok, id, `{"capabilities":["suppression:write"]}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("tenant admin set caps: %d %s, want 403", resp.StatusCode, body)
	}
	if got, _ := env.store.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps = %v, want none", got)
	}
}

// Turning a client public drops its capabilities, with an audit entry, and a
// public client never acts as a principal (#35).
func TestCapabilities_GoWhenClientTurnsPublic(t *testing.T) {
	env, tok, log := capabilityAPIEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)
	id := confidentialClient(t, env.store, harnessTenantID, CapPlatformAdmin)
	issued := serviceToken(t, env, id, harnessTenantID)

	resp := doReq(t, env, http.MethodPut, "/admin/clients/"+id, tok, `{"public":true}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("turn public = %d", resp.StatusCode)
	}
	if got, _ := env.store.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps after turning public = %v, want none", got)
	}
	entries, _ := log.Query(harnessTenantID, string(audit.ActionClientCapabilityChange), 10)
	found := false
	for _, e := range entries {
		found = found || (e.TargetID == id && e.Detail == "capabilities [platform:admin] -> []")
	}
	if !found {
		t.Errorf("no audit entry for the dropped capabilities: %+v", entries)
	}
	rr := httptest.NewRecorder()
	if _, ok := CheckAdminCrossTenant(registry, env.store, harnessTenantID, rr, routedReq(issued, harnessTenantID)); ok {
		t.Error("a token issued before the switch still acts as platform admin")
	}

	resp = doReq(t, env, http.MethodPut, "/admin/clients/"+id, tok, `{"public":false}`)
	resp.Body.Close()
	if got, _ := env.store.ClientCapabilities(id); len(got) != 0 {
		t.Errorf("caps came back with the switch to confidential: %v", got)
	}
}

// A public client with a capability row written behind the API's back is
// refused anyway.
func TestServicePrincipal_RefusesPublicClient(t *testing.T) {
	env, registry := capEnv(t)
	pub := &Client{ID: "55555555-5555-4555-8555-555555555555", Name: "spa", RedirectURIs: []string{}, Public: true}
	if err := env.store.ForTenant(capPlatform).CreateClientWithID(pub); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec("INSERT INTO client_capabilities (client_id, capability) VALUES (?, ?)", pub.ID, CapPlatformAdmin); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	if _, ok := CheckAdminCrossTenant(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, pub.ID, capPlatform), capPlatform)); ok {
		t.Error("public client acted as platform admin")
	}
}

// suppression:write opens neither tenant creation nor the IAM admin routes.
func TestSuppressionWrite_IsNoTenantCreator(t *testing.T) {
	env, registry := capEnv(t)
	id := confidentialClient(t, env.store, capPlatform, CapSuppressionWrite)
	rr := httptest.NewRecorder()
	if _, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, capPlatform, rr, routedReq(serviceToken(t, env, id, capPlatform), capPlatform)); ok || rr.Code != http.StatusForbidden {
		t.Errorf("suppression:write on tenant create: ok=%v status=%d, want 403", ok, rr.Code)
	}
}

// Over HTTP, a platform:admin token reaches the IAM admin routes that refuse
// other service tokens.
func TestPlatformAdminToken_ListsUsersOverHTTP(t *testing.T) {
	env, _, _ := capabilityAPIEnv(t)
	full := confidentialClient(t, env.store, harnessTenantID, CapPlatformAdmin)
	plain := confidentialClient(t, env.store, harnessTenantID)
	for _, c := range []struct {
		client string
		want   int
	}{{full, http.StatusOK}, {plain, http.StatusForbidden}} {
		resp := doReq(t, env, http.MethodGet, "/admin/users", serviceToken(t, env, c.client, harnessTenantID), "")
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("client %s: GET /admin/users = %d, want %d", c.client, resp.StatusCode, c.want)
		}
	}
}

// The switch to public and the capability drop are one write: when the drop
// fails, the client stays confidential and keeps its capabilities.
func TestCapabilities_PublicSwitchIsAtomic(t *testing.T) {
	env, tok, _ := capabilityAPIEnv(t)
	id := confidentialClient(t, env.store, harnessTenantID, CapPlatformAdmin)
	if _, err := env.store.db.Exec(`CREATE TRIGGER keep_caps BEFORE DELETE ON client_capabilities BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	resp := doReq(t, env, http.MethodPut, "/admin/clients/"+id, tok, `{"public":true}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", resp.StatusCode)
	}
	c, err := env.store.GetClient(id)
	if err != nil || c.Public {
		t.Errorf("client = %+v, %v; want it still confidential", c, err)
	}
	if got, _ := env.store.ClientCapabilities(id); !slices.Equal(got, []string{CapPlatformAdmin}) {
		t.Errorf("caps = %v, want [platform:admin]", got)
	}
}

// What a leaked platform:admin secret could do is in the audit log with the
// client as actor (#35).
func TestIAMAdminAudit_NamesTheClient(t *testing.T) {
	env, _, log := capabilityAPIEnv(t)
	svc := confidentialClient(t, env.store, harnessTenantID, CapPlatformAdmin)
	tok := serviceToken(t, env, svc, harnessTenantID)
	u := seedUser(t, env, "u@example.com", "password-1", "U")
	victim := confidentialClient(t, env.store, harnessTenantID)

	for _, c := range []struct {
		method, path, body string
		action             audit.Action
		targetID, detail   string
	}{
		{http.MethodPut, "/admin/users/" + u.ID, `{"role":"admin"}`, audit.ActionUserRoleChange, u.ID, "role user -> admin"},
		{http.MethodDelete, "/admin/users/" + u.ID, "", audit.ActionUserDelete, u.ID, ""},
		{http.MethodPost, "/clients", `{"name":"new","redirect_uris":["https://a.example/cb"]}`, audit.ActionClientCreate, "", "public=false can_create_tenants=false can_use_admin_api=false redirect_uris=[https://a.example/cb] api_key_scopes=[]"},
		{http.MethodPut, "/admin/clients/" + victim, `{"redirect_uris":["https://evil.example/cb"]}`, audit.ActionClientUpdate, victim, "redirect_uris [] -> [https://evil.example/cb]"},
		{http.MethodDelete, "/admin/clients/" + victim, "", audit.ActionClientDelete, victim, ""},
	} {
		resp := doReq(t, env, c.method, c.path, tok, c.body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			t.Errorf("%s %s = %d", c.method, c.path, resp.StatusCode)
			continue
		}
		got, err := log.Query(harnessTenantID, string(c.action), 10)
		if err != nil || len(got) != 1 || got[0].Actor != "client:svc" || got[0].ActorID != svc || got[0].Detail != c.detail ||
			got[0].TargetID == "" || (c.targetID != "" && got[0].TargetID != c.targetID) {
			t.Errorf("%s: audit = %+v, %v", c.action, got, err)
		}
	}
}

// A name change alone is no role change.
func TestIAMAdminAudit_RenameIsNoRoleChange(t *testing.T) {
	env, tok, log := capabilityAPIEnv(t)
	u := seedUser(t, env, "u@example.com", "password-1", "U")
	resp := doReq(t, env, http.MethodPut, "/admin/users/"+u.ID, tok, `{"name":"New"}`)
	resp.Body.Close()
	if got, _ := log.Query(harnessTenantID, string(audit.ActionUserRoleChange), 10); len(got) != 0 {
		t.Errorf("audit = %+v, want none", got)
	}
}

func TestAdminClientByID_RefusesStackedSubPaths(t *testing.T) {
	env, tok, _ := capabilityAPIEnv(t)
	id := confidentialClient(t, env.store, harnessTenantID)
	before, _ := env.store.GetClient(id)
	resp := doReq(t, env, http.MethodPost, "/admin/clients/"+id+"/capabilities/secret", tok, "")
	resp.Body.Close()
	after, _ := env.store.GetClient(id)
	if resp.StatusCode != http.StatusBadRequest || before.SecretHash != after.SecretHash {
		t.Errorf("status = %d, rotated = %v; want 400 and no rotation", resp.StatusCode, before.SecretHash != after.SecretHash)
	}
}
