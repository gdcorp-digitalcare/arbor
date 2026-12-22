package s3_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/s3"
)

func TestParseURL(t *testing.T) {
	for in, want := range map[string][2]string{
		"s3://bucket":      {"bucket", ""},
		"s3://bucket/":     {"bucket", ""},
		"s3://bucket/a/b":  {"bucket", "a/b"},
		"s3://bucket/a/b/": {"bucket", "a/b"},
	} {
		b, p, err := s3.ParseURL(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, [2]string{b, p}, in)
	}
	for _, in := range []string{"http://x", "s3://", "s3:///prefix", "bucket/a", ""} {
		_, _, err := s3.ParseURL(in)
		require.Error(t, err, in)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), in)
		de := domain.As(err)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "artifacts", de.Details[0].Field)
	}
}

func TestOpen_RefusesBadURL(t *testing.T) {
	_, err := s3.Open(t.Context(), "http://x")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
}

func TestOpen_PathStyleAndPrefix(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "k")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")
	t.Setenv("AWS_ENDPOINT_URL_S3", "http://127.0.0.1:1")
	s, err := s3.Open(t.Context(), "s3://b/a/b")
	require.NoError(t, err)
	assert.Equal(t, "b", s.Bucket())
	assert.Equal(t, "a/b", s.Prefix())
}
