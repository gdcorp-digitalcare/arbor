package arbor_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

// crashingAgent is an agent whose every turn crashes after its model call:
// the model asks for the environment's boom tool, and boom panics (a panic
// in a tool's goroutine is a crash, model.md §2.4's turn exits), so the
// turn ends with no reply and the crash policy (retry) runs it again.
const crashingAgent = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Use boom.' }).wake('chat').tools('boom');
export default bundle({ app: 'crashing-agent', roots: [front], session: { roles: { user: { max: 1, principal: true } }, exposed: [front] } });
`

// The retry ceiling bounds the runs of a crashing turn; the session's
// budget bounds what they cost first. An agent whose turn crashes after
// every model call, with lifetime.maxRetries at the ceiling (10) and a
// session budget of 2.5 calls under on_exhausted: refuse, makes three model
// calls, not ten. The first two run boom and crash (turn_crashed, retry).
// The third takes the spend past the pool (cap_reached, refuse), so its
// boom call is refused before it runs (budget.denied, tool_call) and the
// loop's next model call too (budget.denied, model_call): the turn ends
// cap_refused, not crashed, and tells the outside (an "error" outbox entry,
// code budget_exhausted). The actor is not parked; the door refuses the
// next message (conflict.budget_exhausted) and nothing more is spent. The
// code is the session pool's, budget_exhausted; limit.budget is the
// provider's budget at the edge (TestASpentBudgetCostsOneCallAndNoRetries).
func TestACrashingAgentStopsAtItsBudgetBeforeItsRetries(t *testing.T) {
	const perCall = int64(100)
	var booms atomic.Int64
	boom := domain.LoopTool{Name: "boom", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			booms.Add(1)
			panic("boom: a tool that fails with no code")
		}}
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{boom}), arbor.WithPricer(fixedPricer{micros: perCall})),
		arbortest.WithResponder(func(model.Request) scripted.Reply {
			return scripted.Calls(scripted.Call{Name: "boom", Args: map[string]any{}})
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(crashingAgent)}})
	s := forgedSettings(app, nil)
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &domain.LifetimeConfig{OnCrash: domain.CrashRetry, MaxRetries: domain.MaxRetriesCeiling}}}
	s.Budget = &domain.BudgetConfig{SessionMicros: 5 * perCall / 2, OnExhausted: domain.OnExhaustedRefuse}
	n.PutSettings(s)
	ses := n.Open(app, nil)
	front := n.Say(ses.Session.ID, "front", "go", arbortest.Caller{Identity: arbortest.Service})

	// this waited for the third run with the clock still: a repeated crash waits its backoff (K-40)
	r := n.WaitLedgerAdvancing(ses.Session.ID, front, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, front, "error")
	})
	t.Logf("the end: %s", arbortest.Dump(r))

	calls := len(n.Model.Requests())
	crashes := crashRows(r, front)
	t.Logf("model calls %d, boom runs %d, turn_crashed rows %d, park %+v", calls, booms.Load(), crashes, r.Parks[front])
	assert.Less(t, calls, domain.MaxRetriesCeiling, "the budget stops the runs before the retries are spent")
	assert.Equal(t, 3, calls, "two calls stay under 2.5 calls' pool; the third crosses it")
	assert.Equal(t, 2, crashes, "the two runs under the pool ran boom and crashed")
	assert.EqualValues(t, 2, booms.Load(), "the third run's boom call was refused before it ran (budget.denied, tool_call)")
	_, parked := r.Parks[front]
	assert.False(t, parked, "the budget ends the turn; it does not park the actor")
	var outErr map[string]any
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == "error" && e.FromAgent == front {
			require.NoError(t, json.Unmarshal(e.Payload, &outErr))
		}
	}
	assert.Equal(t, "budget_exhausted", outErr["code"], "the outside is told the budget is spent")
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, front).Status, "running, not parked: the next message is the door's to refuse")

	sess, err := n.App.Stores.Coord.GetSession(n.Ctx, ses.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, 3*perCall, sess.Meter.Get(domain.CounterCostMicros), "a crashed run's model call is still on the session's meter")

	// the door turns the next message away; nothing more is spent
	c, err := n.App.Callers.Session(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), ses.Session.ID)
	require.NoError(t, err)
	_, err = n.App.PostMessage.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), c, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"again"}`)})
	t.Logf("the next message: %v", err)
	assert.True(t, domain.HasCode(err, "conflict.budget_exhausted"), "%v", err)
	assert.Equal(t, 3, len(n.Model.Requests()), "no more calls")
}

