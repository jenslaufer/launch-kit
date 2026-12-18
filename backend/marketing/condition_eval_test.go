package marketing

import (
	"fmt"
	"strings"
	"testing"
)

func TestEvaluateConditionPropertyEquality(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) {
			if key == "plan" {
				return "free", nil
			}
			return "", fmt.Errorf("not found")
		},
		InSegment: func(slug string) (bool, error) { return false, nil },
	}

	result, err := EvaluateCondition(`user.property(plan) == "free"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for plan == free")
	}

	result, err = EvaluateCondition(`user.property(plan) == "pro"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for plan == pro")
	}
}

func TestEvaluateConditionPropertyInequality(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) {
			if key == "plan" {
				return "free", nil
			}
			return "", fmt.Errorf("not found")
		},
		InSegment: func(slug string) (bool, error) { return false, nil },
	}

	result, err := EvaluateCondition(`user.property(plan) != "pro"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for plan != pro")
	}

	result, err = EvaluateCondition(`user.property(plan) != "free"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for plan != free")
	}
}

func TestEvaluateConditionPropertyNotFound(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment:   func(slug string) (bool, error) { return false, nil },
	}

	// Equality with missing property → false
	result, err := EvaluateCondition(`user.property(plan) == "free"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for missing property equality")
	}

	// Inequality with missing property → true
	result, err = EvaluateCondition(`user.property(plan) != "free"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for missing property inequality")
	}
}

func TestEvaluateConditionSegment(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment: func(slug string) (bool, error) {
			return slug == "vip", nil
		},
	}

	result, err := EvaluateCondition(`user.segment(vip)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for segment(vip)")
	}

	result, err = EvaluateCondition(`user.segment(free)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for segment(free)")
	}
}

func TestEvaluateConditionNotSegment(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment: func(slug string) (bool, error) {
			return slug == "vip", nil
		},
	}

	result, err := EvaluateCondition(`not user.segment(vip)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for not segment(vip)")
	}

	result, err = EvaluateCondition(`not user.segment(free)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for not segment(free)")
	}
}

func TestEvaluateConditionInvalidSyntax(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", nil },
		InSegment:   func(slug string) (bool, error) { return false, nil },
	}

	invalids := []string{
		`user.property(plan) == "free" AND user.segment(vip)`,
		`random expression`,
		`user.property(plan) > "free"`,
		``,
	}
	for _, expr := range invalids {
		_, err := EvaluateCondition(expr, ctx)
		if err == nil {
			t.Errorf("expected error for %q", expr)
		}
	}
}

func TestValidateCondition(t *testing.T) {
	valid := []string{
		`user.property(plan) == "free"`,
		`user.property(plan) != "pro"`,
		`user.segment(vip)`,
		`not user.segment(free)`,
		`user.opened(welcome-email)`,
		`user.clicked(promo-email)`,
	}
	for _, expr := range valid {
		if err := ValidateCondition(expr); err != nil {
			t.Errorf("ValidateCondition(%q) = %v, want nil", expr, err)
		}
	}

	invalid := []string{
		`invalid syntax`,
		`user.property(plan) > 5`,
		`user.property(plan) == "a" AND user.segment(b)`,
	}
	for _, expr := range invalid {
		if err := ValidateCondition(expr); err == nil {
			t.Errorf("ValidateCondition(%q) = nil, want error", expr)
		}
	}
}

