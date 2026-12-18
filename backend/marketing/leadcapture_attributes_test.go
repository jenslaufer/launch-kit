package marketing

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestLeadCapture_StoresAttributes: a valid flat attributes object is persisted
// on the contact created by the public lead-capture endpoint.
func TestLeadCapture_StoresAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"a@example.com","segment":"leads","attributes":{"score":"88","risk_level":"high"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	c, err := env.store.GetContactByEmail("a@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	if c.Attributes["score"] != "88" || c.Attributes["risk_level"] != "high" {
		t.Fatalf("attributes = %#v", c.Attributes)
	}
}

// TestLeadCapture_RepeatSubmitKeepsStoredAttributes: the public endpoint is
// unauthenticated, so it writes attributes only when it creates the contact. A
// repeat submit for the same email must not change or add attributes.
func TestLeadCapture_RepeatSubmitKeepsStoredAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	first := env.post(t, `{"email":"m@example.com","segment":"leads","attributes":{"score":"1","risk_level":"low"}}`)
	first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d, want 200", first.StatusCode)
	}
	resp := env.post(t, `{"email":"m@example.com","segment":"leads","attributes":{"score":"2","fit_class":"A"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	c, _ := env.store.GetContactByEmail("m@example.com")
	want := map[string]string{"score": "1", "risk_level": "low"}
	if len(c.Attributes) != len(want) || c.Attributes["score"] != "1" || c.Attributes["risk_level"] != "low" {
		t.Errorf("attributes = %#v, want %#v", c.Attributes, want)
	}
}

// TestLeadCapture_CannotOverwriteExistingContactAttributes: anyone who knows an
// address must not be able to plant a link in mails the tenant sends to it.
func TestLeadCapture_CannotOverwriteExistingContactAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	if _, err := env.store.CreateContactWithAttributes("victim@example.com", "Victim", "import", map[string]string{"result_id": "r1"}); err != nil {
		t.Fatal(err)
	}
	resp := env.post(t, `{"email":"victim@example.com","segment":"leads","attributes":{"result_id":"attacker","extra":"x"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	got, _ := env.store.GetContactByEmail("victim@example.com")
	if got.Attributes["result_id"] != "r1" {
		t.Errorf("result_id overwritten: %q", got.Attributes["result_id"])
	}
	if _, ok := got.Attributes["extra"]; ok {
		t.Error("new key added to existing contact")
	}
}

// TestLeadCapture_NoAttributesUnchanged: omitting attributes creates the
// contact with an empty attribute set.
func TestLeadCapture_NoAttributesUnchanged(t *testing.T) {
	env := newLeadCaptureEnv(t)
	env.post(t, `{"email":"n@example.com","segment":"leads"}`).Body.Close()
	c, err := env.store.GetContactByEmail("n@example.com")
	if err != nil {
		t.Fatalf("contact not created: %v", err)
	}
	if len(c.Attributes) != 0 {
		t.Errorf("want empty attributes, got %#v", c.Attributes)
	}
}

// TestLeadCapture_RejectsInvalidAttributes: every shape/limit violation returns
// 400 invalid_request and stores nothing.
func TestLeadCapture_RejectsInvalidAttributes(t *testing.T) {
	// 21 keys exceeds the max of 20.
	tooMany := make(map[string]string, 21)
	for i := 0; i < 21; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	tooManyJSON, _ := json.Marshal(tooMany)

	cases := map[string]string{
		"too many keys":       fmt.Sprintf(`{"email":"x@example.com","segment":"leads","attributes":%s}`, tooManyJSON),
		"invalid key chars":   `{"email":"x@example.com","segment":"leads","attributes":{"Bad-Key":"v"}}`,
		"key too long":        fmt.Sprintf(`{"email":"x@example.com","segment":"leads","attributes":{%q:"v"}}`, strings.Repeat("a", 41)),
		"value too long":      fmt.Sprintf(`{"email":"x@example.com","segment":"leads","attributes":{"score":%q}}`, strings.Repeat("a", 501)),
		"non-string value":    `{"email":"x@example.com","segment":"leads","attributes":{"score":5}}`,
		"nested object value": `{"email":"x@example.com","segment":"leads","attributes":{"score":{"n":"1"}}}`,
		"array not object":    `{"email":"x@example.com","segment":"leads","attributes":["a","b"]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			resp := env2post(t, body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
		})
	}
}

// env2post is a fresh-env helper so each invalid-attributes case is isolated and
// can assert nothing was stored independently.
func env2post(t *testing.T, body string) *http.Response {
	t.Helper()
	env := newLeadCaptureEnv(t)
	resp := env.post(t, body)
	resp.Body.Close()
	// Nothing must be stored for a rejected request.
	if _, err := env.store.GetContactByEmail("x@example.com"); err == nil {
		t.Errorf("invalid request must not create a contact")
	}
	return resp
}

// TestLeadCapture_HoneypotStoresNoAttributes: honeypot path keeps its silent 200
// and stores nothing, even when attributes are present.
func TestLeadCapture_HoneypotStoresNoAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"bot@example.com","segment":"leads","hp":"x","attributes":{"score":"9"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if _, err := env.store.GetContactByEmail("bot@example.com"); err == nil {
		t.Errorf("honeypot must not create a contact")
	}
}

// TestLeadCapture_UnknownSegmentStoresNoAttributes: unknown segment returns the
// uniform 200 and creates no contact, even with attributes present.
func TestLeadCapture_UnknownSegmentStoresNoAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"frank@example.com","segment":"nope","attributes":{"score":"9"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if _, err := env.store.GetContactByEmail("frank@example.com"); err == nil {
		t.Errorf("unknown segment must not create a contact")
	}
}

// TestLeadCapture_UnsubscribedStoresNoAttributes: an unsubscribed contact is not
// re-segmented, and its attributes stay unchanged.
func TestLeadCapture_UnsubscribedStoresNoAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	c, _ := env.store.CreateContact("dave@example.com", "Dave", "import")
	if _, err := env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", c.ID); err != nil {
		t.Fatal(err)
	}
	resp := env.post(t, `{"email":"dave@example.com","segment":"leads","attributes":{"score":"9"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	got, _ := env.store.GetContactByEmail("dave@example.com")
	if len(got.Attributes) != 0 {
		t.Errorf("unsubscribed contact attributes must stay unchanged, got %#v", got.Attributes)
	}
	if segs, _ := env.store.GetContactSegments(got.ID); len(segs) != 0 {
		t.Errorf("unsubscribed contact must not be re-segmented, got %+v", segs)
	}
}

// TestAdminContactAPI_ReturnsAttributes: GET /admin/contacts/{id} and the list
// endpoint both return the attributes object.
func TestAdminContactAPI_ReturnsAttributes(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	c, err := env.store.CreateContactWithAttributes("api@example.com", "Api", "lead_capture", map[string]string{"score": "55"})
	if err != nil {
		t.Fatal(err)
	}

	// Detail endpoint.
	resp := doReq(t, env, "GET", "/admin/contacts/"+c.ID, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", resp.StatusCode)
	}
	got := readJSON(t, resp)
	attrs, ok := got["attributes"].(map[string]any)
	if !ok {
		t.Fatalf("attributes missing or not an object: %#v", got["attributes"])
	}
	if attrs["score"] != "55" {
		t.Errorf("detail attributes = %#v", attrs)
	}

	// List endpoint.
	resp = doReq(t, env, "GET", "/admin/contacts", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	list := readJSONArray(t, resp)
	if len(list) != 1 {
		t.Fatalf("got %d contacts, want 1", len(list))
	}
	row := list[0].(map[string]any)
	rowAttrs, ok := row["attributes"].(map[string]any)
	if !ok || rowAttrs["score"] != "55" {
		t.Errorf("list attributes = %#v", row["attributes"])
	}
}

// TestLeadCapture_RejectsURLValues: the public endpoint never accepts a value a
// mail client would follow as an http(s) link. Otherwise anyone could plant a
// link that the tenant mails out and the click tracker signs.
func TestLeadCapture_RejectsURLValues(t *testing.T) {
	for _, v := range []string{"https://evil.example", "HTTP://evil.example", "http:evil.example", " https://evil.example", "\thttps://evil.example"} {
		t.Run(v, func(t *testing.T) {
			body := fmt.Sprintf(`{"email":"x@example.com","segment":"leads","attributes":{"result":%q}}`, v)
			if resp := env2post(t, body); resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
		})
	}
}

// TestLeadCapture_AcceptsPlainText guards the link rule against false
// positives on ordinary text.
func TestLeadCapture_AcceptsPlainText(t *testing.T) {
	for _, v := range []string{"Score: 5", "10:30", "a/b", "5 // 10", "Müller", "z.B. Kunden", "v1.2", "Ende. Anfang"} {
		t.Run(v, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"email": "p@example.com", "segment": "leads", "attributes": map[string]string{"note": v}})
			resp := env2post(t, string(body))
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
		})
	}
}

// TestLeadCapture_AcceptsLimits pins the accepted side of each limit at the
// endpoint: 20 keys, a 40-char key, a 500-character multi-byte value.
func TestLeadCapture_AcceptsLimits(t *testing.T) {
	attrs := map[string]string{strings.Repeat("k", 40): strings.Repeat("ä", 500)}
	for i := 1; i < MaxContactAttributes; i++ {
		attrs[fmt.Sprintf("k%d", i)] = "v"
	}
	attrsJSON, _ := json.Marshal(attrs)
	env := newLeadCaptureEnv(t)
	resp := env.post(t, fmt.Sprintf(`{"email":"max@example.com","segment":"leads","attributes":%s}`, attrsJSON))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	c, _ := env.store.GetContactByEmail("max@example.com")
	if len(c.Attributes) != MaxContactAttributes {
		t.Errorf("stored %d keys, want %d", len(c.Attributes), MaxContactAttributes)
	}
}

// TestLeadCapture_AutoresponderRendersAttributes is the end-to-end use case: a
// lead-capture submit enrolls the contact in a segment_added flow, and the
// autoresponder mail carries the submitted attribute values.
func TestLeadCapture_AutoresponderRendersAttributes(t *testing.T) {
	env := newLeadCaptureEnv(t)
	if _, err := env.store.CreateMail("result", "Your result", "<p>Score: {{.Attr.score}}</p>", "", "", nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := env.store.db.Exec(
		`INSERT INTO flows(id, tenant_id, name, description, trigger_event, yaml_definition, status, created_at, updated_at) VALUES('f-auto', ?, 'auto', '', 'segment_added:leads', ?, 'active', ?, ?)`,
		harnessTenantID, "flow: auto\ntrigger: segment.added(leads)\nsteps:\n  - send: result\n  - stop\n", now, now,
	); err != nil {
		t.Fatal(err)
	}

	resp := env.post(t, `{"email":"lead@example.com","segment":"leads","attributes":{"score":"88"}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	mailer := &recordMailer{}
	executor := NewFlowExecutor(env.store, mailer, "http://test")
	executor.StartSync()
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if !strings.Contains(mailer.sent[0].Body, "Score: 88") {
		t.Errorf("autoresponder did not render attribute: %s", mailer.sent[0].Body)
	}
}

// TestLeadCapture_RejectsEmbeddedLinks: browsers drop tab/CR/LF anywhere in a
// URL and accept scheme-relative "//host", and mail clients autolink URLs and
// "www." inside text. None of these may enter through the public endpoint.
func TestLeadCapture_RejectsEmbeddedLinks(t *testing.T) {
	for _, v := range []string{
		"h\tttps://evil.example",
		"ht\r\ntps://evil.example",
		"//evil.example",
		`\\evil.example`,
		"Ergebnis: https://evil.example/login",
		"www.evil.example",
		"siehe WWW.evil.example",
		"  https://evil.example",
		"Ergebnis HTTP://evil.example",
		"a\x7fb",
		"example.com",
		"evil.example/login",
		"Login: evil-bank.com",
		"mailto:attacker@evil.example",
	} {
		t.Run(v, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"email": "x@example.com", "segment": "leads", "attributes": map[string]string{"note": v}})
			if resp := env2post(t, string(body)); resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
		})
	}
}

// TestLeadCapture_InvalidAttributesNameKeyAndRule: a form integrator must see
// which key broke which rule.
func TestLeadCapture_InvalidAttributesNameKeyAndRule(t *testing.T) {
	cases := map[string]string{
		`{"email":"x@example.com","segment":"leads","attributes":{"note":"https://evil.example"}}`: "note",
		`{"email":"x@example.com","segment":"leads","attributes":{"Bad-Key":"v"}}`:                 "Bad-Key",
	}
	for body, key := range cases {
		env := newLeadCaptureEnv(t)
		resp := env.post(t, body)
		got := readJSON(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
		if desc, _ := got["error_description"].(string); !strings.Contains(desc, key) {
			t.Errorf("error_description %q does not name key %q", desc, key)
		}
	}
}

// TestLeadCapture_NonStringValueExplained: the likeliest client mistake (a
// number) gets an attributes-specific error, not a generic JSON error.
func TestLeadCapture_NonStringValueExplained(t *testing.T) {
	env := newLeadCaptureEnv(t)
	resp := env.post(t, `{"email":"x@example.com","segment":"leads","attributes":{"score":72}}`)
	got := readJSON(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	if desc, _ := got["error_description"].(string); !strings.Contains(desc, "string") {
		t.Errorf("error_description %q should explain values must be strings", desc)
	}
}

// TestLeadCapture_EmptyNullAndEmptyKeyAttributes pins the edge shapes.
func TestLeadCapture_EmptyNullAndEmptyKeyAttributes(t *testing.T) {
	for i, attrs := range []string{`{}`, `null`} {
		env := newLeadCaptureEnv(t)
		email := fmt.Sprintf("e%d@example.com", i)
		resp := env.post(t, fmt.Sprintf(`{"email":%q,"segment":"leads","attributes":%s}`, email, attrs))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("attributes %s: status = %d, want 200", attrs, resp.StatusCode)
		}
		c, err := env.store.GetContactByEmail(email)
		if err != nil || c.Attributes == nil || len(c.Attributes) != 0 {
			t.Errorf("attributes %s: stored %#v (err %v), want {}", attrs, c, err)
		}
	}
	if resp := env2post(t, `{"email":"x@example.com","segment":"leads","attributes":{"":"v"}}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty key: status = %d, want 400", resp.StatusCode)
	}
}
