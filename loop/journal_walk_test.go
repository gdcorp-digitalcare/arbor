package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// stepsOnly hides the store's ledger read, so the walk loads the journal
// one epoch at a time (what a host that binds no reader gets).
type stepsOnly struct{ loop.Steps }

// loadCounter counts LoadSteps on a store that can also read an agent's
// own ledger.
type loadCounter struct {
	*memory.CoordinationStore
	loads int
}

func (c *loadCounter) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	c.loads++
	return c.CoordinationStore.LoadSteps(ctx, agentID, epoch)
}

// The history is read from the agent's own ledger (docs/2026-10-04-design-kernel.md
// §2), backward from its head through the reader the runtime binds to the
// turn: the model sees exactly what the epoch-by-epoch journal walk gives,
// with the received and sent rows between the steps passed over, the
// resumed epoch left to Resume, and the epoch bound kept, and the journal
// is never loaded an epoch at a time.
func TestTheHistoryIsReadFromTheAgentsOwnLedger(t *testing.T) {
	for _, maxEpochs := range []int{0, 2} {
		t.Run(fmt.Sprintf("max_epochs=%d", maxEpochs), func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			for i := 1; i <= 4; i++ {
				h.commit(fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i), true)
			}
			// a turn with rows of every kind around its step: a consumed
			// message, an outbox reply, an event
			seq, _, err := h.coord.InsertMessage(ctx, domain.Message{ID: "u5", SessionID: "s1", ToAgent: "a1", Kind: domain.KindUserMsg,
				Payload: json.RawMessage(`{"text":"q5"}`), DeliverAt: t0, CreatedAt: t0}, t0)
			require.NoError(t, err)
			c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Consumed: []int64{seq}, Recorded: json.RawMessage(`[{"type":"message","role":"user","content":"q5"}]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: json.RawMessage(`{}`)})}}}, t0))
			require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 2, Node: "n", Out: domain.Step{Recorded: json.RawMessage(`[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a5"}]}]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: "a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(`{"text":"a5"}`)})}, Done: true}}, t0))
			require.NoError(t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
			h.agent.Epoch = c.Agent.Epoch + 1
			// and a crash, resumed by this activation
			tc := h.crashed(`[{"type":"message","role":"user","content":"q6"}]`)

			counted := &loadCounter{CoordinationStore: h.coord}
			engine := func(steps loop.Steps) *loop.Engine {
				e, err := loop.New(loop.Config{Generator: h.gw, Steps: steps, Agents: h.coord, Ledger: h.coord,
					Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, MaxEpochs: maxEpochs, DemoTools: true,
					Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
				require.NoError(t, err)
				return e
			}
			bound := tc
			bound.Ledger = domain.NewLedgerReaderPaged(h.coord, "s1", "a1", 3) // as the runtime binds it; small pages
			h.gw.plan = []reply{{text: "x"}}
			_, err = engine(counted).Run(ctx, h.request(bound))
			require.NoError(t, err)
			h.gw.plan = []reply{{text: "x"}}
			_, err = engine(stepsOnly{h.coord}).Run(ctx, h.request(tc))
			require.NoError(t, err)

			reqs := h.gw.requests()
			require.Len(t, reqs, 2)
			viaLedger, viaSteps := texts(reqs[0].Items), texts(reqs[1].Items)
			assert.Equal(t, viaSteps, viaLedger, "the same history either way")
			assert.Zero(t, counted.loads, "the reader replaces the epoch-by-epoch walk")
			if maxEpochs == 0 {
				assert.Equal(t, []string{"q1", "a1", "q2", "a2", "q3", "a3", "q4", "a4", "q5", "a5", "q6"}, viaLedger)
			} else {
				assert.Equal(t, []string{"q5", "a5", "q6"}, viaLedger, "the epoch bound: two epochs back, the resumed one among them")
			}
		})
	}
}

// fullStore is the whole coordination store, which can read an agent's own
// ledger, counting its epoch loads.
type fullStore struct {
	*memory.CoordinationStore
	loads int
}

