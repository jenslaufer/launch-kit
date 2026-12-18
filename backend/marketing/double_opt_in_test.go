package marketing

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
)

// doiEnv is a lead-capture env with one double-opt-in segment ("free-de") whose
// confirmation mail is captured, plus an active flow on that segment.
type doiEnv struct {
	*leadCaptureEnv
	mails  *CaptureMailer
	doiSeg *Segment
	flowID string
	audit  *audit.Log
}

const confirmMailBody = `<p>Hallo {{.Name}} ({{.Attr.plan}})</p><a href="{{.ConfirmURL}}">Bestätigen</a>`

func newDOIEnv(t *testing.T) *doiEnv {
	t.Helper()
	env := newLeadCaptureEnv(t)
	if _, err := env.store.CreateMail("confirm-de", "Bitte bestätigen", confirmMailBody, "", "", nil); err != nil {
		t.Fatal(err)
	}
	seg, err := env.store.CreateSegment("free-de", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetSegmentConfirm(seg.ID, ConfirmSettings{MailSlug: "confirm-de", Locale: "de"}); err != nil {
		t.Fatal(err)
	}
	seg, _ = env.store.GetSegmentByID(seg.ID)

	mails := &CaptureMailer{}
	fe := NewFlowExecutor(env.mktHandler.store, mails, "http://test-issuer")
	fe.StartSync()
	env.mktHandler.SetFlowExecutor(fe)
	env.mux.HandleFunc("/confirm/", env.mktHandler.ConfirmLead)

	log, err := audit.NewLog(env.store.db)
	if err != nil {
		t.Fatal(err)
	}
	env.mktHandler.AuditLog = log

	now := time.Now()
	flowID := "f-doi"
	if _, err := env.store.db.Exec(
		`INSERT INTO flows(id, tenant_id, name, description, trigger_event, yaml_definition, status, created_at, updated_at) VALUES(?, ?, 'welcome-de', '', ?, 'flow: welcome\n', 'active', ?, ?)`,
		flowID, harnessTenantID, "segment_added:free-de", now, now,
	); err != nil {
		t.Fatal(err)
	}
	return &doiEnv{leadCaptureEnv: env, mails: mails, doiSeg: seg, flowID: flowID, audit: log}
}

// submit posts to lead capture and returns status and raw body.
func (e *doiEnv) submit(t *testing.T, body string) (int, string) {
	t.Helper()
	resp := e.post(t, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *doiEnv) confirm(t *testing.T, method, token string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+"/confirm/"+token, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

var confirmLinkRe = regexp.MustCompile(`/marketing/confirm/([A-Za-z0-9_-]+)`)

// tokenOf returns the token in the only captured mail to addr.
func (e *doiEnv) tokenOf(t *testing.T, addr string) string {
	t.Helper()
	var bodies []string
	for _, m := range e.mails.GetCapturedForTenant(harnessTenantID) {
		if m.To == addr {
			bodies = append(bodies, m.Body)
		}
	}
	if len(bodies) == 0 {
		t.Fatalf("no confirmation mail to %s", addr)
	}
	m := confirmLinkRe.FindStringSubmatch(bodies[len(bodies)-1])
	if m == nil {
		t.Fatalf("no confirm URL in mail body: %s", bodies[len(bodies)-1])
	}
	return m[1]
}

func (e *doiEnv) mailCount(addr string) int {
	n := 0
	for _, m := range e.mails.GetCapturedForTenant(harnessTenantID) {
		if m.To == addr {
			n++
		}
	}
	return n
}

func (e *doiEnv) pendingCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.store.db.QueryRow("SELECT COUNT(*) FROM lead_confirmations").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *doiEnv) enrollments(t *testing.T, contactID string) int {
	t.Helper()
	got, err := e.store.GetEnrollmentsByContact(contactID)
	if err != nil {
		t.Fatal(err)
	}
	return len(got)
}

func (e *doiEnv) inSegment(t *testing.T, contactID string) bool {
	t.Helper()
	segs, _ := e.store.GetContactSegments(contactID)
	for _, s := range segs {
		if s.ID == e.doiSeg.ID {
			return true
		}
	}
	return false
}

func assertNoStoreNoReferrer(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

const okBody = "{\"status\":\"ok\"}\n"

// --- Submission ---

func TestDOI_SubmitSendsOnlyConfirmMailAndStoresTokenHash(t *testing.T) {
	env := newDOIEnv(t)
	code, body := env.submit(t, `{"email":"new@example.com","name":"Nora","segment":"free-de","attributes":{"plan":"pro"}}`)
	if code != http.StatusOK || body != okBody {
		t.Fatalf("response = %d %q, want 200 %q", code, body, okBody)
	}
	if n := env.mailCount("new@example.com"); n != 1 {
		t.Fatalf("got %d mails, want exactly 1 confirmation mail", n)
	}
	mail := env.mails.GetCapturedForTenant(harnessTenantID)[0]
	if mail.Subject != "Bitte bestätigen" || !strings.Contains(mail.Body, "Hallo Nora (pro)") {
		t.Errorf("mail not rendered from confirm-de: %q / %q", mail.Subject, mail.Body)
	}
	if !strings.Contains(mail.Body, `href="http://test-issuer/marketing/confirm/`) {
		t.Errorf("confirm URL missing or wrong base: %s", mail.Body)
	}
	token := env.tokenOf(t, "new@example.com")
	if len(token) < 43 {
		t.Errorf("token %q shorter than 256 bit base64url", token)
	}

	if _, err := env.store.GetContactByEmail("new@example.com"); err == nil {
		t.Error("contact written before confirmation")
	}
	var stored, name, attrs string
	var created, expires time.Time
	if err := env.store.db.QueryRow(
		"SELECT token_hash, name, attributes, created_at, expires_at FROM lead_confirmations WHERE tenant_id = ? AND email = ?",
		harnessTenantID, "new@example.com").Scan(&stored, &name, &attrs, &created, &expires); err != nil {
		t.Fatalf("pending row: %v", err)
	}
	sum := sha256.Sum256([]byte(token))
	if stored != hex.EncodeToString(sum[:]) {
		t.Errorf("stored %q, want the SHA-256 of the token", stored)
	}
	if strings.Contains(stored, token) {
		t.Error("raw token stored")
	}
	if name != "Nora" || !strings.Contains(attrs, `"plan":"pro"`) {
		t.Errorf("pending row name/attrs = %q %q", name, attrs)
	}
	if d := expires.Sub(created); d != 7*24*time.Hour {
		t.Errorf("expires - created = %v, want 7 days", d)
	}

	entries, _ := env.audit.Query(harnessTenantID, string(audit.ActionLeadCapturePending), 10)
	if len(entries) != 1 || entries[0].Actor != "public" || entries[0].Target != "free-de" {
		t.Errorf("lead_capture_pending audit = %+v, want actor public", entries)
	}
}

func TestDOI_SubmitStartsNoFlow(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"new@example.com","segment":"free-de"}`)
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM flow_enrollments").Scan(&n)
	if n != 0 {
		t.Errorf("%d enrollments before confirmation, want 0", n)
	}
}

func TestDOI_RepeatSubmitsWithinWindowChangeNothing(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"r@example.com","name":"Real","segment":"free-de","attributes":{"plan":"a"}}`)
	var hash1 string
	env.store.db.QueryRow("SELECT token_hash FROM lead_confirmations").Scan(&hash1)

	for i := 0; i < 4; i++ {
		code, body := env.submit(t, `{"email":"r@example.com","name":"Attacker","segment":"free-de","attributes":{"plan":"evil"}}`)
		if code != http.StatusOK || body != okBody {
			t.Fatalf("repeat %d: %d %q", i, code, body)
		}
	}
	if n := env.mailCount("r@example.com"); n != 1 {
		t.Errorf("%d mails within 10 minutes, want 1", n)
	}
	var hash2, name, attrs string
	env.store.db.QueryRow("SELECT token_hash, name, attributes FROM lead_confirmations").Scan(&hash2, &name, &attrs)
	if hash2 != hash1 || name != "Real" || strings.Contains(attrs, "evil") {
		t.Errorf("pending row changed inside the window: hash same=%v name=%q attrs=%q", hash1 == hash2, name, attrs)
	}
	// The first link still works.
	resp, _ := env.confirm(t, http.MethodPost, env.tokenOf(t, "r@example.com"))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("original link status = %d, want 200", resp.StatusCode)
	}
}

