package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type Store struct {
	db            *sql.DB
	tenantID      string
	encryptionKey string
	breach        *http.Client // nil: PASSWORD_BREACH_CHECK is off
}

func NewStore(db *sql.DB) *Store {
	// The two-factor tables belong to this package (#33); every store finds
	// them, also on a database migrate() did not build.
	if db != nil {
		if err := EnsureTwoFactorSchema(db); err != nil {
			log.Printf("[iam.store] two-factor schema: %v", err)
		}
		if err := EnsureClientCapabilitySchema(db); err != nil {
			log.Printf("[iam.store] client capability schema: %v", err)
		}
		if err := EnsureAPIKeySchema(db); err != nil {
			log.Printf("[iam.store] API key schema: %v", err)
		}
	}
	return &Store{db: db}
}

// ForTenant returns a copy of the store scoped to the given tenant.
func (s *Store) ForTenant(tenantID string) *Store {
	return &Store{db: s.db, tenantID: tenantID, encryptionKey: s.encryptionKey, breach: s.breach}
}

// SetEncryptionKey sets the passphrase used to encrypt RSA keys at rest.
func (s *Store) SetEncryptionKey(key string) {
	s.encryptionKey = key
}

// TenantID returns the tenant scope of this store.
func (s *Store) TenantID() string {
	return s.tenantID
}

// DB returns the underlying *sql.DB so the marketing package can share it.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// --- RSA Key ---

func (s *Store) LoadOrCreateRSAKey() (*rsa.PrivateKey, error) {
	var keyID, pemData string
	// Prefer an active key (rotation-aware), falling back to a query without the
	// active column for legacy databases. ORDER BY makes selection deterministic
	// even if duplicate rows somehow exist, so existing tokens keep verifying
	// against the same key.
	err := s.db.QueryRow("SELECT id, private_key_pem FROM keys WHERE tenant_id = ? AND active = 1 ORDER BY created_at ASC, id ASC LIMIT 1", s.tenantID).Scan(&keyID, &pemData)
	if err != nil {
		// Fallback for databases without the active column.
		err = s.db.QueryRow("SELECT id, private_key_pem FROM keys WHERE tenant_id = ? ORDER BY created_at ASC, id ASC LIMIT 1", s.tenantID).Scan(&keyID, &pemData)
	}
	if err == nil {
		key, parseErr := s.decodePEM(pemData)
		if parseErr != nil {
			return nil, parseErr
		}
		if err := ValidateRSAKeySize(key); err != nil {
			return nil, err
		}
		s.maybeMigrateKDF(keyID, pemData, key)
		return key, nil
	}
	// Only generate a new key when the lookup genuinely found no row. Any other
	// error (e.g. database locked) must propagate — silently minting a second
	// key would cause nondeterministic JWT signature-verification failures.
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load RSA key: %w", err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate RSA key: %w", err)
	}

	pemStr, err := s.encodePEM(key)
	if err != nil {
		return nil, err
	}

	_, err = s.db.Exec(
		"INSERT INTO keys (id, tenant_id, private_key_pem, created_at) VALUES (?, ?, ?, ?)",
		uuid.NewString(), s.tenantID, pemStr, time.Now().UTC(),
	)
	if err != nil {
		return nil, fmt.Errorf("store RSA key: %w", err)
	}

	return key, nil
}

// maybeMigrateKDF re-encrypts a legacy (non-v2) row with the current Argon2id
// parameters and UPDATEs it in place. Failures are logged and swallowed — the
// legacy row is left untouched, so the caller's already-decoded key stays usable.
//
// Safe under concurrency: the UPDATE is idempotent on the row's key material
// (both v2 ciphertexts decrypt to the same PEM). Concurrent readers may each
// issue an UPDATE; the last one wins and the row remains consistent.
func (s *Store) maybeMigrateKDF(keyID, storedPEM string, key *rsa.PrivateKey) {
	if s.encryptionKey == "" || !IsLegacyCiphertext([]byte(storedPEM)) {
		return
	}
	newPEM, err := s.encodePEM(key)
	if err != nil {
		log.Printf("[iam.kdf_migration] re-encrypt failed tenant=%q key=%q: %v", s.tenantID, keyID, err)
		return
	}
	if _, err := s.db.Exec(
		"UPDATE keys SET private_key_pem = ? WHERE id = ? AND tenant_id = ?",
		newPEM, keyID, s.tenantID,
	); err != nil {
		log.Printf("[iam.kdf_migration] UPDATE failed tenant=%q key=%q: %v", s.tenantID, keyID, err)
		return
	}
	log.Printf("[iam.kdf_migration] migrated tenant=%q key=%q legacy->v2", s.tenantID, keyID)
}

// decodePEM decodes (and optionally decrypts) stored PEM data.
func (s *Store) decodePEM(data string) (*rsa.PrivateKey, error) {
	pemBytes := []byte(data)

	if s.encryptionKey == "" && strings.HasPrefix(data, kdfV2Prefix) {
		return nil, fmt.Errorf("signing key is encrypted but KEY_ENCRYPTION_KEY is not set")
	}
	if s.encryptionKey != "" {
		decrypted, err := DecryptPEM(pemBytes, s.encryptionKey)
		if err != nil {
			return nil, fmt.Errorf("decrypt key: %w", err)
		}
		pemBytes = decrypted
	}

	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid PEM block")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// encodePEM encodes (and optionally encrypts) a key to PEM string for storage.
func (s *Store) encodePEM(key *rsa.PrivateKey) (string, error) {
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	if s.encryptionKey != "" {
		encrypted, err := EncryptPEM(pemBytes, s.encryptionKey)
		if err != nil {
			return "", fmt.Errorf("encrypt key: %w", err)
		}
		return string(encrypted), nil
	}

	return string(pemBytes), nil
}

// --- Users ---

func (s *Store) CreateUser(email, password, name string) (*User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	u := &User{
		ID:           uuid.NewString(),
		TenantID:     s.tenantID,
		Email:        email,
		PasswordHash: string(hash),
		Name:         name,
		Role:         "user",
		CreatedAt:    time.Now().UTC(),
	}

	_, err = s.db.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		u.ID, u.TenantID, u.Email, u.PasswordHash, u.Name, u.Role, u.CreatedAt,
	)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return u, nil
}

