package iam

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/audit"
)

// POST /admin/clients/{id}/secret replaces a confidential client's secret
// (#386): the old one stops working at once, the new one is shown once.

const rotateTestBody = `{"name":"Backend","redirect_uris":["https://app/cb"]}`

func createTestClient(t *testing.T, env *testEnv, tok, body string) (id, secret string) {
	t.Helper()
	m := readJSON(t, doReq(t, env, "POST", "/clients", tok, body))
	id, _ = m["client_id"].(string)
	secret, _ = m["client_secret"].(string)
	if id == "" {
		t.Fatalf("create client: %v", m)
	}
	return id, secret
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func rotatePath(id string) string { return "/admin/clients/" + id + "/secret" }

// clientCredentials runs the client_credentials grant and returns status and error code.
func clientCredentials(t *testing.T, env *testEnv, id, secret string) (int, any) {
	t.Helper()
	body := fmt.Sprintf("grant_type=client_credentials&client_id=%s&client_secret=%s", id, secret)
	resp, err := http.Post(env.srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, readJSON(t, resp)["error"]
}

func secretHash(t *testing.T, env *testEnv, id string) string {
	t.Helper()
	return findClient(t, env, id).SecretHash
}

func TestRotateClientSecret_NewSecretWorksOldFails(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, oldSecret := createTestClient(t, env, tok, rotateTestBody)

	resp := doReq(t, env, "POST", rotatePath(id), tok, "")
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, b)
	}
	// The body carries a credential: no cache may keep it (RFC 6749 §5.1).
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	m := readJSON(t, resp)
	if m["client_id"] != id {
		t.Errorf("client_id = %v, want %s", m["client_id"], id)
	}
	newSecret, _ := m["client_secret"].(string)
	if newSecret == "" || newSecret == oldSecret {
		t.Fatalf("client_secret = %q, want a new non-empty secret", newSecret)
	}
	if len(m) != 2 {
		t.Errorf("response = %v, want only client_id and client_secret", m)
	}

	if code, _ := clientCredentials(t, env, id, newSecret); code != http.StatusOK {
		t.Errorf("new secret: token status = %d, want 200", code)
	}
	code, errCode := clientCredentials(t, env, id, oldSecret)
	if code != http.StatusUnauthorized || errCode != "invalid_client" {
		t.Errorf("old secret: token = %d %v, want 401 invalid_client", code, errCode)
	}
}

func TestRotateClientSecret_KeepsOtherFields(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	before := findClient(t, env, id)

	readJSON(t, doReq(t, env, "POST", rotatePath(id), tok, ""))

	after := findClient(t, env, id)
	if after.Name != before.Name || after.Public || len(after.RedirectURIs) != 1 || after.RedirectURIs[0] != "https://app/cb" {
		t.Errorf("client changed beyond its secret: before %+v, after %+v", before, after)
	}
	if after.SecretHash == before.SecretHash {
		t.Error("secret hash unchanged")
	}
}

func TestRotateClientSecret_PublicClientIs400(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, `{"name":"SPA","redirect_uris":["https://app/cb"],"public":true}`)
	before := findClient(t, env, id)

	resp := doReq(t, env, "POST", rotatePath(id), tok, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if m["error"] != "invalid_request" {
		t.Errorf("error = %v, want invalid_request", m["error"])
	}
	if _, ok := m["client_secret"]; ok {
		t.Error("400 response carries a client_secret")
	}
	after := findClient(t, env, id)
	if after.SecretHash != "" || !after.Public || after.SecretHash != before.SecretHash {
		t.Errorf("public client changed: before %+v, after %+v", before, after)
	}
}

