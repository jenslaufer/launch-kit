package marketing

import (
	"fmt"
	"testing"
)

// failingMailer returns a configurable error for specific recipient addresses.
// All other addresses are accepted and recorded.
type failingMailer struct {
	failFor map[string]error
	sent    []string
}

func (m *failingMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	if err, ok := m.failFor[to]; ok {
		return err
	}
	m.sent = append(m.sent, to)
	return nil
}

// newSenderWithMailer sets up a CampaignSender backed by a fresh in-memory DB and
// the supplied mailer. Returns the store and sender ready for sync use.
func newSenderWithMailer(t *testing.T, mailer Mailer) (*Store, *CampaignSender) {
	t.Helper()
	db := newSenderTestDB(t)
	store := NewStore(db)
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.StartSync()
	return store, sender
}

// TestSendRecoverFromPerRecipientSMTPError verifies that when one recipient's send
// fails the loop continues and the remaining recipient receives the email.
func TestSendRecoverFromPerRecipientSMTPError(t *testing.T) {
	mailer := &failingMailer{
		failFor: map[string]error{
			"bad@example.com": fmt.Errorf("connection refused"),
		},
	}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	good, _ := store.CreateContact("good@example.com", "Good", "test")
	bad, _ := store.CreateContact("bad@example.com", "Bad", "test")
	store.AddContactToSegment(good.ID, seg.ID)
	store.AddContactToSegment(bad.ID, seg.ID)

	mail, _ := store.CreateMail("smtp-error-test", "SMTP Error Test", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	// The good recipient must still have been sent to.
	if len(mailer.sent) != 1 || mailer.sent[0] != "good@example.com" {
		t.Errorf("sent = %v, want [good@example.com]", mailer.sent)
	}

	// Campaign ends as failed because not all recipients succeeded.
	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "failed" {
		t.Errorf("campaign status = %q, want failed", got.Status)
	}
}

// TestSendAllRecipientsFailMarksCampaignFailed verifies that when every recipient's
// send fails, the campaign is marked as failed.
func TestSendAllRecipientsFailMarksCampaignFailed(t *testing.T) {
	smtpErr := fmt.Errorf("smtp: auth failed")
	mailer := &failingMailer{
		failFor: map[string]error{
			"a@example.com": smtpErr,
			"b@example.com": smtpErr,
		},
	}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	ca, _ := store.CreateContact("a@example.com", "A", "test")
	cb, _ := store.CreateContact("b@example.com", "B", "test")
	store.AddContactToSegment(ca.ID, seg.ID)
	store.AddContactToSegment(cb.ID, seg.ID)

	mail, _ := store.CreateMail("all-fail", "All Fail", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 0 {
		t.Errorf("expected 0 successful sends, got %d", len(mailer.sent))
	}

	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "failed" {
		t.Errorf("campaign status = %q, want failed", got.Status)
	}
}

// TestSendPerRecipientFailureStoresErrorMessage verifies that a failed recipient
// has its error_message persisted in the DB and its status set to "failed",
// while a successful recipient is marked "sent".
func TestSendPerRecipientFailureStoresErrorMessage(t *testing.T) {
	mailer := &failingMailer{
		failFor: map[string]error{
			"bad@example.com": fmt.Errorf("550 invalid address"),
		},
	}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	good, _ := store.CreateContact("good@example.com", "Good", "test")
	bad, _ := store.CreateContact("bad@example.com", "Bad", "test")
	store.AddContactToSegment(good.ID, seg.ID)
	store.AddContactToSegment(bad.ID, seg.ID)

	mail, _ := store.CreateMail("error-message-test", "Error Message Test", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	recipients, err := store.GetCampaignRecipients(camp.ID)
	if err != nil {
		t.Fatal(err)
	}

	statusFor := make(map[string]CampaignRecipient)
	for _, r := range recipients {
		statusFor[r.ContactEmail] = r
	}

	if statusFor["bad@example.com"].Status != "failed" {
		t.Errorf("bad recipient status = %q, want failed", statusFor["bad@example.com"].Status)
	}
	if statusFor["bad@example.com"].ErrorMessage == "" {
		t.Error("bad recipient error_message should not be empty")
	}
	if statusFor["good@example.com"].Status != "sent" {
		t.Errorf("good recipient status = %q, want sent", statusFor["good@example.com"].Status)
	}
}

// TestSendTenantEmptySMTPConfigFallsBackToGlobalMailer verifies that when the
// tenant provider returns an empty host the global fallback mailer is used and
// sending completes successfully.
func TestSendTenantEmptySMTPConfigFallsBackToGlobalMailer(t *testing.T) {
	globalMailer := &failingMailer{} // succeeds for all addresses
	store, sender := newSenderWithMailer(t, globalMailer)

	// Provider with empty SMTP host — mailerForTenant should fall back to global.
	sender.SetTenantProvider(&mockTenantProvider{smtpHost: ""})

	seg, _ := store.CreateSegment("all", "")
	c, _ := store.CreateContact("user@example.com", "User", "test")
	store.AddContactToSegment(c.ID, seg.ID)

	mail, _ := store.CreateMail("fallback-test", "Fallback Test", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(globalMailer.sent) != 1 || globalMailer.sent[0] != "user@example.com" {
		t.Errorf("sent = %v, want [user@example.com]", globalMailer.sent)
	}

	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "sent" {
		t.Errorf("campaign status = %q, want sent", got.Status)
	}
}
