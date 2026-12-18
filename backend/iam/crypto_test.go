package iam

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

// legacyEncrypt reproduces the old SHA-256-based encryption for testing backward compat.
func legacyEncrypt(plaintext []byte, passphrase string) ([]byte, error) {
	h := sha256.Sum256([]byte(passphrase))
	key := h[:]

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)
	return []byte(base64.StdEncoding.EncodeToString(ciphertext)), nil
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	plain := []byte("-----BEGIN RSA PRIVATE KEY-----\nMIItest\n-----END RSA PRIVATE KEY-----\n")
	passphrase := "strong-test-passphrase"

	encrypted, err := EncryptPEM(plain, passphrase)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}

	decrypted, err := DecryptPEM(encrypted, passphrase)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}

	if string(decrypted) != string(plain) {
		t.Error("round-trip mismatch")
	}
}

func TestLegacyDecrypt(t *testing.T) {
	plain := []byte("-----BEGIN RSA PRIVATE KEY-----\nlegacy-pem-data\n-----END RSA PRIVATE KEY-----\n")
	passphrase := "legacy-passphrase"

	encrypted, err := legacyEncrypt(plain, passphrase)
	if err != nil {
		t.Fatalf("legacy encrypt: %v", err)
	}

	decrypted, err := DecryptPEM(encrypted, passphrase)
	if err != nil {
		t.Fatalf("legacy decrypt failed: %v", err)
	}

	if string(decrypted) != string(plain) {
		t.Error("legacy round-trip mismatch")
	}
}

func TestNewFormatWrongPassphrase(t *testing.T) {
	plain := []byte("secret-pem-data")
	encrypted, err := EncryptPEM(plain, "correct")
	if err != nil {
		t.Fatal(err)
	}

	_, err = DecryptPEM(encrypted, "wrong")
	if err == nil {
		t.Error("expected error with wrong passphrase on new format")
	}
}

func TestLegacyWrongPassphrase(t *testing.T) {
	plain := []byte("secret-pem-data")
	encrypted, err := legacyEncrypt(plain, "correct")
	if err != nil {
		t.Fatal(err)
	}

	_, err = DecryptPEM(encrypted, "wrong")
	if err == nil {
		t.Error("expected error with wrong passphrase on legacy format")
	}
}

func TestEmptyPassphrase(t *testing.T) {
	plain := []byte("pem-data")

	encrypted, err := EncryptPEM(plain, "")
	if err != nil {
		t.Fatalf("encrypt with empty passphrase: %v", err)
	}

	decrypted, err := DecryptPEM(encrypted, "")
	if err != nil {
		t.Fatalf("decrypt with empty passphrase: %v", err)
	}

	if string(decrypted) != string(plain) {
		t.Error("empty passphrase round-trip mismatch")
	}

	_, err = DecryptPEM(encrypted, "non-empty")
	if err == nil {
		t.Error("non-empty passphrase should fail on empty-passphrase ciphertext")
	}
}

func TestDifferentPassphrasesDifferentCiphertexts(t *testing.T) {
	plain := []byte("same-plaintext")

	enc1, err := EncryptPEM(plain, "passphrase-a")
	if err != nil {
		t.Fatal(err)
	}
	enc2, err := EncryptPEM(plain, "passphrase-b")
	if err != nil {
		t.Fatal(err)
	}

	if string(enc1) == string(enc2) {
		t.Error("different passphrases should produce different ciphertexts")
	}
}