func (s *Store) GetUserByEmail(email string) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(
		"SELECT id, tenant_id, email, password_hash, name, role, created_at, email_verified FROM users WHERE email = ? AND tenant_id = ?", email, s.tenantID,
	).Scan(&u.ID, &u.TenantID, &u.Email, &u.PasswordHash, &u.Name, &u.Role, &u.CreatedAt, &u.EmailVerified)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) GetUserByID(id string) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(
		"SELECT id, tenant_id, email, password_hash, name, role, created_at, email_verified FROM users WHERE id = ? AND tenant_id = ?", id, s.tenantID,
	).Scan(&u.ID, &u.TenantID, &u.Email, &u.PasswordHash, &u.Name, &u.Role, &u.CreatedAt, &u.EmailVerified)
	if err != nil {
		return nil, err
	}
	return u, nil
}

// dummyPasswordHash is a precomputed bcrypt hash (of an arbitrary password) at
// bcrypt.DefaultCost — the same cost used for real hashes. On the unknown-user
// login path we run a bcrypt compare against it so the request pays the same
// bcrypt cost as the wrong-password path, closing the user-enumeration timing
// oracle. No password should ever match it.
const dummyPasswordHash = "$2a$10$BMwqQm1kBivlfOcKwD4xIuRONxdQcCMMleNhY2e.ONS9pnjh2oI/e"

func (s *Store) AuthenticateUser(email, password string) (*User, error) {
	u, err := s.GetUserByEmail(email)
	// Unknown users, federated users (empty hash, which bcrypt rejects at
	// once) and empty passwords run a dummy bcrypt compare so they spend the
	// same time as the wrong-password path — equalizing response timing. An
	// empty password never matches, even a stored bcrypt("") from old imports.
	if err != nil || u.PasswordHash == "" || password == "" {
		bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return nil, fmt.Errorf("invalid credentials")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return nil, fmt.Errorf("invalid credentials")
	}
	return u, nil
}

// SeedAdmin creates or promotes the tenant admin. The operator configured the
// email, so it counts as verified (#430).
func (s *Store) SeedAdmin(email, password, name string) error {
	existing, err := s.GetUserByEmail(email)
	if err == nil {
		_, err = s.db.Exec("UPDATE users SET role = 'admin', email_verified = 1 WHERE id = ? AND tenant_id = ?", existing.ID, s.tenantID)
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at, email_verified) VALUES (?, ?, ?, ?, ?, ?, ?, 1)",
		uuid.NewString(), s.tenantID, email, string(hash), name, "admin", time.Now().UTC(),
	)
	return err
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query("SELECT id, tenant_id, email, name, role, created_at, email_verified FROM users WHERE tenant_id = ? ORDER BY created_at DESC", s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.TenantID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &u.EmailVerified); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// ExportUsers returns all users including password_hash for migration export.
func (s *Store) ExportUsers() ([]User, error) {
	rows, err := s.db.Query("SELECT id, tenant_id, email, password_hash, name, role, created_at, email_verified FROM users WHERE tenant_id = ? ORDER BY created_at ASC", s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.TenantID, &u.Email, &u.PasswordHash, &u.Name, &u.Role, &u.CreatedAt, &u.EmailVerified); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// CreateUserWithHash inserts a user with a pre-hashed password (for migration import).
func (s *Store) CreateUserWithHash(email, hash, name, role string) (*User, error) {
	u := &User{
		ID:           uuid.NewString(),
		TenantID:     s.tenantID,
		Email:        email,
		PasswordHash: hash,
		Name:         name,
		Role:         role,
		CreatedAt:    time.Now().UTC(),
	}
	_, err := s.db.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		u.ID, u.TenantID, u.Email, u.PasswordHash, u.Name, u.Role, u.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) UpdateUser(id string, name, role string) (*User, error) {
	user, err := s.GetUserByID(id)
	if err != nil {
		return nil, err
	}
	if name != "" {
		user.Name = name
	}
	if role != "" {
		user.Role = role
	}
	_, err = s.db.Exec("UPDATE users SET name = ?, role = ? WHERE id = ? AND tenant_id = ?", user.Name, user.Role, user.ID, s.tenantID)
	if err != nil {
		return nil, err
	}
	return user, nil
}

// SetEmailVerified sets whether the tenant user with email proved they own it
// (#430). The tenant import restores the flag with it.
func (s *Store) SetEmailVerified(email string, verified bool) error {
	result, err := s.db.Exec("UPDATE users SET email_verified = ? WHERE email = ? AND tenant_id = ?", verified, email, s.tenantID)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return errUserNotFound
	}
	return nil
}

// UpdateUserPassword sets a new password and, in the same transaction, ends
// the user's SSO sessions (#352): no browser stays signed in on the old one.
func (s *Store) UpdateUserPassword(id, newPassword string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.withUserSessionsEnded(id, "UPDATE users SET password_hash = ? WHERE id = ? AND tenant_id = ?", string(hash), id, s.tenantID)
}

// DeleteUser removes the user together with their federated identity links
// (#397) and their SSO sessions. A stale link would block the identity from
// ever signing in to the tenant again.
func (s *Store) DeleteUser(id string) error {
	return s.userWriteTx(id, s.unlinkIdentities(id), "DELETE FROM users WHERE id = ? AND tenant_id = ?", id, s.tenantID)
}