func TestDOI_ThrottleIsPerEmailAcrossSegments(t *testing.T) {
	env := newDOIEnv(t)
	if _, err := env.store.CreateMail("confirm-en", "Please confirm", `<a href="{{.ConfirmURL}}">Confirm</a>`, "", "", nil); err != nil {
		t.Fatal(err)
	}
	en, _ := env.store.CreateSegment("free-en", "")
	if err := env.store.SetSegmentConfirm(en.ID, ConfirmSettings{MailSlug: "confirm-en", Locale: "en"}); err != nil {
		t.Fatal(err)
	}
	env.submit(t, `{"email":"x@example.com","segment":"free-de"}`)
	code, body := env.submit(t, `{"email":"x@example.com","segment":"free-en"}`)
	if code != http.StatusOK || body != okBody {
		t.Fatalf("second segment: %d %q", code, body)
	}
	if n := env.mailCount("x@example.com"); n != 1 {
		t.Errorf("%d mails across segments within the window, want 1", n)
	}
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("%d pending rows, want 1", n)
	}
}

func TestDOI_ResubmitAfterWindowRotatesToken(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"late@example.com","name":"Old","segment":"free-de"}`)
	old := env.tokenOf(t, "late@example.com")
	env.store.db.Exec("UPDATE lead_confirmations SET last_mail_at = ?", time.Now().UTC().Add(-11*time.Minute))

	env.submit(t, `{"email":"late@example.com","name":"New","segment":"free-de"}`)
	if n := env.mailCount("late@example.com"); n != 2 {
		t.Fatalf("%d mails after the window, want 2", n)
	}
	fresh := env.tokenOf(t, "late@example.com")
	if fresh == old {
		t.Fatal("token not rotated")
	}
	if resp, _ := env.confirm(t, http.MethodPost, old); resp.StatusCode != http.StatusNotFound {
		t.Errorf("old token status = %d, want 404", resp.StatusCode)
	}
	if resp, _ := env.confirm(t, http.MethodPost, fresh); resp.StatusCode != http.StatusOK {
		t.Errorf("new token status = %d, want 200", resp.StatusCode)
	}
	c, err := env.store.GetContactByEmail("late@example.com")
	if err != nil || c.Name != "New" {
		t.Errorf("contact = %+v, %v; want name New", c, err)
	}
}

func TestDOI_MemberAndUnsubscribedGetNoMail(t *testing.T) {
	env := newDOIEnv(t)
	member, _ := env.store.CreateContact("member@example.com", "M", "import")
	env.store.AddContactToSegment(member.ID, env.doiSeg.ID)
	gone, _ := env.store.CreateContact("gone@example.com", "G", "import")
	env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", gone.ID)

	_, fresh := env.submit(t, `{"email":"fresh@example.com","segment":"free-de"}`)
	for _, addr := range []string{"member@example.com", "gone@example.com"} {
		code, body := env.submit(t, `{"email":"`+addr+`","segment":"free-de"}`)
		if code != http.StatusOK || body != fresh {
			t.Errorf("%s: %d %q, want byte-identical %q", addr, code, body, fresh)
		}
		if n := env.mailCount(addr); n != 0 {
			t.Errorf("%s got %d mails, want 0", addr, n)
		}
	}
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("%d pending rows, want 1 (only the fresh address)", n)
	}
	if env.inSegment(t, gone.ID) {
		t.Error("unsubscribed contact re-segmented")
	}
}

// Every outcome of a valid submission answers with the same bytes, including
// an unknown segment and the honeypot.
func TestDOI_AllOutcomesByteIdentical(t *testing.T) {
	env := newDOIEnv(t)
	member, _ := env.store.CreateContact("member@example.com", "M", "import")
	env.store.AddContactToSegment(member.ID, env.doiSeg.ID)
	for _, b := range []string{
		`{"email":"a@example.com","segment":"free-de"}`,
		`{"email":"a@example.com","segment":"free-de"}`,
		`{"email":"member@example.com","segment":"free-de"}`,
		`{"email":"a@example.com","segment":"no-such-segment"}`,
		`{"email":"a@example.com","segment":"free-de","hp":"bot"}`,
	} {
		if code, body := env.submit(t, b); code != http.StatusOK || body != okBody {
			t.Errorf("%s: %d %q", b, code, body)
		}
	}
}

func TestDOI_InvalidInputStillRejectedBeforeAnyWrite(t *testing.T) {
	env := newDOIEnv(t)
	for _, b := range []string{
		`{"email":"not-an-email","segment":"free-de"}`,
		`{"email":"a@example.com","name":"visit evil.com","segment":"free-de"}`,
		`{"email":"a@example.com","segment":"free-de","attributes":{"x":"https://evil.example"}}`,
	} {
		if code, _ := env.submit(t, b); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", b, code)
		}
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("%d pending rows after invalid input", n)
	}
	if n := len(env.mails.GetCaptured()); n != 0 {
		t.Errorf("%d mails after invalid input", n)
	}
}

func TestDOI_TenantCapStillApplies(t *testing.T) {
	env := newDOIEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(1, time.Hour)
	env.submit(t, `{"email":"a@example.com","segment":"free-de"}`)
	if code, _ := env.submit(t, `{"email":"b@example.com","segment":"free-de"}`); code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", code)
	}
	if n := env.mailCount("b@example.com"); n != 0 {
		t.Errorf("capped submission sent %d mails", n)
	}
}

func TestDOI_SMTPFailureKeepsRowAndReturnsOK(t *testing.T) {
	env := newDOIEnv(t)
	fe := NewFlowExecutor(env.mktHandler.store, &failingMailer{failFor: map[string]error{"a@example.com": errors.New("smtp down")}}, "http://test-issuer")
	fe.StartSync()
	env.mktHandler.SetFlowExecutor(fe)
	code, body := env.submit(t, `{"email":"a@example.com","segment":"free-de"}`)
	if code != http.StatusOK || body != okBody {
		t.Fatalf("response = %d %q", code, body)
	}
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("%d pending rows, want 1 kept after SMTP failure", n)
	}
}

// A confirmation mail whose slug no longer resolves is logged, not fatal.
func TestDOI_MissingConfirmMailStillReturnsOK(t *testing.T) {
	env := newDOIEnv(t)
	env.store.db.Exec("UPDATE segments SET confirm_mail_slug = 'vanished' WHERE id = ?", env.doiSeg.ID)
	if code, body := env.submit(t, `{"email":"a@example.com","segment":"free-de"}`); code != http.StatusOK || body != okBody {
		t.Fatalf("response = %d %q", code, body)
	}
	if n := len(env.mails.GetCaptured()); n != 0 {
		t.Errorf("%d mails sent without a confirmation mail", n)
	}
}

// A segment without confirm_mail_slug keeps today's single opt-in.
func TestDOI_SegmentWithoutSettingJoinsImmediately(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"single@example.com","segment":"leads"}`)
	c, err := env.store.GetContactByEmail("single@example.com")
	if err != nil {
		t.Fatalf("contact not created at once: %v", err)
	}
	if c.ConsentSource != "lead_capture" {
		t.Errorf("consent_source = %q", c.ConsentSource)
	}
	if n := len(env.mails.GetCaptured()); n != 0 {
		t.Errorf("%d confirmation mails for a single-opt-in segment", n)
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("%d pending rows for a single-opt-in segment", n)
	}
}

