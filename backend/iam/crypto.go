// KDF migration: ciphertexts carry a version prefix to allow transparent migration.
//
//   - Legacy (no prefix): AES-256-GCM with SHA-256 key derivation. Decryption-only.
//   - v2 ("v2:" prefix):  Pre-migration alias for v2.1. AES-256-GCM with Argon2id.
//     Format: "v2:" + base64(salt ‖ nonce ‖ ciphertext). Treated as v2.1 on read.
//   - v2.N ("v2.N:" prefix): AES-256-GCM with Argon2id; N selects parameters from
//     argon2Versions. Format: "v2.N:" + base64(salt ‖ nonce ‖ ciphertext).
//
// EncryptPEM always writes v2.<argon2CurrentVersion>. DecryptPEM auto-detects all forms.
// Bare "v2:" is an alias for v2.1: at the time of introduction, main had argon2Time=3,
// matching argon2Versions[1].
//
// argon2Versions is APPEND ONLY. Never remove or mutate an existing entry — existing
// ciphertexts rely on these exact parameter values to derive the correct decryption key.
//
// To add new params: append an entry to argon2Versions and bump argon2CurrentVersion.
// Legacy rows are migrated opportunistically: every successful read of a legacy
// ciphertext re-encrypts with v2 and UPDATEs the row in place (see store.go).

package iam

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	MinRSAKeyBits = 2048
	argon2SaltLen = 16
	// kdfV2Prefix is the common prefix of all v2 ciphertext formats ("v2:" and "v2.N:").
	// Used for prefix detection only — not for construction.
	kdfV2Prefix = "v2"
)

var argon2CurrentVersion = 1

type argon2Params struct {
	Time, Memory uint32
	Threads       uint8
	KeyLen        uint32
}

// argon2Versions maps v2 sub-version → parameters used during encryption.
// APPEND ONLY. Never remove or mutate an existing entry — existing
// ciphertexts rely on these exact values.
var argon2Versions = map[int]argon2Params{
	1: {Time: 3, Memory: 64 * 1024, Threads: 4, KeyLen: 32},
}

// ValidateRSAKeySize checks that the key meets the minimum bit length.
func ValidateRSAKeySize(key *rsa.PrivateKey) error {
	if key == nil {
		return fmt.Errorf("RSA key is nil")
	}
	bits := key.N.BitLen()
	if bits < MinRSAKeyBits {
		return fmt.Errorf("RSA key too small: %d bits (minimum %d)", bits, MinRSAKeyBits)
	}
	return nil
}

func deriveKeyLegacy(passphrase string) []byte {
	h := sha256.Sum256([]byte(passphrase))
	return h[:]
}

func deriveKey(passphrase string, salt []byte, p argon2Params) []byte {
	return argon2.IDKey([]byte(passphrase), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
}

// EncryptPEM encrypts PEM data using AES-256-GCM.
// Returns versioned ciphertext as "v2.N:" + base64(salt ‖ nonce ‖ ciphertext).
func EncryptPEM(plainPEM []byte, passphrase string) ([]byte, error) {
	salt := make([]byte, argon2SaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}

	params := argon2Versions[argon2CurrentVersion]
	key := deriveKey(passphrase, salt, params)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	ciphertext := gcm.Seal(nonce, nonce, plainPEM, nil)

	// salt ‖ nonce ‖ ciphertext
	combined := make([]byte, 0, len(salt)+len(ciphertext))
	combined = append(combined, salt...)
	combined = append(combined, ciphertext...)

	prefix := fmt.Sprintf("v2.%d:", argon2CurrentVersion)
	encoded := prefix + base64.StdEncoding.EncodeToString(combined)
	return []byte(encoded), nil
}

// IsLegacyCiphertext reports whether ciphertext uses the pre-v2 SHA-256 KDF
// format and should be re-encrypted on next read.
// A v2 ciphertext always starts with "v2:" (bare alias) or "v2." (sub-versioned).
// Plain base64 that happens to start with the letters "v2" but not followed by
// ":" or "." is legacy.
func IsLegacyCiphertext(ciphertext []byte) bool {
	s := string(ciphertext)
	return !strings.HasPrefix(s, "v2:") && !strings.HasPrefix(s, "v2.")
}

// DecryptPEM decrypts base64-encoded AES-256-GCM ciphertext back to PEM.
// Accepts legacy (no prefix), bare "v2:" (pre-migration alias for v2.1), and "v2.N:".
func DecryptPEM(encrypted []byte, passphrase string) ([]byte, error) {
	s := string(encrypted)

	if strings.HasPrefix(s, "v2:") || strings.HasPrefix(s, "v2.") {
		return decryptV2Versioned(s, passphrase)
	}
	return decryptLegacy(s, passphrase)
}

// decryptV2Versioned parses the v2 prefix and dispatches to the matching params.
// Bare "v2:" is treated as v2.1 for backward compatibility with pre-migration blobs.
func decryptV2Versioned(s, passphrase string) ([]byte, error) {
	var subVersion int
	var b64 string

	if strings.HasPrefix(s, "v2:") {
		// Pre-migration blob written before sub-versioning; argon2Versions[1] matches.
		subVersion = 1
		b64 = s[3:]
	} else if strings.HasPrefix(s, "v2.") {
		rest := s[3:] // after "v2."
		colonIdx := strings.Index(rest, ":")
		if colonIdx < 0 {
			return nil, fmt.Errorf("malformed v2 prefix")
		}
		n, err := strconv.Atoi(rest[:colonIdx])
		if err != nil {
			return nil, fmt.Errorf("malformed v2 sub-version: %s", rest[:colonIdx])
		}
		subVersion = n
		b64 = rest[colonIdx+1:]
	} else {
		return nil, fmt.Errorf("malformed v2 prefix")
	}

	params, ok := argon2Versions[subVersion]
	if !ok {
		return nil, fmt.Errorf("unsupported v2 sub-version: %d", subVersion)
	}

	return decryptV2(b64, passphrase, params)
}

func decryptV2(b64 string, passphrase string, params argon2Params) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("base64 decode: %w", err)
	}

	// Minimum payload is salt + GCM nonce + GCM auth tag.
	const minGCMPayload = 12 + 16
	if len(data) < argon2SaltLen+minGCMPayload {
		return nil, fmt.Errorf("ciphertext too short for salt+nonce+tag")
	}

	salt := data[:argon2SaltLen]
	rest := data[argon2SaltLen:]

	key := deriveKey(passphrase, salt, params)
	return decryptGCM(key, rest)
}

func decryptLegacy(b64 string, passphrase string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("base64 decode: %w", err)
	}

	key := deriveKeyLegacy(passphrase)
	return decryptGCM(key, data)
}

func decryptGCM(key, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}

	return plaintext, nil
}
