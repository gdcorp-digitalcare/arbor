package httpapi_test

import (
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ledgerEnv wires the real ReadLedger over the memory store, with a session
// whose exposed root has spoken once.
func ledgerEnv(t *testing.T) (*env, int64) {
	t.Helper()
	e := newEnv(t)
	e.deps.ReadLedger = usecase.ReadLedger{Coord: e.coord}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{"secret":1}`)}, Status: domain.SessionRunning, Labels: map[string]string{"channel": "web"}, CreatedAt: t0,
		// the gate of the one exposed root, as an open makes it (usecase.participantGrants): the players' post and tail on it
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "player"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "s1-a1"}}}
	root := domain.Agent{ID: "s1-a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/chat"}`)}, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	seq, _, err := e.coord.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"hi"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)
	c, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	usage, cost := domain.Usage{Input: 3, Output: 2}, domain.Cost{Priced: true, Total: 40, Source: domain.CostFromSheet}
	// the model call's accounting and its exchange record ride on its item;
	// the step's meter is its counters
	reply := domain.AssistantText("hello")
	reply.Arbor = &domain.ItemMeta{Served: &domain.Served{Model: "fake-1"}, Usage: &usage, Cost: &cost, Exchange: "art_ex1"}
	recorded, _ := json.Marshal([]domain.Item{reply})
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: recorded, Consumed: []int64{seq}, Meter: domain.ModelMeter(usage, cost), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(`{"text":"hello"}`)})}, Done: true}}, t0.Add(time.Second)))
	return e, seq
}

