package marketing

import (
	"net/http"
	"testing"
)

// #470: a campaign without recipients (every draft) must report total 0.
// SUM(1) over the LEFT JOIN counted the NULL row as one recipient.
func TestListCampaignsDraftHasZeroTotal(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	mail := readJSON(t, doReq(t, env, "POST", "/admin/mails", tok,
		`{"slug":"empty-camp","subject":"S","html_body":"<p>B</p>"}`))
	doReq(t, env, "POST", "/admin/campaigns", tok, `{"mail_id":"`+mail["id"].(string)+`"}`).Body.Close()

	camps := readJSONArray(t, doReq(t, env, "GET", "/admin/campaigns", tok, ""))
	if len(camps) != 1 {
		t.Fatalf("got %d campaigns, want 1", len(camps))
	}
	if got := camps[0].(map[string]any)["total"]; got != float64(0) {
		t.Errorf("total = %v, want 0", got)
	}
}

// #470: renaming a flow to a name another flow uses is a conflict (409
// conflict since #471, as on create), not a 500.
func TestFlowUpdateNameTaken(t *testing.T) {
	env := newFlowHandlerEnv(t)
	if err := EnsureFlowsUniqueIndex(env.store.db); err != nil {
		t.Fatal(err)
	}
	token := flowAdminToken(t, env)
	flowDoReq(t, env, "POST", "/admin/mails", token, `{"slug":"m1","subject":"S","html_body":"<p>B</p>"}`).Body.Close()

	create := func(name string) string {
		y := "flow: " + name + "\ntrigger: event(signup)\nsteps:\n  - send: m1\n"
		resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(y)+`"}`)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s: status %d", name, resp.StatusCode)
		}
		return flowReadJSON(t, resp)["id"].(string)
	}
	create("alpha")
	betaID := create("beta")

	y := "flow: alpha\ntrigger: event(signup)\nsteps:\n  - send: m1\n"
	resp := flowDoReq(t, env, "PUT", "/admin/flows/"+betaID, token, `{"yaml_definition":"`+jsonEscape(y)+`"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
	if got := flowReadJSON(t, resp)["error"]; got != "conflict" {
		t.Errorf("error = %v, want conflict (#471)", got)
	}
}

// #470: PUT must validate an explicitly sent slug like POST does; an empty
// string is not "keep" but an invalid slug.
func TestMailUpdateRejectsEmptySlug(t *testing.T) {
	env := newMailHandlerEnv(t)
	token := mailAdminToken(t, env)
	m := mailReadJSON(t, mailDoReq(t, env, "POST", "/admin/mails", token,
		`{"slug":"keep-me","subject":"S","html_body":"<p>B</p>"}`))
	id := m["id"].(string)

	resp := mailDoReq(t, env, "PUT", "/admin/mails/"+id, token, `{"slug":""}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	got := mailReadJSON(t, mailDoReq(t, env, "GET", "/admin/mails/"+id, token, ""))
	if got["slug"] != "keep-me" {
		t.Errorf("slug = %v, want keep-me unchanged", got["slug"])
	}
}
