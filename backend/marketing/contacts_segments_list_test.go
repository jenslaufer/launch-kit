package marketing

import (
	"fmt"
	"testing"
)

// ListContactsWithSegments must attach each contact's own segments, sorted
// by name, leave contacts without memberships empty, and never leak another
// tenant's segments.
func TestListContactsWithSegmentsManyContacts(t *testing.T) {
	db := newTestDB(t)
	s := NewStore(db).ForTenant("t1")
	other := NewStore(db).ForTenant("t2")

	zeta, _ := s.CreateSegment("Zeta", "")
	alpha, _ := s.CreateSegment("Alpha", "")
	foreign, _ := other.CreateSegment("Foreign", "")

	both, _ := s.CreateContact("both@example.com", "Both", "api")
	only, _ := s.CreateContact("only@example.com", "Only", "api")
	none, _ := s.CreateContact("none@example.com", "None", "api")
	for _, m := range []struct{ c, seg string }{
		{both.ID, zeta.ID}, {both.ID, alpha.ID}, {only.ID, zeta.ID},
	} {
		if err := s.AddContactToSegment(m.c, m.seg); err != nil {
			t.Fatal(err)
		}
	}
	// A cross-tenant row must not show up in t1's listing.
	if _, err := db.Exec(`INSERT INTO contact_segments (contact_id, segment_id, tenant_id) VALUES (?, ?, 't2')`, only.ID, foreign.ID); err != nil {
		t.Fatal(err)
	}

	contacts, err := s.ListContactsWithSegments()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, c := range contacts {
		names := []string{}
		for _, seg := range c.Segments {
			names = append(names, seg.Name)
		}
		got[c.ID] = names
	}
	want := map[string][]string{
		both.ID: {"Alpha", "Zeta"},
		only.ID: {"Zeta"},
		none.ID: {},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("segments = %v, want %v", got, want)
	}
	for _, c := range contacts {
		if c.ID == none.ID && c.Segments != nil {
			t.Errorf("contact without memberships has segments %v, want nil", c.Segments)
		}
	}
}

func BenchmarkListContactsWithSegments(b *testing.B) {
	s := NewStore(newTestDB(b))
	seg, _ := s.CreateSegment("Bulk", "")
	for i := 0; i < 3000; i++ {
		c, _ := s.CreateContact(fmt.Sprintf("c%d@example.com", i), "", "api")
		s.AddContactToSegment(c.ID, seg.ID)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ListContactsWithSegments(); err != nil {
			b.Fatal(err)
		}
	}
}
