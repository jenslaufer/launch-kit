package marketing

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jenslaufer/launch-kit/urlguard"
	"gopkg.in/yaml.v3"
)

// Flow represents a parsed MailFlow definition.
type Flow struct {
	Name    string     `json:"name" yaml:"flow"`
	Trigger Trigger    `json:"trigger" yaml:"-"`
	Steps   []FlowStep `json:"steps" yaml:"-"`
}

// Trigger defines how contacts enter a flow.
type Trigger struct {
	Type  string `json:"type"`  // segment_added, signup, purchase, win_back, custom
	Param string `json:"param"` // segment name or event name
}

// FlowStep is a single step in a flow.
type FlowStep struct {
	Type          string            `json:"type"`                    // send, wait, stop, move_to, move, add, remove, if, jump, goto, webhook
	Value         string            `json:"value,omitempty"`         // campaign name, duration, segment slug, jump offset, journey slug, webhook URL
	Condition     string            `json:"condition,omitempty"`     // raw condition expression for if steps
	ThenSteps     []FlowStep        `json:"then_steps,omitempty"`
	ElseSteps     []FlowStep        `json:"else_steps,omitempty"`
	WebhookMethod string            `json:"webhook_method,omitempty"` // HTTP method for webhook steps
	WebhookBody   map[string]string `json:"webhook_body,omitempty"`   // template body for webhook steps
}

// rawFlow is the YAML structure for parsing.
type rawFlow struct {
	Flow    string     `yaml:"flow"`
	Trigger string     `yaml:"trigger"`
	Steps   []yaml.Node `yaml:"steps"`
}

var (
	segmentAddedRe = regexp.MustCompile(`^segment\.added\((\w[\w-]*)\)$`)
	eventRe        = regexp.MustCompile(`^event\((\w[\w-]*)\)$`)
	durationRe     = regexp.MustCompile(`^(\d+)(m|h|d)$`)
	mailSlugRe     = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	setTagRe       = regexp.MustCompile(`^tag\.(\w[\w-]*)$`)
	setRemoveTagRe = regexp.MustCompile(`^remove-tag\.(\w[\w-]*)$`)
	setPropRe      = regexp.MustCompile(`^(\w[\w-]*)\s*=\s*"([^"]*)"$`)
	setIncrRe      = regexp.MustCompile(`^(\w[\w-]*)\s*\+\s*(\d+)$`)
	setDecrRe      = regexp.MustCompile(`^(\w[\w-]*)\s*-\s*(\d+)$`)
	gotoJourneyRe  = regexp.MustCompile(`^journey\.([a-z0-9]+(-[a-z0-9]+)*)$`)
)

// ParseFlow parses a YAML flow definition.
func ParseFlow(yamlStr string) (*Flow, error) {
	var raw rawFlow
	if err := yaml.Unmarshal([]byte(yamlStr), &raw); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}

	if raw.Flow == "" {
		return nil, fmt.Errorf("missing 'flow' name")
	}
	if raw.Trigger == "" {
		return nil, fmt.Errorf("missing 'trigger'")
	}
	if len(raw.Steps) == 0 {
		return nil, fmt.Errorf("missing 'steps'")
	}

	trigger, err := parseTrigger(raw.Trigger)
	if err != nil {
		return nil, err
	}

	steps, err := parseSteps(raw.Steps, false)
	if err != nil {
		return nil, err
	}

	// Flatten if/then/else blocks into linear step sequence.
	flat := flattenSteps(steps)

	return &Flow{
		Name:    raw.Flow,
		Trigger: *trigger,
		Steps:   flat,
	}, nil
}

func parseTrigger(s string) (*Trigger, error) {
	if m := segmentAddedRe.FindStringSubmatch(s); m != nil {
		return &Trigger{Type: "segment_added", Param: m[1]}, nil
	}
	if m := eventRe.FindStringSubmatch(s); m != nil {
		name := m[1]
		switch name {
		case "signup":
			return &Trigger{Type: "signup", Param: name}, nil
		case "purchase":
			return &Trigger{Type: "purchase", Param: name}, nil
		case "win_back":
			return &Trigger{Type: "win_back", Param: name}, nil
		default:
			return &Trigger{Type: "custom", Param: name}, nil
		}
	}
	return nil, fmt.Errorf("invalid trigger: %q", s)
}

func parseSteps(nodes []yaml.Node, insideIf bool) ([]FlowStep, error) {
	var steps []FlowStep
	for i, node := range nodes {
		step, err := parseStep(&node, insideIf)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		steps = append(steps, *step)
	}
	return steps, nil
}

