package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jenslaufer/launch-kit/iam"
)

// startupConfig captures security-sensitive env values we audit at boot.
type startupConfig struct {
	CORSOrigins       string
	AdminPassword     string
	SigningKey        string
	SMTPEncryptionKey string
	KeyEncryptionKey  string
	DevMode           bool
}

// insecureAdminPasswords lists the passwords that ship in example envs and
// documentation across launch-kit. Booting with any of them would leave a
// platform-admin account behind a publicly-known credential.
var insecureAdminPasswords = []string{
	"changeme",
	"change-me-immediately",
	"admin",
	"password",
	"12345",
	"pass",
	"demo-admin-password",
}

// validateStartupConfig refuses obviously-unsafe combinations. DEV_MODE=1
// (or any non-empty value) is the explicit override for local development and
// the integration test stack — production deploys must never set it.
func validateStartupConfig(cfg startupConfig) error {
	if cfg.CORSOrigins == "*" && !cfg.DevMode {
		return errors.New("CORS_ORIGINS=* would emit Access-Control-Allow-Origin:* on credentialed endpoints. Set CORS_ORIGINS to a comma-separated allow-list of origins, or set DEV_MODE=1 to override for local development.")
	}
	if isInsecureAdminPassword(cfg.AdminPassword) && !cfg.DevMode {
		return fmt.Errorf("ADMIN_PASSWORD=%q is a well-known default shipped in example envs. Set ADMIN_PASSWORD to a generated value (e.g. `openssl rand -base64 24`), or set DEV_MODE=1 to override for local development.", cfg.AdminPassword)
	}
	if cfg.SigningKey == "" && !cfg.DevMode {
		return errors.New("SIGNING_KEY is required to enable click-tracking and Google-login state signature verification. Set SIGNING_KEY to a 32-byte hex value (e.g. `openssl rand -hex 32`), or set DEV_MODE=1 to override for local development.")
	}
	if cfg.SMTPEncryptionKey == "" && !cfg.DevMode {
		return errors.New("SMTP_ENCRYPTION_KEY is required: without it tenant SMTP passwords are stored in plaintext and migration exports carry unsealed secrets. Set SMTP_ENCRYPTION_KEY to a 32-byte hex value (e.g. `openssl rand -hex 32`) and keep it safe — losing it makes stored SMTP passwords unreadable. Or set DEV_MODE=1 to override for local development.")
	}
	if !cfg.DevMode && len(cfg.KeyEncryptionKey) < 32 {
		return errors.New("KEY_ENCRYPTION_KEY is required and must be at least 32 characters: it encrypts the RSA signing keys at rest, so a database or backup copy alone cannot forge tokens. Set it to `openssl rand -hex 32` and keep it apart from the database backups — losing it makes every signing key unreadable. Or set DEV_MODE=1 to override for local development.")
	}
	return nil
}

// sharedKeyWarning names the key variables that hold the same value, or
// returns "" when all set keys differ. A shared value means one leak opens
// every purpose, and rotating one key rotates the others. It never includes
// the values themselves.
func sharedKeyWarning(cfg startupConfig) string {
	keys := []struct{ name, value string }{
		{"SIGNING_KEY", cfg.SigningKey},
		{"SMTP_ENCRYPTION_KEY", cfg.SMTPEncryptionKey},
		{"KEY_ENCRYPTION_KEY", cfg.KeyEncryptionKey},
	}
	var shared []string
	for i, k := range keys {
		for j, other := range keys {
			if i != j && k.value != "" && k.value == other.value {
				shared = append(shared, k.name)
				break
			}
		}
	}
	if len(shared) == 0 {
		return ""
	}
	return "WARNING: " + strings.Join(shared, ", ") + " share a value. Give each its own `openssl rand -hex 32`; see docs/deployment.md (Rotating SMTP_ENCRYPTION_KEY)."
}

// shortAdminPasswordWarning warns about an ADMIN_PASSWORD under the minimum for
// admins, or returns "". The start goes on: the seed only sets the password of
// a new account, and existing instances must keep booting.
func shortAdminPasswordWarning(password string) string {
	if password == "" || len(password) >= iam.MinAdminPassword {
		return ""
	}
	return fmt.Sprintf("WARNING: ADMIN_PASSWORD is shorter than %d characters, the minimum for admins. Use `openssl rand -base64 24`.", iam.MinAdminPassword)
}

func isInsecureAdminPassword(password string) bool {
	if password == "" {
		return false
	}
	lower := strings.ToLower(password)
	for _, bad := range insecureAdminPasswords {
		if lower == bad {
			return true
		}
	}
	return false
}
