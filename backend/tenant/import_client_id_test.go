package tenant_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// An imported client_id ends up in URL paths (admin UI, API routes). Only a
// plain token is accepted, so it can never climb out of its path segment.
func TestImport_RejectsClientIDOutsideTokenCharset(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	for _, id := range []string{
		"../../platform/admin/tenants/x",
		"..",
		"a/b",
		`a\b`,
		"x#",
		"x?y=1",
		"a b",
		"a%2Fb",
		".",
		strings.Repeat("a", 129),
	} {
		slug := "cid-bad"
		cfg := tenant.ImportConfig{Slug: slug, Name: "Bad", Clients: []tenant.ClientConfig{{
			ClientID: id, Name: "Planted", Public: true, RedirectURIs: []string{"https://app.example/cb"},
		}}}
		status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok)
		if status != http.StatusBadRequest || !strings.Contains(body, "client_id") {
			t.Errorf("client_id %q: status %d %s, want 400 naming client_id", id, status, body)
		}
		if _, err := env.tenantStore.GetBySlug(slug); err == nil {
			t.Fatalf("client_id %q: tenant created despite the refusal", id)
		}
	}
}

func TestImport_AcceptsTokenAndUUIDClientIDs(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	for i, id := range []string{"demo-backend-service", "App_2", "3f2b8c1e-0000-4000-8000-000000000001", strings.Repeat("a", 128), "com.example.ios", "1234.apps.googleusercontent.com"} {
		slug := []string{"cid-a", "cid-b", "cid-c", "cid-d", "cid-e", "cid-f"}[i]
		cfg := tenant.ImportConfig{Slug: slug, Name: "Ok", Clients: []tenant.ClientConfig{{
			ClientID: id, Name: "App", Public: true, RedirectURIs: []string{"https://app.example/cb"},
		}}}
		if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusCreated {
			t.Errorf("client_id %q: status %d %s, want 201", id, status, body)
		}
	}
}

// The batch import refuses such an entry too, and creates no tenant for it.
func TestImportBatch_RejectsClientIDOutsideTokenCharset(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	cfgs := []tenant.ImportConfig{{Slug: "cid-batch", Name: "Bad", Clients: []tenant.ClientConfig{{
		ClientID: "../x", Name: "Planted", Public: true, RedirectURIs: []string{"https://app.example/cb"},
	}}}}
	status, body := importStatus(t, env, "/admin/tenants/import-batch", cfgs, tok)
	if status != http.StatusCreated || !strings.Contains(body, "invalid client_id") {
		t.Errorf("status %d %s, want 201 with a per-entry error naming client_id", status, body)
	}
	if _, err := env.tenantStore.GetBySlug("cid-batch"); err == nil {
		t.Fatal("tenant created despite the refusal")
	}
}
