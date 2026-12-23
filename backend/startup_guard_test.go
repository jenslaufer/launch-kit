package main

import (
	"strings"
	"testing"
)

// testSMTPKey is a dummy 32-byte hex value; the guard only checks presence.
const testSMTPKey = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

const testKeyEncryptionKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func TestValidateStartupConfig_WildcardCORSWithoutDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{CORSOrigins: "*", DevMode: false})
	if err == nil {
		t.Fatal("expected error for CORS_ORIGINS=* without DEV_MODE")
	}
	if !strings.Contains(err.Error(), "CORS_ORIGINS=*") {
		t.Errorf("error should mention the offending value: %v", err)
	}
}

func TestValidateStartupConfig_WildcardCORSWithDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{CORSOrigins: "*", DevMode: true})
	if err != nil {
		t.Errorf("DEV_MODE=1 should permit wildcard CORS, got: %v", err)
	}
}

func TestValidateStartupConfig_AllowlistedCORS(t *testing.T) {
	err := validateStartupConfig(startupConfig{CORSOrigins: "https://app.example.com,https://admin.example.com", SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("explicit allow-list should pass, got: %v", err)
	}
}

func TestValidateStartupConfig_EmptyCORS(t *testing.T) {
	err := validateStartupConfig(startupConfig{CORSOrigins: "", SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("empty CORS_ORIGINS (deny-all) should pass, got: %v", err)
	}
}

func TestValidateStartupConfig_InsecureAdminPasswords(t *testing.T) {
	for _, pw := range []string{"changeme", "ChangeMe", "CHANGEME", "admin", "password", "12345", "change-me-immediately", "demo-admin-password", "Demo-Admin-Password"} {
		err := validateStartupConfig(startupConfig{AdminPassword: pw, DevMode: false})
		if err == nil {
			t.Errorf("expected error for ADMIN_PASSWORD=%q", pw)
			continue
		}
		if !strings.Contains(err.Error(), "ADMIN_PASSWORD") {
			t.Errorf("error should mention ADMIN_PASSWORD: %v", err)
		}
	}
}

func TestValidateStartupConfig_InsecureAdminPasswordWithDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{AdminPassword: "changeme", DevMode: true})
	if err != nil {
		t.Errorf("DEV_MODE=1 should permit default-style admin passwords, got: %v", err)
	}
}

func TestValidateStartupConfig_StrongAdminPassword(t *testing.T) {
	err := validateStartupConfig(startupConfig{AdminPassword: "k2j3lk4j-3kj4lk5j6-1234", SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("strong password should pass, got: %v", err)
	}
}

func TestValidateStartupConfig_NoAdminPassword(t *testing.T) {
	// Empty password = admin seeding disabled. Not an error — the operator
	// might be managing the admin account out-of-band.
	err := validateStartupConfig(startupConfig{AdminPassword: "", SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("empty ADMIN_PASSWORD should pass (admin seeding disabled), got: %v", err)
	}
}

func TestValidateStartupConfig_EmptySigningKeyWithoutDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "", DevMode: false})
	if err == nil {
		t.Fatal("expected error for empty SIGNING_KEY without DEV_MODE")
	}
	if !strings.Contains(err.Error(), "SIGNING_KEY") {
		t.Errorf("error should mention SIGNING_KEY: %v", err)
	}
}

func TestValidateStartupConfig_EmptySigningKeyWithDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "", DevMode: true})
	if err != nil {
		t.Errorf("DEV_MODE=1 should permit empty SIGNING_KEY, got: %v", err)
	}
}

func TestValidateStartupConfig_ValidSigningKey(t *testing.T) {
	// 32 bytes hex-encoded
	err := validateStartupConfig(startupConfig{SigningKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("valid SIGNING_KEY should pass, got: %v", err)
	}
}

func TestValidateStartupConfig_EmptySMTPEncryptionKeyWithoutDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "deadbeef", SMTPEncryptionKey: "", DevMode: false})
	if err == nil {
		t.Fatal("expected error for empty SMTP_ENCRYPTION_KEY without DEV_MODE")
	}
	if !strings.Contains(err.Error(), "SMTP_ENCRYPTION_KEY") {
		t.Errorf("error should name SMTP_ENCRYPTION_KEY: %v", err)
	}
	if !strings.Contains(err.Error(), "openssl rand -hex 32") {
		t.Errorf("error should say how to generate the key: %v", err)
	}
}

