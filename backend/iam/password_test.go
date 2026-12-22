package iam

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Shared password rules (#36): length by role and the optional breach check
// against the Have I Been Pwned range API.

const (
	breachedPw = "Passwort1-geleakt"
	cleanPw    = "ein-sauberes-Passwort"
)

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rangeAnswer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// fakeRange lists breachedPw as breached and returns the requests it saw.
func fakeRange(t *testing.T, s *Store) *[]*http.Request {
	t.Helper()
	var seen []*http.Request
	s.breach = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r)
		h := sha1Hex(breachedPw)
		body := "0018A45C4D1DEF81644B54AB7F969B88D65:1\r\n"
		if strings.HasSuffix(r.URL.Path, "/"+h[:5]) {
			body += h[5:] + ":42\r\n"
		}
		return rangeAnswer(200, body), nil
	})}
	return &seen
}

func TestCheckPasswordLength(t *testing.T) {
	for _, tc := range []struct {
		n    int
		role string
		ok   bool
	}{
		{7, "user", false}, {8, "user", true}, {11, "user", true}, {72, "user", true}, {73, "user", false},
		{8, "admin", false}, {11, "admin", false}, {12, "admin", true}, {72, "admin", true}, {73, "admin", false},
	} {
		err := CheckPasswordLength(strings.Repeat("x", tc.n), tc.role)
		if (err == nil) != tc.ok {
			t.Errorf("%d bytes as %s: err = %v, want ok=%v", tc.n, tc.role, err, tc.ok)
		}
		var pe *PasswordError
		if err != nil && !errors.As(err, &pe) {
			t.Errorf("error type %T, want *PasswordError", err)
		}
	}
}

func TestPasswordBreachedSendsOnlyThePrefix(t *testing.T) {
	s := NewStore(newTestDB(t))
	seen := fakeRange(t, s)
	hit, err := s.ForTenant("t1").PasswordBreached(breachedPw)
	if err != nil || !hit {
		t.Fatalf("breached password: hit=%v err=%v", hit, err)
	}
	if hit, err = s.PasswordBreached(cleanPw); err != nil || hit {
		t.Fatalf("clean password: hit=%v err=%v", hit, err)
	}
	r := (*seen)[0]
	if want := "https://api.pwnedpasswords.com/range/" + sha1Hex(breachedPw)[:5]; r.URL.String() != want {
		t.Errorf("url = %s, want %s", r.URL, want)
	}
	if r.Header.Get("Add-Padding") != "true" {
		t.Error("Add-Padding header missing")
	}
	if r.Header.Get("User-Agent") != "launch-kit" {
		t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
	}
}

func TestPasswordBreachedAnswers(t *testing.T) {
	suffix := sha1Hex(breachedPw)[5:]
	for name, tc := range map[string]struct {
		status  int
		body    string
		hit, ok bool
	}{
		"padding line":  {200, suffix + ":0\r\n", false, true},
		"lower case":    {200, strings.ToLower(suffix) + ":3", true, true},
		"empty":         {200, "", false, true},
		"server error":  {503, suffix + ":3", false, false},
		"redirect":      {302, "", false, false},
		"oversized":     {200, strings.Repeat("A", maxBreachBody+1), false, false},
		"no range body": {200, "<html>login</html>", false, false},
	} {
		s := NewStore(newTestDB(t))
		s.breach = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return rangeAnswer(tc.status, tc.body), nil
		})}
		hit, err := s.PasswordBreached(breachedPw)
		if hit != tc.hit || (err == nil) != tc.ok {
			t.Errorf("%s: hit=%v err=%v, want hit=%v ok=%v", name, hit, err, tc.hit, tc.ok)
		}
	}
}

func TestBreachClientHasTimeoutAndNoRedirects(t *testing.T) {
	s := NewStore(newTestDB(t))
	if s.breach != nil {
		t.Fatal("breach check on by default")
	}
	s.EnableBreachCheck()
	if s.breach.Timeout != 3*time.Second {
		t.Errorf("timeout = %v", s.breach.Timeout)
	}
	if s.breach.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Error("follows redirects")
	}
}

