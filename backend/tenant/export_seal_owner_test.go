package tenant_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// sealedExport returns the migration export of a tenant with an admin and
// clients, after deleting the tenant, and an admin token.
func sealedExport(t *testing.T, slug string) (*exportEnv, tenant.ImportConfig, string) {
	t.Helper()
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)
	env := newExportEnv(t)
	tn, tok := seedMigrationTenant(t, env, slug)
	resp := doMigrationExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	var cfg tenant.ImportConfig
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil || len(cfg.Users) == 0 || len(cfg.Clients) == 0 {
		t.Fatalf("export: %v, %d users, %d clients", err, len(cfg.Users), len(cfg.Clients))
	}
	if err := env.tenantStore.Delete(tn.ID); err != nil {
		t.Fatal(err)
	}
	return env, cfg, tok
}

func importStatus(t *testing.T, env *exportEnv, path string, body any, tok string) (int, string) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// A sealed hash opens only for the user or client it was exported with. The
// refusal names the entry, and no tenant stays behind.
func TestImport_SealedHashIsBoundToItsOwner(t *testing.T) {
	env, exported, tok := sealedExport(t, "seal-owner")
	for name, c := range map[string]struct {
		edit func(*tenant.ImportConfig)
		want string
	}{
		"password hash moved to another user": {func(c *tenant.ImportConfig) { c.Users[0].Email = "other@mig.com" }, "other@mig.com"},
		"secret hash moved to another client": {func(c *tenant.ImportConfig) { c.Clients[0].ClientID = "other-client" }, exported.Clients[0].Name},
		"smtp host changed":                   {func(c *tenant.ImportConfig) { c.SMTP.Host = "evil.example" }, "smtp password"},
	} {
		cfg := cloneConfig(t, exported)
		cfg.Admin = nil
		c.edit(&cfg)
		status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok)
		if status != http.StatusBadRequest || !strings.Contains(body, c.want) || !strings.Contains(body, "SMTP_ENCRYPTION_KEY") {
			t.Errorf("%s: %d %s", name, status, body)
		}
		if strings.Contains(body, "sealed:v") {
			t.Errorf("%s: the answer repeats the sealed value", name)
		}
		if _, err := env.tenantStore.GetBySlug("seal-owner"); err == nil {
			t.Fatalf("%s: the refused import left a tenant", name)
		}
	}

	// The spelling of the address does not matter, users are the same person.
	cfg := cloneConfig(t, exported)
	cfg.Admin = nil
	cfg.Users[0].Email = strings.ToUpper(cfg.Users[0].Email)
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusCreated {
		t.Errorf("same owner in capitals: %d %s", status, body)
	}
}

// A batch keeps its fixed error text; the reason goes to the log.
func TestImportBatch_LogsWhyAnEntryFailed(t *testing.T) {
	env, cfg, tok := sealedExport(t, "seal-batch")
	cfg.SMTP.Host = "evil.example"
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	_, body := importStatus(t, env, "/admin/tenants/import-batch", []tenant.ImportConfig{cfg}, tok)
	if !strings.Contains(body, `"import failed"`) {
		t.Errorf("batch answer: %s", body)
	}
	if got := out.String(); !strings.Contains(got, "seal-batch") || !strings.Contains(got, "unseal smtp password") || strings.Contains(got, "sealed:v") {
		t.Errorf("log: %s", got)
	}
}

func cloneConfig(t *testing.T, cfg tenant.ImportConfig) tenant.ImportConfig {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out tenant.ImportConfig
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Only a taken slug is reported as one; a taken client ID says so.
func TestImport_ConflictNamesWhatIsTaken(t *testing.T) {
	env, cfg, tok := sealedExport(t, "conflict-a")
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusCreated {
		t.Fatalf("first import: %d %s", status, body)
	}
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusConflict || !strings.Contains(body, "slug") {
		t.Errorf("same slug: %d %s", status, body)
	}
	cfg.Slug = "conflict-b"
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusConflict || !strings.Contains(body, "client_id") {
		t.Errorf("same client ID under a free slug: %d %s", status, body)
	}
	if _, err := env.tenantStore.GetBySlug("conflict-b"); err == nil {
		t.Error("the refused import left a tenant")
	}

	// Text of the import cannot pass for a database error.
	cfg.Slug = "conflict-c"
	cfg.Clients[0].ClientID = "new-id"
	cfg.Clients[0].Name = "UNIQUE constraint failed: tenants.slug"
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusBadRequest {
		t.Errorf("sealed value of another client: %d %s", status, body)
	}
}

// When the rollback fails too, a partial tenant remains: a 500, whatever
// stopped the import.
func TestImport_FailedRollbackIsAServerError(t *testing.T) {
	env, cfg, tok := sealedExport(t, "rollback-a")
	if status, body := importStatus(t, env, "/admin/tenants/import", cfg, tok); status != http.StatusCreated {
		t.Fatalf("first import: %d %s", status, body)
	}
	if _, err := env.db.Exec(`CREATE TRIGGER keep_tenants BEFORE DELETE ON tenants BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	cfg.Slug = "rollback-b" // the client ID is taken
	sealed := cloneConfig(t, cfg)
	sealed.Slug = "rollback-c"
	sealed.Clients[0].ClientID = "new-id" // the secret hash does not open
	for _, c := range []tenant.ImportConfig{cfg, sealed} {
		if status, body := importStatus(t, env, "/admin/tenants/import", c, tok); status != http.StatusInternalServerError || strings.Contains(body, "UNIQUE") {
			t.Errorf("%s: %d %s", c.Slug, status, body)
		}
	}
}
