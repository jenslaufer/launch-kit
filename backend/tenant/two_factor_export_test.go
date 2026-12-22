package tenant_test

// two_factor_export_test.go: a migration export carries a user's TOTP secret
// and recovery code hashes sealed like the other secrets; a seed export drops
// them (#33).

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/tenant"
)

const totpExportKey = "export-test-key-encryption-key-0123456789"

// totpAt is the RFC 6238 code (SHA1, 6 digits, 30 s) of a base32 secret.
func totpAt(t *testing.T, b32 string, at time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000)
}

// seedTOTPTenant creates a tenant with one user who has TOTP on and returns
// the tenant and the base32 secret.
func seedTOTPTenant(t *testing.T, env *exportEnv, slug string) (*tenant.Tenant, string) {
	t.Helper()
	tn, err := env.tenantStore.Create(slug, slug)
	if err != nil {
		t.Fatal(err)
	}
	s := env.iamStore.ForTenant(tn.ID)
	u, err := s.CreateUser("otp@"+slug+".com", "otppass12", "OTP")
	if err != nil {
		t.Fatal(err)
	}
	b32, err := s.StartTwoFactorEnrollment(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmTwoFactor(u.ID, totpAt(t, b32, time.Now())); err != nil {
		t.Fatal(err)
	}
	return tn, b32
}

func exportTOTPBody(t *testing.T, env *exportEnv, tenantID, token, mode string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants/"+tenantID+"/export?mode="+mode, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export %s: %d %s", mode, resp.StatusCode, b)
	}
	return string(b)
}

func TestMigrationExportCarriesSealedTOTPAndImportRestoresIt(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)
	env := newExportEnv(t)
	env.iamStore.SetEncryptionKey(totpExportKey)
	tok := seedGlobalAdmin(t, env)
	tn, b32 := seedTOTPTenant(t, env, "totp-mig")

	body := exportTOTPBody(t, env, tn.ID, tok, "migration")
	if strings.Contains(body, b32) {
		t.Fatal("migration export contains the plaintext TOTP secret")
	}
	var export map[string]interface{}
	if err := json.Unmarshal([]byte(body), &export); err != nil {
		t.Fatal(err)
	}
	var sealed string
	for _, u := range export["users"].([]interface{}) {
		if v, ok := u.(map[string]interface{})["two_factor"].(string); ok {
			sealed = v
		}
	}
	if !strings.HasPrefix(sealed, tenant.ExportSealPrefix) {
		t.Fatalf("two_factor = %q, want a sealed value", sealed)
	}

	if err := env.tenantStore.Delete(tn.ID); err != nil {
		t.Fatal(err)
	}
	// Moved to another user, the sealed TOTP secret does not open.
	moved := map[string]any{"slug": "totp-moved", "name": "totp-moved", "users": []map[string]any{
		{"email": "other@totp-mig.com", "name": "Other", "role": "user", "two_factor": sealed}}}
	if status, body := importStatus(t, env, "/admin/tenants/import", moved, tok); status != http.StatusBadRequest || !strings.Contains(body, "two-factor") {
		t.Errorf("TOTP secret of another user: %d %s", status, body)
	}

	resp := doImportRaw(t, env, export, tok)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("import status %d", resp.StatusCode)
	}
	imported, err := env.tenantStore.GetBySlug("totp-mig")
	if err != nil {
		t.Fatal(err)
	}
	s := env.iamStore.ForTenant(imported.ID)
	u, err := s.GetUserByEmail("otp@totp-mig.com")
	if err != nil {
		t.Fatal(err)
	}
	if on, _ := s.TwoFactorActive(u.ID); !on {
		t.Fatal("imported user has no active TOTP")
	}
	if _, err := s.VerifySecondFactor(u.ID, totpAt(t, b32, time.Now().Add(30*time.Second))); err != nil {
		t.Fatalf("imported secret rejects its next code: %v", err)
	}
}

func TestSeedExportDropsTOTP(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)
	env := newExportEnv(t)
	env.iamStore.SetEncryptionKey(totpExportKey)
	tok := seedGlobalAdmin(t, env)
	tn, b32 := seedTOTPTenant(t, env, "totp-seed")

	for _, mode := range []string{"seed", ""} {
		body := exportTOTPBody(t, env, tn.ID, tok, mode)
		if strings.Contains(body, "two_factor") || strings.Contains(body, b32) {
			t.Errorf("mode=%q export carries TOTP data", mode)
		}
	}
}

// Without SMTP_ENCRYPTION_KEY (DEV_MODE) sealExportSecret passes text through.
// The TOTP secret must then never leave in plaintext: the export fails.
func TestMigrationExportWithoutExportKeyRefusesTOTP(t *testing.T) {
	tenant.ClearEncryptionKeyForTest()
	env := newExportEnv(t)
	env.iamStore.SetEncryptionKey(totpExportKey)
	tok := seedGlobalAdmin(t, env)
	tn, b32 := seedTOTPTenant(t, env, "totp-nokey")

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/tenants/"+tn.ID+"/export?mode=migration", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", resp.StatusCode)
	}
	if strings.Contains(string(b), b32) {
		t.Fatal("export without key leaks the plaintext TOTP secret")
	}
}
