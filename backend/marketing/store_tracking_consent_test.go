package marketing

import (
	"fmt"
	"testing"
)

// consentCampaign creates a campaign in s with one recipient per entry in
// statuses. Recipients whose index is in consented get tracking_consent=true.
// Returns the campaign ID.
func consentCampaign(t *testing.T, s *Store, statuses []string, consented map[int]bool) string {
	t.Helper()
	seg, err := s.CreateSegment("Consent", "")
	if err != nil {
		t.Fatal(err)
	}
	contactIDs := map[string]int{}
	for i := range statuses {
		c, err := s.CreateContact(fmt.Sprintf("c%d@example.com", i), "C", "api")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddContactToSegment(c.ID, seg.ID); err != nil {
			t.Fatal(err)
		}
		contactIDs[c.ID] = i
		if consented[i] {
			if err := s.SetContactProperty(c.ID, "tracking_consent", "true"); err != nil {
				t.Fatal(err)
			}
		}
	}
	mail, err := s.CreateMail("consent", "Consent", "<p>x</p>", "N", "n@example.com", nil)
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
	recipients, err := s.GetCampaignRecipients(camp.ID)
	if err != nil || len(recipients) != len(statuses) {
		t.Fatalf("recipients = %d, err = %v; want %d", len(recipients), err, len(statuses))
	}
	for _, r := range recipients {
		if st := statuses[contactIDs[r.ContactID]]; st != "queued" {
			if err := s.UpdateRecipientStatus(r.ID, st, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	return camp.ID
}

// assertConsented checks tracking_consented in both GetCampaignStats and ListCampaigns.
func assertConsented(t *testing.T, s *Store, campID string, want int) {
	t.Helper()
	stats, err := s.GetCampaignStats(campID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TrackingConsented != want {
		t.Errorf("stats tracking_consented = %d, want %d", stats.TrackingConsented, want)
	}
	camps, err := s.ListCampaigns()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range camps {
		if c.ID == campID {
			if c.TrackingConsented != want {
				t.Errorf("list tracking_consented = %d, want %d", c.TrackingConsented, want)
			}
			return
		}
	}
	t.Fatalf("campaign %s not in list", campID)
}

func TestTrackingConsented_None(t *testing.T) {
	s := newTestStore(t)
	camp := consentCampaign(t, s, []string{"sent", "sent"}, nil)
	assertConsented(t, s, camp, 0)
}

func TestTrackingConsented_Partial(t *testing.T) {
	s := newTestStore(t)
	camp := consentCampaign(t, s, []string{"sent", "sent", "sent", "sent"}, map[int]bool{0: true, 2: true})
	assertConsented(t, s, camp, 2)
}

func TestTrackingConsented_All(t *testing.T) {
	s := newTestStore(t)
	camp := consentCampaign(t, s, []string{"sent", "sent", "sent"}, map[int]bool{0: true, 1: true, 2: true})
	assertConsented(t, s, camp, 3)
}

func TestTrackingConsented_OnlySentRecipients(t *testing.T) {
	s := newTestStore(t)
	camp := consentCampaign(t, s, []string{"sent", "failed", "queued"}, map[int]bool{0: true, 1: true, 2: true})
	assertConsented(t, s, camp, 1)
}

func TestTrackingConsented_FalseValueDoesNotCount(t *testing.T) {
	s := newTestStore(t)
	camp := consentCampaign(t, s, []string{"sent", "sent"}, nil)
	recipients, _ := s.GetCampaignRecipients(camp)
	if err := s.SetContactProperty(recipients[0].ContactID, "tracking_consent", "false"); err != nil {
		t.Fatal(err)
	}
	assertConsented(t, s, camp, 0)
}

func TestTrackingConsented_OtherTenantRowDoesNotCount(t *testing.T) {
	db := newTestDB(t)
	storeA := NewStore(db).ForTenant("tenant-a")
	storeB := NewStore(db).ForTenant("tenant-b")
	camp := consentCampaign(t, storeA, []string{"sent", "sent"}, nil)

	// A consent row for tenant-a's contact, but written under tenant-b.
	recipients, _ := storeA.GetCampaignRecipients(camp)
	if err := storeB.SetContactProperty(recipients[0].ContactID, "tracking_consent", "true"); err != nil {
		t.Fatal(err)
	}
	assertConsented(t, storeA, camp, 0)
}
