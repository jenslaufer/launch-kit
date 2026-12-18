package iam

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// #471: admin endpoints answer {error: <snake_case code>, error_description}
// with the status docs/api.md assigns; auth runs before the method check.

var snakeCode = regexp.MustCompile(`^[a-z][a-z_]*$`)

func assertAPIError(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Errorf("status = %d, want %d (body %s)", resp.StatusCode, status, raw)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body is no JSON object: %s", raw)
	}
	got, _ := body["error"].(string)
	if got != code || !snakeCode.MatchString(got) {
		t.Errorf("error = %q, want %q", got, code)
	}
	if d, _ := body["error_description"].(string); d == "" {
		t.Errorf("error_description missing: %s", raw)
	}
}

const ghostID = "00000000-0000-4000-8000-000000000000"

var iamAdminRoutes = []string{
	"/admin/users", "/admin/users/" + ghostID,
	"/admin/clients", "/admin/clients/" + ghostID, "/admin/clients/" + ghostID + "/secret",
}

func TestConventionsAdminUnauthenticatedWrongMethodIs401(t *testing.T) {
	env := newHandlerEnv(t)
	for _, p := range iamAdminRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, doReq(t, env, "PATCH", p, "", ""), http.StatusUnauthorized, "invalid_token")
		})
	}
}

func TestConventionsAdminWrongMethodIs405(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	for _, p := range iamAdminRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, doReq(t, env, "PATCH", p, tok, ""), http.StatusMethodNotAllowed, "method_not_allowed")
		})
	}
}

func TestConventionsAdminUnknownUserIs404(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		t.Run(m, func(t *testing.T) {
			body := ""
			if m == "PUT" {
				body = `{"name":"x"}`
			}
			assertAPIError(t, doReq(t, env, m, "/admin/users/"+ghostID, tok, body), http.StatusNotFound, "not_found")
		})
	}
}

func TestConventionsAdminEmptyClientListIsArray(t *testing.T) {
	env := newHandlerEnv(t)
	resp := doReq(t, env, "GET", "/admin/clients", adminToken(t, env), "")
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if got := strings.TrimSpace(string(raw)); got != "[]" {
		t.Errorf("body = %s, want []", got)
	}
}

// Only application/x-www-form-urlencoded is a form post; every other body is
// JSON, on activate and reset-password as on forgot-password.
func TestConventionsPasswordPostsParseNonFormAsJSON(t *testing.T) {
	env := newHandlerEnv(t)
	for _, p := range []string{"/activate/bogus-token", "/reset-password/bogus-token"} {
		t.Run(p, func(t *testing.T) {
			req, _ := http.NewRequest("POST", env.srv.URL+p, strings.NewReader(`{"password":"x"}`))
			req.Header.Set("Content-Type", "text/plain")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Errorf("Content-Type = %q, want a JSON answer for a non-form body", ct)
			}
		})
	}
}
