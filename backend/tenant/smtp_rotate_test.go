package tenant

// smtp_rotate_test.go covers SMTP_ENCRYPTION_KEY rotation: with the previous
// key configured, startup re-encrypts stored SMTP passwords under the current
// key, and sealed exports from before the rotation still import.

import (
	"strings"
	"testing"
)

func withPreviousKey(t *testing.T, key []byte) {
	t.Helper()
	if err := SetPreviousEncryptionKey(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { previousEncryptionKey = nil })
}

func TestRotateSMTPPasswords_ReencryptsUnderCurrentKey(t *testing.T) {
	oldKey, newKey := GenerateEncryptionKey(), GenerateEncryptionKey()
	db := newCoverageDB(t)

	withKey(t, oldKey)
	a, _ := EncryptSMTPPassword("pass-a")
	b, _ := EncryptSMTPPassword("pass-b")
	insertTenantPassword(t, db, "a", a)
	insertTenantPassword(t, db, "b", b)

	withKey(t, newKey)
	withPreviousKey(t, oldKey)
	r, err := RotateSMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rotated != 2 || r.Current != 0 || r.Unreadable != 0 {
		t.Fatalf("report = %+v, want 2 rotated", r)
	}
	previousEncryptionKey = nil // the old key is gone after rotation
	for id, want := range map[string]string{"a": "pass-a", "b": "pass-b"} {
		stored := storedPasswords(t, db)[id]
		if !strings.HasPrefix(stored, smtpCryptoVersion) {
			t.Fatalf("%s: stored value lost the version prefix", id)
		}
		got, err := DecryptSMTPPassword(stored)
		if err != nil || got != want {
			t.Fatalf("%s: decrypt with new key = %q, %v", id, got, err)
		}
	}
}

func TestRotateSMTPPasswords_IsIdempotent(t *testing.T) {
	oldKey, newKey := GenerateEncryptionKey(), GenerateEncryptionKey()
	db := newCoverageDB(t)
	withKey(t, oldKey)
	a, _ := EncryptSMTPPassword("pass-a")
	insertTenantPassword(t, db, "a", a)

	withKey(t, newKey)
	withPreviousKey(t, oldKey)
	if _, err := RotateSMTPPasswords(db); err != nil {
		t.Fatal(err)
	}
	before := storedPasswords(t, db)["a"]
	r, err := RotateSMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rotated != 0 || r.Current != 1 {
		t.Fatalf("second run report = %+v, want 0 rotated, 1 current", r)
	}
	if storedPasswords(t, db)["a"] != before {
		t.Fatal("second run rewrote an already rotated value")
	}
}

func TestRotateSMTPPasswords_CountsValuesNeitherKeyOpens(t *testing.T) {
	newKey := GenerateEncryptionKey()
	db := newCoverageDB(t)
	withKey(t, GenerateEncryptionKey())
	stray, _ := EncryptSMTPPassword("stray")
	insertTenantPassword(t, db, "x", stray)

	withKey(t, newKey)
	withPreviousKey(t, GenerateEncryptionKey())
	r, err := RotateSMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Unreadable != 1 || r.Rotated != 0 {
		t.Fatalf("report = %+v, want 1 unreadable", r)
	}
	if storedPasswords(t, db)["x"] != stray {
		t.Fatal("an unreadable value was rewritten")
	}
}

func TestRotateSMTPPasswords_NoopWithoutPreviousKey(t *testing.T) {
	db := newCoverageDB(t)
	withKey(t, GenerateEncryptionKey())
	a, _ := EncryptSMTPPassword("pass-a")
	insertTenantPassword(t, db, "a", a)
	r, err := RotateSMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r != (RotationReport{}) {
		t.Fatalf("report = %+v, want zero", r)
	}
}

func TestSetPreviousEncryptionKey_RejectsWrongLength(t *testing.T) {
	if err := SetPreviousEncryptionKey(make([]byte, 16)); err == nil {
		t.Fatal("want error for a 16-byte key")
	}
}

func TestUnsealExportSecret_AcceptsPreviousKey(t *testing.T) {
	oldKey := GenerateEncryptionKey()
	withKey(t, oldKey)
	sealed, err := sealExportSecret(sealSMTPPassword, "secret")
	if err != nil {
		t.Fatal(err)
	}
	withKey(t, GenerateEncryptionKey())
	if _, err := unsealExportSecret(sealSMTPPassword, sealed); err == nil {
		t.Fatal("want error without the previous key")
	}
	withPreviousKey(t, oldKey)
	got, err := unsealExportSecret(sealSMTPPassword, sealed)
	if err != nil || got != "secret" {
		t.Fatalf("unseal with previous key = %q, %v", got, err)
	}
}

func TestRotateSMTPPasswords_PreviousEqualToCurrentIsNoop(t *testing.T) {
	key := GenerateEncryptionKey()
	db := newCoverageDB(t)
	withKey(t, key)
	a, _ := EncryptSMTPPassword("pass-a")
	insertTenantPassword(t, db, "a", a)
	withPreviousKey(t, key)
	r, err := RotateSMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rotated != 0 || r.Current != 1 || storedPasswords(t, db)["a"] != a {
		t.Fatalf("report = %+v or value changed, want no-op", r)
	}
}
