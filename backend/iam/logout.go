package iam

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// OIDC RP-Initiated Logout 1.0 (#353): /logout ends the browser's SSO session
// and every refresh token issued under it, so all apps of the tenant sign out.

// errInvalidLogout marks a logout request that must neither log out nor
// redirect: a bad id_token_hint or an unknown client.
var errInvalidLogout = errors.New("invalid logout request")

// logoutRequest is a validated logout request. sub is the hint's user ("" =
// no hint); redirectURI is set only when it exactly matches a registered
// post-logout URI of clientID.
type logoutRequest struct {
	sub, clientID, redirectURI, state string
}

// parseLogout validates the logout params. The id_token_hint must be an ID
// token of this tenant (signature, iss, tid, aud naming a client); expired
// hints pass. client_id, if both are given, must be in the hint's aud.
func (h *Handler) parseLogout(r *http.Request, store *Store) (logoutRequest, error) {
	lr := logoutRequest{clientID: r.Form.Get("client_id"), state: r.Form.Get("state")}
	if hint := r.Form.Get("id_token_hint"); hint != "" {
		ts, err := h.tenantTokens(r)
		if err != nil {
			return lr, err
		}
		claims, err := ts.ParseIDTokenHint(hint)
		if err != nil {
			return lr, errInvalidLogout
		}
		if tid, _ := claims["tid"].(string); tid != tenantctx.FromContext(r.Context()) {
			return lr, errInvalidLogout
		}
		aud, _ := claims.GetAudience()
		switch {
		case lr.clientID != "" && !slices.Contains(aud, lr.clientID):
			return lr, errInvalidLogout
		case lr.clientID == "" && len(aud) != 1:
			return lr, errInvalidLogout
		case lr.clientID == "":
			lr.clientID = aud[0]
		}
		lr.sub, _ = claims["sub"].(string)
	}
	if lr.clientID == "" {
		return lr, nil
	}
	client, err := store.GetClient(lr.clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return lr, errInvalidLogout
	}
	if err != nil {
		return lr, err
	}
	if uri := r.Form.Get("post_logout_redirect_uri"); slices.Contains(client.PostLogoutRedirectURIs, uri) {
		lr.redirectURI = uri
	}
	return lr, nil
}

// Logout handles GET and POST /logout. Without confirmation it logs out only
// when the hint's sub is the session's user; otherwise it asks "Abmelden?" and
// logs out on the form's POST with a valid CSRF token. A browser without a
// session goes straight to the validated post-logout URI.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	if err := r.ParseForm(); err != nil {
		RenderMessage(w, r, http.StatusBadRequest, "Abmelden nicht möglich", "Die Anfrage ist ungültig.")
		return
	}
	store := h.tenantStore(r)
	lr, err := h.parseLogout(r, store)
	if errors.Is(err, errInvalidLogout) {
		RenderMessage(w, r, http.StatusBadRequest, "Abmelden nicht möglich",
			"Dieser Abmeldelink ist ungültig. Bitte melde dich in der App ab.")
		return
	}
	if err != nil {
		h.logoutFailed(w, r, store, err)
		return
	}
	sess, err := presentedSession(r, store)
	if err != nil {
		h.logoutFailed(w, r, store, err)
		return
	}

	if sess != nil && lr.sub != sess.UserID {
		confirmed := r.Method == http.MethodPost && validLoginCSRF(r)
		if !confirmed {
			h.confirmLogout(w, r, store, lr, sess)
			return
		}
	}
	if sess != nil {
		c, _ := r.Cookie(SessionCookie)
		if err := store.EndSession(c.Value); err != nil {
			h.logoutFailed(w, r, store, err)
			return
		}
		if h.AuditLog != nil {
			email := ""
			if u, err := store.GetUserByID(sess.UserID); err == nil {
				email = u.Email
			}
			h.AuditLog.Record(audit.Entry{
				TenantID: store.TenantID(),
				Actor:    email,
				ActorID:  sess.UserID,
				Action:   audit.ActionLogout,
				Target:   email,
				TargetID: sess.UserID,
				Result:   audit.ResultSuccess,
			})
		}
		// Only with a session: a cross-site POST carries no cookie and must
		// not clear it either.
		setCookie(w, SessionCookie, "", authCookiePath(tenantctx.SlugFromContext(r.Context())), -1)
	}

	if lr.redirectURI == "" {
		RenderMessage(w, r, http.StatusOK, "Abgemeldet", "Du bist jetzt von allen Apps abgemeldet.")
		return
	}
	u, _ := url.Parse(lr.redirectURI)
	if lr.state != "" {
		q := u.Query()
		q.Set("state", lr.state)
		u.RawQuery = q.Encode()
	}
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// confirmLogout renders "Abmelden?". A POST that carried a wrong token gets
// 403 and an error, like the login form.
func (h *Handler) confirmLogout(w http.ResponseWriter, r *http.Request, store *Store, lr logoutRequest, sess *Session) {
	var fields []hiddenField
	for _, f := range []hiddenField{
		{"client_id", lr.clientID},
		{"post_logout_redirect_uri", lr.redirectURI},
		{"state", lr.state},
	} {
		if f.Value != "" {
			fields = append(fields, f)
		}
	}
	page := logoutConfirmData{
		Title:  "Abmelden",
		Action: h.tenantAuthBase(r) + "/logout",
		Fields: fields,
		CSRF:   loginCSRFToken(w, r, tenantctx.SlugFromContext(r.Context())),
	}
	if u, err := store.GetUserByID(sess.UserID); err == nil {
		page.Email = u.Email
	}
	status := http.StatusOK
	if r.Method == http.MethodPost && r.PostForm.Has(loginCSRFField) {
		status = http.StatusForbidden
		page.Error = "Die Abmeldung ist abgelaufen. Bitte versuche es erneut."
	}
	renderAuthPage(w, r, status, page)
}

func (h *Handler) logoutFailed(w http.ResponseWriter, r *http.Request, store *Store, err error) {
	log.Printf("[iam.logout] tenant=%q: %v", store.TenantID(), err)
	RenderMessage(w, r, http.StatusInternalServerError, "Abmelden fehlgeschlagen",
		"Bitte versuche es später erneut.")
}
