package marketing

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/urlguard"
)

// maxGotoDepth caps the number of flows a single enrollment chain can
// traverse via goto. Protects against deep linear chains and diamond
// re-entries across enrollments (issue #176).
const maxGotoDepth = 5

// maxStepAttempts caps how many consecutive ticks may re-attempt the same
// failing step before the enrollment is marked failed. Without this cap a
// permanently-failing step (e.g. a send to a deleted mail slug, or a remove
// of a missing segment) would be retried on every tick forever.
const maxStepAttempts = 3

// Webhook retry budget. Issue #172 reshaped retries from in-loop
// time.Sleep into persisted re-dispatch (one HTTP attempt per tick), so a
// slow endpoint cannot stall the executor's main goroutine.
const (
	maxWebhookAttempts       = 4               // total attempts (indices 0..3) before giving up
	maxWebhookBackoff        = 5 * time.Minute // ceiling for next_run_at offset
	defaultWebhookHTTPTimout = 10 * time.Second
)

// FlowExecutor processes due flow enrollments.
type FlowExecutor struct {
	store          *Store
	mailer         Mailer
	trigger        *FlowTriggerHandler
	tenantProvider TenantProvider
	suppressor     Suppressor
	mailerBuilder  func(host, port, user, pass, from, fromName string) Mailer
	issuer         string
	syncMode       bool
	stopCh         chan struct{}
	// wg covers the background run() loop so Stop can wait for an in-flight
	// Tick to finish before returning (graceful drain, issue #249). stopOnce
	// guards close(stopCh) so Stop is safe to call twice. Mirrors the
	// stopOnce + wg.Wait() pattern in sender.go.
	wg       sync.WaitGroup
	stopOnce sync.Once
	// tickInterval is the background poll period; 0 means the 30s default.
	// Overridden by tests to drive the loop deterministically.
	tickInterval      time.Duration
	httpClient        *http.Client
	webhookRetryDelay time.Duration // base delay for exponential backoff (default 1s)
	// advanceFn persists forward progress (current_step + next_run_at). It
	// defaults to store.AdvanceEnrollment; tests override it to inject a
	// deterministic persistence failure (the marketing tests use real SQLite
	// stores, so this *Fn seam — mirroring backend/iam — is the only way to
	// force AdvanceEnrollment to fail). Production behavior is unchanged.
	advanceFn func(store *Store, id string, nextStep int, nextRunAt *time.Time) error
	// auditLog records memberships a flow step removes (#520); nil skips it.
	auditLog *audit.Log
	// tickMu serializes Tick() so the 30s background loop cannot overlap
	// with the synchronous DebugFlowTick admin request (issue #257). Pairs
	// with the per-row claim in GetDueEnrollments: the claim handles cross-
	// process / cross-store concurrency, the mutex prevents intra-process
	// trigger.ResetCascadeTracking from being clobbered mid-tick.
	tickMu sync.Mutex
}

// flowClaimLease bounds how long an in-flight claim (next_run_at NULL,
// claimed_at set) may block a re-claim by another tick. If a process
// crashes or is deployed between the claim and the subsequent
// AdvanceEnrollment, the row is otherwise stranded — status='active' with
// no next_run_at and no recovery path (GH-301). The lease must be larger
// than the longest realistic step runtime (webhook backoff, SMTP send
// under load) so a legitimate in-flight tick is never double-driven.
const flowClaimLease = 5 * time.Minute

func NewFlowExecutor(store *Store, mailer Mailer, issuer string) *FlowExecutor {
	return &FlowExecutor{
		store:  store,
		mailer: mailer,
		issuer: issuer,
		stopCh: make(chan struct{}),
		advanceFn: func(store *Store, id string, nextStep int, nextRunAt *time.Time) error {
			return store.AdvanceEnrollment(id, nextStep, nextRunAt)
		},
	}
}

// SetAuditLog makes remove and move steps audit the memberships they remove.
func (fe *FlowExecutor) SetAuditLog(l *audit.Log) {
	fe.auditLog = l
}

// SetTenantProvider sets the provider for tenant-aware URL generation
// and per-tenant SMTP routing.
func (fe *FlowExecutor) SetTenantProvider(p TenantProvider) {
	fe.tenantProvider = p
}

// SetMailerBuilder lets tests inject a fake mailer factory for per-tenant
// SMTP routing. Production wires the default builder (real SMTPMailer).
func (fe *FlowExecutor) SetMailerBuilder(b func(host, port, user, pass, from, fromName string) Mailer) {
	fe.mailerBuilder = b
}

// SetSuppressor puts the suppression check in front of every flow and
// double-opt-in send.
func (fe *FlowExecutor) SetSuppressor(s Suppressor) {
	fe.suppressor = s
}

// mailerForTenant returns the per-tenant Mailer when the tenant has SMTP
// configured; otherwise the global fallback; either behind the suppression
// check. This is the same routing the CampaignSender uses
// (sender.go:mailerForTenant) — duplicated here on purpose to keep the two
// pipelines decoupled.
func (fe *FlowExecutor) mailerForTenant(tenantID string) Mailer {
	if fe.tenantProvider != nil {
		host, port, user, pass, from, fromName, _, err := fe.tenantProvider.GetSMTPConfig(tenantID)
		if err == nil && host != "" {
			builder := fe.mailerBuilder
			if builder == nil {
				builder = defaultFlowMailerBuilder
			}
			return WithSuppression(builder(host, port, user, pass, from, fromName), fe.suppressor)
		}
	}
	return WithSuppression(fe.mailer, fe.suppressor)
}

// suppressed asks the suppression list before a double-opt-in submission
// stores anything; the list audits the skip. A failed lookup counts as
// suppressed, so no mail goes out.
func (fe *FlowExecutor) suppressed(tenantID, to string) bool {
	if fe.suppressor == nil {
		return false
	}
	skip, err := fe.suppressor.Suppressed(tenantID, to)
	if err != nil {
		log.Printf("[FlowExecutor] tenant %s: suppression check: %v", tenantID, err)
		return true
	}
	return skip
}

