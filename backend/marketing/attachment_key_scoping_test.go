package marketing

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
)

// These tests cover the per-tenant S3 key namespace enforcement that closes the
// cross-tenant read (issue #256): a tenant must not be able to register (or send)
// an attachment whose key points at another tenant's object in the shared bucket.

// --- Create-time enforcement (handler) ---

// (repro) A key under a *different* tenant's namespace must be rejected and no
// row may be created.
func TestAdminAttachments_ForeignTenantKeyRejected(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"tenants/11111111-1111-1111-1111-111111111111/secret.pdf","filename":"secret.pdf"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}

	atts, err := env.store.ListAttachments(harnessTenantID)
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 0 {
		t.Errorf("got %d attachments, want 0 (no row should be created)", len(atts))
	}
}

// (repro) A key with no tenant prefix at all must be rejected.
func TestAdminAttachments_UnprefixedKeyRejected(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"smoke/foo.pdf","filename":"foo.pdf"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

// (repro) A key containing ".." must be rejected even under the own prefix.
func TestAdminAttachments_TraversalKeyRejected(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"tenants/default/../other/x.pdf","filename":"x.pdf"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

// (guard) A key under the caller's own namespace is accepted and echoed back.
func TestAdminAttachments_OwnNamespaceAccepted(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)

	resp := doReq(t, env, "POST", "/admin/attachments", tok,
		`{"s3_key":"tenants/default/reports/q1.pdf","filename":"q1.pdf","content_type":"application/pdf","size_bytes":100}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, b)
	}
	created := readJSON(t, resp)
	if created["s3_key"] != "tenants/default/reports/q1.pdf" {
		t.Errorf("s3_key = %v, want tenants/default/reports/q1.pdf", created["s3_key"])
	}
}

// --- Send-time enforcement (sender) ---

// recordingS3Fetcher records every GetObject call so tests can assert the send
// path never touched S3 for a non-conforming key.
type recordingS3Fetcher struct {
	objects map[string][]byte
	calls   []string
}

func (m *recordingS3Fetcher) GetObject(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	m.calls = append(m.calls, key)
	data, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("NoSuchKey: %s", key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// (repro) A legacy/tampered row whose key escapes the tenant namespace must make
// fetchS3Attachments fail, and S3 must never be hit.
func TestFetchS3Attachments_NonConformingKeyBlocked(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db).ForTenant("tenant-a")

	// Bypass the handler to simulate a row created before prefix enforcement:
	// the key points at a *foreign* tenant's namespace.
	att, err := store.CreateAttachment("tenant-a", "tenants/OTHER/secret.pdf", "secret.pdf", "application/pdf", 10)
	if err != nil {
		t.Fatal(err)
	}

	fetcher := &recordingS3Fetcher{objects: map[string][]byte{"tenants/OTHER/secret.pdf": []byte("stolen")}}
	sender := NewCampaignSender(store, &recordingMailer{}, "http://test", 0)
	sender.SetS3(fetcher, "test-bucket")

	if _, err := sender.fetchS3Attachments(store, []string{att.ID}); err == nil {
		t.Fatal("expected error for non-conforming key, got nil")
	}
	if len(fetcher.calls) != 0 {
		t.Errorf("GetObject was called %d times, want 0 (must not reach S3)", len(fetcher.calls))
	}
}

// (guard) A conforming key is fetched normally.
func TestFetchS3Attachments_ConformingKeyFetched(t *testing.T) {
	db := newSenderTestDB(t)
	store := NewStore(db).ForTenant("tenant-a")

	att, err := store.CreateAttachment("tenant-a", "tenants/tenant-a/reports/q1.pdf", "q1.pdf", "application/pdf", 6)
	if err != nil {
		t.Fatal(err)
	}

	fetcher := &recordingS3Fetcher{objects: map[string][]byte{"tenants/tenant-a/reports/q1.pdf": []byte("%PDF-1")}}
	sender := NewCampaignSender(store, &recordingMailer{}, "http://test", 0)
	sender.SetS3(fetcher, "test-bucket")

	atts, err := sender.fetchS3Attachments(store, []string{att.ID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(atts) != 1 {
		t.Fatalf("got %d attachments, want 1", len(atts))
	}
	if string(atts[0].Data) != "%PDF-1" {
		t.Errorf("data = %q, want %%PDF-1", string(atts[0].Data))
	}
}
