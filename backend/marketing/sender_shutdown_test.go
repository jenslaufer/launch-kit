package marketing

import (
	"strconv"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

// panicThenRecordMailer panics on the Nth Send call and records the rest. Used
// to prove the worker goroutine survives a panic in one campaign and keeps
// processing later ones.
type panicThenRecordMailer struct {
	mu      sync.Mutex
	calls   int
	panicOn int
	sent    []string
}

func (m *panicThenRecordMailer) Send(to, subject, htmlBody string, headers map[string]string, atts []Attachment) error {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == m.panicOn {
		panic("simulated campaign failure")
	}
	m.mu.Lock()
	m.sent = append(m.sent, to)
	m.mu.Unlock()
	return nil
}

// seedOneRecipientCampaign creates a campaign targeting a fresh segment with
// exactly one contact, so each campaign produces exactly one Send call.
func seedOneRecipientCampaign(t *testing.T, store *Store) string {
	t.Helper()
	seg, _ := store.CreateSegment(uniqueSlug(t)+"-seg", "")
	c, _ := store.CreateContact(uniqueEmail(t), "User", "test")
	store.AddContactToSegment(c.ID, seg.ID)
	mail, _ := store.CreateMail(uniqueSlug(t), "S", "<p>Hi</p>", "", "", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	return camp.ID
}

var seedCounter int

func uniqueEmail(t *testing.T) string {
	t.Helper()
	seedCounter++
	return "u" + strconv.Itoa(seedCounter) + "@example.com"
}

func uniqueSlug(t *testing.T) string {
	t.Helper()
	seedCounter++
	return "mail-" + strconv.Itoa(seedCounter)
}

// TestCampaignSenderStopDrains verifies Stop() blocks until the queued campaign
// has been processed (requirement #7: graceful drain).
func TestCampaignSenderStopDrains(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)
	campID := seedOneRecipientCampaign(t, store)

	mailer := &recordingMailer{}
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.Start()
	sender.Enqueue(campID, "")
	sender.Stop() // must block until the queued campaign is fully processed

	got, _ := store.GetCampaignByID(campID)
	if got.Status != "sent" {
		t.Errorf("campaign status = %q, want sent (Stop did not drain the worker)", got.Status)
	}
	if len(mailer.sent) != 1 {
		t.Errorf("sent = %d, want 1", len(mailer.sent))
	}
}

// TestCampaignSenderRecoversFromPanic verifies a panic in processCampaign is
// recovered and does not wedge the worker / Enqueue (requirement #7).
func TestCampaignSenderRecoversFromPanic(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)
	camp1 := seedOneRecipientCampaign(t, store)
	camp2 := seedOneRecipientCampaign(t, store)

	// Panic on the first Send (camp1); camp2's Send must still run.
	mailer := &panicThenRecordMailer{panicOn: 1}
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.Start()
	sender.Enqueue(camp1, "")
	sender.Enqueue(camp2, "")
	sender.Stop() // drains both — the worker must survive camp1's panic

	got, _ := store.GetCampaignByID(camp2)
	if got.Status != "sent" {
		t.Errorf("camp2 status = %q, want sent (worker wedged by panic in camp1?)", got.Status)
	}
	if len(mailer.sent) != 1 {
		t.Errorf("recorded sends = %d, want 1 (only camp2 after camp1 panicked)", len(mailer.sent))
	}
	// The panicked campaign must not stay stranded in 'sending' — nothing ever
	// repairs that status (re-enqueue skips non-draft), so the recover path has
	// to mark it failed.
	crashed, _ := store.GetCampaignByID(camp1)
	if crashed.Status != "failed" {
		t.Errorf("camp1 status = %q, want failed (stranded in 'sending' after panic?)", crashed.Status)
	}
}

// TestCampaignSenderStopIdempotent verifies Stop can be called more than once
// without panicking (close-of-closed-channel guard).
func TestCampaignSenderStopIdempotent(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)
	sender := NewCampaignSender(store, &recordingMailer{}, "http://test", 0)
	sender.Start()
	sender.Stop()
	sender.Stop()
}
