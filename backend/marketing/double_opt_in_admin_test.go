package marketing

import (
	"net/http"
	"testing"
)

// doiAdmin bundles a handler env, an admin token and two mails: one usable as
// confirmation mail, one without the {{.ConfirmURL}} placeholder.
type doiAdmin struct {
	env   *testHandlerEnv
	token string
}

func newDOIAdmin(t *testing.T) *doiAdmin {
	t.Helper()
	env := newHandlerEnv(t)
	// Mail delete checks flows; the bare handler DB has no flow tables.
	if _, err := env.store.db.Exec(`CREATE TABLE flows (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
		trigger_event TEXT NOT NULL DEFAULT '', trigger_segment_id TEXT, yaml_definition TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'draft', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
		CREATE TABLE flow_enrollments (id TEXT PRIMARY KEY, flow_id TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateMail("confirm", "Confirm", `<a href="{{.ConfirmURL}}">ok</a>`, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateMail("plain", "Plain", `<p>no link</p>`, "", "", nil); err != nil {
		t.Fatal(err)
	}
	return &doiAdmin{env: env, token: adminToken(t, env)}
}

func (a *doiAdmin) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	resp := doReq(t, a.env, method, path, a.token, body)
	code := resp.StatusCode
	return code, readJSON(t, resp)
}

func (a *doiAdmin) createSegment(t *testing.T, body string) string {
	t.Helper()
	code, m := a.do(t, http.MethodPost, "/admin/segments", body)
	if code != http.StatusCreated {
		t.Fatalf("create segment: %d %v", code, m)
	}
	return m["id"].(string)
}

func (a *doiAdmin) segment(t *testing.T, id string) map[string]any {
	t.Helper()
	code, m := a.do(t, http.MethodGet, "/admin/segments/"+id, "")
	if code != http.StatusOK {
		t.Fatalf("get segment: %d", code)
	}
	return m["segment"].(map[string]any)
}

func TestSegmentConfirm_CreateWithSettings(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"free-en","confirm_mail_slug":"confirm","confirm_locale":"en"}`)
	seg := a.segment(t, id)
	if seg["confirm_mail_slug"] != "confirm" || seg["confirm_locale"] != "en" {
		t.Errorf("segment = %v", seg)
	}
}

func TestSegmentConfirm_DefaultsOffAndGerman(t *testing.T) {
	a := newDOIAdmin(t)
	seg := a.segment(t, a.createSegment(t, `{"name":"plain-seg"}`))
	if seg["confirm_mail_slug"] != "" || seg["confirm_locale"] != "de" {
		t.Errorf("defaults = %v, want empty slug and de", seg)
	}
}

func TestSegmentConfirm_ListShowsSettings(t *testing.T) {
	a := newDOIAdmin(t)
	a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm"}`)
	resp := doReq(t, a.env, http.MethodGet, "/admin/segments", a.token, "")
	arr := readJSONArray(t, resp)
	if len(arr) != 1 || arr[0].(map[string]any)["confirm_mail_slug"] != "confirm" {
		t.Errorf("list = %v", arr)
	}
}

func TestSegmentConfirm_CreateRejectsInvalidSettings(t *testing.T) {
	a := newDOIAdmin(t)
	for _, body := range []string{
		`{"name":"a","confirm_mail_slug":"missing"}`,
		`{"name":"b","confirm_mail_slug":"plain"}`,
		`{"name":"c","confirm_mail_slug":"confirm","confirm_locale":"fr"}`,
		`{"name":"d","confirm_locale":""}`,
	} {
		if code, m := a.do(t, http.MethodPost, "/admin/segments", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want 400", body, code, m)
		}
	}
	resp := doReq(t, a.env, http.MethodGet, "/admin/segments", a.token, "")
	if arr := readJSONArray(t, resp); len(arr) != 0 {
		t.Errorf("invalid create still wrote %d segments", len(arr))
	}
}

func TestSegmentConfirm_PutKeepsOmittedFields(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","description":"desc","confirm_mail_slug":"confirm","confirm_locale":"en"}`)

	if code, m := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"name":"renamed"}`); code != http.StatusOK {
		t.Fatalf("PUT name: %d %v", code, m)
	}
	seg := a.segment(t, id)
	if seg["name"] != "renamed" || seg["description"] != "desc" || seg["confirm_mail_slug"] != "confirm" || seg["confirm_locale"] != "en" {
		t.Errorf("after name-only PUT: %v", seg)
	}

	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_locale":"de"}`); code != http.StatusOK {
		t.Fatalf("PUT locale: %d", code)
	}
	seg = a.segment(t, id)
	if seg["name"] != "renamed" || seg["confirm_mail_slug"] != "confirm" || seg["confirm_locale"] != "de" {
		t.Errorf("after locale-only PUT: %v", seg)
	}
}

