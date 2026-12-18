package marketing

import (
	"testing"
	"time"
)

// seedLeadsFlow adds an active flow that starts on segment_added:leads.
func seedLeadsFlow(t *testing.T, env *leadCaptureEnv) string {
	t.Helper()
	now := time.Now()
	_, err := env.store.db.Exec(
		`INSERT INTO flows(id, tenant_id, name, description, trigger_event, yaml_definition, status, created_at, updated_at) VALUES('f-once', ?, 'welcome', '', 'segment_added:leads', 'flow: welcome\n', 'active', ?, ?)`,
		harnessTenantID, now, now,
	)
	if err != nil {
		t.Fatal(err)
	}
	return "f-once"
}

func enrollmentCount(t *testing.T, env *leadCaptureEnv, email string) int {
	t.Helper()
	c, err := env.store.GetContactByEmail(email)
	if err != nil {
		t.Fatalf("contact %s: %v", email, err)
	}
	es, err := env.store.GetEnrollmentsByContact(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}

// A public form must not mail one address again and again (#431): once the
// address is in the segment, a repeat submit starts no flow, even after the
// first enrollment completed.
func TestPublicLeadCapture_MemberRepeatStartsNoFlow(t *testing.T) {
	env := newLeadCaptureEnv(t)
	seedLeadsFlow(t, env)
	body := `{"email":"victim@example.com","segment":"leads"}`

	env.post(t, body).Body.Close()
	if n := enrollmentCount(t, env, "victim@example.com"); n != 1 {
		t.Fatalf("first submit: %d enrollments, want 1", n)
	}
	if _, err := env.store.db.Exec(`UPDATE flow_enrollments SET status = 'completed'`); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		// The executor clears the per-tick cascade guard after every tick;
		// in production each repeat lands in a fresh tick.
		env.trigger.ResetCascadeTracking()
		resp := env.post(t, body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("repeat submit %d: status %d, want 200", i, resp.StatusCode)
		}
	}
	if n := enrollmentCount(t, env, "victim@example.com"); n != 1 {
		t.Errorf("after repeats: %d enrollments, want 1 (no new mail)", n)
	}
}

// An existing contact who is not yet in the segment still joins it and gets
// the flow once.
func TestPublicLeadCapture_ExistingContactNewSegmentStartsFlow(t *testing.T) {
	env := newLeadCaptureEnv(t)
	seedLeadsFlow(t, env)
	if _, err := env.store.CreateContact("known@example.com", "Known", "import"); err != nil {
		t.Fatal(err)
	}
	env.post(t, `{"email":"known@example.com","segment":"leads"}`).Body.Close()
	if n := enrollmentCount(t, env, "known@example.com"); n != 1 {
		t.Errorf("%d enrollments, want 1", n)
	}
}
