package tenant

// smtp_reencrypt_test.go covers #433, #442 and #444: once SMTP_ENCRYPTION_KEY
// is set, stored SMTP passwords without the "v1:" prefix are re-encrypted at
// startup. Unprefixed values shaped like ciphertext that the key cannot open
// stay unchanged, and a key that opens no v1 value is refused.

import (
	"database/sql"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func insertTenantPassword(t *testing.T, db *sql.DB, id, stored string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO tenants (id, slug, name, smtp_host, smtp_port, smtp_password, created_at)
		VALUES (?, ?, ?, 'smtp.example.com', '587', ?, ?)`, id, id, id, stored, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
}

func storedPasswords(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query("SELECT id, smtp_password FROM tenants")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, pw string
		if err := rows.Scan(&id, &pw); err != nil {
			t.Fatal(err)
		}
		out[id] = pw
	}
	return out
}

func withKey(t *testing.T, key []byte) {
	t.Helper()
	encryptionKey = key
	t.Cleanup(func() { encryptionKey = nil })
}

func TestEncryptLegacySMTPPasswords_MigratesAllLegacyValues(t *testing.T) {
	key := GenerateEncryptionKey()
	withKey(t, key)
	db := newCoverageDB(t)

	oldCipher, err := Encrypt("old-cipher-pass", key)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := EncryptSMTPPassword("v1-pass")
	if err != nil {
		t.Fatal(err)
	}
	insertTenantPassword(t, db, "plain", "plain-pass")
	// Valid base64 that does not decrypt: must still be treated as plaintext.
	insertTenantPassword(t, db, "b64plain", "c2VjcmV0cGFzc3dvcmQ=")
	insertTenantPassword(t, db, "oldcipher", oldCipher)
	insertTenantPassword(t, db, "v1", v1)
	insertTenantPassword(t, db, "empty", "")

	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if r.Encrypted != 3 {
		t.Errorf("migrated %d values, want 3", r.Encrypted)
	}

	got := storedPasswords(t, db)
	want := map[string]string{
		"plain":     "plain-pass",
		"b64plain":  "c2VjcmV0cGFzc3dvcmQ=",
		"oldcipher": "old-cipher-pass",
		"v1":        "v1-pass",
	}
	for id, plain := range want {
		if !strings.HasPrefix(got[id], smtpCryptoVersion) {
			t.Errorf("%s: stored %q lacks %q prefix", id, got[id], smtpCryptoVersion)
		}
		if strings.Contains(got[id], plain) {
			t.Errorf("%s: stored value still contains the plaintext", id)
		}
		dec, err := DecryptSMTPPassword(got[id])
		if err != nil {
			t.Errorf("%s: decrypt: %v", id, err)
		}
		if dec != plain {
			t.Errorf("%s: decrypts to %q, want %q", id, dec, plain)
		}
	}
	if got["v1"] != v1 {
		t.Error("v1: already-versioned value must stay byte-identical")
	}
	if got["empty"] != "" {
		t.Errorf("empty: got %q, want empty", got["empty"])
	}

	// The mail send path reads the original password.
	_, _, _, pw, _, _, _, err := NewStore(db).GetSMTPConfig("oldcipher")
	if err != nil {
		t.Fatal(err)
	}
	if pw != "old-cipher-pass" {
		t.Errorf("GetSMTPConfig password = %q, want old-cipher-pass", pw)
	}
}

func TestEncryptLegacySMTPPasswords_SecondRunIsNoOp(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	db := newCoverageDB(t)
	insertTenantPassword(t, db, "plain", "plain-pass")
	insertTenantPassword(t, db, "empty", "")

	if _, err := EncryptLegacySMTPPasswords(db); err != nil {
		t.Fatal(err)
	}
	first := storedPasswords(t, db)

	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Encrypted != 0 {
		t.Errorf("second run migrated %d values, want 0", r.Encrypted)
	}
	second := storedPasswords(t, db)
	for id := range first {
		if first[id] != second[id] {
			t.Errorf("%s: value changed on second run", id)
		}
	}
}

func TestEncryptLegacySMTPPasswords_NoKeyIsNoOp(t *testing.T) {
	encryptionKey = nil
	db := newCoverageDB(t)
	insertTenantPassword(t, db, "plain", "plain-pass")

	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Encrypted != 0 {
		t.Errorf("migrated %d values without a key, want 0", r.Encrypted)
	}
	if got := storedPasswords(t, db)["plain"]; got != "plain-pass" {
		t.Errorf("stored = %q, want unchanged plaintext", got)
	}
}

// A key that cannot decrypt the existing v1 values is the wrong key. Wrapping
// legacy rows with it would bury old ciphertext under a second layer that the
// right key can no longer open, so the run must refuse and change nothing.
func TestEncryptLegacySMTPPasswords_WrongKeyChangesNothing(t *testing.T) {
	rightKey := GenerateEncryptionKey()
	withKey(t, rightKey)
	db := newCoverageDB(t)
	v1, err := EncryptSMTPPassword("v1-pass")
	if err != nil {
		t.Fatal(err)
	}
	oldCipher, err := Encrypt("old-cipher-pass", rightKey)
	if err != nil {
		t.Fatal(err)
	}
	insertTenantPassword(t, db, "v1", v1)
	insertTenantPassword(t, db, "oldcipher", oldCipher)
	before := storedPasswords(t, db)

	encryptionKey = GenerateEncryptionKey()
	r, err := EncryptLegacySMTPPasswords(db)
	if err == nil {
		t.Fatal("expected error when the key does not decrypt stored v1 values")
	}
	if strings.Contains(err.Error(), "v1-pass") || strings.Contains(err.Error(), v1) {
		t.Errorf("error leaks stored data: %v", err)
	}
	if r.Encrypted != 0 {
		t.Errorf("migrated %d values, want 0", r.Encrypted)
	}
	after := storedPasswords(t, db)
	for id := range before {
		if before[id] != after[id] {
			t.Errorf("%s: value changed despite wrong key", id)
		}
	}
}

// A wrong key must be refused on every start, not only when legacy rows wait
// for migration: otherwise every send fails at runtime.
func TestEncryptLegacySMTPPasswords_WrongKeyWithOnlyV1Refuses(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	db := newCoverageDB(t)
	v1, err := EncryptSMTPPassword("v1-pass")
	if err != nil {
		t.Fatal(err)
	}
	insertTenantPassword(t, db, "v1", v1)

	encryptionKey = GenerateEncryptionKey()
	if _, err := EncryptLegacySMTPPasswords(db); err == nil {
		t.Fatal("expected error when no stored v1 value decrypts")
	}
	if got := storedPasswords(t, db)["v1"]; got != v1 {
		t.Error("v1 value changed despite wrong key")
	}
}

// Old ciphertext that the key cannot open is left alone: wrapping it would
// make it unreadable for the right key too.
func TestEncryptLegacySMTPPasswords_UndecryptableCiphertextIsKept(t *testing.T) {
	rightKey := GenerateEncryptionKey()
	withKey(t, rightKey)
	db := newCoverageDB(t)
	oldCipher, err := Encrypt("old-cipher-pass", rightKey)
	if err != nil {
		t.Fatal(err)
	}
	insertTenantPassword(t, db, "oldcipher", oldCipher)

	encryptionKey = GenerateEncryptionKey()
	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatalf("wrong key, no v1 rows: want nil error, got %v", err)
	}
	if r.Encrypted != 0 || r.Skipped != 1 {
		t.Errorf("report = %+v, want 0 encrypted, 1 skipped", r)
	}
	if got := storedPasswords(t, db)["oldcipher"]; got != oldCipher {
		t.Fatal("undecryptable ciphertext was rewritten")
	}

	// With the right key the value migrates to its original password.
	encryptionKey = rightKey
	r, err = EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Encrypted != 1 || r.Skipped != 0 {
		t.Errorf("report = %+v, want 1 encrypted, 0 skipped", r)
	}
	got := storedPasswords(t, db)["oldcipher"]
	if !strings.HasPrefix(got, smtpCryptoVersion) {
		t.Errorf("stored value lacks %q prefix", smtpCryptoVersion)
	}
	if dec, err := DecryptSMTPPassword(got); err != nil || dec != "old-cipher-pass" {
		t.Errorf("decrypts to %q, %v; want old-cipher-pass", dec, err)
	}
}

// One corrupt v1 row next to a readable one proves the key right: startup
// continues and only the count is reported.
func TestEncryptLegacySMTPPasswords_CorruptV1IsCounted(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	db := newCoverageDB(t)
	v1, err := EncryptSMTPPassword("v1-pass")
	if err != nil {
		t.Fatal(err)
	}
	insertTenantPassword(t, db, "v1", v1)
	insertTenantPassword(t, db, "broken", smtpCryptoVersion+"not-a-ciphertext")
	insertTenantPassword(t, db, "plain", "plain-pass")

	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatalf("one readable v1 value: want nil error, got %v", err)
	}
	if r.Unreadable != 1 || r.Encrypted != 1 {
		t.Errorf("report = %+v, want 1 unreadable, 1 encrypted", r)
	}
}

// With only a corrupt v1 value, the refusal cannot tell a wrong key from bad
// data, so it names both and never echoes the stored value.
func TestEncryptLegacySMTPPasswords_OnlyCorruptV1NamesBothCauses(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	db := newCoverageDB(t)
	broken := smtpCryptoVersion + "not-a-ciphertext"
	insertTenantPassword(t, db, "broken", broken)

	_, err := EncryptLegacySMTPPasswords(db)
	if err == nil {
		t.Fatal("expected error when no stored v1 value decrypts")
	}
	msg := err.Error()
	for _, want := range []string{"SMTP_ENCRYPTION_KEY", "corrupt"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "not-a-ciphertext") {
		t.Errorf("error %q leaks the stored value", msg)
	}
	if got := storedPasswords(t, db)["broken"]; got != broken {
		t.Error("corrupt value changed")
	}
}

// The ciphertext heuristic is a length rule on base64: below nonce plus tag
// (28 bytes) a value is plaintext, from there on it is kept unchanged, even
// when it is real plaintext such as a 44-character AWS SES SMTP password.
func TestEncryptLegacySMTPPasswords_CiphertextThreshold(t *testing.T) {
	withKey(t, GenerateEncryptionKey())
	db := newCoverageDB(t)
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", n))) }
	short, edge, ses := b64(27), b64(28), b64(33)
	if len(ses) != 44 {
		t.Fatalf("SES-like password has %d chars, want 44", len(ses))
	}
	insertTenantPassword(t, db, "short", short)
	insertTenantPassword(t, db, "edge", edge)
	insertTenantPassword(t, db, "ses", ses)

	r, err := EncryptLegacySMTPPasswords(db)
	if err != nil {
		t.Fatal(err)
	}
	if r.Encrypted != 1 || r.Skipped != 2 {
		t.Errorf("report = %+v, want 1 encrypted, 2 skipped", r)
	}
	got := storedPasswords(t, db)
	if dec, err := DecryptSMTPPassword(got["short"]); err != nil || dec != short || !strings.HasPrefix(got["short"], smtpCryptoVersion) {
		t.Errorf("27-byte value: stored %q decrypts to %q, %v; want v1 of the original", got["short"], dec, err)
	}
	if got["edge"] != edge {
		t.Error("28-byte value was rewritten")
	}
	if got["ses"] != ses {
		t.Error("44-character base64 value was rewritten")
	}
}
