package marketing

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrFlowNameTaken is returned by CreateFlow and UpdateFlow when (tenant_id, name) is not unique.
var ErrFlowNameTaken = errors.New("flow with this name already exists in tenant")

// ErrFlowHasActiveEnrollments is returned by UpdateFlow when a structural
// change to the YAML (step count or per-step type/value) is attempted while
// the flow has at least one active enrollment. Editing steps mid-journey
// silently misaligns current_step for in-flight contacts, so callers must
// pause the flow and drain enrollments first.
var ErrFlowHasActiveEnrollments = errors.New("flow has active enrollments; pause and drain before editing steps")

// EnsureFlowsUniqueIndex creates the unique index on flows(tenant_id, name).
// Idempotent.
func EnsureFlowsUniqueIndex(db *sql.DB) error {
	_, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_flows_tenant_name ON flows(tenant_id, name)`)
	return err
}

// DedupFlowsBeforeUniqueIndex removes older rows for any (tenant_id, name)
// group with more than one entry, keeping the most recent created_at.
// Cascades enrollments for the deleted rows. Idempotent: a no-op when no
// duplicates exist.
func DedupFlowsBeforeUniqueIndex(db *sql.DB) error {
	var dupGroups int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM (SELECT 1 FROM flows GROUP BY tenant_id, name HAVING COUNT(*) > 1)`,
	).Scan(&dupGroups); err != nil {
		return fmt.Errorf("check duplicates: %w", err)
	}
	if dupGroups == 0 {
		return nil
	}

	rows, err := db.Query(`SELECT tenant_id, name FROM flows GROUP BY tenant_id, name HAVING COUNT(*) > 1`)
	if err != nil {
		return fmt.Errorf("list duplicate groups: %w", err)
	}
	type group struct{ tenantID, name string }
	var groups []group
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.tenantID, &g.name); err != nil {
			rows.Close()
			return err
		}
		groups = append(groups, g)
	}
	rows.Close()

	for _, g := range groups {
		idRows, err := db.Query(
			`SELECT id FROM flows WHERE tenant_id = ? AND name = ? ORDER BY created_at DESC`,
			g.tenantID, g.name,
		)
		if err != nil {
			return err
		}
		var ids []string
		for idRows.Next() {
			var id string
			if err := idRows.Scan(&id); err != nil {
				idRows.Close()
				return err
			}
			ids = append(ids, id)
		}
		idRows.Close()
		if len(ids) < 2 {
			continue
		}
		kept := ids[0]
		for _, victim := range ids[1:] {
			if _, err := db.Exec(`DELETE FROM flow_enrollments WHERE flow_id = ?`, victim); err != nil {
				return fmt.Errorf("delete enrollments for flow %s: %w", victim, err)
			}
			if _, err := db.Exec(`DELETE FROM flows WHERE id = ?`, victim); err != nil {
				return fmt.Errorf("delete flow %s: %w", victim, err)
			}
			log.Printf("[schema] removed duplicate flow: tenant=%s name=%s id=%s (kept id=%s)",
				g.tenantID, g.name, victim, kept)
		}
	}
	return nil
}

// --- Flow CRUD ---

type FlowRecord struct {
	ID               string     `json:"id"`
	TenantID         string     `json:"tenant_id"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	TriggerEvent     string     `json:"trigger_event"`
	TriggerSegmentID *string    `json:"trigger_segment_id,omitempty"`
	YAMLDefinition   string     `json:"yaml_definition"`
	Status           string     `json:"status"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	EnrollmentCount  int        `json:"enrollment_count,omitempty"`
}

