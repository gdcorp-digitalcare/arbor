package loop_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// crashAfterAsCommitted is crashAfter with each checkpoint committed whole,
// as the runtime commits it: its entries, its notes (the loop's decisions
// among them), its sends, its labels, its state and its withdrawals. The
// Activation is the turn that resumes the epoch.
func (h *harness) crashAfterAsCommitted(n int) domain.Activation {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	for i, cp := range h.checkpoints[:n] {
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: i + 1, Node: "n",
			Out: domain.Step{Recorded: cp.entries, Notes: cp.notes, Send: cp.sends, Labels: cp.labels, State: cp.state, Withdraw: cp.withdraw}}, t0))
	}
	c, ok, err = h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0.Add(2*time.Minute))
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NotEmpty(h.t, c.Resume)
	h.agent = c.Agent
	h.checkpoints = nil
	return h.turn(nil, func(tc *domain.Activation) { tc.Agent = c.Agent })
}

// crashedWithNotes is crashed with the left step's notes: a checkpoint the
// loop committed with its own records (a decision among them).
func (h *harness) crashedWithNotes(entries string, notes ...domain.Note) domain.Activation {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Recorded: json.RawMessage(entries), Notes: notes}}, t0))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	c, ok, err = h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0.Add(time.Minute))
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NotEmpty(h.t, c.Resume)
	h.agent = c.Agent
	return h.turn(nil, func(tc *domain.Activation) { tc.Agent = c.Agent })
}

func decisionNote(kind, body string) domain.Note {
	return domain.Note{Type: domain.LoopNoteType(kind), Body: json.RawMessage(body)}
}

// settledOf is every call_settled the run sent: its checkpoints' and its
// final step's.
func (h *harness) settledOf(res domain.LoopResult) []domain.OutboxEvent {
	var sends []domain.Send
	for _, c := range h.checkpoints {
		sends = append(sends, c.sends...)
	}
	sends = append(sends, res.Send...)
	var out []domain.OutboxEvent
	for _, e := range domain.SentOutbox(sends) {
		if e.Kind == domain.OutboxCallSettled {
			out = append(out, e)
		}
	}
	return out
}

// H6 (docs/held-calls.md §6): the answering turn commits its decision (the
// approval journaled, call_settled sent, the timeout withdrawn, the batch
// consumed; the state still the claimed one, the call in it) and the
// approved call starts; the node dies before the final step. A second
// answer the door accepted meanwhile is in the resumed batch. The resumed
// turn never decides the call again: the approved call is in flight, under
// the resume rule exactly as when no second answer arrived (a mutative call
// reads "outcome unknown", one whose tool says park parks), and it never
// runs a second time. The second answer is consumed and dropped as stale.
func TestASecondAnswerAfterTheDecisionIsStaleOnResume(t *testing.T) {
	seconds := map[string]string{
		"no second answer":   "",
		"another answerer":   `{"subtype":"call_answer","call_id":"c2","kind":"approve","by":"op-2"}`,
		"the same answer":    `{"subtype":"approval","call_id":"c2","approved":true,"by":"op-1"}`,
		"a denial after all": `{"subtype":"call_answer","call_id":"c2","kind":"deny","by":"op-2"}`,
	}
	for _, destructive := range []bool{false, true} {
		for name, second := range seconds {
			label := name
			if destructive {
				label += ", destructive, park chosen"
			}
			t.Run(label, func(t *testing.T) {
				h := newHarness(t)
				r := &ran{}
				wipe := domain.ToolAnnotations{NeedsApproval: true, Destructive: destructive}
				if destructive {
					wipe.Interrupted = domain.InterruptPark
				}
				req := func(tc domain.Activation) domain.LoopRequest {
					q := h.request(tc)
					q.Tools = []domain.LoopTool{
						r.tool("wipe", wipe),
						r.tool("note", domain.ToolAnnotations{}),
						r.tool("note2", domain.ToolAnnotations{}),
					}
					return q
				}
				h.gw.plan = []reply{{text: "On it.", calls: []domain.Item{call("c1", "note", `{}`), call("c2", "wipe", `{"disk":"d1"}`), call("c3", "note2", `{}`)}}}
				h.settleWithState(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe d1"}`)}))))

				// the answering turn: the decision commits first, then the
				// approved call runs; the node dies before the final step
				h.gw.plan = []reply{{text: "Wiped."}}
				h.run(req(h.turn([]domain.Message{answer(h, 2, "c2", true, "")})))
				require.ElementsMatch(t, []string{"note", "wipe", "note2"}, r.list(), "the approved call ran in the answering turn")
				require.Equal(t, domain.LoopNoteType(domain.LedgerEventApprovalGranted), h.checkpoints[0].notes[0].Type, "the first checkpoint is the decision")
				_, held := domain.HeldOf(h.checkpoints[0].state)
				require.False(t, len(h.checkpoints[0].state) > 0 && held, "the decision commits no state: the claimed one, with the call, stands")

				tc := h.crashAfterAsCommitted(1)
				_, held = domain.HeldOf(tc.Agent.State)
				require.True(t, held, "the committed state still holds the call: the door accepts a second answer")
				if second != "" {
					tc.Batch = []domain.Message{callAnswer(h, 3, second)}
				}
				h.gw.plan = []reply{{text: "after the crash"}}
				res, err := h.engine.Run(context.Background(), req(tc))

				wipes := 0
				for _, n := range r.list() {
					if n == "wipe" {
						wipes++
					}
				}
				assert.Equal(t, 1, wipes, "the approved call runs at most once across the two epochs: %v", r.list())
				assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalGranted), "the call is not decided again")
				assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalDenied), "the call is not decided again")
				assert.Empty(t, h.settledOf(res), "no second call_settled")
				if second != "" && !destructive {
					assert.Len(t, audits(t, res, "approval.stale"), 1, "the second answer is dropped as stale")
				}
				if destructive {
					require.Error(t, err)
					assert.Equal(t, domain.CodeParked, domain.CodeOf(err), "a call in flight whose tool says park parks, as the resume rule says")
					return
				}
				require.NoError(t, err)
				results := resultsOf(h.journaled())
				assert.Contains(t, results["c2"], loop.OutcomeUnknown, "the approved call was in flight")
				assert.Contains(t, results["c3"], loop.OutcomeUnknown)
				_, held = domain.HeldOf(res.State)
				assert.False(t, held, "the record is cleared")
				assert.Equal(t, "after the crash", res.Reply)
			})
		}
	}
}

