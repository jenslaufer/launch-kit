package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
)

// --- environment ---

const (
	tfKey      = "totp-test-totp-test-totp-test-totp-test"
	tfEmail    = "totp@example.com"
	tfPassword = "secret12"
	tfRedirect = "https://app.example/cb"
)

var (
	tfRSAOnce sync.Once
	tfRSA     *rsa.PrivateKey
)

func tfSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	tfRSAOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		tfRSA = k
	})
	return tfRSA
}

// tfEnv is a hosted login with one user and one confidential client, the
// enrollment page mounted, and the instance switch as given.
type tfEnv struct {
	srv      *httptest.Server
	h        *Handler
	store    *Store
	audit    *audit.Log
	user     *User
	clientID string
	secret   string
}

func newTFEnv(t *testing.T, enabled bool) *tfEnv {
	t.Helper()
	return newTFEnvOn(t, enabled, newTestDB(t))
}

// newWALTestDB is newTestDB in a file: concurrent requests need pooled
// connections that share one database, which ":memory:" does not give.
func newWALTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "iam.db")+
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rows, err := newTestDB(t).Query("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type DESC")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var ddl string
		if err := rows.Scan(&ddl); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("%s: %v", ddl, err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return db
}

func newTFEnvOn(t *testing.T, enabled bool, db *sql.DB) *tfEnv {
	t.Helper()
	t.Setenv("DISABLE_SECURE_COOKIE", "true")
	root := NewStore(db)
	root.SetEncryptionKey(tfKey)
	tokens := NewTokenService(tfSigningKey(t), "http://test-issuer")
	h := NewHandler(root, NewStaticTokenRegistry(tokens), "http://test-issuer")
	h.TwoFactorEnabled = enabled
	log, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	h.AuditLog = log

	mux := http.NewServeMux()
	mux.HandleFunc("/login", h.Login)
	mux.HandleFunc("/authorize", h.Authorize)
	mux.HandleFunc("/logout", h.Logout)
	mux.HandleFunc("/token", h.Token)
	mux.HandleFunc("/two-factor", h.TwoFactor)
	mux.HandleFunc("/api-keys", h.APIKeys)
	mux.HandleFunc("/introspect", h.Introspect)
	mux.HandleFunc("/userinfo", h.UserInfo)
	mux.HandleFunc("/admin/users", h.AdminListUsers)
	mux.HandleFunc("/admin/clients", h.AdminListClients)
	mux.HandleFunc("/reset-password/", h.ResetPassword)
	srv := httptest.NewServer(injectTenant(mux))
	t.Cleanup(srv.Close)

	store := root.ForTenant(harnessTenantID)
	u, err := store.CreateUser(tfEmail, tfPassword, "TOTP")
	if err != nil {
		t.Fatal(err)
	}
	c, sec, err := store.CreateClient("App", []string{tfRedirect})
	if err != nil {
		t.Fatal(err)
	}
	return &tfEnv{srv: srv, h: h, store: store, audit: log, user: u, clientID: c.ID, secret: sec}
}

// enroll turns TOTP on for the env's user through the store and returns the
// secret and the recovery codes.
func (e *tfEnv) enroll(t *testing.T) ([]byte, []string) {
	t.Helper()
	return enrollUser(t, e.store, e.user.ID)
}

func enrollUser(t *testing.T, s *Store, userID string) ([]byte, []string) {
	t.Helper()
	b32, err := s.StartTwoFactorEnrollment(userID)
	if err != nil {
		t.Fatalf("start enrollment: %v", err)
	}
	secret := decodeSecret(t, b32)
	codes, err := s.ConfirmTwoFactor(userID, totpCode(secret, totpStep(timeNow())))
	if err != nil {
		t.Fatalf("confirm enrollment: %v", err)
	}
	return secret, codes
}

func decodeSecret(t *testing.T, b32 string) []byte {
	t.Helper()
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatalf("secret %q: %v", b32, err)
	}
	return b
}

// nextCode is a code the server accepts right after enrollment: the step
// after the one the confirmation used.
func nextCode(secret []byte) string { return totpCode(secret, totpStep(timeNow())+1) }

// wrongCode is a six-digit code that matches no step in the window.
func wrongCode(secret []byte) string {
	for i := 0; ; i++ {
		c := strings.Repeat(string(rune('0'+i%10)), 6)
		if _, ok := matchTOTP(secret, c, timeNow()); !ok {
			return c
		}
	}
}

// passwordStep posts the hosted login form with password and returns the
// response, its body and the pending second-factor cookie (nil when none).
func (e *tfEnv) passwordStep(t *testing.T, password string) (*http.Response, string, *http.Cookie) {
	t.Helper()
	form := authorizeQuery(e.clientID, tfRedirect)
	form.Set("email", tfEmail)
	form.Set("password", password)
	resp, err := postLogin(noRedirectClient(), e.srv.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp), findCookie(resp, twoFactorCookie)
}

