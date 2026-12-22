package tenant_test

// lifecycle_fixes_test.go covers the tenant data-integrity fixes:
//   1. Delete purges EVERY tenant-scoped table (no drift).
//   2. ImportTenantConfig rolls back on failure (no partial tenant).
//   3. Export<->import role round-trip uses canonical iam roles.
//   4. UpdateSMTP keeps secrets when fields arrive empty.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
)

// ---------------------------------------------------------------------------
// 1. Delete covers every tenant_id-bearing table (drift guard)
// ---------------------------------------------------------------------------
//
// The authoritative drift guard now lives in package main
// (TestTenantScopedTables_CoverProductionSchema) because it builds the real
// production schema via migrate()+audit.NewLog(), which is not importable from
// this external test package. The row-level purge test below stays here.

// TestDelete_PurgesNewlyScopedTables seeds rows directly into the tables the
// original Delete omitted, then asserts Delete removes them.
func TestDelete_PurgesNewlyScopedTables(t *testing.T) {
	db := newRoutingDB(t)
	store := tenant.NewStore(db)

	tn, err := store.Create("purge-me", "Purge Me")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	// Seed one row into each previously-omitted tenant-scoped table.
	seed := []struct {
		table string
		stmt  string
		args  []interface{}
	}{
		{"mails", `INSERT INTO mails (id, tenant_id, slug, subject, html_body, created_at, updated_at) VALUES (?, ?, 'm', 's', 'b', '2020-01-01', '2020-01-01')`, []interface{}{"mail1", tn.ID}},
		{"attachments", `INSERT INTO attachments (id, tenant_id, s3_key, filename, created_at) VALUES (?, ?, 'k', 'f', '2020-01-01')`, []interface{}{"att1", tn.ID}},
		{"flows", `INSERT INTO flows (id, tenant_id, name, created_at, updated_at) VALUES (?, ?, 'flow', '2020-01-01', '2020-01-01')`, []interface{}{"flow1", tn.ID}},
		{"flow_enrollments", `INSERT INTO flow_enrollments (id, flow_id, contact_id, tenant_id, enrolled_at) VALUES (?, 'flow1', 'c1', ?, '2020-01-01')`, []interface{}{"enr1", tn.ID}},
		{"flow_webhook_log", `INSERT INTO flow_webhook_log (id, tenant_id, enrollment_id, step_index, url_host, attempt, at) VALUES (?, ?, 'enr1', 0, 'h', 0, '2020-01-01')`, []interface{}{"whl1", tn.ID}},
		{"contact_properties", `INSERT INTO contact_properties (contact_id, tenant_id, key, value) VALUES ('c1', ?, 'k', 'v')`, []interface{}{tn.ID}},
		{"tracking_events", `INSERT INTO tracking_events (id, tenant_id, contact_id, event_type, timestamp) VALUES (?, ?, 'c1', 'open', '2020-01-01')`, []interface{}{"trk1", tn.ID}},
		{"notifications", `INSERT INTO notifications (id, tenant_id, contact_id, team, created_at) VALUES (?, ?, 'c1', 'ops', '2020-01-01')`, []interface{}{"ntf1", tn.ID}},
		{"federated_identities", `INSERT INTO federated_identities (provider, provider_sub, user_id, tenant_id, created_at) VALUES ('google', ?, 'u1', ?, '2020-01-01')`, []interface{}{"sub-" + tn.ID, tn.ID}},
		{"audit_logs", `INSERT INTO audit_logs (id, tenant_id, timestamp, action, result) VALUES (?, ?, '2020-01-01', 'login_success', 'success')`, []interface{}{"aud1", tn.ID}},
	}
	for _, s := range seed {
		if _, err := db.Exec(s.stmt, s.args...); err != nil {
			t.Fatalf("seed %s: %v", s.table, err)
		}
	}

	if err := store.Delete(tn.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	for _, s := range seed {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM "+s.table+" WHERE tenant_id = ?", tn.ID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", s.table, err)
		}
		if n != 0 {
			t.Errorf("table %q still has %d rows for the deleted tenant", s.table, n)
		}
	}
}

// ---------------------------------------------------------------------------
// 2. ImportTenantConfig rolls back on mid-import failure
// ---------------------------------------------------------------------------

