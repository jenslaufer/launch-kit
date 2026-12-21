package suppression

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
)

// maxBodyBytes bounds a feedback POST; SNS messages are at most 256 KB.
const maxBodyBytes = 512 << 10

// ParseTopicARNs splits SES_SNS_TOPIC_ARN, a comma list.
func ParseTopicARNs(s string) []string {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// FeedbackHandler receives SES bounce and complaint notifications from an
// SNS HTTPS subscription (POST /platform/ses-feedback). Every message must
// carry a valid SNS signature. The answer never tells whether an address is
// suppressed.
type FeedbackHandler struct {
	Store    *Store
	Verifier *Verifier
	// TopicARNs is the only topics accepted. Empty turns the endpoint off
	// (404): any AWS account could otherwise subscribe it to its own topic
	// and suppress any address.
	TopicARNs []string
}

func (h *FeedbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if len(h.TopicARNs) == 0 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			iam.WriteError(w, http.StatusRequestEntityTooLarge, "invalid_request", "request body too large")
			return
		}
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "unreadable body")
		return
	}
	var m snsMessage
	if err := json.Unmarshal(body, &m); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "not an SNS message")
		return
	}
	if _, err := m.stringToSign(); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "unknown message type")
		return
	}
	if !slices.Contains(h.TopicARNs, m.TopicArn) {
		log.Printf("ses feedback: rejected %s from a topic not in SES_SNS_TOPIC_ARN", m.Type)
		iam.WriteError(w, http.StatusForbidden, "forbidden", "topic not accepted")
		return
	}
	if err := h.Verifier.Verify(&m); err != nil {
		log.Printf("ses feedback: rejected %s %s: %v", m.Type, m.MessageId, err)
		iam.WriteError(w, http.StatusForbidden, "invalid_signature", "invalid SNS signature")
		return
	}

	switch m.Type {
	case typeSubscribe:
		if err := h.Verifier.confirm(m.SubscribeURL); err != nil {
			log.Printf("ses feedback: confirm subscription to %s: %v", m.TopicArn, err)
			if errors.Is(err, errSubscribeURL) {
				iam.WriteError(w, http.StatusBadRequest, "invalid_request", "SubscribeURL not accepted")
			} else {
				iam.WriteError(w, http.StatusBadGateway, "server_error", "subscription not confirmed")
			}
			return
		}
		log.Printf("ses feedback: confirmed subscription to %s", m.TopicArn)
	case typeUnsubscribe:
		log.Printf("ses feedback: unsubscribed from %s", m.TopicArn)
	case typeNotification:
		if err := h.record(&m); err != nil {
			log.Printf("ses feedback: SNS message %s: %v", m.MessageId, err)
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "not stored")
			return
		}
	}
	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type sesRecipient struct {
	EmailAddress string `json:"emailAddress"`
}

// sesEvent is the SES notification (notificationType) or event publishing
// (eventType) JSON in the SNS Message.
type sesEvent struct {
	NotificationType string `json:"notificationType"`
	EventType        string `json:"eventType"`
	Bounce           *struct {
		BounceType        string         `json:"bounceType"`
		BounceSubType     string         `json:"bounceSubType"`
		BouncedRecipients []sesRecipient `json:"bouncedRecipients"`
	} `json:"bounce"`
	Complaint *struct {
		ComplaintFeedbackType string         `json:"complaintFeedbackType"`
		ComplainedRecipients  []sesRecipient `json:"complainedRecipients"`
	} `json:"complaint"`
	Mail struct {
		MessageID string `json:"messageId"`
	} `json:"mail"`
}

