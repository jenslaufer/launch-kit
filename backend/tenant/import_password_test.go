package tenant_test

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
)

// The import uses the shared password check (#36).

type rangeTransport struct {
	next     http.RoundTripper
	breached string
	fail     bool
	calls    int
}

func (rt *rangeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.pwnedpasswords.com" {
		return rt.next.RoundTrip(r)
	}
	rt.calls++
	if rt.fail {
		return nil, errors.New("network down")
	}
	sum := sha1.Sum([]byte(rt.breached))
	body := strings.ToUpper(hex.EncodeToString(sum[:]))[5:] + ":7\r\n"
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func useRange(t *testing.T, rt *rangeTransport) {
	t.Helper()
	rt.next = http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = rt.next })
}

func importUsers(slug string, users ...string) map[string]interface{} {
	list := []map[string]interface{}{}
	for i, pw := range users {
		list = append(list, map[string]interface{}{"email": fmt.Sprintf("u%d@example.com", i), "name": "U", "role": "user", "password": pw})
	}
	return map[string]interface{}{"slug": slug, "users": list}
}

func TestImportRefusesBreachedPassword(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	rt := &rangeTransport{breached: "geleaktes-Passwort"}
	useRange(t, rt)

	resp := doImportRaw(t, env, importUsers("off", "geleaktes-Passwort"), tok)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || rt.calls != 0 {
		t.Fatalf("switched off: status %d, %d range requests", resp.StatusCode, rt.calls)
	}

	env.iamStore.EnableBreachCheck()
	resp = doImportRaw(t, env, importUsers("leaked", "ein-gutes-Passwort", "geleaktes-Passwort"), tok)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "u1@example.com: password appears in a known data breach") {
		t.Errorf("status %d, body %s", resp.StatusCode, body)
	}
	if _, err := env.tenantStore.GetBySlug("leaked"); err == nil {
		t.Error("tenant created despite the refused password")
	}
}

func TestImportFailsOpenAfterOneTimeout(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	rt := &rangeTransport{fail: true}
	useRange(t, rt)
	env.iamStore.EnableBreachCheck()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	resp := doImportRaw(t, env, importUsers("outage", "passwort-eins", "passwort-zwei", "passwort-drei"), tok)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d, want 201", resp.StatusCode)
	}
	if rt.calls != 1 {
		t.Errorf("%d range requests, want 1", rt.calls)
	}
	if out := buf.String(); strings.Count(out, "breach check skipped") != 1 || strings.Contains(out, "passwort-") {
		t.Errorf("log = %q", out)
	}
}

func TestImportAdminMinimum(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	for role, want := range map[string]int{"admin": 400, "user": 201, "member": 201} {
		cfg := importUsers("eleven-"+role, "elf-zeichen")
		cfg["users"].([]map[string]interface{})[0]["role"] = role
		resp := doImportRaw(t, env, cfg, tok)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d: %s", role, resp.StatusCode, want, body)
		}
		if role == "admin" && !strings.Contains(string(body), "at least 12 characters") {
			t.Errorf("message without the rule: %s", body)
		}
	}
}

// A batch names the refused password to the caller only: the log must not tie
// an email address to a breached password.
func TestBatchImportPasswordError(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	useRange(t, &rangeTransport{breached: "geleaktes-Passwort"})
	env.iamStore.EnableBreachCheck()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	resp := doBatchImport(t, env, []map[string]interface{}{importUsers("batch-leak", "geleaktes-Passwort")}, tok)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "u0@example.com: password appears in a known data breach") {
		t.Errorf("body = %s", body)
	}
	if out := buf.String(); !strings.Contains(out, "batch-leak") || strings.Contains(out, "u0@example.com") {
		t.Errorf("log = %q, want the slug without the email", out)
	}
}

// The client secrets of a batch are shown once, so its answer must come before
// the write timeout: an outage costs one timeout per batch, not per tenant.
func TestBatchImportOutageCostsOneTimeout(t *testing.T) {
	env := newExportEnv(t)
	tok := seedGlobalAdmin(t, env)
	rt := &rangeTransport{fail: true}
	useRange(t, rt)
	env.iamStore.EnableBreachCheck()

	var batch []map[string]interface{}
	for i := 0; i < 5; i++ {
		batch = append(batch, importUsers(fmt.Sprintf("outage-%d", i), "passwort-eins"))
	}
	for run := 1; run <= 2; run++ { // the next batch asks again
		resp := doBatchImport(t, env, batch, tok)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated || strings.Contains(string(body), `"error"`) {
			t.Fatalf("status %d, body %s", resp.StatusCode, body)
		}
		if rt.calls != run {
			t.Fatalf("%d range requests after batch %d, want %d", rt.calls, run, run)
		}
		for i := range batch {
			batch[i]["slug"] = fmt.Sprintf("again-%d", i)
		}
	}
}
