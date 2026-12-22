package tenant

import (
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const totpJSON = `{"secret":"JBSWY3DPEHPK3PXP","recovery_hashes":["aa"],"last_step":1}`

func bcryptHash(t *testing.T) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}

// A sealed value opens only in the field it was sealed for.
func TestSealedExport_OpensOnlyInItsField(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	hash := bcryptHash(t)
	values := map[sealField]string{sealSMTPPassword: "smtp-pass", sealPasswordHash: hash, sealSecretHash: hash, sealTwoFactor: totpJSON}
	for from, plain := range values {
		sealed, err := sealExportSecret(from, plain)
		if err != nil || !strings.HasPrefix(sealed, "sealed:v2:") {
			t.Fatalf("seal %s = %q, %v", from, sealed, err)
		}
		for to := range values {
			got, err := unsealExportSecret(to, sealed)
			if from == to && (err != nil || got != plain) {
				t.Errorf("%s: unseal = %q, %v", from, got, err)
			}
			if from != to && (err == nil || got != "") {
				t.Errorf("a sealed %s opened as %s", from, to)
			}
		}
		// Relabelled as the old format it does not open either.
		if _, err := unsealExportSecret(from, "sealed:v1:"+strings.TrimPrefix(sealed, "sealed:v2:")); err == nil {
			t.Errorf("%s: v2 value opened under the v1 prefix", from)
		}
	}
}

// The SMTP password opens only for the server it was exported with.
func TestSealedExport_SMTPPasswordIsBoundToItsServer(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	src := SMTPConfig{Host: "smtp.example.com", Port: "587", User: "mailer"}
	sealed, err := sealExportSecret(sealSMTPPassword, "smtp-pass", src.sealContext()...)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := unsealExportSecret(sealSMTPPassword, sealed, src.sealContext()...); err != nil || got != "smtp-pass" {
		t.Errorf("same server: %q, %v", got, err)
	}
	for _, c := range []SMTPConfig{
		{Host: "evil.example", Port: "587", User: "mailer"},
		{Host: "smtp.example.com", Port: "465", User: "mailer"},
		{Host: "smtp.example.com", Port: "587", User: "other"},
		{Host: "smtp.example.com587", User: "mailer"},
	} {
		if got, err := unsealExportSecret(sealSMTPPassword, sealed, c.sealContext()...); err == nil {
			t.Errorf("opened for %+v: %q", c, got)
		}
	}
}

// Exports made before v2 import, but only into a field their content fits.
func TestSealedExport_V1OpensOnlyWhenTheContentFits(t *testing.T) {
	key := GenerateEncryptionKey()
	withKey(t, key)
	hash := bcryptHash(t)
	for _, c := range []struct {
		field sealField
		plain string
		ok    bool
	}{
		{sealSMTPPassword, "smtp-pass", true},
		{sealSMTPPassword, `{"a":"json-like password"}`, true},
		{sealSMTPPassword, hash, false},
		{sealSMTPPassword, totpJSON, false},
		{sealPasswordHash, hash, true},
		{sealPasswordHash, "smtp-pass", false},
		{sealPasswordHash, totpJSON, false},
		{sealSecretHash, hash, true},
		{sealSecretHash, totpJSON, false},
		{sealTwoFactor, totpJSON, true},
		{sealTwoFactor, hash, false},
		{sealTwoFactor, "smtp-pass", false},
	} {
		enc, err := Encrypt(c.plain, key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := unsealExportSecret(c.field, "sealed:v1:"+enc)
		if c.ok && (err != nil || got != c.plain) {
			t.Errorf("%s: v1 value refused: %v", c.field, err)
		}
		if !c.ok && (err == nil || got != "") {
			t.Errorf("%s accepted a v1 value of another field", c.field)
		}
		if err != nil && strings.Contains(err.Error(), c.plain) {
			t.Errorf("%s: the error shows the plaintext", c.field)
		}
	}
}

// A format this version does not know is an error, never stored as the secret.
func TestSealedExport_UnknownVersionIsRefused(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	if got, err := unsealExportSecret(sealSMTPPassword, "sealed:v9:abc"); err == nil {
		t.Errorf("unknown version returned %q", got)
	}
}
