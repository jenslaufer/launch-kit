package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jenslaufer/launch-kit/audit"
)

// --- Test fixtures: a stubbed Google OIDC provider ---

const testGoogleClientID = "google-client-id.apps.googleusercontent.com"

// googleStub serves /token and /certs like Google. signKey signs the id_token;
// jwksKey is published in the JWKS (use a different key than signKey to forge a
// bad signature). claims are the id_token claims. tokenCalls counts code
// exchanges.
type googleStub struct {
	srv        *httptest.Server
	signKey    *rsa.PrivateKey
	jwksKey    *rsa.PrivateKey
	kid        string
	claims     jwt.MapClaims
	tokenCalls int
}

func newGoogleStub(t *testing.T, claims jwt.MapClaims) *googleStub {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	gs := &googleStub{signKey: key, jwksKey: key, kid: "test-kid-1", claims: claims}

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		gs.tokenCalls++
		idToken := gs.mintIDToken(t)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token": "stub-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"id_token":     idToken,
		})
	})
	mux.HandleFunc("/certs", func(w http.ResponseWriter, r *http.Request) {
		pub := &gs.jwksKey.PublicKey
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"keys": []map[string]interface{}{{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": gs.kid,
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	})

	gs.srv = httptest.NewServer(mux)
	t.Cleanup(gs.srv.Close)
	return gs
}

func (gs *googleStub) mintIDToken(t *testing.T) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, gs.claims)
	tok.Header["kid"] = gs.kid
	signed, err := tok.SignedString(gs.signKey)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (gs *googleStub) federation() *Federation {
	f := NewGoogleFederation(testGoogleClientID, "google-secret", "https://auth.example/auth/google/callback")
	f.TokenURL = gs.srv.URL + "/token"
	f.JWKSURL = gs.srv.URL + "/certs"
	f.AuthURL = gs.srv.URL + "/authorize"
	return f
}

func validGoogleClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":            "https://accounts.google.com",
		"aud":            testGoogleClientID,
		"sub":            "google-sub-123",
		"email":          "alice@example.com",
		"email_verified": true,
		"name":           "Alice",
		"iat":            now.Unix(),
		"exp":            now.Add(time.Hour).Unix(),
	}
}

// --- Signed state ---

