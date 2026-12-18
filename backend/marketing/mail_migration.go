package marketing

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var slugifyRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(s)
	s = slugifyRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "untitled"
	}
	if len(s) > 64 {
		s = s[:64]
		s = strings.TrimRight(s, "-")
	}
	return s
}

// campaignsHaveLegacyContentColumns reports whether the legacy
// `campaigns.subject` column still exists. Once MigrateCampaignsDropLegacyColumns
// has run it is gone, and the legacy->mail backfills are already complete.
func campaignsHaveLegacyContentColumns(db *sql.DB) (bool, error) {
	var count int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('campaigns') WHERE name = 'subject'`,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// BackfillMailsFromCampaigns creates Mail records from existing Campaign content.
// Idempotent: skips tenants that already have mails, and is a no-op once the
// legacy content columns have been dropped.
func BackfillMailsFromCampaigns(db *sql.DB) error {
	hasLegacy, err := campaignsHaveLegacyContentColumns(db)
	if err != nil {
		return fmt.Errorf("backfill: check campaigns schema: %w", err)
	}
	if !hasLegacy {
		return nil
	}

	tenantIDs, err := distinctTenantIDs(db, "campaigns")
	if err != nil {
		return fmt.Errorf("backfill: list tenants: %w", err)
	}

	for _, tenantID := range tenantIDs {
		if err := backfillTenant(db, tenantID); err != nil {
			return fmt.Errorf("backfill tenant %q: %w", tenantID, err)
		}
	}
	return nil
}

func distinctTenantIDs(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query("SELECT DISTINCT tenant_id FROM " + table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func backfillTenant(db *sql.DB, tenantID string) error {
	var mailCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM mails WHERE tenant_id = ?", tenantID).Scan(&mailCount); err != nil {
		return err
	}
	if mailCount > 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(
		`SELECT id, subject, html_body, from_name, from_email, COALESCE(attachment_ids, '[]')
		 FROM campaigns WHERE tenant_id = ?`, tenantID,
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
	}

	var campaigns []campaignInfo
	for rows.Next() {
		var c campaignInfo
		if err := rows.Scan(&c.id, &c.subject, &c.htmlBody, &c.fromName, &c.fromEmail, &c.attachmentIDs); err != nil {
			rows.Close()
			return err
		}
		campaigns = append(campaigns, c)
	}
	rows.Close()

	now := time.Now().UTC()
	usedSlugs := map[string]bool{}
	campaignIDToSlug := map[string]string{}
	subjectToSlug := map[string]string{}

	for _, c := range campaigns {
		slug := slugify(c.subject)
		base := slug
		for suffix := 2; usedSlugs[slug]; suffix++ {
			slug = fmt.Sprintf("%s-%d", base, suffix)
		}
		usedSlugs[slug] = true

		mailID := uuid.NewString()
		_, err := tx.Exec(
			`INSERT INTO mails (id, tenant_id, slug, subject, html_body, from_name, from_email, attachment_ids, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			mailID, tenantID, slug, c.subject, c.htmlBody, c.fromName, c.fromEmail, c.attachmentIDs, now, now,
		)
		if err != nil {
			return fmt.Errorf("insert mail for campaign %s: %w", c.id, err)
		}

		campaignIDToSlug[c.id] = slug
		subjectToSlug[c.subject] = slug
	}

	// Rewrite flow YAML definitions
	flowRows, err := tx.Query(
		"SELECT id, yaml_definition, status FROM flows WHERE tenant_id = ?", tenantID,
	)
	if err != nil {
		return err
	}

	type flowInfo struct {
		id     string
		yaml   string
		status string
	}

	var flows []flowInfo
	for flowRows.Next() {
		var f flowInfo
		if err := flowRows.Scan(&f.id, &f.yaml, &f.status); err != nil {
			flowRows.Close()
			return err
		}
		flows = append(flows, f)
	}
	flowRows.Close()

	for _, f := range flows {
		newYAML, hasOrphan := rewriteFlowSendSteps(f.yaml, subjectToSlug)
		if hasOrphan && (f.status == "active" || f.status == "draft") {
			log.Printf("[BackfillMails] flow %s has orphan send steps, setting to paused", f.id)
			_, err := tx.Exec("UPDATE flows SET yaml_definition = ?, status = 'paused', updated_at = ? WHERE id = ?", newYAML, now, f.id)
			if err != nil {
				return fmt.Errorf("pause flow %s: %w", f.id, err)
			}
		} else if newYAML != f.yaml {
			_, err := tx.Exec("UPDATE flows SET yaml_definition = ?, updated_at = ? WHERE id = ?", newYAML, now, f.id)
			if err != nil {
				return fmt.Errorf("update flow %s: %w", f.id, err)
			}
		}
	}

	return tx.Commit()
}

// rewriteFlowSendSteps replaces `send: <subject>` with `send: <slug>` in YAML text.
// Returns the rewritten YAML and whether any orphan (unmapped) send values were found.
func rewriteFlowSendSteps(yamlStr string, subjectToSlug map[string]string) (string, bool) {
	lines := strings.Split(yamlStr, "\n")
	hasOrphan := false
	sendRe := regexp.MustCompile(`^(\s*-\s*send:\s*)(.+)$`)

	for i, line := range lines {
		m := sendRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		sendValue := strings.TrimSpace(m[2])
		// Remove surrounding quotes if present
		if len(sendValue) >= 2 && ((sendValue[0] == '"' && sendValue[len(sendValue)-1] == '"') || (sendValue[0] == '\'' && sendValue[len(sendValue)-1] == '\'')) {
			sendValue = sendValue[1 : len(sendValue)-1]
		}
		if slug, ok := subjectToSlug[sendValue]; ok {
			lines[i] = m[1] + slug
		} else {
			// Check if already a valid slug
			if mailSlugReCompiled.MatchString(sendValue) {
				continue
			}
			hasOrphan = true
			log.Printf("[BackfillMails] orphan send value: %q", sendValue)
		}
	}

	return strings.Join(lines, "\n"), hasOrphan
}

var mailSlugReCompiled = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CreateMailDirect inserts a mail using a raw DB handle (for migration use within a transaction).
func CreateMailDirect(tx *sql.Tx, tenantID, slug, subject, htmlBody, fromName, fromEmail string, attachmentIDs []string) (string, error) {
	id := uuid.NewString()
	now := time.Now().UTC()
	attJSON, _ := json.Marshal(attachmentIDs)
	if attachmentIDs == nil {
		attJSON = []byte("[]")
	}
	_, err := tx.Exec(
		`INSERT INTO mails (id, tenant_id, slug, subject, html_body, from_name, from_email, attachment_ids, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, tenantID, slug, subject, htmlBody, fromName, fromEmail, string(attJSON), now, now,
	)
	return id, err
}
