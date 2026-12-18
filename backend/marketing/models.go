package marketing

import "time"

type Contact struct {
	ID                   string     `json:"id"`
	TenantID             string     `json:"tenant_id"`
	Email                string     `json:"email"`
	Name                 string     `json:"name"`
	UserID               *string    `json:"user_id,omitempty"`
	Unsubscribed         bool       `json:"unsubscribed"`
	UnsubscribeToken     string     `json:"-"`
	InviteToken          *string    `json:"-"`
	InviteTokenExpiresAt *time.Time `json:"-"`
	ConsentSource        string     `json:"consent_source"`
	ConsentAt            time.Time  `json:"consent_at"`
	CreatedAt            time.Time  `json:"created_at"`
	Segments             []Segment  `json:"segments,omitempty"`
	// Attributes are free-form string->string key/values captured with the
	// contact (e.g. a self-assessment score). Always non-nil after a store read
	// so the API renders `{}` rather than `null`.
	Attributes map[string]string `json:"attributes"`
}

type ContactImport struct {
	Email    string   `json:"email"`
	Name     string   `json:"name"`
	Segments []string `json:"segments,omitempty"`
}

type Segment struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenant_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// ConfirmMailSlug names the mail lead capture sends for double opt-in;
	// empty turns double opt-in off. ConfirmLocale ("de" | "en") picks the
	// language of the confirmation pages. ConfirmPageURL, if set, replaces
	// the hosted pages with the tenant's own (#467).
	ConfirmMailSlug string    `json:"confirm_mail_slug"`
	ConfirmLocale   string    `json:"confirm_locale"`
	ConfirmPageURL  string    `json:"confirm_page_url"`
	ContactCount    int       `json:"contact_count,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type Campaign struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id"`
	MailID       string     `json:"mail_id"`
	Mail         *Mail      `json:"mail,omitempty"`
	MailSnapshot *Mail      `json:"mail_snapshot,omitempty"`
	Status       string     `json:"status"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	SegmentIDs   []string   `json:"segment_ids,omitempty"`
}

type CampaignSummary struct {
	ID        string     `json:"id"`
	MailID    string     `json:"mail_id"`
	Subject   string     `json:"subject"`
	FromName  string     `json:"from_name"`
	FromEmail string     `json:"from_email"`
	Status    string     `json:"status"`
	SentAt    *time.Time `json:"sent_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	Total     int        `json:"total"`
	Queued    int        `json:"queued"`
	Sent      int        `json:"sent"`
	Failed    int        `json:"failed"`
	Opened    int        `json:"opened"`
	// TrackingConsented counts sent recipients whose contact has tracking_consent=true.
	TrackingConsented int `json:"tracking_consented"`
}

type CampaignStats struct {
	Total  int `json:"total"`
	Queued int `json:"queued"`
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
	Opened int `json:"opened"`
	// TrackingConsented counts sent recipients whose contact has tracking_consent=true.
	TrackingConsented int `json:"tracking_consented"`
}

type Att struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	S3Key       string    `json:"s3_key"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

type Mail struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	Slug          string    `json:"slug"`
	Subject       string    `json:"subject"`
	HTMLBody      string    `json:"html_body"`
	FromName      string    `json:"from_name"`
	FromEmail     string    `json:"from_email"`
	AttachmentIDs []string  `json:"attachment_ids,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type TrackingEvent struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	ContactID string    `json:"contact_id"`
	EventType string    `json:"event_type"`
	EmailSlug string    `json:"email_slug"`
	LinkURL   string    `json:"link_url,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type Notification struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	ContactID string    `json:"contact_id"`
	Team      string    `json:"team"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

type CampaignRecipient struct {
	ID           string     `json:"id"`
	CampaignID   string     `json:"campaign_id"`
	ContactID    string     `json:"contact_id"`
	ContactEmail string     `json:"contact_email"`
	ContactName  string     `json:"contact_name"`
	Status       string     `json:"status"`
	ErrorMessage string     `json:"error_message,omitempty"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	OpenedAt     *time.Time `json:"opened_at,omitempty"`
}
