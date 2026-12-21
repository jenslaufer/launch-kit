package marketing

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/suppression"
)

// suppressFor puts addrs on the suppression list of db and returns the list
// and the guard every send path consults, auditing into log.
func suppressFor(t *testing.T, db *sql.DB, log *audit.Log, addrs ...string) (*suppression.Store, *suppression.Guard) {
	t.Helper()
	s, err := suppression.NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if _, err := s.Add(suppression.Entry{Email: a, Reason: suppression.ReasonBounce, Source: suppression.SourceSES, MessageID: "ses-1"}); err != nil {
			t.Fatal(err)
		}
	}
	return s, &suppression.Guard{Store: s, Audit: log}
}

func skipAudits(t *testing.T, log *audit.Log, tenantID string) int {
	t.Helper()
	got, err := log.Query(tenantID, string(audit.ActionMailSuppressed), 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(got)
}

// --- Double opt-in lead capture ---

func TestSuppression_LeadCaptureSameResponseNoMail(t *testing.T) {
	env := newDOIEnv(t)
	list, guard := suppressFor(t, env.store.db, env.audit, "x@example.com")
	env.mktHandler.flowExecutor.SetSuppressor(guard)

	code, body := env.submit(t, `{"email":"X@Example.COM","segment":"free-de"}`)
	if code != 200 || body != okBody {
		t.Fatalf("suppressed address: %d %q, want 200 %q", code, body, okBody)
	}
	if n := env.mailCount("X@Example.COM") + env.mailCount("x@example.com"); n != 0 {
		t.Errorf("%d mails to a suppressed address, want 0", n)
	}
	if n := env.pendingCount(t); n != 0 {
		t.Errorf("%d pending rows for a suppressed address, want 0", n)
	}
	if n := skipAudits(t, env.audit, harnessTenantID); n != 1 {
		t.Errorf("%d mail_suppressed audit entries, want 1", n)
	}

	code2, body2 := env.submit(t, `{"email":"other@example.com","segment":"free-de"}`)
	if code2 != code || body2 != body {
		t.Errorf("other address: %d %q, suppressed: %d %q; want the same", code2, body2, code, body)
	}

	// Removed from the list, the address gets its confirmation mail again.
	if _, err := list.Delete("x@example.com"); err != nil {
		t.Fatal(err)
	}
	env.submit(t, `{"email":"x@example.com","segment":"free-de"}`)
	if n := env.mailCount("x@example.com"); n != 1 {
		t.Errorf("%d mails after removal, want 1", n)
	}
}

// The executor's mailer is wrapped too, so a send that slips past the early
// check is still stopped.
func TestSuppression_LeadConfirmationMailerWrapped(t *testing.T) {
	env := newDOIEnv(t)
	_, guard := suppressFor(t, env.store.db, env.audit, "x@example.com")
	fe := env.mktHandler.flowExecutor
	fe.SetSuppressor(guard)
	fe.SendLeadConfirmation(harnessTenantID, env.doiSeg, "x@example.com", "", nil, "tok")
	if n := env.mailCount("x@example.com"); n != 0 {
		t.Errorf("%d mails, want 0", n)
	}
	if n := skipAudits(t, env.audit, harnessTenantID); n != 1 {
		t.Errorf("%d audit entries, want 1", n)
	}
}

// --- Flow send ---

func TestSuppression_FlowSendSkipsAndAdvances(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)
	log, err := audit.NewLog(store.db)
	if err != nil {
		t.Fatal(err)
	}
	_, guard := suppressFor(t, store.db, log, "bounced@example.com")
	executor.SetSuppressor(guard)

	bad, _ := store.CreateContact("Bounced@Example.com", "B", "api")
	good, _ := store.CreateContact("good@example.com", "G", "api")
	store.CreateMail("welcome-email", "Welcome!", "<p>Hi</p>", "", "", nil)
	f, _ := store.CreateFlow("test", "", "signup", nil, "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n", "active")
	store.EnrollContact(f.ID, bad.ID)
	store.EnrollContact(f.ID, good.ID)

	executor.Tick()

	if len(mailer.sent) != 1 || mailer.sent[0].To != "good@example.com" {
		t.Fatalf("sent = %+v, want only good@example.com", mailer.sent)
	}
	enrollments, _ := store.GetEnrollmentsByFlow(f.ID)
	for _, e := range enrollments {
		if e.Status != "completed" {
			t.Errorf("enrollment of %s = %q, want completed", e.ContactID, e.Status)
		}
	}
	if n := skipAudits(t, log, store.tenantID); n != 1 {
		t.Errorf("%d audit entries, want 1", n)
	}
}

