package iam

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// SSO session (#352): one sign-in covers every app of a tenant. The browser
// holds a random id in lk_session; the sessions table stores only its SHA-256,
// so a database leak yields no usable cookie.

const (
	SessionCookie     = "lk_session"
	DefaultSessionTTL = 12 * time.Hour

	// loginCSRFCookie and loginCSRFField are the double-submit pair of the
	// hosted login and logout confirm forms. /authorize and /logout stay
	// exempt from the header-based CSRF middleware, so they check the pair
	// themselves (validLoginCSRF).
	loginCSRFCookie = "lk_login_csrf"
	loginCSRFField  = "csrf_token"

	// googleNonceCookie binds a Google login state to the browser that started it.
	googleNonceCookie  = "lk_google_nonce"
	googleCallbackPath = "/auth/google/callback"
)

// loginCSRFKey signs login CSRF tokens, so a cookie this server did not issue
// fails (#360). main derives it from SIGNING_KEY (see SetLoginCSRFKey); the
// random default keeps an unconfigured process closed.
var loginCSRFKey = []byte(randomToken())

// SetLoginCSRFKey configures the HMAC key of the login CSRF token.
func SetLoginCSRFKey(k []byte) { loginCSRFKey = k }

// ErrNoSession reports a missing, expired or foreign session.
var ErrNoSession = errors.New("no session")

// timeNow is the clock of the session checks; tests pin it.
var timeNow = time.Now

// Session is a signed-in browser of one tenant user. ID is the stored id_hash,
// never the cookie value; codes and refresh tokens carry it (#353). AuthTime
// is the Unix time of the sign-in that created it (OIDC auth_time).
type Session struct {
	ID       string
	UserID   string
	AuthTime int64
}

