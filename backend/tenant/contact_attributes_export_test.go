package tenant_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestExport_IncludesContactAttributes: contact attributes are tenant data and
// must survive an export.
func TestExport_IncludesContactAttributes(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "attrs-export")
	mkt := env.mktStore.ForTenant(tn.ID)
	if _, err := mkt.CreateContactWithAttributes("bea@example.com", "Bea", "api", map[string]string{"score": "72"}); err != nil {
		t.Fatal(err)
	}

	resp := doExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status = %d", resp.StatusCode)
	}
	var export struct {
		Contacts []struct {
			Email      string            `json:"email"`
			Attributes map[string]string `json:"attributes"`
		} `json:"contacts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&export); err != nil {
		t.Fatal(err)
	}
	for _, c := range export.Contacts {
		if c.Email == "bea@example.com" && c.Attributes["score"] == "72" {
			return
		}
	}
	t.Fatalf("exported contacts = %#v, want bea with score=72", export.Contacts)
}

// TestExport_OmitsEmptyContactAttributes keeps exports of contacts without
// attributes unchanged.
func TestExport_OmitsEmptyContactAttributes(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "attrs-export-empty")

	resp := doExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	var raw struct {
		Contacts []map[string]interface{} `json:"contacts"`
	}
	json.NewDecoder(resp.Body).Decode(&raw)

	if len(raw.Contacts) != 1 {
		t.Fatalf("expected 1 contact, got %d", len(raw.Contacts))
	}
	if _, ok := raw.Contacts[0]["attributes"]; ok {
		t.Error("contact without attributes must not export an attributes key")
	}
}

// TestImport_RestoresContactAttributes: an imported contact gets its attributes.
func TestImport_RestoresContactAttributes(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	resp := doImportRaw(t, env, map[string]interface{}{
		"slug": "attrs-import",
		"name": "Attrs Import",
		"contacts": []map[string]interface{}{{
			"email":          "bob@example.com",
			"name":           "Bob",
			"consent_source": "api",
			"attributes":     map[string]string{"score": "9", "result_url": "https://example.com/r/1"},
		}},
	}, tok)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var result ImportResponse
	json.NewDecoder(resp.Body).Decode(&result)

	c, err := env.mktStore.ForTenant(result.TenantID).GetContactByEmail("bob@example.com")
	if err != nil {
		t.Fatalf("contact not found after import: %v", err)
	}
	if c.Attributes["score"] != "9" || c.Attributes["result_url"] != "https://example.com/r/1" {
		t.Errorf("attributes = %#v", c.Attributes)
	}
}

// TestImport_InvalidContactAttributesSkipContact: import enforces the same
// attribute limits as lead capture (not its link rule) and skips the offending
// contact with a warning.
func TestImport_InvalidContactAttributesSkipContact(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	resp := doImportRaw(t, env, map[string]interface{}{
		"slug": "attrs-invalid",
		"name": "Attrs Invalid",
		"contacts": []map[string]interface{}{
			{"email": "bad@example.com", "name": "Bad", "consent_source": "api", "attributes": map[string]string{"Bad-Key": "v"}},
			{"email": "ok@example.com", "name": "Ok", "consent_source": "api"},
		},
	}, tok)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var result struct {
		TenantID string   `json:"tenant_id"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	mkt := env.mktStore.ForTenant(result.TenantID)
	if _, err := mkt.GetContactByEmail("bad@example.com"); err == nil {
		t.Error("contact with invalid attributes must be skipped")
	}
	if _, err := mkt.GetContactByEmail("ok@example.com"); err != nil {
		t.Errorf("valid contact must still be imported: %v", err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "bad@example.com") || !strings.Contains(result.Warnings[0], "Bad-Key") {
		t.Errorf("warnings = %q, want one naming bad@example.com and the key Bad-Key", result.Warnings)
	}
}

// TestImport_OverLimitAttributesSkipContact: the full validator runs at import,
// not just the key check.
func TestImport_OverLimitAttributesSkipContact(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	resp := doImportRaw(t, env, map[string]interface{}{
		"slug": "attrs-overlimit",
		"name": "Attrs Overlimit",
		"contacts": []map[string]interface{}{
			{"email": "long@example.com", "name": "Long", "consent_source": "api", "attributes": map[string]string{"score": strings.Repeat("a", 501)}},
		},
	}, tok)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var result struct {
		TenantID string   `json:"tenant_id"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(raw, &result)
	if _, err := env.mktStore.ForTenant(result.TenantID).GetContactByEmail("long@example.com"); err == nil {
		t.Error("contact with an over-long attribute value must be skipped")
	}
	if len(result.Warnings) != 1 {
		t.Errorf("warnings = %q, want one", result.Warnings)
	}
}

// TestImport_MigrationModeRestoresAttributes: a migration export always carries
// consent_at/created_at, so real round trips go through CreateContactFull.
func TestImport_MigrationModeRestoresAttributes(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)

	resp := doImportRaw(t, env, map[string]interface{}{
		"slug": "attrs-migration",
		"name": "Attrs Migration",
		"contacts": []map[string]interface{}{{
			"email":          "mig@example.com",
			"name":           "Mig",
			"consent_source": "api",
			"consent_at":     "2025-01-15T10:00:00Z",
			"created_at":     "2025-01-15T10:00:00Z",
			"attributes":     map[string]string{"score": "11"},
		}},
	}, tok)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}
	var result ImportResponse
	json.Unmarshal(raw, &result)
	c, err := env.mktStore.ForTenant(result.TenantID).GetContactByEmail("mig@example.com")
	if err != nil {
		t.Fatalf("contact not found: %v", err)
	}
	if c.Attributes["score"] != "11" {
		t.Errorf("attributes = %#v, want score=11", c.Attributes)
	}
}
