package main

// two_factor_main_test.go covers the wiring of TOTP sign-in (#33): the
// instance switch, its startup guard, the enrollment route's CSRF and rate
// limit, the break-glass subcommand, and config and docs that must name them.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/tenant"
)

func TestTwoFactorSwitch(t *testing.T) {
	for _, tc := range []struct {
		value   string
		unset   bool
		want    bool
		wantErr bool
	}{
		{unset: true, want: false},
		{value: "", want: false},
		{value: "0", want: false},
		{value: "false", want: false},
		{value: "FALSE", want: false},
		{value: "1", want: true},
		{value: "true", want: true},
		{value: "True", want: true},
		{value: "yes", wantErr: true},
		{value: "2", wantErr: true},
	} {
		t.Setenv("TWO_FACTOR_ENABLED", tc.value)
		if tc.unset {
			os.Unsetenv("TWO_FACTOR_ENABLED")
		}
		got, err := envSwitch("TWO_FACTOR_ENABLED")
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), "TWO_FACTOR_ENABLED") {
				t.Errorf("%q: err = %v, want an error naming TWO_FACTOR_ENABLED", tc.value, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q (unset=%v): got %v, %v; want %v", tc.value, tc.unset, got, err, tc.want)
		}
	}
}

// The secrets are sealed with KEY_ENCRYPTION_KEY; without it TOTP would have
// to store them in plaintext, so the switch refuses to start.
func TestTwoFactorNeedsKeyEncryptionKey(t *testing.T) {
	if err := checkTwoFactorConfig(true, ""); err == nil || !strings.Contains(err.Error(), "KEY_ENCRYPTION_KEY") {
		t.Errorf("switch on without key: err = %v, want an error naming KEY_ENCRYPTION_KEY", err)
	}
	if err := checkTwoFactorConfig(true, "some-key-of-at-least-32-characters!!"); err != nil {
		t.Errorf("switch on with key: %v", err)
	}
	if err := checkTwoFactorConfig(false, ""); err != nil {
		t.Errorf("switch off without key: %v", err)
	}
}

// The enrollment form carries the login CSRF pair and posts with the SSO
// session cookie, so the header-based guard must let it through to the
// handler's own check, like /authorize and /logout.
func TestTwoFactorFormPassesCSRFGuardToItsOwnCheck(t *testing.T) {
	if !slices.Contains(csrfExemptPaths, "/two-factor") {
		t.Fatal("csrfExemptPaths lacks /two-factor: the enrollment POST would 403")
	}
	reached := false
	h := csrfGuard()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	req := httptest.NewRequest(http.MethodPost, "/t/default/auth/two-factor", strings.NewReader("action=enable"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: iam.SessionCookie, Value: "s"})
	h.ServeHTTP(httptest.NewRecorder(), req)
	if !reached {
		t.Fatal("CSRF guard blocked the enrollment POST")
	}
}

func TestTwoFactorPostsShareTheLoginRateLimit(t *testing.T) {
	t.Setenv("RATE_LIMIT_LOGIN", "7")
	limits, err := authRateLimits()
	if err != nil {
		t.Fatal(err)
	}
	if limits["/two-factor"] != 7 {
		t.Fatalf("/two-factor limit = %v, want the RATE_LIMIT_LOGIN value 7", limits["/two-factor"])
	}

	rl := NewRateLimiter(map[string]float64{"/two-factor": 1}, time.Minute)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	do := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/t/default/auth/two-factor", strings.NewReader("otp=123456"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		rl.Middleware(ok).ServeHTTP(rec, req)
		return rec
	}
	for i := 0; i < 3; i++ {
		if rec := do(http.MethodGet); rec.Code != http.StatusOK {
			t.Fatalf("GET %d limited: %d; only POSTs check codes", i, rec.Code)
		}
	}
	do(http.MethodPost)
	rec := do(http.MethodPost)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second POST = %d, want 429", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("429 for the enrollment form is %q, want the HTML page", rec.Header().Get("Content-Type"))
	}
}

// --- break-glass ---

// totpNow is the RFC 6238 code of a base32 secret at at.
func totpNow(t *testing.T, b32 string, at time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1000000)
}

const breakGlassKey = "break-glass-test-key-encryption-key-01234"

