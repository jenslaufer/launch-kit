package iam

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// RegistrationPolicy controls whether public registration is allowed per tenant.
type RegistrationPolicy interface {
	IsRegistrationEnabled(tenantID string) (bool, error)
}

type Handler struct {
	Store            *Store
	Registry         *TokenRegistry
	Issuer           string
	PlatformTenantID string
	Registration     RegistrationPolicy // nil = registration always allowed
	Mailer           SendMailFunc
	AuditLog         *audit.Log
	// GoogleLoginEnabled renders the "Mit Google anmelden" button on the
	// Authorize form. False (the default) keeps the button hidden when no
	// Google OAuth client is configured.
	GoogleLoginEnabled bool
	// PasswordAttemptAllowed charges one password-change attempt to the
	// account. ChangePassword calls it after the token is verified, so a
	// forged token spends no budget. nil = no limit.
	PasswordAttemptAllowed func(tenantID, userID string) (allowed bool, retryAfter int)
	// IntrospectAllowed charges one /introspect call: to the client once it is
	// authenticated, else to the caller before the slow secret check ("" when
	// the client is unknown). nil = no limit.
	IntrospectAllowed func(r *http.Request, clientID string, authenticated bool) (allowed bool, retryAfter int)
	checkedSecrets    secretMemory
	// SessionTTL is the absolute lifetime of the SSO session a sign-in
	// starts (#352). 0 = DefaultSessionTTL.
	SessionTTL time.Duration
	// TwoFactorEnabled is the instance switch TWO_FACTOR_ENABLED (#33). Off,
	// every sign-in is password only, also for users who enrolled, and the
	// enrollment page answers 404.
	TwoFactorEnabled bool
}

// revokeRefreshTokenFn indirects (*Store).RevokeRefreshToken so that
// rotation-failure paths can be exercised in tests. Production uses the real
// method; refresh-token rotation and /revoke must abort when it returns an error.
var revokeRefreshTokenFn = (*Store).RevokeRefreshToken

// changeClientFn indirects (*Store).ChangeClientFrom so that tests can land a
// concurrent write between updateClient's read and its write.
var changeClientFn = (*Store).ChangeClientFrom

// SendMailFunc sends an email on behalf of a tenant. The tenantID lets the
// caller route via per-tenant SMTP with platform fallback. Used for password
// reset without depending on marketing package.
type SendMailFunc func(tenantID, to, subject, htmlBody string) error

func NewHandler(store *Store, registry *TokenRegistry, issuer string) *Handler {
	return &Handler{Store: store, Registry: registry, Issuer: issuer}
}

// tenantStore returns a store scoped to the request's tenant.
func (h *Handler) tenantStore(r *http.Request) *Store {
	return h.Store.ForTenant(tenantctx.FromContext(r.Context()))
}

// tenantTokens returns a TokenService for the request's tenant.
func (h *Handler) tenantTokens(r *http.Request) (*TokenService, error) {
	return h.Registry.ForTenant(tenantctx.FromContext(r.Context()), tenantctx.SlugFromContext(r.Context()))
}

// tenantIssuer returns the issuer URL for the request's tenant.
// This value is used as the JWT `iss` claim and OIDC discovery `issuer` field —
// it MUST stay stable; changing it invalidates all existing tokens.
func (h *Handler) tenantIssuer(r *http.Request) string {
	if slug := tenantctx.SlugFromContext(r.Context()); slug != "" {
		return h.Issuer + "/t/" + slug
	}
	return h.Issuer
}

// tenantAuthBase returns the URL prefix where auth endpoints are mounted for
// the request's tenant: tenantIssuer() + "/auth". Use for building URLs to
// endpoints like /authorize, /token, /jwks, /reset-password — NOT for the
// `iss` claim or discovery `issuer` field.
func (h *Handler) tenantAuthBase(r *http.Request) string {
	if slug := tenantctx.SlugFromContext(r.Context()); slug != "" {
		return h.Issuer + "/t/" + slug + "/auth"
	}
	return h.Issuer
}

// --- Helpers ---

func WriteJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func WriteError(w http.ResponseWriter, status int, err, desc string) {
	WriteJSON(w, status, ErrorResponse{Error: err, ErrorDescription: desc})
}

// WriteErrorWith writes an error body plus extra fields, such as the ids that
// block a delete. The admin API conventions live in docs/api.md (#471).
func WriteErrorWith(w http.ResponseWriter, status int, err, desc string, extra map[string]any) {
	body := map[string]any{"error": err, "error_description": desc}
	for k, v := range extra {
		body[k] = v
	}
	WriteJSON(w, status, body)
}

// MethodNotAllowed answers 405 method_not_allowed (#471).
func MethodNotAllowed(w http.ResponseWriter) {
	WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
}

// WriteList answers 200 with items as a JSON array; nil becomes [] (#471).
func WriteList[T any](w http.ResponseWriter, items []T) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, http.StatusOK, items)
}

// WriteTokenJSON writes a token response with cache headers per RFC 6749 §5.1.
func WriteTokenJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	WriteJSON(w, status, v)
}

