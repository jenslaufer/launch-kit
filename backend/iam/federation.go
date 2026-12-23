package iam

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
	"golang.org/x/oauth2"
)

// --- Signed state (mirrors the HMAC pattern in marketing/tracking.go) ---

// federationStateKey signs the OAuth `state` round-trip. Google bounces back to
// a fixed, non-tenant-prefixed callback, so the tenant slug must survive in a
// tamper-proof state param. Derived once at boot from SIGNING_KEY with
// domain separation (see SetFederationStateKey). A tampered or expired state is
// rejected before any token exchange.
var federationStateKey []byte

// SetFederationStateKey configures the HMAC key used to sign Google login state.
func SetFederationStateKey(k []byte) { federationStateKey = k }

// FederationStateTTL bounds how long a login round-trip may take.
const FederationStateTTL = 10 * time.Minute

// federationState is the signed payload carried through Google and back. ReturnTo
// is the original /authorize query string (client_id, redirect_uri, app state,
// scope, nonce, PKCE) so the callback can issue an auth code exactly like the
// password path. Session is the id_hash of the session the browser presented
// to Start; the fixed callback never sees lk_session, so it deletes that row
// by hash (#360).
type federationState struct {
	Slug     string `json:"s"`
	ReturnTo string `json:"r"`
	Nonce    string `json:"n"`
	Session  string `json:"ss,omitempty"`
	Exp      int64  `json:"e"`
}

// signFederationState returns base64url(payload) + "." + base64url(hmac) so a
// tampered payload fails the constant-time signature check on the way back.
func signFederationState(st federationState) (string, error) {
	payload, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	b := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, federationStateKey)
	mac.Write([]byte(b))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b + "." + sig, nil
}

// verifyFederationState validates the signature and expiry, returning the
// decoded state. Any tamper, malformed encoding, or expiry yields an error.
func verifyFederationState(s string) (*federationState, error) {
	parts := strings.SplitN(s, ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("malformed state")
	}
	mac := hmac.New(sha256.New, federationStateKey)
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expected)) {
		return nil, errors.New("invalid state signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid state encoding")
	}
	var st federationState
	if err := json.Unmarshal(payload, &st); err != nil {
		return nil, errors.New("invalid state payload")
	}
	if time.Now().UTC().Unix() > st.Exp {
		return nil, errors.New("state expired")
	}
	return &st, nil
}

func newNonce() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// googleNonceCookieName names the nonce cookie of one login state, so Google
// sign-ins started in two tabs do not overwrite each other's cookie (#360).
func googleNonceCookieName(nonce string) string {
	if len(nonce) > 8 {
		nonce = nonce[:8]
	}
	return googleNonceCookie + "_" + nonce
}

// --- Google OIDC relying-party client ---

// Google's well-known OIDC endpoints (what the discovery document at
// https://accounts.google.com/.well-known/openid-configuration returns).
const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleJWKSURL  = "https://www.googleapis.com/oauth2/v3/certs"
)

// googleIssuers are the accepted `iss` values for a Google id_token.
var googleIssuers = []string{"https://accounts.google.com", "accounts.google.com"}

// googleAuthTimeClaims asks Google to put auth_time into the id_token. Google
// sends it only when the client has it enabled in its security settings.
const googleAuthTimeClaims = `{"id_token":{"auth_time":{"essential":true}}}`

// GoogleIdentity is the verified subset of an id_token used for account linking.
// AuthTime is Google's auth_time claim, 0 when absent.
type GoogleIdentity struct {
	Sub           string
	Email         string
	EmailVerified bool
	Name          string
	AuthTime      int64
}

// Federation is an OIDC relying-party client for a single provider. Endpoint
// URLs are fields (not hardcoded) so tests can point them at httptest stubs.
type Federation struct {
	Provider     string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	AuthURL      string
	TokenURL     string
	JWKSURL      string
	Issuers      []string
	HTTPClient   *http.Client
}

