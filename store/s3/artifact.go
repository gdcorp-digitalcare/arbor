// Package s3 implements domain.ArtifactStore on an S3 bucket (or any
// S3-compatible service): <prefix>/<session>/<ref> holds the bytes, with the
// mime as the object's Content-Type, and <prefix>/<session>/<ref>.json the
// metadata (the domain.Artifact as JSON). The prefix may be empty. It mirrors
// store/localfs, which is its local stand-in: a session is a key prefix, the
// metadata object is the commit of a Put (written after the bytes), and a
// done context or a service failure is unavailable.
package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/loaapp/arbor/domain"
)

// ArtifactStore stores artifacts in one bucket under one key prefix.
type ArtifactStore struct {
	client *awss3.Client
	bucket string
	prefix string // no leading or trailing slash; may be empty
}

var _ domain.ArtifactStore = (*ArtifactStore)(nil)

// New builds a store over client; prefix may be empty.
func New(client *awss3.Client, bucket, prefix string) (*ArtifactStore, error) {
	if client == nil {
		return nil, domain.Invalid("an s3 artifact store needs a client", domain.FieldDetail("artifacts", "required", "an s3 client"))
	}
	if bucket == "" {
		return nil, domain.Invalid("an s3 artifact store needs a bucket", domain.FieldDetail("artifacts", "required", "a bucket"))
	}
	return &ArtifactStore{client: client, bucket: bucket, prefix: strings.Trim(prefix, "/")}, nil
}

// ParseURL splits s3://bucket/prefix into its bucket and prefix.
func ParseURL(rawURL string) (bucket, prefix string, err error) {
	bad := func(why string) error {
		return domain.Invalid("invalid s3 artifact location", domain.FieldDetail("artifacts", "format", why))
	}
	u, perr := url.Parse(rawURL)
	if perr != nil || u.Scheme != "s3" {
		return "", "", bad("want s3://bucket/prefix, got " + rawURL)
	}
	if u.Host == "" {
		return "", "", bad("the s3 url names no bucket: " + rawURL)
	}
	return u.Host, strings.Trim(u.Path, "/"), nil
}

// Open parses s3://bucket/prefix and builds a client from the usual AWS
// environment (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_REGION,
// AWS_PROFILE, ...). An endpoint override (AWS_ENDPOINT_URL_S3 or
// AWS_ENDPOINT_URL, which the SDK honours) switches to path-style addressing,
// which MinIO and the other stand-ins need.
func Open(ctx context.Context, rawURL string) (*ArtifactStore, error) {
	bucket, prefix, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, domain.Unavailable("load aws configuration", err)
	}
	override := os.Getenv("AWS_ENDPOINT_URL_S3") != "" || os.Getenv("AWS_ENDPOINT_URL") != ""
	if override && cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		if override {
			o.UsePathStyle = true
		}
	})
	return New(client, bucket, prefix)
}

// Bucket is the bucket the store writes to.
func (s *ArtifactStore) Bucket() string { return s.bucket }

// Prefix is the key prefix under the bucket, without slashes; may be empty.
func (s *ArtifactStore) Prefix() string { return s.prefix }

// Usage sums the sizes of every object under the store's prefix (the node's
// storage gauge).
func (s *ArtifactStore) Usage(ctx context.Context) (int64, error) {
	var total int64
	err := s.each(ctx, s.root(), func(o types.Object) { total += aws.ToInt64(o.Size) })
	return total, err
}

// root is the listing prefix of the whole store.
func (s *ArtifactStore) root() string {
	if s.prefix == "" {
		return ""
	}
	return s.prefix + "/"
}

func (s *ArtifactStore) sessionPrefix(sessionID string) string { return s.root() + sessionID + "/" }

func (s *ArtifactStore) keys(sessionID, ref string) (data, meta string) {
	k := s.sessionPrefix(sessionID) + ref
	return k, k + ".json"
}

// safe rejects path separators and traversal in ids so a session id or ref
// can never leave its prefix.
func safe(s string) error {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) {
		return domain.Invalid("invalid identifier", domain.FieldDetail("id", "format", s))
	}
	return nil
}

