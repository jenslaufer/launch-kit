package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// Every platform operation that changes or extracts a tenant is audited in
// the platform tenant and names the client that did it (#35).
func TestTenantOperations_AuditNamesTheClient(t *testing.T) {
	e := newSuppressionEnv(t)
	id, tok := e.platformServiceToken(t, iam.CapPlatformAdmin)
	h := tenant.NewExportImportHandler(e.tenants, e.iam, marketing.NewStore(e.db), e.registry, e.platform.ID)
	h.AuditLog = e.audit
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/tenants", h.ListOrCreate)
	mux.HandleFunc("/admin/tenants/import", h.Import)
	mux.HandleFunc("/admin/tenants/import-batch", h.ImportBatch)
	mux.HandleFunc("/admin/tenants/", h.ExportOrDelete)

	acme := "/admin/tenants/" + e.acme.ID
	for _, c := range []struct {
		method, path, body string
		action             audit.Action
		target, detail     string
	}{
		{http.MethodPost, "/admin/tenants", `{"slug":"made"}`, audit.ActionTenantCreate, "made", ""},
		{http.MethodPost, "/admin/tenants/import", `{"slug":"single","name":"S"}`, audit.ActionTenantImport, "single", ""},
		{http.MethodPost, "/admin/tenants/import-batch", `[{"slug":"batched","name":"B"},{"slug":"acme","name":"A"}]`, audit.ActionTenantImport, "batched", "batch"},
		{http.MethodPut, acme, `{"name":"Acme 2","smtp":{"smtp_password":"never-in-audit"}}`, audit.ActionTenantUpdate, "acme", "name smtp"},
		{http.MethodGet, acme + "/export", "", audit.ActionTenantExport, "acme", "mode=seed"},
		{http.MethodDelete, acme, "", audit.ActionTenantDelete, "acme", ""},
	} {
		if rec := doAdminJSON(mux, c.method, c.path, tok, c.body); rec.Code >= 300 {
			t.Errorf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
			continue
		}
		got, err := e.audit.Query(e.platform.ID, string(c.action), 10)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range got {
			if a.Target == c.target {
				n++
				if a.Actor != "client:relay" || a.ActorID != id || a.TargetID == "" || a.Detail != c.detail {
					t.Errorf("%s: entry = %+v", c.action, a)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s %s: %d entries, want 1", c.action, c.target, n)
		}
	}
	// The batch skipped acme, so nothing says it was imported.
	got, _ := e.audit.Query(e.platform.ID, string(audit.ActionTenantImport), 10)
	if len(got) != 2 {
		t.Errorf("%d import entries, want 2", len(got))
	}
}

// A tenant:create client is named too, and learns no id of a foreign slug.
func TestTenantCreate_AuditNamesTheCreatorClient(t *testing.T) {
	e := newSuppressionEnv(t)
	s := e.iam.ForTenant(e.platform.ID)
	c, _, err := s.CreateClient("creator", []string{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetClientCanCreateTenants(c.ID, true); err != nil {
		t.Fatal(err)
	}
	ts, err := e.registry.ForTenant(e.platform.ID, e.platform.Slug)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.CreateServiceToken(c.ID, c.ID, e.platform.ID, []string{"tenant:create"})
	if err != nil {
		t.Fatal(err)
	}
	h := tenant.NewExportImportHandler(e.tenants, e.iam, marketing.NewStore(e.db), e.registry, e.platform.ID)
	h.AuditLog = e.audit
	if rec := doAdminJSON(http.HandlerFunc(h.ListOrCreate), http.MethodPost, "/admin/tenants", tok, `{"slug":"made"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	got, _ := e.audit.Query(e.platform.ID, string(audit.ActionTenantCreate), 10)
	if len(got) != 1 || got[0].Actor != "client:creator" || got[0].ActorID != c.ID {
		t.Errorf("audit = %+v, want the creator client", got)
	}
}

// A tenant update that fails halfway audits what was stored.
func TestTenantUpdate_AuditsPartialWrite(t *testing.T) {
	e := newSuppressionEnv(t)
	_, tok := e.platformServiceToken(t, iam.CapPlatformAdmin)
	if _, err := e.db.Exec(`CREATE TRIGGER no_smtp BEFORE UPDATE OF smtp_host ON tenants BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	h := tenant.NewExportImportHandler(e.tenants, e.iam, marketing.NewStore(e.db), e.registry, e.platform.ID)
	h.AuditLog = e.audit
	rec := doAdminJSON(http.HandlerFunc(h.ExportOrDelete), http.MethodPut, "/admin/tenants/"+e.acme.ID, tok, `{"registration_enabled":false,"smtp":{"smtp_from":"a@example.com"}}`)
	got, _ := e.audit.Query(e.platform.ID, string(audit.ActionTenantUpdate), 10)
	if rec.Code != http.StatusInternalServerError || len(got) != 1 || got[0].Detail != "registration_enabled=false" {
		t.Errorf("update = %d %s, audit = %+v", rec.Code, rec.Body, got)
	}
}

func TestContactImport_AuditNamesTheAdmin(t *testing.T) {
	e := newSuppressionEnv(t)
	h := marketing.NewHandler(marketing.NewStore(e.db), e.iam, e.registry)
	h.PlatformTenantID = e.platform.ID
	h.AuditLog = e.audit
	req := httptest.NewRequest(http.MethodPost, "/admin/contacts/import", strings.NewReader(`[{"email":"c@example.com","name":"C"}]`))
	req.Header.Set("Authorization", "Bearer "+e.adminToken(t, e.acme))
	req = req.WithContext(tenantctx.WithSlug(tenantctx.WithID(req.Context(), e.acme.ID), e.acme.Slug))
	rec := httptest.NewRecorder()
	h.AdminImportContacts(rec, req)
	got, _ := e.audit.Query(e.acme.ID, string(audit.ActionContactImport), 10)
	if rec.Code != http.StatusCreated || len(got) != 1 || got[0].Actor != "admin@example.com" {
		t.Errorf("import = %d %s, audit = %+v", rec.Code, rec.Body, got)
	}
}
