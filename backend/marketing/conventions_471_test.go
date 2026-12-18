package marketing

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// #471: every admin/marketing error answers {error: <snake_case code>,
// error_description: <sentence>} with the status the docs/api.md Error
// Format section assigns to the situation.

var snakeCode = regexp.MustCompile(`^[a-z][a-z_]*$`)

// assertAPIError checks status, the documented code and the body shape.
// It returns the decoded body for extra field checks.
func assertAPIError(t *testing.T, resp *http.Response, status int, code string) map[string]any {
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
	if got != code {
		t.Errorf("error = %q, want %q", got, code)
	}
	if !snakeCode.MatchString(got) {
		t.Errorf("error %q is no snake_case code", got)
	}
	if d, _ := body["error_description"].(string); d == "" {
		t.Errorf("error_description missing: %s", raw)
	}
	return body
}

func newConventionsEnv(t *testing.T) (*flowTestEnv, string) {
	t.Helper()
	env := newFlowHandlerEnv(t)
	if err := EnsureFlowsUniqueIndex(env.store.db); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY, tenant_id TEXT, contact_id TEXT, team TEXT,
		message TEXT, created_at DATETIME DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE IF NOT EXISTS contact_properties (
		contact_id TEXT NOT NULL, tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '', PRIMARY KEY (contact_id, key))`); err != nil {
		t.Fatal(err)
	}
	return env, flowAdminToken(t, env)
}

func create(t *testing.T, env *flowTestEnv, tok, path, body string) map[string]any {
	t.Helper()
	resp := flowDoReq(t, env, "POST", path, tok, body)
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST %s: status %d %s", path, resp.StatusCode, raw)
	}
	return flowReadJSON(t, resp)
}

func flowBody(name, mail string) string {
	y := "flow: " + name + "\ntrigger: event(signup)\nsteps:\n  - send: " + mail + "\n"
	return `{"yaml_definition":"` + jsonEscape(y) + `"}`
}

var marketingAdminRoutes = []string{
	"/admin/contacts", "/admin/contacts/import", "/admin/segments",
	"/admin/campaigns", "/admin/mails", "/admin/flows", "/admin/attachments",
	"/admin/notifications", "/events",
}

func TestConventionsUnauthenticatedWrongMethodIs401(t *testing.T) {
	env, _ := newConventionsEnv(t)
	for _, p := range marketingAdminRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, flowDoReq(t, env, "PATCH", p, "", ""), http.StatusUnauthorized, "invalid_token")
		})
	}
}

func TestConventionsWrongMethodIs405(t *testing.T) {
	env, tok := newConventionsEnv(t)
	for _, p := range marketingAdminRoutes {
		t.Run(p, func(t *testing.T) {
			assertAPIError(t, flowDoReq(t, env, "PATCH", p, tok, ""), http.StatusMethodNotAllowed, "method_not_allowed")
		})
	}
}

func TestConventionsEmptyListsAreArrays(t *testing.T) {
	env, tok := newConventionsEnv(t)
	for _, p := range []string{"/admin/contacts", "/admin/segments", "/admin/campaigns",
		"/admin/mails", "/admin/flows", "/admin/attachments", "/admin/notifications?team=sales"} {
		t.Run(p, func(t *testing.T) {
			resp := flowDoReq(t, env, "GET", p, tok, "")
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if got := strings.TrimSpace(string(raw)); got != "[]" {
				t.Errorf("body = %s, want []", got)
			}
		})
	}
}

func TestConventionsDuplicatesAre409Conflict(t *testing.T) {
	env, tok := newConventionsEnv(t)
	create(t, env, tok, "/admin/contacts", `{"email":"a@example.com"}`)
	c2 := create(t, env, tok, "/admin/contacts", `{"email":"b@example.com"}`)
	create(t, env, tok, "/admin/segments", `{"name":"one"}`)
	s2 := create(t, env, tok, "/admin/segments", `{"name":"two"}`)
	create(t, env, tok, "/admin/mails", `{"slug":"m1","subject":"S","html_body":"<p>B</p>"}`)
	m2 := create(t, env, tok, "/admin/mails", `{"slug":"m2","subject":"S","html_body":"<p>B</p>"}`)
	create(t, env, tok, "/admin/flows", flowBody("alpha", "m1"))
	f2 := create(t, env, tok, "/admin/flows", flowBody("beta", "m1"))

	cases := []struct{ name, method, path, body string }{
		{"contact create", "POST", "/admin/contacts", `{"email":"a@example.com"}`},
		{"contact rename", "PUT", "/admin/contacts/" + c2["id"].(string), `{"email":"a@example.com"}`},
		{"segment create", "POST", "/admin/segments", `{"name":"one"}`},
		{"segment rename", "PUT", "/admin/segments/" + s2["id"].(string), `{"name":"one"}`},
		{"mail create", "POST", "/admin/mails", `{"slug":"m1","subject":"S","html_body":"<p>B</p>"}`},
		{"mail rename", "PUT", "/admin/mails/" + m2["id"].(string), `{"slug":"m1"}`},
		{"flow create", "POST", "/admin/flows", flowBody("alpha", "m1")},
		{"flow rename", "PUT", "/admin/flows/" + f2["id"].(string), flowBody("alpha", "m1")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertAPIError(t, flowDoReq(t, env, c.method, c.path, tok, c.body), http.StatusConflict, "conflict")
		})
	}
}

func TestConventionsBlockedByStateIs409Conflict(t *testing.T) {
	env, tok := newConventionsEnv(t)
	mail := create(t, env, tok, "/admin/mails", `{"slug":"used","subject":"S","html_body":"<p>B</p>"}`)
	flow := create(t, env, tok, "/admin/flows", flowBody("live", "used"))
	flowID := flow["id"].(string)
	flowDoReq(t, env, "POST", "/admin/flows/"+flowID+"/activate", tok, "").Body.Close()

	camp := create(t, env, tok, "/admin/campaigns", `{"mail_id":"`+mail["id"].(string)+`"}`)
	campID := camp["id"].(string)
	if _, err := env.store.db.Exec(`UPDATE campaigns SET status = 'sent' WHERE id = ?`, campID); err != nil {
		t.Fatal(err)
	}

	t.Run("mail used by flow", func(t *testing.T) {
		body := assertAPIError(t, flowDoReq(t, env, "DELETE", "/admin/mails/"+mail["id"].(string), tok, ""), http.StatusConflict, "conflict")
		if ids, _ := body["flow_ids"].([]any); len(ids) != 1 {
			t.Errorf("flow_ids = %v, want the referencing flow", body["flow_ids"])
		}
	})
	t.Run("active flow delete", func(t *testing.T) {
		assertAPIError(t, flowDoReq(t, env, "DELETE", "/admin/flows/"+flowID, tok, ""), http.StatusConflict, "conflict")
	})
	t.Run("sent campaign delete", func(t *testing.T) {
		assertAPIError(t, flowDoReq(t, env, "DELETE", "/admin/campaigns/"+campID, tok, ""), http.StatusConflict, "conflict")
	})
	t.Run("sent campaign update", func(t *testing.T) {
		assertAPIError(t, flowDoReq(t, env, "PUT", "/admin/campaigns/"+campID, tok, `{"segment_ids":[]}`), http.StatusConflict, "conflict")
	})
	t.Run("sent campaign send", func(t *testing.T) {
		assertAPIError(t, flowDoReq(t, env, "POST", "/admin/campaigns/"+campID+"/send", tok, ""), http.StatusConflict, "conflict")
	})
}

func TestConventionsMissingBodyReferenceIs400(t *testing.T) {
	env, tok := newConventionsEnv(t)
	mail := create(t, env, tok, "/admin/mails", `{"slug":"m1","subject":"S","html_body":"<p>B</p>"}`)
	seg := create(t, env, tok, "/admin/segments", `{"name":"one"}`)
	const ghost = "00000000-0000-4000-8000-000000000000"

	cases := []struct{ name, method, path, body string }{
		{"campaign unknown mail", "POST", "/admin/campaigns", `{"mail_id":"` + ghost + `"}`},
		{"campaign unknown segment", "POST", "/admin/campaigns", `{"mail_id":"` + mail["id"].(string) + `","segment_ids":["` + ghost + `"]}`},
		{"segment add unknown contact", "POST", "/admin/segments/" + seg["id"].(string) + "/contacts", `{"contact_id":"` + ghost + `"}`},
		{"event unknown contact", "POST", "/events", `{"contact_id":"` + ghost + `","event":"signup"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertAPIError(t, flowDoReq(t, env, c.method, c.path, tok, c.body), http.StatusBadRequest, "invalid_request")
		})
	}

	t.Run("flow unknown mail slug", func(t *testing.T) {
		body := assertAPIError(t, flowDoReq(t, env, "POST", "/admin/flows", tok, flowBody("x", "nope")), http.StatusBadRequest, "invalid_request")
		if s, _ := body["slugs"].([]any); len(s) != 1 || s[0] != "nope" {
			t.Errorf("slugs = %v, want [nope]", body["slugs"])
		}
	})
	t.Run("unknown segment in path stays 404", func(t *testing.T) {
		assertAPIError(t, flowDoReq(t, env, "POST", "/admin/segments/"+ghost+"/contacts", tok, `{"contact_id":"`+ghost+`"}`), http.StatusNotFound, "not_found")
	})
}