func isMissing(err error) bool {
	var nsk *types.NoSuchKey
	var nf *types.NotFound
	if errors.As(err, &nsk) || errors.As(err, &nf) {
		return true
	}
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return true
		}
	}
	return false
}

func (s *ArtifactStore) Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(sessionID, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	if err := safe(sessionID); err != nil {
		return domain.Artifact{}, err
	}
	ref := domain.ArtifactRef(data)
	if a, err := s.readMeta(ctx, sessionID, ref); err == nil {
		return a, nil
	} else if !domain.HasCode(err, "not_found") {
		return domain.Artifact{}, err
	}
	a := domain.Artifact{Ref: ref, SessionID: sessionID, Mime: mime, Bytes: int64(len(data)), CreatedBy: createdBy, CreatedAt: now}
	dataKey, _ := s.keys(sessionID, ref)
	if err := s.put(ctx, dataKey, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	if err := s.writeMeta(ctx, a); err != nil {
		return domain.Artifact{}, err
	}
	return a, nil
}

func (s *ArtifactStore) Get(ctx context.Context, sessionID, ref string) (domain.Artifact, []byte, error) {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.Artifact{}, nil, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	a, err := s.readMeta(ctx, sessionID, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	dataKey, _ := s.keys(sessionID, ref)
	b, err := s.read(ctx, dataKey)
	if err != nil {
		return domain.Artifact{}, nil, domain.Unavailable("read artifact", err)
	}
	return a, b, nil
}

// Copy is domain.ArtifactStore.Copy: two round trips, both inside the
// service (CopyObject of the bytes, then of the record, last, as a Put's
// record is), so no byte passes through the node and no read comes first. A
// ref the destination holds is copied over with the same content (it is
// content-addressed), the record the source's.
func (s *ArtifactStore) Copy(ctx context.Context, from, to, ref string) error {
	if err := domain.ValidateArtifactCopy(from, to); err != nil {
		return err
	}
	if err := errors.Join(safe(from), safe(to), safe(ref)); err != nil {
		return domain.NotFound("artifact", from+"/"+ref)
	}
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifact copy canceled", err)
	}
	srcData, srcMeta := s.keys(from, ref)
	dstData, dstMeta := s.keys(to, ref)
	for _, k := range [][2]string{{srcData, dstData}, {srcMeta, dstMeta}} {
		_, err := s.client.CopyObject(ctx, &awss3.CopyObjectInput{
			Bucket:     &s.bucket,
			Key:        aws.String(k[1]),
			CopySource: aws.String(url.PathEscape(s.bucket + "/" + k[0])),
		})
		if err != nil {
			if isMissing(err) {
				return domain.NotFound("artifact", from+"/"+ref)
			}
			return domain.Unavailable("copy artifact", err)
		}
	}
	return nil
}

func (s *ArtifactStore) Stat(ctx context.Context, sessionID, ref string) (domain.Artifact, error) {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.Artifact{}, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	return s.readMeta(ctx, sessionID, ref)
}

func (s *ArtifactStore) SetDescription(ctx context.Context, sessionID, ref, description string) error {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.NotFound("artifact", sessionID+"/"+ref)
	}
	a, err := s.readMeta(ctx, sessionID, ref)
	if err != nil {
		return err
	}
	a.Description = description
	return s.writeMeta(ctx, a)
}

func (s *ArtifactStore) List(ctx context.Context, sessionID string) ([]domain.Artifact, error) {
	if err := safe(sessionID); err != nil {
		return nil, nil
	}
	var refs []string
	err := s.each(ctx, s.sessionPrefix(sessionID), func(o types.Object) {
		name := strings.TrimPrefix(aws.ToString(o.Key), s.sessionPrefix(sessionID))
		if strings.HasSuffix(name, ".json") && !strings.Contains(name, "/") {
			refs = append(refs, strings.TrimSuffix(name, ".json"))
		}
	})
	if err != nil {
		return nil, err
	}
	var out []domain.Artifact
	for _, ref := range refs {
		a, err := s.readMeta(ctx, sessionID, ref)
		if domain.HasCode(err, "not_found") {
			continue // deleted since the listing
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

func (s *ArtifactStore) Delete(ctx context.Context, sessionID, ref string) (bool, error) {
	if safe(sessionID) != nil || safe(ref) != nil {
		return false, nil
	}
	dataKey, metaKey := s.keys(sessionID, ref)
	if _, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &s.bucket, Key: &metaKey}); err != nil {
		if isMissing(err) {
			return false, nil
		}
		return false, domain.Unavailable("stat artifact", err)
	}
	// Metadata last, so a failed delete leaves a listed artifact, not an orphan.
	for _, k := range []string{dataKey, metaKey} {
		if _, err := s.client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: &s.bucket, Key: aws.String(k)}); err != nil && !isMissing(err) {
			return false, domain.Unavailable("delete artifact", err)
		}
	}
	return true, nil
}

