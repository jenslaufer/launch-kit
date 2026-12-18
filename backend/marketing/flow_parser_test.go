package marketing

import (
	"strings"
	"testing"
)

func TestParseFlowValid(t *testing.T) {
	yaml := `
flow: welcome
trigger: segment.added(newsletter)
steps:
  - send: welcome-email
  - wait: 3d
  - send: followup-email
  - wait: 7d
  - send: final-email
  - stop
`
	f, err := ParseFlow(yaml)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "welcome" {
		t.Errorf("name = %q, want welcome", f.Name)
	}
	if f.Trigger.Type != "segment_added" {
		t.Errorf("trigger type = %q, want segment_added", f.Trigger.Type)
	}
	if f.Trigger.Param != "newsletter" {
		t.Errorf("trigger param = %q, want newsletter", f.Trigger.Param)
	}
	if len(f.Steps) != 6 {
		t.Fatalf("steps = %d, want 6", len(f.Steps))
	}
	if f.Steps[0].Type != "send" || f.Steps[0].Value != "welcome-email" {
		t.Errorf("step 0 = %+v", f.Steps[0])
	}
	if f.Steps[1].Type != "wait" || f.Steps[1].Value != "3d" {
		t.Errorf("step 1 = %+v", f.Steps[1])
	}
	if f.Steps[5].Type != "stop" {
		t.Errorf("step 5 type = %q, want stop", f.Steps[5].Type)
	}
}

func TestParseFlowEventTriggers(t *testing.T) {
	tests := []struct {
		trigger   string
		wantType  string
		wantParam string
	}{
		{"event(signup)", "signup", "signup"},
		{"event(purchase)", "purchase", "purchase"},
		{"event(win_back)", "win_back", "win_back"},
		{"event(custom_thing)", "custom", "custom_thing"},
		{"segment.added(vip)", "segment_added", "vip"},
	}

	for _, tt := range tests {
		yaml := "flow: test\ntrigger: " + tt.trigger + "\nsteps:\n  - stop\n"
		f, err := ParseFlow(yaml)
		if err != nil {
			t.Errorf("trigger %q: %v", tt.trigger, err)
			continue
		}
		if f.Trigger.Type != tt.wantType {
			t.Errorf("trigger %q: type = %q, want %q", tt.trigger, f.Trigger.Type, tt.wantType)
		}
		if f.Trigger.Param != tt.wantParam {
			t.Errorf("trigger %q: param = %q, want %q", tt.trigger, f.Trigger.Param, tt.wantParam)
		}
	}
}

func TestParseFlowInvalidYAML(t *testing.T) {
	_, err := ParseFlow("not: valid: yaml: [[")
	if err == nil {
		t.Error("expected error for invalid YAML")
	}
}

func TestParseFlowMissingFields(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{"missing flow name", "trigger: event(signup)\nsteps:\n  - stop\n"},
		{"missing trigger", "flow: test\nsteps:\n  - stop\n"},
		{"missing steps", "flow: test\ntrigger: event(signup)\n"},
	}
	for _, tt := range tests {
		_, err := ParseFlow(tt.yaml)
		if err == nil {
			t.Errorf("%s: expected error", tt.name)
		}
	}
}

func TestParseFlowInvalidTrigger(t *testing.T) {
	yaml := "flow: test\ntrigger: invalid_trigger\nsteps:\n  - stop\n"
	_, err := ParseFlow(yaml)
	if err == nil {
		t.Error("expected error for invalid trigger")
	}
}

