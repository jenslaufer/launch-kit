package marketing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// publicLinkRe finds what a browser or mail client may turn into a link: an
// http(s) scheme or a scheme-relative "//" or "\\" at the start, "://", "www."
// or a domain ("evil.example", "пример.рф", "evil.ｃｏｍ": letters of any script
// around a dot) anywhere. Control and invisible characters are rejected
// separately, because browsers drop tab, CR and LF inside URLs ("h\tttps://"
// would pass any pattern).
var publicLinkRe = regexp.MustCompile(`(?i)^ *(https?:|//|\\\\)|://|www\.|[\p{L}\p{N}-]\.\p{L}{2,}`)

// dotLookalikes are full stops that browsers map to "." when they read a host
// (UTS 46), e.g. "evil．com".
var dotLookalikes = strings.NewReplacer("\uFF0E", ".", "\u3002", ".", "\uFF61", ".", "\u2024", ".", "\uFE52", ".", "\uFE12", ".")

// linkView is the text publicLinkRe checks: dot look-alikes become ".", and
// combining marks, joiners and direction marks are dropped. Browsers ignore
// those inside a host, so "evil\u0301.com" and "evil\u200D.com" read as
// evil.com, and a mark must not split a letter from the dot. A digit with a
// built-in full stop ("⒈" U+2488–249B, "🄀" U+1F100) reads as "1." in a host,
// so it becomes "0.": the digit keeps "⒛com" at the start of the text a domain.
func linkView(v string) string {
	var b strings.Builder
	for _, r := range dotLookalikes.Replace(v) {
		switch {
		case unicode.Is(unicode.M, r) || harmlessFormatRune(r):
		case r >= 0x2488 && r <= 0x249B || r == 0x1F100:
			b.WriteString("0.")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// harmlessFormatRune reports format characters real text needs: ZWNJ and ZWJ
// (Persian names, emoji sequences), LRM and RLM (RTL keyboards). Tag characters
// stay rejected: outside a flag they spell invisible ASCII a mail assistant reads.
func harmlessFormatRune(r rune) bool {
	return r >= 0x200C && r <= 0x200F
}

// validatePublicAttributes applies the shared attribute limits plus the public
// rule: no value may carry a link. The endpoint is unauthenticated; a link value
// would let anyone put a URL into mail the tenant sends, and an http(s) one into
// an href the click tracker signs. Templates build links from IDs instead, e.g.
// href="https://example.com/r/{{.Attr.result_id}}".
func validatePublicAttributes(attrs map[string]string) error {
	if err := ValidateContactAttributes(attrs); err != nil {
		return err
	}
	for k, v := range attrs {
		if err := validatePublicText(fmt.Sprintf("value of %q", k), v); err != nil {
			return err
		}
	}
	return nil
}

// invisibleRune reports control, format and line/paragraph separator runes
// other than the harmless ones: C0/C1 controls, soft hyphen, zero-width space,
// word joiner, BOM and bidi embeddings, overrides and isolates. They hide a
// domain ("evil\u00AD.com" displays as evil.com) or reorder the mail text
// around the value (U+202E).
func invisibleRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) && !harmlessFormatRune(r)
}

// validatePublicText rejects control characters and anything that looks like a
// link in a public field that can end up in a mail body.
func validatePublicText(field, v string) error {
	if strings.IndexFunc(v, invisibleRune) >= 0 {
		return fmt.Errorf("%w: %s contains control characters", ErrInvalidAttributes, field)
	}
	if publicLinkRe.MatchString(linkView(v)) {
		return fmt.Errorf("%w: %s looks like a link; build links in the mail template", ErrInvalidAttributes, field)
	}
	return nil
}

// decodePublicAttributes parses the optional attributes object. A missing or
// null field yields nil; anything but a flat object of strings is an error the
// caller can show as is.
func decodePublicAttributes(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var attrs map[string]string
	if err := json.Unmarshal(raw, &attrs); err != nil {
		return nil, fmt.Errorf("%w: attributes must be a flat object of string values", ErrInvalidAttributes)
	}
	return attrs, nil
}

type Handler struct {
	store            *Store
	iamStore         *iam.Store
	registry         *iam.TokenRegistry
	sender           *CampaignSender
	flowExecutor     *FlowExecutor
	flowTrigger      *FlowTriggerHandler
	captureMailer    *CaptureMailer
	LeadCap          *LeadCaptureCap
	PlatformTenantID string
	AuditLog         *audit.Log
	// ClientIP names the client of a request for the lead-capture cap's
	// per-IP share; main wires the rate limiter's proxy-aware lookup. nil
	// uses RemoteAddr.
	ClientIP func(*http.Request) string
	// runAsync runs work after the response; nil uses the flow executor.
	// Tests replace it to hold the work back.
	runAsync func(func())
}

func NewHandler(store *Store, iamStore *iam.Store, registry *iam.TokenRegistry) *Handler {
	return &Handler{store: store, iamStore: iamStore, registry: registry}
}

func (h *Handler) SetSender(sender *CampaignSender) {
	h.sender = sender
}

func (h *Handler) SetFlowExecutor(executor *FlowExecutor) {
	h.flowExecutor = executor
}

func (h *Handler) SetFlowTrigger(trigger *FlowTriggerHandler) {
	h.flowTrigger = trigger
}

// tenantStore returns a marketing store scoped to the request's tenant.
func (h *Handler) tenantStore(r *http.Request) *Store {
	return h.store.ForTenant(tenantctx.FromContext(r.Context()))
}

func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	_, ok := iam.CheckAdmin(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	return ok
}

// adminResourcePath runs the admin guard shared by the *ByID handlers and, on
// success, strips prefix from the request path — returning the remaining route
// segment (an id, or an id plus sub-path the caller splits further). It returns
// ok=false, with an error response already written, when the caller is not an
// authorized admin.
func (h *Handler) adminResourcePath(w http.ResponseWriter, r *http.Request, prefix string) (string, bool) {
	if !h.requireAdmin(w, r) {
		return "", false
	}
	return strings.TrimPrefix(r.URL.Path, prefix), true
}

// --- Admin Contact Handlers ---

func (h *Handler) AdminContacts(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		contacts, err := store.ListContactsWithSegments()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list contacts")
			return
		}
		iam.WriteList(w, contacts)

	case http.MethodPost:
		var req struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if len(req.Email) > 254 || !iam.EmailRegex.MatchString(req.Email) {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid email format")
			return
		}
		contact, err := store.CreateContact(req.Email, req.Name, "api")
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "email already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create contact")
			return
		}
		// Return invite_token in the creation response so the caller can build an
		// activation link.  The field is suppressed (json:"-") on the Contact type
		// itself to keep it out of list/detail responses.
		var inviteToken string
		if contact.InviteToken != nil {
			inviteToken = *contact.InviteToken
		}
		iam.WriteJSON(w, http.StatusCreated, map[string]any{
			"id":             contact.ID,
			"email":          contact.Email,
			"name":           contact.Name,
			"unsubscribed":   contact.Unsubscribed,
			"invite_token":   inviteToken,
			"consent_source": contact.ConsentSource,
			"consent_at":     contact.ConsentAt,
			"created_at":     contact.CreatedAt,
		})

	default:
		iam.MethodNotAllowed(w)
	}
}