type FlowEnrollment struct {
	ID             string     `json:"id"`
	FlowID         string     `json:"flow_id"`
	ContactID      string     `json:"contact_id"`
	TenantID       string     `json:"tenant_id"`
	CurrentStep    int        `json:"current_step"`
	Status         string     `json:"status"` // active, completed, stopped, failed
	EnrolledAt     time.Time  `json:"enrolled_at"`
	NextRunAt      *time.Time `json:"next_run_at,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	JourneyChain   string     `json:"journey_chain,omitempty"`   // comma-separated flow names for goto cycle detection
	WebhookAttempt int        `json:"webhook_attempt,omitempty"` // count of webhook attempts already made for the current step (issue #172)
	StepAttempt    int        `json:"step_attempt,omitempty"`    // consecutive failed attempts at the current step (retry cap)
}

type FlowSendLogEntry struct {
	ID           string    `json:"id"`
	EnrollmentID string    `json:"enrollment_id"`
	StepIndex    int       `json:"step_index"`
	CampaignID   *string   `json:"campaign_id,omitempty"`
	MailID       *string   `json:"mail_id,omitempty"`
	SentAt       time.Time `json:"sent_at"`
}

func (s *Store) CreateFlow(name, description, triggerEvent string, triggerSegmentID *string, yamlDef, status string) (*FlowRecord, error) {
	now := time.Now().UTC()
	f := &FlowRecord{
		ID:               uuid.NewString(),
		TenantID:         s.tenantID,
		Name:             name,
		Description:      description,
		TriggerEvent:     triggerEvent,
		TriggerSegmentID: triggerSegmentID,
		YAMLDefinition:   yamlDef,
		Status:           status,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	_, err := s.db.Exec(
		`INSERT INTO flows (id, tenant_id, name, description, trigger_event, trigger_segment_id, yaml_definition, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.TenantID, f.Name, f.Description, f.TriggerEvent, f.TriggerSegmentID,
		f.YAMLDefinition, f.Status, f.CreatedAt, f.UpdatedAt,
	)
	if err != nil {
		if isFlowsUniqueNameViolation(err) {
			return nil, ErrFlowNameTaken
		}
		return nil, err
	}
	return f, nil
}

func isFlowsUniqueNameViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") &&
		strings.Contains(msg, "flows.tenant_id") &&
		strings.Contains(msg, "flows.name")
}

func (s *Store) GetFlowByID(id string) (*FlowRecord, error) {
	f := &FlowRecord{}
	var triggerSegmentID sql.NullString
	err := s.db.QueryRow(
		`SELECT id, tenant_id, name, description, trigger_event, trigger_segment_id,
		        yaml_definition, status, created_at, updated_at
		 FROM flows WHERE id = ? AND tenant_id = ?`, id, s.tenantID,
	).Scan(&f.ID, &f.TenantID, &f.Name, &f.Description, &f.TriggerEvent, &triggerSegmentID,
		&f.YAMLDefinition, &f.Status, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("flow not found")
		}
		return nil, err
	}
	if triggerSegmentID.Valid {
		f.TriggerSegmentID = &triggerSegmentID.String
	}

	// Get enrollment count
	s.db.QueryRow(
		"SELECT COUNT(*) FROM flow_enrollments WHERE flow_id = ? AND tenant_id = ?",
		f.ID, s.tenantID,
	).Scan(&f.EnrollmentCount)

	return f, nil
}

