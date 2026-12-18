package marketing

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
)

const pageURL = "https://example.com/bestaetigen"

var fragmentTokenRe = regexp.MustCompile(`#t=([A-Za-z0-9_-]{43})"`)

// newPageEnv is a DOI env whose segment sends leads to the tenant's own page.
func newPageEnv(t *testing.T) *doiEnv {
	t.Helper()
	env := newDOIEnv(t)
	if err := env.store.SetSegmentConfirm(env.doiSeg.ID, ConfirmSettings{MailSlug: "confirm-de", Locale: "de", PageURL: pageURL}); err != nil {
		t.Fatal(err)
	}
	env.mux.HandleFunc("/public/confirm", env.mktHandler.PublicConfirmLead)
	return env
}

func (e *doiEnv) fragmentToken(t *testing.T, addr string) string {
	t.Helper()
	var last string
	for _, m := range e.mails.GetCapturedForTenant(harnessTenantID) {
		if m.To == addr {
			last = m.Body
		}
	}
	m := fragmentTokenRe.FindStringSubmatch(last)
	if m == nil {
		t.Fatalf("no page-URL token in mail: %s", last)
	}
	return m[1]
}

func (e *doiEnv) publicConfirm(t *testing.T, method, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+"/public/confirm", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestStore_ValidateConfirmPageURL(t *testing.T) {
	a := newDOIAdmin(t)
	s := a.env.store
	ok := []string{
		"",
		"https://example.com/bestaetigen",
		"https://example.com",
		"https://example.com/de/bestaetigen/?src=mail&x=1",
		"https://xn--mller-kva.de/bestaetigen",
		"https://example.com:8443/c",
	}
	bad := []string{
		"http://example.com/c",
		"javascript:alert(1)",
		"/bestaetigen",
		"example.com/bestaetigen",
		"https:///nohost",
		"https://example.com/c#x",
		"https://example.com/c#",
		"https://user:pw@example.com/c",
		"https://user@example.com/c",
		"https://müller.de/c",
		"https://example.com/a b",
		"https://example.com/a\tb",
		"https://example.com/a\"b",
		"https://example.com/a<b",
		"https://example.com/a>b",
		"https://example.com/a'b",
		"https://example.com/" + strings.Repeat("a", 2048),
		" https://example.com/c",
	}
	for _, u := range ok {
		if err := s.ValidateSegmentConfirm(ConfirmSettings{MailSlug: "confirm", Locale: "de", PageURL: u}); err != nil {
			t.Errorf("%q rejected: %v", u, err)
		}
	}
	for _, u := range bad {
		if err := s.ValidateSegmentConfirm(ConfirmSettings{MailSlug: "confirm", Locale: "de", PageURL: u}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	// A page URL needs a confirmation mail: without one it would never be used.
	if err := s.ValidateSegmentConfirm(ConfirmSettings{Locale: "de", PageURL: pageURL}); err == nil {
		t.Error("page URL without mail slug accepted")
	}
}

func TestPageURL_MailLinksToTenantPageWithFragmentToken(t *testing.T) {
	env := newPageEnv(t)
	env.submit(t, `{"email":"p@example.com","segment":"free-de"}`)
	body := env.mails.GetCapturedForTenant(harnessTenantID)[0].Body
	if !strings.Contains(body, `href="`+pageURL+`#t=`) {
		t.Errorf("mail does not link to the page with #t=: %s", body)
	}
	if strings.Contains(body, "/marketing/confirm/") {
		t.Errorf("mail still carries the hosted link: %s", body)
	}
	token := env.fragmentToken(t, "p@example.com")
	if strings.Contains(body, "?"+token) || strings.Contains(body, "="+token+"&") {
		t.Error("token in a query string")
	}
}

func TestPageURL_QueryStringKeptAndEscaped(t *testing.T) {
	env := newDOIEnv(t)
	u := "https://example.com/c?src=mail&x=1"
	if err := env.store.SetSegmentConfirm(env.doiSeg.ID, ConfirmSettings{MailSlug: "confirm-de", Locale: "de", PageURL: u}); err != nil {
		t.Fatal(err)
	}
	env.submit(t, `{"email":"q@example.com","segment":"free-de"}`)
	body := env.mails.GetCapturedForTenant(harnessTenantID)[0].Body
	if !strings.Contains(body, `href="https://example.com/c?src=mail&amp;x=1#t=`) {
		t.Errorf("query string not kept or not HTML-escaped: %s", body)
	}
}

func TestPublicConfirm_ConfirmsOnceAndStartsFlow(t *testing.T) {
	env := newPageEnv(t)
	env.submit(t, `{"email":"p@example.com","name":"Pia","segment":"free-de"}`)
	token := env.fragmentToken(t, "p@example.com")

	resp, body := env.publicConfirm(t, http.MethodPost, `{"token":"`+token+`"}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != `{"status":"confirmed"}` {
		t.Fatalf("POST = %d %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	c, err := env.store.GetContactByEmail("p@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if c.ConsentSource != ConsentDoubleOptIn || !env.inSegment(t, c.ID) || env.enrollments(t, c.ID) != 1 {
		t.Errorf("contact %+v not confirmed into the segment with one flow", c)
	}
	entries, _ := env.audit.Query(harnessTenantID, string(audit.ActionLeadCaptureConfirmed), 10)
	if len(entries) != 1 || entries[0].Actor != "p@example.com" {
		t.Errorf("confirmed audit = %+v", entries)
	}

	resp2, body2 := env.publicConfirm(t, http.MethodPost, `{"token":"`+token+`"}`)
	if resp2.StatusCode != http.StatusNotFound {
		t.Errorf("second POST = %d %s, want 404", resp2.StatusCode, body2)
	}
	if env.enrollments(t, c.ID) != 1 {
		t.Error("second POST enrolled again")
	}
}

func TestPublicConfirm_UnsubscribedIsNotSegmented(t *testing.T) {
	env := newPageEnv(t)
	env.submit(t, `{"email":"u@example.com","segment":"free-de"}`)
	token := env.fragmentToken(t, "u@example.com")
	c, _ := env.store.CreateContact("u@example.com", "U", "import")
	env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", c.ID)

	resp, body := env.publicConfirm(t, http.MethodPost, `{"token":"`+token+`"}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != `{"status":"unsubscribed"}` {
		t.Fatalf("POST = %d %s", resp.StatusCode, body)
	}
	if env.inSegment(t, c.ID) || env.enrollments(t, c.ID) != 0 {
		t.Error("unsubscribed contact re-segmented or enrolled")
	}
	entries, _ := env.audit.Query(harnessTenantID, string(audit.ActionLeadCaptureSkipped), 10)
	if len(entries) != 1 {
		t.Errorf("skipped audit = %+v", entries)
	}
}

// Every failure looks the same, so the endpoint reveals nothing beyond
// confirmed / unsubscribed / 404.
func TestPublicConfirm_AllFailuresIdentical404(t *testing.T) {
	env := newPageEnv(t)
	env.submit(t, `{"email":"e@example.com","segment":"free-de"}`)
	expired := env.fragmentToken(t, "e@example.com")
	env.store.db.Exec("UPDATE lead_confirmations SET expires_at = ?", time.Now().UTC().Add(-time.Minute))

	bodies := map[string]string{
		"unknown":    `{"token":"` + strings.Repeat("a", 43) + `"}`,
		"expired":    `{"token":"` + expired + `"}`,
		"malformed":  `{"token":"x"}`,
		"empty":      `{"token":""}`,
		"missing":    `{}`,
		"non-json":   `token=abc`,
		"no body":    ``,
		"wrong type": `{"token":42}`,
	}
	var first string
	for name, b := range bodies {
		resp, body := env.publicConfirm(t, http.MethodPost, b)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", name, resp.StatusCode)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: no Cache-Control no-store", name)
		}
		if first == "" {
			first = body
		} else if body != first {
			t.Errorf("%s: body %q differs from %q", name, body, first)
		}
	}
	if _, err := env.store.GetContactByEmail("e@example.com"); err == nil {
		t.Error("expired token created a contact")
	}
}

func TestPublicConfirm_BodyLimit(t *testing.T) {
	env := newPageEnv(t)
	pad := func(n int) string {
		b := `{"token":"` + strings.Repeat("a", 43) + `"}`
		return b + strings.Repeat(" ", n-len(b))
	}
	if resp, body := env.publicConfirm(t, http.MethodPost, pad(4097)); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("4097 bytes = %d %s, want 413", resp.StatusCode, body)
	}
	if resp, _ := env.publicConfirm(t, http.MethodPost, pad(4096)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("4096 bytes = %d, want the 404 of an unknown token", resp.StatusCode)
	}
}

func TestPublicConfirm_OnlyPost(t *testing.T) {
	env := newPageEnv(t)
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if resp, _ := env.publicConfirm(t, m, ""); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, resp.StatusCode)
		}
	}
}