func parseStep(node *yaml.Node, insideIf bool) (*FlowStep, error) {
	// "stop" is a scalar string
	if node.Kind == yaml.ScalarNode {
		if node.Value == "stop" {
			return &FlowStep{Type: "stop"}, nil
		}
		return nil, fmt.Errorf("unknown step: %q", node.Value)
	}

	// mapping node: {send: ..., wait: ..., move_to: ..., if: ...}
	if node.Kind == yaml.MappingNode {
		if len(node.Content) < 2 {
			return nil, fmt.Errorf("empty step mapping")
		}
		key := node.Content[0].Value

		// Handle if/then/else blocks
		if key == "if" {
			return parseIfStep(node, insideIf)
		}

		val := node.Content[1].Value

		switch key {
		case "send":
			if val == "" || !mailSlugRe.MatchString(val) {
				return nil, fmt.Errorf("send step requires a mail slug (lowercase-kebab), got %q", val)
			}
			return &FlowStep{Type: "send", Value: val}, nil
		case "wait":
			if _, err := ParseDuration(val); err != nil {
				return nil, fmt.Errorf("invalid wait duration: %w", err)
			}
			return &FlowStep{Type: "wait", Value: val}, nil
		case "move_to":
			if val == "" {
				return nil, fmt.Errorf("move_to step requires a segment name")
			}
			return &FlowStep{Type: "move_to", Value: val}, nil
		case "move", "add", "remove":
			slug, err := parseSegmentRef(val)
			if err != nil {
				return nil, fmt.Errorf("%s step: %w", key, err)
			}
			return &FlowStep{Type: key, Value: slug}, nil
		case "set":
			if err := validateSetExpr(val); err != nil {
				return nil, fmt.Errorf("set step: %w", err)
			}
			return &FlowStep{Type: "set", Value: val}, nil
		case "notify":
			if val == "" {
				return nil, fmt.Errorf("notify step requires a team name")
			}
			if len(val) > 64 || !mailSlugRe.MatchString(val) {
				return nil, fmt.Errorf("notify step team name must be a lowercase slug ([a-z0-9-]+, max 64 chars)")
			}
			return &FlowStep{Type: "notify", Value: val}, nil
		case "goto":
			m := gotoJourneyRe.FindStringSubmatch(val)
			if m == nil {
				return nil, fmt.Errorf("goto step requires journey.{slug} format, got %q", val)
			}
			return &FlowStep{Type: "goto", Value: m[1]}, nil
		case "webhook":
			return parseWebhookStep(node)
		default:
			return nil, fmt.Errorf("unknown step type: %q", key)
		}
	}

	return nil, fmt.Errorf("invalid step node kind: %d", node.Kind)
}

// parseIfStep parses an if/then/else mapping node.
func parseIfStep(node *yaml.Node, insideIf bool) (*FlowStep, error) {
	if insideIf {
		return nil, fmt.Errorf("nested if blocks are not allowed")
	}

	// Extract keys from the mapping: if, then, else
	var condition string
	var thenNodes, elseNodes []yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i].Value
		v := node.Content[i+1]
		switch k {
		case "if":
			condition = v.Value
		case "then":
			if v.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("'then' must be a sequence of steps")
			}
			thenNodes = nil
			for _, child := range v.Content {
				thenNodes = append(thenNodes, *child)
			}
		case "else":
			if v.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("'else' must be a sequence of steps")
			}
			for _, child := range v.Content {
				elseNodes = append(elseNodes, *child)
			}
		default:
			return nil, fmt.Errorf("unknown key in if block: %q", k)
		}
	}

	if condition == "" {
		return nil, fmt.Errorf("if step requires a condition")
	}
	if err := ValidateCondition(condition); err != nil {
		return nil, err
	}
	if len(thenNodes) == 0 {
		return nil, fmt.Errorf("if step requires a 'then' block")
	}

	thenSteps, err := parseSteps(thenNodes, true)
	if err != nil {
		return nil, fmt.Errorf("then block: %w", err)
	}

	var elseSteps []FlowStep
	if len(elseNodes) > 0 {
		elseSteps, err = parseSteps(elseNodes, true)
		if err != nil {
			return nil, fmt.Errorf("else block: %w", err)
		}
	}

	return &FlowStep{
		Type:      "if",
		Condition: condition,
		ThenSteps: thenSteps,
		ElseSteps: elseSteps,
	}, nil
}

