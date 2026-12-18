package marketing

import (
	"testing"
	"time"
)

// --- CreateContactFull Tests ---

func TestCreateContactFull(t *testing.T) {
	s := newTestStore(t)

	consentAt := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	createdAt := time.Date(2025, 1, 10, 8, 0, 0, 0, time.UTC)
	invToken := "invite-abc"

	c, err := s.CreateContactFull("full@example.com", "Full Contact", "import", false, consentAt, createdAt, &invToken, nil)
	if err != nil {
		t.Fatalf("CreateContactFull: %v", err)
	}
	if c.ID == "" {
		t.Error("expected non-empty ID")
	}
	if c.Email != "full@example.com" {
		t.Errorf("email = %q", c.Email)
	}
	if c.Name != "Full Contact" {
		t.Errorf("name = %q", c.Name)
	}
	if c.ConsentSource != "import" {
		t.Errorf("consent_source = %q", c.ConsentSource)
	}
	if c.Unsubscribed {
		t.Error("expected unsubscribed = false")
	}
	if c.UnsubscribeToken == "" {
		t.Error("expected non-empty unsubscribe_token")
	}
	if c.InviteToken == nil || *c.InviteToken != "invite-abc" {
		t.Errorf("invite_token = %v", c.InviteToken)
	}
	if !c.ConsentAt.Equal(consentAt) {
		t.Errorf("consent_at = %v, want %v", c.ConsentAt, consentAt)
	}
	if !c.CreatedAt.Equal(createdAt) {
		t.Errorf("created_at = %v, want %v", c.CreatedAt, createdAt)
	}

	// Verify persisted via GetContactByID
	got, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatalf("GetContactByID: %v", err)
	}
	if got.Email != "full@example.com" {
		t.Errorf("persisted email = %q", got.Email)
	}
}

func TestCreateContactFullUnsubscribed(t *testing.T) {
	s := newTestStore(t)

	now := time.Now().UTC()
	c, err := s.CreateContactFull("unsub@example.com", "Unsub", "migration", true, now, now, nil, nil)
	if err != nil {
		t.Fatalf("CreateContactFull: %v", err)
	}
	if !c.Unsubscribed {
		t.Error("expected unsubscribed = true")
	}
	if c.InviteToken != nil {
		t.Errorf("invite_token = %v, want nil", c.InviteToken)
	}
}

func TestCreateContactFullDuplicateEmail(t *testing.T) {
	s := newTestStore(t)

	now := time.Now().UTC()
	s.CreateContactFull("dup@example.com", "First", "api", false, now, now, nil, nil)
	_, err := s.CreateContactFull("dup@example.com", "Second", "api", false, now, now, nil, nil)
	if err == nil {
		t.Error("expected error for duplicate email")
	}
}

// --- CreateCampaignFull Tests ---

func TestCreateCampaignFull(t *testing.T) {
	s := newTestStore(t)

	sentAt := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	createdAt := time.Date(2025, 1, 20, 9, 0, 0, 0, time.UTC)

	mail, err := s.CreateMail("welcome", "Welcome", "<h1>Hi</h1>", "Sender", "sender@example.com", nil)
	if err != nil {
		t.Fatalf("CreateMail: %v", err)
	}

	c, err := s.CreateCampaignFull(
		mail.ID, "sent", &sentAt, createdAt, nil, mail,
	)
	if err != nil {
		t.Fatalf("CreateCampaignFull: %v", err)
	}
	if c.ID == "" {
		t.Error("expected non-empty ID")
	}
	if c.MailID != mail.ID {
		t.Errorf("mail_id = %q, want %q", c.MailID, mail.ID)
	}
	if c.Status != "sent" {
		t.Errorf("status = %q", c.Status)
	}
	if c.SentAt == nil || !c.SentAt.Equal(sentAt) {
		t.Errorf("sent_at = %v, want %v", c.SentAt, sentAt)
	}
	if !c.CreatedAt.Equal(createdAt) {
		t.Errorf("created_at = %v, want %v", c.CreatedAt, createdAt)
	}

	// Verify persisted
	got, err := s.GetCampaignByID(c.ID)
	if err != nil {
		t.Fatalf("GetCampaignByID: %v", err)
	}
	if got.MailID != mail.ID {
		t.Errorf("persisted mail_id = %q", got.MailID)
	}
	if got.MailSnapshot == nil || got.MailSnapshot.Subject != "Welcome" {
		t.Errorf("persisted mail_snapshot.subject = %v", got.MailSnapshot)
	}
}