func TestFederationStateRoundTrip(t *testing.T) {
	SetFederationStateKey([]byte("test-state-key"))
	st := federationState{Slug: "acme", ReturnTo: "client_id=app&redirect_uri=https%3A%2F%2Fapp", Nonce: "n1", Exp: time.Now().Add(time.Minute).Unix()}
	signed, err := signFederationState(st)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifyFederationState(signed)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.Slug != "acme" || got.ReturnTo != st.ReturnTo || got.Nonce != "n1" {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}

func TestFederationStateTampered(t *testing.T) {
	SetFederationStateKey([]byte("test-state-key"))
	signed, err := signFederationState(federationState{Slug: "acme", Exp: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	// Flip the payload (slug acme -> evil) while keeping the original signature.
	parts := strings.SplitN(signed, ".", 2)
	evil := federationState{Slug: "evil", Exp: time.Now().Add(time.Minute).Unix()}
	payload, _ := json.Marshal(evil)
	tampered := base64.RawURLEncoding.EncodeToString(payload) + "." + parts[1]
	if _, err := verifyFederationState(tampered); err == nil {
		t.Fatal("tampered state accepted — signature not enforced")
	}
}

func TestFederationStateExpired(t *testing.T) {
	SetFederationStateKey([]byte("test-state-key"))
	signed, err := signFederationState(federationState{Slug: "acme", Exp: time.Now().Add(-time.Second).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFederationState(signed); err == nil {
		t.Fatal("expired state accepted")
	}
}

func TestFederationStateWrongKey(t *testing.T) {
	SetFederationStateKey([]byte("key-A"))
	signed, _ := signFederationState(federationState{Slug: "acme", Exp: time.Now().Add(time.Minute).Unix()})
	SetFederationStateKey([]byte("key-B"))
	if _, err := verifyFederationState(signed); err == nil {
		t.Fatal("state signed with a different key was accepted")
	}
	SetFederationStateKey([]byte("test-state-key"))
}

// --- id_token verification ---

func TestVerifyIDTokenValid(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	id, err := gs.federation().Exchange(context.Background(), "auth-code")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if id.Sub != "google-sub-123" || id.Email != "alice@example.com" || !id.EmailVerified {
		t.Errorf("identity = %+v", id)
	}
}

func TestVerifyIDTokenForgedSignature(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	// Sign with a different key than the one published in the JWKS.
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	gs.signKey = other
	if _, err := gs.federation().Exchange(context.Background(), "auth-code"); err == nil {
		t.Fatal("id_token with forged signature accepted")
	}
}

func TestVerifyIDTokenWrongIssuer(t *testing.T) {
	claims := validGoogleClaims()
	claims["iss"] = "https://evil.example.com"
	gs := newGoogleStub(t, claims)
	if _, err := gs.federation().Exchange(context.Background(), "auth-code"); err == nil {
		t.Fatal("id_token with wrong issuer accepted")
	}
}

func TestVerifyIDTokenWrongAudience(t *testing.T) {
	claims := validGoogleClaims()
	claims["aud"] = "some-other-client.apps.googleusercontent.com"
	gs := newGoogleStub(t, claims)
	if _, err := gs.federation().Exchange(context.Background(), "auth-code"); err == nil {
		t.Fatal("id_token with wrong audience accepted")
	}
}

// --- Resolve-or-create linking policy ---

func countFederatedIdentities(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM federated_identities WHERE tenant_id = ?", s.tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func countUsers(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM users WHERE tenant_id = ?", s.tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// createVerifiedUser creates a password user who proved owning email, the
// only kind a verified Google email links to (#430).
func createVerifiedUser(t *testing.T, s *Store, email string) *User {
	t.Helper()
	u, err := s.CreateUser(email, "password123", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetEmailVerified(email, true); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestResolveLinksVerifiedEmailToExistingUser(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	existing := createVerifiedUser(t, s, "alice@example.com")
	usersBefore := countUsers(t, s)

	got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "alice@example.com", "Alice G", true, true)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.ID != existing.ID {
		t.Errorf("linked to wrong user: got %s want %s", got.ID, existing.ID)
	}
	if countUsers(t, s) != usersBefore {
		t.Errorf("a new users row was created; expected link only")
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
}

func TestResolveCreatesFederatedUserOnNoMatch(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")

	got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "new@example.com", "New User", true, true)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if countUsers(t, s) != 1 {
		t.Errorf("users = %d, want 1", countUsers(t, s))
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
	// A federated user has no usable password.
	if _, err := s.AuthenticateUser("new@example.com", ""); err == nil {
		t.Error("federated user authenticated with empty password")
	}
	if got.PasswordHash != "" {
		t.Errorf("federated user has a password hash: %q", got.PasswordHash)
	}
}

func TestResolveIdempotentForSameIdentity(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	first, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Errorf("same identity produced two users: %s vs %s", first.ID, second.ID)
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
}

// SECURITY: an unverified email MUST NOT auto-link to an existing password
// account. This test fails if the email_verified guard is removed (removing it
// would link sub-1 to the existing alice user instead of erroring).
func TestResolveUnverifiedEmailDoesNotLink(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	existing, err := s.CreateUser("alice@example.com", "password123", "Alice")
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "alice@example.com", "Alice G", false, true)
	if err == nil {
		t.Fatalf("unverified email linked/created a user (id=%s); expected rejection", got.ID)
	}
	if n := countFederatedIdentities(t, s); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0 (no link on unverified email)", n)
	}
	// The existing password user must be untouched and have no federated link.
	if _, err := s.FindByFederatedIdentity("google", "sub-1"); err == nil {
		t.Error("a federated link to the existing user was created from an unverified email")
	}
	if u, _ := s.GetUserByEmail("alice@example.com"); u == nil || u.ID != existing.ID {
		t.Error("existing password user was modified")
	}
}

func TestResolveCrossTenantIsolation(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("tenant-A")
	b := NewStore(db).ForTenant("tenant-B")

	// Same Google email, distinct subjects in each tenant scope.
	ua, err := a.ResolveOrCreateFederatedUser("google", "sub-A", "shared@example.com", "Shared", true, true)
	if err != nil {
		t.Fatal(err)
	}
	ub, err := b.ResolveOrCreateFederatedUser("google", "sub-B", "shared@example.com", "Shared", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if ua.ID == ub.ID {
		t.Errorf("same email across tenants resolved to one user id %s", ua.ID)
	}
	if ua.TenantID != "tenant-A" || ub.TenantID != "tenant-B" {
		t.Errorf("tenant scoping wrong: %s / %s", ua.TenantID, ub.TenantID)
	}
	// A's identity must not be visible from B's scope.
	if _, err := b.FindByFederatedIdentity("google", "sub-A"); err == nil {
		t.Error("tenant B resolved tenant A's federated identity")
	}
}

// TestResolveSameIdentityInTwoTenants is the #358 repro: one Google account
// signs in to two tenants and each gets its own user and link.
func TestResolveSameIdentityInTwoTenants(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("a")
	b := NewStore(db).ForTenant("b")

	ua, err := a.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatalf("tenant a: %v", err)
	}
	ub, err := b.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatalf("tenant b: %v", err)
	}
	if ua.ID == ub.ID {
		t.Fatalf("both tenants share user %s", ua.ID)
	}
	if ub.TenantID != "b" {
		t.Errorf("tenant b user tenant_id = %q, want b", ub.TenantID)
	}
	for _, c := range []struct {
		s    *Store
		want string
	}{{a, ua.ID}, {b, ub.ID}} {
		got, err := c.s.FindByFederatedIdentity("google", "sub-1")
		if err != nil {
			t.Fatalf("tenant %s lookup: %v", c.s.tenantID, err)
		}
		if got.ID != c.want {
			t.Errorf("tenant %s resolved sub-1 to %s, want %s", c.s.tenantID, got.ID, c.want)
		}
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM federated_identities WHERE provider = 'google' AND provider_sub = 'sub-1'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("federated_identities rows = %d, want 2", n)
	}
}

func TestLinkSameIdentityTwiceInOneTenantRejected(t *testing.T) {
	s := newTestStore(t).ForTenant("a")
	u1, err := s.CreateUser("one@example.com", "password123", "One")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := s.CreateUser("two@example.com", "password123", "Two")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkFederatedIdentity("google", "sub-1", u1.ID); err != nil {
		t.Fatalf("first link: %v", err)
	}
	err = s.LinkFederatedIdentity("google", "sub-1", u2.ID)
	if !isUniqueViolation(err) {
		t.Fatalf("second link err = %v, want UNIQUE violation", err)
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
}

// --- Registration gate (#351): allowCreate=false blocks only step 3 ---

func TestResolveRefusesCreateWhenNotAllowed(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")

	_, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "new@example.com", "New", true, false)
	if !errors.Is(err, ErrRegistrationDisabled) {
		t.Fatalf("err = %v, want ErrRegistrationDisabled", err)
	}
	if n := countUsers(t, s); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
	if n := countFederatedIdentities(t, s); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
}

func TestResolveSignsInLinkedIdentityWhenCreateNotAllowed(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	first, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, false)
	if err != nil {
		t.Fatalf("linked identity refused: %v", err)
	}
	if got.ID != first.ID {
		t.Errorf("resolved to %s, want %s", got.ID, first.ID)
	}
}

func TestResolveLinksVerifiedEmailWhenCreateNotAllowed(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	existing := createVerifiedUser(t, s, "alice@example.com")
	got, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "alice@example.com", "Alice G", true, false)
	if err != nil {
		t.Fatalf("verified-email link refused: %v", err)
	}
	if got.ID != existing.ID {
		t.Errorf("linked to %s, want %s", got.ID, existing.ID)
	}
	if n := countUsers(t, s); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("federated_identities rows = %d, want 1", n)
	}
}

func TestResolveUnverifiedEmailCollisionWhenCreateNotAllowed(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.CreateUser("alice@example.com", "password123", "Alice"); err != nil {
		t.Fatal(err)
	}
	_, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "alice@example.com", "Mallory", false, false)
	if !errors.Is(err, ErrRegistrationDisabled) {
		t.Fatalf("err = %v, want ErrRegistrationDisabled", err)
	}
	if n := countUsers(t, s); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
	if n := countFederatedIdentities(t, s); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0 (unverified email must never link)", n)
	}
}