// record suppresses the recipients of a permanent bounce or a complaint.
// Other events only get a log line without addresses. An error means the
// list was not written; SNS then retries.
func (h *FeedbackHandler) record(m *snsMessage) error {
	var ev sesEvent
	if err := json.Unmarshal([]byte(m.Message), &ev); err != nil {
		log.Printf("ses feedback: SNS message %s holds no SES event", m.MessageId)
		return nil
	}
	kind := ev.NotificationType
	if kind == "" {
		kind = ev.EventType
	}
	msgID := ev.Mail.MessageID
	if msgID == "" {
		msgID = m.MessageId
	}

	var reason, detail string
	var recips []sesRecipient
	switch {
	case kind == "Bounce" && ev.Bounce != nil:
		if ev.Bounce.BounceType != "Permanent" {
			log.Printf("ses feedback: %s bounce (%s) for %d recipient(s), SES message %s: not suppressed",
				ev.Bounce.BounceType, ev.Bounce.BounceSubType, len(ev.Bounce.BouncedRecipients), msgID)
			return nil
		}
		reason, detail, recips = ReasonBounce, ev.Bounce.BounceSubType, ev.Bounce.BouncedRecipients
	case kind == "Complaint" && ev.Complaint != nil:
		reason, detail, recips = ReasonComplaint, ev.Complaint.ComplaintFeedbackType, ev.Complaint.ComplainedRecipients
	default:
		return nil
	}

	added := 0
	for _, r := range recips {
		addr := r.EmailAddress
		if a, err := mail.ParseAddress(addr); err == nil {
			addr = a.Address
		}
		if Normalize(addr) == "" {
			continue
		}
		ok, err := h.Store.Add(Entry{Email: addr, Reason: reason, Detail: detail, SESMessageID: msgID})
		if err != nil {
			return err
		}
		if ok {
			added++
		}
	}
	log.Printf("ses feedback: %s, SES message %s: %d of %d recipient(s) newly suppressed", reason, msgID, added, len(recips))
	return nil
}

// AdminHandler serves GET /admin/suppressions (paged list) and
// DELETE /admin/suppressions/{email} on the platform mux. Platform admins only.
type AdminHandler struct {
	Store            *Store
	IAMStore         *iam.Store
	Registry         *iam.TokenRegistry
	PlatformTenantID string
	AuditLog         *audit.Log
}

const (
	defaultPageSize = 100
	maxPageSize     = 500
)

func (h *AdminHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, ok := iam.CheckAdminCrossTenant(h.Registry, h.IAMStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/admin/suppressions")
	if rest == "" {
		if r.Method != http.MethodGet {
			iam.MethodNotAllowed(w)
			return
		}
		h.list(w, r)
		return
	}
	email := strings.TrimPrefix(rest, "/")
	if email == "" || strings.Contains(email, "/") {
		iam.WriteError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	if r.Method != http.MethodDelete {
		iam.MethodNotAllowed(w)
		return
	}
	h.delete(w, user, email)
}

func (h *AdminHandler) list(w http.ResponseWriter, r *http.Request) {
	limit, ok1 := intParam(r, "limit", defaultPageSize, 1, maxPageSize)
	offset, ok2 := intParam(r, "offset", 0, 0, -1)
	if !ok1 || !ok2 {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be 1-500, offset 0 or more")
		return
	}
	entries, err := h.Store.List(limit, offset)
	if err != nil {
		log.Printf("suppression: list: %v", err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list suppressions")
		return
	}
	iam.WriteList(w, entries)
}

// intParam reads a whole-number query parameter within [lo, hi]; hi < 0
// means no upper bound.
func intParam(r *http.Request, name string, def, lo, hi int) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || (hi >= 0 && n > hi) {
		return 0, false
	}
	return n, true
}

func (h *AdminHandler) delete(w http.ResponseWriter, user *iam.User, email string) {
	e, err := h.Store.Delete(email)
	if errors.Is(err, ErrNotFound) {
		iam.WriteError(w, http.StatusNotFound, "not_found", "suppression not found")
		return
	}
	if err != nil {
		log.Printf("suppression: delete: %v", err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to delete suppression")
		return
	}
	if h.AuditLog != nil {
		entry := audit.Entry{
			TenantID: h.PlatformTenantID, Action: audit.ActionSuppressionDelete,
			Target: e.Email, TargetID: e.ID, Result: audit.ResultSuccess,
			Detail: "reason=" + e.Reason + " ses_message_id=" + e.SESMessageID,
		}
		if user != nil {
			entry.Actor, entry.ActorID = user.Email, user.ID
		}
		if err := h.AuditLog.Record(entry); err != nil {
			log.Printf("suppression: audit delete: %v", err)
		}
	}
	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
