package iam

// #429: the admin guards accept only tokens issued for the admin API. A user
// token must carry aud = the tenant issuer (password login without client_id,
// what the admin UI gets); a token minted for an app client (aud = client_id)
// is rejected with 401, so an app that leaks an admin's token cannot replay it
// against /admin or /platform/admin. Service tokens keep aud = their own
// client_id and their existing own-tenant / caps rules.

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// adminGuard adapts the three admin guards to one signature for table tests.
type adminGuard struct {
	name  string
	check func(*TokenRegistry, *Store, string, http.ResponseWriter, *http.Request) (*User, bool)
}

var adminGuards = []adminGuard{
	{"CheckAdmin", CheckAdmin},
	{"CheckAdminCrossTenant", CheckAdminCrossTenant},
	{"CheckPlatformAdminOrTenantCreator", CheckPlatformAdminOrTenantCreator},
}

// seedPlatformAdmin creates an admin in the platform tenant "plat".
func seedPlatformAdmin(t *testing.T, env *testEnv) *User {
	t.Helper()
	platStore := env.store.ForTenant("plat")
	if err := platStore.SeedAdmin("padmin@test.com", "pass", "PAdmin"); err != nil {
		t.Fatal(err)
	}
	u, err := platStore.GetUserByEmail("padmin@test.com")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// signAdminClaims signs claims the server never mints (array aud, missing
// aud) as a valid, unexpired token of env's issuer.
func signAdminClaims(t *testing.T, env *testEnv, claims jwt.MapClaims) string {
	t.Helper()
	claims["iss"] = env.tokens.Issuer()
	claims["exp"] = time.Now().Add(time.Hour).Unix()
	return signClaims(t, env.tokens, claims)
}

func userClaims(u *User, tid string, aud interface{}) jwt.MapClaims {
	c := jwt.MapClaims{"sub": u.ID, "email": u.Email, "role": u.Role, "tid": tid}
	if aud != nil {
		c["aud"] = aud
	}
	return c
}

// runGuard calls guard with token, routed to routeTenant (plat when empty).
func runGuard(env *testEnv, g adminGuard, token, routeTenant string) (*httptest.ResponseRecorder, *User, bool) {
	if routeTenant == "" {
		routeTenant = "plat"
	}
	rr := httptest.NewRecorder()
	user, ok := g.check(NewStaticTokenRegistry(env.tokens), env.store, "plat", rr, routedReq(token, routeTenant))
	return rr, user, ok
}

func assertAudienceRejected(t *testing.T, rr *httptest.ResponseRecorder, ok bool) {
	t.Helper()
	if ok {
		t.Fatal("guard accepted a token not issued for the admin API")
	}
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401; body=%s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "invalid_token") || !strings.Contains(body, "audience") {
		t.Errorf("body = %s, want invalid_token naming the audience", body)
	}
}

// An admin's token issued to an app client is rejected by every guard.
func TestAdminGuards_RejectAppAudience(t *testing.T) {
	for _, g := range adminGuards {
		t.Run(g.name, func(t *testing.T) {
			env := newHandlerEnv(t)
			padmin := seedPlatformAdmin(t, env)
			token, err := env.tokens.CreateAccessToken(padmin, "app-x", "plat")
			if err != nil {
				t.Fatal(err)
			}
			rr, user, ok := runGuard(env, g, token, "")
			assertAudienceRejected(t, rr, ok)
			if user != nil {
				t.Errorf("user = %v, want nil", user)
			}
		})
	}
}

// The admin UI's token (aud = tenant issuer) still passes every guard.
func TestAdminGuards_AcceptIssuerAudience(t *testing.T) {
	for _, g := range adminGuards {
		t.Run(g.name, func(t *testing.T) {
			env := newHandlerEnv(t)
			padmin := seedPlatformAdmin(t, env)
			token, err := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "plat")
			if err != nil {
				t.Fatal(err)
			}
			rr, user, ok := runGuard(env, g, token, "")
			if !ok {
				t.Fatalf("issuer-audience admin token rejected: %d %s", rr.Code, rr.Body.String())
			}
			if user == nil || user.ID != padmin.ID {
				t.Errorf("user = %v, want platform admin", user)
			}
		})
	}
}

