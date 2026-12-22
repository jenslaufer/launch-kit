package main

import (
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
)

// platformServiceToken stores a confidential platform-tenant client with caps
// and mints its client_credentials token, as /token would (#35).
func (e *suppressionEnv) platformServiceToken(t *testing.T, caps ...string) (clientID, token string) {
	t.Helper()
	s := e.iam.ForTenant(e.platform.ID)
	c, _, err := s.CreateClient("relay", []string{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientCapabilities(c.ID, caps); err != nil {
		t.Fatal(err)
	}
	ts, err := e.registry.ForTenant(e.platform.ID, e.platform.Slug)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.CreateServiceToken(c.ID, c.ID, e.platform.ID, caps)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID, tok
}

// A relay with suppression:write adds entries and nothing else; the audit
// names the client.
func TestSuppressionAdmin_RelayTokenMayOnlyCreate(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	id, tok := e.platformServiceToken(t, iam.CapSuppressionWrite)

	rec := doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok, `{"email":"bounced@example.com","reason":"bounce","source":"postmark"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("relay create = %d %s, want 201", rec.Code, rec.Body)
	}
	entries, _ := e.audit.Query(e.platform.ID, string(audit.ActionSuppressionCreate), 10)
	if len(entries) != 1 || entries[0].ActorID != id || entries[0].Actor != "client:relay" {
		t.Errorf("audit = %+v, want one entry naming client %s", entries, id)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/admin/suppressions"},
		{http.MethodDelete, "/admin/suppressions/x@example.com"},
	} {
		if rec := doAdmin(mux, c.method, c.path, tok); rec.Code != http.StatusForbidden {
			t.Errorf("relay %s %s = %d, want 403", c.method, c.path, rec.Code)
		}
	}
	if got, _ := e.list.Get("x@example.com"); got == nil {
		t.Error("the relay removed a suppression")
	}
}

func TestSuppressionAdmin_PlatformAdminTokenHasFullAccess(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	_, tok := e.platformServiceToken(t, iam.CapPlatformAdmin)
	if rec := doAdmin(mux, http.MethodGet, "/admin/suppressions", tok); rec.Code != http.StatusOK {
		t.Errorf("list = %d, want 200", rec.Code)
	}
	if rec := doAdmin(mux, http.MethodDelete, "/admin/suppressions/x@example.com", tok); rec.Code != http.StatusOK {
		t.Errorf("delete = %d %s, want 200", rec.Code, rec.Body)
	}
}