func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("iam: crypto/rand failure: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func hashSessionID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// CreateSession stores a new session for userID and returns its raw id, which
// only the cookie holds. The TTL is absolute. Expired rows of every tenant are
// purged on the way, so the table stays bounded without a sweeper.
func (s *Store) CreateSession(userID string, authTime int64, ttl time.Duration) (string, error) {
	return s.CreateSessionAMR(userID, authTime, ttl, nil)
}

// CreateSessionAMR is CreateSession for a sign-in by the methods amr (RFC
// 8176, e.g. ["pwd","otp"], ["fed"]); codes and refresh tokens of the session
// report them in the ID token. nil or ["pwd"] stores nothing: a session
// without a stored value is a password sign-in.
func (s *Store) CreateSessionAMR(userID string, authTime int64, ttl time.Duration, amr []string) (string, error) {
	now := timeNow().UTC()
	if _, err := s.db.Exec("DELETE FROM sessions WHERE expires_at <= ?", now); err != nil {
		// Housekeeping only; the next sign-in retries.
		log.Printf("[iam.session] purge expired failed tenant=%q: %v", s.tenantID, err)
	}
	id := randomToken()
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	_, err = tx.Exec(
		"INSERT INTO sessions (id_hash, tenant_id, user_id, auth_time, expires_at) VALUES (?, ?, ?, ?, ?)",
		hashSessionID(id), s.tenantID, userID, authTime, now.Add(ttl),
	)
	if err != nil {
		return "", err
	}
	if v := strings.Join(amr, " "); v != "" && v != "pwd" {
		if _, err := tx.Exec("INSERT INTO session_amr (session_id, amr) VALUES (?, ?)", hashSessionID(id), v); err != nil {
			return "", err
		}
	}
	return id, tx.Commit()
}

// GetSession resolves a cookie value within this store's tenant. The user must
// still exist in the tenant; the cookie path is not the isolation boundary.
// ErrNoSession means no usable session; any other error is a store failure.
func (s *Store) GetSession(id string) (*Session, error) {
	if id == "" {
		return nil, ErrNoSession
	}
	sess := &Session{ID: hashSessionID(id)}
	err := s.db.QueryRow(
		`SELECT s.user_id, s.auth_time FROM sessions s
		 JOIN users u ON u.id = s.user_id AND u.tenant_id = s.tenant_id
		 WHERE s.id_hash = ? AND s.tenant_id = ? AND s.expires_at > ?`,
		sess.ID, s.tenantID, timeNow().UTC(),
	).Scan(&sess.UserID, &sess.AuthTime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// SessionAlive reports whether the session with this id_hash still exists in
// this tenant and has not expired. Codes and refresh tokens bound to a session
// die with it (#353), so logout and expiry end every app's sign-in.
func (s *Store) SessionAlive(idHash string) (bool, error) {
	var one int
	err := s.db.QueryRow(
		"SELECT 1 FROM sessions WHERE id_hash = ? AND tenant_id = ? AND expires_at > ?",
		idHash, s.tenantID, timeNow().UTC(),
	).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// sessionEnded answers a code or refresh token whose SSO session is gone
// (logout, expiry, a new sign-in in that browser): 400 invalid_grant, and a
// refresh token is burned so it cannot be retried. A store failure is a 500.
// It reports whether it answered.
func sessionEnded(w http.ResponseWriter, store *Store, sessionID, refreshToken string) bool {
	if sessionID == "" {
		return false
	}
	alive, err := store.SessionAlive(sessionID)
	if err != nil {
		log.Printf("[iam.token] session lookup tenant=%q: %v", store.TenantID(), err)
		WriteError(w, http.StatusInternalServerError, "server_error", "session lookup failed")
		return true
	}
	if alive {
		return false
	}
	if refreshToken != "" {
		if err := store.RevokeRefreshToken(refreshToken); err != nil && !errors.Is(err, ErrTokenNotFound) {
			log.Printf("[iam.token] revoke ended-session token tenant=%q: %v", store.TenantID(), err)
		}
	}
	WriteError(w, http.StatusBadRequest, "invalid_grant", "sign-in session ended")
	return true
}

// DeleteSession removes the session a cookie names, if this tenant has it.
func (s *Store) DeleteSession(id string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE id_hash = ? AND tenant_id = ?", hashSessionID(id), s.tenantID)
	return err
}

// DeleteUserSessions signs the user out of every browser in this tenant.
func (s *Store) DeleteUserSessions(userID string) error {
	return s.endSessionsTx("user_id = ?", userID)
}

// EndSession logs out the session a cookie names (#353): it revokes every
// refresh token issued under it and deletes it, in one transaction.
func (s *Store) EndSession(id string) error {
	return s.endSessionsTx("id_hash = ?", hashSessionID(id))
}

func (s *Store) endSessionsTx(where string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := endSessions(tx, s.tenantID, where, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// endSessions revokes the refresh tokens of the tenant's sessions matching
// where, then deletes those sessions.
func endSessions(tx *sql.Tx, tenantID, where string, args ...any) error {
	_, err := tx.Exec(`UPDATE refresh_tokens SET revoked = 1 WHERE tenant_id = ? AND revoked = 0
		AND session_id IN (SELECT id_hash FROM sessions WHERE tenant_id = ? AND `+where+`)`,
		append([]any{tenantID, tenantID}, args...)...)
	if err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM sessions WHERE tenant_id = ? AND "+where, append([]any{tenantID}, args...)...)
	return err
}

// --- cookies ---

func secureCookies() bool { return os.Getenv("DISABLE_SECURE_COOKIE") != "true" }

// authCookiePath scopes a cookie to one tenant's auth endpoints.
func authCookiePath(slug string) string {
	if slug == "" {
		return "/"
	}
	return "/t/" + slug + "/auth"
}

func setCookie(w http.ResponseWriter, name, value, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

// startSession signs the browser in to the tenant: it drops the session the
// browser presented (never reuse an id, against fixation), stores a new one
// and sets lk_session. It returns the new session's ID, "" on failure; the
// caller must then fail the sign-in, since tokens without a session would
// outlive every logout (#353).
func startSession(w http.ResponseWriter, r *http.Request, store *Store, slug, userID string, authTime int64, ttl time.Duration, amr []string) string {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		if err := store.DeleteSession(c.Value); err != nil {
			log.Printf("[iam.session] delete presented session failed tenant=%q: %v", store.TenantID(), err)
		}
	}
	id, err := store.CreateSessionAMR(userID, authTime, ttl, amr)
	if err != nil {
		log.Printf("[iam.session] create failed tenant=%q user=%q: %v", store.TenantID(), userID, err)
		// Never leave a previous user's session in this browser.
		setCookie(w, SessionCookie, "", authCookiePath(slug), -1)
		return ""
	}
	setCookie(w, SessionCookie, id, authCookiePath(slug), int(ttl.Seconds()))
	return hashSessionID(id)
}

// newLoginCSRFToken returns a random nonce and its HMAC: "nonce.sig".
func newLoginCSRFToken() string {
	nonce := randomToken()
	return nonce + "." + loginCSRFSig(nonce)
}

func loginCSRFSig(nonce string) string {
	mac := hmac.New(sha256.New, loginCSRFKey)
	mac.Write([]byte(nonce))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// signedLoginCSRF reports whether token was issued by this server.
func signedLoginCSRF(token string) bool {
	nonce, sig, ok := strings.Cut(token, ".")
	return ok && nonce != "" && hmac.Equal([]byte(sig), []byte(loginCSRFSig(nonce)))
}

// loginCSRFToken returns the browser's login CSRF token, issuing one when the
// browser has none or one this server did not sign.
func loginCSRFToken(w http.ResponseWriter, r *http.Request, slug string) string {
	if c, err := r.Cookie(loginCSRFCookie); err == nil && signedLoginCSRF(c.Value) {
		return c.Value
	}
	v := newLoginCSRFToken()
	setCookie(w, loginCSRFCookie, v, authCookiePath(slug), 0)
	return v
}

// validLoginCSRF reports whether the posted form carries the token of the
// browser's cookie, this server signed it, and the browser did not post from
// another origin. Another site can post credentials but cannot read the
// cookie. The signature rejects made-up values, yet anyone can fetch a signed
// token; a sibling subdomain could plant one, and SameSite=Lax sends it, as
// the site is the same. Sec-Fetch-Site names that origin; clients without
// it (older browsers, API callers) rely on the token alone.
func validLoginCSRF(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s == "same-site" || s == "cross-site" {
		return false
	}
	c, err := r.Cookie(loginCSRFCookie)
	field := r.PostFormValue(loginCSRFField)
	return err == nil && signedLoginCSRF(c.Value) && subtle.ConstantTimeCompare([]byte(c.Value), []byte(field)) == 1
}

// --- authorize ---

// redirectToClient sends the browser to a validated redirect_uri with one
// result parameter (code or error) and the app's state.
func redirectToClient(w http.ResponseWriter, r *http.Request, redirectURI, key, value, state string) {
	u, _ := url.Parse(redirectURI)
	q := u.Query()
	q.Set(key, value)
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// redirectWithCode mints an auth code for the validated authorize params p and
// redirects to the app. sessionID is the SSO session behind the code. A failed
// insert sends error=server_error to the app instead (#360): the browser may
// be a hidden iframe (prompt=none) that only the app can see. It reports
// whether a code was issued.
func redirectWithCode(w http.ResponseWriter, r *http.Request, store *Store, p url.Values, userID string, authTime int64, sessionID string) bool {
	code, err := store.CreateAuthCode(p.Get("client_id"), userID, p.Get("redirect_uri"), p.Get("scope"),
		p.Get("nonce"), p.Get("code_challenge"), p.Get("code_challenge_method"), authTime, sessionID)
	if err != nil {
		log.Printf("[iam.authorize] create auth code tenant=%s: %v", store.TenantID(), err)
		redirectToClient(w, r, p.Get("redirect_uri"), "error", "server_error", p.Get("state"))
		return false
	}
	redirectToClient(w, r, p.Get("redirect_uri"), "code", code, p.Get("state"))
	return true
}

// validateAuthorize checks what must hold before /authorize may redirect at
// all: a client of this tenant, its registered redirect_uri, and PKCE for a
// public client. It returns the error description, "" when valid, and a
// non-nil error only when the client lookup itself failed (#359).
func validateAuthorize(store *Store, p url.Values) (string, error) {
	client, err := store.GetClient(p.Get("client_id"))
	if errors.Is(err, sql.ErrNoRows) {
		return "unknown client_id", nil
	}
	if err != nil {
		return "", err
	}
	if !isValidRedirectURI(client, p.Get("redirect_uri")) {
		return "invalid redirect_uri", nil
	}
	// Public clients (token_endpoint_auth_method=none) must use PKCE; the
	// token endpoint rejects the same case later, but refusing to mint the
	// code closes the gap earlier.
	if client.Public && p.Get("code_challenge") == "" {
		return "PKCE required for public clients", nil
	}
	// /token verifies S256 only; refuse any other method here instead of
	// minting a code that can never be redeemed.
	if p.Get("code_challenge") != "" && p.Get("code_challenge_method") != "S256" {
		return "code_challenge_method must be S256", nil
	}
	return "", nil
}

// sessionPolicy is what the app asked of an existing session (OIDC Core
// §3.1.2.1): prompt=login forces the form, prompt=none forbids it, max_age
// bounds the session age in seconds (-1 = no bound).
type sessionPolicy struct {
	login, none bool
	maxAge      int64
}

// parseSessionPolicy reads prompt and max_age; ok=false means invalid_request.
func parseSessionPolicy(p url.Values) (pol sessionPolicy, ok bool) {
	prompts := strings.Fields(p.Get("prompt"))
	for _, v := range prompts {
		pol.login = pol.login || v == "login"
		pol.none = pol.none || v == "none"
	}
	if pol.none && len(prompts) > 1 {
		return pol, false
	}
	pol.maxAge = -1
	if v := p.Get("max_age"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return pol, false
		}
		pol.maxAge = n
	}
	return pol, true
}

// accepts reports whether sess satisfies the policy without a new sign-in.
// max_age=0 always demands one; otherwise the age may equal max_age.
func (pol sessionPolicy) accepts(sess *Session) bool {
	if sess == nil || pol.login || pol.maxAge == 0 {
		return false
	}
	return pol.maxAge < 0 || timeNow().Unix()-sess.AuthTime <= pol.maxAge
}

// presentedSession resolves the browser's lk_session in the request's tenant.
// No cookie or no usable session gives nil, nil; err is a store failure.
func presentedSession(r *http.Request, store *Store) (*Session, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return nil, nil
	}
	sess, err := store.GetSession(c.Value)
	if errors.Is(err, ErrNoSession) {
		return nil, nil
	}
	return sess, err
}
