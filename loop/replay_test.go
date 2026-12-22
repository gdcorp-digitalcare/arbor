package loop_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/exchange"
	"github.com/loaapp/arbor/store/memory"
)

// The replay (model.md §2.12 "Intercepts", recorded): a fork whose model row is
// recorded answers its model calls from its origin's exchanges until the
// first request the record does not hold.

// replayHarness is a harness whose model calls are recorded as exchanges
// (the artifact sink) and read back (the reader) over one artifact store.
func replayHarness(t *testing.T) (*harness, *memory.ArtifactStore) {
	t.Helper()
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) {
		c.Artifacts = arts
		c.Exchanges = exchange.NewArtifactSink(arts, memory.NewClock(t0))
		c.ExchangeRecords = exchange.NewReader(arts)
	})
	h.ses.EntryAgent = h.agent.ID
	return h, arts
}

// recordOrigin runs one turn of the harness's session on text, then moves
// the exchanges it recorded to session s0, the origin the fork names.
func recordOrigin(t *testing.T, h *harness, arts *memory.ArtifactStore, text, answer string) string {
	t.Helper()
	ctx := context.Background()
	h.gw.plan = []reply{{text: answer, usage: domain.Usage{Input: 40, Output: 4}, cost: domain.Cost{Priced: true, Total: 900}}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"`+text+`"}`)})))
	xs, err := exchange.NewReader(arts).SessionExchanges(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, xs, 1)
	for _, x := range xs {
		_, data, err := arts.Get(ctx, "s1", x.Ref)
		require.NoError(t, err)
		_, err = arts.Put(ctx, "s0", domain.ExchangeMIME, data, exchange.CreatedBy, t0)
		require.NoError(t, err)
		_, err = arts.Delete(ctx, "s1", x.Ref)
		require.NoError(t, err)
	}
	h.checkpoints = nil
	return xs[0].Ref
}

func ownExchanges(t *testing.T, arts *memory.ArtifactStore) []domain.Exchange {
	t.Helper()
	xs, err := exchange.NewReader(arts).SessionExchanges(context.Background(), "s1")
	require.NoError(t, err)
	return xs
}

// A request the origin made is answered with the recorded response and
// usage, at zero cost; no provider is asked, and the fork's exchange is
// marked replayed, naming the one it came from.
func TestReplayAnswersARecordedRequestAtZeroCost(t *testing.T) {
	h, arts := replayHarness(t)
	ref := recordOrigin(t, h, arts, "hi", "hello there")
	asked := len(h.gw.requests())

	h.replayParams(`{"from":"s0","at":1}`, `[{"cutpoint":"model","mode":"recorded"}]`)
	h.gw.plan = []reply{{text: "a live answer"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))

	assert.Len(t, h.gw.requests(), asked, "no provider was asked")
	assert.Equal(t, "hello there", res.Reply)
	require.NotEmpty(t, h.checkpoints)
	m := h.checkpoints[0].meter
	assert.Equal(t, int64(1), m.Get(domain.CounterModelCalls))
	assert.Zero(t, m.Get(domain.CounterCostMicros), "a replayed call costs nothing")
	assert.Zero(t, m.Get(domain.CounterUnpricedCalls), "and is priced at zero, not unknown")
	assert.Equal(t, int64(40), m.Get(domain.CounterTokensIn), "the recorded usage")
	own := ownExchanges(t, arts)
	require.Len(t, own, 1)
	assert.True(t, own[0].Replayed)
	assert.Equal(t, ref, own[0].ReplayOf)
	assert.Empty(t, h.events(domain.LedgerEventReplayBranched))
}

// The first request the record does not hold is the branch point: the
// fact names the nearest recorded request and what differed, a root's
// outbox shows it, and the call (and every one after it) answers live.
func TestReplayBranchesAtTheFirstMissAndAnswersLive(t *testing.T) {
	h, arts := replayHarness(t)
	ref := recordOrigin(t, h, arts, "hi", "hello there")
	asked := len(h.gw.requests())

	h.replayParams(`{"from":"s0","at":1}`, `[{"cutpoint":"model","mode":"recorded"}]`)
	h.gw.plan = []reply{{text: "a live answer"}}
	res := h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"something else"}`)})))

	assert.Len(t, h.gw.requests(), asked+1, "answered live")
	assert.Equal(t, "a live answer", res.Reply)
	evs := eventsOfKind(h.coordEvents(t), domain.LedgerEventReplayBranched)
	require.Len(t, evs, 1, "the fact is in the fork's ledger")
	var b domain.ReplayBranch
	require.NoError(t, json.Unmarshal(evs[0].Payload, &b))
	assert.Equal(t, ref, b.Exchange, "the nearest recorded request")
	assert.Equal(t, []string{domain.ReplayPartItems}, b.Diff)
	assert.Equal(t, 0, b.Item, "the first item differed")
	assert.Equal(t, "a1", b.Agent)
	assert.Equal(t, "front", b.Definition)
	assert.False(t, b.Strict)
	shown := false
	for _, s := range res.Send {
		shown = shown || s.To == domain.ToOutside && s.Type == domain.LedgerEventReplayBranched
	}
	assert.True(t, shown, "the root's outbox shows the branch")
	assert.False(t, ownExchanges(t, arts)[0].Replayed)

	// the session has branched: a request the record holds is live now
	h.checkpoints = nil
	h.gw.plan = []reply{{text: "live again"}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.Equal(t, "live again", res.Reply)
	assert.Len(t, h.gw.requests(), asked+2)
}

