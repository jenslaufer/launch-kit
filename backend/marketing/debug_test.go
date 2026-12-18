package marketing

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	_ "modernc.org/sqlite"
)

type debugTestEnv struct {
	srv      *httptest.Server
	capture  *CaptureMailer
	iamStore *iam.Store
}

func newDebugTestEnv(t *testing.T) *debugTestEnv {
	t.Helper()

	db := newFlowHandlerDB(t)
	iamStore := iam.NewStore(db)
	mktStore := NewStore(db)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := iam.NewTokenService(key, "http://test-issuer")
	registry := iam.NewStaticTokenRegistry(tokens)

	capture := &CaptureMailer{}
	mktHandler := NewHandler(mktStore, iamStore, registry)
	mktHandler.SetCaptureMailer(capture)
	// The debug endpoints are platform-admin tools: operating as a platform
	// admin lets them see captured mail across all tenants, including untenanted
	// sends (capture.Send attributes to "").
	mktHandler.PlatformTenantID = harnessTenantID

	executor := NewFlowExecutor(mktStore, capture, "http://test-issuer")
	executor.StartSync()
	mktHandler.SetFlowExecutor(executor)

	iamHandler := iam.NewHandler(iamStore, registry, "http://test-issuer")

	mux := http.NewServeMux()
	mux.HandleFunc("/login", iamHandler.Login)
	mux.HandleFunc("/admin/debug/sent-mails", mktHandler.DebugSentMails)
	mux.HandleFunc("/admin/debug/flow-tick", mktHandler.DebugFlowTick)

	srv := httptest.NewServer(injectTenant(mux))
	t.Cleanup(func() { srv.Close(); db.Close() })

	return &debugTestEnv{srv: srv, capture: capture, iamStore: iamStore.ForTenant(harnessTenantID)}
}