// PublicLeadCapture handles POST /public/lead-capture — the only unauthenticated
// write surface for marketing. Used by static lead-magnet pages (e.g. a PDF
// download form) to add a visitor as a contact, place them on a segment, and
// fire any `segment.added` flow trigger (which sends the magnet immediately
// if the first flow step is `send:`).
//
// Guardrails: honeypot field, email validation, segment length cap, unknown
// segment returns a uniform 200 (no enumeration oracle), unsubscribed contacts
// are not re-segmented, idempotent on repeat.
// CORS is wildcard-allowed since this is intentionally cross-origin and takes
// no credentials. Rate-limited externally via main.go's rateLimiter.
func (h *Handler) PublicLeadCapture(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		iam.WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	var req struct {
		Email      string          `json:"email"`
		Name       string          `json:"name"`
		Segment    string          `json:"segment"`
		HP         string          `json:"hp"`
		Attributes json.RawMessage `json:"attributes"`
	}
	if !iam.DecodeJSON(w, r, &req) {
		return
	}

	// Honeypot: real users leave hidden fields blank. Bots fill everything.
	// Return 200 so the bot thinks it succeeded — no signal that we noticed.
	if req.HP != "" {
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if len(req.Email) > 254 || !iam.EmailRegex.MatchString(req.Email) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid email")
		return
	}
	if req.Segment == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "segment required")
		return
	}
	// Cap the segment length before it reaches the DB lookup (mirrors the email
	// cap). A length reject reveals nothing about which segments exist.
	if len(req.Segment) > 100 {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid segment")
		return
	}
	if len(req.Name) > 200 {
		req.Name = req.Name[:200]
	}
	// Validate the name and optional attributes before any store write so an
	// invalid shape is rejected uniformly with 400 and nothing is persisted. The
	// name lands in flow mail bodies, where clients autolink domains (#431).
	err := validatePublicText("name", req.Name)
	var attrs map[string]string
	if err == nil {
		attrs, err = decodePublicAttributes(req.Attributes)
	}
	if err == nil {
		err = validatePublicAttributes(attrs)
	}
	if err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	store := h.tenantStore(r)
	tenantID := tenantctx.FromContext(r.Context())

	seg, err := store.GetSegmentByName(req.Segment)
	// Only submissions to a real segment spend the cap, so bogus segment names
	// cannot use up a tenant's budget. Unknown segments are still refused once
	// the tenant or this IP is over, so a 429 cannot tell known from unknown
	// segments.
	if ok, first := h.LeadCap.Check(tenantID, h.clientIP(r), err == nil); !ok {
		if first {
			log.Printf("lead capture: tenant %s reached its hourly cap; refusing submissions until the window ends", tenantID)
			if h.AuditLog != nil {
				h.AuditLog.Record(audit.Entry{
					TenantID: tenantID,
					Actor:    "public",
					Action:   audit.ActionLeadCaptureCapped,
					Result:   audit.ResultFailure,
					Detail:   h.LeadCap.String(),
				})
			}
		}
		iam.WriteError(w, http.StatusTooManyRequests, "too_many_requests", "too many submissions, try again later")
		return
	}

	if err != nil {
		// Unknown segment: respond identically to success (200 {"status":"ok"}) and
		// create no contact, so this endpoint can't be used to enumerate segment
		// names. Record an audit entry (mirrors the unsubscribed-skip path) so
		// operators can still debug a typo'd form server-side.
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantID,
				Actor:    req.Email,
				Action:   audit.ActionLeadCaptureSkipped,
				Target:   req.Segment,
				Result:   audit.ResultSuccess,
			})
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if seg.ConfirmMailSlug != "" {
		email, name := req.Email, req.Name
		h.async(func() { h.requestConfirmation(store, tenantID, seg, email, name, attrs) })
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	// A member already got the segment's flow. Starting it again on every
	// submit would let anyone mail one address over and over (#431). An
	// address unsubscribed in any letter case gets nothing either, with the
	// same response as a capture.
	if unsubscribed, member, err := store.leadStatus(req.Email, seg.ID); err != nil {
		log.Printf("lead capture: tenant %s: look up membership: %v", tenantID, err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create contact")
		return
	} else if unsubscribed || member {
		if unsubscribed {
			h.audit(tenantID, req.Email, audit.ActionLeadCaptureSkipped, req.Segment)
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	// Attributes are written only with a contact this request creates, in the
	// same insert. This endpoint is unauthenticated, so an existing contact's
	// attributes never change here. The autoresponder triggered below sees the
	// contact's stored attributes: this request's only when it created the contact.
	contact, err := store.leadContact(req.Email)
	if errors.Is(err, sql.ErrNoRows) {
		contact, err = store.CreateContactWithAttributes(req.Email, req.Name, "lead_capture", attrs)
		if err != nil {
			// Race: a concurrent submit may have just created it.
			c2, e2 := store.leadContact(req.Email)
			if e2 != nil {
				log.Printf("lead capture: tenant %s: create contact: %v; re-read: %v", tenantID, err, e2)
				iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create contact")
				return
			}
			contact, err = c2, nil
		}
	}
	if err != nil {
		log.Printf("lead capture: tenant %s: look up contact: %v", tenantID, err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create contact")
		return
	}

	// Honor the unsubscribe contract: never re-segment a contact who opted out.
	if contact.Unsubscribed {
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantID,
				Actor:    req.Email,
				Action:   audit.ActionLeadCaptureSkipped,
				Target:   req.Segment,
				Result:   audit.ResultSuccess,
			})
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if err := store.AddContactToSegment(contact.ID, seg.ID); err != nil {
		log.Printf("lead capture: tenant %s: assign segment: %v", tenantID, err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to assign segment")
		return
	}

	if h.flowTrigger != nil {
		h.flowTrigger.TriggerSegmentAdded(tenantID, contact.ID, seg.Name, "")
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantID,
			Actor:    req.Email,
			Action:   audit.ActionLeadCapture,
			Target:   req.Segment,
			Result:   audit.ResultSuccess,
		})
	}

	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) AdminContactByID(w http.ResponseWriter, r *http.Request) {
	id, ok := h.adminResourcePath(w, r, "/admin/contacts/")
	if !ok {
		return
	}
	if id == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "contact id required")
		return
	}
	if !iam.ValidUUID(id) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid contact id format")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		contact, err := store.GetContactByID(id)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "contact not found")
			return
		}
		segs, _ := store.GetContactSegments(id)
		contact.Segments = segs
		iam.WriteJSON(w, http.StatusOK, contact)

	case http.MethodPut:
		var req struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		contact, err := store.UpdateContact(id, req.Name, req.Email)
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "email already exists")
				return
			}
			iam.WriteError(w, http.StatusNotFound, "not_found", "contact not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, contact)

	case http.MethodDelete:
		if err := store.DeleteContact(id); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "contact not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminImportContacts(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}

	// Accept both wrapped {"contacts":[...], "segment_ids":[...]} and bare JSON array.
	r.Body = http.MaxBytesReader(w, r.Body, iam.MaxBodySize)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "failed to read body")
		return
	}

	var contacts []ContactImport
	var segmentIDs []string
	var triggerFlows bool

	var wrapper struct {
		Contacts   []ContactImport `json:"contacts"`
		SegmentIDs []string        `json:"segment_ids"`
		// TriggerFlows opts a bulk import into firing segment_added flows.
		// Default false: import normally assigns segments silently (a 50k-row
		// import must not auto-blast). Set true for deliberate autoresponder
		// enrolment (e.g. the scraper filing leads on an autoresponded segment).
		TriggerFlows bool `json:"trigger_flows"`
	}
	if err := json.Unmarshal(body, &wrapper); err == nil && wrapper.Contacts != nil {
		contacts = wrapper.Contacts
		segmentIDs = wrapper.SegmentIDs
		triggerFlows = wrapper.TriggerFlows
	} else if err := json.Unmarshal(body, &contacts); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	store := h.tenantStore(r)
	imported, skipped, err := store.ImportContacts(contacts)
	if err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "import failed")
		return
	}

	// Assign contacts to segments (wrapper-level + per-contact, deduplicated)
	for _, ci := range contacts {
		allSegIDs := make(map[string]struct{}, len(segmentIDs)+len(ci.Segments))
		for _, id := range segmentIDs {
			allSegIDs[id] = struct{}{}
		}
		for _, id := range ci.Segments {
			allSegIDs[id] = struct{}{}
		}
		if len(allSegIDs) == 0 {
			continue
		}
		contact, err := store.GetContactByEmail(ci.Email)
		if err != nil {
			continue
		}
		for segID := range allSegIDs {
			seg, err := store.GetSegmentByID(segID)
			if err != nil || seg == nil {
				continue
			}
			store.AddContactToSegment(contact.ID, seg.ID)
			if triggerFlows && h.flowTrigger != nil {
				h.flowTrigger.TriggerSegmentAdded(tenantctx.FromContext(r.Context()), contact.ID, seg.Name, "")
			}
		}
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantctx.FromContext(r.Context()),
			Action:   audit.ActionContactImport,
			Result:   audit.ResultSuccess,
			Detail:   fmt.Sprintf("imported=%d skipped=%d", imported, skipped),
		})
	}

	iam.WriteJSON(w, http.StatusCreated, map[string]int{
		"imported": imported,
		"skipped":  skipped,
	})
}