// An outage accepts the password; the log line carries neither the password
// nor any part of its hash (the prefix sits in the URL of a *url.Error).
func TestCheckPasswordFailsOpen(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	target, _ := url.Parse(srv.URL)
	s := NewStore(newTestDB(t))
	s.breach = &http.Client{Timeout: 50 * time.Millisecond, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host = "http", target.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	buf := captureLog(t)
	if err := s.CheckPassword(breachedPw, "user"); err != nil {
		t.Fatalf("err = %v, want accepted", err)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "breach check skipped") {
		t.Errorf("log = %q, want one line on the skipped check", out)
	}
	if strings.Contains(out, breachedPw) || strings.Contains(strings.ToUpper(out), sha1Hex(breachedPw)[:5]) {
		t.Errorf("log leaks the password or its hash: %q", out)
	}
}

// breachPaths are the requests that choose a password; each runs in a fresh
// environment and returns the status and the body.
var breachPaths = map[string]func(t *testing.T, env *testEnv, mc *mailCapture, pw string) (int, string){
	"register": func(t *testing.T, env *testEnv, _ *mailCapture, pw string) (int, string) {
		return send(t, env, "/register", "", fmt.Sprintf(`{"email":"neu@example.com","name":"Neu","password":%q}`, pw))
	},
	"change": func(t *testing.T, env *testEnv, _ *mailCapture, pw string) (int, string) {
		tok := userToken(t, env, "change@example.com", "correct1")
		return send(t, env, "/password", tok, fmt.Sprintf(`{"current_password":"correct1","new_password":%q}`, pw))
	},
	"reset": func(t *testing.T, env *testEnv, _ *mailCapture, pw string) (int, string) {
		return send(t, env, "/reset-password/"+resetToken(t, env), "", fmt.Sprintf(`{"password":%q}`, pw))
	},
	"reset form": func(t *testing.T, env *testEnv, _ *mailCapture, pw string) (int, string) {
		status, _, body := postForm(t, env, "/reset-password/"+resetToken(t, env), passwordForm(pw))
		return status, body
	},
	"invite": func(t *testing.T, env *testEnv, _ *mailCapture, pw string) (int, string) {
		return send(t, env, "/activate/"+inviteToken(t, env), "", fmt.Sprintf(`{"password":%q}`, pw))
	},
	"hosted sign-up": func(t *testing.T, env *testEnv, mc *mailCapture, pw string) (int, string) {
		link := startSignup(t, env, mc, url.Values{}, newUser)
		resp := postNoRedirect(t, env, relPath(link), passwordForm(pw))
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	},
}

func send(t *testing.T, env *testEnv, path, tok, body string) (int, string) {
	t.Helper()
	resp := doReq(t, env, "POST", path, tok, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func resetToken(t *testing.T, env *testEnv) string {
	t.Helper()
	tok, err := env.store.CreateResetToken(recoveryUser)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func inviteToken(t *testing.T, env *testEnv) string {
	t.Helper()
	if _, err := env.store.db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, consent_source, consent_at, created_at)
		VALUES ('c1', ?, 'invited@example.com', 'Eva', 'u1', 'invite-1', 'test', ?, ?)`, env.store.tenantID, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	return "invite-1"
}

func passwordHashes(t *testing.T, env *testEnv) string {
	t.Helper()
	users, err := env.store.ExportUsers()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, u := range users {
		out = append(out, u.Email+u.PasswordHash)
	}
	return strings.Join(out, "\n")
}

func TestBreachedPasswordRefusedOnEveryPath(t *testing.T) {
	for name, set := range breachPaths {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			seen := fakeRange(t, env.h.Store)
			status, body := set(t, env, mc, breachedPw)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", status, body)
			}
			if !strings.Contains(body, "data breach") && !strings.Contains(body, "Datenleck") {
				t.Errorf("no breached message: %s", body)
			}
			if len(*seen) != 1 {
				t.Errorf("%d range requests, want 1", len(*seen))
			}
			if strings.Contains(passwordHashes(t, env), newUser) {
				t.Error("account created")
			}
			if _, err := env.store.AuthenticateUser(recoveryUser, recoveryPassword); err != nil {
				t.Error("old password no longer works")
			}
			for _, u := range []string{recoveryUser, "change@example.com", "invited@example.com"} {
				if _, err := env.store.AuthenticateUser(u, breachedPw); err == nil {
					t.Errorf("breached password stored for %s", u)
				}
			}
		})
	}
}

func TestCleanPasswordAcceptedOnEveryPath(t *testing.T) {
	for name, set := range breachPaths {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			fakeRange(t, env.h.Store)
			if status, body := set(t, env, mc, cleanPw); status >= 400 {
				t.Fatalf("status = %d: %s", status, body)
			}
		})
	}
}

// Switched off, no path touches the network.
func TestNoRequestWhileSwitchedOff(t *testing.T) {
	old := http.DefaultTransport
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "pwnedpasswords") {
			t.Errorf("outbound request to %s", r.URL.Host)
		}
		return old.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	for name, set := range breachPaths {
		t.Run(name, func(t *testing.T) {
			env, mc := newRecoveryEnv(t)
			if status, body := set(t, env, mc, breachedPw); status >= 400 {
				t.Fatalf("status = %d: %s", status, body)
			}
		})
	}
}

// An invalid link or a wrong current password must not trigger a request:
// nobody without a valid credential makes the server call out.
func TestNoBreachRequestWithoutCredential(t *testing.T) {
	env, _ := newRecoveryEnv(t)
	seen := fakeRange(t, env.h.Store)
	tok := userToken(t, env, "change@example.com", "correct1")
	for path, want := range map[string]int{"/reset-password/nope": 404, "/activate/nope": 404} {
		if status, _ := send(t, env, path, "", fmt.Sprintf(`{"password":%q}`, breachedPw)); status != want {
			t.Errorf("%s: status = %d, want %d", path, status, want)
		}
	}
	if status, _ := send(t, env, "/password", tok, fmt.Sprintf(`{"current_password":"wrong","new_password":%q}`, breachedPw)); status != 401 {
		t.Errorf("wrong current password: status = %d, want 401", status)
	}
	if len(*seen) != 0 {
		t.Errorf("%d range requests, want none", len(*seen))
	}
}

func TestAdminMinimumLength(t *testing.T) {
	const eleven, twelve = "elf-zeichen", "zwoelf-zeich"
	env, _ := newRecoveryEnv(t)
	if err := env.store.SeedAdmin("boss@example.com", "kurz-alt9", "Boss"); err != nil {
		t.Fatal(err)
	}
	// An existing short password keeps working.
	resp := postJSON(t, env, "/login", `{"email":"boss@example.com","password":"kurz-alt9"}`)
	login := readJSON(t, resp)
	tok, _ := login["access_token"].(string)
	if tok == "" {
		t.Fatalf("admin with a 9-character password cannot sign in: %v", login)
	}
	status, body := send(t, env, "/password", tok, `{"current_password":"kurz-alt9","new_password":"`+eleven+`"}`)
	if status != 400 || !strings.Contains(body, "at least 12") {
		t.Errorf("11 characters: status = %d, body %s", status, body)
	}

	reset, err := env.store.CreateResetToken("boss@example.com")
	if err != nil {
		t.Fatal(err)
	}
	page := doReq(t, env, "GET", "/reset-password/"+reset, "", "")
	b, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if strings.Count(string(b), `minlength="12"`) != 2 {
		t.Errorf("admin form without minlength 12:\n%s", b)
	}
	fs, _, fb := postForm(t, env, "/reset-password/"+reset, passwordForm(eleven))
	if fs != 400 || !strings.Contains(fb, "mindestens 12 Zeichen") {
		t.Errorf("reset form, 11 characters: status = %d, body %s", fs, fb)
	}
	if status, body = send(t, env, "/reset-password/"+reset, "", `{"password":"`+twelve+`"}`); status != 200 {
		t.Errorf("reset, 12 characters: status = %d, body %s", status, body)
	}

	// A normal user may take the 11 characters.
	userReset := resetToken(t, env)
	page = doReq(t, env, "GET", "/reset-password/"+userReset, "", "")
	b, _ = io.ReadAll(page.Body)
	page.Body.Close()
	if strings.Count(string(b), `minlength="8"`) != 2 {
		t.Errorf("user form without minlength 8:\n%s", b)
	}
	if status, body = send(t, env, "/reset-password/"+userReset, "", `{"password":"`+eleven+`"}`); status != 200 {
		t.Errorf("user, 11 characters: status = %d, body %s", status, body)
	}
}