// defaultFlowMailerBuilder constructs a real SMTPMailer from per-tenant config.
func defaultFlowMailerBuilder(host, port, user, pass, from, fromName string) Mailer {
	return &SMTPMailer{Host: host, Port: port, User: user, Password: pass, From: from, FromName: fromName}
}

func (fe *FlowExecutor) tenantBaseURL(tenantID string) string {
	if fe.tenantProvider != nil {
		slug, err := fe.tenantProvider.GetTenantSlug(tenantID)
		if err == nil && slug != "" {
			return fe.issuer + "/t/" + slug
		}
	}
	return fe.issuer
}

// Go runs fn in the background and lets Stop wait for it (inline in sync
// mode). A panic is logged, not fatal.
func (fe *FlowExecutor) Go(fn func()) {
	if fe.syncMode {
		fn()
		return
	}
	fe.wg.Add(1)
	go func() {
		defer fe.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				log.Printf("[FlowExecutor] background job panic: %v", p)
			}
		}()
		fn()
	}()
}

// SendLeadConfirmation mails a double-opt-in link to a lead capture
// submitter. A failure is logged; the pending row stays, and a repeat
// submission after the throttle resends.
func (fe *FlowExecutor) SendLeadConfirmation(tenantID string, seg *Segment, to, name string, attrs map[string]string, token string) {
	if err := fe.sendLeadConfirmation(tenantID, seg, to, name, attrs, token); err != nil && !errors.Is(err, ErrSuppressed) {
		log.Printf("[FlowExecutor] tenant %s: confirmation mail %q not sent: %v", tenantID, seg.ConfirmMailSlug, err)
	}
}

func (fe *FlowExecutor) sendLeadConfirmation(tenantID string, seg *Segment, to, name string, attrs map[string]string, token string) error {
	mail, err := fe.store.ForTenant(tenantID).GetMailBySlug(seg.ConfirmMailSlug)
	if err != nil {
		return err
	}
	// The tenant's own page gets the token in the fragment: browsers send it
	// neither to the page's server nor in a Referer.
	confirmURL := fe.tenantBaseURL(tenantID) + "/marketing/confirm/" + token
	if seg.ConfirmPageURL != "" {
		confirmURL = seg.ConfirmPageURL + "#t=" + token
	}
	body := applyContactMailVars(mail.HTMLBody, mailVars{
		Name:       name,
		Email:      to,
		ConfirmURL: confirmURL,
		Attrs:      attrs,
	})
	return SendMailForTenant(fe.mailerForTenant(tenantID), tenantID, to, mail.Subject, body, nil, nil)
}

// SetTriggerHandler sets the trigger handler for cascading journeys.
func (fe *FlowExecutor) SetTriggerHandler(trigger *FlowTriggerHandler) {
	fe.trigger = trigger
}

// SetWebhookRetryDelay sets the base delay for webhook retry backoff (for testing).
func (fe *FlowExecutor) SetWebhookRetryDelay(d time.Duration) {
	fe.webhookRetryDelay = d
}

// Start begins the background polling loop.
func (fe *FlowExecutor) Start() {
	if err := fe.SweepStrandedClaims(); err != nil {
		log.Printf("[FlowExecutor] startup sweep error: %v", err)
	}
	fe.wg.Add(1)
	go fe.run()
}

// SweepStrandedClaims re-arms enrollments left in a "claimed but not
// advanced" state by a prior crashed / redeployed process. Rows where
// status='active' AND next_run_at IS NULL AND (claimed_at IS NULL OR
// claimed_at older than the lease) are reset to due-now with a cleared
// claim marker so the next Tick picks them up. Safe to call at startup
// before the ticker loop begins (GH-301).
func (fe *FlowExecutor) SweepStrandedClaims() error {
	now := time.Now().UTC()
	cutoff := now.Add(-flowClaimLease)
	_, err := fe.store.db.Exec(
		`UPDATE flow_enrollments
		 SET next_run_at = ?, claimed_at = NULL
		 WHERE status = 'active'
		   AND next_run_at IS NULL
		   AND (claimed_at IS NULL OR claimed_at < ?)`,
		now, cutoff,
	)
	return err
}

// StartSync enables synchronous mode for testing.
func (fe *FlowExecutor) StartSync() {
	fe.syncMode = true
}

// Stop signals the background loop to exit and blocks until an in-flight Tick
// has finished (graceful drain, issue #249). Safe to call multiple times: the
// stopOnce guard ensures stopCh is closed at most once, and wg.Wait() returns
// immediately once the loop has exited (or was never started, e.g. sync mode).
func (fe *FlowExecutor) Stop() {
	fe.stopOnce.Do(func() {
		close(fe.stopCh)
	})
	fe.wg.Wait()
}

func (fe *FlowExecutor) run() {
	defer fe.wg.Done()
	interval := fe.tickInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-fe.stopCh:
			return
		case <-ticker.C:
			// Belt-and-braces recovery for panics outside processEnrollment
			// (e.g. GetDueEnrollments, trigger.ResetCascadeTracking). The
			// per-enrollment recovery inside Tick already covers the common
			// case; this guard keeps the ticker alive for the pathological one
			// so a single bad tick cannot kill the whole background worker
			// (issue #302).
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[FlowExecutor] recovered from panic in tick: %v\n%s", r, debug.Stack())
					}
				}()
				fe.Tick()
			}()
		}
	}
}