// --- Admin Segment Handlers ---

func (h *Handler) AdminSegments(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		segments, err := store.ListSegments()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list segments")
			return
		}
		iam.WriteList(w, segments)

	case http.MethodPost:
		var req struct {
			Name            string  `json:"name"`
			Description     string  `json:"description"`
			ConfirmMailSlug string  `json:"confirm_mail_slug"`
			ConfirmLocale   *string `json:"confirm_locale"`
			ConfirmPageURL  string  `json:"confirm_page_url"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.Name == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "name required")
			return
		}
		confirm := ConfirmSettings{MailSlug: req.ConfirmMailSlug, Locale: keep(req.ConfirmLocale, DefaultConfirmLocale), PageURL: req.ConfirmPageURL}
		if err := store.ValidateSegmentConfirm(confirm); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		seg, err := store.CreateSegment(req.Name, req.Description)
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "segment name already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create segment")
			return
		}
		if confirm != seg.ConfirmSettings() {
			if err := store.SetSegmentConfirm(seg.ID, confirm); err != nil {
				iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to save double opt-in settings")
				return
			}
			seg.ConfirmMailSlug, seg.ConfirmLocale, seg.ConfirmPageURL = confirm.MailSlug, confirm.Locale, confirm.PageURL
		}
		iam.WriteJSON(w, http.StatusCreated, seg)

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminSegmentByID(w http.ResponseWriter, r *http.Request) {
	// Path: /admin/segments/{id} or /admin/segments/{id}/contacts or /admin/segments/{id}/contacts/{contact_id}
	admin, ok := iam.CheckAdmin(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/admin/segments/"), "/", 3)
	segmentID := parts[0]

	if segmentID == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "segment id required")
		return
	}
	if !iam.ValidUUID(segmentID) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid segment id format")
		return
	}

	store := h.tenantStore(r)

	// /admin/segments/{id}/contacts/{contact_id}
	if len(parts) == 3 && parts[1] == "contacts" {
		contactID := parts[2]
		if !iam.ValidUUID(contactID) {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid contact id format")
			return
		}
		if r.Method != http.MethodDelete {
			iam.MethodNotAllowed(w)
			return
		}
		if err := store.RemoveContactFromSegment(contactID, segmentID); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "contact or segment not found")
			return
		}
		segName := ""
		if seg, err := store.GetSegmentByID(segmentID); err == nil {
			segName = seg.Name
		}
		h.auditSegment(r, admin, audit.ActionSegmentContactRemove, segName, segmentID, "contact="+contactID)
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "removed"})
		return
	}

	// /admin/segments/{id}/contacts
	if len(parts) == 2 && parts[1] == "contacts" {
		if r.Method != http.MethodPost {
			iam.MethodNotAllowed(w)
			return
		}
		var req struct {
			ContactID string `json:"contact_id"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.ContactID == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "contact_id required")
			return
		}
		if err := store.AddContactToSegment(req.ContactID, segmentID); err != nil {
			// A cross-tenant reference reads as unknown, so tenant boundaries
			// are not leaked (issue #260). The segment is in the path (404),
			// the contact in the body (400, #471).
			if errors.Is(err, ErrSegmentNotFound) {
				iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
				return
			}
			if errors.Is(err, ErrContactNotFound) {
				iam.WriteError(w, http.StatusBadRequest, "invalid_request", "contact not found")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to add contact to segment")
			return
		}
		// Trigger flow enrollment for segment.added
		if h.flowTrigger != nil {
			seg, err := store.GetSegmentByID(segmentID)
			if err == nil {
				tenantID := tenantctx.FromContext(r.Context())
				h.flowTrigger.TriggerSegmentAdded(tenantID, req.ContactID, seg.Name, "")
			}
		}
		iam.WriteJSON(w, http.StatusCreated, map[string]string{"status": "added"})
		return
	}

	// /admin/segments/{id}
	switch r.Method {
	case http.MethodGet:
		seg, err := store.GetSegmentByID(segmentID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
			return
		}
		contacts, err := store.GetSegmentContacts(segmentID)
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to get segment contacts")
			return
		}
		if contacts == nil {
			contacts = []Contact{}
		}
		iam.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"segment":  seg,
			"contacts": contacts,
		})

	case http.MethodPut:
		// Pointers tell an omitted field (keep) from a set one, so a partial
		// PUT never blanks a field (cf. #254).
		var req struct {
			Name            *string `json:"name"`
			Description     *string `json:"description"`
			ConfirmMailSlug *string `json:"confirm_mail_slug"`
			ConfirmLocale   *string `json:"confirm_locale"`
			ConfirmPageURL  *string `json:"confirm_page_url"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		cur, err := store.GetSegmentByID(segmentID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
			return
		}
		name, desc := keep(req.Name, cur.Name), keep(req.Description, cur.Description)
		// Validate the merged state: clearing the slug while a page URL stays
		// stored is rejected.
		confirm := ConfirmSettings{
			MailSlug: keep(req.ConfirmMailSlug, cur.ConfirmMailSlug),
			Locale:   keep(req.ConfirmLocale, cur.ConfirmLocale),
			PageURL:  keep(req.ConfirmPageURL, cur.ConfirmPageURL),
		}
		if name == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "name required")
			return
		}
		if err := store.ValidateSegmentConfirm(confirm); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if _, err := store.UpdateSegment(segmentID, name, desc); err != nil {
			if errors.Is(err, ErrSegmentNotFound) {
				iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
				return
			}
			if errors.Is(asDuplicate(err), ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "segment name already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to update segment")
			return
		}
		if err := store.SetSegmentConfirm(segmentID, confirm); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to save double opt-in settings")
			return
		}
		seg, err := store.GetSegmentByID(segmentID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, seg)

	case http.MethodDelete:
		d, err := store.DeleteSegment(segmentID)
		if errors.Is(err, ErrSegmentNotFound) {
			iam.WriteError(w, http.StatusNotFound, "not_found", "segment not found")
			return
		}
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to delete segment")
			return
		}
		h.auditSegment(r, admin, audit.ActionSegmentDelete, d.Name, segmentID,
			fmt.Sprintf("memberships=%d campaign_targets=%d", d.Memberships, d.CampaignTargets))
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

// auditSegment records an admin's segment delete or membership removal. A
// service token (client_credentials) has no user, so it is named "service".
func (h *Handler) auditSegment(r *http.Request, admin *iam.User, action audit.Action, segName, segID, detail string) {
	if h.AuditLog == nil {
		return
	}
	actor, actorID := "service", "service"
	if admin != nil {
		actor, actorID = admin.Email, admin.ID
	}
	h.AuditLog.Record(audit.Entry{
		TenantID: tenantctx.FromContext(r.Context()),
		Actor:    actor, ActorID: actorID,
		Action: action, Target: segName, TargetID: segID,
		Result: audit.ResultSuccess, Detail: detail,
	})
}

// --- Admin Campaign Handlers ---

func (h *Handler) AdminCampaigns(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		campaigns, err := store.ListCampaigns()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list campaigns")
			return
		}
		iam.WriteList(w, campaigns)

	case http.MethodPost:
		var req struct {
			MailID     string   `json:"mail_id"`
			SegmentIDs []string `json:"segment_ids"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.MailID == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "mail_id required")
			return
		}
		campaign, err := store.CreateCampaign(req.MailID, req.SegmentIDs)
		if err != nil {
			if errors.Is(err, ErrMailNotFound) {
				iam.WriteError(w, http.StatusBadRequest, "invalid_request", "mail not found")
				return
			}
			// Cross-tenant/unknown segment reference: not-found, no existence leak (#260).
			if errors.Is(err, ErrSegmentNotFound) {
				iam.WriteError(w, http.StatusBadRequest, "invalid_request", "segment not found")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create campaign")
			return
		}
		iam.WriteJSON(w, http.StatusCreated, campaign)

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminCampaignByID(w http.ResponseWriter, r *http.Request) {
	path, ok := h.adminResourcePath(w, r, "/admin/campaigns/")
	if !ok {
		return
	}
	parts := strings.SplitN(path, "/", 2)
	campaignID := parts[0]

	if campaignID == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "campaign id required")
		return
	}
	if !iam.ValidUUID(campaignID) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid campaign id format")
		return
	}

	store := h.tenantStore(r)

	// /admin/campaigns/{id}/send
	if len(parts) == 2 && parts[1] == "send" {
		if r.Method != http.MethodPost {
			iam.MethodNotAllowed(w)
			return
		}
		campaign, err := store.GetCampaignByID(campaignID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "campaign not found")
			return
		}
		if campaign.Status != "draft" {
			iam.WriteError(w, http.StatusConflict, "conflict", "can only send draft campaigns")
			return
		}
		if h.sender == nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "email sender not configured")
			return
		}
		// Snapshot the Mail content before sending (audit trail)
		if err := store.SnapshotCampaignMail(campaignID); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to snapshot mail")
			return
		}
		h.sender.Enqueue(campaignID, tenantctx.FromContext(r.Context()))
		iam.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "sending"})
		return
	}

	// /admin/campaigns/{id}/stats
	if len(parts) == 2 && parts[1] == "stats" {
		if r.Method != http.MethodGet {
			iam.MethodNotAllowed(w)
			return
		}
		stats, err := store.GetCampaignStats(campaignID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "campaign not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, stats)
		return
	}

	// /admin/campaigns/{id}
	switch r.Method {
	case http.MethodGet:
		campaign, err := store.GetCampaignByID(campaignID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "campaign not found")
			return
		}
		stats, _ := store.GetCampaignStats(campaignID)
		iam.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"campaign": campaign,
			"stats":    stats,
		})

	case http.MethodPut:
		var req struct {
			SegmentIDs []string `json:"segment_ids"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		campaign, err := store.UpdateCampaign(campaignID, req.SegmentIDs)
		if err != nil {
			if errors.Is(err, ErrCampaignNotDraft) {
				iam.WriteError(w, http.StatusConflict, "conflict", "can only update draft campaigns")
				return
			}
			// Cross-tenant/unknown segment reference reads as unknown (#260);
			// it sits in the body, so 400 (#471).
			if errors.Is(err, ErrSegmentNotFound) {
				iam.WriteError(w, http.StatusBadRequest, "invalid_request", "segment not found")
				return
			}
			iam.WriteError(w, http.StatusNotFound, "not_found", "campaign not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, campaign)

	case http.MethodDelete:
		if err := store.DeleteCampaign(campaignID); err != nil {
			if errors.Is(err, ErrCampaignNotDraft) {
				iam.WriteError(w, http.StatusConflict, "conflict", "can only delete draft campaigns")
				return
			}
			iam.WriteError(w, http.StatusNotFound, "not_found", "campaign not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

// --- Attachment endpoints ---

func (h *Handler) AdminAttachments(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	tenantID := tenantctx.FromContext(r.Context())
	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		atts, err := store.ListAttachments(tenantID)
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list attachments")
			return
		}
		iam.WriteList(w, atts)

	case http.MethodPost:
		var req struct {
			S3Key       string `json:"s3_key"`
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.S3Key == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "s3_key required")
			return
		}
		if req.Filename == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "filename required")
			return
		}
		// Enforce a per-tenant S3 key namespace: the client-supplied key must live
		// under tenants/<tenantID>/ so tenant A can never register a row whose key
		// points at tenant B's object in the shared bucket. Reject ".." to defend
		// against path-normalization surprises, and cap at S3's key-length limit.
		prefix := "tenants/" + tenantID + "/"
		if len(req.S3Key) > 1024 || strings.Contains(req.S3Key, "..") ||
			!strings.HasPrefix(req.S3Key, prefix) || len(req.S3Key) <= len(prefix) {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "s3_key must start with "+prefix)
			return
		}
		if req.ContentType == "" {
			req.ContentType = "application/octet-stream"
		}
		att, err := store.CreateAttachment(tenantID, req.S3Key, req.Filename, req.ContentType, req.SizeBytes)
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create attachment")
			return
		}
		iam.WriteJSON(w, http.StatusCreated, att)

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminAttachmentByID(w http.ResponseWriter, r *http.Request) {
	id, ok := h.adminResourcePath(w, r, "/admin/attachments/")
	if !ok {
		return
	}
	if id == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "attachment id required")
		return
	}
	if !iam.ValidUUID(id) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid attachment id format")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodDelete:
		if err := store.DeleteAttachment(id); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "attachment not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

// --- Public endpoints ---

// 1x1 transparent GIF pixel
var trackingPixel = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00,
	0x80, 0x00, 0x00, 0xff, 0xff, 0xff, 0x00, 0x00, 0x00, 0x21,
	0xf9, 0x04, 0x01, 0x00, 0x00, 0x00, 0x00, 0x2c, 0x00, 0x00,
	0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x02, 0x02, 0x44,
	0x01, 0x00, 0x3b,
}

// validRecipientID reports whether id is a well-formed recipient identifier.
// Recipient IDs are always uuid.NewString(); a non-UUID can never match a real
// recipient, so we reject it before it reaches the DB layer.
func validRecipientID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

func (h *Handler) TrackOpen(w http.ResponseWriter, r *http.Request) {
	recipientID := strings.TrimPrefix(r.URL.Path, "/track/")
	if validRecipientID(recipientID) {
		store := h.tenantStore(r)
		// Gate on tracking consent, mirroring TrackPixel (issue #267): only record
		// the open when the recipient's contact has granted tracking consent.
		if contactID, err := store.GetRecipientContactID(recipientID); err == nil && h.hasTrackingConsent(store, contactID) {
			store.RecordOpen(recipientID)
		}
	}
	w.Header().Set("Content-Type", "image/gif")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Write(trackingPixel)
}

func renderInvalidUnsubscribe(w http.ResponseWriter, r *http.Request) {
	iam.RenderMessage(w, r, http.StatusNotFound, "Ungültiger Abmeldelink", "Der Link ist ungültig oder abgelaufen.")
}

func (h *Handler) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/unsubscribe/")
	if token == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		contact, err := store.GetContactByUnsubscribeToken(token)
		if err != nil {
			renderInvalidUnsubscribe(w, r)
			return
		}
		iam.RenderUnsubscribeConfirm(w, r, contact.Email)

	case http.MethodPost:
		if err := store.UnsubscribeContact(token); err != nil {
			renderInvalidUnsubscribe(w, r)
			return
		}
		iam.RenderMessage(w, r, http.StatusOK, "Abbestellt", "Du erhältst keine E-Mails mehr von uns.")

	default:
		iam.WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
}

// --- Mail Handlers ---

func (h *Handler) AdminMails(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		mails, err := store.ListMails()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list mails")
			return
		}
		iam.WriteList(w, mails)

	case http.MethodPost:
		var req struct {
			Slug          string   `json:"slug"`
			Subject       string   `json:"subject"`
			HTMLBody      string   `json:"html_body"`
			FromName      string   `json:"from_name"`
			FromEmail     string   `json:"from_email"`
			AttachmentIDs []string `json:"attachment_ids"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if !slugRe.MatchString(req.Slug) || len(req.Slug) > 64 {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "slug must be lowercase-kebab (a-z0-9 and hyphens), max 64 chars")
			return
		}
		if req.Subject == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "subject required")
			return
		}
		if req.HTMLBody == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "html_body required")
			return
		}
		mail, err := store.CreateMail(req.Slug, req.Subject, req.HTMLBody, req.FromName, req.FromEmail, req.AttachmentIDs)
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "mail slug already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create mail")
			return
		}
		iam.WriteJSON(w, http.StatusCreated, mail)

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminMailByID(w http.ResponseWriter, r *http.Request) {
	id, ok := h.adminResourcePath(w, r, "/admin/mails/")
	if !ok {
		return
	}
	if id == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "mail id required")
		return
	}
	if !iam.ValidUUID(id) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid mail id format")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		mail, err := store.GetMailByID(id)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "mail not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, mail)

	case http.MethodPut:
		// Pointers distinguish "field omitted" (nil -> keep stored value) from
		// "field set" (non-nil, incl. "" -> replace/clear). This makes PUT a
		// PATCH-style merge so a partial update can't blank untouched fields.
		var req struct {
			Slug          *string  `json:"slug"`
			Subject       *string  `json:"subject"`
			HTMLBody      *string  `json:"html_body"`
			FromName      *string  `json:"from_name"`
			FromEmail     *string  `json:"from_email"`
			AttachmentIDs []string `json:"attachment_ids"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.Slug != nil && (!slugRe.MatchString(*req.Slug) || len(*req.Slug) > 64) {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "slug must be lowercase-kebab (a-z0-9 and hyphens), max 64 chars")
			return
		}
		if segs, err := h.confirmMailBreaks(store, id, req.Slug, req.HTMLBody); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to check mail references")
			return
		} else if len(segs) > 0 {
			iam.WriteErrorWith(w, http.StatusConflict, "conflict",
				"mail is the confirmation mail of segments; keep its slug and "+confirmURLPlaceholder,
				map[string]any{"segments": segs})
			return
		}
		mail, err := store.UpdateMail(id, req.Slug, req.Subject, req.HTMLBody, req.FromName, req.FromEmail, req.AttachmentIDs)
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				iam.WriteError(w, http.StatusConflict, "conflict", "mail slug already exists")
				return
			}
			iam.WriteError(w, http.StatusNotFound, "not_found", "mail not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, mail)

	case http.MethodDelete:
		if mail, err := store.GetMailByID(id); err == nil {
			segs, err := store.SegmentsUsingConfirmMail(mail.Slug)
			if err != nil {
				iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to check mail references")
				return
			}
			if len(segs) > 0 {
				iam.WriteErrorWith(w, http.StatusConflict, "conflict",
					"mail referenced by segments as confirmation mail", map[string]any{"segments": segs})
				return
			}
		}
		referencingFlowIDs, err := h.flowsReferencingMail(store, id)
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to check mail references")
			return
		}
		if len(referencingFlowIDs) > 0 {
			iam.WriteErrorWith(w, http.StatusConflict, "conflict",
				"mail referenced by active flows", map[string]any{"flow_ids": referencingFlowIDs})
			return
		}
		if err := store.DeleteMail(id); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "mail not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

// keep returns *p when set, else cur.
func keep(p *string, cur string) string {
	if p != nil {
		return *p
	}
	return cur
}

// confirmMailBreaks returns the segments whose confirmation mail an update
// would break: by renaming the slug or dropping {{.ConfirmURL}}.
func (h *Handler) confirmMailBreaks(store *Store, mailID string, slug, htmlBody *string) ([]string, error) {
	mail, err := store.GetMailByID(mailID)
	if err != nil {
		return nil, nil // the update answers 404
	}
	renamed := slug != nil && *slug != mail.Slug
	dropped := htmlBody != nil && !strings.Contains(*htmlBody, confirmURLPlaceholder)
	if !renamed && !dropped {
		return nil, nil
	}
	return store.SegmentsUsingConfirmMail(mail.Slug)
}

func (h *Handler) flowsReferencingMail(store *Store, mailID string) ([]string, error) {
	mail, err := store.GetMailByID(mailID)
	if err != nil {
		return nil, err
	}
	flows, err := store.ListFlows()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, f := range flows {
		if f.Status != "active" && f.Status != "paused" {
			continue
		}
		parsed, err := ParseFlow(f.YAMLDefinition)
		if err != nil {
			continue
		}
		for _, step := range parsed.Steps {
			if step.Type == "send" && step.Value == mail.Slug {
				ids = append(ids, f.ID)
				break
			}
		}
	}
	return ids, nil
}

// validateFlowMailSlugs checks that all send steps in a parsed flow reference existing mails.
func (h *Handler) validateFlowMailSlugs(store *Store, parsed *Flow) []string {
	var unknown []string
	seen := map[string]bool{}
	for _, step := range parsed.Steps {
		if step.Type == "send" && !seen[step.Value] {
			seen[step.Value] = true
			if _, err := store.GetMailBySlug(step.Value); err != nil {
				unknown = append(unknown, step.Value)
			}
		}
	}
	return unknown
}

// --- Flow Handlers ---

func (h *Handler) AdminFlows(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		flows, err := store.ListFlows()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list flows")
			return
		}
		iam.WriteList(w, flows)

	case http.MethodPost:
		var req struct {
			YAMLDefinition string `json:"yaml_definition"`
			Description    string `json:"description"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.YAMLDefinition == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "yaml_definition required")
			return
		}
		parsed, err := ParseFlow(req.YAMLDefinition)
		if err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid flow: %v", err))
			return
		}

		if unknown := h.validateFlowMailSlugs(store, parsed); len(unknown) > 0 {
			iam.WriteErrorWith(w, http.StatusBadRequest, "invalid_request", "unknown mail slugs", map[string]any{"slugs": unknown})
			return
		}

		triggerEvent := flowTriggerEvent(parsed.Trigger)
		triggerSegmentID := flowTriggerSegmentID(store, parsed.Trigger)

		flow, err := store.CreateFlow(parsed.Name, req.Description, triggerEvent, triggerSegmentID, req.YAMLDefinition, "draft")
		if err != nil {
			if errors.Is(err, ErrFlowNameTaken) {
				iam.WriteError(w, http.StatusConflict, "conflict", "flow name already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create flow")
			return
		}
		iam.WriteJSON(w, http.StatusCreated, flow)

	default:
		iam.MethodNotAllowed(w)
	}
}