// codeStep posts the code form of a pending sign-in.
func (e *tfEnv) codeStep(t *testing.T, pending *http.Cookie, code string) (*http.Response, string) {
	t.Helper()
	form := authorizeQuery(e.clientID, tfRedirect)
	form.Set("step", "two_factor")
	form.Set("otp", code)
	var cookies []*http.Cookie
	if pending != nil {
		cookies = append(cookies, pending)
	}
	resp, err := postLogin(noRedirectClient(), e.srv.URL+"/authorize", form, cookies...)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

// signInWithCode runs both steps and returns the final response.
func (e *tfEnv) signInWithCode(t *testing.T, code string) (*http.Response, string) {
	t.Helper()
	resp, body, pending := e.passwordStep(t, tfPassword)
	assertCodePage(t, resp, body)
	return e.codeStep(t, pending, code)
}

// tokens exchanges the code of a redirect and returns the ID token claims
// and the refresh token.
func (e *tfEnv) tokens(t *testing.T, resp *http.Response) (map[string]interface{}, string) {
	t.Helper()
	q := redirectParams(t, resp, tfRedirect)
	return exchange(t, &testEnv{srv: e.srv}, e.clientID, e.secret, tfRedirect, q.Get("code"))
}

func (e *tfEnv) sessionCookie(t *testing.T) *http.Cookie {
	t.Helper()
	id, err := e.store.CreateSession(e.user.ID, timeNow().Unix(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: SessionCookie, Value: id}
}

// page requests the enrollment page with the given method, form and cookies.
func (e *tfEnv) page(t *testing.T, method string, form url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+"/two-factor", body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

// pagePost posts the enrollment form with a valid CSRF pair.
func (e *tfEnv) pagePost(t *testing.T, action, code string, sess *http.Cookie) (*http.Response, string) {
	t.Helper()
	form := url.Values{"action": {action}, "otp": {code}, loginCSRFField: {testLoginCSRF}}
	return e.page(t, http.MethodPost, form, sess, &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
}

func (e *tfEnv) active(t *testing.T) bool {
	t.Helper()
	on, err := e.store.TwoFactorActive(e.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return on
}

func (e *tfEnv) auditEntries(t *testing.T, action audit.Action) []audit.Entry {
	t.Helper()
	entries, err := e.audit.Query(harnessTenantID, string(action), 100)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func assertCodePage(t *testing.T, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 code page; Location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if !strings.Contains(body, `name="otp"`) || strings.Contains(body, `name="password"`) {
		t.Fatalf("code page not rendered: %s", body)
	}
}

func amrOf(claims map[string]interface{}) []string {
	raw, _ := claims["amr"].([]interface{})
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

func assertAMR(t *testing.T, claims map[string]interface{}, want ...string) {
	t.Helper()
	if got := amrOf(claims); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("amr = %v, want %v", got, want)
	}
}

// --- switch off: nothing changes ---

func TestTwoFactorOffEnrolledUserSignsInWithPasswordOnly(t *testing.T) {
	e := newTFEnv(t, false)
	e.enroll(t)

	resp, _, pending := e.passwordStep(t, tfPassword)
	if pending != nil {
		t.Error("switch off set a pending second-factor cookie")
	}
	claims, _ := e.tokens(t, resp)
	assertAMR(t, claims, "pwd")
	if !e.active(t) {
		t.Error("switch off dropped the stored secret; it must stay for when the switch is on again")
	}
}

func TestTwoFactorOffEnrollmentPageAnswers404(t *testing.T) {
	e := newTFEnv(t, false)
	sess := e.sessionCookie(t)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		resp, _ := e.page(t, method, url.Values{"action": {"enable"}}, sess)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s /two-factor = %d, want 404", method, resp.StatusCode)
		}
	}
}

func TestTwoFactorOffJSONLoginIssuesTokensForEnrolledUser(t *testing.T) {
	e := newTFEnv(t, false)
	e.enroll(t)
	m := readJSON(t, postJSON(t, &testEnv{srv: e.srv}, "/login", `{"email":"`+tfEmail+`","password":"`+tfPassword+`"}`))
	if m["access_token"] == nil {
		t.Fatalf("switch off: /login = %v, want tokens", m)
	}
}

func TestTwoFactorOffLogoutPageHasNoEnrollmentLink(t *testing.T) {
	e := newTFEnv(t, false)
	body := e.logoutPage(t)
	if strings.Contains(body, "/two-factor") {
		t.Error("switch off: logout page links the enrollment page")
	}
}

// --- sign-in ---

func TestSignInWithoutTOTPIsUnchangedWithAMRPwd(t *testing.T) {
	e := newTFEnv(t, true)
	resp, _, pending := e.passwordStep(t, tfPassword)
	if pending != nil {
		t.Error("user without TOTP got a pending second-factor cookie")
	}
	claims, _ := e.tokens(t, resp)
	assertAMR(t, claims, "pwd")
}

func TestSignInWithTOTPShowsCodeStepWithoutCodeOrSession(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)

	resp, body, pending := e.passwordStep(t, tfPassword)
	assertCodePage(t, resp, body)
	if findCookie(resp, SessionCookie) != nil {
		t.Error("password step set an SSO session before the second factor")
	}
	if pending == nil || !pending.HttpOnly || pending.MaxAge <= 0 || pending.MaxAge > 300 {
		t.Fatalf("pending cookie = %+v, want HttpOnly with MaxAge <= 300", pending)
	}
	if n := countRows(t, e.store, "auth_codes"); n != 0 {
		t.Errorf("%d auth codes after the password step, want 0", n)
	}
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("%d sessions after the password step, want 0", n)
	}
}

func TestSignInWithValidCodeIssuesCodeAndAMRPwdOTP(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)

	resp, _ := e.signInWithCode(t, nextCode(secret))
	if c := findCookie(resp, twoFactorCookie); c == nil || c.MaxAge >= 0 {
		t.Errorf("pending cookie not cleared: %+v", c)
	}
	if findCookie(resp, SessionCookie) == nil {
		t.Error("no SSO session after the second factor")
	}
	claims, _ := e.tokens(t, resp)
	assertAMR(t, claims, "pwd", "otp")

	var found bool
	for _, a := range e.auditEntries(t, audit.ActionLoginSuccess) {
		found = found || strings.Contains(a.Detail, "2fa")
	}
	if !found {
		t.Error("no login_success audit entry with a 2fa detail")
	}
}

func TestSilentAuthorizeAndRefreshKeepAMRPwdOTP(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	resp, _ := e.signInWithCode(t, nextCode(secret))
	sess := findCookie(resp, SessionCookie)
	_, refresh := e.tokens(t, resp)

	q := authorizeQuery(e.clientID, tfRedirect)
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/authorize?"+q.Encode(), nil)
	req.AddCookie(sess)
	silent, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	silent.Body.Close()
	claims, _ := e.tokens(t, silent)
	assertAMR(t, claims, "pwd", "otp")

	r, err := http.PostForm(e.srv.URL+"/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {e.clientID}, "client_secret": {e.secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok := readJSON(t, r)
	idt, _ := tok["id_token"].(string)
	if idt == "" {
		t.Fatalf("refresh: %v", tok)
	}
	assertAMR(t, decodeJWTBody(t, idt), "pwd", "otp")
}

func TestFederatedSessionReportsAMRFed(t *testing.T) {
	e := newTFEnv(t, true)
	id, err := e.store.CreateSessionAMR(e.user.ID, timeNow().Unix(), time.Hour, []string{"fed"})
	if err != nil {
		t.Fatal(err)
	}
	q := authorizeQuery(e.clientID, tfRedirect)
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/authorize?"+q.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: id})
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	claims, _ := e.tokens(t, resp)
	assertAMR(t, claims, "fed")
}

func TestRecoveryCodeCompletesSignInOnce(t *testing.T) {
	e := newTFEnv(t, true)
	_, codes := e.enroll(t)

	resp, _ := e.signInWithCode(t, codes[0])
	claims, _ := e.tokens(t, resp)
	assertAMR(t, claims, "pwd", "otp")

	again, body := e.signInWithCode(t, codes[0])
	if again.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="otp"`) {
		t.Fatalf("used recovery code: status %d, want 401 code page", again.StatusCode)
	}

	// Typed loosely: upper case, without dashes, with spaces around.
	loose := "  " + strings.ToUpper(strings.ReplaceAll(codes[1], "-", "")) + " "
	ok, _ := e.signInWithCode(t, loose)
	if ok.StatusCode != http.StatusFound {
		t.Fatalf("second recovery code typed loosely: status %d, want 302", ok.StatusCode)
	}
}

func TestReusedCodeInSameWindowIsRefused(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	code := nextCode(secret)

	first, _ := e.signInWithCode(t, code)
	if first.StatusCode != http.StatusFound {
		t.Fatalf("first use: status %d, want 302", first.StatusCode)
	}
	again, _ := e.signInWithCode(t, code)
	if again.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed code: status %d, want 401", again.StatusCode)
	}
	// The confirmation code's step is used up too.
	older, _ := e.signInWithCode(t, totpCode(secret, totpStep(timeNow())))
	if older.StatusCode != http.StatusUnauthorized {
		t.Fatalf("code of an earlier step: status %d, want 401", older.StatusCode)
	}
}

func TestWrongCodeIsAuditedWithoutTheCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	bad := wrongCode(secret)

	resp, body := e.signInWithCode(t, bad)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="otp"`) {
		t.Fatalf("wrong code: status %d, want 401 code page", resp.StatusCode)
	}
	if findCookie(resp, SessionCookie) != nil || resp.Header.Get("Location") != "" {
		t.Fatal("wrong code issued a session or a redirect")
	}
	var found bool
	for _, a := range e.auditEntries(t, audit.ActionLoginFailed) {
		if strings.Contains(a.Detail, "2fa") {
			found = true
		}
		all := a.Detail + a.Actor + a.Target
		if strings.Contains(all, bad) || strings.Contains(all, encodeBase32Secret(secret)) {
			t.Errorf("audit entry leaks the code or secret: %+v", a)
		}
	}
	if !found {
		t.Error("no login_failed audit entry with a 2fa detail")
	}
}

func TestFiveWrongCodesDiscardThePendingSignIn(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	_, _, pending := e.passwordStep(t, tfPassword)
	bad := wrongCode(secret)

	for i := 1; i <= 4; i++ {
		resp, body := e.codeStep(t, pending, bad)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="otp"`) {
			t.Fatalf("wrong code %d: status %d, want 401 code page", i, resp.StatusCode)
		}
	}
	resp, body := e.codeStep(t, pending, bad)
	if !strings.Contains(body, `name="password"`) {
		t.Fatalf("5th wrong code: want the password form again, got status %d: %s", resp.StatusCode, body)
	}
	if c := findCookie(resp, twoFactorCookie); c == nil || c.MaxAge >= 0 {
		t.Error("5th wrong code did not clear the pending cookie")
	}

	// The discarded sign-in does not come back with a valid code.
	resp, body = e.codeStep(t, pending, nextCode(secret))
	if resp.StatusCode == http.StatusFound || !strings.Contains(body, `name="password"`) {
		t.Fatalf("valid code after discard: status %d, want the password form", resp.StatusCode)
	}
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("%d sessions after a discarded sign-in, want 0", n)
	}
	if n := len(e.auditEntries(t, audit.ActionLoginFailed)); n < 5 {
		t.Errorf("%d login_failed entries, want one per wrong code", n)
	}
}

// wrongCodes enters n wrong codes over as many pending sign-ins as needed.
func (e *tfEnv) wrongCodes(t *testing.T, secret []byte, n int) {
	t.Helper()
	bad := wrongCode(secret)
	for n > 0 {
		_, _, pending := e.passwordStep(t, tfPassword)
		for i := 0; i < 5 && n > 0; i, n = i+1, n-1 {
			e.codeStep(t, pending, bad)
		}
	}
}

func TestTenWrongCodesPerHourDoNotBlock(t *testing.T) {
	withNow(t, time.Now())
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	e.wrongCodes(t, secret, 10)

	resp, _ := e.signInWithCode(t, nextCode(secret))
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("after 10 wrong codes: status %d, want 302", resp.StatusCode)
	}
}

func TestMoreThanTenWrongCodesPerHourBlockTheAccountFor15Minutes(t *testing.T) {
	t0 := time.Now()
	withNow(t, t0)
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	e.wrongCodes(t, secret, 11)

	resp, body := e.signInWithCode(t, nextCode(secret))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("valid code while blocked: status %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Location") != "" || findCookie(resp, SessionCookie) != nil {
		t.Fatal("blocked account got a code or a session")
	}
	if !strings.Contains(body, `name="otp"`) {
		t.Errorf("blocked: want the code page with the message, got %s", body)
	}

	withNow(t, t0.Add(14*time.Minute))
	if resp, _ := e.signInWithCode(t, nextCode(secret)); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("after 14 minutes: status %d, want 429", resp.StatusCode)
	}

	withNow(t, t0.Add(16*time.Minute))
	if resp, _ := e.signInWithCode(t, nextCode(secret)); resp.StatusCode != http.StatusFound {
		t.Fatalf("after 16 minutes: status %d, want 302", resp.StatusCode)
	}
}

// parallelCodes posts code n times at once on each pending sign-in and returns
// how many requests got a redirect to the app.
func (e *tfEnv) parallelCodes(t *testing.T, code string, n int, pending ...*http.Cookie) int {
	t.Helper()
	var wg sync.WaitGroup
	var signedIn atomic.Int32
	start := make(chan struct{})
	for _, p := range pending {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				form := authorizeQuery(e.clientID, tfRedirect)
				form.Set("step", "two_factor")
				form.Set("otp", code)
				<-start
				resp, err := postLogin(noRedirectClient(), e.srv.URL+"/authorize", form, p)
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				if resp.StatusCode == http.StatusFound {
					signedIn.Add(1)
				}
			}()
		}
	}
	close(start)
	wg.Wait()
	return int(signedIn.Load())
}

// evaluated counts the wrong codes the server compared with the secret.
func (e *tfEnv) evaluated(t *testing.T) int {
	t.Helper()
	n := 0
	for _, a := range e.auditEntries(t, audit.ActionLoginFailed) {
		if a.Detail == "2fa=wrong_code" {
			n++
		}
	}
	return n
}

func TestParallelWrongCodesStayWithinTheSignInLimit(t *testing.T) {
	e := newTFEnvOn(t, true, newWALTestDB(t))
	secret, _ := e.enroll(t)
	_, _, pending := e.passwordStep(t, tfPassword)

	e.parallelCodes(t, wrongCode(secret), 30, pending)
	if n := e.evaluated(t); n != maxPendingFailures {
		t.Errorf("%d of 30 parallel codes evaluated on one sign-in, want %d", n, maxPendingFailures)
	}
	if resp, _ := e.codeStep(t, pending, nextCode(secret)); resp.StatusCode == http.StatusFound {
		t.Error("valid code after the discard signed in")
	}
}

func TestParallelWrongCodesStayWithinTheAccountLimit(t *testing.T) {
	e := newTFEnvOn(t, true, newWALTestDB(t))
	secret, _ := e.enroll(t)
	var pending []*http.Cookie
	for i := 0; i < 5; i++ {
		_, _, p := e.passwordStep(t, tfPassword)
		pending = append(pending, p)
	}

	e.parallelCodes(t, wrongCode(secret), 6, pending...)
	if n := e.evaluated(t); n > accountFailureLimit+1 {
		t.Errorf("%d parallel codes evaluated on one account, want at most %d", n, accountFailureLimit+1)
	}
}

func TestParallelUsesOfOneCodeSignInOnce(t *testing.T) {
	e := newTFEnvOn(t, true, newWALTestDB(t))
	secret, codes := e.enroll(t)
	for name, code := range map[string]string{"totp": nextCode(secret), "recovery": codes[0]} {
		_, _, pending := e.passwordStep(t, tfPassword)
		if n := e.parallelCodes(t, code, 5, pending); n != 1 {
			t.Errorf("%s: 5 parallel uses signed in %d times, want 1", name, n)
		}
	}
}

func TestParallelWrongTurnOffCodesStayWithinTheAccountLimit(t *testing.T) {
	e := newTFEnvOn(t, true, newWALTestDB(t))
	secret, _ := e.enroll(t)
	sess, bad := e.sessionCookie(t), wrongCode(secret)
	form := url.Values{"action": {"disable"}, "otp": {bad}, loginCSRFField: {testLoginCSRF}}.Encode()

	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/two-factor", strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(sess)
			req.AddCookie(&http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
			resp, err := noRedirectClient().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
		}()
	}
	wg.Wait()
	if n := len(e.auditEntries(t, audit.ActionTwoFactorDisable)); n != accountFailureLimit+1 {
		t.Errorf("%d of 30 parallel turn-off codes evaluated, want %d", n, accountFailureLimit+1)
	}
}

func TestPendingSignInExpiresAfterFiveMinutes(t *testing.T) {
	t0 := time.Now()
	withNow(t, t0)
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	_, _, pending := e.passwordStep(t, tfPassword)

	withNow(t, t0.Add(5*time.Minute+time.Second))
	resp, body := e.codeStep(t, pending, nextCode(secret))
	if resp.StatusCode == http.StatusFound || !strings.Contains(body, `name="password"`) {
		t.Fatalf("expired pending sign-in: status %d, want the password form", resp.StatusCode)
	}
}

func TestCodeStepWithoutPendingCookieAsksForPassword(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	resp, body := e.codeStep(t, nil, nextCode(secret))
	if resp.StatusCode == http.StatusFound || !strings.Contains(body, `name="password"`) {
		t.Fatalf("code without pending sign-in: status %d, want the password form", resp.StatusCode)
	}
}

func TestCodeStepNeedsLoginCSRF(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	_, _, pending := e.passwordStep(t, tfPassword)

	form := authorizeQuery(e.clientID, tfRedirect)
	form.Set("step", "two_factor")
	form.Set("otp", nextCode(secret))
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(pending)
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("code step without CSRF: status %d, want 403", resp.StatusCode)
	}
}

// --- JSON login ---

func TestJSONLoginAnswersMFARequiredForTOTPUser(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)
	env := &testEnv{srv: e.srv}

	resp := postJSON(t, env, "/login", `{"email":"`+tfEmail+`","password":"`+tfPassword+`"}`)
	status := resp.StatusCode
	m := readJSON(t, resp)
	if status != http.StatusUnauthorized || m["error"] != "mfa_required" {
		t.Fatalf("/login = %d %v, want 401 mfa_required", status, m)
	}
	for _, k := range []string{"access_token", "id_token", "refresh_token"} {
		if m[k] != nil {
			t.Errorf("mfa_required answer carries %s", k)
		}
	}

	// A wrong password still says invalid_grant: mfa_required needs the password.
	resp = postJSON(t, env, "/login", `{"email":"`+tfEmail+`","password":"wrong-pass"}`)
	if m := readJSON(t, resp); m["error"] != "invalid_grant" {
		t.Fatalf("wrong password: error = %v, want invalid_grant", m["error"])
	}
}

func TestJSONLoginWithoutTOTPHasAMRPwd(t *testing.T) {
	e := newTFEnv(t, true)
	m := readJSON(t, postJSON(t, &testEnv{srv: e.srv}, "/login", `{"email":"`+tfEmail+`","password":"`+tfPassword+`"}`))
	idt, _ := m["id_token"].(string)
	if idt == "" {
		t.Fatalf("/login = %v, want tokens", m)
	}
	assertAMR(t, decodeJWTBody(t, idt), "pwd")
}

// --- password reset ---

func TestPasswordResetDoesNotBypassTOTP(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)
	token, err := e.store.CreateResetToken(tfEmail)
	if err != nil {
		t.Fatal(err)
	}
	resp := postJSON(t, &testEnv{srv: e.srv}, "/reset-password/"+token, `{"password":"brandnew123"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset: status %d", resp.StatusCode)
	}
	resp.Body.Close()

	if !e.active(t) {
		t.Fatal("password reset turned TOTP off")
	}
	r, body, _ := e.passwordStep(t, "brandnew123")
	assertCodePage(t, r, body)
}

// --- enrollment page ---

var (
	secretOnPage   = regexp.MustCompile(`id="two-factor-secret"[^>]*>([A-Z2-7]+)<`)
	recoveryOnPage = regexp.MustCompile(`\b[a-z2-7]{4}-[a-z2-7]{4}-[a-z2-7]{4}-[a-z2-7]{4}\b`)
)

func TestEnrollmentNeedsSession(t *testing.T) {
	e := newTFEnv(t, true)
	resp, body := e.page(t, http.MethodGet, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no session: status %d, want 401", resp.StatusCode)
	}
	if secretOnPage.MatchString(body) {
		t.Fatal("page without session shows a secret")
	}
}

func TestEnrollmentNeedsAConfirmingCode(t *testing.T) {
	e := newTFEnv(t, true)
	sess := e.sessionCookie(t)

	resp, body := e.page(t, http.MethodGet, nil, sess)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<svg") {
		t.Fatalf("setup page: status %d, want 200 with a QR code", resp.StatusCode)
	}
	m := secretOnPage.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("setup page shows no secret: %s", body)
	}
	secret := decodeSecret(t, m[1])
	if len(secret) != 20 {
		t.Fatalf("secret has %d bytes, want 20", len(secret))
	}

	// Reloading keeps the secret, so a scanned QR code stays valid.
	_, again := e.page(t, http.MethodGet, nil, sess)
	if m2 := secretOnPage.FindStringSubmatch(again); m2 == nil || m2[1] != m[1] {
		t.Fatal("reload changed the pending secret")
	}

	if e.active(t) {
		t.Fatal("TOTP active before a confirming code")
	}
	if r, _, pending := e.passwordStep(t, tfPassword); pending != nil || r.StatusCode != http.StatusFound {
		t.Fatal("unconfirmed enrollment already asks for a code at sign-in")
	}

	bad, _ := e.pagePost(t, "enable", wrongCode(secret), sess)
	if bad.StatusCode != http.StatusBadRequest || e.active(t) {
		t.Fatalf("wrong confirming code: status %d active=%v, want 400 and inactive", bad.StatusCode, e.active(t))
	}

	ok, body := e.pagePost(t, "enable", totpCode(secret, totpStep(timeNow())), sess)
	if ok.StatusCode != http.StatusOK || !e.active(t) {
		t.Fatalf("confirming code: status %d active=%v", ok.StatusCode, e.active(t))
	}
	codes := recoveryOnPage.FindAllString(body, -1)
	if len(codes) != 10 {
		t.Fatalf("page shows %d recovery codes, want 10", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if seen[c] {
			t.Fatalf("recovery code %s shown twice", c)
		}
		seen[c] = true
	}

	// The codes are shown once: the page now offers turning TOTP off only.
	_, after := e.page(t, http.MethodGet, nil, sess)
	if recoveryOnPage.MatchString(after) || secretOnPage.MatchString(after) {
		t.Error("active page shows recovery codes or the secret again")
	}
	if !strings.Contains(after, `value="disable"`) {
		t.Error("active page has no turn-off form")
	}

	r, b, _ := e.passwordStep(t, tfPassword)
	assertCodePage(t, r, b)
	if n := len(e.auditEntries(t, audit.ActionTwoFactorEnable)); n != 1 {
		t.Errorf("%d two_factor_enable audit entries, want 1", n)
	}
}

func TestEnrollmentFormNeedsCSRF(t *testing.T) {
	e := newTFEnv(t, true)
	sess := e.sessionCookie(t)
	_, body := e.page(t, http.MethodGet, nil, sess)
	secret := decodeSecret(t, secretOnPage.FindStringSubmatch(body)[1])

	form := url.Values{"action": {"enable"}, "otp": {totpCode(secret, totpStep(timeNow()))}}
	resp, _ := e.page(t, http.MethodPost, form, sess)
	if resp.StatusCode != http.StatusForbidden || e.active(t) {
		t.Fatalf("enable without CSRF: status %d active=%v, want 403 and inactive", resp.StatusCode, e.active(t))
	}
}

func TestTurningTOTPOffNeedsCodeOrRecoveryCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, codes := e.enroll(t)
	sess := e.sessionCookie(t)

	resp, _ := e.pagePost(t, "disable", wrongCode(secret), sess)
	if resp.StatusCode != http.StatusUnauthorized || !e.active(t) {
		t.Fatalf("wrong code: status %d active=%v, want 401 and still active", resp.StatusCode, e.active(t))
	}
	if r, _ := e.pagePost(t, "disable", "", sess); r.StatusCode == http.StatusOK || !e.active(t) {
		t.Fatal("empty code turned TOTP off")
	}

	resp, _ = e.pagePost(t, "disable", codes[3], sess)
	if resp.StatusCode != http.StatusOK || e.active(t) {
		t.Fatalf("recovery code: status %d active=%v, want 200 and off", resp.StatusCode, e.active(t))
	}
	if n := e.recoveryRows(t); n != 0 {
		t.Errorf("%d recovery codes left after turning off, want 0", n)
	}
	if r, _, pending := e.passwordStep(t, tfPassword); pending != nil || r.StatusCode != http.StatusFound {
		t.Fatal("still asks for a code after turning TOTP off")
	}
	var ok, failed int
	for _, a := range e.auditEntries(t, audit.ActionTwoFactorDisable) {
		if a.Result == audit.ResultSuccess {
			ok++
		} else {
			failed++
		}
	}
	if ok != 1 || failed != 2 {
		t.Errorf("two_factor_disable audit: %d successes, %d failures; want 1 and 2", ok, failed)
	}
}

