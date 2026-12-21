package marketing

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
)

// Double opt-in for public lead capture (#465). A segment with a confirmation
// mail stores each submission as a pending row and mails a link; the contact
// joins the segment only when the link's page is POSTed.

const (
	// DefaultConfirmLocale is the language of the confirmation pages.
	DefaultConfirmLocale = "de"
	// LeadConfirmTTL bounds how long a confirmation link works.
	LeadConfirmTTL = 7 * 24 * time.Hour
	// LeadConfirmThrottle is the quiet time per address and tenant after a
	// confirmation mail: repeat submissions inside it change nothing.
	LeadConfirmThrottle = 10 * time.Minute
	// ConsentDoubleOptIn is the consent_source of a confirmed lead.
	ConsentDoubleOptIn = "lead_capture_double_opt_in"
	// confirmURLPlaceholder must appear in a confirmation mail's HTML body.
	confirmURLPlaceholder = "{{.ConfirmURL}}"
	// maxConfirmPageURL bounds a segment's confirm_page_url.
	maxConfirmPageURL = 2048
	// maxPublicConfirmBody bounds the JSON body of the public confirm endpoint.
	maxPublicConfirmBody = 4096
)

// ConfirmSettings are a segment's double-opt-in settings. PageURL, if set,
// names the tenant's own confirmation page: the mail links there with the
// token in the fragment, and the page confirms via PublicConfirmLead (#467).
type ConfirmSettings struct {
	MailSlug, Locale, PageURL string
}

// ConfirmSettings returns the segment's double-opt-in settings.
func (s *Segment) ConfirmSettings() ConfirmSettings {
	return ConfirmSettings{MailSlug: s.ConfirmMailSlug, Locale: s.ConfirmLocale, PageURL: s.ConfirmPageURL}
}

// LeadConfirmationsSchema creates the pending-confirmation table. It stores
// the SHA-256 of the token, never the token. Rows go with their segment.
const LeadConfirmationsSchema = `
CREATE TABLE IF NOT EXISTS lead_confirmations (
	id TEXT PRIMARY KEY,
	tenant_id TEXT NOT NULL,
	segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
	email TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	attributes TEXT NOT NULL DEFAULT '{}',
	token_hash TEXT NOT NULL UNIQUE,
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	last_mail_at DATETIME NOT NULL,
	UNIQUE(tenant_id, segment_id, email)
);
CREATE INDEX IF NOT EXISTS idx_lead_confirmations_expires ON lead_confirmations(expires_at);
`

var (
	// ErrInvalidConfirmConfig marks segment double-opt-in settings that fail validation.
	ErrInvalidConfirmConfig = errors.New("invalid double opt-in settings")
	// ErrLeadConfirmationNotFound covers unknown, used, expired and foreign tokens alike.
	ErrLeadConfirmationNotFound = errors.New("lead confirmation not found")
)

// confirmTokenRe is the shape of a token: 32 random bytes, base64url, no padding.
var confirmTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func hashConfirmToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newConfirmToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidateSegmentConfirm checks double-opt-in settings: the locale is de or en;
// a non-empty slug names a mail of this tenant whose HTML body carries
// {{.ConfirmURL}}; a page URL is a plain https URL and needs a mail slug.
func (s *Store) ValidateSegmentConfirm(c ConfirmSettings) error {
	if c.Locale != "de" && c.Locale != "en" {
		return fmt.Errorf("%w: confirm_locale must be de or en", ErrInvalidConfirmConfig)
	}
	if c.PageURL != "" {
		if err := validateConfirmPageURL(c.PageURL); err != nil {
			return err
		}
		if c.MailSlug == "" {
			return fmt.Errorf("%w: confirm_page_url needs confirm_mail_slug", ErrInvalidConfirmConfig)
		}
	}
	if c.MailSlug == "" {
		return nil
	}
	mail, err := s.GetMailBySlug(c.MailSlug)
	if err != nil {
		return fmt.Errorf("%w: confirm_mail_slug %q names no mail", ErrInvalidConfirmConfig, c.MailSlug)
	}
	if !strings.Contains(mail.HTMLBody, confirmURLPlaceholder) {
		return fmt.Errorf("%w: mail %q lacks %s in its html_body", ErrInvalidConfirmConfig, c.MailSlug, confirmURLPlaceholder)
	}
	return nil
}