func TestReadLedgerOneRead(t *testing.T) {
	e, seq := ledgerEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Session struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"session"`
		Agents []struct {
			ID          string       `json:"id"`
			LeaseHolder string       `json:"lease_holder"`
			Subtree     domain.Meter `json:"subtree"`
		} `json:"agents"`
		Entries []struct {
			Pos     int64           `json:"pos"`
			Entry   string          `json:"entry"`
			Kind    string          `json:"kind"`
			ToAgent string          `json:"to_agent"`
			Seq     int64           `json:"seq"`
			Payload json.RawMessage `json:"payload"`
			Step    *struct {
				AgentID string `json:"agent_id"`
				Step    int    `json:"step"`
				Final   bool   `json:"final"`
			} `json:"step"`
		} `json:"entries"`
		Steps []struct {
			AgentID string          `json:"agent_id"`
			Step    int             `json:"step"`
			Entries json.RawMessage `json:"entries"`
			Cost    *struct {
				LLMMicros int64 `json:"llm_micros"`
				Calls     []struct {
					Kind     string `json:"kind"`
					Exchange string `json:"exchange"`
				} `json:"calls"`
			} `json:"cost"`
			Final       bool      `json:"final"`
			CommittedAt time.Time `json:"committed_at"`
		} `json:"steps"`
		Next struct {
			After int64 `json:"after"`
		} `json:"next"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, "s1", body.Session.ID)
	require.Len(t, body.Agents, 1)
	assert.Equal(t, "node-a", body.Agents[0].LeaseHolder)
	assert.EqualValues(t, 40, body.Agents[0].Subtree.Get(domain.CounterCostMicros))
	// the message, its consumption, the step that processed it, and the
	// reply, in ledger order: the step comes after what it consumed and
	// before what it caused (the agent's own index order).
	require.Len(t, body.Entries, 4)
	assert.Equal(t, []string{"message", "processed", "step", "outbox"},
		[]string{body.Entries[0].Entry, body.Entries[1].Entry, body.Entries[2].Entry, body.Entries[3].Entry})
	assert.Equal(t, "user_msg", body.Entries[0].Kind)
	assert.Equal(t, seq, body.Entries[0].Seq)
	assert.JSONEq(t, `{"text":"hi"}`, string(body.Entries[0].Payload))
	assert.Equal(t, "reply", body.Entries[3].Kind)
	require.NotNil(t, body.Entries[2].Step, "the step entry carries the step itself")
	assert.Equal(t, "s1-a1", body.Entries[2].Step.AgentID)
	assert.True(t, body.Entries[2].Step.Final)
	require.Len(t, body.Steps, 1)
	assert.Equal(t, "s1-a1", body.Steps[0].AgentID)
	assert.True(t, body.Steps[0].Final)
	require.NotNil(t, body.Steps[0].Cost)
	assert.EqualValues(t, 40, body.Steps[0].Cost.LLMMicros)
	require.Len(t, body.Steps[0].Cost.Calls, 1)
	assert.Equal(t, "art_ex1", body.Steps[0].Cost.Calls[0].Exchange, "a model call names its exchange record")
	assert.Contains(t, string(body.Steps[0].Entries), `"hello"`)
	assert.Equal(t, body.Entries[3].Pos, body.Next.After, "the cursor is the last position read")

	// asking again from the cursor yields nothing new
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger?after="+jsonNum(body.Next.After), nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var again struct {
		Entries []json.RawMessage `json:"entries"`
		Steps   []json.RawMessage `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &again))
	assert.Empty(t, again.Entries)
	assert.Empty(t, again.Steps)

	// shape errors and the operator scope
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger?after=x", nil, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger?poll=1ms&follow=true", nil, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, "poll below the floor")
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusForbidden, rec.Code)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/nope/ledger", nil, bearer(tok))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// A tool call whose retry made more than one attempt shows them on the
// step's call in the ledger view (tasks item 9): each with its number, time,
// duration and error; the call's own result is the last attempt's.
func TestReadLedgerCarriesAToolCallsAttempts(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadLedger = usecase.ReadLedger{Coord: e.coord}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "s1-a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	seq, _, err := e.coord.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"hi"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)
	c, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	cost := domain.Unpriced()
	res := domain.FunctionResult("call_1", "fetch_order", `{"ok":true}`)
	res.Arbor = &domain.ItemMeta{Cost: &cost, Attempts: []domain.ToolAttempt{
		{N: 1, At: t0, DurationMS: 30, Code: "unavailable.http_timeout", Reason: "the call did not finish within its timeout", Retryable: true},
		{N: 2, At: t0.Add(time.Second), DurationMS: 20},
	}}
	recorded, _ := json.Marshal([]domain.Item{domain.FunctionCall("call_1", "fetch_order", `{}`), res})
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: recorded, Consumed: []int64{seq}, Meter: domain.ToolMeter(cost), Done: true}}, t0.Add(2*time.Second)))

	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Steps []struct {
			Cost *struct {
				Calls []struct {
					Kind     string               `json:"kind"`
					Name     string               `json:"name"`
					Attempts []domain.ToolAttempt `json:"attempts"`
				} `json:"calls"`
			} `json:"cost"`
		} `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.Len(t, body.Steps, 1)
	require.NotNil(t, body.Steps[0].Cost)
	require.Len(t, body.Steps[0].Cost.Calls, 1)
	call := body.Steps[0].Cost.Calls[0]
	assert.Equal(t, "tool", call.Kind)
	assert.Equal(t, "fetch_order", call.Name)
	assert.Equal(t, res.Arbor.Attempts, call.Attempts)
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A follower sees the session and its agents first, then what happens:
// ledger rows, steps, agent changes, and streamed deltas of exposed agents.
func TestReadLedgerFollows(t *testing.T) {
	e, _ := ledgerEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Equal(t, "text/event-stream", c.resp.Header.Get("Content-Type"))

	first := c.next(t)
	assert.Contains(t, first, "event: session")
	assert.Contains(t, first, `"id":"s1"`)
	assert.NotContains(t, first, "secret", "a session frame carries no params")
	agent := c.next(t)
	assert.Contains(t, agent, "event: agent")
	assert.Contains(t, agent, `"lease_holder":"node-a"`)
	// the four ledger rows (the message, its consumption, the step that
	// processed it, and the reply), rows alone: the step is its row's
	// `step` field, no frame of its own
	for i, entry := range []string{"message", "processed", "step", "outbox"} {
		f := c.next(t)
		assert.Contains(t, f, "event: ledger", "frame %d: %s", i, f)
		assert.Contains(t, f, "id: ")
		assert.Contains(t, f, `"entry":"`+entry+`"`, "frame %d: %s", i, f)
	}

	// what happens next arrives: a delta, then a new message
	_, err := e.eph.AppendStream(ctx, domain.DeltaStreamKey("s1", "s1-a1"), nil, map[string]string{domain.StreamFieldText: "wel"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: delta\ndata: {\"agent_id\":\"s1-a1\",\"text\":\"wel\"}", c.next(t))
	// the runtime stamps each delta with its turn; the frame carries it so a
	// viewer can key its live row by turn
	_, err = e.eph.AppendStream(ctx, domain.DeltaStreamKey("s1", "s1-a1"), nil, map[string]string{domain.StreamFieldText: "come", domain.StreamFieldEpoch: "3"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: delta\ndata: {\"agent_id\":\"s1-a1\",\"epoch\":3,\"text\":\"come\"}", c.next(t))
	// a tool's progress on the same stream is its own frame, named by agent and turn
	_, err = e.eph.AppendStream(ctx, domain.DeltaStreamKey("s1", "s1-a1"), nil, map[string]string{domain.StreamFieldKind: domain.StreamKindToolProgress,
		domain.StreamFieldPayload: `{"call_id":"c1","tool":"search","text":"looking"}`, domain.StreamFieldEpoch: "3"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: tool_progress\ndata: {\"agent_id\":\"s1-a1\",\"epoch\":3,\"call_id\":\"c1\",\"tool\":\"search\",\"text\":\"looking\"}", c.next(t))
	_, _, err = e.coord.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"again"}`), DeliverAt: t0, CreatedAt: t0.Add(2 * time.Second)}, t0.Add(2*time.Second))
	require.NoError(t, err)
	f := c.next(t)
	assert.Contains(t, f, "event: ledger")
	assert.Contains(t, f, `"text":"again"`)

	// the lease is released: the agent frame comes again
	ag, err := e.coord.GetAgent(ctx, "s1-a1")
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", ag.Epoch))
	f = c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.NotContains(t, f, "lease_holder")
}

// A participant join made elsewhere (not the follower's own mutation) is
// not a status change, so the old rule never re-sent the session frame and
// an open page never learned who joined. The follow stream now re-sends
// `session` on a join too, carrying the participant.
func TestReadLedgerFollowsCarriesAParticipantJoin(t *testing.T) {
	e, _ := ledgerEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)

	first := c.next(t)
	assert.Contains(t, first, "event: session")
	assert.NotContains(t, first, "watcher", "nobody has joined yet")
	assert.Contains(t, c.next(t), "event: agent")
	for range 4 { // the message, its consumption, the step's row, the reply
		assert.Contains(t, c.next(t), "event: ledger")
	}

	_, err := e.coord.JoinParticipant(ctx, "s1", domain.Participant{Role: "watcher", Subject: "bob", Audience: domain.AudienceEmployee, JoinedAt: e.clock.Now()}, 0)
	require.NoError(t, err)

	// the session frame (computed from this same poll) comes first, carrying
	// the new participant, although status did not change; the ledger row
	// that caused it follows.
	f := c.next(t)
	assert.Contains(t, f, "event: session")
	assert.Contains(t, f, "watcher")
	assert.Contains(t, f, "bob")
	f = c.next(t)
	assert.Contains(t, f, "event: ledger")
	assert.Contains(t, f, "participant_joined")
}

// A follower is sent an agent's frame again when what the agent holds
// changes (a call held, a hold answered), and not when a step commits and
// the held calls are the same (console ask S20).
func TestReadLedgerFollowResendsAnAgentWhenWhatItHoldsChanges(t *testing.T) {
	e, _ := ledgerEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	// a second turn is running: the lease released, a message in, the agent claimed again
	ag, err := e.coord.GetAgent(ctx, "s1-a1")
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", ag.Epoch))
	_, _, err = e.coord.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"again"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)
	cl, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	ag = cl.Agent
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Contains(t, c.next(t), "event: session")
	assert.Contains(t, c.next(t), "event: agent")
	for f := ""; !strings.Contains(f, `"text":"again"`); { // everything already in the ledger
		f = c.next(t)
		require.NotContains(t, f, "event: agent")
	}

	commit := func(step int, state json.RawMessage, at time.Duration) {
		t.Helper()
		require.NoError(t, coordtest.CommitStamped(ctx, e.coord, nil, domain.StepCommit{AgentID: "s1-a1", Epoch: ag.Epoch, Step: step, Node: "node-a",
			Out: domain.Step{Recorded: json.RawMessage(`[]`), State: state, Projection: domain.ProjectAgent(state)}}, t0.Add(at)))
	}
	// the step drains its own frame: the ledger frame of its row
	drain := func() {
		t.Helper()
		f := c.next(t)
		assert.Contains(t, f, "event: ledger")
		assert.Contains(t, f, `"entry":"step"`)
	}
	held := func(ids ...string) json.RawMessage {
		calls := []domain.HeldCall{}
		for _, id := range ids {
			calls = append(calls, domain.HeldCall{CallID: id, Tool: "pick", Reason: domain.HoldClient, RequestedAt: t0, ExpiresAt: t0.Add(time.Hour)})
		}
		return domain.WithHeld(json.RawMessage(`{}`), &domain.HoldState{Calls: calls})
	}

	// a call held: the agent frame comes, carrying it, before the step's row
	commit(1, held("c1"), 2*time.Second)
	f := c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.Contains(t, f, `"call_id":"c1"`)
	drain()

	// a step that leaves the held calls as they were: no agent frame
	commit(2, held("c1"), 3*time.Second)
	drain()

	// the hold answered and the call out of the state: the agent frame again, without it
	commit(3, json.RawMessage(`{}`), 4*time.Second)
	f = c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.NotContains(t, f, "call_id")
	drain()
}

func TestReadLedgerFollowResendsAnAgentWhenReceivingFlips(t *testing.T) {
	e, _ := ledgerEnv(t)
	// a second turn: a message in and the agent claimed, its lease a minute from t0+1s
	_, _, err := e.coord.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"again"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)
	ag, err := e.coord.GetAgent(ctx, "s1-a1")
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", ag.Epoch))
	_, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Contains(t, c.next(t), "event: session")
	f := c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.Contains(t, f, `"receiving":true`)
	for f = ""; !strings.Contains(f, `"text":"again"`); { // everything already in the ledger
		f = c.next(t)
		require.NotContains(t, f, "event: agent")
	}

	// the lease lapses on a node that commits nothing: the clock passes its expiry
	e.clock.Advance(2 * time.Minute)
	f = c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.Contains(t, f, `"receiving":false`)

	// a claim taken before any step commits: the frame again, receiving
	cl, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-b", time.Minute, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	f = c.next(t)
	assert.Contains(t, f, "event: agent")
	assert.Contains(t, f, `"receiving":true`)

	// nothing flips inside the lease: the step's row comes, no agent frame
	e.clock.Advance(10 * time.Second)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, nil, domain.StepCommit{AgentID: "s1-a1", Epoch: cl.Agent.Epoch, Step: 1, Node: "node-b",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), State: json.RawMessage(`{}`)}}, e.clock.Now()))
	f = c.next(t)
	assert.Contains(t, f, "event: ledger")
	assert.Contains(t, f, `"entry":"step"`)
}