// unlinkIdentities returns a userWriteTx step that drops the user's federated
// identity links.
func (s *Store) unlinkIdentities(userID string) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM federated_identities WHERE user_id = ? AND tenant_id = ?", userID, s.tenantID)
		return err
	}
}

// errUserNotFound reports a users write that matched no row.
var errUserNotFound = errors.New("user not found")

// withUserSessionsEnded runs a write on one users row and ends the user's
// sessions, with their refresh tokens (#353), in one transaction. A write that
// matches no row is errUserNotFound.
func (s *Store) withUserSessionsEnded(userID, query string, args ...any) error {
	return s.userWriteTx(userID, nil, query, args...)
}

// userWriteTx is withUserSessionsEnded with an extra step, run after the users
// write and before the sessions end, in the same transaction.
func (s *Store) userWriteTx(userID string, also func(*sql.Tx) error, query string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return errUserNotFound
	}
	if also != nil {
		if err := also(tx); err != nil {
			return err
		}
	}
	if err := endSessions(tx, s.tenantID, "user_id = ?", userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListClients() ([]Client, error) {
	rows, err := s.db.Query("SELECT id, tenant_id, name, redirect_uris, created_at, public, can_create_tenants, can_use_admin_api, post_logout_redirect_uris, api_key_scopes FROM clients WHERE tenant_id = ? ORDER BY created_at DESC", s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var clients []Client
	for rows.Next() {
		var c Client
		var urisJSON, postLogoutJSON, scopesJSON string
		if err := rows.Scan(&c.ID, &c.TenantID, &c.Name, &urisJSON, &c.CreatedAt, &c.Public, &c.CanCreateTenants, &c.CanUseAdminAPI, &postLogoutJSON, &scopesJSON); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(urisJSON), &c.RedirectURIs)
		c.PostLogoutRedirectURIs = decodeStringList(postLogoutJSON)
		c.APIKeyScopes = decodeStringList(scopesJSON)
		clients = append(clients, c)
	}
	return clients, rows.Err()
}

// ExportClients returns all clients including secret_hash for migration export.
func (s *Store) ExportClients() ([]Client, error) {
	rows, err := s.db.Query("SELECT id, tenant_id, secret_hash, name, redirect_uris, created_at, public, can_create_tenants, can_use_admin_api, post_logout_redirect_uris, api_key_scopes FROM clients WHERE tenant_id = ? ORDER BY created_at ASC", s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var clients []Client
	for rows.Next() {
		var c Client
		var urisJSON, postLogoutJSON, scopesJSON string
		if err := rows.Scan(&c.ID, &c.TenantID, &c.SecretHash, &c.Name, &urisJSON, &c.CreatedAt, &c.Public, &c.CanCreateTenants, &c.CanUseAdminAPI, &postLogoutJSON, &scopesJSON); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(urisJSON), &c.RedirectURIs)
		c.PostLogoutRedirectURIs = decodeStringList(postLogoutJSON)
		c.APIKeyScopes = decodeStringList(scopesJSON)
		clients = append(clients, c)
	}
	return clients, rows.Err()
}

// CreateClientWithID stores c under its given ID and pre-hashed secret (for
// migration import).
func (s *Store) CreateClientWithID(c *Client) error {
	return s.createClientWithID(c)
}

// createClientWithID stores c with all its settings in one INSERT, so a
// failure leaves no row. It sets TenantID and CreatedAt. A public client has
// no secret to authenticate with, so it cannot carry can_create_tenants.
func (s *Store) createClientWithID(c *Client) error {
	if c.Public && (c.CanCreateTenants || c.CanUseAdminAPI) {
		return errors.New("a public client cannot create tenants or use the admin API")
	}
	if err := CheckAPIKeyScopes(c.Public, c.APIKeyScopes); err != nil {
		return err
	}
	if c.PostLogoutRedirectURIs == nil {
		c.PostLogoutRedirectURIs = []string{}
	}
	if c.APIKeyScopes == nil {
		c.APIKeyScopes = []string{}
	}
	c.TenantID = s.tenantID
	c.CreatedAt = time.Now().UTC()
	urisJSON, _ := json.Marshal(c.RedirectURIs)
	postLogoutJSON, _ := json.Marshal(c.PostLogoutRedirectURIs)
	scopesJSON, _ := json.Marshal(c.APIKeyScopes)
	_, err := s.db.Exec(
		"INSERT INTO clients (id, tenant_id, secret_hash, name, redirect_uris, created_at, public, can_create_tenants, can_use_admin_api, post_logout_redirect_uris, api_key_scopes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		c.ID, c.TenantID, c.SecretHash, c.Name, string(urisJSON), c.CreatedAt, c.Public, c.CanCreateTenants, c.CanUseAdminAPI, string(postLogoutJSON), string(scopesJSON),
	)
	return err
}

// CreateClientWithIDAndNewSecret stores c under its given ID with a fresh
// secret and returns the raw secret (visible once).
func (s *Store) CreateClientWithIDAndNewSecret(c *Client) (string, error) {
	secret, hash, err := newClientSecret()
	if err != nil {
		return "", err
	}
	c.SecretHash = hash
	if err := s.createClientWithID(c); err != nil {
		return "", err
	}
	return secret, nil
}

// newClientSecret returns a raw client secret and its bcrypt hash.
func newClientSecret() (string, string, error) {
	secret := uuid.NewString()
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return "", "", err
	}
	return secret, string(hash), nil
}

