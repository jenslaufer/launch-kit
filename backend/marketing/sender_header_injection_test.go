package marketing

import (
	"strings"
	"testing"
)

// These tests reproduce the SMTP header / MIME injection bug (issue #263):
// tenant-controlled values that flow into outbound mail headers without CRLF
// sanitization let an attacker inject arbitrary headers (e.g. a hidden Bcc) or
// extra MIME header lines. Each case feeds a value containing a CRLF + an
// injected header and asserts the injected header never appears as its own line.

// containsInjectedHeader reports whether name appears at the start of any line
// in the message — i.e. the injection produced a real header line.
func containsInjectedHeader(msg, name string) bool {
	for _, line := range strings.Split(msg, "\r\n") {
		if strings.HasPrefix(line, name) {
			return true
		}
	}
	return false
}

func TestHeaderInjectionFrom(t *testing.T) {
	msg := string(buildMIMEMessage(
		"evil@example.com\r\nBcc: victim@example.com", "", "to@test.com",
		"Subject", "<p>Hi</p>", nil, nil))

	if containsInjectedHeader(msg, "Bcc:") {
		t.Error("header injection via from: Bcc header was injected")
	}
	// The CRLF must be stripped so From stays a single header line.
	fromLines := 0
	for _, line := range strings.Split(msg, "\r\n") {
		if strings.HasPrefix(line, "From:") {
			fromLines++
		}
	}
	if fromLines != 1 {
		t.Errorf("expected exactly one From line, got %d", fromLines)
	}
}

func TestHeaderInjectionCustomHeaderValue(t *testing.T) {
	headers := map[string]string{
		"List-Unsubscribe": "<http://unsub>\r\nX-Injected: 1",
	}
	msg := string(buildMIMEMessage(
		"sender@test.com", "Sender", "to@test.com", "Subject", "<p>Hi</p>",
		headers, nil))

	if containsInjectedHeader(msg, "X-Injected:") {
		t.Error("header injection via custom header value: X-Injected was injected")
	}
}

func TestHeaderInjectionCustomHeaderKey(t *testing.T) {
	headers := map[string]string{
		"X-Safe\r\nX-Injected": "1",
	}
	msg := string(buildMIMEMessage(
		"sender@test.com", "Sender", "to@test.com", "Subject", "<p>Hi</p>",
		headers, nil))

	if containsInjectedHeader(msg, "X-Injected") {
		t.Error("header injection via custom header key: X-Injected was injected")
	}
}

func TestHeaderInjectionAttachmentFilename(t *testing.T) {
	att := Attachment{
		Filename:    "a.pdf\r\nX-Evil: 1",
		ContentType: "application/pdf",
		Data:        []byte("%PDF"),
	}
	msg := string(buildMIMEMessage(
		"sender@test.com", "Sender", "to@test.com", "Subject", "<p>Hi</p>",
		nil, []Attachment{att}))

	if containsInjectedHeader(msg, "X-Evil:") {
		t.Error("header injection via attachment filename: X-Evil was injected")
	}
}

func TestHeaderInjectionAttachmentContentType(t *testing.T) {
	att := Attachment{
		Filename:    "a.pdf",
		ContentType: "application/pdf\r\nX-Evil: 1",
		Data:        []byte("%PDF"),
	}
	msg := string(buildMIMEMessage(
		"sender@test.com", "Sender", "to@test.com", "Subject", "<p>Hi</p>",
		nil, []Attachment{att}))

	if containsInjectedHeader(msg, "X-Evil:") {
		t.Error("header injection via attachment content type: X-Evil was injected")
	}
}

// TestCleanValuesUnchanged guards against regressions: legitimate values
// without CRLF must still appear intact in the built message.
func TestCleanValuesUnchanged(t *testing.T) {
	att := Attachment{
		Filename:    "guide.pdf",
		ContentType: "application/pdf",
		Data:        []byte("%PDF"),
	}
	headers := map[string]string{"List-Unsubscribe": "<http://unsub>"}
	msg := string(buildMIMEMessage(
		"sender@test.com", "My Company", "user@example.com", "Welcome!",
		"<p>Hello</p>", headers, []Attachment{att}))

	for _, want := range []string{
		"From: My Company <sender@test.com>",
		"To: user@example.com",
		"Subject: Welcome!",
		"List-Unsubscribe: <http://unsub>",
		"name=\"guide.pdf\"",
		"filename=\"guide.pdf\"",
		"Content-Type: application/pdf",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("clean value missing from message: %q", want)
		}
	}
}
