package marketing

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Store struct {
	db       *sql.DB
	tenantID string
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// ForTenant returns a copy of the store scoped to the given tenant.
func (s *Store) ForTenant(tenantID string) *Store {
	return &Store{db: s.db, tenantID: tenantID}
}

// TenantID returns the tenant scope of this store.
func (s *Store) TenantID() string {
	return s.tenantID
}

// --- Contacts ---

// InviteTokenTTL is the validity period for invite/activation tokens.
const InviteTokenTTL = 7 * 24 * time.Hour

// MaxContactAttributes caps the attribute keys a contact may hold.
const MaxContactAttributes = 20

// attrKeyRe bounds attribute keys: lowercase alphanumerics and underscores,
// 1–40 chars. Mail templates substitute exactly this key shape.
var attrKeyRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// ValidateContactAttributes enforces the attribute limits on every write path:
// at most MaxContactAttributes keys, each key matching attrKeyRe, each value at
// most 500 characters. A nil or empty map is valid.
// The error wraps ErrInvalidAttributes and names the key and the broken rule.
func ValidateContactAttributes(attrs map[string]string) error {
	if len(attrs) > MaxContactAttributes {
		return fmt.Errorf("%w: %d keys, at most %d allowed", ErrInvalidAttributes, len(attrs), MaxContactAttributes)
	}
	for k, v := range attrs {
		if !attrKeyRe.MatchString(k) {
			return fmt.Errorf("%w: key %q must match ^[a-z0-9_]{1,40}$", ErrInvalidAttributes, k)
		}
		if utf8.RuneCountInString(v) > 500 {
			return fmt.Errorf("%w: value of %q exceeds 500 characters", ErrInvalidAttributes, k)
		}
	}
	return nil
}

// encodeContactAttributes validates attrs and returns the non-nil map plus its
// JSON form for the attributes column.
func encodeContactAttributes(attrs map[string]string) (map[string]string, string, error) {
	if err := ValidateContactAttributes(attrs); err != nil {
		return nil, "", err
	}
	if attrs == nil {
		attrs = map[string]string{}
	}
	raw, err := json.Marshal(attrs)
	return attrs, string(raw), err
}

// decodeContactAttributes parses the stored attributes JSON blob into a non-nil
// map. A malformed value is logged with its contact and reads as empty, so one
// corrupt row never fails a contact read (nil would render as `null` in the API).
func decodeContactAttributes(raw, contactID string) map[string]string {
	attrs := map[string]string{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &attrs); err != nil {
			log.Printf("contacts: contact %s: malformed attributes JSON ignored: %v", contactID, err)
			return map[string]string{}
		}
	}
	return attrs
}

func (s *Store) CreateContact(email, name, consentSource string) (*Contact, error) {
	return s.CreateContactWithAttributes(email, name, consentSource, nil)
}

// CreateContactWithAttributes creates a contact and its attributes in one
// insert, so a contact never exists without the attributes it was created with.
// Invalid attributes fail with ErrInvalidAttributes before anything is written.
func (s *Store) CreateContactWithAttributes(email, name, consentSource string, attrs map[string]string) (*Contact, error) {
	return insertContact(s.db, s.tenantID, email, name, consentSource, attrs, time.Now().UTC())
}

// execer is what insertContact needs from *sql.DB or *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// insertContact writes a new contact with consent_at = now, through db or a
// transaction.
func insertContact(db execer, tenantID, email, name, consentSource string, attrs map[string]string, now time.Time) (*Contact, error) {
	attrs, rawAttrs, err := encodeContactAttributes(attrs)
	if err != nil {
		return nil, err
	}
	inviteToken := uuid.NewString()
	expiresAt := now.Add(InviteTokenTTL)
	c := &Contact{
		ID:                   uuid.NewString(),
		TenantID:             tenantID,
		Email:                email,
		Name:                 name,
		UnsubscribeToken:     uuid.NewString(),
		InviteToken:          &inviteToken,
		InviteTokenExpiresAt: &expiresAt,
		ConsentSource:        consentSource,
		ConsentAt:            now,
		CreatedAt:            now,
		Attributes:           attrs,
	}

	_, err = db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, invite_token_expires_at, consent_source, consent_at, created_at, attributes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.Email, c.Name, c.UnsubscribeToken, c.InviteToken, c.InviteTokenExpiresAt, c.ConsentSource, c.ConsentAt, c.CreatedAt, rawAttrs,
	)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return c, nil
}

func (s *Store) GetContactByID(id string) (*Contact, error) {
	c := &Contact{}
	var userID, inviteToken sql.NullString
	var inviteExpiry sql.NullTime
	var unsub int
	var attrs string
	err := s.db.QueryRow(
		`SELECT id, tenant_id, email, name, user_id, unsubscribed, unsubscribe_token, invite_token, invite_token_expires_at, consent_source, consent_at, created_at, attributes
		 FROM contacts WHERE id = ? AND tenant_id = ?`, id, s.tenantID,
	).Scan(&c.ID, &c.TenantID, &c.Email, &c.Name, &userID, &unsub, &c.UnsubscribeToken, &inviteToken, &inviteExpiry, &c.ConsentSource, &c.ConsentAt, &c.CreatedAt, &attrs)
	if err != nil {
		return nil, err
	}
	c.Unsubscribed = unsub != 0
	if userID.Valid {
		c.UserID = &userID.String
	}
	if inviteToken.Valid {
		c.InviteToken = &inviteToken.String
	}
	if inviteExpiry.Valid {
		c.InviteTokenExpiresAt = &inviteExpiry.Time
	}
	c.Attributes = decodeContactAttributes(attrs, c.ID)
	return c, nil
}

// RefreshInviteToken rotates a contact's invite/activation token and resets its
// TTL, returning the new token. Used to replace an expired token before it would
// otherwise go into a campaign mail as a dead activation link.
func (s *Store) RefreshInviteToken(contactID string) (string, error) {
	newToken := uuid.NewString()
	expiresAt := time.Now().UTC().Add(InviteTokenTTL)
	_, err := s.db.Exec(
		"UPDATE contacts SET invite_token = ?, invite_token_expires_at = ? WHERE id = ? AND tenant_id = ?",
		newToken, expiresAt, contactID, s.tenantID,
	)
	if err != nil {
		return "", err
	}
	return newToken, nil
}

