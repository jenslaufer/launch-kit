package marketing

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/tenantctx"
	_ "modernc.org/sqlite"
)

func trackingRequest(method, target, tenantID string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	ctx := tenantctx.WithID(req.Context(), tenantID)
	return req.WithContext(ctx)
}

func newTrackingTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	PRAGMA foreign_keys = ON;
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
		user_id TEXT, unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL, invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		attributes TEXT NOT NULL DEFAULT '{}',
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '', PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE tracking_events (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL,
		event_type TEXT NOT NULL,
		email_slug TEXT NOT NULL DEFAULT '',
		link_url TEXT NOT NULL DEFAULT '',
		timestamp DATETIME NOT NULL
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

// --- Store tests ---

func TestRecordEvent(t *testing.T) {
	db := newTrackingTestDB(t)
	s := NewStore(db).ForTenant("t1")

	if err := s.RecordEvent("c1", "open", "welcome", ""); err != nil {
		t.Fatalf("RecordEvent: %v", err)
	}

	events, err := s.QueryEvents("c1", "", "")
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].EventType != "open" {
		t.Errorf("expected event_type=open, got %s", events[0].EventType)
	}
	if events[0].EmailSlug != "welcome" {
		t.Errorf("expected email_slug=welcome, got %s", events[0].EmailSlug)
	}
	if events[0].ContactID != "c1" {
		t.Errorf("expected contact_id=c1, got %s", events[0].ContactID)
	}
}

func TestRecordEvent_Click(t *testing.T) {
	db := newTrackingTestDB(t)
	s := NewStore(db).ForTenant("t1")

	if err := s.RecordEvent("c1", "click", "welcome", "https://example.com"); err != nil {
		t.Fatalf("RecordEvent: %v", err)
	}

	events, err := s.QueryEvents("c1", "click", "")
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].LinkURL != "https://example.com" {
		t.Errorf("expected link_url=https://example.com, got %s", events[0].LinkURL)
	}
}

func TestQueryEvents_Filters(t *testing.T) {
	db := newTrackingTestDB(t)
	s := NewStore(db).ForTenant("t1")

	s.RecordEvent("c1", "open", "welcome", "")
	s.RecordEvent("c1", "click", "welcome", "https://a.com")
	s.RecordEvent("c1", "open", "followup", "")
	s.RecordEvent("c2", "open", "welcome", "")

	tests := []struct {
		name      string
		contactID string
		eventType string
		emailSlug string
		want      int
	}{
		{"all for c1", "c1", "", "", 3},
		{"opens for c1", "c1", "open", "", 2},
		{"clicks for c1", "c1", "click", "", 1},
		{"c1 welcome only", "c1", "", "welcome", 2},
		{"c1 open welcome", "c1", "open", "welcome", 1},
		{"all for c2", "c2", "", "", 1},
		{"all events", "", "", "", 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := s.QueryEvents(tt.contactID, tt.eventType, tt.emailSlug)
			if err != nil {
				t.Fatalf("QueryEvents: %v", err)
			}
			if len(events) != tt.want {
				t.Errorf("expected %d events, got %d", tt.want, len(events))
			}
		})
	}
}

func TestQueryEvents_TenantIsolation(t *testing.T) {
	db := newTrackingTestDB(t)
	s1 := NewStore(db).ForTenant("t1")
	s2 := NewStore(db).ForTenant("t2")

	s1.RecordEvent("c1", "open", "welcome", "")
	s2.RecordEvent("c1", "open", "welcome", "")

	events1, _ := s1.QueryEvents("", "", "")
	events2, _ := s2.QueryEvents("", "", "")

	if len(events1) != 1 {
		t.Errorf("tenant t1: expected 1 event, got %d", len(events1))
	}
	if len(events2) != 1 {
		t.Errorf("tenant t2: expected 1 event, got %d", len(events2))
	}
}

// --- Handler tests ---

func TestTrackPixel_ReturnsGIF(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	req := trackingRequest("GET", "/px/contact1/welcome-email", "t1")
	w := httptest.NewRecorder()
	h.TrackPixel(w, req)

	resp := w.Result()
	if resp.StatusCode != 200 {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Errorf("expected Content-Type image/gif, got %s", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) == 0 {
		t.Error("expected non-empty GIF body")
	}
}

func TestTrackPixel_RecordsOpenEvent(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	ts := store.ForTenant("t1")
	contact, err := ts.CreateContact("test@example.com", "Test", "api")
	if err != nil {
		t.Fatal(err)
	}
	ts.SetContactProperty(contact.ID, "tracking_consent", "true")

	h := &Handler{store: store}
	req := trackingRequest("GET", "/px/"+contact.ID+"/welcome", "t1")
	w := httptest.NewRecorder()
	h.TrackPixel(w, req)

	events, err := ts.QueryEvents(contact.ID, "open", "welcome")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 open event, got %d", len(events))
	}
}

