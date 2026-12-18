package iam

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An ID token proves a login to the client; it is no API credential (#362).
func TestValidateAccessTokenRejectsIDToken(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "admin"}

	idToken, err := ts.CreateIDToken(user, "aud", "", "t1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.ValidateAccessToken(idToken, ""); !errors.Is(err, ErrIDTokenAsBearer) {
		t.Errorf("ID token: err = %v, want ErrIDTokenAsBearer", err)
	}

	accessToken, _ := ts.CreateAccessToken(user, "aud", "t1")
	if _, err := ts.ValidateAccessToken(accessToken, ""); err != nil {
		t.Errorf("access token rejected: %v", err)
	}
}

// adminTokens logs the seeded admin in and mints an ID token for the same
// user, tenant and audience.
func adminTokens(t *testing.T, env *testEnv) (access, id string) {
	t.Helper()
	access = adminToken(t, env)
	admin, err := env.store.GetUserByEmail("admin@test.com")
	if err != nil {
		t.Fatal(err)
	}
	id, err = env.tokens.CreateIDToken(admin, "aud", "", harnessTenantID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return access, id
}

func TestBearerRejectsIDToken(t *testing.T) {
	env := newHandlerEnv(t)
	access, id := adminTokens(t, env)

	for _, path := range []string{"/userinfo", "/admin/users"} {
		resp := doReq(t, env, "GET", path, id, "")
		body := readJSON(t, resp)
		if resp.StatusCode != http.StatusUnauthorized || body["error"] != "invalid_token" {
			t.Errorf("%s with ID token: status = %d, body = %v, want 401 invalid_token", path, resp.StatusCode, body)
		}

		resp = doReq(t, env, "GET", path, access, "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s with access token: status = %d, want 200", path, resp.StatusCode)
		}
	}

	// requireAuth: a wrong current password is 400 or 401 with another error,
	// but never invalid_token for an access token.
	body := `{"current_password":"wrong","new_password":"newsecret12"}`
	resp := doReq(t, env, "POST", "/password", id, body)
	if got := readJSON(t, resp); resp.StatusCode != http.StatusUnauthorized || got["error"] != "invalid_token" {
		t.Errorf("/password with ID token: status = %d, body = %v, want 401 invalid_token", resp.StatusCode, got)
	}
	resp = doReq(t, env, "POST", "/password", access, body)
	if got := readJSON(t, resp); got["error"] == "invalid_token" {
		t.Errorf("/password with access token: body = %v, token rejected", got)
	}
}

// The platform guards take the token's own tenant key (useRequestSlug false).
func TestCheckAdminCrossTenantRejectsIDToken(t *testing.T) {
	env := newHandlerEnv(t)
	registry := NewStaticTokenRegistry(env.tokens)
	platStore := env.store.ForTenant("plat")
	platStore.SeedAdmin("padmin@test.com", "pass", "PAdmin")
	padmin, _ := platStore.GetUserByEmail("padmin@test.com")
	token, _ := env.tokens.CreateIDToken(padmin, "aud", "", "plat", 0)

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()

	if _, ok := CheckAdminCrossTenant(registry, env.store, "plat", rr, req); ok {
		t.Fatal("platform admin ID token accepted")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
}
