package iam

// Tests for #297: a service (client_credentials) token must only ever act on
// its OWN tenant. Unlike a human platform admin, it gets NO platform-admin
// cross-tenant bypass — a token minted by the platform tenant must not gain
// write access to other tenants' admin endpoints via CheckAdmin. The one
// exception is a platform-tenant client granted platform:admin (#35), tested
// in platform_capability_test.go.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jenslaufer/launch-kit/tenantctx"
)

// routedReq builds an admin request whose Bearer token is `token` and whose
// routed tenant (as tenant.Middleware would set it) is `routeTenant`.
func routedReq(token, routeTenant string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/admin/contacts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	ctx := tenantctx.WithSlug(tenantctx.WithID(context.Background(), routeTenant), routeTenant)
	return req.WithContext(ctx)
}

// A tenant-scoped service token acting on its OWN tenant is authorized. This
// guards the legitimate M2M path (e.g. demo-backend-service writing contacts
// to tenant `demo`) against a regression.
func TestCheckAdmin_ServiceToken_SameTenant_Succeeds(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)
	grantServiceClient(t, env.store, "demo", "demo-svc")

	token, err := env.tokens.CreateServiceToken("demo-svc", "demo-svc", "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := routedReq(token, "demo")
	rr := httptest.NewRecorder()

	user, ok := CheckAdmin(registry, env.store, "platform-tid", rr, req)
	if !ok {
		t.Fatalf("same-tenant service token rejected; status=%d body=%s", rr.Code, rr.Body.String())
	}
	if user != nil {
		t.Errorf("service-token branch must return nil user, got %v", user)
	}
}

// A PLATFORM-tenant service token routed to a DIFFERENT tenant must be denied
// 403 — this is the #297 cross-tenant bypass. Before the fix, the platform-admin
// shortcut in validateTenantAccess authorized it for any routed tenant.
func TestCheckAdmin_ServiceToken_PlatformTenant_CrossTenant_Denied(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	token, err := env.tokens.CreateServiceToken("plat-svc", "plat-svc", "platform-tid", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := routedReq(token, "demo") // routed to a tenant other than the token's own
	rr := httptest.NewRecorder()

	user, ok := CheckAdmin(registry, env.store, "platform-tid", rr, req)
	if ok {
		t.Fatal("platform-tenant service token gained cross-tenant admin access (#297)")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
	if user != nil {
		t.Errorf("user = %v, want nil", user)
	}
}

// A tenant-A service token routed to tenant B is denied 403 too (token tenant
// mismatch, no platform involvement).
func TestCheckAdmin_ServiceToken_ForeignTenant_CrossTenant_Denied(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	token, err := env.tokens.CreateServiceToken("a-svc", "a-svc", "tenant-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := routedReq(token, "tenant-b")
	rr := httptest.NewRecorder()

	if _, ok := CheckAdmin(registry, env.store, "platform-tid", rr, req); ok {
		t.Fatal("tenant-a service token gained access to tenant-b")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}

// A human platform-admin (USER token) retains cross-tenant admin access — the
// fix must NOT change user-token behavior.
func TestCheckAdmin_UserPlatformAdmin_CrossTenant_StillSucceeds(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	platStore := env.store.ForTenant("platform-tid")
	if err := platStore.SeedAdmin("padmin@test.com", "pass", "PAdmin"); err != nil {
		t.Fatal(err)
	}
	padmin, err := platStore.GetUserByEmail("padmin@test.com")
	if err != nil {
		t.Fatal(err)
	}
	token, err := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "platform-tid")
	if err != nil {
		t.Fatal(err)
	}
	req := routedReq(token, "demo") // cross-tenant
	rr := httptest.NewRecorder()

	user, ok := CheckAdmin(registry, env.store, "platform-tid", rr, req)
	if !ok {
		t.Fatalf("platform-admin user lost cross-tenant access; status=%d body=%s", rr.Code, rr.Body.String())
	}
	if user == nil || user.Email != "padmin@test.com" {
		t.Errorf("unexpected user: %v", user)
	}
}
