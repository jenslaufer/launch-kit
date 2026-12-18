package marketing

// lead_capture_guard_test.go covers #431 part A: the public lead-capture name
// is checked like public attributes, and each tenant has an hourly cap on
// valid submissions, so rotating IPs cannot mail arbitrary addresses through a
// tenant's SMTP.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
)

func TestPublicLeadCapture_NameWithLinkRejected(t *testing.T) {
	for _, name := range []string{
		"Your account is locked - verify at evil-login.com",
		"see https://evil.example",
		"www.evil",
		"Alice\nhttps://evil.example",
		"Bob\tSmith",
		"login-secure\uFF0Ecom",                             // fullwidth full stop
		"login-secure\u3002com",                             // ideographic full stop
		"login-secure\uFF61com",                             // halfwidth ideographic full stop
		"evil.\uFF43\uFF4F\uFF4D",                           // fullwidth TLD
		"konto-sicherheit\u00E9.com",                        // IDN label ending in a non-ASCII letter
		"\u043F\u0440\u0438\u043C\u0435\u0440.\u0440\u0444", // Cyrillic domain
		"evil\u00AD.com",                                    // soft hyphen before the dot
		"evil\u200B.com",                                    // zero-width space
		"Alice \u202Edrowssap",                              // right-to-left override
		"Alice\u2066x",                                      // bidi isolate
		"Alice\u0085",                                       // C1 control (NEL)
		"evil\u0301.com",                                    // combining mark before the dot
		"konto-sicherheite\u0301.com",                       // decomposed é
		"evil\uFE0F.com",                                    // variation selector
		"evil.\uFE0Fcom",                                    // variation selector after the dot
		"evil\u034F.com",                                    // combining grapheme joiner
		"\u0909\u0926\u093E\u0939\u0930\u0923.\u092D\u093E\u0930\u0924", // Devanagari domain with vowel signs
		"login-secure\u2024com", // one dot leader
		"login-secure\uFE52com", // small full stop
		"evil\u200D.com",        // ZWJ hidden before the dot
		"evil\u2488com",         // digit one with full stop (⒈)
		"evil\U0001F100com",     // digit zero with full stop (🄀)
		"\u249Bcom",             // digit-stop at the start (⒛com)
		"Visit \u2488com",       // digit-stop after a space
		"Alice\U000E0068\U000E0074\U000E0074\U000E0070", // tag characters spelling hidden ASCII
	} {
		env := newLeadCaptureEnv(t)
		resp := env.post(t, `{"email":"victim@example.com","name":`+jsonString(name)+`,"segment":"leads"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("name %q: status = %d, want 400", name, resp.StatusCode)
		}
		if _, err := env.store.GetContactByEmail("victim@example.com"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("name %q: contact stored despite rejected name (err=%v)", name, err)
		}
	}
}

func TestPublicLeadCapture_PlainNamesAccepted(t *testing.T) {
	for _, name := range []string{
		"Alice", "Dr. Jürgen Müller", "O'Brien", "Anne-Marie", "Zoë Ünal", "李小龙", "Ольга",
		"\U0001F469\u200D\U0001F4BB Anna",                        // ZWJ emoji sequence
		"\u062D\u0633\u06CC\u0646\u200C\u0632\u0627\u062F\u0647", // Persian name with ZWNJ
		"Anna\u200E",                           // left-to-right mark
		"Sam \U0001F3F3\uFE0F\u200D\U0001F308", // rainbow flag
	} {
		env := newLeadCaptureEnv(t)
		resp := env.post(t, `{"email":"ok@example.com","name":`+jsonString(name)+`,"segment":"leads"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("name %q: status = %d, want 200", name, resp.StatusCode)
		}
	}
}

func TestPublicLeadCapture_TenantCapReturns429AndStoresNothing(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(2, time.Hour)

	for i, email := range []string{"a@example.com", "b@example.com"} {
		resp := env.post(t, `{"email":"`+email+`","name":"N","segment":"leads"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("submission %d: status = %d, want 200", i+1, resp.StatusCode)
		}
	}
	resp := env.post(t, `{"email":"c@example.com","name":"N","segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("submission over cap: status = %d, want 429", resp.StatusCode)
	}
	if _, err := env.store.GetContactByEmail("c@example.com"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("contact stored over the cap (err=%v); nothing may be written or mailed", err)
	}
}

func TestPublicLeadCapture_HoneypotAndInvalidDoNotUseTheCap(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(1, time.Hour)

	for _, body := range []string{
		`{"email":"bot@example.com","segment":"leads","hp":"x"}`,
		`{"email":"not-an-email","segment":"leads"}`,
		`{"email":"x@example.com","name":"evil.example","segment":"leads"}`,
	} {
		resp := env.post(t, body)
		resp.Body.Close()
	}
	resp := env.post(t, `{"email":"real@example.com","name":"Real","segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("first valid submission: status = %d, want 200 (400 rejects and honeypot hits must not count)", resp.StatusCode)
	}
}

func TestLeadCaptureCap_PerTenantAndWindow(t *testing.T) {
	c := NewLeadCaptureCap(2, time.Hour)
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	allow := func(id string) bool { ok, _ := c.Check(id); return ok }
	if !allow("t1") || !allow("t1") {
		t.Fatal("first two submissions for t1 must pass")
	}
	if allow("t1") {
		t.Error("third submission for t1 within the hour must be refused")
	}
	if !allow("t2") {
		t.Error("t2 has its own budget")
	}

	now = now.Add(time.Hour)
	if !allow("t1") {
		t.Error("t1 must pass again once the hour has passed")
	}
}

func TestLeadCaptureCap_NilAllowsEverything(t *testing.T) {
	var c *LeadCaptureCap
	if ok, _ := c.Check("t1"); !ok {
		t.Error("a nil cap must not block")
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The cap is checked before the segment lookup, so unknown segments count and a
// 429 cannot tell known from unknown segments.
func TestPublicLeadCapture_CapCountsUnknownSegmentsSoNoOracle(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(1, time.Hour)

	resp := env.post(t, `{"email":"a@example.com","name":"N","segment":"does-not-exist"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown segment under the cap: status = %d, want 200", resp.StatusCode)
	}
	for _, seg := range []string{"leads", "does-not-exist"} {
		resp := env.post(t, `{"email":"b@example.com","name":"N","segment":"`+seg+`"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("segment %q over the cap: status = %d, want 429", seg, resp.StatusCode)
		}
	}
}

func TestLeadCaptureCap_ReportsFirstRefusalOncePerWindow(t *testing.T) {
	c := NewLeadCaptureCap(1, time.Hour)
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	if ok, _ := c.Check("t1"); !ok {
		t.Fatal("first submission must pass")
	}
	if ok, first := c.Check("t1"); ok || !first {
		t.Errorf("second submission: ok=%v first=%v, want refused and first", ok, first)
	}
	if ok, first := c.Check("t1"); ok || first {
		t.Errorf("third submission: ok=%v first=%v, want refused, not first", ok, first)
	}
	now = now.Add(time.Hour)
	c.Check("t1")
	if _, first := c.Check("t1"); !first {
		t.Error("a new window reports its first refusal again")
	}
}

// Hitting the cap leaves one log line and one audit entry per window, so an
// operator sees why sign-ups stopped.
func TestPublicLeadCapture_CapTripAuditedOncePerWindow(t *testing.T) {
	env := newLeadCaptureEnv(t)
	log, err := audit.NewLog(env.store.db)
	if err != nil {
		t.Fatal(err)
	}
	env.mktHandler.AuditLog = log
	env.mktHandler.LeadCap = NewLeadCaptureCap(1, time.Hour)

	for _, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		resp := env.post(t, `{"email":"`+email+`","name":"N","segment":"leads"}`)
		resp.Body.Close()
	}
	entries, err := log.Query(harnessTenantID, string(audit.ActionLeadCaptureCapped), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d lead_capture_capped entries, want exactly 1", len(entries))
	}
	if e := entries[0]; e.Result != audit.ResultFailure || e.TenantID != harnessTenantID || e.Detail == "" {
		t.Errorf("entry = %+v, want failure for %s with a detail naming the limit", e, harnessTenantID)
	}
}
