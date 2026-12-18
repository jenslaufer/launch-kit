package iam

import (
	"errors"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// Racing PUT /admin/clients/{id} requests (#393): the loser answers 409, a
// client deleted meanwhile answers 404, and each request audits only its own
// change. A race is simulated by a concurrent write between the handler's
// read and its store write.

// raceBeforeChange runs concurrent after updateClient read the client and
// before it writes.
func raceBeforeChange(t *testing.T, concurrent func()) {
	t.Helper()
	orig := changeClientFn
	t.Cleanup(func() { changeClientFn = orig })
	changeClientFn = func(s *Store, read *Client, u ClientUpdate) (*Client, string, error) {
		concurrent()
		return orig(s, read, u)
	}
}

// concurrentChange applies u through the store, as another request would.
func concurrentChange(t *testing.T, env *testEnv, id string, u ClientUpdate) func() {
	return func() {
		if _, _, err := env.store.ChangeClient(id, u); err != nil {
			t.Errorf("concurrent change: %v", err)
		}
	}
}

func concurrentDelete(t *testing.T, env *testEnv, id string) func() {
	return func() {
		if err := env.store.DeleteClient(id); err != nil {
			t.Errorf("concurrent delete: %v", err)
		}
	}
}

func wantError(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	m := wantStatus(t, resp, status)
	if m["error"] != code {
		t.Errorf("error = %v, want %s", m["error"], code)
	}
	if _, ok := m["client_secret"]; ok {
		t.Error("error response carries a client_secret")
	}
}

func wantGone(t *testing.T, env *testEnv, id string) {
	t.Helper()
	if _, err := env.store.GetClient(id); !isNoRows(err) {
		t.Errorf("GetClient after delete: err = %v, want sql.ErrNoRows", err)
	}
}

func TestClientPutRace_CapabilityLosesToPublicIs409(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentChange(t, env, id, ClientUpdate{Public: boolPtr(true)}))

	wantError(t, putClient(t, env, tok, id, `{"can_create_tenants":true}`), http.StatusConflict, "conflict")
	if c := findClient(t, env, id); !c.Public || c.CanCreateTenants || c.SecretHash != "" {
		t.Errorf("stored = %+v, want public without capability", c)
	}
}

func TestClientPutRace_CapabilityLosesToPublicWritesNoAudit(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentChange(t, env, id, ClientUpdate{Public: boolPtr(true)}))

	wantError(t, putClient(t, env, tok, id, `{"can_create_tenants":true}`), http.StatusConflict, "conflict")
	for _, action := range []audit.Action{audit.ActionClientTypeChange, audit.ActionClientCapabilityChange} {
		if got := auditEntries(t, log, action); len(got) != 0 {
			t.Errorf("%s: %d entries for a lost PUT, want 0: %+v", action, len(got), got)
		}
	}
}

// A rename that races a type change keeps the other request's type, logs no
// type change of its own and answers the stored row.
func TestClientPutRace_RenameAfterTypeChangeAuditsNothing(t *testing.T) {
	env := newHandlerEnv(t)
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentChange(t, env, id, ClientUpdate{Public: boolPtr(true)}))

	m := wantStatus(t, putClient(t, env, tok, id, `{"name":"Renamed"}`), http.StatusOK)
	if m["public"] != true || m["name"] != "Renamed" {
		t.Errorf("response = %v, want the stored public client with the new name", m)
	}
	if c := findClient(t, env, id); !c.Public || c.SecretHash != "" || c.Name != "Renamed" {
		t.Errorf("stored = %+v, want public, no secret, new name", c)
	}
	if got := auditEntries(t, log, audit.ActionClientTypeChange); len(got) != 0 {
		t.Errorf("rename logged a type change it did not make: %+v", got)
	}
}