// --- Confirmation endpoint ---

func TestDOI_GetRendersConfirmPageAndChangesNothing(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"g@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "g@example.com")

	for i := 0; i < 2; i++ {
		resp, body := env.confirm(t, http.MethodGet, token)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET status = %d", resp.StatusCode)
		}
		assertNoStoreNoReferrer(t, resp)
		if !strings.Contains(body, `<form method="POST">`) || !strings.Contains(body, "Anmeldung bestätigen") {
			t.Errorf("confirm page lacks the German form: %s", body)
		}
		if !strings.Contains(body, "g@example.com") {
			t.Error("confirm page does not name the address")
		}
	}
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("GET changed pending rows: %d", n)
	}
	if _, err := env.store.GetContactByEmail("g@example.com"); err == nil {
		t.Error("GET created a contact")
	}
}

func TestDOI_PostConfirmsOnceAndStartsFlowOnce(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"p@example.com","name":"Pia","segment":"free-de","attributes":{"plan":"pro"}}`)
	token := env.tokenOf(t, "p@example.com")

	before := time.Now().UTC().Add(-time.Second)
	resp, body := env.confirm(t, http.MethodPost, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST status = %d: %s", resp.StatusCode, body)
	}
	assertNoStoreNoReferrer(t, resp)
	if !strings.Contains(body, "Bestätigt") {
		t.Errorf("success page: %s", body)
	}
	c, err := env.store.GetContactByEmail("p@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	if c.ConsentSource != "lead_capture_double_opt_in" {
		t.Errorf("consent_source = %q", c.ConsentSource)
	}
	if c.ConsentAt.Before(before) {
		t.Errorf("consent_at %v is not the confirmation time", c.ConsentAt)
	}
	if c.Name != "Pia" || c.Attributes["plan"] != "pro" {
		t.Errorf("contact name/attrs = %q %v, want them from the pending row", c.Name, c.Attributes)
	}
	if !env.inSegment(t, c.ID) {
		t.Error("contact not in segment")
	}
	if n := env.enrollments(t, c.ID); n != 1 {
		t.Errorf("%d enrollments, want 1", n)
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("pending row not deleted")
	}

	resp2, body2 := env.confirm(t, http.MethodPost, token)
	if resp2.StatusCode != http.StatusNotFound {
		t.Errorf("second POST = %d, want 404", resp2.StatusCode)
	}
	assertNoStoreNoReferrer(t, resp2)
	if !strings.Contains(body2, "ungültig") || !strings.Contains(body2, "invalid") {
		t.Errorf("404 page not bilingual: %s", body2)
	}
	if n := env.enrollments(t, c.ID); n != 1 {
		t.Errorf("%d enrollments after second POST, want 1", n)
	}

	entries, _ := env.audit.Query(harnessTenantID, string(audit.ActionLeadCaptureConfirmed), 10)
	if len(entries) != 1 || entries[0].Actor != "p@example.com" || entries[0].Target != "free-de" {
		t.Errorf("lead_capture_confirmed audit = %+v", entries)
	}
}

func TestDOI_EnglishSegmentRendersEnglishPages(t *testing.T) {
	env := newDOIEnv(t)
	env.store.SetSegmentConfirm(env.doiSeg.ID, ConfirmSettings{MailSlug: "confirm-de", Locale: "en"})
	env.submit(t, `{"email":"en@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "en@example.com")

	_, get := env.confirm(t, http.MethodGet, token)
	if !strings.Contains(get, "Confirm your subscription") || !strings.Contains(get, `lang="en"`) {
		t.Errorf("GET page not English: %s", get)
	}
	_, post := env.confirm(t, http.MethodPost, token)
	if !strings.Contains(post, "Confirmed") {
		t.Errorf("success page not English: %s", post)
	}
}

