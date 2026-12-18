package iam

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

// Google sign-in links only into accounts whose email is proven (#430):
// pre-account hijacking via an unverified password registration.

const (
	victimEmail    = "alice@example.com" // the email validGoogleClaims carries
	attackerPass   = "attacker-pass1"
	victimNewPass  = "victim-pass12"
	googleSub      = "google-sub-123"
	resetHintWords = "reset"
)

// register runs POST /register in e's tenant like the attacker would.
func (e *fedEnv) register(t *testing.T, email, password, name string) *User {
	t.Helper()
	h := NewHandler(NewStore(e.store.DB()), nil, "http://test-issuer")
	body := `{"email":"` + email + `","password":"` + password + `","name":"` + name + `"}`
	req := httptest.NewRequest("POST", "/register", strings.NewReader(body))
	req = req.WithContext(tenantctx.WithID(req.Context(), e.tenantID))
	rec := httptest.NewRecorder()
	h.Register(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d; body=%s", rec.Code, rec.Body.String())
	}
	u, err := e.store.GetUserByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// assertAccountConflict fails unless rec is the 409 account_conflict that
// tells the user to reset the password, with nothing linked or issued.
func assertAccountConflict(t *testing.T, e *fedEnv, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "account_conflict" {
		t.Errorf("error = %q, want account_conflict", body["error"])
	}
	if !strings.Contains(body["error_description"], resetHintWords) {
		t.Errorf("error_description = %q, want a hint to reset the password", body["error_description"])
	}
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "code=") {
		t.Errorf("auth code issued despite conflict: %s", loc)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if n := countAuthCodes(t, e.store); n != 0 {
		t.Errorf("auth_codes rows = %d, want 0", n)
	}
	if c := sessionCookieOf(rec); c != "" {
		t.Errorf("session cookie set despite conflict: %q", c)
	}
}

func sessionCookieOf(rec *httptest.ResponseRecorder) string {
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, "lk_session") && c.MaxAge >= 0 && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// The issue's attack: the attacker registers the victim's email with their own
// password; the victim's Google sign-in must not land in that account.
func TestGoogleSignInRefusesPreRegisteredAccount(t *testing.T) {
	for name, policy := range map[string]RegistrationPolicy{
		"registration enabled":  allowRegistration{},
		"registration disabled": denyRegistration{},
	} {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			e.h.Registration = policy
			log := e.withAuditLog(t)
			attacker := e.register(t, victimEmail, attackerPass, "Mallory")

			assertAccountConflict(t, e, e.callback(t))

			if n := countUsers(t, e.store); n != 1 {
				t.Errorf("users = %d, want 1 (no user created)", n)
			}
			// The attacker's password still opens only their own, unlinked account.
			u, err := e.store.AuthenticateUser(victimEmail, attackerPass)
			if err != nil {
				t.Fatalf("attacker login: %v", err)
			}
			if u.ID != attacker.ID || u.Name != "Mallory" || u.EmailVerified {
				t.Errorf("attacker account changed: %+v", u)
			}
			if _, err := e.store.FindByFederatedIdentity("google", googleSub); err == nil {
				t.Error("attacker account gained the Google identity")
			}

			entries, err := log.Query(e.tenantID, string(audit.ActionLoginFailed), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Detail != "provider=google reason=unverified_account_conflict" {
				t.Fatalf("login_failed entries = %+v, want one unverified_account_conflict", entries)
			}
			if entries[0].Target != victimEmail || entries[0].Result != audit.ResultFailure {
				t.Errorf("audit entry = %+v", entries[0])
			}
			if n := auditCount(t, log, e.tenantID, audit.ActionLoginSuccess); n != 0 {
				t.Errorf("login_success entries = %d, want 0", n)
			}
		})
	}
}

func TestResolveRefusesUnverifiedAccount(t *testing.T) {
	for _, allowCreate := range []bool{true, false} {
		s := newTestStore(t).ForTenant("t1")
		existing, err := s.CreateUser(victimEmail, attackerPass, "Mallory")
		if err != nil {
			t.Fatal(err)
		}

		_, err = s.ResolveOrCreateFederatedUser("google", "sub-1", victimEmail, "Alice", true, allowCreate)
		if !errors.Is(err, ErrUnverifiedAccount) || !errors.Is(err, ErrAccountConflict) {
			t.Fatalf("allowCreate=%v: err = %v, want ErrUnverifiedAccount (an ErrAccountConflict)", allowCreate, err)
		}
		if n := countUsers(t, s); n != 1 {
			t.Errorf("allowCreate=%v: users = %d, want 1", allowCreate, n)
		}
		if n := countFederatedIdentities(t, s); n != 0 {
			t.Errorf("allowCreate=%v: federated_identities rows = %d, want 0", allowCreate, n)
		}
		if u, _ := s.GetUserByEmail(victimEmail); u == nil || u.ID != existing.ID || u.EmailVerified {
			t.Errorf("allowCreate=%v: existing user changed: %+v", allowCreate, u)
		}
	}
}

