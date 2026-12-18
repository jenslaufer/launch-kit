package iam

// A client's service tokens reach the tenant's admin API (marketing,
// branding) only while the client holds can_use_admin_api. The check reads
// the client at request time, so revoking the grant or deleting the client
// takes effect at once, also for tokens already issued.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

func seedServiceClient(t *testing.T, env *testEnv, tenantID string, adminAPI bool) *Client {
	t.Helper()
	c := &Client{Name: "svc", RedirectURIs: []string{"https://svc.example/cb"}, CanUseAdminAPI: adminAPI}
	if _, err := env.store.ForTenant(tenantID).AddClient(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func checkAdminAs(t *testing.T, env *testEnv, clientID, tenantID string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	token, err := env.tokens.CreateServiceToken(clientID, clientID, tenantID, nil)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	_, ok := CheckAdmin(NewStaticTokenRegistry(env.tokens), env.store, "platform-tid", rr, routedReq(token, tenantID))
	return rr, ok
}

func TestCheckAdmin_ServiceToken_WithGrant_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	c := seedServiceClient(t, env, "demo", true)
	if rr, ok := checkAdminAs(t, env, c.ID, "demo"); !ok {
		t.Fatalf("granted client rejected: %d %s", rr.Code, rr.Body.String())
	}
}

func TestCheckAdmin_ServiceToken_WithoutGrant_Forbidden(t *testing.T) {
	env := newHandlerEnv(t)
	c := seedServiceClient(t, env, "demo", false)
	rr, ok := checkAdminAs(t, env, c.ID, "demo")
	if ok || rr.Code != http.StatusForbidden {
		t.Fatalf("ok=%v status=%d, want 403", ok, rr.Code)
	}
}

// Revoking the grant stops a token issued before the revocation.
func TestCheckAdmin_ServiceToken_RevokedGrantStopsIssuedToken(t *testing.T) {
	env := newHandlerEnv(t)
	c := seedServiceClient(t, env, "demo", true)
	token, _ := env.tokens.CreateServiceToken(c.ID, c.ID, "demo", nil)
	f := false
	if _, _, err := env.store.ForTenant("demo").ChangeClient(c.ID, ClientUpdate{CanUseAdminAPI: &f}); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	if _, ok := CheckAdmin(NewStaticTokenRegistry(env.tokens), env.store, "platform-tid", rr, routedReq(token, "demo")); ok {
		t.Fatal("token kept admin access after the grant was revoked")
	}
}

// A deleted client's tokens lose admin access at once.
func TestCheckAdmin_ServiceToken_DeletedClient_Unauthorized(t *testing.T) {
	env := newHandlerEnv(t)
	rr, ok := checkAdminAs(t, env, "gone-client", "demo")
	if ok || rr.Code != http.StatusUnauthorized {
		t.Fatalf("ok=%v status=%d, want 401", ok, rr.Code)
	}
}

// A grant in tenant A does not open tenant B (#297 still holds).
func TestCheckAdmin_ServiceToken_GrantIsTenantBound(t *testing.T) {
	env := newHandlerEnv(t)
	c := seedServiceClient(t, env, "tenant-a", true)
	token, _ := env.tokens.CreateServiceToken(c.ID, c.ID, "tenant-a", nil)
	rr := httptest.NewRecorder()
	if _, ok := CheckAdmin(NewStaticTokenRegistry(env.tokens), env.store, "platform-tid", rr, routedReq(token, "tenant-b")); ok || rr.Code != http.StatusForbidden {
		t.Fatalf("ok=%v status=%d, want 403", ok, rr.Code)
	}
}

// The admin API sets the grant on create and update; public clients cannot
// carry it, and each change is audited.
func TestClientAdminAPIGrant_CreateUpdateAndAudit(t *testing.T) {
	env := newHandlerEnv(t)
	log := withAuditLog(t, env)
	tok := adminToken(t, env)

	m := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"bot","redirect_uris":["https://bot.example/cb"],"can_use_admin_api":true}`))
	id, _ := m["client_id"].(string)
	if id == "" || m["can_use_admin_api"] != true {
		t.Fatalf("create response = %v", m)
	}
	if stored, _ := env.store.GetClient(id); stored == nil || !stored.CanUseAdminAPI {
		t.Fatal("grant not stored")
	}

	wantStatus(t, putClient(t, env, tok, id, `{"can_use_admin_api":false}`), http.StatusOK)
	if stored, _ := env.store.GetClient(id); stored.CanUseAdminAPI {
		t.Error("grant not revoked")
	}
	found := false
	for _, e := range auditEntries(t, log, audit.ActionClientCapabilityChange) {
		found = found || e.Detail == "can_use_admin_api true -> false"
	}
	if !found {
		t.Error("no audit entry for the revocation")
	}

	r := doReq(t, env, "POST", "/clients", tok, `{"name":"spa","redirect_uris":["https://spa.example/cb"],"public":true,"can_use_admin_api":true}`)
	wantStatus(t, r, http.StatusBadRequest)
	wantStatus(t, putClient(t, env, tok, id, `{"public":true,"can_use_admin_api":true}`), http.StatusBadRequest)
}

// New clients get no grant unless asked for.
func TestClientAdminAPIGrant_DefaultOff(t *testing.T) {
	env := newHandlerEnv(t)
	id, _ := createTestClient(t, env, adminToken(t, env), `{"name":"app","redirect_uris":["https://app.example/cb"]}`)
	if stored, _ := env.store.GetClient(id); stored == nil || stored.CanUseAdminAPI {
		t.Error("new client got the admin API grant by default")
	}
}