func (s *Store) ListFlows() ([]FlowRecord, error) {
	rows, err := s.db.Query(
		`SELECT f.id, f.tenant_id, f.name, f.description, f.trigger_event, f.trigger_segment_id,
		        f.yaml_definition, f.status, f.created_at, f.updated_at,
		        (SELECT COUNT(*) FROM flow_enrollments e WHERE e.flow_id = f.id) as enrollment_count
		 FROM flows f WHERE f.tenant_id = ? ORDER BY f.created_at DESC`, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var flows []FlowRecord
	for rows.Next() {
		var f FlowRecord
		var triggerSegmentID sql.NullString
		if err := rows.Scan(&f.ID, &f.TenantID, &f.Name, &f.Description, &f.TriggerEvent, &triggerSegmentID,
			&f.YAMLDefinition, &f.Status, &f.CreatedAt, &f.UpdatedAt, &f.EnrollmentCount); err != nil {
			return nil, err
		}
		if triggerSegmentID.Valid {
			f.TriggerSegmentID = &triggerSegmentID.String
		}
		flows = append(flows, f)
	}
	return flows, nil
}

func (s *Store) UpdateFlow(id, name, description, triggerEvent string, triggerSegmentID *string, yamlDef, status string) (*FlowRecord, error) {
	f, err := s.GetFlowByID(id)
	if err != nil {
		return nil, err
	}

	// Guard: structural YAML changes (step count or per-step type/value)
	// silently misalign current_step for in-flight enrollments. Block the
	// update when any active enrollment exists. Whitespace/comment-only
	// edits parse to the same step structure and are allowed.
	if yamlDef != f.YAMLDefinition {
		structurallyEqual, cmpErr := flowStepsStructurallyEqual(f.YAMLDefinition, yamlDef)
		if cmpErr == nil && !structurallyEqual {
			active, countErr := s.countActiveEnrollments(id)
			if countErr != nil {
				return nil, countErr
			}
			if active > 0 {
				return nil, ErrFlowHasActiveEnrollments
			}
		}
	}

	f.Name = name
	f.Description = description
	f.TriggerEvent = triggerEvent
	f.TriggerSegmentID = triggerSegmentID
	f.YAMLDefinition = yamlDef
	f.Status = status
	f.UpdatedAt = time.Now().UTC()

	_, err = s.db.Exec(
		`UPDATE flows SET name = ?, description = ?, trigger_event = ?, trigger_segment_id = ?,
		        yaml_definition = ?, status = ?, updated_at = ?
		 WHERE id = ? AND tenant_id = ?`,
		f.Name, f.Description, f.TriggerEvent, f.TriggerSegmentID,
		f.YAMLDefinition, f.Status, f.UpdatedAt, f.ID, s.tenantID,
	)
	if isFlowsUniqueNameViolation(err) {
		return nil, ErrFlowNameTaken
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

// countActiveEnrollments returns the number of active enrollments for a flow
// within the current tenant. Used by UpdateFlow to gate structural edits.
func (s *Store) countActiveEnrollments(flowID string) (int, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM flow_enrollments
		 WHERE flow_id = ? AND tenant_id = ? AND status = 'active'`,
		flowID, s.tenantID,
	).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// flowStepsStructurallyEqual reports whether two YAML flow definitions
// produce the same step sequence (by count, type, value, and condition).
// A whitespace or comment-only edit yields the same parsed structure, so
// callers may treat those as non-structural. Returns any parse error
// verbatim; the caller is expected to already have validated the incoming
// YAML upstream.
func flowStepsStructurallyEqual(oldYAML, newYAML string) (bool, error) {
	oldFlow, err := ParseFlow(oldYAML)
	if err != nil {
		return false, err
	}
	newFlow, err := ParseFlow(newYAML)
	if err != nil {
		return false, err
	}
	if len(oldFlow.Steps) != len(newFlow.Steps) {
		return false, nil
	}
	for i := range oldFlow.Steps {
		a, b := oldFlow.Steps[i], newFlow.Steps[i]
		if a.Type != b.Type || a.Value != b.Value || a.Condition != b.Condition {
			return false, nil
		}
	}
	return true, nil
}

func (s *Store) DeleteFlow(id string) error {
	f, err := s.GetFlowByID(id)
	if err != nil {
		return err
	}
	if f.Status == "active" {
		return ErrFlowActive
	}
	result, err := s.db.Exec("DELETE FROM flows WHERE id = ? AND tenant_id = ?", id, s.tenantID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("flow not found")
	}
	return nil
}

func (s *Store) SetFlowStatus(id, status string) error {
	result, err := s.db.Exec(
		"UPDATE flows SET status = ?, updated_at = ? WHERE id = ? AND tenant_id = ?",
		status, time.Now().UTC(), id, s.tenantID,
	)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("flow not found")
	}
	return nil
}

// --- Enrollment management ---

func (s *Store) EnrollContact(flowID, contactID string) (*FlowEnrollment, error) {
	return s.enrollContactWithChain(flowID, contactID, "")
}

// EnrollContactForGoto creates an enrollment with a journey chain for cycle detection.
func (s *Store) EnrollContactForGoto(flowID, contactID, journeyChain string) (*FlowEnrollment, error) {
	return s.enrollContactWithChain(flowID, contactID, journeyChain)
}

// CompleteEnrollmentAndGoto atomically completes the source enrollment and
// enrolls the contact in the target flow, in a single transaction (issue #266).
// Either both writes commit or, on any error, nothing is persisted (the source
// stays active and no target row is created).
//
// Before inserting the target enrollment it checks — inside the same tx, so the
// check is race-free — whether the contact already has an ACTIVE enrollment in
// the target flow. If one exists the source is still completed but the second
// (duplicate) target enrollment is skipped (issue #265). This mirrors the
// already-enrolled guard in flow_triggers.go, but runs transactionally.
func (s *Store) CompleteEnrollmentAndGoto(sourceEnrollmentID, targetFlowID, contactID, journeyChain string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op once Commit succeeds

	now := time.Now().UTC()

	// Complete the source enrollment.
	if _, err := tx.Exec(
		"UPDATE flow_enrollments SET status = 'completed', completed_at = ?, next_run_at = NULL, claimed_at = NULL WHERE id = ? AND tenant_id = ?",
		now, sourceEnrollmentID, s.tenantID,
	); err != nil {
		return err
	}

	// Duplicate-enrollment guard (issue #265): skip creating a second active
	// enrollment when the contact is already actively enrolled in the target.
	var active int
	if err := tx.QueryRow(
		"SELECT COUNT(*) FROM flow_enrollments WHERE flow_id = ? AND contact_id = ? AND tenant_id = ? AND status = 'active'",
		targetFlowID, contactID, s.tenantID,
	).Scan(&active); err != nil {
		return err
	}
	if active == 0 {
		if _, err := tx.Exec(
			`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, journey_chain)
			 VALUES (?, ?, ?, ?, 0, 'active', ?, ?, ?)`,
			uuid.NewString(), targetFlowID, contactID, s.tenantID, now, now, journeyChain,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) enrollContactWithChain(flowID, contactID, journeyChain string) (*FlowEnrollment, error) {
	now := time.Now().UTC()
	e := &FlowEnrollment{
		ID:           uuid.NewString(),
		FlowID:       flowID,
		ContactID:    contactID,
		TenantID:     s.tenantID,
		CurrentStep:  0,
		Status:       "active",
		EnrolledAt:   now,
		NextRunAt:    &now, // immediately ready
		JourneyChain: journeyChain,
	}
	_, err := s.db.Exec(
		`INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, journey_chain)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.FlowID, e.ContactID, e.TenantID, e.CurrentStep, e.Status, e.EnrolledAt, e.NextRunAt, e.JourneyChain,
	)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// GetDueEnrollments atomically claims and returns all due active enrollments.
//
// Issue #257: a plain SELECT let two concurrent ticks (the 30s background
// loop and a synchronous DebugFlowTick request) both pick up the same row
// and reprocess its current step — duplicate sends, double set ±N increments,
// duplicate webhooks. The fix wraps the read in a single UPDATE ... RETURNING
// that flips next_run_at to NULL, so the row no longer satisfies the due
// predicate and a parallel call returns empty for it.
//
// GH-301: the claim also writes claimed_at = now. A row whose
// next_run_at is NULL is treated as "in-flight" only until claimed_at is
// older than flowClaimLease; past the lease the row is considered stranded
// (crashed or redeployed mid-claim) and is re-claimed. Two callers still
// cannot claim the same fresh row because the single-statement UPDATE
// takes SQLite's write lock atomically.
//
// The single-statement form is atomic in SQLite: the write lock is held for
// its duration, so two concurrent calls cannot both observe the row as due.
// Processing must restore next_run_at — markProgress (intermediate steps),
// the wait deadline (wait), the webhook backoff, or NULL (completion/
// stop/goto/fail). The processEnrollment switch already covers every path;
// see the invariant comment at flow_executor.go:184-188.
func (s *Store) GetDueEnrollments(now time.Time) ([]FlowEnrollment, error) {
	leaseCutoff := now.Add(-flowClaimLease)
	rows, err := s.db.Query(
		`UPDATE flow_enrollments
		 SET next_run_at = NULL, claimed_at = ?
		 WHERE id IN (
		     SELECT id FROM flow_enrollments
		     WHERE status = 'active'
		       AND (next_run_at <= ? OR (next_run_at IS NULL AND (claimed_at IS NULL OR claimed_at < ?)))
		       AND flow_id IN (SELECT id FROM flows WHERE status = 'active')
		 )
		 RETURNING id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, completed_at, COALESCE(journey_chain, ''), COALESCE(webhook_attempt, 0), COALESCE(step_attempt, 0)`,
		now, now, leaseCutoff,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEnrollments(rows)
}

func (s *Store) AdvanceEnrollment(id string, nextStep int, nextRunAt *time.Time) error {
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET current_step = ?, next_run_at = ?, claimed_at = NULL WHERE id = ?",
		nextStep, nextRunAt, id,
	)
	return err
}

func (s *Store) CompleteEnrollment(id string) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET status = 'completed', completed_at = ?, next_run_at = NULL, claimed_at = NULL WHERE id = ?",
		now, id,
	)
	return err
}

