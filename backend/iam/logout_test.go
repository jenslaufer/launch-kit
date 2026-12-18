package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"github.com/jenslaufer/launch-kit/audit"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// --- helpers ---

const (
	ssoLogoutA = "https://a.example/logged-out"
	ssoLogoutB = "https://b.example/logged-out"
)

// newLogoutEnv is an SSO env whose clients register a post-logout URI each.
func newLogoutEnv(t *testing.T) *ssoEnv {
	t.Helper()
	e := newSSOEnv(t)
	if _, err := e.store.UpdateClient(e.clientA, "", nil, []string{ssoLogoutA}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpdateClient(e.clientB, "", nil, []string{ssoLogoutB}); err != nil {
		t.Fatal(err)
	}
	return e
}

// signInTokens signs in to client A with the password form and swaps the code.
// It returns the raw ID token, the refresh token and the session cookie.
func (e *ssoEnv) signInTokens(t *testing.T) (idToken, refresh string, sess *http.Cookie) {
	t.Helper()
	resp, sess := e.signIn(t)
	code := redirectParams(t, resp, ssoRedirA).Get("code")
	idToken, refresh = exchangeRaw(t, e.testEnv, e.clientA, e.secretA, ssoRedirA, code)
	return idToken, refresh, sess
}

// silentTokens opens client B's authorize with the session and swaps the code.
func (e *ssoEnv) silentTokens(t *testing.T, sess *http.Cookie) (idToken, refresh string) {
	t.Helper()
	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	code := redirectParams(t, resp, ssoRedirB).Get("code")
	return exchangeRaw(t, e.testEnv, e.clientB, e.secretB, ssoRedirB, code)
}

func exchangeRaw(t *testing.T, env *testEnv, clientID, secret, redirectURI, code string) (string, string) {
	t.Helper()
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("token exchange: %d %s", resp.StatusCode, b)
	}
	tok := readJSON(t, resp)
	return tok["id_token"].(string), tok["refresh_token"].(string)
}

// refreshStatus redeems a refresh token at /token and returns the status.
func refreshStatus(t *testing.T, env *testEnv, clientID, secret, refresh string) int {
	t.Helper()
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// logout opens /logout like a browser: GET with q in the URL, or POST with q
// as form body. It never follows redirects and returns the body.
func (e *ssoEnv) logout(t *testing.T, method string, q url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	var req *http.Request
	if method == http.MethodGet {
		req, _ = http.NewRequest(method, e.srv.URL+"/logout?"+q.Encode(), nil)
	} else {
		req, _ = http.NewRequest(method, e.srv.URL+"/logout", strings.NewReader(q.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "text/html")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

// signClaims signs claims with ts's key, like a token the tenant minted.
func signClaims(t *testing.T, ts *TokenService, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "main"
	s, err := tok.SignedString(ts.privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// idClaims are the claims of a valid ID token of e.user for client A.
func (e *ssoEnv) idClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"sub": e.user.ID, "iss": e.tokens.Issuer(), "aud": e.clientA,
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(),
		"tid": harnessTenantID, "token_use": "id",
	}
}

func assertLocation(t *testing.T, resp *http.Response, want string) {
	t.Helper()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != want {
		t.Fatalf("status = %d, Location = %q; want 302 to %q", resp.StatusCode, resp.Header.Get("Location"), want)
	}
}

func assertConfirmPage(t *testing.T, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 confirmation; Location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if !strings.Contains(body, "Abmelden?") || !strings.Contains(body, `name="csrf_token"`) {
		t.Fatalf("confirmation page not rendered: %s", body)
	}
}

// assertSignedIn checks that the session still answers client B silently.
func (e *ssoEnv) assertSignedIn(t *testing.T, sess *http.Cookie) {
	t.Helper()
	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	redirectParams(t, resp, ssoRedirB)
}

func assertRejectedHint(t *testing.T, e *ssoEnv, q url.Values, sess *http.Cookie) {
	t.Helper()
	resp, _ := e.logout(t, http.MethodGet, q, sess)
	assertNoRedirect(t, resp)
	if c := findCookie(resp, SessionCookie); c != nil {
		t.Errorf("rejected logout touched the session cookie: %+v", c)
	}
	e.assertSignedIn(t, sess)
}

var csrfFieldRe = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

// --- the logout flow (acceptance) ---

func TestLogoutWithOwnHintRedirectsAndEndsEverything(t *testing.T) {
	e := newLogoutEnv(t)
	idA, refreshA, sess := e.signInTokens(t)
	_, refreshB := e.silentTokens(t, sess)

	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {idA},
		"post_logout_redirect_uri": {ssoLogoutA},
		"state":                    {"s"},
	}, sess)

	if got := redirectParams(t, resp, ssoLogoutA).Get("state"); got != "s" {
		t.Errorf("state = %q, want s", got)
	}
	c := findCookie(resp, SessionCookie)
	if c == nil || c.MaxAge >= 0 || c.Value != "" || c.Path != "/" {
		t.Errorf("session cookie not cleared: %+v", c)
	}
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refreshA); code != http.StatusBadRequest {
		t.Errorf("refresh of app A after logout: %d, want 400", code)
	}
	if code := refreshStatus(t, e.testEnv, e.clientB, e.secretB, refreshB); code != http.StatusBadRequest {
		t.Errorf("refresh of app B after logout: %d, want 400", code)
	}
	r, body := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	assertLoginForm(t, r, body)
}

func TestLogoutWithOtherUsersHintAsksAndKeepsSession(t *testing.T) {
	e := newLogoutEnv(t)
	_, refreshA, sess := e.signInTokens(t)
	y, err := e.store.CreateUser("y@example.com", "secret12", "Y")
	if err != nil {
		t.Fatal(err)
	}
	idY, err := e.tokens.CreateIDToken(y, e.clientA, "", harnessTenantID, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}

	resp, body := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {idY},
		"post_logout_redirect_uri": {ssoLogoutA},
		"state":                    {"s"},
	}, sess)

	assertConfirmPage(t, resp, body)
	if c := findCookie(resp, SessionCookie); c != nil {
		t.Errorf("confirmation touched the session cookie: %+v", c)
	}
	e.assertSignedIn(t, sess)
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refreshA); code != http.StatusOK {
		t.Errorf("refresh before confirmation: %d, want 200", code)
	}
}

