package tenant

import (
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/iam"
)

// A used-up time budget accepts the rest unchecked, also for later tenants.
func TestBreachBudgetRunsOut(t *testing.T) {
	calls := 0
	b := &breachBudget{deadline: time.Now().Add(time.Hour)}
	users := []UserConfig{{Email: "a@example.com", Password: "passwort-eins"}, {Email: "b@example.com", Password: "passwort-zwei"}}
	ask := func(pw string) (bool, error) {
		calls++
		if calls == 2 {
			b.deadline = time.Now().Add(-time.Second)
		}
		return false, nil
	}
	for i := 0; i < 3; i++ {
		if err := b.check(ask, users); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Errorf("%d checks, want 2", calls)
	}
	hit := newBreachBudget()
	if err := hit.check(func(string) (bool, error) { return true, nil }, users); !isPasswordError(err) {
		t.Errorf("err = %v, want %v", err, iam.ErrPasswordBreached)
	}
}