func TestValidateStartupConfig_EmptySMTPEncryptionKeyWithDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{SMTPEncryptionKey: "", DevMode: true})
	if err != nil {
		t.Errorf("DEV_MODE=1 should permit empty SMTP_ENCRYPTION_KEY, got: %v", err)
	}
}

func TestValidateStartupConfig_SMTPEncryptionKeySet(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: testKeyEncryptionKey})
	if err != nil {
		t.Errorf("set SMTP_ENCRYPTION_KEY should pass, got: %v", err)
	}
}

func TestIsInsecureAdminPassword_CaseInsensitive(t *testing.T) {
	for _, pw := range []string{"changeme", "ChangeMe", "CHANGEME", "  changeme  "} {
		// Case-insensitive but not whitespace-trimmed — operators who pad with
		// spaces are doing something deliberate and we don't second-guess it.
		got := isInsecureAdminPassword(strings.TrimSpace(pw))
		if !got {
			t.Errorf("isInsecureAdminPassword(%q) = false, want true", pw)
		}
	}
}

func TestValidateStartupConfig_EmptyKeyEncryptionKeyWithoutDevMode(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey})
	if err == nil || !strings.Contains(err.Error(), "KEY_ENCRYPTION_KEY") {
		t.Fatalf("got %v, want an error naming KEY_ENCRYPTION_KEY", err)
	}
}

func TestValidateStartupConfig_ShortKeyEncryptionKey(t *testing.T) {
	err := validateStartupConfig(startupConfig{SigningKey: "deadbeef", SMTPEncryptionKey: testSMTPKey, KeyEncryptionKey: "short"})
	if err == nil || !strings.Contains(err.Error(), "KEY_ENCRYPTION_KEY") {
		t.Fatalf("got %v, want an error naming KEY_ENCRYPTION_KEY", err)
	}
}

func TestValidateStartupConfig_EmptyKeyEncryptionKeyWithDevMode(t *testing.T) {
	if err := validateStartupConfig(startupConfig{DevMode: true}); err != nil {
		t.Fatalf("DEV_MODE must allow a missing KEY_ENCRYPTION_KEY, got %v", err)
	}
}

func TestSharedKeyWarnings(t *testing.T) {
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	cases := []struct {
		name string
		cfg  startupConfig
		want []string
	}{
		{"distinct", startupConfig{SigningKey: a, SMTPEncryptionKey: b, KeyEncryptionKey: c}, nil},
		{"signing equals smtp", startupConfig{SigningKey: a, SMTPEncryptionKey: a, KeyEncryptionKey: c},
			[]string{"SIGNING_KEY", "SMTP_ENCRYPTION_KEY"}},
		{"all equal", startupConfig{SigningKey: a, SMTPEncryptionKey: a, KeyEncryptionKey: a},
			[]string{"SIGNING_KEY", "SMTP_ENCRYPTION_KEY", "KEY_ENCRYPTION_KEY"}},
		{"empty keys are not shared", startupConfig{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sharedKeyWarning(tc.cfg)
			if tc.want == nil {
				if got != "" {
					t.Fatalf("want no warning, got %q", got)
				}
				return
			}
			for _, name := range tc.want {
				if !strings.Contains(got, name) {
					t.Fatalf("warning %q does not name %s", got, name)
				}
			}
			if strings.Contains(got, a) {
				t.Fatal("warning leaks the key value")
			}
		})
	}
}

// A short ADMIN_PASSWORD warns without naming the value; it does not stop the
// start, or an existing instance would no longer boot after an update (#36).
func TestShortAdminPasswordWarning(t *testing.T) {
	for pw, warns := range map[string]bool{"": false, "elf-zeichen": true, "zwoelf-zeich": false} {
		w := shortAdminPasswordWarning(pw)
		if (w != "") != warns {
			t.Errorf("%q: warning = %q, want warning = %v", pw, w, warns)
		}
		if pw != "" && strings.Contains(w, pw) {
			t.Errorf("warning prints the password: %q", w)
		}
	}
	if err := validateStartupConfig(startupConfig{AdminPassword: "elf-zeichen", DevMode: true}); err != nil {
		t.Errorf("start refused: %v", err)
	}
}
