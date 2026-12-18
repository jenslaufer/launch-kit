package marketing

import (
	"net/http"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// SetCaptureMailer enables captured-send retrieval via debug endpoints.
func (h *Handler) SetCaptureMailer(cm *CaptureMailer) {
	h.captureMailer = cm
}

// DebugSentMails handles GET/DELETE /admin/debug/sent-mails.
//
// Tenant admins see only mails captured for their own tenant; platform
// admins (acting on the platform tenant) see everything. Without this
// scope, capture mode would leak every tenant's password-reset and
// invitation mails — including reset tokens — to any tenant admin who
// hit this endpoint.
func (h *Handler) DebugSentMails(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	requestTenantID := tenantctx.FromContext(r.Context())
	platformAdmin := requestTenantID == h.PlatformTenantID

	switch r.Method {
	case http.MethodGet:
		var mails []CapturedMail
		if platformAdmin {
			mails = h.captureMailer.GetCaptured()
		} else {
			mails = h.captureMailer.GetCapturedForTenant(requestTenantID)
		}
		if mails == nil {
			mails = []CapturedMail{}
		}
		iam.WriteJSON(w, http.StatusOK, mails)
	case http.MethodDelete:
		if platformAdmin {
			h.captureMailer.Clear()
		} else {
			h.captureMailer.ClearForTenant(requestTenantID)
		}
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
	default:
		iam.MethodNotAllowed(w)
	}
}

// DebugFlowTick handles POST /admin/debug/flow-tick — forces immediate flow executor tick.
func (h *Handler) DebugFlowTick(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}

	h.flowExecutor.Tick()
	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
