package tenant_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/branding"
)

var logoPNG = []byte("\x89PNG\r\n\x1a\nlogo-bytes")

func exportBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export: %d %s", resp.StatusCode, raw)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func importRaw(t *testing.T, env *exportEnv, payload map[string]any, token string) int {
	t.Helper()
	b, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func brandTenant(t *testing.T, env *exportEnv, tenantID string) {
	t.Helper()
	if _, err := env.tenantStore.UpdateBranding(tenantID, branding.Settings{AppName: "Acme", ImprintURL: "https://acme.test/impressum",
		Locale: "en", TermsURL: "https://acme.test/terms", Theme: branding.Theme{"primary": "#0f6b5c", "font-sans": "Inter"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.tenantStore.SetLogo(tenantID, logoPNG, "image/png"); err != nil {
		t.Fatal(err)
	}
}

func TestExportIncludesBranding(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "acme")
	brandTenant(t, env, tn.ID)
	for name, resp := range map[string]*http.Response{"seed": doExport(t, env, tn.ID, tok), "migration": doMigrationExport(t, env, tn.ID, tok)} {
		b, _ := exportBody(t, resp)["branding"].(map[string]any)
		theme, _ := b["theme"].(map[string]any)
		if b == nil || b["app_name"] != "Acme" || b["imprint_url"] != "https://acme.test/impressum" || theme["primary"] != "#0f6b5c" ||
			b["locale"] != "en" || b["terms_url"] != "https://acme.test/terms" ||
			b["logo_type"] != "image/png" || b["logo_base64"] != base64.StdEncoding.EncodeToString(logoPNG) {
			t.Errorf("%s export branding = %v", name, b)
		}
	}
}

func TestImportAppliesBranding(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "acme")
	brandTenant(t, env, tn.ID)
	payload := exportBody(t, doExport(t, env, tn.ID, tok))
	payload["slug"] = "acme2"
	if code := importRaw(t, env, payload, tok); code != http.StatusCreated {
		t.Fatalf("import: %d", code)
	}
	copy, err := env.tenantStore.GetBySlug("acme2")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := env.tenantStore.GetBranding(copy.ID)
	if b.AppName != "Acme" || b.Locale != "en" || b.TermsURL != "https://acme.test/terms" || b.Theme["primary"] != "#0f6b5c" || b.Theme["font-sans"] != "Inter" || !b.HasLogo {
		t.Errorf("imported branding = %+v", b)
	}
	if data, typ, _ := env.tenantStore.GetLogo(copy.ID); !bytes.Equal(data, logoPNG) || typ != "image/png" {
		t.Errorf("imported logo = %q %q", data, typ)
	}
}

func TestImportRejectsInvalidBranding(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "acme")
	brandTenant(t, env, tn.ID)
	for name, mutate := range map[string]func(b map[string]any){
		"bad color": func(b map[string]any) { b["theme"] = map[string]any{"primary": "red"} },
		"svg script": func(b map[string]any) {
			b["logo_type"] = "image/svg+xml"
			b["logo_base64"] = base64.StdEncoding.EncodeToString([]byte(`<svg><script/></svg>`))
		},
		"bad base64": func(b map[string]any) { b["logo_base64"] = "%%%" },
		"bad locale": func(b map[string]any) { b["locale"] = "fr" },
		"http terms": func(b map[string]any) { b["terms_url"] = "http://acme.test/terms" },
	} {
		payload := exportBody(t, doExport(t, env, tn.ID, tok))
		payload["slug"] = "acme-bad"
		mutate(payload["branding"].(map[string]any))
		if code := importRaw(t, env, payload, tok); code != http.StatusBadRequest {
			t.Errorf("%s: import status %d, want 400", name, code)
		}
		if _, err := env.tenantStore.GetBySlug("acme-bad"); err == nil {
			t.Errorf("%s: tenant created despite invalid branding", name)
		}
	}
}

func TestImportWithoutBrandingKeepsDefaults(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "plain")
	payload := exportBody(t, doExport(t, env, tn.ID, tok))
	if _, ok := payload["branding"]; ok {
		t.Error("unbranded tenant exported a branding block")
	}
	payload["slug"] = "plain2"
	if code := importRaw(t, env, payload, tok); code != http.StatusCreated {
		t.Fatalf("import: %d", code)
	}
	copy, _ := env.tenantStore.GetBySlug("plain2")
	if b, _ := env.tenantStore.GetBranding(copy.ID); b.Version != 0 || b.HasLogo {
		t.Errorf("branding = %+v", b)
	}
}