// --- Store errors vs. account conflict (#355) ---

func TestResolveUnverifiedEmailCollisionIsAccountConflict(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.CreateUser("alice@example.com", "password123", "Alice"); err != nil {
		t.Fatal(err)
	}
	_, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "alice@example.com", "Mallory", false, true)
	if !errors.Is(err, ErrAccountConflict) {
		t.Fatalf("err = %v, want ErrAccountConflict", err)
	}
}

// Only the users UNIQUE(tenant_id, email) violation is a conflict: a failing
// INSERT for any other reason stays a plain store error, even when its message
// mentions UNIQUE.
func TestResolveOtherInsertFailureIsNotAccountConflict(t *testing.T) {
	s := newTestStore(t).ForTenant("t1")
	if _, err := s.db.Exec(`CREATE TRIGGER users_fail BEFORE INSERT ON users
		BEGIN SELECT RAISE(ABORT, 'UNIQUE lookalike'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "new@example.com", "New", true, true)
	if err == nil {
		t.Fatal("insert failure returned no error")
	}
	if errors.Is(err, ErrAccountConflict) {
		t.Errorf("err = %v, want a store error, not ErrAccountConflict", err)
	}
}

func TestResolveDBFailureIsNotAccountConflict(t *testing.T) {
	db := newTestDB(t)
	s := NewStore(db).ForTenant("t1")
	db.Close()
	_, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "new@example.com", "New", true, true)
	if err == nil {
		t.Fatal("closed DB returned no error")
	}
	if errors.Is(err, ErrAccountConflict) || errors.Is(err, ErrRegistrationDisabled) {
		t.Errorf("err = %v, want a store error", err)
	}
}

// --- Callback HTTP flow ---

// fedEnv wires a FederationHandler against a stubbed Google and an in-memory
// store with a single tenant + client.
type fedEnv struct {
	h        *FederationHandler
	store    *Store
	tenantID string
	clientID string
	redirect string
}

func newFedEnv(t *testing.T, gs *googleStub) *fedEnv {
	t.Helper()
	SetFederationStateKey([]byte("test-state-key"))
	db := newTestDB(t)
	store := NewStore(db)
	tenantID := "tenant-1"
	scoped := store.ForTenant(tenantID)
	client := &Client{Name: "App", RedirectURIs: []string{"https://app.example/cb"}, Public: true}
	if _, err := scoped.AddClient(client); err != nil {
		t.Fatal(err)
	}
	h := &FederationHandler{
		Fed:   gs.federation(),
		Store: store,
		ResolveSlug: func(slug string) (string, error) {
			if slug == "acme" {
				return tenantID, nil
			}
			return "", sql.ErrNoRows
		},
	}
	return &fedEnv{h: h, store: scoped, tenantID: tenantID, clientID: client.ID, redirect: "https://app.example/cb"}
}

func (e *fedEnv) signedState(t *testing.T, exp time.Time) string {
	t.Helper()
	rt := url.Values{}
	rt.Set("client_id", e.clientID)
	rt.Set("redirect_uri", e.redirect)
	rt.Set("state", "app-state-xyz")
	// The fixture client is public, so the app sends PKCE like /authorize demands.
	rt.Set("code_challenge", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
	rt.Set("code_challenge_method", "S256")
	signed, err := signFederationState(federationState{Slug: "acme", ReturnTo: rt.Encode(), Nonce: "n", Exp: exp.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestCallbackHappyPathIssuesAuthCode(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)

	rec := httptest.NewRecorder()
	state := e.signedState(t, time.Now().Add(time.Minute))
	req := callbackRequest(state)
	e.h.Callback(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302; body=%s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Scheme+"://"+loc.Host+loc.Path != e.redirect {
		t.Errorf("redirect host/path = %s", loc.String())
	}
	if loc.Query().Get("code") == "" {
		t.Error("no auth code in redirect")
	}
	if loc.Query().Get("state") != "app-state-xyz" {
		t.Errorf("app state not preserved: %q", loc.Query().Get("state"))
	}
	// The user was provisioned in the resolved tenant.
	if u, _ := e.store.GetUserByEmail("alice@example.com"); u == nil {
		t.Error("federated user not created in tenant")
	}
}

func TestCallbackRejectsTamperedState(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/auth/google/callback?code=abc&state=not-a-valid-state", nil)
	e.h.Callback(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatal("tampered state produced a redirect")
	}
}

func TestCallbackRejectsExpiredState(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec := httptest.NewRecorder()
	state := e.signedState(t, time.Now().Add(-time.Minute))
	req := callbackRequest(state)
	e.h.Callback(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatal("expired state produced a redirect")
	}
}

// buildState signs a callback state carrying arbitrary client_id / redirect_uri
// so tests can drive open-redirect and unknown-client negatives.
func (e *fedEnv) buildState(t *testing.T, clientID, redirectURI string, exp time.Time) string {
	t.Helper()
	rt := url.Values{}
	rt.Set("client_id", clientID)
	rt.Set("redirect_uri", redirectURI)
	rt.Set("state", "app-state-xyz")
	// The fixture client is public, so the app sends PKCE like /authorize demands.
	rt.Set("code_challenge", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
	rt.Set("code_challenge_method", "S256")
	signed, err := signFederationState(federationState{Slug: "acme", ReturnTo: rt.Encode(), Nonce: "n", Exp: exp.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestCallbackRejectsUnregisteredRedirectURI(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec := httptest.NewRecorder()
	state := e.buildState(t, e.clientID, "https://evil.example/cb", time.Now().Add(time.Minute))
	req := callbackRequest(state)
	e.h.Callback(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatalf("unregistered redirect_uri produced a redirect; body=%s", rec.Body.String())
	}
}

func TestCallbackRejectsOpenRedirectLookalike(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec := httptest.NewRecorder()
	// Suffix-match trap: host looks like app.example but is actually app.example.evil.
	state := e.buildState(t, e.clientID, "https://app.example.evil/cb", time.Now().Add(time.Minute))
	req := callbackRequest(state)
	e.h.Callback(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatalf("look-alike redirect_uri produced a redirect; body=%s", rec.Body.String())
	}
}

func TestCallbackRejectsUnknownClientID(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	rec := httptest.NewRecorder()
	state := e.buildState(t, "does-not-exist", e.redirect, time.Now().Add(time.Minute))
	req := callbackRequest(state)
	e.h.Callback(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatalf("unknown client_id produced a redirect; body=%s", rec.Body.String())
	}
}

// --- Callback registration gate (#351) ---

type allowRegistration struct{}

func (allowRegistration) IsRegistrationEnabled(string) (bool, error) { return true, nil }

// tenantPolicy answers per tenant id and records which ids were asked.
type tenantPolicy struct {
	enabled map[string]bool
	asked   []string
}

func (p *tenantPolicy) IsRegistrationEnabled(tenantID string) (bool, error) {
	p.asked = append(p.asked, tenantID)
	return p.enabled[tenantID], nil
}

func countAuthCodes(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM auth_codes WHERE tenant_id = ?", s.tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// withAuditLog attaches a fresh audit log to e's handler.
func (e *fedEnv) withAuditLog(t *testing.T) *audit.Log {
	t.Helper()
	log, err := audit.NewLog(e.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	e.h.AuditLog = log
	return log
}

func auditCount(t *testing.T, log *audit.Log, tenantID string, action audit.Action) int {
	t.Helper()
	entries, err := log.Query(tenantID, string(action), 10)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// callback runs one Google callback against e and returns the recorder.
func (e *fedEnv) callback(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return e.callbackWithState(t, e.signedState(t, time.Now().Add(time.Minute)))
}

func (e *fedEnv) callbackWithState(t *testing.T, state string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.h.Callback(rec, callbackRequest(state))
	return rec
}

func assertRedirectWithCode(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302; body=%s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("code") == "" {
		t.Error("no auth code in redirect")
	}
}

func TestCallbackRegistrationDisabledRefusesNewUser(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = denyRegistration{}

	rec := e.callback(t)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "registration_disabled" {
		t.Errorf("error = %q, want registration_disabled", body["error"])
	}
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "code=") {
		t.Errorf("auth code issued despite refusal: %s", loc)
	}
	if n := countUsers(t, e.store); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if n := countAuthCodes(t, e.store); n != 0 {
		t.Errorf("auth_codes rows = %d, want 0", n)
	}
}

func TestCallbackRegistrationGateAsksResolvedTenant(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	// Another tenant has registration on; it must not unlock this one.
	policy := &tenantPolicy{enabled: map[string]bool{"tenant-other": true}}
	e.h.Registration = policy

	if rec := e.callback(t); rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if len(policy.asked) != 1 || policy.asked[0] != e.tenantID {
		t.Errorf("policy asked for %v, want [%s]", policy.asked, e.tenantID)
	}

	policy.enabled[e.tenantID] = true
	assertRedirectWithCode(t, e.callback(t))
}

func TestCallbackRegistrationDisabledUnverifiedEmailCollision(t *testing.T) {
	claims := validGoogleClaims()
	claims["email_verified"] = false
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	if _, err := e.store.CreateUser("alice@example.com", "password123", "Alice"); err != nil {
		t.Fatal(err)
	}
	e.h.Registration = denyRegistration{}

	// Refused before the UNIQUE(tenant_id, email) insert, so 403 instead of
	// the 409 account_conflict an open tenant answers.
	if rec := e.callback(t); rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if n := countUsers(t, e.store); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
}

func TestCallbackRegistrationDisabledSignsInLinkedIdentity(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	if _, err := e.store.CreateFederatedUser("google", "google-sub-123", "alice@example.com", "Alice", true); err != nil {
		t.Fatal(err)
	}
	e.h.Registration = denyRegistration{}
	log := e.withAuditLog(t)

	assertRedirectWithCode(t, e.callback(t))
	if n := countUsers(t, e.store); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
	if n := auditCount(t, log, e.tenantID, audit.ActionLoginSuccess); n != 1 {
		t.Errorf("login_success entries = %d, want 1", n)
	}
	if n := auditCount(t, log, e.tenantID, audit.ActionLoginFailed); n != 0 {
		t.Errorf("login_failed entries = %d, want 0", n)
	}
}

func TestCallbackRegistrationDisabledLinksVerifiedEmailToPasswordUser(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	existing := createVerifiedUser(t, e.store, "alice@example.com")
	e.h.Registration = denyRegistration{}

	assertRedirectWithCode(t, e.callback(t))
	if n := countUsers(t, e.store); n != 1 {
		t.Errorf("users = %d, want 1 (link only)", n)
	}
	linked, err := e.store.FindByFederatedIdentity("google", "google-sub-123")
	if err != nil {
		t.Fatalf("identity not linked: %v", err)
	}
	if linked.ID != existing.ID {
		t.Errorf("linked to %s, want %s", linked.ID, existing.ID)
	}
}

// linkInOtherTenant links the stub's Google identity to a user in a second
// tenant on e's database and returns that tenant's store.
func (e *fedEnv) linkInOtherTenant(t *testing.T) *Store {
	t.Helper()
	other := NewStore(e.store.DB()).ForTenant("tenant-other")
	if _, err := other.CreateFederatedUser("google", "google-sub-123", "alice@example.com", "Alice", true); err != nil {
		t.Fatal(err)
	}
	return other
}

func federatedRows(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query("SELECT provider || '|' || provider_sub || '|' || user_id || '|' || created_at FROM federated_identities WHERE tenant_id = ? ORDER BY 1", s.tenantID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// An identity linked only in another tenant must look unknown here (#358).
func TestCallbackIdentityLinkedElsewhereRegistrationDisabled(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	other := e.linkInOtherTenant(t)
	before := federatedRows(t, other)
	e.h.Registration = denyRegistration{}

	rec := e.callback(t)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "registration_disabled" {
		t.Errorf("error = %q, want registration_disabled", body["error"])
	}
	if n := countUsers(t, e.store); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if after := federatedRows(t, other); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Errorf("other tenant rows changed: %v -> %v", before, after)
	}
	if n := countUsers(t, other); n != 1 {
		t.Errorf("other tenant users = %d, want 1", n)
	}
}

func TestCallbackIdentityLinkedElsewhereRegistrationEnabled(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	other := e.linkInOtherTenant(t)
	otherUser, err := other.FindByFederatedIdentity("google", "google-sub-123")
	if err != nil {
		t.Fatal(err)
	}
	e.h.Registration = allowRegistration{}

	assertRedirectWithCode(t, e.callback(t))

	u, err := e.store.FindByFederatedIdentity("google", "google-sub-123")
	if err != nil {
		t.Fatalf("identity not linked in tenant: %v", err)
	}
	if u.ID == otherUser.ID || u.TenantID != e.tenantID {
		t.Errorf("tenant user = %s/%s, want own user in %s", u.ID, u.TenantID, e.tenantID)
	}
	if n := countFederatedIdentities(t, other); n != 1 {
		t.Errorf("other tenant federated rows = %d, want 1", n)
	}
}

func TestCallbackRegistrationEnabledCreatesUser(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}

	assertRedirectWithCode(t, e.callback(t))
	if u, _ := e.store.GetUserByEmail("alice@example.com"); u == nil {
		t.Error("federated user not created")
	}
}

func TestCallbackNilRegistrationCreatesUser(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = nil

	assertRedirectWithCode(t, e.callback(t))
	if u, _ := e.store.GetUserByEmail("alice@example.com"); u == nil {
		t.Error("federated user not created")
	}
}

func TestCallbackRegistrationDisabledWritesAuditEntry(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	log := e.withAuditLog(t)
	e.h.Registration = denyRegistration{}

	if rec := e.callback(t); rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	entries, err := log.Query(e.tenantID, string(audit.ActionLoginFailed), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("login_failed entries = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.Result != audit.ResultFailure {
		t.Errorf("result = %q, want failure", got.Result)
	}
	if got.Detail != "provider=google reason=registration_disabled" {
		t.Errorf("detail = %q", got.Detail)
	}
	if got.TenantID != e.tenantID {
		t.Errorf("tenant = %q, want %q", got.TenantID, e.tenantID)
	}
	if got.Actor != "alice@example.com" || got.Target != "alice@example.com" {
		t.Errorf("actor/target = %q/%q, want the Google email", got.Actor, got.Target)
	}
	if n := auditCount(t, log, e.tenantID, audit.ActionLoginSuccess); n != 0 {
		t.Errorf("login_success entries = %d, want 0", n)
	}
}

// --- Feature flag ---

func TestFederationDisabledReturns404(t *testing.T) {
	h := &FederationHandler{Fed: nil} // no Google client configured
	if h.Enabled() {
		t.Fatal("Enabled() true with nil Fed")
	}
	for _, path := range []string{"/auth/google/start", "/auth/google/callback"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if strings.HasSuffix(path, "start") {
			h.Start(rec, req)
		} else {
			h.Callback(rec, req)
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 when disabled", path, rec.Code)
		}
	}

	// Empty client id is also inert.
	h2 := &FederationHandler{Fed: &Federation{ClientID: ""}}
	if h2.Enabled() {
		t.Error("Enabled() true with empty client id")
	}
}

func TestAuthorizeButtonHiddenWhenDisabled(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.GoogleLoginEnabled = false
	q := appQuery(t, env)
	q.Set("redirect_uri", "https://app/cb")
	resp := doReq(t, env, "GET", "/authorize?"+q.Encode(), "", "")
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	if strings.Contains(body, "Mit Google anmelden") {
		t.Error("Google button rendered when GoogleLoginEnabled is false")
	}
}

func TestAuthorizeButtonShownWhenEnabled(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.GoogleLoginEnabled = true
	q := appQuery(t, env)
	q.Set("redirect_uri", "https://app/cb")
	resp := doReq(t, env, "GET", "/authorize?"+q.Encode(), "", "")
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	if !strings.Contains(body, "Mit Google anmelden") {
		t.Error("Google button not rendered when GoogleLoginEnabled is true")
	}
	if !strings.Contains(body, "/google/start") {
		t.Error("Google button does not link to /google/start")
	}
}

// The app's re-authentication demand reaches /google/start (#360).
func TestAuthorizeButtonCarriesPromptAndMaxAge(t *testing.T) {
	env := newHandlerEnv(t)
	env.h.GoogleLoginEnabled = true
	q := appQuery(t, env)
	q.Set("prompt", "login")
	q.Set("max_age", "300")
	resp := doReq(t, env, "GET", "/authorize?"+q.Encode(), "", "")
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	m := regexp.MustCompile(`class="google" href="([^"]+)"`).FindSubmatch(bodyBytes)
	if m == nil {
		t.Fatal("no Google button")
	}
	link, err := url.Parse(html.UnescapeString(string(m[1])))
	if err != nil {
		t.Fatal(err)
	}
	if got := link.Query(); got.Get("prompt") != "login" || got.Get("max_age") != "300" {
		t.Errorf("Google button query = %v, want prompt=login max_age=300", got)
	}
}

