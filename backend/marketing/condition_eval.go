package marketing

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	propertyEqRe = regexp.MustCompile(`^user\.property\((\w[\w-]*)\)\s*==\s*"([^"]*)"$`)
	propertyNeRe = regexp.MustCompile(`^user\.property\((\w[\w-]*)\)\s*!=\s*"([^"]*)"$`)
	// Attribute keys are stricter than property keys: lowercase alphanumerics
	// and underscores only, 1..40 chars (matches attrKeyRe in store.go). A key
	// outside this shape simply fails to match, so ValidateCondition rejects it.
	attrEqRe          = regexp.MustCompile(`^user\.attr\(([a-z0-9_]{1,40})\)\s*==\s*"([^"]*)"$`)
	attrNeRe          = regexp.MustCompile(`^user\.attr\(([a-z0-9_]{1,40})\)\s*!=\s*"([^"]*)"$`)
	segmentCheckRe    = regexp.MustCompile(`^user\.segment\((\w[\w-]*)\)$`)
	notSegmentCheckRe = regexp.MustCompile(`^not\s+user\.segment\((\w[\w-]*)\)$`)
	openedRe          = regexp.MustCompile(`^user\.opened\((\w[\w-]*)\)$`)
	clickedRe         = regexp.MustCompile(`^user\.clicked\((\w[\w-]*)\)$`)
)

// ConditionContext provides data access for condition evaluation.
type ConditionContext struct {
	GetProperty func(key string) (string, error)
	InSegment   func(slug string) (bool, error)
	HasEvent    func(eventType, emailSlug string) (bool, error)
	// GetAttribute returns a contact attribute value, or "" for a missing key.
	// An error means the lookup failed and fails the condition.
	// Read-only: attributes have their own namespace, separate from properties.
	GetAttribute func(key string) (string, error)
}

// EvaluateCondition evaluates a condition expression against contact data.
func EvaluateCondition(expr string, ctx ConditionContext) (bool, error) {
	expr = strings.TrimSpace(expr)

	if m := propertyEqRe.FindStringSubmatch(expr); m != nil {
		val, err := ctx.GetProperty(m[1])
		if err != nil {
			return false, nil // property not found → not equal
		}
		return val == m[2], nil
	}

	if m := propertyNeRe.FindStringSubmatch(expr); m != nil {
		val, err := ctx.GetProperty(m[1])
		if err != nil {
			return true, nil // property not found → not equal → true
		}
		return val != m[2], nil
	}

	if m := attrEqRe.FindStringSubmatch(expr); m != nil {
		val, err := attrValue(ctx, m[1])
		return val == m[2], err
	}

	if m := attrNeRe.FindStringSubmatch(expr); m != nil {
		val, err := attrValue(ctx, m[1])
		return err == nil && val != m[2], err
	}

	if m := segmentCheckRe.FindStringSubmatch(expr); m != nil {
		return ctx.InSegment(m[1])
	}

	if m := notSegmentCheckRe.FindStringSubmatch(expr); m != nil {
		in, err := ctx.InSegment(m[1])
		if err != nil {
			return false, err
		}
		return !in, nil
	}

	if m := openedRe.FindStringSubmatch(expr); m != nil {
		return ctx.HasEvent("open", m[1])
	}

	if m := clickedRe.FindStringSubmatch(expr); m != nil {
		return ctx.HasEvent("click", m[1])
	}

	return false, fmt.Errorf("unsupported condition: %q", expr)
}

// attrValue reads an attribute through the context, tolerating a nil
// GetAttribute (a context built without attribute access reads every key as
// empty). A missing key reads as "" so `== ""` is true and `!= "x"` is true.
func attrValue(ctx ConditionContext, key string) (string, error) {
	if ctx.GetAttribute == nil {
		return "", nil
	}
	return ctx.GetAttribute(key)
}

// ValidateCondition checks whether a condition expression has valid syntax.
func ValidateCondition(expr string) error {
	expr = strings.TrimSpace(expr)
	if propertyEqRe.MatchString(expr) ||
		propertyNeRe.MatchString(expr) ||
		attrEqRe.MatchString(expr) ||
		attrNeRe.MatchString(expr) ||
		segmentCheckRe.MatchString(expr) ||
		notSegmentCheckRe.MatchString(expr) ||
		openedRe.MatchString(expr) ||
		clickedRe.MatchString(expr) {
		return nil
	}
	return fmt.Errorf("unsupported condition syntax: %q", expr)
}
