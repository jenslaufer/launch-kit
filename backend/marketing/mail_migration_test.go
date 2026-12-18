package marketing

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newMigrationTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	PRAGMA foreign_keys = ON;
	CREATE TABLE contacts (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
		user_id TEXT, unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL, invite_token TEXT UNIQUE, invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL, consent_at DATETIME NOT NULL, created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE segments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', confirm_mail_slug TEXT NOT NULL DEFAULT '', confirm_locale TEXT NOT NULL DEFAULT 'de', confirm_page_url TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL, UNIQUE(tenant_id, name)
	);
	CREATE TABLE contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);
	CREATE TABLE campaigns (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_url TEXT NOT NULL DEFAULT '', attachment_ids TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL DEFAULT 'draft', sent_at DATETIME, created_at DATETIME NOT NULL
	);
	CREATE TABLE campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);
	CREATE TABLE campaign_recipients (
		id TEXT PRIMARY KEY, campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id),
		status TEXT NOT NULL DEFAULT 'queued', error_message TEXT NOT NULL DEFAULT '',
		sent_at DATETIME, opened_at DATETIME, UNIQUE(campaign_id, contact_id)
	);
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	CREATE TABLE flows (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT, yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
	);
	CREATE TABLE flow_enrollments (
		id TEXT PRIMARY KEY, flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active', enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME, completed_at DATETIME,
		journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME
	);
	CREATE TABLE flow_send_log (
		id TEXT PRIMARY KEY, enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL, campaign_id TEXT, mail_id TEXT, sent_at DATETIME NOT NULL
	);
	CREATE TABLE contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '', PRIMARY KEY (contact_id, key)
	);
	CREATE TABLE attachments (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', s3_key TEXT NOT NULL,
		filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
		size_bytes INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, UNIQUE(tenant_id, s3_key)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertOldCampaign(t *testing.T, db *sql.DB, tenantID, subject, htmlBody, fromName, fromEmail string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	id := subject + "-" + tenantID // deterministic enough for tests
	_, err := db.Exec(
		`INSERT INTO campaigns (id, tenant_id, subject, html_body, from_name, from_email, status, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, tenantID, subject, htmlBody, fromName, fromEmail, "draft", now,
	)
	if err != nil {
		t.Fatalf("insertOldCampaign: %v", err)
	}
}

func TestBackfillMailsFromCampaigns(t *testing.T) {
	db := newMigrationTestDB(t)
	store := NewStore(db).ForTenant("test-tenant")

	// Seed campaigns with old inline content (direct SQL, bypassing new store)
	insertOldCampaign(t, db, "test-tenant", "Welcome Email", "<p>Welcome!</p>", "Acme", "hi@acme.com")
	insertOldCampaign(t, db, "test-tenant", "Follow-Up Email", "<p>Follow up!</p>", "Acme", "hi@acme.com")
	// duplicate subject → collision (needs distinct id)
	_, err := db.Exec(
		`INSERT INTO campaigns (id, tenant_id, subject, html_body, from_name, from_email, status, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		"welcome-email-v2-test-tenant", "test-tenant", "Welcome Email", "<p>Welcome v2!</p>", "Acme", "v2@acme.com", "draft", time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert duplicate campaign: %v", err)
	}

	// Seed flow referencing campaign subjects
	yamlDef := "flow: onboarding\ntrigger: event(signup)\nsteps:\n  - send: Welcome Email\n  - wait: 1d\n  - send: Follow-Up Email\n  - stop\n"
	store.CreateFlow("onboarding", "", "signup", nil, yamlDef, "active")

	// Seed flow with orphan send value
	orphanYAML := "flow: orphan\ntrigger: event(signup)\nsteps:\n  - send: Nonexistent Campaign\n  - stop\n"
	store.CreateFlow("orphan", "", "signup", nil, orphanYAML, "active")

	// Run backfill
	if err := BackfillMailsFromCampaigns(db); err != nil {
		t.Fatalf("backfill: %v", err)
	}

	// Verify mails were created
	mails, err := store.ListMails()
	if err != nil {
		t.Fatal(err)
	}
	if len(mails) != 3 {
		t.Fatalf("mails = %d, want 3", len(mails))
	}

	// Check slugs: "welcome-email", "follow-up-email", "welcome-email-2"
	slugs := map[string]bool{}
	for _, m := range mails {
		slugs[m.Slug] = true
	}
	if !slugs["welcome-email"] {
		t.Error("missing slug: welcome-email")
	}
	if !slugs["follow-up-email"] {
		t.Error("missing slug: follow-up-email")
	}
	if !slugs["welcome-email-2"] {
		t.Error("missing slug: welcome-email-2")
	}

	// Verify flow YAML was rewritten
	flows, _ := store.ListFlows()
	for _, f := range flows {
		if f.Name == "onboarding" {
			if !strings.Contains(f.YAMLDefinition, "send: welcome-email") {
				t.Errorf("flow YAML should contain 'send: welcome-email', got:\n%s", f.YAMLDefinition)
			}
			if !strings.Contains(f.YAMLDefinition, "send: follow-up-email") {
				t.Errorf("flow YAML should contain 'send: follow-up-email', got:\n%s", f.YAMLDefinition)
			}
		}
		if f.Name == "orphan" {
			if f.Status != "paused" {
				t.Errorf("orphan flow status = %q, want paused", f.Status)
			}
		}
	}
}

func TestBackfillIdempotent(t *testing.T) {
	db := newMigrationTestDB(t)
	store := NewStore(db).ForTenant("test-tenant")

	insertOldCampaign(t, db, "test-tenant", "Test", "<p>T</p>", "", "")

	if err := BackfillMailsFromCampaigns(db); err != nil {
		t.Fatal(err)
	}

	mails1, _ := store.ListMails()
	if len(mails1) != 1 {
		t.Fatalf("first run: mails = %d, want 1", len(mails1))
	}

	// Run again — should be no-op
	if err := BackfillMailsFromCampaigns(db); err != nil {
		t.Fatal(err)
	}

	mails2, _ := store.ListMails()
	if len(mails2) != 1 {
		t.Fatalf("second run: mails = %d, want 1 (should be idempotent)", len(mails2))
	}

	if mails1[0].ID != mails2[0].ID {
		t.Error("mail ID changed between runs — not idempotent")
	}
}

// newPostDropTestDB builds a DB whose `campaigns` table matches the schema
// AFTER MigrateCampaignsDropLegacyColumns has run: no inline-content columns
// (subject/html_body/from_name/from_email/attachment_url/attachment_ids).
func newPostDropTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE campaigns (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		mail_id TEXT,
		mail_snapshot TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		sent_at DATETIME,
		created_at DATETIME NOT NULL
	);
	CREATE TABLE mails (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', slug TEXT NOT NULL,
		subject TEXT NOT NULL, html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '', from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

// Regression: once the legacy `subject` column is dropped, re-running the
// backfill must not crash with "no such column: subject" — even for a tenant
// that has a campaign but zero mails (e.g. created via the new mail-based API).
func TestBackfillMailsFromCampaignsPostDrop(t *testing.T) {
	db := newPostDropTestDB(t)

	// Tenant with one campaign and ZERO mails.
	_, err := db.Exec(
		`INSERT INTO campaigns (id, tenant_id, mail_id, status, created_at) VALUES (?,?,?,?,?)`,
		"c1", "new-tenant", "", "draft", time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert campaign: %v", err)
	}

	if err := BackfillMailsFromCampaigns(db); err != nil {
		t.Fatalf("BackfillMailsFromCampaigns on post-drop schema: %v", err)
	}
}

// Regression: BackfillCampaignMailLinks must also no-op on the post-drop schema,
// even when a campaign still has mail_id NULL.
func TestBackfillCampaignMailLinksPostDrop(t *testing.T) {
	db := newPostDropTestDB(t)

	_, err := db.Exec(
		`INSERT INTO campaigns (id, tenant_id, mail_id, status, created_at) VALUES (?,?,?,?,?)`,
		"c1", "new-tenant", nil, "draft", time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert campaign: %v", err)
	}

	if err := BackfillCampaignMailLinks(db); err != nil {
		t.Fatalf("BackfillCampaignMailLinks on post-drop schema: %v", err)
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Welcome Email", "welcome-email"},
		{"Follow-Up Email", "follow-up-email"},
		{"  Spaced  Out  ", "spaced-out"},
		{"UPPERCASE", "uppercase"},
		{"special!@#chars", "special-chars"},
		{"already-valid", "already-valid"},
		{"", "untitled"},
	}
	for _, tt := range tests {
		got := slugify(tt.input)
		if got != tt.want {
			t.Errorf("slugify(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
