package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func newTestTokenService(t *testing.T) *TokenService {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return NewTokenService(key, "http://test-issuer")
}

func TestCreateAccessToken(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, err := ts.CreateAccessToken(user, "test-audience", "")
	if err != nil {
		t.Fatal(err)
	}
	if token == "" {
		t.Error("token is empty")
	}
}

func TestValidateAccessToken(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "admin"}

	token, _ := ts.CreateAccessToken(user, "aud", "")
	claims, err := ts.ValidateAccessToken(token, "")
	if err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "u1" {
		t.Errorf("sub = %v", claims["sub"])
	}
	if claims["email"] != "test@example.com" {
		t.Errorf("email = %v", claims["email"])
	}
	if claims["role"] != "admin" {
		t.Errorf("role = %v", claims["role"])
	}
	if claims["iss"] != "http://test-issuer" {
		t.Errorf("iss = %v", claims["iss"])
	}
}

func TestValidateAccessTokenInvalid(t *testing.T) {
	ts := newTestTokenService(t)

	_, err := ts.ValidateAccessToken("invalid.token.string", "")
	if err == nil {
		t.Error("expected error for invalid token")
	}
}

func TestValidateAccessTokenWrongKey(t *testing.T) {
	ts1 := newTestTokenService(t)
	ts2 := newTestTokenService(t)

	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}
	token, _ := ts1.CreateAccessToken(user, "aud", "")

	_, err := ts2.ValidateAccessToken(token, "")
	if err == nil {
		t.Error("expected error for token signed with different key")
	}
}

func TestCreateIDToken(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, err := ts.CreateIDToken(user, "aud", "nonce123", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if token == "" {
		t.Error("token is empty")
	}

	claims, err := ts.ParseIDTokenHint(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims["nonce"] != "nonce123" {
		t.Errorf("nonce = %v", claims["nonce"])
	}
}

func TestCreateIDTokenWithoutNonce(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, _ := ts.CreateIDToken(user, "aud", "", "", 0)
	claims, err := ts.ParseIDTokenHint(token)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := claims["nonce"]; ok {
		t.Error("nonce should not be present when empty")
	}
}

func TestJWKS(t *testing.T) {
	ts := newTestTokenService(t)

	jwks := ts.JWKS()
	keys, ok := jwks["keys"].([]map[string]interface{})
	if !ok || len(keys) != 1 {
		t.Fatal("expected 1 key in JWKS")
	}
	key := keys[0]
	if key["kty"] != "RSA" {
		t.Errorf("kty = %v", key["kty"])
	}
	if key["alg"] != "RS256" {
		t.Errorf("alg = %v", key["alg"])
	}
	if key["kid"] != "main" {
		t.Errorf("kid = %v", key["kid"])
	}
	if key["n"] == nil || key["n"] == "" {
		t.Error("n is empty")
	}
	if key["e"] == nil || key["e"] == "" {
		t.Error("e is empty")
	}
}

func TestJWKSBytes(t *testing.T) {
	ts := newTestTokenService(t)

	data, err := ts.JWKSBytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Error("empty JWKS bytes")
	}
}

func TestVerifyPKCE(t *testing.T) {
	verifier := "test-code-verifier-string"
	h := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(h[:])

	if !VerifyPKCE(verifier, challenge, "S256") {
		t.Error("valid PKCE rejected")
	}
}

func TestVerifyPKCEWrongVerifier(t *testing.T) {
	h := sha256.Sum256([]byte("correct-verifier"))
	challenge := base64.RawURLEncoding.EncodeToString(h[:])

	if VerifyPKCE("wrong-verifier", challenge, "S256") {
		t.Error("invalid PKCE accepted")
	}
}

func TestVerifyPKCEUnsupportedMethod(t *testing.T) {
	if VerifyPKCE("verifier", "challenge", "plain") {
		t.Error("unsupported method should return false")
	}
}

// --- M-2: Audience (aud) claim validation ---

func TestAccessTokenContainsAudClaim(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, err := ts.CreateAccessToken(user, "my-client-id", "")
	if err != nil {
		t.Fatal(err)
	}

	claims, err := ts.ValidateAccessToken(token, "my-client-id")
	if err != nil {
		t.Fatal(err)
	}
	aud, ok := claims["aud"].(string)
	if !ok || aud != "my-client-id" {
		t.Errorf("aud = %v, want my-client-id", claims["aud"])
	}
}

func TestValidateAccessTokenAudienceMatch(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, _ := ts.CreateAccessToken(user, "client-a", "")
	_, err := ts.ValidateAccessToken(token, "client-a")
	if err != nil {
		t.Errorf("expected valid token, got error: %v", err)
	}
}

func TestValidateAccessTokenAudienceMismatch(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, _ := ts.CreateAccessToken(user, "client-a", "")
	_, err := ts.ValidateAccessToken(token, "client-b")
	if err == nil {
		t.Error("expected error: token audience client-a should not match expected client-b")
	}
}

func TestValidateAccessTokenEmptyAudienceSkipsCheck(t *testing.T) {
	ts := newTestTokenService(t)
	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}

	token, _ := ts.CreateAccessToken(user, "any-client", "")
	_, err := ts.ValidateAccessToken(token, "")
	if err != nil {
		t.Errorf("empty expectedAudience should skip aud check, got error: %v", err)
	}
}

// --- M-1: Issuer validation ---

// --- CreateServiceToken ---

