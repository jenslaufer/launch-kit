package iam

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Personal API keys (#50). A user creates a key for one client on the hosted
// page; the client's backend checks it at /introspect. The table holds the
// SHA-256 of a key and its first characters, never the key. Revoking deletes
// the row; the audit log keeps the trace. Times are Unix seconds.
const apiKeySchema = `
CREATE TABLE IF NOT EXISTS api_keys (
	id TEXT PRIMARY KEY, -- minted with the form, so a re-sent form makes no second key
	tenant_id TEXT NOT NULL,
	client_id TEXT NOT NULL REFERENCES clients(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	key_hash TEXT NOT NULL UNIQUE,
	prefix TEXT NOT NULL,
	scopes TEXT NOT NULL, -- space-separated, as granted
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	last_used_on TEXT NOT NULL DEFAULT '' -- UTC day, YYYY-MM-DD
);
CREATE INDEX IF NOT EXISTS idx_api_keys_owner ON api_keys(tenant_id, user_id, client_id);
`

// EnsureAPIKeySchema creates the table. migrate and NewStore run it.
func EnsureAPIKeySchema(db *sql.DB) error {
	_, err := db.Exec(apiKeySchema)
	return err
}

const (
	apiKeyPrefix    = "lkp_"
	apiKeyShown     = len(apiKeyPrefix) + 8 // characters the list shows
	maxAPIKeys      = 20                    // active keys per user and client
	maxAPIKeyScopes = 20                    // scopes a client may define
	expiredKeysKept = 30 * 24 * time.Hour   // then the next create drops them
	dayFormat       = "2006-01-02"
)

var (
	ErrTooManyAPIKeys = errors.New("too many active API keys")
	ErrAPIKeyExists   = errors.New("API key already created")
	// ErrPublicClientScopes: a public client has no secret for /introspect.
	ErrPublicClientScopes = errors.New("api_key_scopes require a confidential client")

	apiKeyScopeRe = regexp.MustCompile(`^[a-z0-9:_-]{1,40}$`)
)

// CheckAPIKeyScopes validates a client's api_key_scopes setting.
func CheckAPIKeyScopes(public bool, scopes []string) error {
	if public && len(scopes) > 0 {
		return ErrPublicClientScopes
	}
	if len(scopes) > maxAPIKeyScopes {
		return fmt.Errorf("at most %d api_key_scopes", maxAPIKeyScopes)
	}
	for i, s := range scopes {
		if !apiKeyScopeRe.MatchString(s) {
			return fmt.Errorf("invalid api_key_scopes entry %q: 1-40 characters of a-z, 0-9, ':', '_', '-'", s)
		}
		if slices.Contains(scopes[:i], s) {
			return fmt.Errorf("duplicate api_key_scopes entry %q", s)
		}
	}
	return nil
}

// APIKey is a stored key. Scopes are those granted; the client may define
// fewer by now, see effectiveScopes.
type APIKey struct {
	ID         string
	UserID     string
	Name       string
	Prefix     string
	Scopes     []string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedOn string // UTC day, "" = never
}

// NewAPIKey is what the user chose on the page.
type NewAPIKey struct {
	ID     string
	Name   string
	Scopes []string
	Days   int
}

func hashAPIKey(key string) string { return hashSessionID(key) }

// effectiveScopes are the granted scopes the client still defines.
func effectiveScopes(granted, defined []string) []string {
	out := []string{}
	for _, s := range granted {
		if slices.Contains(defined, s) {
			out = append(out, s)
		}
	}
	return out
}

// CreateAPIKey stores a new key and returns it raw (visible once). The caller
// validated the client, the user and the scopes. The limit is checked in the
// INSERT, so parallel requests cannot pass it.
func (s *Store) CreateAPIKey(userID, clientID string, n NewAPIKey) (string, error) {
	now := timeNow()
	if _, err := s.db.Exec("DELETE FROM api_keys WHERE tenant_id = ? AND user_id = ? AND client_id = ? AND expires_at <= ?",
		s.tenantID, userID, clientID, now.Add(-expiredKeysKept).Unix()); err != nil {
		log.Printf("[iam.api_keys] purge expired tenant=%q: %v", s.tenantID, err)
	}
	key := apiKeyPrefix + randomToken()
	res, err := s.db.Exec(`INSERT INTO api_keys (id, tenant_id, client_id, user_id, name, key_hash, prefix, scopes, created_at, expires_at)
		SELECT ?, c.tenant_id, c.id, u.id, ?, ?, ?, ?, ?, ?
		FROM clients c JOIN users u ON u.tenant_id = c.tenant_id
		WHERE c.id = ? AND u.id = ? AND c.tenant_id = ? AND c.public = 0
		AND (SELECT COUNT(*) FROM api_keys k WHERE k.user_id = u.id AND k.client_id = c.id AND k.expires_at > ?) < ?
		ON CONFLICT(id) DO NOTHING`,
		n.ID, n.Name, hashAPIKey(key), key[:apiKeyShown], strings.Join(n.Scopes, " "), now.Unix(), now.AddDate(0, 0, n.Days).Unix(),
		clientID, userID, s.tenantID, now.Unix(), maxAPIKeys)
	if err != nil {
		return "", err
	}
	if rows, _ := res.RowsAffected(); rows > 0 {
		return key, nil
	}
	keys, err := s.ListAPIKeys(userID, clientID)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(keys, func(k APIKey) bool { return k.ID == n.ID }) {
		return "", ErrAPIKeyExists
	}
	return "", ErrTooManyAPIKeys
}

const apiKeyColumns = "k.id, k.user_id, k.name, k.prefix, k.scopes, k.created_at, k.expires_at, k.last_used_on"

func (k *APIKey) scan(row interface{ Scan(...any) error }, more ...any) error {
	var scopes string
	var created, expires int64
	if err := row.Scan(append([]any{&k.ID, &k.UserID, &k.Name, &k.Prefix, &scopes, &created, &expires, &k.LastUsedOn}, more...)...); err != nil {
		return err
	}
	k.Scopes = strings.Fields(scopes)
	k.CreatedAt, k.ExpiresAt = time.Unix(created, 0), time.Unix(expires, 0)
	return nil
}

// ListAPIKeys returns the user's keys for the client, newest first, including
// recently expired ones.
func (s *Store) ListAPIKeys(userID, clientID string) ([]APIKey, error) {
	rows, err := s.db.Query("SELECT "+apiKeyColumns+" FROM api_keys k WHERE k.tenant_id = ? AND k.user_id = ? AND k.client_id = ? ORDER BY k.created_at DESC, k.rowid DESC",
		s.tenantID, userID, clientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []APIKey
	for rows.Next() {
		var k APIKey
		if err := k.scan(rows); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// RevokeAPIKey deletes the user's key and returns it; nil when the user has
// no such key for the client.
func (s *Store) RevokeAPIKey(userID, clientID, id string) (*APIKey, error) {
	k := &APIKey{}
	err := k.scan(s.db.QueryRow("DELETE FROM api_keys AS k WHERE k.id = ? AND k.tenant_id = ? AND k.user_id = ? AND k.client_id = ? RETURNING "+strings.ReplaceAll(apiKeyColumns, "k.", ""),
		id, s.tenantID, userID, clientID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return k, nil
}

// IntrospectAPIKey returns the valid key behind token with its effective
// scopes and notes the day of use. It returns nil for anything else: no key of
// this client, expired, user gone, or no scope left.
func (s *Store) IntrospectAPIKey(client *Client, token string) (*APIKey, error) {
	now := timeNow()
	k := &APIKey{}
	var definedJSON string
	err := k.scan(s.db.QueryRow("SELECT "+apiKeyColumns+`, c.api_key_scopes FROM api_keys k
		JOIN clients c ON c.id = k.client_id AND c.tenant_id = k.tenant_id
		JOIN users u ON u.id = k.user_id AND u.tenant_id = k.tenant_id
		WHERE k.key_hash = ? AND k.client_id = ? AND k.tenant_id = ? AND k.expires_at > ?`,
		hashAPIKey(token), client.ID, s.tenantID, now.Unix()), &definedJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var defined []string
	if err := json.Unmarshal([]byte(definedJSON), &defined); err != nil {
		return nil, fmt.Errorf("api_key_scopes of client %s: %w", client.ID, err)
	}
	if k.Scopes = effectiveScopes(k.Scopes, defined); len(k.Scopes) == 0 {
		return nil, nil
	}
	if day := now.UTC().Format(dayFormat); k.LastUsedOn != day {
		if _, err := s.db.Exec("UPDATE api_keys SET last_used_on = ? WHERE id = ? AND tenant_id = ?", day, k.ID, s.tenantID); err != nil {
			log.Printf("[iam.api_keys] last used tenant=%q: %v", s.tenantID, err)
		}
	}
	return k, nil
}