func TestEvaluateConditionAttribute(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment:   func(slug string) (bool, error) { return false, nil },
		GetAttribute: func(key string) (string, error) {
			if key == "risk_level" {
				return "Hohes Risiko", nil
			}
			return "", nil
		},
	}

	tests := []struct {
		name string
		expr string
		want bool
	}{
		{"eq match", `user.attr(risk_level) == "Hohes Risiko"`, true},
		{"eq mismatch", `user.attr(risk_level) == "Niedrig"`, false},
		{"ne match", `user.attr(risk_level) != "Niedrig"`, true},
		{"ne mismatch", `user.attr(risk_level) != "Hohes Risiko"`, false},
		{"missing key eq empty", `user.attr(fit_class) == ""`, true},
		{"missing key ne nonempty", `user.attr(fit_class) != "x"`, true},
		{"missing key eq nonempty", `user.attr(fit_class) == "x"`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluateCondition(tc.expr, ctx)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("EvaluateCondition(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

// TestEvaluateConditionAttributePropertyIsolation proves a contact PROPERTY
// named risk_level never satisfies user.attr(risk_level): attribute reads go
// through GetAttribute, property reads through GetProperty, and the two
// namespaces are kept separate.
func TestEvaluateConditionAttributePropertyIsolation(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) {
			if key == "risk_level" {
				return "high", nil // a PROPERTY named risk_level
			}
			return "", fmt.Errorf("not found")
		},
		InSegment:    func(slug string) (bool, error) { return false, nil },
		GetAttribute: func(key string) (string, error) { return "", nil }, // no attributes set
	}

	// The property lookup still works.
	got, err := EvaluateCondition(`user.property(risk_level) == "high"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Error("expected property(risk_level) == high to be true")
	}

	// The attribute of the same name is empty and must not borrow the property.
	got, err = EvaluateCondition(`user.attr(risk_level) == "high"`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got {
		t.Error("attr(risk_level) must not read the property named risk_level")
	}
}

func TestValidateConditionAttribute(t *testing.T) {
	valid := []string{
		`user.attr(risk_level) == "high"`,
		`user.attr(fit_class) != "a"`,
		`user.attr(score) == ""`,
		`user.attr(a) == "x"`,
	}
	for _, expr := range valid {
		if err := ValidateCondition(expr); err != nil {
			t.Errorf("ValidateCondition(%q) = %v, want nil", expr, err)
		}
	}

	invalid := []string{
		`user.attr(Bad-Key) == "x"`, // uppercase + hyphen
		`user.attr(UPPER) == "x"`,   // uppercase
		`user.attr() == "x"`,        // empty key
		`user.attr(with space) == "x"`,
		`user.attr(risk_level) > "x"`, // unsupported operator
	}
	for _, expr := range invalid {
		if err := ValidateCondition(expr); err == nil {
			t.Errorf("ValidateCondition(%q) = nil, want error", expr)
		}
	}
}

func nopCtx() ConditionContext {
	return ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment:   func(slug string) (bool, error) { return false, nil },
		HasEvent:    func(eventType, emailSlug string) (bool, error) { return false, nil },
	}
}

func TestEvaluateConditionOpened(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment:   func(slug string) (bool, error) { return false, nil },
		HasEvent: func(eventType, emailSlug string) (bool, error) {
			return eventType == "open" && emailSlug == "welcome-email", nil
		},
	}

	result, err := EvaluateCondition(`user.opened(welcome-email)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for user.opened(welcome-email)")
	}

	result, err = EvaluateCondition(`user.opened(other-email)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for user.opened(other-email)")
	}
}

func TestEvaluateConditionClicked(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) { return "", fmt.Errorf("not found") },
		InSegment:   func(slug string) (bool, error) { return false, nil },
		HasEvent: func(eventType, emailSlug string) (bool, error) {
			return eventType == "click" && emailSlug == "promo-email", nil
		},
	}

	result, err := EvaluateCondition(`user.clicked(promo-email)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result {
		t.Error("expected true for user.clicked(promo-email)")
	}

	result, err = EvaluateCondition(`user.clicked(other-email)`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result {
		t.Error("expected false for user.clicked(other-email)")
	}
}

func TestEvaluateConditionWhitespaceOnly(t *testing.T) {
	_, err := EvaluateCondition("   \t\n  ", nopCtx())
	if err == nil {
		t.Error("expected error for whitespace-only expression")
	}
}

func TestEvaluateConditionUnterminatedStringLiteral(t *testing.T) {
	_, err := EvaluateCondition(`user.property(name) == "foo`, nopCtx())
	if err == nil {
		t.Error("expected error for unterminated string literal")
	}
}

func TestEvaluateConditionUnbalancedParens(t *testing.T) {
	_, err := EvaluateCondition(`(user.property(plan) == "free"`, nopCtx())
	if err == nil {
		t.Error("expected error for unbalanced parens")
	}
}

func TestEvaluateConditionUnknownFunction(t *testing.T) {
	_, err := EvaluateCondition(`user.age() > 5`, nopCtx())
	if err == nil {
		t.Error("expected error for unknown function syntax")
	}
}

func TestEvaluateConditionVeryLongInput(t *testing.T) {
	// 10k characters of nested-looking junk — must not panic or hang.
	expr := strings.Repeat(`user.property(plan) == "free" AND `, 300)
	_, err := EvaluateCondition(expr, nopCtx())
	if err == nil {
		t.Error("expected error for unsupported long expression")
	}
}

func TestEvaluateConditionUnicodeStringValue(t *testing.T) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) {
			if key == "lang" {
				return "日本語", nil
			}
			return "", fmt.Errorf("not found")
		},
		InSegment: func(slug string) (bool, error) { return false, nil },
	}
	result, err := EvaluateCondition(`user.property(lang) == "日本語"`, ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result {
		t.Error("expected true for unicode property match")
	}
}

func TestEvaluateConditionNullByte(t *testing.T) {
	// Null bytes in arbitrary positions must not cause a panic.
	inputs := []string{
		"\x00",
		"user.property(plan) == \"\x00\"",
		"\x00user.property(plan) == \"free\"",
	}
	for _, expr := range inputs {
		// Just verify it does not panic; result/error values are not specified.
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic for input %q: %v", expr, r)
				}
			}()
			EvaluateCondition(expr, nopCtx()) //nolint:errcheck
		}()
	}
}