func TestDOI_ExistingContactKeepsAttributesAndJoins(t *testing.T) {
	env := newDOIEnv(t)
	pre, _ := env.store.CreateContactWithAttributes("old@example.com", "Old", "import", map[string]string{"plan": "free"})
	env.submit(t, `{"email":"old@example.com","name":"Changed","segment":"free-de","attributes":{"plan":"pro"}}`)
	if n := env.mailCount("old@example.com"); n != 1 {
		t.Fatalf("%d mails to existing non-member, want 1", n)
	}
	env.confirm(t, http.MethodPost, env.tokenOf(t, "old@example.com"))
	c, _ := env.store.GetContactByEmail("old@example.com")
	if c.ID != pre.ID || c.Name != "Old" || c.Attributes["plan"] != "free" || c.ConsentSource != "import" {
		t.Errorf("existing contact changed: %+v", c)
	}
	if !env.inSegment(t, c.ID) {
		t.Error("existing contact not added to segment")
	}
	if n := env.enrollments(t, c.ID); n != 1 {
		t.Errorf("%d enrollments, want 1", n)
	}
}

func TestDOI_UnsubscribedAfterSubmitIsNotSegmented(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"u@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "u@example.com")
	c, _ := env.store.CreateContact("u@example.com", "U", "import")
	env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", c.ID)

	resp, body := env.confirm(t, http.MethodPost, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertNoStoreNoReferrer(t, resp)
	if strings.Contains(body, "Du bekommst jetzt") {
		t.Errorf("page claims a subscription for an unsubscribed contact: %s", body)
	}
	if env.inSegment(t, c.ID) || env.enrollments(t, c.ID) != 0 {
		t.Error("unsubscribed contact re-segmented or enrolled")
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("pending row kept: %d", n)
	}
}

func TestDOI_ExpiredTokenIs404(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"e@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "e@example.com")
	env.store.db.Exec("UPDATE lead_confirmations SET expires_at = ?", time.Now().UTC().Add(-time.Minute))

	for _, m := range []string{http.MethodGet, http.MethodPost} {
		resp, _ := env.confirm(t, m, token)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s expired = %d, want 404", m, resp.StatusCode)
		}
		assertNoStoreNoReferrer(t, resp)
	}
	if _, err := env.store.GetContactByEmail("e@example.com"); err == nil {
		t.Error("expired token created a contact")
	}
}

