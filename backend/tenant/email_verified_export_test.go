package tenant_test

// email_verified_export_test.go covers #430: exports carry users'
// email_verified, imports restore it, and old exports without the field
// still import (admins verified, everyone else not).

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// seedVerificationTenant creates a tenant with a seeded admin (verified), a
// registered user (unverified) and a registered user marked verified.
func seedVerificationTenant(t *testing.T, env *exportEnv, slug string) *tenant.Tenant {
	t.Helper()
	tn, err := env.tenantStore.Create(slug, slug+" App")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	s := env.iamStore.ForTenant(tn.ID)
	if err := s.SeedAdmin("admin@ev.com", "adminpass1-long", "Admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser("plain@ev.com", "plainpass1", "Plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser("proven@ev.com", "provenpass1", "Proven"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEmailVerified("proven@ev.com", true); err != nil {
		t.Fatal(err)
	}
	return tn
}

var seededVerification = map[string]bool{"admin@ev.com": true, "plain@ev.com": false, "proven@ev.com": true}

// exportJSON runs export fn and decodes the body.
func exportJSON(t *testing.T, resp *http.Response) map[string]interface{} {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("export status %d: %s", resp.StatusCode, raw)
	}
	var raw map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertExportedVerification(t *testing.T, raw map[string]interface{}) {
	t.Helper()
	users, _ := raw["users"].([]interface{})
	if len(users) != len(seededVerification) {
		t.Fatalf("users = %v, want %d entries", raw["users"], len(seededVerification))
	}
	for _, u := range users {
		entry := u.(map[string]interface{})
		email := entry["email"].(string)
		got, ok := entry["email_verified"].(bool)
		if !ok {
			t.Errorf("%s: email_verified missing or not a bool: %v", email, entry["email_verified"])
			continue
		}
		if got != seededVerification[email] {
			t.Errorf("%s: email_verified = %v, want %v", email, got, seededVerification[email])
		}
	}
}

func TestExport_CarriesEmailVerified(t *testing.T) {
	env := newExportEnv(t)
	tn := seedVerificationTenant(t, env, "ev-export")
	tok := seedGlobalAdmin(t, env)

	t.Run("config", func(t *testing.T) {
		assertExportedVerification(t, exportJSON(t, doExport(t, env, tn.ID, tok)))
	})
	t.Run("migration", func(t *testing.T) {
		assertExportedVerification(t, exportJSON(t, doMigrationExport(t, env, tn.ID, tok)))
	})
}

func assertImportedVerification(t *testing.T, env *exportEnv, resp *http.Response, want map[string]bool) {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("import status %d: %s", resp.StatusCode, raw)
	}
	var result ImportResponse
	json.NewDecoder(resp.Body).Decode(&result)
	s := env.iamStore.ForTenant(result.TenantID)
	for email, v := range want {
		u, err := s.GetUserByEmail(email)
		if err != nil {
			t.Fatalf("%s not imported: %v", email, err)
		}
		if u.EmailVerified != v {
			t.Errorf("%s: email_verified = %v, want %v", email, u.EmailVerified, v)
		}
	}
}

func TestImport_MigrationRoundTripKeepsEmailVerified(t *testing.T) {
	env := newExportEnv(t)
	tn := seedVerificationTenant(t, env, "ev-src")
	tok := seedGlobalAdmin(t, env)

	raw := exportJSON(t, doMigrationExport(t, env, tn.ID, tok))
	raw["slug"] = "ev-dst"

	assertImportedVerification(t, env, doImportRaw(t, env, raw, tok), seededVerification)
}

func TestImport_EmailVerifiedField(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	payload := map[string]interface{}{
		"slug": "ev-field",
		"name": "EV Field",
		"users": []map[string]interface{}{
			{"email": "admin@ev.com", "password": "adminpass1-long", "name": "A", "role": "admin", "email_verified": false},
			{"email": "proven@ev.com", "password": "provenpass1", "name": "P", "role": "user", "email_verified": true},
			{"email": "plain@ev.com", "password": "plainpass1", "name": "U", "role": "user", "email_verified": false},
		},
	}
	want := map[string]bool{"admin@ev.com": false, "proven@ev.com": true, "plain@ev.com": false}
	assertImportedVerification(t, env, doImportRaw(t, env, payload, tok), want)
}

// Exports from before #430 carry no email_verified: admins come in verified,
// everyone else not.
func TestImport_OldExportWithoutEmailVerified(t *testing.T) {
	env := newExportEnv(t)
	tn := seedVerificationTenant(t, env, "ev-old-src")
	tok := seedGlobalAdmin(t, env)

	raw := exportJSON(t, doMigrationExport(t, env, tn.ID, tok))
	raw["slug"] = "ev-old-dst"
	for _, u := range raw["users"].([]interface{}) {
		delete(u.(map[string]interface{}), "email_verified")
	}
	want := map[string]bool{"admin@ev.com": true, "plain@ev.com": false, "proven@ev.com": false}
	assertImportedVerification(t, env, doImportRaw(t, env, raw, tok), want)

	legacy := map[string]interface{}{
		"slug":  "ev-legacy",
		"name":  "EV Legacy",
		"admin": map[string]string{"email": "boss@ev.com", "password": "bosspass1-long"},
		"users": []map[string]interface{}{
			{"email": "member@ev.com", "password": "memberpass1", "name": "M", "role": "member"},
		},
	}
	assertImportedVerification(t, env, doImportRaw(t, env, legacy, tok), map[string]bool{"boss@ev.com": true, "member@ev.com": false})
}