func TestTurningTOTPOffWithCurrentCode(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	resp, _ := e.pagePost(t, "disable", nextCode(secret), e.sessionCookie(t))
	if resp.StatusCode != http.StatusOK || e.active(t) {
		t.Fatalf("current code: status %d active=%v, want 200 and off", resp.StatusCode, e.active(t))
	}
}

func (e *tfEnv) logoutPage(t *testing.T) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/logout", nil)
	req.AddCookie(e.sessionCookie(t))
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return readBody(t, resp)
}

func TestLogoutPageLinksEnrollmentWhenSwitchOn(t *testing.T) {
	e := newTFEnv(t, true)
	if body := e.logoutPage(t); !strings.Contains(body, `/two-factor"`) {
		t.Errorf("logout page lacks the enrollment link: %s", body)
	}
}

// --- storage ---

func (e *tfEnv) recoveryRows(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.store.db.QueryRow("SELECT COUNT(*) FROM two_factor_recovery WHERE user_id = ?", e.user.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSecretAndRecoveryCodesAreNotStoredInPlaintext(t *testing.T) {
	e := newTFEnv(t, true)
	secret, codes := e.enroll(t)

	var stored string
	if err := e.store.db.QueryRow("SELECT secret FROM two_factor WHERE user_id = ?", e.user.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{encodeBase32Secret(secret), strings.ToLower(encodeBase32Secret(secret)), hex.EncodeToString(secret), string(secret)} {
		if strings.Contains(stored, form) {
			t.Fatalf("stored secret column holds the plaintext secret: %q", stored)
		}
	}
	if len(stored) < 40 {
		t.Fatalf("stored secret %q is too short for a sealed value", stored)
	}

	rows, err := e.store.db.Query("SELECT code_hash FROM two_factor_recovery WHERE user_id = ?", e.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var h string
		rows.Scan(&h)
		n++
		for _, c := range codes {
			if strings.Contains(h, c) || strings.Contains(h, strings.ReplaceAll(c, "-", "")) {
				t.Fatalf("recovery code %s stored in plaintext", c)
			}
		}
	}
	if n != 10 {
		t.Fatalf("%d recovery rows, want 10", n)
	}
}

func TestEnrollmentWithoutEncryptionKeyIsRefused(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("nokey@example.com", "secret12", "N")
	if _, err := s.StartTwoFactorEnrollment(u.ID); !errors.Is(err, ErrNoEncryptionKey) {
		t.Fatalf("enrollment without KEY_ENCRYPTION_KEY: err = %v, want ErrNoEncryptionKey", err)
	}
}

func TestSealedSecretIsBoundToItsUser(t *testing.T) {
	root := newTestStore(t)
	root.SetEncryptionKey(tfKey)
	s := root.ForTenant("t1")
	a, _ := s.CreateUser("a@example.com", "secret12", "A")
	b, _ := s.CreateUser("b@example.com", "secret12", "B")
	enrollUser(t, s, a.ID)
	enrollUser(t, s, b.ID)
	// Copy A's sealed secret onto B: it must not open for B.
	if _, err := s.db.Exec("UPDATE two_factor SET secret = (SELECT secret FROM two_factor WHERE user_id = ?) WHERE user_id = ?", a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifySecondFactor(b.ID, "123456"); err == nil || errors.Is(err, ErrTwoFactorCode) {
		t.Fatalf("moved sealed secret: err = %v, want a decrypt failure", err)
	}
}

func TestRemoveTwoFactorClearsEverything(t *testing.T) {
	e := newTFEnv(t, true)
	secret, _ := e.enroll(t)
	e.wrongCodes(t, secret, 3)

	removed, err := e.store.RemoveTwoFactor(e.user.ID)
	if err != nil || !removed {
		t.Fatalf("remove: removed=%v err=%v", removed, err)
	}
	if e.active(t) || e.recoveryRows(t) != 0 {
		t.Fatal("secret or recovery codes left after remove")
	}
	if removed, _ := e.store.RemoveTwoFactor(e.user.ID); removed {
		t.Error("second remove reports removed=true")
	}
	if r, _, pending := e.passwordStep(t, tfPassword); pending != nil || r.StatusCode != http.StatusFound {
		t.Fatal("user still asked for a code after remove")
	}
}

func TestDeletingUserDropsTwoFactorRows(t *testing.T) {
	e := newTFEnv(t, true)
	e.enroll(t)
	if err := e.store.DeleteUser(e.user.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"two_factor", "two_factor_recovery"} {
		var n int
		e.store.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE user_id = ?", e.user.ID).Scan(&n)
		if n != 0 {
			t.Errorf("%s keeps %d rows of a deleted user", table, n)
		}
	}
}

func TestExportImportTwoFactorRoundTrip(t *testing.T) {
	root := newTestStore(t)
	root.SetEncryptionKey(tfKey)
	src := root.ForTenant("src")
	u, _ := src.CreateUser("x@example.com", "secret12", "X")
	secret, codes := enrollUser(t, src, u.ID)

	exp, err := src.ExportTwoFactor(u.ID)
	if err != nil || exp == nil {
		t.Fatalf("export: %v %v", exp, err)
	}
	if exp.Secret != encodeBase32Secret(secret) || len(exp.RecoveryHashes) != 10 {
		t.Fatalf("export = %+v", exp)
	}

	dst := root.ForTenant("dst")
	v, _ := dst.CreateUser("x@example.com", "secret12", "X")
	if err := dst.ImportTwoFactor(v.ID, *exp); err != nil {
		t.Fatal(err)
	}
	if on, _ := dst.TwoFactorActive(v.ID); !on {
		t.Fatal("imported TOTP not active")
	}
	if m, err := dst.VerifySecondFactor(v.ID, nextCode(secret)); err != nil || m != "totp" {
		t.Fatalf("imported secret: method=%q err=%v", m, err)
	}
	if m, err := dst.VerifySecondFactor(v.ID, codes[0]); err != nil || m != "recovery" {
		t.Fatalf("imported recovery code: method=%q err=%v", m, err)
	}
}

func TestExportSkipsUnconfirmedEnrollment(t *testing.T) {
	root := newTestStore(t)
	root.SetEncryptionKey(tfKey)
	s := root.ForTenant("t1")
	u, _ := s.CreateUser("p@example.com", "secret12", "P")
	if _, err := s.StartTwoFactorEnrollment(u.ID); err != nil {
		t.Fatal(err)
	}
	if exp, err := s.ExportTwoFactor(u.ID); err != nil || exp != nil {
		t.Fatalf("unconfirmed enrollment exported: %+v %v", exp, err)
	}
}

// --- tenant isolation ---

func TestTenantBCannotReadOrChangeTenantATwoFactor(t *testing.T) {
	root := newTestStore(t)
	root.SetEncryptionKey(tfKey)
	a, b := root.ForTenant("tenant-a"), root.ForTenant("tenant-b")
	ua, _ := a.CreateUser("iso@example.com", "secret12", "Iso")
	secret, codes := enrollUser(t, a, ua.ID)
	pending, err := a.CreatePendingSignIn(ua.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := a.CreateSessionAMR(ua.ID, timeNow().Unix(), time.Hour, []string{"pwd", "otp"})
	if err != nil {
		t.Fatal(err)
	}
	sid := hashSessionID(raw) // codes and refresh tokens carry the hash

	if on, _ := b.TwoFactorActive(ua.ID); on {
		t.Error("tenant B sees tenant A's TOTP as active")
	}
	if exp, _ := b.ExportTwoFactor(ua.ID); exp != nil {
		t.Error("tenant B exports tenant A's secret")
	}
	if _, err := b.VerifySecondFactor(ua.ID, nextCode(secret)); err == nil {
		t.Error("tenant B verified a code against tenant A's secret")
	}
	if _, err := b.VerifySecondFactor(ua.ID, codes[0]); err == nil {
		t.Error("tenant B consumed tenant A's recovery code")
	}
	if _, err := b.StartTwoFactorEnrollment(ua.ID); err == nil {
		t.Error("tenant B started an enrollment for tenant A's user")
	}
	if _, err := b.ConfirmTwoFactor(ua.ID, nextCode(secret)); err == nil {
		t.Error("tenant B confirmed tenant A's enrollment")
	}
	if err := b.ImportTwoFactor(ua.ID, TwoFactorExport{Secret: encodeBase32Secret(secret)}); err == nil {
		t.Error("tenant B imported a secret onto tenant A's user")
	}
	if removed, _ := b.RemoveTwoFactor(ua.ID); removed {
		t.Error("tenant B removed tenant A's TOTP")
	}
	if _, err := b.CreatePendingSignIn(ua.ID); err == nil {
		t.Error("tenant B started a pending sign-in for tenant A's user")
	}
	if _, err := b.PendingSignIn(pending); !errors.Is(err, ErrNoPendingSignIn) {
		t.Errorf("tenant B reads tenant A's pending sign-in: %v", err)
	}
	b.ReservePendingAttempt(pending)
	b.DeletePendingSignIn(pending)
	b.ReserveTwoFactorAttempt(ua.ID)
	if amr, _ := b.SessionAMR(sid); strings.Join(amr, " ") == "pwd otp" {
		t.Error("tenant B reads tenant A's session amr")
	}

	// Tenant A is untouched: still active, the code and recovery code still
	// work, the pending sign-in has no failures.
	if on, _ := a.TwoFactorActive(ua.ID); !on {
		t.Fatal("tenant A's TOTP is gone")
	}
	if _, err := a.PendingSignIn(pending); err != nil {
		t.Errorf("tenant A's pending sign-in is gone: %v", err)
	}
	if n, _ := a.ReservePendingAttempt(pending); n != 1 {
		t.Errorf("tenant A's pending failures = %d after its own first failure, want 1", n)
	}
	if blocked, _ := a.TwoFactorBlocked(ua.ID); blocked {
		t.Error("tenant B's failure counts against tenant A's account")
	}
	var failures int
	root.db.QueryRow("SELECT COUNT(*) FROM two_factor_failures WHERE user_id = ?", ua.ID).Scan(&failures)
	if failures != 0 {
		t.Errorf("tenant B recorded %d failures on tenant A's user", failures)
	}
	if m, err := a.VerifySecondFactor(ua.ID, nextCode(secret)); err != nil || m != "totp" {
		t.Errorf("tenant A's code: method=%q err=%v", m, err)
	}
	if m, err := a.VerifySecondFactor(ua.ID, codes[0]); err != nil || m != "recovery" {
		t.Errorf("tenant A's recovery code: method=%q err=%v", m, err)
	}
	if amr, _ := a.SessionAMR(sid); strings.Join(amr, " ") != "pwd otp" {
		t.Errorf("tenant A's session amr = %v", amr)
	}
}

// --- Google ---

// Google already authenticated the person: a federated sign-in of a user with
// TOTP on skips the code step and reports amr ["fed"].
func TestGoogleSignInSkipsTOTPAndReportsAMRFed(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	assertRedirectWithCode(t, e.callback(t)) // creates alice
	u, err := e.store.GetUserByEmail("alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	e.store.SetEncryptionKey(tfKey)
	enrollUser(t, e.store, u.ID)

	rec := e.callback(t)
	ac, err := e.store.ConsumeAuthCode(codeOf(t, rec))
	if err != nil {
		t.Fatal(err)
	}
	amr, err := e.store.SessionAMR(ac.SessionID)
	if err != nil || strings.Join(amr, " ") != "fed" {
		t.Fatalf("session amr = %v, %v; want [fed]", amr, err)
	}
	if findRecorderCookie(rec, twoFactorCookie) != nil {
		t.Error("Google sign-in started a pending second factor")
	}
}
