package iam

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// POST /clients stores a client with all its settings in one write (#367):
// a failure on any part leaves no row, and the 201 echoes the stored flag.

func failOn(t *testing.T, env *testEnv, trigger string) {
	t.Helper()
	if _, err := env.store.db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
}

func assertServerErrorNoRow(t *testing.T, env *testEnv, body string) {
	t.Helper()
	tok := adminToken(t, env)
	before := clientCount(t, env)
	resp := doReq(t, env, "POST", "/clients", tok, body)
	if resp.StatusCode != http.StatusInternalServerError {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 500, body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()
	if after := clientCount(t, env); after != before {
		t.Errorf("client count %d -> %d, want unchanged", before, after)
	}
}

func createClientOK(t *testing.T, env *testEnv, body string) map[string]any {
	t.Helper()
	resp := doReq(t, env, "POST", "/clients", adminToken(t, env), body)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	return readJSON(t, resp)
}

func TestCreateClient_CapabilityWriteFails_NoRow(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	failOn(t, env, `CREATE TRIGGER cap_fail BEFORE INSERT ON clients WHEN NEW.can_create_tenants = 1
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	assertServerErrorNoRow(t, env,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`)
}

func TestCreateClient_PostLogoutWriteFails_NoRow(t *testing.T) {
	env := newHandlerEnv(t)
	failOn(t, env, `CREATE TRIGGER logout_fail BEFORE INSERT ON clients WHEN NEW.post_logout_redirect_uris <> '[]'
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	assertServerErrorNoRow(t, env,
		`{"name":"App","redirect_uris":["http://localhost/cb"],"post_logout_redirect_uris":["http://localhost/bye"]}`)
}

func TestCreateClient_PublicWriteFails_NoRow(t *testing.T) {
	env := newHandlerEnv(t)
	failOn(t, env, `CREATE TRIGGER pub_fail BEFORE INSERT ON clients WHEN NEW.public = 1
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	assertServerErrorNoRow(t, env,
		`{"name":"SPA","redirect_uris":["http://localhost/cb"],"public":true,"post_logout_redirect_uris":["http://localhost/bye"]}`)
}

// A failure raised after the row is written still rolls the row back.
func TestCreateClient_FailureAfterInsert_NoRow(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	failOn(t, env, `CREATE TRIGGER after_fail AFTER INSERT ON clients
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	assertServerErrorNoRow(t, env,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true,"post_logout_redirect_uris":["http://localhost/bye"]}`)
}

// Create needs no follow-up UPDATE: with updates failing, every setting is
// still stored.
func TestCreateClient_NoFollowUpWrite(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	failOn(t, env, `CREATE TRIGGER update_fail BEFORE UPDATE ON clients
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	m := createClientOK(t, env,
		`{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true,"post_logout_redirect_uris":["http://localhost/bye"]}`)
	c := findClient(t, env, m["client_id"].(string))
	if !c.CanCreateTenants || c.Public {
		t.Errorf("stored can_create_tenants=%v public=%v, want true/false", c.CanCreateTenants, c.Public)
	}
	if len(c.PostLogoutRedirectURIs) != 1 || c.PostLogoutRedirectURIs[0] != "http://localhost/bye" {
		t.Errorf("post_logout_redirect_uris = %v", c.PostLogoutRedirectURIs)
	}
	if !env.store.ValidateClientSecret(c, m["client_secret"].(string)) {
		t.Error("returned secret does not validate")
	}
}

func TestCreateClient_StoreFailureLogsTenantAndClient(t *testing.T) {
	env := newHandlerEnv(t)
	failOn(t, env, `CREATE TRIGGER all_fail BEFORE INSERT ON clients
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	logs := captureLog(t)
	assertServerErrorNoRow(t, env, `{"name":"App","redirect_uris":["http://localhost/cb"]}`)
	out := logs.String()
	for _, want := range []string{"[iam.clients]", `tenant="` + harnessTenantID + `"`, "client=", "disk I/O error"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, `client=""`) {
		t.Errorf("log %q lacks the client id", out)
	}
	if strings.Contains(out, "$2a$") {
		t.Errorf("log %q leaks the secret hash", out)
	}
}

func TestCreateClient_ResponseCarriesCapability(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	cases := []struct {
		name, body string
		want       bool
	}{
		{"requested", `{"name":"Svc","redirect_uris":["http://localhost/cb"],"can_create_tenants":true}`, true},
		{"false", `{"name":"App","redirect_uris":["http://localhost/cb"],"can_create_tenants":false}`, false},
		{"absent", `{"name":"App","redirect_uris":["http://localhost/cb"]}`, false},
		{"public", `{"name":"SPA","redirect_uris":["http://localhost/cb"],"public":true}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := createClientOK(t, env, tc.body)
			got, ok := m["can_create_tenants"].(bool)
			if !ok {
				t.Fatalf("can_create_tenants = %v, want a bool", m["can_create_tenants"])
			}
			if got != tc.want {
				t.Errorf("can_create_tenants = %v, want %v", got, tc.want)
			}
			if c := findClient(t, env, m["client_id"].(string)); c.CanCreateTenants != got {
				t.Errorf("response %v differs from stored %v", got, c.CanCreateTenants)
			}
		})
	}
}

func TestStoreAddClient_StoresAllSettings(t *testing.T) {
	env := newHandlerEnv(t)
	c := &Client{
		Name:                   "Svc",
		RedirectURIs:           []string{"http://localhost/cb"},
		CanCreateTenants:       true,
		PostLogoutRedirectURIs: []string{"http://localhost/bye"},
	}
	secret, err := env.store.AddClient(c)
	if err != nil {
		t.Fatal(err)
	}
	if secret == "" || c.ID == "" {
		t.Fatalf("secret=%q id=%q, want both set", secret, c.ID)
	}
	got := findClient(t, env, c.ID)
	if !got.CanCreateTenants || got.Public || got.TenantID != harnessTenantID {
		t.Errorf("stored %+v", got)
	}
	if len(got.PostLogoutRedirectURIs) != 1 {
		t.Errorf("post_logout_redirect_uris = %v", got.PostLogoutRedirectURIs)
	}
}

func TestStoreAddClient_PublicHasNoSecret(t *testing.T) {
	env := newHandlerEnv(t)
	c := &Client{Name: "SPA", RedirectURIs: []string{"http://localhost/cb"}, Public: true}
	secret, err := env.store.AddClient(c)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" || c.SecretHash != "" {
		t.Errorf("public client got secret=%q hash=%q", secret, c.SecretHash)
	}
	got := findClient(t, env, c.ID)
	if !got.Public || got.SecretHash != "" {
		t.Errorf("stored public=%v hash=%q", got.Public, got.SecretHash)
	}
	if got.PostLogoutRedirectURIs == nil || len(got.PostLogoutRedirectURIs) != 0 {
		t.Errorf("post_logout_redirect_uris = %#v, want []", got.PostLogoutRedirectURIs)
	}
}

// A public client has no secret, so it can never authenticate as a service:
// the store rejects Public + CanCreateTenants itself, not only the handler.
func TestStoreCreateClient_PublicWithCapability_Rejected(t *testing.T) {
	env := newHandlerEnv(t)
	cases := map[string]func(*Client) error{
		"createClientWithID": env.store.createClientWithID,
		"CreateClientWithID": env.store.CreateClientWithID,
		"AddClient": func(c *Client) error {
			_, err := env.store.AddClient(c)
			return err
		},
		"CreateClientWithIDAndNewSecret": func(c *Client) error {
			_, err := env.store.CreateClientWithIDAndNewSecret(c)
			return err
		},
	}
	for name, create := range cases {
		t.Run(name, func(t *testing.T) {
			before := clientCount(t, env)
			c := &Client{ID: "pub-cap", Name: "SPA", RedirectURIs: []string{"http://localhost/cb"}, Public: true, CanCreateTenants: true}
			if err := create(c); err == nil {
				t.Fatal("public client with can_create_tenants accepted")
			}
			if after := clientCount(t, env); after != before {
				t.Errorf("client count %d -> %d, want unchanged", before, after)
			}
		})
	}
}

func TestStoreCreateClientWithID_PublicOrCapableAlone_OK(t *testing.T) {
	env := newHandlerEnv(t)
	for id, c := range map[string]*Client{
		"pub": {Name: "SPA", RedirectURIs: []string{"http://localhost/cb"}, Public: true},
		"cap": {Name: "Svc", RedirectURIs: []string{"http://localhost/cb"}, SecretHash: "h", CanCreateTenants: true},
	} {
		c.ID = id
		if err := env.store.createClientWithID(c); err != nil {
			t.Errorf("%s: %v", id, err)
		}
		if got := findClient(t, env, id); got.Public != c.Public || got.CanCreateTenants != c.CanCreateTenants {
			t.Errorf("%s stored %+v", id, got)
		}
	}
}

// The fixed-ID constructors keep the caller's ID and store every setting in
// the insert: with updates failing, post-logout URIs still land.
func TestStoreCreateClientWithIDVariants_NoFollowUpWrite(t *testing.T) {
	env := newHandlerEnv(t)
	failOn(t, env, `CREATE TRIGGER update_fail BEFORE UPDATE ON clients
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	bye := []string{"http://localhost/bye"}

	given := &Client{ID: "given", SecretHash: "hash", Name: "Given", RedirectURIs: []string{"http://localhost/cb"}, PostLogoutRedirectURIs: bye}
	if err := env.store.CreateClientWithID(given); err != nil {
		t.Fatal(err)
	}
	fresh := &Client{ID: "fresh", Name: "Fresh", RedirectURIs: []string{"http://localhost/cb"}, PostLogoutRedirectURIs: bye}
	secret, err := env.store.CreateClientWithIDAndNewSecret(fresh)
	if err != nil {
		t.Fatal(err)
	}

	g := findClient(t, env, "given")
	if g.SecretHash != "hash" || len(g.PostLogoutRedirectURIs) != 1 || g.TenantID != harnessTenantID {
		t.Errorf("given stored %+v", g)
	}
	f := findClient(t, env, "fresh")
	if !env.store.ValidateClientSecret(f, secret) {
		t.Error("generated secret does not validate")
	}
	if len(f.PostLogoutRedirectURIs) != 1 || f.Public || f.CanCreateTenants {
		t.Errorf("fresh stored %+v", f)
	}
}