// breakGlassDB creates a database file with tenant acme and one user with
// TOTP on, then closes it like a running instance the operator execs into.
func breakGlassDB(t *testing.T) (path, tenantID, secret string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "launch-kit.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tn, err := tenant.NewStore(db).Create("acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	root := iam.NewStore(db)
	root.SetEncryptionKey(breakGlassKey)
	s := root.ForTenant(tn.ID)
	u, err := s.CreateUser("lost@example.com", "secret12", "Lost")
	if err != nil {
		t.Fatal(err)
	}
	secret, err = s.StartTwoFactorEnrollment(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmTwoFactor(u.ID, totpNow(t, secret, time.Now())); err != nil {
		t.Fatal(err)
	}
	return path, tn.ID, secret
}

func TestBreakGlassResetRemovesTOTPAndAudits(t *testing.T) {
	path, tenantID, secret := breakGlassDB(t)
	t.Setenv("DATABASE_PATH", path)

	var out, errOut bytes.Buffer
	code := runTwoFactorReset([]string{"--tenant", "acme", "--email", "lost@example.com"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 1 || lines[0] == "" {
		t.Fatalf("stdout = %q, want one success line", out.String())
	}
	if strings.Contains(out.String()+errOut.String(), secret) {
		t.Fatal("output contains the secret")
	}

	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := iam.NewStore(db).ForTenant(tenantID)
	u, err := s.GetUserByEmail("lost@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if on, _ := s.TwoFactorActive(u.ID); on {
		t.Fatal("TOTP still active after the break-glass reset")
	}
	log, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := log.Query(tenantID, string(audit.ActionTwoFactorReset), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Actor != "break-glass" || entries[0].TargetID != u.ID {
		t.Fatalf("audit = %+v, want one two_factor_reset by break-glass on the user", entries)
	}
}

func TestBreakGlassResetErrors(t *testing.T) {
	path, _, _ := breakGlassDB(t)
	t.Setenv("DATABASE_PATH", path)
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"no flags", nil, 2},
		{"no email", []string{"--tenant", "acme"}, 2},
		{"unknown flag", []string{"--tenant", "acme", "--email", "lost@example.com", "--force"}, 2},
		{"unknown tenant", []string{"--tenant", "nope", "--email", "lost@example.com"}, 1},
		{"unknown user", []string{"--tenant", "acme", "--email", "nobody@example.com"}, 1},
	} {
		var out, errOut bytes.Buffer
		if got := runTwoFactorReset(tc.args, &out, &errOut); got != tc.code {
			t.Errorf("%s: exit %d, want %d (stderr %q)", tc.name, got, tc.code, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("%s: stdout %q, want nothing on failure", tc.name, out.String())
		}
	}
	// A user without TOTP is not a success: nothing was reset.
	var out, errOut bytes.Buffer
	runTwoFactorReset([]string{"--tenant", "acme", "--email", "lost@example.com"}, &out, &errOut)
	out.Reset()
	if got := runTwoFactorReset([]string{"--tenant", "acme", "--email", "lost@example.com"}, &out, &errOut); got != 1 || out.Len() != 0 {
		t.Errorf("second reset: exit %d stdout %q, want 1 and nothing", got, out.String())
	}
}

func TestMainDispatchesTheBreakGlassSubcommand(t *testing.T) {
	src := readRepoFile(t, "backend/main.go")
	if !strings.Contains(src, `os.Args[1] == "two-factor-reset"`) {
		t.Error("main does not dispatch os.Args[1] == \"two-factor-reset\"")
	}
}

// --- config and docs ---

func TestTwoFactorSwitchIsPassedThroughAndDocumented(t *testing.T) {
	for _, f := range []string{"docker-compose.yml", "deploy/docker-compose.prod.yml"} {
		if !strings.Contains(readRepoFile(t, f), "TWO_FACTOR_ENABLED:") {
			t.Errorf("%s does not pass TWO_FACTOR_ENABLED to the backend", f)
		}
	}
	for _, f := range []string{".env.example", "deploy/.env.example", "docs/deployment.md", "skills/launch-kit-ops/SKILL.md"} {
		if !strings.Contains(readRepoFile(t, f), "TWO_FACTOR_ENABLED") {
			t.Errorf("%s does not document TWO_FACTOR_ENABLED", f)
		}
	}
	if !strings.Contains(readRepoFile(t, ".env.test"), "TWO_FACTOR_ENABLED=1") {
		t.Error(".env.test must set TWO_FACTOR_ENABLED=1 so E2E covers the code step")
	}
	for _, f := range []string{"docs/deployment.md", "skills/launch-kit-ops/SKILL.md"} {
		if !strings.Contains(readRepoFile(t, f), "two-factor-reset") {
			t.Errorf("%s does not document the break-glass command", f)
		}
	}
	if !strings.Contains(strings.ToLower(readRepoFile(t, "README.md")), "totp") {
		t.Error("README.md has no feature line for TOTP")
	}
}

func TestPluginVersionsMatch(t *testing.T) {
	var a, b struct{ Version string }
	if err := json.Unmarshal([]byte(readRepoFile(t, "plugin.json")), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "gemini-extension.json")), &b); err != nil {
		t.Fatal(err)
	}
	if a.Version == "" || a.Version != b.Version {
		t.Fatalf("plugin.json %q, gemini-extension.json %q: bump both together", a.Version, b.Version)
	}
}

func TestOpenAPIDocumentsMFARequired(t *testing.T) {
	if !strings.Contains(string(openAPISpec), "mfa_required") {
		t.Error("openapi.yaml does not document the 401 mfa_required of /login")
	}
}
