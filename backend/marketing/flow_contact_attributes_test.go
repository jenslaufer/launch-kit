package marketing

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestFlowExecutorConditionReadsAttribute proves an `if` step can branch on a
// contact attribute via user.attr(...). A contact with attribute
// risk_level="Hohes Risiko" and a flow guarded by
// `user.attr(risk_level) == "Hohes Risiko"` takes the then branch.
func TestFlowExecutorConditionReadsAttribute(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)

	c, err := store.CreateContactWithAttributes("alice@example.com", "Alice", "api", map[string]string{"risk_level": "Hohes Risiko"})
	if err != nil {
		t.Fatal(err)
	}
	store.CreateMail("high-risk", "high-risk", "<p>High risk!</p>", "", "", nil)
	store.CreateMail("low-risk", "low-risk", "<p>Low risk!</p>", "", "", nil)

	yamlDef := `
flow: risk-branch
trigger: event(signup)
steps:
  - if: 'user.attr(risk_level) == "Hohes Risiko"'
    then:
      - send: high-risk
    else:
      - send: low-risk
  - stop
`
	f, _ := store.CreateFlow("risk-branch", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if len(mailer.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(mailer.sent))
	}
	if mailer.sent[0].Subject != "high-risk" {
		t.Errorf("subject = %q, want high-risk (then branch)", mailer.sent[0].Subject)
	}
}

// TestFlowExecutorWebhookAttributeTemplate proves {{user.attr(key)}} in a
// webhook body renders the attribute value, asserting the real request body.
func TestFlowExecutorWebhookAttributeTemplate(t *testing.T) {
	var lastBody string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, err := store.CreateContactWithAttributes("alice@example.com", "Alice", "api", map[string]string{"score": "72"})
	if err != nil {
		t.Fatal(err)
	}

	yamlDef := fmt.Sprintf(`
flow: attr-webhook
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      score: "{{user.attr(score)}}"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("attr-webhook", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	if lastBody != `{"score":"72"}` {
		t.Errorf("body = %q, want {\"score\":\"72\"}", lastBody)
	}
}

// TestFlowExecutorWebhookMissingAttributeRendersEmpty proves a missing
// attribute key renders as the empty string, and that a property named like
// the attribute does not leak into the attr namespace.
func TestFlowExecutorWebhookMissingAttributeRendersEmpty(t *testing.T) {
	var lastBody string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		w.WriteHeader(200)
	}))
	defer ts.Close()

	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)

	c, _ := store.CreateContact("alice@example.com", "Alice", "api")
	store.SetContactProperty(c.ID, "score", "99") // a PROPERTY named score

	yamlDef := fmt.Sprintf(`
flow: attr-missing
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      score: "{{user.attr(score)}}"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("attr-missing", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)

	executor.Tick()

	var parsed map[string]string
	if err := json.Unmarshal([]byte(lastBody), &parsed); err != nil {
		t.Fatalf("webhook body %q is not JSON (did the webhook fire?): %v", lastBody, err)
	}
	if v, ok := parsed["score"]; !ok || v != "" {
		t.Errorf("attr(score) = %q, want empty (property must not leak into attr namespace)", parsed["score"])
	}
}

// TestFlowHandlerInvalidAttributeConditionRejected proves a flow whose `if`
// condition uses an invalid attribute key is rejected at create time with 400.
func TestFlowHandlerInvalidAttributeConditionRejected(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)

	yamlDef := "flow: t\ntrigger: event(signup)\nsteps:\n  - if: 'user.attr(Bad-Key) == \"x\"'\n    then:\n      - stop\n  - stop\n"
	resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid attr key condition: status %d, want 400", resp.StatusCode)
	}
}

// TestFlowExecutorConditionAttrElseBranch: `!=` on a matching attribute is
// false, so the else branch runs.
func TestFlowExecutorConditionAttrElseBranch(t *testing.T) {
	store, executor, mailer := newFlowExecutorTestEnv(t)
	c, _ := store.CreateContactWithAttributes("bob@example.com", "Bob", "api", map[string]string{"fit_class": "ready"})
	store.CreateMail("not-ready", "not-ready", "<p>x</p>", "", "", nil)
	store.CreateMail("ready", "ready", "<p>y</p>", "", "", nil)
	yamlDef := `
flow: fit-branch
trigger: event(signup)
steps:
  - if: 'user.attr(fit_class) != "ready"'
    then:
      - send: not-ready
    else:
      - send: ready
  - stop
`
	f, _ := store.CreateFlow("fit-branch", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)
	executor.Tick()
	if len(mailer.sent) != 1 || mailer.sent[0].Subject != "ready" {
		t.Fatalf("sent = %+v, want one mail from the else branch (ready)", mailer.sent)
	}
}

// TestEvaluateCondition_AttrLookupErrorPropagates: a failed attribute read is
// an error, never a silent "" that flips a != condition to true.
func TestEvaluateCondition_AttrLookupErrorPropagates(t *testing.T) {
	ctx := ConditionContext{GetAttribute: func(string) (string, error) { return "", fmt.Errorf("db down") }}
	for _, expr := range []string{`user.attr(x) == "y"`, `user.attr(x) != "y"`} {
		if _, err := EvaluateCondition(expr, ctx); err == nil {
			t.Errorf("%s: want error from failed attribute lookup", expr)
		}
	}
}

// TestFlowExecutorWebhookAttrValueStaysLiteral: an attacker-controlled value
// (public lead capture) cannot break the JSON body or expand a placeholder.
func TestFlowExecutorWebhookAttrValueStaysLiteral(t *testing.T) {
	var lastBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		w.WriteHeader(200)
	}))
	defer ts.Close()
	store, executor, _ := newFlowExecutorTestEnv(t)
	executor.SetHTTPClient(ts.Client())
	executor.SetWebhookRetryDelay(time.Millisecond)
	evil := `x", "admin": "1 \\ {{user.email}}`
	c, _ := store.CreateContactWithAttributes("eve@example.com", "Eve", "api", map[string]string{"note": evil})
	yamlDef := fmt.Sprintf(`
flow: attr-literal
trigger: event(signup)
steps:
  - webhook: %s
    method: POST
    body:
      note: "{{user.attr(note)}}"
  - stop
`, ts.URL)
	f, _ := store.CreateFlow("attr-literal", "", "signup", nil, yamlDef, "active")
	store.EnrollContact(f.ID, c.ID)
	executor.Tick()
	var parsed map[string]string
	if err := json.Unmarshal([]byte(lastBody), &parsed); err != nil {
		t.Fatalf("webhook body %q is not JSON: %v", lastBody, err)
	}
	if len(parsed) != 1 || parsed["note"] != evil {
		t.Errorf("body = %#v, want only note=%q verbatim", parsed, evil)
	}
}

// TestFlowHandlerInvalidAttributeWebhookKeyRejected: a webhook body placeholder
// with an invalid attribute key fails at create time instead of silently
// sending an empty field.
func TestFlowHandlerInvalidAttributeWebhookKeyRejected(t *testing.T) {
	env := newFlowHandlerEnv(t)
	token := flowAdminToken(t, env)
	for _, ph := range []string{"{{user.attr(Bad-Key)}}", "{{user.attr()}}"} {
		yamlDef := "flow: t\ntrigger: event(signup)\nsteps:\n  - webhook: https://example.com/hook\n    body:\n      v: \"" + ph + "\"\n  - stop\n"
		resp := flowDoReq(t, env, "POST", "/admin/flows", token, `{"yaml_definition":"`+jsonEscape(yamlDef)+`"}`)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", ph, resp.StatusCode)
		}
	}
}