// Mails sent before the page URL was set carry hosted links; those keep
// working, and a token redeems once across both paths.
func TestPageURL_HostedLinksKeepWorkingAndTokenSingleUse(t *testing.T) {
	env := newDOIEnv(t)
	env.mux.HandleFunc("/public/confirm", env.mktHandler.PublicConfirmLead)
	env.submit(t, `{"email":"h@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "h@example.com")
	if err := env.store.SetSegmentConfirm(env.doiSeg.ID, ConfirmSettings{MailSlug: "confirm-de", Locale: "de", PageURL: pageURL}); err != nil {
		t.Fatal(err)
	}

	resp, _ := env.confirm(t, http.MethodPost, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hosted POST = %d, want 200", resp.StatusCode)
	}
	if resp, _ := env.publicConfirm(t, http.MethodPost, `{"token":"`+token+`"}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("public POST after hosted confirm = %d, want 404", resp.StatusCode)
	}
}

func TestApplyContactMailVars_ConfirmURLEscaped(t *testing.T) {
	got := applyContactMailVars(`<a href="{{.ConfirmURL}}">x</a>`, mailVars{ConfirmURL: "https://h/c?a=1&b=2#t=abc"})
	if got != `<a href="https://h/c?a=1&amp;b=2#t=abc">x</a>` {
		t.Errorf("got %q", got)
	}
}