func (s *Store) GetContactByEmail(email string) (*Contact, error) {
	return s.contactByEmail(`email = ?1 AND tenant_id = ?2`, email)
}

// leadContact finds a contact by address in any letter case, preferring the
// exact spelling. Rows that differ only in case may coexist. Callers check
// leadStatus first; ordering an unsubscribed row first guards the race where
// one unsubscribes between that check and this lookup.
func (s *Store) leadContact(email string) (*Contact, error) {
	return s.contactByEmail(`tenant_id = ?2 AND lower(email) = lower(?1)
		 ORDER BY unsubscribed DESC, email = ?1 DESC LIMIT 1`, email)
}

// contactByEmail reads one contact; where binds ?1 to email and ?2 to the tenant.
func (s *Store) contactByEmail(where, email string) (*Contact, error) {
	c := &Contact{}
	var userID, inviteToken sql.NullString
	var unsub int
	var attrs string
	err := s.db.QueryRow(
		`SELECT id, tenant_id, email, name, user_id, unsubscribed, unsubscribe_token, invite_token, consent_source, consent_at, created_at, attributes
		 FROM contacts WHERE `+where, email, s.tenantID,
	).Scan(&c.ID, &c.TenantID, &c.Email, &c.Name, &userID, &unsub, &c.UnsubscribeToken, &inviteToken, &c.ConsentSource, &c.ConsentAt, &c.CreatedAt, &attrs)
	if err != nil {
		return nil, err
	}
	c.Unsubscribed = unsub != 0
	if userID.Valid {
		c.UserID = &userID.String
	}
	if inviteToken.Valid {
		c.InviteToken = &inviteToken.String
	}
	c.Attributes = decodeContactAttributes(attrs, c.ID)
	return c, nil
}

