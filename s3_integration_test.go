//go:build integration

package arbor

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	s3store "github.com/loaapp/arbor/store/s3"
)

// --artifacts s3://bucket/prefix (F4): the node opens its blob store on
// S3 from the usual credential environment, an endpoint override (here an
// in-process S3 stand-in, gofakes3) included, and the storage gauge reads
// the bucket's prefix.
func TestOpenStoresOnS3(t *testing.T) {
	srv := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(srv.Close)
	client := awss3.New(awss3.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider("k", "s", "")})
	_, err := client.CreateBucket(context.Background(), &awss3.CreateBucketInput{Bucket: aws.String("blobs")})
	require.NoError(t, err)
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "k")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")
	t.Setenv("AWS_REGION", "us-east-1")

	ctx := context.Background()
	st, err := OpenStores(ctx, Config{Store: "memory", Ephemeral: "memory", Artifacts: "s3://blobs/node-a"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close(ctx) })
	s3a, ok := st.Artifacts.(*s3store.ArtifactStore)
	require.True(t, ok, "the blob store is S3: %T", st.Artifacts)
	assert.Equal(t, "blobs", s3a.Bucket())
	assert.Equal(t, "node-a", s3a.Prefix())
	_, err = st.Artifacts.Put(ctx, "s1", "text/plain", make([]byte, 1000), "a1", time.Unix(0, 0))
	require.NoError(t, err)

	clock := memory.NewClock(time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC))
	var blobs []int64
	for _, src := range storageSources(st, clock) {
		if src.StorageKind() == "blobs" {
			assert.Equal(t, "s3", src.StorageBackend())
			n, err := src.StorageBytes(ctx)
			require.NoError(t, err)
			blobs = append(blobs, n)
		}
	}
	require.Len(t, blobs, 1)
	assert.GreaterOrEqual(t, blobs[0], int64(1000), "the bytes and their metadata under the prefix")

	_, err = OpenStores(ctx, Config{Store: "memory", Ephemeral: "memory", Artifacts: "s3://blobs/x", ArtifactDir: t.TempDir()})
	assert.True(t, domain.HasCode(err, "req.invalid"), "one blob store: %v", err)
	_, err = OpenStores(ctx, Config{Store: "memory", Ephemeral: "memory", Artifacts: "gs://blobs"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}
