package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A post under an Idempotency-Key is the same write when it is made
// again: the retry of a post that applied, its reply lost, lands nothing
// new and is answered as the first was, with repeated set.
func TestAPostUnderAnIdempotencyKeyRepeated(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	e.deps.PostMessage = usecase.PostMessage{Coord: e.coord, Artifacts: e.arts, Clock: e.clock, IDs: memory.NewIDGen("m")}
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	const path = "/v1/apps/demo/sessions/s1/agents/s1-a1/messages"
	type answer struct {
		MessageID string `json:"message_id"`
		Seq       int64  `json:"seq"`
		Repeated  bool   `json:"repeated"`
	}
	post := func(body any, opts ...reqOpt) (int, answer, string) {
		rec := do(t, h, http.MethodPost, path, body, append([]reqOpt{bearer(tok)}, opts...)...)
		var a answer
		_ = json.Unmarshal(rec.Body.Bytes(), &a)
		return rec.Code, a, rec.Body.String()
	}
	hi := map[string]any{"payload": map[string]any{"text": "hi"}}

	code, first, raw := post(hi, header("Idempotency-Key", "k-1"))
	require.Equal(t, http.StatusAccepted, code, raw)
	assert.False(t, first.Repeated)
	assert.NotContains(t, raw, "repeated", "absent when the message was stored now")

	code, again, raw := post(hi, header("Idempotency-Key", "k-1"))
	assert.Equal(t, http.StatusAccepted, code, "the status of the first attempt")
	assert.True(t, again.Repeated, raw)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	due, err := e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	assert.Len(t, due, 1, "one message")

	code, _, raw = post(map[string]any{"payload": map[string]any{"text": "bye"}}, header("Idempotency-Key", "k-1"))
	assert.Equal(t, http.StatusConflict, code, raw)
	assert.Contains(t, raw, domain.CodeIdempotencyKey)
	assert.Contains(t, raw, `"retryable":false`)

	// no key, no promise: two posts are two messages
	for range 2 {
		code, a, raw := post(hi)
		require.Equal(t, http.StatusAccepted, code, raw)
		assert.False(t, a.Repeated)
	}
	due, err = e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	assert.Len(t, due, 3)
}

func TestAnIdempotencyKeyIsCheckedAtTheEdge(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	e.deps.PostMessage = usecase.PostMessage{Coord: e.coord, Artifacts: e.arts, Clock: e.clock, IDs: memory.NewIDGen("m")}
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	for name, key := range map[string]string{
		"empty":          "",
		"a space":        "two words",
		"non-ASCII":      "café",
		"too long":       strings.Repeat("k", 257),
		"a control char": "a\tb",
	} {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/agents/s1-a1/messages", map[string]any{"payload": map[string]any{"text": "hi"}},
			bearer(tok), func(r *http.Request) { r.Header["Idempotency-Key"] = []string{key} })
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"field":"Idempotency-Key"`, name)
	}
	rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/agents/s1-a1/messages", map[string]any{"payload": map[string]any{"text": "hi"}},
		bearer(tok), func(r *http.Request) { r.Header["Idempotency-Key"] = []string{"a", "b"} })
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a second header: %s", rec.Body.String())
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/agents/s1-a1/messages", map[string]any{"payload": map[string]any{"text": "hi"}},
		bearer(tok), header("Idempotency-Key", strings.Repeat("k", 256)))
	assert.Equal(t, http.StatusAccepted, rec.Code, "256 characters is the longest key: %s", rec.Body.String())
	due, err := e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	assert.Len(t, due, 1, "a refused key landed nothing")
}

// An open takes the key too: the use case derives the session's external
// id from it (a caller's own external_id stays theirs).
func TestAnOpenTakesTheIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	calls := 0
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got, calls = c, calls+1
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots: map[string]string{"root": "a1"}, Existing: c.Key == "k-2"}, nil
	})
	const path = "/v1/apps/demo/ingress/latest/sessions"
	rec := do(t, e.handler(), http.MethodPost, path, `{"external_id":"mine"}`, header("Idempotency-Key", "k-1"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "k-1", got.Key)
	assert.Equal(t, "mine", got.ExternalID)
	rec = do(t, e.handler(), http.MethodPost, path, `{}`, header("Idempotency-Key", "k-2"))
	assert.Equal(t, http.StatusOK, rec.Code, "a key that named a session already: the open's 200")
	rec = do(t, e.handler(), http.MethodPost, path, `{}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Empty(t, got.Key)
	before := calls
	rec = do(t, e.handler(), http.MethodPost, path, `{}`, header("Idempotency-Key", strings.Repeat("k", 257)))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, before, calls)
}
