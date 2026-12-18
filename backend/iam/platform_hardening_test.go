package iam

// #373: tenant:create caps only for platform-tenant clients, and client admin
// endpoints tell a missing client (404) from a store failure (500).

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func clientCredentialsCaps(t *testing.T, env *testEnv, id, secret string) []string {
	t.Helper()
	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", id, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("token status = %d body = %s", resp.StatusCode, raw)
	}
	return capsFromJWT(t, readJSON(t, resp)["access_token"].(string))
}

func TestTokenCapsOnlyInPlatformTenant(t *testing.T) {
	for _, tc := range []struct {
		name, platform string
		wantCaps       bool
	}{
		{"platform tenant", harnessTenantID, true},
		{"other tenant", "platform", false},
		{"platform id unset", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHandlerEnv(t)
			env.h.PlatformTenantID = tc.platform
			c, secret, err := env.store.CreateClient("Capable", []string{"https://app/cb"})
			if err != nil {
				t.Fatal(err)
			}
			// Seeded directly: the API refuses the flag outside the platform tenant.
			if err := env.store.SetClientCanCreateTenants(c.ID, true); err != nil {
				t.Fatal(err)
			}
			caps := clientCredentialsCaps(t, env, c.ID, secret)
			if got := len(caps) == 1 && caps[0] == "tenant:create"; got != tc.wantCaps {
				t.Errorf("caps = %v, want tenant:create = %v", caps, tc.wantCaps)
			}
		})
	}
}

func TestAdminClientByID_StoreFailureIs500(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	path := "/admin/clients/" + created["client_id"].(string)
	if _, err := env.store.db.Exec("DROP TABLE clients"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ method, body string }{
		{"GET", ""}, {"PUT", `{"name":"X"}`}, {"DELETE", ""},
	} {
		resp := doReq(t, env, m.method, path, tok, m.body)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", m.method, resp.StatusCode)
			resp.Body.Close()
			continue
		}
		if e := readJSON(t, resp)["error"]; e != "server_error" {
			t.Errorf("%s: error = %v, want server_error", m.method, e)
		}
	}
}

func TestAdminClientByID_UnknownIDIs404(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	for _, m := range []struct{ method, body string }{
		{"GET", ""}, {"PUT", `{"name":"X"}`}, {"DELETE", ""},
	} {
		resp := doReq(t, env, m.method, "/admin/clients/00000000-0000-4000-8000-00000000dead", tok, m.body)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", m.method, resp.StatusCode)
		}
		resp.Body.Close()
	}
}
