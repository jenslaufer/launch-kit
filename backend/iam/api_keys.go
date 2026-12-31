package iam

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

const maxAPIKeyName = 100 // characters

var apiKeyDays = []int{30, 90, 365}

const defaultAPIKeyDays = 90

// APIKeys serves /api-keys?client_id=…, where a signed-in user (SSO session)
// creates and revokes personal API keys for one client. A client without
// api_key_scopes answers 404.
func (h *Handler) APIKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		MethodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	c := authCtxFor(r)
	if err := r.ParseForm(); err != nil {
		c.message(w, http.StatusBadRequest, "keys.title", "login.too_large")
		return
	}
	store := h.tenantStore(r)
	sess, err := presentedSession(r, store)
	if err != nil {
		apiKeysFailed(w, r, store, err)
		return
	}
	if sess == nil {
		c.message(w, http.StatusUnauthorized, "2fa.need_session", "2fa.need_session_body")
		return
	}
	user, err := store.GetUserByID(sess.UserID)
	if err != nil {
		apiKeysFailed(w, r, store, err)
		return
	}
	client, err := store.GetClient(r.URL.Query().Get("client_id"))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		apiKeysFailed(w, r, store, err)
		return
	}
	if err != nil || client.Public || len(client.APIKeyScopes) == 0 {
		c.message(w, http.StatusNotFound, "keys.title", "keys.not_offered")
		return
	}
	needsCode, err := h.needsSecondFactor(store, user.ID)
	if err != nil {
		apiKeysFailed(w, r, store, err)
		return
	}
	p := &apiKeyPage{h: h, w: w, r: r, c: c, store: store, user: user, client: client, needsCode: needsCode}
	switch {
	case r.Method == http.MethodGet:
		p.show(http.StatusOK, "", "")
	case !validLoginCSRF(r):
		p.show(http.StatusForbidden, "login.expired", "")
	case r.PostFormValue("action") == "create":
		p.create()
	case r.PostFormValue("action") == "revoke":
		p.revoke()
	default:
		p.show(http.StatusBadRequest, "keys.err_form", "")
	}
}

func apiKeysFailed(w http.ResponseWriter, r *http.Request, store *Store, err error) {
	log.Printf("[iam.api_keys] tenant=%q: %v", store.TenantID(), err)
	authCtxFor(r).message(w, http.StatusInternalServerError, "keys.title", "try_again_moment")
}

// apiKeyPage is one request to the page after its checks.
type apiKeyPage struct {
	h         *Handler
	w         http.ResponseWriter
	r         *http.Request
	c         authCtx
	store     *Store
	user      *User
	client    *Client
	needsCode bool
}

func (p *apiKeyPage) fail(err error) { apiKeysFailed(p.w, p.r, p.store, err) }

// show renders the list and the create form. errKey and noticeKey name texts.
// A refused form keeps its entries.
func (p *apiKeyPage) show(status int, errKey, noticeKey string) {
	keys, err := p.store.ListAPIKeys(p.user.ID, p.client.ID)
	if err != nil {
		p.fail(err)
		return
	}
	d := p.page()
	d.Error, d.Notice = p.c.t.get(errKey), p.c.t.get(noticeKey)
	d.KeyID, d.CSRF = uuid.NewString(), loginCSRFToken(p.w, p.r, tenantctx.SlugFromContext(p.r.Context()))
	d.NeedsCode = p.needsCode
	now := timeNow()
	for _, k := range keys {
		row := apiKeyRow{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Scopes: effectiveScopes(k.Scopes, p.client.APIKeyScopes),
			Created: p.c.day(k.CreatedAt), Expires: p.c.day(k.ExpiresAt), Expired: !k.ExpiresAt.After(now)}
		if used, err := time.Parse(dayFormat, k.LastUsedOn); err == nil {
			row.LastUsed = p.c.day(used)
		}
		d.Keys = append(d.Keys, row)
	}
	kept := url.Values{}
	if errKey != "" && p.r.PostFormValue("action") == "create" {
		kept = p.r.PostForm
	}
	d.Name = kept.Get("name")
	for _, s := range p.client.APIKeyScopes {
		d.Scopes = append(d.Scopes, apiKeyChoice{s, slices.Contains(kept["scope"], s)})
	}
	days := defaultAPIKeyDays
	if n, _ := strconv.Atoi(kept.Get("days")); slices.Contains(apiKeyDays, n) {
		days = n
	}
	for _, n := range apiKeyDays {
		d.Days = append(d.Days, apiKeyChoice{strconv.Itoa(n), n == days})
	}
	p.c.render(p.w, status, d)
}

