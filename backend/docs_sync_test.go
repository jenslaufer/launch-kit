package main

// docs_sync_test.go asserts that repo docs, examples, and root docker-compose
// stay in sync with the code shipped in this package. These are lightweight
// text checks — they cannot catch every regression, but they trip on the
// specific drifts fixed in GH-305 so a future accidental revert breaks tests.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readRepoFile reads a file relative to the repo root. Backend tests run with
// cwd = backend/, so all repo-root paths are prefixed with "../".
func readRepoFile(t *testing.T, relPath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", relPath))
	if err != nil {
		t.Fatalf("read %s: %v", relPath, err)
	}
	return string(data)
}

func TestRootComposeForwardsCriticalEnvVars(t *testing.T) {
	compose := readRepoFile(t, "docker-compose.yml")
	// Every var forwarded by deploy/docker-compose.prod.yml must also be
	// forwarded by the root compose — otherwise `cp .env.example .env &&
	// docker compose up` silently drops SMTP, S3, Google-OAuth, and tenant
	// import configuration.
	required := []string{
		"SMTP_HOST",
		"SMTP_PORT",
		"SMTP_USER",
		"SMTP_PASSWORD",
		"SMTP_FROM",
		"SMTP_FROM_NAME",
		"SMTP_RATE_MS",
		"SMTP_ENCRYPTION_KEY",
		"KEY_ENCRYPTION_KEY",
		"TENANT_CONFIG",
		"GOOGLE_OAUTH_CLIENT_ID",
		"GOOGLE_OAUTH_CLIENT_SECRET",
		"S3_BUCKET",
		"S3_REGION",
		"S3_ENDPOINT",
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
		"SSO_SESSION_TTL",
	}
	for _, key := range required {
		if !strings.Contains(compose, key+":") {
			t.Errorf("docker-compose.yml missing env forwarding for %q", key)
		}
	}
}

func TestEnvExampleListsAllDocumentedVars(t *testing.T) {
	env := readRepoFile(t, ".env.example")
	// .env.example is the canonical variable list the quickstart tells users
	// to copy. Every var the code reads or that the compose forwards must
	// appear here (commented or set) so users know it exists.
	required := []string{
		"SMTP_ENCRYPTION_KEY",
		"KEY_ENCRYPTION_KEY",
		"MAILER_MODE",
		"S3_BUCKET",
		"S3_REGION",
		"S3_ENDPOINT",
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
		"RATE_LIMIT_LOGIN",
		"RATE_LIMIT_REGISTER",
		"RATE_LIMIT_FORGOT_PASSWORD",
		"RATE_LIMIT_TOKEN",
		"DEV_MODE",
		"SSO_SESSION_TTL",
	}
	for _, key := range required {
		if !strings.Contains(env, key) {
			t.Errorf(".env.example missing %q", key)
		}
	}
}

func TestDeployEnvExampleDoesNotDocumentSlashMinuteRateLimitFormat(t *testing.T) {
	env := readRepoFile(t, "deploy/.env.example")
	// RATE_LIMIT_* is a plain per-minute number (backend/main.go rateEnvOr) —
	// the "5/1m" format is fiction, and the service refuses to start on it.
	if strings.Contains(env, "5/1m") {
		t.Error(`deploy/.env.example still documents the fake "5/1m" rate-limit format`)
	}
}

func TestDeploymentDocsDoNotUseChangemeInCurlExample(t *testing.T) {
	doc := readRepoFile(t, "docs/deployment.md")
	// The startup guard rejects "changeme" as ADMIN_PASSWORD unless
	// DEV_MODE=1, so any doc example that copies "password":"changeme"
	// will fail against a compliant deployment. Use a placeholder instead.
	if strings.Contains(doc, `"password":"changeme"`) {
		t.Error(`docs/deployment.md still shows "password":"changeme" in the login curl example`)
	}
}

func TestDevelopmentDocsDoNotSuggestChangemeAdminPassword(t *testing.T) {
	doc := readRepoFile(t, "docs/development.md")
	// The Developer Guide's local-run snippet must not paste ADMIN_PASSWORD
	// =changeme, which the startup guard now rejects.
	if strings.Contains(doc, "ADMIN_PASSWORD=changeme") {
		t.Error("docs/development.md still shows ADMIN_PASSWORD=changeme (rejected by startup guard)")
	}
}

func TestDevelopmentDocsMentionCurrentPackages(t *testing.T) {
	doc := readRepoFile(t, "docs/development.md")
	// Packages that shipped after the guide was written and are part of the
	// backend's top-level layout today. Missing them makes the project-
	// structure section actively misleading for new contributors.
	required := []string{
		"csrf/",
		"urlguard/",
		"pathutil/",
		"audit/",
	}
	for _, pkg := range required {
		if !strings.Contains(doc, pkg) {
			t.Errorf("docs/development.md project structure missing %q", pkg)
		}
	}
}

func TestDevelopmentDocsSchemaCoversNewTables(t *testing.T) {
	doc := readRepoFile(t, "docs/development.md")
	// The schema table in the Developer Guide should mention tables that
	// exist in the current migration set. This isn't exhaustive — it lists
	// the ones the ticket calls out as missing.
	required := []string{
		"mails",
		"flows",
		"flow_enrollments",
		"attachments",
		"audit_logs",
	}
	for _, tbl := range required {
		if !strings.Contains(doc, tbl) {
			t.Errorf("docs/development.md schema table missing %q", tbl)
		}
	}
}

