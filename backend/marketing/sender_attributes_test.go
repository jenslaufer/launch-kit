package marketing

import (
	"net/url"
	"strings"
	"testing"
)

// TestApplyContactMailVars_AttrSubstitutedAndEscaped verifies {{.Attr.<key>}} is
// replaced with the HTML-escaped attribute value (XSS payload neutralized).
func TestApplyContactMailVars_AttrSubstitutedAndEscaped(t *testing.T) {
	attrs := map[string]string{"score": "<script>alert(1)</script>"}
	out := applyContactMailVars("S={{.Attr.score}}", mailVars{Name: "N", Email: "e@x.com", UnsubscribeURL: "https://u", Attrs: attrs})
	if strings.Contains(out, "<script>") {
		t.Fatalf("attribute value not escaped: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("want escaped value, got %s", out)
	}
}

// TestApplyContactMailVars_MissingKeyEmpty: a placeholder for an absent key
// renders as the empty string.
func TestApplyContactMailVars_MissingKeyEmpty(t *testing.T) {
	out := applyContactMailVars("X={{.Attr.missing}}Y", mailVars{Name: "N", Email: "e", UnsubscribeURL: "u", Attrs: map[string]string{}})
	if out != "X=Y" {
		t.Fatalf("missing key should render empty, got %q", out)
	}
}

// TestApplyContactMailVars_NilAttrsSafe: nil attribute map behaves like an empty
// one (missing key -> empty), and other vars still substitute.
func TestApplyContactMailVars_NilAttrsSafe(t *testing.T) {
	out := applyContactMailVars("hi {{.Name}}:{{.Attr.score}}", mailVars{Name: "Bob", Email: "e", UnsubscribeURL: "u", Attrs: nil})
	if out != "hi Bob:" {
		t.Fatalf("got %q, want %q", out, "hi Bob:")
	}
}

// TestApplyContactMailVars_InvalidKeyUntouched: a placeholder whose key does not
// match ^[a-z0-9_]{1,40}$ is left verbatim in the body.
func TestApplyContactMailVars_InvalidKeyUntouched(t *testing.T) {
	in := `{{.Attr.Bad-Key}} {{.Attr.}}`
	out := applyContactMailVars(in, mailVars{Name: "N", Email: "e", UnsubscribeURL: "u", Attrs: map[string]string{"Bad-Key": "v"}})
	if out != in {
		t.Fatalf("invalid-key placeholders must be left untouched, got %q", out)
	}
}

// TestApplyContactMailVars_URLKeyRejectsNonHTTP: a *_url value that is not an
// http(s) URL (e.g. javascript:) renders empty, defusing href injection.
func TestApplyContactMailVars_URLKeyRejectsNonHTTP(t *testing.T) {
	attrs := map[string]string{"result_url": "javascript:alert(1)"}
	out := applyContactMailVars(`<a href="{{.Attr.result_url}}">x</a>`, mailVars{Name: "N", Email: "e", UnsubscribeURL: "u", Attrs: attrs})
	if strings.Contains(out, "javascript:") {
		t.Fatalf("javascript: URL must be dropped, got %s", out)
	}
	if out != `<a href="">x</a>` {
		t.Fatalf("want empty href, got %s", out)
	}
}

// TestApplyContactMailVars_URLKeyKeepsHTTPS: a valid https *_url value is kept.
func TestApplyContactMailVars_URLKeyKeepsHTTPS(t *testing.T) {
	attrs := map[string]string{"result_url": "https://example.com/r/abc"}
	out := applyContactMailVars(`<a href="{{.Attr.result_url}}">x</a>`, mailVars{Name: "N", Email: "e", UnsubscribeURL: "u", Attrs: attrs})
	if !strings.Contains(out, "https://example.com/r/abc") {
		t.Fatalf("https URL must be kept, got %s", out)
	}
}

// TestCampaignSend_SubstitutesAttributes proves the campaign send path replaces
// {{.Attr.<key>}} in the delivered body using the recipient contact's attributes.
func TestCampaignSend_SubstitutesAttributes(t *testing.T) {
	mailer := &recordMailer{}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	c, err := store.CreateContactWithAttributes("lead@example.com", "Lead", "lead_capture", map[string]string{"score": "88"})
	if err != nil {
		t.Fatal(err)
	}
	store.AddContactToSegment(c.ID, seg.ID)

	mail, _ := store.CreateMail("attr-camp", "Your score", "<p>Score: {{.Attr.score}}</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if !strings.Contains(mailer.sent[0].Body, "Score: 88") {
		t.Errorf("campaign body did not substitute attribute: %s", mailer.sent[0].Body)
	}
	if strings.Contains(mailer.sent[0].Body, "{{.Attr.score}}") {
		t.Errorf("attribute placeholder left in campaign body: %s", mailer.sent[0].Body)
	}
}

// TestFlowSend_SubstitutesAttributes proves the flow send path also substitutes
// {{.Attr.<key>}} from the enrolled contact's attributes.
func TestFlowSend_SubstitutesAttributes(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, err := store.CreateContactWithAttributes("alice@example.com", "Alice", "lead_capture", map[string]string{"score": "77"})
	if err != nil {
		t.Fatal(err)
	}
	store.CreateMail("welcome-email", "Welcome!", "<p>Your score: {{.Attr.score}}</p>", "", "", nil)

	yamlDef := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: welcome-email\n  - stop\n"
	f, _ := store.CreateFlow("test", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if !strings.Contains(mailer.sent[0].Body, "Your score: 77") {
		t.Errorf("flow body did not substitute attribute: %s", mailer.sent[0].Body)
	}
}

// TestApplyContactMailVars_ValuesAreNotReexpanded: substitution is one pass, so
// a value that looks like a placeholder stays literal text.
func TestApplyContactMailVars_ValuesAreNotReexpanded(t *testing.T) {
	v := mailVars{
		Name:      "{{.Attr.secret}}",
		InviteURL: "https://auth/activate/tok",
		Attrs:     map[string]string{"note": "{{.InviteURL}}", "secret": "s3cret"},
	}
	out := applyContactMailVars("{{.Name}}|{{.Attr.note}}", v)
	if out != "{{.Attr.secret}}|{{.InviteURL}}" {
		t.Fatalf("values were re-expanded: %q", out)
	}
}

// TestApplyContactMailVars_UnsetCampaignVarsUntouched: the flow path sets no
// pixel or invite URL; those placeholders stay as they are.
func TestApplyContactMailVars_UnsetCampaignVarsUntouched(t *testing.T) {
	in := "{{.TrackingPixelURL}} {{.InviteURL}}"
	if out := applyContactMailVars(in, mailVars{}); out != in {
		t.Fatalf("unset campaign vars must stay, got %q", out)
	}
	out := applyContactMailVars(in, mailVars{TrackingPixelURL: "https://px", InviteURL: "https://inv"})
	if out != "https://px https://inv" {
		t.Fatalf("set campaign vars not substituted: %q", out)
	}
}

// TestApplyContactMailVars_URLGate covers the *_url render gate.
func TestApplyContactMailVars_URLGate(t *testing.T) {
	cases := map[string]string{
		"data:text/html,x":     "",
		"JAVASCRIPT:alert(1)":  "",
		" https://x.example":   "",
		"https:evil.example":   "",
		"https:///x":           "",
		"https://":             "",
		"":                     "",
		"http://ok.example":    "http://ok.example",
		"HTTPS://ok.example":   "HTTPS://ok.example",
		"https://ok.example/r": "https://ok.example/r",
	}
	for in, want := range cases {
		out := applyContactMailVars("{{.Attr.result_url}}", mailVars{Attrs: map[string]string{"result_url": in}})
		if out != want {
			t.Errorf("result_url %q rendered %q, want %q", in, out, want)
		}
	}
}

// TestApplyContactMailVars_QuoteCannotLeaveHref: in the documented pattern (an
// ID inside a fixed URL) only escaping keeps a quote from leaving the href.
// A `_url` value with a quote fails the URL parse and renders empty.
func TestApplyContactMailVars_QuoteCannotLeaveHref(t *testing.T) {
	attrs := map[string]string{"result_id": `x" onmouseover="alert(1)`, "result_url": `https://x.example" onmouseover="alert(1)`}
	out := applyContactMailVars(`<a href="https://example.com/r/{{.Attr.result_id}}">x</a><a href="{{.Attr.result_url}}">y</a>`, mailVars{Attrs: attrs})
	if strings.Contains(out, `" onmouseover`) {
		t.Fatalf("quote escaped the href: %s", out)
	}
	if !strings.Contains(out, "/r/x&#34; onmouseover") || !strings.Contains(out, `<a href="">y</a>`) {
		t.Fatalf("want escaped ID and empty _url href, got %s", out)
	}
}

// TestCampaignSend_AttributeCannotInjectInviteURL: an attribute value of
// {{.InviteURL}} must reach the recipient as literal text, not as a live
// activation link.
func TestCampaignSend_AttributeCannotInjectInviteURL(t *testing.T) {
	mailer := &recordMailer{}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	c, err := store.CreateContactWithAttributes("inj@example.com", "Inj", "import", map[string]string{"note": "{{.InviteURL}}"})
	if err != nil {
		t.Fatal(err)
	}
	store.AddContactToSegment(c.ID, seg.ID)
	mail, _ := store.CreateMail("inj", "Hi", "<p>{{.Attr.note}}</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if strings.Contains(mailer.sent[0].Body, "/activate/") {
		t.Errorf("attribute value expanded into an invite link: %s", mailer.sent[0].Body)
	}
}

// TestCampaignSend_UsesRecipientUnsubscribeToken pins the unsubscribe link in
// body and List-Unsubscribe header to the recipient's own token.
func TestCampaignSend_UsesRecipientUnsubscribeToken(t *testing.T) {
	mailer := &recordMailer{}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	c, _ := store.CreateContact("u@example.com", "U", "api")
	store.AddContactToSegment(c.ID, seg.ID)
	mail, _ := store.CreateMail("unsub", "Hi", `<a href="{{.UnsubscribeURL}}">x</a>`, "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	want := "/unsubscribe/" + c.UnsubscribeToken
	if !strings.Contains(mailer.sent[0].Headers["List-Unsubscribe"], want) {
		t.Errorf("List-Unsubscribe = %q, want it to contain %q", mailer.sent[0].Headers["List-Unsubscribe"], want)
	}
	if !strings.Contains(mailer.sent[0].Body, url.QueryEscape("http://test/marketing"+want)) &&
		!strings.Contains(mailer.sent[0].Body, url.QueryEscape(want)) {
		t.Errorf("body lacks the recipient's unsubscribe link: %s", mailer.sent[0].Body)
	}
}

// TestCampaignSend_ContactLookupFailureFailsRecipient: a prepared recipient
// whose contact can no longer be loaded gets no mail (it would carry a dead
// unsubscribe link); it is marked failed and the others are still sent.
func TestCampaignSend_ContactLookupFailureFailsRecipient(t *testing.T) {
	mailer := &recordMailer{}
	store, sender := newSenderWithMailer(t, mailer)

	seg, _ := store.CreateSegment("all", "")
	gone, _ := store.CreateContact("gone@example.com", "Gone", "api")
	ok, _ := store.CreateContact("ok@example.com", "Ok", "api")
	store.AddContactToSegment(gone.ID, seg.ID)
	store.AddContactToSegment(ok.ID, seg.ID)
	mail, _ := store.CreateMail("lookup", "Hi", "<p>Hi</p>", "N", "n@example.com", nil)
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})

	// Prepare now, then move one contact out of the tenant: its recipient row
	// stays, but the tenant-scoped contact lookup fails at send time.
	if _, err := store.PrepareCampaignRecipients(camp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("UPDATE contacts SET tenant_id = 'other' WHERE id = ?", gone.ID); err != nil {
		t.Fatal(err)
	}
	sender.Enqueue(camp.ID, "")

	if len(mailer.sent) != 1 || mailer.sent[0].To != "ok@example.com" {
		t.Fatalf("sent = %+v, want exactly ok@example.com", mailer.sent)
	}
	recipients, _ := store.GetCampaignRecipients(camp.ID)
	statuses := map[string]string{}
	for _, r := range recipients {
		statuses[r.ContactEmail] = r.Status
	}
	if statuses["gone@example.com"] != "failed" || statuses["ok@example.com"] != "sent" {
		t.Errorf("recipient statuses = %v, want gone=failed ok=sent", statuses)
	}
}

// TestFlowSend_AttributeJavascriptHrefNeverReachesReader: a non-_url attribute
// used as a whole href is not URL-checked at render time; the click tracker
// must still keep a javascript: value out of the delivered link.
func TestFlowSend_AttributeJavascriptHrefNeverReachesReader(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)
	c, err := store.CreateContactWithAttributes("js@example.com", "Js", "import", map[string]string{"link": "javascript:alert(1)"})
	if err != nil {
		t.Fatal(err)
	}
	store.CreateMail("js-mail", "Hi", `<a href="{{.Attr.link}}">x</a>`, "", "", nil)
	f, _ := store.CreateFlow("js", "", "signup", nil, "flow: js\ntrigger: event(signup)\nsteps:\n  - send: js-mail\n  - stop\n", "active")
	store.EnrollContact(f.ID, c.ID)
	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if strings.Contains(mailer.sent[0].Body, `href="javascript:`) {
		t.Errorf("javascript: href reached the mail: %s", mailer.sent[0].Body)
	}
}

// TestAttributeURLWithAmpersand_SignedTargetIsOriginal covers the case the href
// unescape fix exists for: an attribute URL with "&" is HTML-escaped at
// substitution, and the signed redirect target must still be the original URL.
func TestAttributeURLWithAmpersand_SignedTargetIsOriginal(t *testing.T) {
	SetClickSigningKey([]byte("test-click-key-32-bytes-long!!!!"))
	t.Cleanup(func() { SetClickSigningKey(nil) })

	orig := "https://x.example/r?a=1&b=2"
	body := applyContactMailVars(`<a href="{{.Attr.result_url}}">x</a>`, mailVars{Attrs: map[string]string{"result_url": orig}})
	out := InjectTracking(body, "https://app.test/m", "c1", "promo")
	if !strings.Contains(out, "url="+url.QueryEscape(orig)+"&sig="+clickSig("c1", "promo", orig)) {
		t.Errorf("signed target is not the original URL: %s", out)
	}
}
