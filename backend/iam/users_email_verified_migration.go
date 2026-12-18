package iam

import (
	"database/sql"
	"fmt"
)

// MigrateUsersEmailVerified adds users.email_verified (#430) and, in the same
// transaction, marks the users whose email is already proven: admins, users
// with a federated identity, and users activated from a mailed invite.
// Self-registered password users stay unverified; their first Google sign-in
// asks for a password reset.
//
// Idempotent: it runs only while the column is missing, so a later startup
// never verifies users registered since. A fresh boot creates the column with
// the table and skips it.
func MigrateUsersEmailVerified(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'email_verified'").Scan(&n); err != nil {
		return fmt.Errorf("migrate users email_verified: %w", err)
	}
	if n > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("migrate users email_verified: %w", err)
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		"ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0",
		`UPDATE users SET email_verified = 1 WHERE role = 'admin'
			OR EXISTS (SELECT 1 FROM federated_identities f WHERE f.user_id = users.id AND f.tenant_id = users.tenant_id)
			OR EXISTS (SELECT 1 FROM contacts c WHERE c.user_id = users.id AND c.tenant_id = users.tenant_id)`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("migrate users email_verified: %w", err)
		}
	}
	return tx.Commit()
}