func (p *apiKeyPage) page() apiKeysPageData {
	return apiKeysPageData{
		Title: p.c.t.get("keys.title"),
		Intro: fmt.Sprintf(p.c.t.get("keys.intro"), p.client.Name),
		Self:  "?" + url.Values{"client_id": {p.client.ID}}.Encode(),
	}
}

// parse reads the create form; msg names the text of the first mistake.
func (p *apiKeyPage) parse() (n NewAPIKey, msg string) {
	f := p.r.PostForm
	n = NewAPIKey{ID: f.Get("key_id"), Name: strings.TrimSpace(f.Get("name"))}
	n.Days, _ = strconv.Atoi(f.Get("days"))
	for _, s := range p.client.APIKeyScopes {
		if slices.Contains(f["scope"], s) {
			n.Scopes = append(n.Scopes, s)
		}
	}
	undefined := func(s string) bool { return !slices.Contains(p.client.APIKeyScopes, s) }
	switch {
	case uuid.Validate(n.ID) != nil:
		return n, "keys.err_form"
	case n.Name == "" || utf8.RuneCountInString(n.Name) > maxAPIKeyName:
		return n, "keys.err_name"
	case len(n.Scopes) == 0 || slices.ContainsFunc(f["scope"], undefined):
		return n, "keys.err_scope"
	case !slices.Contains(apiKeyDays, n.Days):
		return n, "keys.err_days"
	}
	return n, ""
}

func (p *apiKeyPage) create() {
	n, msg := p.parse()
	if msg != "" {
		p.show(http.StatusBadRequest, msg, "")
		return
	}
	// Look before the code is checked: a full list or a re-sent form (reload
	// of the page that showed the key) should not spend one.
	keys, err := p.store.ListAPIKeys(p.user.ID, p.client.ID)
	if err != nil {
		p.fail(err)
		return
	}
	active := 0
	for _, k := range keys {
		if k.ID == n.ID {
			p.show(http.StatusOK, "", "keys.already_created")
			return
		}
		if k.ExpiresAt.After(timeNow()) {
			active++
		}
	}
	if active >= maxAPIKeys {
		p.show(http.StatusConflict, "keys.err_limit", "")
		return
	}
	if p.needsCode && !p.checkCode() {
		return
	}
	key, err := p.store.CreateAPIKey(p.user.ID, p.client.ID, n)
	switch {
	case errors.Is(err, ErrAPIKeyExists):
		p.show(http.StatusOK, "", "keys.already_created")
		return
	case errors.Is(err, ErrTooManyAPIKeys):
		p.show(http.StatusConflict, "keys.err_limit", "")
		return
	case err != nil:
		p.fail(err)
		return
	}
	p.audit(audit.ActionAPIKeyCreate, audit.ResultSuccess, n.Name, n.ID, fmt.Sprintf("client=%s scopes=%v days=%d", p.client.ID, n.Scopes, n.Days))
	p.mailOwner(n)
	d := p.page()
	d.NewKey = key
	p.c.render(p.w, http.StatusOK, d)
}

// mailOwner tells the user about the new key. It outlives a password reset, so
// they must hear of one that somebody else made in their session.
func (p *apiKeyPage) mailOwner(n NewAPIKey) {
	if p.h.Mailer == nil {
		return
	}
	link := p.h.tenantAuthBase(p.r) + "/api-keys" + p.page().Self
	body := fmt.Sprintf(p.c.t.get("mail.key.body"), html.EscapeString(p.client.Name), html.EscapeString(n.Name),
		html.EscapeString(strings.Join(n.Scopes, ", ")), n.Days, html.EscapeString(link))
	mailer, tenantID, to, subject := p.h.Mailer, p.store.TenantID(), p.user.Email, p.c.t.get("mail.key.subject")
	go func() { // the page must not wait for SMTP
		if err := mailer(tenantID, to, subject, body); err != nil {
			log.Printf("[iam.api_keys] mail send failed tenant=%q: %v", tenantID, err)
		}
	}()
}