func TestSegmentConfirm_PutEmptySlugTurnsOff(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm"}`)
	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_mail_slug":""}`); code != http.StatusOK {
		t.Fatalf("PUT: %d", code)
	}
	if seg := a.segment(t, id); seg["confirm_mail_slug"] != "" {
		t.Errorf("slug = %v, want off", seg["confirm_mail_slug"])
	}
}

func TestSegmentConfirm_PutRejectsInvalidAndChangesNothing(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","description":"d","confirm_mail_slug":"confirm"}`)
	for _, body := range []string{
		`{"name":"x","confirm_mail_slug":"plain"}`,
		`{"name":"x","confirm_mail_slug":"missing"}`,
		`{"name":"x","confirm_locale":"fr"}`,
		`{"name":""}`,
	} {
		if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
	seg := a.segment(t, id)
	if seg["name"] != "s" || seg["description"] != "d" || seg["confirm_mail_slug"] != "confirm" {
		t.Errorf("rejected PUT changed the segment: %v", seg)
	}
}

func TestSegmentConfirm_PutUnknownSegment404(t *testing.T) {
	a := newDOIAdmin(t)
	if code, _ := a.do(t, http.MethodPut, "/admin/segments/00000000-0000-0000-0000-000000000000", `{"name":"x"}`); code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", code)
	}
}

func mailID(t *testing.T, a *doiAdmin, slug string) string {
	t.Helper()
	m, err := a.env.store.GetMailBySlug(slug)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func TestConfirmMail_DeleteRefusedWhileReferenced(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm"}`)
	mid := mailID(t, a, "confirm")

	code, m := a.do(t, http.MethodDelete, "/admin/mails/"+mid, "")
	if code != http.StatusConflict {
		t.Fatalf("delete referenced mail: %d %v, want 409", code, m)
	}
	if segs, _ := m["segments"].([]any); len(segs) != 1 || segs[0] != "s" {
		t.Errorf("409 body = %v, want the referencing segment", m)
	}

	a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_mail_slug":""}`)
	if code, m := a.do(t, http.MethodDelete, "/admin/mails/"+mid, ""); code != http.StatusOK {
		t.Errorf("delete after unreferencing: %d %v, want 200", code, m)
	}
}

func TestConfirmMail_PutCannotBreakReference(t *testing.T) {
	a := newDOIAdmin(t)
	a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm"}`)
	mid := mailID(t, a, "confirm")

	for _, body := range []string{
		`{"html_body":"<p>no placeholder</p>"}`,
		`{"slug":"renamed"}`,
	} {
		if code, _ := a.do(t, http.MethodPut, "/admin/mails/"+mid, body); code != http.StatusConflict {
			t.Errorf("%s: %d, want 409", body, code)
		}
	}
	if code, _ := a.do(t, http.MethodPut, "/admin/mails/"+mid, `{"subject":"New subject","html_body":"<a href=\"{{.ConfirmURL}}\">go</a>"}`); code != http.StatusOK {
		t.Errorf("compatible edit: %d, want 200", code)
	}
}

func TestStore_ValidateSegmentConfirm(t *testing.T) {
	a := newDOIAdmin(t)
	s := a.env.store
	cases := []struct {
		slug, locale string
		ok           bool
	}{
		{"", "de", true},
		{"", "en", true},
		{"confirm", "de", true},
		{"plain", "de", false},
		{"missing", "de", false},
		{"confirm", "", false},
		{"confirm", "DE", false},
	}
	for _, c := range cases {
		err := s.ValidateSegmentConfirm(ConfirmSettings{MailSlug: c.slug, Locale: c.locale})
		if (err == nil) != c.ok {
			t.Errorf("ValidateSegmentConfirm(%q, %q) = %v, want ok=%v", c.slug, c.locale, err, c.ok)
		}
	}
	// Another tenant's mail does not count.
	other := a.env.mktHandler.store.ForTenant("other")
	if err := other.ValidateSegmentConfirm(ConfirmSettings{MailSlug: "confirm", Locale: "de"}); err == nil {
		t.Error("another tenant's mail accepted")
	}
}
