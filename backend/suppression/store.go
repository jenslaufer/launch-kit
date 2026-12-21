// Package suppression keeps the addresses Amazon SES reported as hard-bounced
// or complained, and stops every mail to them. The list is global, not per
// tenant: all tenants share the SES sending reputation.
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
)

// ErrNotFound means the address is not on the list.
var ErrNotFound = errors.New("suppression not found")

// Entry is one suppressed address and the SES report that caused it.
type Entry struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Reason is ReasonBounce (a permanent bounce) or ReasonComplaint.
	Reason string `json:"reason"`
	// Detail is the SES bounce subtype or complaint feedback type.
	Detail       string    `json:"detail"`
	SESMessageID string    `json:"ses_message_id"`
	CreatedAt    time.Time `json:"created_at"`
}

// Normalize trims and lowercases an address, the key of the list.
func Normalize(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// Store is the suppression list.
type Store struct {
	db *sql.DB
}

// NewStore creates the table when missing.
func NewStore(db *sql.DB) (*Store, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS email_suppressions (
		email TEXT PRIMARY KEY,
		id TEXT NOT NULL UNIQUE,
		reason TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT '',
		ses_message_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	)`)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// Add suppresses e.Email. It reports false when the address was already on
// the list; the first report stays, so repeated notifications change nothing.
func (s *Store) Add(e Entry) (bool, error) {
	email := Normalize(e.Email)
	if email == "" {
		return false, errors.New("suppression: empty email")
	}
	if e.Reason != ReasonBounce && e.Reason != ReasonComplaint {
		return false, fmt.Errorf("suppression: unknown reason %q", e.Reason)
	}
	res, err := s.db.Exec(
		`INSERT INTO email_suppressions (email, id, reason, detail, ses_message_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(email) DO NOTHING`,
		email, uuid.NewString(), e.Reason, e.Detail, e.SESMessageID, time.Now().UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

const columns = "id, email, reason, detail, ses_message_id, created_at"

func scan(row interface{ Scan(...any) error }) (*Entry, error) {
	var e Entry
	if err := row.Scan(&e.ID, &e.Email, &e.Reason, &e.Detail, &e.SESMessageID, &e.CreatedAt); err != nil {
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
			Detail: "reason=" + e.Reason + " ses_message_id=" + e.SESMessageID,
		}); err != nil {
			log.Printf("suppression: audit skipped send tenant=%q: %v", tenantID, err)
		}
	}
	return true, nil
}