// --- Admin API ---

func TestSegmentPageURL_CreateAndList(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm","confirm_page_url":"`+pageURL+`"}`)
	if seg := a.segment(t, id); seg["confirm_page_url"] != pageURL {
		t.Errorf("segment = %v", seg)
	}
	plain := a.segment(t, a.createSegment(t, `{"name":"plain"}`))
	if plain["confirm_page_url"] != "" {
		t.Errorf("default page URL = %v, want empty", plain["confirm_page_url"])
	}
}

func TestSegmentPageURL_CreateRejectsInvalid(t *testing.T) {
	a := newDOIAdmin(t)
	for _, body := range []string{
		`{"name":"a","confirm_mail_slug":"confirm","confirm_page_url":"http://example.com/c"}`,
		`{"name":"b","confirm_mail_slug":"confirm","confirm_page_url":"https://example.com/c#x"}`,
		`{"name":"c","confirm_page_url":"` + pageURL + `"}`,
	} {
		if code, m := a.do(t, http.MethodPost, "/admin/segments", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want 400", body, code, m)
		}
	}
	resp := doReq(t, a.env, http.MethodGet, "/admin/segments", a.token, "")
	if arr := readJSONArray(t, resp); len(arr) != 0 {
		t.Errorf("invalid create wrote %d segments", len(arr))
	}
}

func TestSegmentPageURL_PutKeepsClearsAndChecksMergedState(t *testing.T) {
	a := newDOIAdmin(t)
	id := a.createSegment(t, `{"name":"s","confirm_mail_slug":"confirm","confirm_page_url":"`+pageURL+`"}`)

	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"name":"renamed","confirm_locale":"en"}`); code != http.StatusOK {
		t.Fatalf("PUT without page URL: %d", code)
	}
	if seg := a.segment(t, id); seg["confirm_page_url"] != pageURL {
		t.Errorf("omitted page URL not kept: %v", seg)
	}

	// Clearing the slug while the URL stays stored would leave a dead URL.
	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_mail_slug":""}`); code != http.StatusBadRequest {
		t.Errorf("clearing slug with URL stored: %d, want 400", code)
	}
	if seg := a.segment(t, id); seg["confirm_mail_slug"] != "confirm" || seg["confirm_page_url"] != pageURL {
		t.Errorf("rejected PUT changed the segment: %v", seg)
	}

	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_page_url":"http://x.com"}`); code != http.StatusBadRequest {
		t.Errorf("invalid URL PUT: %d, want 400", code)
	}

	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_page_url":""}`); code != http.StatusOK {
		t.Fatalf("clear URL: %d", code)
	}
	if seg := a.segment(t, id); seg["confirm_page_url"] != "" || seg["confirm_mail_slug"] != "confirm" {
		t.Errorf("after clearing URL: %v", seg)
	}

	// Both cleared together is fine.
	a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_page_url":"`+pageURL+`"}`)
	if code, _ := a.do(t, http.MethodPut, "/admin/segments/"+id, `{"confirm_mail_slug":"","confirm_page_url":""}`); code != http.StatusOK {
		t.Errorf("clearing both: %d, want 200", code)
	}
}
