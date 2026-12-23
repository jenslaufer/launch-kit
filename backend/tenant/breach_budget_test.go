package tenant

import (
	"errors"
	"testing"
	"time"
)

var budgetUsers = []UserConfig{{Email: "a@example.com", Password: "passwort-eins"}, {Email: "b@example.com", Password: "passwort-zwei"}}

// Only the checks spend the budget. Bcrypt and inserts of earlier tenants must
// not leave later ones unchecked.
func TestBreachBudgetCountsOnlyChecks(t *testing.T) {
	calls := 0
	b := &breachBudget{left: 40 * time.Millisecond}
	ask := func(string) (bool, error) { calls++; return false, nil }
	if err := b.check(ask, budgetUsers); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // the import work between two tenants
	if err := b.check(ask, budgetUsers); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Errorf("%d checks, want 4", calls)
	}
}

// A used-up budget accepts the rest unchecked, breached passwords included.
func TestBreachBudgetRunsOut(t *testing.T) {
	calls := 0
	b := &breachBudget{left: time.Millisecond}
	slowHit := func(string) (bool, error) {
		calls++
		time.Sleep(3 * time.Millisecond)
		return true, nil
	}
	if err := b.check(slowHit, budgetUsers); !isPasswordError(err) {
		t.Fatalf("err = %v, want the breached password refused", err)
	}
	for i := 0; i < 3; i++ {
		if err := b.check(slowHit, budgetUsers); err != nil {
			t.Fatalf("after the budget: %v", err)
		}
	}
	if calls != 1 {
		t.Errorf("%d checks, want 1", calls)
	}
}

func TestBreachBudgetStopsAtOutage(t *testing.T) {
	calls := 0
	b := newBreachBudget()
	for i := 0; i < 2; i++ {
		if err := b.check(func(string) (bool, error) { calls++; return false, errors.New("down") }, budgetUsers); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("%d checks, want 1", calls)
	}
}