func TestParseFlowAllStepTypes(t *testing.T) {
	yaml := `
flow: full
trigger: event(signup)
steps:
  - send: campaign-a
  - wait: 2h
  - move_to: active
  - stop
`
	f, err := ParseFlow(yaml)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 4 {
		t.Fatalf("steps = %d, want 4", len(f.Steps))
	}
	if f.Steps[0].Type != "send" {
		t.Errorf("step 0 type = %q", f.Steps[0].Type)
	}
	if f.Steps[1].Type != "wait" {
		t.Errorf("step 1 type = %q", f.Steps[1].Type)
	}
	if f.Steps[2].Type != "move_to" || f.Steps[2].Value != "active" {
		t.Errorf("step 2 = %+v", f.Steps[2])
	}
	if f.Steps[3].Type != "stop" {
		t.Errorf("step 3 type = %q", f.Steps[3].Type)
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		input string
		want  int64
	}{
		{"30m", 1800},
		{"2h", 7200},
		{"1d", 86400},
		{"3d", 259200},
		{"7d", 604800},
		{"14d", 1209600},
		{"30d", 2592000},
	}
	for _, tt := range tests {
		got, err := ParseDuration(tt.input)
		if err != nil {
			t.Errorf("ParseDuration(%q): %v", tt.input, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseDuration(%q) = %d, want %d", tt.input, got, tt.want)
		}
	}
}

func TestParseDurationInvalid(t *testing.T) {
	invalids := []string{"", "abc", "3w", "d", "-1d", "0"}
	for _, s := range invalids {
		_, err := ParseDuration(s)
		if err == nil {
			t.Errorf("ParseDuration(%q): expected error", s)
		}
	}
}

func TestParseFlowInvalidWaitDuration(t *testing.T) {
	yaml := "flow: test\ntrigger: event(signup)\nsteps:\n  - wait: 3w\n"
	_, err := ParseFlow(yaml)
	if err == nil {
		t.Error("expected error for invalid wait duration")
	}
}

func TestParseFlowUnknownStepType(t *testing.T) {
	yaml := "flow: test\ntrigger: event(signup)\nsteps:\n  - unknown: value\n"
	_, err := ParseFlow(yaml)
	if err == nil {
		t.Error("expected error for unknown step type")
	}
}

func TestParseFlowMoveStep(t *testing.T) {
	y := `
flow: onboard
trigger: segment.added(trial)
steps:
  - send: welcome-email
  - move: segment.active-readers
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(f.Steps))
	}
	s := f.Steps[1]
	if s.Type != "move" || s.Value != "active-readers" {
		t.Errorf("step 1 = %+v, want {Type:move Value:active-readers}", s)
	}
}

func TestParseFlowAddStep(t *testing.T) {
	y := `
flow: tag
trigger: event(purchase)
steps:
  - add: segment.buyers
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	s := f.Steps[0]
	if s.Type != "add" || s.Value != "buyers" {
		t.Errorf("step 0 = %+v, want {Type:add Value:buyers}", s)
	}
}

func TestParseFlowRemoveStep(t *testing.T) {
	y := `
flow: cleanup
trigger: event(signup)
steps:
  - remove: segment.prospects
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	s := f.Steps[0]
	if s.Type != "remove" || s.Value != "prospects" {
		t.Errorf("step 0 = %+v, want {Type:remove Value:prospects}", s)
	}
}

func TestParseFlowSegmentStepMissingPrefix(t *testing.T) {
	// move/add/remove require segment. prefix
	tests := []string{
		"flow: t\ntrigger: event(signup)\nsteps:\n  - move: active\n",
		"flow: t\ntrigger: event(signup)\nsteps:\n  - add: buyers\n",
		"flow: t\ntrigger: event(signup)\nsteps:\n  - remove: prospects\n",
	}
	for _, y := range tests {
		_, err := ParseFlow(y)
		if err == nil {
			t.Errorf("expected error for missing segment. prefix in: %s", y)
		}
	}
}

func TestParseFlowSegmentStepEmptySlug(t *testing.T) {
	y := "flow: t\ntrigger: event(signup)\nsteps:\n  - move: segment.\n"
	_, err := ParseFlow(y)
	if err == nil {
		t.Error("expected error for empty segment slug")
	}
}

func TestParseFlowIfThenElse(t *testing.T) {
	y := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free"'
    then:
      - send: upgrade-nudge
    else:
      - send: pro-tips
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	// Flattened: if, send(upgrade-nudge), jump, send(pro-tips), stop
	if len(f.Steps) != 5 {
		t.Fatalf("steps = %d, want 5", len(f.Steps))
	}
	if f.Steps[0].Type != "if" || f.Steps[0].Condition != `user.property(plan) == "free"` {
		t.Errorf("step 0 = %+v", f.Steps[0])
	}
	if f.Steps[0].Value != "1" {
		t.Errorf("step 0 value = %q, want 1 (then count)", f.Steps[0].Value)
	}
	if f.Steps[1].Type != "send" || f.Steps[1].Value != "upgrade-nudge" {
		t.Errorf("step 1 = %+v", f.Steps[1])
	}
	if f.Steps[2].Type != "jump" || f.Steps[2].Value != "1" {
		t.Errorf("step 2 = %+v", f.Steps[2])
	}
	if f.Steps[3].Type != "send" || f.Steps[3].Value != "pro-tips" {
		t.Errorf("step 3 = %+v", f.Steps[3])
	}
	if f.Steps[4].Type != "stop" {
		t.Errorf("step 4 = %+v", f.Steps[4])
	}
}

func TestParseFlowIfThenOnly(t *testing.T) {
	y := `
flow: conditional
trigger: event(signup)
steps:
  - if: 'user.segment(vip)'
    then:
      - send: vip-email
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	// Flattened: if, send(vip-email), jump(0), stop
	if len(f.Steps) != 4 {
		t.Fatalf("steps = %d, want 4", len(f.Steps))
	}
	if f.Steps[0].Type != "if" {
		t.Errorf("step 0 type = %q", f.Steps[0].Type)
	}
	if f.Steps[2].Type != "jump" || f.Steps[2].Value != "0" {
		t.Errorf("step 2 = %+v, want jump with value 0", f.Steps[2])
	}
}

func TestParseFlowNestedIfRejected(t *testing.T) {
	y := `
flow: nested
trigger: event(signup)
steps:
  - if: 'user.segment(vip)'
    then:
      - if: 'user.property(plan) == "pro"'
        then:
          - send: nested-email
`
	_, err := ParseFlow(y)
	if err == nil {
		t.Error("expected error for nested if block")
	}
}

func TestParseFlowInvalidCondition(t *testing.T) {
	y := `
flow: bad
trigger: event(signup)
steps:
  - if: 'user.property(plan) == "free" AND user.segment(vip)'
    then:
      - send: email
`
	_, err := ParseFlow(y)
	if err == nil {
		t.Error("expected error for invalid condition syntax")
	}
}

func TestParseFlowSendSlugValidation(t *testing.T) {
	valid := []string{"welcome-email", "a", "abc-123", "my-long-slug-42"}
	for _, slug := range valid {
		y := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: " + slug + "\n  - stop\n"
		_, err := ParseFlow(y)
		if err != nil {
			t.Errorf("slug %q should be valid, got error: %v", slug, err)
		}
	}

	invalid := []string{"Invalid Subject", "UPPERCASE", "with_underscores", "-leading", "trailing-", "double--dash"}
	for _, slug := range invalid {
		y := "flow: test\ntrigger: event(signup)\nsteps:\n  - send: " + slug + "\n  - stop\n"
		_, err := ParseFlow(y)
		if err == nil {
			t.Errorf("slug %q should be rejected", slug)
		}
	}
}

func TestParseFlowSetTagStep(t *testing.T) {
	y := `
flow: tagging
trigger: event(signup)
steps:
  - set: tag.hot-lead
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(f.Steps))
	}
	if f.Steps[0].Type != "set" || f.Steps[0].Value != "tag.hot-lead" {
		t.Errorf("step 0 = %+v, want {Type:set Value:tag.hot-lead}", f.Steps[0])
	}
}

func TestParseFlowSetRemoveTagStep(t *testing.T) {
	y := `
flow: untagging
trigger: event(signup)
steps:
  - set: remove-tag.hot-lead
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Type != "set" || f.Steps[0].Value != "remove-tag.hot-lead" {
		t.Errorf("step 0 = %+v, want {Type:set Value:remove-tag.hot-lead}", f.Steps[0])
	}
}

func TestParseFlowSetPropertyStep(t *testing.T) {
	y := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: 'status = \"qualified\"'\n  - stop\n"
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Type != "set" || f.Steps[0].Value != `status = "qualified"` {
		t.Errorf("step 0 = %+v", f.Steps[0])
	}
}

func TestParseFlowSetIncrementStep(t *testing.T) {
	y := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score + 10\n  - stop\n"
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Type != "set" || f.Steps[0].Value != "lead_score + 10" {
		t.Errorf("step 0 = %+v", f.Steps[0])
	}
}

func TestParseFlowSetDecrementStep(t *testing.T) {
	y := "flow: test\ntrigger: event(signup)\nsteps:\n  - set: lead_score - 5\n  - stop\n"
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Type != "set" || f.Steps[0].Value != "lead_score - 5" {
		t.Errorf("step 0 = %+v", f.Steps[0])
	}
}

func TestParseFlowNotifyStep(t *testing.T) {
	y := `
flow: notify-test
trigger: event(purchase)
steps:
  - notify: sales-team
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Type != "notify" || f.Steps[0].Value != "sales-team" {
		t.Errorf("step 0 = %+v, want {Type:notify Value:sales-team}", f.Steps[0])
	}
}

func TestParseFlowSetInvalidExpressions(t *testing.T) {
	invalids := []string{
		"set: ",                     // empty
		"set: tag.",                 // empty tag name
		"set: remove-tag.",          // empty remove-tag name
		`set: = "value"`,           // missing property name
		"set: prop +",              // missing increment value
		"set: prop - ",             // missing decrement value
		"set: prop + abc",          // non-numeric increment
		"set: prop * 5",            // unsupported operator
	}
	for _, step := range invalids {
		y := "flow: test\ntrigger: event(signup)\nsteps:\n  - " + step + "\n"
		_, err := ParseFlow(y)
		if err == nil {
			t.Errorf("expected error for %q", step)
		}
	}
}

func TestParseFlowSetNotifyAllVariants(t *testing.T) {
	y := `
flow: full-set-notify
trigger: event(signup)
steps:
  - set: tag.vip
  - set: remove-tag.trial
  - set: 'status = "qualified"'
  - set: lead_score + 10
  - set: lead_score - 5
  - notify: sales-team
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 7 {
		t.Fatalf("steps = %d, want 7", len(f.Steps))
	}
	expected := []struct {
		typ, val string
	}{
		{"set", "tag.vip"},
		{"set", "remove-tag.trial"},
		{"set", `status = "qualified"`},
		{"set", "lead_score + 10"},
		{"set", "lead_score - 5"},
		{"notify", "sales-team"},
		{"stop", ""},
	}
	for i, exp := range expected {
		if f.Steps[i].Type != exp.typ || f.Steps[i].Value != exp.val {
			t.Errorf("step %d = {Type:%s Value:%s}, want {Type:%s Value:%s}",
				i, f.Steps[i].Type, f.Steps[i].Value, exp.typ, exp.val)
		}
	}
}

func TestParseFlowGotoStep(t *testing.T) {
	y := `
flow: transfer
trigger: event(signup)
steps:
  - send: welcome-email
  - goto: journey.onboarding
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(f.Steps))
	}
	s := f.Steps[1]
	if s.Type != "goto" || s.Value != "onboarding" {
		t.Errorf("step 1 = {Type:%s Value:%s}, want {Type:goto Value:onboarding}", s.Type, s.Value)
	}
}

func TestParseFlowWebhookStep(t *testing.T) {
	y := `
flow: webhook-flow
trigger: event(purchase)
steps:
  - webhook: https://example.com/api
    method: POST
    body:
      email: "{{user.email}}"
      score: "{{user.lead_score}}"
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(f.Steps))
	}
	s := f.Steps[0]
	if s.Type != "webhook" {
		t.Errorf("type = %q, want webhook", s.Type)
	}
	if s.Value != "https://example.com/api" {
		t.Errorf("value = %q, want https://example.com/api", s.Value)
	}
	if s.WebhookMethod != "POST" {
		t.Errorf("method = %q, want POST", s.WebhookMethod)
	}
	if len(s.WebhookBody) != 2 {
		t.Fatalf("body keys = %d, want 2", len(s.WebhookBody))
	}
	if s.WebhookBody["email"] != "{{user.email}}" {
		t.Errorf("body.email = %q", s.WebhookBody["email"])
	}
	if s.WebhookBody["score"] != "{{user.lead_score}}" {
		t.Errorf("body.score = %q", s.WebhookBody["score"])
	}
}

