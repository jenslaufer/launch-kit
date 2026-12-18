package marketing

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// MigrateContactsUserIDFK hardens the contacts.user_id foreign key (issue #269).
//
// The column shipped as a bare `user_id TEXT REFERENCES users(id)` with the
// default NO ACTION delete rule — so deleting a user that a contact still
// pointed at failed with an FK violation, and nothing stopped a contact from
// linking to a user in a DIFFERENT tenant. This migration rebuilds contacts with
// `ON DELETE SET NULL` (a deleted app-user simply unlinks the marketing contact,
// which is preserved) and installs same-tenant triggers that reject linking a
// contact to a user outside its own tenant.
//
// Idempotent: it rebuilds only when the user_id FK is not already SET NULL, and
// (re)creates the triggers with IF NOT EXISTS. Existing rows are copied verbatim,
// so legacy data — including any pre-existing cross-tenant links — is preserved;
// the same-tenant rule is enforced from this point forward on INSERT/UPDATE.
func MigrateContactsUserIDFK(db *sql.DB) error {
	exists, err := tableExists(db, "contacts")
	if err != nil {
		return fmt.Errorf("migrate contacts user_id fk: %w", err)
	}
	if !exists {
		return nil // fresh boot before schema creation; nothing to do
	}

	// Only operate on a canonical contacts table. An ancient/partial contacts
	// (e.g. one missing user_id or a NOT NULL column) predates the marketing code
	// that requires those columns and is not something this migration can safely
	// rebuild or attach a user_id trigger to — leave it untouched.
	present, err := contactsColumns(db)
	if err != nil {
		return fmt.Errorf("migrate contacts user_id fk: %w", err)
	}
	for _, c := range []string{
		"user_id", "tenant_id", "email", "unsubscribe_token",
		"consent_source", "consent_at", "created_at",
	} {
		if !present[c] {
			return nil
		}
	}

	onDelete, hasFK, err := contactsUserIDOnDelete(db)
	if err != nil {
		return fmt.Errorf("migrate contacts user_id fk: %w", err)
	}
	if !hasFK || !strings.EqualFold(onDelete, "SET NULL") {
		if err := rebuildContactsWithSetNull(db); err != nil {
			return fmt.Errorf("migrate contacts user_id fk: %w", err)
		}
	}
	return ensureContactsSameTenantTriggers(db)
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name,
	).Scan(&n)
	return n > 0, err
}

// contactsUserIDOnDelete returns the ON DELETE action of the contacts.user_id
// foreign key and whether such a foreign key exists at all.
func contactsUserIDOnDelete(db *sql.DB) (onDelete string, found bool, err error) {
	rows, err := db.Query("PRAGMA foreign_key_list(contacts)")
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, seq                              int
			table, from, to, onUpd, onDel, match string
		)
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpd, &onDel, &match); err != nil {
			return "", false, err
		}
		if from == "user_id" && table == "users" {
			return onDel, true, nil
		}
	}
	return "", false, rows.Err()
}

// rebuildContactsWithSetNull applies the standard SQLite table-rebuild to change
// the user_id delete rule to SET NULL. It runs on a single pinned connection with
// foreign keys disabled so DROP TABLE does not cascade into child rows, and it
// always restores enforcement before the connection returns to the pool.
func rebuildContactsWithSetNull(db *sql.DB) error {
	// Copy only the columns the existing contacts table actually has. On modern
	// installs that is the full set; on an ancient/partial contacts table (which
	// carries no rows here) it avoids "no such column" while missing columns fall
	// back to contacts_new's defaults.
	present, err := contactsColumns(db)
	if err != nil {
		return err
	}
	targetCols := []string{
		"id", "tenant_id", "email", "name", "user_id", "unsubscribed",
		"unsubscribe_token", "invite_token", "invite_token_expires_at",
		"consent_source", "consent_at", "created_at", "attributes",
	}
	var copyCols []string
	for _, c := range targetCols {
		if present[c] {
			copyCols = append(copyCols, c)
		}
	}
	colList := strings.Join(copyCols, ", ")

	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return fmt.Errorf("disable foreign keys: %w", err)
	}
	// Restore enforcement on this connection no matter how we exit.
	defer conn.ExecContext(ctx, "PRAGMA foreign_keys=ON")

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE contacts_new (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
			unsubscribed INTEGER NOT NULL DEFAULT 0,
			unsubscribe_token TEXT UNIQUE NOT NULL,
			invite_token TEXT UNIQUE,
			invite_token_expires_at DATETIME,
			consent_source TEXT NOT NULL,
			consent_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			attributes TEXT NOT NULL DEFAULT '{}',
			UNIQUE(tenant_id, email)
		)`,
		fmt.Sprintf("INSERT INTO contacts_new (%s) SELECT %s FROM contacts", colList, colList),
		`DROP TABLE contacts`,
		`ALTER TABLE contacts_new RENAME TO contacts`,
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("rebuild contacts: %w", err)
		}
	}
	return tx.Commit()
}

// contactsColumns returns the set of column names currently on the contacts
// table.
func contactsColumns(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query("PRAGMA table_info(contacts)")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var (
			cid         int
			name, typ   string
			notNull, pk int
			dflt        sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// ensureContactsSameTenantTriggers installs BEFORE INSERT/UPDATE triggers that
// reject a contacts.user_id referencing a user in another tenant (or a user that
// does not exist). The `IS NOT` comparison is NULL-safe: a missing user yields a
// NULL tenant_id, which never equals the contact's non-null tenant_id, so the
// link is rejected. The FK's ON DELETE SET NULL sets user_id to NULL, which the
// `WHEN NEW.user_id IS NOT NULL` guard skips.
func ensureContactsSameTenantTriggers(db *sql.DB) error {
	triggers := []string{
		`CREATE TRIGGER IF NOT EXISTS contacts_user_same_tenant_insert
		 BEFORE INSERT ON contacts
		 FOR EACH ROW WHEN NEW.user_id IS NOT NULL
		 BEGIN
			SELECT RAISE(ABORT, 'contacts.user_id must reference a user in the same tenant')
			WHERE (SELECT tenant_id FROM users WHERE id = NEW.user_id) IS NOT NEW.tenant_id;
		 END`,
		`CREATE TRIGGER IF NOT EXISTS contacts_user_same_tenant_update
		 BEFORE UPDATE OF user_id ON contacts
		 FOR EACH ROW WHEN NEW.user_id IS NOT NULL
		 BEGIN
			SELECT RAISE(ABORT, 'contacts.user_id must reference a user in the same tenant')
			WHERE (SELECT tenant_id FROM users WHERE id = NEW.user_id) IS NOT NEW.tenant_id;
		 END`,
	}
	for _, s := range triggers {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("create contacts same-tenant trigger: %w", err)
		}
	}
	return nil
}