// validateConfirmPageURL accepts an absolute https URL with a host and an
// optional query: printable ASCII only, without characters that could break
// out of an HTML attribute, no userinfo, no fragment (the token goes there).
func validateConfirmPageURL(raw string) error {
	bad := func(why string) error {
		return fmt.Errorf("%w: confirm_page_url %s", ErrInvalidConfirmConfig, why)
	}
	if len(raw) > maxConfirmPageURL {
		return bad(fmt.Sprintf("exceeds %d characters", maxConfirmPageURL))
	}
	for _, r := range raw {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune("\"'<>\\`{}|^#", r) {
			return bad(fmt.Sprintf("contains %q; use punycode for international hosts, and no fragment", r))
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Opaque != "" {
		return bad("must be an absolute https URL")
	}
	if u.User != nil {
		return bad("must not carry user info")
	}
	return nil
}

// SetSegmentConfirm stores the double-opt-in settings after validating them.
func (s *Store) SetSegmentConfirm(segmentID string, c ConfirmSettings) error {
	if err := s.ValidateSegmentConfirm(c); err != nil {
		return err
	}
	res, err := s.db.Exec(
		"UPDATE segments SET confirm_mail_slug = ?, confirm_locale = ?, confirm_page_url = ? WHERE id = ? AND tenant_id = ?",
		c.MailSlug, c.Locale, c.PageURL, segmentID, s.tenantID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSegmentNotFound
	}
	return nil
}

// SegmentsUsingConfirmMail returns the names of segments that send the mail
// with this slug as their confirmation mail.
func (s *Store) SegmentsUsingConfirmMail(slug string) ([]string, error) {
	rows, err := s.db.Query(
		"SELECT name FROM segments WHERE tenant_id = ? AND confirm_mail_slug = ? ORDER BY name", s.tenantID, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// UpsertLeadConfirmation stores a pending confirmation with a fresh token and
// returns the token. Within LeadConfirmThrottle of the last confirmation mail
// to this address in this tenant (any segment, any letter case) it changes
// nothing and returns "", so nobody can rotate away a pending link or bomb an
// address. One statement, so concurrent submits cannot both pass the check.
func (s *Store) UpsertLeadConfirmation(segmentID, email, name string, attrs map[string]string, now time.Time) (string, error) {
	_, rawAttrs, err := encodeContactAttributes(attrs)
	if err != nil {
		return "", err
	}
	token, err := newConfirmToken()
	if err != nil {
		return "", err
	}
	res, err := s.db.Exec(
		`INSERT INTO lead_confirmations (id, tenant_id, segment_id, email, name, attributes, token_hash, created_at, expires_at, last_mail_at)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		 WHERE NOT EXISTS (SELECT 1 FROM lead_confirmations WHERE tenant_id = ? AND lower(email) = lower(?) AND last_mail_at > ?)
		 ON CONFLICT(tenant_id, segment_id, email) DO UPDATE SET
		   name = excluded.name, attributes = excluded.attributes, token_hash = excluded.token_hash,
		   created_at = excluded.created_at, expires_at = excluded.expires_at, last_mail_at = excluded.last_mail_at`,
		uuid.NewString(), s.tenantID, segmentID, email, name, rawAttrs, hashConfirmToken(token), now, now.Add(LeadConfirmTTL), now,
		s.tenantID, email, now.Add(-LeadConfirmThrottle),
	)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	return token, nil
}

// leadStatus reports whether any contact with this address, in any letter
// case, unsubscribed, and whether one is in the segment.
func (s *Store) leadStatus(email, segmentID string) (unsubscribed, member bool, err error) {
	var unsub, in sql.NullInt64
	err = s.db.QueryRow(
		`SELECT MAX(c.unsubscribed),
		        MAX(EXISTS(SELECT 1 FROM contact_segments cs WHERE cs.contact_id = c.id AND cs.segment_id = ?))
		 FROM contacts c WHERE c.tenant_id = ? AND lower(c.email) = lower(?)`,
		segmentID, s.tenantID, email,
	).Scan(&unsub, &in)
	return unsub.Int64 != 0, in.Int64 != 0, err
}

// PendingLead is a pending confirmation as the confirm page shows it.
type PendingLead struct {
	Email  string
	Locale string
}

// PendingLeadConfirmation looks up an unexpired token of this tenant without
// changing anything.
func (s *Store) PendingLeadConfirmation(token string, now time.Time) (*PendingLead, error) {
	p := &PendingLead{}
	err := s.db.QueryRow(
		`SELECT lc.email, sg.confirm_locale FROM lead_confirmations lc
		 JOIN segments sg ON sg.id = lc.segment_id
		 WHERE lc.token_hash = ? AND lc.tenant_id = ? AND lc.expires_at > ?`,
		hashConfirmToken(token), s.tenantID, now,
	).Scan(&p.Email, &p.Locale)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrLeadConfirmationNotFound
	}
	return p, err
}

// ConfirmedLead is the outcome of ConfirmLead.
type ConfirmedLead struct {
	ContactID    string
	Email        string
	SegmentName  string
	Locale       string
	Unsubscribed bool // the contact opted out meanwhile; nothing was added
}

// ConfirmLead redeems a token in one transaction. It deletes the pending row
// first and goes on only if that deleted it, so concurrent POSTs confirm once.
// It creates the contact (consent_at = now) or reuses an existing one
// unchanged, and adds it to the segment unless it unsubscribed.
func (s *Store) ConfirmLead(token string, now time.Time) (*ConfirmedLead, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var segmentID, email, name, rawAttrs string
	err = tx.QueryRow(
		`DELETE FROM lead_confirmations WHERE token_hash = ? AND tenant_id = ? AND expires_at > ?
		 RETURNING segment_id, email, name, attributes`,
		hashConfirmToken(token), s.tenantID, now,
	).Scan(&segmentID, &email, &name, &rawAttrs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrLeadConfirmationNotFound
	}
	if err != nil {
		return nil, err
	}

	out := &ConfirmedLead{Email: email}
	if err := tx.QueryRow("SELECT name, confirm_locale FROM segments WHERE id = ? AND tenant_id = ?",
		segmentID, s.tenantID).Scan(&out.SegmentName, &out.Locale); err != nil {
		return nil, err
	}

	// Match the address in any letter case: prefer the exact spelling, and
	// treat it as unsubscribed if any variant is.
	var unsub int
	err = tx.QueryRow(
		`SELECT id, (SELECT MAX(unsubscribed) FROM contacts WHERE tenant_id = ?1 AND lower(email) = lower(?2))
		 FROM contacts WHERE tenant_id = ?1 AND lower(email) = lower(?2)
		 ORDER BY email = ?2 DESC LIMIT 1`,
		s.tenantID, email).Scan(&out.ContactID, &unsub)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c, err := insertContact(tx, s.tenantID, email, name, ConsentDoubleOptIn, decodeContactAttributes(rawAttrs, ""), now)
		if err != nil {
			return nil, err
		}
		out.ContactID = c.ID
	case err != nil:
		return nil, err
	case unsub != 0:
		out.Unsubscribed = true
		return out, tx.Commit()
	}

	if _, err := tx.Exec("INSERT OR IGNORE INTO contact_segments (contact_id, segment_id, tenant_id) VALUES (?, ?, ?)",
		out.ContactID, segmentID, s.tenantID); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// DeleteExpiredLeadConfirmations removes expired pending rows of all tenants.
func (s *Store) DeleteExpiredLeadConfirmations(now time.Time) (int64, error) {
	res, err := s.db.Exec("DELETE FROM lead_confirmations WHERE expires_at <= ?", now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// --- Handler side ---

// async runs fn after the response.
func (h *Handler) async(fn func()) {
	switch {
	case h.runAsync != nil:
		h.runAsync(fn)
	case h.flowExecutor != nil:
		h.flowExecutor.Go(fn)
	default:
		go fn()
	}
}

// requestConfirmation handles a valid submission to a double-opt-in segment,
// after the response: the caller answers 200 {"status":"ok"} at once, so
// neither body nor timing reveals the outcome. Members and unsubscribed
// contacts (any letter case) get nothing; throttled addresses get nothing;
// everyone else gets a pending row and one mail.
func (h *Handler) requestConfirmation(store *Store, tenantID string, seg *Segment, email, name string, attrs map[string]string) {
	unsubscribed, member, err := store.leadStatus(email, seg.ID)
	if err != nil {
		log.Printf("lead capture: tenant %s: look up contact: %v", tenantID, err)
		return
	}
	if unsubscribed {
		h.audit(tenantID, email, audit.ActionLeadCaptureSkipped, seg.Name)
		return
	}
	if member {
		return
	}
	// Checked before the pending row: a suppressed address leaves no data and
	// no throttle stamp, so it gets mail at once when removed from the list.
	if h.flowExecutor != nil && h.flowExecutor.suppressed(tenantID, email) {
		return
	}

	token, err := store.UpsertLeadConfirmation(seg.ID, email, name, attrs, time.Now().UTC())
	if err != nil {
		log.Printf("lead capture: tenant %s: store pending confirmation: %v", tenantID, err)
		return
	}
	if token == "" {
		return // throttled
	}
	// Actor "public": the address stays out of the audit log until confirmed,
	// so nothing outlives a pending row that expires.
	h.audit(tenantID, "public", audit.ActionLeadCapturePending, seg.Name)
	if h.flowExecutor == nil {
		log.Printf("lead capture: tenant %s: no mail executor; confirmation mail not sent", tenantID)
		return
	}
	h.flowExecutor.SendLeadConfirmation(tenantID, seg, email, name, attrs, token)
}

func (h *Handler) audit(tenantID, actor string, action audit.Action, target string) {
	if h.AuditLog == nil {
		return
	}
	h.AuditLog.Record(audit.Entry{TenantID: tenantID, Actor: actor, Action: action, Target: target, Result: audit.ResultSuccess})
}

// confirmText holds the page strings of one locale. User-facing text changes
// need a maintainer's review.
type confirmText struct {
	FormHeading, FormBody, Button string
	DoneHeading, DoneBody         string
	NoChangeHeading, NoChangeBody string
}

var confirmTexts = map[string]confirmText{
	"de": {
		FormHeading: "Anmeldung bestätigen", FormBody: "Bitte bestätige, dass %s unsere E-Mails erhalten soll.", Button: "Bestätigen",
		DoneHeading: "Bestätigt", DoneBody: "Danke! Du bekommst jetzt unsere E-Mails.",
		NoChangeHeading: "Keine Änderung", NoChangeBody: "Du hast unsere E-Mails abbestellt. Dabei bleibt es.",
	},
	"en": {
		FormHeading: "Confirm your subscription", FormBody: "Please confirm that %s should receive our emails.", Button: "Confirm",
		DoneHeading: "Confirmed", DoneBody: "Thank you! You will now receive our emails.",
		NoChangeHeading: "No change", NoChangeBody: "You unsubscribed from our emails. That stays as it is.",
	},
}

func textFor(locale string) confirmText {
	if t, ok := confirmTexts[locale]; ok {
		return t
	}
	return confirmTexts[DefaultConfirmLocale]
}

// renderInvalidConfirm answers unknown, used, expired and foreign tokens. The
// segment, and so the locale, is unknown here: the page speaks both languages.
func renderInvalidConfirm(w http.ResponseWriter, r *http.Request) {
	iam.RenderLocalizedMessage(w, r, http.StatusNotFound, "de",
		"Link ungültig · Invalid link",
		"Der Link ist ungültig oder abgelaufen. · This link is invalid or has expired.")
}

// ConfirmLead serves /confirm/{token}. GET shows a confirm button and changes
// nothing, because mail scanners open links. POST redeems the token. The token
// is the only authorization; it must not leak through Referer or caches.
func (h *Handler) ConfirmLead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		iam.WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")

	token := strings.TrimPrefix(r.URL.Path, "/confirm/")
	if !confirmTokenRe.MatchString(token) {
		renderInvalidConfirm(w, r)
		return
	}
	store := h.tenantStore(r)
	now := time.Now().UTC()

	if r.Method == http.MethodGet {
		p, err := store.PendingLeadConfirmation(token, now)
		if err != nil {
			if !errors.Is(err, ErrLeadConfirmationNotFound) {
				log.Printf("lead confirm: tenant %s: look up: %v", store.TenantID(), err)
			}
			renderInvalidConfirm(w, r)
			return
		}
		t := textFor(p.Locale)
		iam.RenderConfirmForm(w, r, iam.ConfirmForm{
			Lang: p.Locale, Heading: t.FormHeading, Body: fmt.Sprintf(t.FormBody, p.Email), Button: t.Button,
		})
		return
	}

	res, err := h.redeemLead(store, token)
	if err != nil {
		if !errors.Is(err, ErrLeadConfirmationNotFound) {
			iam.RenderLocalizedMessage(w, r, http.StatusInternalServerError, "de",
				"Fehler · Error", "Bitte versuche es später erneut. · Please try again later.")
			return
		}
		renderInvalidConfirm(w, r)
		return
	}
	t := textFor(res.Locale)
	if res.Unsubscribed {
		iam.RenderLocalizedMessage(w, r, http.StatusOK, res.Locale, t.NoChangeHeading, t.NoChangeBody)
		return
	}
	iam.RenderLocalizedMessage(w, r, http.StatusOK, res.Locale, t.DoneHeading, t.DoneBody)
}

// redeemLead confirms a token and runs what follows: the flow trigger and the
// audit entry. Hosted page and public endpoint share it, so a token redeems
// once across both. Errors other than ErrLeadConfirmationNotFound are logged.
func (h *Handler) redeemLead(store *Store, token string) (*ConfirmedLead, error) {
	tenantID := store.TenantID()
	res, err := store.ConfirmLead(token, time.Now().UTC())
	if err != nil {
		if !errors.Is(err, ErrLeadConfirmationNotFound) {
			log.Printf("lead confirm: tenant %s: confirm: %v", tenantID, err)
		}
		return nil, err
	}
	if res.Unsubscribed {
		h.audit(tenantID, res.Email, audit.ActionLeadCaptureSkipped, res.SegmentName)
		return res, nil
	}
	if h.flowTrigger != nil {
		h.flowTrigger.TriggerSegmentAdded(tenantID, res.ContactID, res.SegmentName, "")
	}
	h.audit(tenantID, res.Email, audit.ActionLeadCaptureConfirmed, res.SegmentName)
	return res, nil
}

// PublicConfirmLead serves POST /public/confirm for a tenant's own
// confirmation page: body {"token": "..."}. Every failure, malformed input
// included, gives the same 404, so the endpoint tells nothing beyond
// confirmed, unsubscribed or not found.
func (h *Handler) PublicConfirmLead(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		iam.WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	// Read the whole body: a decoder stops after the first JSON value and
	// would let trailing bytes past the limit.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPublicConfirmBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		iam.WriteError(w, http.StatusRequestEntityTooLarge, "invalid_request", "request body too large")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err != nil || json.Unmarshal(raw, &req) != nil || !confirmTokenRe.MatchString(req.Token) {
		writeConfirmNotFound(w)
		return
	}
	res, err := h.redeemLead(h.tenantStore(r), req.Token)
	switch {
	case errors.Is(err, ErrLeadConfirmationNotFound):
		writeConfirmNotFound(w)
	case err != nil:
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "confirmation failed")
	case res.Unsubscribed:
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "unsubscribed"})
	default:
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "confirmed"})
	}
}

func writeConfirmNotFound(w http.ResponseWriter) {
	iam.WriteError(w, http.StatusNotFound, "not_found", "invalid or expired token")
}