func TestTrackClick_RecordsAndRedirects(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	ts := store.ForTenant("t1")
	contact, err := ts.CreateContact("test@example.com", "Test", "api")
	if err != nil {
		t.Fatal(err)
	}
	ts.SetContactProperty(contact.ID, "tracking_consent", "true")

	target := "https://example.com/landing"
	h := &Handler{store: store}
	req := trackingRequest("GET", "/click/"+contact.ID+"/promo?url="+url.QueryEscape(target), "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("expected 302, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != target {
		t.Errorf("expected redirect to %s, got %s", target, loc)
	}

	events, err := ts.QueryEvents(contact.ID, "click", "promo")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 click event, got %d", len(events))
	}
	if events[0].LinkURL != target {
		t.Errorf("expected link_url=%s, got %s", target, events[0].LinkURL)
	}
}

func TestTrackClick_MissingURL(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	req := trackingRequest("GET", "/click/c1/promo", "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestTrackClick_RejectsNonHTTP(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	req := trackingRequest("GET", "/click/c1/promo?url="+url.QueryEscape("javascript:alert(1)"), "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for javascript: URL, got %d", w.Code)
	}
}

// --- Click signature enforcement tests ---

// TestTrackClick_RejectsUnsignedURL is the core reproduce test for the open
// redirect: with signing enabled, a click link carrying no sig must be rejected
// (400) and must NOT redirect. On main this returns 302 to the attacker URL.
func TestTrackClick_RejectsUnsignedURL(t *testing.T) {
	SetClickSigningKey([]byte("test-click-key-32-bytes-long!!!!"))
	t.Cleanup(func() { SetClickSigningKey(nil) })

	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	req := trackingRequest("GET", "/click/c1/promo?url="+url.QueryEscape("https://evil.example"), "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for unsigned URL, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("expected no redirect, got Location=%s", loc)
	}
}

// TestTrackClick_RejectsTamperedURL: a valid signature for url A must not
// authorize a redirect to a different url B carrying A's signature.
func TestTrackClick_RejectsTamperedURL(t *testing.T) {
	SetClickSigningKey([]byte("test-click-key-32-bytes-long!!!!"))
	t.Cleanup(func() { SetClickSigningKey(nil) })

	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	validSig := clickSig("c1", "promo", "https://good.example")
	target := url.QueryEscape("https://evil.example")
	req := trackingRequest("GET", "/click/c1/promo?url="+target+"&sig="+validSig, "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for tampered URL, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("expected no redirect, got Location=%s", loc)
	}
}

