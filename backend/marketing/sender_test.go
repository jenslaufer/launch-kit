package marketing

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestBuildMultipartEmail(t *testing.T) {
	// Test that buildMIMEMessage with an attachment produces proper multipart/mixed MIME
	// with two parts: text/html and application/pdf
	att := Attachment{
		Filename:    "guide.pdf",
		ContentType: "application/pdf",
		Data:        []byte("%PDF-test-content"),
	}
	msg := buildMIMEMessage("sender@test.com", "Sender", "to@test.com", "Test Subject", "<p>Hello</p>", map[string]string{"List-Unsubscribe": "<http://unsub>"}, []Attachment{att})

	// Should contain multipart/mixed boundary
	if !strings.Contains(string(msg), "multipart/mixed") {
		t.Error("expected multipart/mixed content type")
	}
	// Should contain HTML part
	if !strings.Contains(string(msg), "text/html") {
		t.Error("expected text/html part")
	}
	// Should contain the HTML body
	if !strings.Contains(string(msg), "<p>Hello</p>") {
		t.Error("expected HTML body in message")
	}
	// Should contain PDF attachment with base64 encoding
	if !strings.Contains(string(msg), "application/pdf") {
		t.Error("expected application/pdf part")
	}
	if !strings.Contains(string(msg), "guide.pdf") {
		t.Error("expected filename in Content-Disposition")
	}
	// Should contain base64 encoded data
	if !strings.Contains(string(msg), "base64") {
		t.Error("expected base64 encoding")
	}
	// Should contain custom header
	if !strings.Contains(string(msg), "List-Unsubscribe") {
		t.Error("expected custom headers")
	}
}

func TestBuildEmailWithoutAttachment(t *testing.T) {
	// Test that buildMIMEMessage with nil/empty attachments produces a plain text/html email
	msg := buildMIMEMessage("sender@test.com", "Sender", "to@test.com", "Test Subject", "<p>Hello</p>", nil, nil)

	// Should be plain text/html, no multipart
	if strings.Contains(string(msg), "multipart/mixed") {
		t.Error("expected no multipart for email without attachment")
	}
	if !strings.Contains(string(msg), "text/html") {
		t.Error("expected text/html content type")
	}
	if !strings.Contains(string(msg), "<p>Hello</p>") {
		t.Error("expected HTML body")
	}
}

func TestSanitizeHeader(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"clean value unchanged", "Hello World", "Hello World"},
		{"strips \\r\\n", "Hello\r\nBcc: evil@attacker.com", "HelloBcc: evil@attacker.com"},
		{"strips \\n", "Hello\nBcc: evil@attacker.com", "HelloBcc: evil@attacker.com"},
		{"strips \\r", "Hello\rBcc: evil@attacker.com", "HelloBcc: evil@attacker.com"},
		{"empty string", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeHeader(tt.input)
			if got != tt.want {
				t.Errorf("sanitizeHeader(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestHeaderInjectionSubject(t *testing.T) {
	msg := buildMIMEMessage("sender@test.com", "Sender", "to@test.com", "Test\r\nBcc: evil@attacker.com", "<p>Hi</p>", nil, nil)
	s := string(msg)
	if strings.Contains(s, "\r\nBcc:") || strings.Contains(s, "\nBcc:") {
		t.Error("header injection via subject: Bcc header was injected on a new line")
	}
}

func TestHeaderInjectionFromName(t *testing.T) {
	msg := buildMIMEMessage("sender@test.com", "Sender\r\nBcc: evil@attacker.com", "to@test.com", "Subject", "<p>Hi</p>", nil, nil)
	s := string(msg)
	if strings.Contains(s, "\r\nBcc:") || strings.Contains(s, "\nBcc:") {
		t.Error("header injection via fromName: Bcc header was injected on a new line")
	}
}

func TestHeaderInjectionTo(t *testing.T) {
	msg := buildMIMEMessage("sender@test.com", "Sender", "to@test.com\r\nBcc: evil@attacker.com", "Subject", "<p>Hi</p>", nil, nil)
	s := string(msg)
	if strings.Contains(s, "\r\nBcc:") || strings.Contains(s, "\nBcc:") {
		t.Error("header injection via to: Bcc header was injected on a new line")
	}
}

func TestCleanHeadersUnchanged(t *testing.T) {
	msg := buildMIMEMessage("sender@test.com", "My Company", "user@example.com", "Welcome aboard!", "<p>Hello</p>", nil, nil)
	s := string(msg)
	if !strings.Contains(s, "Subject: Welcome aboard!") {
		t.Error("clean subject was modified")
	}
	if !strings.Contains(s, "My Company <sender@test.com>") {
		t.Error("clean fromName was modified")
	}
	if !strings.Contains(s, "To: user@example.com") {
		t.Error("clean to was modified")
	}
}

// --- Mock S3 + Sender S3 Integration Tests ---

type mockS3Fetcher struct {
	objects map[string][]byte
}

func (m *mockS3Fetcher) GetObject(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	data, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("NoSuchKey: %s", key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func newSenderTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '', user_id TEXT, unsubscribed INTEGER NOT NULL DEFAULT 0,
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
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	CREATE TABLE campaigns (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '',
		mail_id TEXT, mail_snapshot TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft', sent_at DATETIME, created_at DATETIME NOT NULL
	);
	CREATE TABLE attachments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', s3_key TEXT NOT NULL,
		filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
		size_bytes INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, s3_key)
	);
	CREATE TABLE campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);
	CREATE TABLE campaign_recipients (
		id TEXT PRIMARY KEY, campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id),
		status TEXT NOT NULL DEFAULT 'queued', error_message TEXT NOT NULL DEFAULT '',
		sent_at DATETIME, opened_at DATETIME, UNIQUE(campaign_id, contact_id)
	);
	PRAGMA foreign_keys = ON;
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

