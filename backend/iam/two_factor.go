package iam

import (
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// TOTP second factor of the hosted login (#33). After a correct password, a
// user with TOTP on gets a code page; the pending sign-in lives in
// two_factor_pending, named by the lk_2fa cookie, for five minutes. No auth
// code and no SSO session exist before a valid code or recovery code.

const twoFactorCookie = "lk_2fa"

// needsSecondFactor reports whether a correct password must be followed by a
// code: the instance switch is on and the user has TOTP on.
func (h *Handler) needsSecondFactor(store *Store, userID string) (bool, error) {
	if !h.TwoFactorEnabled {
		return false, nil
	}
	return store.TwoFactorActive(userID)
}

// authorizeFields are the hidden OIDC params of the hosted login forms.
func authorizeFields(q url.Values) []hiddenField {
	fields := make([]hiddenField, 0, len(authorizeParams))
	for _, k := range authorizeParams {
		fields = append(fields, hiddenField{k, q.Get(k)})
	}
	return fields
}

func setPendingCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	setCookie(w, twoFactorCookie, value, authCookiePath(tenantctx.SlugFromContext(r.Context())), maxAge)
}

// startSecondFactor answers a correct password of a TOTP user with the code
// page and a pending sign-in.
func (h *Handler) startSecondFactor(w http.ResponseWriter, r *http.Request, store *Store, user *User) {
	id, err := store.CreatePendingSignIn(user.ID)
	if err != nil {
		log.Printf("[iam.two_factor] pending sign-in tenant=%q: %v", store.TenantID(), err)
		authCtxFor(r).message(w, http.StatusInternalServerError, "login.failed", "try_again_moment")
		return
	}
	setPendingCookie(w, r, id, int(pendingSignInTTL.Seconds()))
	h.renderCodePage(w, r, http.StatusOK, "")
}

func (h *Handler) renderCodePage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	c := authCtxFor(r)
	c.render(w, status, twoFactorLoginData{
		Title:      c.t.get("2fa.title"),
		Heading:    c.t.get("2fa.title"),
		ClientName: h.clientName(r, r.Form),
		Error:      c.t.get(msg),
		Fields:     authorizeFields(r.Form),
		CSRF:       loginCSRFToken(w, r, tenantctx.SlugFromContext(r.Context())),
	})
}