func debugAdminToken(t *testing.T, env *debugTestEnv) string {
	t.Helper()
	if err := env.iamStore.SeedAdmin("admin@test.com", "adminpass", "Admin"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(env.srv.URL+"/login", "application/json",
		strings.NewReader(`{"email":"admin@test.com","password":"adminpass"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	return tok.AccessToken
}

func TestDebugSentMailsGetEmpty(t *testing.T) {
	env := newDebugTestEnv(t)
	token := debugAdminToken(t, env)

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/debug/sent-mails", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var mails []CapturedMail
	json.NewDecoder(resp.Body).Decode(&mails)
	if len(mails) != 0 {
		t.Errorf("expected empty, got %d", len(mails))
	}
}

func TestDebugSentMailsCapture(t *testing.T) {
	env := newDebugTestEnv(t)
	token := debugAdminToken(t, env)

	env.capture.Send("alice@example.com", "Hello", "<p>Hi</p>", nil, nil)

	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/debug/sent-mails", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var mails []CapturedMail
	json.NewDecoder(resp.Body).Decode(&mails)
	if len(mails) != 1 {
		t.Fatalf("got %d, want 1", len(mails))
	}
	if mails[0].To != "alice@example.com" {
		t.Errorf("to = %q", mails[0].To)
	}
	if mails[0].Subject != "Hello" {
		t.Errorf("subject = %q", mails[0].Subject)
	}
}

func TestDebugSentMailsClear(t *testing.T) {
	env := newDebugTestEnv(t)
	token := debugAdminToken(t, env)

	env.capture.Send("alice@example.com", "Hello", "<p>Hi</p>", nil, nil)

	req, _ := http.NewRequest(http.MethodDelete, env.srv.URL+"/admin/debug/sent-mails", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("delete status = %d", resp.StatusCode)
	}

	req2, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/admin/debug/sent-mails", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp2.Body.Close()

	var mails []CapturedMail
	json.NewDecoder(resp2.Body).Decode(&mails)
	if len(mails) != 0 {
		t.Errorf("expected empty after clear, got %d", len(mails))
	}
}

func TestDebugFlowTick(t *testing.T) {
	env := newDebugTestEnv(t)
	token := debugAdminToken(t, env)

	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/debug/flow-tick", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

// Regression test for the cross-tenant leak in capture mode:
// Send mail attributed to tenant-A and tenant-B, then verify that
// GetCapturedForTenant("tenant-a") never returns tenant-B's mail and
// vice-versa. Without per-tenant scoping in DebugSentMails, any tenant
// admin could read every other tenant's password-reset and invitation
// mails (which contain single-use tokens).
func TestCaptureMailerScopesByTenant(t *testing.T) {
	cm := &CaptureMailer{}

	if err := cm.SendForTenant("tenant-a", "alice@a.example", "A's reset", "tokenA", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := cm.SendForTenant("tenant-b", "bob@b.example", "B's reset", "tokenB", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Untenanted send (e.g. from a tenant-unaware call site) — should never
	// surface to either tenant via GetCapturedForTenant.
	if err := cm.Send("nobody@example", "untagged", "x", nil, nil); err != nil {
		t.Fatal(err)
	}

	a := cm.GetCapturedForTenant("tenant-a")
	if len(a) != 1 || a[0].To != "alice@a.example" {
		t.Fatalf("tenant-a view = %+v, want exactly Alice", a)
	}
	b := cm.GetCapturedForTenant("tenant-b")
	if len(b) != 1 || b[0].To != "bob@b.example" {
		t.Fatalf("tenant-b view = %+v, want exactly Bob", b)
	}

	// Platform-wide view sees everything including the untenanted mail.
	all := cm.GetCaptured()
	if len(all) != 3 {
		t.Fatalf("GetCaptured len = %d, want 3", len(all))
	}
}

// Regression test: ClearForTenant must not delete other tenants' captured mail.
// Without this, a tenant admin firing DELETE /admin/debug/sent-mails would
// wipe every other tenant's audit trail.
func TestCaptureMailerClearForTenantIsScoped(t *testing.T) {
	cm := &CaptureMailer{}
	cm.SendForTenant("tenant-a", "a@x", "s", "b", nil, nil)
	cm.SendForTenant("tenant-b", "b@x", "s", "b", nil, nil)

	cm.ClearForTenant("tenant-a")

	if got := cm.GetCapturedForTenant("tenant-a"); len(got) != 0 {
		t.Errorf("tenant-a after clear = %d entries, want 0", len(got))
	}
	if got := cm.GetCapturedForTenant("tenant-b"); len(got) != 1 {
		t.Errorf("tenant-b after clearing tenant-a = %d entries, want 1", len(got))
	}
}

// Regression test: SendMailForTenant must thread tenant ID into the
// CaptureMailer; for non-capture mailers (SMTP / Log) the tenant ID is
// dropped and Send is called directly — production behaviour unchanged.
func TestSendMailForTenantUsesCapture(t *testing.T) {
	cm := &CaptureMailer{}
	if err := SendMailForTenant(cm, "tenant-x", "to@x", "subj", "body", nil, nil); err != nil {
		t.Fatal(err)
	}
	got := cm.GetCapturedForTenant("tenant-x")
	if len(got) != 1 {
		t.Fatalf("expected 1 captured mail for tenant-x, got %d", len(got))
	}
	if got[0].TenantID != "tenant-x" {
		t.Errorf("TenantID = %q, want tenant-x", got[0].TenantID)
	}
}

// Non-capture mailers (SMTP, Log) must keep working unchanged — the
// type-assertion in SendMailForTenant falls through to Send.
type fakePlainMailer struct {
	calls []string
}

func (f *fakePlainMailer) Send(to, subject, htmlBody string, headers map[string]string, attachments []Attachment) error {
	f.calls = append(f.calls, to+"|"+subject)
	return nil
}

func TestSendMailForTenantFallsThroughForPlainMailer(t *testing.T) {
	plain := &fakePlainMailer{}
	if err := SendMailForTenant(plain, "tenant-x", "to@x", "subj", "body", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(plain.calls) != 1 || plain.calls[0] != "to@x|subj" {
		t.Errorf("plain mailer calls = %v, want [to@x|subj]", plain.calls)
	}
}

func TestDebugEndpointsRequireAuth(t *testing.T) {
	env := newDebugTestEnv(t)

	for _, path := range []string{"/admin/debug/sent-mails", "/admin/debug/flow-tick"} {
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("%s without auth: status = %d, want 401", path, resp.StatusCode)
		}
	}
}
