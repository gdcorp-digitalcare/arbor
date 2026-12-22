// Package artifacttest is the contract test suite for domain.ArtifactStore.
package artifacttest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Factory builds a fresh, empty store for one test.
type Factory func(t *testing.T) domain.ArtifactStore

var (
	t0  = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	ctx = context.Background()
)

// T0 is the suite's clock origin.
func T0() time.Time { return t0 }

// Run executes the suite against stores built by f.
func Run(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, domain.ArtifactStore){
		"PutStatGet":          testPutStatGet,
		"DedupeWithinSession": testDedupe,
		"SessionsAreIsolated": testIsolation,
		"Description":         testDescription,
		"ListOrder":           testList,
		"DeleteSession":       testDelete,
		"DeleteOne":           testDeleteOne,
		"Validation":          testValidation,
		"Homes":               testHomes,
		"Copy":                testCopy,
		"CopyMissingSource":   testCopyMissing,
		"CopyDoneContext":     testCopyDoneContext,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func testPutStatGet(t *testing.T, s domain.ArtifactStore) {
	data := []byte(`{"domains":["a.com","b.com"]}`)
	a, err := s.Put(ctx, "s1", "application/json", data, "agent-1", t0)
	require.NoError(t, err)
	assert.Equal(t, domain.ArtifactRef(data), a.Ref)
	assert.True(t, len(a.Ref) > 10 && a.Ref[:4] == "art_")
	assert.Equal(t, "s1", a.SessionID)
	assert.Equal(t, "application/json", a.Mime)
	assert.EqualValues(t, len(data), a.Bytes)
	assert.Equal(t, "agent-1", a.CreatedBy)
	assert.Equal(t, t0, a.CreatedAt)
	assert.Empty(t, a.Description)

	st, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a, st)

	got, b, err := s.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a, got)
	assert.Equal(t, data, b)

	// binary round-trips byte-exact
	bin := []byte{0x89, 'P', 'N', 'G', 0, 0xff, 0x10}
	img, err := s.Put(ctx, "s1", "image/png", bin, "client", t0)
	require.NoError(t, err)
	_, b, err = s.Get(ctx, "s1", img.Ref)
	require.NoError(t, err)
	assert.Equal(t, bin, b)

	_, err = s.Stat(ctx, "s1", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	_, _, err = s.Get(ctx, "s1", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
}

func testDedupe(t *testing.T, s domain.ArtifactStore) {
	data := []byte("same bytes")
	first, err := s.Put(ctx, "s1", "text/plain", data, "agent-1", t0)
	require.NoError(t, err)
	again, err := s.Put(ctx, "s1", "text/plain", data, "agent-2", t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, first, again, "identical bytes in the same session return the original artifact")

	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func testIsolation(t *testing.T, s domain.ArtifactStore) {
	data := []byte("shared content")
	a1, err := s.Put(ctx, "s1", "text/plain", data, "x", t0)
	require.NoError(t, err)
	a2, err := s.Put(ctx, "s2", "text/plain", data, "y", t0.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, a1.Ref, a2.Ref, "refs are content-addressed")
	assert.NotEqual(t, a1.CreatedAt, a2.CreatedAt, "but the artifacts are distinct per session")

	_, _, err = s.Get(ctx, "s3", a1.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "a ref is only resolvable in its own session")

	l1, err := s.List(ctx, "s1")
	require.NoError(t, err)
	l2, err := s.List(ctx, "s2")
	require.NoError(t, err)
	assert.Len(t, l1, 1)
	assert.Len(t, l2, 1)
	assert.Equal(t, "x", l1[0].CreatedBy)
	assert.Equal(t, "y", l2[0].CreatedBy)
}

func testDescription(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "s1", "image/png", []byte{1, 2, 3}, "client", t0)
	require.NoError(t, err)
	require.NoError(t, s.SetDescription(ctx, "s1", a.Ref, "screenshot of the DNS settings page"))
	st, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, "screenshot of the DNS settings page", st.Description)
	got, _, err := s.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, st, got)

	err = s.SetDescription(ctx, "s1", "art_nope", "x")
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	err = s.SetDescription(ctx, "s2", a.Ref, "x")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "wrong session")
}

