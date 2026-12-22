package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/suppression"
	"github.com/jenslaufer/launch-kit/tenant"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// suppressionEnv is a migrated database with a platform tenant, a second
// tenant "acme" (registration on), an admin in each, and the suppression
// list with x@example.com on it.
type suppressionEnv struct {
	db       *sql.DB
	tenants  *tenant.Store
	iam      *iam.Store
	registry *iam.TokenRegistry
	audit    *audit.Log
	list     *suppression.Store
	guard    *suppression.Guard
	platform *tenant.Tenant
	acme     *tenant.Tenant
}

func newSuppressionEnv(t *testing.T) *suppressionEnv {
	t.Helper()
	db := testDB(t)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	e := &suppressionEnv{db: db, tenants: tenant.NewStore(db), iam: iam.NewStore(db)}
	var err error
	if e.audit, err = audit.NewLog(db); err != nil {
		t.Fatal(err)
	}
	if e.list, err = suppression.NewStore(db); err != nil {
		t.Fatal(err)
	}
	e.guard = &suppression.Guard{Store: e.list, Audit: e.audit}
	e.registry = iam.NewTokenRegistry(e.iam, "http://issuer.test")
	e.registry.SlugFor = e.tenants.GetTenantSlug
	if e.platform, err = e.tenants.Create("platform", "Platform"); err != nil {
		t.Fatal(err)
	}
	if e.acme, err = e.tenants.Create("acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	if err := e.tenants.UpdateRegistrationEnabled(e.acme.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, tn := range []*tenant.Tenant{e.platform, e.acme} {
		if err := e.iam.ForTenant(tn.ID).SeedAdmin("admin@example.com", "admin-password-1", "Admin"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.list.Add(suppression.Entry{Email: "x@example.com", Reason: suppression.ReasonBounce, Source: suppression.SourceSES, MessageID: "ses-1"}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *suppressionEnv) adminToken(t *testing.T, tn *tenant.Tenant) string {
	t.Helper()
	ts, err := e.registry.ForTenant(tn.ID, tn.Slug)
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.iam.ForTenant(tn.ID).GetUserByEmail("admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.CreateAccessToken(u, ts.Issuer(), tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *suppressionEnv) skips(t *testing.T, tenantID string) int {
	t.Helper()
	got, err := e.audit.Query(tenantID, string(audit.ActionMailSuppressed), 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(got)
}

// waitFor polls cond, for mail sent in a goroutine after the response.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --- IAM mail ---

func TestSuppression_TenantAwareMailerSkipsWithoutError(t *testing.T) {
	e := newSuppressionEnv(t)
	fallback := &marketing.CaptureMailer{}
	tenantMailer := &marketing.CaptureMailer{}
	p := &fakeSMTPProvider{configs: map[string]struct {
		host, port, user, pass, from, fromName string
		rateMS                                 int
	}{"tid-smtp": {"smtp.example.com", "587", "u", "p", "f@example.com", "F", 0}}}
	fn := newTenantAwareMailer(p, fallback, func(string, string, string, string, string, string) marketing.Mailer { return tenantMailer }, e.guard)

	for _, tid := range []string{"tid-plain", "tid-smtp"} {
		if err := fn(tid, "X@Example.com", "s", "b"); err != nil {
			t.Errorf("%s: err = %v, want nil: a skip is no error", tid, err)
		}
		if n := e.skips(t, tid); n != 1 {
			t.Errorf("%s: %d audit entries, want 1", tid, n)
		}
	}
	if n := len(fallback.GetCaptured()) + len(tenantMailer.GetCaptured()); n != 0 {
		t.Errorf("%d mails sent to a suppressed address, want 0", n)
	}

	if err := fn("tid-plain", "ok@example.com", "s", "b"); err != nil || len(fallback.GetCaptured()) != 1 {
		t.Errorf("unlisted address: err = %v, captured = %d; want sent", err, len(fallback.GetCaptured()))
	}
}

func (e *suppressionEnv) iamHandler(mails marketing.Mailer) *iam.Handler {
	return newIAMHandler(e.iam, e.registry, "http://issuer.test", e.platform.ID, e.tenants, e.audit, mails, e.guard, time.Hour)
}

func (e *suppressionEnv) call(h http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := tenantctx.WithSlug(tenantctx.WithID(req.Context(), e.acme.ID), e.acme.Slug)
	rec := httptest.NewRecorder()
	h(rec, req.WithContext(ctx))
	return rec
}

func TestSuppression_SignupSameResponseNoMail(t *testing.T) {
	e := newSuppressionEnv(t)
	mails := &marketing.CaptureMailer{}
	h := e.iamHandler(mails)

	got := e.call(h.Register, "/register", `{"email":"x@example.com","name":"X"}`)
	want := e.call(h.Register, "/register", `{"email":"ok@example.com","name":"Ok"}`)
	if got.Code != http.StatusAccepted || got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Errorf("suppressed %d %q, other %d %q; want the same 202", got.Code, got.Body, want.Code, want.Body)
	}
	waitFor(t, "skip audit", func() bool { return e.skips(t, e.acme.ID) == 1 })
	waitFor(t, "mail to ok@", func() bool { return len(mails.GetCaptured()) == 1 })
	time.Sleep(50 * time.Millisecond)
	for _, m := range mails.GetCaptured() {
		if m.To == "x@example.com" {
			t.Error("sign-up mail sent to a suppressed address")
		}
	}
}

func TestSuppression_ForgotPasswordSameResponseNoMail(t *testing.T) {
	e := newSuppressionEnv(t)
	for _, a := range []string{"x@example.com", "ok@example.com"} {
		if _, err := e.iam.ForTenant(e.acme.ID).CreateUser(a, "user-password-1", "U"); err != nil {
			t.Fatal(err)
		}
	}
	mails := &marketing.CaptureMailer{}
	h := e.iamHandler(mails)

	got := e.call(h.ForgotPassword, "/forgot-password", `{"email":"x@example.com"}`)
	want := e.call(h.ForgotPassword, "/forgot-password", `{"email":"ok@example.com"}`)
	if got.Code != http.StatusOK || got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Errorf("suppressed %d %q, other %d %q; want the same 200", got.Code, got.Body, want.Code, want.Body)
	}
	waitFor(t, "skip audit", func() bool { return e.skips(t, e.acme.ID) == 1 })
	waitFor(t, "mail to ok@", func() bool { return len(mails.GetCaptured()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if m := mails.GetCaptured(); len(m) != 1 || m[0].To != "ok@example.com" {
		t.Errorf("captured = %+v, want only the mail to ok@example.com", m)
	}
}

// --- Platform admin API ---

func (e *suppressionEnv) adminMux() http.Handler {
	h := &suppression.AdminHandler{Store: e.list, IAMStore: e.iam, Registry: e.registry, PlatformTenantID: e.platform.ID, AuditLog: e.audit}
	mux := http.NewServeMux()
	mux.Handle("/admin/suppressions", h)
	mux.Handle("/admin/suppressions/", h)
	return mux
}

func doAdmin(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSuppressionAdmin_NeedsPlatformAdmin(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	tenantAdmin := e.adminToken(t, e.acme)
	for _, c := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodGet, "/admin/suppressions", "", http.StatusUnauthorized},
		{http.MethodDelete, "/admin/suppressions/x@example.com", "", http.StatusUnauthorized},
		{http.MethodPost, "/admin/suppressions", "", http.StatusUnauthorized},
		{http.MethodGet, "/admin/suppressions", tenantAdmin, http.StatusForbidden},
		{http.MethodPost, "/admin/suppressions", tenantAdmin, http.StatusForbidden},
		{http.MethodDelete, "/admin/suppressions/x@example.com", tenantAdmin, http.StatusForbidden},
	} {
		if rec := doAdmin(mux, c.method, c.path, c.token); rec.Code != c.want {
			t.Errorf("%s %s: status = %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
	if got, _ := e.list.Get("x@example.com"); got == nil {
		t.Error("a tenant admin removed a suppression")
	}
}

func TestSuppressionAdmin_ListPaged(t *testing.T) {
	e := newSuppressionEnv(t)
	if _, err := e.list.Add(suppression.Entry{Email: "y@example.com", Reason: suppression.ReasonComplaint, Source: suppression.SourceSES, MessageID: "ses-2"}); err != nil {
		t.Fatal(err)
	}
	mux := e.adminMux()
	tok := e.adminToken(t, e.platform)

	rec := doAdmin(mux, http.MethodGet, "/admin/suppressions", tok)
	var all []suppression.Entry
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &all) != nil || len(all) != 2 {
		t.Fatalf("list = %d %s, want 2 entries", rec.Code, rec.Body)
	}
	for _, en := range all {
		if en.Email == "" || en.Reason == "" || en.MessageID == "" || en.Source == "" || en.CreatedAt.IsZero() {
			t.Errorf("entry misses fields: %+v", en)
		}
	}

	var page []suppression.Entry
	rec = doAdmin(mux, http.MethodGet, "/admin/suppressions?limit=1&offset=1", tok)
	if json.Unmarshal(rec.Body.Bytes(), &page); len(page) != 1 || page[0].Email == all[0].Email {
		t.Errorf("page 2 = %s, want the second entry", rec.Body)
	}
	rec = doAdmin(mux, http.MethodGet, "/admin/suppressions?offset=5", tok)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("past the end = %s, want []", rec.Body)
	}
	for _, q := range []string{"limit=0", "limit=501", "limit=x", "offset=-1"} {
		if rec := doAdmin(mux, http.MethodGet, "/admin/suppressions?"+q, tok); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", q, rec.Code)
		}
	}
	if rec := doAdmin(mux, http.MethodPut, "/admin/suppressions", tok); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT: status = %d, want 405", rec.Code)
	}
}

// Delete restores mail to the address and leaves an audit entry.
func TestSuppressionAdmin_DeleteAuditsAndRestoresMail(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	tok := e.adminToken(t, e.platform)
	mails := &marketing.CaptureMailer{}
	send := newTenantAwareMailer(nil, mails, nil, e.guard)

	send(e.acme.ID, "x@example.com", "s", "b")
	if n := len(mails.GetCaptured()); n != 0 {
		t.Fatalf("%d mails before removal, want 0", n)
	}

	rec := doAdmin(mux, http.MethodDelete, "/admin/suppressions/X%40Example.com", tok)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"deleted"}` {
		t.Fatalf("delete = %d %s, want 200 deleted", rec.Code, rec.Body)
	}
	if got, _ := e.list.Get("x@example.com"); got != nil {
		t.Error("still suppressed")
	}
	entries, _ := e.audit.Query(e.platform.ID, string(audit.ActionSuppressionDelete), 10)
	if len(entries) != 1 || entries[0].Target != "x@example.com" || entries[0].Actor != "admin@example.com" || !strings.Contains(entries[0].Detail, "ses-1") {
		t.Errorf("audit = %+v, want one suppression_delete by admin@example.com", entries)
	}

	send(e.acme.ID, "x@example.com", "s", "b")
	if n := len(mails.GetCaptured()); n != 1 {
		t.Errorf("%d mails after removal, want 1", n)
	}

	if rec := doAdmin(mux, http.MethodDelete, "/admin/suppressions/x@example.com", tok); rec.Code != http.StatusNotFound {
		t.Errorf("second delete: status = %d, want 404", rec.Code)
	}
	if rec := doAdmin(mux, http.MethodGet, "/admin/suppressions/x@example.com", tok); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET one: status = %d, want 405", rec.Code)
	}
}

func TestSESTopicARNsDocumented(t *testing.T) {
	for _, f := range []string{".env.example", "deploy/.env.example", "docs/deployment.md", "docker-compose.yml", "deploy/docker-compose.prod.yml"} {
		if !strings.Contains(readRepoFile(t, f), "SES_SNS_TOPIC_ARN") {
			t.Errorf("%s does not mention SES_SNS_TOPIC_ARN", f)
		}
	}
	doc := readRepoFile(t, "docs/deployment.md")
	for _, s := range []string{"/platform/ses-feedback", "bounce@simulator.amazonses.com", "complaint@simulator.amazonses.com"} {
		if !strings.Contains(doc, s) {
			t.Errorf("docs/deployment.md does not mention %s", s)
		}
	}
}

func doAdminJSON(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A manual entry: reason and source default to manual, the address gets no
// more mail, and the platform tenant's audit log names the admin.
func TestSuppressionAdmin_CreateManual(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	tok := e.adminToken(t, e.platform)

	rec := doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok, `{"email":" New@Example.com "}`)
	var got suppression.Entry
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("create = %d %s, want 201", rec.Code, rec.Body)
	}
	if got.Email != "new@example.com" || got.Reason != suppression.ReasonManual || got.Source != suppression.SourceManual || got.ID == "" {
		t.Errorf("entry = %+v, want new@example.com, reason and source manual", got)
	}
	entries, _ := e.audit.Query(e.platform.ID, string(audit.ActionSuppressionCreate), 10)
	if len(entries) != 1 || entries[0].Target != "new@example.com" || entries[0].Actor != "admin@example.com" || entries[0].TargetID != got.ID {
		t.Errorf("audit = %+v, want one suppression_create by admin@example.com", entries)
	}

	mails := &marketing.CaptureMailer{}
	newTenantAwareMailer(nil, mails, nil, e.guard)(e.acme.ID, "new@example.com", "s", "b")
	if n := len(mails.GetCaptured()); n != 0 {
		t.Errorf("%d mails to a manually suppressed address, want 0", n)
	}
}

// Another provider's bounce, fed in by a relay, keeps its source and id.
// A second report for a listed address answers 200 with the first entry.
func TestSuppressionAdmin_CreateFromRelayAndExisting(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	tok := e.adminToken(t, e.platform)

	rec := doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok,
		`{"email":"r@example.com","reason":"bounce","detail":"HardBounce","source":"postmark","message_id":"pm-1"}`)
	var got suppression.Entry
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("create = %d %s, want 201", rec.Code, rec.Body)
	}
	if got.Reason != suppression.ReasonBounce || got.Source != "postmark" || got.MessageID != "pm-1" || got.Detail != "HardBounce" {
		t.Errorf("entry = %+v, want the relay's fields", got)
	}

	rec = doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok, `{"email":"x@example.com","reason":"complaint"}`)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("existing = %d %s, want 200", rec.Code, rec.Body)
	}
	if got.Reason != suppression.ReasonBounce || got.MessageID != "ses-1" {
		t.Errorf("existing entry = %+v, want the first report unchanged", got)
	}
	entries, _ := e.audit.Query(e.platform.ID, string(audit.ActionSuppressionCreate), 10)
	if len(entries) != 1 {
		t.Fatalf("%d create audits, want 1 (none for the existing address)", len(entries))
	}
	if d := entries[0].Detail; !strings.Contains(d, "source=postmark") || !strings.Contains(d, "message_id=pm-1") {
		t.Errorf("create audit detail = %q, want source and message id", d)
	}

	// A relay's message id stays out of the log of a tenant whose send is skipped.
	newTenantAwareMailer(nil, &marketing.CaptureMailer{}, nil, e.guard)(e.acme.ID, "r@example.com", "s", "b")
	skipped, _ := e.audit.Query(e.acme.ID, string(audit.ActionMailSuppressed), 10)
	if len(skipped) != 1 || strings.Contains(skipped[0].Detail, "pm-1") {
		t.Errorf("tenant audit = %+v, want one mail_suppressed without the relay's message id", skipped)
	}
}

func TestSuppressionAdmin_CreateRejectsBadInput(t *testing.T) {
	e := newSuppressionEnv(t)
	mux := e.adminMux()
	tok := e.adminToken(t, e.platform)
	long := strings.Repeat("a", 201)
	for _, body := range []string{
		``,
		`not json`,
		`{}`,
		`{"email":"no-at-sign"}`,
		`{"email":"Name <n@example.com>"}`,
		`{"email":"a@example.com, b@example.com"}`,
		`{"email":"a@example.com","reason":"soft"}`,
		`{"email":"a@example.com","source":"Bad Source!"}`,
		`{"email":"a@example.com","source":"` + long + `"}`,
		`{"email":"a@example.com","detail":"` + long + `"}`,
		`{"email":"a@example.com","message_id":"` + long + `"}`,
		`{"email":"a@example.com","ses_message_id":"x"}`,
		`{"email":"a@example.com","message_id":"a b"}`,
		`{"email":"a@example.com","message_id":"a\nsource=ses"}`,
		`{"email":"a@example.com","message_id":"é"}`,
		`{"email":"a@example.com"} {"email":"b@example.com"}`,
	} {
		if rec := doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok, body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
	}
	if page, _ := e.list.List(10, 0); len(page) != 1 {
		t.Errorf("%d entries after bad input, want only the seeded one", len(page))
	}
	big := `{"email":"a@example.com","detail":"` + strings.Repeat("a", 8<<10) + `"}`
	if rec := doAdminJSON(mux, http.MethodPost, "/admin/suppressions", tok, big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: status = %d, want 413", rec.Code)
	}
}
