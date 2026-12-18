package iam

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// --- TenantID ---

func TestTenantID(t *testing.T) {
	tests := []struct {
		name     string
		tenantID string
	}{
		{"empty tenant", ""},
		{"specific tenant", "tenant-123"},
		{"another tenant", "org-abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewStore(nil).ForTenant(tt.tenantID)
			if got := s.TenantID(); got != tt.tenantID {
				t.Errorf("TenantID() = %q, want %q", got, tt.tenantID)
			}
		})
	}
}

// --- Close ---

func TestClose(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}

	s := NewStore(db)
	if err := s.Close(); err != nil {
		t.Errorf("Close() error = %v", err)
	}

	// After close, DB operations should fail
	if err := db.Ping(); err == nil {
		t.Error("expected error after Close()")
	}
}

// --- SetEncryptionKey ---

func TestStoreSetEncryptionKey(t *testing.T) {
	s := NewStore(nil)

	if s.encryptionKey != "" {
		t.Error("encryptionKey should be empty initially")
	}

	s.SetEncryptionKey("my-secret-key")

	if s.encryptionKey != "my-secret-key" {
		t.Errorf("encryptionKey = %q, want %q", s.encryptionKey, "my-secret-key")
	}

	// Verify it propagates to ForTenant copies
	scoped := s.ForTenant("t1")
	if scoped.encryptionKey != "my-secret-key" {
		t.Errorf("ForTenant encryptionKey = %q, want %q", scoped.encryptionKey, "my-secret-key")
	}
}