func TestImportTenantConfig_RollsBackOnFailure(t *testing.T) {
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	// This config creates a tenant + admin successfully, then fails on the
	// invalid campaign status — a mid-import failure.
	bad := tenant.ImportConfig{
		Slug: "rollback-me",
		Name: "Rollback Me",
		Admin: &tenant.AdminConfig{
			Email:    "admin@rollback.com",
			Password: "rollbackpass1",
		},
		Campaigns: []tenant.CampaignConfig{
			{Status: "not-a-real-status"},
		},
	}

	if _, err := tenant.ImportTenantConfig(tenantStore, iamStore, mktStore, bad); err == nil {
		t.Fatal("expected import to fail on invalid campaign status, got nil error")
	}

	// No partial tenant may remain.
	if _, err := tenantStore.GetBySlug("rollback-me"); err == nil {
		t.Fatal("partial tenant remained after failed import — rollback did not run")
	}

	// A retry with a valid config must genuinely succeed (not skip against junk).
	good := bad
	good.Campaigns = nil
	res, err := tenant.ImportTenantConfig(tenantStore, iamStore, mktStore, good)
	if err != nil {
		t.Fatalf("retry import: %v", err)
	}
	if res.Skipped {
		t.Error("retry was skipped — a broken tenant must not survive to short-circuit the retry")
	}
	iamScoped := iamStore.ForTenant(res.TenantID)
	if _, err := iamScoped.AuthenticateUser("admin@rollback.com", "rollbackpass1"); err != nil {
		t.Fatalf("admin cannot authenticate after successful retry: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 3. Export<->import role round-trip (canonical "user"/"admin" roles)
// ---------------------------------------------------------------------------

// TestImportTenantConfig_AcceptsCanonicalUserRole proves the tenant side accepts
// the iam canonical "user" role and writes it back as "user".
func TestImportTenantConfig_AcceptsCanonicalUserRole(t *testing.T) {
	db := newRoutingDB(t)
	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	mktStore := marketing.NewStore(db)

	cfg := tenant.ImportConfig{
		Slug: "canon-role",
		Name: "Canon Role",
		Users: []tenant.UserConfig{
			{Email: "normal@canon.com", Password: "normalpass1", Name: "Normal", Role: "user"},
		},
	}
	res, err := tenant.ImportTenantConfig(tenantStore, iamStore, mktStore, cfg)
	if err != nil {
		t.Fatalf("import with role=user must succeed: %v", err)
	}
	u, err := iamStore.ForTenant(res.TenantID).GetUserByEmail("normal@canon.com")
	if err != nil {
		t.Fatalf("user not created: %v", err)
	}
	if u.Role != "user" {
		t.Errorf("imported non-admin role = %q, want user", u.Role)
	}
}

// TestExportImport_NormalUserRoundTrip exports a tenant containing a normal user
// and re-imports it into a fresh slug; users and roles must match.
func TestExportImport_NormalUserRoundTrip(t *testing.T) {
	env := newExportEnv(t)
	platformTok := seedGlobalAdmin(t, env)

	// Source tenant: one admin, one normal (self-registered-style) user.
	src, err := env.tenantStore.Create("rt-source", "RT Source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	iamScoped := env.iamStore.ForTenant(src.ID)
	if err := iamScoped.SeedAdmin("admin@rt.com", "adminpass1-long", "Admin"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	if _, err := iamScoped.CreateUser("normal@rt.com", "userpass1", "Normal"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	// Export with the platform token — /admin/tenants is platform-admin only.
	resp := doExport(t, env, src.ID, platformTok)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("export status %d: %s", resp.StatusCode, raw)
	}
	var exported map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&exported); err != nil {
		t.Fatalf("decode export: %v", err)
	}

	// Re-target to a fresh slug and import.
	exported["slug"] = "rt-dest"
	b, _ := json.Marshal(exported)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/admin/tenants/import", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+platformTok)
	impResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("import request: %v", err)
	}
	defer impResp.Body.Close()
	if impResp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(impResp.Body)
		t.Fatalf("re-import of exported tenant failed (%d): %s", impResp.StatusCode, raw)
	}

	// Verify users and roles in the destination tenant match the source.
	dest, err := env.tenantStore.GetBySlug("rt-dest")
	if err != nil {
		t.Fatalf("dest tenant not created: %v", err)
	}
	destUsers, err := env.iamStore.ForTenant(dest.ID).ListUsers()
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	roles := map[string]string{}
	for _, u := range destUsers {
		roles[u.Email] = u.Role
	}
	if roles["admin@rt.com"] != "admin" {
		t.Errorf("admin@rt.com role = %q, want admin", roles["admin@rt.com"])
	}
	if roles["normal@rt.com"] != "user" {
		t.Errorf("normal@rt.com role = %q, want user (round-trip must preserve the canonical role)", roles["normal@rt.com"])
	}
}

// ---------------------------------------------------------------------------
// 4. UpdateSMTP keeps secrets when fields arrive empty (HTTP level)
// ---------------------------------------------------------------------------

func TestUpdateSMTP_KeepsPasswordAndTransactionalFromWhenOmitted(t *testing.T) {
	env := newExportEnv(t)

	tn, err := env.tenantStore.CreateWithSMTP("keep-smtp", "Keep SMTP", tenant.SMTPConfig{
		Host: "smtp.orig.com", Port: "587", User: "u@orig.com",
		Password:          "origsecret",
		From:              "from@orig.com", FromName: "Orig",
		TransactionalFrom: "tx@orig.com", TransactionalFromName: "Orig Auth",
		RateMS: 100,
	})
	if err != nil {
		t.Fatalf("CreateWithSMTP: %v", err)
	}
	token := seedGlobalAdmin(t, env)

	// Update host/port/from but OMIT password and transactional fields.
	resp := doPut(t, env, tn.ID, token, map[string]interface{}{
		"smtp": map[string]interface{}{
			"smtp_host": "smtp.new.com",
			"smtp_port": "465",
			"smtp_user": "u@new.com",
			"smtp_from": "from@new.com",
		},
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT status %d: %s", resp.StatusCode, raw)
	}

	// Password must be preserved (GET masks it, so read via the store).
	_, _, _, password, _, _, _, err := env.tenantStore.GetSMTPConfig(tn.ID)
	if err != nil {
		t.Fatalf("GetSMTPConfig: %v", err)
	}
	if password != "origsecret" {
		t.Errorf("password = %q, want origsecret (omitted password must not wipe the stored one)", password)
	}

	// Transactional override must be preserved; host replaced.
	got, err := env.tenantStore.GetByID(tn.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.SMTP.Host != "smtp.new.com" {
		t.Errorf("host = %q, want smtp.new.com", got.SMTP.Host)
	}
	if got.SMTP.TransactionalFrom != "tx@orig.com" {
		t.Errorf("transactional_from = %q, want tx@orig.com (omitted value must be kept)", got.SMTP.TransactionalFrom)
	}
	if got.SMTP.TransactionalFromName != "Orig Auth" {
		t.Errorf("transactional_from_name = %q, want 'Orig Auth'", got.SMTP.TransactionalFromName)
	}
}
