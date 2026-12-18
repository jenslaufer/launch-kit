package iam

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
	"golang.org/x/crypto/bcrypt"
)

// Hosted sign-up: the form takes name and email only. The mail link proves
// the address; behind it the user sets the password, the account is created
// verified, and the authorize flow continues with a code. Nobody can set a
// password for an address they do not read, so a sign-up with someone else's
// email never yields an account the stranger can use.

// SignupTokenTTL bounds how long a verify link works.
const SignupTokenTTL = 24 * time.Hour

// signupMailInterval is the minimum gap between two verify mails to one
// address, so the form cannot flood an inbox.
const signupMailInterval = 5 * time.Minute

const maxSignupName = 200

// errSignupToken means the token is unknown, expired or of another tenant.
var errSignupToken = errors.New("invalid or expired signup token")

// --- Store ---

// CreateSignupToken stores a pending sign-up for email and returns the raw
// token; only its hash is kept. Expired rows of the tenant go on the way.
func (s *Store) CreateSignupToken(email, name string) (string, error) {
	now := time.Now().UTC()
	if _, err := s.db.Exec("DELETE FROM signup_tokens WHERE tenant_id = ? AND expires_at <= ?", s.tenantID, now); err != nil {
		return "", err
	}
	token := randomToken()
	_, err := s.db.Exec(
		"INSERT INTO signup_tokens (token_hash, tenant_id, email, name, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)",
		hashSessionID(token), s.tenantID, email, name, now, now.Add(SignupTokenTTL),
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

// SignupMailRecent reports whether a verify mail went to email within
// signupMailInterval.
func (s *Store) SignupMailRecent(email string) (bool, error) {
	var n int
	err := s.db.QueryRow(
		"SELECT COUNT(*) FROM signup_tokens WHERE tenant_id = ? AND lower(email) = lower(?) AND created_at > ?",
		s.tenantID, email, time.Now().UTC().Add(-signupMailInterval),
	).Scan(&n)
	return n > 0, err
}

// emailKnown reports whether the tenant has an account for email in any
// capitalisation.
func (s *Store) emailKnown(email string) (bool, error) {
	var n int
	err := s.db.QueryRow(
		"SELECT COUNT(*) FROM users WHERE tenant_id = ? AND lower(email) = lower(?)", s.tenantID, email,
	).Scan(&n)
	return n > 0, err
}

// claimSignupNotice records a "you already have an account" mail to email and
// reports whether one may go out: false while the last one is younger than
// signupMailInterval. The upsert decides atomically.
func (s *Store) claimSignupNotice(email string) (bool, error) {
	now := time.Now().UTC()
	res, err := s.db.Exec(
		`INSERT INTO signup_notices (tenant_id, email, sent_at) VALUES (?, lower(?), ?)
		 ON CONFLICT (tenant_id, email) DO UPDATE SET sent_at = excluded.sent_at
		 WHERE signup_notices.sent_at <= ?`,
		s.tenantID, email, now, now.Add(-signupMailInterval),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GetSignupToken returns the email and name of a valid pending sign-up.
func (s *Store) GetSignupToken(token string) (email, name string, err error) {
	err = s.db.QueryRow(
		"SELECT email, name FROM signup_tokens WHERE token_hash = ? AND tenant_id = ? AND expires_at > ?",
		hashSessionID(token), s.tenantID, time.Now().UTC(),
	).Scan(&email, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errSignupToken
	}
	return email, name, err
}

// ConsumeSignupToken creates the verified user of a pending sign-up and drops
// every pending sign-up of that email, in any spelling, in one transaction.
// ErrDuplicate means the email got an account meanwhile, in any spelling; the
// tokens are then spent too. An empty name keeps the one from the sign-up form.
func (s *Store) ConsumeSignupToken(token, password, name string) (*User, error) {
	email, formName, err := s.GetSignupToken(token)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = formName
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.Exec("DELETE FROM signup_tokens WHERE tenant_id = ? AND lower(email) = lower(?)", s.tenantID, email)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errSignupToken // a concurrent request consumed it
	}
	// UNIQUE(tenant_id, email) is case-sensitive, so check other spellings here.
	var known int
	if err := tx.QueryRow("SELECT COUNT(*) FROM users WHERE tenant_id = ? AND lower(email) = lower(?)", s.tenantID, email).Scan(&known); err != nil {
		return nil, err
	}
	if known > 0 {
		if err := tx.Commit(); err != nil { // keep the token delete
			return nil, err
		}
		return nil, ErrDuplicate
	}
	u := &User{
		ID: uuid.NewString(), TenantID: s.tenantID, Email: email, PasswordHash: string(hash),
		Name: name, Role: "user", CreatedAt: time.Now().UTC(), EmailVerified: true,
	}
	_, err = tx.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at, email_verified) VALUES (?, ?, ?, ?, ?, ?, ?, 1)",
		u.ID, u.TenantID, u.Email, u.PasswordHash, u.Name, u.Role, u.CreatedAt,
	)
	if err != nil {
		err = asDuplicate(err)
		if errors.Is(err, ErrDuplicate) {
			// Keep the token delete: the address has an account now.
			if cerr := tx.Commit(); cerr != nil {
				return nil, cerr
			}
		}
		return nil, err
	}
	return u, tx.Commit()
}

// --- Handlers ---

// registrationOpen applies the tenant's registration policy; a nil policy
// allows registration.
func (h *Handler) registrationOpen(r *http.Request) (bool, error) {
	if h.Registration == nil {
		return true, nil
	}
	return h.Registration.IsRegistrationEnabled(tenantctx.FromContext(r.Context()))
}

// signupAllowed answers a browser with a German page and returns false when
// the tenant takes no sign-ups.
func (h *Handler) signupAllowed(w http.ResponseWriter, r *http.Request) bool {
	ok, err := h.registrationOpen(r)
	if err != nil {
		log.Printf("[iam.signup] registration policy tenant=%s: %v", tenantctx.FromContext(r.Context()), err)
		RenderMessage(w, r, http.StatusInternalServerError, "Registrierung nicht möglich",
			"Bitte versuche es in einem Moment erneut.")
		return false
	}
	if !ok {
		RenderMessage(w, r, http.StatusForbidden, "Registrierung nicht möglich",
			"Für diese App ist keine Registrierung möglich.")
		return false
	}
	return true
}

// signupPage builds the sign-up form for the authorize query of r.
func (h *Handler) signupPage(r *http.Request) signupPageData {
	return signupPageData{
		Title:      "Konto erstellen",
		Heading:    "Konto erstellen",
		ClientName: h.clientName(r, r.URL.Query()),
		LoginURL:   h.appLoginURL(r),
	}
}

// SignupPage renders GET /register.
func (h *Handler) SignupPage(w http.ResponseWriter, r *http.Request) {
	if h.signupAllowed(w, r) {
		renderAuthPage(w, r, http.StatusOK, h.signupPage(r))
	}
}

// SignupForm handles the urlencoded POST /register. Every valid request gets
// the same page, padded like forgot-password, so the form never tells whether
// the email has an account. A new email gets a verify link, a known one a
// hint to reset the password. The form fields come from the body only; the
// URL keeps the authorize query.
func (h *Handler) SignupForm(w http.ResponseWriter, r *http.Request) {
	if !h.signupAllowed(w, r) {
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodySize))
	form, perr := url.ParseQuery(string(b))
	if err != nil || perr != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}
	// No trimming needed: EmailRegex rejects whitespace.
	email := form.Get("email")
	name := strings.TrimSpace(form.Get("name"))
	if msg := signupInputError(email, name); msg != "" {
		page := h.signupPage(r)
		page.Error, page.Email, page.Name = msg, email, name
		renderAuthPage(w, r, http.StatusBadRequest, page)
		return
	}

	start := time.Now()
	h.sendSignupMail(r, email, name)
	padResponse(start)
	renderAuthPage(w, r, http.StatusOK, messagePageData{
		Title:   "Postfach prüfen",
		Heading: "Postfach prüfen",
		Body:    "Wir haben dir eine E-Mail geschickt. Bestätige darin deine Adresse, dann legst du dein Passwort fest.",
	})
}