// A Google email Google itself did not verify keeps the old conflict, without
// the reset hint: a password reset would not make it link.
func TestCallbackUnverifiedGoogleEmailKeepsGenericConflict(t *testing.T) {
	claims := validGoogleClaims()
	claims["email_verified"] = false
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	if _, err := e.store.CreateUser(victimEmail, attackerPass, "Mallory"); err != nil {
		t.Fatal(err)
	}

	rec := e.callback(t)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "account_conflict" || body["error_description"] != "could not link google account" {
		t.Errorf("body = %v, want the generic account_conflict", body)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
}

func TestRegisterLeavesEmailUnverified(t *testing.T) {
	e := newFedEnv(t, newGoogleStub(t, validGoogleClaims()))
	if u := e.register(t, victimEmail, attackerPass, "Mallory"); u.EmailVerified {
		t.Error("self-registered user is verified")
	}
}

// --- Paths that prove the email ---

// activatedUser creates a contact with an invite token and activates it.
func activatedUser(t *testing.T, s *Store, email string) *User {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token,
		consent_source, consent_at, created_at) VALUES ('c1', ?, ?, 'Alice', 'unsub-1', 'invite-1', 'test', ?, ?)`,
		s.tenantID, email, time.Now().UTC(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	u, err := s.ActivateContact("invite-1", "invitepass1")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// resetUser registers email unverified, then completes a password reset.
func resetUser(t *testing.T, s *Store, email string) *User {
	t.Helper()
	if _, err := s.CreateUser(email, attackerPass, "Mallory"); err != nil {
		t.Fatal(err)
	}
	tok, err := s.CreateResetToken(email)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.ConsumeResetToken(tok, victimNewPass)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

var verifiedUsers = map[string]func(t *testing.T, s *Store, email string) *User{
	"seeded admin": func(t *testing.T, s *Store, email string) *User {
		if err := s.SeedAdmin(email, "adminpass1", "Admin"); err != nil {
			t.Fatal(err)
		}
		u, err := s.GetUserByEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		return u
	},
	"admin seeded over a registered user": func(t *testing.T, s *Store, email string) *User {
		if _, err := s.CreateUser(email, "userpass1", "User"); err != nil {
			t.Fatal(err)
		}
		if err := s.SeedAdmin(email, "adminpass1", "Admin"); err != nil {
			t.Fatal(err)
		}
		u, err := s.GetUserByEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		return u
	},
	"invite-activated":     activatedUser,
	"after password reset": resetUser,
	"marked verified": func(t *testing.T, s *Store, email string) *User {
		u, err := s.CreateUser(email, "userpass1", "User")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetEmailVerified(email, true); err != nil {
			t.Fatal(err)
		}
		return u
	},
}

func TestVerifiedAccountIsVerified(t *testing.T) {
	for name, create := range verifiedUsers {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t).ForTenant("t1")
			created := create(t, s, victimEmail)
			u, err := s.GetUserByID(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !u.EmailVerified {
				t.Error("email_verified = false, want true")
			}
		})
	}
}

func TestCallbackLinksVerifiedAccount(t *testing.T) {
	for name, create := range verifiedUsers {
		t.Run(name, func(t *testing.T) {
			gs := newGoogleStub(t, validGoogleClaims())
			e := newFedEnv(t, gs)
			e.h.Registration = allowRegistration{}
			existing := create(t, e.store, victimEmail)

			assertRedirectWithCode(t, e.callback(t))

			linked, err := e.store.FindByFederatedIdentity("google", googleSub)
			if err != nil {
				t.Fatalf("identity not linked: %v", err)
			}
			if linked.ID != existing.ID {
				t.Errorf("linked to %s, want %s", linked.ID, existing.ID)
			}
			if n := countUsers(t, e.store); n != 1 {
				t.Errorf("users = %d, want 1 (link only)", n)
			}
		})
	}
}

func TestCreateFederatedUserIsVerified(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	created, err := s.CreateFederatedUser("google", "sub-1", victimEmail, "Alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if !created.EmailVerified {
		t.Error("returned user not verified")
	}
	if u, _ := s.GetUserByEmail(victimEmail); u == nil || !u.EmailVerified {
		t.Errorf("stored user not verified: %+v", u)
	}
}

// The real owner takes the pre-registered account back by resetting its
// password: the attacker's password dies, then Google links.
func TestPasswordResetRecoversPreRegisteredAccount(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	attacker := e.register(t, victimEmail, attackerPass, "Mallory")
	assertAccountConflict(t, e, e.callback(t))

	tok, err := e.store.CreateResetToken(victimEmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.ConsumeResetToken(tok, victimNewPass); err != nil {
		t.Fatal(err)
	}

	if u, _ := e.store.GetUserByEmail(victimEmail); u == nil || !u.EmailVerified {
		t.Errorf("account not verified after reset: %+v", u)
	}
	if _, err := e.store.AuthenticateUser(victimEmail, attackerPass); err == nil {
		t.Error("attacker password still works after reset")
	}
	assertRedirectWithCode(t, e.callback(t))
	linked, err := e.store.FindByFederatedIdentity("google", googleSub)
	if err != nil || linked.ID != attacker.ID {
		t.Fatalf("after reset: linked = %+v, err = %v; want the reset account", linked, err)
	}
}

// An existing link resolves as before, whatever the user's flag says.
func TestResolveLinkedIdentityIgnoresVerification(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	u, err := s.CreateUser(victimEmail, attackerPass, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkFederatedIdentity("google", "sub-1", u.ID); err != nil {
		t.Fatal(err)
	}
	for _, allowCreate := range []bool{true, false} {
		got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", victimEmail, "Alice", true, allowCreate)
		if err != nil || got.ID != u.ID {
			t.Errorf("allowCreate=%v: got %+v, err %v; want linked user %s", allowCreate, got, err, u.ID)
		}
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
}

func TestSetEmailVerifiedStaysInTenant(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("t1")
	b := NewStore(db).ForTenant("t2")
	if _, err := a.CreateUser(victimEmail, "userpass1", "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateUser(victimEmail, "userpass1", "B"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEmailVerified(victimEmail, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := b.GetUserByEmail(victimEmail); u == nil || u.EmailVerified {
		t.Errorf("other tenant's user verified: %+v", u)
	}
	if err := a.SetEmailVerified("nobody@example.com", true); !errors.Is(err, errUserNotFound) {
		t.Errorf("unknown email: err = %v, want errUserNotFound", err)
	}
	if err := a.SetEmailVerified(victimEmail, false); err != nil {
		t.Fatal(err)
	}
	if u, _ := a.GetUserByEmail(victimEmail); u == nil || u.EmailVerified {
		t.Errorf("flag not cleared: %+v", u)
	}
}

// Admin JSON output stays as before (#430 adds no field to it).
func TestUserJSONOmitsEmailVerified(t *testing.T) {
	b, err := json.Marshal(User{ID: "u1", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "verified") {
		t.Errorf("user JSON = %s, want no email_verified", b)
	}
}

// A Google account may carry an email Google did not verify. The user it
// creates stays unverified, so the email's real owner signing in with Google
// later is refused instead of linked into the first account.
func TestUnverifiedGoogleEmailCreatesUnverifiedUser(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	first, err := s.ResolveOrCreateFederatedUser("google", "sub-mallory", victimEmail, "Mallory", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if first.EmailVerified {
		t.Error("returned user verified from an unverified Google email")
	}
	if u, _ := s.GetUserByEmail(victimEmail); u == nil || u.EmailVerified {
		t.Errorf("stored user verified from an unverified Google email: %+v", u)
	}

	_, err = s.ResolveOrCreateFederatedUser("google", "sub-alice", victimEmail, "Alice", true, true)
	if !errors.Is(err, ErrUnverifiedAccount) {
		t.Fatalf("owner's sign-in: err = %v, want ErrUnverifiedAccount", err)
	}
	if _, err := s.FindByFederatedIdentity("google", "sub-alice"); err == nil {
		t.Error("owner's Google identity linked into the first account")
	}
}

// A reset proves the email for the first time, so it also drops the Google
// links the unverified account carried: the attacker's Google account created
// it from an email Google never verified, and must not share the account with
// the owner who resets it and then signs in with Google.
func TestResetDropsLinksOfUnverifiedAccount(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.ResolveOrCreateFederatedUser("google", "sub-mallory", victimEmail, "Mallory", false, true); err != nil {
		t.Fatal(err)
	}
	tok, err := s.CreateResetToken(victimEmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeResetToken(tok, victimNewPass); err != nil {
		t.Fatal(err)
	}
	if u, err := s.FindByFederatedIdentity("google", "sub-mallory"); err == nil {
		t.Fatalf("attacker's Google identity still resolves to %s after the owner's reset", u.ID)
	}
	owner, err := s.ResolveOrCreateFederatedUser("google", "sub-alice", victimEmail, "Alice", true, true)
	if err != nil {
		t.Fatalf("owner's sign-in after reset: %v", err)
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want only the owner's", n)
	}
	if got, _ := s.FindByFederatedIdentity("google", "sub-alice"); got == nil || got.ID != owner.ID {
		t.Errorf("owner's identity resolves to %+v, want %s", got, owner.ID)
	}
}

// A reset of an already verified account keeps its Google link.
func TestResetKeepsLinksOfVerifiedAccount(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.ResolveOrCreateFederatedUser("google", "sub-alice", victimEmail, "Alice", true, true); err != nil {
		t.Fatal(err)
	}
	tok, err := s.CreateResetToken(victimEmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeResetToken(tok, victimNewPass); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindByFederatedIdentity("google", "sub-alice"); err != nil {
		t.Errorf("verified user's Google link dropped by reset: %v", err)
	}
}
