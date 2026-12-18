package marketing

import (
	"context"
	"testing"
)

func TestNewS3Client(t *testing.T) {
	// NewS3Client loads AWS config from environment; with no credentials it
	// should still succeed (the SDK defers auth until the first API call).
	client, err := NewS3Client("us-east-1", "")
	if err != nil {
		t.Fatalf("NewS3Client failed: %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if client.client == nil {
		t.Fatal("expected underlying s3.Client to be set")
	}
}

func TestNewS3ClientWithEndpoint(t *testing.T) {
	client, err := NewS3Client("eu-central-1", "http://localhost:9000")
	if err != nil {
		t.Fatalf("NewS3Client with endpoint failed: %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestS3ClientImplementsFetcher(t *testing.T) {
	client, err := NewS3Client("us-east-1", "")
	if err != nil {
		t.Fatal(err)
	}
	// Compile-time check that *S3Client satisfies S3Fetcher.
	var _ S3Fetcher = client
}

func TestS3ClientGetObjectInvalidEndpoint(t *testing.T) {
	client, err := NewS3Client("us-east-1", "http://localhost:1")
	if err != nil {
		t.Fatal(err)
	}
	// GetObject against a non-existent endpoint should return an error.
	_, err = client.GetObject(context.Background(), "bucket", "key")
	if err == nil {
		t.Error("expected error for unreachable endpoint")
	}
}

func TestS3ClientDeleteObjectInvalidEndpoint(t *testing.T) {
	client, err := NewS3Client("us-east-1", "http://localhost:1")
	if err != nil {
		t.Fatal(err)
	}
	// DeleteObject against a non-existent endpoint should return an error.
	if err := client.DeleteObject(context.Background(), "bucket", "key"); err == nil {
		t.Error("expected error for unreachable endpoint")
	}
}

func TestS3ClientDeleteByPrefixInvalidEndpoint(t *testing.T) {
	client, err := NewS3Client("us-east-1", "http://localhost:1")
	if err != nil {
		t.Fatal(err)
	}
	// DeleteByPrefix lists then deletes; the initial List against a non-existent
	// endpoint should surface an error.
	if err := client.DeleteByPrefix(context.Background(), "bucket", "tenants/abc/"); err == nil {
		t.Error("expected error for unreachable endpoint")
	}
}

// TestTenantObjectPurger binds an S3Client to a bucket and delegates
// DeleteByPrefix to it — the adapter tenant.Store consumes via SetObjectPurger.
func TestTenantObjectPurger(t *testing.T) {
	client, err := NewS3Client("us-east-1", "http://localhost:1")
	if err != nil {
		t.Fatal(err)
	}
	purger := NewTenantObjectPurger(client, "bucket")
	// Delegates to the unreachable client, so an error must propagate.
	if err := purger.DeleteByPrefix(context.Background(), "tenants/abc/"); err == nil {
		t.Error("expected error for unreachable endpoint")
	}
}