func TestParseWebhookStep_RejectsNestedMapping(t *testing.T) {
	y := `
flow: webhook-flow
trigger: event(signup)
steps:
  - webhook: https://example.com/api
    method: POST
    body:
      user:
        email: "x"
  - stop
`
	_, err := ParseFlow(y)
	if err == nil {
		t.Fatal("expected error for nested mapping body value, got nil")
	}
	if !strings.Contains(err.Error(), "webhook body values must be scalar") {
		t.Errorf("error = %q, want to contain \"webhook body values must be scalar\"", err.Error())
	}
}

func TestParseWebhookStep_RejectsSequence(t *testing.T) {
	y := `
flow: webhook-flow
trigger: event(signup)
steps:
  - webhook: https://example.com/api
    method: POST
    body:
      tags:
        - a
        - b
  - stop
`
	_, err := ParseFlow(y)
	if err == nil {
		t.Fatal("expected error for sequence body value, got nil")
	}
	if !strings.Contains(err.Error(), "webhook body values must be scalar") {
		t.Errorf("error = %q, want to contain \"webhook body values must be scalar\"", err.Error())
	}
}

func TestParseWebhookStep_AcceptsScalar(t *testing.T) {
	y := `
flow: webhook-flow
trigger: event(signup)
steps:
  - webhook: https://example.com/api
    method: POST
    body:
      email: "x@y.z"
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.Steps[0].WebhookBody["email"] != "x@y.z" {
		t.Errorf("body.email = %q, want \"x@y.z\"", f.Steps[0].WebhookBody["email"])
	}
}

func TestParseFlowWebhookDefaultMethod(t *testing.T) {
	y := `
flow: webhook-flow
trigger: event(signup)
steps:
  - webhook: https://example.com/hook
    body:
      key: "value"
  - stop
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].WebhookMethod != "POST" {
		t.Errorf("default method = %q, want POST", f.Steps[0].WebhookMethod)
	}
}