func (h *Handler) AdminFlowByID(w http.ResponseWriter, r *http.Request) {
	path, ok := h.adminResourcePath(w, r, "/admin/flows/")
	if !ok {
		return
	}
	parts := strings.SplitN(path, "/", 2)
	flowID := parts[0]

	if flowID == "" || !iam.ValidUUID(flowID) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid flow id")
		return
	}

	store := h.tenantStore(r)

	// /admin/flows/{id}/activate
	if len(parts) == 2 && parts[1] == "activate" {
		if r.Method != http.MethodPost {
			iam.MethodNotAllowed(w)
			return
		}
		flow, err := store.GetFlowByID(flowID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}
		parsed, err := ParseFlow(flow.YAMLDefinition)
		if err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid flow: %v", err))
			return
		}
		if unknown := h.validateFlowMailSlugs(store, parsed); len(unknown) > 0 {
			iam.WriteErrorWith(w, http.StatusBadRequest, "invalid_request", "unknown mail slugs", map[string]any{"slugs": unknown})
			return
		}
		if err := store.SetFlowStatus(flowID, "active"); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "active"})
		return
	}

	// /admin/flows/{id}/pause
	if len(parts) == 2 && parts[1] == "pause" {
		if r.Method != http.MethodPost {
			iam.MethodNotAllowed(w)
			return
		}
		if err := store.SetFlowStatus(flowID, "paused"); err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "paused"})
		return
	}

	// /admin/flows/{id}/enrollments
	if len(parts) == 2 && parts[1] == "enrollments" {
		if r.Method != http.MethodGet {
			iam.MethodNotAllowed(w)
			return
		}
		enrollments, err := store.GetEnrollmentsByFlow(flowID)
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to get enrollments")
			return
		}
		iam.WriteList(w, enrollments)
		return
	}

	// /admin/flows/{id}
	switch r.Method {
	case http.MethodGet:
		flow, err := store.GetFlowByID(flowID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}
		enrollments, err := store.GetEnrollmentsByFlow(flowID)
		if err != nil || enrollments == nil {
			enrollments = []FlowEnrollment{}
		}
		iam.WriteJSON(w, http.StatusOK, map[string]any{
			"flow":        flow,
			"enrollments": enrollments,
		})

	case http.MethodPut:
		var req struct {
			YAMLDefinition string `json:"yaml_definition"`
			Description    string `json:"description"`
		}
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.YAMLDefinition == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "yaml_definition required")
			return
		}
		parsed, err := ParseFlow(req.YAMLDefinition)
		if err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid flow: %v", err))
			return
		}

		if unknown := h.validateFlowMailSlugs(store, parsed); len(unknown) > 0 {
			iam.WriteErrorWith(w, http.StatusBadRequest, "invalid_request", "unknown mail slugs", map[string]any{"slugs": unknown})
			return
		}

		existing, err := store.GetFlowByID(flowID)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}

		triggerEvent := flowTriggerEvent(parsed.Trigger)
		triggerSegmentID := flowTriggerSegmentID(store, parsed.Trigger)

		flow, err := store.UpdateFlow(flowID, parsed.Name, req.Description, triggerEvent, triggerSegmentID, req.YAMLDefinition, existing.Status)
		if err != nil {
			if errors.Is(err, ErrFlowHasActiveEnrollments) {
				iam.WriteError(w, http.StatusConflict, "conflict", "flow has active enrollments; pause and drain before editing steps")
				return
			}
			if errors.Is(err, ErrFlowNameTaken) {
				iam.WriteError(w, http.StatusConflict, "conflict", "flow name already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to update flow")
			return
		}
		iam.WriteJSON(w, http.StatusOK, flow)

	case http.MethodDelete:
		if err := store.DeleteFlow(flowID); err != nil {
			if errors.Is(err, ErrFlowActive) {
				iam.WriteError(w, http.StatusConflict, "conflict", err.Error())
				return
			}
			iam.WriteError(w, http.StatusNotFound, "not_found", "flow not found")
			return
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		iam.MethodNotAllowed(w)
	}
}

