package marketing

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"path"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// --- Attachment ---

type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// --- Mailer interface ---

type Mailer interface {
	Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error
}

// --- SMTP Mailer ---

type SMTPMailer struct {
	Host     string
	Port     string
	User     string
	Password string
	From     string
	FromName string
	// Timeout bounds one whole send, dial included; 0 means smtpTimeout.
	Timeout time.Duration
}

// smtpTimeout bounds a send, so a server that never answers cannot hold a
// goroutine (lead capture starts one per submission) or block shutdown.
const smtpTimeout = 30 * time.Second

func (m *SMTPMailer) timeout() time.Duration {
	if m.Timeout > 0 {
		return m.Timeout
	}
	return smtpTimeout
}

// Send works like smtp.SendMail (STARTTLS when offered, PLAIN auth) under
// one deadline for the whole session.
func (m *SMTPMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	msg := buildMIMEMessage(m.From, m.FromName, to, subject, htmlBody, headers, attachments)
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(m.Host, m.Port), m.timeout())
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(m.timeout())); err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello("localhost"); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: m.Host}); err != nil {
			return err
		}
	}
	if ok, _ := c.Extension("AUTH"); !ok {
		return errors.New("smtp: server doesn't support AUTH")
	}
	if err := c.Auth(smtp.PlainAuth("", m.User, m.Password, m.Host)); err != nil {
		return err
	}
	if err := c.Mail(m.From); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// sanitizeHeader strips \r and \n from header values to prevent header injection.
func sanitizeHeader(v string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(v)
}

// buildMIMEMessage constructs a complete email message. If attachments are
// present it builds a multipart/mixed message; otherwise a simple text/html.
func buildMIMEMessage(from, fromName, to, subject, htmlBody string, headers map[string]string, attachments []Attachment) []byte {
	from = sanitizeHeader(from)
	to = sanitizeHeader(to)
	subject = sanitizeHeader(subject)
	fromName = sanitizeHeader(fromName)

	fromHeader := from
	if fromName != "" {
		fromHeader = fmt.Sprintf("%s <%s>", fromName, from)
	}

	var msg strings.Builder
	msg.WriteString(fmt.Sprintf("From: %s\r\n", fromHeader))
	msg.WriteString(fmt.Sprintf("To: %s\r\n", to))
	msg.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	msg.WriteString("MIME-Version: 1.0\r\n")
	for k, v := range headers {
		msg.WriteString(fmt.Sprintf("%s: %s\r\n", sanitizeHeader(k), sanitizeHeader(v)))
	}

	if len(attachments) == 0 {
		msg.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
		msg.WriteString("\r\n")
		msg.WriteString(htmlBody)
		return []byte(msg.String())
	}

	b := make([]byte, 16)
	rand.Read(b)
	boundary := fmt.Sprintf("==BOUNDARY_%x==", b)
	msg.WriteString(fmt.Sprintf("Content-Type: multipart/mixed; boundary=\"%s\"\r\n", boundary))
	msg.WriteString("\r\n")

	// HTML part
	msg.WriteString(fmt.Sprintf("--%s\r\n", boundary))
	msg.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	msg.WriteString("\r\n")
	msg.WriteString(htmlBody)
	msg.WriteString("\r\n")

	// Attachment parts
	for _, att := range attachments {
		contentType := sanitizeHeader(att.ContentType)
		filename := sanitizeHeader(att.Filename)
		msg.WriteString(fmt.Sprintf("--%s\r\n", boundary))
		msg.WriteString(fmt.Sprintf("Content-Type: %s; name=\"%s\"\r\n", contentType, filename))
		msg.WriteString("Content-Transfer-Encoding: base64\r\n")
		msg.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=\"%s\"\r\n", filename))
		msg.WriteString("\r\n")
		msg.WriteString(base64.StdEncoding.EncodeToString(att.Data))
		msg.WriteString("\r\n")
	}

	msg.WriteString(fmt.Sprintf("--%s--\r\n", boundary))
	return []byte(msg.String())
}

// --- Log Mailer (development fallback) ---

type LogMailer struct{}

