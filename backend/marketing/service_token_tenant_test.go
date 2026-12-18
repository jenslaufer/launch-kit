package marketing

// End-to-end guard for #297 on the marketing admin path: a service
// (client_credentials) token may write to its OWN tenant's admin endpoints,
// but a platform-tenant service token must NOT reach another tenant's admin
// endpoints via the platform-admin bypass.

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
)

// postContact issues POST /admin/contacts with the given Bearer token.
func postContact(t *testing.T, env *testHandlerEnv, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/contacts", strings.NewReader(`{"email":"lead@example.com","name":"Lead"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// A tenant-scoped service token writing to its OWN tenant succeeds — this is
// the legitimate M2M integration pattern and must keep working.
func TestMarketingAdmin_ServiceToken_SameTenant_CreatesContact(t *testing.T) {
	env := newHandlerEnv(t)
	svc := &iam.Client{ID: "demo-svc", SecretHash: "unused", Name: "demo-svc", RedirectURIs: []string{}, CanUseAdminAPI: true}
	if err := env.iamStore.CreateClientWithID(svc); err != nil {
		t.Fatal(err)
	}

	// Token belongs to the harness tenant the request routes through.
	token, err := env.tokens.CreateServiceToken("demo-svc", "demo-svc", harnessTenantID, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := postContact(t, env, token)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201; body = %s", resp.StatusCode, b)
	}
}

// A PLATFORM-tenant service token routed to a different tenant must be denied
// 403 — the core #297 fix. The request routes through harnessTenantID, but the
// token's tenant is the platform tenant.
func TestMarketingAdmin_PlatformServiceToken_CrossTenant_Forbidden(t *testing.T) {
	env := newHandlerEnv(t)
	platformTID := "platform-tid"
	env.mktHandler.PlatformTenantID = platformTID

	token, err := env.tokens.CreateServiceToken("plat-svc", "plat-svc", platformTID, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := postContact(t, env, token)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403; body = %s", resp.StatusCode, b)
	}

	// The cross-tenant write must not have created anything.
	contacts, err := env.store.ListContactsWithSegments()
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 0 {
		t.Fatalf("cross-tenant service token wrote %d contacts, want 0", len(contacts))
	}
}