func testList(t *testing.T, s domain.ArtifactStore) {
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = s.Put(ctx, "s1", "text/plain", []byte("b"), "x", t0.Add(2*time.Second))
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("a"), "x", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("c"), "x", t0.Add(time.Second))
	require.NoError(t, err)
	list, err = s.List(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, domain.ArtifactRef([]byte("a")), list[0].Ref, "oldest first")
	assert.Equal(t, domain.ArtifactRef([]byte("c")), list[1].Ref)
	assert.Equal(t, domain.ArtifactRef([]byte("b")), list[2].Ref)
}

func testDelete(t *testing.T, s domain.ArtifactStore) {
	a1, err := s.Put(ctx, "s1", "text/plain", []byte("1"), "x", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("2"), "x", t0)
	require.NoError(t, err)
	a3, err := s.Put(ctx, "s2", "text/plain", []byte("3"), "x", t0)
	require.NoError(t, err)

	n, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	_, _, err = s.Get(ctx, "s1", a1.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)
	_, _, err = s.Get(ctx, "s2", a3.Ref)
	require.NoError(t, err, "other session intact")

	n, err = s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 0, n, "idempotent")
	n, err = s.DeleteSession(ctx, "never-existed")
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func testValidation(t *testing.T, s domain.ArtifactStore) {
	_, err := s.Put(ctx, "s1", "text/plain", nil, "x", t0)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "data", de.Details[0].Field)

	_, err = s.Put(ctx, "", "", []byte("x"), "x", t0)
	de = domain.As(err)
	require.NotNil(t, de)
	assert.Len(t, de.Details, 2, "session_id and mime")
}

