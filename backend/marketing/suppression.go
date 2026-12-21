package marketing

import (
	"errors"
	"fmt"
)

// ErrSuppressed means the recipient is on the suppression list (a hard
// bounce, a complaint or an admin's entry); nothing was sent. Callers treat it as a skip,
// not a failure.
var ErrSuppressed = errors.New("recipient is suppressed")

// Suppressor reports whether to must get no mail, and audits the skip.
// Implemented by suppression.Guard.
type Suppressor interface {
	Suppressed(tenantID, to string) (bool, error)
}

// WithSuppression returns m behind the suppression check; a nil s returns m.
func WithSuppression(m Mailer, s Suppressor) Mailer {
	if s == nil {
		return m
	}
	return &suppressingMailer{inner: m, s: s}
}

type suppressingMailer struct {
	inner Mailer
	s     Suppressor
}

// SendForTenant sends unless the recipient is suppressed. A failed lookup
// sends nothing.
func (m *suppressingMailer) SendForTenant(tenantID, to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	skip, err := m.s.Suppressed(tenantID, to)
	if err != nil {
		return fmt.Errorf("suppression check: %w", err)
	}
	if skip {
		return ErrSuppressed
	}
	return SendMailForTenant(m.inner, tenantID, to, subject, htmlBody, headers, attachments)
}

func (m *suppressingMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	return m.SendForTenant("", to, subject, htmlBody, headers, attachments)
}