// Token shapes the server never mints. Array aud: jwt.WithAudience would accept
// a token if ANY entry matched; the admin API demands aud to name it alone, so
// a token shared with an app (issuer + client_id) is rejected. A one-element
// array naming the issuer is the same audience as the plain string.
func TestAdminGuards_AudienceShapes(t *testing.T) {
	cases := []struct {
		name   string
		aud    func(issuer string) interface{}
		accept bool
	}{
		{"array issuer only", func(iss string) interface{} { return []string{iss} }, true},
		{"array issuer plus client", func(iss string) interface{} { return []string{iss, "app-x"} }, false},
		{"array client plus issuer", func(iss string) interface{} { return []string{"app-x", iss} }, false},
		{"empty array", func(string) interface{} { return []string{} }, false},
		{"missing aud", func(string) interface{} { return nil }, false},
		{"empty string", func(string) interface{} { return "" }, false},
		{"other issuer", func(string) interface{} { return "http://other-issuer" }, false},
		{"issuer with trailing slash", func(iss string) interface{} { return iss + "/" }, false},
	}
	for _, g := range adminGuards {
		for _, tc := range cases {
			t.Run(g.name+"/"+tc.name, func(t *testing.T) {
				env := newHandlerEnv(t)
				padmin := seedPlatformAdmin(t, env)
				token := signAdminClaims(t, env, userClaims(padmin, "plat", tc.aud(env.tokens.Issuer())))
				rr, _, ok := runGuard(env, g, token, "")
				if tc.accept {
					if !ok {
						t.Fatalf("rejected: %d %s", rr.Code, rr.Body.String())
					}
					return
				}
				assertAudienceRejected(t, rr, ok)
			})
		}
	}
}

// The login ID token carries aud = issuer too; it stays rejected (#362).
func TestAdminGuards_RejectLoginIDToken(t *testing.T) {
	for _, g := range adminGuards {
		t.Run(g.name, func(t *testing.T) {
			env := newHandlerEnv(t)
			padmin := seedPlatformAdmin(t, env)
			idToken, err := env.tokens.CreateIDToken(padmin, env.tokens.Issuer(), "", "plat", time.Now().Unix())
			if err != nil {
				t.Fatal(err)
			}
			rr, _, ok := runGuard(env, g, idToken, "")
			if ok || rr.Code != http.StatusUnauthorized {
				t.Fatalf("ID token: ok=%v status=%d, want 401", ok, rr.Code)
			}
		})
	}
}

// A platform admin keeps cross-tenant access with the admin UI token, but not
// with an app token.
func TestCheckAdmin_PlatformAdminCrossTenantByAudience(t *testing.T) {
	env := newHandlerEnv(t)
	padmin := seedPlatformAdmin(t, env)
	admin := adminGuards[0]

	good, _ := env.tokens.CreateAccessToken(padmin, env.tokens.Issuer(), "plat")
	if rr, _, ok := runGuard(env, admin, good, "demo"); !ok {
		t.Fatalf("issuer token lost cross-tenant access: %d %s", rr.Code, rr.Body.String())
	}

	bad, _ := env.tokens.CreateAccessToken(padmin, "app-x", "plat")
	rr, _, ok := runGuard(env, admin, bad, "demo")
	assertAudienceRejected(t, rr, ok)
}

// A tenant admin's token issued to that tenant's own app is no admin token.
func TestCheckAdmin_TenantAdminOwnAppAudienceRejected(t *testing.T) {
	env := newHandlerEnv(t)
	demo := env.store.ForTenant("demo")
	if err := demo.SeedAdmin("tadmin@demo.com", "pass", "TAdmin"); err != nil {
		t.Fatal(err)
	}
	tadmin, _ := demo.GetUserByEmail("tadmin@demo.com")
	client, _, err := demo.CreateClient("Demo App", []string{"https://demo/cb"})
	if err != nil {
		t.Fatal(err)
	}
	token, _ := env.tokens.CreateAccessToken(tadmin, client.ID, "demo")
	rr, _, ok := runGuard(env, adminGuards[0], token, "demo")
	assertAudienceRejected(t, rr, ok)
}

// Service tokens are bound to their own client_id as audience, as minted.
func TestAdminGuards_ServiceTokenAudience(t *testing.T) {
	env := newHandlerEnv(t)
	grantServiceClient(t, env.store, "plat", "svc")
	if err := env.store.ForTenant("plat").SetClientCanCreateTenants("svc", true); err != nil {
		t.Fatal(err)
	}
	own, _ := env.tokens.CreateServiceToken("svc", "svc", "plat", []string{"tenant:create"})
	if rr, _, ok := runGuard(env, adminGuards[0], own, ""); !ok {
		t.Fatalf("CheckAdmin rejected own-tenant service token: %d %s", rr.Code, rr.Body.String())
	}
	if rr, _, ok := runGuard(env, adminGuards[2], own, ""); !ok {
		t.Fatalf("CheckPlatformAdminOrTenantCreator rejected capable service token: %d %s", rr.Code, rr.Body.String())
	}

	// A client_credentials token whose aud names anything but its own client
	// (here: the admin audience of user tokens) is not a service token we mint.
	for _, aud := range []interface{}{env.tokens.Issuer(), "other-svc", []string{"svc", "app-x"}} {
		forged := signAdminClaims(t, env, jwt.MapClaims{
			"sub": "svc", "aud": aud, "tid": "plat", "type": "client_credentials",
			"caps": []string{"tenant:create"},
		})
		for _, i := range []int{0, 2} {
			rr, _, ok := runGuard(env, adminGuards[i], forged, "")
			assertAudienceRejected(t, rr, ok)
		}
	}
}

