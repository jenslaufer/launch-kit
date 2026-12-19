package main

import (
	"errors"
	"fmt"
	"strings"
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