// NewGoogleFederation builds a Federation wired to Google's OIDC endpoints.
func NewGoogleFederation(clientID, clientSecret, redirectURL string) *Federation {
	return &Federation{
		Provider:     "google",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		AuthURL:      googleAuthURL,
		TokenURL:     googleTokenURL,
		JWKSURL:      googleJWKSURL,
		Issuers:      googleIssuers,
		HTTPClient:   http.DefaultClient,
	}
}

func (f *Federation) httpClient() *http.Client {
	if f.HTTPClient != nil {
		return f.HTTPClient
	}
	return http.DefaultClient
}

func (f *Federation) oauthConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     f.ClientID,
		ClientSecret: f.ClientSecret,
		RedirectURL:  f.RedirectURL,
		Endpoint:     oauth2.Endpoint{AuthURL: f.AuthURL, TokenURL: f.TokenURL},
		Scopes:       []string{"openid", "email", "profile"},
	}
}

// googleMaxAge is the app's re-authentication demand in Google's terms:
// Google knows no prompt=login, so that becomes max_age=0. -1 = no demand.
func (pol sessionPolicy) googleMaxAge() int64 {
	if pol.login {
		return 0
	}
	return pol.maxAge
}

// AuthCodeURL builds the Google authorization URL carrying the signed state.
// It always asks the id_token for auth_time: the browser can strip the app's
// demand from the Start URL, and the app must still see the real sign-in
// time. A re-authentication demand (pol) adds max_age and, for prompt=login,
// the account chooser.
func (f *Federation) AuthCodeURL(state string, pol sessionPolicy) string {
	opts := []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("claims", googleAuthTimeClaims)}
	if pol.login {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	if maxAge := pol.googleMaxAge(); maxAge >= 0 {
		opts = append(opts, oauth2.SetAuthURLParam("max_age", strconv.FormatInt(maxAge, 10)))
	}
	return f.oauthConfig().AuthCodeURL(state, opts...)
}

// authTimeSkew tolerates clock drift between Google and this server: for a
// prompt=login sign-in that must have happened after Start, and for an
// auth_time slightly ahead of this server's clock.
const authTimeSkew = 60

// googleAuthTime returns the auth_time of a Google sign-in at now, and why it
// fails the app's demand pol ("" when it meets it). An auth_time up to
// authTimeSkew ahead counts as now. prompt=login (or max_age=0) needs a
// sign-in after Start (startedAt), max_age=N one at most N seconds old.
// A demand needs Google's proof: without auth_time, or with one further
// ahead, it fails. Without a demand the sign-in time stays unknown (0), never
// the callback time: a caller can strip the demand from the Start URL, and the
// SSO session must not later pass a max_age check Google never proved.
func googleAuthTime(pol sessionPolicy, at, startedAt, now int64) (int64, string) {
	maxAge := pol.googleMaxAge()
	switch {
	case at > now && at <= now+authTimeSkew:
		at = now
	case maxAge < 0 && (at <= 0 || at > now):
		return 0, ""
	case at <= 0:
		return 0, "missing_auth_time"
	case at > now:
		return 0, "invalid_auth_time"
	}
	switch {
	case maxAge == 0 && at < startedAt-authTimeSkew,
		maxAge > 0 && now-at > maxAge:
		return at, "stale_auth_time"
	}
	return at, ""
}

// Exchange swaps an authorization code for tokens, then verifies the id_token
// against Google's JWKS and returns the asserted identity.
func (f *Federation) Exchange(ctx context.Context, code string) (*GoogleIdentity, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, f.httpClient())
	tok, err := f.oauthConfig().Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, errors.New("no id_token in token response")
	}
	return f.verifyIDToken(raw)
}