func TestLogoutWithoutHintAsksAndKeepsSession(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())

	resp, body := e.logout(t, http.MethodGet, url.Values{
		"client_id":                {e.clientA},
		"post_logout_redirect_uri": {ssoLogoutA},
	}, sess)

	assertConfirmPage(t, resp, body)
	if !strings.Contains(body, ssoEmail) {
		t.Error("confirmation does not name the signed-in account")
	}
	e.assertSignedIn(t, sess)
}

func TestLogoutConfirmationFormCarriesCSRFAndValidatedParams(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())

	resp, body := e.logout(t, http.MethodGet, url.Values{
		"client_id":                {e.clientA},
		"post_logout_redirect_uri": {ssoLogoutA},
		"state":                    {"s"},
	}, sess)

	m := csrfFieldRe.FindStringSubmatch(body)
	c := findCookie(resp, loginCSRFCookie)
	if m == nil || c == nil || m[1] != c.Value {
		t.Fatalf("CSRF field %v does not match cookie %+v", m, c)
	}
	for _, want := range []string{
		`name="client_id" value="` + e.clientA + `"`,
		`name="post_logout_redirect_uri" value="` + ssoLogoutA + `"`,
		`name="state" value="s"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation form lacks %s", want)
		}
	}
}

func TestLogoutConfirmationDropsUnregisteredRedirect(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	_, body := e.logout(t, http.MethodGet, url.Values{
		"client_id":                {e.clientA},
		"post_logout_redirect_uri": {"https://evil.example/x"},
	}, sess)
	if strings.Contains(body, "evil.example") {
		t.Error("confirmation form carries an unregistered post_logout_redirect_uri")
	}
}

func TestLogoutConfirmationPOSTWithCSRFEndsSession(t *testing.T) {
	e := newLogoutEnv(t)
	_, refreshA, sess := e.signInTokens(t)

	resp, _ := e.logout(t, http.MethodPost, url.Values{
		"client_id":                {e.clientA},
		"post_logout_redirect_uri": {ssoLogoutA},
		"state":                    {"s"},
		loginCSRFField:             {testLoginCSRF},
	}, sess, &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})

	if got := redirectParams(t, resp, ssoLogoutA).Get("state"); got != "s" {
		t.Errorf("state = %q, want s", got)
	}
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refreshA); code != http.StatusBadRequest {
		t.Errorf("refresh after confirmed logout: %d, want 400", code)
	}
}

func TestLogoutConfirmationPOSTWithoutCSRFKeepsSession(t *testing.T) {
	csrfCookie := &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF}
	cases := []struct {
		name   string
		field  string
		cookie bool
		status int
	}{
		{"no token at all", "", false, http.StatusOK},
		{"cookie without field", "", true, http.StatusOK},
		{"field without cookie", testLoginCSRF, false, http.StatusForbidden},
		{"wrong field", "forged", true, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newLogoutEnv(t)
			sess := e.sessionFor(t, time.Now())
			q := url.Values{"client_id": {e.clientA}, "post_logout_redirect_uri": {ssoLogoutA}}
			if tc.field != "" {
				q.Set(loginCSRFField, tc.field)
			}
			cookies := []*http.Cookie{sess}
			if tc.cookie {
				cookies = append(cookies, csrfCookie)
			}
			resp, body := e.logout(t, http.MethodPost, q, cookies...)
			if resp.StatusCode != tc.status {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			if loc := resp.Header.Get("Location"); loc != "" {
				t.Errorf("redirected to %q", loc)
			}
			if !strings.Contains(body, "Abmelden?") {
				t.Error("confirmation page not shown again")
			}
			e.assertSignedIn(t, sess)
		})
	}
}

// An RP on the same site may POST the logout (OIDC RP-Initiated Logout §2);
// a matching hint needs no confirmation there either.
func TestLogoutPOSTWithOwnHintNeedsNoConfirmation(t *testing.T) {
	e := newLogoutEnv(t)
	idA, _, sess := e.signInTokens(t)
	resp, _ := e.logout(t, http.MethodPost, url.Values{
		"id_token_hint":            {idA},
		"post_logout_redirect_uri": {ssoLogoutA},
	}, sess)
	assertLocation(t, resp, ssoLogoutA)
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
}

func TestLogoutNeverRedirectsToUnregisteredURI(t *testing.T) {
	cases := []struct {
		name, uri string
	}{
		{"foreign URI", "https://evil.example/x"},
		{"other client's URI", ssoLogoutB},
		{"login redirect_uri, not a post-logout URI", ssoRedirA},
		{"prefix of a registered URI", "https://a.example/logged"},
		{"registered URI with extra query", ssoLogoutA + "?x=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newLogoutEnv(t)
			idA, refreshA, sess := e.signInTokens(t)
			resp, body := e.logout(t, http.MethodGet, url.Values{
				"id_token_hint":            {idA},
				"post_logout_redirect_uri": {tc.uri},
				"state":                    {"s"},
			}, sess)
			if loc := resp.Header.Get("Location"); loc != "" {
				t.Fatalf("redirected to %q", loc)
			}
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, "abgemeldet") {
				t.Errorf("status = %d, want 200 result page: %s", resp.StatusCode, body)
			}
			// The logout itself still happens: the hint proved the user.
			if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refreshA); code != http.StatusBadRequest {
				t.Errorf("refresh after logout: %d, want 400", code)
			}
		})
	}
}

func TestLogoutWithoutSessionRedirectsToValidatedURI(t *testing.T) {
	e := newLogoutEnv(t)
	idA, _, _ := e.signInTokens(t)

	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {idA},
		"post_logout_redirect_uri": {ssoLogoutA},
		"state":                    {"s"},
	})
	if got := redirectParams(t, resp, ssoLogoutA).Get("state"); got != "s" {
		t.Errorf("state = %q, want s", got)
	}

	resp, _ = e.logout(t, http.MethodGet, url.Values{
		"client_id":                {e.clientB},
		"post_logout_redirect_uri": {ssoLogoutB},
	})
	assertLocation(t, resp, ssoLogoutB)
}

func TestLogoutWithoutSessionOrRedirectShowsResult(t *testing.T) {
	e := newLogoutEnv(t)
	resp, body := e.logout(t, http.MethodGet, url.Values{})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "abgemeldet") {
		t.Errorf("status = %d, want 200 result page: %s", resp.StatusCode, body)
	}
}

func TestLogoutRedirectKeepsRegisteredQuery(t *testing.T) {
	e := newLogoutEnv(t)
	const withQuery = "https://a.example/bye?from=lk"
	if _, err := e.store.UpdateClient(e.clientA, "", nil, []string{withQuery}); err != nil {
		t.Fatal(err)
	}
	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"client_id": {e.clientA}, "post_logout_redirect_uri": {withQuery}, "state": {"s"},
	})
	q := redirectParams(t, resp, "https://a.example/bye")
	if q.Get("from") != "lk" || q.Get("state") != "s" {
		t.Errorf("query = %v, want from=lk and state=s", q)
	}
}

// Logging out one browser leaves the user's other browsers signed in.
func TestLogoutRevokesOnlyThisSessionsRefreshTokens(t *testing.T) {
	e := newLogoutEnv(t)
	idA, _, sess1 := e.signInTokens(t)
	_, refresh2, _ := e.signInTokens(t)

	e.logout(t, http.MethodGet, url.Values{"id_token_hint": {idA}}, sess1)

	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refresh2); code != http.StatusOK {
		t.Errorf("other browser's refresh: %d, want 200", code)
	}
	if n := countRows(t, e.store, "sessions"); n != 1 {
		t.Errorf("sessions = %d, want the other browser's 1", n)
	}
}

// --- id_token_hint validation ---

func TestLogoutRejectsHintFromOtherTenant(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey := NewTokenService(key, e.tokens.Issuer())
	foreignTID := e.idClaims()
	foreignTID["tid"] = "other-tenant"
	foreignIss := e.idClaims()
	foreignIss["iss"] = "http://test-issuer/t/other"

	for name, hint := range map[string]string{
		"signed with another tenant's key": signClaims(t, otherKey, e.idClaims()),
		"other tenant id":                  signClaims(t, e.tokens, foreignTID),
		"other issuer":                     signClaims(t, e.tokens, foreignIss),
	} {
		t.Run(name, func(t *testing.T) {
			assertRejectedHint(t, e, url.Values{
				"id_token_hint":            {hint},
				"post_logout_redirect_uri": {ssoLogoutA},
			}, sess)
		})
	}
}

func TestLogoutRejectsAccessTokenAsHint(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	access, err := e.tokens.CreateAccessToken(e.user, e.clientA, harnessTenantID)
	if err != nil {
		t.Fatal(err)
	}
	service, err := e.tokens.CreateServiceToken(e.clientA, e.clientA, harnessTenantID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, hint := range map[string]string{"access token": access, "service token": service} {
		t.Run(name, func(t *testing.T) {
			assertRejectedHint(t, e, url.Values{
				"id_token_hint":            {hint},
				"post_logout_redirect_uri": {ssoLogoutA},
			}, sess)
		})
	}
}

func TestLogoutRejectsClientIDNotInHintAudience(t *testing.T) {
	e := newLogoutEnv(t)
	idA, _, sess := e.signInTokens(t)
	assertRejectedHint(t, e, url.Values{
		"id_token_hint":            {idA},
		"client_id":                {e.clientB},
		"post_logout_redirect_uri": {ssoLogoutB},
	}, sess)
}

func TestLogoutAcceptsClientIDInHintAudience(t *testing.T) {
	e := newLogoutEnv(t)
	idA, _, sess := e.signInTokens(t)
	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {idA},
		"client_id":                {e.clientA},
		"post_logout_redirect_uri": {ssoLogoutA},
	}, sess)
	assertLocation(t, resp, ssoLogoutA)
}

func TestLogoutRejectsMalformedHints(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	noAud := e.idClaims()
	delete(noAud, "aud")
	issuerAud := e.idClaims() // what the password grant mints
	issuerAud["aud"] = e.tokens.Issuer()
	twoAud := e.idClaims()
	twoAud["aud"] = []string{e.clientA, e.clientB}
	hs256 := jwt.NewWithClaims(jwt.SigningMethodHS256, e.idClaims())
	hsToken, _ := hs256.SignedString([]byte("secret"))

	for name, hint := range map[string]string{
		"garbage":                   "not-a-jwt",
		"HS256":                     hsToken,
		"no audience":               signClaims(t, e.tokens, noAud),
		"audience is not a client":  signClaims(t, e.tokens, issuerAud),
		"two audiences, no client":  signClaims(t, e.tokens, twoAud),
		"tampered signature":        signClaims(t, e.tokens, e.idClaims()) + "x",
		"unknown client in request": "",
	} {
		t.Run(name, func(t *testing.T) {
			q := url.Values{"id_token_hint": {hint}}
			if hint == "" {
				q = url.Values{"client_id": {"00000000-0000-0000-0000-000000000000"}}
			}
			assertRejectedHint(t, e, q, sess)
		})
	}
}

func TestLogoutAcceptsExpiredHint(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	expired := e.idClaims()
	expired["exp"] = time.Now().Add(-24 * time.Hour).Unix()
	expired["iat"] = time.Now().Add(-25 * time.Hour).Unix()

	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {signClaims(t, e.tokens, expired)},
		"post_logout_redirect_uri": {ssoLogoutA},
	}, sess)
	assertLocation(t, resp, ssoLogoutA)
	if n := countRows(t, e.store, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
}

func TestLogoutHintWithTwoAudiencesUsesClientID(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	twoAud := e.idClaims()
	twoAud["aud"] = []string{e.clientA, e.clientB}
	resp, _ := e.logout(t, http.MethodGet, url.Values{
		"id_token_hint":            {signClaims(t, e.tokens, twoAud)},
		"client_id":                {e.clientB},
		"post_logout_redirect_uri": {ssoLogoutB},
	}, sess)
	assertLocation(t, resp, ssoLogoutB)
}

func TestLogoutRejectsOtherMethods(t *testing.T) {
	e := newLogoutEnv(t)
	req, _ := http.NewRequest(http.MethodPut, e.srv.URL+"/logout", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
}

func TestLogoutPagesAreNotCached(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	resp, _ := e.logout(t, http.MethodGet, url.Values{}, sess)
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
}

// --- discovery and token shape ---

func TestDiscoveryListsEndSessionEndpoint(t *testing.T) {
	env := newHandlerEnv(t)
	m := readJSON(t, doReq(t, env, "GET", "/.well-known/openid-configuration", "", ""))
	if m["end_session_endpoint"] != "http://test-issuer/logout" {
		t.Errorf("end_session_endpoint = %v", m["end_session_endpoint"])
	}
}

// Access and ID tokens share every other claim; only token_use tells them
// apart, so an access token never passes as id_token_hint.
func TestOnlyIDTokensCarryTokenUse(t *testing.T) {
	ts := newTestTokenService(t)
	u := &User{ID: "u1", Email: "u@example.com"}
	id, _ := ts.CreateIDToken(u, "c", "", "t1", 1)
	access, _ := ts.CreateAccessToken(u, "c", "t1")
	if got := decodeJWTBody(t, id)["token_use"]; got != "id" {
		t.Errorf("ID token token_use = %v, want id", got)
	}
	if got, ok := decodeJWTBody(t, access)["token_use"]; ok {
		t.Errorf("access token carries token_use = %v", got)
	}
}

// --- session_id on codes and refresh tokens ---

func refreshSessionID(t *testing.T, s *Store, token string) string {
	t.Helper()
	var sid string
	if err := s.db.QueryRow("SELECT session_id FROM refresh_tokens WHERE token = ?", token).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestRefreshTokenCarriesSessionThroughRotation(t *testing.T) {
	e := newLogoutEnv(t)
	_, refresh, sess := e.signInTokens(t)
	want := hashSessionID(sess.Value)
	if got := refreshSessionID(t, e.store, refresh); got != want {
		t.Fatalf("session_id = %q, want hash of the session cookie", got)
	}

	resp, err := http.PostForm(e.srv.URL+"/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {e.clientA}, "client_secret": {e.secretA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotation: %d", resp.StatusCode)
	}
	rotated := readJSON(t, resp)["refresh_token"].(string)
	if got := refreshSessionID(t, e.store, rotated); got != want {
		t.Errorf("rotated session_id = %q, want %q", got, want)
	}

	// The rotated token dies with the session too.
	e.logout(t, http.MethodPost, url.Values{loginCSRFField: {testLoginCSRF}}, sess, &http.Cookie{Name: loginCSRFCookie, Value: testLoginCSRF})
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, rotated); code != http.StatusBadRequest {
		t.Errorf("rotated refresh after logout: %d, want 400", code)
	}
}

func TestSilentCodeCarriesSession(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	_, refresh := e.silentTokens(t, sess)
	if got := refreshSessionID(t, e.store, refresh); got != hashSessionID(sess.Value) {
		t.Errorf("session_id = %q, want hash of the session cookie", got)
	}
}

func TestPasswordGrantRefreshTokenHasNoSession(t *testing.T) {
	e := newLogoutEnv(t)
	login := readJSON(t, postJSON(t, e.testEnv, "/login",
		`{"email":"`+ssoEmail+`","password":"`+ssoPassword+`","client_id":"`+e.clientA+`"}`))
	rt, _ := login["refresh_token"].(string)
	if rt == "" {
		t.Fatalf("password grant with client_id issued no refresh token: %v", login)
	}
	if got := refreshSessionID(t, e.store, rt); got != "" {
		t.Errorf("password grant session_id = %q, want empty", got)
	}
	// No SSO session behind it, so nothing ends it: refresh keeps working.
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, rt); code != http.StatusOK {
		t.Errorf("password-grant refresh = %d, want 200", code)
	}
}

// --- refresh tokens die with their SSO session (#353 quality gate) ---

func TestRefreshFailsAfterSessionExpired(t *testing.T) {
	e := newLogoutEnv(t)
	_, refresh, _ := e.signInTokens(t)
	if _, err := e.store.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refresh); code != http.StatusBadRequest {
		t.Errorf("refresh after session expiry = %d, want 400", code)
	}
	assertRevoked(t, e.store, refresh, true)
}

func TestRefreshFailsAfterSignInReplacedSession(t *testing.T) {
	e := newLogoutEnv(t)
	_, refresh, sess := e.signInTokens(t)
	// A new sign-in in the same browser drops the presented session.
	if resp, _ := e.signIn(t, sess); resp.StatusCode != http.StatusFound {
		t.Fatalf("second sign-in = %d", resp.StatusCode)
	}
	if code := refreshStatus(t, e.testEnv, e.clientA, e.secretA, refresh); code != http.StatusBadRequest {
		t.Errorf("refresh of the replaced session = %d, want 400", code)
	}
}

func TestLogoutAfterSessionExpiryLeavesNoAppSignedIn(t *testing.T) {
	e := newLogoutEnv(t)
	idToken, refreshA, sess := e.signInTokens(t)
	_, refreshB := e.silentTokens(t, sess)
	if _, err := e.store.db.Exec("UPDATE sessions SET expires_at = ?", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	resp, _ := e.logout(t, http.MethodGet, url.Values{"id_token_hint": {idToken}, "post_logout_redirect_uri": {ssoLogoutA}}, sess)
	assertLocation(t, resp, ssoLogoutA)
	for name, rt := range map[string]string{"A": refreshA, "B": refreshB} {
		id, secret := e.clientA, e.secretA
		if name == "B" {
			id, secret = e.clientB, e.secretB
		}
		if code := refreshStatus(t, e.testEnv, id, secret, rt); code != http.StatusBadRequest {
			t.Errorf("app %s refresh after logout = %d, want 400", name, code)
		}
	}
}

func TestCodeExchangeFailsAfterSessionEnded(t *testing.T) {
	e := newLogoutEnv(t)
	sess := e.sessionFor(t, time.Now())
	resp, _ := e.getAuthorize(t, authorizeQuery(e.clientB, ssoRedirB), sess)
	code := redirectParams(t, resp, ssoRedirB).Get("code")
	if err := e.store.EndSession(sess.Value); err != nil {
		t.Fatal(err)
	}
	r, err := http.PostForm(e.srv.URL+"/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {ssoRedirB},
		"client_id": {e.clientB}, "client_secret": {e.secretB},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("code of an ended session = %d, want 400", r.StatusCode)
	}
}

func TestLogoutAuditNamesTheUser(t *testing.T) {
	e := newLogoutEnv(t)
	log, err := audit.NewLog(e.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	e.h.AuditLog = log
	idToken, _, sess := e.signInTokens(t)
	e.logout(t, http.MethodGet, url.Values{"id_token_hint": {idToken}}, sess)
	entries, err := log.Query(e.store.TenantID(), string(audit.ActionLogout), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("logout entries = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.Actor != ssoEmail || got.ActorID != e.user.ID || got.Target != ssoEmail || got.TargetID != e.user.ID {
		t.Errorf("entry = %+v, want actor/target = the user (email + id)", got)
	}
}

func TestAuthCodeCarriesSessionID(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("c@example.com", "secret12", "C")
	code, err := s.CreateAuthCode("c", u.ID, "https://a/cb", "openid", "", "", "", 1, "sid-1")
	if err != nil {
		t.Fatal(err)
	}
	ac, err := s.ConsumeAuthCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if ac.SessionID != "sid-1" {
		t.Errorf("SessionID = %q, want sid-1", ac.SessionID)
	}
	rt, _ := s.CreateRefreshToken("c", u.ID, "openid", 1, "sid-1")
	got, err := s.ValidateRefreshToken(rt)
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != "sid-1" {
		t.Errorf("refresh SessionID = %q, want sid-1", got.SessionID)
	}
}

// --- session revocation by the store ---

// sessionWithRefresh plants a session for userID plus one refresh token under
// it and one outside any session.
func sessionWithRefresh(t *testing.T, s *Store, userID string) (inSession, outside string) {
	t.Helper()
	id, err := s.CreateSession(userID, 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	inSession, _ = s.CreateRefreshToken("c", userID, "openid", 1, hashSessionID(id))
	outside, _ = s.CreateRefreshToken("c", userID, "openid", 1, "")
	return inSession, outside
}

func assertRevoked(t *testing.T, s *Store, token string, want bool) {
	t.Helper()
	_, err := s.ValidateRefreshToken(token)
	if got := err != nil; got != want {
		t.Errorf("token revoked = %v, want %v (err %v)", got, want, err)
	}
}

func TestEndSessionRevokesItsRefreshTokens(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, _ := s.CreateUser("e@example.com", "secret12", "E")
	id, _ := s.CreateSession(u.ID, 1, time.Hour)
	inSession, _ := s.CreateRefreshToken("c", u.ID, "openid", 1, hashSessionID(id))
	outside, _ := s.CreateRefreshToken("c", u.ID, "openid", 1, "")

	if err := s.EndSession(id); err != nil {
		t.Fatal(err)
	}
	assertRevoked(t, s, inSession, true)
	assertRevoked(t, s, outside, false)
	if _, err := s.GetSession(id); err != ErrNoSession {
		t.Errorf("session survives EndSession: %v", err)
	}
}

func TestEndSessionScopedToTenant(t *testing.T) {
	db := newTestDB(t)
	a, b := NewStore(db).ForTenant("a"), NewStore(db).ForTenant("b")
	u, _ := a.CreateUser("x@example.com", "secret12", "X")
	id, _ := a.CreateSession(u.ID, 1, time.Hour)
	rt, _ := a.CreateRefreshToken("c", u.ID, "openid", 1, hashSessionID(id))
	if err := b.EndSession(id); err != nil {
		t.Fatal(err)
	}
	assertRevoked(t, a, rt, false)
	if _, err := a.GetSession(id); err != nil {
		t.Errorf("tenant b ended tenant a's session: %v", err)
	}
}

func TestSessionEndingWritesRevokeSessionRefreshTokens(t *testing.T) {
	cases := map[string]func(s *Store, u *User) error{
		"password change": func(s *Store, u *User) error { return s.UpdateUserPassword(u.ID, "newpass12") },
		"user deletion":   func(s *Store, u *User) error { return s.DeleteUser(u.ID) },
		"sign out all":    func(s *Store, u *User) error { return s.DeleteUserSessions(u.ID) },
		"password reset": func(s *Store, u *User) error {
			tok, err := s.CreateResetToken(u.Email)
			if err != nil {
				return err
			}
			_, err = s.ConsumeResetToken(tok, "newpass12")
			return err
		},
	}
	for name, end := range cases {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t).ForTenant("t1")
			u, _ := s.CreateUser("p@example.com", "secret12", "P")
			other, _ := s.CreateUser("o@example.com", "secret12", "O")
			inSession, _ := sessionWithRefresh(t, s, u.ID)
			otherIn, _ := sessionWithRefresh(t, s, other.ID)
			if err := end(s, u); err != nil {
				t.Fatal(err)
			}
			assertRevoked(t, s, inSession, true)
			assertRevoked(t, s, otherIn, false)
		})
	}
}

// --- post_logout_redirect_uris on clients ---

func postLogoutURIs(t *testing.T, m map[string]any) []any {
	t.Helper()
	v, ok := m["post_logout_redirect_uris"].([]any)
	if !ok {
		t.Fatalf("post_logout_redirect_uris = %#v, want a JSON array", m["post_logout_redirect_uris"])
	}
	return v
}

func TestCreateClientStoresPostLogoutRedirectURIs(t *testing.T) {
	for _, public := range []bool{false, true} {
		env := newHandlerEnv(t)
		tok := adminToken(t, env)
		body := `{"name":"App","redirect_uris":["https://app/cb"],"post_logout_redirect_uris":["https://app/bye"]`
		if public {
			body += `,"public":true`
		}
		resp := doReq(t, env, "POST", "/clients", tok, body+`}`)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("public=%v: status = %d", public, resp.StatusCode)
		}
		created := readJSON(t, resp)
		if got := postLogoutURIs(t, created); len(got) != 1 || got[0] != "https://app/bye" {
			t.Errorf("public=%v: response post_logout_redirect_uris = %v", public, got)
		}
		c, err := env.store.GetClient(created["client_id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if len(c.PostLogoutRedirectURIs) != 1 || c.PostLogoutRedirectURIs[0] != "https://app/bye" {
			t.Errorf("public=%v: stored = %v", public, c.PostLogoutRedirectURIs)
		}
	}
}

func TestClientWithoutPostLogoutURIsListsEmptyArray(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	if got := postLogoutURIs(t, created); len(got) != 0 {
		t.Errorf("create response = %v, want []", got)
	}
	got := readJSON(t, doReq(t, env, "GET", "/admin/clients/"+created["client_id"].(string), tok, ""))
	if uris := postLogoutURIs(t, got); len(uris) != 0 {
		t.Errorf("GET = %v, want []", uris)
	}
}

func TestUpdateClientPostLogoutRedirectURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	path := "/admin/clients/" + created["client_id"].(string)

	set := readJSON(t, doReq(t, env, "PUT", path, tok, `{"post_logout_redirect_uris":["https://app/bye","https://app/bye2"]}`))
	if got := postLogoutURIs(t, set); len(got) != 2 {
		t.Fatalf("after set = %v", got)
	}
	if uris := set["redirect_uris"].([]any); len(uris) != 1 || uris[0] != "https://app/cb" {
		t.Errorf("PUT without redirect_uris changed them: %v", uris)
	}

	kept := readJSON(t, doReq(t, env, "PUT", path, tok, `{"name":"Renamed"}`))
	if got := postLogoutURIs(t, kept); len(got) != 2 {
		t.Errorf("PUT without the field changed it: %v", got)
	}

	cleared := readJSON(t, doReq(t, env, "PUT", path, tok, `{"post_logout_redirect_uris":[]}`))
	if got := postLogoutURIs(t, cleared); len(got) != 0 {
		t.Errorf("after clear = %v, want []", got)
	}
}

func TestClientAPIRejectsInvalidPostLogoutURIs(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	created := readJSON(t, doReq(t, env, "POST", "/clients", tok, `{"name":"App","redirect_uris":["https://app/cb"]}`))
	path := "/admin/clients/" + created["client_id"].(string)
	for _, bad := range []string{"javascript:alert(1)", "/relative", "data:text/html,x", "https://"} {
		body := `{"name":"App","redirect_uris":["https://app/cb"],"post_logout_redirect_uris":["` + bad + `"]}`
		for _, m := range []struct{ method, path string }{{"POST", "/clients"}, {"PUT", path}} {
			resp := doReq(t, env, m.method, m.path, tok, body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s %q: status = %d, want 400", m.method, bad, resp.StatusCode)
				continue
			}
			if got := readJSON(t, resp)["error_description"]; got != "invalid post_logout_redirect_uri: "+bad {
				t.Errorf("%s %q: error_description = %v", m.method, bad, got)
			}
		}
	}
	c, _ := env.store.GetClient(created["client_id"].(string))
	if len(c.PostLogoutRedirectURIs) != 0 {
		t.Errorf("rejected PUT stored %v", c.PostLogoutRedirectURIs)
	}
}

func TestListAndExportClientsReadPostLogoutURIs(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	c, _, _ := s.CreateClient("App", []string{"https://app/cb"})
	if _, err := s.UpdateClient(c.ID, "", nil, []string{"https://app/bye"}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListClients()
	exp, _ := s.ExportClients()
	for name, got := range map[string][]Client{"list": list, "export": exp} {
		if len(got) != 1 || len(got[0].PostLogoutRedirectURIs) != 1 || got[0].PostLogoutRedirectURIs[0] != "https://app/bye" {
			t.Errorf("%s = %+v", name, got)
		}
	}
}

// A cross-site POST carries no SameSite=Lax session cookie; it must not clear
// the cookie either, or any site could sign the browser out.
func TestLogoutWithoutSessionLeavesCookieAlone(t *testing.T) {
	e := newLogoutEnv(t)
	resp, _ := e.logout(t, http.MethodPost, url.Values{
		"client_id": {e.clientA}, "post_logout_redirect_uri": {ssoLogoutA},
	})
	assertLocation(t, resp, ssoLogoutA)
	if c := findCookie(resp, SessionCookie); c != nil {
		t.Errorf("logout without a session set %+v", c)
	}
}
