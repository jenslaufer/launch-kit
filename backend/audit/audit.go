package audit

import (
	"database/sql"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Action string

const (
	ActionLoginSuccess           Action = "login_success"
	ActionLoginFailed            Action = "login_failed"
	ActionLogout                 Action = "logout"
	ActionPasswordResetRequest   Action = "password_reset_request"
	ActionPasswordReset          Action = "password_reset"
	ActionTokenCreate            Action = "token_create"
	ActionTenantCreate           Action = "tenant_create"
	ActionTenantUpdate           Action = "tenant_update"
	ActionTenantDelete           Action = "tenant_delete"
	ActionContactImport          Action = "contact_import"
	ActionTenantExport           Action = "tenant_export"
	ActionTenantImport           Action = "tenant_import"
	ActionLeadCapture            Action = "lead_capture"
	ActionLeadCaptureSkipped     Action = "lead_capture_skipped_unsubscribed"
	ActionLeadCaptureCapped      Action = "lead_capture_capped"
	ActionLeadCapturePending     Action = "lead_capture_pending"
	ActionLeadCaptureConfirmed   Action = "lead_capture_confirmed"
	ActionClientCreate           Action = "client_create"
	ActionClientDelete           Action = "client_delete"
	ActionClientUpdate           Action = "client_update"
	ActionUserRoleChange         Action = "user_role_change"
	ActionUserDelete             Action = "user_delete"
	ActionClientSecretRotate     Action = "client_secret_rotate"
	ActionClientTypeChange       Action = "client_type_change"
	ActionClientCapabilityChange Action = "client_capability_change"
	ActionBrandingUpdate         Action = "branding_update"
	ActionBrandingLogoSet        Action = "branding_logo_set"
	ActionBrandingLogoDelete     Action = "branding_logo_delete"
	ActionRegister               Action = "register"
	ActionSegmentDelete          Action = "segment_delete"
	ActionSegmentContactRemove   Action = "segment_contact_remove"
	ActionFlowSegmentRemove      Action = "flow_segment_remove"
	// ActionMailSuppressed: a mail was not sent because the address is on
	// the suppression list. TargetID names the suppression.
	ActionMailSuppressed    Action = "mail_suppressed"
	ActionSuppressionCreate Action = "suppression_create"
	ActionSuppressionDelete Action = "suppression_delete"
	// Two-factor sign-in (#33). Wrong codes at sign-in are login_failed with
	// a "2fa=" detail; a reset is the server-side break-glass command.
	ActionTwoFactorEnable  Action = "two_factor_enable"
	ActionTwoFactorDisable Action = "two_factor_disable"
	ActionTwoFactorReset   Action = "two_factor_reset"
	// Personal API keys (#50). TargetID names the key, never its value.
	ActionAPIKeyCreate Action = "api_key_create"
	ActionAPIKeyRevoke Action = "api_key_revoke"
)

type Result string

const (
	ResultSuccess Result = "success"
	ResultFailure Result = "failure"
)

type Entry struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	Timestamp time.Time `json:"timestamp"`
	Actor     string    `json:"actor"`
	ActorID   string    `json:"actor_id"`
	Action    Action    `json:"action"`
	Target    string    `json:"target"`
	TargetID  string    `json:"target_id"`
	Result    Result    `json:"result"`
	Detail    string    `json:"detail,omitempty"`
}

type Log struct {
	db *sql.DB
}

func NewLog(db *sql.DB) (*Log, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS audit_logs (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		timestamp DATETIME NOT NULL,
		actor TEXT NOT NULL DEFAULT '',
		actor_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL,
		target TEXT NOT NULL DEFAULT '',
		target_id TEXT NOT NULL DEFAULT '',
		result TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		return nil, err
	}
	return &Log{db: db}, nil
}

// Caps on the free-text fields. Actor and target can come from an anonymous
// request, such as a failed login's email, and nothing purges this table.
const (
	maxFieldLen  = 320
	maxDetailLen = 2048
)

// capField cuts s to at most n bytes, at a rune start so the cut splits no
// UTF-8 sequence.
func capField(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (l *Log) Record(e Entry) error {
	e.Actor = capField(e.Actor, maxFieldLen)
	e.ActorID = capField(e.ActorID, maxFieldLen)
	e.Target = capField(e.Target, maxFieldLen)
	e.TargetID = capField(e.TargetID, maxFieldLen)
	e.Detail = capField(e.Detail, maxDetailLen)
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}
	_, err := l.db.Exec(
		`INSERT INTO audit_logs (id, tenant_id, timestamp, actor, actor_id, action, target, target_id, result, detail)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.TenantID, e.Timestamp, e.Actor, e.ActorID, e.Action, e.Target, e.TargetID, e.Result, e.Detail,
	)
	return err
}

func (l *Log) Query(tenantID, action string, limit int) ([]Entry, error) {
	query := "SELECT id, tenant_id, timestamp, actor, actor_id, action, target, target_id, result, detail FROM audit_logs WHERE tenant_id = ?"
	args := []any{tenantID}

	if action != "" {
		query += " AND action = ?"
		args = append(args, action)
	}

	query += " ORDER BY timestamp DESC LIMIT ?"
	args = append(args, limit)

	rows, err := l.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.TenantID, &e.Timestamp, &e.Actor, &e.ActorID, &e.Action, &e.Target, &e.TargetID, &e.Result, &e.Detail); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
