package iam

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// POST /clients validates the type/capability combination before it stores
// anything (#364): can_create_tenants only works for confidential clients in
// the platform tenant, so can_create_tenants: true on a public client or
// outside the platform tenant is rejected outright.

func clientCount(t *testing.T, env *testEnv) int {
	t.Helper()
	clients, err := env.store.ListClients()
	if err != nil {
		t.Fatal(err)
	}
	return len(clients)
}

func findClient(t *testing.T, env *testEnv, id string) *Client {
	t.Helper()
	c, err := env.store.GetClient(id)
	if err != nil {
		t.Fatalf("client %s not stored: %v", id, err)
	}
	return c
}

const (
	descNeedsConfidential = "can_create_tenants requires a confidential client"
	descPlatformOnly      = "can_create_tenants is only allowed in the platform tenant"
)

func assertInvalidRequestNoRow(t *testing.T, env *testEnv, tok, body, wantDesc string) {
	t.Helper()
	before := clientCount(t, env)
	resp := doReq(t, env, "POST", "/clients", tok, body)
	if resp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if m["error"] != "invalid_request" {
		t.Errorf("error = %v, want invalid_request", m["error"])
	}
	if m["error_description"] != wantDesc {
		t.Errorf("error_description = %v, want %q", m["error_description"], wantDesc)
	}
	if after := clientCount(t, env); after != before {
		t.Errorf("client count %d -> %d, want unchanged", before, after)
	}
}

func TestCreateClient_CanCreateTenantsWithPublic_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	assertInvalidRequestNoRow(t, env, tok,
		`{"name":"Pub","redirect_uris":["http://localhost/cb"],"public":true,"can_create_tenants":true}`, descNeedsConfidential)
}

func TestCreateClient_CanCreateTenantsOutsidePlatformTenant_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	tok := adminToken(t, env)
	assertInvalidRequestNoRow(t, env, tok,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`, descPlatformOnly)
}

// Fail closed: an unset platform tenant id never matches the request tenant.
func TestCreateClient_CanCreateTenantsUnsetPlatformTenant_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	assertInvalidRequestNoRow(t, env, tok,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`, descPlatformOnly)
}

func TestCreateClient_CanCreateTenantsPlatformConfidential_Stored(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if s, _ := m["client_secret"].(string); s == "" {
		t.Error("confidential client must return a secret")
	}
	c := findClient(t, env, m["client_id"].(string))
	if !c.CanCreateTenants {
		t.Error("can_create_tenants not stored")
	}
	if c.Public {
		t.Error("client stored as public, want confidential")
	}
}

func TestCreateClient_PublicWithoutCapability_Created(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"SPA","redirect_uris":["http://localhost/cb"],"public":true,"can_create_tenants":false}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if s, _ := m["client_secret"].(string); s != "" {
		t.Errorf("public client must not return a secret; got %q", s)
	}
	if m["public"] != true {
		t.Errorf("public = %v, want true", m["public"])
	}
	c := findClient(t, env, m["client_id"].(string))
	if !c.Public || c.CanCreateTenants {
		t.Errorf("stored public=%v can_create_tenants=%v, want true/false", c.Public, c.CanCreateTenants)
	}
}

func TestCreateClient_CapabilityFalseOutsidePlatformTenant_Created(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = "platform"
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"App","redirect_uris":["http://localhost/cb"],"can_create_tenants":false}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if c := findClient(t, env, m["client_id"].(string)); c.CanCreateTenants {
		t.Error("explicit can_create_tenants: false stored as true")
	}
}

// An explicit false in the platform tenant, where true would be allowed, is
// stored and answered as false.
func TestCreateClient_CapabilityFalseInPlatformTenant_StoredFalse(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", "/clients", tok,
		`{"name":"App","redirect_uris":["http://localhost/cb"],"can_create_tenants":false}`)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	m := readJSON(t, resp)
	if v, ok := m["can_create_tenants"]; !ok || v != false {
		t.Errorf("response can_create_tenants = %v (present %v), want false", v, ok)
	}
	c := findClient(t, env, m["client_id"].(string))
	if c.CanCreateTenants || c.Public {
		t.Errorf("stored can_create_tenants=%v public=%v, want false/false", c.CanCreateTenants, c.Public)
	}
}

// GET /admin/clients always carries both type keys, false values included,
// so the Clients view can tell public from confidential (#363).
func TestAdminListClients_ReturnsTypeKeys(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	for _, body := range []string{
		`{"name":"SPA","redirect_uris":["http://localhost/cb"],"public":true}`,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`,
		`{"name":"App","redirect_uris":["http://localhost/cb"]}`,
	} {
		resp := doReq(t, env, "POST", "/clients", tok, body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("seed %s: status = %d, want 201", body, resp.StatusCode)
		}
	}

	resp := doReq(t, env, "GET", "/admin/clients", tok, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]bool{"SPA": {true, false}, "Svc": {false, true}, "App": {false, false}}
	got := 0
	for _, c := range list {
		w, ok := want[c["name"].(string)]
		if !ok {
			continue
		}
		got++
		for i, key := range []string{"public", "can_create_tenants"} {
			v, present := c[key]
			if !present {
				t.Errorf("%s: key %q missing", c["name"], key)
			} else if v != w[i] {
				t.Errorf("%s: %s = %v, want %v", c["name"], key, v, w[i])
			}
		}
	}
	if got != len(want) {
		t.Errorf("listed %d of %d seeded clients", got, len(want))
	}
}