type recordingMailer struct {
	sent []struct {
		to          string
		attachments []Attachment
	}
}

func (m *recordingMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	m.sent = append(m.sent, struct {
		to          string
		attachments []Attachment
	}{to, attachments})
	return nil
}

func TestProcessCampaignWithS3Attachments(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)

	// Create contact + segment + campaign with S3 attachments
	seg, _ := store.CreateSegment("all", "")
	contact, _ := store.CreateContact("user@example.com", "User", "test")
	store.AddContactToSegment(contact.ID, seg.ID)

	att, _ := store.CreateAttachment("", "tenants//reports/q1.pdf", "Q1-Report.pdf", "application/pdf", 17)

	mail, _ := store.CreateMail("s3-test", "S3 Test", "<p>Hi {{.Name}}</p>", "N", "n@example.com", []string{att.ID})
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})

	// Setup sender with mock S3
	mailer := &recordingMailer{}
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.StartSync()
	sender.SetS3(&mockS3Fetcher{
		objects: map[string][]byte{
			"tenants//reports/q1.pdf": []byte("%PDF-test-content"),
		},
	}, "test-bucket")

	sender.Enqueue(camp.ID, "")

	// Verify email was sent with attachment
	if len(mailer.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(mailer.sent))
	}
	if len(mailer.sent[0].attachments) != 1 {
		t.Fatalf("expected 1 attachment, got %d", len(mailer.sent[0].attachments))
	}
	a := mailer.sent[0].attachments[0]
	if a.Filename != "Q1-Report.pdf" {
		t.Errorf("filename = %q, want Q1-Report.pdf", a.Filename)
	}
	if a.ContentType != "application/pdf" {
		t.Errorf("content_type = %q, want application/pdf", a.ContentType)
	}
	if string(a.Data) != "%PDF-test-content" {
		t.Errorf("data = %q, want %%PDF-test-content", string(a.Data))
	}

	// Verify campaign status
	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "sent" {
		t.Errorf("campaign status = %q, want sent", got.Status)
	}
}

func TestProcessCampaignS3MissingObject(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)

	seg, _ := store.CreateSegment("all", "")
	contact, _ := store.CreateContact("user@example.com", "User", "test")
	store.AddContactToSegment(contact.ID, seg.ID)

	att, _ := store.CreateAttachment("", "tenants//missing.pdf", "missing.pdf", "application/pdf", 100)
	mail, _ := store.CreateMail("fail-test", "Fail Test", "<p>Hi</p>", "N", "n@example.com", []string{att.ID})
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})

	mailer := &recordingMailer{}
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.StartSync()
	sender.SetS3(&mockS3Fetcher{objects: map[string][]byte{}}, "test-bucket")

	sender.Enqueue(camp.ID, "")

	// Campaign should fail because S3 object doesn't exist
	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "failed" {
		t.Errorf("campaign status = %q, want failed", got.Status)
	}
	if len(mailer.sent) != 0 {
		t.Errorf("expected 0 emails sent, got %d", len(mailer.sent))
	}
}

func TestProcessCampaignNoS3ClientSkipsAttachmentIDs(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db)

	seg, _ := store.CreateSegment("all", "")
	contact, _ := store.CreateContact("user@example.com", "User", "test")
	store.AddContactToSegment(contact.ID, seg.ID)

	att, _ := store.CreateAttachment("", "tenants//file.pdf", "file.pdf", "application/pdf", 100)
	mail, _ := store.CreateMail("no-s3", "No S3", "<p>Hi</p>", "N", "n@example.com", []string{att.ID})
	camp, _ := store.CreateCampaign(mail.ID, []string{seg.ID})

	// No S3 client set — should still send but without S3 attachments
	mailer := &recordingMailer{}
	sender := NewCampaignSender(store, mailer, "http://test", 0)
	sender.StartSync()

	sender.Enqueue(camp.ID, "")

	got, _ := store.GetCampaignByID(camp.ID)
	if got.Status != "sent" {
		t.Errorf("campaign status = %q, want sent", got.Status)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("expected 1 email, got %d", len(mailer.sent))
	}
	if len(mailer.sent[0].attachments) != 0 {
		t.Errorf("expected 0 attachments without S3 client, got %d", len(mailer.sent[0].attachments))
	}
}
