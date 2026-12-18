package iam

import (
	"database/sql"
	"fmt"
	"strings"
)

// MigrateFederatedIdentitiesTenantUnique scopes federated identity uniqueness
// to the tenant (issue #358).
//
// The table shipped with UNIQUE(provider, provider_sub) across all tenants, so a
// Google account linked in one tenant could not sign in to another, and the
// failing INSERT revealed the foreign link. SQLite cannot drop a table
// constraint, so this rebuilds the table with UNIQUE(provider, provider_sub,
// tenant_id) in one transaction and copies every row.
//
// Idempotent: it rebuilds only while the live schema still carries the old
// two-column unique index. A missing table (fresh boot) is a no-op.
func MigrateFederatedIdentitiesTenantUnique(db *sql.DB) error {
	old, err := hasGlobalFederatedUnique(db)
	if err != nil {
		return fmt.Errorf("migrate federated_identities unique: %w", err)
	}
	if !old {
		return nil
	}
	if err := rebuildFederatedIdentities(db); err != nil {
		return fmt.Errorf("migrate federated_identities unique: %w", err)
	}
	return nil
}

// hasGlobalFederatedUnique reports whether federated_identities carries a
// unique index on exactly (provider, provider_sub). PRAGMA index_list returns
// no rows for a missing table.
func hasGlobalFederatedUnique(db *sql.DB) (bool, error) {
	rows, err := db.Query("PRAGMA index_list(federated_identities)")
	if err != nil {
		return false, err
	}
	var unique []string
	for rows.Next() {
		var (
			seq, isUnique, partial int
			name, origin           string
		)
		if err := rows.Scan(&seq, &name, &isUnique, &origin, &partial); err != nil {
			rows.Close()
			return false, err
		}
		if isUnique == 1 {
			unique = append(unique, name)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}

	for _, name := range unique {
		cols, err := indexColumns(db, name)
		if err != nil {
			return false, err
		}
		if strings.Join(cols, ",") == "provider,provider_sub" {
			return true, nil
		}
	}
	return false, nil
}

func indexColumns(db *sql.DB, index string) ([]string, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA index_info(%q)", index))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var (
			seqno, cid int
			name       sql.NullString
		)
		if err := rows.Scan(&seqno, &cid, &name); err != nil {
			return nil, err
		}
		cols = append(cols, name.String)
	}
	return cols, rows.Err()
}

// rebuildFederatedIdentities applies the standard SQLite table rebuild. The
// table has no foreign keys in either direction, so no FK pragma is needed.
func rebuildFederatedIdentities(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE federated_identities_new (
			provider TEXT NOT NULL,
			provider_sub TEXT NOT NULL,
			user_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			UNIQUE(provider, provider_sub, tenant_id)
		)`,
		`INSERT INTO federated_identities_new (provider, provider_sub, user_id, tenant_id, created_at)
			SELECT provider, provider_sub, user_id, tenant_id, created_at FROM federated_identities`,
		`DROP TABLE federated_identities`,
		`ALTER TABLE federated_identities_new RENAME TO federated_identities`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("rebuild federated_identities: %w", err)
		}
	}
	return tx.Commit()
}

// DeleteOrphanedFederatedIdentities removes links whose user has no users row
// in the link's tenant (issue #397). DeleteUser left such links behind before
// #397, and a stale link blocks the identity from signing in to that tenant.
//
// Idempotent: valid links and other tenants' links stay. A missing table
// (fresh boot) is a no-op.
func DeleteOrphanedFederatedIdentities(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'federated_identities'").Scan(&n); err != nil {
		return fmt.Errorf("delete orphaned federated_identities: %w", err)
	}
	if n == 0 {
		return nil
	}
	_, err := db.Exec(`DELETE FROM federated_identities WHERE NOT EXISTS
		(SELECT 1 FROM users WHERE users.id = federated_identities.user_id AND users.tenant_id = federated_identities.tenant_id)`)
	if err != nil {
		return fmt.Errorf("delete orphaned federated_identities: %w", err)
	}
	return nil
}
