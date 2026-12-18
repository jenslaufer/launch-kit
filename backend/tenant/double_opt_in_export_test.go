package tenant_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
)

const confirmBody = `<a href="{{.ConfirmURL}}">ok</a>`

// The two double-opt-in settings survive export → import.
func TestExportImport_SegmentConfirmSettingsRoundTrip(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "doi-export")
	mkt := env.mktStore.ForTenant(tn.ID)
	if _, err := mkt.CreateMail("confirm-en", "Confirm", confirmBody, "", "", nil); err != nil {
		t.Fatal(err)
	}
	seg, err := mkt.CreateSegment("free-en", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := mkt.SetSegmentConfirm(seg.ID, marketing.ConfirmSettings{MailSlug: "confirm-en", Locale: "en"}); err != nil {
		t.Fatal(err)
	}

	resp := doExport(t, env, tn.ID, tok)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var export map[string]interface{}
	if err := json.Unmarshal(raw, &export); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range export["segments"].([]interface{}) {
		m := s.(map[string]interface{})
		if m["name"] == "free-en" {
			found = m["confirm_mail_slug"] == "confirm-en" && m["confirm_locale"] == "en"
		}
	}
	if !found {
		t.Fatalf("export segments = %v, want free-en with confirm settings", export["segments"])
	}

	imp := doImportRaw(t, env, map[string]interface{}{
		"slug":     "doi-import",
		"name":     "DOI Import",
		"segments": export["segments"],
		"mails":    export["mails"],
	}, seedGlobalAdmin(t, env))
	defer imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(imp.Body)
		t.Fatalf("import = %d %s", imp.StatusCode, b)
	}
	imported, err := env.tenantStore.GetBySlug("doi-import")
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.mktStore.ForTenant(imported.ID).GetSegmentByName("free-en")
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfirmMailSlug != "confirm-en" || got.ConfirmLocale != "en" {
		t.Errorf("imported segment = %+v", got)
	}
}

// A segment without the setting exports no confirm_mail_slug key, so existing
// exports stay as they were.
func TestExport_SegmentWithoutConfirmOmitsKeys(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "doi-plain")
	resp := doExport(t, env, tn.ID, tok)
	defer resp.Body.Close()
	var export struct {
		Segments []map[string]interface{} `json:"segments"`
	}
	json.NewDecoder(resp.Body).Decode(&export)
	for _, s := range export.Segments {
		if _, ok := s["confirm_mail_slug"]; ok {
			t.Errorf("segment %v exports confirm_mail_slug while off", s["name"])
		}
		if _, ok := s["confirm_locale"]; ok {
			t.Errorf("segment %v exports the default locale", s["name"])
		}
	}
}

// Import validates the settings like the API: an unknown mail or one without
// {{.ConfirmURL}} fails the import, so no tenant silently runs single opt-in.
func TestImport_RejectsInvalidConfirmSettings(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	for i, seg := range []map[string]interface{}{
		{"name": "s", "confirm_mail_slug": "missing"},
		{"name": "s", "confirm_mail_slug": "plain"},
		{"name": "s", "confirm_locale": "fr"},
	} {
		slug := []string{"doi-bad-a", "doi-bad-b", "doi-bad-c"}[i]
		resp := doImportRaw(t, env, map[string]interface{}{
			"slug":     slug,
			"name":     "Bad",
			"segments": []map[string]interface{}{seg},
			"mails":    []map[string]interface{}{{"slug": "plain", "subject": "P", "html_body": "<p>x</p>"}},
		}, tok)
		resp.Body.Close()
		if resp.StatusCode == http.StatusCreated {
			t.Errorf("%v: import succeeded, want failure", seg)
		}
		if _, err := env.tenantStore.GetBySlug(slug); err == nil {
			t.Errorf("%v: failed import left tenant %s behind", seg, slug)
		}
	}
}

// Tenant deletion removes the tenant's pending confirmations.
func TestDelete_RemovesPendingLeadConfirmations(t *testing.T) {
	db := newRoutingDB(t)
	store := tenant.NewStore(db)
	tn, err := store.Create("doi-del", "DOI Del")
	if err != nil {
		t.Fatal(err)
	}
	mkt := marketing.NewStore(db).ForTenant(tn.ID)
	seg, _ := mkt.CreateSegment("s", "")
	if _, err := mkt.UpsertLeadConfirmation(seg.ID, "a@example.com", "", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM lead_confirmations WHERE tenant_id = ?", tn.ID).Scan(&n)
	if n != 0 {
		t.Errorf("%d pending confirmations survived tenant deletion", n)
	}
}

func TestExportImport_ConfirmPageURLRoundTrip(t *testing.T) {
	env := newExportEnv(t)
	tn, tok := seedFullTenant(t, env, "page-export")
	mkt := env.mktStore.ForTenant(tn.ID)
	if _, err := mkt.CreateMail("confirm-de", "Bitte", confirmBody, "", "", nil); err != nil {
		t.Fatal(err)
	}
	seg, err := mkt.CreateSegment("free-de", "")
	if err != nil {
		t.Fatal(err)
	}
	const u = "https://example.com/bestaetigen"
	if err := mkt.SetSegmentConfirm(seg.ID, marketing.ConfirmSettings{MailSlug: "confirm-de", Locale: "de", PageURL: u}); err != nil {
		t.Fatal(err)
	}

	resp := doExport(t, env, tn.ID, tok)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var export map[string]interface{}
	if err := json.Unmarshal(raw, &export); err != nil {
		t.Fatal(err)
	}
	for _, s := range export["segments"].([]interface{}) {
		m := s.(map[string]interface{})
		if m["name"] == "free-de" && m["confirm_page_url"] != u {
			t.Fatalf("exported segment = %v, want confirm_page_url", m)
		}
		if m["name"] != "free-de" {
			if _, ok := m["confirm_page_url"]; ok {
				t.Errorf("segment %v exports an empty confirm_page_url", m["name"])
			}
		}
	}

	imp := doImportRaw(t, env, map[string]interface{}{
		"slug": "page-import", "name": "Page Import",
		"segments": export["segments"], "mails": export["mails"],
	}, seedGlobalAdmin(t, env))
	defer imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(imp.Body)
		t.Fatalf("import = %d %s", imp.StatusCode, b)
	}
	imported, _ := env.tenantStore.GetBySlug("page-import")
	got, err := env.mktStore.ForTenant(imported.ID).GetSegmentByName("free-de")
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfirmPageURL != u || got.ConfirmMailSlug != "confirm-de" {
		t.Errorf("imported segment = %+v", got)
	}
}

func TestImport_RejectsInvalidConfirmPageURL(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	mails := []map[string]interface{}{{"slug": "confirm", "subject": "C", "html_body": confirmBody}}
	for i, seg := range []map[string]interface{}{
		{"name": "s", "confirm_mail_slug": "confirm", "confirm_page_url": "http://example.com/c"},
		{"name": "s", "confirm_page_url": "https://example.com/c"},
	} {
		slug := []string{"page-bad-a", "page-bad-b"}[i]
		resp := doImportRaw(t, env, map[string]interface{}{
			"slug": slug, "name": "Bad", "segments": []map[string]interface{}{seg}, "mails": mails,
		}, tok)
		resp.Body.Close()
		if resp.StatusCode == http.StatusCreated {
			t.Errorf("%v: import succeeded, want failure", seg)
		}
		if _, err := env.tenantStore.GetBySlug(slug); err == nil {
			t.Errorf("%v: failed import left tenant %s behind", seg, slug)
		}
	}
}
