package iam

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// The client setting api_key_scopes (#50): which scopes a user may give an
// API key of this client. Empty means the client offers no keys.

func scopesOf(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["api_key_scopes"].([]any)
	if !ok {
		t.Fatalf("api_key_scopes = %v, want a list", m["api_key_scopes"])
	}
	out := []string{}
	for _, s := range raw {
		out = append(out, s.(string))
	}
	return out
}

func newScopeEnv(t *testing.T) (*testEnv, string, *audit.Log) {
	t.Helper()
	env := newHandlerEnv(t)
	return env, adminToken(t, env), withAuditLog(t, env)
}

func TestClientAPIKeyScopesRoundTrip(t *testing.T) {
	env, tok, log := newScopeEnv(t)
	m := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"shop","redirect_uris":["https://shop.example/cb"],"api_key_scopes":["orders:read","orders:write"]}`))
	id, _ := m["client_id"].(string)
	want := []string{"orders:read", "orders:write"}
	if got := scopesOf(t, m); !slices.Equal(got, want) {
		t.Fatalf("created with %v, want %v", got, want)
	}

	// Omitted keeps the list; [] clears it.
	resp := putClient(t, env, tok, id, `{"name":"shop 2"}`)
	if got := scopesOf(t, readJSON(t, resp)); !slices.Equal(got, want) {
		t.Errorf("rename changed the scopes to %v", got)
	}
	resp = putClient(t, env, tok, id, `{"api_key_scopes":["stock:read"]}`)
	if got := scopesOf(t, readJSON(t, resp)); !slices.Equal(got, []string{"stock:read"}) {
		t.Errorf("update = %v", got)
	}
	if got := scopesOf(t, readJSON(t, doReq(t, env, "GET", "/admin/clients/"+id, tok, ""))); !slices.Equal(got, []string{"stock:read"}) {
		t.Errorf("stored = %v", got)
	}
	resp = putClient(t, env, tok, id, `{"api_key_scopes":[]}`)
	if got := scopesOf(t, readJSON(t, resp)); len(got) != 0 {
		t.Errorf("cleared = %v, want []", got)
	}

	entries := auditEntries(t, log, audit.ActionClientUpdate)
	if !slices.ContainsFunc(entries, func(e audit.Entry) bool {
		return strings.Contains(e.Detail, "api_key_scopes [orders:read orders:write] -> [stock:read]")
	}) {
		t.Errorf("no audit entry for the changed scopes: %+v", entries)
	}
}

func TestNewClientHasNoAPIKeyScopes(t *testing.T) {
	env, tok, _ := newScopeEnv(t)
	m := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"shop","redirect_uris":["https://shop.example/cb"]}`))
	if got := scopesOf(t, m); len(got) != 0 {
		t.Errorf("default scopes = %v, want []", got)
	}
}

func TestInvalidAPIKeyScopesAreRefused(t *testing.T) {
	env, tok, _ := newScopeEnv(t)
	id := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"shop","redirect_uris":["https://shop.example/cb"]}`))["client_id"].(string)
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf(`"s%d"`, i)
	}
	for name, list := range map[string]string{
		"upper case":   `["Orders"]`,
		"space":        `["orders read"]`,
		"empty name":   `[""]`,
		"41 letters":   `["` + strings.Repeat("a", 41) + `"]`,
		"duplicate":    `["a","a"]`,
		"21 names":     "[" + strings.Join(many, ",") + "]",
		"line break":   `["orders\n"]`,
		"html special": `["<b>"]`,
	} {
		r := doReq(t, env, "POST", "/clients", tok, `{"name":"x","redirect_uris":["https://shop.example/cb"],"api_key_scopes":`+list+`}`)
		if r.Body.Close(); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: create = %d, want 400", name, r.StatusCode)
		}
		r = putClient(t, env, tok, id, `{"api_key_scopes":`+list+`}`)
		if r.Body.Close(); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: update = %d, want 400", name, r.StatusCode)
		}
	}
	ok := `["` + strings.Repeat("a", 40) + `",` + strings.Join(many[:19], ",") + `]`
	wantStatus(t, putClient(t, env, tok, id, `{"api_key_scopes":`+ok+`}`), http.StatusOK)
}

func TestPublicClientsGetNoAPIKeyScopes(t *testing.T) {
	env, tok, _ := newScopeEnv(t)
	wantStatus(t, doReq(t, env, "POST", "/clients", tok, `{"name":"spa","redirect_uris":["https://spa.example/cb"],"public":true,"api_key_scopes":["a"]}`), http.StatusBadRequest)

	id := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"shop","redirect_uris":["https://shop.example/cb"],"api_key_scopes":["a"]}`))["client_id"].(string)
	wantStatus(t, putClient(t, env, tok, id, `{"public":true,"api_key_scopes":["a"]}`), http.StatusBadRequest)
	resp := putClient(t, env, tok, id, `{"public":true}`)
	if got := scopesOf(t, readJSON(t, resp)); len(got) != 0 {
		t.Errorf("client turned public keeps %v", got)
	}
	wantStatus(t, putClient(t, env, tok, id, `{"api_key_scopes":["a"]}`), http.StatusBadRequest)
}

// A rename read before the admin removed a scope must not bring it back.
func TestStaleRenameDoesNotRestoreAPIKeyScopes(t *testing.T) {
	s := NewStore(newTestDB(t)).ForTenant(harnessTenantID)
	c := &Client{Name: "shop", RedirectURIs: []string{"https://shop.example/cb"}, APIKeyScopes: []string{"a", "b"}}
	if _, err := s.AddClient(c); err != nil {
		t.Fatal(err)
	}
	stale, err := s.GetClient(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ChangeClient(c.ID, ClientUpdate{APIKeyScopes: []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.ChangeClientFrom(stale, ClientUpdate{Name: "renamed"})
	if err != nil || !slices.Equal(got.APIKeyScopes, []string{"b"}) {
		t.Errorf("rename returned %v, %v; want scopes [b]", got, err)
	}
	if now, _ := s.GetClient(c.ID); !slices.Equal(now.APIKeyScopes, []string{"b"}) || now.Name != "renamed" {
		t.Errorf("stored %+v, want renamed with scopes [b]", now)
	}
	if _, _, err := s.ChangeClientFrom(stale, ClientUpdate{APIKeyScopes: []string{"a", "c"}}); err != ErrClientChanged {
		t.Errorf("stale scope change = %v, want ErrClientChanged", err)
	}
}