// Tick processes all due enrollments. Exported for testing.
//
// Serialized via tickMu so the background ticker and a synchronous
// DebugFlowTick request cannot run in parallel (issue #257). A debug
// caller arriving while a tick is in flight blocks until it finishes,
// then runs a fresh tick — by then the in-flight tick has either
// advanced the due rows or claimed them via GetDueEnrollments.
func (fe *FlowExecutor) Tick() {
	fe.tickMu.Lock()
	defer fe.tickMu.Unlock()

	if fe.trigger != nil {
		fe.trigger.ResetCascadeTracking()
	}

	now := time.Now().UTC()
	enrollments, err := fe.store.GetDueEnrollments(now)
	if err != nil {
		log.Printf("[FlowExecutor] error fetching due enrollments: %v", err)
		return
	}
	for _, e := range enrollments {
		fe.processEnrollmentSafely(e)
	}
}

// processEnrollmentSafely wraps processEnrollment with panic recovery so a
// single bad enrollment (e.g. a nil dereference in a mailer, tenant provider,
// or handler) cannot kill the background goroutine. Mirrors the
// processCampaignSafely pattern in sender.go.
//
// The enrollment row has already been claimed by GetDueEnrollments (next_run_at
// cleared to NULL). Without requeueClaimed on the recovery path the row would
// be stranded — active status, no next_run_at — and GetDueEnrollments would
// never return it again. Requeue instead so the next tick retries it, and
// recordStepFailure's maxStepAttempts cap eventually fails it if the panic is
// deterministic (issue #302).
func (fe *FlowExecutor) processEnrollmentSafely(e FlowEnrollment) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[FlowExecutor] recovered from panic on enrollment %s: %v\n%s", e.ID, r, debug.Stack())
			fe.requeueClaimed(fe.store.ForTenant(e.TenantID), &e)
		}
	}()
	fe.processEnrollment(e)
}

