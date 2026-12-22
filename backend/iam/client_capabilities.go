package iam

import (
	"database/sql"
	"errors"
	"slices"
)

// Scoped platform tokens (#35). A confidential client of the platform tenant
// may carry capabilities; its client_credentials tokens then act for the
// operator tool or a relay instead of the admin password. The checks read the
// stored row on every request, so revoking a capability works at once.
const (
	// CapPlatformAdmin allows every platform admin operation, across tenants.
	CapPlatformAdmin = "platform:admin"
	// CapSuppressionWrite allows createSuppression only.
	CapSuppressionWrite = "suppression:write"
)

var knownCapabilities = []string{CapPlatformAdmin, CapSuppressionWrite}

var (
	ErrUnknownCapability      = errors.New("unknown capability")
	ErrPublicClientCapability = errors.New("capabilities require a confidential client")
)

// The table carries no tenant_id: a row hangs off its client and goes with it.
// Every query reaches the tenant through clients.tenant_id.
const clientCapabilitySchema = `
CREATE TABLE IF NOT EXISTS client_capabilities (
	client_id TEXT NOT NULL REFERENCES clients(id) ON DELETE CASCADE,
	capability TEXT NOT NULL,
	PRIMARY KEY (client_id, capability)
);
`

// EnsureClientCapabilitySchema creates the table. migrate and NewStore run it.
func EnsureClientCapabilitySchema(db *sql.DB) error {
	_, err := db.Exec(clientCapabilitySchema)
	return err
}

// ClientCapabilities lists the client's capabilities, sorted.
func (s *Store) ClientCapabilities(clientID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT cc.capability FROM client_capabilities cc
		JOIN clients c ON c.id = cc.client_id
		WHERE cc.client_id = ? AND c.tenant_id = ? ORDER BY cc.capability`, clientID, s.tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	caps := []string{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		caps = append(caps, c)
	}
	return caps, rows.Err()
}

// SetClientCapabilities replaces the client's capabilities. It refuses unknown
// names, public clients, and clients of other tenants (sql.ErrNoRows).
func (s *Store) SetClientCapabilities(clientID string, caps []string) error {
	for _, c := range caps {
		if !slices.Contains(knownCapabilities, c) {
			return ErrUnknownCapability
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var public bool
	if err := tx.QueryRow("SELECT public FROM clients WHERE id = ? AND tenant_id = ?", clientID, s.tenantID).Scan(&public); err != nil {
		return err
	}
	if public && len(caps) > 0 {
		return ErrPublicClientCapability
	}
	if _, err := tx.Exec("DELETE FROM client_capabilities WHERE client_id = ?", clientID); err != nil {
		return err
	}
	for _, c := range caps {
		if _, err := tx.Exec("INSERT OR IGNORE INTO client_capabilities (client_id, capability) VALUES (?, ?)", clientID, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}
