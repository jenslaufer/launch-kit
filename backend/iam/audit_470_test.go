package iam

import (
	"net/http"
	"testing"
)

// #470: POST /login with client_id must mint the ID token for that client
// (aud = client_id), like the code and refresh grants, so the token works
// as id_token_hint on /logout. Without client_id, aud stays the issuer.
func TestLoginIDTokenAudience(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	c := readJSON(t, doReq(t, env, "POST", "/clients", tok,
		`{"name":"AudApp","redirect_uris":["http://localhost/cb"]}`))
	clientID := c["client_id"].(string)
	postJSON(t, env, "/register", `{"email":"aud@example.com","password":"secret12","name":"Aud"}`).Body.Close()

	bound := readJSON(t, postJSON(t, env, "/login",
		`{"email":"aud@example.com","password":"secret12","client_id":"`+clientID+`"}`))
	if got := decodeJWTBody(t, bound["id_token"].(string))["aud"]; got != clientID {
		t.Errorf("bound login id_token aud = %v, want client_id %s", got, clientID)
	}

	unbound := readJSON(t, postJSON(t, env, "/login",
		`{"email":"aud@example.com","password":"secret12"}`))
	if got := decodeJWTBody(t, unbound["id_token"].(string))["aud"]; got != env.tokens.Issuer() {
		t.Errorf("unbound login id_token aud = %v, want issuer %s", got, env.tokens.Issuer())
	}
}

// #470: /authorize must refuse a code_challenge whose method is missing or
// not S256 instead of minting a code that /token later rejects.
func TestAuthorizeRejectsNonS256ChallengeMethod(t *testing.T) {
	env := newHandlerEnv(t)
	for name, method := range map[string]string{"missing": "", "plain": "plain"} {
		t.Run(name, func(t *testing.T) {
			q := authorizeFixture(t, env, "Pkce-"+name)
			if method == "" {
				q.Del("code_challenge_method")
			} else {
				q.Set("code_challenge_method", method)
			}
			req, _ := http.NewRequest("GET", env.srv.URL+"/authorize?"+q.Encode(), nil)
			req.Header.Set("Accept", "application/json")
			resp, err := noRedirectClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (Location=%q)", resp.StatusCode, resp.Header.Get("Location"))
			}
			got := readJSON(t, resp)
			if got["error"] != "invalid_request" || got["error_description"] != "code_challenge_method must be S256" {
				t.Errorf("body = %v", got)
			}
		})
	}
}
