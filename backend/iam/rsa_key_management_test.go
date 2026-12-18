package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// --- Encryption at rest ---

func TestEncryptDecryptPEMRoundTrip(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	plainPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	passphrase := "test-encryption-key-32bytes!!"

	encrypted, err := EncryptPEM(plainPEM, passphrase)
	if err != nil {
		t.Fatal(err)
	}

	if string(encrypted) == string(plainPEM) {
		t.Error("encrypted data should differ from plaintext")
	}

	decrypted, err := DecryptPEM(encrypted, passphrase)
	if err != nil {
		t.Fatal(err)
	}

	if string(decrypted) != string(plainPEM) {
		t.Error("decrypted data should match original")
	}
}

func TestDecryptPEMWrongPassphrase(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	plainPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	encrypted, err := EncryptPEM(plainPEM, "correct-passphrase")
	if err != nil {
		t.Fatal(err)
	}

	_, err = DecryptPEM(encrypted, "wrong-passphrase")
	if err == nil {
		t.Error("expected error with wrong passphrase")
	}
}

// --- Minimum key size ---

func TestValidateRSAKeyMinimumSize(t *testing.T) {
	// 2048-bit key should pass
	key2048, _ := rsa.GenerateKey(rand.Reader, 2048)
	if err := ValidateRSAKeySize(key2048); err != nil {
		t.Errorf("2048-bit key should be valid: %v", err)
	}

	// 1024-bit key should fail
	key1024, _ := rsa.GenerateKey(rand.Reader, 1024)
	if err := ValidateRSAKeySize(key1024); err == nil {
		t.Error("1024-bit key should be rejected")
	}
}

func TestValidateRSAKeyNil(t *testing.T) {
	if err := ValidateRSAKeySize(nil); err == nil {
		t.Error("nil key should be rejected")
	}
}

// --- Encryption integration with store ---

func TestStoreEncryptionAtRest(t *testing.T) {
	s := newTestStoreWithKeyRotation(t)
	s.SetEncryptionKey("my-secret-encryption-key-32!!")

	// Create key (should be stored encrypted)
	key1, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}

	// Verify stored PEM is encrypted (not plain PEM)
	var storedPEM string
	s.db.QueryRow("SELECT private_key_pem FROM keys WHERE tenant_id = ? AND active = 1", s.tenantID).Scan(&storedPEM)
	if len(storedPEM) > 0 {
		block, _ := pem.Decode([]byte(storedPEM))
		if block != nil {
			t.Error("stored data should not be decodable as plain PEM when encryption is enabled")
		}
	}

	// Loading again should decrypt successfully
	key2, err := s.LoadOrCreateRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	if key1.D.Cmp(key2.D) != 0 {
		t.Error("decrypted key should match original")
	}
}

// --- Helper ---

func newTestStoreWithKeyRotation(t *testing.T) *Store {
	t.Helper()
	db := newTestDB(t)

	// Add rotation columns
	db.Exec("ALTER TABLE keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1")
	db.Exec("ALTER TABLE keys ADD COLUMN expires_at DATETIME")

	return NewStore(db)
}