func TestDevelopmentDocsUseStableMigrationAnchor(t *testing.T) {
	doc := readRepoFile(t, "docs/development.md")
	// Hard-coded line ranges like main.go:261-406 rot on every touch of
	// main.go. Replace with a stable anchor (function name).
	if strings.Contains(doc, "main.go:261-406") {
		t.Error("docs/development.md still uses volatile line-range pointer main.go:261-406")
	}
}

func TestFrontendReadmeDoesNotDocumentUnusedViteApiUrl(t *testing.T) {
	doc := readRepoFile(t, "frontend/README.md")
	// VITE_API_URL is not read by frontend/src/api/client.js — documenting
	// it as configurable misleads operators into thinking they can point
	// the SPA at a different backend by setting it.
	if strings.Contains(doc, "VITE_API_URL") {
		t.Error("frontend/README.md still documents unused VITE_API_URL env var")
	}
}

func TestFrontendReadmeListsCurrentViews(t *testing.T) {
	doc := readRepoFile(t, "frontend/README.md")
	views, err := filepath.Glob("../frontend/src/views/*.vue")
	if err != nil || len(views) == 0 {
		t.Fatalf("no views found: %v", err)
	}
	for _, v := range views {
		if !strings.Contains(doc, filepath.Base(v)) {
			t.Errorf("frontend/README.md view list missing %q", filepath.Base(v))
		}
	}
}

func TestDeployReadmeDropsRootComposeUnusableNote(t *testing.T) {
	doc := readRepoFile(t, "deploy/README.md")
	// Once the root compose is fixed (step 3), the "unusable as-is" caveat
	// in deploy/README.md is no longer true and must go.
	if strings.Contains(doc, "unusable as-is") {
		t.Error(`deploy/README.md still carries the stale "unusable as-is" caveat about the root compose`)
	}
}

// SSO_SESSION_TTL (#352) is read by main.go; the prod compose must forward it
// and the settings table and API docs must name it.
func TestSSOSessionTTLDocumented(t *testing.T) {
	if !strings.Contains(readRepoFile(t, "deploy/docker-compose.prod.yml"), "SSO_SESSION_TTL:") {
		t.Error("deploy/docker-compose.prod.yml missing env forwarding for SSO_SESSION_TTL")
	}
	if !strings.Contains(readRepoFile(t, "docs/deployment.md"), "| `SSO_SESSION_TTL` |") {
		t.Error("docs/deployment.md settings table missing SSO_SESSION_TTL")
	}
	api := readRepoFile(t, "docs/api.md")
	for _, term := range []string{"SSO_SESSION_TTL", "lk_session", "prompt=none", "max_age", "auth_time", "login_required"} {
		if !strings.Contains(api, term) {
			t.Errorf("docs/api.md does not document %q", term)
		}
	}
}

// SMTP_ENCRYPTION_KEY is required outside DEV_MODE (#433): the deploy env
// template must list it uncommented and the deployment guide must say that
// losing it makes stored SMTP passwords unreadable.
func TestSMTPEncryptionKeyDocumentedAsRequired(t *testing.T) {
	env := readRepoFile(t, "deploy/.env.example")
	if !strings.Contains("\n"+env, "\nSMTP_ENCRYPTION_KEY=") {
		t.Error("deploy/.env.example must list SMTP_ENCRYPTION_KEY uncommented")
	}
	doc := readRepoFile(t, "docs/deployment.md")
	for _, term := range []string{"| `SMTP_ENCRYPTION_KEY` |", "openssl rand -hex 32", "unreadable"} {
		if !strings.Contains(doc, term) {
			t.Errorf("docs/deployment.md does not document %q", term)
		}
	}
}

// KEY_ENCRYPTION_KEY is required outside DEV_MODE (#435): the deploy env
// template must list it uncommented and the deployment guide must say that
// losing it makes the signing keys unreadable.
func TestKeyEncryptionKeyDocumentedAsRequired(t *testing.T) {
	env := readRepoFile(t, "deploy/.env.example")
	if !strings.Contains("\n"+env, "\nKEY_ENCRYPTION_KEY=") {
		t.Error("deploy/.env.example must list KEY_ENCRYPTION_KEY uncommented")
	}
	doc := readRepoFile(t, "docs/deployment.md")
	for _, term := range []string{"| `KEY_ENCRYPTION_KEY` |", "### KEY_ENCRYPTION_KEY", "unreadable"} {
		if !strings.Contains(doc, term) {
			t.Errorf("docs/deployment.md does not document %q", term)
		}
	}
}

// The setup docs pin LAUNCH_KIT_VERSION to a release tag such as v1.1.0, so the
// image workflow must publish the tag with its "v". It must also bake the
// commit in: /platform/health reports it and the docs compare it to the pin.
func TestBuildImagesPublishesDocumentedReleaseTags(t *testing.T) {
	wf := readRepoFile(t, ".github/workflows/build-images.yml")
	for _, want := range []string{"type=semver,pattern=v{{version}}", "type=semver,pattern=v{{major}}.{{minor}}", "COMMIT="} {
		if !strings.Contains(wf, want) {
			t.Errorf("build-images.yml missing %q", want)
		}
	}
	if strings.Contains(wf, "pattern={{version}}") {
		t.Error("build-images.yml publishes release tags without the v the docs pin")
	}
}