func (s *fullStore) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	s.loads++
	return s.CoordinationStore.LoadSteps(ctx, agentID, epoch)
}

// The engine reads an agent's own ledger only through what it is given
// (Config.ActorLedgers), never by asking its journal store what else it
// can do: a store that could read the ledger, handed as Steps alone, is
// walked an epoch at a time.
func TestTheEngineReadsTheLedgerOnlyThroughItsActorLedgers(t *testing.T) {
	h := newHarness(t)
	full := &fullStore{CoordinationStore: h.coord}
	for i := 1; i <= 3; i++ {
		h.commit(fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i), true)
	}
	engine := func(al domain.ActorLedgers) *loop.Engine {
		e, err := loop.New(loop.Config{Generator: h.gw, Steps: full, ActorLedgers: al, Agents: h.coord, Ledger: h.coord,
			Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, DemoTools: true,
			Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
		require.NoError(t, err)
		return e
	}
	h.gw.plan = []reply{{text: "x"}}
	_, err := engine(nil).Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(20, domain.KindUserMsg, `{"text":"now"}`)})))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, full.loads, 3, "no ActorLedgers: the walk loads the epochs")

	full.loads = 0
	h.gw.plan = []reply{{text: "x"}}
	_, err = engine(h.coord).Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(21, domain.KindUserMsg, `{"text":"again"}`)})))
	require.NoError(t, err)
	assert.Zero(t, full.loads, "given ActorLedgers: the walk reads the agent's own ledger")
}

// backCounter counts the walks that start at the head of an agent's own
// ledger, backward (the history walk's first page).
type backCounter struct {
	domain.ActorLedgers
	walks int
}

func (c *backCounter) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	if backward && from <= 0 {
		c.walks++
	}
	return c.ActorLedgers.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}

// docs/2026-10-04-design-agent.md §4 3c (defect pass D3): a fork's record
// (forkJournal, now journalSteps) read the journal a second time, an epoch
// at a time through Steps.LoadSteps, beside the history's walk of the
// agent's own ledger. A fork's activation walks the journal once: the
// record and the history come from one walk, as many reads as a session
// that is no fork, none of them an epoch load. The epoch bound is the
// history's (MaxEpochs epochs back, the resumed one among them:
// TestTheHistoryIsReadFromTheAgentsOwnLedger), so the record and the
// window reach as far.
func TestAForksJournalIsWalkedOnce(t *testing.T) {
	walks := map[bool]int{}
	for _, fork := range []bool{false, true} {
		h := newHarness(t)
		for i := 1; i <= 4; i++ {
			h.commit(fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"function_call","callId":"k%d","name":"crm_lookup","status":"completed","arguments":"{\"id\":%d}"},{"type":"function_call_result","callId":"k%d","name":"crm_lookup","status":"completed","output":"r%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i, i, i, i, i), true)
		}
		if fork {
			h.forkParams(`{"from":"s0","at":100}`)
		}
		loads := &loadCounter{CoordinationStore: h.coord}
		back := &backCounter{ActorLedgers: h.coord}
		e, err := loop.New(loop.Config{Generator: h.gw, Steps: loads, ActorLedgers: back, Agents: h.coord, Ledger: h.coord,
			Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, DemoTools: true,
			Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
		require.NoError(t, err)
		var n atomic.Int32
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":2}`)}}, {text: "x"}}
		req := h.request(h.turn([]domain.Message{h.msg(20, domain.KindUserMsg, `{"text":"now"}`)}))
		req.Tools = []domain.LoopTool{counter("crm_lookup", domain.ToolAnnotations{}, &n)}
		_, err = e.Run(context.Background(), req)
		require.NoError(t, err)
		assert.Zero(t, loads.loads, "fork=%v: no epoch loads beside the ledger's walk", fork)
		walks[fork] = back.walks
		if fork {
			assert.Zero(t, n.Load(), "the record answered from the one walk")
			reqs := h.gw.requests()
			assert.Equal(t, "r2", outputOf(reqs[len(reqs)-1].Items, "c1"))
		}
	}
	assert.Equal(t, walks[false], walks[true], "a fork walks its journal as often as a session that is none")
}