func TestDOI_OtherTenantTokenIs404(t *testing.T) {
	env := newDOIEnv(t)
	other := env.mktHandler.store.ForTenant("other-tenant")
	seg, _ := other.CreateSegment("free-de", "")
	token, err := other.UpsertLeadConfirmation(seg.ID, "o@example.com", "", nil, time.Now().UTC())
	if err != nil || token == "" {
		t.Fatalf("upsert: %q %v", token, err)
	}
	resp, _ := env.confirm(t, http.MethodPost, token)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("cross-tenant POST = %d, want 404", resp.StatusCode)
	}
	if _, err := other.GetContactByEmail("o@example.com"); err == nil {
		t.Error("cross-tenant POST created a contact")
	}
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("cross-tenant POST touched the pending row")
	}
}

func TestDOI_GarbageTokensAre404(t *testing.T) {
	env := newDOIEnv(t)
	for _, tok := range []string{"x", strings.Repeat("a", 43), strings.Repeat("a", 500), ""} {
		resp, _ := env.confirm(t, http.MethodPost, tok)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("token %q = %d, want 404", tok, resp.StatusCode)
		}
	}
	resp, _ := env.confirm(t, http.MethodPut, "x")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT = %d, want 405", resp.StatusCode)
	}
}

func TestDOI_ConcurrentPostsConfirmOnce(t *testing.T) {
	env := newDOIEnv(t)
	env.store.db.SetMaxOpenConns(1) // one in-memory database for all goroutines
	env.submit(t, `{"email":"c@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "c@example.com")

	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := env.confirm(t, http.MethodPost, token)
			mu.Lock()
			codes[resp.StatusCode]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[http.StatusOK] != 1 || codes[http.StatusNotFound] != 7 {
		t.Errorf("codes = %v, want one 200 and seven 404", codes)
	}
	c, _ := env.store.GetContactByEmail("c@example.com")
	if n := env.enrollments(t, c.ID); n != 1 {
		t.Errorf("%d enrollments, want 1", n)
	}
}

// --- Store ---

func TestDeleteExpiredLeadConfirmations(t *testing.T) {
	env := newDOIEnv(t)
	now := time.Now().UTC()
	a := env.mktHandler.store.ForTenant("t-a")
	b := env.mktHandler.store.ForTenant("t-b")
	segA, _ := a.CreateSegment("s", "")
	segB, _ := b.CreateSegment("s", "")
	a.UpsertLeadConfirmation(segA.ID, "old@example.com", "", nil, now.Add(-8*24*time.Hour))
	b.UpsertLeadConfirmation(segB.ID, "old@example.com", "", nil, now.Add(-8*24*time.Hour))
	keep, _ := a.UpsertLeadConfirmation(segA.ID, "new@example.com", "", nil, now)

	n, err := env.mktHandler.store.DeleteExpiredLeadConfirmations(now)
	if err != nil || n != 2 {
		t.Fatalf("deleted %d, %v; want 2 expired rows across tenants", n, err)
	}
	if _, err := a.PendingLeadConfirmation(keep, now); err != nil {
		t.Errorf("unexpired row deleted: %v", err)
	}
}

func TestLeadConfirmation_SegmentDeleteRemovesPendingRows(t *testing.T) {
	env := newDOIEnv(t)
	env.store.db.SetMaxOpenConns(1)
	env.store.db.Exec("PRAGMA foreign_keys = ON")
	env.submit(t, `{"email":"a@example.com","segment":"free-de"}`)
	if _, err := env.store.DeleteSegment(env.doiSeg.ID); err != nil {
		t.Fatal(err)
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("%d pending rows outlived their segment", n)
	}
}

func TestApplyContactMailVars_ConfirmURL(t *testing.T) {
	got := applyContactMailVars(`<a href="{{.ConfirmURL}}">x</a>`, mailVars{ConfirmURL: "https://h/t/s/marketing/confirm/abc"})
	if got != `<a href="https://h/t/s/marketing/confirm/abc">x</a>` {
		t.Errorf("got %q", got)
	}
	// Flow and campaign mail carry no confirm URL: the placeholder stays.
	if got := applyContactMailVars(`{{.ConfirmURL}}`, mailVars{}); got != `{{.ConfirmURL}}` {
		t.Errorf("empty ConfirmURL rendered %q", got)
	}
}

// An address that never confirms leaves no trace once its pending row is
// gone: the audit log holds no copy of it.
func TestDOI_UnconfirmedAddressNotInAuditLog(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"never@example.com","segment":"free-de"}`)
	var n int
	if err := env.store.db.QueryRow("SELECT COUNT(*) FROM audit_logs WHERE actor LIKE '%never@%' OR target LIKE '%never@%' OR detail LIKE '%never@%'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d audit rows name the unconfirmed address", n)
	}
}