func TestRotateClientSecret_UnknownIDIs404(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	resp := doReq(t, env, "POST", rotatePath("00000000-0000-4000-8000-00000000dead"), tok, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestRotateClientSecret_InvalidIDIs400(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	for _, path := range []string{rotatePath("not-a-uuid"), rotatePath(""), "/admin/clients/secret",
		rotatePath(id) + "/", rotatePath(id) + "/x", rotatePath(id) + "/secret"} {
		resp := doReq(t, env, "POST", path, tok, "")
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestRotateClientSecret_OtherMethodsAre405(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	hash := secretHash(t, env, id)
	for _, method := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		resp := doReq(t, env, method, rotatePath(id), tok, "")
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: status = %d, want 405", method, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if secretHash(t, env, id) != hash {
		t.Error("secret hash changed")
	}
	findClient(t, env, id) // DELETE on /secret must not delete the client
}

func TestRotateClientSecret_StoreFailureIs500(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	if _, err := env.store.db.Exec("DROP TABLE clients"); err != nil {
		t.Fatal(err)
	}
	resp := doReq(t, env, "POST", rotatePath(id), tok, "")
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if e := readJSON(t, resp)["error"]; e != "server_error" {
		t.Errorf("error = %v, want server_error", e)
	}
}

// A store failure on the write itself (not the read) is a 500, too.
func TestRotateClientSecret_UpdateFailureIs500(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	hash := secretHash(t, env, id)
	failOn(t, env, `CREATE TRIGGER fail_rotate BEFORE UPDATE ON clients BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	resp := doReq(t, env, "POST", rotatePath(id), tok, "")
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	m := readJSON(t, resp)
	if _, ok := m["client_secret"]; ok {
		t.Error("500 response carries a client_secret")
	}
	if secretHash(t, env, id) != hash {
		t.Error("secret hash changed")
	}
}

func TestRotateClientSecret_ForbiddenCallersLeaveHash(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	hash := secretHash(t, env, id)

	otherStore := env.store.ForTenant("t1")
	otherStore.SeedAdmin("admin@t1.com", "pass", "Admin")
	otherAdmin, _ := otherStore.GetUserByEmail("admin@t1.com")
	crossTok, err := env.tokens.CreateAccessToken(otherAdmin, env.tokens.Issuer(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	grantServiceClient(t, env.store, harnessTenantID, "svc")
	svcTok, err := env.tokens.CreateServiceToken("svc", "svc", harnessTenantID, nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, token := range map[string]string{"cross-tenant admin": crossTok, "service token": svcTok} {
		resp := doReq(t, env, "POST", rotatePath(id), token, "")
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", name, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if secretHash(t, env, id) != hash {
		t.Error("secret hash changed by a forbidden caller")
	}
}

func TestRotateClientSecret_NoTokenIs401(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	resp := doReq(t, env, "POST", rotatePath(id), "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestRotateClientSecret_AuditNamesClientAndAdminNotSecret(t *testing.T) {
	env := newHandlerEnv(t)
	log, err := audit.NewLog(env.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	env.h.AuditLog = log
	tok := adminToken(t, env)
	admin, _ := env.store.GetUserByEmail("admin@test.com")
	id, _ := createTestClient(t, env, tok, rotateTestBody)

	m := readJSON(t, doReq(t, env, "POST", rotatePath(id), tok, ""))
	secret, _ := m["client_secret"].(string)
	hash := secretHash(t, env, id)

	entries, err := log.Query(harnessTenantID, string(audit.ActionClientSecretRotate), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("rotation entries = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.Actor != "admin@test.com" || got.ActorID != admin.ID || got.TargetID != id || got.Target != "Backend" {
		t.Errorf("entry = %+v, want actor = admin, target = the client", got)
	}
	if got.Result != audit.ResultSuccess {
		t.Errorf("result = %v, want success", got.Result)
	}
	dump := fmt.Sprintf("%+v", got)
	if strings.Contains(dump, secret) || strings.Contains(dump, hash) {
		t.Errorf("audit entry leaks the secret or its hash: %s", dump)
	}
}

func TestRotateClientSecret_FailureWritesNoAudit(t *testing.T) {
	env := newHandlerEnv(t)
	log, err := audit.NewLog(env.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	env.h.AuditLog = log
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, `{"name":"SPA","redirect_uris":["https://app/cb"],"public":true}`)
	doReq(t, env, "POST", rotatePath(id), tok, "").Body.Close()
	doReq(t, env, "POST", rotatePath("00000000-0000-4000-8000-00000000dead"), tok, "").Body.Close()

	entries, err := log.Query(harnessTenantID, string(audit.ActionClientSecretRotate), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("rotation entries = %d, want 0 for failed rotations", len(entries))
	}
}

// The store scopes the rotation by tenant: another tenant's store cannot
// touch the client and reports it as missing.
func TestStoreRotateClientSecret_TenantScoped(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, rotateTestBody)
	hash := secretHash(t, env, id)

	if _, err := env.store.ForTenant("t1").RotateClientSecret(id); !isNoRows(err) {
		t.Errorf("foreign tenant: err = %v, want sql.ErrNoRows", err)
	}
	if secretHash(t, env, id) != hash {
		t.Error("foreign tenant changed the hash")
	}
}

func TestStoreRotateClientSecret_PublicIsNoRows(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	id, _ := createTestClient(t, env, tok, `{"name":"SPA","redirect_uris":["https://app/cb"],"public":true}`)
	if _, err := env.store.RotateClientSecret(id); !isNoRows(err) {
		t.Errorf("public client: err = %v, want sql.ErrNoRows", err)
	}
	if secretHash(t, env, id) != "" {
		t.Error("public client got a secret hash")
	}
}