// flattenSteps converts nested if/then/else into a linear step sequence.
//
// Layout for an if block:
//
//	[if_eval] Condition=cond, Value=len(thenSteps)  → if false, skip forward
//	[then steps...]
//	[jump]    Value=len(elseSteps)                  → skip else block
//	[else steps...]
//
// Executor logic:
//   - if_eval true  → step++ (first then step)
//   - if_eval false → step += len(then) + 2 (first else step, or past jump if no else)
//   - jump          → step += int(Value) + 1
func flattenSteps(steps []FlowStep) []FlowStep {
	var flat []FlowStep
	for _, s := range steps {
		if s.Type != "if" {
			flat = append(flat, s)
			continue
		}
		flat = append(flat, FlowStep{
			Type:      "if",
			Condition: s.Condition,
			Value:     strconv.Itoa(len(s.ThenSteps)),
		})
		flat = append(flat, s.ThenSteps...)
		flat = append(flat, FlowStep{
			Type:  "jump",
			Value: strconv.Itoa(len(s.ElseSteps)),
		})
		flat = append(flat, s.ElseSteps...)
	}
	return flat
}

// validateSetExpr checks that a set expression has valid syntax.
func validateSetExpr(expr string) error {
	if expr == "" {
		return fmt.Errorf("empty set expression")
	}
	if setTagRe.MatchString(expr) ||
		setRemoveTagRe.MatchString(expr) ||
		setPropRe.MatchString(expr) ||
		setIncrRe.MatchString(expr) ||
		setDecrRe.MatchString(expr) {
		return nil
	}
	return fmt.Errorf("invalid set expression: %q", expr)
}

// parseSegmentRef extracts the segment slug from "segment.{slug}".
func parseSegmentRef(val string) (string, error) {
	if !strings.HasPrefix(val, "segment.") {
		return "", fmt.Errorf("requires segment.{slug} format, got %q", val)
	}
	slug := strings.TrimPrefix(val, "segment.")
	if slug == "" {
		return "", fmt.Errorf("empty segment slug in %q", val)
	}
	return slug, nil
}

// parseWebhookStep parses a webhook mapping node with url, method, and body.
func parseWebhookStep(node *yaml.Node) (*FlowStep, error) {
	step := &FlowStep{Type: "webhook"}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i].Value
		v := node.Content[i+1]
		switch k {
		case "webhook":
			step.Value = v.Value
		case "method":
			m := strings.ToUpper(v.Value)
			if m != "POST" && m != "PUT" && m != "PATCH" {
				return nil, fmt.Errorf("webhook method must be POST, PUT, or PATCH, got %q", v.Value)
			}
			step.WebhookMethod = m
		case "body":
			if v.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("webhook body must be a mapping")
			}
			body := make(map[string]string)
			for j := 0; j+1 < len(v.Content); j += 2 {
				if v.Content[j+1].Kind != yaml.ScalarNode {
					return nil, fmt.Errorf("webhook body values must be scalar, got %v for key %q", v.Content[j+1].Kind, v.Content[j].Value)
				}
				if err := validateAttrPlaceholders(v.Content[j+1].Value); err != nil {
					return nil, err
				}
				body[v.Content[j].Value] = v.Content[j+1].Value
			}
			step.WebhookBody = body
		default:
			return nil, fmt.Errorf("unknown key in webhook step: %q", k)
		}
	}
	if step.Value == "" {
		return nil, fmt.Errorf("webhook step requires a URL")
	}
	u, err := url.Parse(step.Value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webhook URL must be a valid http(s) URL, got %q", step.Value)
	}
	if err := urlguard.Validate(step.Value); err != nil {
		return nil, fmt.Errorf("webhook URL is not allowed: %w", err)
	}
	if step.WebhookMethod == "" {
		step.WebhookMethod = "POST"
	}
	return step, nil
}

// ParseDuration parses a flow duration string (e.g. "30m", "2h", "3d").
func ParseDuration(s string) (int64, error) {
	s = strings.TrimSpace(s)
	m := durationRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid duration: %q (expected e.g. 30m, 2h, 3d)", s)
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	switch m[2] {
	case "m":
		return n * 60, nil
	case "h":
		return n * 3600, nil
	case "d":
		return n * 86400, nil
	}
	return 0, fmt.Errorf("invalid duration unit: %q", m[2])
}

// attrPlaceholderRe finds {{user.attr(...)}} placeholders in webhook bodies.
var attrPlaceholderRe = regexp.MustCompile(`\{\{\s*user\.attr\(([^)]*)\)\s*\}\}`)

// validateAttrPlaceholders rejects an attribute placeholder whose key can never
// exist, so a typo fails at flow creation instead of sending an empty field.
func validateAttrPlaceholders(v string) error {
	for _, m := range attrPlaceholderRe.FindAllStringSubmatch(v, -1) {
		if !attrKeyRe.MatchString(m[1]) {
			return fmt.Errorf("webhook body: invalid attribute key %q in %s (must match ^[a-z0-9_]{1,40}$)", m[1], m[0])
		}
	}
	return nil
}