// All work of a double-opt-in submission runs after the response, so its
// duration cannot tell new, pending, member and unsubscribed apart.
func TestDOI_SubmitDefersAllWork(t *testing.T) {
	env := newDOIEnv(t)
	var deferred []func()
	env.mktHandler.runAsync = func(fn func()) { deferred = append(deferred, fn) }

	code, body := env.submit(t, `{"email":"later@example.com","segment":"free-de"}`)
	if code != http.StatusOK || body != okBody {
		t.Fatalf("response = %d %q", code, body)
	}
	if len(deferred) != 1 {
		t.Fatalf("%d deferred jobs, want 1", len(deferred))
	}
	if n := env.pendingCount(t); n != 0 {
		t.Error("pending row written inside the request")
	}
	if entries, _ := env.audit.Query(harnessTenantID, string(audit.ActionLeadCapturePending), 10); len(entries) != 0 {
		t.Error("audit written inside the request")
	}
	if n := env.mailCount("later@example.com"); n != 0 {
		t.Error("mail sent inside the request")
	}

	deferred[0]()
	if n := env.pendingCount(t); n != 1 {
		t.Errorf("after the job: %d pending rows, want 1", n)
	}
	if n := env.mailCount("later@example.com"); n != 1 {
		t.Errorf("after the job: %d mails, want 1", n)
	}
}