// H6 for an answer that is the call's result (a client tool, external
// work): the decision checkpoint journaled the result, its event and its
// call_settled. A second answer in the resumed batch decides nothing again:
// no second answer event, no second call_settled, and the model reads the
// first result.
func TestASecondResultAfterTheDecisionIsStaleOnResume(t *testing.T) {
	export := domain.LoopTool{Name: "start_export", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			return nil, call.Pending("job-7", 30*time.Minute)
		}}
	kinds := []struct {
		name          string
		tool          domain.LoopTool
		first, second string
		want          string
	}{
		{"a client tool, another answerer", slotTool(domain.ClientToolTo{}, 0),
			`{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`,
			`{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"mon"},"by":"bob"}`, `{"slot":"fri"}`},
		{"a client tool, the same answer", slotTool(domain.ClientToolTo{}, 0),
			`{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`,
			`{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`, `{"slot":"fri"}`},
		{"external work, a second completion", export,
			`{"subtype":"call_answer","call_id":"c1","kind":"complete","result":{"url":"s3://x"},"by":"exporter"}`,
			`{"subtype":"call_answer","call_id":"c1","kind":"fail","note":"lost","by":"exporter"}`, `{"url":"s3://x"}`},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			h := newHarness(t)
			req := func(tc domain.Activation) domain.LoopRequest {
				q := h.request(tc)
				q.Tools = []domain.LoopTool{k.tool}
				return q
			}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", k.tool.Name, `{}`)}}}
			h.settleWithState(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)}))))

			h.gw.plan = []reply{{text: "never committed"}}
			h.run(req(h.turn([]domain.Message{callAnswer(h, 2, k.first)})))
			require.JSONEq(t, k.want, resultsOf(h.journaled())["c1"])
			require.Len(t, noted(h.checkpoints[0].notes, domain.LedgerEventCallAnswered), 1, "the decision commits with the result")

			tc := h.crashAfterAsCommitted(1)
			tc.Batch = []domain.Message{callAnswer(h, 3, k.second)}
			h.gw.plan = []reply{{text: "after the crash"}}
			res := h.run(req(tc))

			assert.Empty(t, eventsOf(res, h, domain.LedgerEventCallAnswered), "no second answer event")
			assert.Empty(t, h.settledOf(res), "no second call_settled")
			assert.Len(t, audits(t, res, "approval.stale"), 1, "the second answer is dropped as stale")
			reqs := h.gw.requests()
			assert.JSONEq(t, k.want, outputOf(reqs[len(reqs)-1].Items, "c1"), "the model reads the first result")
			_, held := domain.HeldOf(res.State)
			assert.False(t, held, "the record is cleared")
			assert.Equal(t, "after the crash", res.Reply)
		})
	}
}