func (m *LogMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	attInfo := ""
	for _, a := range attachments {
		attInfo += fmt.Sprintf(" [%s %d bytes]", a.Filename, len(a.Data))
	}
	log.Printf("[MAIL] To: %s | Subject: %s | Headers: %v | Body length: %d%s", to, subject, headers, len(htmlBody), attInfo)
	return nil
}

// --- Capture Mailer (test/debug mode) ---

type CapturedMail struct {
	TenantID string            `json:"tenant_id"`
	To       string            `json:"to"`
	Subject  string            `json:"subject"`
	Body     string            `json:"body"`
	Headers  map[string]string `json:"headers"`
	SentAt   time.Time         `json:"sent_at"`
}

type CaptureMailer struct {
	mu   sync.Mutex
	sent []CapturedMail
}

// TenantAwareMailer is implemented by mailers that need the originating
// tenant ID to scope captured/audited mail. Production mailers (SMTP, Log)
// do not implement it — they send mail without persisting tenant metadata.
type TenantAwareMailer interface {
	SendForTenant(tenantID, to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error
}

// SendForTenant captures mail with the originating tenant attached. Callers
// that have tenant context should go through SendMailForTenant so platform
// or tenant admins only see their own captured mail.
func (m *CaptureMailer) SendForTenant(tenantID, to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, CapturedMail{
		TenantID: tenantID,
		To:       to,
		Subject:  subject,
		Body:     htmlBody,
		Headers:  headers,
		SentAt:   time.Now().UTC(),
	})
	log.Printf("[CAPTURE] Tenant: %s | To: %s | Subject: %s", tenantID, to, subject)
	return nil
}

// Send satisfies the Mailer interface for callers without tenant context;
// the captured mail is tagged with an empty TenantID and visible only via
// GetCaptured (platform-admin path), not GetCapturedForTenant.
func (m *CaptureMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	return m.SendForTenant("", to, subject, htmlBody, headers, attachments)
}

// SendMailForTenant dispatches to a tenant-aware mailer if the underlying
// implementation supports it, falling back to the plain Send for SMTP / Log
// mailers that don't care about tenant scoping.
func SendMailForTenant(mailer Mailer, tenantID, to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	if tm, ok := mailer.(TenantAwareMailer); ok {
		return tm.SendForTenant(tenantID, to, subject, htmlBody, headers, attachments)
	}
	return mailer.Send(to, subject, htmlBody, headers, attachments)
}

// mailVars holds the per-recipient values for mail placeholders.
// TrackingPixelURL and InviteURL exist only for campaign sends, ConfirmURL only
// for double-opt-in confirmation mail; left empty, their placeholders stay
// untouched.
type mailVars struct {
	Name, Email, UnsubscribeURL string
	TrackingPixelURL, InviteURL string
	ConfirmURL                  string
	Attrs                       map[string]string
}

// mailVarRe matches every supported placeholder. {{.Attr.<key>}} accepts the
// key shape enforced at capture; any other key is not matched and stays as is.
var mailVarRe = regexp.MustCompile(`\{\{\.(Name|Email|UnsubscribeURL|TrackingPixelURL|InviteURL|ConfirmURL|Attr\.[a-z0-9_]{1,40})\}\}`)

// applyContactMailVars substitutes all placeholders in a single pass, shared by
// every send path (campaign and flow) so the two can never drift. One pass means
// a substituted value is never scanned again: a name or attribute that looks
// like a placeholder stays literal text.
//
// Name, Email and attribute values are HTML-escaped; a missing attribute renders
// empty. URL safety: an attribute whose key ends in `_url` renders only when its
// value is an http(s) URL, so a `_url` attribute can never put a javascript: or
// data: value into an href. Other keys are not URL-checked: use them in an href
// only inside a fixed URL, after the path slash. (Lead capture rejects link-like
// values anyway. The click tracker redirects only to http(s), but leaves mailto:
// and # links untouched.)
func applyContactMailVars(body string, v mailVars) string {
	return mailVarRe.ReplaceAllStringFunc(body, func(match string) string {
		name := match[len("{{.") : len(match)-len("}}")]
		switch name {
		case "Name":
			return html.EscapeString(v.Name)
		case "Email":
			return html.EscapeString(v.Email)
		case "UnsubscribeURL":
			return v.UnsubscribeURL
		case "TrackingPixelURL":
			return orPlaceholder(v.TrackingPixelURL, match)
		case "InviteURL":
			return orPlaceholder(v.InviteURL, match)
		case "ConfirmURL":
			return orPlaceholder(html.EscapeString(v.ConfirmURL), match)
		}
		key := strings.TrimPrefix(name, "Attr.")
		val := v.Attrs[key]
		if strings.HasSuffix(key, "_url") && !isHTTPURL(val) {
			return ""
		}
		return html.EscapeString(val)
	})
}