func signupInputError(email, name string) string {
	if len(email) > 254 || !EmailRegex.MatchString(email) {
		return "Bitte gib eine gültige E-Mail-Adresse ein."
	}
	if name == "" || len(name) > maxSignupName {
		return "Bitte gib deinen Namen ein (höchstens 200 Zeichen)."
	}
	return ""
}

// padResponse sleeps until the forgot-password minimum delay plus jitter has
// passed since start.
func padResponse(start time.Time) {
	target := forgotPasswordMinDelay + cryptoRandDuration(100*time.Millisecond)
	if elapsed := time.Since(start); elapsed < target {
		time.Sleep(target - elapsed)
	}
}

// sendSignupMail mails the verify link, or for a known email the reset hint.
// Failures are logged only: the answer must not differ.
func (h *Handler) sendSignupMail(r *http.Request, email, name string) {
	store := h.tenantStore(r)
	tenantID := tenantctx.FromContext(r.Context())
	// Links carry the authorize query only for a real client of this tenant,
	// so nobody gets text of their choice into a trusted mail.
	withQuery := func(u string) string {
		if h.appLoginURL(r) == "" {
			return u
		}
		return withAuthorizeQuery(u, r.URL.Query())
	}

	known, err := store.emailKnown(email)
	if err != nil {
		log.Printf("[iam.signup] user lookup tenant=%q: %v", tenantID, err)
		return
	}
	var subject, body string
	if known {
		ok, err := store.claimSignupNotice(email)
		if err != nil {
			log.Printf("[iam.signup] notice throttle tenant=%q: %v", tenantID, err)
			return
		}
		if !ok {
			return
		}
		subject = "Du hast bereits ein Konto"
		body = fmt.Sprintf(`<!DOCTYPE html><html><body>
<p>Für diese E-Mail-Adresse gibt es bereits ein Konto. Falls du dein Passwort nicht mehr weißt, setze es hier zurück:</p>
<p><a href="%s">Passwort zurücksetzen</a></p>
<p>Wenn du das nicht warst, ignoriere diese E-Mail.</p>
</body></html>`, html.EscapeString(withQuery(h.tenantAuthBase(r)+"/forgot-password")))
	} else {
		recent, err := store.SignupMailRecent(email)
		if err != nil {
			log.Printf("[iam.signup] throttle check tenant=%q: %v", tenantID, err)
			return
		}
		if recent {
			return
		}
		token, err := store.CreateSignupToken(email, name)
		if err != nil {
			log.Printf("[iam.signup] create token tenant=%q: %v", tenantID, err)
			return
		}
		subject = "Bestätige deine E-Mail-Adresse"
		body = fmt.Sprintf(`<!DOCTYPE html><html><body>
<p>Bestätige deine E-Mail-Adresse und lege dein Passwort fest:</p>
<p><a href="%s">Konto erstellen</a></p>
<p>Der Link ist 24 Stunden gültig. Wenn du dich nicht registriert hast, ignoriere diese E-Mail.</p>
</body></html>`, html.EscapeString(withQuery(h.tenantAuthBase(r)+"/verify-email/"+token)))
	}

	if h.Mailer == nil {
		return
	}
	// Async, like forgot-password: SMTP latency must not reveal the branch.
	mailer := h.Mailer
	go func() {
		if err := mailer(tenantID, email, subject, body); err != nil {
			log.Printf("[iam.signup] mail send failed tenant=%q: %v", tenantID, err)
		}
	}()
}

