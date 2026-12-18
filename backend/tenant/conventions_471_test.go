package tenant_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"testing"
)

// #471: platform admin endpoints follow the docs/api.md conventions.

var snakeCode = regexp.MustCompile(`^[a-z][a-z_]*$`)

func assertAPIError(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Errorf("status = %d, want %d (body %s)", resp.StatusCode, status, raw)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body is no JSON object: %s", raw)
	}
	got, _ := body["error"].(string)
	if got != code || !snakeCode.MatchString(got) {
		t.Errorf("error = %q, want %q", got, code)
	}
	if d, _ := body["error_description"].(string); d == "" {
		t.Errorf("error_description missing: %s", raw)
	}
}

func platformReq(t *testing.T, url, method, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, bytes.NewReader([]byte(body)))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

const ghostTenant = "00000000-0000-4000-8000-000000000000"

var tenantRoutes = []string{
	"/admin/tenants/import", "/admin/tenants/import-batch",
	"/admin/tenants/" + ghostTenant, "/admin/tenants/" + ghostTenant + "/export",
}

func TestConventionsTenantUnauthenticatedWrongMethodIs401(t *testing.T) {
	env := newExportEnv(t)
	for _, p := range tenantRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, platformReq(t, env.srv.URL+p, "PATCH", "", ""), http.StatusUnauthorized, "invalid_token")
		})
	}
}

func TestConventionsTenantWrongMethodIs405(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	for _, p := range tenantRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, platformReq(t, env.srv.URL+p, "PATCH", tok, ""), http.StatusMethodNotAllowed, "method_not_allowed")
		})
	}
}

func TestConventionsTenantDuplicatesAre409Conflict(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	doImport(t, env, TenantExport{Slug: "dup", Name: "Dup"}, tok).Body.Close()
	assertAPIError(t, doImport(t, env, TenantExport{Slug: "dup", Name: "Dup"}, tok), http.StatusConflict, "conflict")

	lc := newListCreateEnv(t)
	ltok := seedAdminToken(t, lc, "platform")
	platformReq(t, lc.srv.URL+"/admin/tenants", "POST", ltok, `{"slug":"twice"}`).Body.Close()
	assertAPIError(t, platformReq(t, lc.srv.URL+"/admin/tenants", "POST", ltok, `{"slug":"twice"}`), http.StatusConflict, "conflict")
}

func TestConventionsTenantImportBatchIs201(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	resp := platformReq(t, env.srv.URL+"/admin/tenants/import-batch", "POST", tok, `[{"slug":"batch-one","name":"B"}]`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d, want 201", resp.StatusCode)
	}
}

// A malformed id is bad input (400) on every method, as on the other admin
// resources; a well-formed unknown id is 404.
func TestConventionsTenantIdChecks(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		t.Run(m, func(t *testing.T) {
			body := ""
			if m == "PUT" {
				body = `{"name":"x"}`
			}
			assertAPIError(t, platformReq(t, env.srv.URL+"/admin/tenants/no-uuid", m, tok, body), http.StatusBadRequest, "invalid_request")
			assertAPIError(t, platformReq(t, env.srv.URL+"/admin/tenants/"+ghostTenant, m, tok, body), http.StatusNotFound, "not_found")
		})
	}
	assertAPIError(t, platformReq(t, env.srv.URL+"/admin/tenants/no-uuid/export", "GET", tok, ""), http.StatusBadRequest, "invalid_request")
}

func TestConventionsTenantPutUsesSMTPPrefixedKeys(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	tn, err := env.tenantStore.Create("smtp-keys", "Before")
	if err != nil {
		t.Fatal(err)
	}
	url := env.srv.URL + "/admin/tenants/" + tn.ID

	resp := platformReq(t, url, "PUT", tok, `{"smtp":{"smtp_host":"smtp.example.com","smtp_port":"587","smtp_from":"a@example.com"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	got, _ := env.tenantStore.GetByID(tn.ID)
	if got.SMTP.Host != "smtp.example.com" || got.SMTP.Port != "587" || got.SMTP.From != "a@example.com" {
		t.Errorf("smtp = %+v, want the smtp_-prefixed values stored", got.SMTP)
	}

	// The old unprefixed keys fail loudly instead of being ignored.
	body := `{"name":"After","smtp":{"host":"smtp.old.example.com"}}`
	assertAPIError(t, platformReq(t, url, "PUT", tok, body), http.StatusBadRequest, "invalid_request")
	if got, _ := env.tenantStore.GetByID(tn.ID); got.Name != "Before" || got.SMTP.Host != "smtp.example.com" {
		t.Errorf("tenant changed by a rejected PUT: name %q, host %q", got.Name, got.SMTP.Host)
	}

	// Port 25 is bad input: 400 before anything is written.
	assertAPIError(t, platformReq(t, url, "PUT", tok, `{"name":"After","smtp":{"smtp_port":"25"}}`), http.StatusBadRequest, "invalid_request")
	if got, _ := env.tenantStore.GetByID(tn.ID); got.Name != "Before" {
		t.Errorf("name = %q, want Before unchanged after a rejected PUT", got.Name)
	}
}
