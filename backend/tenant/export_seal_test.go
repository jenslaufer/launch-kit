package tenant_test

// export_seal_test.go covers #269.1: a migration export must not emit plaintext
// secrets (smtp_password / password_hash / secret_hash). They are sealed with the
// instance encryption key and unsealed on import so the migration round-trip
// still works.

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// TestSealExportSecret_RoundTrip pins the low-level seal/unseal behavior.
func TestSealExportSecret_RoundTrip(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)

	const secret = "smtp-pass-1"
	sealed, err := tenant.SealExportSecretForTest(secret)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(sealed, tenant.ExportSealPrefix) {
		t.Errorf("sealed value %q missing prefix %q", sealed, tenant.ExportSealPrefix)
	}
	if strings.Contains(sealed, secret) {
		t.Error("sealed value still contains the plaintext secret")
	}
	got, err := tenant.UnsealExportSecretForTest(sealed)
	if err != nil {
		t.Fatalf("unseal: %v", err)
	}
	if got != secret {
		t.Errorf("round-trip got %q, want %q", got, secret)
	}
}

// TestSealExportSecret_KeylessNoOp documents that without a key sealing is a
// no-op (a keyless instance already stores these secrets in the clear).
func TestSealExportSecret_KeylessNoOp(t *testing.T) {
	tenant.ClearEncryptionKeyForTest()
	sealed, err := tenant.SealExportSecretForTest("plain-secret")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if sealed != "plain-secret" {
		t.Errorf("keyless seal = %q, want unchanged plaintext", sealed)
	}
}

// TestSealExportSecret_UnsealWithoutKeyErrors ensures a sealed value never leaks
// its ciphertext when the key is gone (rotation / misconfiguration).
func TestSealExportSecret_UnsealWithoutKeyErrors(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	sealed, err := tenant.SealExportSecretForTest("secret")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	tenant.ClearEncryptionKeyForTest()

	out, err := tenant.UnsealExportSecretForTest(sealed)
	if err == nil {
		t.Fatalf("expected error unsealing without key, got %q", out)
	}
	if out != "" {
		t.Errorf("on error output must be empty, got %q (ciphertext leak)", out)
	}
}

// TestMigrationExport_SealsSecrets proves the export body carries no plaintext
// secret when an encryption key is configured.
func TestMigrationExport_SealsSecrets(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)

	env := newExportEnv(t)
	tn, tok := seedMigrationTenant(t, env, "seal-secrets")

	resp := doMigrationExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("export status %d: %s", resp.StatusCode, raw)
	}
	rawBody, _ := io.ReadAll(resp.Body)

	// The literal plaintext secrets must not appear anywhere in the body.
	if strings.Contains(string(rawBody), "smtp-secret") {
		t.Error("export body contains plaintext smtp password")
	}
	if strings.Contains(string(rawBody), "$2a$") || strings.Contains(string(rawBody), "$2b$") {
		t.Error("export body contains a bcrypt hash ($2a/$2b) — password/secret hashes not sealed")
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}

	smtp := raw["smtp"].(map[string]interface{})
	if pw, _ := smtp["smtp_password"].(string); !strings.HasPrefix(pw, tenant.ExportSealPrefix) {
		t.Errorf("smtp_password not sealed: %q", pw)
	}
	for _, u := range raw["users"].([]interface{}) {
		entry := u.(map[string]interface{})
		if h, _ := entry["password_hash"].(string); !strings.HasPrefix(h, tenant.ExportSealPrefix) {
			t.Errorf("password_hash for %v not sealed: %q", entry["email"], h)
		}
	}
	for _, c := range raw["clients"].([]interface{}) {
		entry := c.(map[string]interface{})
		if h, _ := entry["secret_hash"].(string); !strings.HasPrefix(h, tenant.ExportSealPrefix) {
			t.Errorf("secret_hash not sealed: %q", h)
		}
	}
}