// A strict replay ends at its branch point: no provider is asked, the
// branch is recorded, the session's outcome is replay_branched and the
// root terminates itself.
func TestReplayStrictEndsTheForkAtItsBranchPoint(t *testing.T) {
	h, arts := replayHarness(t)
	recordOrigin(t, h, arts, "hi", "hello there")
	asked := len(h.gw.requests())

	h.replayParams(`{"from":"s0","at":1}`, `[{"cutpoint":"model","mode":"recorded","strict":true}]`)
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"something else"}`)})))

	assert.Len(t, h.gw.requests(), asked, "nothing answered live")
	assert.Empty(t, res.Reply)
	var outcome *domain.Outcome
	terminated := false
	for _, s := range res.Send {
		switch {
		case s.Type == domain.KindOutcome:
			var o domain.Outcome
			require.NoError(t, json.Unmarshal(s.Body, &o))
			outcome = &o
		case s.Type == string(domain.KindTerminate) && s.To == domain.Address("a1"):
			terminated = true
		}
	}
	require.NotNil(t, outcome)
	assert.Equal(t, domain.EndReasonReplayBranched, outcome.EndReason)
	assert.Equal(t, domain.OutcomeFailed, outcome.Status)
	assert.True(t, terminated, "the root ends itself, and the session with it")
	branch := append(h.events(domain.LedgerEventReplayBranched), domain.SentEvents(res.Send)...)
	found := false
	for _, e := range branch {
		if e.Kind == domain.LedgerEventReplayBranched {
			var b domain.ReplayBranch
			require.NoError(t, json.Unmarshal(e.Payload, &b))
			found = b.Strict
		}
	}
	assert.True(t, found, "the strict branch is recorded")
}

// The matcher compares what was asked: the stream flag, item ids and
// accounting, timestamps and ids (numbered by first appearance) do not
// count; the instructions, the items, the tools and the options do.
func TestReplayMatcherCanonicalizesVolatileFields(t *testing.T) {
	call := func(id string) domain.Item {
		it := domain.FunctionCall(id, "lookup", `{"session":"`+id+`-00000000-0000-4000-8000-000000000001","b":1, "a":2}`)
		it.ID = "item-" + id
		return it
	}
	result := func(id string) domain.Item {
		return domain.FunctionResult(id, "lookup", `{"at":"2026-10-11T10:00:00Z"}`)
	}
	user := domain.UserText("look it up")
	user.Arbor = &domain.ItemMeta{Seq: 7, Kind: "user_msg"}
	recorded := model.Request{Model: "m", Instructions: "Be brief.", Stream: true, Items: []domain.Item{user, call("call_1"), result("call_1")},
		Tools: []model.Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	user2 := domain.UserText("look it up")
	user2.Arbor = &domain.ItemMeta{Seq: 99, Kind: "user_msg"}
	c2 := domain.FunctionCall("a1:3:1:0", "lookup", `{"a":2,"b":1,"session":"a1:3:1:0-11111111-2222-4333-8444-555555555555"}`)
	r2 := domain.FunctionResult("a1:3:1:0", "lookup", `{"at":"2026-10-12T08:30:00.25Z"}`)
	fork := model.Request{Model: "m", Instructions: "Be brief.", Stream: false, Items: []domain.Item{user2, c2, r2},
		Tools: []model.Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	parts, item := loop.ReplayDiff(fork, recorded, "generate", "generate")
	assert.Empty(t, parts, "only volatile fields differ")
	assert.Equal(t, -1, item)

	changed := fork
	changed.Instructions = "Be thorough."
	parts, _ = loop.ReplayDiff(changed, recorded, "generate", "generate")
	assert.Equal(t, []string{domain.ReplayPartInstructions}, parts)

	changed = fork
	changed.Items = []domain.Item{user2, c2, domain.FunctionResult("a1:3:1:0", "lookup", `{"at":"2026-10-12T08:30:00Z","n":2}`)}
	parts, item = loop.ReplayDiff(changed, recorded, "generate", "generate")
	assert.Equal(t, []string{domain.ReplayPartItems}, parts)
	assert.Equal(t, 2, item)

	changed = fork
	changed.Tools = nil
	temp := 0.2
	changed.Temperature = &temp
	parts, _ = loop.ReplayDiff(changed, recorded, "compaction", "generate")
	assert.Equal(t, []string{domain.ReplayPartPurpose, domain.ReplayPartTools, domain.ReplayPartOptions}, parts)
}

// A replay answers a tool call from what the origin's counterpart actor
// recorded after the fork point too: a replay from the start finds the
// results the copy did not carry.
func TestReplayToolCallsAnswerFromTheOriginPastTheForkPoint(t *testing.T) {
	ctx := context.Background()
	h, _ := replayHarness(t)
	origin := domain.Session{ID: "s0", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	o1 := domain.Agent{ID: "o1", SessionID: "s0", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Modules: map[string]json.RawMessage{}, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, h.coord.CreateSession(ctx, origin, []domain.Agent{o1}, nil, nil))
	c, ok, err := h.coord.ClaimAgent(ctx, "o1", "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	items, err := json.Marshal([]domain.Item{domain.FunctionCall("oc1", "crm_update", `{"id":1}`), domain.FunctionResult("oc1", "crm_update", `{"n":7}`)})
	require.NoError(t, err)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "o1", Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: items, Done: true}}, t0))
	require.NoError(t, h.coord.ReleaseLease(ctx, "o1", c.Agent.Epoch))

	var n atomic.Int32
	update := counter("crm_update", domain.ToolAnnotations{Idempotent: true}, &n)
	h.replayParams(`{"from":"s0","at":0}`, `[{"cutpoint":"model","mode":"recorded"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "crm_update", `{"id":1}`)}}, {text: "updated"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"update 1"}`)}, update))

	assert.Equal(t, int32(0), n.Load(), "answered from the origin's record, not run")
	assert.Equal(t, `{"n":7}`, outputOf(h.journaled(), "f1"))
	replayed := h.events(domain.LedgerEventForkReplayed)
	require.Len(t, replayed, 1)
	assert.Equal(t, "oc1", payloadOf[domain.ForkReplayedPayload](t, replayed[0]).OriginCallID)
}