// A named artifact shared across a partition or the app keeps its content
// under a home of the artifacts module's (artifacts.Home: a key no session
// id can be), which the store takes where it takes a session id: puts,
// reads and listings work there as in a session, a home is isolated from
// every session and every other home, deleting a session leaves homes
// alone, and DeleteSession on a home is its delete path.
func testHomes(t *testing.T, s domain.ArtifactStore) {
	vale := "artifacts~rpg~p~vale%2Fnorth"
	app := "artifacts~rpg~app"
	sheet := []byte(`{"name":"Ana","hp":12}`)
	a, err := s.Put(ctx, vale, "application/json", sheet, "a1", t0)
	require.NoError(t, err)
	assert.Equal(t, domain.ArtifactRef(sheet), a.Ref)
	_, err = s.Put(ctx, app, "text/markdown", []byte("# Rules"), "operator:ops", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "application/json", sheet, "a1", t0)
	require.NoError(t, err)

	got, data, err := s.Get(ctx, vale, a.Ref)
	require.NoError(t, err)
	assert.Equal(t, sheet, data)
	assert.Equal(t, "application/json", got.Mime)
	list, err := s.List(ctx, vale)
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, _, err = s.Get(ctx, "artifacts~rpg~p~moor", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "another partition's home: %v", err)

	n, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, _, err = s.Get(ctx, vale, a.Ref)
	require.NoError(t, err, "a session's deletion leaves homes alone")
	list, err = s.List(ctx, app)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	n, err = s.DeleteSession(ctx, vale)
	require.NoError(t, err, "a home is deleted as a session is")
	assert.Equal(t, 1, n)
	_, _, err = s.Get(ctx, vale, a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	list, err = s.List(ctx, app)
	require.NoError(t, err)
	assert.Len(t, list, 1, "another home stays")
}

// Delete removes one artifact of a session and nothing else; one that is
// not there is no error, and a second call is a no-op.
func testDeleteOne(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "s1", "text/plain", []byte("one"), "x", t0)
	require.NoError(t, err)
	b, err := s.Put(ctx, "s1", "text/plain", []byte("two"), "x", t0)
	require.NoError(t, err)
	other, err := s.Put(ctx, "s2", "text/plain", []byte("one"), "x", t0)
	require.NoError(t, err)

	ok, err := s.Delete(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = s.Stat(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = s.Stat(ctx, "s1", b.Ref)
	assert.NoError(t, err, "the other artifact of the session stays")
	_, err = s.Stat(ctx, "s2", other.Ref)
	assert.NoError(t, err, "the same bytes in another session stay")
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, list, 1)

	ok, err = s.Delete(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.False(t, ok, "a second delete is a no-op")
	ok, err = s.Delete(ctx, "nope", "art_nope")
	require.NoError(t, err)
	assert.False(t, ok)
}

// Copy puts the artifact in the destination home under the same ref with its
// bytes and its whole record (mime, description, creator, time) and the
// destination's home; the source stays; a second copy is a no-op that
// returns what is there; another home is untouched.
func testCopy(t *testing.T, s domain.ArtifactStore) {
	data := []byte("a state document")
	a, err := s.Put(ctx, "o", domain.StateMIME, data, "arbor.state", t0)
	require.NoError(t, err)
	require.NoError(t, s.SetDescription(ctx, "o", a.Ref, "described"))
	require.NoError(t, s.Copy(ctx, "o", "f", a.Ref))
	got, err := s.Stat(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, got.Ref)
	assert.Equal(t, "f", got.SessionID)
	assert.Equal(t, domain.StateMIME, got.Mime)
	assert.Equal(t, "described", got.Description)
	assert.Equal(t, "arbor.state", got.CreatedBy)
	assert.Equal(t, t0, got.CreatedAt)
	assert.EqualValues(t, len(data), got.Bytes)
	art, b, err := s.Get(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b)
	assert.Equal(t, got, art)
	_, b, err = s.Get(ctx, "o", a.Ref)
	require.NoError(t, err, "the source stays")
	assert.Equal(t, data, b)

	// the copy is its own: the origin's delete takes nothing from it
	ok, err := s.Delete(ctx, "o", a.Ref)
	require.NoError(t, err)
	require.True(t, ok)
	_, b, err = s.Get(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b, "the copy outlives its source")

	// idempotent: a second copy leaves the destination the source's copy
	_, err = s.Put(ctx, "o", domain.StateMIME, data, "arbor.state", t0)
	require.NoError(t, err)
	require.NoError(t, s.Copy(ctx, "o", "f", a.Ref))
	again, err := s.Stat(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, again.Ref)
	assert.Equal(t, "f", again.SessionID)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Len(t, list, 1)
	list, err = s.List(ctx, "elsewhere")
	require.NoError(t, err)
	assert.Empty(t, list)
}

// A source that holds none is not_found and writes nothing at the
// destination, and a copy needs both homes.
func testCopyMissing(t *testing.T, s domain.ArtifactStore) {
	err := s.Copy(ctx, "o", "f", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	a, err := s.Put(ctx, "other", "text/plain", []byte("elsewhere"), "x", t0)
	require.NoError(t, err)
	err = s.Copy(ctx, "o", "f", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "a ref of another home is not the source's: %v", err)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, list, "nothing written")
	err = s.Copy(ctx, "", "f", a.Ref)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	err = s.Copy(ctx, "o", "", a.Ref)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A done context is refused as unavailable (retryable), and writes nothing.
func testCopyDoneContext(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "o", "text/plain", []byte("kept"), "x", t0)
	require.NoError(t, err)
	done, cancel := context.WithCancel(ctx)
	cancel()
	err = s.Copy(done, "o", "f", a.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.As(err).Retryable)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.NoError(t, s.Copy(ctx, "o", "f", a.Ref), "and succeeds with a live one")
}
