package iam

import (
	"net/http"
	"testing"
)

// Apps read email_verified to skip their own confirmation mail (#518).

func loginAccessToken(t *testing.T, env *testEnv, email, password string) string {
	t.Helper()
	resp := postJSON(t, env, "/login", `{"email":"`+email+`","password":"`+password+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	return readJSON(t, resp)["access_token"].(string)
}

func userInfoEmailVerified(t *testing.T, env *testEnv, token string) interface{} {
	t.Helper()
	resp := doReq(t, env, "GET", "/userinfo", token, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("userinfo status = %d", resp.StatusCode)
	}
	v, ok := readJSON(t, resp)["email_verified"]
	if !ok {
		t.Fatal("userinfo has no email_verified")
	}
	return v
}

func TestUserInfoEmailVerifiedAfterHostedSignup(t *testing.T) {
	env, mc := newRecoveryEnv(t)
	link := startSignup(t, env, mc, nil, newUser)
	if resp := postNoRedirect(t, env, relPath(link), passwordForm("password1")); resp.StatusCode >= 400 {
		t.Fatalf("sign-up status = %d", resp.StatusCode)
	}
	tok := loginAccessToken(t, env, newUser, "password1")
	if got := userInfoEmailVerified(t, env, tok); got != true {
		t.Errorf("email_verified = %v, want true", got)
	}
}

func TestUserInfoEmailNotVerifiedAfterJSONRegister(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"json@example.com","password":"secret12","name":"J"}`).Body.Close()
	tok := loginAccessToken(t, env, "json@example.com", "secret12")
	if got := userInfoEmailVerified(t, env, tok); got != false {
		t.Errorf("email_verified = %v, want false", got)
	}
}

// The claim comes from the users row at request time: a token minted before
// the reset already reports the account verified.
func TestUserInfoEmailVerifiedReadLiveAfterReset(t *testing.T) {
	env := newHandlerEnv(t)
	postJSON(t, env, "/register", `{"email":"reset@example.com","password":"secret12","name":"R"}`).Body.Close()
	before := loginAccessToken(t, env, "reset@example.com", "secret12")
	if got := userInfoEmailVerified(t, env, before); got != false {
		t.Fatalf("email_verified before reset = %v, want false", got)
	}

	tok, err := env.store.CreateResetToken("reset@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ConsumeResetToken(tok, "newpass12"); err != nil {
		t.Fatal(err)
	}

	if got := userInfoEmailVerified(t, env, before); got != true {
		t.Errorf("email_verified with pre-reset token = %v, want true", got)
	}
	after := loginAccessToken(t, env, "reset@example.com", "newpass12")
	if got := userInfoEmailVerified(t, env, after); got != true {
		t.Errorf("email_verified with new token = %v, want true", got)
	}
}

func TestIDTokenCarriesEmailVerified(t *testing.T) {
	for _, verified := range []bool{false, true} {
		e := newSSOEnv(t)
		if err := e.store.SetEmailVerified(ssoEmail, verified); err != nil {
			t.Fatal(err)
		}
		resp, _ := e.signIn(t)
		code := redirectParams(t, resp, ssoRedirA).Get("code")
		claims, _ := exchange(t, e.testEnv, e.clientA, e.secretA, ssoRedirA, code)
		if got, ok := claims["email_verified"]; !ok || got != verified {
			t.Errorf("verified=%v: id_token email_verified = %v (present %v)", verified, got, ok)
		}
	}
}

func TestAccessTokenOmitsEmailVerified(t *testing.T) {
	ts := newTestTokenService(t)
	access, _ := ts.CreateAccessToken(&User{ID: "u1", EmailVerified: true}, "c", "t1")
	if got, ok := decodeJWTBody(t, access)["email_verified"]; ok {
		t.Errorf("access token carries email_verified = %v", got)
	}
}

func TestDiscoveryListsEmailVerifiedClaim(t *testing.T) {
	env := newHandlerEnv(t)
	m := readJSON(t, doReq(t, env, "GET", "/.well-known/openid-configuration", "", ""))
	claims, _ := m["claims_supported"].([]interface{})
	for _, c := range claims {
		if c == "email_verified" {
			return
		}
	}
	t.Errorf("claims_supported = %v, want email_verified", m["claims_supported"])
}
