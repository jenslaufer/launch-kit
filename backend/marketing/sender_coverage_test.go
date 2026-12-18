package marketing

import (
	"fmt"
	"testing"
)

// --- Mock TenantProvider ---

type mockTenantProvider struct {
	smtpHost     string
	smtpPort     string
	smtpUser     string
	smtpPassword string
	smtpFrom     string
	smtpFromName string
	smtpRateMS   int
	smtpErr      error
	slug         string
	slugErr      error
}

func (m *mockTenantProvider) GetSMTPConfig(tenantID string) (host, port, user, password, from, fromName string, rateMS int, err error) {
	return m.smtpHost, m.smtpPort, m.smtpUser, m.smtpPassword, m.smtpFrom, m.smtpFromName, m.smtpRateMS, m.smtpErr
}

func (m *mockTenantProvider) GetTenantSlug(tenantID string) (string, error) {
	return m.slug, m.slugErr
}

// --- SetTenantProvider ---

func TestSetTenantProvider(t *testing.T) {
	sender := NewCampaignSender(nil, &LogMailer{}, "http://example.com", 100)

	if sender.tenantProvider != nil {
		t.Fatal("tenantProvider should be nil initially")
	}

	mock := &mockTenantProvider{}
	sender.SetTenantProvider(mock)

	if sender.tenantProvider != mock {
		t.Fatal("tenantProvider should be set after SetTenantProvider")
	}
}

// --- mailerForTenant ---

func TestMailerForTenant(t *testing.T) {
	tests := []struct {
		name           string
		provider       *mockTenantProvider
		wantTenant     bool // true = expect tenant SMTP mailer, false = expect global
		wantRateMS     int
	}{
		{
			name:       "no provider returns global mailer",
			provider:   nil,
			wantTenant: false,
			wantRateMS: 200,
		},
		{
			name: "provider with SMTP config returns tenant mailer",
			provider: &mockTenantProvider{
				smtpHost: "smtp.tenant.com", smtpPort: "587",
				smtpUser: "user", smtpPassword: "pass",
				smtpFrom: "from@tenant.com", smtpFromName: "Tenant",
				smtpRateMS: 50,
			},
			wantTenant: true,
			wantRateMS: 50,
		},
		{
			name:       "provider with error returns global mailer",
			provider:   &mockTenantProvider{smtpErr: fmt.Errorf("not found")},
			wantTenant: false,
			wantRateMS: 200,
		},
		{
			name:       "provider with empty host returns global mailer",
			provider:   &mockTenantProvider{smtpHost: ""},
			wantTenant: false,
			wantRateMS: 200,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			globalMailer := &LogMailer{}
			sender := NewCampaignSender(nil, globalMailer, "http://example.com", 200)
			if tt.provider != nil {
				sender.SetTenantProvider(tt.provider)
			}

			mailer, rateMS := sender.mailerForTenant("tenant-1")

			if tt.wantTenant {
				if _, ok := mailer.(*SMTPMailer); !ok {
					t.Errorf("expected *SMTPMailer, got %T", mailer)
				}
			} else {
				if mailer != globalMailer {
					t.Errorf("expected global mailer, got %T", mailer)
				}
			}
			if rateMS != tt.wantRateMS {
				t.Errorf("rateMS = %d, want %d", rateMS, tt.wantRateMS)
			}
		})
	}
}

// --- tenantBaseURL ---

func TestTenantBaseURL(t *testing.T) {
	tests := []struct {
		name     string
		provider *mockTenantProvider
		want     string
	}{
		{
			name:     "no provider returns base issuer",
			provider: nil,
			want:     "http://example.com",
		},
		{
			name:     "provider with slug returns tenant URL",
			provider: &mockTenantProvider{slug: "acme"},
			want:     "http://example.com/t/acme",
		},
		{
			name:     "provider with error returns base issuer",
			provider: &mockTenantProvider{slugErr: fmt.Errorf("not found")},
			want:     "http://example.com",
		},
		{
			name:     "provider with empty slug returns base issuer",
			provider: &mockTenantProvider{slug: ""},
			want:     "http://example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sender := NewCampaignSender(nil, &LogMailer{}, "http://example.com", 0)
			if tt.provider != nil {
				sender.SetTenantProvider(tt.provider)
			}

			got := sender.tenantBaseURL("tenant-1")
			if got != tt.want {
				t.Errorf("tenantBaseURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

// --- Start ---

func TestStartCreatesWorker(t *testing.T) {
	sender := NewCampaignSender(nil, &LogMailer{}, "http://example.com", 0)
	// Start should not panic and should create a goroutine that reads from queue
	sender.Start()
	// Close the queue to let the goroutine exit cleanly
	close(sender.queue)
}

// --- LogMailer ---

func TestLogMailerSend(t *testing.T) {
	m := &LogMailer{}
	err := m.Send("to@test.com", "Subject", "<p>Body</p>", map[string]string{"X-Custom": "val"}, nil)
	if err != nil {
		t.Errorf("LogMailer.Send() error = %v", err)
	}
}

func TestLogMailerSendWithAttachments(t *testing.T) {
	m := &LogMailer{}
	att := []Attachment{{Filename: "doc.pdf", ContentType: "application/pdf", Data: []byte("data")}}
	err := m.Send("to@test.com", "Subject", "<p>Body</p>", nil, att)
	if err != nil {
		t.Errorf("LogMailer.Send() with attachments error = %v", err)
	}
}
