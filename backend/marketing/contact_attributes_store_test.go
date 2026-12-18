package marketing

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestCreateContactWithAttributes_Stores proves attributes are written in the
// same insert that creates the contact.
func TestCreateContactWithAttributes_Stores(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContactWithAttributes("a@example.com", "A", "lead_capture", map[string]string{"score": "42", "risk_level": "high"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attributes["score"] != "42" || got.Attributes["risk_level"] != "high" {
		t.Fatalf("attributes = %#v, want score=42 risk_level=high", got.Attributes)
	}
}

// TestCreateContactWithAttributes_RejectsInvalid: every limit violation fails
// with ErrInvalidAttributes and creates no contact.
func TestCreateContactWithAttributes_RejectsInvalid(t *testing.T) {
	tooMany := map[string]string{}
	for i := 0; i <= MaxContactAttributes; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	cases := map[string]map[string]string{
		"too many keys":  tooMany,
		"bad key chars":  {"Bad-Key": "v"},
		"key too long":   {strings.Repeat("a", 41): "v"},
		"value too long": {"score": strings.Repeat("ä", 501)},
	}
	for name, attrs := range cases {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			_, err := s.CreateContactWithAttributes("x@example.com", "X", "api", attrs)
			if !errors.Is(err, ErrInvalidAttributes) {
				t.Fatalf("err = %v, want ErrInvalidAttributes", err)
			}
			if _, err := s.GetContactByEmail("x@example.com"); err == nil {
				t.Error("contact created despite invalid attributes")
			}
		})
	}
}

// TestCreateContactWithAttributes_AcceptsLimits pins the accepted side of each
// limit: 20 keys, a 40-char key, and a 500-character (not byte) value.
func TestCreateContactWithAttributes_AcceptsLimits(t *testing.T) {
	attrs := map[string]string{strings.Repeat("k", 40): strings.Repeat("ä", 500)}
	for i := 1; i < MaxContactAttributes; i++ {
		attrs[fmt.Sprintf("k%d", i)] = "v"
	}
	s := newTestStore(t)
	c, err := s.CreateContactWithAttributes("max@example.com", "M", "api", attrs)
	if err != nil {
		t.Fatalf("limits must be accepted: %v", err)
	}
	got, _ := s.GetContactByID(c.ID)
	if len(got.Attributes) != MaxContactAttributes {
		t.Errorf("stored %d keys, want %d", len(got.Attributes), MaxContactAttributes)
	}
}

// TestContactAttributes_DefaultEmptyObject ensures a contact with no attributes
// exposes a non-nil empty map so the API renders `{}` rather than `null`.
func TestContactAttributes_DefaultEmptyObject(t *testing.T) {
	s := newTestStore(t)
	c, _ := s.CreateContact("b@example.com", "B", "lead_capture")
	got, err := s.GetContactByID(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attributes == nil {
		t.Fatal("Attributes must be non-nil so it renders as {}")
	}
	if len(got.Attributes) != 0 {
		t.Errorf("expected empty attributes, got %#v", got.Attributes)
	}
}

// TestContactReads_IncludeAttributes proves every contact read path carries
// attributes: by email, list, segment members, and unsubscribe-token lookup.
func TestContactReads_IncludeAttributes(t *testing.T) {
	s := newTestStore(t)
	c, err := s.CreateContactWithAttributes("c@example.com", "C", "lead_capture", map[string]string{"score": "9"})
	if err != nil {
		t.Fatal(err)
	}
	seg, _ := s.CreateSegment("all", "")
	s.AddContactToSegment(c.ID, seg.ID)

	byEmail, _ := s.GetContactByEmail("c@example.com")
	list, _ := s.ListContacts()
	members, _ := s.GetSegmentContacts(seg.ID)
	byToken, _ := s.GetContactByUnsubscribeToken(c.UnsubscribeToken)

	reads := map[string]map[string]string{
		"GetContactByEmail":            byEmail.Attributes,
		"ListContacts":                 list[0].Attributes,
		"GetSegmentContacts":           members[0].Attributes,
		"GetContactByUnsubscribeToken": byToken.Attributes,
	}
	for name, attrs := range reads {
		if attrs["score"] != "9" {
			t.Errorf("%s attributes = %#v, want score=9", name, attrs)
		}
	}
}

// TestCreateContactFull_StoresAttributes covers the migration-import path.
func TestCreateContactFull_StoresAttributes(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()
	c, err := s.CreateContactFull("full@example.com", "F", "import", false, now, now, nil, map[string]string{"score": "3"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Attributes["score"] != "3" {
		t.Errorf("returned attributes = %#v", c.Attributes)
	}
	got, _ := s.GetContactByID(c.ID)
	if got.Attributes["score"] != "3" {
		t.Errorf("stored attributes = %#v", got.Attributes)
	}
}

// TestDecodeContactAttributes_Malformed: a corrupt stored value reads as an
// empty, non-nil map instead of failing the read.
func TestDecodeContactAttributes_Malformed(t *testing.T) {
	for _, raw := range []string{"", "not json", `{"a":1}`} {
		got := decodeContactAttributes(raw, "c1")
		if got == nil || len(got) != 0 {
			t.Errorf("decode(%q) = %#v, want empty non-nil map", raw, got)
		}
	}
}

// TestValidateContactAttributes_ErrorNamesKeyAndRule: the error wraps
// ErrInvalidAttributes and says which key broke which limit.
func TestValidateContactAttributes_ErrorNamesKeyAndRule(t *testing.T) {
	cases := map[string]struct {
		attrs map[string]string
		want  string
	}{
		"bad key":    {map[string]string{"Bad-Key": "v"}, `"Bad-Key"`},
		"long value": {map[string]string{"score": strings.Repeat("a", 501)}, `"score"`},
		"too many": {func() map[string]string {
			m := map[string]string{}
			for i := 0; i <= MaxContactAttributes; i++ {
				m[fmt.Sprintf("k%d", i)] = "v"
			}
			return m
		}(), "20"},
	}
	for name, tc := range cases {
		err := ValidateContactAttributes(tc.attrs)
		if !errors.Is(err, ErrInvalidAttributes) {
			t.Errorf("%s: err = %v, want ErrInvalidAttributes", name, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not mention %s", name, err, tc.want)
		}
	}
}