// secondFactor serves the code form of a pending sign-in. AuthorizePOST
// validated the authorize params and the CSRF pair.
func (h *Handler) secondFactor(w http.ResponseWriter, r *http.Request, store *Store) {
	c, err := r.Cookie(twoFactorCookie)
	var userID string
	if err == nil {
		userID, err = store.PendingSignIn(c.Value)
	}
	if err != nil {
		if !errors.Is(err, http.ErrNoCookie) && !errors.Is(err, ErrNoPendingSignIn) {
			log.Printf("[iam.two_factor] pending lookup tenant=%q: %v", store.TenantID(), err)
		}
		setPendingCookie(w, r, "", -1)
		h.rerenderLogin(w, r, http.StatusUnauthorized, "2fa.expired", "")
		return
	}
	user, err := store.GetUserByID(userID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	// Both limits count the attempt before the code is checked, so parallel
	// requests cannot get more guesses.
	allowed, err := store.ReserveTwoFactorAttempt(user.ID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if !allowed {
		h.auditCodeFailure(store, user, "2fa=blocked")
		h.renderCodePage(w, r, http.StatusTooManyRequests, "2fa.blocked")
		return
	}
	attempt, err := store.ReservePendingAttempt(c.Value)
	if errors.Is(err, ErrNoPendingSignIn) {
		h.restartSignIn(w, r, user)
		return
	}
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	method, err := store.VerifySecondFactor(user.ID, r.PostFormValue("otp"))
	if errors.Is(err, ErrTwoFactorCode) {
		h.wrongCode(w, r, store, user, c.Value, attempt)
		return
	}
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}

	ended, err := store.DeletePendingSignIn(c.Value)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if !ended { // a parallel request discarded or completed this sign-in
		h.restartSignIn(w, r, user)
		return
	}
	setPendingCookie(w, r, "", -1)
	if err := store.ClearTwoFactorFailures(user.ID); err != nil {
		log.Printf("[iam.two_factor] clear failures tenant=%q: %v", store.TenantID(), err)
	}
	authTime := time.Now().Unix()
	sid := startSession(w, r, store, tenantctx.SlugFromContext(r.Context()), user.ID, authTime, h.SessionTTL, amrTOTP)
	if sid == "" {
		authCtxFor(r).message(w, http.StatusInternalServerError, "login.failed", "try_again_moment")
		return
	}
	if redirectWithCode(w, r, store, r.Form, user.ID, authTime, sid) {
		h.auditSignIn(store, user.ID, user.Email, "2fa="+method)
	}
}

// restartSignIn drops the pending cookie and asks for the password again.
func (h *Handler) restartSignIn(w http.ResponseWriter, r *http.Request, user *User) {
	setPendingCookie(w, r, "", -1)
	h.rerenderLogin(w, r, http.StatusUnauthorized, "2fa.restart", user.Email)
}

// wrongCode answers a wrong code, the attempt-th of its pending sign-in. The
// 5th discards the sign-in: the password must be entered again.
func (h *Handler) wrongCode(w http.ResponseWriter, r *http.Request, store *Store, user *User, pendingID string, attempt int) {
	h.auditCodeFailure(store, user, "2fa=wrong_code")
	if attempt >= maxPendingFailures {
		if _, err := store.DeletePendingSignIn(pendingID); err != nil {
			log.Printf("[iam.two_factor] discard pending tenant=%q: %v", store.TenantID(), err)
		}
		h.restartSignIn(w, r, user)
		return
	}
	if blocked, err := store.TwoFactorBlocked(user.ID); err == nil && blocked {
		h.renderCodePage(w, r, http.StatusTooManyRequests, "2fa.blocked")
		return
	}
	h.renderCodePage(w, r, http.StatusUnauthorized, "2fa.wrong")
}

// auditCodeFailure records a refused code like a failed password: the
// detail names the reason, never the code.
func (h *Handler) auditCodeFailure(store *Store, user *User, detail string) {
	h.recordAuthorizeAudit(store, audit.Entry{
		Actor:    user.Email,
		ActorID:  user.ID,
		Action:   audit.ActionLoginFailed,
		Target:   user.Email,
		TargetID: user.ID,
		Result:   audit.ResultFailure,
		Detail:   detail,
	})
}

// jsonSecondFactor checks the code that POST /login carries next to a correct
// password (#47). It returns how the user proved the second factor; with ok
// false it has written the refusal. The attempt limit is that of the hosted
// login and counts before the check, see secondFactor.
func (h *Handler) jsonSecondFactor(w http.ResponseWriter, store *Store, user *User, code string) (method string, ok bool) {
	fail := func(err error) (string, bool) {
		log.Printf("[iam.login] two-factor tenant=%q: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "two-factor check failed")
		return "", false
	}
	if code == "" {
		h.auditCodeFailure(store, user, "2fa=mfa_required")
		WriteError(w, http.StatusUnauthorized, "mfa_required", "this account signs in with a second factor; send otp or use the hosted login")
		return "", false
	}
	allowed, err := store.ReserveTwoFactorAttempt(user.ID)
	if err != nil {
		return fail(err)
	}
	if !allowed {
		h.auditCodeFailure(store, user, "2fa=blocked")
		WriteError(w, http.StatusTooManyRequests, "mfa_blocked", "too many wrong codes; try again later")
		return "", false
	}
	method, err = store.VerifySecondFactor(user.ID, code)
	if errors.Is(err, ErrTwoFactorCode) {
		h.auditCodeFailure(store, user, "2fa=wrong_code")
		WriteError(w, http.StatusUnauthorized, "invalid_otp", "wrong or already used code")
		return "", false
	}
	if err != nil {
		return fail(err)
	}
	if err := store.ClearTwoFactorFailures(user.ID); err != nil {
		log.Printf("[iam.two_factor] clear failures tenant=%q: %v", store.TenantID(), err)
	}
	return method, true
}

func (h *Handler) twoFactorFailed(w http.ResponseWriter, r *http.Request, store *Store, err error) {
	log.Printf("[iam.two_factor] tenant=%q: %v", store.TenantID(), err)
	authCtxFor(r).message(w, http.StatusInternalServerError, "login.failed", "try_again_moment")
}

// --- enrollment page ---

// TwoFactor serves /two-factor, where a signed-in user (SSO session) turns
// TOTP on or off. While TWO_FACTOR_ENABLED is off it answers 404.
func (h *Handler) TwoFactor(w http.ResponseWriter, r *http.Request) {
	if !h.TwoFactorEnabled {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		MethodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	c := authCtxFor(r)
	if err := r.ParseForm(); err != nil {
		c.message(w, http.StatusBadRequest, "2fa.title", "login.too_large")
		return
	}
	store := h.tenantStore(r)
	sess, err := presentedSession(r, store)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if sess == nil {
		c.message(w, http.StatusUnauthorized, "2fa.need_session", "2fa.need_session_body")
		return
	}
	user, err := store.GetUserByID(sess.UserID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if r.Method == http.MethodGet {
		h.twoFactorPage(w, r, store, user, http.StatusOK, "")
		return
	}
	if !validLoginCSRF(r) {
		h.twoFactorPage(w, r, store, user, http.StatusForbidden, "login.expired")
		return
	}
	switch r.PostFormValue("action") {
	case "enable":
		h.enableTwoFactor(w, r, store, user)
	case "disable":
		h.disableTwoFactor(w, r, store, user)
	default:
		h.twoFactorPage(w, r, store, user, http.StatusBadRequest, "")
	}
}

// twoFactorPage shows the setup (QR code and secret) or, with TOTP on, the
// turn-off form.
func (h *Handler) twoFactorPage(w http.ResponseWriter, r *http.Request, store *Store, user *User, status int, msg string) {
	c := authCtxFor(r)
	active, err := store.TwoFactorActive(user.ID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	page := twoFactorPageData{
		Title:   c.t.get("2fa.title"),
		Heading: c.t.get("2fa.title"),
		Error:   c.t.get(msg),
		CSRF:    loginCSRFToken(w, r, tenantctx.SlugFromContext(r.Context())),
	}
	if active {
		page.Mode, page.Intro = "active", c.t.get("2fa.active_intro")
		c.render(w, status, page)
		return
	}
	secret, err := store.StartTwoFactorEnrollment(user.ID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	svg, err := qrSVG(otpauthURI(c.brand.AppName, user.Email, secret))
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	page.Mode, page.Intro, page.Secret = "setup", c.t.get("2fa.setup_intro"), secret
	page.QR = template.HTML(svg) // numbers and fixed markup only
	c.render(w, status, page)
}

func (h *Handler) enableTwoFactor(w http.ResponseWriter, r *http.Request, store *Store, user *User) {
	codes, err := store.ConfirmTwoFactor(user.ID, r.PostFormValue("otp"))
	switch {
	case errors.Is(err, ErrTwoFactorCode):
		h.twoFactorPage(w, r, store, user, http.StatusBadRequest, "2fa.wrong")
		return
	case errors.Is(err, ErrTwoFactorActive):
		h.twoFactorPage(w, r, store, user, http.StatusOK, "")
		return
	case err != nil:
		h.twoFactorFailed(w, r, store, err)
		return
	}
	h.auditTwoFactor(store, user, audit.ActionTwoFactorEnable, audit.ResultSuccess, "")
	c := authCtxFor(r)
	c.render(w, http.StatusOK, twoFactorPageData{
		Title:         c.t.get("2fa.title"),
		Heading:       c.t.get("2fa.codes_heading"),
		Intro:         c.t.get("2fa.codes_intro"),
		Mode:          "codes",
		RecoveryCodes: codes,
	})
}

// disableTwoFactor turns TOTP off after a current code or a recovery code.
// Wrong codes count against the account like at sign-in.
func (h *Handler) disableTwoFactor(w http.ResponseWriter, r *http.Request, store *Store, user *User) {
	if allowed, err := store.ReserveTwoFactorAttempt(user.ID); err != nil || !allowed {
		if err != nil {
			h.twoFactorFailed(w, r, store, err)
			return
		}
		h.twoFactorPage(w, r, store, user, http.StatusTooManyRequests, "2fa.blocked")
		return
	}
	_, err := store.VerifySecondFactor(user.ID, r.PostFormValue("otp"))
	if errors.Is(err, ErrTwoFactorCode) {
		h.auditTwoFactor(store, user, audit.ActionTwoFactorDisable, audit.ResultFailure, "2fa=wrong_code")
		h.twoFactorPage(w, r, store, user, http.StatusUnauthorized, "2fa.wrong")
		return
	}
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if _, err := store.RemoveTwoFactor(user.ID); err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	h.auditTwoFactor(store, user, audit.ActionTwoFactorDisable, audit.ResultSuccess, "")
	authCtxFor(r).message(w, http.StatusOK, "2fa.off", "2fa.off_body")
}

func (h *Handler) auditTwoFactor(store *Store, user *User, action audit.Action, result audit.Result, detail string) {
	h.recordAuthorizeAudit(store, audit.Entry{
		Actor:    user.Email,
		ActorID:  user.ID,
		Action:   action,
		Target:   user.Email,
		TargetID: user.ID,
		Result:   result,
		Detail:   detail,
	})
}
