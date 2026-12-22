package iam

// Tests for the machine-to-machine "super-token" capability (#228):
// - CreateServiceToken emits caps:["tenant:create"] only for capable clients.
// - CheckPlatformAdminOrTenantCreator accepts capable platform clients AND
//   platform user-admins; rejects every other combination.
// - /clients (CreateClient) refuses service tokens, blocking self-escalation.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- /token mint carries caps for capable clients ---

func TestTokenClientCredentialsCapableClientGetsCapsClaim(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID // caps only in the platform tenant (#373)

	client, secret, err := env.store.CreateClient("Capable", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetClientCanCreateTenants(client.ID, true); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", client.ID, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d body = %s", resp.StatusCode, raw)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)

	caps := capsFromJWT(t, tok.AccessToken)
	if len(caps) != 1 || caps[0] != "tenant:create" {
		t.Fatalf("caps = %v, want [tenant:create]", caps)
	}
}

func TestTokenClientCredentialsNonCapableClientHasNoCapsClaim(t *testing.T) {
	env := newHandlerEnv(t)

	client, secret, err := env.store.CreateClient("Plain", []string{"http://localhost/cb"})
	if err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", client.ID, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)

	claims := decodeJWTBody(t, tok.AccessToken)
	if _, present := claims["caps"]; present {
		t.Fatalf("non-capable token should not carry caps claim, got %v", claims["caps"])
	}
}

// --- CheckPlatformAdminOrTenantCreator ---

func TestCheckPlatformAdminOrTenantCreator_ServiceTokenWithCap(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	if err := env.store.ForTenant("plat").CreateClientWithID(&Client{ID: "capable-client", SecretHash: "unused", Name: "capable", RedirectURIs: []string{}, CanCreateTenants: true}); err != nil {
		t.Fatal(err)
	}
	token, err := env.tokens.CreateServiceToken("capable-client", "capable-client", "plat", []string{"tenant:create"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	user, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req)
	if !ok {
		t.Fatalf("expected ok=true, body=%s", rr.Body.String())
	}
	if user == nil || !user.Service || user.ID != "capable-client" || user.Role == "admin" {
		t.Errorf("user = %+v, want the client as principal without the admin role", user)
	}

	// The stored client decides: an issued token stops working once the
	// client loses the right, and once it is gone.
	s := env.store.ForTenant("plat")
	refused := func(when string) {
		t.Helper()
		rr := httptest.NewRecorder()
		if _, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req); ok || rr.Code != http.StatusForbidden {
			t.Errorf("%s: ok=%v status=%d, want 403", when, ok, rr.Code)
		}
	}
	if err := s.SetClientCanCreateTenants("capable-client", false); err != nil {
		t.Fatal(err)
	}
	refused("right revoked")
	if err := s.DeleteClient("capable-client"); err != nil {
		t.Fatal(err)
	}
	refused("client deleted")
}

func TestCheckPlatformAdminOrTenantCreator_ServiceTokenWithoutCap(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// No caps → must 403, even when tid matches platform.
	token, err := env.tokens.CreateServiceToken("kanban-m2m", "kanban-m2m", "plat", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req)
	if ok {
		t.Fatal("expected false for non-capable service token")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}

func TestCheckPlatformAdminOrTenantCreator_ServiceTokenWrongTenant(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	// Token has caps but tid != platformTenantID.
	token, err := env.tokens.CreateServiceToken("capable", "capable", "other-tenant", []string{"tenant:create"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req)
	if ok {
		t.Fatal("expected false when tid != platformTenantID")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}

func TestCheckPlatformAdminOrTenantCreator_UserAdminValid(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	platStore := env.store.ForTenant("plat")
	platStore.SeedAdmin("padmin@test.com", "pass", "PAdmin")
	padmin, _ := platStore.GetUserByEmail("padmin@test.com")
	token, _ := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "plat")

	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	user, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req)
	if !ok {
		t.Fatalf("expected ok=true for platform admin, body=%s", rr.Body.String())
	}
	if user == nil || user.Email != "padmin@test.com" {
		t.Errorf("expected platform admin user, got %v", user)
	}
}

func TestCheckPlatformAdminOrTenantCreator_NonAdminUser(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)

	user := &User{ID: "u1", Email: "u1@test.com", Name: "U", Role: "user"}
	token, _ := env.tokens.CreateAccessToken(user, env.tokens.Issuer(), "plat")

	req := httptest.NewRequest(http.MethodPost, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	_, ok := CheckPlatformAdminOrTenantCreator(registry, env.store, "plat", rr, req)
	if ok {
		t.Fatal("expected false for non-admin user")
	}
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}

// --- /clients refuses service tokens (no self-escalation) ---

func TestCreateClientServiceTokenCannotEscalate(t *testing.T) {
	env := newHandlerEnv(t)

	// Mint a service token via /token (any client_credentials grant).
	client, secret, _ := env.store.CreateClient("Helper", []string{"http://localhost/cb"})
	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", client.ID, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if tok.AccessToken == "" {
		t.Fatal("no service token minted")
	}

	// Attempt to create a NEW client with can_create_tenants=true using the
	// service token. Must be 403 — only human admins can mint capable clients.
	create := doReq(t, env, "POST", "/clients", tok.AccessToken, `{"name":"Escalator","redirect_uris":["https://x/cb"],"can_create_tenants":true}`)
	defer create.Body.Close()

	if create.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(create.Body)
		t.Fatalf("status = %d, want 403, body = %s", create.StatusCode, raw)
	}
}

// --- helpers ---

func decodeJWTBody(t *testing.T, token string) map[string]interface{} {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("malformed JWT: %s", token)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return claims
}

func capsFromJWT(t *testing.T, token string) []string {
	t.Helper()
	claims := decodeJWTBody(t, token)
	raw, ok := claims["caps"]
	if !ok {
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		t.Fatalf("caps not an array: %T", raw)
	}
	caps := make([]string, 0, len(arr))
	for _, v := range arr {
		s, _ := v.(string)
		caps = append(caps, s)
	}
	return caps
}