// RotateClientSecret gives a confidential client a fresh secret and returns
// it raw (visible once); the old secret stops working at once. A missing or
// public client reports sql.ErrNoRows.
func (s *Store) RotateClientSecret(id string) (string, error) {
	secret, hash, err := newClientSecret()
	if err != nil {
		return "", err
	}
	result, err := s.db.Exec("UPDATE clients SET secret_hash = ? WHERE id = ? AND tenant_id = ? AND public = 0", hash, id, s.tenantID)
	if err != nil {
		return "", err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return "", fmt.Errorf("confidential client not found: %w", sql.ErrNoRows)
	}
	return secret, nil
}

// UpdateClient changes the given fields; "" and nil lists stay unchanged.
func (s *Store) UpdateClient(id, name string, redirectURIs, postLogoutRedirectURIs []string) (*Client, error) {
	client, _, err := s.ChangeClient(id, ClientUpdate{Name: name, RedirectURIs: redirectURIs, PostLogoutRedirectURIs: postLogoutRedirectURIs})
	return client, err
}

// ClientUpdate names the fields ChangeClient sets; "" and nil keep the
// stored value.
type ClientUpdate struct {
	Name                   string
	RedirectURIs           []string
	PostLogoutRedirectURIs []string
	Public                 *bool
	CanCreateTenants       *bool
	CanUseAdminAPI         *bool
	APIKeyScopes           []string
}

// ErrClientChanged reports that a client's type, right or secret changed
// between the read and the write of ChangeClient.
var ErrClientChanged = errors.New("client changed concurrently")

// ChangeClient reads the client and applies u, see ChangeClientFrom.
func (s *Store) ChangeClient(id string, u ClientUpdate) (*Client, string, error) {
	read, err := s.GetClient(id)
	if err != nil {
		return nil, "", err
	}
	return s.ChangeClientFrom(read, u)
}

// ChangeClientFrom applies u to the row the caller read, in one UPDATE, so
// the caller's validation, the write guard and the result share one snapshot.
// Turning a public client confidential mints a secret, returned raw (visible
// once); turning a confidential client public clears its secret. A public
// client cannot carry can_create_tenants: a caller that validated u reaches
// that only through a stale read, so it is ErrClientChanged.
func (s *Store) ChangeClientFrom(read *Client, u ClientUpdate) (*Client, string, error) {
	var err error
	client := *read
	if u.Name != "" {
		client.Name = u.Name
	}
	if u.RedirectURIs != nil {
		client.RedirectURIs = u.RedirectURIs
	}
	if u.PostLogoutRedirectURIs != nil {
		client.PostLogoutRedirectURIs = u.PostLogoutRedirectURIs
	}
	if u.CanCreateTenants != nil {
		client.CanCreateTenants = *u.CanCreateTenants
	}
	if u.CanUseAdminAPI != nil {
		client.CanUseAdminAPI = *u.CanUseAdminAPI
	}
	if u.APIKeyScopes != nil {
		client.APIKeyScopes = u.APIKeyScopes
	}
	var secret string
	if u.Public != nil && *u.Public != client.Public {
		client.Public = *u.Public
		client.SecretHash = ""
		if !client.Public {
			if secret, client.SecretHash, err = newClientSecret(); err != nil {
				return nil, "", err
			}
		}
	}
	if client.Public && (client.CanCreateTenants || client.CanUseAdminAPI) {
		return nil, "", fmt.Errorf("a public client cannot create tenants or use the admin API: %w", ErrClientChanged)
	}
	if client.Public && len(client.APIKeyScopes) > 0 {
		return nil, "", fmt.Errorf("%w: %w", ErrPublicClientScopes, ErrClientChanged)
	}
	if err := s.saveClient(read, &client); err != nil {
		return nil, "", err
	}
	return &client, secret, nil
}

