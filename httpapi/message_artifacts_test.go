package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A user message may reference artifacts of its session by ref
// (payload.artifacts): each must name one the caller may read in the
// session's artifact store, else the post is not_found.artifact and nothing
// lands; a good one is stored with the refs. A ref list that is not a list
// of strings is refused as invalid.
func TestUserMessageReferencesArtifacts(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	e.seedUploadSession(t, "s2", grant("alice", domain.ActionPost, domain.ActionRead))
	e.deps.PostMessage = usecase.PostMessage{Coord: e.coord, Artifacts: e.arts, Clock: e.clock, IDs: memory.NewIDGen("m")}
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)

	mine, err := e.arts.Put(ctx, "s1", "text/plain", []byte("the brief"), "alice", t0)
	require.NoError(t, err)
	theirs, err := e.arts.Put(ctx, "s2", "text/plain", []byte("another session's"), "alice", t0)
	require.NoError(t, err)
	post := func(artifacts any) *http.Response {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/agents/s1-a1/messages",
			map[string]any{"kind": "user_msg", "payload": map[string]any{"text": "read this", "artifacts": artifacts}}, bearer(tok))
		return rec.Result()
	}

	for name, refs := range map[string]any{
		"unknown ref":              []string{"art_nope"},
		"another session's":        []string{theirs.Ref},
		"one good and one unknown": []string{mine.Ref, "art_nope"},
	} {
		res := post(refs)
		assert.Equal(t, http.StatusNotFound, res.StatusCode, name)
		var env struct{ Code string }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&env))
		assert.Equal(t, "not_found.artifact", env.Code, name)
	}
	for name, refs := range map[string]any{"not a list": "art_x", "not strings": []int{1}, "an empty ref": []string{""}} {
		assert.Equal(t, http.StatusBadRequest, post(refs).StatusCode, name)
	}
	due, err := e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	assert.Empty(t, due, "a refused post lands nothing")

	res := post([]string{mine.Ref})
	require.Equal(t, http.StatusAccepted, res.StatusCode)
	due, err = e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	require.Len(t, due, 1)
	var payload struct {
		Text      string   `json:"text"`
		Artifacts []string `json:"artifacts"`
	}
	require.NoError(t, json.Unmarshal(due[0].Payload, &payload))
	assert.Equal(t, "read this", payload.Text)
	assert.Equal(t, []string{mine.Ref}, payload.Artifacts, "stored with the refs")
}
