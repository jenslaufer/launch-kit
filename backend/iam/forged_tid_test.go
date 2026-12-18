package iam

import (
	"context"
	"database/sql"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jenslaufer/launch-kit/tenantctx"
)

// forgedToken builds an unsigned JWT-shaped string whose payload names tid.
// The admin guards read tid before they verify the signature.
func forgedToken(tid string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc([]byte(`{"tid":"`+tid+`","role":"admin"}`)) + ".sig"
}

func keyRows(t *testing.T, db *sql.DB, tid string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM keys WHERE tenant_id = ?", tid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// An unauthenticated caller must not make the server generate, store and cache
// an RSA key for a tenant that does not exist (unbounded CPU, memory and rows).
func TestAdminGuards_ForgedUnknownTenantCreatesNoKey(t *testing.T) {
	guards := map[string]func(*TokenRegistry, *Store, string, http.ResponseWriter, *http.Request) (*User, bool){
		"CheckAdmin":                        CheckAdmin,
		"CheckAdminCrossTenant":             CheckAdminCrossTenant,
		"CheckPlatformAdminOrTenantCreator": CheckPlatformAdminOrTenantCreator,
	}
	for name, guard := range guards {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			store := NewStore(db)
			known := map[string]string{"t1": "alpha", "platform-tid": "default"}
			reg := newColdRegistry(t, store, "http://test-base", func(tid string) (string, error) {
				if s, ok := known[tid]; ok {
					return s, nil
				}
				return "", sql.ErrNoRows
			})

			for _, routed := range []string{"t1", "made-up"} {
				req := httptest.NewRequest("GET", "/admin/users", nil)
				req.Header.Set("Authorization", "Bearer "+forgedToken("made-up"))
				req = req.WithContext(tenantctx.WithSlug(tenantctx.WithID(context.Background(), routed), "alpha"))
				w := httptest.NewRecorder()

				if _, ok := guard(reg, store, "platform-tid", w, req); ok {
					t.Fatalf("routed=%s: guard accepted a forged token", routed)
				}
				if w.Code != http.StatusUnauthorized {
					t.Errorf("routed=%s: status = %d, want 401", routed, w.Code)
				}
			}
			if n := keyRows(t, db, "made-up"); n != 0 {
				t.Fatalf("forged tid created %d key row(s)", n)
			}
			if len(reg.cache) != 0 {
				t.Fatalf("forged tid left %d registry cache entries", len(reg.cache))
			}
		})
	}
}

// A known tenant still gets its key created lazily on first use.
func TestAdminGuards_KnownTenantStillLoadsKey(t *testing.T) {
	db := newTestDB(t)
	store := NewStore(db)
	reg := newColdRegistry(t, store, "http://test-base", func(tid string) (string, error) {
		if tid == "t1" {
			return "alpha", nil
		}
		return "", sql.ErrNoRows
	})
	req := httptest.NewRequest("GET", "/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+forgedToken("t1"))
	req = req.WithContext(tenantctx.WithID(context.Background(), "other"))
	w := httptest.NewRecorder()

	if _, ok := CheckAdminCrossTenant(reg, store, "platform-tid", w, req); ok {
		t.Fatal("unsigned token accepted")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 (bad signature)", w.Code)
	}
	if n := keyRows(t, db, "t1"); n != 1 {
		t.Fatalf("known tenant key rows = %d, want 1", n)
	}
}