// saveClient writes c over the row read earlier. Type, capabilities, API key
// scopes and secret go out only when one changes, and only while the row still
// holds the read values, so an edit never undoes a concurrent rotation, type
// change or removed scope. An edit of name and URIs alone copies the stored
// ones into c. A deleted row is sql.ErrNoRows on both paths.
func (s *Store) saveClient(read, c *Client) error {
	urisJSON, _ := json.Marshal(c.RedirectURIs)
	postLogoutJSON, _ := json.Marshal(c.PostLogoutRedirectURIs)
	scopesJSON, _ := json.Marshal(c.APIKeyScopes)
	readScopesJSON, _ := json.Marshal(read.APIKeyScopes)
	if string(scopesJSON) == string(readScopesJSON) && c.Public == read.Public && c.CanCreateTenants == read.CanCreateTenants && c.CanUseAdminAPI == read.CanUseAdminAPI && c.SecretHash == read.SecretHash {
		var stored string
		err := s.db.QueryRow("UPDATE clients SET name = ?, redirect_uris = ?, post_logout_redirect_uris = ? WHERE id = ? AND tenant_id = ? RETURNING public, can_create_tenants, can_use_admin_api, secret_hash, api_key_scopes",
			c.Name, string(urisJSON), string(postLogoutJSON), c.ID, s.tenantID,
		).Scan(&c.Public, &c.CanCreateTenants, &c.CanUseAdminAPI, &c.SecretHash, &stored)
		c.APIKeyScopes = decodeStringList(stored)
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE clients SET name = ?, redirect_uris = ?, post_logout_redirect_uris = ?, public = ?, can_create_tenants = ?, can_use_admin_api = ?, secret_hash = ?, api_key_scopes = ? WHERE id = ? AND tenant_id = ? AND public = ? AND can_create_tenants = ? AND can_use_admin_api = ? AND secret_hash = ? AND api_key_scopes = ?",
		c.Name, string(urisJSON), string(postLogoutJSON), c.Public, c.CanCreateTenants, c.CanUseAdminAPI, c.SecretHash, string(scopesJSON), c.ID, s.tenantID,
		read.Public, read.CanCreateTenants, read.CanUseAdminAPI, read.SecretHash, string(readScopesJSON))
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		tx.Rollback()
		if _, err := s.GetClient(c.ID); err != nil {
			return err
		}
		return ErrClientChanged
	}
	// Platform capabilities belong to confidential clients only (#35): they
	// go in the same transaction, so none is left to come back later.
	if c.Public {
		if _, err := tx.Exec("DELETE FROM client_capabilities WHERE client_id = ?", c.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteClient(id string) error {
	// The foreign key cascades too; this also holds where foreign keys are off.
	if _, err := s.db.Exec("DELETE FROM client_capabilities WHERE client_id IN (SELECT id FROM clients WHERE id = ? AND tenant_id = ?)", id, s.tenantID); err != nil {
		return err
	}
	result, err := s.db.Exec("DELETE FROM clients WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("client not found: %w", sql.ErrNoRows)
	}
	return nil
}

// --- Clients ---

// AddClient stores c under a new ID in one INSERT. A confidential client
// gets a fresh secret, returned raw (visible once); a public one gets none.
// c.ID is set before the write, so a caller can name the failed client.
func (s *Store) AddClient(c *Client) (string, error) {
	c.ID = uuid.NewString()
	c.SecretHash = ""
	var secret string
	if !c.Public {
		var err error
		if secret, c.SecretHash, err = newClientSecret(); err != nil {
			return "", err
		}
	}
	if err := s.createClientWithID(c); err != nil {
		return "", err
	}
	return secret, nil
}

// CreateClient inserts a confidential client and returns the raw secret (visible once).
func (s *Store) CreateClient(name string, redirectURIs []string) (*Client, string, error) {
	c := &Client{Name: name, RedirectURIs: redirectURIs}
	secret, err := s.AddClient(c)
	if err != nil {
		return nil, "", err
	}
	return c, secret, nil
}

func (s *Store) GetClient(clientID string) (*Client, error) {
	c := &Client{}
	var urisJSON, postLogoutJSON, scopesJSON string
	err := s.db.QueryRow(
		"SELECT id, tenant_id, secret_hash, name, redirect_uris, created_at, public, can_create_tenants, can_use_admin_api, post_logout_redirect_uris, api_key_scopes FROM clients WHERE id = ? AND tenant_id = ?", clientID, s.tenantID,
	).Scan(&c.ID, &c.TenantID, &c.SecretHash, &c.Name, &urisJSON, &c.CreatedAt, &c.Public, &c.CanCreateTenants, &c.CanUseAdminAPI, &postLogoutJSON, &scopesJSON)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(urisJSON), &c.RedirectURIs)
	c.PostLogoutRedirectURIs = decodeStringList(postLogoutJSON)
	c.APIKeyScopes = decodeStringList(scopesJSON)
	return c, nil
}

// decodeStringList reads a stored JSON list; a missing list is empty, so
// the API answers [] and never null.
func decodeStringList(s string) []string {
	var list []string
	json.Unmarshal([]byte(s), &list)
	if list == nil {
		return []string{}
	}
	return list
}

// SetClientPostLogoutRedirectURIs replaces the client's post-logout URIs.
func (s *Store) SetClientPostLogoutRedirectURIs(id string, uris []string) error {
	if uris == nil {
		uris = []string{}
	}
	urisJSON, _ := json.Marshal(uris)
	result, err := s.db.Exec("UPDATE clients SET post_logout_redirect_uris = ? WHERE id = ? AND tenant_id = ?",
		string(urisJSON), id, s.tenantID)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("client not found")
	}
	return nil
}

// SetClientCanCreateTenants flips the tenant:create capability on the given
// client. Caller (a human admin in the platform tenant) is responsible for
// authorization — this method only writes the flag.
func (s *Store) SetClientCanCreateTenants(id string, value bool) error {
	result, err := s.db.Exec(
		"UPDATE clients SET can_create_tenants = ? WHERE id = ? AND tenant_id = ?",
		value, id, s.tenantID,
	)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("client not found")
	}
	return nil
}

func (s *Store) ValidateClientSecret(client *Client, secret string) bool {
	return bcrypt.CompareHashAndPassword([]byte(client.SecretHash), []byte(secret)) == nil
}

// --- Auth Codes ---