// verifyIDToken validates signature (against the provider JWKS), issuer, and
// audience, then extracts sub/email/email_verified/auth_time. The jwt parser
// enforces RS256 and the standard exp check.
func (f *Federation) verifyIDToken(raw string) (*GoogleIdentity, error) {
	keys, err := f.fetchJWKS()
	if err != nil {
		return nil, err
	}
	claims := jwt.MapClaims{}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}))
	_, err = parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		key, ok := keys[kid]
		if !ok {
			return nil, fmt.Errorf("unknown signing key %q", kid)
		}
		return key, nil
	})
	if err != nil {
		return nil, fmt.Errorf("verify id_token: %w", err)
	}

	iss, _ := claims["iss"].(string)
	if !f.validIssuer(iss) {
		return nil, fmt.Errorf("unexpected issuer %q", iss)
	}
	if !audienceContains(claims["aud"], f.ClientID) {
		return nil, errors.New("audience mismatch")
	}

	sub, _ := claims["sub"].(string)
	if sub == "" {
		return nil, errors.New("id_token missing sub")
	}
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)
	authTime, _ := claims["auth_time"].(float64)
	return &GoogleIdentity{
		Sub:           sub,
		Email:         email,
		EmailVerified: parseEmailVerified(claims["email_verified"]),
		Name:          name,
		AuthTime:      int64(authTime),
	}, nil
}

func (f *Federation) validIssuer(iss string) bool {
	for _, v := range f.Issuers {
		if v == iss {
			return true
		}
	}
	return false
}