func orPlaceholder(val, placeholder string) string {
	if val == "" {
		return placeholder
	}
	return val
}

// isHTTPURL reports whether v parses as an absolute http(s) URL with a host,
// at least as strict as TrackClick's check before redirecting.
func isHTTPURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// GetCaptured returns every captured mail across tenants. Use for tests and
// platform-admin debugging only — tenant-scoped callers must use
// GetCapturedForTenant to avoid cross-tenant disclosure.
func (m *CaptureMailer) GetCaptured() []CapturedMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]CapturedMail, len(m.sent))
	copy(result, m.sent)
	return result
}

// GetCapturedForTenant returns only the mails captured for the given tenant.
func (m *CaptureMailer) GetCapturedForTenant(tenantID string) []CapturedMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]CapturedMail, 0, len(m.sent))
	for _, mail := range m.sent {
		if mail.TenantID == tenantID {
			result = append(result, mail)
		}
	}
	return result
}

// Clear empties the entire capture store. Platform-admin only.
func (m *CaptureMailer) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = nil
}

// ClearForTenant removes only the mails belonging to the given tenant.
func (m *CaptureMailer) ClearForTenant(tenantID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.sent[:0]
	for _, mail := range m.sent {
		if mail.TenantID != tenantID {
			kept = append(kept, mail)
		}
	}
	m.sent = kept
}

// TenantProvider looks up tenant config. Implemented by tenant.Store.
type TenantProvider interface {
	GetSMTPConfig(tenantID string) (host, port, user, password, from, fromName string, rateMS int, err error)
	GetTenantSlug(tenantID string) (string, error)
}

// --- Campaign Sender (background worker) ---

const maxAttachmentSize = 10 * 1024 * 1024 // 10 MB

type sendRequest struct {
	campaignID string
	tenantID   string
}

type CampaignSender struct {
	store          *Store
	mailer         Mailer
	tenantProvider TenantProvider
	s3Fetcher      S3Fetcher
	s3Bucket       string
	issuer         string
	rateMS         int
	queue          chan sendRequest
	syncMode       bool
	httpClient     *http.Client
	allowedHosts   map[string]bool // hosts exempt from SSRF checks (for testing)
	wg             sync.WaitGroup  // tracks the worker goroutine for graceful drain
	stopOnce       sync.Once       // guards Stop so the queue is closed at most once
}

