package suppression

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
)

// AdminHandler serves GET /admin/suppressions (paged list), POST
// /admin/suppressions (add one) and DELETE /admin/suppressions/{email} on the
// platform mux. Platform admins only.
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
	rest := strings.TrimPrefix(r.URL.Path, "/admin/suppressions")
	// A relay holding only suppression:write may add entries, nothing else (#35).
	capability := iam.CapPlatformAdmin
	if rest == "" && r.Method == http.MethodPost {
		capability = iam.CapSuppressionWrite
	}
	user, ok := iam.CheckPlatformAdminOrCapability(h.Registry, h.IAMStore, h.PlatformTenantID, capability, w, r)
	if !ok {
		return
	}
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			h.list(w, r)
		case http.MethodPost:
			h.create(w, r, user)
		default:
			iam.MethodNotAllowed(w)
		}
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

const (
	maxCreateBytes = 4 << 10
	maxFieldLen    = 200
	errTooLarge    = "request body too large"
)

// sourcePattern keeps a relay's provider name a short lowercase word.
var sourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// messageIDPattern allows visible ASCII only, so the id cannot add fields
// to the audit detail.
var messageIDPattern = regexp.MustCompile(`^[\x21-\x7e]*$`)

type createRequest struct {
	Email     string `json:"email"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
	Source    string `json:"source"`
	MessageID string `json:"message_id"`
}

// create adds one address: by hand, or from another provider's bounce and
// complaint webhook through a relay. An address already on the list keeps
// its first report; the answer is then 200 with that entry.
func (h *AdminHandler) create(w http.ResponseWriter, r *http.Request, user *iam.User) {
	var req createRequest
	if msg := decodeCreate(w, r, &req); msg != "" {
		status := http.StatusBadRequest
		if msg == errTooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		iam.WriteError(w, status, "invalid_request", msg)
		return
	}
	added, err := h.Store.Add(Entry{Email: req.Email, Reason: req.Reason, Detail: req.Detail, Source: req.Source, MessageID: req.MessageID})
	if err != nil {
		log.Printf("suppression: create: %v", err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to add suppression")
		return
	}
	e, err := h.Store.Get(req.Email)
	if err != nil || e == nil {
		log.Printf("suppression: read after create: %v", err)
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to add suppression")
		return
	}
	if !added {
		iam.WriteJSON(w, http.StatusOK, e)
		return
	}
	h.audit(audit.ActionSuppressionCreate, user, e)
	iam.WriteJSON(w, http.StatusCreated, e)
}

// decodeCreate reads and checks the body; it returns the error message for
// a 400, or "" when req is valid. Defaults: reason and source manual.
func decodeCreate(w http.ResponseWriter, r *http.Request, req *createRequest) string {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCreateBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return errTooLarge
		}
		return "body must be one JSON object with email and optional reason, detail, source, message_id"
	}
	if dec.More() {
		return "body must be one JSON object"
	}
	req.Email = strings.TrimSpace(req.Email)
	if a, err := mail.ParseAddress(req.Email); err != nil || a.Name != "" || a.Address != req.Email {
		return "email must be one bare address"
	}
	if req.Reason == "" {
		req.Reason = ReasonManual
	}
	if !ValidReason(req.Reason) {
		return "reason must be bounce, complaint or manual"
	}
	if req.Source == "" {
		req.Source = SourceManual
	}
	if !sourcePattern.MatchString(req.Source) {
		return "source must be 1-32 lowercase letters, digits, - or _"
	}
	if len(req.Detail) > maxFieldLen || len(req.MessageID) > maxFieldLen {
		return "detail and message_id must be at most 200 bytes"
	}
	if !messageIDPattern.MatchString(req.MessageID) {
		return "message_id must be visible ASCII without spaces"
	}
	return ""
}

// audit records an admin change in the platform tenant's log.
func (h *AdminHandler) audit(action audit.Action, user *iam.User, e *Entry) {
	if h.AuditLog == nil {
		return
	}
	entry := audit.Entry{
		TenantID: h.PlatformTenantID, Action: action,
		Target: e.Email, TargetID: e.ID, Result: audit.ResultSuccess,
		Detail: e.auditDetail(),
	}
	if user != nil {
		entry.Actor, entry.ActorID = user.ActorName(), user.ID
	}
	if err := h.AuditLog.Record(entry); err != nil {
		log.Printf("suppression: audit %s: %v", action, err)
	}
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
	h.audit(audit.ActionSuppressionDelete, user, e)
	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