// H25 (docs/held-calls.md §6): a turn that held an approval passes on a
// later message and crashes, leaving a step in its epoch (a crash marker:
// empty, non-final); the message is not consumed. The resumed turn's batch
// resolves no held call and no step decided one: nobody approved the call.
// It must not be taken as approved (the resume rule would re-run an
// idempotent call): the turn passes again, the call still held.
func TestAnApprovalNobodyGaveIsNotTakenAsGivenAfterACrash(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{r.tool("wipe", domain.ToolAnnotations{NeedsApproval: true, Idempotent: true})}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "wipe", `{}`)}}}
	h.settleWithState(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe"}`)}))))
	require.Len(t, h.gw.requests(), 1)

	tc := h.crashed(`[]`) // the pass's crash marker: an empty, non-final step
	_, held := domain.HeldOf(tc.Agent.State)
	require.True(t, held, "the claimed state holds the call")
	tc.Batch = []domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"hurry"}`)}
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(req(tc))

	assert.Empty(t, r.list(), "the call nobody approved does not run")
	assert.Empty(t, resultsOf(h.journaled())["c2"], "and is given no result")
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalGranted))
	assert.Len(t, h.gw.requests(), 1, "no model call: the turn passes")
	hs, ok := domain.HeldOf(res.State)
	require.True(t, ok, "the call is still held")
	_, still := hs.Find("c2")
	assert.True(t, still)
}

// settleAsCommitted commits the run as the runtime commits a turn that ended
// on its holds: one final step with its journal, its notes (the requests of
// the calls it held among them) and the state it ended with.
func (h *harness) settleAsCommitted(res domain.LoopResult) {
	h.t.Helper()
	raw, err := json.Marshal(h.journaled())
	require.NoError(h.t, err)
	var notes []domain.Note
	for _, c := range h.checkpoints {
		notes = append(notes, c.notes...)
	}
	notes = append(notes, res.Notes...)
	ctx := context.Background()
	// asserted the claim at once (K-40: a repeated crash waits its backoff):
	// it claims at the not-before
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, h.notBefore("a1", t0))
	require.NoError(h.t, err)
	require.True(h.t, ok)
	st := res.State
	if st == nil {
		st = c.Agent.State
	}
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Recorded: raw, Notes: notes, State: st, Done: true}}, t0))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch, h.agent.State, h.checkpoints = c.Agent.Epoch+1, st, nil
}

// parkedAndBack commits what a park of reason and then an unpark leave on
// the ledger: final steps that change no state (a park never touches it),
// with the park's and the unpark's ledger events, and returns the turn
// after the unpark over batch.
func (h *harness) parkedAndBack(reason string, batch ...domain.Message) domain.Activation {
	h.t.Helper()
	ctx := context.Background()
	for _, ev := range []domain.Send{
		{To: domain.ToNoOne, Type: domain.LedgerEventPark, Body: mustMarshal(h.t, map[string]any{"reason": reason, "error": "x", "step": 1})}, // the park
		{To: domain.ToNoOne, Type: domain.LedgerEventUnpark, Body: mustMarshal(h.t, map[string]any{"by": "operator", "reason": reason})},      // the unpark's own turn
	} {
		// asserted the claim at once (K-40: a repeated crash waits its
		// backoff): it claims at the not-before
		c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, h.notBefore("a1", t0))
		require.NoError(h.t, err)
		require.True(h.t, ok)
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{ev}, Done: true}}, t0))
		require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
		h.agent.Epoch = c.Agent.Epoch + 1
	}
	a, err := h.coord.GetAgent(ctx, "a1")
	require.NoError(h.t, err)
	h.agent.State = a.State
	h.checkpoints = nil
	return h.turn(batch)
}

// H26 (docs/held-calls.md §6): an answering turn decided its approval and
// crashed; the turn that resumed it parked (the resume rule's parked_resume
// for a call in flight whose tool says park, or a max-retries park). A park
// never touches the state, so the decided record is still in it, its
// timeout withdrawn, and the decision now lies behind the park's final
// step. The turn after the unpark reads the decision from the steps since
// the call was held, and treats the call as the crash branch does: the
// record is cleared, the call goes to the resume rule (one whose tool says
// park reads "outcome unknown" after an operator's unpark, as a mutative
// one does), never asked again and never run on a fresh approval; it never
// passes on the stale record.
func TestADecisionBehindAParkIsStillRead(t *testing.T) {
	type after struct {
		name  string
		batch func(h *harness) []domain.Message
	}
	afters := []after{
		{"a new approval", func(h *harness) []domain.Message {
			return []domain.Message{callAnswer(h, 5, `{"subtype":"call_answer","call_id":"c2","kind":"approve","by":"op-3"}`)}
		}},
		{"nobody answers", func(h *harness) []domain.Message {
			return []domain.Message{h.msg(5, domain.KindUserMsg, `{"text":"are you there?"}`)}
		}},
	}
	for _, destructive := range []bool{true, false} {
		for _, af := range afters {
			label, reason := af.name+", mutative, a max-retries park", "max_retries"
			wipe := domain.ToolAnnotations{NeedsApproval: true}
			if destructive {
				label, reason = af.name+", destructive, park chosen, parked_resume", domain.ParkReasonResume
				wipe = domain.ToolAnnotations{NeedsApproval: true, Destructive: true, Interrupted: domain.InterruptPark}
			}
			t.Run(label, func(t *testing.T) {
				h := newHarness(t)
				r := &ran{}
				req := func(tc domain.Activation) domain.LoopRequest {
					q := h.request(tc)
					q.Tools = []domain.LoopTool{
						r.tool("wipe", wipe),
						r.tool("note", domain.ToolAnnotations{}),
						r.tool("note2", domain.ToolAnnotations{}),
					}
					return q
				}
				h.gw.plan = []reply{{text: "On it.", calls: []domain.Item{call("c1", "note", `{}`), call("c2", "wipe", `{"disk":"d1"}`), call("c3", "note2", `{}`)}}}
				h.settleAsCommitted(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe d1"}`)}))))

				h.gw.plan = []reply{{text: "Wiped."}}
				h.run(req(h.turn([]domain.Message{answer(h, 2, "c2", true, "")})))
				require.ElementsMatch(t, []string{"note", "wipe", "note2"}, r.list())
				tc := h.crashAfterAsCommitted(1)
				if destructive {
					// the resumed turn parks on the call in flight
					_, err := h.engine.Run(context.Background(), req(tc))
					require.Equal(t, domain.CodeParked, domain.CodeOf(err))
				}
				// (a max-retries park runs no behavior: the resumed turns
				// crashed until it)

				tc = h.parkedAndBack(reason, af.batch(h)...)
				_, held := domain.HeldOf(tc.Agent.State)
				require.True(t, held, "the park left the decided record in the state")
				calls := len(h.gw.requests())
				h.gw.plan = []reply{{text: "after the unpark"}}
				res, err := h.engine.Run(context.Background(), req(tc))

				wipes := 0
				for _, n := range r.list() {
					if n == "wipe" {
						wipes++
					}
				}
				assert.Equal(t, 1, wipes, "the approved call never runs again: %v", r.list())
				assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalGranted), "never decided again")
				assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalRequested), "never asked again")
				assert.False(t, res.Passed, "the stale record does not keep the agent passing")
				require.NoError(t, err, "it does not park again after the unpark")
				results := resultsOf(h.journaled())
				assert.Contains(t, results["c2"], loop.OutcomeUnknown, "the approved call was in flight")
				if destructive {
					assert.Contains(t, results["c2"], loop.InterruptedUnparked, "the operator unparked it")
				}
				assert.Contains(t, results["c3"], loop.OutcomeUnknown)
				_, held = domain.HeldOf(res.State)
				assert.False(t, held, "the record is cleared on the first turn after the unpark")
				assert.Equal(t, "after the unpark", res.Reply)
				reqs := h.gw.requests()
				require.Len(t, reqs, calls+1, "the model is handed the turn")
				assert.Contains(t, outputOf(reqs[len(reqs)-1].Items, "c2"), loop.OutcomeUnknown, "with the call's outcome unknown")
			})
		}
	}
}

// notBefore is the instant a claim of agent may be made at, at the earliest
// at: its open turn's not-before (domain.OpenTurnNotBefore of its newest
// step and its failed turns, read from the store), or at when its turn is
// not open or the not-before has passed (K-40).
func (h *harness) notBefore(agent string, at time.Time) time.Time {
	h.t.Helper()
	ctx := context.Background()
	a, err := h.coord.GetAgent(ctx, agent)
	require.NoError(h.t, err)
	for e := a.Epoch; e >= 1; e-- {
		st, err := h.coord.LoadSteps(ctx, agent, e)
		require.NoError(h.t, err)
		if len(st) == 0 {
			continue
		}
		newest := st[len(st)-1]
		if newest.Final {
			return at
		}
		if nb := domain.OpenTurnNotBefore(newest.CommittedAt, a.FailedTurns); nb.After(at) {
			return nb
		}
		return at
	}
	return at
}
