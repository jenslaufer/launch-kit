package tenant

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := GenerateEncryptionKey()
	plaintext := "my-smtp-password-123"

	encrypted, err := Encrypt(plaintext, key)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	decrypted, err := Decrypt(encrypted, key)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}

	if decrypted != plaintext {
		t.Errorf("round-trip failed: got %q, want %q", decrypted, plaintext)
	}
}

func TestEncryptedNotPlaintext(t *testing.T) {
	key := GenerateEncryptionKey()
	plaintext := "super-secret-password"

	encrypted, err := Encrypt(plaintext, key)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	if encrypted == plaintext {
		t.Error("encrypted value should differ from plaintext")
	}
	if strings.Contains(encrypted, plaintext) {
		t.Error("encrypted value should not contain plaintext")
	}
}

func TestDecryptWithWrongKey(t *testing.T) {
	key1 := GenerateEncryptionKey()
	key2 := GenerateEncryptionKey()

	encrypted, err := Encrypt("secret", key1)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	_, err = Decrypt(encrypted, key2)
	if err == nil {
		t.Error("Decrypt with wrong key should fail")
	}
}

func TestEncryptEmptyPassword(t *testing.T) {
	key := GenerateEncryptionKey()

	// Empty password should return empty without encryption
	encrypted, err := Encrypt("", key)
	if err != nil {
		t.Fatalf("Encrypt empty: %v", err)
	}
	if encrypted != "" {
		t.Errorf("empty password should stay empty, got %q", encrypted)
	}
}

func TestDecryptUnencryptedPassword(t *testing.T) {
	key := GenerateEncryptionKey()

	// A plaintext password (not base64-encoded ciphertext) should be
	// returned as-is for migration graceful handling.
	plain := "legacy-plaintext-pass"
	result, err := DecryptGraceful(plain, key)
	if err != nil {
		t.Fatalf("DecryptGraceful: %v", err)
	}
	if result != plain {
		t.Errorf("graceful decrypt of plaintext: got %q, want %q", result, plain)
	}
}

// --- Versioned ciphertext (requirement 5) ---

// TestEncryptSMTPPassword_VersionedRoundTrip pins that newly-encrypted values
// carry the version prefix and decrypt cleanly through the store helpers.
func TestEncryptSMTPPassword_VersionedRoundTrip(t *testing.T) {
	key := GenerateEncryptionKey()
	if err := SetEncryptionKey(key); err != nil {
		t.Fatalf("SetEncryptionKey: %v", err)
	}
	defer func() { encryptionKey = nil }()

	enc, err := EncryptSMTPPassword("hunter2")
	if err != nil {
		t.Fatalf("EncryptSMTPPassword: %v", err)
	}
	if !strings.HasPrefix(enc, smtpCryptoVersion) {
		t.Errorf("encrypted value %q missing version prefix %q", enc, smtpCryptoVersion)
	}
	dec, err := DecryptSMTPPassword(enc)
	if err != nil {
		t.Fatalf("DecryptSMTPPassword: %v", err)
	}
	if dec != "hunter2" {
		t.Errorf("round-trip got %q, want hunter2", dec)
	}
}

// TestDecryptGraceful_LegacyPlaintextPassthrough confirms genuine legacy
// plaintext (no prefix, undecryptable) is still read transparently.
func TestDecryptGraceful_LegacyPlaintextPassthrough(t *testing.T) {
	key := GenerateEncryptionKey()
	const legacy = "legacy-plaintext-pass"
	out, err := DecryptGraceful(legacy, key)
	if err != nil {
		t.Fatalf("DecryptGraceful(legacy): %v", err)
	}
	if out != legacy {
		t.Errorf("legacy passthrough got %q, want %q", out, legacy)
	}
}

// TestDecryptGraceful_VersionedCorruptErrors is the core security fix: a value
// that declares itself versioned but fails to decrypt MUST error, never be
// handed back verbatim as "plaintext".
func TestDecryptGraceful_VersionedCorruptErrors(t *testing.T) {
	key := GenerateEncryptionKey()
	corrupt := smtpCryptoVersion + base64.StdEncoding.EncodeToString([]byte("this is not a valid gcm blob"))
	out, err := DecryptGraceful(corrupt, key)
	if err == nil {
		t.Fatalf("versioned-but-corrupt value must error; got %q", out)
	}
	if out != "" {
		t.Errorf("on error the plaintext must be empty, got %q (no ciphertext leak)", out)
	}
}

// TestDecryptGraceful_VersionedWrongKeyErrors covers key rotation: a value
// encrypted under an old key must fail loudly, not silently pass through.
func TestDecryptGraceful_VersionedWrongKeyErrors(t *testing.T) {
	oldKey := GenerateEncryptionKey()
	ct, err := Encrypt("secret", oldKey)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	versioned := smtpCryptoVersion + ct

	newKey := GenerateEncryptionKey()
	if _, err := DecryptGraceful(versioned, newKey); err == nil {
		t.Error("versioned value under a rotated key must error, not pass through")
	}
}

func TestTLSEnforcementRejectsInsecurePort(t *testing.T) {
	cfg := SMTPConfig{
		Host:     "smtp.example.com",
		Port:     "25",
		User:     "user@example.com",
		Password: "pass",
		From:     "from@example.com",
	}
	if err := ValidateSMTPSecurity(cfg); err == nil {
		t.Error("port 25 should be rejected as insecure")
	}
}

func TestTLSEnforcementAcceptsSecurePorts(t *testing.T) {
	for _, port := range []string{"465", "587", "2525"} {
		cfg := SMTPConfig{
			Host:     "smtp.example.com",
			Port:     port,
			User:     "user@example.com",
			Password: "pass",
			From:     "from@example.com",
		}
		if err := ValidateSMTPSecurity(cfg); err != nil {
			t.Errorf("port %s should be accepted, got: %v", port, err)
		}
	}
}

func TestTLSEnforcementEmptyConfigOK(t *testing.T) {
	// Empty SMTP config (no host) should pass — tenant just has no SMTP.
	cfg := SMTPConfig{}
	if err := ValidateSMTPSecurity(cfg); err != nil {
		t.Errorf("empty config should be valid: %v", err)
	}
}