// --- Callback: infrastructure failures are server errors (#355) ---

func assertServerError(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "server_error" {
		t.Errorf("error = %q, want server_error", body["error"])
	}
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "code=") {
		t.Errorf("auth code issued despite failure: %s", loc)
	}
}

func TestCallbackPolicyErrorIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = failingRegistration{}
	auditLog := e.withAuditLog(t)
	logs := captureLog(t)

	assertServerError(t, e.callback(t))

	want := "registration policy tenant=" + e.tenantID + ": database is locked"
	if !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want it to contain %q", logs.String(), want)
	}
	if n := countUsers(t, e.store); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
	if n := countAuthCodes(t, e.store); n != 0 {
		t.Errorf("auth_codes rows = %d, want 0", n)
	}
	if n := auditCount(t, auditLog, e.tenantID, audit.ActionLoginFailed); n != 0 {
		t.Errorf("login_failed entries = %d, want 0 (no registration_disabled blame)", n)
	}
}

func TestCallbackRegistrationEnabledUnverifiedEmailCollisionIsConflict(t *testing.T) {
	claims := validGoogleClaims()
	claims["email_verified"] = false
	gs := newGoogleStub(t, claims)
	e := newFedEnv(t, gs)
	if _, err := e.store.CreateUser("alice@example.com", "password123", "Alice"); err != nil {
		t.Fatal(err)
	}
	e.h.Registration = allowRegistration{}

	rec := e.callback(t)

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
	if n := countUsers(t, e.store); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
}

func TestCallbackStoreFailureIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	logs := captureLog(t)
	// The client lookup runs first (#360), so only the identity table fails.
	if _, err := e.store.db.Exec("DROP TABLE federated_identities"); err != nil {
		t.Fatal(err)
	}

	assertServerError(t, e.callback(t))

	want := "tenant=" + e.tenantID
	if !strings.Contains(logs.String(), "resolve federated user") || !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want a resolve failure line for %s", logs.String(), want)
	}
}

// A users INSERT that fails for a reason other than the email collision must
// not pose as an account conflict.
func TestCallbackInsertFailureIsServerError(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.h.Registration = allowRegistration{}
	if _, err := e.store.db.Exec(`CREATE TRIGGER users_fail BEFORE INSERT ON users
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	assertServerError(t, e.callback(t))

	if !strings.Contains(logs.String(), "resolve federated user") {
		t.Errorf("log = %q, want a resolve failure line", logs.String())
	}
	if n := countUsers(t, e.store); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}
}

// --- Deleting a user removes their identity links (#397) ---

// TestDeleteUserRemovesFederatedLinks is the #397 repro: after an admin
// deletes a linked user, the same Google account resolves to a new user
// instead of failing on the stale link.
func TestDeleteUserRemovesFederatedLinks(t *testing.T) {
	db := newTestDB(t)
	a := NewStore(db).ForTenant("a")
	b := NewStore(db).ForTenant("b")

	u, err := a.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveOrCreateFederatedUser("google", "sub-2", "y@example.com", "Y", true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true); err != nil {
		t.Fatal(err)
	}
	otherA := federatedRows(t, a)[1:]
	beforeB := federatedRows(t, b)

	if err := a.DeleteUser(u.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM federated_identities WHERE user_id = ?", u.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("links of deleted user = %d, want 0", n)
	}
	if got := federatedRows(t, a); strings.Join(got, ",") != strings.Join(otherA, ",") {
		t.Errorf("other user's links in tenant a: %v, want %v", got, otherA)
	}
	if got := federatedRows(t, b); strings.Join(got, ",") != strings.Join(beforeB, ",") {
		t.Errorf("tenant b links changed: %v -> %v", beforeB, got)
	}

	again, err := a.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatalf("resolve after delete: %v", err)
	}
	if again.ID == u.ID || again.TenantID != "a" {
		t.Errorf("resolved %s/%s, want a new user in tenant a", again.ID, again.TenantID)
	}
	linked, err := a.FindByFederatedIdentity("google", "sub-1")
	if err != nil || linked.ID != again.ID {
		t.Errorf("sub-1 linked to %v (err %v), want %s", linked, err, again.ID)
	}
}

// A failure while ending the sessions rolls back the whole delete.
func TestDeleteUserRollsBackLinksOnSessionFailure(t *testing.T) {
	s := newTestStore(t).ForTenant("a")
	u, err := s.ResolveOrCreateFederatedUser("google", "sub-1", "x@example.com", "X", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DROP TABLE sessions"); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteUser(u.ID); err == nil {
		t.Fatal("delete succeeded without a sessions table")
	}

	if _, err := s.GetUserByID(u.ID); err != nil {
		t.Errorf("user gone after failed delete: %v", err)
	}
	if n := countFederatedIdentities(t, s); n != 1 {
		t.Errorf("links after failed delete = %d, want 1", n)
	}
}

// signInThenDelete links the stub's Google account to a tenant user through
// the callback, then deletes that user as an admin would.
func (e *fedEnv) signInThenDelete(t *testing.T) {
	t.Helper()
	e.h.Registration = allowRegistration{}
	assertRedirectWithCode(t, e.callback(t))
	u, err := e.store.FindByFederatedIdentity("google", "google-sub-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCallbackAfterUserDeletedRegistrationEnabled(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.signInThenDelete(t)

	assertRedirectWithCode(t, e.callback(t))

	if _, err := e.store.FindByFederatedIdentity("google", "google-sub-123"); err != nil {
		t.Errorf("identity not linked to a new user: %v", err)
	}
	if n := countUsers(t, e.store); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
}

func TestCallbackAfterUserDeletedRegistrationDisabled(t *testing.T) {
	gs := newGoogleStub(t, validGoogleClaims())
	e := newFedEnv(t, gs)
	e.signInThenDelete(t)
	e.h.Registration = denyRegistration{}

	rec := e.callback(t)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
	}
	if body["error"] != "registration_disabled" {
		t.Errorf("error = %q, want registration_disabled", body["error"])
	}
	if n := countFederatedIdentities(t, e.store); n != 0 {
		t.Errorf("federated_identities rows = %d, want 0", n)
	}
}

func TestDeleteOrphanedFederatedIdentitiesMissingTable(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec("DROP TABLE federated_identities"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOrphanedFederatedIdentities(db); err != nil {
		t.Errorf("missing table: %v, want no-op", err)
	}
}