func TestSamePassphraseRandomSalt(t *testing.T) {
	plain := []byte("same-plaintext")
	passphrase := "same-passphrase"

	enc1, err := EncryptPEM(plain, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	enc2, err := EncryptPEM(plain, passphrase)
	if err != nil {
		t.Fatal(err)
	}

	if string(enc1) == string(enc2) {
		t.Error("two encryptions with same passphrase should differ (random salt)")
	}
}

func TestNewFormatHasV2Prefix(t *testing.T) {
	plain := []byte("pem-data")
	encrypted, err := EncryptPEM(plain, "pass")
	if err != nil {
		t.Fatal(err)
	}

	s := string(encrypted)
	if !strings.HasPrefix(s, "v2.") {
		t.Errorf("new format should have v2.N: prefix, got: %s", s[:min(10, len(s))])
	}
}

func TestDecryptV2TruncatedCiphertext(t *testing.T) {
	// Salt-only payload (missing nonce/tag/ciphertext) with bare v2: prefix.
	truncated := "v2:" + base64.StdEncoding.EncodeToString(make([]byte, argon2SaltLen))

	_, err := DecryptPEM([]byte(truncated), "passphrase")
	if err == nil {
		t.Fatal("expected error for truncated v2 ciphertext")
	}
}

func TestDecryptV2CorruptedCiphertext(t *testing.T) {
	encrypted, err := EncryptPEM([]byte("pem-data"), "passphrase")
	if err != nil {
		t.Fatal(err)
	}

	// Strip everything up to and including the first colon to get the base64 payload.
	s := string(encrypted)
	colonIdx := strings.Index(s, ":")
	raw, err := base64.StdEncoding.DecodeString(s[colonIdx+1:])
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xFF
	// Reconstruct with the original prefix.
	prefix := s[:colonIdx+1]
	corrupted := []byte(prefix + base64.StdEncoding.EncodeToString(raw))

	_, err = DecryptPEM(corrupted, "passphrase")
	if err == nil {
		t.Fatal("expected error for corrupted v2 ciphertext")
	}
}

// min is a helper for Go versions < 1.21.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestLegacyDecryptBase64StartsWithV2 verifies that a legacy (SHA-256) ciphertext
// whose base64 payload happens to start with the letters "v2" is correctly routed
// to the legacy decrypt path, not incorrectly to the v2 parser.
//
// A GCM Seal output is nonce ‖ ciphertext; base64(nonce ‖ …) starts with "v2" when
// the first byte of the nonce is 0xBF and the second byte's top 4 bits are 0x6.
// nonce[0]=0xBF, nonce[1]=0x60 reliably produces base64 starting with "v2".
func TestLegacyDecryptBase64StartsWithV2(t *testing.T) {
	plain := []byte("legacy-plaintext-v2-base64-edge")
	passphrase := "edge-case-pass"

	// Encrypt with the legacy SHA-256 path using a deterministic nonce that
	// makes the resulting base64 start with "v2".
	h := sha256.Sum256([]byte(passphrase))
	key := h[:]
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}

	// Construct a nonce whose first two bytes force the base64 output to start with "v2".
	// Base64 encodes 3 bytes as 4 characters (6 bits each):
	//   char1 = top 6 bits of byte0 → 101111 = 47 = 'v'  (byte0 = 0xBF = 10111111)
	//   char2 = bot 2 bits of byte0 ‖ top 4 bits of byte1 → 11‖0110 = 110110 = 54 = '2'
	//           (byte1 = 0x60 = 01100000; top 4 bits = 0110)
	nonce := make([]byte, gcm.NonceSize())
	nonce[0] = 0xBF
	nonce[1] = 0x60

	ciphertext := gcm.Seal(nonce, nonce, plain, nil)
	encoded := []byte(base64.StdEncoding.EncodeToString(ciphertext))

	if !strings.HasPrefix(string(encoded), "v2") {
		t.Fatal("test setup broken: expected base64 to start with 'v2'")
	}
	// Must be treated as legacy (no "v2:" or "v2." prefix).
	if !IsLegacyCiphertext(encoded) {
		t.Fatal("IsLegacyCiphertext should return true for legacy base64 that merely starts with 'v2'")
	}

	// DecryptPEM must route to the legacy path and successfully decrypt.
	decrypted, err := DecryptPEM(encoded, passphrase)
	if err != nil {
		t.Fatalf("DecryptPEM routed legacy ciphertext starting with 'v2' to wrong path: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Error("legacy decrypt round-trip mismatch")
	}
}

func TestV2SubVersionRoundTrip(t *testing.T) {
	tests := []struct {
		name       string
		subVersion int
		params     argon2Params
	}{
		{
			name:       "v2.1",
			subVersion: 1,
			params:     argon2Params{Time: 3, Memory: 64 * 1024, Threads: 4, KeyLen: 32},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plain := []byte("roundtrip-plaintext")
			passphrase := "test-pass"

			encrypted, err := EncryptPEM(plain, passphrase)
			if err != nil {
				t.Fatalf("encrypt: %v", err)
			}

			expectedPrefix := "v2.1:"
			if !strings.HasPrefix(string(encrypted), expectedPrefix) {
				t.Fatalf("expected prefix %q, got: %s", expectedPrefix, string(encrypted)[:min(10, len(encrypted))])
			}

			decrypted, err := DecryptPEM(encrypted, passphrase)
			if err != nil {
				t.Fatalf("decrypt: %v", err)
			}
			if string(decrypted) != string(plain) {
				t.Error("round-trip mismatch")
			}
		})
	}
}