func NewCampaignSender(store *Store, mailer Mailer, issuer string, rateMS int) *CampaignSender {
	return &CampaignSender{
		store:  store,
		mailer: mailer,
		issuer: issuer,
		rateMS: rateMS,
		queue:  make(chan sendRequest, 100),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// SetS3 configures the S3 fetcher and bucket for attachment downloads.
func (cs *CampaignSender) SetS3(fetcher S3Fetcher, bucket string) {
	cs.s3Fetcher = fetcher
	cs.s3Bucket = bucket
}

// AllowHost exempts a host from SSRF checks (for testing with httptest servers).
func (cs *CampaignSender) AllowHost(host string) {
	if cs.allowedHosts == nil {
		cs.allowedHosts = make(map[string]bool)
	}
	cs.allowedHosts[host] = true
}

// SetTenantProvider sets the tenant provider for per-tenant mailer selection and slug lookup.
func (cs *CampaignSender) SetTenantProvider(p TenantProvider) {
	cs.tenantProvider = p
}

// mailerForTenant returns a tenant-specific SMTPMailer if configured, otherwise the global mailer.
func (cs *CampaignSender) mailerForTenant(tenantID string) (Mailer, int) {
	if cs.tenantProvider != nil {
		host, port, user, pass, from, fromName, rateMS, err := cs.tenantProvider.GetSMTPConfig(tenantID)
		if err == nil && host != "" {
			return &SMTPMailer{Host: host, Port: port, User: user, Password: pass, From: from, FromName: fromName}, rateMS
		}
	}
	return cs.mailer, cs.rateMS
}

// tenantBaseURL returns the issuer URL with tenant path prefix if applicable.
func (cs *CampaignSender) tenantBaseURL(tenantID string) string {
	if cs.tenantProvider != nil {
		slug, err := cs.tenantProvider.GetTenantSlug(tenantID)
		if err == nil && slug != "" {
			return cs.issuer + "/t/" + slug
		}
	}
	return cs.issuer
}

func (cs *CampaignSender) Start() {
	cs.wg.Add(1)
	go func() {
		defer cs.wg.Done()
		for req := range cs.queue {
			cs.processCampaignSafely(req.campaignID, req.tenantID)
		}
	}()
}

// processCampaignSafely wraps processCampaign with panic recovery so a single
// bad campaign (e.g. a nil dereference in template/attachment handling) cannot
// kill the worker goroutine. If the goroutine died, the unbuffered drain of the
// queue would stop and Enqueue would eventually block forever once the buffer
// filled.
func (cs *CampaignSender) processCampaignSafely(campaignID, tenantID string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Campaign %s: recovered from panic: %v\n%s", campaignID, r, debug.Stack())
			// A panic mid-send would otherwise strand the campaign in
			// 'sending' forever — nothing repairs that status and re-enqueue
			// skips non-draft campaigns. Mark it failed so the state reflects
			// reality.
			if err := cs.store.ForTenant(tenantID).SetCampaignStatus(campaignID, "failed"); err != nil {
				log.Printf("Campaign %s: failed to mark failed after panic: %v", campaignID, err)
			}
		}
	}()
	cs.processCampaign(campaignID, tenantID)
}

// Stop closes the queue and waits for the worker to finish any in-flight and
// already-queued campaigns (graceful drain). Safe to call multiple times; a
// no-op in sync mode where there is no worker goroutine.
func (cs *CampaignSender) Stop() {
	if cs.syncMode {
		return
	}
	cs.stopOnce.Do(func() {
		close(cs.queue)
	})
	cs.wg.Wait()
}

// StartSync configures the sender to process campaigns synchronously inside
// Enqueue, which avoids goroutine leaks and timing issues in tests.
func (cs *CampaignSender) StartSync() {
	cs.syncMode = true
}

func (cs *CampaignSender) Enqueue(campaignID string, tenantID string) {
	if cs.syncMode {
		cs.processCampaign(campaignID, tenantID)
		return
	}
	cs.queue <- sendRequest{campaignID: campaignID, tenantID: tenantID}
}

// safeFilename strips everything except alphanumerics, dots, hyphens, and underscores.
var safeFilenameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// isPrivateIP returns true if the IP is loopback, private, or link-local.
func isPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

// newSSRFSafeDialContext returns a DialContext that rejects connections to private/internal IPs.
func newSSRFSafeDialContext(allowedHosts map[string]bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("blocked: invalid address %s", addr)
		}
		if allowedHosts != nil && allowedHosts[host] {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("blocked: DNS resolution failed for %s: %w", host, err)
		}
		for _, ip := range ips {
			if isPrivateIP(ip.IP) {
				return nil, fmt.Errorf("blocked: address %s resolves to internal IP %s", host, ip.IP)
			}
		}
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(host, port))
	}
}