// The same agent under the default on_exhausted, finish, where the pool is
// only a notify threshold (BudgetConfig.Caps) and nothing refuses a call:
// a retried run does not get the finish allowance again. A crash before the
// pool is spent is retried as before (two turn_crashed rows); the crash of
// the run whose call crossed it ends the turn as the budget's: not retried,
// not parked, an "error" outbox entry {code: budget_exhausted, reason,
// crash} and a budget_denied note {lever: retry}. Three model calls, 300 of
// a pool of 250 (before the rule: ten calls, 1000, and a max_retries park).
func TestACrashingAgentStopsAtItsBudgetUnderFinish(t *testing.T) {
	const perCall = int64(100)
	boom := domain.LoopTool{Name: "boom", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			panic("boom: a tool that fails with no code")
		}}
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{boom}), arbor.WithPricer(fixedPricer{micros: perCall})),
		arbortest.WithResponder(func(model.Request) scripted.Reply {
			return scripted.Calls(scripted.Call{Name: "boom", Args: map[string]any{}})
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(crashingAgent)}})
	s := forgedSettings(app, nil)
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &domain.LifetimeConfig{OnCrash: domain.CrashRetry, MaxRetries: domain.MaxRetriesCeiling}}}
	s.Budget = &domain.BudgetConfig{SessionMicros: 5 * perCall / 2}
	n.PutSettings(s)
	ses := n.Open(app, nil)
	front := n.Say(ses.Session.ID, "front", "go", arbortest.Caller{Identity: arbortest.Service})
	// this waited for the third run with the clock still: a repeated crash waits its backoff (K-40)
	r := n.WaitLedgerAdvancing(ses.Session.ID, front, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventBudgetDenied && e.FromAgent == front {
				return true
			}
		}
		return false
	})
	sess, err := n.App.Stores.Coord.GetSession(n.Ctx, ses.Session.ID)
	require.NoError(t, err)
	t.Logf("model calls %d, turn_crashed rows %d, spent %d of a pool of %d", len(n.Model.Requests()), crashRows(r, front),
		sess.Meter.Get(domain.CounterCostMicros), 5*perCall/2)
	assert.Equal(t, 3, len(n.Model.Requests()), "the budget stops the runs before the retries are spent")
	assert.Equal(t, 2, crashRows(r, front), "the crashes under the pool were retried")
	assert.Equal(t, 3*perCall, sess.Meter.Get(domain.CounterCostMicros))
	_, parked := r.Parks[front]
	assert.False(t, parked, "the budget ends the turn; it does not park the actor")
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, front).Status)
	var outErr, denied map[string]any
	for _, e := range r.Entries {
		switch {
		case e.Entry == "outbox" && e.Kind == "error" && e.FromAgent == front:
			require.NoError(t, json.Unmarshal(e.Payload, &outErr))
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventBudgetDenied && e.FromAgent == front:
			require.NoError(t, json.Unmarshal(e.Payload, &denied))
		}
	}
	assert.Equal(t, "budget_exhausted", outErr["code"])
	crash, _ := outErr["crash"].(map[string]any)
	assert.Contains(t, crash["reason"], "boom", "the entry says what crashed: %v", outErr)
	assert.Equal(t, "retry", denied["lever"])

	// nothing is due: the batch was consumed and no retry was staged
	due, err := n.App.Stores.Coord.PeekDue(n.Ctx, front, n.Clock.Now())
	require.NoError(t, err)
	assert.Empty(t, due, "nothing left to run")
}

// The rule is about a crash: under finish, a turn that ends past the pool
// without crashing is unchanged. Its one model call costs four times the
// pool, the reply is sent, and the loop tells the outside of the breach
// (budget_exhausted) as before; no budget_denied of the retry lever.
func TestATurnThatFinishesPastItsPoolIsUnchanged(t *testing.T) {
	const perCall = int64(100)
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPricer(fixedPricer{micros: perCall})),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("done") }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(crashingAgent)}})
	s := forgedSettings(app, nil)
	s.Budget = &domain.BudgetConfig{SessionMicros: perCall / 4}
	n.PutSettings(s)
	ses := n.Open(app, nil)
	front := n.Say(ses.Session.ID, "front", "go", arbortest.Caller{Identity: arbortest.Service})
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	assert.Equal(t, []string{"done"}, arbortest.Replies(r, front))
	assert.Equal(t, 1, len(n.Model.Requests()))
	assert.Zero(t, crashRows(r, front))
	for _, e := range r.Entries {
		assert.False(t, e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventBudgetDenied, "no budget_denied: %s", e.Payload)
	}
	_, parked := r.Parks[front]
	assert.False(t, parked)
}
