package tenant

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func newCoverageDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE tenants (
		id TEXT PRIMARY KEY, slug TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		registration_enabled INTEGER NOT NULL DEFAULT 0,
		smtp_host TEXT NOT NULL DEFAULT '', smtp_port TEXT NOT NULL DEFAULT '',
		smtp_user TEXT NOT NULL DEFAULT '', smtp_password TEXT NOT NULL DEFAULT '',
		smtp_from TEXT NOT NULL DEFAULT '', smtp_from_name TEXT NOT NULL DEFAULT '',
		smtp_transactional_from TEXT NOT NULL DEFAULT '', smtp_transactional_from_name TEXT NOT NULL DEFAULT '',
		smtp_rate_ms INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func newCoverageStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(newCoverageDB(t))
}

// --- List ---

func TestList(t *testing.T) {
	s := newCoverageStore(t)

	// Empty list
	tenants, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(tenants) != 0 {
		t.Errorf("expected 0 tenants, got %d", len(tenants))
	}

	// Create two tenants
	t1, err := s.Create("alpha", "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := s.Create("beta", "Beta")
	if err != nil {
		t.Fatal(err)
	}

	tenants, err = s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(tenants) != 2 {
		t.Fatalf("expected 2 tenants, got %d", len(tenants))
	}

	// List returns newest first
	if tenants[0].ID != t2.ID {
		t.Errorf("first tenant = %s, want %s (newest)", tenants[0].ID, t2.ID)
	}
	if tenants[1].ID != t1.ID {
		t.Errorf("second tenant = %s, want %s", tenants[1].ID, t1.ID)
	}
}

// --- GetTenantSlug ---

func TestGetTenantSlug(t *testing.T) {
	s := newCoverageStore(t)

	tn, err := s.Create("myslug", "My Tenant")
	if err != nil {
		t.Fatal(err)
	}

	slug, err := s.GetTenantSlug(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slug != "myslug" {
		t.Errorf("slug = %q, want %q", slug, "myslug")
	}
}

func TestGetTenantSlugNotFound(t *testing.T) {
	s := newCoverageStore(t)

	_, err := s.GetTenantSlug("nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent tenant")
	}
}

// --- GetSMTPConfig ---

func TestGetSMTPConfig(t *testing.T) {
	s := newCoverageStore(t)

	tn, err := s.CreateWithSMTP("smtp-test", "SMTP Test", SMTPConfig{
		Host: "smtp.example.com", Port: "587", User: "user@example.com",
		Password: "secret", From: "noreply@example.com", FromName: "App", RateMS: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	host, port, user, password, from, fromName, rateMS, err := s.GetSMTPConfig(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if host != "smtp.example.com" {
		t.Errorf("host = %q", host)
	}
	if port != "587" {
		t.Errorf("port = %q", port)
	}
	if user != "user@example.com" {
		t.Errorf("user = %q", user)
	}
	if password != "secret" {
		t.Errorf("password = %q", password)
	}
	if from != "noreply@example.com" {
		t.Errorf("from = %q", from)
	}
	if fromName != "App" {
		t.Errorf("fromName = %q", fromName)
	}
	if rateMS != 100 {
		t.Errorf("rateMS = %d, want 100", rateMS)
	}
}

func TestGetSMTPConfigNotFound(t *testing.T) {
	s := newCoverageStore(t)

	_, _, _, _, _, _, _, err := s.GetSMTPConfig("nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent tenant")
	}
}

// --- IsRegistrationEnabled ---

func TestIsRegistrationEnabled(t *testing.T) {
	s := newCoverageStore(t)

	tn, err := s.Create("reg-test", "Reg Test")
	if err != nil {
		t.Fatal(err)
	}

	// Default is false
	if ok, err := s.IsRegistrationEnabled(tn.ID); ok || err != nil {
		t.Errorf("default = %v, %v; want false, nil", ok, err)
	}

	// Enable
	if err := s.UpdateRegistrationEnabled(tn.ID, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.IsRegistrationEnabled(tn.ID); !ok || err != nil {
		t.Errorf("after enable = %v, %v; want true, nil", ok, err)
	}

	// Unknown tenant is disabled, not an error
	if ok, err := s.IsRegistrationEnabled("nonexistent"); ok || err != nil {
		t.Errorf("nonexistent = %v, %v; want false, nil", ok, err)
	}
}

// A failed lookup must surface as an error, not as "registration off" (#355).
func TestIsRegistrationEnabledDBError(t *testing.T) {
	db := newCoverageDB(t)
	s := NewStore(db)
	tn, err := s.Create("reg-err", "Reg Err")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	ok, err := s.IsRegistrationEnabled(tn.ID)
	if err == nil {
		t.Fatal("closed DB returned no error")
	}
	if ok {
		t.Error("closed DB reported registration enabled")
	}
}

// --- SetEncryptionKey ---

func TestSetEncryptionKeyValid(t *testing.T) {
	key := make([]byte, 32)
	if err := SetEncryptionKey(key); err != nil {
		t.Errorf("SetEncryptionKey(32 bytes) error = %v", err)
	}
	// Reset to nil for other tests
	encryptionKey = nil
}

func TestSetEncryptionKeyInvalidLength(t *testing.T) {
	if err := SetEncryptionKey([]byte("short")); err == nil {
		t.Error("expected error for non-32-byte key")
	}
}

// --- TransactionalFrom (Auth-pfad vs. Marketing-Pfad) ---
//
// Tenants can store TWO sender identities: smtp_from (marketing default,
// used by campaigns/flows) and smtp_transactional_from (auth/system mails:
// password reset, activation). When transactional_from is empty, the IAM
// pipeline falls back to smtp_from — backwards-compatible.

// TestStoreCreatePersistsTransactionalFrom pins that CreateWithSMTP writes
// the new column and reads it back through scanTenant.
func TestStoreCreatePersistsTransactionalFrom(t *testing.T) {
	s := newCoverageStore(t)

	tn, err := s.CreateWithSMTP("fab", "Fab", SMTPConfig{
		Host: "smtp.example.com", Port: "587",
		User: "u", Password: "p",
		From: "owner@fab.com", FromName: "Owner",
		TransactionalFrom: "noreply@fab.com", TransactionalFromName: "Fab",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetByID(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SMTP.TransactionalFrom != "noreply@fab.com" {
		t.Errorf("TransactionalFrom = %q, want noreply@fab.com", got.SMTP.TransactionalFrom)
	}
	if got.SMTP.TransactionalFromName != "Fab" {
		t.Errorf("TransactionalFromName = %q, want Fab", got.SMTP.TransactionalFromName)
	}
	// Sanity: marketing fields independently preserved.
	if got.SMTP.From != "owner@fab.com" {
		t.Errorf("From = %q, want owner@fab.com", got.SMTP.From)
	}
}

// TestUpdateSMTP_PersistsTransactionalFrom proves the UPDATE path writes both
// the legacy and the new columns in one go.
func TestUpdateSMTP_PersistsTransactionalFrom(t *testing.T) {
	s := newCoverageStore(t)
	tn, _ := s.Create("upd-tx", "Upd")

	err := s.UpdateSMTP(tn.ID, SMTPConfig{
		Host: "smtp.example.com", Port: "587", User: "u", Password: "p",
		From: "marketing@x.com", FromName: "Marketing",
		TransactionalFrom: "noreply@x.com", TransactionalFromName: "Auth",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetByID(tn.ID)
	if got.SMTP.TransactionalFrom != "noreply@x.com" {
		t.Errorf("TransactionalFrom after update = %q", got.SMTP.TransactionalFrom)
	}
	if got.SMTP.From != "marketing@x.com" {
		t.Errorf("From after update = %q", got.SMTP.From)
	}

	// Password keep-on-omit lives at the store level: a second update that omits
	// the password (empty) must preserve the stored secret. Non-secret fields are
	// a plain replace here — keep-on-omit merging is done by the HTTP handler
	// before calling UpdateSMTP, so callers pass the final value for every
	// non-secret field (here we re-send the transactional fields explicitly).
	if err := s.UpdateSMTP(tn.ID, SMTPConfig{
		Host: "smtp.example.com", Port: "587", User: "u",
		From: "marketing2@x.com", FromName: "Marketing2",
		TransactionalFrom: "noreply@x.com", TransactionalFromName: "Auth",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetByID(tn.ID)
	if got.SMTP.Password != "p" {
		t.Errorf("password after omitted-update = %q, want p (must be kept)", got.SMTP.Password)
	}
	if got.SMTP.TransactionalFrom != "noreply@x.com" {
		t.Errorf("transactional_from after update = %q, want noreply@x.com", got.SMTP.TransactionalFrom)
	}
	if got.SMTP.TransactionalFromName != "Auth" {
		t.Errorf("transactional_from_name after update = %q, want Auth", got.SMTP.TransactionalFromName)
	}
	// Non-secret field still replaced as given.
	if got.SMTP.From != "marketing2@x.com" {
		t.Errorf("From after second update = %q, want marketing2@x.com", got.SMTP.From)
	}
}

// TestGetTransactionalFrom_ReturnsValueWhenSet — the dedicated lookup for the
// auth pipeline returns the transactional values.
func TestGetTransactionalFrom_ReturnsValueWhenSet(t *testing.T) {
	s := newCoverageStore(t)
	tn, _ := s.CreateWithSMTP("tx1", "Tx", SMTPConfig{
		From: "marketing@x.com", FromName: "Marketing",
		TransactionalFrom: "noreply@x.com", TransactionalFromName: "Auth",
	})

	from, fromName, err := s.GetTransactionalFrom(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if from != "noreply@x.com" {
		t.Errorf("from = %q, want noreply@x.com", from)
	}
	if fromName != "Auth" {
		t.Errorf("fromName = %q, want Auth", fromName)
	}
}

// TestGetTransactionalFrom_ReturnsEmptyWhenUnset — empty signals "no override",
// caller falls back to GetSMTPConfig.
func TestGetTransactionalFrom_ReturnsEmptyWhenUnset(t *testing.T) {
	s := newCoverageStore(t)
	tn, _ := s.CreateWithSMTP("tx2", "Tx", SMTPConfig{
		From: "only-marketing@x.com", FromName: "Only Marketing",
	})

	from, fromName, err := s.GetTransactionalFrom(tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if from != "" || fromName != "" {
		t.Errorf("expected empty strings when transactional unset; got from=%q fromName=%q", from, fromName)
	}
}

// TestGetTransactionalFrom_NotFound — unknown tenant ID returns an error.
func TestGetTransactionalFrom_NotFound(t *testing.T) {
	s := newCoverageStore(t)
	if _, _, err := s.GetTransactionalFrom("does-not-exist"); err == nil {
		t.Error("expected error for nonexistent tenant")
	}
}