// VerifyEmail handles the link of the sign-up mail.
// GET  /verify-email/{token} — the set-password form; never spends the token,
// since mail scanners prefetch links.
// POST /verify-email/{token} — creates the verified user. With a valid
// authorize query it starts the SSO session and redirects to the client with
// a code; else it shows a success page.
func (h *Handler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/verify-email/")
	if token == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "token required")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the URL holds the token
	if !h.signupAllowed(w, r) {
		return
	}
	store := h.tenantStore(r)
	invalid := func() {
		renderAuthPage(w, r, http.StatusNotFound, messagePageData{
			Heading: "Ungültiger oder abgelaufener Bestätigungslink.",
			Body:    "Starte die Registrierung bitte erneut.",
		})
	}

	if r.Method == http.MethodGet {
		email, name, err := store.GetSignupToken(token)
		if err != nil {
			invalid()
			return
		}
		renderAuthPage(w, r, http.StatusOK, passwordFormData{
			Title:         "Passwort festlegen",
			Heading:       "Passwort festlegen",
			Email:         email,
			NameField:     true,
			Name:          name,
			PasswordLabel: "Passwort",
			SubmitLabel:   "Konto erstellen",
			CSRF:          loginCSRFToken(w, r, tenantctx.SlugFromContext(r.Context())),
		})
		return
	}

	if !IsFormPost(r) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "form data required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFormBody)
	if err := r.ParseForm(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RenderMessage(w, r, http.StatusRequestEntityTooLarge, "Registrierung nicht möglich",
				"Die Anfrage ist zu groß. Bitte öffne den Link aus der E-Mail erneut.")
			return
		}
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid form data")
		return
	}
	// Login CSRF (#352): the POST signs the browser in, so another site must
	// not post a token of its own account from the victim's browser.
	if !validLoginCSRF(r) {
		renderAuthPage(w, r, http.StatusForbidden, messagePageData{
			Heading:  "Sitzung abgelaufen",
			Body:     "Bitte öffne den Link aus der E-Mail erneut.",
			RetryURL: withAuthorizeQuery(h.tenantAuthBase(r)+r.URL.Path, r.URL.Query()),
		})
		return
	}
	// The form posts back to the mail link, so r.URL keeps the authorize query.
	password, _, ok := parsePasswordFromRequest(w, r, withAuthorizeQuery(h.tenantAuthBase(r)+r.URL.Path, r.URL.Query()))
	if !ok {
		return
	}
	// The page shows the name from the sign-up form; the mailbox owner confirms
	// or changes it. Older pages without the field keep the form's name.
	name := ""
	if _, sent := r.PostForm["name"]; sent {
		name = strings.TrimSpace(r.PostFormValue("name"))
		if name == "" || len(name) > maxSignupName {
			renderAuthPage(w, r, http.StatusBadRequest, messagePageData{
				Heading:  "Bitte gib deinen Namen ein (höchstens 200 Zeichen).",
				RetryURL: withAuthorizeQuery(h.tenantAuthBase(r)+r.URL.Path, r.URL.Query()),
			})
			return
		}
	}
	user, err := store.ConsumeSignupToken(token, password, name)
	switch {
	case errors.Is(err, ErrDuplicate):
		renderAuthPage(w, r, http.StatusConflict, messagePageData{
			Title:    "Konto existiert bereits",
			Heading:  "Konto existiert bereits",
			Body:     "Für diese E-Mail-Adresse gibt es schon ein Konto. Melde dich damit an.",
			LoginURL: h.appLoginURL(r),
		})
		return
	case errors.Is(err, errSignupToken):
		invalid()
		return
	case err != nil:
		log.Printf("[iam.signup] create user tenant=%q: %v", store.TenantID(), err)
		RenderMessage(w, r, http.StatusInternalServerError, "Registrierung fehlgeschlagen",
			"Bitte versuche es in einem Moment erneut.")
		return
	}
	h.recordAuthorizeAudit(store, audit.Entry{
		Actor: user.Email, ActorID: user.ID, Action: audit.ActionRegister,
		Target: user.Email, TargetID: user.ID, Result: audit.ResultSuccess, Detail: "hosted",
	})

	q := r.URL.Query()
	if desc, err := validateAuthorize(store, q); err != nil || desc != "" || q.Get("response_type") != "code" {
		renderAuthPage(w, r, http.StatusOK, messagePageData{
			Title:   "Konto erstellt",
			Heading: "Konto erstellt",
			Body:    "Dein Konto ist bereit. Du kannst dich jetzt anmelden.",
		})
		return
	}
	authTime := time.Now().Unix()
	sid := startSession(w, r, store, tenantctx.SlugFromContext(r.Context()), user.ID, authTime, h.SessionTTL)
	if sid == "" {
		renderAuthPage(w, r, http.StatusOK, messagePageData{
			Title:    "Konto erstellt",
			Heading:  "Konto erstellt",
			Body:     "Dein Konto ist bereit. Bitte melde dich an.",
			LoginURL: h.appLoginURL(r),
		})
		return
	}
	if redirectWithCode(w, r, store, q, user.ID, authTime, sid) {
		h.auditSignIn(store, user.ID, user.Email, "signup")
	}
}
