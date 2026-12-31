package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

// #247: refresh-token rotation must be atomic. ValidateRefreshToken (read) and
// RevokeRefreshToken (write) used to be unguarded statements, so two concurrent
// replays of the same stolen token could both pass validation and both mint a
// new pair (TOCTOU). The conditional UPDATE (... AND revoked = 0) turns the
// revoke into a single-use claim: exactly one replay wins.

// newWALHandlerEnv builds a handler backed by a filesystem SQLite DB in WAL
// mode. ":memory:" gives each pooled connection its own empty database under
// modernc, so concurrent goroutines would not share state and the race could
// not even occur — a file DB with a busy_timeout is required to observe it.
func newWALHandlerEnv(t *testing.T) *testEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "iam.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
	CREATE TABLE users (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, password_hash TEXT NOT NULL,
		name TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'user', created_at DATETIME NOT NULL,
		reset_token TEXT, reset_token_expires_at DATETIME, email_verified INTEGER NOT NULL DEFAULT 0,
		UNIQUE(tenant_id, email)
	);
	CREATE TABLE clients (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', secret_hash TEXT NOT NULL, name TEXT NOT NULL,
		redirect_uris TEXT NOT NULL, created_at DATETIME NOT NULL, public INTEGER NOT NULL DEFAULT 0,
		can_create_tenants INTEGER NOT NULL DEFAULT 0, can_use_admin_api INTEGER NOT NULL DEFAULT 0, post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]', api_key_scopes TEXT NOT NULL DEFAULT '[]'
	);
	CREATE TABLE refresh_tokens (
		token TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', client_id TEXT NOT NULL, user_id TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '', expires_at DATETIME NOT NULL, revoked INTEGER NOT NULL DEFAULT 0,
		auth_time INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL DEFAULT ''
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}

	store := NewStore(db)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenService(key, "http://test-issuer")
	registry := NewStaticTokenRegistry(tokens)
	h := NewHandler(store, registry, "http://test-issuer")

	mux := http.NewServeMux()
	mux.HandleFunc("/token", h.Token)
	mux.HandleFunc("/revoke", h.Revoke)

	srv := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Close() })

	return &testEnv{srv: srv, store: store, tokens: tokens, h: h}
}

// TEST 1 (concurrency): two parallel refresh grants replaying the SAME valid
// refresh token must resolve to exactly one success and one invalid_grant.
// On current main both can succeed (no row claiming) and this fails.
func TestTokenRefresh_ConcurrentReplay_OnlyOneSucceeds(t *testing.T) {
	env := newWALHandlerEnv(t)

	const clientID = "client-247"
	if err := env.store.createClientWithID(&Client{ID: clientID, Name: "ReplayApp", RedirectURIs: []string{"http://localhost/cb"}, Public: true}); err != nil {
		t.Fatal(err)
	}
	u, err := env.store.CreateUser("replay@example.com", "longpassword", "Replay")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := env.store.CreateRefreshToken(clientID, u.ID, "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	const n = 2
	var ready, done sync.WaitGroup
	ready.Add(n)
	done.Add(n)
	start := make(chan struct{})
	statuses := make([]int, n)

	for i := 0; i < n; i++ {
		go func(i int) {
			defer done.Done()
			ready.Done()
			<-start // release both goroutines as simultaneously as possible
			resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
				"grant_type":    {"refresh_token"},
				"refresh_token": {rt},
				"client_id":     {clientID},
			})
			if err != nil {
				statuses[i] = -1
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			statuses[i] = resp.StatusCode
		}(i)
	}

	ready.Wait()
	close(start)
	done.Wait()

	ok, rejected := 0, 0
	for _, s := range statuses {
		switch s {
		case http.StatusOK:
			ok++
		case http.StatusBadRequest:
			rejected++
		default:
			t.Fatalf("unexpected status %d in %v", s, statuses)
		}
	}
	if ok != 1 || rejected != 1 {
		t.Fatalf("concurrent replay: want exactly 1 success + 1 invalid_grant, got %d ok / %d rejected (statuses=%v)",
			ok, rejected, statuses)
	}

	// The token must now be dead: a third rotation cannot succeed either.
	resp, err := http.PostForm(env.srv.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {clientID},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("already-rotated token rotated again; got 200")
	}
}

// TEST 2 (store-level): revoking an already-revoked token affects 0 rows and
// surfaces ErrTokenNotFound (the "already-rotated" signal). The conditional
// UPDATE (... AND revoked = 0) is what makes the second revoke a no-op.
func TestRevokeRefreshToken_AlreadyRevoked_ReportsNotFound(t *testing.T) {
	s := newTestStore(t)

	u, _ := s.CreateUser("rerevoke@example.com", "pass", "RR")
	token, err := s.CreateRefreshToken("c", u.ID, "openid", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.RevokeRefreshToken(token); err != nil {
		t.Fatalf("first revoke should succeed: %v", err)
	}

	err = s.RevokeRefreshToken(token)
	if !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("second revoke: want ErrTokenNotFound, got %v", err)
	}
}

// TEST 3 (sentinel): the store returns ErrTokenNotFound for an unknown token,
// matchable via errors.Is (not string comparison), and /revoke classifies that
// as an RFC 7009 200 no-op rather than a 500.
func TestRevokeRefreshToken_UnknownToken_SentinelAndNoOp(t *testing.T) {
	// Store layer: sentinel is returned and is errors.Is-matchable.
	s := newTestStore(t)
	err := s.RevokeRefreshToken("does-not-exist")
	if !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("unknown token: want ErrTokenNotFound, got %v", err)
	}

	// Handler layer: revoking an unknown token is a 200 no-op (RFC 7009).
	env := newWALHandlerEnv(t)
	resp, err := http.PostForm(env.srv.URL+"/revoke", url.Values{
		"token": {"never-issued"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("revoke of unknown token: status=%d body=%s, want 200 no-op", resp.StatusCode, b)
	}
}
