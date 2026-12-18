package marketing

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
)

// BackfillCampaignMailLinks sets campaigns.mail_id for every campaign
// that doesn't have one yet. For each such campaign it tries to find a
// matching Mail (same tenant, same subject + html_body). If none exists
// it creates one. For sent campaigns it also populates mail_snapshot.
//
// Idempotent: skips campaigns where mail_id is already set.
// Transactional per tenant.
func BackfillCampaignMailLinks(db *sql.DB) error {
	// Once the legacy content columns have been dropped, the link backfill is
	// already complete and its per-tenant queries (which select `subject`) would
	// fail at prepare time. Bail out early.
	hasLegacy, err := campaignsHaveLegacyContentColumns(db)
	if err != nil {
		return fmt.Errorf("backfill campaign mail links: check campaigns schema: %w", err)
	}
	if !hasLegacy {
		return nil
	}

	// Check if mail_id column exists; if not, nothing to do.
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM campaigns WHERE mail_id IS NULL OR mail_id = ''").Scan(&count)
	if err != nil {
		return nil // column may not exist on fresh DBs
	}
	if count == 0 {
		return nil
	}

	tenantIDs, err := distinctTenantIDs(db, "campaigns")
	if err != nil {
		return fmt.Errorf("backfill campaign mail links: list tenants: %w", err)
	}

	for _, tenantID := range tenantIDs {
		if err := backfillCampaignMailLinksTenant(db, tenantID); err != nil {
			return fmt.Errorf("backfill campaign mail links tenant %q: %w", tenantID, err)
		}
	}
	return nil
}

func backfillCampaignMailLinksTenant(db *sql.DB, tenantID string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(
		`SELECT id, subject, html_body, from_name, from_email, COALESCE(attachment_ids, '[]'), status
		 FROM campaigns WHERE tenant_id = ? AND (mail_id IS NULL OR mail_id = '')`, tenantID,
	)
	if err != nil {
		return err
	}

	type campaignInfo struct {
		id            string
		subject       string
		htmlBody      string
		fromName      string
		fromEmail     string
		attachmentIDs string
		status        string
	}

	var campaigns []campaignInfo
	for rows.Next() {
		var c campaignInfo
		if err := rows.Scan(&c.id, &c.subject, &c.htmlBody, &c.fromName, &c.fromEmail, &c.attachmentIDs, &c.status); err != nil {
			rows.Close()
			return err
		}
		campaigns = append(campaigns, c)
	}
	rows.Close()

	if len(campaigns) == 0 {
		return nil
	}

	now := time.Now().UTC()
	usedSlugs := map[string]bool{}

	// Pre-load existing slugs for the tenant to avoid collisions
	slugRows, err := tx.Query("SELECT slug FROM mails WHERE tenant_id = ?", tenantID)
	if err != nil {
		return err
	}
	for slugRows.Next() {
		var s string
		slugRows.Scan(&s)
		usedSlugs[s] = true
	}
	slugRows.Close()

	for _, c := range campaigns {
		// Try to find a matching mail by subject + html_body
		var mailID string
		err := tx.QueryRow(
			"SELECT id FROM mails WHERE tenant_id = ? AND subject = ? AND html_body = ?",
			tenantID, c.subject, c.htmlBody,
		).Scan(&mailID)

		if err == sql.ErrNoRows {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("find mail for campaign %s: %w", c.id, err)
		}

		if mailID == "" {
			// Create a new Mail
			slug := slugify(c.subject)
			base := slug
			for suffix := 2; usedSlugs[slug]; suffix++ {
				slug = fmt.Sprintf("%s-%d", base, suffix)
			}
			usedSlugs[slug] = true

			mailID = uuid.NewString()
			_, err = tx.Exec(
				`INSERT INTO mails (id, tenant_id, slug, subject, html_body, from_name, from_email, attachment_ids, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				mailID, tenantID, slug, c.subject, c.htmlBody, c.fromName, c.fromEmail, c.attachmentIDs, now, now,
			)
			if err != nil {
				return fmt.Errorf("create mail for campaign %s: %w", c.id, err)
			}
			log.Printf("[BackfillCampaignMailLinks] created mail %s (slug=%s) for campaign %s", mailID, slug, c.id)
		}

		// Build snapshot for sent campaigns
		var snapshotJSON string
		if c.status == "sent" {
			var attIDs []string
			json.Unmarshal([]byte(c.attachmentIDs), &attIDs)
			snapshot := Mail{
				ID:            mailID,
				TenantID:      tenantID,
				Subject:       c.subject,
				HTMLBody:      c.htmlBody,
				FromName:      c.fromName,
				FromEmail:     c.fromEmail,
				AttachmentIDs: attIDs,
			}
			data, _ := json.Marshal(snapshot)
			snapshotJSON = string(data)
		}

		_, err = tx.Exec(
			"UPDATE campaigns SET mail_id = ?, mail_snapshot = ? WHERE id = ?",
			mailID, snapshotJSON, c.id,
		)
		if err != nil {
			return fmt.Errorf("set mail_id for campaign %s: %w", c.id, err)
		}
	}

	return tx.Commit()
}

// MigrateCampaignsDropLegacyColumns rebuilds the campaigns table without the
// legacy inline-content columns (subject, html_body, from_name, from_email,
// attachment_url, attachment_ids) once they have been backfilled into mails.
// Idempotent: detects whether the legacy `subject` column is still present
// and only rebuilds if so.
//
// Must run after BackfillMailsFromCampaigns and BackfillCampaignMailLinks —
// those read the legacy columns.
func MigrateCampaignsDropLegacyColumns(db *sql.DB) error {
	var hasLegacy int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('campaigns') WHERE name = 'subject'`,
	).Scan(&hasLegacy)
	if err != nil {
		return fmt.Errorf("check campaigns schema: %w", err)
	}
	if hasLegacy == 0 {
		return nil
	}

	stmts := []string{
		`PRAGMA foreign_keys=OFF`,
		`CREATE TABLE campaigns_new (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT '',
			mail_id TEXT,
			mail_snapshot TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'draft',
			sent_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`INSERT INTO campaigns_new(id, tenant_id, mail_id, mail_snapshot, status, sent_at, created_at)
			SELECT id, tenant_id, mail_id, COALESCE(mail_snapshot, ''), status, sent_at, created_at FROM campaigns`,
		`DROP TABLE campaigns`,
		`ALTER TABLE campaigns_new RENAME TO campaigns`,
		`PRAGMA foreign_keys=ON`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("migrate campaigns schema: %s: %w", s, err)
		}
	}
	log.Printf("[MigrateCampaigns] dropped legacy inline-content columns (subject/html_body/from_name/from_email/attachment_url/attachment_ids)")
	return nil
}