// TestTrackClick_AcceptsValidSignature: a link rewritten by InjectTracking
// (which now appends sig=) must drive a valid redirect to the original target.
func TestTrackClick_AcceptsValidSignature(t *testing.T) {
	SetClickSigningKey([]byte("test-click-key-32-bytes-long!!!!"))
	t.Cleanup(func() { SetClickSigningKey(nil) })

	db := newTrackingTestDB(t)
	store := NewStore(db)
	h := &Handler{store: store}

	target := "https://example.com/landing"
	html := `<a href="` + target + `">Click</a>`
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c1", "promo")

	// Extract the rewritten href value.
	sub := linkRe.FindStringSubmatch(result)
	if sub == nil {
		t.Fatalf("could not find rewritten link in %q", result)
	}
	clickHref := sub[2]
	if !containsSubstring(clickHref, "sig=") {
		t.Fatalf("expected sig= in rewritten link, got %q", clickHref)
	}

	// Drive TrackClick with the exact rewritten query.
	parsed, err := url.Parse(clickHref)
	if err != nil {
		t.Fatal(err)
	}
	req := trackingRequest("GET", "/click/c1/promo?"+parsed.RawQuery, "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("expected 302, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != target {
		t.Errorf("expected redirect to %s, got %s", target, loc)
	}
}

// --- Sender injection tests ---

func TestInjectTrackingPixel(t *testing.T) {
	html := "<html><body><p>Hello</p></body></html>"
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c123", "welcome")

	if !containsSubstring(result, `/px/c123/welcome`) {
		t.Error("expected tracking pixel URL in output")
	}
	if !containsSubstring(result, `width="1"`) {
		t.Error("expected 1x1 pixel image")
	}
}

func TestInjectTrackingRewritesLinks(t *testing.T) {
	html := `<a href="https://example.com/page">Click</a>`
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c123", "welcome")

	if containsSubstring(result, `href="https://example.com/page"`) {
		t.Error("original link should be rewritten")
	}
	if !containsSubstring(result, `/click/c123/welcome`) {
		t.Error("expected click tracking URL")
	}
	if !containsSubstring(result, url.QueryEscape("https://example.com/page")) {
		t.Error("expected original URL as query parameter")
	}
}

func TestInjectTracking_PreservesMailto(t *testing.T) {
	html := `<a href="mailto:help@example.com">Email</a>`
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c123", "welcome")

	if !containsSubstring(result, `href="mailto:help@example.com"`) {
		t.Error("mailto links should not be rewritten")
	}
}

func TestInjectTracking_PreservesAnchorLinks(t *testing.T) {
	html := `<a href="#section">Jump</a>`
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c123", "welcome")

	if !containsSubstring(result, `href="#section"`) {
		t.Error("anchor links should not be rewritten")
	}
}

func TestInjectTracking_MultipleLinks(t *testing.T) {
	html := `<a href="https://a.com">A</a> <a href="https://b.com">B</a>`
	result := InjectTracking(html, "https://app.test/t/demo/marketing", "c123", "welcome")

	if containsSubstring(result, `href="https://a.com"`) {
		t.Error("first link should be rewritten")
	}
	if containsSubstring(result, `href="https://b.com"`) {
		t.Error("second link should be rewritten")
	}
}

func TestTrackPixel_SkipsRecordingWithoutConsent(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	ts := store.ForTenant("t1")
	contact, err := ts.CreateContact("test@example.com", "Test", "api")
	if err != nil {
		t.Fatal(err)
	}

	h := &Handler{store: store}
	req := trackingRequest("GET", "/px/"+contact.ID+"/welcome", "t1")
	w := httptest.NewRecorder()
	h.TrackPixel(w, req)

	// No tracking_consent property → no event recorded
	events, err := ts.QueryEvents(contact.ID, "open", "welcome")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Errorf("expected 0 events without consent, got %d", len(events))
	}

	// Pixel still served
	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/gif" {
		t.Errorf("expected image/gif, got %s", ct)
	}
}

func TestTrackPixel_RecordsWithConsent(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	ts := store.ForTenant("t1")
	contact, err := ts.CreateContact("test@example.com", "Test", "api")
	if err != nil {
		t.Fatal(err)
	}
	ts.SetContactProperty(contact.ID, "tracking_consent", "true")

	h := &Handler{store: store}
	req := trackingRequest("GET", "/px/"+contact.ID+"/welcome", "t1")
	w := httptest.NewRecorder()
	h.TrackPixel(w, req)

	events, err := ts.QueryEvents(contact.ID, "open", "welcome")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Errorf("expected 1 event with consent, got %d", len(events))
	}
}

func TestTrackClick_SkipsRecordingWithoutConsent(t *testing.T) {
	db := newTrackingTestDB(t)
	store := NewStore(db)
	ts := store.ForTenant("t1")
	contact, err := ts.CreateContact("test@example.com", "Test", "api")
	if err != nil {
		t.Fatal(err)
	}

	target := "https://example.com/landing"
	h := &Handler{store: store}
	req := trackingRequest("GET", "/click/"+contact.ID+"/promo?url="+url.QueryEscape(target), "t1")
	w := httptest.NewRecorder()
	h.TrackClick(w, req)

	// Still redirects
	if w.Code != http.StatusFound {
		t.Errorf("expected 302, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != target {
		t.Errorf("expected redirect to %s, got %s", target, loc)
	}

	// No event recorded
	events, err := ts.QueryEvents(contact.ID, "click", "promo")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Errorf("expected 0 events without consent, got %d", len(events))
	}
}

func containsSubstring(s, sub string) bool {
	return len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestInjectTracking_UnescapesHrefEntities: an href is HTML, so "&amp;" means
// "&". The signed redirect target must be the real URL, not the escaped text.
func TestInjectTracking_UnescapesHrefEntities(t *testing.T) {
	SetClickSigningKey([]byte("test-click-key-32-bytes-long!!!!"))
	t.Cleanup(func() { SetClickSigningKey(nil) })

	out := InjectTracking(`<a href="https://x.example/r?a=1&amp;b=2">x</a>`, "https://app.test/m", "c1", "promo")
	want := "https://x.example/r?a=1&b=2"
	if !strings.Contains(out, "url="+url.QueryEscape(want)) {
		t.Errorf("redirect target not unescaped: %s", out)
	}
	if !strings.Contains(out, "sig="+clickSig("c1", "promo", want)) {
		t.Errorf("signature not bound to the unescaped URL: %s", out)
	}
}