func (s *Store) ListContacts() ([]Contact, error) {
	rows, err := s.db.Query(
		`SELECT id, tenant_id, email, name, user_id, unsubscribed, consent_source, consent_at, created_at, attributes
		 FROM contacts WHERE tenant_id = ? ORDER BY created_at DESC`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var contacts []Contact
	for rows.Next() {
		var c Contact
		var userID sql.NullString
		var unsub int
		var attrs string
		if err := rows.Scan(&c.ID, &c.TenantID, &c.Email, &c.Name, &userID, &unsub, &c.ConsentSource, &c.ConsentAt, &c.CreatedAt, &attrs); err != nil {
			return nil, err
		}
		c.Unsubscribed = unsub != 0
		if userID.Valid {
			c.UserID = &userID.String
		}
		c.Attributes = decodeContactAttributes(attrs, c.ID)
		contacts = append(contacts, c)
	}
	return contacts, rows.Err()
}

func (s *Store) UpdateContact(id, name, email string) (*Contact, error) {
	contact, err := s.GetContactByID(id)
	if err != nil {
		return nil, ErrContactNotFound
	}
	if name != "" {
		contact.Name = name
	}
	if email != "" {
		contact.Email = email
	}
	_, err = s.db.Exec("UPDATE contacts SET name = ?, email = ? WHERE id = ? AND tenant_id = ?",
		contact.Name, contact.Email, contact.ID, s.tenantID)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return contact, nil
}

func (s *Store) DeleteContact(id string) error {
	result, err := s.db.Exec("DELETE FROM contacts WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrContactNotFound
	}
	return nil
}

func (s *Store) UnsubscribeContact(token string) error {
	result, err := s.db.Exec("UPDATE contacts SET unsubscribed = 1 WHERE unsubscribe_token = ? AND tenant_id = ?", token, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("invalid unsubscribe token")
	}
	return nil
}

func (s *Store) ImportContacts(contacts []ContactImport) (imported int, skipped int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(
		`INSERT OR IGNORE INTO contacts (id, tenant_id, email, name, unsubscribe_token, invite_token, invite_token_expires_at, consent_source, consent_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'import', ?, ?)`,
	)
	if err != nil {
		return 0, 0, err
	}
	defer stmt.Close()

	now := time.Now().UTC()
	expiresAt := now.Add(InviteTokenTTL)
	for _, c := range contacts {
		result, err := stmt.Exec(uuid.NewString(), s.tenantID, c.Email, c.Name, uuid.NewString(), uuid.NewString(), expiresAt, now, now)
		if err != nil {
			return imported, skipped, err
		}
		rows, _ := result.RowsAffected()
		if rows > 0 {
			imported++
		} else {
			skipped++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return imported, skipped, nil
}

func (s *Store) GetContactByUnsubscribeToken(token string) (*Contact, error) {
	c := &Contact{}
	var userID, inviteToken sql.NullString
	var unsub int
	var attrs string
	err := s.db.QueryRow(
		`SELECT id, tenant_id, email, name, user_id, unsubscribed, unsubscribe_token, invite_token, consent_source, consent_at, created_at, attributes
		 FROM contacts WHERE unsubscribe_token = ? AND tenant_id = ?`, token, s.tenantID,
	).Scan(&c.ID, &c.TenantID, &c.Email, &c.Name, &userID, &unsub, &c.UnsubscribeToken, &inviteToken, &c.ConsentSource, &c.ConsentAt, &c.CreatedAt, &attrs)
	if err != nil {
		return nil, err
	}
	c.Unsubscribed = unsub != 0
	c.Attributes = decodeContactAttributes(attrs, c.ID)
	if userID.Valid {
		c.UserID = &userID.String
	}
	if inviteToken.Valid {
		c.InviteToken = &inviteToken.String
	}
	return c, nil
}

// ListContactsWithSegments returns all contacts with their segments populated.
func (s *Store) ListContactsWithSegments() ([]Contact, error) {
	contacts, err := s.ListContacts()
	if err != nil {
		return nil, err
	}
	// One query for all memberships instead of one per contact.
	rows, err := s.db.Query(
		`SELECT cs.contact_id, s.id, s.name, s.description, s.confirm_mail_slug, s.confirm_locale, s.confirm_page_url, s.created_at
		 FROM segments s
		 JOIN contact_segments cs ON s.id = cs.segment_id
		 WHERE s.tenant_id = ?
		 ORDER BY s.name`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byContact := map[string][]Segment{}
	for rows.Next() {
		var contactID string
		var seg Segment
		if err := rows.Scan(&contactID, &seg.ID, &seg.Name, &seg.Description, &seg.ConfirmMailSlug, &seg.ConfirmLocale, &seg.ConfirmPageURL, &seg.CreatedAt); err != nil {
			return nil, err
		}
		byContact[contactID] = append(byContact[contactID], seg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range contacts {
		contacts[i].Segments = byContact[contacts[i].ID]
	}
	return contacts, nil
}

// CreateContactFull inserts a contact with all fields preserved (for migration import).
func (s *Store) CreateContactFull(email, name, consentSource string, unsubscribed bool, consentAt, createdAt time.Time, inviteToken *string, attrs map[string]string) (*Contact, error) {
	attrs, rawAttrs, err := encodeContactAttributes(attrs)
	if err != nil {
		return nil, err
	}
	c := &Contact{
		ID:               uuid.NewString(),
		TenantID:         s.tenantID,
		Email:            email,
		Name:             name,
		Unsubscribed:     unsubscribed,
		UnsubscribeToken: uuid.NewString(),
		InviteToken:      inviteToken,
		ConsentSource:    consentSource,
		ConsentAt:        consentAt,
		CreatedAt:        createdAt,
		Attributes:       attrs,
	}
	_, err = s.db.Exec(
		`INSERT INTO contacts (id, tenant_id, email, name, unsubscribed, unsubscribe_token, invite_token, consent_source, consent_at, created_at, attributes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.Email, c.Name, c.Unsubscribed, c.UnsubscribeToken, c.InviteToken, c.ConsentSource, c.ConsentAt, c.CreatedAt, rawAttrs,
	)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// CreateCampaignFull inserts a campaign with status and timestamps preserved (for migration import).
func (s *Store) CreateCampaignFull(mailID, status string, sentAt *time.Time, createdAt time.Time, segmentIDs []string, mailSnapshot *Mail) (*Campaign, error) {
	c := &Campaign{
		ID:        uuid.NewString(),
		TenantID:  s.tenantID,
		MailID:    mailID,
		Status:    status,
		SentAt:    sentAt,
		CreatedAt: createdAt,
	}

	var snapshotJSON string
	if mailSnapshot != nil {
		data, _ := json.Marshal(mailSnapshot)
		snapshotJSON = string(data)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO campaigns (id, tenant_id, mail_id, mail_snapshot, status, sent_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.MailID, snapshotJSON, c.Status, c.SentAt, c.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	for _, segID := range segmentIDs {
		_, err = tx.Exec(
			"INSERT INTO campaign_segments (campaign_id, segment_id, tenant_id) VALUES (?, ?, ?)",
			c.ID, segID, c.TenantID,
		)
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	c.SegmentIDs = segmentIDs
	return c, nil
}

// CreateCampaignRecipient inserts a campaign recipient record (for migration import).
func (s *Store) CreateCampaignRecipient(campaignID, contactID, status, errorMessage string, sentAt, openedAt *time.Time) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO campaign_recipients (id, campaign_id, contact_id, status, error_message, sent_at, opened_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), campaignID, contactID, status, errorMessage, sentAt, openedAt,
	)
	return err
}

// --- Segments ---

func (s *Store) CreateSegment(name, description string) (*Segment, error) {
	seg := &Segment{
		ID:            uuid.NewString(),
		TenantID:      s.tenantID,
		Name:          name,
		Description:   description,
		ConfirmLocale: DefaultConfirmLocale,
		CreatedAt:     time.Now().UTC(),
	}
	_, err := s.db.Exec(
		"INSERT INTO segments (id, tenant_id, name, description, confirm_locale, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		seg.ID, seg.TenantID, seg.Name, seg.Description, seg.ConfirmLocale, seg.CreatedAt,
	)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return seg, nil
}

func (s *Store) ListSegments() ([]Segment, error) {
	rows, err := s.db.Query(
		`SELECT s.id, s.tenant_id, s.name, s.description, s.confirm_mail_slug, s.confirm_locale, s.confirm_page_url, s.created_at, COUNT(cs.contact_id) as contact_count
		 FROM segments s
		 LEFT JOIN contact_segments cs ON s.id = cs.segment_id
		 WHERE s.tenant_id = ?
		 GROUP BY s.id
		 ORDER BY s.created_at DESC`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var segments []Segment
	for rows.Next() {
		var seg Segment
		if err := rows.Scan(&seg.ID, &seg.TenantID, &seg.Name, &seg.Description, &seg.ConfirmMailSlug, &seg.ConfirmLocale, &seg.ConfirmPageURL, &seg.CreatedAt, &seg.ContactCount); err != nil {
			return nil, err
		}
		segments = append(segments, seg)
	}
	return segments, rows.Err()
}

func (s *Store) GetSegmentByID(id string) (*Segment, error) {
	seg := &Segment{}
	err := s.db.QueryRow(
		`SELECT s.id, s.tenant_id, s.name, s.description, s.confirm_mail_slug, s.confirm_locale, s.confirm_page_url, s.created_at, COUNT(cs.contact_id) as contact_count
		 FROM segments s
		 LEFT JOIN contact_segments cs ON s.id = cs.segment_id
		 WHERE s.id = ? AND s.tenant_id = ?
		 GROUP BY s.id`, id, s.tenantID,
	).Scan(&seg.ID, &seg.TenantID, &seg.Name, &seg.Description, &seg.ConfirmMailSlug, &seg.ConfirmLocale, &seg.ConfirmPageURL, &seg.CreatedAt, &seg.ContactCount)
	if err != nil {
		return nil, err
	}
	return seg, nil
}

// GetSegmentByName finds a segment by name within the tenant.
func (s *Store) GetSegmentByName(name string) (*Segment, error) {
	seg := &Segment{}
	err := s.db.QueryRow(
		`SELECT s.id, s.tenant_id, s.name, s.description, s.confirm_mail_slug, s.confirm_locale, s.confirm_page_url, s.created_at, COUNT(cs.contact_id) as contact_count
		 FROM segments s
		 LEFT JOIN contact_segments cs ON s.id = cs.segment_id
		 WHERE s.name = ? AND s.tenant_id = ?
		 GROUP BY s.id`, name, s.tenantID,
	).Scan(&seg.ID, &seg.TenantID, &seg.Name, &seg.Description, &seg.ConfirmMailSlug, &seg.ConfirmLocale, &seg.ConfirmPageURL, &seg.CreatedAt, &seg.ContactCount)
	if err != nil {
		return nil, err
	}
	return seg, nil
}

func (s *Store) UpdateSegment(id, name, description string) (*Segment, error) {
	result, err := s.db.Exec(
		"UPDATE segments SET name = ?, description = ? WHERE id = ? AND tenant_id = ?",
		name, description, id, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return nil, ErrSegmentNotFound
	}
	return s.GetSegmentByID(id)
}

// SegmentDeletion reports what DeleteSegment removed: the ON DELETE CASCADE
// drops the segment's memberships and campaign targets with it (#520).
type SegmentDeletion struct {
	Name            string
	Memberships     int
	CampaignTargets int
}

// DeleteSegment deletes the segment and returns the counts the cascade drops,
// read in the same transaction as the delete.
func (s *Store) DeleteSegment(id string) (*SegmentDeletion, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	d := &SegmentDeletion{}
	err = tx.QueryRow(
		`SELECT name,
		        (SELECT COUNT(*) FROM contact_segments WHERE segment_id = segments.id),
		        (SELECT COUNT(*) FROM campaign_segments WHERE segment_id = segments.id)
		 FROM segments WHERE id = ? AND tenant_id = ?`, id, s.tenantID,
	).Scan(&d.Name, &d.Memberships, &d.CampaignTargets)
	if err == sql.ErrNoRows {
		return nil, ErrSegmentNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec("DELETE FROM segments WHERE id = ? AND tenant_id = ?", id, s.tenantID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d, nil
}

// validateSegmentOwnership returns an error if any of the segment IDs does not
// belong to the current tenant. GetSegmentByID is already tenant-scoped, so a
// cross-tenant (or unknown) ID yields sql.ErrNoRows — we surface a uniform
// "segment not found" so existence is not leaked across tenants (issue #260).
func (s *Store) validateSegmentOwnership(segmentIDs []string) error {
	for _, id := range segmentIDs {
		if _, err := s.GetSegmentByID(id); err != nil {
			return ErrSegmentNotFound
		}
	}
	return nil
}

func (s *Store) AddContactToSegment(contactID, segmentID string) error {
	// Reject cross-tenant references: both the segment and the contact must
	// belong to the current tenant before a membership row is written (#260).
	if err := s.validateSegmentOwnership([]string{segmentID}); err != nil {
		return err
	}
	if _, err := s.GetContactByID(contactID); err != nil {
		return ErrContactNotFound
	}
	_, err := s.db.Exec(
		"INSERT OR IGNORE INTO contact_segments (contact_id, segment_id, tenant_id) VALUES (?, ?, ?)",
		contactID, segmentID, s.tenantID,
	)
	return err
}

func (s *Store) RemoveContactFromSegment(contactID, segmentID string) error {
	result, err := s.db.Exec(
		"DELETE FROM contact_segments WHERE contact_id = ? AND segment_id = ? AND tenant_id = ?",
		contactID, segmentID, s.tenantID,
	)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrNotInSegment
	}
	return nil
}

func (s *Store) GetSegmentContacts(segmentID string) ([]Contact, error) {
	rows, err := s.db.Query(
		`SELECT c.id, c.email, c.name, c.unsubscribed, c.consent_source, c.consent_at, c.created_at, c.attributes
		 FROM contacts c
		 JOIN contact_segments cs ON c.id = cs.contact_id
		 WHERE cs.segment_id = ? AND c.tenant_id = ?
		 ORDER BY c.created_at DESC`, segmentID, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var contacts []Contact
	for rows.Next() {
		var c Contact
		var unsub int
		var attrs string
		if err := rows.Scan(&c.ID, &c.Email, &c.Name, &unsub, &c.ConsentSource, &c.ConsentAt, &c.CreatedAt, &attrs); err != nil {
			return nil, err
		}
		c.Unsubscribed = unsub != 0
		c.Attributes = decodeContactAttributes(attrs, c.ID)
		contacts = append(contacts, c)
	}
	return contacts, rows.Err()
}

func (s *Store) GetContactSegments(contactID string) ([]Segment, error) {
	rows, err := s.db.Query(
		`SELECT s.id, s.name, s.description, s.confirm_mail_slug, s.confirm_locale, s.confirm_page_url, s.created_at
		 FROM segments s
		 JOIN contact_segments cs ON s.id = cs.segment_id
		 WHERE cs.contact_id = ? AND s.tenant_id = ?
		 ORDER BY s.name`, contactID, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var segments []Segment
	for rows.Next() {
		var seg Segment
		if err := rows.Scan(&seg.ID, &seg.Name, &seg.Description, &seg.ConfirmMailSlug, &seg.ConfirmLocale, &seg.ConfirmPageURL, &seg.CreatedAt); err != nil {
			return nil, err
		}
		segments = append(segments, seg)
	}
	return segments, rows.Err()
}

// --- Contact Properties ---

// SetContactProperty sets a key-value property on a contact (upsert).
func (s *Store) SetContactProperty(contactID, key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO contact_properties (contact_id, tenant_id, key, value) VALUES (?, ?, ?, ?)
		 ON CONFLICT (contact_id, key) DO UPDATE SET value = excluded.value`,
		contactID, s.tenantID, key, value,
	)
	return err
}

// GetContactProperty returns the value of a contact property.
func (s *Store) GetContactProperty(contactID, key string) (string, error) {
	var value string
	err := s.db.QueryRow(
		"SELECT value FROM contact_properties WHERE contact_id = ? AND tenant_id = ? AND key = ?",
		contactID, s.tenantID, key,
	).Scan(&value)
	if err != nil {
		return "", err
	}
	return value, nil
}

// AdjustContactProperty atomically adjusts a numeric contact property by delta
// and returns the new value. A non-numeric existing value is treated as 0
// (CAST(... AS INTEGER) returns 0 in SQLite for non-numeric text), matching
// the prior read-modify-write semantics.
func (s *Store) AdjustContactProperty(contactID, key string, delta int) (int, error) {
	var newVal int
	err := s.db.QueryRow(
		`INSERT INTO contact_properties (contact_id, tenant_id, key, value)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(contact_id, key) DO UPDATE
		 SET value = CAST(CAST(value AS INTEGER) + ? AS TEXT)
		 RETURNING CAST(value AS INTEGER)`,
		contactID, s.tenantID, key, strconv.Itoa(delta), delta,
	).Scan(&newVal)
	if err != nil {
		return 0, err
	}
	return newVal, nil
}

// DeleteContactProperty removes a contact property.
func (s *Store) DeleteContactProperty(contactID, key string) error {
	_, err := s.db.Exec(
		"DELETE FROM contact_properties WHERE contact_id = ? AND tenant_id = ? AND key = ?",
		contactID, s.tenantID, key,
	)
	return err
}

// --- Notifications ---

// CreateNotification stores an internal notification for a team.
func (s *Store) CreateNotification(contactID, team, message string) (*Notification, error) {
	n := &Notification{
		ID:        uuid.NewString(),
		TenantID:  s.tenantID,
		ContactID: contactID,
		Team:      team,
		Message:   message,
		CreatedAt: time.Now().UTC(),
	}
	_, err := s.db.Exec(
		`INSERT INTO notifications (id, tenant_id, contact_id, team, message, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		n.ID, n.TenantID, n.ContactID, n.Team, n.Message, n.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return n, nil
}

// ListNotificationsByTeam returns notifications for a team.
func (s *Store) ListNotificationsByTeam(team string) ([]Notification, error) {
	rows, err := s.db.Query(
		`SELECT id, tenant_id, contact_id, team, message, created_at
		 FROM notifications WHERE tenant_id = ? AND team = ? ORDER BY created_at DESC`,
		s.tenantID, team,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notifications []Notification
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.TenantID, &n.ContactID, &n.Team, &n.Message, &n.CreatedAt); err != nil {
			return nil, err
		}
		notifications = append(notifications, n)
	}
	return notifications, rows.Err()
}

// IsContactInSegment checks if a contact belongs to a segment by slug (name).
func (s *Store) IsContactInSegment(contactID, segmentSlug string) (bool, error) {
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM contact_segments cs
		 JOIN segments s ON cs.segment_id = s.id
		 WHERE cs.contact_id = ? AND s.name = ? AND s.tenant_id = ?`,
		contactID, segmentSlug, s.tenantID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// --- Campaigns ---

func (s *Store) CreateCampaign(mailID string, segmentIDs []string) (*Campaign, error) {
	// Validate mail exists in the same tenant
	mail, err := s.GetMailByID(mailID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMailNotFound, err)
	}

	// Every referenced segment must belong to this tenant (#260).
	if err := s.validateSegmentOwnership(segmentIDs); err != nil {
		return nil, err
	}

	c := &Campaign{
		ID:        uuid.NewString(),
		TenantID:  s.tenantID,
		MailID:    mailID,
		Mail:      mail,
		Status:    "draft",
		CreatedAt: time.Now().UTC(),
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO campaigns (id, tenant_id, mail_id, status, created_at)
		 VALUES (?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.MailID, c.Status, c.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	for _, segID := range segmentIDs {
		_, err = tx.Exec(
			"INSERT INTO campaign_segments (campaign_id, segment_id, tenant_id) VALUES (?, ?, ?)",
			c.ID, segID, c.TenantID,
		)
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	c.SegmentIDs = segmentIDs
	return c, nil
}

// trackingConsentedColumn counts a campaign's sent recipients whose contact has
// tracking_consent=true, the same rule TrackOpen/TrackPixel gate on. Expects
// campaign_recipients as cr and campaigns as c.
const trackingConsentedColumn = `COALESCE(SUM(CASE WHEN cr.status = 'sent' AND EXISTS (
		            SELECT 1 FROM contact_properties cp
		            WHERE cp.contact_id = cr.contact_id AND cp.tenant_id = c.tenant_id
		              AND cp.key = 'tracking_consent' AND cp.value = 'true'
		        ) THEN 1 ELSE 0 END), 0) as tracking_consented`

func (s *Store) ListCampaigns() ([]CampaignSummary, error) {
	rows, err := s.db.Query(
		`SELECT c.id, COALESCE(c.mail_id, ''), COALESCE(m.subject, ''), COALESCE(m.from_name, ''), COALESCE(m.from_email, ''),
		        c.status, c.sent_at, c.created_at,
		        COUNT(cr.id) as total,
		        COALESCE(SUM(CASE WHEN cr.status = 'queued' THEN 1 ELSE 0 END), 0) as queued,
		        COALESCE(SUM(CASE WHEN cr.status = 'sent' THEN 1 ELSE 0 END), 0) as sent,
		        COALESCE(SUM(CASE WHEN cr.status = 'failed' THEN 1 ELSE 0 END), 0) as failed,
		        COALESCE(SUM(CASE WHEN cr.opened_at IS NOT NULL THEN 1 ELSE 0 END), 0) as opened,
		        `+trackingConsentedColumn+`
		 FROM campaigns c
		 LEFT JOIN mails m ON c.mail_id = m.id
		 LEFT JOIN campaign_recipients cr ON c.id = cr.campaign_id
		 WHERE c.tenant_id = ?
		 GROUP BY c.id
		 ORDER BY c.created_at DESC`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var campaigns []CampaignSummary
	for rows.Next() {
		var cs CampaignSummary
		var sentAt sql.NullTime
		if err := rows.Scan(&cs.ID, &cs.MailID, &cs.Subject, &cs.FromName, &cs.FromEmail, &cs.Status, &sentAt, &cs.CreatedAt,
			&cs.Total, &cs.Queued, &cs.Sent, &cs.Failed, &cs.Opened, &cs.TrackingConsented); err != nil {
			return nil, err
		}
		if sentAt.Valid {
			cs.SentAt = &sentAt.Time
		}
		campaigns = append(campaigns, cs)
	}
	return campaigns, rows.Err()
}

func (s *Store) GetCampaignByID(id string) (*Campaign, error) {
	c := &Campaign{}
	var sentAt sql.NullTime
	var mailID sql.NullString
	var snapshotJSON string
	var mID, mTenantID, mSlug, mSubject, mHTMLBody, mFromName, mFromEmail, mAttIDsJSON sql.NullString
	var mCreatedAt, mUpdatedAt sql.NullTime

	err := s.db.QueryRow(
		`SELECT c.id, c.tenant_id, COALESCE(c.mail_id, ''), COALESCE(c.mail_snapshot, ''), c.status, c.sent_at, c.created_at,
		        m.id, m.tenant_id, m.slug, m.subject, m.html_body, m.from_name, m.from_email, COALESCE(m.attachment_ids, '[]'), m.created_at, m.updated_at
		 FROM campaigns c
		 LEFT JOIN mails m ON c.mail_id = m.id
		 WHERE c.id = ? AND c.tenant_id = ?`, id, s.tenantID,
	).Scan(&c.ID, &c.TenantID, &mailID, &snapshotJSON, &c.Status, &sentAt, &c.CreatedAt,
		&mID, &mTenantID, &mSlug, &mSubject, &mHTMLBody, &mFromName, &mFromEmail, &mAttIDsJSON, &mCreatedAt, &mUpdatedAt)
	if err != nil {
		return nil, err
	}
	if mailID.Valid {
		c.MailID = mailID.String
	}
	if sentAt.Valid {
		c.SentAt = &sentAt.Time
	}

	// Populate Mail from JOIN
	if mID.Valid {
		mail := &Mail{
			ID:        mID.String,
			TenantID:  mTenantID.String,
			Slug:      mSlug.String,
			Subject:   mSubject.String,
			HTMLBody:  mHTMLBody.String,
			FromName:  mFromName.String,
			FromEmail: mFromEmail.String,
		}
		if mCreatedAt.Valid {
			mail.CreatedAt = mCreatedAt.Time
		}
		if mUpdatedAt.Valid {
			mail.UpdatedAt = mUpdatedAt.Time
		}
		json.Unmarshal([]byte(mAttIDsJSON.String), &mail.AttachmentIDs)
		c.Mail = mail
	}

	// Unmarshal mail_snapshot for sent campaigns
	if snapshotJSON != "" {
		var snapshot Mail
		if json.Unmarshal([]byte(snapshotJSON), &snapshot) == nil {
			c.MailSnapshot = &snapshot
		}
	}

	// Load segment IDs
	rows, err := s.db.Query("SELECT segment_id FROM campaign_segments WHERE campaign_id = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var segID string
		if err := rows.Scan(&segID); err != nil {
			return nil, err
		}
		c.SegmentIDs = append(c.SegmentIDs, segID)
	}

	return c, rows.Err()
}

func (s *Store) UpdateCampaign(id string, segmentIDs []string) (*Campaign, error) {
	c, err := s.GetCampaignByID(id)
	if err != nil {
		return nil, err
	}
	if c.Status != "draft" {
		return nil, ErrCampaignNotDraft
	}

	// Every referenced segment must belong to this tenant (#260). Validate before
	// touching the existing rows so a cross-tenant reference leaves them intact.
	if err := s.validateSegmentOwnership(segmentIDs); err != nil {
		return nil, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	_, err = tx.Exec("DELETE FROM campaign_segments WHERE campaign_id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return nil, err
	}

	for _, segID := range segmentIDs {
		_, err = tx.Exec(
			"INSERT INTO campaign_segments (campaign_id, segment_id, tenant_id) VALUES (?, ?, ?)",
			id, segID, s.tenantID,
		)
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	c.SegmentIDs = segmentIDs
	return c, nil
}

// SnapshotCampaignMail serializes the campaign's current Mail into mail_snapshot.
// Idempotent: does not overwrite an existing snapshot.
func (s *Store) SnapshotCampaignMail(id string) error {
	var existing string
	err := s.db.QueryRow("SELECT COALESCE(mail_snapshot, '') FROM campaigns WHERE id = ? AND tenant_id = ?", id, s.tenantID).Scan(&existing)
	if err != nil {
		return err
	}
	if existing != "" {
		return nil // already snapshotted
	}
	c, err := s.GetCampaignByID(id)
	if err != nil {
		return err
	}
	if c.Mail == nil {
		return fmt.Errorf("campaign has no linked mail")
	}
	data, err := json.Marshal(c.Mail)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE campaigns SET mail_snapshot = ? WHERE id = ? AND tenant_id = ?", string(data), id, s.tenantID)
	return err
}

func (s *Store) DeleteCampaign(id string) error {
	c, err := s.GetCampaignByID(id)
	if err != nil {
		return fmt.Errorf("campaign not found")
	}
	if c.Status != "draft" {
		return ErrCampaignNotDraft
	}
	_, err = s.db.Exec("DELETE FROM campaigns WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	return err
}

func (s *Store) GetCampaignStats(id string) (*CampaignStats, error) {
	stats := &CampaignStats{}
	err := s.db.QueryRow(
		`SELECT COUNT(*) as total,
		        COALESCE(SUM(CASE WHEN cr.status = 'queued' THEN 1 ELSE 0 END), 0) as queued,
		        COALESCE(SUM(CASE WHEN cr.status = 'sent' THEN 1 ELSE 0 END), 0) as sent,
		        COALESCE(SUM(CASE WHEN cr.status = 'failed' THEN 1 ELSE 0 END), 0) as failed,
		        COALESCE(SUM(CASE WHEN cr.opened_at IS NOT NULL THEN 1 ELSE 0 END), 0) as opened,
		        `+trackingConsentedColumn+`
		 FROM campaign_recipients cr
		 JOIN campaigns c ON cr.campaign_id = c.id
		 WHERE cr.campaign_id = ? AND c.tenant_id = ?`, id, s.tenantID,
	).Scan(&stats.Total, &stats.Queued, &stats.Sent, &stats.Failed, &stats.Opened, &stats.TrackingConsented)
	if err != nil {
		return nil, err
	}
	return stats, nil
}

func (s *Store) GetCampaignRecipients(campaignID string) ([]CampaignRecipient, error) {
	rows, err := s.db.Query(
		`SELECT cr.id, cr.campaign_id, cr.contact_id, c.email, c.name, cr.status, cr.error_message, cr.sent_at, cr.opened_at
		 FROM campaign_recipients cr
		 JOIN contacts c ON cr.contact_id = c.id
		 JOIN campaigns camp ON cr.campaign_id = camp.id
		 WHERE cr.campaign_id = ? AND camp.tenant_id = ?
		 ORDER BY c.email`, campaignID, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var recipients []CampaignRecipient
	for rows.Next() {
		var r CampaignRecipient
		var sentAt, openedAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.CampaignID, &r.ContactID, &r.ContactEmail, &r.ContactName,
			&r.Status, &r.ErrorMessage, &sentAt, &openedAt); err != nil {
			return nil, err
		}
		if sentAt.Valid {
			r.SentAt = &sentAt.Time
		}
		if openedAt.Valid {
			r.OpenedAt = &openedAt.Time
		}
		recipients = append(recipients, r)
	}
	return recipients, rows.Err()
}

func (s *Store) PrepareCampaignRecipients(campaignID string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Get deduplicated, non-unsubscribed contacts for this campaign's segments
	rows, err := tx.Query(
		`SELECT DISTINCT c.id
		 FROM contacts c
		 JOIN contact_segments cs ON c.id = cs.contact_id
		 JOIN campaign_segments csg ON cs.segment_id = csg.segment_id
		 WHERE csg.campaign_id = ? AND c.unsubscribed = 0 AND c.tenant_id = ?`, campaignID, s.tenantID,
	)
	if err != nil {
		return 0, err
	}

	var contactIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		contactIDs = append(contactIDs, id)
	}
	rows.Close()

	count := 0
	for _, contactID := range contactIDs {
		recipientID := uuid.NewString()
		result, err := tx.Exec(
			`INSERT OR IGNORE INTO campaign_recipients (id, campaign_id, contact_id, status)
			 VALUES (?, ?, ?, 'queued')`,
			recipientID, campaignID, contactID,
		)
		if err != nil {
			return 0, err
		}
		affected, _ := result.RowsAffected()
		count += int(affected)
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// UpdateRecipientStatus updates a recipient's send status with tenant scoping.
func (s *Store) UpdateRecipientStatus(recipientID, status, errorMsg string) error {
	var sentAt interface{}
	if status == "sent" {
		now := time.Now().UTC()
		sentAt = now
	}
	_, err := s.db.Exec(
		"UPDATE campaign_recipients SET status = ?, error_message = ?, sent_at = ? WHERE id = ? AND campaign_id IN (SELECT id FROM campaigns WHERE tenant_id = ?)",
		status, errorMsg, sentAt, recipientID, s.tenantID,
	)
	return err
}

// GetRecipientContactID returns the contact ID behind a campaign recipient,
// scoped to the current tenant. Used to gate open-tracking on the contact's
// tracking consent (issue #267). Returns sql.ErrNoRows for an unknown or
// cross-tenant recipient.
func (s *Store) GetRecipientContactID(recipientID string) (string, error) {
	var contactID string
	err := s.db.QueryRow(
		`SELECT cr.contact_id FROM campaign_recipients cr
		 JOIN campaigns c ON cr.campaign_id = c.id
		 WHERE cr.id = ? AND c.tenant_id = ?`, recipientID, s.tenantID,
	).Scan(&contactID)
	return contactID, err
}

// RecordOpen records the first open time for a recipient with tenant scoping.
func (s *Store) RecordOpen(recipientID string) error {
	_, err := s.db.Exec(
		"UPDATE campaign_recipients SET opened_at = ? WHERE id = ? AND opened_at IS NULL AND campaign_id IN (SELECT id FROM campaigns WHERE tenant_id = ?)",
		time.Now().UTC(), recipientID, s.tenantID,
	)
	return err
}

// --- Tracking Events ---

func (s *Store) RecordEvent(contactID, eventType, emailSlug, linkURL string) error {
	_, err := s.db.Exec(
		`INSERT INTO tracking_events (id, tenant_id, contact_id, event_type, email_slug, link_url, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), s.tenantID, contactID, eventType, emailSlug, linkURL, time.Now().UTC(),
	)
	return err
}

func (s *Store) QueryEvents(contactID, eventType, emailSlug string) ([]TrackingEvent, error) {
	query := "SELECT id, tenant_id, contact_id, event_type, email_slug, link_url, timestamp FROM tracking_events WHERE tenant_id = ?"
	args := []interface{}{s.tenantID}
	if contactID != "" {
		query += " AND contact_id = ?"
		args = append(args, contactID)
	}
	if eventType != "" {
		query += " AND event_type = ?"
		args = append(args, eventType)
	}
	if emailSlug != "" {
		query += " AND email_slug = ?"
		args = append(args, emailSlug)
	}
	query += " ORDER BY timestamp DESC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []TrackingEvent
	for rows.Next() {
		var e TrackingEvent
		if err := rows.Scan(&e.ID, &e.TenantID, &e.ContactID, &e.EventType, &e.EmailSlug, &e.LinkURL, &e.Timestamp); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *Store) SetCampaignStatus(id, status string) error {
	args := []interface{}{status}
	query := "UPDATE campaigns SET status = ?"
	if status == "sent" || status == "failed" {
		query += ", sent_at = ?"
		args = append(args, time.Now().UTC())
	}
	query += " WHERE id = ? AND tenant_id = ?"
	args = append(args, id, s.tenantID)
	_, err := s.db.Exec(query, args...)
	return err
}

// --- Mails ---

func (s *Store) CreateMail(slug, subject, htmlBody, fromName, fromEmail string, attachmentIDs []string) (*Mail, error) {
	now := time.Now().UTC()
	m := &Mail{
		ID:            uuid.NewString(),
		TenantID:      s.tenantID,
		Slug:          slug,
		Subject:       subject,
		HTMLBody:      htmlBody,
		FromName:      fromName,
		FromEmail:     fromEmail,
		AttachmentIDs: attachmentIDs,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	attIDsJSON, _ := json.Marshal(m.AttachmentIDs)
	if m.AttachmentIDs == nil {
		attIDsJSON = []byte("[]")
	}
	_, err := s.db.Exec(
		`INSERT INTO mails (id, tenant_id, slug, subject, html_body, from_name, from_email, attachment_ids, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.TenantID, m.Slug, m.Subject, m.HTMLBody, m.FromName, m.FromEmail, string(attIDsJSON), m.CreatedAt, m.UpdatedAt,
	)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return m, nil
}

func (s *Store) GetMailByID(id string) (*Mail, error) {
	m := &Mail{}
	var attIDsJSON string
	err := s.db.QueryRow(
		`SELECT id, tenant_id, slug, subject, html_body, from_name, from_email, COALESCE(attachment_ids, '[]'), created_at, updated_at
		 FROM mails WHERE id = ? AND tenant_id = ?`, id, s.tenantID,
	).Scan(&m.ID, &m.TenantID, &m.Slug, &m.Subject, &m.HTMLBody, &m.FromName, &m.FromEmail, &attIDsJSON, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(attIDsJSON), &m.AttachmentIDs)
	return m, nil
}

func (s *Store) GetMailBySlug(slug string) (*Mail, error) {
	m := &Mail{}
	var attIDsJSON string
	err := s.db.QueryRow(
		`SELECT id, tenant_id, slug, subject, html_body, from_name, from_email, COALESCE(attachment_ids, '[]'), created_at, updated_at
		 FROM mails WHERE slug = ? AND tenant_id = ?`, slug, s.tenantID,
	).Scan(&m.ID, &m.TenantID, &m.Slug, &m.Subject, &m.HTMLBody, &m.FromName, &m.FromEmail, &attIDsJSON, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(attIDsJSON), &m.AttachmentIDs)
	return m, nil
}

func (s *Store) ListMails() ([]Mail, error) {
	rows, err := s.db.Query(
		`SELECT id, tenant_id, slug, subject, html_body, from_name, from_email, COALESCE(attachment_ids, '[]'), created_at, updated_at
		 FROM mails WHERE tenant_id = ? ORDER BY created_at DESC`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var mails []Mail
	for rows.Next() {
		var m Mail
		var attIDsJSON string
		if err := rows.Scan(&m.ID, &m.TenantID, &m.Slug, &m.Subject, &m.HTMLBody, &m.FromName, &m.FromEmail, &attIDsJSON, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(attIDsJSON), &m.AttachmentIDs)
		mails = append(mails, m)
	}
	return mails, rows.Err()
}

// UpdateMail merges the given fields into the stored mail (PATCH-style on PUT).
// A nil pointer means the field was omitted from the request -> keep the stored
// value. A non-nil pointer (including "") means set -> replace, with "" clearing
// the field. attachmentIDs follows the same rule: a nil slice keeps the stored
// attachments, a non-nil slice (including empty) replaces them. This stops a
// partial update (e.g. changing only from_email) from blanking the other fields.
func (s *Store) UpdateMail(id string, slug, subject, htmlBody, fromName, fromEmail *string, attachmentIDs []string) (*Mail, error) {
	m, err := s.GetMailByID(id)
	if err != nil {
		return nil, fmt.Errorf("mail not found")
	}
	if slug != nil {
		m.Slug = *slug
	}
	if subject != nil {
		m.Subject = *subject
	}
	if htmlBody != nil {
		m.HTMLBody = *htmlBody
	}
	if fromName != nil {
		m.FromName = *fromName
	}
	if fromEmail != nil {
		m.FromEmail = *fromEmail
	}
	if attachmentIDs != nil {
		m.AttachmentIDs = attachmentIDs
	}
	m.UpdatedAt = time.Now().UTC()

	attIDsJSON, _ := json.Marshal(m.AttachmentIDs)
	if m.AttachmentIDs == nil {
		attIDsJSON = []byte("[]")
	}
	_, err = s.db.Exec(
		`UPDATE mails SET slug = ?, subject = ?, html_body = ?, from_name = ?, from_email = ?, attachment_ids = ?, updated_at = ?
		 WHERE id = ? AND tenant_id = ?`,
		m.Slug, m.Subject, m.HTMLBody, m.FromName, m.FromEmail, string(attIDsJSON), m.UpdatedAt, m.ID, s.tenantID,
	)
	if err != nil {
		return nil, asDuplicate(err)
	}
	return m, nil
}

func (s *Store) DeleteMail(id string) error {
	result, err := s.db.Exec("DELETE FROM mails WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("mail not found")
	}
	return nil
}

// --- Attachments ---

func (s *Store) CreateAttachment(tenantID, s3Key, filename, contentType string, sizeBytes int64) (*Att, error) {
	a := &Att{
		ID:          uuid.NewString(),
		TenantID:    tenantID,
		S3Key:       s3Key,
		Filename:    filename,
		ContentType: contentType,
		SizeBytes:   sizeBytes,
		CreatedAt:   time.Now().UTC(),
	}
	_, err := s.db.Exec(
		`INSERT INTO attachments (id, tenant_id, s3_key, filename, content_type, size_bytes, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.TenantID, a.S3Key, a.Filename, a.ContentType, a.SizeBytes, a.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Store) GetAttachment(id string) (*Att, error) {
	a := &Att{}
	err := s.db.QueryRow(
		`SELECT id, tenant_id, s3_key, filename, content_type, size_bytes, created_at
		 FROM attachments WHERE id = ? AND tenant_id = ?`, id, s.tenantID,
	).Scan(&a.ID, &a.TenantID, &a.S3Key, &a.Filename, &a.ContentType, &a.SizeBytes, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Store) ListAttachments(tenantID string) ([]Att, error) {
	rows, err := s.db.Query(
		`SELECT id, tenant_id, s3_key, filename, content_type, size_bytes, created_at
		 FROM attachments WHERE tenant_id = ? ORDER BY created_at DESC`, tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var atts []Att
	for rows.Next() {
		var a Att
		if err := rows.Scan(&a.ID, &a.TenantID, &a.S3Key, &a.Filename, &a.ContentType, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		atts = append(atts, a)
	}
	return atts, rows.Err()
}

func (s *Store) DeleteAttachment(id string) error {
	res, err := s.db.Exec("DELETE FROM attachments WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("attachment not found")
	}
	return nil
}