// TestMigrationExport_SealedRoundTrip proves import unseals the secrets so a
// full delete→import cycle keeps working: the admin can still authenticate, the
// SMTP password decrypts to the original, and client secret hashes are preserved.
func TestMigrationExport_SealedRoundTrip(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)

	env := newExportEnv(t)
	tn, tok := seedMigrationTenant(t, env, "seal-roundtrip")

	// Capture the source client secret hashes for comparison after re-import.
	srcClients, err := env.iamStore.ForTenant(tn.ID).ExportClients()
	if err != nil {
		t.Fatalf("ExportClients(src): %v", err)
	}
	srcHash := map[string]string{}
	for _, c := range srcClients {
		srcHash[c.Name] = c.SecretHash
	}

	resp := doMigrationExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if err := env.tenantStore.Delete(tn.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	var cfg tenant.ImportConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("unmarshal import config: %v", err)
	}
	res, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg)
	if err != nil {
		t.Fatalf("ImportTenantConfig: %v", err)
	}

	// Admin authenticates with the ORIGINAL password → password_hash survived.
	if _, err := env.iamStore.ForTenant(res.TenantID).AuthenticateUser("admin@mig.com", "migpass1"); err != nil {
		t.Errorf("admin cannot authenticate after sealed round-trip: %v", err)
	}

	// SMTP password decrypts back to the original plaintext.
	_, _, _, password, _, _, _, err := env.tenantStore.GetSMTPConfig(res.TenantID)
	if err != nil {
		t.Fatalf("GetSMTPConfig: %v", err)
	}
	if password != "smtp-secret" {
		t.Errorf("smtp password after round-trip = %q, want smtp-secret", password)
	}

	// Client secret hashes are preserved byte-for-byte.
	destClients, err := env.iamStore.ForTenant(res.TenantID).ExportClients()
	if err != nil {
		t.Fatalf("ExportClients(dest): %v", err)
	}
	if len(destClients) != len(srcClients) {
		t.Fatalf("client count: got %d, want %d", len(destClients), len(srcClients))
	}
	for _, c := range destClients {
		if want, ok := srcHash[c.Name]; ok && c.SecretHash != want {
			t.Errorf("client %q secret_hash changed after sealed round-trip", c.Name)
		}
	}
}

// The import refuses a sealed password hash put into the SMTP password, in
// the current and in the old format, and leaves no tenant behind.
func TestImport_RefusesASealedHashAsSMTPPassword(t *testing.T) {
	key := tenant.GenerateEncryptionKey()
	tenant.SetEncryptionKeyForTest(key)
	t.Cleanup(tenant.ClearEncryptionKeyForTest)
	env := newExportEnv(t)
	tn, tok := seedMigrationTenant(t, env, "seal-source")

	resp := doMigrationExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	var exp tenant.ImportConfig
	if err := json.NewDecoder(resp.Body).Decode(&exp); err != nil || len(exp.Users) == 0 {
		t.Fatalf("export: %v, %d users", err, len(exp.Users))
	}
	users, err := env.iamStore.ForTenant(tn.ID).ExportUsers()
	if err != nil {
		t.Fatal(err)
	}
	old, err := tenant.Encrypt(users[0].PasswordHash, key)
	if err != nil {
		t.Fatal(err)
	}
	// The sealed SMTP password does not follow an edited host either.
	moved := *exp.SMTP
	moved.Host = "evil.example"
	if _, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, tenant.ImportConfig{Slug: "moved", Name: "moved", SMTP: &moved}); err == nil {
		t.Error("import opened the SMTP password for another host")
	}
	for name, sealed := range map[string]string{"v2": exp.Users[0].PasswordHash, "v1": "sealed:v1:" + old} {
		slug := "relabel-" + name
		cfg := tenant.ImportConfig{Slug: slug, Name: slug, SMTP: &tenant.SMTPConfig{Host: "smtp.example.com", Port: "587", Password: sealed}}
		if _, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, cfg); err == nil {
			t.Errorf("%s: import opened a password hash as SMTP password", name)
		}
		if _, err := env.tenantStore.GetBySlug(slug); err == nil {
			t.Errorf("%s: the refused import left a tenant", name)
		}
	}
}