// fetchAttachment downloads the PDF from the given URL and returns an Attachment.
func (cs *CampaignSender) fetchAttachment(rawURL string) (*Attachment, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid attachment URL: %w", err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, fmt.Errorf("attachment URL must use http or https scheme")
	}

	// Use a dedicated client with SSRF-safe transport for attachment fetches
	safeClient := &http.Client{
		Timeout: cs.httpClient.Timeout,
		Transport: &http.Transport{
			DialContext: newSSRFSafeDialContext(cs.allowedHosts),
		},
	}

	resp, err := safeClient.Get(rawURL)
	if err != nil {
		return nil, fmt.Errorf("download attachment: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download attachment: status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAttachmentSize+1))
	if err != nil {
		return nil, fmt.Errorf("read attachment: %w", err)
	}
	if len(data) > maxAttachmentSize {
		return nil, fmt.Errorf("attachment exceeds maximum size of %d bytes", maxAttachmentSize)
	}

	filename := safeFilenameRe.ReplaceAllString(path.Base(parsed.Path), "_")
	if filename == "" || filename == "." || filename == "/" {
		filename = "document.pdf"
	}

	return &Attachment{
		Filename:    filename,
		ContentType: "application/pdf",
		Data:        data,
	}, nil
}

func (cs *CampaignSender) processCampaign(campaignID string, tenantID string) {
	store := cs.store.ForTenant(tenantID)

	campaign, err := store.GetCampaignByID(campaignID)
	if err != nil {
		log.Printf("Campaign %s: failed to load: %v", campaignID, err)
		return
	}

	if campaign.Status != "draft" {
		log.Printf("Campaign %s: not in draft status, skipping", campaignID)
		return
	}

	// Resolve mail content: prefer snapshot (frozen), fall back to live Mail
	mail := campaign.MailSnapshot
	if mail == nil {
		mail = campaign.Mail
	}
	if mail == nil {
		log.Printf("Campaign %s: no mail content available", campaignID)
		store.SetCampaignStatus(campaignID, "failed")
		return
	}

	// Set status to sending
	if err := store.SetCampaignStatus(campaignID, "sending"); err != nil {
		log.Printf("Campaign %s: failed to set sending status: %v", campaignID, err)
		return
	}

	// Fetch S3 attachments
	var attachments []Attachment
	if len(mail.AttachmentIDs) > 0 && cs.s3Fetcher != nil {
		s3Atts, err := cs.fetchS3Attachments(store, mail.AttachmentIDs)
		if err != nil {
			log.Printf("Campaign %s: failed to fetch S3 attachments: %v", campaignID, err)
			store.SetCampaignStatus(campaignID, "failed")
			return
		}
		attachments = append(attachments, s3Atts...)
	}

	// Prepare recipients (deduplicate, skip unsubscribed)
	count, err := store.PrepareCampaignRecipients(campaignID)
	if err != nil {
		log.Printf("Campaign %s: failed to prepare recipients: %v", campaignID, err)
		store.SetCampaignStatus(campaignID, "failed")
		return
	}
	log.Printf("Campaign %s: prepared %d recipients", campaignID, count)

	// Get recipients
	recipients, err := store.GetCampaignRecipients(campaignID)
	if err != nil {
		log.Printf("Campaign %s: failed to get recipients: %v", campaignID, err)
		store.SetCampaignStatus(campaignID, "failed")
		return
	}

	mailer, rateMS := cs.mailerForTenant(tenantID)
	baseURL := cs.tenantBaseURL(tenantID)
	marketingBase := baseURL + "/marketing"
	authBase := baseURL + "/auth"

	allSuccess := true
	for _, r := range recipients {
		// Load the contact once: it supplies the unsubscribe token, invite token
		// and attributes. Without it the mail would carry a dead unsubscribe link,
		// so the recipient fails instead.
		contact, err := store.GetContactByID(r.ContactID)
		if err != nil {
			log.Printf("Campaign %s: contact %s lookup failed: %v", campaignID, r.ContactID, err)
			store.UpdateRecipientStatus(r.ID, "failed", "contact lookup failed")
			allSuccess = false
			continue
		}
		unsubscribeURL := fmt.Sprintf("%s/unsubscribe/%s", marketingBase, contact.UnsubscribeToken)
		trackingURL := fmt.Sprintf("%s/track/%s", marketingBase, r.ID)
		inviteURL := fmt.Sprintf("%s/activate/%s", authBase, cs.getInviteToken(store, contact))

		body := applyContactMailVars(mail.HTMLBody, mailVars{
			Name:             r.ContactName,
			Email:            r.ContactEmail,
			UnsubscribeURL:   unsubscribeURL,
			TrackingPixelURL: trackingURL,
			InviteURL:        inviteURL,
			Attrs:            contact.Attributes,
		})

		body = InjectTracking(body, marketingBase, r.ContactID, campaignID)

		// Append campaign-recipient tracking pixel (for opened_at stats)
		body += fmt.Sprintf(`<img src="%s" width="1" height="1" alt="" style="display:none">`, trackingURL)

		headers := map[string]string{
			"List-Unsubscribe": fmt.Sprintf("<%s>", unsubscribeURL),
		}

		subject := mail.Subject

		if err := SendMailForTenant(mailer, tenantID, r.ContactEmail, subject, body, headers, attachments); err != nil {
			log.Printf("Campaign %s: failed to send to %s: %v", campaignID, r.ContactEmail, err)
			store.UpdateRecipientStatus(r.ID, "failed", err.Error())
			allSuccess = false
		} else {
			store.UpdateRecipientStatus(r.ID, "sent", "")
		}

		// Rate limiting (use tenant-specific rate or global fallback)
		if rateMS > 0 {
			time.Sleep(time.Duration(rateMS) * time.Millisecond)
		}
	}

	if allSuccess {
		store.SetCampaignStatus(campaignID, "sent")
	} else {
		store.SetCampaignStatus(campaignID, "failed")
	}
	log.Printf("Campaign %s: sending complete", campaignID)
}

// fetchS3Attachments loads attachment metadata from the store, then fetches each
// object from S3. Enforces the same 10 MB total size limit as URL attachments.
func (cs *CampaignSender) fetchS3Attachments(store *Store, ids []string) ([]Attachment, error) {
	var totalSize int64
	var result []Attachment

	for _, id := range ids {
		att, err := store.GetAttachment(id)
		if err != nil {
			return nil, fmt.Errorf("attachment %s: %w", id, err)
		}
		// Defense-in-depth: reject rows whose key escapes the tenant namespace
		// (e.g. legacy rows created before prefix enforcement, or a tampered key).
		// att.TenantID == the store's tenant scope, guaranteed by GetAttachment's WHERE.
		if !strings.HasPrefix(att.S3Key, "tenants/"+att.TenantID+"/") {
			return nil, fmt.Errorf("attachment %s: s3 key outside tenant namespace", att.ID)
		}
		totalSize += att.SizeBytes
		if totalSize > maxAttachmentSize {
			return nil, fmt.Errorf("total attachment size exceeds %d bytes", maxAttachmentSize)
		}

		body, err := cs.s3Fetcher.GetObject(context.Background(), cs.s3Bucket, att.S3Key)
		if err != nil {
			return nil, fmt.Errorf("s3 get %s: %w", att.S3Key, err)
		}
		data, err := io.ReadAll(io.LimitReader(body, maxAttachmentSize+1))
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("read s3 object %s: %w", att.S3Key, err)
		}
		if int64(len(data)) > maxAttachmentSize {
			return nil, fmt.Errorf("attachment %s exceeds maximum size", att.Filename)
		}

		result = append(result, Attachment{
			Filename:    att.Filename,
			ContentType: att.ContentType,
			Data:        data,
		})
	}
	return result, nil
}

func (cs *CampaignSender) getInviteToken(store *Store, contact *Contact) string {
	if contact.InviteToken == nil {
		return ""
	}
	// A campaign mail must never carry an expired activation link — the activation
	// endpoint enforces expiry, so the link would be dead. Rotate on expiry rather
	// than omit (an empty token yields the broken URL ".../activate/"). Never fail
	// the send: on a rotate error, log and drop the token. Legacy rows with a nil
	// expiry fail open and keep their current token unchanged.
	if contact.InviteTokenExpiresAt != nil && contact.InviteTokenExpiresAt.Before(time.Now().UTC()) {
		newToken, err := store.RefreshInviteToken(contact.ID)
		if err != nil {
			log.Printf("Contact %s: failed to refresh expired invite token: %v", contact.ID, err)
			return ""
		}
		return newToken
	}
	return *contact.InviteToken
}