func TestCreateCampaignFullWithSegments(t *testing.T) {
	s := newTestStore(t)

	seg1, _ := s.CreateSegment("VIP", "VIP customers")
	seg2, _ := s.CreateSegment("Newsletter", "Newsletter subscribers")

	mail, _ := s.CreateMail("segmented", "Segmented", "<p>body</p>", "From", "from@example.com", nil)
	createdAt := time.Now().UTC()
	c, err := s.CreateCampaignFull(
		mail.ID, "draft", nil, createdAt, []string{seg1.ID, seg2.ID}, nil,
	)
	if err != nil {
		t.Fatalf("CreateCampaignFull with segments: %v", err)
	}
	if len(c.SegmentIDs) != 2 {
		t.Errorf("segment_ids count = %d, want 2", len(c.SegmentIDs))
	}
}

func TestCreateCampaignFullDraftNoSentAt(t *testing.T) {
	s := newTestStore(t)

	mail, _ := s.CreateMail("draft", "Draft", "<p>draft</p>", "From", "from@example.com", nil)
	createdAt := time.Now().UTC()
	c, err := s.CreateCampaignFull(
		mail.ID, "draft", nil, createdAt, nil, nil,
	)
	if err != nil {
		t.Fatalf("CreateCampaignFull: %v", err)
	}
	if c.SentAt != nil {
		t.Errorf("sent_at = %v, want nil for draft", c.SentAt)
	}
}

// --- CreateCampaignRecipient Tests ---

func TestCreateCampaignRecipient(t *testing.T) {
	s := newTestStore(t)

	// Create prerequisite contact and campaign
	contact, _ := s.CreateContact("recip@example.com", "Recip", "api")
	mail, _ := s.CreateMail("test-campaign", "Test Campaign", "<p>body</p>", "", "", nil)
	campaign, _ := s.CreateCampaign(mail.ID, nil)

	sentAt := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	err := s.CreateCampaignRecipient(campaign.ID, contact.ID, "sent", "", &sentAt, nil)
	if err != nil {
		t.Fatalf("CreateCampaignRecipient: %v", err)
	}

	// Verify via stats
	stats, err := s.GetCampaignStats(campaign.ID)
	if err != nil {
		t.Fatalf("GetCampaignStats: %v", err)
	}
	if stats.Total != 1 {
		t.Errorf("total = %d, want 1", stats.Total)
	}
}

func TestCreateCampaignRecipientWithOpen(t *testing.T) {
	s := newTestStore(t)

	contact, _ := s.CreateContact("open@example.com", "Open", "api")
	mail, _ := s.CreateMail("open-campaign", "Open Campaign", "<p>body</p>", "", "", nil)
	campaign, _ := s.CreateCampaign(mail.ID, nil)

	sentAt := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	openedAt := time.Date(2025, 2, 1, 14, 0, 0, 0, time.UTC)
	err := s.CreateCampaignRecipient(campaign.ID, contact.ID, "sent", "", &sentAt, &openedAt)
	if err != nil {
		t.Fatalf("CreateCampaignRecipient: %v", err)
	}
}

func TestCreateCampaignRecipientWithError(t *testing.T) {
	s := newTestStore(t)

	contact, _ := s.CreateContact("err@example.com", "Err", "api")
	mail, _ := s.CreateMail("err-campaign", "Err Campaign", "<p>body</p>", "", "", nil)
	campaign, _ := s.CreateCampaign(mail.ID, nil)

	err := s.CreateCampaignRecipient(campaign.ID, contact.ID, "failed", "smtp timeout", nil, nil)
	if err != nil {
		t.Fatalf("CreateCampaignRecipient: %v", err)
	}
}

func TestCreateCampaignRecipientIgnoresDuplicate(t *testing.T) {
	s := newTestStore(t)

	contact, _ := s.CreateContact("dedup@example.com", "Dedup", "api")
	mail, _ := s.CreateMail("dedup-campaign", "Dedup Campaign", "<p>body</p>", "", "", nil)
	campaign, _ := s.CreateCampaign(mail.ID, nil)

	sentAt := time.Now().UTC()
	s.CreateCampaignRecipient(campaign.ID, contact.ID, "sent", "", &sentAt, nil)
	// Second insert for same campaign+contact should be ignored (INSERT OR IGNORE)
	err := s.CreateCampaignRecipient(campaign.ID, contact.ID, "sent", "", &sentAt, nil)
	if err != nil {
		t.Fatalf("expected duplicate to be ignored, got: %v", err)
	}
}