// checkCode checks the TOTP or recovery code under the account limit of the
// sign-in, which counts the attempt before the check. On false it has
// answered.
func (p *apiKeyPage) checkCode() bool {
	refuse := func(status int, msg, detail string) bool {
		p.audit(audit.ActionAPIKeyCreate, audit.ResultFailure, "", "", "client="+p.client.ID+" 2fa="+detail)
		p.show(status, msg, "")
		return false
	}
	allowed, err := p.store.ReserveTwoFactorAttempt(p.user.ID)
	if err != nil {
		p.fail(err)
		return false
	}
	if !allowed {
		return refuse(http.StatusTooManyRequests, "2fa.blocked", "blocked")
	}
	_, err = p.store.VerifySecondFactor(p.user.ID, p.r.PostFormValue("otp"))
	if errors.Is(err, ErrTwoFactorCode) {
		return refuse(http.StatusUnauthorized, "2fa.wrong", "wrong_code")
	}
	if err != nil {
		p.fail(err)
		return false
	}
	if err := p.store.ClearTwoFactorFailures(p.user.ID); err != nil {
		log.Printf("[iam.api_keys] clear failures tenant=%q: %v", p.store.TenantID(), err)
	}
	return true
}

func (p *apiKeyPage) revoke() {
	k, err := p.store.RevokeAPIKey(p.user.ID, p.client.ID, p.r.PostFormValue("key_id"))
	if err != nil {
		p.fail(err)
		return
	}
	if k == nil { // already gone, or not theirs: the list shows what is left
		p.show(http.StatusOK, "", "")
		return
	}
	p.audit(audit.ActionAPIKeyRevoke, audit.ResultSuccess, k.Name, k.ID, "client="+p.client.ID)
	p.show(http.StatusOK, "", "keys.revoked")
}

func (p *apiKeyPage) audit(action audit.Action, result audit.Result, name, id, detail string) {
	p.h.recordAuthorizeAudit(p.store, audit.Entry{
		Actor:    p.user.Email,
		ActorID:  p.user.ID,
		Action:   action,
		Target:   name,
		TargetID: id,
		Result:   result,
		Detail:   detail,
	})
}

// Introspect serves POST /introspect (RFC 7662): a confidential client asks
// whether a personal API key is valid. Any other token, and any key that is
// not a valid one of this client, is just inactive.
func (h *Handler) Introspect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		MethodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	if err := r.ParseForm(); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}
	store := h.tenantStore(r)
	clientID, secret := extractClientCredentials(r)
	client, err := store.GetClient(clientID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		introspectFailed(w, store, err)
		return
	}
	known := err == nil && !client.Public
	var check secretCheck
	if known {
		check = h.checkedSecrets.check(client, secret, func() secretCheck {
			allowed, retryAfter := h.introspectAllowed(r, client.ID, false)
			return secretCheck{ok: allowed && store.ValidateClientSecret(client, secret), limited: !allowed, retryAfter: retryAfter}
		})
	} else {
		allowed, retryAfter := h.introspectAllowed(r, "", false)
		check = secretCheck{limited: !allowed, retryAfter: retryAfter}
	}
	if check.limited {
		introspectLimited(w, check.retryAfter)
		return
	}
	if !check.ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="introspect"`)
		WriteError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}
	if allowed, retryAfter := h.introspectAllowed(r, client.ID, true); !allowed {
		introspectLimited(w, retryAfter)
		return
	}
	token := r.PostFormValue("token")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}
	k, err := store.IntrospectAPIKey(client, token)
	if err != nil {
		introspectFailed(w, store, err)
		return
	}
	if k == nil {
		WriteTokenJSON(w, http.StatusOK, map[string]bool{"active": false})
		return
	}
	WriteTokenJSON(w, http.StatusOK, struct {
		Active   bool   `json:"active"`
		Sub      string `json:"sub"`
		ClientID string `json:"client_id"`
		Scope    string `json:"scope"`
		Exp      int64  `json:"exp"`
	}{true, k.UserID, client.ID, strings.Join(k.Scopes, " "), k.ExpiresAt.Unix()})
}

func (h *Handler) introspectAllowed(r *http.Request, clientID string, authenticated bool) (bool, int) {
	if h.IntrospectAllowed == nil {
		return true, 0
	}
	return h.IntrospectAllowed(r, clientID, authenticated)
}

func introspectLimited(w http.ResponseWriter, retryAfter int) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	WriteError(w, http.StatusTooManyRequests, "too_many_requests", "rate limit exceeded")
}

func introspectFailed(w http.ResponseWriter, store *Store, err error) {
	log.Printf("[iam.introspect] tenant=%q: %v", store.TenantID(), err)
	WriteError(w, http.StatusInternalServerError, "server_error", "introspection failed")
}