// EventTrigger handles POST /events for authenticated event triggers.
func (h *Handler) EventTrigger(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}

	var req struct {
		ContactID string `json:"contact_id"`
		Event     string `json:"event"`
	}
	if !iam.DecodeJSON(w, r, &req) {
		return
	}
	if req.ContactID == "" || req.Event == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "contact_id and event required")
		return
	}

	tenantID := tenantctx.FromContext(r.Context())
	store := h.store.ForTenant(tenantID)

	// Verify contact exists
	if _, err := store.GetContactByID(req.ContactID); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "contact not found")
		return
	}

	if h.flowTrigger != nil {
		h.flowTrigger.TriggerEvent(tenantID, req.ContactID, req.Event, "")
	}

	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// flowTriggerEvent converts a parsed Trigger to the stored trigger_event string.
func flowTriggerEvent(t Trigger) string {
	switch t.Type {
	case "segment_added":
		return "segment_added:" + t.Param
	case "signup", "purchase", "win_back":
		return t.Type
	case "custom":
		return "custom:" + t.Param
	default:
		return t.Type + ":" + t.Param
	}
}

// flowTriggerSegmentID returns the segment ID for a segment_added trigger, or nil.
func flowTriggerSegmentID(store *Store, t Trigger) *string {
	if t.Type != "segment_added" {
		return nil
	}
	seg, err := store.GetSegmentByName(t.Param)
	if err != nil {
		return nil
	}
	return &seg.ID
}

// AdminNotifications handles GET /admin/notifications?team={team}.
func (h *Handler) AdminNotifications(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		iam.MethodNotAllowed(w)
		return
	}
	team := r.URL.Query().Get("team")
	if team == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "team parameter required")
		return
	}
	store := h.tenantStore(r)
	notifications, err := store.ListNotificationsByTeam(team)
	if err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list notifications")
		return
	}
	iam.WriteList(w, notifications)
}

func (h *Handler) clientIP(r *http.Request) string {
	if h.ClientIP != nil {
		return h.ClientIP(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
