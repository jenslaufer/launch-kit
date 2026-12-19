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
	"strconv"
	"strings"
	"sync/atomic"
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
	distinctIPs(env)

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

	allow := func(id, ip string) bool { ok, _ := c.Check(id, ip, true); return ok }
	if !allow("t1", "ip1") || !allow("t1", "ip2") {
		t.Fatal("first two submissions for t1 must pass")
	}
	if allow("t1", "ip3") {
		t.Error("third submission for t1 within the hour must be refused")
	}
	if !allow("t2", "ip1") {
		t.Error("t2 has its own budget")
	}

	now = now.Add(time.Hour)
	if !allow("t1", "ip1") {
		t.Error("t1 must pass again once the hour has passed")
	}
}

func TestLeadCaptureCap_NilAllowsEverything(t *testing.T) {
	var c *LeadCaptureCap
	if ok, _ := c.Check("t1", "ip1", true); !ok {
		t.Error("a nil cap must not block")
	}
}

// distinctIPs gives every request its own client IP, so only the tenant cap
// applies, not the per-IP share.
func distinctIPs(env *leadCaptureEnv) {
	var n atomic.Int64
	env.mktHandler.ClientIP = func(*http.Request) string { return strconv.FormatInt(n.Add(1), 10) }
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Unknown segments do not spend the cap, so one IP cannot block a tenant's
// sign-ups with bogus segment names. Once the cap is spent, unknown segments
// get 429 too, so a 429 cannot tell known from unknown segments.
func TestPublicLeadCapture_UnknownSegmentsDoNotSpendCapButNoOracle(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(1, time.Hour)
	distinctIPs(env) // the bogus requests come from many IPs

	for i := 0; i < 5; i++ {
		resp := env.post(t, `{"email":"a@example.com","name":"N","segment":"does-not-exist"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unknown segment %d under the cap: status = %d, want 200", i, resp.StatusCode)
		}
	}
	resp := env.post(t, `{"email":"a@example.com","name":"N","segment":"leads"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("real sign-up after bogus requests: status = %d, want 200 (unknown segments must not spend the cap)", resp.StatusCode)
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

	if ok, _ := c.Check("t1", "ip1", true); !ok {
		t.Fatal("first submission must pass")
	}
	if ok, first := c.Check("t1", "ip2", true); ok || !first {
		t.Errorf("second submission: ok=%v first=%v, want refused and first", ok, first)
	}
	if ok, first := c.Check("t1", "ip3", true); ok || first {
		t.Errorf("third submission: ok=%v first=%v, want refused, not first", ok, first)
	}
	now = now.Add(time.Hour)
	c.Check("t1", "ip1", true)
	if _, first := c.Check("t1", "ip2", true); !first {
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

// One IP may spend at most a tenth of the tenant's hourly cap (at least 1),
// so a single source cannot exhaust it for everyone.
func TestLeadCaptureCap_PerIPShare(t *testing.T) {
	c := NewLeadCaptureCap(20, time.Hour)
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if ok, _ := c.Check("t1", "ip1", true); !ok {
			t.Fatalf("ip1 submission %d within its share must pass", i+1)
		}
	}
	if ok, first := c.Check("t1", "ip1", true); ok || first {
		t.Errorf("ip1 over its share: ok=%v first=%v, want refused without a tenant trip", ok, first)
	}
	if ok, _ := c.Check("t1", "ip2", true); !ok {
		t.Error("ip2 must still get through")
	}
	if ok, _ := c.Check("t2", "ip1", true); !ok {
		t.Error("ip1 has its own share per tenant")
	}
	now = now.Add(time.Hour)
	if ok, _ := c.Check("t1", "ip1", true); !ok {
		t.Error("ip1 must pass again once the hour has passed")
	}

	small := NewLeadCaptureCap(5, time.Hour)
	if ok, _ := small.Check("t1", "ip1", true); !ok {
		t.Error("a cap below 10 still gives each IP one submission")
	}
	if ok, _ := small.Check("t1", "ip1", true); ok {
		t.Error("a cap below 10 gives each IP only one submission")
	}
}

// An unknown segment spends the IP's share but not the tenant cap.
func TestLeadCaptureCap_UnknownSegmentSpendsShareNotTenantCap(t *testing.T) {
	c := NewLeadCaptureCap(1, time.Hour) // share: 1 per IP
	for _, ip := range []string{"ip1", "ip2", "ip3"} {
		if ok, _ := c.Check("t1", ip, false); !ok {
			t.Fatalf("unknown segment from %s must pass", ip)
		}
	}
	if ok, _ := c.Check("t1", "ip1", false); ok {
		t.Error("ip1 spent its share on an unknown segment; a second request must be refused")
	}
	if ok, _ := c.Check("t1", "ip4", true); !ok {
		t.Fatal("unknown segments must leave the tenant cap intact")
	}
	if ok, _ := c.Check("t1", "ip5", false); ok {
		t.Error("a spent tenant cap refuses unknown segments too")
	}
}

// IPv6 clients are counted per /64; IPv4 per address.
func TestLeadCaptureCap_IPv6SharesPer64(t *testing.T) {
	c := NewLeadCaptureCap(10, time.Hour) // share: 1 per IP
	if ok, _ := c.Check("t1", "2001:db8:0:1::1", true); !ok {
		t.Fatal("first address of the /64 must pass")
	}
	if ok, _ := c.Check("t1", "2001:db8:0:1:ffff::2", true); ok {
		t.Error("another address in the same /64 must share its budget")
	}
	if ok, _ := c.Check("t1", "2001:db8:0:2::1", true); !ok {
		t.Error("another /64 has its own share")
	}
	for _, ip := range []string{"192.0.2.1", "192.0.2.2"} {
		if ok, _ := c.Check("t1", ip, true); !ok {
			t.Errorf("IPv4 %s has its own share", ip)
		}
	}
}

// The IPs tracked per tenant window are bounded; once full, new IPs are
// refused while known ones keep their share.
func TestLeadCaptureCap_BoundsTrackedIPs(t *testing.T) {
	c := NewLeadCaptureCap(1000, time.Hour) // share: 100 per IP
	for i := 0; i < leadCaptureMaxIPs; i++ {
		if ok, _ := c.Check("t1", strconv.Itoa(i), false); !ok {
			t.Fatalf("ip %d below the bound must pass", i)
		}
	}
	if ok, _ := c.Check("t1", "new", false); ok {
		t.Error("a new IP beyond the bound must be refused")
	}
	if ok, _ := c.Check("t1", "0", true); !ok {
		t.Error("a tracked IP within its share must still pass")
	}
	if ok, _ := c.Check("t2", "new", true); !ok {
		t.Error("the bound is per tenant")
	}
}

// From one IP, the request past its share answers 429 whether the segment
// exists or not, so the share reveals no segment names.
func TestPublicLeadCapture_IPShareNoSegmentOracle(t *testing.T) {
	for _, seg := range []string{"leads", "does-not-exist"} {
		env := newLeadCaptureEnv(t)
		env.mktHandler.LeadCap = NewLeadCaptureCap(20, time.Hour) // share: 2 per IP
		for i := 1; i <= 3; i++ {
			resp := env.post(t, `{"email":"u`+strconv.Itoa(i)+`@example.com","segment":"`+seg+`"}`)
			resp.Body.Close()
			want := http.StatusOK
			if i == 3 {
				want = http.StatusTooManyRequests
			}
			if resp.StatusCode != want {
				t.Errorf("segment %q request %d: status = %d, want %d", seg, i, resp.StatusCode, want)
			}
		}
	}
}

// Through the handler: one IP stops at its share while another IP still gets
// through.
func TestPublicLeadCapture_OneIPCannotExhaustTenantCap(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.mktHandler.LeadCap = NewLeadCaptureCap(10, time.Hour) // share: 1 per IP
	env.mktHandler.ClientIP = func(r *http.Request) string { return r.Header.Get("X-Test-IP") }

	submit := func(ip, email string) int {
		req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/public/lead-capture",
			strings.NewReader(`{"email":"`+email+`","segment":"leads"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-IP", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := submit("198.51.100.1", "a@example.com"); code != http.StatusOK {
		t.Fatalf("first submission: status = %d, want 200", code)
	}
	if code := submit("198.51.100.1", "b@example.com"); code != http.StatusTooManyRequests {
		t.Errorf("same IP over its share: status = %d, want 429", code)
	}
	if _, err := env.store.GetContactByEmail("b@example.com"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("contact stored over the IP share (err=%v)", err)
	}
	if code := submit("198.51.100.2", "c@example.com"); code != http.StatusOK {
		t.Errorf("other IP: status = %d, want 200", code)
	}
}
