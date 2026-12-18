package tenant_test

// tenant_delete_purge_test.go covers the S3 object purge on tenant deletion
// (GDPR Art. 17 / storage leak, #262): deleting a tenant must remove its
// attachment blobs under the key prefix tenants/<tenantID>/, while remaining
// robust when no S3 purger is configured and when the purge itself fails.

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// fakePurger records DeleteByPrefix calls and optionally returns an error. It
// satisfies the (unexported) objectPurger interface that Store.SetObjectPurger
// accepts — only the exported method name matters for implicit satisfaction.
type fakePurger struct {
	calls []string
	err   error
}

func (f *fakePurger) DeleteByPrefix(_ context.Context, prefix string) error {
	f.calls = append(f.calls, prefix)
	return f.err
}

// TestDelete_PurgesTenantS3Prefix asserts Delete calls the injected purger
// exactly once with the tenant's key prefix, and still removes the DB rows.
func TestDelete_PurgesTenantS3Prefix(t *testing.T) {
	db := newRoutingDB(t)
	store := tenant.NewStore(db)
	fp := &fakePurger{}
	store.SetObjectPurger(fp)

	tn, err := store.Create("purge-s3", "Purge S3")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	want := "tenants/" + tn.ID + "/"
	if len(fp.calls) != 1 {
		t.Fatalf("DeleteByPrefix called %d times, want exactly 1 (calls=%v)", len(fp.calls), fp.calls)
	}
	if fp.calls[0] != want {
		t.Errorf("DeleteByPrefix prefix = %q, want %q", fp.calls[0], want)
	}
	if _, err := store.GetByID(tn.ID); err == nil {
		t.Error("tenant row survived Delete")
	}
}

// TestDelete_NoPurger_Succeeds proves a tenant with NO purger configured still
// deletes cleanly — no panic, DB rows gone.
func TestDelete_NoPurger_Succeeds(t *testing.T) {
	db := newRoutingDB(t)
	store := tenant.NewStore(db) // no SetObjectPurger

	tn, err := store.Create("no-purger", "No Purger")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete without purger must succeed: %v", err)
	}
	if _, err := store.GetByID(tn.ID); err == nil {
		t.Error("tenant row survived Delete")
	}
}

// TestDelete_PurgerError_DBDeleteStillCompletes proves a purge failure is logged
// but never aborts the DB delete — otherwise a retried delete could never
// complete (the tenant row would already be gone) and blobs would orphan.
func TestDelete_PurgerError_DBDeleteStillCompletes(t *testing.T) {
	db := newRoutingDB(t)
	store := tenant.NewStore(db)
	fp := &fakePurger{err: errors.New("s3 unreachable")}
	store.SetObjectPurger(fp)

	tn, err := store.Create("purge-fails", "Purge Fails")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	// Seed a tenant-scoped attachment row to confirm the DB delete still runs.
	if _, err := db.Exec(
		`INSERT INTO attachments (id, tenant_id, s3_key, filename, created_at) VALUES ('att1', ?, 'k', 'f', '2020-01-01')`,
		tn.ID,
	); err != nil {
		t.Fatalf("seed attachment: %v", err)
	}

	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete must succeed despite purge error, got: %v", err)
	}

	if len(fp.calls) != 1 {
		t.Errorf("purge attempted %d times, want 1", len(fp.calls))
	}
	if _, err := store.GetByID(tn.ID); err == nil {
		t.Error("tenant row survived Delete after purge error")
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM attachments WHERE tenant_id = ?", tn.ID).Scan(&n); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	if n != 0 {
		t.Errorf("attachments still has %d rows for the deleted tenant — DB delete did not complete", n)
	}
}

// TestDelete_UnknownID_NoPurge: an id without a tenant row must not purge
// anything (a path-shaped id would otherwise wipe another tenant's files) and
// reports sql.ErrNoRows so the handler can answer 404.
func TestDelete_UnknownID_NoPurge(t *testing.T) {
	store := tenant.NewStore(newRoutingDB(t))
	fp := &fakePurger{}
	store.SetObjectPurger(fp)
	tn, err := store.Create("keep-files", "Keep Files")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{tn.ID + "/sub", "00000000-0000-4000-8000-00000000dead"} {
		if err := store.Delete(id); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("Delete(%q) = %v, want sql.ErrNoRows", id, err)
		}
	}
	if len(fp.calls) != 0 {
		t.Errorf("purger called for unknown ids: %v", fp.calls)
	}
}

// TestDelete_UndecryptableSMTPPassword: a tenant whose SMTP password no longer
// decrypts (lost or rotated key) must stay deletable.
func TestDelete_UndecryptableSMTPPassword(t *testing.T) {
	tenant.SetEncryptionKeyForTest(tenant.GenerateEncryptionKey())
	t.Cleanup(tenant.ClearEncryptionKeyForTest)
	db := newRoutingDB(t)
	store := tenant.NewStore(db)
	tn, err := store.Create("bad-key", "Bad Key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE tenants SET smtp_password = 'v1:not-a-valid-ciphertext' WHERE id = ?", tn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(tn.ID); err == nil {
		t.Fatal("precondition: corrupted SMTP password should fail to decrypt")
	}
	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var n int
	db.QueryRow("SELECT count(*) FROM tenants WHERE id = ?", tn.ID).Scan(&n)
	if n != 0 {
		t.Error("tenant row survived Delete")
	}
}
