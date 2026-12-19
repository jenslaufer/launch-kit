package iam

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// An empty password never authenticates, even against a stored bcrypt("")
// left behind by older tenant imports.
func TestAuthenticateUserRejectsEmptyPassword(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	hash, err := bcrypt.GenerateFromPassword([]byte(""), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUserWithHash("legacy@example.com", string(hash), "Legacy", "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateUser("legacy@example.com", ""); err == nil {
		t.Fatal("AuthenticateUser accepted an empty password against bcrypt(\"\")")
	}
}