// A capability grant that races a rename succeeds and logs only the grant.
func TestClientPutRace_GrantAfterRenameAuditsOwnChangeOnly(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentChange(t, env, id, ClientUpdate{Name: "Renamed"}))

	wantStatus(t, putClient(t, env, tok, id, `{"can_create_tenants":true}`), http.StatusOK)
	if c := findClient(t, env, id); !c.CanCreateTenants || c.Public {
		t.Errorf("stored = %+v, want confidential with capability", c)
	}
	if got := auditEntries(t, log, audit.ActionClientCapabilityChange); len(got) != 1 || got[0].Detail != "can_create_tenants false -> true" {
		t.Errorf("capability entries = %+v, want one false -> true", got)
	}
	if got := auditEntries(t, log, audit.ActionClientTypeChange); len(got) != 0 {
		t.Errorf("type entries = %+v, want none", got)
	}
}

func TestClientPutRace_RenameOfDeletedClientIs404(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentDelete(t, env, id))

	wantError(t, putClient(t, env, tok, id, `{"name":"Renamed"}`), http.StatusNotFound, "not_found")
	wantGone(t, env, id)
}

func TestClientPutRace_TypeChangeOfDeletedClientIs404(t *testing.T) {
	env := newHandlerEnv(t)
	log := withAuditLog(t, env)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	raceBeforeChange(t, concurrentDelete(t, env, id))

	wantError(t, putClient(t, env, tok, id, `{"public":true}`), http.StatusNotFound, "not_found")
	wantGone(t, env, id)
	if got := auditEntries(t, log, audit.ActionClientTypeChange); len(got) != 0 {
		t.Errorf("type entries = %+v, want none", got)
	}
}

// The store reports a deleted row as sql.ErrNoRows on both write paths.
func TestStoreSaveClient_DeletedRowIsNoRows(t *testing.T) {
	for name, change := range map[string]func(c *Client){
		"name only":   func(c *Client) { c.Name = "Renamed" },
		"type change": func(c *Client) { c.Public, c.SecretHash = true, "" },
	} {
		t.Run(name, func(t *testing.T) {
			env := newHandlerEnv(t)
			tok := adminToken(t, env)
			id, _ := createTestClient(t, env, tok, typeTestConfidential)
			read := findClient(t, env, id)
			if err := env.store.DeleteClient(id); err != nil {
				t.Fatal(err)
			}
			changed := *read
			change(&changed)
			if err := env.store.saveClient(read, &changed); !isNoRows(err) {
				t.Errorf("err = %v, want sql.ErrNoRows", err)
			}
			wantGone(t, env, id)
		})
	}
}

// A stale read that would put tenant:create on a now-public client is a
// conflict, not a store failure.
func TestStoreChangeClientFrom_StaleCapabilityGrantConflicts(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.PlatformTenantID = harnessTenantID
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestConfidential)
	read := findClient(t, env, id)
	concurrentChange(t, env, id, ClientUpdate{Public: boolPtr(true)})()

	if _, _, err := env.store.ChangeClientFrom(read, ClientUpdate{CanCreateTenants: boolPtr(true)}); !errors.Is(err, ErrClientChanged) {
		t.Fatalf("err = %v, want ErrClientChanged", err)
	}
	if c := findClient(t, env, id); !c.Public || c.CanCreateTenants {
		t.Errorf("stored = %+v, want public without capability", c)
	}
}

// The invariant check itself answers ErrClientChanged: a public read with a
// capability grant can only come from a caller that validated another read.
func TestStoreChangeClient_PublicWithCapabilityIsConflict(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, typeTestPublic)

	if _, _, err := env.store.ChangeClient(id, ClientUpdate{CanCreateTenants: boolPtr(true)}); !errors.Is(err, ErrClientChanged) {
		t.Errorf("err = %v, want ErrClientChanged", err)
	}
	if c := findClient(t, env, id); !c.Public || c.CanCreateTenants {
		t.Errorf("stored = %+v, want unchanged public client", c)
	}
}