// CreateAuthCode stores a one-time code. authTime is the Unix time the user
// signed in, which the ID token reports as auth_time. sessionID names the SSO
// session the code came from ("" = none), so its refresh tokens die with it.
func (s *Store) CreateAuthCode(clientID, userID, redirectURI, scope, nonce, codeChallenge, codeChallengeMethod string, authTime int64, sessionID string) (string, error) {
	code := uuid.NewString()
	now := time.Now().UTC()
	expiresAt := now.Add(10 * time.Minute)
	// Silent SSO mints codes on GET; purge expired ones so the table stays
	// bounded. Used but unexpired codes stay for replay detection.
	if _, err := s.db.Exec("DELETE FROM auth_codes WHERE expires_at <= ?", now); err != nil {
		log.Printf("[iam.store] purge expired auth codes failed tenant=%q: %v", s.tenantID, err)
	}

	_, err := s.db.Exec(
		`INSERT INTO auth_codes (code, tenant_id, client_id, user_id, redirect_uri, scope, nonce, code_challenge, code_challenge_method, expires_at, auth_time, session_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		code, s.tenantID, clientID, userID, redirectURI, scope, nonce, codeChallenge, codeChallengeMethod, expiresAt, authTime, sessionID,
	)
	if err != nil {
		return "", err
	}
	return code, nil
}

func (s *Store) ConsumeAuthCode(code string) (*AuthCode, error) {
	// Atomically mark the code as used; prevents TOCTOU race between SELECT and UPDATE.
	result, err := s.db.Exec(
		`UPDATE auth_codes SET used = 1 WHERE code = ? AND tenant_id = ? AND used = 0 AND expires_at > ?`,
		code, s.tenantID, time.Now().UTC(),
	)
	if err != nil {
		return nil, fmt.Errorf("invalid authorization code")
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		// Check why: code not found, already used, or expired
		var used int
		var expiresAt time.Time
		err := s.db.QueryRow(
			`SELECT used, expires_at FROM auth_codes WHERE code = ? AND tenant_id = ?`, code, s.tenantID,
		).Scan(&used, &expiresAt)
		if err != nil {
			return nil, fmt.Errorf("invalid authorization code")
		}
		if used != 0 {
			return nil, fmt.Errorf("authorization code already used")
		}
		return nil, fmt.Errorf("authorization code expired")
	}

	// Now read the full auth code data
	ac := &AuthCode{}
	err = s.db.QueryRow(
		`SELECT code, client_id, user_id, redirect_uri, scope, nonce, code_challenge, code_challenge_method, expires_at, auth_time, session_id
		 FROM auth_codes WHERE code = ? AND tenant_id = ?`, code, s.tenantID,
	).Scan(&ac.Code, &ac.ClientID, &ac.UserID, &ac.RedirectURI, &ac.Scope, &ac.Nonce,
		&ac.CodeChallenge, &ac.CodeChallengeMethod, &ac.ExpiresAt, &ac.AuthTime, &ac.SessionID)
	if err != nil {
		return nil, fmt.Errorf("invalid authorization code")
	}
	ac.Used = true
	return ac, nil
}

// --- Refresh Tokens ---

// ErrTokenNotFound signals that a refresh-token write matched no live row: the
// token never existed, or it was already revoked/rotated. Callers discriminate
// with errors.Is rather than matching the message string (#247). Rotation
// treats it as a lost race (invalid_grant); /revoke treats it as an RFC 7009
// no-op.
var ErrTokenNotFound = errors.New("token not found")

// ErrInvalidRefreshToken marks a refresh token that is unknown, revoked or
// expired. Any other ValidateRefreshToken error is a store failure (#359).
var ErrInvalidRefreshToken = errors.New("invalid refresh token")

// CreateRefreshToken stores a refresh token carrying the original sign-in
// time, so every rotation keeps auth_time (OIDC Core §12.2), and the SSO
// session it was issued under ("" = none), so logout revokes it (#353).
func (s *Store) CreateRefreshToken(clientID, userID, scope string, authTime int64, sessionID string) (string, error) {
	token := uuid.NewString()
	expiresAt := time.Now().UTC().Add(30 * 24 * time.Hour)

	_, err := s.db.Exec(
		"INSERT INTO refresh_tokens (token, tenant_id, client_id, user_id, scope, expires_at, auth_time, session_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		token, s.tenantID, clientID, userID, scope, expiresAt, authTime, sessionID,
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

// ValidateRefreshToken returns the live token row. An unknown, revoked or
// expired token matches ErrInvalidRefreshToken; any other error is a store
// failure.
func (s *Store) ValidateRefreshToken(token string) (*RefreshToken, error) {
	rt := &RefreshToken{}
	var revoked int
	err := s.db.QueryRow(
		"SELECT token, client_id, user_id, scope, expires_at, revoked, auth_time, session_id FROM refresh_tokens WHERE token = ? AND tenant_id = ?", token, s.tenantID,
	).Scan(&rt.Token, &rt.ClientID, &rt.UserID, &rt.Scope, &rt.ExpiresAt, &revoked, &rt.AuthTime, &rt.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidRefreshToken
	}
	if err != nil {
		return nil, fmt.Errorf("lookup refresh token: %w", err)
	}
	rt.Revoked = revoked != 0

	if rt.Revoked {
		return nil, fmt.Errorf("%w: revoked", ErrInvalidRefreshToken)
	}
	if time.Now().UTC().After(rt.ExpiresAt) {
		return nil, fmt.Errorf("%w: expired", ErrInvalidRefreshToken)
	}
	return rt, nil
}

// RevokeAllUserRefreshTokens marks every still-live refresh_tokens row for the
// user revoked, scoped to this tenant. Used on password change/reset (#296) so
// a hijacked session cannot survive the credential change. The WHERE clause
// pins tenant_id + user_id and only touches revoked = 0 rows, so it is safe to
// call more than once and never leaks across tenants.
func (s *Store) RevokeAllUserRefreshTokens(userID string) (int64, error) {
	result, err := s.db.Exec(
		"UPDATE refresh_tokens SET revoked = 1 WHERE user_id = ? AND tenant_id = ? AND revoked = 0",
		userID, s.tenantID,
	)
	if err != nil {
		return 0, fmt.Errorf("revoke all user refresh tokens: %w", err)
	}
	rows, _ := result.RowsAffected()
	return rows, nil
}

// RevokeRefreshToken marks a refresh token revoked. The UPDATE is conditional
// on revoked = 0 so it only ever flips a still-live row; concurrent rotations of
// the same token therefore race on a single atomic write and exactly one wins.
// A zero-row result (unknown token, or already revoked/rotated) surfaces as
// ErrTokenNotFound — the "already-rotated" signal rotation needs to close the
// TOCTOU replay window (#247).
func (s *Store) RevokeRefreshToken(token string) error {
	result, err := s.db.Exec("UPDATE refresh_tokens SET revoked = 1 WHERE token = ? AND tenant_id = ? AND revoked = 0", token, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrTokenNotFound
	}
	return nil
}

// --- Federated Identities (OIDC broker: Login with Google etc.) ---

// FederatedIdentity links a user to an external OIDC provider account.
type FederatedIdentity struct {
	Provider    string
	ProviderSub string
	UserID      string
	TenantID    string
	CreatedAt   time.Time
}

// FindByFederatedIdentity returns the user already linked to (provider, sub)
// within this tenant. All lookups are tenant-scoped so the same external account
// never resolves across tenant boundaries (link-by-identity stays inside a
// tenant). Returns sql.ErrNoRows when no link exists.
func (s *Store) FindByFederatedIdentity(provider, providerSub string) (*User, error) {
	var userID string
	err := s.db.QueryRow(
		"SELECT user_id FROM federated_identities WHERE provider = ? AND provider_sub = ? AND tenant_id = ?",
		provider, providerSub, s.tenantID,
	).Scan(&userID)
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

// LinkFederatedIdentity records that an existing user owns the external
// (provider, sub) account. Used when link-by-verified-email matches a password
// user — no new users row is created.
func (s *Store) LinkFederatedIdentity(provider, providerSub, userID string) error {
	_, err := s.db.Exec(
		"INSERT INTO federated_identities (provider, provider_sub, user_id, tenant_id, created_at) VALUES (?, ?, ?, ?, ?)",
		provider, providerSub, userID, s.tenantID, time.Now().UTC(),
	)
	return err
}

// CreateFederatedUser creates a passwordless user (empty password_hash, so the
// bcrypt password path can never authenticate it) and links it to the external
// (provider, sub) account in one transaction. Email collisions with an existing
// tenant user surface as ErrAccountConflict — the caller must treat that as a
// rejected login, never a silent takeover. emailVerified is the provider's
// verdict on the email and becomes the user's email_verified (#430).
func (s *Store) CreateFederatedUser(provider, providerSub, email, name string, emailVerified bool) (*User, error) {
	if name == "" {
		name = email
	}
	u := &User{
		ID:            uuid.NewString(),
		TenantID:      s.tenantID,
		Email:         email,
		PasswordHash:  "",
		Name:          name,
		Role:          "user",
		CreatedAt:     time.Now().UTC(),
		EmailVerified: emailVerified,
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at, email_verified) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		u.ID, u.TenantID, u.Email, u.PasswordHash, u.Name, u.Role, u.CreatedAt, u.EmailVerified,
	); err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("%w: %w", ErrAccountConflict, err)
		}
		return nil, err
	}
	if _, err := tx.Exec(
		"INSERT INTO federated_identities (provider, provider_sub, user_id, tenant_id, created_at) VALUES (?, ?, ?, ?, ?)",
		provider, providerSub, u.ID, s.tenantID, time.Now().UTC(),
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return u, nil
}

// ErrRegistrationDisabled reports that a federated login would create a new
// user while the tenant has public registration turned off.
var ErrRegistrationDisabled = errors.New("registration disabled")

// ErrAccountConflict reports that a new federated user's email already belongs
// to a tenant user (UNIQUE(tenant_id, email) on the users INSERT).
var ErrAccountConflict = errors.New("account conflict")

// ErrUnverifiedAccount reports that a verified provider email matches a tenant
// user who never proved owning it (#430): linking would hand the account's
// password holder the provider identity. It is an ErrAccountConflict.
var ErrUnverifiedAccount = fmt.Errorf("%w: email of existing account not verified", ErrAccountConflict)

// ErrSecondFactorAccount: the existing account has TOTP on. Linking a new
// Google identity would start sessions without the code, so the user signs in
// with password and code instead.
var ErrSecondFactorAccount = fmt.Errorf("%w: existing account has a second factor", ErrAccountConflict)

// isUniqueViolation reports a SQLite UNIQUE constraint failure by driver code,
// not message text.
func isUniqueViolation(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

// ResolveOrCreateFederatedUser maps a verified external identity onto a tenant
// user, applying the linking policy (decision #2):
//  1. Already linked (provider, sub) → return that user.
//  2. emailVerified AND a user with this email exists in the tenant → link it
//     (no new users row) if that user's email is verified too; else return
//     ErrUnverifiedAccount and link nothing.
//  3. Otherwise → create a passwordless federated user, but only when
//     allowCreate is true; else return ErrRegistrationDisabled.
//
// Both guards in step 2 are security boundaries. An unverified Google email
// MUST NOT auto-link to an existing account. Nor may a verified one link to an
// account whose email nobody proved (#430): anyone can register a password
// account for a stranger's email, and the link would let that password into
// the stranger's Google sign-in. When emailVerified is false and the email
// already belongs to a tenant user, the login is rejected rather than taking
// over the victim's account or minting a shadow user: with allowCreate=false
// step 3 returns ErrRegistrationDisabled before any INSERT; with allowCreate=true
// the INSERT hits the UNIQUE(tenant_id, email) constraint and returns
// ErrAccountConflict. Any other error is a store failure.
func (s *Store) ResolveOrCreateFederatedUser(provider, providerSub, email, name string, emailVerified, allowCreate bool) (*User, error) {
	if u, err := s.FindByFederatedIdentity(provider, providerSub); err == nil {
		return u, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	if emailVerified {
		existing, err := s.GetUserByEmail(email)
		if err == nil {
			if !existing.EmailVerified {
				return nil, ErrUnverifiedAccount
			}
			if totp, err := s.TwoFactorActive(existing.ID); err != nil {
				return nil, err
			} else if totp {
				return nil, ErrSecondFactorAccount
			}
			if linkErr := s.LinkFederatedIdentity(provider, providerSub, existing.ID); linkErr != nil {
				return nil, linkErr
			}
			return existing, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	if !allowCreate {
		return nil, ErrRegistrationDisabled
	}
	return s.CreateFederatedUser(provider, providerSub, email, name, emailVerified)
}

// --- Activate (cross-domain: reads contacts table, writes users table) ---

// ActivateContact looks up a contact by invite token, creates a User account,
// and links the contact to the new user in a single transaction. The token
// came by mail, so the user counts as verified (#430).
func (s *Store) ActivateContact(inviteToken, password string) (*User, error) {
	contact, err := s.getContactByInviteToken(inviteToken)
	if err != nil {
		return nil, fmt.Errorf("invalid invite token")
	}
	if contact.userID != nil {
		return nil, fmt.Errorf("contact already activated")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	user := &User{
		ID:            uuid.NewString(),
		TenantID:      s.tenantID,
		Email:         contact.email,
		PasswordHash:  string(hash),
		Name:          contact.name,
		Role:          "user",
		CreatedAt:     time.Now().UTC(),
		EmailVerified: true,
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		"INSERT INTO users (id, tenant_id, email, password_hash, name, role, created_at, email_verified) VALUES (?, ?, ?, ?, ?, ?, ?, 1)",
		user.ID, user.TenantID, user.Email, user.PasswordHash, user.Name, user.Role, user.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(
		"UPDATE contacts SET user_id = ?, invite_token = NULL WHERE id = ? AND tenant_id = ?",
		user.ID, contact.id, s.tenantID,
	)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return user, nil
}

// contactRow is a minimal struct for reading contacts within the iam package.
type contactRow struct {
	id     string
	email  string
	name   string
	userID *string
}

func (s *Store) getContactByInviteToken(token string) (*contactRow, error) {
	c := &contactRow{}
	var userID sql.NullString
	err := s.db.QueryRow(
		`SELECT id, email, name, user_id FROM contacts
		 WHERE invite_token = ? AND tenant_id = ?
		   AND (invite_token_expires_at IS NULL OR invite_token_expires_at > ?)`,
		token, s.tenantID, time.Now().UTC(),
	).Scan(&c.id, &c.email, &c.name, &userID)
	if err != nil {
		return nil, err
	}
	if userID.Valid {
		c.userID = &userID.String
	}
	return c, nil
}

// GetContactByInviteToken returns contact email and whether it has a user_id,
// used by the Activate handler to render the activation form.
func (s *Store) GetContactByInviteToken(token string) (email string, activated bool, err error) {
	c, e := s.getContactByInviteToken(token)
	if e != nil {
		return "", false, e
	}
	return c.email, c.userID != nil, nil
}

// --- Password Reset ---

const ResetTokenTTL = 1 * time.Hour

// CreateResetToken generates a reset token for the user with the given email.
// Returns the token string. Returns an error if the user is not found.
func (s *Store) CreateResetToken(email string) (string, error) {
	user, err := s.GetUserByEmail(email)
	if err != nil {
		return "", err
	}

	token := uuid.NewString()
	expiresAt := time.Now().UTC().Add(ResetTokenTTL)
	_, err = s.db.Exec(
		"UPDATE users SET reset_token = ?, reset_token_expires_at = ? WHERE id = ? AND tenant_id = ?",
		token, expiresAt, user.ID, s.tenantID,
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

// ResetTokenRateLimited returns true if a reset token was created for this email
// within the last 5 minutes.
func (s *Store) ResetTokenRateLimited(email string) bool {
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM users WHERE email = ? AND tenant_id = ?
		   AND reset_token IS NOT NULL AND reset_token_expires_at > ?`,
		email, s.tenantID, time.Now().UTC().Add(-5*time.Minute).Add(ResetTokenTTL),
	).Scan(&count)
	return err == nil && count > 0
}