// A single-opt-in segment keeps its synchronous path.
func TestDOI_SingleOptInNotDeferred(t *testing.T) {
	env := newDOIEnv(t)
	env.mktHandler.runAsync = func(fn func()) { t.Error("single opt-in deferred") }
	env.submit(t, `{"email":"now@example.com","segment":"leads"}`)
	if _, err := env.store.GetContactByEmail("now@example.com"); err != nil {
		t.Errorf("contact not created in the request: %v", err)
	}
}

// Letter case does not get an address past the unsubscribe or member check.
func TestDOI_CaseVariantsOfUnsubscribedAndMembersGetNoMail(t *testing.T) {
	env := newDOIEnv(t)
	gone, _ := env.store.CreateContact("gone@example.com", "G", "import")
	env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", gone.ID)
	member, _ := env.store.CreateContact("member@example.com", "M", "import")
	env.store.AddContactToSegment(member.ID, env.doiSeg.ID)

	for _, addr := range []string{"Gone@Example.com", "MEMBER@example.com"} {
		env.submit(t, `{"email":"`+addr+`","segment":"free-de"}`)
		if n := env.mailCount(addr); n != 0 {
			t.Errorf("%s got %d mails, want 0", addr, n)
		}
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("%d pending rows for case variants", n)
	}
}