// A tenant with its own SMTP gets the same check.
func TestSuppression_FlowTenantSMTPMailerWrapped(t *testing.T) {
	store, executor, _ := newFlowExecutorTestEnv(t)
	_, guard := suppressFor(t, store.db, nil, "x@example.com")
	executor.SetSuppressor(guard)
	built := &builtMailer{}
	executor.SetTenantProvider(&fakeTenantProvider{host: "smtp.tenant.example", port: "587"})
	executor.SetMailerBuilder(func(host, port, user, pass, from, fromName string) Mailer { return built })

	err := SendMailForTenant(executor.mailerForTenant("t1"), "t1", "x@example.com", "s", "b", nil, nil)
	if !errors.Is(err, ErrSuppressed) || len(built.sent) != 0 {
		t.Errorf("err = %v, sent = %d; want ErrSuppressed and nothing sent", err, len(built.sent))
	}
}

// --- Campaign ---

func TestSuppression_CampaignSkipsAndContinues(t *testing.T) {
	mailer := &failingMailer{}
	store, sender := newSenderWithMailer(t, mailer)
	log, err := audit.NewLog(store.db)
	if err != nil {
		t.Fatal(err)
	}
	_, guard := suppressFor(t, store.db, log, "bad@example.com")
	sender.SetSuppressor(guard)

	seg, _ := store.CreateSegment("all", "")
	for _, a := range []string{"a@example.com", "bad@example.com", "c@example.com"} {
		c, _ := store.CreateContact(a, "", "test")
		store.AddContactToSegment(c.ID, seg.ID)
	}
	mail, _ := store.CreateMail("news", "News", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 2 || mailer.sent[0] == "bad@example.com" || mailer.sent[1] == "bad@example.com" {
		t.Fatalf("sent = %v, want a@ and c@ only", mailer.sent)
	}
	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "sent" {
		t.Errorf("campaign status = %q, want sent: a skip is not a failure", got.Status)
	}
	recips, _ := store.GetCampaignRecipients(camp.ID)
	for _, r := range recips {
		want := "sent"
		if r.ContactEmail == "bad@example.com" {
			want = "suppressed"
		}
		if r.Status != want {
			t.Errorf("recipient %s status = %q, want %q", r.ContactEmail, r.Status, want)
		}
	}
	if n := skipAudits(t, log, ""); n != 1 {
		t.Errorf("%d audit entries, want 1", n)
	}
}

func TestSuppression_CampaignTenantSMTPMailerWrapped(t *testing.T) {
	store, sender := newSenderWithMailer(t, &failingMailer{})
	_, guard := suppressFor(t, store.db, nil, "x@example.com")
	sender.SetSuppressor(guard)
	// Port 1 refuses: without the wrapper this would be a dial error.
	sender.SetTenantProvider(&mockTenantProvider{smtpHost: "127.0.0.1", smtpPort: "1"})

	m, _ := sender.mailerForTenant("t1")
	if err := SendMailForTenant(m, "t1", "x@example.com", "s", "b", nil, nil); !errors.Is(err, ErrSuppressed) {
		t.Errorf("err = %v, want ErrSuppressed", err)
	}
	m, _ = sender.mailerForTenant("")
	if err := SendMailForTenant(m, "", "x@example.com", "s", "b", nil, nil); !errors.Is(err, ErrSuppressed) {
		t.Errorf("fallback mailer: err = %v, want ErrSuppressed", err)
	}
}

// --- The wrapper itself ---

type stubSuppressor struct {
	skip bool
	err  error
	seen []string
}

func (s *stubSuppressor) Suppressed(tenantID, to string) (bool, error) {
	s.seen = append(s.seen, tenantID+"|"+to)
	return s.skip, s.err
}

func TestWithSuppression(t *testing.T) {
	inner := &CaptureMailer{}
	if WithSuppression(inner, nil) != Mailer(inner) {
		t.Error("nil suppressor must return the mailer unchanged")
	}

	s := &stubSuppressor{}
	m := WithSuppression(inner, s)
	if err := SendMailForTenant(m, "t1", "ok@example.com", "s", "b", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := inner.GetCapturedForTenant("t1"); len(got) != 1 {
		t.Errorf("inner got %d mails for t1, want 1: tenant id must pass through", len(got))
	}
	if len(s.seen) != 1 || s.seen[0] != "t1|ok@example.com" {
		t.Errorf("suppressor saw %v", s.seen)
	}

	s.skip = true
	if err := m.Send("x@example.com", "s", "b", nil, nil); !errors.Is(err, ErrSuppressed) {
		t.Errorf("err = %v, want ErrSuppressed", err)
	}
	s.skip, s.err = false, errors.New("db down")
	if err := m.Send("y@example.com", "s", "b", nil, nil); err == nil || errors.Is(err, ErrSuppressed) {
		t.Errorf("lookup error = %v, want a non-suppression error", err)
	}
	if n := len(inner.GetCaptured()); n != 1 {
		t.Errorf("inner got %d mails, want 1", n)
	}
}