// jwkRSA is one RSA entry in a JWKS document.
type jwkRSA struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (f *Federation) fetchJWKS() (map[string]*rsa.PublicKey, error) {
	resp, err := f.httpClient().Get(f.JWKSURL)
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	var doc struct {
		Keys []jwkRSA `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode jwks: %w", err)
	}
	out := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		pub, err := jwkToRSA(k)
		if err != nil {
			continue
		}
		out[k.Kid] = pub
	}
	if len(out) == 0 {
		return nil, errors.New("no usable RSA keys in jwks")
	}
	return out, nil
}

func jwkToRSA(k jwkRSA) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, err
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		return nil, err
	}
	e := new(big.Int).SetBytes(eb)
	if !e.IsInt64() || e.Int64() > 1<<31 {
		return nil, errors.New("jwk exponent out of range")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(e.Int64())}, nil
}

func audienceContains(aud interface{}, want string) bool {
	switch v := aud.(type) {
	case string:
		return v == want
	case []interface{}:
		for _, x := range v {
			if s, _ := x.(string); s == want {
				return true
			}
		}
	case []string:
		for _, s := range v {
			if s == want {
				return true
			}
		}
	}
	return false
}

// parseEmailVerified normalizes the email_verified claim, which Google may send
// as a JSON bool or (historically) a string.
func parseEmailVerified(v interface{}) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	}
	return false
}

// --- HTTP handler ---

// FederationHandler serves the Google login start + callback routes. It is INERT
// (Enabled() == false → routes 404) when no client_id is configured, so prod
// without Google credentials is unaffected.
type FederationHandler struct {
	Fed *Federation
	// Store is the unscoped IAM store; the callback scopes it to the tenant
	// resolved from the signed state (the fixed callback has no tenant in its URL).
	Store *Store
	// ResolveSlug maps a tenant slug to its id without importing the tenant
	// package (which would create an import cycle). An unknown slug returns an
	// error matching sql.ErrNoRows; any other error is a failed lookup (500).
	ResolveSlug func(slug string) (tenantID string, err error)
	AuditLog    *audit.Log
	// Registration gates step 3 of ResolveOrCreateFederatedUser (new user) per
	// tenant; linking and sign-in of existing users ignore it. nil = registration always allowed.
	Registration RegistrationPolicy
	// SessionTTL is the lifetime of the SSO session a Google sign-in starts
	// (#352). 0 = DefaultSessionTTL.
	SessionTTL time.Duration
}

// Enabled reports whether Google login is configured. When false the routes 404.
func (h *FederationHandler) Enabled() bool {
	return h != nil && h.Fed != nil && h.Fed.ClientID != ""
}

// Start (GET /auth/google/start, tenant-scoped) builds the signed state and
// redirects to Google. It first checks client, redirect_uri, PKCE, prompt and
// max_age (googleAuthorize). The original /authorize query rides along in the state so the
// callback can finish the OIDC code flow for the downstream app. The state
// nonce also goes into a short-lived cookie of its own: a state is only good in
// the browser that started it (login CSRF, #352), and parallel tabs each keep
// theirs (#360).
func (h *FederationHandler) Start(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	slug := tenantctx.SlugFromContext(r.Context())
	if slug == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "google login must start from a tenant scope")
		return
	}
	store := h.Store.ForTenant(tenantctx.FromContext(r.Context()))
	pol, ok := googleAuthorize(w, store, r.URL.Query(), "google_start")
	if !ok {
		return
	}
	st := federationState{
		Slug:     slug,
		ReturnTo: r.URL.RawQuery,
		Nonce:    newNonce(),
		Exp:      time.Now().UTC().Add(FederationStateTTL).Unix(),
	}
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		st.Session = hashSessionID(c.Value)
	}
	signed, err := signFederationState(st)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to sign state")
		return
	}
	setCookie(w, googleNonceCookieName(st.Nonce), st.Nonce, googleCallbackPath, int(FederationStateTTL.Seconds()))
	http.Redirect(w, r, h.Fed.AuthCodeURL(signed, pol), http.StatusFound)
}

// googleAuthorize checks the authorize parameters p of a Google sign-in like
// /authorize does and returns the app's session policy. prompt=none cannot
// start one: Google sign-in is a form. On failure it has answered: 400
// invalid_request, or 500 when the client lookup failed (logged under where).
func googleAuthorize(w http.ResponseWriter, store *Store, p url.Values, where string) (sessionPolicy, bool) {
	desc, err := validateAuthorize(store, p)
	if err != nil {
		log.Printf("[iam.%s] client lookup tenant=%s: %v", where, store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "client lookup failed")
		return sessionPolicy{}, false
	}
	pol, ok := parseSessionPolicy(p)
	switch {
	case desc != "":
	case !ok:
		desc = "invalid prompt or max_age"
	case pol.none:
		desc = "prompt=none cannot start a Google sign-in"
	}
	if desc != "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", desc)
		return pol, false
	}
	return pol, true
}

// Callback (GET /auth/google/callback, FIXED path) verifies the state and the
// authorize parameters it carries, exchanges the code, verifies the id_token,
// checks Google's auth_time against prompt/max_age (stale: redirect with
// error=login_required), resolves-or-creates the tenant user, and issues a
// Launch Kit auth code exactly like the password authorize path.
func (h *FederationHandler) Callback(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		googleDenied(w, r, e)
		return
	}
	code := q.Get("code")
	if code == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "missing code")
		return
	}
	st, ok := browserState(w, r)
	if !ok {
		return
	}
	store, ok := h.stateStore(w, st)
	if !ok {
		return
	}
	// Check the authorize parameters carried in the signed state before Google
	// sees the code or any account is touched (#360).
	rt, _ := url.ParseQuery(st.ReturnTo)
	pol, ok := googleAuthorize(w, store, rt, "google_callback")
	if !ok {
		return
	}

	identity, err := h.Fed.Exchange(r.Context(), code)
	if err != nil {
		log.Printf("[iam.google_callback] google verification tenant=%s: %v", store.TenantID(), err)
		WriteError(w, http.StatusUnauthorized, "invalid_grant", "google verification failed")
		return
	}
	authTime, ok := h.freshAuthTime(w, r, store, rt, pol, st, identity)
	if !ok {
		return
	}
	user, ok := h.resolveUser(w, store, identity)
	if !ok {
		return
	}

	// Same host, so the fixed callback may set the tenant-scoped session cookie.
	// Google authenticated the person: no TOTP step (#33), amr "fed".
	sid := startSession(w, r, store, st.Slug, user.ID, authTime, h.SessionTTL, amrFederated)
	if sid == "" {
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to start session")
		return
	}
	dropPresentedSession(store, st)
	// Re-issue a Launch Kit auth code for the downstream app, reusing the
	// authorize-form parameters carried in the signed state.
	redirectWithCode(w, r, store, rt, user.ID, authTime, sid)
}

// googleDenied answers Google's ?error=... (e.g. the user cancelled) and
// drops that login's nonce cookie, so cancelled logins do not pile up cookies.
func googleDenied(w http.ResponseWriter, r *http.Request, googleErr string) {
	slug := "?"
	if st, err := verifyFederationState(r.URL.Query().Get("state")); err == nil {
		slug = st.Slug
		setCookie(w, googleNonceCookieName(st.Nonce), "", googleCallbackPath, -1)
	}
	log.Printf("[iam.google_callback] google answered error=%q slug=%s", googleErr, slug)
	WriteError(w, http.StatusBadRequest, "access_denied", "google authorization failed")
}

// browserState verifies the callback's signed state and that this browser
// started it: an attacker can finish a Google login of their own and hand the
// callback URL to a victim, whose browser lacks the matching nonce cookie. The
// cookie is single-use. On failure it has answered 400.
func browserState(w http.ResponseWriter, r *http.Request) (*federationState, bool) {
	st, err := verifyFederationState(r.URL.Query().Get("state"))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid or expired state")
		return nil, false
	}
	nonceCookie := googleNonceCookieName(st.Nonce)
	if c, err := r.Cookie(nonceCookie); err != nil || c.Value == "" ||
		!hmac.Equal([]byte(c.Value), []byte(st.Nonce)) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "login state not started in this browser")
		return nil, false
	}
	setCookie(w, nonceCookie, "", googleCallbackPath, -1)
	return st, true
}

// stateStore resolves the tenant of a signed state to its store. On failure
// it has answered: 400 for an unknown tenant, 500 for a failed lookup (logged).
func (h *FederationHandler) stateStore(w http.ResponseWriter, st *federationState) (*Store, bool) {
	tenantID, err := h.ResolveSlug(st.Slug)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && tenantID == "") {
		WriteError(w, http.StatusBadRequest, "invalid_request", "unknown tenant")
		return nil, false
	}
	if err != nil {
		log.Printf("[iam.google_callback] tenant lookup tenant=%s: %v", st.Slug, err)
		WriteError(w, http.StatusInternalServerError, "server_error", "tenant lookup failed")
		return nil, false
	}
	return h.Store.ForTenant(tenantID), true
}

// freshAuthTime returns the auth_time of the Google sign-in (googleAuthTime).
// A sign-in that does not prove the freshness the app demanded must not pass
// as a fresh one (OIDC Core 3.1.2.1): it redirects the app with
// login_required, audited, before any account is touched, and returns false.
func (h *FederationHandler) freshAuthTime(w http.ResponseWriter, r *http.Request, store *Store, rt url.Values, pol sessionPolicy, st *federationState, identity *GoogleIdentity) (int64, bool) {
	startedAt := st.Exp - int64(FederationStateTTL.Seconds())
	authTime, reason := googleAuthTime(pol, identity.AuthTime, startedAt, time.Now().Unix())
	if reason == "" {
		return authTime, true
	}
	log.Printf("[iam.google_callback] refused google sign-in tenant=%s reason=%s auth_time=%d started=%d max_age=%d",
		store.TenantID(), reason, identity.AuthTime, startedAt, pol.googleMaxAge())
	if h.AuditLog != nil {
		h.AuditLog.Record(audit.Entry{
			TenantID: store.TenantID(),
			Actor:    identity.Email,
			Action:   audit.ActionLoginFailed,
			Target:   identity.Email,
			Result:   audit.ResultFailure,
			Detail:   "provider=google reason=" + reason,
		})
	}
	redirectToClient(w, r, rt.Get("redirect_uri"), "error", "login_required", rt.Get("state"))
	return 0, false
}

// resolveUser resolves or creates the tenant user of a verified Google
// identity under the tenant's registration policy and audits the sign-in. On
// failure it has answered.
func (h *FederationHandler) resolveUser(w http.ResponseWriter, store *Store, identity *GoogleIdentity) (*User, bool) {
	tenantID := store.TenantID()
	allowCreate := true
	if h.Registration != nil {
		var err error
		if allowCreate, err = h.Registration.IsRegistrationEnabled(tenantID); err != nil {
			log.Printf("[iam.google_callback] registration policy tenant=%s: %v", tenantID, err)
			WriteError(w, http.StatusInternalServerError, "server_error", "registration check failed")
			return nil, false
		}
	}
	user, err := store.ResolveOrCreateFederatedUser(h.Fed.Provider, identity.Sub, identity.Email, identity.Name, identity.EmailVerified, allowCreate)
	if errors.Is(err, ErrRegistrationDisabled) {
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantID,
				Actor:    identity.Email,
				Action:   audit.ActionLoginFailed,
				Target:   identity.Email,
				Result:   audit.ResultFailure,
				Detail:   "provider=google reason=registration_disabled",
			})
		}
		WriteError(w, http.StatusForbidden, "registration_disabled", "public registration is disabled for this tenant")
		return nil, false
	}
	if errors.Is(err, ErrUnverifiedAccount) {
		// A password account nobody verified holds this email (#430). A reset
		// mail proves ownership and verifies it; the next Google sign-in links.
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantID,
				Actor:    identity.Email,
				Action:   audit.ActionLoginFailed,
				Target:   identity.Email,
				Result:   audit.ResultFailure,
				Detail:   "provider=google reason=unverified_account_conflict",
			})
		}
		WriteError(w, http.StatusConflict, "account_conflict",
			"an account with this email already exists: reset its password, then sign in with google again")
		return nil, false
	}
	if errors.Is(err, ErrSecondFactorAccount) {
		// Mailbox control alone must not beat the code: no first link into a
		// TOTP account. A Google identity linked before keeps working.
		if h.AuditLog != nil {
			h.AuditLog.Record(audit.Entry{
				TenantID: tenantID,
				Actor:    identity.Email,
				Action:   audit.ActionLoginFailed,
				Target:   identity.Email,
				Result:   audit.ResultFailure,
				Detail:   "provider=google reason=second_factor_account",
			})
		}
		WriteError(w, http.StatusConflict, "account_conflict",
			"an account with this email uses a sign-in code: sign in with password and code")
		return nil, false
	}
	if errors.Is(err, ErrAccountConflict) {
		// An unverified Google email colliding with an existing account (the
		// security boundary in ResolveOrCreateFederatedUser). Only reached with
		// registration enabled; otherwise that case returns 403 above.
		WriteError(w, http.StatusConflict, "account_conflict", "could not link google account")
		return nil, false
	}
	if err != nil {
		log.Printf("[iam.google_callback] resolve federated user tenant=%s: %v", tenantID, err)
		WriteError(w, http.StatusInternalServerError, "server_error", "failed to resolve account")
		return nil, false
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
			Detail:   "provider=google",
		})
	}
	return user, true
}

// dropPresentedSession deletes the session the browser presented to Start:
// lk_session does not reach the fixed callback, so the signed state carries
// its hash. Unlike the password path, it runs only after the new session
// stands, so a refused sign-in keeps the old one. (If storing the new session
// fails, startSession clears the cookie and the old row waits for its expiry.)
// A failure is logged; the new sign-in stands.
func dropPresentedSession(store *Store, st *federationState) {
	if st.Session == "" {
		return
	}
	if err := store.deleteSessionHash(st.Session); err != nil {
		log.Printf("[iam.google_callback] delete presented session tenant=%s: %v", store.TenantID(), err)
	}
}

// deleteSessionHash removes this tenant's session with the given id_hash.
func (s *Store) deleteSessionHash(idHash string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE id_hash = ? AND tenant_id = ?", idHash, s.tenantID)
	return err
}
