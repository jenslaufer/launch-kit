package iam

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type TokenService struct {
	privateKey *rsa.PrivateKey
	issuer     string
}

func (ts *TokenService) Issuer() string { return ts.issuer }

func NewTokenService(key *rsa.PrivateKey, issuer string) *TokenService {
	return &TokenService{privateKey: key, issuer: issuer}
}

func (ts *TokenService) CreateAccessToken(user *User, audience string, tenantID string) (string, error) {
	now := time.Now().UTC()
	claims := jwt.MapClaims{
		"sub":   user.ID,
		"iss":   ts.issuer,
		"aud":   audience,
		"exp":   now.Add(1 * time.Hour).Unix(),
		"iat":   now.Unix(),
		"email": user.Email,
		"name":  user.Name,
		"role":  user.Role,
		"tid":   tenantID,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "main"
	return token.SignedString(ts.privateKey)
}

// CreateServiceToken mints a client_credentials access token. caps adds the
// optional "caps" claim (#228) — pass nil for a no-capability token.
func (ts *TokenService) CreateServiceToken(clientID, audience, tenantID string, caps []string) (string, error) {
	now := time.Now().UTC()
	claims := jwt.MapClaims{
		"sub":  clientID,
		"iss":  ts.issuer,
		"aud":  audience,
		"exp":  now.Add(1 * time.Hour).Unix(),
		"iat":  now.Unix(),
		"tid":  tenantID,
		"type": "client_credentials",
	}
	if len(caps) > 0 {
		claims["caps"] = caps
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "main"
	return token.SignedString(ts.privateKey)
}

// idTokenUse marks ID tokens (#353). Access and ID tokens otherwise carry the
// same claims (sub, iss, aud = client_id, tid, ...), so only this claim keeps
// an access token from passing as id_token_hint and an ID token from passing
// as bearer token.
const idTokenUse = "id"

// ErrNotIDToken rejects an id_token_hint that is no ID token of this issuer.
var ErrNotIDToken = errors.New("not an id token of this issuer")

// ErrIDTokenAsBearer rejects an ID token presented as API credential (#362).
var ErrIDTokenAsBearer = errors.New("id token is no access token")

// CreateIDToken mints an ID token. authTime is the Unix time the user signed
// in (OIDC auth_time); 0 (a token issued before #352) omits the claim.
func (ts *TokenService) CreateIDToken(user *User, audience, nonce string, tenantID string, authTime int64) (string, error) {
	return ts.CreateIDTokenAMR(user, audience, nonce, tenantID, authTime, nil)
}

// Authentication method references (RFC 8176) of a sign-in, the ID token's
// amr claim (#33).
var (
	amrTOTP      = []string{"pwd", "otp"}
	amrFederated = []string{"fed"}
)

// CreateIDTokenAMR is CreateIDToken with the amr claim: how the user signed
// in, e.g. ["pwd"], ["pwd","otp"] or ["fed"]. Empty omits the claim.
func (ts *TokenService) CreateIDTokenAMR(user *User, audience, nonce string, tenantID string, authTime int64, amr []string) (string, error) {
	now := time.Now().UTC()
	claims := jwt.MapClaims{
		"sub":   user.ID,
		"iss":   ts.issuer,
		"aud":   audience,
		"exp":   now.Add(1 * time.Hour).Unix(),
		"iat":   now.Unix(),
		"email": user.Email,
		"name":  user.Name,
		"role":  user.Role,
		"tid":   tenantID,

		"email_verified": user.EmailVerified,
		"token_use":      idTokenUse,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if authTime > 0 {
		claims["auth_time"] = authTime
	}
	if len(amr) > 0 {
		claims["amr"] = amr
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "main"
	return token.SignedString(ts.privateKey)
}

// ValidateAccessToken verifies a Bearer token: RS256 with this key, iss,
// expiry and, when given, aud. ID tokens fail with ErrIDTokenAsBearer.
func (ts *TokenService) ValidateAccessToken(tokenString string, expectedAudience string) (jwt.MapClaims, error) {
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(ts.issuer),
	}
	if expectedAudience != "" {
		opts = append(opts, jwt.WithAudience(expectedAudience))
	}

	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		return &ts.privateKey.PublicKey, nil
	}, opts...)
	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return nil, jwt.ErrSignatureInvalid
	}
	if use, _ := claims["token_use"].(string); use == idTokenUse {
		return nil, ErrIDTokenAsBearer
	}
	return claims, nil
}

// ParseIDTokenHint verifies an id_token_hint (OIDC RP-Initiated Logout §2):
// RS256 signature with this key, iss and the ID token marker. Unlike
// ValidateAccessToken it accepts expired tokens: a hint may be expired. The
// caller checks aud and tid.
func (ts *TokenService) ParseIDTokenHint(raw string) (jwt.MapClaims, error) {
	token, err := jwt.Parse(raw, func(*jwt.Token) (interface{}, error) {
		return &ts.privateKey.PublicKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithoutClaimsValidation())
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return nil, ErrNotIDToken
	}
	iss, _ := claims["iss"].(string)
	use, _ := claims["token_use"].(string)
	if iss != ts.issuer || use != idTokenUse {
		return nil, ErrNotIDToken
	}
	return claims, nil
}

// JWKS returns the JSON Web Key Set containing the public key.
func (ts *TokenService) JWKS() map[string]interface{} {
	pub := &ts.privateKey.PublicKey
	return map[string]interface{}{
		"keys": []map[string]interface{}{
			{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": "main",
				"n":   base64URLEncode(pub.N.Bytes()),
				"e":   base64URLEncode(big.NewInt(int64(pub.E)).Bytes()),
			},
		},
	}
}

func base64URLEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// VerifyPKCE verifies the code_verifier against the stored code_challenge using S256.
func VerifyPKCE(codeVerifier, codeChallenge, method string) bool {
	if method != "S256" {
		return false
	}
	h := sha256.Sum256([]byte(codeVerifier))
	computed := base64.RawURLEncoding.EncodeToString(h[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(codeChallenge)) == 1
}

// JWKSBytes returns the JWKS as JSON bytes.
func (ts *TokenService) JWKSBytes() ([]byte, error) {
	return json.Marshal(ts.JWKS())
}
