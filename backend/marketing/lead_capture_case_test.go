package marketing

import (
	"io"
	"net/http"
	"testing"
)

// Lead capture without double opt-in must honour an unsubscribe in any letter
// case: an address that opted out as a@x.de is not re-added, enrolled or
// mailed as A@x.de, and the response looks like any other capture.

func unsubscribeContact(t *testing.T, env *leadCaptureEnv, email string) *Contact {
	t.Helper()
	c, err := env.store.CreateContact(email, "", "import")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE id = ?", c.ID); err != nil {
		t.Fatal(err)
	}
	return c
}

func countRows(t *testing.T, env *leadCaptureEnv, query string, args ...any) int {
	t.Helper()
	var n int
	if err := env.store.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPublicLeadCapture_UnsubscribedAnyCaseGetsNothing(t *testing.T) {
	for _, submitted := range []string{"a@x.de", "A@x.de", "A@X.DE"} {
		t.Run(submitted, func(t *testing.T) {
			env := newLeadCaptureEnv(t)
			seedLeadsFlow(t, env)
			c := unsubscribeContact(t, env, "a@x.de")

			resp := env.post(t, `{"email":"`+submitted+`","name":"N","segment":"leads"}`)
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != okBody {
				t.Errorf("response = %d %q, want 200 %q like any capture", resp.StatusCode, body, okBody)
			}
			if n := countRows(t, env, "SELECT COUNT(*) FROM contacts"); n != 1 {
				t.Errorf("%d contacts, want 1 (no case variant created)", n)
			}
			if n := countRows(t, env, "SELECT COUNT(*) FROM contact_segments"); n != 0 {
				t.Errorf("%d segment memberships, want 0", n)
			}
			if n := countRows(t, env, "SELECT COUNT(*) FROM flow_enrollments"); n != 0 {
				t.Errorf("%d flow enrollments, want 0 (no mail)", n)
			}
			got, _ := env.store.GetContactByID(c.ID)
			if got == nil || !got.Unsubscribed {
				t.Errorf("contact %+v must stay unsubscribed", got)
			}
		})
	}
}

// Rows that differ only in case stay as they are; if any of them unsubscribed,
// capture skips the address.
func TestPublicLeadCapture_UnsubscribedCaseVariantWins(t *testing.T) {
	env := newLeadCaptureEnv(t)
	seedLeadsFlow(t, env)
	if _, err := env.store.CreateContact("b@x.de", "", "import"); err != nil {
		t.Fatal(err)
	}
	unsubscribeContact(t, env, "B@x.de")

	env.post(t, `{"email":"b@x.de","segment":"leads"}`).Body.Close()
	if n := countRows(t, env, "SELECT COUNT(*) FROM flow_enrollments"); n != 0 {
		t.Errorf("%d flow enrollments, want 0", n)
	}
	if n := countRows(t, env, "SELECT COUNT(*) FROM contacts"); n != 2 {
		t.Errorf("%d contacts, want the 2 existing rows untouched", n)
	}
}

// A subscribed contact submitted in another letter case is reused, not
// duplicated.
func TestPublicLeadCapture_CaseVariantReusesContact(t *testing.T) {
	env := newLeadCaptureEnv(t)
	seedLeadsFlow(t, env)
	pre, err := env.store.CreateContact("c@x.de", "", "import")
	if err != nil {
		t.Fatal(err)
	}
	env.post(t, `{"email":"C@X.de","segment":"leads"}`).Body.Close()
	if n := countRows(t, env, "SELECT COUNT(*) FROM contacts"); n != 1 {
		t.Errorf("%d contacts, want 1", n)
	}
	if n := countRows(t, env, "SELECT COUNT(*) FROM contact_segments WHERE contact_id = ?", pre.ID); n != 1 {
		t.Errorf("existing contact in %d segments, want 1", n)
	}
	if n := enrollmentCount(t, env, "c@x.de"); n != 1 {
		t.Errorf("%d enrollments, want 1", n)
	}
}
