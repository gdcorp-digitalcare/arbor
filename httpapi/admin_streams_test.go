package httpapi_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// GET /v1/admin/sessions/{id}/streams is an operator's read of a session's
// streams beside its ledger, with the follows open on it: the root's reply
// is in the backlog and its stream holds nothing, so it is behind; a tail
// is open. A participant is refused; a node without the read answers 503.
func TestReadSessionStreamsRoute(t *testing.T) {
	e, follows, srv, _, tok := followsEnv(t)
	e.deps.ReadSessionStreams = usecase.ReadSessionStreams{Coord: e.coord, Ephemeral: e.eph, Clock: e.clock, Followers: follows.Of}
	openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	armed(t, e, domain.OutboxStreamKey("s1", "s1-a1")) // its first read made
	backlog, err := e.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, backlog, 1)
	pos := backlog[0].Pos
	op := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/streams", nil, bearer(op))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"session":"s1","at":"2026-09-13T12:00:00Z","streams":[{"actor_id":"s1-a1","binding":"s1-a1:stream","stream":{"length":0},
		"position":0,"delivered":0,"backlog":{"rows":1,"oldest_at":"2026-09-13T12:00:01Z","highest":`+strconv.FormatInt(pos, 10)+`},"ledger_highest":`+strconv.FormatInt(pos, 10)+`,"behind":true}],
		"followers":[{"kind":"tail","session_id":"s1","actor_id":"s1-a1","cursor":"0-0","opened_at":"2026-09-13T12:00:00Z","reads":1}]}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/nope/streams", nil, bearer(op))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	player := e.token(t, "ana", domain.Audience("player"), domain.ScopeSessionsRead)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/streams", nil, bearer(player))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	e.deps.ReadSessionStreams = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/streams", nil, bearer(op))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