func (fe *FlowExecutor) processEnrollment(e FlowEnrollment) {
	store := fe.store.ForTenant(e.TenantID)

	flow, err := store.GetFlowByID(e.FlowID)
	if err != nil {
		log.Printf("[FlowExecutor] error loading flow %s: %v", e.FlowID, err)
		fe.requeueClaimed(store, &e)
		return
	}

	// Defence-in-depth against a pause/claim race: GetDueEnrollments already
	// filters out non-active flows, but a flow could be paused in the tiny
	// window between the claim and this reload. Restoring next_run_at leaves
	// current_step untouched so the enrollment resumes cleanly on reactivate;
	// the next tick will not claim it again while the flow is paused.
	if flow.Status != "active" {
		fe.requeueClaimed(store, &e)
		return
	}

	parsed, err := ParseFlow(flow.YAMLDefinition)
	if err != nil {
		log.Printf("[FlowExecutor] error parsing flow %s: %v", flow.ID, err)
		fe.requeueClaimed(store, &e)
		return
	}

	// Execute steps starting from current_step until we hit a wait or finish.
	//
	// Invariant: after every successfully-completed step we persist current_step
	// AND keep next_run_at set (to now for intermediate steps, to the wait
	// deadline for wait). We never leave an active enrollment with
	// next_run_at = NULL — that would strand it (GetDueEnrollments only selects
	// non-NULL next_run_at <= now). Tick claims rows by clearing next_run_at,
	// so every early return below must restore next_run_at (via markProgress,
	// recordStepFailure, CompleteEnrollment, FailEnrollment, or requeueClaimed).
	// On a step error we record the attempt and keep the enrollment due so the
	// next tick retries it, up to maxStepAttempts.
	step := e.CurrentStep
	for step < len(parsed.Steps) {
		s := parsed.Steps[step]

		switch s.Type {
		case "send":
			if err := fe.executeSend(store, &e, step, s.Value); err != nil {
				log.Printf("[FlowExecutor] send error at step %d for enrollment %s: %v", step, e.ID, err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "wait":
			dur, err := ParseDuration(s.Value)
			if err != nil {
				log.Printf("[FlowExecutor] invalid duration at step %d: %v", step, err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			nextRunAt := time.Now().UTC().Add(time.Duration(dur) * time.Second)
			fe.markProgress(store, &e, step+1, &nextRunAt)
			return // wait — stop processing until next_run_at (advance error logged in markProgress)

		case "stop":
			if err := store.CompleteEnrollment(e.ID); err != nil {
				log.Printf("[FlowExecutor] complete error: %v", err)
			}
			return

		case "move_to":
			if err := fe.executeMoveTo(store, &e, s.Value); err != nil {
				log.Printf("[FlowExecutor] move_to error: %v", err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "move":
			if err := fe.executeSegmentMove(store, flow, &e, s.Value); err != nil {
				log.Printf("[FlowExecutor] move error: %v", err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "add":
			if err := fe.executeSegmentAdd(store, flow, &e, s.Value); err != nil {
				log.Printf("[FlowExecutor] add error: %v", err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "remove":
			if err := fe.executeSegmentRemove(store, flow, &e, s.Value); err != nil {
				log.Printf("[FlowExecutor] remove error: %v", err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "set":
			if err := fe.executeSet(store, &e, step, s.Value); err != nil {
				log.Printf("[FlowExecutor] set error at step %d: %v", step, err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "notify":
			if err := fe.executeNotify(store, &e, step, s.Value); err != nil {
				log.Printf("[FlowExecutor] notify error at step %d: %v", step, err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			step++
			if err := fe.markProgress(store, &e, step, nil); err != nil {
				return // advance did not persist — abort tick (issue #248)
			}

		case "goto":
			if err := fe.executeGoto(store, flow, &e, s.Value); err != nil {
				// Route goto failures through the retry counter like every other
				// step type (issue #250). Because executeGoto is now atomic
				// (issue #266), a failed goto leaves the source active, so a
				// retried goto restarts from a clean, non-completed source.
				log.Printf("[FlowExecutor] goto error at step %d for enrollment %s: %v", step, e.ID, err)
				fe.recordStepFailure(store, &e, step, err)
			}
			return // goto always terminates current flow processing

		case "webhook":
			advanced, deferred := fe.dispatchWebhook(store, &e, step, s)
			if deferred {
				return // re-enter same step on next tick
			}
			if advanced {
				step++
			} else {
				// Should not happen — dispatchWebhook always advances or defers.
				fe.requeueClaimed(store, &e)
				return
			}

		case "if":
			result, err := fe.evaluateCondition(store, &e, s.Condition)
			if err != nil {
				log.Printf("[FlowExecutor] condition error at step %d: %v", step, err)
				fe.recordStepFailure(store, &e, step, err)
				return
			}
			if result {
				step++ // proceed to first then step
			} else {
				thenCount, _ := strconv.Atoi(s.Value)
				step += thenCount + 2 // skip if + then steps + jump → first else step or next
			}

		case "jump":
			count, _ := strconv.Atoi(s.Value)
			step += count + 1 // skip else steps

		default:
			log.Printf("[FlowExecutor] unknown step type: %s", s.Type)
			fe.requeueClaimed(store, &e)
			return
		}
	}

	// Ran out of steps — complete the enrollment.
	if err := store.CompleteEnrollment(e.ID); err != nil {
		log.Printf("[FlowExecutor] complete error: %v", err)
	}
}

// requeueClaimed restores next_run_at for an enrollment whose row Tick has
// just claimed (set to NULL) but which we cannot continue processing right
// now — flow row missing, YAML unparseable, unknown step type, etc. Without
// this the enrollment is stranded: status stays 'active' but GetDueEnrollments
// only selects rows with non-NULL next_run_at, so it never gets retried.
func (fe *FlowExecutor) requeueClaimed(store *Store, e *FlowEnrollment) {
	now := time.Now().UTC()
	if err := store.AdvanceEnrollment(e.ID, e.CurrentStep, &now); err != nil {
		log.Printf("[FlowExecutor] requeue error for enrollment %s: %v", e.ID, err)
	}
}

// markProgress persists forward progress for an enrollment: it advances
// current_step and sets next_run_at (now for intermediate steps so the next
// tick resumes immediately if processing is interrupted; the wait deadline for
// wait steps), and clears the step retry counter since the enrollment moved
// past the previous step. Pass nextRunAt = nil to default to "due now".
//
// Returns the AdvanceEnrollment error so the step loop can abort the tick:
// if progress did not persist, the caller MUST stop processing this
// enrollment instead of executing further (non-idempotent) steps against
// stale persisted state (issue #248). On the next tick the enrollment is
// re-loaded from its last persisted current_step, so at most the single
// step whose advance failed re-runs — a bounded single-step retry rather
// than unbounded multi-step replay.
func (fe *FlowExecutor) markProgress(store *Store, e *FlowEnrollment, nextStep int, nextRunAt *time.Time) error {
	if nextRunAt == nil {
		now := time.Now().UTC()
		nextRunAt = &now
	}
	if err := fe.advanceFn(store, e.ID, nextStep, nextRunAt); err != nil {
		log.Printf("[FlowExecutor] advance error for enrollment %s: %v", e.ID, err)
		return err
	}
	e.CurrentStep = nextStep
	if e.StepAttempt != 0 {
		if err := store.ResetStepAttempt(e.ID); err != nil {
			log.Printf("[FlowExecutor] reset step attempt error for enrollment %s: %v", e.ID, err)
		} else {
			e.StepAttempt = 0
		}
	}
	return nil
}

// recordStepFailure handles a step that errored. It keeps the enrollment due
// (so the next tick retries the same step) and increments the retry counter,
// failing the enrollment once maxStepAttempts is reached so a permanently
// broken step cannot loop forever.
func (fe *FlowExecutor) recordStepFailure(store *Store, e *FlowEnrollment, step int, cause error) {
	if e.StepAttempt+1 >= maxStepAttempts {
		log.Printf("[FlowExecutor] step %d for enrollment %s failed %d times, marking enrollment failed: %v",
			step, e.ID, e.StepAttempt+1, cause)
		if err := store.FailEnrollment(e.ID); err != nil {
			log.Printf("[FlowExecutor] fail enrollment error for %s: %v", e.ID, err)
		}
		return
	}
	// Keep the enrollment at this step and due now so the next tick retries it.
	now := time.Now().UTC()
	if err := store.AdvanceEnrollment(e.ID, step, &now); err != nil {
		log.Printf("[FlowExecutor] re-queue error for enrollment %s: %v", e.ID, err)
	}
	if err := store.IncrementStepAttempt(e.ID); err != nil {
		log.Printf("[FlowExecutor] increment step attempt error for enrollment %s: %v", e.ID, err)
	}
}

func (fe *FlowExecutor) executeSend(store *Store, e *FlowEnrollment, stepIndex int, mailSlug string) error {
	// Idempotency guard (at-least-once): skip the send when a flow_send_log
	// row exists. Protects against a re-tick after a crash between logging
	// and advancing, or a downstream step failing and re-queuing this
	// enrollment. A crash between the SMTP send and LogFlowSend still
	// re-sends — exactly-once is not achievable without SMTP transactions.
	if sent, err := store.HasFlowSend(e.ID, stepIndex); err != nil {
		return err
	} else if sent {
		log.Printf("[FlowExecutor] send already logged for enrollment %s step %d, skipping", e.ID, stepIndex)
		return nil
	}

	mail, err := store.GetMailBySlug(mailSlug)
	if err != nil {
		return err
	}

	contact, err := store.GetContactByID(e.ContactID)
	if err != nil {
		return err
	}

	if contact.Unsubscribed {
		log.Printf("[FlowExecutor] contact %s is unsubscribed, skipping send", contact.ID)
		return nil
	}

	baseURL := fe.tenantBaseURL(e.TenantID)
	marketingBase := baseURL + "/marketing"

	// Substitute the per-contact variables (incl. {{.UnsubscribeURL}}) and set the
	// List-Unsubscribe header — same contract as the campaign sender, so flow mail
	// carries a working opt-out. Substitution runs before InjectTracking so the
	// unsubscribe link is click-tracked like any other link.
	unsubscribeURL := marketingBase + "/unsubscribe/" + contact.UnsubscribeToken
	body := applyContactMailVars(mail.HTMLBody, mailVars{
		Name:           contact.Name,
		Email:          contact.Email,
		UnsubscribeURL: unsubscribeURL,
		Attrs:          contact.Attributes,
	})
	body = InjectTracking(body, marketingBase, contact.ID, mail.Slug)

	headers := map[string]string{
		"List-Unsubscribe": fmt.Sprintf("<%s>", unsubscribeURL),
	}

	err = SendMailForTenant(
		fe.mailerForTenant(e.TenantID),
		e.TenantID,
		contact.Email,
		mail.Subject,
		body,
		headers,
		nil,
	)
	if errors.Is(err, ErrSuppressed) {
		log.Printf("[FlowExecutor] contact %s is suppressed, skipping send", contact.ID)
		return nil
	}
	if err != nil {
		return err
	}

	// The mail is already out, so failing the step here would guarantee a
	// duplicate send on retry — log loudly instead: a missing row means the
	// idempotency guard cannot suppress a re-send after the next re-tick.
	if err := store.LogFlowSend(e.ID, stepIndex, &mail.ID); err != nil {
		log.Printf("[FlowExecutor] ERROR: LogFlowSend failed for enrollment %s step %d — duplicate send possible on re-tick: %v",
			e.ID, stepIndex, err)
	}
	return nil
}

func (fe *FlowExecutor) executeMoveTo(store *Store, e *FlowEnrollment, segmentName string) error {
	// Find or create the target segment
	segments, err := store.ListSegments()
	if err != nil {
		return err
	}
	var segID string
	for _, seg := range segments {
		if seg.Name == segmentName {
			segID = seg.ID
			break
		}
	}
	if segID == "" {
		seg, err := store.CreateSegment(segmentName, "")
		if err != nil {
			return err
		}
		segID = seg.ID
	}

	return store.AddContactToSegment(e.ContactID, segID)
}

// findOrCreateSegment looks up a segment by name, creating it if it doesn't exist.
func (fe *FlowExecutor) findOrCreateSegment(store *Store, name string) (string, error) {
	seg, err := store.GetSegmentByName(name)
	if err == nil {
		return seg.ID, nil
	}
	newSeg, err := store.CreateSegment(name, "")
	if err != nil {
		return "", err
	}
	return newSeg.ID, nil
}

// triggerCascade fires segment_added triggers after adding a contact to a segment.
// currentFlow is the flow whose step triggered this cascade; its name is
// threaded (with the enrollment's JourneyChain) so downstream cascade
// enrollments inherit and extend the chain for depth-limit cycle detection
// (issue #300).
func (fe *FlowExecutor) triggerCascade(store *Store, currentFlow *FlowRecord, e *FlowEnrollment, segmentName string) {
	if fe.trigger == nil {
		return
	}
	sourceChain := e.JourneyChain
	if sourceChain == "" {
		sourceChain = currentFlow.Name
	} else {
		sourceChain = sourceChain + "," + currentFlow.Name
	}
	fe.trigger.TriggerSegmentAdded(e.TenantID, e.ContactID, segmentName, sourceChain)
}

// executeSegmentOperation adds a contact to a named segment and optionally removes
// them from the trigger segment first. Pass a non-nil triggerSegmentID to enable removal.
func (fe *FlowExecutor) executeSegmentOperation(store *Store, currentFlow *FlowRecord, e *FlowEnrollment, segmentName string, triggerSegmentID *string) error {
	segID, err := fe.findOrCreateSegment(store, segmentName)
	if err != nil {
		return err
	}

	if err := store.AddContactToSegment(e.ContactID, segID); err != nil {
		return err
	}

	if triggerSegmentID != nil {
		err := store.RemoveContactFromSegment(e.ContactID, *triggerSegmentID)
		switch {
		case err == nil:
			name := ""
			if seg, err := store.GetSegmentByID(*triggerSegmentID); err == nil {
				name = seg.Name
			}
			fe.auditRemoval(currentFlow, e, name, *triggerSegmentID)
		case !errors.Is(err, ErrNotInSegment):
			log.Printf("[FlowExecutor] error removing contact from trigger segment %s: %v", *triggerSegmentID, err)
		}
	}

	fe.triggerCascade(store, currentFlow, e, segmentName)
	return nil
}

// executeSegmentMove adds contact to target segment, removes from trigger segment, and cascades.
func (fe *FlowExecutor) executeSegmentMove(store *Store, flow *FlowRecord, e *FlowEnrollment, segmentName string) error {
	return fe.executeSegmentOperation(store, flow, e, segmentName, flow.TriggerSegmentID)
}

// executeSegmentAdd adds contact to target segment (keeps trigger segment) and cascades.
func (fe *FlowExecutor) executeSegmentAdd(store *Store, flow *FlowRecord, e *FlowEnrollment, segmentName string) error {
	return fe.executeSegmentOperation(store, flow, e, segmentName, nil)
}

// executeSegmentRemove removes contact from the named segment. A contact that
// is not a member is a no-op, so defensive cleanup steps do not fail the flow
// (#521); a missing segment still fails.
func (fe *FlowExecutor) executeSegmentRemove(store *Store, flow *FlowRecord, e *FlowEnrollment, segmentName string) error {
	seg, err := store.GetSegmentByName(segmentName)
	if err != nil {
		return fmt.Errorf("segment %q not found: %w", segmentName, err)
	}
	err = store.RemoveContactFromSegment(e.ContactID, seg.ID)
	if errors.Is(err, ErrNotInSegment) {
		return nil
	}
	if err != nil {
		return err
	}
	fe.auditRemoval(flow, e, seg.Name, seg.ID)
	return nil
}

// auditRemoval records that a flow step removed the contact from a segment.
func (fe *FlowExecutor) auditRemoval(flow *FlowRecord, e *FlowEnrollment, segName, segID string) {
	if fe.auditLog == nil {
		return
	}
	if err := fe.auditLog.Record(audit.Entry{
		TenantID: e.TenantID,
		Actor:    "flow", ActorID: flow.ID,
		Action: audit.ActionFlowSegmentRemove, Target: segName, TargetID: segID,
		Result: audit.ResultSuccess,
		Detail: fmt.Sprintf("flow=%s contact=%s", flow.Name, e.ContactID),
	}); err != nil {
		log.Printf("[FlowExecutor] audit flow segment removal for enrollment %s: %v", e.ID, err)
	}
}

// executeSet handles set step variants: tag, remove-tag, property assign, increment, decrement.
//
// Guarded by flow_step_log (at-least-once, same semantics as executeSend): the
// mutation is skipped when a marker for (enrollment, step) already exists, so a
// re-tick after a crash or a downstream re-queue does not double-apply an
// increment/decrement delta (issue #258). Tag/property assignment are already
// idempotent, but the marker covers the whole step uniformly. A crash between
// the mutation and LogFlowStep leaves no row, so that narrow window can still
// re-apply — exactly-once is not claimed.
func (fe *FlowExecutor) executeSet(store *Store, e *FlowEnrollment, stepIndex int, expr string) error {
	if applied, err := store.HasFlowStep(e.ID, stepIndex); err != nil {
		return err
	} else if applied {
		log.Printf("[FlowExecutor] set already applied for enrollment %s step %d, skipping", e.ID, stepIndex)
		return nil
	}
	if err := fe.applySet(store, e, expr); err != nil {
		return err
	}
	// The mutation already landed; a missing marker means the guard cannot
	// suppress a re-apply on the next re-tick, so log loudly rather than fail.
	if err := store.LogFlowStep(e.ID, stepIndex); err != nil {
		log.Printf("[FlowExecutor] ERROR: LogFlowStep failed for enrollment %s step %d — double-apply possible on re-tick: %v",
			e.ID, stepIndex, err)
	}
	return nil
}

// applySet performs the actual set mutation for a parsed expression.
func (fe *FlowExecutor) applySet(store *Store, e *FlowEnrollment, expr string) error {
	if m := setTagRe.FindStringSubmatch(expr); m != nil {
		return store.SetContactProperty(e.ContactID, "tag:"+m[1], "1")
	}
	if m := setRemoveTagRe.FindStringSubmatch(expr); m != nil {
		return store.DeleteContactProperty(e.ContactID, "tag:"+m[1])
	}
	if m := setPropRe.FindStringSubmatch(expr); m != nil {
		return store.SetContactProperty(e.ContactID, m[1], m[2])
	}
	if m := setIncrRe.FindStringSubmatch(expr); m != nil {
		return fe.adjustProperty(store, e.ContactID, m[1], m[2], 1)
	}
	if m := setDecrRe.FindStringSubmatch(expr); m != nil {
		return fe.adjustProperty(store, e.ContactID, m[1], m[2], -1)
	}
	return fmt.Errorf("invalid set expression: %q", expr)
}

// adjustProperty atomically applies delta*sign to a numeric property. A
// non-numeric existing value is treated as 0 (preserved from the prior
// read-modify-write behavior; surprising but load-bearing for callers).
func (fe *FlowExecutor) adjustProperty(store *Store, contactID, key, amountStr string, sign int) error {
	amount, err := strconv.Atoi(amountStr)
	if err != nil {
		return fmt.Errorf("invalid numeric value: %q", amountStr)
	}
	_, err = store.AdjustContactProperty(contactID, key, sign*amount)
	return err
}

// executeNotify stores an internal notification for a team.
//
// Guarded by flow_step_log (at-least-once, same semantics as executeSend): the
// notification is skipped when a marker for (enrollment, step) already exists,
// so a re-tick does not create a duplicate notification row (issue #258). A
// crash between CreateNotification and LogFlowStep can still duplicate — exactly-
// once is not claimed.
func (fe *FlowExecutor) executeNotify(store *Store, e *FlowEnrollment, stepIndex int, team string) error {
	if applied, err := store.HasFlowStep(e.ID, stepIndex); err != nil {
		return err
	} else if applied {
		log.Printf("[FlowExecutor] notify already applied for enrollment %s step %d, skipping", e.ID, stepIndex)
		return nil
	}
	msg := fmt.Sprintf("Flow notification for contact %s", e.ContactID)
	if _, err := store.CreateNotification(e.ContactID, team, msg); err != nil {
		return err
	}
	// The notification already landed; a missing marker means the guard cannot
	// suppress a duplicate on the next re-tick, so log loudly rather than fail.
	if err := store.LogFlowStep(e.ID, stepIndex); err != nil {
		log.Printf("[FlowExecutor] ERROR: LogFlowStep failed for enrollment %s step %d — duplicate notify possible on re-tick: %v",
			e.ID, stepIndex, err)
	}
	return nil
}

// executeGoto stops the current enrollment and starts the contact in the target journey.
//
// Cycle detection and the depth cap compare on a stable slug key: the DB flow
// name, which is exactly what journey.{slug} references resolve against
// (GetFlowByName). The chain is built from currentFlow.Name (the FlowRecord's
// DB name), not the parsed YAML `flow:` label, so a mismatch between the two
// cannot let a cycle slip past (issue #271).
func (fe *FlowExecutor) executeGoto(store *Store, currentFlow *FlowRecord, e *FlowEnrollment, targetSlug string) error {
	// visited = every flow this enrollment has occupied so far, in order: the
	// inherited ancestor chain plus the current flow. The stored JourneyChain
	// holds only the ancestors (not the current flow), so the current flow's
	// slug is appended here. This same slice becomes the target enrollment's
	// journey chain (its ancestors = our ancestors + this flow).
	var visited []string
	if e.JourneyChain != "" {
		visited = strings.Split(e.JourneyChain, ",")
	}
	visited = append(visited, currentFlow.Name)

	// Re-entering any already-visited flow — including the current one — is a
	// cycle.
	for _, v := range visited {
		if v == targetSlug {
			return fmt.Errorf("goto cycle detected: %s already in chain [%s]", targetSlug, strings.Join(visited, ","))
		}
	}

	// Depth cap counts the DESTINATION flow (issue #271): visited already holds
	// every flow occupied so far, so entering the target makes it flow number
	// len(visited)+1 in the journey. Cap the total traversed flows at
	// maxGotoDepth. Protects against deep linear chains and diamond re-entries
	// across enrollments (where the per-enrollment cycle check above cannot see
	// prior history).
	if len(visited)+1 > maxGotoDepth {
		return fmt.Errorf("goto depth limit %d exceeded in chain [%s]", maxGotoDepth, strings.Join(visited, ","))
	}

	// Look up target flow by its stable slug (DB name).
	targetFlow, err := store.GetFlowByName(targetSlug)
	if err != nil {
		return fmt.Errorf("target journey %q not found: %w", targetSlug, err)
	}

	if targetFlow.Status != "active" {
		return fmt.Errorf("target journey %q is not active (status=%s)", targetSlug, targetFlow.Status)
	}

	// Complete the source enrollment and enroll the contact in the target flow
	// atomically (issue #266): both writes commit together or not at all, so a
	// failure never leaves the source completed with no target row. The call
	// also skips creating a duplicate enrollment when the contact is already
	// actively enrolled in the target (issue #265). The target inherits visited
	// as its ancestor chain.
	chain := strings.Join(visited, ",")
	if err := store.CompleteEnrollmentAndGoto(e.ID, targetFlow.ID, e.ContactID, chain); err != nil {
		return fmt.Errorf("goto transition to %q: %w", targetSlug, err)
	}

	return nil
}

// dispatchWebhook makes one HTTP attempt and decides what happens next:
// returns (advanced=true, deferred=false) if the step should be advanced
// (success or attempts exhausted), or (advanced=false, deferred=true) if
// the enrollment should re-enter the same step on a future tick (issue #172).
//
// Retries are persisted: one attempt per tick, exponential backoff stored in
// next_run_at. This keeps the executor's main goroutine responsive — a slow
// webhook endpoint can no longer stall every other tenant's enrollments for
// the duration of an in-loop time.Sleep + HTTP timeout chain.
func (fe *FlowExecutor) dispatchWebhook(store *Store, e *FlowEnrollment, stepIndex int, step FlowStep) (advanced, deferred bool) {
	success, _, attemptErr := fe.attemptWebhook(store, e, stepIndex, step)
	if success {
		if err := store.ResetWebhookAttempt(e.ID); err != nil {
			log.Printf("[FlowExecutor] webhook: reset attempt error for enrollment %s: %v", e.ID, err)
		}
		// Keep next_run_at set (due now) so the enrollment is never stranded
		// if a later step in this tick fails before completing the flow.
		now := time.Now().UTC()
		if err := fe.advanceFn(store, e.ID, stepIndex+1, &now); err != nil {
			// Advance did not persist: the webhook already fired, but the
			// loop must NOT continue against stale state or the next step's
			// side effect would run unpersisted (issue #248). Defer this
			// enrollment so the caller stops the tick; the contract
			// "dispatchWebhook always advances or defers" stays true.
			log.Printf("[FlowExecutor] webhook: advance error for enrollment %s: %v", e.ID, err)
			return false, true
		}
		// Reflect mutated state in the in-memory enrollment so the
		// inner step loop continues from the correct values.
		e.WebhookAttempt = 0
		return true, false
	}

	// Failure path. e.WebhookAttempt is the index of the attempt we just made
	// (so 0 on first failure). One more attempt will run iff
	// e.WebhookAttempt+1 < maxWebhookAttempts.
	if e.WebhookAttempt+1 < maxWebhookAttempts {
		baseDelay := fe.webhookRetryDelay
		if baseDelay == 0 {
			baseDelay = time.Second
		}
		// Shift may overflow for absurd baseDelay; clamp before doing it.
		shift := uint(e.WebhookAttempt)
		backoff := time.Duration(1<<shift) * baseDelay
		if backoff <= 0 || backoff > maxWebhookBackoff {
			backoff = maxWebhookBackoff
		}
		nextRunAt := time.Now().UTC().Add(backoff)
		if err := store.AdvanceEnrollment(e.ID, stepIndex, &nextRunAt); err != nil {
			log.Printf("[FlowExecutor] webhook: defer error for enrollment %s: %v", e.ID, err)
		}
		if err := store.IncrementWebhookAttempt(e.ID); err != nil {
			log.Printf("[FlowExecutor] webhook: increment error for enrollment %s: %v", e.ID, err)
		}
		return false, true
	}

	// Attempts exhausted. Final-failure semantics preserved from the
	// pre-#172 implementation: step still advances so downstream steps run.
	errMsg := "<nil>"
	if attemptErr != nil {
		errMsg = sanitizeErrForLog(attemptErr)
	}
	log.Printf("[FlowExecutor] webhook: attempts exhausted for enrollment %s step %d url=%s err=%s",
		e.ID, stepIndex, sanitizeURLForLog(step.Value), errMsg)
	if err := store.ResetWebhookAttempt(e.ID); err != nil {
		log.Printf("[FlowExecutor] webhook: reset attempt error for enrollment %s: %v", e.ID, err)
	}
	now := time.Now().UTC()
	if err := fe.advanceFn(store, e.ID, stepIndex+1, &now); err != nil {
		// Same as the success path: the final attempt's side effects already
		// ran, so a non-persisted advance must stop the tick rather than let
		// the loop run the next step unpersisted (issue #248).
		log.Printf("[FlowExecutor] webhook: advance error for enrollment %s: %v", e.ID, err)
		return false, true
	}
	e.WebhookAttempt = 0
	return true, false
}

// attemptWebhook makes exactly one HTTP attempt. It logs the outcome to
// flow_webhook_log and returns success/statusCode/err. No sleeping, no
// looping — backoff and retry are the dispatcher's concern.
func (fe *FlowExecutor) attemptWebhook(store *Store, e *FlowEnrollment, stepIndex int, step FlowStep) (success bool, statusCode int, attemptErr error) {
	urlHost := webhookHost(step.Value)
	attempt := e.WebhookAttempt

	// Defer the log write so every exit path records the attempt.
	logResult := func() {
		errMsg := ""
		if attemptErr != nil {
			errMsg = sanitizeErrForLog(attemptErr)
		}
		if logErr := store.InsertWebhookLog(e.ID, stepIndex, urlHost, statusCode, attempt, errMsg); logErr != nil {
			log.Printf("[FlowExecutor] webhook: log insert error: %v", logErr)
		}
	}

	if err := urlguard.Validate(step.Value); err != nil {
		attemptErr = fmt.Errorf("blocked url: %w", err)
		logResult()
		return false, 0, attemptErr
	}

	contact, err := store.GetContactByID(e.ContactID)
	if err != nil {
		attemptErr = fmt.Errorf("load contact: %w", err)
		logResult()
		return false, 0, attemptErr
	}

	resolvedBody := make(map[string]string)
	for k, v := range step.WebhookBody {
		resolvedBody[k] = fe.resolveTemplate(store, e.ContactID, contact, v)
	}
	bodyJSON, err := json.Marshal(resolvedBody)
	if err != nil {
		attemptErr = fmt.Errorf("marshal body: %w", err)
		logResult()
		return false, 0, attemptErr
	}

	client := fe.httpClient
	if client == nil {
		client = urlguard.NewSafeHTTPClient(defaultWebhookHTTPTimout)
	}

	req, err := http.NewRequest(step.WebhookMethod, step.Value, bytes.NewReader(bodyJSON))
	if err != nil {
		attemptErr = fmt.Errorf("create request: %w", err)
		logResult()
		return false, 0, attemptErr
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		attemptErr = err
		logResult()
		return false, 0, attemptErr
	}
	resp.Body.Close()

	statusCode = resp.StatusCode
	if statusCode >= 200 && statusCode < 300 {
		logResult()
		return true, statusCode, nil
	}
	attemptErr = fmt.Errorf("HTTP %d", statusCode)
	logResult()
	return false, statusCode, attemptErr
}

// webhookHost extracts the bare host from a URL for logging — no scheme,
// no userinfo, no path, no query. Returns "<unparseable>" when invalid.
func webhookHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<unparseable>"
	}
	return u.Hostname()
}

// sanitizeURLForLog returns scheme://host only, stripping userinfo, path, and query to avoid leaking secrets.
func sanitizeURLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<unparseable>"
	}
	return u.Scheme + "://" + u.Host
}

// sanitizeErrForLog returns an error string safe for the flow_webhook_log
// `error` column: *url.Error.Error() embeds the full URL (path, query,
// userinfo) — strip that down to the inner Op + underlying error so secrets
// don't leak into the persisted audit trail.
func sanitizeErrForLog(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		inner := "<nil>"
		if urlErr.Err != nil {
			inner = urlErr.Err.Error()
		}
		return urlErr.Op + ": " + inner
	}
	return err.Error()
}

var templateVarRe = regexp.MustCompile(`\{\{(.*?)\}\}`)

// resolveTemplate replaces {{user.email}}, {{user.name}}, {{user.attr(key)}},
// and {{user.property(key)}} / {{user.{key}}} patterns.
func (fe *FlowExecutor) resolveTemplate(store *Store, contactID string, contact *Contact, tmpl string) string {
	return templateVarRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		expr := strings.TrimSpace(match[2 : len(match)-2]) // strip {{ }}
		switch expr {
		case "user.email":
			return contact.Email
		case "user.name":
			return contact.Name
		default:
			// user.attr(key) format — read-only contact attribute. Handled
			// before the user.property and user.<key> branches so it never
			// falls through to a property lookup. A missing key renders empty.
			if strings.HasPrefix(expr, "user.attr(") && strings.HasSuffix(expr, ")") {
				key := expr[len("user.attr(") : len(expr)-1]
				return contact.Attributes[key]
			}
			// user.property(key) format
			if strings.HasPrefix(expr, "user.property(") && strings.HasSuffix(expr, ")") {
				key := expr[len("user.property(") : len(expr)-1]
				val, err := store.GetContactProperty(contactID, key)
				if err != nil {
					return ""
				}
				return val
			}
			// user.{key} format — shorthand for property lookup
			if strings.HasPrefix(expr, "user.") {
				key := expr[len("user."):]
				val, err := store.GetContactProperty(contactID, key)
				if err != nil {
					return ""
				}
				return val
			}
			return match // unknown pattern, leave as-is
		}
	})
}

// evaluateCondition evaluates a condition expression against a contact's data.
func (fe *FlowExecutor) evaluateCondition(store *Store, e *FlowEnrollment, condition string) (bool, error) {
	ctx := ConditionContext{
		GetProperty: func(key string) (string, error) {
			return store.GetContactProperty(e.ContactID, key)
		},
		// Loads the contact only for user.attr(...) conditions. A deleted
		// contact reads every key as empty; any other error fails the step.
		GetAttribute: func(key string) (string, error) {
			contact, err := store.GetContactByID(e.ContactID)
			if errors.Is(err, sql.ErrNoRows) {
				return "", nil
			}
			if err != nil {
				return "", fmt.Errorf("load contact: %w", err)
			}
			return contact.Attributes[key], nil
		},
		InSegment: func(slug string) (bool, error) {
			return store.IsContactInSegment(e.ContactID, slug)
		},
		HasEvent: func(eventType, emailSlug string) (bool, error) {
			events, err := store.QueryEvents(e.ContactID, eventType, emailSlug)
			if err != nil {
				return false, err
			}
			return len(events) > 0, nil
		},
	}
	return EvaluateCondition(condition, ctx)
}