var EmailRegex = regexp.MustCompile(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z]{2,})+$`)

// --- Handlers ---

// Commit is the git commit the binary was built from, set at build time via
// -ldflags "-X github.com/jenslaufer/launch-kit/iam.Commit=<sha>".
var Commit = "dev"

func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "commit": Commit})
}

// Register serves the hosted sign-up (GET form, urlencoded POST) and the
// JSON API (any other POST). Both only mail a verify link; the account is
// created when the link is used (VerifyEmail). The JSON answer is the same
// 202 for new and known addresses, so it reveals no accounts.
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet:
		h.SignupPage(w, r)
		return
	case r.Method == http.MethodPost && IsFormPost(r):
		h.SignupForm(w, r)
		return
	case r.Method != http.MethodPost:
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	ok, err := h.registrationOpen(r)
	if err != nil {
		log.Printf("[iam.register] registration policy tenant=%s: %v", tenantctx.FromContext(r.Context()), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "registration check failed")
		return
	}
	if !ok {
		WriteError(w, http.StatusForbidden, "registration_disabled", "public registration is disabled for this tenant")
		return
	}

	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
		ClientID string `json:"client_id"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}

	if len(req.Email) > 254 || !EmailRegex.MatchString(req.Email) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid email format")
		return
	}
	// The password is set behind the mail link. One sent here is still
	// checked, so old clients keep their errors, but never stored.
	if req.Password != "" {
		if err := h.tenantStore(r).CheckPassword(req.Password, "user"); err != nil {
			writePasswordError(w, r, err, true, "")
			return
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > maxSignupName {
		WriteError(w, http.StatusBadRequest, "invalid_request", "name required (at most 200 characters)")
		return
	}

	// If client_id provided, validate it exists in this tenant
	if req.ClientID != "" {
		store := h.tenantStore(r)
		_, err := store.GetClient(req.ClientID)
		if errors.Is(err, sql.ErrNoRows) {
			WriteError(w, http.StatusBadRequest, "invalid_request", "unknown client_id")
			return
		}
		if err != nil {
			log.Printf("[iam.register] client lookup tenant=%s: %v", store.TenantID(), err)
			WriteError(w, http.StatusInternalServerError, "server_error", "client lookup failed")
			return
		}
	}

	start := time.Now()
	h.sendSignupMail(r, authCtxFor(r).t, req.Email, name)
	padResponse(start)
	WriteJSON(w, http.StatusAccepted, map[string]string{"status": "verification_sent"})
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		ClientID string `json:"client_id"`
		OTP      string `json:"otp"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}
	otp := strings.TrimSpace(req.OTP)
	if otp != "" && req.ClientID != "" {
		// Apps leave the code to the hosted login (#47).
		WriteError(w, http.StatusBadRequest, "invalid_request", "otp cannot be combined with client_id; use the hosted login")
		return
	}

	store := h.tenantStore(r)

	// If client_id provided, validate it exists in this tenant
	audience := ""
	if req.ClientID != "" {
		_, err := store.GetClient(req.ClientID)
		if errors.Is(err, sql.ErrNoRows) {
			WriteError(w, http.StatusBadRequest, "invalid_request", "unknown client_id")
			return
		}
		if err != nil {
			log.Printf("[iam.login] client lookup tenant=%s: %v", store.TenantID(), err)
			WriteError(w, http.StatusInternalServerError, "server_error", "client lookup failed")
			return
		}
		audience = req.ClientID
	}

	user, err := store.AuthenticateUser(req.Email, req.Password)
	if err != nil {
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantctx.FromContext(r.Context()),
				Actor:    req.Email,
				Action:   audit.ActionLoginFailed,
				Target:   req.Email,
				Result:   audit.ResultFailure,
			})
		}
		WriteError(w, http.StatusUnauthorized, "invalid_grant", "invalid credentials")
		return
	}

	mfa, err := h.needsSecondFactor(store, user.ID)
	if err != nil {
		log.Printf("[iam.login] two-factor lookup tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "two-factor lookup failed")
		return
	}
	amr, detail := amrPassword, ""
	if mfa {
		method, ok := h.jsonSecondFactor(w, store, user, otp)
		if !ok {
			return
		}
		amr, detail = amrTOTP, "2fa="+method
	}

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}

	if audience == "" {
		audience = ts.Issuer()
	}

	tenantID := tenantctx.FromContext(r.Context())
	accessToken, err := ts.CreateAccessToken(user, audience, tenantID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create access token")
		return
	}

	authTime := time.Now().Unix()
	idToken, err := ts.CreateIDTokenAMR(user, audience, "", tenantID, authTime, amr)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create id token")
		return
	}

	// #215: only issue a refresh token when the caller proves which client
	// it belongs to. A client-less refresh token would be rotatable by any
	// origin under the wildcard CORS allow-list added in #213.
	var refreshToken string
	if req.ClientID != "" {
		refreshToken, err = store.CreateRefreshToken(req.ClientID, user.ID, "openid profile email", authTime, "")
		if err != nil {
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to create refresh token")
			return
		}
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantID,
			Actor:    user.Email,
			ActorID:  user.ID,
			Action:   audit.ActionLoginSuccess,
			Target:   user.Email,
			TargetID: user.ID,
			Result:   audit.ResultSuccess,
			Detail:   detail,
		})
	}

	WriteTokenJSON(w, http.StatusOK, TokenResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    3600,
		RefreshToken: refreshToken,
		IDToken:      idToken,
	})
}

// AuthorizeGET validates the request before any redirect, then answers with a
// code when the browser's SSO session satisfies prompt and max_age, else with
// the login form (#352).
func (h *Handler) AuthorizeGET(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	store := h.tenantStore(r)
	desc, err := validateAuthorize(store, q)
	if err != nil {
		log.Printf("[iam.authorize] client lookup tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "client lookup failed")
		return
	}
	if desc != "" {
		invalidAuthorizeLink(w, r, desc)
		return
	}
	if rt := q.Get("response_type"); rt != "code" {
		invalidAuthorizeLink(w, r, "response_type must be code")
		return
	}
	pol, ok := parseSessionPolicy(q)
	if !ok {
		redirectToClient(w, r, q.Get("redirect_uri"), "error", "invalid_request", q.Get("state"))
		return
	}
	sess, err := presentedSession(r, store)
	if err != nil {
		log.Printf("[iam.authorize] session lookup tenant=%q: %v", store.TenantID(), err)
		if pol.none {
			redirectToClient(w, r, q.Get("redirect_uri"), "error", "server_error", q.Get("state"))
			return
		}
	}
	if pol.accepts(sess) {
		if redirectWithCode(w, r, store, q, sess.UserID, sess.AuthTime, sess.ID) {
			var email string
			if u, err := store.GetUserByID(sess.UserID); err == nil {
				email = u.Email
			} else {
				log.Printf("[iam.authorize] audit user lookup tenant=%q: %v", store.TenantID(), err)
			}
			h.auditSignIn(store, sess.UserID, email, "sso=session")
		}
		return
	}
	if pol.none {
		redirectToClient(w, r, q.Get("redirect_uri"), "error", "login_required", q.Get("state"))
		return
	}
	c := authCtxFor(r)
	c.render(w, http.StatusOK, h.loginPage(w, r, c, q))
}

// auditSignIn records a hosted sign-in that issued a code: the password form
// (no detail, like POST /login) or the SSO session without the form
// (sso=session, #360).
func (h *Handler) auditSignIn(store *Store, userID, email, detail string) {
	h.recordAuthorizeAudit(store, audit.Entry{
		Actor:    email,
		ActorID:  userID,
		Action:   audit.ActionLoginSuccess,
		Target:   email,
		TargetID: userID,
		Result:   audit.ResultSuccess,
		Detail:   detail,
	})
}

// recordAuthorizeAudit writes e for the store's tenant; a failed write is
// logged and never blocks the sign-in.
func (h *Handler) recordAuthorizeAudit(store *Store, e audit.Entry) {
	if h.AuditLog == nil {
		return
	}
	e.TenantID = store.TenantID()
	if err := h.AuditLog.Record(e); err != nil {
		log.Printf("[iam.authorize] audit %s tenant=%q: %v", e.Action, store.TenantID(), err)
	}
}

// loginPage builds the hosted login form from the OIDC params q. AuthorizeGET
// renders it as is; a failed AuthorizePOST re-renders it with an error, so both
// carry the same heading, hidden fields, CSRF token and Google button.
func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request, c authCtx, q url.Values) loginPageData {
	// The subtitle names the app the user signs into (the OIDC client's
	// Name); h1 names the action. Both callers validated the client; a client
	// without a name gets no subtitle.
	clientName := h.clientName(r, q)

	// "Mit Google anmelden" button — only when a Google OAuth client is
	// configured. It carries the same OIDC params to /auth/google/start so the
	// callback can finish the code flow for this client.
	var googleURL string
	if h.GoogleLoginEnabled {
		passthrough := url.Values{}
		for _, k := range []string{"client_id", "redirect_uri", "state", "scope", "nonce", "code_challenge", "code_challenge_method", "prompt", "max_age"} {
			if v := q.Get(k); v != "" {
				passthrough.Set(k, v)
			}
		}
		googleURL = h.tenantAuthBase(r) + "/google/start?" + passthrough.Encode()
	}

	return loginPageData{
		Title:      c.t.get("sign_in"),
		Heading:    c.t.get("sign_in"),
		ClientName: clientName,
		GoogleURL:  googleURL,
		ForgotURL:  withAuthorizeQuery(h.tenantAuthBase(r)+"/forgot-password", q),
		SignupURL:  h.signupURL(r, q),
		Fields:     authorizeFields(q),
		CSRF:       loginCSRFToken(w, r, tenantctx.SlugFromContext(r.Context())),
	}
}

// clientName is the name of the client q names, or "" for none.
func (h *Handler) clientName(r *http.Request, q url.Values) string {
	if cid := q.Get("client_id"); cid != "" {
		if c, err := h.tenantStore(r).GetClient(cid); err == nil {
			return c.Name
		}
	}
	return ""
}

// signupURL links the login page to the hosted sign-up with the authorize
// query, only while the tenant takes registrations.
func (h *Handler) signupURL(r *http.Request, q url.Values) string {
	ok, err := h.registrationOpen(r)
	if err != nil {
		log.Printf("[iam.authorize] registration policy tenant=%s: %v", tenantctx.FromContext(r.Context()), err)
	}
	if !ok {
		return ""
	}
	return withAuthorizeQuery(h.tenantAuthBase(r)+"/register", q)
}

// authorizeParams are the OIDC params of the hosted login. Password recovery
// carries them from the login page through the reset mail back to the app
// login (#340).
var authorizeParams = []string{"client_id", "redirect_uri", "state", "scope", "nonce", "code_challenge", "code_challenge_method", "response_type"}

// withAuthorizeQuery appends the non-empty authorize params of q to u. Other
// keys (credentials of a failed sign-in) never reach the URL.
func withAuthorizeQuery(u string, q url.Values) string {
	keep := url.Values{}
	for _, k := range authorizeParams {
		if v := q.Get(k); v != "" {
			keep.Set(k, v)
		}
	}
	if len(keep) == 0 {
		return u
	}
	return u + "?" + keep.Encode()
}

// appLoginURL links a finished reset back to the app's hosted login — only
// for a client of this tenant whose redirect_uri is registered, else "". A
// link, never a redirect: the page vouches for no foreign redirect_uri.
func (h *Handler) appLoginURL(r *http.Request) string {
	q := r.URL.Query()
	client, err := h.tenantStore(r).GetClient(q.Get("client_id"))
	if err != nil || !isValidRedirectURI(client, q.Get("redirect_uri")) {
		return ""
	}
	return withAuthorizeQuery(h.tenantAuthBase(r)+"/authorize", q)
}

// invalidAuthorizeLink rejects a broken authorize request: browsers get a
// page in the tenant's language, API callers the unchanged OAuth JSON.
func invalidAuthorizeLink(w http.ResponseWriter, r *http.Request, desc string) {
	if IsBrowserForm(r) {
		authCtxFor(r).message(w, http.StatusBadRequest, "login.blocked", "login.bad_link")
		return
	}
	WriteError(w, http.StatusBadRequest, "invalid_request", desc)
}

func (h *Handler) AuthorizePOST(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	if err := r.ParseForm(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			// ParseForm only reads urlencoded bodies, so this is a browser form.
			authCtxFor(r).message(w, http.StatusRequestEntityTooLarge, "login.blocked", "login.too_large")
			return
		}
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}

	// Credentials only from the POST body: the rate limiter's per-account
	// key reads the body, and query strings end up in access logs.
	email := r.PostFormValue("email")
	password := r.PostFormValue("password")

	store := h.tenantStore(r)
	desc, err := validateAuthorize(store, r.Form)
	if err != nil {
		log.Printf("[iam.authorize] client lookup tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "client lookup failed")
		return
	}
	if desc != "" {
		invalidAuthorizeLink(w, r, desc)
		return
	}

	// Login CSRF (#352): without the form's token another site could sign the
	// browser in to the attacker's account — and the SSO session would carry
	// that account into every app of the tenant.
	if !validLoginCSRF(r) {
		h.rerenderLogin(w, r, http.StatusForbidden, "login.expired", email)
		return
	}

	// The code form of a pending sign-in (#33) posts here too.
	if h.TwoFactorEnabled && r.PostFormValue("step") == "two_factor" {
		h.secondFactor(w, r, store)
		return
	}

	user, err := store.AuthenticateUser(email, password)
	if err != nil {
		h.rejectPassword(w, r, store, email)
		return
	}
	mfa, err := h.needsSecondFactor(store, user.ID)
	if err != nil {
		h.twoFactorFailed(w, r, store, err)
		return
	}
	if mfa {
		h.startSecondFactor(w, r, store, user)
		return
	}

	authTime := time.Now().Unix()
	sid := startSession(w, r, store, tenantctx.SlugFromContext(r.Context()), user.ID, authTime, h.SessionTTL, amrPassword)
	if sid == "" {
		authCtxFor(r).message(w, http.StatusInternalServerError, "login.failed", "try_again_moment")
		return
	}
	if redirectWithCode(w, r, store, r.Form, user.ID, authTime, sid) {
		h.auditSignIn(store, user.ID, user.Email, "")
	}
}

// sessionAMR looks up how the sign-in behind a code or refresh token was
// made, for the ID token's amr. A store failure answers 500.
func sessionAMR(w http.ResponseWriter, store *Store, sessionID string) ([]string, bool) {
	amr, err := store.SessionAMR(sessionID)
	if err != nil {
		log.Printf("[iam.token] session amr tenant=%q: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "session lookup failed")
		return nil, false
	}
	return amr, true
}

// rejectPassword audits a failed password sign-in like POST /login and shows
// the form again. One message for unknown email and wrong password, so the
// page leaks neither (#299).
func (h *Handler) rejectPassword(w http.ResponseWriter, r *http.Request, store *Store, email string) {
	h.recordAuthorizeAudit(store, audit.Entry{
		Actor:  email,
		Action: audit.ActionLoginFailed,
		Target: email,
		Result: audit.ResultFailure,
	})
	h.rerenderLogin(w, r, http.StatusUnauthorized, "login.wrong", email)
}

// rerenderLogin answers a failed POST /authorize with the form again: the
// error (a text key), the typed email and the hidden OIDC fields.
func (h *Handler) rerenderLogin(w http.ResponseWriter, r *http.Request, status int, msg, email string) {
	c := authCtxFor(r)
	page := h.loginPage(w, r, c, r.Form)
	page.Error = c.t.get(msg)
	page.Email = email
	c.render(w, status, page)
}

func (h *Handler) Authorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.AuthorizeGET(w, r)
	case http.MethodPost:
		h.AuthorizePOST(w, r)
	default:
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
}

func (h *Handler) Token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	if err := r.ParseForm(); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}

	grantType := r.FormValue("grant_type")

	switch grantType {
	case "authorization_code":
		h.tokenAuthorizationCode(w, r)
	case "refresh_token":
		h.tokenRefreshToken(w, r)
	case "client_credentials":
		h.tokenClientCredentials(w, r)
	default:
		WriteError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code, refresh_token, or client_credentials")
	}
}

// extractClientCredentials reads client_id and client_secret from form values
// or from the HTTP Basic Authorization header (client_secret_basic).
func extractClientCredentials(r *http.Request) (clientID, clientSecret string) {
	clientID = r.FormValue("client_id")
	clientSecret = r.FormValue("client_secret")
	if clientID != "" {
		return clientID, clientSecret
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Basic ") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
		if err == nil {
			if idx := strings.IndexByte(string(decoded), ':'); idx >= 0 {
				clientID = string(decoded[:idx])
				clientSecret = string(decoded[idx+1:])
			}
		}
	}
	return clientID, clientSecret
}

func (h *Handler) tokenClientCredentials(w http.ResponseWriter, r *http.Request) {
	clientID, clientSecret := extractClientCredentials(r)
	if clientID == "" || clientSecret == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "client_id and client_secret required")
		return
	}

	store := h.tenantStore(r)
	client, err := store.GetClient(clientID)
	if err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
		return
	}

	// Public clients (token_endpoint_auth_method=none) are excluded from this
	// grant by RFC 6749 §4.4; without the explicit check they are rejected
	// only incidentally, because an empty SecretHash never validates.
	if client.Public {
		WriteError(w, http.StatusBadRequest, "unauthorized_client", "public clients cannot use the client_credentials grant")
		return
	}

	if !store.ValidateClientSecret(client, clientSecret) {
		WriteError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
		return
	}

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}

	tenantID := tenantctx.FromContext(r.Context())
	var caps []string
	// tenant:create only means something in the platform tenant (#373).
	if h.PlatformTenantID != "" && tenantID == h.PlatformTenantID {
		if client.CanCreateTenants {
			caps = []string{"tenant:create"}
		}
		// The claim tells the client what it may do; the checks read the
		// stored capabilities again on every request (#35).
		stored, err := store.ClientCapabilities(clientID)
		if err != nil {
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to load client capabilities")
			return
		}
		caps = append(caps, stored...)
	}
	accessToken, err := ts.CreateServiceToken(clientID, clientID, tenantID, caps)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create access token")
		return
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantID,
			Actor:    clientID,
			ActorID:  clientID,
			Action:   audit.ActionTokenCreate,
			Target:   clientID,
			TargetID: clientID,
			Result:   audit.ResultSuccess,
			Detail:   "grant_type=client_credentials",
		})
	}

	WriteTokenJSON(w, http.StatusOK, TokenResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   3600,
	})
}

func (h *Handler) tokenAuthorizationCode(w http.ResponseWriter, r *http.Request) {
	code := r.FormValue("code")
	redirectURI := r.FormValue("redirect_uri")
	codeVerifier := r.FormValue("code_verifier")
	clientID, clientSecret := extractClientCredentials(r)

	store := h.tenantStore(r)
	ac, err := store.ConsumeAuthCode(code)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
		return
	}

	// Verify client
	if clientID != "" && clientID != ac.ClientID {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "client_id mismatch")
		return
	}

	// Verify redirect_uri
	if redirectURI != ac.RedirectURI {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}

	// Load the client first — auth method depends on whether it's public or
	// confidential. Treat a missing client as a generic invalid_grant; don't
	// leak which arm of the check failed.
	client, err := store.GetClient(ac.ClientID)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "unknown client")
		return
	}

	if client.Public {
		// Public client (token_endpoint_auth_method=none): PKCE is mandatory.
		// A secret, if presented, is ignored — public clients have none.
		if ac.CodeChallenge == "" {
			WriteError(w, http.StatusBadRequest, "invalid_grant", "PKCE required for public clients")
			return
		}
		if codeVerifier == "" {
			WriteError(w, http.StatusBadRequest, "invalid_grant", "code_verifier required")
			return
		}
		if !VerifyPKCE(codeVerifier, ac.CodeChallenge, ac.CodeChallengeMethod) {
			WriteError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
	} else {
		// Confidential client: client_secret is required on every token request.
		// PKCE, if used, is an additional check — never a substitute for the
		// secret (fixes #216).
		if clientSecret == "" {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "client_secret required for confidential clients")
			return
		}
		if !store.ValidateClientSecret(client, clientSecret) {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return
		}
		if ac.CodeChallenge != "" {
			if codeVerifier == "" {
				WriteError(w, http.StatusBadRequest, "invalid_grant", "code_verifier required")
				return
			}
			if !VerifyPKCE(codeVerifier, ac.CodeChallenge, ac.CodeChallengeMethod) {
				WriteError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
				return
			}
		}
	}

	if sessionEnded(w, store, ac.SessionID, "") {
		return
	}

	user, err := store.GetUserByID(ac.UserID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "user not found")
		return
	}

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}

	amr, ok := sessionAMR(w, store, ac.SessionID)
	if !ok {
		return
	}

	tenantID := tenantctx.FromContext(r.Context())
	accessToken, err := ts.CreateAccessToken(user, ac.ClientID, tenantID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create access token")
		return
	}

	idToken, err := ts.CreateIDTokenAMR(user, ac.ClientID, ac.Nonce, tenantID, ac.AuthTime, amr)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create id token")
		return
	}

	refreshToken, err := store.CreateRefreshToken(ac.ClientID, user.ID, ac.Scope, ac.AuthTime, ac.SessionID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create refresh token")
		return
	}

	WriteTokenJSON(w, http.StatusOK, TokenResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    3600,
		RefreshToken: refreshToken,
		IDToken:      idToken,
	})
}

func (h *Handler) tokenRefreshToken(w http.ResponseWriter, r *http.Request) {
	token := r.FormValue("refresh_token")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "refresh_token required")
		return
	}

	clientID, clientSecret := extractClientCredentials(r)

	store := h.tenantStore(r)
	rt, err := store.ValidateRefreshToken(token)
	if errors.Is(err, ErrInvalidRefreshToken) {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired refresh token")
		return
	}
	if err != nil {
		log.Printf("[iam.token] refresh token lookup tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "refresh token lookup failed")
		return
	}

	// #215: strict client binding. Every refresh token must be tied to a
	// client_id, and the caller must present the same one. Legacy tokens
	// with empty ClientID (issued before the fix) are no longer rotatable —
	// users must re-authenticate. Without this, a token stolen via XSS on
	// one origin could be rotated through /auth/token by any client_id
	// under the CORS wildcard added in #213.
	if rt.ClientID == "" || clientID == "" || clientID != rt.ClientID {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "client mismatch")
		return
	}

	// GH-295: authenticate confidential clients before touching the token.
	// Load the client and, if not public, require a valid client_secret —
	// mirrors tokenAuthorizationCode. Runs BEFORE revokeRefreshTokenFn so a
	// failed auth doesn't burn the legitimate user's token.
	client, err := store.GetClient(rt.ClientID)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_grant", "unknown client")
		return
	}
	if !client.Public {
		if clientSecret == "" {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "client_secret required for confidential clients")
			return
		}
		if !store.ValidateClientSecret(client, clientSecret) {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return
		}
	}

	if sessionEnded(w, store, rt.SessionID, token) {
		return
	}

	// Revoke old refresh token atomically. RevokeRefreshToken's UPDATE only
	// matches a still-live row (revoked = 0), so it doubles as the single-use
	// claim: two concurrent replays of the same token both clear the read above,
	// but exactly one wins the conditional write. The loser sees ErrTokenNotFound
	// and is rejected as invalid_grant — closing the TOCTOU replay window (#247)
	// instead of minting a second token pair. Any other error means the old token
	// may still be live, so we must NOT issue a new one; abort with 500.
	if err := revokeRefreshTokenFn(store, token); err != nil {
		if errors.Is(err, ErrTokenNotFound) {
			WriteError(w, http.StatusBadRequest, "invalid_grant", "refresh token already used")
			return
		}
		log.Printf("[iam.token] refresh rotation aborted: revoke failed tenant=%q: %v",
			tenantctx.FromContext(r.Context()), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to rotate refresh token")
		return
	}

	user, err := store.GetUserByID(rt.UserID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "user not found")
		return
	}

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}

	audience := rt.ClientID
	if audience == "" {
		audience = ts.issuer
	}

	tenantID := tenantctx.FromContext(r.Context())
	accessToken, err := ts.CreateAccessToken(user, audience, tenantID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create access token")
		return
	}

	amr, ok := sessionAMR(w, store, rt.SessionID)
	if !ok {
		return
	}
	// OIDC Core §12.2: a refreshed ID token keeps the original auth_time,
	// and the methods of that sign-in.
	idToken, err := ts.CreateIDTokenAMR(user, audience, "", tenantID, rt.AuthTime, amr)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create id token")
		return
	}

	// #353: the rotated token stays bound to the session, so logout revokes it.
	newRefreshToken, err := store.CreateRefreshToken(rt.ClientID, user.ID, rt.Scope, rt.AuthTime, rt.SessionID)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create refresh token")
		return
	}

	WriteTokenJSON(w, http.StatusOK, TokenResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    3600,
		RefreshToken: newRefreshToken,
		IDToken:      idToken,
	})
}

func (h *Handler) UserInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "Bearer token required")
		return
	}
	tokenStr := strings.TrimPrefix(auth, "Bearer ")

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}

	claims, err := ts.ValidateAccessToken(tokenStr, "")
	if err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "invalid or expired token")
		return
	}

	sub, _ := claims["sub"].(string)
	store := h.tenantStore(r)
	user, err := store.GetUserByID(sub)
	if err != nil {
		WriteError(w, http.StatusNotFound, "invalid_request", "user not found")
		return
	}

	WriteJSON(w, http.StatusOK, UserInfoResponse{
		Sub:           user.ID,
		Email:         user.Email,
		EmailVerified: user.EmailVerified,
		Name:          user.Name,
		Role:          user.Role,
	})
}

func (h *Handler) JWKS(w http.ResponseWriter, r *http.Request) {
	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return
	}
	data, err := ts.JWKSBytes()
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to generate JWKS")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (h *Handler) Discovery(w http.ResponseWriter, r *http.Request) {
	issuer := h.tenantIssuer(r)
	authBase := h.tenantAuthBase(r)
	doc := OIDCDiscovery{
		Issuer:                            issuer,
		AuthorizationEndpoint:             authBase + "/authorize",
		TokenEndpoint:                     authBase + "/token",
		UserinfoEndpoint:                  authBase + "/userinfo",
		JwksURI:                           authBase + "/jwks",
		RevocationEndpoint:                authBase + "/revoke",
		IntrospectionEndpoint:             authBase + "/introspect",
		IntrospectionAuthMethods:          []string{"client_secret_post", "client_secret_basic"},
		EndSessionEndpoint:                authBase + "/logout",
		RegistrationEndpoint:              authBase + "/clients",
		ScopesSupported:                   []string{"openid", "profile", "email"},
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token", "client_credentials"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{"RS256"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_post", "client_secret_basic", "none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		ClaimsSupported:                   []string{"sub", "iss", "aud", "exp", "iat", "auth_time", "nonce", "email", "email_verified", "name", "role", "tid", "amr"},
	}
	WriteJSON(w, http.StatusOK, doc)
}

func (h *Handler) Revoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	if err := r.ParseForm(); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}

	token := r.FormValue("token")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}

	store := h.tenantStore(r)

	// An unknown, revoked or expired token leaves rt nil and skips the client
	// checks below; the revoke is then a no-op or flips an expired row. A failed
	// lookup answers 500, since the token might be live (#359).
	rt, err := store.ValidateRefreshToken(token)
	if err != nil && !errors.Is(err, ErrInvalidRefreshToken) {
		log.Printf("[iam.revoke] token lookup tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "token lookup failed")
		return
	}

	// P0-07: Require client authentication when token is bound to a client
	clientID, clientSecret := extractClientCredentials(r)
	if clientID != "" {
		client, err := store.GetClient(clientID)
		if err != nil {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
			return
		}
		if !store.ValidateClientSecret(client, clientSecret) {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return
		}

		// P0-08: Client can only revoke own tokens
		if rt != nil && rt.ClientID != "" && rt.ClientID != clientID {
			// Token belongs to another client — return 200 without revoking (RFC 7009)
			WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
	} else {
		// No client credentials — only allow if token is not bound to a client
		if rt != nil && rt.ClientID != "" {
			WriteError(w, http.StatusUnauthorized, "invalid_client", "client authentication required")
			return
		}
	}

	// Surface a genuine revocation failure rather than swallowing it: reporting
	// 200 would tell the caller the token is dead while it stays live. An
	// unknown or already-revoked token (ErrTokenNotFound) is NOT a failure —
	// RFC 7009 requires a 200 no-op there — so only a real store error escalates
	// to 500. Discriminate via errors.Is, not message matching (#247).
	if err := revokeRefreshTokenFn(store, token); err != nil && !errors.Is(err, ErrTokenNotFound) {
		log.Printf("[iam.revoke] revocation failed tenant=%q: %v",
			tenantctx.FromContext(r.Context()), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to revoke token")
		return
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantctx.FromContext(r.Context()),
			Action:   audit.ActionLogout,
			Result:   audit.ResultSuccess,
		})
	}

	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) CreateClient(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	var req struct {
		Name                   string   `json:"name"`
		RedirectURIs           []string `json:"redirect_uris"`
		Public                 bool     `json:"public"`
		CanCreateTenants       bool     `json:"can_create_tenants"`
		CanUseAdminAPI         bool     `json:"can_use_admin_api"`
		PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris"`
		APIKeyScopes           []string `json:"api_key_scopes"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}

	if req.Name == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "name required")
		return
	}
	if len(req.RedirectURIs) == 0 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "at least one redirect_uri required")
		return
	}
	if !validClientURIs(w, req.RedirectURIs, req.PostLogoutRedirectURIs) {
		return
	}
	if !h.validTenantCapability(w, r, req.Public, req.CanCreateTenants) || !validAdminAPIGrant(w, req.Public, req.CanUseAdminAPI) || !validAPIKeyScopes(w, req.Public, req.APIKeyScopes) {
		return
	}

	store := h.tenantStore(r)
	client := &Client{
		Name:                   req.Name,
		RedirectURIs:           req.RedirectURIs,
		Public:                 req.Public,
		CanCreateTenants:       req.CanCreateTenants,
		CanUseAdminAPI:         req.CanUseAdminAPI,
		PostLogoutRedirectURIs: req.PostLogoutRedirectURIs,
		APIKeyScopes:           req.APIKeyScopes,
	}
	secret, err := store.AddClient(client)
	if err != nil {
		log.Printf("[iam.clients] create failed tenant=%q client=%q: %v", store.TenantID(), client.ID, err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to create client")
		return
	}
	h.auditAdmin(r, admin, audit.ActionClientCreate, client.Name, client.ID, fmt.Sprintf("public=%t can_create_tenants=%t can_use_admin_api=%t redirect_uris=%v api_key_scopes=%v",
		client.Public, client.CanCreateTenants, client.CanUseAdminAPI, client.RedirectURIs, client.APIKeyScopes))

	WriteTokenJSON(w, http.StatusCreated, ClientCreateResponse{
		ClientID:               client.ID,
		ClientSecret:           secret,
		Name:                   client.Name,
		RedirectURIs:           client.RedirectURIs,
		Public:                 client.Public,
		CanCreateTenants:       client.CanCreateTenants,
		CanUseAdminAPI:         client.CanUseAdminAPI,
		PostLogoutRedirectURIs: client.PostLogoutRedirectURIs,
		APIKeyScopes:           client.APIKeyScopes,
	})
}

// validAPIKeyScopes checks a client's api_key_scopes, writing the 400.
func validAPIKeyScopes(w http.ResponseWriter, public bool, scopes []string) bool {
	if err := CheckAPIKeyScopes(public, scopes); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	return true
}

// validAdminAPIGrant rejects can_use_admin_api on a public client, writing the
// 400: only client_credentials tokens use it, and a public client gets none.
func validAdminAPIGrant(w http.ResponseWriter, public, canUseAdminAPI bool) bool {
	if canUseAdminAPI && public {
		WriteError(w, http.StatusBadRequest, "invalid_request", "can_use_admin_api requires a confidential client")
		return false
	}
	return true
}

// validTenantCapability rejects can_create_tenants where it could never work,
// writing the 400: tenant:create only takes effect on client_credentials
// tokens of the platform tenant (#364).
func (h *Handler) validTenantCapability(w http.ResponseWriter, r *http.Request, public, canCreateTenants bool) bool {
	if !canCreateTenants {
		return true
	}
	if public {
		WriteError(w, http.StatusBadRequest, "invalid_request", "can_create_tenants requires a confidential client")
		return false
	}
	if h.PlatformTenantID == "" || tenantctx.FromContext(r.Context()) != h.PlatformTenantID {
		WriteError(w, http.StatusBadRequest, "invalid_request", "can_create_tenants is only allowed in the platform tenant")
		return false
	}
	return true
}

// validClientURIs rejects a redirect_uris or post_logout_redirect_uris entry
// that is no absolute URI or uses a script scheme, writing the 400.
func validClientURIs(w http.ResponseWriter, redirect, postLogout []string) bool {
	return validURIs(w, "redirect_uri", redirect) && validURIs(w, "post_logout_redirect_uri", postLogout)
}

func validURIs(w http.ResponseWriter, field string, uris []string) bool {
	for _, u := range uris {
		if !ValidRedirectTarget(u) {
			WriteError(w, http.StatusBadRequest, "invalid_request", "invalid "+field+": "+u)
			return false
		}
	}
	return true
}

// ValidRedirectTarget reports whether uri may be registered as a redirect
// target (RFC 6749 §3.1.2, RFC 8252, RFC 9700): no fragment; no script, file,
// socket, ftp, intent, blob, filesystem, about or browser-internal (chrome,
// edge, brave, opera, chrome-extension) scheme; https with a host;
// http only to loopback; any other scheme with a host, or reverse-domain style
// with a path and no host for native apps (com.example.app:/cb). Tenant import
// applies the same rule.
func ValidRedirectTarget(uri string) bool {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme == "" || strings.Contains(uri, "#") {
		return false
	}
	switch u.Scheme {
	case "javascript", "data", "vbscript", "file", "blob", "filesystem", "about",
		"intent", "ftp", "ws", "wss", "chrome", "edge", "brave", "opera", "chrome-extension":
		return false
	case "https":
		return u.Hostname() != ""
	case "http":
		return isLoopbackHost(u.Hostname())
	}
	return u.Hostname() != "" || (u.Host == "" && strings.HasPrefix(u.Path, "/") && strings.Contains(u.Scheme, "."))
}

func isLoopbackHost(h string) bool {
	return strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1"
}

// --- Admin ---

// validateTenantAccess checks that the token's tenant matches the request tenant
// or that the token belongs to a platform admin. Writes a 403 and returns false on mismatch.
func validateTenantAccess(platformTenantID, tokenTenantID string, r *http.Request, w http.ResponseWriter) bool {
	requestTenantID := tenantctx.FromContext(r.Context())
	isPlatformAdmin := platformTenantID != "" && tokenTenantID == platformTenantID
	if tokenTenantID != requestTenantID && !isPlatformAdmin {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "token tenant mismatch")
		return false
	}
	return true
}

// authenticateAdminToken extracts and validates the Bearer access token shared by
// the three admin guards. It parses the tid claim to locate the tenant's signing
// key, loads that key, and validates the token and its admin audience
// (hasAdminAudience), returning the validated claims and
// the token's tenant id. On any failure it writes the matching error response and
// returns ok=false.
//
// When useRequestSlug is true, the routed tenant's slug is passed to ForTenant as a
// cold-cache hint whenever it matches the token's tenant (#218 cold-cache fix);
// the cross-tenant guards pass false so the registry's SlugFor callback resolves
// the slug instead. That slug feeds the issuer used for validation, so it must stay
// identical per caller — this is not a behavior-neutral parameter.
func authenticateAdminToken(registry *TokenRegistry, useRequestSlug bool, w http.ResponseWriter, r *http.Request) (map[string]interface{}, string, bool) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "Bearer token required")
		return nil, "", false
	}
	tokenStr := strings.TrimPrefix(auth, "Bearer ")

	// Extract tid to find the correct signing key (a platform admin's token
	// is signed with the platform tenant's key, not the request tenant's key).
	tokenTenantID, _ := extractClaim(tokenStr, "tid").(string)
	if tokenTenantID == "" {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "token has no tenant claim")
		return nil, "", false
	}

	// Pass the request slug when the token's tenant matches the routed tenant
	// (#218 cold-cache fix). Otherwise the registry's SlugFor callback resolves it.
	slug := ""
	if useRequestSlug && tenantctx.FromContext(r.Context()) == tokenTenantID {
		slug = tenantctx.SlugFromContext(r.Context())
	}
	ts, err := registry.ForTenant(tokenTenantID, slug)
	if errors.Is(err, ErrUnknownTenant) {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "invalid token")
		return nil, "", false
	}
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return nil, "", false
	}

	claims, err := ts.ValidateAccessToken(tokenStr, "")
	if err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "invalid or expired token")
		return nil, "", false
	}
	if !hasAdminAudience(claims, ts.Issuer()) {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "audience not accepted by the admin API")
		return nil, "", false
	}
	return claims, tokenTenantID, true
}

// hasAdminAudience reports whether a validated token was issued for the admin
// API (#429). A user token must name the tenant issuer as its only audience:
// password login without client_id mints it, as the admin UI does. A token
// for an app (aud = client_id, also after refresh) is refused, so a leaked app
// token cannot be replayed against admin endpoints. A service token keeps its
// own client_id as audience, as /token mints it. The audience must be single:
// jwt.WithAudience would accept an array if any entry matched, i.e. a token
// shared with an app.
func hasAdminAudience(claims jwt.MapClaims, issuer string) bool {
	want := issuer
	if typ, _ := claims["type"].(string); typ == "client_credentials" {
		want, _ = claims["sub"].(string)
	}
	aud, err := claims.GetAudience()
	return err == nil && want != "" && len(aud) == 1 && aud[0] == want
}

// CheckAdmin validates the Bearer token and checks the admin role.
// Returns the admin User and true on success, writes an error and returns false on failure.
// Platform admins (token tid == platformTenantID) may access any tenant's admin endpoints.
// Used by both IAM and marketing handlers.
func CheckAdmin(registry *TokenRegistry, store *Store, platformTenantID string, w http.ResponseWriter, r *http.Request) (*User, bool) {
	claims, tokenTenantID, ok := authenticateAdminToken(registry, true, w, r)
	if !ok {
		return nil, false
	}

	// Service tokens (client_credentials) are authorized without role check
	// or user lookup. A platform-tenant client with platform:admin returns as
	// a service principal and acts on every tenant (#35). Any other service
	// token returns a nil *User, which callers must handle.
	//
	// Without platform:admin a service token gets NO platform-admin
	// cross-tenant bypass (#297): it may only ever act on its OWN tenant.
	// A platform-tenant service token must not gain write access to another
	// tenant's admin endpoints, so we compare the token's tenant directly to
	// the routed tenant instead of going through validateTenantAccess.
	if typ, _ := claims["type"].(string); typ == "client_credentials" {
		// A platform-tenant client with platform:admin acts as the platform
		// admin on every tenant (#35), checked against the stored client.
		if u, err := servicePrincipal(store, platformTenantID, tokenTenantID, claims, CapPlatformAdmin); err != nil {
			log.Printf("[iam.check_admin] capability lookup tenant=%q: %v", tokenTenantID, err)
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
			return nil, false
		} else if u != nil {
			return u, true
		}
		if tokenTenantID != tenantctx.FromContext(r.Context()) {
			WriteError(w, http.StatusForbidden, "insufficient_scope", "insufficient permissions")
			return nil, false
		}
		// The grant is read from the stored client on every request, so a
		// revoked grant or a deleted client stops tokens already issued.
		clientID, _ := claims["sub"].(string)
		client, err := store.ForTenant(tokenTenantID).GetClient(clientID)
		if errors.Is(err, sql.ErrNoRows) {
			WriteError(w, http.StatusUnauthorized, "invalid_token", "client not found")
			return nil, false
		}
		if err != nil {
			log.Printf("[iam.check_admin] client lookup tenant=%q client=%q: %v", tokenTenantID, clientID, err)
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
			return nil, false
		}
		if !client.CanUseAdminAPI {
			WriteError(w, http.StatusForbidden, "insufficient_scope", "client may not use the admin API")
			return nil, false
		}
		return nil, true
	}

	role, _ := claims["role"].(string)
	if role != "admin" {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "admin role required")
		return nil, false
	}

	if !validateTenantAccess(platformTenantID, tokenTenantID, r, w) {
		return nil, false
	}

	return storedAdmin(store.ForTenant(tokenTenantID), claims, w)
}

// storedAdmin loads the token's user and checks the role stored now, not the
// token's role claim: a demoted admin loses access before the token expires.
func storedAdmin(store *Store, claims map[string]interface{}, w http.ResponseWriter) (*User, bool) {
	sub, _ := claims["sub"].(string)
	user, err := store.GetUserByID(sub)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "user not found")
		return nil, false
	}
	if err != nil {
		log.Printf("[iam.check_admin] user lookup tenant=%q user=%q: %v", store.TenantID(), sub, err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up user")
		return nil, false
	}
	if user.Role != "admin" {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "admin role required")
		return nil, false
	}
	return user, true
}

// CheckAdminCrossTenant validates the Bearer token as a platform admin: a
// human admin of the platform tenant, or a platform-tenant client with
// platform:admin (#35). Used for global admin endpoints like tenant
// management and import.
func CheckAdminCrossTenant(registry *TokenRegistry, store *Store, platformTenantID string, w http.ResponseWriter, r *http.Request) (*User, bool) {
	return CheckPlatformAdminOrCapability(registry, store, platformTenantID, CapPlatformAdmin, w, r)
}

// CheckPlatformAdminOrCapability is CheckAdminCrossTenant that also accepts a
// platform-tenant client carrying capability (#35). A client returns as a
// service principal (User.Service), so audits name it.
func CheckPlatformAdminOrCapability(registry *TokenRegistry, store *Store, platformTenantID, capability string, w http.ResponseWriter, r *http.Request) (*User, bool) {
	claims, tid, ok := authenticateAdminToken(registry, false, w, r)
	if !ok {
		return nil, false
	}
	if typ, _ := claims["type"].(string); typ == "client_credentials" {
		return requireServicePrincipal(store, platformTenantID, tid, claims, w, CapPlatformAdmin, capability)
	}
	role, _ := claims["role"].(string)
	if role != "admin" {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "admin role required")
		return nil, false
	}

	// Fail closed: an unset platformTenantID must reject everyone rather than
	// let any tenant admin manage every tenant. Production sets DEFAULT_TENANT.
	if platformTenantID == "" || tid != platformTenantID {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "platform admin required")
		return nil, false
	}

	return storedAdmin(store.ForTenant(tid), claims, w)
}

// servicePrincipal returns the service principal for a client_credentials
// token of the platform tenant whose stored client carries one of caps, nil
// when it carries none or is gone, and an error only when the lookup fails.
func servicePrincipal(store *Store, platformTenantID, tokenTenantID string, claims map[string]interface{}, caps ...string) (*User, error) {
	if platformTenantID == "" || tokenTenantID != platformTenantID {
		return nil, nil
	}
	clientID, _ := claims["sub"].(string)
	s := store.ForTenant(platformTenantID)
	client, err := s.GetClient(clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if client.Public { // no client_credentials for a public client
		return nil, nil
	}
	have, err := s.ClientCapabilities(clientID)
	if err != nil {
		return nil, err
	}
	for _, c := range caps {
		if slices.Contains(have, c) {
			return &User{ID: client.ID, TenantID: platformTenantID, Name: client.Name, Role: "admin", Service: true}, nil
		}
	}
	return nil, nil
}

// requireServicePrincipal is servicePrincipal that writes 403 or 500.
func requireServicePrincipal(store *Store, platformTenantID, tokenTenantID string, claims map[string]interface{}, w http.ResponseWriter, caps ...string) (*User, bool) {
	u, err := servicePrincipal(store, platformTenantID, tokenTenantID, claims, caps...)
	if err != nil {
		log.Printf("[iam.check_admin] capability lookup tenant=%q: %v", tokenTenantID, err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
		return nil, false
	}
	if u == nil {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "platform admin required")
		return nil, false
	}
	return u, true
}

// CheckPlatformAdminOrTenantCreator authorizes either (a) a platform admin
// (same path as CheckAdminCrossTenant) OR (b) a client_credentials token issued
// by a platform-tenant client whose "caps" claim contains "tenant:create" (#228).
// Used ONLY for tenant create/import endpoints — never delete or export.
// A client returns as a service principal; only a platform:admin client has
// Role "admin" there (#35). The stored client decides, so revoking
// can_create_tenants or deleting the client stops issued tokens at once.
func CheckPlatformAdminOrTenantCreator(registry *TokenRegistry, store *Store, platformTenantID string, w http.ResponseWriter, r *http.Request) (*User, bool) {
	claims, tid, ok := authenticateAdminToken(registry, false, w, r)
	if !ok {
		return nil, false
	}

	// Service-token branch: platform tenant + tenant:create capability.
	// Fail closed when platformTenantID is unset (see CheckAdminCrossTenant).
	if typ, _ := claims["type"].(string); typ == "client_credentials" {
		if platformTenantID == "" || tid != platformTenantID {
			WriteError(w, http.StatusForbidden, "insufficient_scope", "platform admin required")
			return nil, false
		}
		if u, err := servicePrincipal(store, platformTenantID, tid, claims, CapPlatformAdmin); err != nil {
			log.Printf("[iam.check_admin] capability lookup tenant=%q: %v", tid, err)
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
			return nil, false
		} else if u != nil {
			return u, true
		}
		clientID, _ := claims["sub"].(string)
		client, err := store.ForTenant(tid).GetClient(clientID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[iam.check_admin] client lookup tenant=%q client=%q: %v", tid, clientID, err)
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
			return nil, false
		}
		if err != nil || client.Public || !client.CanCreateTenants || !claimHasCap(claims, "tenant:create") {
			WriteError(w, http.StatusForbidden, "insufficient_scope", "platform admin required")
			return nil, false
		}
		return &User{ID: client.ID, TenantID: tid, Name: client.Name, Service: true}, true
	}

	// Human user-admin branch — identical to CheckAdminCrossTenant.
	role, _ := claims["role"].(string)
	if role != "admin" {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "admin role required")
		return nil, false
	}
	if platformTenantID == "" || tid != platformTenantID {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "platform admin required")
		return nil, false
	}

	return storedAdmin(store.ForTenant(tid), claims, w)
}

// claimHasCap returns true when the "caps" JWT claim is a string array
// containing the requested capability. Missing or wrong-typed claims → false.
func claimHasCap(claims map[string]interface{}, want string) bool {
	raw, ok := claims["caps"]
	if !ok {
		return false
	}
	arr, ok := raw.([]interface{})
	if !ok {
		return false
	}
	for _, v := range arr {
		if s, _ := v.(string); s == want {
			return true
		}
	}
	return false
}

// extractClaim parses a JWT without verification to read a specific claim.
func extractClaim(tokenStr, claimName string) interface{} {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return nil
	}
	return claims[claimName]
}

func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*User, bool) {
	user, ok := CheckAdmin(h.Registry, h.Store, h.PlatformTenantID, w, r)
	if !ok {
		return nil, false
	}
	// Service tokens (nil user) are not allowed on IAM admin endpoints.
	if user == nil {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "service tokens cannot access user management")
		return nil, false
	}
	return user, true
}

// requireAuth validates the Bearer token and returns the authenticated user.
// Unlike requireAdmin, it does not check for the admin role.
func (h *Handler) requireAuth(w http.ResponseWriter, r *http.Request) (*User, bool) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "Bearer token required")
		return nil, false
	}
	tokenStr := strings.TrimPrefix(auth, "Bearer ")

	ts, err := h.tenantTokens(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
		return nil, false
	}

	claims, err := ts.ValidateAccessToken(tokenStr, "")
	if err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "invalid or expired token")
		return nil, false
	}

	// client_credentials (service) tokens carry a client_id as `sub` and no user.
	// Reject them explicitly here so they cannot reach user endpoints — the user
	// lookup below would otherwise fail incidentally with a misleading 401.
	if typ, _ := claims["type"].(string); typ == "client_credentials" {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "client_credentials tokens cannot access user endpoints")
		return nil, false
	}

	sub, _ := claims["sub"].(string)
	store := h.tenantStore(r)
	user, err := store.GetUserByID(sub)
	if err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_token", "user not found")
		return nil, false
	}
	return user, true
}

// ChangePassword updates the authenticated user's password after verifying
// their current one. On success all outstanding refresh tokens for the user are
// revoked (#296) and UpdateUserPassword ends their SSO sessions (#352), so any
// active sessions — including a hijacked one — are terminated. The user must
// sign in again on every device.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	user, ok := h.requireAuth(w, r)
	if !ok {
		return
	}
	if h.PasswordAttemptAllowed != nil {
		if allowed, retryAfter := h.PasswordAttemptAllowed(tenantctx.FromContext(r.Context()), user.ID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			WriteError(w, http.StatusTooManyRequests, "too_many_requests", "rate limit exceeded")
			return
		}
	}

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := CheckPasswordLength(req.NewPassword, user.Role); err != nil {
		writePasswordError(w, r, err, true, "")
		return
	}

	store := h.tenantStore(r)
	if _, err := store.AuthenticateUser(user.Email, req.CurrentPassword); err != nil {
		WriteError(w, http.StatusUnauthorized, "invalid_grant", "current password is incorrect")
		return
	}
	// Only after the current password: a stolen token alone calls nobody.
	if err := store.checkBreach(req.NewPassword); err != nil {
		writePasswordError(w, r, err, true, "")
		return
	}

	if err := store.UpdateUserPassword(user.ID, req.NewPassword); err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to update password")
		return
	}

	// #296: terminate all active sessions on password change so a hijacked
	// refresh token cannot survive the credential rotation. Revocation failures
	// are logged but do NOT fail the request — the password is already updated.
	if _, err := store.RevokeAllUserRefreshTokens(user.ID); err != nil {
		log.Printf("[iam.password] refresh-token revocation failed tenant=%q user=%q: %v",
			tenantctx.FromContext(r.Context()), user.ID, err)
	}

	WriteJSON(w, http.StatusOK, map[string]string{"status": "password_changed"})
}

func (h *Handler) AdminListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		MethodNotAllowed(w)
		return
	}
	store := h.tenantStore(r)
	users, err := store.ListUsers()
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to list users")
		return
	}
	WriteList(w, users)
}

// auditAdmin records what an admin or a service principal did in the routed
// tenant.
func (h *Handler) auditAdmin(r *http.Request, admin *User, action audit.Action, target, targetID, detail string) {
	if h.AuditLog == nil {
		return
	}
	if err := h.AuditLog.Record(audit.Entry{
		TenantID: tenantctx.FromContext(r.Context()),
		Actor:    admin.ActorName(),
		ActorID:  admin.ID,
		Action:   action,
		Target:   target,
		TargetID: targetID,
		Result:   audit.ResultSuccess,
		Detail:   detail,
	}); err != nil {
		log.Printf("[iam.audit] %s: %v", action, err)
	}
}

func (h *Handler) AdminUserByID(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/admin/users/")
	if id == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "user id required")
		return
	}
	if !ValidUUID(id) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid user id format")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		user, err := store.GetUserByID(id)
		if err != nil {
			writeUserStoreError(w, r, id, err)
			return
		}
		WriteJSON(w, http.StatusOK, user)

	case http.MethodPut:
		var req struct {
			Name string `json:"name"`
			Role string `json:"role"`
		}
		if !DecodeJSON(w, r, &req) {
			return
		}
		if req.Role != "" && req.Role != "user" && req.Role != "admin" {
			WriteError(w, http.StatusBadRequest, "invalid_request", "role must be 'user' or 'admin'")
			return
		}
		before, err := store.GetUserByID(id)
		if err != nil {
			writeUserStoreError(w, r, id, err)
			return
		}
		user, err := store.UpdateUser(id, req.Name, req.Role)
		if err != nil {
			writeUserStoreError(w, r, id, err)
			return
		}
		if user.Role != before.Role {
			h.auditAdmin(r, admin, audit.ActionUserRoleChange, user.Email, user.ID, "role "+before.Role+" -> "+user.Role)
		}
		WriteJSON(w, http.StatusOK, user)

	case http.MethodDelete:
		auth := r.Header.Get("Authorization")
		tokenStr := strings.TrimPrefix(auth, "Bearer ")

		ts, err := h.tenantTokens(r)
		if err != nil {
			WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant keys")
			return
		}
		claims, _ := ts.ValidateAccessToken(tokenStr, "")
		adminID, _ := claims["sub"].(string)

		if id == adminID {
			WriteError(w, http.StatusBadRequest, "invalid_request", "cannot delete yourself")
			return
		}
		if err := store.DeleteUser(id); err != nil {
			writeUserStoreError(w, r, id, err)
			return
		}
		// The id only: a deletion must not store the address anew.
		h.auditAdmin(r, admin, audit.ActionUserDelete, "", id, "")
		WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		MethodNotAllowed(w)
	}
}

func (h *Handler) AdminListClients(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		MethodNotAllowed(w)
		return
	}
	store := h.tenantStore(r)
	clients, err := store.ListClients()
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to list clients")
		return
	}
	WriteList(w, clients)
}

func (h *Handler) AdminClientByID(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/admin/clients/")
	id, rotate := strings.CutSuffix(id, "/secret")
	capabilities := false
	if !rotate { // one sub-path only; a stacked one fails the UUID check
		id, capabilities = strings.CutSuffix(id, "/capabilities")
	}
	if id == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "client id required")
		return
	}
	if !ValidUUID(id) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid client id format")
		return
	}

	store := h.tenantStore(r)

	if rotate {
		h.rotateClientSecret(w, r, store, admin, id)
		return
	}
	if capabilities {
		h.setClientCapabilities(w, r, store, admin, id)
		return
	}

	switch r.Method {
	case http.MethodGet:
		client, err := store.GetClient(id)
		if err != nil {
			writeClientStoreError(w, r, id, err)
			return
		}
		WriteJSON(w, http.StatusOK, client)

	case http.MethodPut:
		h.updateClient(w, r, store, admin, id)

	case http.MethodDelete:
		client, err := store.GetClient(id)
		if err != nil {
			writeClientStoreError(w, r, id, err)
			return
		}
		if err := store.DeleteClient(id); err != nil {
			writeClientStoreError(w, r, id, err)
			return
		}
		h.auditAdmin(r, admin, audit.ActionClientDelete, client.Name, client.ID, "")
		WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		MethodNotAllowed(w)
	}
}

// updateClient serves PUT /admin/clients/{id}. Omitted fields keep their
// stored value. Turning a public client confidential mints a secret, returned
// once; turning a confidential client public clears it (#387). Everything is
// validated before the single write, so a rejected PUT changes nothing.
func (h *Handler) updateClient(w http.ResponseWriter, r *http.Request, store *Store, admin *User, id string) {
	var req struct {
		Name                   string   `json:"name"`
		RedirectURIs           []string `json:"redirect_uris"`
		PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris"`
		Public                 *bool    `json:"public"`
		CanCreateTenants       *bool    `json:"can_create_tenants"`
		CanUseAdminAPI         *bool    `json:"can_use_admin_api"`
		APIKeyScopes           []string `json:"api_key_scopes"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}
	// nil keeps the stored list; an empty one would leave no usable target.
	if req.RedirectURIs != nil && len(req.RedirectURIs) == 0 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "at least one redirect_uri required")
		return
	}
	if !validClientURIs(w, req.RedirectURIs, req.PostLogoutRedirectURIs) {
		return
	}
	before, err := store.GetClient(id)
	if err != nil {
		writeClientStoreError(w, r, id, err)
		return
	}
	public, canCreateTenants := before.Public, before.CanCreateTenants
	if req.Public != nil {
		public = *req.Public
	}
	if req.CanCreateTenants != nil {
		canCreateTenants = *req.CanCreateTenants
	}
	if (req.Public != nil || req.CanCreateTenants != nil) && !h.validTenantCapability(w, r, public, canCreateTenants) {
		return
	}
	// Turning a client public drops the grant, which only confidential
	// clients can use; asking for both at once is an error.
	canUseAdminAPI := req.CanUseAdminAPI
	if canUseAdminAPI == nil && public && before.CanUseAdminAPI {
		canUseAdminAPI = new(bool)
	}
	if canUseAdminAPI != nil && !validAdminAPIGrant(w, public, *canUseAdminAPI) {
		return
	}
	apiKeyScopes := req.APIKeyScopes
	if apiKeyScopes == nil && public && len(before.APIKeyScopes) > 0 {
		apiKeyScopes = []string{}
	}
	if !validAPIKeyScopes(w, public, apiKeyScopes) {
		return
	}
	// The store writes over before, the row validated above, and answers
	// 409 or 404 if the stored row moved on meanwhile (#393).
	u := ClientUpdate{
		Name:                   req.Name,
		RedirectURIs:           req.RedirectURIs,
		PostLogoutRedirectURIs: req.PostLogoutRedirectURIs,
		Public:                 req.Public,
		CanCreateTenants:       req.CanCreateTenants,
		CanUseAdminAPI:         canUseAdminAPI,
		APIKeyScopes:           apiKeyScopes,
	}
	// Turning public drops the platform capabilities in the same write (#35).
	var dropped []string
	if public && !before.Public {
		if dropped, err = store.ClientCapabilities(id); err != nil {
			writeClientStoreError(w, r, id, err)
			return
		}
	}
	client, secret, err := changeClientFn(store, before, u)
	if err != nil {
		writeClientStoreError(w, r, id, err)
		return
	}
	h.auditClientChange(r, admin, before, client, u)
	if len(dropped) > 0 {
		h.auditCapabilities(r, admin, id, dropped, []string{})
	}
	if secret == "" {
		WriteJSON(w, http.StatusOK, client)
		return
	}
	WriteTokenJSON(w, http.StatusOK, struct {
		*Client
		ClientSecret string `json:"client_secret"`
	}{client, secret})
}

// auditClientChange records what u changed: one entry each for the type, each
// capability, and name and URIs together. A change u did not ask for came from a concurrent request.
func (h *Handler) auditClientChange(r *http.Request, admin *User, before, after *Client, u ClientUpdate) {
	record := func(action audit.Action, detail string) {
		h.auditAdmin(r, admin, action, after.Name, after.ID, detail)
	}
	var changes []string
	if before.Name != after.Name {
		changes = append(changes, fmt.Sprintf("name %q -> %q", before.Name, after.Name))
	}
	if !slices.Equal(before.RedirectURIs, after.RedirectURIs) {
		changes = append(changes, fmt.Sprintf("redirect_uris %v -> %v", before.RedirectURIs, after.RedirectURIs))
	}
	if !slices.Equal(before.PostLogoutRedirectURIs, after.PostLogoutRedirectURIs) {
		changes = append(changes, fmt.Sprintf("post_logout_redirect_uris %v -> %v", before.PostLogoutRedirectURIs, after.PostLogoutRedirectURIs))
	}
	if u.APIKeyScopes != nil && !slices.Equal(before.APIKeyScopes, after.APIKeyScopes) {
		changes = append(changes, fmt.Sprintf("api_key_scopes %v -> %v", before.APIKeyScopes, after.APIKeyScopes))
	}
	if len(changes) > 0 {
		record(audit.ActionClientUpdate, strings.Join(changes, "; "))
	}
	if u.Public != nil && *u.Public != before.Public {
		record(audit.ActionClientTypeChange, clientType(before.Public)+" -> "+clientType(after.Public))
	}
	if u.CanCreateTenants != nil && *u.CanCreateTenants != before.CanCreateTenants {
		record(audit.ActionClientCapabilityChange, fmt.Sprintf("can_create_tenants %t -> %t", before.CanCreateTenants, after.CanCreateTenants))
	}
	if u.CanUseAdminAPI != nil && *u.CanUseAdminAPI != before.CanUseAdminAPI {
		record(audit.ActionClientCapabilityChange, fmt.Sprintf("can_use_admin_api %t -> %t", before.CanUseAdminAPI, after.CanUseAdminAPI))
	}
}

func clientType(public bool) string {
	if public {
		return "public"
	}
	return "confidential"
}

// setClientCapabilities serves PUT /admin/clients/{id}/capabilities (#35): it
// replaces the platform capabilities of a confidential platform-tenant client.
// Only a human platform admin grants them, so no token raises its own rights.
func (h *Handler) setClientCapabilities(w http.ResponseWriter, r *http.Request, store *Store, admin *User, id string) {
	if r.Method != http.MethodPut {
		MethodNotAllowed(w)
		return
	}
	if admin.Service || h.PlatformTenantID == "" || tenantctx.FromContext(r.Context()) != h.PlatformTenantID {
		WriteError(w, http.StatusForbidden, "insufficient_scope", "a platform admin user must grant capabilities")
		return
	}
	var req struct {
		Capabilities *[]string `json:"capabilities"`
	}
	if !DecodeJSON(w, r, &req) {
		return
	}
	if req.Capabilities == nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "capabilities required")
		return
	}
	before, err := store.ClientCapabilities(id)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to read capabilities")
		return
	}
	switch err := store.SetClientCapabilities(id, *req.Capabilities); {
	case errors.Is(err, ErrUnknownCapability), errors.Is(err, ErrPublicClientCapability):
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error()+"; known: "+strings.Join(knownCapabilities, ", "))
		return
	case err != nil:
		writeClientStoreError(w, r, id, err)
		return
	}
	after, err := store.ClientCapabilities(id)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to read capabilities")
		return
	}
	if !slices.Equal(before, after) {
		h.auditCapabilities(r, admin, id, before, after)
	}
	WriteJSON(w, http.StatusOK, map[string]any{"client_id": id, "capabilities": after})
}

// auditCapabilities records a change of a platform client's capabilities.
func (h *Handler) auditCapabilities(r *http.Request, admin *User, id string, before, after []string) {
	h.auditAdmin(r, admin, audit.ActionClientCapabilityChange, "", id, fmt.Sprintf("capabilities %v -> %v", before, after))
}

// rotateClientSecret serves POST /admin/clients/{id}/secret: a confidential
// client gets a new secret, returned once; the old one stops working at once.
func (h *Handler) rotateClientSecret(w http.ResponseWriter, r *http.Request, store *Store, admin *User, id string) {
	if r.Method != http.MethodPost {
		MethodNotAllowed(w)
		return
	}
	client, err := store.GetClient(id)
	if err != nil {
		writeClientStoreError(w, r, id, err)
		return
	}
	if client.Public {
		WriteError(w, http.StatusBadRequest, "invalid_request", "public clients have no secret")
		return
	}
	secret, err := store.RotateClientSecret(id)
	if err != nil {
		writeClientStoreError(w, r, id, err)
		return
	}
	h.auditAdmin(r, admin, audit.ActionClientSecretRotate, client.Name, client.ID, "")
	WriteTokenJSON(w, http.StatusOK, map[string]string{"client_id": client.ID, "client_secret": secret})
}

// writeClientStoreError answers 404 for a missing client and 500 for any
// other store failure, so a broken database never looks like a missing client.
// writeUserStoreError maps a missing user to 404 and any other store failure
// to 500 (#471).
func writeUserStoreError(w http.ResponseWriter, r *http.Request, id string, err error) {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errUserNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	log.Printf("admin user %s in tenant %s: %v", id, tenantctx.FromContext(r.Context()), err)
	WriteError(w, http.StatusInternalServerError, "server_error", "user store failed")
}

func writeClientStoreError(w http.ResponseWriter, r *http.Request, id string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "client not found")
		return
	}
	if errors.Is(err, ErrClientChanged) {
		WriteError(w, http.StatusConflict, "conflict", "client changed meanwhile, reload and retry")
		return
	}
	log.Printf("admin client %s in tenant %s: %v", id, tenantctx.FromContext(r.Context()), err)
	WriteError(w, http.StatusInternalServerError, "server_error", "client store failed")
}

func isValidRedirectURI(client *Client, uri string) bool {
	for _, allowed := range client.RedirectURIs {
		if allowed == uri {
			return true
		}
	}
	return false
}

// parsePasswordFromRequest reads and validates the new password from an activation
// or password-reset POST body. It accepts both a JSON body and an HTML form (with a
// confirm field), enforces the confirm-match and the password rules for role, and
// writes the matching JSON or HTML error response — returning ok=false — on any
// violation. isJSON reports the request encoding so callers can shape their own
// responses. HTML error pages link to retryURL, the form the user submitted. Call it
// only once the link's token is known to be valid: the breach check may call out.
func parsePasswordFromRequest(w http.ResponseWriter, r *http.Request, store *Store, role, retryURL string) (password string, isJSON bool, ok bool) {
	// Only a form post is a form; every other body is JSON, as on
	// forgot-password (#471).
	isJSON = !IsFormPost(r)
	if isJSON {
		var req struct {
			Password string `json:"password"`
		}
		if !DecodeJSON(w, r, &req) {
			return "", isJSON, false
		}
		password = req.Password
	} else {
		if err := r.ParseForm(); err != nil {
			WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
			return "", isJSON, false
		}
		password = r.FormValue("password")
		confirm := r.FormValue("confirm")
		if password != confirm {
			passwordError(w, r, "pw.mismatch", "", retryURL)
			return "", isJSON, false
		}
	}

	if err := store.CheckPassword(password, role); err != nil {
		writePasswordError(w, r, err, isJSON, retryURL)
		return "", isJSON, false
	}
	return password, isJSON, true
}

// passwordError answers a rejected password form with a 400 page that links
// back to the form; heading is a text key, body the finished text.
func passwordError(w http.ResponseWriter, r *http.Request, heading, body, retryURL string) {
	c := authCtxFor(r)
	c.render(w, http.StatusBadRequest, messagePageData{Heading: c.t.get(heading), Body: body, RetryURL: retryURL})
}

// Activate handles the invite activation flow (public, no auth).
// GET  /activate/{token} — renders an HTML password form.
// POST /activate/{token} — sets the password and creates the User account.
func (h *Handler) Activate(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/activate/")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store") // the URL holds the token
		c := authCtxFor(r)
		email, activated, err := store.GetContactByInviteToken(token)
		if err != nil || activated {
			c.message(w, http.StatusNotFound, "activate.invalid", "")
			return
		}
		c.render(w, http.StatusOK, passwordFormData{
			Title:         c.t.get("activate.title"),
			Heading:       c.t.get("activate.title"),
			Email:         email,
			PasswordLabel: c.t.get("password"),
			SubmitLabel:   c.t.get("activate.submit"),
			MinLength:     minPassword,
		})

	case http.MethodPost:
		invalid := func() {
			if IsFormPost(r) {
				authCtxFor(r).message(w, http.StatusNotFound, "activate.invalid", "")
			} else {
				WriteError(w, http.StatusNotFound, "not_found", "invalid or expired invite")
			}
		}
		if _, activated, err := store.GetContactByInviteToken(token); err != nil || activated {
			invalid()
			return
		}
		password, isJSON, ok := parsePasswordFromRequest(w, r, store, "user", h.tenantAuthBase(r)+r.URL.Path)
		if !ok {
			return
		}

		user, err := store.ActivateContact(token, password)
		if err != nil {
			invalid()
			return
		}

		if isJSON {
			WriteJSON(w, http.StatusOK, map[string]string{"status": "activated", "user_id": user.ID})
		} else {
			c := authCtxFor(r)
			c.render(w, http.StatusOK, messagePageData{
				Title:   c.t.get("activate.done"),
				Heading: c.t.get("activate.done"),
				Body:    c.t.get("activate.done_body"),
			})
		}

	default:
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
}

// forgotPasswordMinDelay is the minimum response time for forgot-password requests.
// This prevents timing oracles that reveal whether an email exists.
var forgotPasswordMinDelay = 200 * time.Millisecond

// cryptoRandDuration returns a random duration in [0, max) using crypto/rand.
func cryptoRandDuration(max time.Duration) time.Duration {
	var buf [8]byte
	rand.Read(buf[:])
	n := binary.LittleEndian.Uint64(buf[:])
	return time.Duration(n % uint64(max))
}

// ForgotPassword initiates a password reset by sending an email with a reset link.
// GET  /forgot-password — renders the HTML email form (#340).
// POST /forgot-password — the JSON API, or that form when urlencoded. Every
// parseable request gets 200 with one fixed body per encoding, timing-padded,
// so neither markup nor timing reveals whether the email exists (#299).
// Invalid JSON keeps its 400.
func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		c := authCtxFor(r)
		c.render(w, http.StatusOK, forgotPasswordData{
			Title:   c.t.get("forgot.title"),
			Heading: c.t.get("forgot.title"),
		})
		return
	case http.MethodPost:
	default:
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}

	isForm := IsFormPost(r)
	email, ok := forgotPasswordEmail(w, r, isForm)
	if !ok {
		return
	}

	store := h.tenantStore(r)
	start := time.Now()

	// Always return 200 regardless of outcome; pad response time to prevent timing oracle.
	defer func() {
		padResponse(start)
		if isForm {
			c := authCtxFor(r)
			c.render(w, http.StatusOK, messagePageData{
				Title:   c.t.get("forgot.sent"),
				Heading: c.t.get("check_inbox"),
				Body:    c.t.get("forgot.sent_body"),
			})
			return
		}
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}()

	if email == "" {
		return
	}

	// Rate limit: skip if a token was created recently
	if store.ResetTokenRateLimited(email) {
		return
	}

	token, err := store.CreateResetToken(email)
	if err != nil {
		return // user not found — silently succeed
	}

	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: tenantctx.FromContext(r.Context()),
			Actor:    email,
			Action:   audit.ActionPasswordResetRequest,
			Target:   email,
			Result:   audit.ResultSuccess,
		})
	}

	if h.Mailer == nil {
		return
	}

	// The link carries the authorize query, so the reset ends with a link back
	// to the app login — only for a valid client and redirect_uri, so nobody
	// can put text of their choice into a trusted mail.
	resetURL := h.tenantAuthBase(r) + "/reset-password/" + token
	if h.appLoginURL(r) != "" {
		resetURL = withAuthorizeQuery(resetURL, r.URL.Query())
	}
	t := authCtxFor(r).t
	subject := t.get("mail.reset.subject")
	body := fmt.Sprintf(t.get("mail.reset.body"), html.EscapeString(resetURL))

	// Send asynchronously: SMTP latency must not depend on whether the user
	// exists, or it leaks account existence despite the timing pad above.
	tenantID := tenantctx.FromContext(r.Context())
	mailer := h.Mailer
	go func() {
		if err := mailer(tenantID, email, subject, body); err != nil {
			log.Printf("[iam.forgot_password] reset mail send failed tenant=%q: %v", tenantID, err)
		}
	}()
}

// forgotPasswordEmail reads the email of a forgot-password POST. The HTML form
// reads the urlencoded body only, first value wins; anything else decodes JSON
// whatever the Content-Type says. The rate limiter's peekEmail must parse the
// same way, or one account can be mailed past its budget. A form that does not
// parse yields "": the user sees the same confirmation and no mail goes out.
// Bad JSON keeps its 400 (ok=false).
func forgotPasswordEmail(w http.ResponseWriter, r *http.Request, isForm bool) (email string, ok bool) {
	if isForm {
		// Body only, like peekEmail: ParseForm would also parse the URL query
		// and fail on a malformed one (";"), silently dropping the mail.
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodySize))
		if err != nil {
			return "", true
		}
		form, err := url.ParseQuery(string(b))
		if err != nil {
			return "", true
		}
		return form.Get("email"), true
	}
	var req struct {
		Email string `json:"email"`
	}
	if !DecodeJSON(w, r, &req) {
		return "", false
	}
	return req.Email, true
}

// ResetPassword handles the password reset form and submission.
// GET  /reset-password/{token} — renders an HTML password form.
// POST /reset-password/{token} — sets the new password.
func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/reset-password/")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}

	store := h.tenantStore(r)

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store") // the URL holds the token
		c := authCtxFor(r)
		user, err := store.GetUserByResetToken(token)
		if err != nil {
			c.message(w, http.StatusNotFound, "reset.invalid", "")
			return
		}
		c.render(w, http.StatusOK, passwordFormData{
			Title:         c.t.get("reset.title"),
			Heading:       c.t.get("reset.title"),
			Email:         user.Email,
			PasswordLabel: c.t.get("reset.new_password"),
			SubmitLabel:   c.t.get("reset.title"),
			MinLength:     minPasswordFor(user.Role),
		})

	case http.MethodPost:
		invalid := func() {
			if IsFormPost(r) {
				authCtxFor(r).message(w, http.StatusNotFound, "reset.invalid", "")
			} else {
				WriteError(w, http.StatusNotFound, "not_found", "invalid or expired reset link")
			}
		}
		// The account's role sets the minimum length.
		account, err := store.GetUserByResetToken(token)
		if err != nil {
			invalid()
			return
		}
		// The form posts back to the mail link, so r.URL keeps the authorize query.
		password, isJSON, ok := parsePasswordFromRequest(w, r, store, account.Role, withAuthorizeQuery(h.tenantAuthBase(r)+r.URL.Path, r.URL.Query()))
		if !ok {
			return
		}

		resetUser, err := store.ConsumeResetToken(token, password)
		if err != nil {
			invalid()
			return
		}

		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantctx.FromContext(r.Context()),
				Actor:    resetUser.Email,
				ActorID:  resetUser.ID,
				Action:   audit.ActionPasswordReset,
				Target:   resetUser.Email,
				TargetID: resetUser.ID,
				Result:   audit.ResultSuccess,
			})
		}

		if isJSON {
			WriteJSON(w, http.StatusOK, map[string]string{"status": "password_reset"})
		} else {
			c := authCtxFor(r)
			c.render(w, http.StatusOK, messagePageData{
				Title:    c.t.get("reset.done"),
				Heading:  c.t.get("reset.done"),
				Body:     c.t.get("reset.done_body"),
				LoginURL: h.appLoginURL(r),
			})
		}

	default:
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
}
