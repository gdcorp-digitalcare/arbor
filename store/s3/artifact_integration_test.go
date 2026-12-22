//go:build integration

package s3_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/store/s3"
)

var bucketSeq int

// fake serves an in-memory S3 and returns a client and a fresh bucket.
func fake(t *testing.T) (*awss3.Client, string, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(srv.Close)
	client := awss3.New(awss3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(srv.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("k", "s", ""),
	})
	bucketSeq++
	bucket := "arbor-test-" + strconv.Itoa(bucketSeq)
	_, err := client.CreateBucket(t.Context(), &awss3.CreateBucketInput{Bucket: &bucket})
	require.NoError(t, err)
	return client, bucket, srv
}

func newStore(t *testing.T, prefix string) *s3.ArtifactStore {
	client, bucket, _ := fake(t)
	s, err := s3.New(client, bucket, prefix)
	require.NoError(t, err)
	return s
}

func TestArtifactStore_Contract(t *testing.T) {
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore { return newStore(t, "") })
}

func TestArtifactStore_ContractUnderPrefix(t *testing.T) {
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore { return newStore(t, "arbor/artifacts") })
}

// The failure mode is the service going away: the stand-in's server is
// closed and a new one cannot take its address, so a switch is a client
// pointed at a dead address and back.
func TestArtifactStore_Faults(t *testing.T) {
	artifacttest.RunFaults(t, func(t *testing.T) (domain.ArtifactStore, func(bool)) {
		client, bucket, _ := fake(t)
		dead := awss3.New(awss3.Options{
			Region:           "us-east-1",
			BaseEndpoint:     aws.String("http://127.0.0.1:1"),
			UsePathStyle:     true,
			Credentials:      credentials.NewStaticCredentialsProvider("k", "s", ""),
			RetryMaxAttempts: 1,
		})
		live, err := s3.New(client, bucket, "")
		require.NoError(t, err)
		down, err := s3.New(dead, bucket, "")
		require.NoError(t, err)
		sw := &switched{live}
		return sw, func(failing bool) {
			if failing {
				sw.ArtifactStore = down
			} else {
				sw.ArtifactStore = live
			}
		}
	})
}

// switched forwards to one of two stores over the same bucket.
type switched struct{ *s3.ArtifactStore }

func TestArtifactStore_UsageAndPrefixes(t *testing.T) {
	client, bucket, _ := fake(t)
	ctx := t.Context()
	root, err := s3.New(client, bucket, "")
	require.NoError(t, err)
	under, err := s3.New(client, bucket, "/a/b/")
	require.NoError(t, err)
	assert.Equal(t, "a/b", under.Prefix())
	assert.Equal(t, "", root.Prefix())
	assert.Equal(t, bucket, under.Bucket())

	n, err := under.Usage(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)

	a, err := under.Put(ctx, "s1", "text/plain", []byte("hello"), "x", artifacttest.T0())
	require.NoError(t, err)
	n, err = under.Usage(ctx)
	require.NoError(t, err)
	assert.Greater(t, n, int64(5), "bytes plus metadata")

	// The empty-prefix store sees the same objects as a larger total, and its
	// own artifacts are not the prefixed store's.
	total, err := root.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, n, total)
	_, err = root.Stat(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	_, err = root.Put(ctx, "s1", "text/plain", []byte("other"), "x", artifacttest.T0())
	require.NoError(t, err)
	n2, err := under.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, n, n2, "a sibling prefix does not count")
	list, err := under.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, list, 1)

	got, err := under.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 1, got)
	n, err = under.Usage(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// More than one page of listing and more than one DeleteObjects batch.
func TestArtifactStore_ManyObjects(t *testing.T) {
	s := newStore(t, "p")
	ctx := t.Context()
	const count = 520 // 1040 objects: past a 1000-key page and batch
	for i := 0; i < count; i++ {
		_, err := s.Put(ctx, "big", "text/plain", []byte("item-"+strconv.Itoa(i)), "x", artifacttest.T0())
		require.NoError(t, err)
	}
	list, err := s.List(ctx, "big")
	require.NoError(t, err)
	assert.Len(t, list, count)
	n, err := s.DeleteSession(ctx, "big")
	require.NoError(t, err)
	assert.Equal(t, count, n)
	u, err := s.Usage(ctx)
	require.NoError(t, err)
	assert.Zero(t, u)
}

func TestArtifactStore_RejectsTraversalAndDoneContext(t *testing.T) {
	s := newStore(t, "")
	_, err := s.Put(t.Context(), "../escape", "text/plain", []byte("x"), "x", artifacttest.T0())
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams))
	_, _, err = s.Get(t.Context(), "s1", "../../etc/passwd")
	require.True(t, domain.HasCode(err, "not_found.artifact"))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.Put(ctx, "s1", "text/plain", []byte("x"), "x", artifacttest.T0())
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}