// Confirming a case variant reuses the existing contact instead of adding a
// second one, and respects its unsubscribe.
func TestDOI_ConfirmCaseVariantReusesContact(t *testing.T) {
	env := newDOIEnv(t)
	env.submit(t, `{"email":"Mixed@example.com","segment":"free-de"}`)
	token := env.tokenOf(t, "Mixed@example.com")
	pre, _ := env.store.CreateContact("mixed@example.com", "M", "import")

	env.confirm(t, http.MethodPost, token)
	var n int
	env.store.db.QueryRow("SELECT COUNT(*) FROM contacts WHERE lower(email) = 'mixed@example.com'").Scan(&n)
	if n != 1 {
		t.Errorf("%d contacts for one mailbox, want 1", n)
	}
	if !env.inSegment(t, pre.ID) {
		t.Error("existing contact not added to the segment")
	}

	env.submit(t, `{"email":"Other@example.com","segment":"free-de"}`)
	token = env.tokenOf(t, "Other@example.com")
	gone, _ := env.store.CreateContact("other@example.com", "O", "import")
	env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", gone.ID)
	env.confirm(t, http.MethodPost, token)
	if env.inSegment(t, gone.ID) {
		t.Error("unsubscribed case variant re-segmented")
	}
	if _, err := env.store.GetContactByEmail("Other@example.com"); err == nil {
		t.Error("second contact created next to an unsubscribed one")
	}
}
