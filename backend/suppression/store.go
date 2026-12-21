// Package suppression keeps the addresses that hard-bounced, complained or
// were blocked by an admin, and stops every mail to them. The list is global,
// not per tenant: all tenants share the sending reputation of the mail
// provider. Reports come from provider adapters (ses.go: Amazon SES via SNS)
// or from the admin API, which any other provider can feed through a relay.
package suppression

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/audit"
)

const (
	ReasonBounce    = "bounce"
	ReasonComplaint = "complaint"
	ReasonManual    = "manual"
)

// Sources the code sets itself; a relay names its provider in its own word.
const (
	SourceSES    = "ses"
	SourceManual = "manual"
)

// ErrNotFound means the address is not on the list.
var ErrNotFound = errors.New("suppression not found")

// Entry is one suppressed address and the report that caused it.
type Entry struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Reason is ReasonBounce (a permanent bounce), ReasonComplaint or ReasonManual.
	Reason string `json:"reason"`
	// Detail is the provider's bounce subtype or complaint type.
	Detail string `json:"detail"`
	// Source names who reported: SourceSES, SourceManual or a relay's provider.
	Source string `json:"source"`
	// MessageID is the provider's id of the mail it reported on.
	MessageID string    `json:"message_id"`
	CreatedAt time.Time `json:"created_at"`
}

// Normalize trims and lowercases an address, the key of the list.
func Normalize(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// Store is the suppression list.
type Store struct {
	db *sql.DB
}

// NewStore creates the table when missing and migrates the first release's
// table (ses_message_id, no source; every row came from SES). The migration
// only adds columns: ses_message_id stays, so a rollback to that release
// still reads and writes the table.
func NewStore(db *sql.DB) (*Store, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS email_suppressions (
		email TEXT PRIMARY KEY,
		id TEXT NOT NULL UNIQUE,
		reason TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT '',
		message_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	)`)
	if err != nil {
		return nil, err
	}
	if err := migrateSESColumns(db); err != nil {
		return nil, fmt.Errorf("suppression: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

func migrateSESColumns(db *sql.DB) error {
	var current int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('email_suppressions') WHERE name = 'message_id'`).Scan(&current); err != nil || current > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`ALTER TABLE email_suppressions ADD COLUMN source TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE email_suppressions ADD COLUMN message_id TEXT NOT NULL DEFAULT ''`,
		`UPDATE email_suppressions SET source = '` + SourceSES + `', message_id = ses_message_id`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Add suppresses e.Email. It reports false when the address was already on
// the list; the first report stays, so repeated notifications change nothing.
func (s *Store) Add(e Entry) (bool, error) {
	email := Normalize(e.Email)
	if email == "" {
		return false, errors.New("suppression: empty email")
	}
	if !ValidReason(e.Reason) {
		return false, fmt.Errorf("suppression: unknown reason %q", e.Reason)
	}
	if e.Source == "" {
		e.Source = SourceManual
	}
	res, err := s.db.Exec(
		`INSERT INTO email_suppressions (email, id, reason, detail, source, message_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(email) DO NOTHING`,
		email, uuid.NewString(), e.Reason, e.Detail, e.Source, e.MessageID, time.Now().UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ValidReason reports whether r is ReasonBounce, ReasonComplaint or ReasonManual.
func ValidReason(r string) bool {
	return r == ReasonBounce || r == ReasonComplaint || r == ReasonManual
}

// auditDetail describes an entry for the platform tenant's audit log,
// without the address.
func (e *Entry) auditDetail() string {
	return "reason=" + e.Reason + " source=" + e.Source + " message_id=" + e.MessageID
}

const columns = "id, email, reason, detail, source, message_id, created_at"

func scan(row interface{ Scan(...any) error }) (*Entry, error) {
	var e Entry
	if err := row.Scan(&e.ID, &e.Email, &e.Reason, &e.Detail, &e.Source, &e.MessageID, &e.CreatedAt); err != nil {
		return nil, err
	}
	return &e, nil
}

// Get returns the entry for email, or nil when it is not suppressed.
func (s *Store) Get(email string) (*Entry, error) {
	e, err := scan(s.db.QueryRow("SELECT "+columns+" FROM email_suppressions WHERE email = ?", Normalize(email)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// List returns one page, newest first.
func (s *Store) List(limit, offset int) ([]Entry, error) {
	rows, err := s.db.Query("SELECT "+columns+" FROM email_suppressions ORDER BY created_at DESC, email LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// Delete removes email from the list and returns the removed entry.
func (s *Store) Delete(email string) (*Entry, error) {
	e, err := scan(s.db.QueryRow("DELETE FROM email_suppressions WHERE email = ? RETURNING "+columns, Normalize(email)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// Guard is the check in front of every send (marketing.Suppressor). It
// audits each skipped send; the entry names the suppression, not the address.
type Guard struct {
	Store *Store
	Audit *audit.Log // nil: no audit
}

// Suppressed reports whether to must get no mail. A lookup error is
// returned, so the caller sends nothing.
func (g *Guard) Suppressed(tenantID, to string) (bool, error) {
	e, err := g.Store.Get(to)
	if err != nil || e == nil {
		return false, err
	}
	if g.Audit != nil {
		if err := g.Audit.Record(audit.Entry{
			TenantID: tenantID, Actor: "system", Action: audit.ActionMailSuppressed,
			Target: "suppression", TargetID: e.ID, Result: audit.ResultSuccess,
			// The sending tenant may not be the one whose mail was reported:
			// no message id here, it can name another tenant's domain.
			Detail: "reason=" + e.Reason + " source=" + e.Source,
		}); err != nil {
			log.Printf("suppression: audit skipped send tenant=%q: %v", tenantID, err)
		}
	}
	return true, nil
}