// TestV2_ParamChangePreservesOldBlobs verifies that adding a new argon2 param set
// does not break decryption of previously-encrypted blobs.
func TestV2_ParamChangePreservesOldBlobs(t *testing.T) {
	plain := []byte("old-plaintext")
	passphrase := "pass"

	// Encrypt with current version (v2.1).
	blob, err := EncryptPEM(plain, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(blob), "v2.1:") {
		t.Fatalf("expected v2.1: prefix, got %s", string(blob)[:min(10, len(blob))])
	}

	// Simulate a future maintainer appending a new entry and bumping argon2CurrentVersion.
	origVersions := argon2Versions
	origCurrent := argon2CurrentVersion
	t.Cleanup(func() {
		argon2Versions = origVersions
		argon2CurrentVersion = origCurrent
	})

	argon2Versions = map[int]argon2Params{
		1: {Time: 3, Memory: 64 * 1024, Threads: 4, KeyLen: 32},
		2: {Time: 4, Memory: 128 * 1024, Threads: 4, KeyLen: 32},
	}
	argon2CurrentVersion = 2

	// Old v2.1 blob must still decrypt.
	decrypted, err := DecryptPEM(blob, passphrase)
	if err != nil {
		t.Fatalf("old blob failed to decrypt after param bump: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Error("old blob decrypted to wrong plaintext")
	}

	// New encryption must use v2.2.
	newPlain := []byte("new-plaintext")
	newBlob, err := EncryptPEM(newPlain, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(newBlob), "v2.2:") {
		t.Fatalf("expected v2.2: prefix after bump, got %s", string(newBlob)[:min(10, len(newBlob))])
	}

	// New blob must decrypt.
	decryptedNew, err := DecryptPEM(newBlob, passphrase)
	if err != nil {
		t.Fatalf("new blob failed to decrypt: %v", err)
	}
	if string(decryptedNew) != string(newPlain) {
		t.Error("new blob decrypted to wrong plaintext")
	}
}

// TestV2_UnknownSubVersionRejected verifies that an unrecognised sub-version
// returns a clear error and does not panic.
func TestV2_UnknownSubVersionRejected(t *testing.T) {
	// Craft a v2.99: blob with any valid base64 payload.
	blob := []byte("v2.99:" + base64.StdEncoding.EncodeToString(make([]byte, 64)))

	_, err := DecryptPEM(blob, "pass")
	if err == nil {
		t.Fatal("expected error for unknown sub-version 99")
	}
	if !strings.Contains(err.Error(), "unsupported v2 sub-version: 99") {
		t.Errorf("error should mention unsupported sub-version, got: %v", err)
	}
}

// TestV2_BareV2AliasesV1 verifies that a blob with the legacy bare "v2:" prefix
// (written before sub-versioning was introduced) decrypts correctly as v2.1.
func TestV2_BareV2AliasesV1(t *testing.T) {
	plain := []byte("pre-migration-plaintext")
	passphrase := "pass"

	// Encrypt normally (writes "v2.1:...").
	encrypted, err := EncryptPEM(plain, passphrase)
	if err != nil {
		t.Fatal(err)
	}

	// Rewrite the prefix to bare "v2:" to mimic a pre-migration blob.
	s := string(encrypted)
	colonIdx := strings.Index(s, ":")
	bareBlob := "v2:" + s[colonIdx+1:]

	decrypted, err := DecryptPEM([]byte(bareBlob), passphrase)
	if err != nil {
		t.Fatalf("bare v2: alias failed to decrypt: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Error("bare v2: alias decrypted to wrong plaintext")
	}
}
