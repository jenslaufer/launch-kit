package marketing

import (
	"net/http"
	"testing"
)

// setupRecipientForConsent creates a contact + campaign + one recipient under the
// harness tenant and returns the contact ID and recipient ID. Mirrors the
// campaign-send setup used by the cross-tenant RecordOpen store tests.
func setupRecipientForConsent(t *testing.T, env *testHandlerEnv) (contactID, recipientID string) {
	t.Helper()
	s := env.store
	seg, err := s.CreateSegment("consent-seg", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateContact("recipient@example.com", "R", "api")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddContactToSegment(c.ID, seg.ID); err != nil {
		t.Fatal(err)
	}
	mail, err := s.CreateMail("consent-mail", "Subj", "<p>hi</p>", "N", "n@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	camp, err := s.CreateCampaign(mail.ID, []string{seg.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrepareCampaignRecipients(camp.ID); err != nil {
		t.Fatal(err)
	}
	recipients, _ := s.GetCampaignRecipients(camp.ID)
	if len(recipients) == 0 {
		t.Fatal("no recipients created")
	}
	return c.ID, recipients[0].ID
}

func recipientOpened(t *testing.T, env *testHandlerEnv, recipientID string) bool {
	t.Helper()
	camps, _ := env.store.ListCampaigns()
	for _, cs := range camps {
		recipients, _ := env.store.GetCampaignRecipients(cs.ID)
		for _, r := range recipients {
			if r.ID == recipientID {
				return r.OpenedAt != nil
			}
		}
	}
	t.Fatalf("recipient %s not found", recipientID)
	return false
}

// #267: an open for a recipient WITHOUT tracking consent must NOT be recorded,
// mirroring TrackPixel's consent gate.
func TestTrackOpen_SkipsRecordingWithoutConsent(t *testing.T) {
	env := newHandlerEnv(t)
	_, recipientID := setupRecipientForConsent(t, env)

	resp := doReq(t, env, "GET", "/track/"+recipientID, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}

	if recipientOpened(t, env, recipientID) {
		t.Error("open recorded without tracking consent — consent gate missing")
	}
}

// #267: WITH tracking consent, the open IS recorded.
func TestTrackOpen_RecordsWithConsent(t *testing.T) {
	env := newHandlerEnv(t)
	contactID, recipientID := setupRecipientForConsent(t, env)
	if err := env.store.SetContactProperty(contactID, "tracking_consent", "true"); err != nil {
		t.Fatal(err)
	}

	resp := doReq(t, env, "GET", "/track/"+recipientID, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}

	if !recipientOpened(t, env, recipientID) {
		t.Error("open not recorded despite tracking consent")
	}
}