func (s *Store) StopEnrollment(id string) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET status = 'stopped', completed_at = ?, next_run_at = NULL, claimed_at = NULL WHERE id = ?",
		now, id,
	)
	return err
}

func (s *Store) GetEnrollmentsByFlow(flowID string) ([]FlowEnrollment, error) {
	rows, err := s.db.Query(
		`SELECT id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, completed_at, COALESCE(journey_chain, ''), COALESCE(webhook_attempt, 0), COALESCE(step_attempt, 0)
		 FROM flow_enrollments WHERE flow_id = ? AND tenant_id = ? ORDER BY enrolled_at DESC`,
		flowID, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEnrollments(rows)
}

func (s *Store) GetEnrollmentsByContact(contactID string) ([]FlowEnrollment, error) {
	rows, err := s.db.Query(
		`SELECT id, flow_id, contact_id, tenant_id, current_step, status, enrolled_at, next_run_at, completed_at, COALESCE(journey_chain, ''), COALESCE(webhook_attempt, 0), COALESCE(step_attempt, 0)
		 FROM flow_enrollments WHERE contact_id = ? AND tenant_id = ? ORDER BY enrolled_at DESC`,
		contactID, s.tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEnrollments(rows)
}

func scanEnrollments(rows *sql.Rows) ([]FlowEnrollment, error) {
	var enrollments []FlowEnrollment
	for rows.Next() {
		var e FlowEnrollment
		var nextRunAt, completedAt sql.NullTime
		if err := rows.Scan(&e.ID, &e.FlowID, &e.ContactID, &e.TenantID, &e.CurrentStep,
			&e.Status, &e.EnrolledAt, &nextRunAt, &completedAt, &e.JourneyChain, &e.WebhookAttempt, &e.StepAttempt); err != nil {
			return nil, err
		}
		if nextRunAt.Valid {
			e.NextRunAt = &nextRunAt.Time
		}
		if completedAt.Valid {
			e.CompletedAt = &completedAt.Time
		}
		enrollments = append(enrollments, e)
	}
	return enrollments, nil
}

// LogFlowSend records a send step execution.
func (s *Store) LogFlowSend(enrollmentID string, stepIndex int, mailID *string) error {
	_, err := s.db.Exec(
		`INSERT INTO flow_send_log (id, enrollment_id, step_index, mail_id, sent_at)
		 VALUES (?, ?, ?, ?, ?)`,
		uuid.NewString(), enrollmentID, stepIndex, mailID, time.Now().UTC(),
	)
	return err
}

// GetFlowByName finds a flow by name within the tenant.
func (s *Store) GetFlowByName(name string) (*FlowRecord, error) {
	f := &FlowRecord{}
	var triggerSegmentID sql.NullString
	err := s.db.QueryRow(
		`SELECT id, tenant_id, name, description, trigger_event, trigger_segment_id,
		        yaml_definition, status, created_at, updated_at
		 FROM flows WHERE name = ? AND tenant_id = ? ORDER BY created_at DESC LIMIT 1`, name, s.tenantID,
	).Scan(&f.ID, &f.TenantID, &f.Name, &f.Description, &f.TriggerEvent, &triggerSegmentID,
		&f.YAMLDefinition, &f.Status, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("flow %q not found", name)
		}
		return nil, err
	}
	if triggerSegmentID.Valid {
		f.TriggerSegmentID = &triggerSegmentID.String
	}
	return f, nil
}

// FailEnrollment marks an enrollment as failed.
func (s *Store) FailEnrollment(id string) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET status = 'failed', completed_at = ?, next_run_at = NULL, claimed_at = NULL WHERE id = ?",
		now, id,
	)
	return err
}

