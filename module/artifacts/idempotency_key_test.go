package artifacts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/artifacts"
)

// The write route reads the Idempotency-Key as every keyed route does
// (domain.CheckIdempotencyKey): a key that is not 1 to 256 visible ASCII
// characters is req.invalid.params, field Idempotency-Key, and writes
// nothing.
func TestTheWriteRouteChecksTheIdempotencyKey(t *testing.T) {
	f := newFixture(t)
	raw, err := f.m.Declare([]byte(rpgDecl))
	require.NoError(t, err)
	gm := participant("gm-1", "p1", "gm", "artifacts.*").Edge
	put := func(keys ...string) error {
		rt, vals, ok := module.Match(f.m, http.MethodPut, "/items/lore/mill")
		require.True(t, ok)
		r := httptest.NewRequest(http.MethodPut, "/x/items/lore/mill", strings.NewReader("an old mill"))
		r.Header["Idempotency-Key"] = keys
		return module.Serve(httptest.NewRecorder(), r, rt, vals, module.Request{Scope: vale, Caller: gm, Declared: raw})
	}
	for name, keys := range map[string][]string{"empty": {""}, "a space": {"a b"}, "too long": {strings.Repeat("k", 257)}, "twice": {"a", "b"}} {
		err := put(keys...)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
		require.NotEmpty(t, domain.As(err).Details, name)
		assert.Equal(t, "Idempotency-Key", domain.As(err).Details[0].Field, name)
	}
	assert.NoError(t, put("k-1"))
	assert.NoError(t, put(), "no key, no promise")
}

// A retried call id on the route is the first write's repeat only when its
// request is the same: the same body answers the stored version, replayed;
// another content, mime, or a delete against a write is refused as a post
// with another body is (conflict.idempotency_key), and stores nothing. The
// agent tool's replay stays as it was.
func TestARetriedCallIDWithOtherContentIsRefusedOnTheRoute(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	gm := participant("gm-1", "p1", "gm", "artifacts.*")
	acc := at(d, gm, vale)
	first, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "handout", Name: "map", Content: []byte("v1"), Mime: "text/plain", CallID: "k-1"})
	require.NoError(t, err)
	require.True(t, first.Stored())

	same, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "handout", Name: "map", Content: []byte("v1"), Mime: "text/plain", CallID: "k-1"})
	require.NoError(t, err)
	assert.True(t, same.Replayed)
	assert.Equal(t, first.Version.Version, same.Version.Version)

	for name, w := range map[string]artifacts.Write{
		"content": {Kind: "handout", Name: "map", Content: []byte("v2"), Mime: "text/plain", CallID: "k-1"},
		"mime":    {Kind: "handout", Name: "map", Content: []byte("v1"), Mime: "text/markdown", CallID: "k-1"},
		"delete":  {Kind: "handout", Name: "map", Delete: true, CallID: "k-1"},
	} {
		_, err := f.m.Write(ctx, acc, w)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%s: %v", name, err)
		assert.Contains(t, domain.As(err).Reason, "k-1", name)
	}
	all, err := f.m.Versions(ctx, acc, "handout", "map", "")
	require.NoError(t, err)
	assert.Len(t, all, 1, "the refusals stored nothing")

	// a delete retried is the same; a write retried under a delete's id is not
	del, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "handout", Name: "map", Delete: true, CallID: "k-2"})
	require.NoError(t, err)
	again, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "handout", Name: "map", Delete: true, CallID: "k-2"})
	require.NoError(t, err)
	assert.Equal(t, del.Version.Version, again.Version.Version)
	_, err = f.m.Write(ctx, acc, artifacts.Write{Kind: "handout", Name: "map", Content: []byte("v1"), CallID: "k-2"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)

	// a patch retried: the same patch replays, another is refused
	_, err = f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren","harm":1}`)})
	require.NoError(t, err)
	p1, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":2}`), CallID: "k-3"})
	require.NoError(t, err)
	require.True(t, p1.Stored())
	p2, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{ "harm": 2 }`), CallID: "k-3"})
	require.NoError(t, err)
	assert.True(t, p2.Replayed)
	_, err = f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":3}`), CallID: "k-3"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
}

func TestARetriedCallIDWithOtherContentReplaysForAnAgentTool(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	table := agentCaller("a1", "table", []string{"lore"}, []string{"lore"})
	acc := at(d, table, vale)
	first, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("v1"), CallID: "tool:c1"})
	require.NoError(t, err)
	require.True(t, first.Stored())
	again, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("other"), CallID: "tool:c1"})
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Version.Version, again.Version.Version)
}

// A structured kind keeps the body as it was sent (checked, never
// rewritten), so a retry byte for byte replays, and another value is refused.
func TestARetriedStructuredWriteReplaysByteForByte(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	acc := at(d, participant("gm-1", "p1", "gm", "artifacts.*"), vale)
	body := []byte("{ \"name\" : \"Wren\",\n  \"harm\": 1.0 ,  \"extra\":[1, 2] }")
	first, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Content: body, CallID: "k-s"})
	require.NoError(t, err)
	require.True(t, first.Stored())
	again, err := f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Content: body, CallID: "k-s"})
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Version.Version, again.Version.Version)
	_, err = f.m.Write(ctx, acc, artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren","harm":2}`), CallID: "k-s"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
	all, err := f.m.Versions(ctx, acc, "sheet", "wren", "")
	require.NoError(t, err)
	assert.Len(t, all, 1)
}
