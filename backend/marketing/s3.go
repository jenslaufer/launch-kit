package marketing

import (
	"context"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3Fetcher abstracts S3 object retrieval for testing.
type S3Fetcher interface {
	GetObject(ctx context.Context, bucket, key string) (io.ReadCloser, error)
}

// S3Client fetches objects from S3 or S3-compatible storage.
type S3Client struct {
	client *s3.Client
}

// NewS3Client creates an S3Client using the default AWS credential chain.
// If endpoint is non-empty, it is used as a custom endpoint (MinIO, R2, etc.).
func NewS3Client(region, endpoint string) (*S3Client, error) {
	opts := []func(*config.LoadOptions) error{
		config.WithRegion(region),
	}
	cfg, err := config.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, err
	}

	var s3Opts []func(*s3.Options)
	if endpoint != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
		})
	}

	return &S3Client{client: s3.NewFromConfig(cfg, s3Opts...)}, nil
}

func (c *S3Client) GetObject(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	out, err := c.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// DeleteObject removes a single object from the bucket.
func (c *S3Client) DeleteObject(ctx context.Context, bucket, key string) error {
	_, err := c.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	return err
}

// DeleteByPrefix lists every object under prefix and deletes them in bulk,
// paging through the full result set (buckets can hold more than one page).
// Used to purge a tenant's attachment blobs on tenant deletion. Returns the
// first error encountered; deleting an empty prefix is a no-op.
func (c *S3Client) DeleteByPrefix(ctx context.Context, bucket, prefix string) error {
	paginator := s3.NewListObjectsV2Paginator(c.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		if len(page.Contents) == 0 {
			continue
		}
		ids := make([]types.ObjectIdentifier, 0, len(page.Contents))
		for _, obj := range page.Contents {
			ids = append(ids, types.ObjectIdentifier{Key: obj.Key})
		}
		out, err := c.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &types.Delete{Objects: ids, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return err
		}
		if len(out.Errors) > 0 {
			return fmt.Errorf("delete under prefix %q: %d object(s) failed, first: %s",
				prefix, len(out.Errors), aws.ToString(out.Errors[0].Message))
		}
	}
	return nil
}

// TenantObjectPurger binds an S3Client to a bucket and exposes bucket-scoped
// prefix deletion. It lets the tenant package purge a tenant's objects on
// deletion via a narrow interface, without depending on the S3 client type or
// the bucket configuration.
type TenantObjectPurger struct {
	client *S3Client
	bucket string
}

// NewTenantObjectPurger returns a purger that deletes objects under a prefix
// within the given bucket.
func NewTenantObjectPurger(client *S3Client, bucket string) *TenantObjectPurger {
	return &TenantObjectPurger{client: client, bucket: bucket}
}

// DeleteByPrefix removes every object under prefix in the bound bucket.
func (p *TenantObjectPurger) DeleteByPrefix(ctx context.Context, prefix string) error {
	return p.client.DeleteByPrefix(ctx, p.bucket, prefix)
}
