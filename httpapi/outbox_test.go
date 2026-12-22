package httpapi_test

import (
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// outboxEnv is ledgerEnv with two players at the table and the real
// outbox read; the root has said hello for all and whispered to p2.
func outboxEnv(t *testing.T) *env {
	t.Helper()
	e, _ := ledgerEnv(t)
	e.deps.ReadOutbox = usecase.ReadOutbox{Coord: e.coord}
	for _, s := range []string{"ana", "bo"} {
		_, err := e.coord.JoinParticipant(ctx, "s1", domain.Participant{Role: "player", Subject: s, Audience: "player", JoinedAt: t0}, 0)
		require.NoError(t, err)
	}
	ag, err := e.coord.GetAgent(ctx, "s1-a1")
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", ag.Epoch))
	c, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true,
		Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"for bo only"}`), For: domain.ForParticipant("p2")}}}}, t0.Add(time.Minute)))
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", c.Agent.Epoch))
	return e
}

// GET /v1/apps/{app}/sessions/{id}/outbox: what a participant reads, from the first
// entry, paged by position; a whisper is its addressee's alone.
func TestReadOutboxWireShapeAndPaging(t *testing.T) {
	e := outboxEnv(t)
	h := e.handler()
	ana := e.token(t, "ana", "player", domain.ScopeSessionsRead)
	bo := e.token(t, "bo", "player", domain.ScopeSessionsRead)

	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox", nil, bearer(ana))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Entries []map[string]json.RawMessage `json:"entries"`
		Next    struct {
			After int64 `json:"after"`
		} `json:"next"`
		More bool `json:"more"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	var kinds []string
	for _, e := range page.Entries {
		var entry, kind string
		_ = json.Unmarshal(e["entry"], &entry)
		_ = json.Unmarshal(e["kind"], &kind)
		kinds = append(kinds, entry+":"+kind)
	}
	assert.Equal(t, []string{"posted:user_msg", "emitted:reply", "fact:participant_joined", "fact:participant_joined"}, kinds,
		"the post, the reply for all, who joined; never bo's whisper")
	assert.NotContains(t, rec.Body.String(), "for bo only")
	assert.JSONEq(t, `"s1-a1"`, string(page.Entries[1]["agent"]))
	assert.JSONEq(t, `{"text":"hello"}`, string(page.Entries[1]["payload"]))
	assert.False(t, page.More)
	require.NotZero(t, page.Next.After)

	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox", nil, bearer(bo))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "for bo only", "the whisper is bo's")
	assert.Contains(t, rec.Body.String(), `"for":"participant:p2"`)

	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox?limit=1", nil, bearer(ana))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	require.Len(t, page.Entries, 1)
	assert.True(t, page.More, "a full page: more may follow")
	first := page.Next.After
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox?after="+strconv.FormatInt(first, 10), nil, bearer(ana))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Len(t, page.Entries, 3, "resumed past the cursor")

	for _, q := range []string{"?after=x", "?limit=5000", "?follow=maybe"} {
		rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox"+q, nil, bearer(ana))
		assert.Equal(t, http.StatusBadRequest, rec.Code, q)
	}
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/outbox", nil, bearer(e.token(t, "zed", "player", domain.ScopeSessionsRead)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "a stranger to the session")
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, bearer(ana))
	assert.Equal(t, http.StatusForbidden, rec.Code, "the ledger is not a participant's: %s", rec.Body.String())
}

// ?follow=true continues the same read live: an entry frame per entry,
// id its position, and what lands later.
func TestReadOutboxFollows(t *testing.T) {
	e := outboxEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	ana := e.token(t, "ana", "player", domain.ScopeSessionsRead)

	sse := openSSE(t, srv, "/v1/apps/demo/sessions/s1/outbox?follow=true&poll=50ms", ana)
	require.Equal(t, http.StatusOK, sse.resp.StatusCode)
	var frames []string
	for len(frames) < 4 {
		frames = append(frames, sse.next(t))
	}
	assert.Contains(t, frames[0], "event: entry")
	assert.Contains(t, frames[0], `"kind":"user_msg"`)
	for _, f := range frames {
		assert.NotContains(t, f, "for bo only")
	}

	_, _, err := e.coord.InsertMessage(ctx, domain.Message{ID: "m9", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"later"}`), DeliverAt: t0, CreatedAt: t0}, t0.Add(2*time.Minute))
	require.NoError(t, err)
	for i := 0; ; i++ {
		require.Less(t, i, 10, "the later post never arrived")
		if f := sse.next(t); strings.Contains(f, "later") {
			assert.Contains(t, f, "event: entry")
			assert.Contains(t, f, "id: ")
			break
		}
	}
}