func TestCreateServiceTokenClaims(t *testing.T) {
	ts := newTestTokenService(t)

	token, err := ts.CreateServiceToken("my-client", "my-audience", "tenant-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	claims, err := ts.ValidateAccessToken(token, "my-audience")
	if err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "my-client" {
		t.Errorf("sub = %v, want my-client", claims["sub"])
	}
	if claims["aud"] != "my-audience" {
		t.Errorf("aud = %v, want my-audience", claims["aud"])
	}
	if claims["tid"] != "tenant-1" {
		t.Errorf("tid = %v, want tenant-1", claims["tid"])
	}
	if claims["type"] != "client_credentials" {
		t.Errorf("type = %v, want client_credentials", claims["type"])
	}
	if claims["iss"] != "http://test-issuer" {
		t.Errorf("iss = %v, want http://test-issuer", claims["iss"])
	}
}

func TestCreateServiceTokenExpiry(t *testing.T) {
	ts := newTestTokenService(t)

	token, err := ts.CreateServiceToken("c1", "aud", "t1", nil)
	if err != nil {
		t.Fatal(err)
	}

	claims, err := ts.ValidateAccessToken(token, "aud")
	if err != nil {
		t.Fatal(err)
	}

	exp, ok := claims["exp"].(float64)
	if !ok {
		t.Fatal("exp claim missing or not a number")
	}
	iat, ok := claims["iat"].(float64)
	if !ok {
		t.Fatal("iat claim missing or not a number")
	}
	diff := exp - iat
	if diff != 3600 {
		t.Errorf("token lifetime = %v seconds, want 3600", diff)
	}
}

func TestCreateServiceTokenSignedRS256WithKid(t *testing.T) {
	ts := newTestTokenService(t)

	tokenStr, err := ts.CreateServiceToken("c1", "aud", "t1", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Parse without validation to check header
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		t.Fatal("token does not have 3 parts")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var header map[string]interface{}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "RS256" {
		t.Errorf("alg = %v, want RS256", header["alg"])
	}
	if header["kid"] != "main" {
		t.Errorf("kid = %v, want main", header["kid"])
	}
}

func TestCreateServiceTokenRoundTrip(t *testing.T) {
	ts := newTestTokenService(t)

	tokenStr, err := ts.CreateServiceToken("c1", "aud", "t1", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = ts.ValidateAccessToken(tokenStr, "aud")
	if err != nil {
		t.Errorf("service token failed round-trip validation: %v", err)
	}
}

// --- M-1: Issuer validation ---

func TestValidateAccessTokenWrongIssuer(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tsA := NewTokenService(key, "http://issuer-a")
	tsB := NewTokenService(key, "http://issuer-b") // same key, different issuer

	user := &User{ID: "u1", Email: "test@example.com", Name: "Test", Role: "user"}
	token, _ := tsA.CreateAccessToken(user, "aud", "")

	_, err := tsB.ValidateAccessToken(token, "")
	if err == nil {
		t.Error("expected error: token issuer doesn't match validator issuer")
	}
}

// --- Security negatives: alg=none, alg-confusion (HS256+public key), expired ---

func TestValidateAccessToken_RejectsAlgNone(t *testing.T) {
	ts := newTestTokenService(t)

	header := map[string]interface{}{"alg": "none", "typ": "JWT"}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]interface{}{
		"sub":   "u1",
		"iss":   "http://test-issuer",
		"aud":   "aud",
		"email": "test@example.com",
		"name":  "Test",
		"role":  "user",
		"iat":   time.Now().Unix(),
		"exp":   time.Now().Add(time.Hour).Unix(),
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)
	// alg=none: empty signature; still three parts joined by "."
	tokenStr := headerB64 + "." + claimsB64 + "."

	if _, err := ts.ValidateAccessToken(tokenStr, ""); err == nil {
		t.Fatal("alg=none token accepted; RS256 allow-list not enforced")
	}
}

func TestValidateAccessToken_RejectsHS256WithPublicKey(t *testing.T) {
	ts := newTestTokenService(t)
	pub := &ts.privateKey.PublicKey

	derBytes, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: derBytes})

	claims := jwt.MapClaims{
		"sub":   "u1",
		"iss":   "http://test-issuer",
		"aud":   "aud",
		"email": "test@example.com",
		"name":  "Test",
		"role":  "user",
		"iat":   time.Now().Unix(),
		"exp":   time.Now().Add(time.Hour).Unix(),
	}

	cases := map[string][]byte{
		"PEM": pemBytes,
		"DER": derBytes,
	}
	for name, secret := range cases {
		t.Run(name, func(t *testing.T) {
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
			signed, err := tok.SignedString(secret)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ts.ValidateAccessToken(signed, ""); err == nil {
				t.Fatalf("HS256-signed token with public key (%s) accepted; alg-confusion guard bypassed", name)
			}
		})
	}
}

func TestValidateAccessToken_RejectsExpired(t *testing.T) {
	ts := newTestTokenService(t)

	now := time.Now()
	claims := jwt.MapClaims{
		"sub":   "u1",
		"iss":   "http://test-issuer",
		"aud":   "aud",
		"email": "test@example.com",
		"name":  "Test",
		"role":  "user",
		"iat":   now.Add(-2 * time.Hour).Unix(),
		"exp":   now.Add(-time.Hour).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "main"
	signed, err := tok.SignedString(ts.privateKey)
	if err != nil {
		t.Fatal(err)
	}

	_, err = ts.ValidateAccessToken(signed, "")
	if err == nil {
		t.Fatal("expired token accepted")
	}
	if !errors.Is(err, jwt.ErrTokenExpired) {
		t.Errorf("expected jwt.ErrTokenExpired, got %v", err)
	}
}