// GetUserByResetToken returns the user associated with a valid, non-expired reset token.
func (s *Store) GetUserByResetToken(token string) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(
		`SELECT id, tenant_id, email, password_hash, name, role, created_at, email_verified FROM users
		 WHERE reset_token = ? AND tenant_id = ? AND reset_token_expires_at > ?`,
		token, s.tenantID, time.Now().UTC(),
	).Scan(&u.ID, &u.TenantID, &u.Email, &u.PasswordHash, &u.Name, &u.Role, &u.CreatedAt, &u.EmailVerified)
	if err != nil {
		return nil, err
	}
	return u, nil
}

// ConsumeResetToken validates the token, updates the password, and nullifies the
// token. The token came by mail, so the user counts as verified (#430); a
// previously unverified user also loses its Google links.
func (s *Store) ConsumeResetToken(token, newPassword string) (*User, error) {
	user, err := s.GetUserByResetToken(token)
	if err != nil {
		return nil, fmt.Errorf("invalid or expired reset token")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	// A first proof of the email drops the Google links of the unverified
	// account: one may come from a Google email nobody verified (#430).
	var dropLinks func(*sql.Tx) error
	if !user.EmailVerified {
		dropLinks = s.unlinkIdentities(user.ID)
	}
	// The reset ends every SSO session of the user in the same transaction (#352).
	err = s.userWriteTx(user.ID, dropLinks,
		`UPDATE users SET password_hash = ?, reset_token = NULL, reset_token_expires_at = NULL, email_verified = 1
		 WHERE id = ? AND tenant_id = ? AND reset_token = ?`,
		string(hash), user.ID, s.tenantID, token,
	)
	if errors.Is(err, errUserNotFound) {
		return nil, fmt.Errorf("invalid or expired reset token")
	}
	if err != nil {
		return nil, err
	}
	// #296: burn any outstanding refresh tokens so a stolen/hijacked session
	// cannot survive the reset. Failure here does not roll back the password
	// change — the credential is already rotated; log and continue.
	if _, err := s.RevokeAllUserRefreshTokens(user.ID); err != nil {
		log.Printf("[iam.reset] refresh-token revocation failed tenant=%q user=%q: %v",
			s.tenantID, user.ID, err)
	}
	user.EmailVerified = true
	return user, nil
}