// A service token minted by the real /token endpoint passes both the
// tenant-creator guard (with its cap) and its own tenant's CheckAdmin.
func TestAdminGuards_MintedServiceTokenStillWorks(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID // caps only in the platform tenant (#373)
	c, secret, err := env.store.CreateClient("Capable", []string{"https://app/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetClientCanCreateTenants(c.ID, true); err != nil {
		t.Fatal(err)
	}
	grant := true
	if _, _, err := env.store.ChangeClient(c.ID, ClientUpdate{CanUseAdminAPI: &grant}); err != nil {
		t.Fatal(err)
	}
	resp := postFormBody(t, env, "/token", fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", c.ID, secret))
	token := readJSON(t, resp)["access_token"].(string)

	registry := NewStaticTokenRegistry(env.tokens)
	for _, g := range []adminGuard{adminGuards[0], adminGuards[2]} {
		rr := httptest.NewRecorder()
		if _, ok := g.check(registry, env.store, harnessTenantID, rr, routedReq(token, harnessTenantID)); !ok {
			t.Errorf("%s rejected minted service token: %d %s", g.name, rr.Code, rr.Body.String())
		}
	}
}

// --- real HTTP routes of the tenant /admin API ---

func loginToken(t *testing.T, env *testEnv, body string) map[string]any {
	t.Helper()
	resp := postJSON(t, env, "/login", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	return readJSON(t, resp)
}

func postFormBody(t *testing.T, env *testEnv, path, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(env.srv.URL+path, "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s status = %d", path, resp.StatusCode)
	}
	return resp
}

// A tenant admin who signs in to an app of the tenant (login with client_id)
// gets a token the tenant's /admin endpoints refuse; nothing is read or
// changed. The same admin's password-login token without client_id (the
// admin UI) keeps working.
func TestAdminRoutes_RejectAppTokenOfTenantAdmin(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.SeedAdmin("admin@test.com", "adminpass", "Admin")
	victim, err := env.store.CreateUser("victim@test.com", "victimpass", "Victim")
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := env.store.CreateClient("Tenant App", []string{"https://app/cb"})
	if err != nil {
		t.Fatal(err)
	}

	appTok := loginToken(t, env, fmt.Sprintf(`{"email":"admin@test.com","password":"adminpass","client_id":%q}`, client.ID))["access_token"].(string)

	for _, rq := range []struct{ method, path string }{
		{"GET", "/admin/users"},
		{"GET", "/admin/users/" + victim.ID},
		{"GET", "/admin/clients"},
		{"DELETE", "/admin/users/" + victim.ID},
		{"DELETE", "/admin/clients/" + client.ID},
	} {
		resp := doReq(t, env, rq.method, rq.path, appTok, "")
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		body := string(raw)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "invalid_token") {
			t.Errorf("%s %s with app token: %d %s, want 401 invalid_token", rq.method, rq.path, resp.StatusCode, body)
		}
		if strings.Contains(body, "victim@test.com") || strings.Contains(body, client.ID) {
			t.Errorf("%s %s leaked data: %s", rq.method, rq.path, body)
		}
	}
	if _, err := env.store.GetUserByID(victim.ID); err != nil {
		t.Errorf("victim deleted by app token: %v", err)
	}
	if _, err := env.store.GetClient(client.ID); err != nil {
		t.Errorf("client deleted by app token: %v", err)
	}

	adminTok := loginToken(t, env, `{"email":"admin@test.com","password":"adminpass"}`)["access_token"].(string)
	resp := doReq(t, env, "GET", "/admin/users", adminTok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("admin UI token: GET /admin/users = %d, want 200", resp.StatusCode)
	}
}

// Refresh requires the client_id the refresh token was issued to (#215), so a
// refreshed token always carries that app audience and stays refused.
func TestAdminRoutes_RejectRefreshedAppToken(t *testing.T) {
	env := newHandlerEnv(t)
	env.store.SeedAdmin("admin@test.com", "adminpass", "Admin")
	client, secret, err := env.store.CreateClient("Tenant App", []string{"https://app/cb"})
	if err != nil {
		t.Fatal(err)
	}
	login := loginToken(t, env, fmt.Sprintf(`{"email":"admin@test.com","password":"adminpass","client_id":%q}`, client.ID))

	resp := postFormBody(t, env, "/token", fmt.Sprintf("grant_type=refresh_token&refresh_token=%s&client_id=%s&client_secret=%s",
		login["refresh_token"], client.ID, secret))
	refreshed := readJSON(t, resp)["access_token"].(string)

	r := doReq(t, env, "GET", "/admin/users", refreshed, "")
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Errorf("refreshed app token: GET /admin/users = %d, want 401", r.StatusCode)
	}
}
