package iam

import (
	"testing"

	_ "modernc.org/sqlite"
)

// --- ExportUsers Tests ---

func TestExportUsers(t *testing.T) {
	s := newTestStore(t)

	s.CreateUser("alice@example.com", "pass1", "Alice")
	s.CreateUser("bob@example.com", "pass2", "Bob")

	users, err := s.ExportUsers()
	if err != nil {
		t.Fatalf("ExportUsers: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("got %d users, want 2", len(users))
	}
	// ExportUsers should include password_hash (unlike ListUsers)
	for _, u := range users {
		if u.PasswordHash == "" {
			t.Errorf("user %s: password_hash is empty", u.Email)
		}
	}
	// Ordered by created_at ASC
	if users[0].Email != "alice@example.com" {
		t.Errorf("first user = %q, want alice", users[0].Email)
	}
}

func TestExportUsersEmpty(t *testing.T) {
	s := newTestStore(t)

	users, err := s.ExportUsers()
	if err != nil {
		t.Fatalf("ExportUsers: %v", err)
	}
	if users != nil {
		t.Errorf("expected nil for empty result, got %d users", len(users))
	}
}

// --- CreateUserWithHash Tests ---

func TestCreateUserWithHash(t *testing.T) {
	s := newTestStore(t)

	u, err := s.CreateUserWithHash("imported@example.com", "$2a$10$fakehash", "Imported", "admin")
	if err != nil {
		t.Fatalf("CreateUserWithHash: %v", err)
	}
	if u.ID == "" {
		t.Error("expected non-empty ID")
	}
	if u.Email != "imported@example.com" {
		t.Errorf("email = %q", u.Email)
	}
	if u.PasswordHash != "$2a$10$fakehash" {
		t.Errorf("password_hash = %q", u.PasswordHash)
	}
	if u.Name != "Imported" {
		t.Errorf("name = %q", u.Name)
	}
	if u.Role != "admin" {
		t.Errorf("role = %q", u.Role)
	}

	// Verify persisted
	got, err := s.GetUserByID(u.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if got.Email != "imported@example.com" {
		t.Errorf("persisted email = %q", got.Email)
	}
}

func TestCreateUserWithHashDuplicateEmail(t *testing.T) {
	s := newTestStore(t)

	s.CreateUserWithHash("dup@example.com", "hash1", "First", "user")
	_, err := s.CreateUserWithHash("dup@example.com", "hash2", "Second", "user")
	if err == nil {
		t.Error("expected error for duplicate email")
	}
}

func TestCreateUserWithHashRoundTrip(t *testing.T) {
	s := newTestStore(t)

	// Create a user normally, export, then import via hash
	s.CreateUser("roundtrip@example.com", "secret", "RT")
	exported, _ := s.ExportUsers()
	if len(exported) != 1 {
		t.Fatal("expected 1 exported user")
	}

	// Import into a fresh store
	s2 := newTestStore(t)
	imported, err := s2.CreateUserWithHash(exported[0].Email, exported[0].PasswordHash, exported[0].Name, exported[0].Role)
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	// The imported user should authenticate with the original password
	_, err = s2.AuthenticateUser(imported.Email, "secret")
	if err != nil {
		t.Errorf("expected original password to work after import: %v", err)
	}
}

// --- ExportClients Tests ---

func TestExportClients(t *testing.T) {
	s := newTestStore(t)

	s.CreateClient("App1", []string{"http://app1/cb"})
	s.CreateClient("App2", []string{"http://app2/cb"})

	clients, err := s.ExportClients()
	if err != nil {
		t.Fatalf("ExportClients: %v", err)
	}
	if len(clients) != 2 {
		t.Fatalf("got %d clients, want 2", len(clients))
	}
	// ExportClients should include secret_hash (unlike ListClients)
	for _, c := range clients {
		if c.SecretHash == "" {
			t.Errorf("client %s: secret_hash is empty", c.Name)
		}
	}
}

func TestExportClientsEmpty(t *testing.T) {
	s := newTestStore(t)

	clients, err := s.ExportClients()
	if err != nil {
		t.Fatalf("ExportClients: %v", err)
	}
	if clients != nil {
		t.Errorf("expected nil for empty result, got %d clients", len(clients))
	}
}

// --- CreateClientWithID Tests ---

func TestCreateClientWithID(t *testing.T) {
	s := newTestStore(t)

	c := &Client{ID: "my-client-id", SecretHash: "$2a$10$fakesecret", Name: "Imported App", RedirectURIs: []string{"http://imported/cb"}}
	if err := s.CreateClientWithID(c); err != nil {
		t.Fatalf("CreateClientWithID: %v", err)
	}
	if c.ID != "my-client-id" {
		t.Errorf("id = %q, want my-client-id", c.ID)
	}
	if c.SecretHash != "$2a$10$fakesecret" {
		t.Errorf("secret_hash = %q", c.SecretHash)
	}
	if c.Name != "Imported App" {
		t.Errorf("name = %q", c.Name)
	}
	if len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "http://imported/cb" {
		t.Errorf("redirect_uris = %v", c.RedirectURIs)
	}

	// Verify persisted
	got, err := s.GetClient("my-client-id")
	if err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	if got.Name != "Imported App" {
		t.Errorf("persisted name = %q", got.Name)
	}
}

func TestCreateClientWithIDDuplicate(t *testing.T) {
	s := newTestStore(t)

	s.CreateClientWithID(&Client{ID: "dup-id", SecretHash: "hash1", Name: "First", RedirectURIs: []string{"http://first/cb"}})
	err := s.CreateClientWithID(&Client{ID: "dup-id", SecretHash: "hash2", Name: "Second", RedirectURIs: []string{"http://second/cb"}})
	if err == nil {
		t.Error("expected error for duplicate client ID")
	}
}

func TestCreateClientWithIDRoundTrip(t *testing.T) {
	s := newTestStore(t)

	// Create client normally, export, then import
	created, secret, _ := s.CreateClient("RoundTrip", []string{"http://rt/cb"})
	exported, _ := s.ExportClients()
	if len(exported) != 1 {
		t.Fatal("expected 1 exported client")
	}

	// Import into a fresh store
	s2 := newTestStore(t)
	imported := &Client{ID: exported[0].ID, SecretHash: exported[0].SecretHash, Name: exported[0].Name, RedirectURIs: exported[0].RedirectURIs}
	if err := s2.CreateClientWithID(imported); err != nil {
		t.Fatalf("import: %v", err)
	}

	// The imported client should validate with the original secret
	if !s2.ValidateClientSecret(imported, secret) {
		t.Error("expected original secret to work after import")
	}
	_ = created // used above
}

// --- CreateClientWithIDAndNewSecret Tests ---

func TestCreateClientWithIDAndNewSecret(t *testing.T) {
	s := newTestStore(t)

	c := &Client{ID: "new-secret-id", Name: "New Secret App", RedirectURIs: []string{"http://ns/cb"}}
	secret, err := s.CreateClientWithIDAndNewSecret(c)
	if err != nil {
		t.Fatalf("CreateClientWithIDAndNewSecret: %v", err)
	}
	if c.ID != "new-secret-id" {
		t.Errorf("id = %q, want new-secret-id", c.ID)
	}
	if secret == "" {
		t.Error("expected non-empty secret")
	}
	if c.Name != "New Secret App" {
		t.Errorf("name = %q", c.Name)
	}

	// Verify the generated secret validates
	got, _ := s.GetClient("new-secret-id")
	if !s.ValidateClientSecret(got, secret) {
		t.Error("generated secret should validate")
	}
}

func TestCreateClientWithIDAndNewSecretDuplicate(t *testing.T) {
	s := newTestStore(t)

	s.CreateClientWithIDAndNewSecret(&Client{ID: "dup-ns-id", Name: "First", RedirectURIs: []string{"http://first/cb"}})
	_, err := s.CreateClientWithIDAndNewSecret(&Client{ID: "dup-ns-id", Name: "Second", RedirectURIs: []string{"http://second/cb"}})
	if err == nil {
		t.Error("expected error for duplicate client ID")
	}
}
