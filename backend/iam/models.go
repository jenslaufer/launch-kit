package iam

import "time"

type User struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	Name         string    `json:"name"`
	Role         string    `json:"role"`
	CreatedAt    time.Time `json:"created_at"`
	// EmailVerified records that the user proved they own Email (#430). Only
	// verified users take a Google sign-in by email. Not part of the JSON.
	EmailVerified bool `json:"-"`
	// Service marks a client acting through a platform capability (#35): ID is
	// the client id, Name the client name, Email empty. Never a users row.
	Service bool `json:"-"`
}

// ActorName names the user in audit entries: the email, or "client:" and the
// client name for a service principal, so a client named like an email never
// passes for that person.
func (u *User) ActorName() string {
	if u.Service {
		return "client:" + u.Name
	}
	return u.Email
}

type Client struct {
	ID           string   `json:"client_id"`
	TenantID     string   `json:"tenant_id"`
	SecretHash   string   `json:"-"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirect_uris"`
	// Public marks a client as token_endpoint_auth_method=none (no client_secret).
	// Confidential clients (default) must authenticate via client_secret on every
	// token request regardless of PKCE — see #216.
	Public bool `json:"public"`
	// CanCreateTenants grants the platform-tenant client_credentials token the
	// "tenant:create" capability (#228). Never grants delete or export.
	CanCreateTenants bool `json:"can_create_tenants"`
	// CanUseAdminAPI lets the client's client_credentials tokens call the
	// tenant's admin API (marketing, branding). Off for new clients; checked
	// against the stored client on every request, so revoking it works at once.
	CanUseAdminAPI bool `json:"can_use_admin_api"`
	// PostLogoutRedirectURIs are the exact URIs /logout may send the browser
	// back to (OIDC RP-Initiated Logout, #353).
	PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris"`
	// APIKeyScopes are the scopes a user may give a personal API key of this
	// client (#50). Empty = the client offers no keys. Confidential only.
	APIKeyScopes []string  `json:"api_key_scopes"`
	CreatedAt    time.Time `json:"created_at"`
}

type AuthCode struct {
	Code                string
	ClientID            string
	UserID              string
	RedirectURI         string
	Scope               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
	Used                bool
	AuthTime            int64  // Unix time of the sign-in (OIDC auth_time), 0 = unknown
	SessionID           string // id_hash of the SSO session that minted the code, "" = none
}

type RefreshToken struct {
	Token     string
	ClientID  string
	UserID    string
	Scope     string
	ExpiresAt time.Time
	Revoked   bool
	AuthTime  int64  // carried from the auth code so refreshed ID tokens keep it
	SessionID string // SSO session it was issued under; logout revokes it (#353)
}

type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
}

type ErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

type UserInfoResponse struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Role          string `json:"role"`
}

type ClientCreateResponse struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirect_uris"`
	Public       bool     `json:"public,omitempty"`

	CanCreateTenants       bool     `json:"can_create_tenants"`
	CanUseAdminAPI         bool     `json:"can_use_admin_api"`
	PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris"`
	APIKeyScopes           []string `json:"api_key_scopes"`
}

type OIDCDiscovery struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	UserinfoEndpoint                  string   `json:"userinfo_endpoint"`
	JwksURI                           string   `json:"jwks_uri"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	IntrospectionEndpoint             string   `json:"introspection_endpoint"`
	IntrospectionAuthMethods          []string `json:"introspection_endpoint_auth_methods_supported"`
	EndSessionEndpoint                string   `json:"end_session_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ScopesSupported                   []string `json:"scopes_supported"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	SubjectTypesSupported             []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported  []string `json:"id_token_signing_alg_values_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ClaimsSupported                   []string `json:"claims_supported"`
}
