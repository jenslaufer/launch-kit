package marketing

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// --- Item 1: invite/activation token expiry on campaign sends ---

// TestGetContactByID_ScansInviteTokenExpiry locks the SELECT extension: without
// invite_token_expires_at in GetContactByID, InviteTokenExpiresAt is always nil
// and any expiry check downstream silently never fires.
func TestGetContactByID_ScansInviteTokenExpiry(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContact("expiry@example.com", "Ex", "api")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.InviteTokenExpiresAt == nil {
		t.Fatal("InviteTokenExpiresAt is nil; GetContactByID must scan invite_token_expires_at")
	}
}

// TestGetInviteToken_ExpiredRotates: an expired token must be rotated, not
// re-mailed. A dead activation link would otherwise go into every campaign mail.
func TestGetInviteToken_ExpiredRotates(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContact("rotate@example.com", "Ro", "api")
	if err != nil {
		t.Fatal(err)
	}
	oldToken := *c.InviteToken

	// Backdate expiry to the past via raw SQL.
	past := time.Now().UTC().Add(-time.Hour)
	if _, err := s.db.Exec("UPDATE contacts SET invite_token_expires_at = ? WHERE id = ?", past, c.ID); err != nil {
		t.Fatal(err)
	}

	cs := NewCampaignSender(s, &LogMailer{}, "http://issuer", 0)
	newToken := cs.getInviteToken(s, mustContact(t, s, c.ID))
	if newToken == "" {
		t.Fatal("getInviteToken returned empty on expired token; want a rotated token")
	}
	if newToken == oldToken {
		t.Errorf("token not rotated: still %s", oldToken)
	}

	got, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.InviteToken == nil || *got.InviteToken != newToken {
		t.Errorf("stored invite_token = %v, want %s", got.InviteToken, newToken)
	}
	if got.InviteTokenExpiresAt == nil || !got.InviteTokenExpiresAt.After(time.Now().UTC()) {
		t.Errorf("stored expiry = %v, want a future time", got.InviteTokenExpiresAt)
	}
}

// TestGetInviteToken_ValidUnchanged (guard): a token with a future expiry is
// returned as-is, never rotated.
func TestGetInviteToken_ValidUnchanged(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContact("valid@example.com", "Va", "api")
	if err != nil {
		t.Fatal(err)
	}
	oldToken := *c.InviteToken // future expiry by default (7d TTL)

	cs := NewCampaignSender(s, &LogMailer{}, "http://issuer", 0)
	got := cs.getInviteToken(s, mustContact(t, s, c.ID))
	if got != oldToken {
		t.Errorf("valid token must not rotate: was %s, now %s", oldToken, got)
	}
	after, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.InviteToken == nil || *after.InviteToken != oldToken {
		t.Errorf("stored token changed unexpectedly: %v", after.InviteToken)
	}
}

// TestGetInviteToken_NilExpiryUnchanged (guard): legacy rows with a NULL expiry
// fail open — the current token is returned unchanged, not rotated.
func TestGetInviteToken_NilExpiryUnchanged(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContact("legacy@example.com", "Le", "api")
	if err != nil {
		t.Fatal(err)
	}
	oldToken := *c.InviteToken

	if _, err := s.db.Exec("UPDATE contacts SET invite_token_expires_at = NULL WHERE id = ?", c.ID); err != nil {
		t.Fatal(err)
	}

	cs := NewCampaignSender(s, &LogMailer{}, "http://issuer", 0)
	got := cs.getInviteToken(s, mustContact(t, s, c.ID))
	if got != oldToken {
		t.Errorf("legacy nil-expiry token must be returned unchanged (fail-open): was %s, now %s", oldToken, got)
	}
}

// --- Item 2: public lead-capture segment cap + uniform response ---

// TestLeadCapture_SegmentTooLong: an over-long segment is rejected with 400
// before it reaches the DB lookup. A length reject reveals nothing about
// segment existence.
func TestLeadCapture_SegmentTooLong(t *testing.T) {
	env := newLeadCaptureEnv(t)
	longSeg := strings.Repeat("a", 101)
	resp := env.post(t, fmt.Sprintf(`{"email":"toolong@example.com","name":"X","segment":%q}`, longSeg))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for over-long segment", resp.StatusCode)
	}
}

// TestLeadCapture_UnknownSegmentUniform: an unknown segment must be
// indistinguishable from success (200 {"status":"ok"}) so the endpoint can't be
// used to enumerate segment names, and no contact is created.
func TestLeadCapture_UnknownSegmentUniform(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"ghost@example.com","name":"Ghost","segment":"does-not-exist"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (uniform, no enumeration oracle)", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	var parsed map[string]string
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("bad json body %q: %v", body, err)
	}
	if parsed["status"] != "ok" {
		t.Errorf("body = %s, want {\"status\":\"ok\"}", body)
	}
	if _, err := env.store.GetContactByEmail("ghost@example.com"); err == nil {
		t.Error("contact was created for unknown segment; want none")
	}
}

// TestLeadCapture_ValidSegmentStillWorks (guard): a valid segment still creates
// the contact and assigns it, unchanged by the hardening.
func TestLeadCapture_ValidSegmentStillWorks(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"real@example.com","name":"Real","segment":"leads"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	c, err := env.store.GetContactByEmail("real@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	segs, _ := env.store.GetContactSegments(c.ID)
	found := false
	for _, sg := range segs {
		if sg.ID == env.segID {
			found = true
		}
	}
	if !found {
		t.Errorf("contact not in leads segment: %+v", segs)
	}
}

// mustContact re-reads a contact so a test sees its current stored state.
func mustContact(t *testing.T, s *Store, id string) *Contact {
	t.Helper()
	c, err := s.GetContactByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
