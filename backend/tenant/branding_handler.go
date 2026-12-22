package tenant

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/branding"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// BrandingHandler serves the tenant-scoped branding API on the auth mux:
// /admin/branding, /admin/branding/logo and /admin/branding/parse-theme.
// Access: admins of the tenant, platform admins (cross-tenant) and service
// tokens of the tenant itself (iam.CheckAdmin).
type BrandingHandler struct {
	Store            *Store
	IAMStore         *iam.Store
	Registry         *iam.TokenRegistry
	PlatformTenantID string
	AuditLog         *audit.Log
}

type brandingResponse struct {
	branding.Settings
	LogoURL  string   `json:"logo_url"`
	Version  int      `json:"version"`
	Warnings []string `json:"warnings,omitempty"`
}

func (h *BrandingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, ok := iam.CheckAdmin(h.Registry, h.IAMStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	switch {
	case r.URL.Path == "/admin/branding" && r.Method == http.MethodGet:
		h.get(w, r, nil)
	case r.URL.Path == "/admin/branding" && r.Method == http.MethodPut:
		h.put(w, r, user)
	case r.URL.Path == "/admin/branding/logo" && r.Method == http.MethodPut:
		h.putLogo(w, r, user)
	case r.URL.Path == "/admin/branding/logo" && r.Method == http.MethodDelete:
		h.deleteLogo(w, r, user)
	case r.URL.Path == "/admin/branding/parse-theme" && r.Method == http.MethodPost:
		h.parseTheme(w, r)
	case r.URL.Path == "/admin/branding/preview" && r.Method == http.MethodPost:
		h.preview(w, r)
	default:
		iam.MethodNotAllowed(w)
	}
}

func logoURL(r *http.Request, b branding.Branding) string {
	if !b.HasLogo {
		return ""
	}
	return "/t/" + tenantctx.SlugFromContext(r.Context()) + "/auth/logo?v=" + strconv.Itoa(b.Version)
}

func (h *BrandingHandler) get(w http.ResponseWriter, r *http.Request, warnings []string) {
	b, err := h.Store.GetBranding(tenantctx.FromContext(r.Context()))
	if err != nil {
		iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
		return
	}
	iam.WriteJSON(w, http.StatusOK, brandingResponse{Settings: b.Settings, LogoURL: logoURL(r, b), Version: b.Version, Warnings: warnings})
}

func (h *BrandingHandler) put(w http.ResponseWriter, r *http.Request, user *iam.User) {
	var in branding.Settings
	if !iam.DecodeJSON(w, r, &in) {
		return
	}
	set, warnings, errs := in.Validate()
	if len(errs) > 0 {
		iam.WriteErrorWith(w, http.StatusBadRequest, "invalid_request", "invalid branding settings", map[string]any{"fields": errs})
		return
	}
	if _, err := h.Store.UpdateBranding(tenantctx.FromContext(r.Context()), set); err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "could not save branding")
		return
	}
	h.audit(r, user, audit.ActionBrandingUpdate)
	h.get(w, r, warnings)
}

func (h *BrandingHandler) putLogo(w http.ResponseWriter, r *http.Request, user *iam.User) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, branding.MaxLogoBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		iam.WriteError(w, http.StatusRequestEntityTooLarge, "invalid_request", "Logo ist größer als 200 KB")
		return
	}
	if err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "could not read body")
		return
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err := branding.CheckLogo(data, strings.ToLower(ct)); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	tid := tenantctx.FromContext(r.Context())
	if _, err := h.Store.SetLogo(tid, data, strings.ToLower(ct)); err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "could not save logo")
		return
	}
	h.audit(r, user, audit.ActionBrandingLogoSet)
	b, _ := h.Store.GetBranding(tid)
	iam.WriteJSON(w, http.StatusOK, map[string]any{"logo_url": logoURL(r, b), "version": b.Version})
}

func (h *BrandingHandler) deleteLogo(w http.ResponseWriter, r *http.Request, user *iam.User) {
	if _, err := h.Store.DeleteLogo(tenantctx.FromContext(r.Context())); err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "could not delete logo")
		return
	}
	h.audit(r, user, audit.ActionBrandingLogoDelete)
	iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// preview renders the login page with unsaved settings; nothing is stored.
func (h *BrandingHandler) preview(w http.ResponseWriter, r *http.Request) {
	var in branding.Settings
	if !iam.DecodeJSON(w, r, &in) {
		return
	}
	set, _, errs := in.Validate()
	if len(errs) > 0 {
		iam.WriteErrorWith(w, http.StatusBadRequest, "invalid_request", "invalid branding settings", map[string]any{"fields": errs})
		return
	}
	b, err := h.Store.GetBranding(tenantctx.FromContext(r.Context()))
	if err != nil {
		iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
		return
	}
	b.Settings = set
	iam.RenderBrandingPreview(w, r, b)
}

func (h *BrandingHandler) parseTheme(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if !iam.DecodeJSON(w, r, &in) {
		return
	}
	res, err := branding.ParseTheme(in.Text)
	if err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	iam.WriteJSON(w, http.StatusOK, res)
}

func (h *BrandingHandler) audit(r *http.Request, user *iam.User, action audit.Action) {
	if h.AuditLog == nil {
		return
	}
	actor, actorID := "service", "service"
	if user != nil {
		actor, actorID = user.ActorName(), user.ID
	}
	tid := tenantctx.FromContext(r.Context())
	h.AuditLog.Record(audit.Entry{TenantID: tid, Actor: actor, ActorID: actorID, Action: action, Target: "branding", TargetID: tid, Result: audit.ResultSuccess})
}