func TestParseFlowGotoAndWebhookInFullFlow(t *testing.T) {
	y := `
flow: full
trigger: event(signup)
steps:
  - send: welcome-email
  - wait: 1d
  - webhook: https://example.com/api
    method: POST
    body:
      email: "{{user.email}}"
  - goto: journey.onboarding
`
	f, err := ParseFlow(y)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Steps) != 4 {
		t.Fatalf("steps = %d, want 4", len(f.Steps))
	}
	if f.Steps[0].Type != "send" {
		t.Errorf("step 0 type = %q", f.Steps[0].Type)
	}
	if f.Steps[1].Type != "wait" {
		t.Errorf("step 1 type = %q", f.Steps[1].Type)
	}
	if f.Steps[2].Type != "webhook" {
		t.Errorf("step 2 type = %q", f.Steps[2].Type)
	}
	if f.Steps[3].Type != "goto" || f.Steps[3].Value != "onboarding" {
		t.Errorf("step 3 = %+v", f.Steps[3])
	}
}

func TestNotifyStep_TeamNameValidation(t *testing.T) {
	wrap := func(team string) string {
		return "flow: f\ntrigger: event(e)\nsteps:\n  - notify: " + team + "\n  - stop\n"
	}
	tests := []struct {
		name    string
		team    string
		wantErr bool
	}{
		{"valid slug", "launches", false},
		{"valid hyphenated", "team-a", false},
		{"single char", "a", false},
		{"uppercase", "Team", true},
		{"path traversal", "../../etc", true},
		{"sql injection", "a; DROP TABLE users", true},
		{"too long", strings.Repeat("a", 65), true},
		{"control char", "\x00badcontrol", true},
		{"empty", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseFlow(wrap(tc.team))
			if tc.wantErr && err == nil {
				t.Errorf("team=%q: expected error, got nil", tc.team)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("team=%q: unexpected error: %v", tc.team, err)
			}
		})
	}
}