// FlowWebhookLogEntry is a single webhook attempt logged to flow_webhook_log.
type FlowWebhookLogEntry struct {
	ID           string
	TenantID     string
	EnrollmentID string
	StepIndex    int
	URLHost      string
	StatusCode   int
	Attempt      int
	Error        string
	At           time.Time
}

// InsertWebhookLog records a single webhook attempt. urlHost MUST contain only
// the host (no path, query, or userinfo) — callers are responsible for
// sanitizing.
func (s *Store) InsertWebhookLog(enrollmentID string, stepIndex int, urlHost string, statusCode, attempt int, errMsg string) error {
	_, err := s.db.Exec(
		`INSERT INTO flow_webhook_log (id, tenant_id, enrollment_id, step_index, url_host, status_code, attempt, error, at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), s.tenantID, enrollmentID, stepIndex, urlHost, statusCode, attempt, errMsg, time.Now().UTC(),
	)
	return err
}

// IncrementWebhookAttempt bumps the per-enrollment webhook_attempt counter.
func (s *Store) IncrementWebhookAttempt(enrollmentID string) error {
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET webhook_attempt = COALESCE(webhook_attempt, 0) + 1 WHERE id = ?",
		enrollmentID,
	)
	return err
}

// ResetWebhookAttempt zeros the per-enrollment webhook_attempt counter
// (called once a webhook step concludes — success or exhausted).
func (s *Store) ResetWebhookAttempt(enrollmentID string) error {
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET webhook_attempt = 0 WHERE id = ?",
		enrollmentID,
	)
	return err
}

// HasFlowSend reports whether a send for (enrollment, step) was already logged.
// Used as an at-least-once idempotency guard: it suppresses a re-send when the
// enrollment is retried after a later step fails or the process crashes between
// logging the send and advancing current_step. A crash between the SMTP send
// and LogFlowSend leaves no row, so that narrow window can still re-send.
func (s *Store) HasFlowSend(enrollmentID string, stepIndex int) (bool, error) {
	var count int
	err := s.db.QueryRow(
		"SELECT COUNT(*) FROM flow_send_log WHERE enrollment_id = ? AND step_index = ?",
		enrollmentID, stepIndex,
	).Scan(&count)
	return count > 0, err
}

// LogFlowStep records that a stateful step (set, notify, …) has been applied
// for (enrollment, step). Mirrors LogFlowSend. INSERT OR IGNORE keeps it
// idempotent: a re-log of the same (enrollment, step) after a benign replay is
// a no-op, not an error.
func (s *Store) LogFlowStep(enrollmentID string, stepIndex int) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO flow_step_log (enrollment_id, step_index, tenant_id, applied_at)
		 VALUES (?, ?, ?, ?)`,
		enrollmentID, stepIndex, s.tenantID, time.Now().UTC(),
	)
	return err
}

