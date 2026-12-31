package tenant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jenslaufer/launch-kit/tenantctx"
)

var validSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type SMTPConfig struct {
	Host     string `json:"smtp_host,omitempty"`
	Port     string `json:"smtp_port,omitempty"`
	User     string `json:"smtp_user,omitempty"`
	Password string `json:"smtp_password,omitempty"`
	From     string `json:"smtp_from,omitempty"`
	FromName string `json:"smtp_from_name,omitempty"`
	// TransactionalFrom is an optional override used by the auth pipeline
	// (password reset, activation). When empty, the IAM mailer falls back
	// to From — so single-identity tenants keep their existing behavior.
	TransactionalFrom     string `json:"smtp_transactional_from,omitempty"`
	TransactionalFromName string `json:"smtp_transactional_from_name,omitempty"`
	RateMS                int    `json:"smtp_rate_ms,omitempty"`
}

type Tenant struct {
	ID                  string     `json:"id"`
	Slug                string     `json:"slug"`
	Name                string     `json:"name"`
	RegistrationEnabled bool       `json:"registration_enabled"`
	SMTP                SMTPConfig `json:"smtp,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

// objectPurger deletes all blob-storage objects under a key prefix. Tenant
// deletion uses it to purge a tenant's attachment objects (prefix
// tenants/<tenantID>/). It is a narrow interface so tenant/ does not depend on
// the whole marketing S3 client; the concrete implementation binds the bucket.
type objectPurger interface {
	DeleteByPrefix(ctx context.Context, prefix string) error
}

// Store manages tenant CRUD operations.
type Store struct {
	db     *sql.DB
	purger objectPurger // optional; nil when no object storage is configured
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// SetObjectPurger injects the blob-storage purger used to remove a tenant's
// objects on deletion. Leaving it unset (the default) makes Delete skip the
// purge — deployments without S3 configured still delete tenants cleanly.
func (s *Store) SetObjectPurger(p objectPurger) {
	s.purger = p
}

func (s *Store) Create(slug, name string) (*Tenant, error) {
	return s.CreateWithSMTP(slug, name, SMTPConfig{})
}

func (s *Store) CreateWithSMTP(slug, name string, smtp SMTPConfig) (*Tenant, error) {
	if err := ValidateSlug(slug); err != nil {
		return nil, err
	}
	if err := ValidateSMTPSecurity(smtp); err != nil {
		return nil, err
	}
	encPass, err := EncryptSMTPPassword(smtp.Password)
	if err != nil {
		return nil, fmt.Errorf("encrypt smtp password: %w", err)
	}
	t := &Tenant{
		ID:        uuid.NewString(),
		Slug:      slug,
		Name:      name,
		SMTP:      smtp,
		CreatedAt: time.Now().UTC(),
	}
	_, err = s.db.Exec(
		`INSERT INTO tenants (id, slug, name, smtp_host, smtp_port, smtp_user, smtp_password, smtp_from, smtp_from_name, smtp_transactional_from, smtp_transactional_from_name, smtp_rate_ms, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Slug, t.Name, t.SMTP.Host, t.SMTP.Port, t.SMTP.User, encPass, t.SMTP.From, t.SMTP.FromName, t.SMTP.TransactionalFrom, t.SMTP.TransactionalFromName, t.SMTP.RateMS, t.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return t, nil
}

const tenantCols = `id, slug, name, registration_enabled, smtp_host, smtp_port, smtp_user, smtp_password, smtp_from, smtp_from_name, smtp_transactional_from, smtp_transactional_from_name, smtp_rate_ms, created_at`

func scanTenant(row interface{ Scan(...interface{}) error }) (*Tenant, error) {
	t := &Tenant{}
	err := row.Scan(&t.ID, &t.Slug, &t.Name, &t.RegistrationEnabled, &t.SMTP.Host, &t.SMTP.Port, &t.SMTP.User, &t.SMTP.Password, &t.SMTP.From, &t.SMTP.FromName, &t.SMTP.TransactionalFrom, &t.SMTP.TransactionalFromName, &t.SMTP.RateMS, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	decPass, err := DecryptSMTPPassword(t.SMTP.Password)
	if err != nil {
		return nil, fmt.Errorf("decrypt smtp password: %w", err)
	}
	t.SMTP.Password = decPass
	return t, nil
}

func (s *Store) UpdateName(id string, name string) error {
	result, err := s.db.Exec("UPDATE tenants SET name = ? WHERE id = ?", name, id)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("tenant not found")
	}
	return nil
}

func (s *Store) UpdateRegistrationEnabled(id string, enabled bool) error {
	_, err := s.db.Exec("UPDATE tenants SET registration_enabled = ? WHERE id = ?", enabled, id)
	return err
}

// IsRegistrationEnabled implements iam.RegistrationPolicy.
// An unknown tenant reports false, nil; any other query failure is returned so
// callers can tell a broken lookup from a disabled tenant.
func (s *Store) IsRegistrationEnabled(tenantID string) (bool, error) {
	var enabled bool
	err := s.db.QueryRow("SELECT registration_enabled FROM tenants WHERE id = ?", tenantID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled, nil
}

func (s *Store) GetBySlug(slug string) (*Tenant, error) {
	return scanTenant(s.db.QueryRow("SELECT "+tenantCols+" FROM tenants WHERE slug = ?", slug))
}

func (s *Store) GetByID(id string) (*Tenant, error) {
	return scanTenant(s.db.QueryRow("SELECT "+tenantCols+" FROM tenants WHERE id = ?", id))
}

func (s *Store) List() ([]Tenant, error) {
	rows, err := s.db.Query("SELECT " + tenantCols + " FROM tenants ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tenants []Tenant
	for rows.Next() {
		t, err := scanTenant(rows)
		if err != nil {
			return nil, err
		}
		tenants = append(tenants, *t)
	}
	return tenants, rows.Err()
}

// UpdateSMTP writes a tenant's SMTP settings. The full SMTPConfig is persisted
// as given — callers do PATCH-style merging (keep-on-omit) before calling, so by
// the time we get here every field already holds its final value. The one
// exception is the password: it is stored encrypted, so an empty Password keeps
// the stored encrypted secret (callers pass "" to leave it untouched) while a
// non-empty Password replaces it. This stops a partial update that omits the
// password from silently destroying the stored credential.
func (s *Store) UpdateSMTP(id string, smtp SMTPConfig) error {
	if err := ValidateSMTPSecurity(smtp); err != nil {
		return err
	}
	encPass, err := EncryptSMTPPassword(smtp.Password)
	if err != nil {
		return fmt.Errorf("encrypt smtp password: %w", err)
	}
	// CASE WHEN ?='' THEN <existing> ELSE ? END keeps the stored password when the
	// incoming one is empty, so callers can omit the secret to leave it intact.
	result, err := s.db.Exec(
		`UPDATE tenants SET
			smtp_host=?, smtp_port=?, smtp_user=?,
			smtp_password = CASE WHEN ?='' THEN smtp_password ELSE ? END,
			smtp_from=?, smtp_from_name=?,
			smtp_transactional_from=?,
			smtp_transactional_from_name=?,
			smtp_rate_ms=?
		 WHERE id=?`,
		smtp.Host, smtp.Port, smtp.User,
		encPass, encPass,
		smtp.From, smtp.FromName,
		smtp.TransactionalFrom,
		smtp.TransactionalFromName,
		smtp.RateMS, id,
	)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("tenant not found")
	}
	return nil
}

// TenantScopedTables lists every table carrying a tenant_id column. Delete purges
// each one so no tenant data is left behind. Remaining junction/child tables
// without a tenant_id (campaign_recipients, flow_send_log) are removed via
// ON DELETE CASCADE when their parent rows go.
//
// This is the single source of truth for the deletion scope. It MUST cover every
// tenant_id-bearing table produced by the production migration (backend/main.go
// migrate() plus audit.NewLog()); the drift guard in package main
// (TestTenantScopedTables_CoverProductionSchema) builds that real schema and
// fails if a tenant_id table is missing here. Order matters under
// foreign_keys=ON: junction tables (contact_segments, campaign_segments) precede
// their parents so their rows are gone first, and campaigns precede contacts so
// campaign_recipients (FK to contacts without cascade) are gone first.
// audit_logs, federated_identities, sessions, signup_tokens and signup_notices carry no cascading FK, so they can be
// purged in any order.
var TenantScopedTables = []string{
	"contact_segments", "campaign_segments", "lead_confirmations",
	"campaigns", "contacts", "segments",
	"auth_codes", "refresh_tokens", "keys", "api_keys", "clients", "users",
	"attachments", "mails",
	"flow_step_log", "flows", "flow_enrollments", "flow_webhook_log",
	"contact_properties", "tracking_events", "notifications",
	"federated_identities", "audit_logs", "sessions", "signup_tokens", "signup_notices",
}

func (s *Store) Delete(id string) error {
	// Order: purge S3 objects FIRST (best-effort), then delete DB rows. The DB
	// row is the source of truth for "tenant exists"; if we deleted it first and
	// the purge (or the process) then failed, the tenant row would be gone and a
	// retried Delete could never find the tenant to re-purge — orphaning blobs
	// forever. Purging first means a failure here is logged and swallowed, the DB
	// delete still runs, and a retry safely re-runs the (idempotent) purge.
	// Purge only for an existing tenant: a path-shaped id would otherwise reach
	// into another tenant's prefix. Existence only — GetByID would decrypt the
	// SMTP password, and a lost key must not block the delete.
	if err := s.db.QueryRow("SELECT 1 FROM tenants WHERE id = ?", id).Scan(new(int)); err != nil {
		return err
	}
	if s.purger != nil {
		prefix := "tenants/" + id + "/"
		if err := s.purger.DeleteByPrefix(context.Background(), prefix); err != nil {
			log.Printf("[tenant.Delete] S3 purge failed for tenant %s (prefix %q): %v — continuing with DB delete", id, prefix, err)
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, table := range TenantScopedTables {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE tenant_id = ?", id); err != nil {
			return err
		}
	}

	result, err := tx.Exec("DELETE FROM tenants WHERE id = ?", id)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("tenant not found: %w", sql.ErrNoRows)
	}
	return tx.Commit()
}

// GetTenantSlug returns the slug for a tenant. Implements marketing.TenantProvider.
func (s *Store) GetTenantSlug(tenantID string) (string, error) {
	t, err := s.GetByID(tenantID)
	if err != nil {
		return "", err
	}
	return t.Slug, nil
}

// GetSMTPConfig returns SMTP settings for a tenant. Implements marketing.TenantProvider.
func (s *Store) GetSMTPConfig(tenantID string) (host, port, user, password, from, fromName string, rateMS int, err error) {
	t, err := s.GetByID(tenantID)
	if err != nil {
		return "", "", "", "", "", "", 0, err
	}
	return t.SMTP.Host, t.SMTP.Port, t.SMTP.User, t.SMTP.Password, t.SMTP.From, t.SMTP.FromName, t.SMTP.RateMS, nil
}

// GetTransactionalFrom returns the per-tenant override used by the auth
// pipeline (password reset, activation). Empty strings mean "no override" —
// callers must fall back to GetSMTPConfig.From.
func (s *Store) GetTransactionalFrom(tenantID string) (from, fromName string, err error) {
	t, err := s.GetByID(tenantID)
	if err != nil {
		return "", "", err
	}
	return t.SMTP.TransactionalFrom, t.SMTP.TransactionalFromName, nil
}

// Middleware resolves the tenant from the path prefix (/t/{slug}/...). The
// matched prefix is stripped before the request reaches downstream handlers and
// the tenant ID/slug are injected into the request context. Returns 400 when the
// request carries no /t/{slug}/ prefix and 404 when the slug names no tenant.
func Middleware(store *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 1. Try path prefix: /t/{slug}/...
			if strings.HasPrefix(r.URL.Path, "/t/") {
				rest := strings.TrimPrefix(r.URL.Path, "/t/")
				if idx := strings.Index(rest, "/"); idx > 0 {
					slug := rest[:idx]
					if !validSlug.MatchString(slug) {
						http.Error(w, `{"error":"invalid_slug"}`, http.StatusBadRequest)
						return
					}
					t, err := store.GetBySlug(slug)
					if err != nil {
						http.Error(w, `{"error":"unknown_tenant","error_description":"tenant not found"}`, http.StatusNotFound)
						return
					}
					r2 := r.Clone(r.Context())
					r2.URL.Path = rest[idx:]
					r2.URL.RawPath = ""
					ctx := tenantctx.WithSlug(tenantctx.WithID(r2.Context(), t.ID), slug)
					next.ServeHTTP(w, r2.WithContext(ctx))
					return
				}
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"missing_tenant"}`)
		})
	}
}