func (s *ArtifactStore) DeleteSession(ctx context.Context, sessionID string) (int, error) {
	if err := safe(sessionID); err != nil {
		return 0, nil
	}
	var keys []string
	n := 0
	err := s.each(ctx, s.sessionPrefix(sessionID), func(o types.Object) {
		k := aws.ToString(o.Key)
		keys = append(keys, k)
		if strings.HasSuffix(k, ".json") {
			n++
		}
	})
	if err != nil {
		return 0, err
	}
	for len(keys) > 0 {
		batch := keys
		if len(batch) > 1000 {
			batch = batch[:1000]
		}
		keys = keys[len(batch):]
		ids := make([]types.ObjectIdentifier, len(batch))
		for i := range batch {
			ids[i] = types.ObjectIdentifier{Key: aws.String(batch[i])}
		}
		out, err := s.client.DeleteObjects(ctx, &awss3.DeleteObjectsInput{
			Bucket: &s.bucket,
			Delete: &types.Delete{Objects: ids, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return 0, domain.Unavailable("delete session artifacts", err)
		}
		if len(out.Errors) > 0 {
			e := out.Errors[0]
			return 0, domain.Unavailable("delete session artifacts", errors.New(aws.ToString(e.Key)+": "+aws.ToString(e.Code)+": "+aws.ToString(e.Message)))
		}
	}
	return n, nil
}

// each calls fn for every object under prefix, following the pagination.
func (s *ArtifactStore) each(ctx context.Context, prefix string, fn func(types.Object)) error {
	in := &awss3.ListObjectsV2Input{Bucket: &s.bucket}
	if prefix != "" {
		in.Prefix = &prefix
	}
	p := awss3.NewListObjectsV2Paginator(s.client, in)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return domain.Unavailable("list artifacts", err)
		}
		for _, o := range page.Contents {
			fn(o)
		}
	}
	return nil
}

func (s *ArtifactStore) put(ctx context.Context, key, contentType string, data []byte) error {
	_, err := s.client.PutObject(ctx, &awss3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         &key,
		Body:        bytes.NewReader(data),
		ContentType: &contentType,
	})
	if err != nil {
		return domain.Unavailable("write artifact", err)
	}
	return nil
}

func (s *ArtifactStore) read(ctx context.Context, key string) ([]byte, error) {
	out, err := s.client.GetObject(ctx, &awss3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}

func (s *ArtifactStore) readMeta(ctx context.Context, sessionID, ref string) (domain.Artifact, error) {
	_, metaKey := s.keys(sessionID, ref)
	b, err := s.read(ctx, metaKey)
	if err != nil {
		if isMissing(err) {
			return domain.Artifact{}, domain.NotFound("artifact", sessionID+"/"+ref)
		}
		return domain.Artifact{}, domain.Unavailable("read artifact metadata", err)
	}
	var a domain.Artifact
	if err := json.Unmarshal(b, &a); err != nil {
		return domain.Artifact{}, domain.Internal("decode artifact metadata", err)
	}
	a.SessionID = sessionID // a copied record names its source's home; the key is the truth
	return a, nil
}

func (s *ArtifactStore) writeMeta(ctx context.Context, a domain.Artifact) error {
	_, metaKey := s.keys(a.SessionID, a.Ref)
	b, err := json.Marshal(a)
	if err != nil {
		return domain.Internal("encode artifact metadata", err)
	}
	return s.put(ctx, metaKey, "application/json", b)
}