// HasFlowStep reports whether a stateful step for (enrollment, step) was already
// applied. Used as an at-least-once idempotency guard for set/notify, mirroring
// HasFlowSend: it suppresses a re-apply when the enrollment is retried after a
// later step fails or the process crashes between applying the step and
// advancing current_step. A crash between the mutation and LogFlowStep leaves no
// row, so that narrow window can still re-apply — exactly-once is not claimed.
func (s *Store) HasFlowStep(enrollmentID string, stepIndex int) (bool, error) {
	var count int
	err := s.db.QueryRow(
		"SELECT COUNT(*) FROM flow_step_log WHERE enrollment_id = ? AND step_index = ?",
		enrollmentID, stepIndex,
	).Scan(&count)
	return count > 0, err
}

// IncrementStepAttempt bumps the per-enrollment step retry counter, used to
// cap retries of a permanently-failing step before giving up.
func (s *Store) IncrementStepAttempt(enrollmentID string) error {
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET step_attempt = COALESCE(step_attempt, 0) + 1 WHERE id = ?",
		enrollmentID,
	)
	return err
}

// ResetStepAttempt zeros the per-enrollment step retry counter (called once the
// enrollment makes forward progress past the failing step).
func (s *Store) ResetStepAttempt(enrollmentID string) error {
	_, err := s.db.Exec(
		"UPDATE flow_enrollments SET step_attempt = 0 WHERE id = ?",
		enrollmentID,
	)
	return err
}

// GetActiveFlowsByTrigger finds active flows matching a trigger.
func (s *Store) GetActiveFlowsByTrigger(triggerEvent string) ([]FlowRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, tenant_id, name, description, trigger_event, trigger_segment_id,
		        yaml_definition, status, created_at, updated_at
		 FROM flows WHERE tenant_id = ? AND status = 'active' AND trigger_event = ?`,
		s.tenantID, triggerEvent,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var flows []FlowRecord
	for rows.Next() {
		var f FlowRecord
		var triggerSegmentID sql.NullString
		if err := rows.Scan(&f.ID, &f.TenantID, &f.Name, &f.Description, &f.TriggerEvent, &triggerSegmentID,
			&f.YAMLDefinition, &f.Status, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		if triggerSegmentID.Valid {
			f.TriggerSegmentID = &triggerSegmentID.String
		}
		flows = append(flows, f)
	}
	return flows, nil
}
