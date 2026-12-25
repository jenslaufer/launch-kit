package iam

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A first Google sign-in must not link into an account that has TOTP on: the
// link would start a session without the code, so mailbox control alone would
// beat the second factor. The user signs in with password and code instead.
func TestCallbackRefusesFirstLinkToTOTPAccount(t *testing.T) {
	for name, create := range verifiedUsers {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			existing := create(t, e.store, victimEmail)
			e.store.SetEncryptionKey(tfKey)
			enrollUser(t, e.store, existing.ID)

			rec := e.callback(t)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "account_conflict") {
				t.Errorf("body = %s, want account_conflict", rec.Body.String())
			}
			if loc := rec.Header().Get("Location"); strings.Contains(loc, "code=") {
				t.Errorf("auth code issued: %s", loc)
			}
			if findRecorderCookie(rec, SessionCookie) != nil {
				t.Error("session cookie set despite the refusal")
			}
			if n := countFederatedIdentities(t, e.store); n != 0 {
				t.Errorf("federated_identities rows = %d, want 0", n)
			}
		})
	}
}

func TestResolveRefusesFirstLinkToTOTPAccount(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	s.SetEncryptionKey(tfKey)
	if err := s.SeedAdmin(victimEmail, "adminpass1", "Admin"); err != nil {
		t.Fatal(err)
	}
	u, err := s.GetUserByEmail(victimEmail)
	if err != nil {
		t.Fatal(err)
	}
	enrollUser(t, s, u.ID)

	if _, err := s.ResolveOrCreateFederatedUser("google", "sub-new", victimEmail, "Alice", true, true); !errors.Is(err, ErrSecondFactorAccount) {
		t.Fatalf("err = %v, want ErrSecondFactorAccount", err)
	}
}

// A pending (unconfirmed) enrollment is no active factor: the link still works.
func TestResolveLinksAccountWithPendingTOTP(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	s.SetEncryptionKey(tfKey)
	if err := s.SeedAdmin(victimEmail, "adminpass1", "Admin"); err != nil {
		t.Fatal(err)
	}
	u, err := s.GetUserByEmail(victimEmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTwoFactorEnrollment(u.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.ResolveOrCreateFederatedUser("google", "sub-new", victimEmail, "Alice", true, true)
	if err != nil || got.ID != u.ID {
		t.Fatalf("got %v, %v; want link to %s", got, err, u.ID)
	}
}
