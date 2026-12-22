package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// inbox is every message addressed to agentID that is or will become due.
func (h *harness) inbox(agentID string) []domain.Message {
	h.t.Helper()
	ms, err := h.coord.PeekDue(context.Background(), agentID, h.clock.Now().Add(time.Hour))
	require.NoError(h.t, err)
	return ms
}

func payloadOf(t *testing.T, m domain.Message) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(m.Payload, &out))
	return out
}

// ---- Checkpoint commits a non-final step and advances the counter ----------

func TestCheckpointCommitsNonFinalStepsMidTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.gated = true
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// The model asked for a tool call: journal it before running it.
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant","tool_calls":["t` + string(rune('0'+step)) + `"]}]`)})
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[{"role":"tool","id":"t1"}]`)},
		domain.Step{Recorded: raw(`[{"role":"assistant","text":"done"}]`), Done: true},
	)
	s1 := h.post(f, "one", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	assert.Equal(t, 1, c1.Step)
	s2 := h.post(f, "two", h.clock.Now()) // lands while step 1 runs
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "second Step call")
	assert.Equal(t, 3, c2.Step, "the checkpoint took step 1, the output step 2")
	require.Len(t, c2.Merged, 1)
	assert.Equal(t, s2, c2.Merged[0].Seq)
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 4)
	assert.JSONEq(t, `[{"role":"assistant","tool_calls":["t1"]}]`, string(st[0].Entries))
	assert.Equal(t, []int64{s1}, st[0].Processed, "the checkpoint consumes what the step was handed")
	assert.False(t, st[0].Final)
	assert.JSONEq(t, `[{"role":"tool","id":"t1"}]`, string(st[1].Entries))
	assert.Empty(t, st[1].Processed, "already consumed by the checkpoint")
	assert.False(t, st[1].Final)
	assert.JSONEq(t, `[{"role":"assistant","tool_calls":["t3"]}]`, string(st[2].Entries))
	assert.Equal(t, []int64{s2}, st[2].Processed, "the merge travels with the checkpoint")
	assert.True(t, st[3].Final)
	assert.Empty(t, st[3].Processed)
}

// ---- checkpointed rows round-trip through Resume ----------------------------

func TestCheckpointRowsRoundTripThroughResume(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant","tool_calls":["a"]}]`)}); err != nil {
				return err
			}
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"}]`)}); err != nil {
				return err
			}
			return errors.New("crash before final")
		}
	})
	seq := h.post(f, "go", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)
	require.Equal(t, "", h.agent(f.root.ID).LeaseHolder, "retry released the lease")

	c, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, tc.Agent.Epoch+1, c.Agent.Epoch)
	require.Len(t, c.Resume, 3, "two checkpoints and the crash marker")
	assert.Equal(t, 1, c.Resume[0].Step)
	assert.JSONEq(t, `[{"role":"assistant","tool_calls":["a"]}]`, string(c.Resume[0].Entries))
	assert.Equal(t, []int64{seq}, c.Resume[0].Processed)
	assert.Equal(t, 2, c.Resume[1].Step)
	assert.JSONEq(t, `[{"role":"tool","id":"a"}]`, string(c.Resume[1].Entries))
	assert.Empty(t, c.Resume[1].Processed)
	assert.False(t, c.Resume[1].Final)
	assert.Equal(t, 3, c.Resume[2].Step)
	assert.JSONEq(t, `[]`, string(c.Resume[2].Entries), "the marker carries no entries")
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: tc.Agent.Epoch, Step: 3, Reason: domain.TurnEndCrash, Error: "crash before final", Policy: "retry", Recorded: domain.TurnCrashedMarked, Crash: &domain.CrashCause{Reason: "crash before final"}, Batch: batchSeqs(tc.Batch)}, h.crashOf(c.Resume[2]))
	assert.False(t, c.Resume[2].Final)
	assert.Equal(t, 1, c.Agent.FailedTurns, "the resumed claim counts the crash")
}

// ---- commit policies -------------------------------------------------------

func TestCommitPolicyEveryModelCall(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"}]`)}); err != nil { // coalesced
				return err
			}
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant"}]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
				return err
			}
			return tc.Checkpoint(ctx, domain.Step{Send: []domain.Send{{To: domain.ToOutside, Type: "note", Body: raw(`{"spawn":"child"}`)}}}) // a staged send always commits
		}
	})
	seq := h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 3)
	// The coalesced tool result is journaled ahead of the model response
	// that committed (a declined checkpoint never drops entries).
	assert.JSONEq(t, `[{"role":"tool","id":"a"},{"role":"assistant"}]`, string(st[0].Entries))
	assert.Equal(t, []int64{seq}, st[0].Processed)
	sent := h.sentBy(st[1])
	require.Len(t, sent, 1)
	assert.Equal(t, "note", sent[0].Type)
	assert.JSONEq(t, `{"spawn":"child"}`, string(sent[0].Body))
	assert.True(t, st[2].Final)
}

func TestCommitPolicyOnEffect(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitOnEffect })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant"}]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
				return err
			}
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`), Send: []domain.Send{{To: domain.ToOutside, Type: "note", Body: raw(`{"send":"parent"}`)}}})
		}
	})
	seq := h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	// The declined model response rides with the effect commit that follows.
	assert.JSONEq(t, `[{"role":"assistant"},{"role":"tool"}]`, string(st[0].Entries))
	sent := h.sentBy(st[0])
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"send":"parent"}`, string(sent[0].Body))
	assert.Equal(t, []int64{seq}, st[0].Processed)
	assert.True(t, st[1].Final)
}

// A recorded call (CheckpointOpts.Call: an actor's ctx.call) commits under
// every policy, on-effect included: its result is committed before the
// handler goes on, or a crash would run it again (core-model "Replay").
func TestARecordedCallCommitsUnderEveryPolicy(t *testing.T) {
	for _, p := range []CommitPolicy{CommitEveryEvent, CommitEveryModelCall, CommitOnEffect} {
		t.Run(string(p), func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.CommitPolicy = p })
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) {
				b.before = func(ctx context.Context, tc domain.Activation, step int) error {
					return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"call","name":"roll","result":4}]`)}, domain.CheckpointOpts{Call: true})
				}
			})
			seq := h.post(f, "go", h.clock.Now())
			recv(t, h.beh.started, "Receive")
			recv(t, h.beh.steps, "step")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

			st := h.steps(f.root.ID, 2)
			require.Len(t, st, 2, "the call's own row, then the final step")
			assert.JSONEq(t, `[{"role":"call","name":"roll","result":4}]`, string(st[0].Entries))
			assert.Equal(t, []int64{seq}, st[0].Processed)
			assert.False(t, st[0].Final)
			assert.True(t, st[1].Final)
		})
	}
}

func TestCommitPolicyRejectsUnknownValue(t *testing.T) {
	cfg := Config{NodeID: nodeA, CommitPolicy: "whenever"}
	assert.Panics(t, func() {
		New(cfg, Deps{Coord: memory.NewCoordinationStore(), Streams: memory.NewEphemeralStore(),
			Behavior: newFakeBehavior(), Clock: memory.NewClock(t0)})
	})
}

// ---- Checkpoint is activity even when the policy skips the commit -----------

func TestCheckpointStampsActivity(t *testing.T) {
	h := newHarness(t, func(c *Config) { stallCfg(c); c.CommitPolicy = CommitOnEffect })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall - time.Second)
	require.NoError(t, tc.Checkpoint(c1.Ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`)})) // not committed under on-effect
	h.ticks.Fire()
	h.clock.Advance(stall - time.Second)
	h.ticks.Fire()
	assert.NoError(t, c1.Ctx.Err(), "no stall: the checkpoint reset the window")
	close(c1.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.Len(t, h.steps(f.root.ID, 2), 1, "the policy skipped the checkpoint commit")
}

// ---- Checkpoint after the turn ended is refused ------------------------------

func TestCheckpointAfterTurnEndFails(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")

	err := tc.Checkpoint(context.Background(), domain.Step{Recorded: raw(`[]`)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict"), "got %v", err)
	require.Len(t, h.steps(f.root.ID, 2), 1, "nothing landed after the final step")
}

// ---- exit_reason on child turns ---------------------------------------------

func TestChildExitReasonCompleted(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"report"}]`), Send: []domain.Send{domain.MessageSend(domain.Message{ToAgent: f.parent.ID, Kind: domain.KindChildReport, Payload: raw(`{"result":"ok"}`)}), domain.MessageSend(domain.Message{ToAgent: f.parent.ID, Kind: domain.KindChildReport, Payload: raw(`"plain"`)})}, Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.Equal(t, []string{string(domain.KindChildReport), string(domain.KindChildReport)}, h.sentTypes(st[0]), "both reports; the runtime adds no status (the agent's host does)")

	reports := h.inbox(f.parent.ID)
	require.Len(t, reports, 2)
	assert.Equal(t, domain.KindChildReport, reports[0].Kind)
	assert.Equal(t, map[string]any{"result": "ok", "exit_reason": "completed"}, payloadOf(t, reports[0]))
	assert.JSONEq(t, `"plain"`, string(reports[1].Payload), "non-object payloads are left alone")
}

func TestRootFinalCarriesNoExitReason(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.Empty(t, h.sentBy(st[0]), "a root's final step sends nothing of the runtime's: no exit_reason, no child_event")
}

func TestChildExitReasonMaxSteps(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: map[string]json.RawMessage{
		domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"mergeMidTurn":false,"maxSteps":1}`),
	}})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[1]`)})
	h.post(f, "loop", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.True(t, st[1].Final)
	assert.Equal(t, []string{domain.TypeCapReached, string(domain.KindChildEvent)}, h.sentTypes(st[1]),
		"the forced final step publishes the step limit as a cap_reached, then the child_event")

	// the parent hears both in the same commit (§7.3a): the kernel's
	// cap_reached on steps (a per-turn limit: the turn ended, the child is
	// not held), and the child_event it acts on
	events := h.inbox(f.parent.ID)
	require.Len(t, events, 2)
	assert.Equal(t, domain.MessageKind(domain.TypeCapReached), events[0].Kind)
	r, ok := domain.CapReachedOf(events[0].Payload)
	require.True(t, ok)
	assert.Equal(t, domain.CapReached{Counter: domain.CounterSteps, Scope: domain.CapActor, Actor: f.root.ID, At: 2, Spent: 2, Action: domain.CapStop, Turn: true}, r,
		"its boot step and the turn's one step: the limit was one step after the claim")
	events = events[1:]
	assert.Equal(t, domain.KindChildEvent, events[0].Kind)
	assert.Equal(t, f.root.ID, events[0].FromAgent)
	p := payloadOf(t, events[0])
	assert.Equal(t, "max_steps", p["event"])
	assert.Equal(t, f.root.ID, p["child"])
	assert.Equal(t, "care:worker:1", p["template"])
	assert.Equal(t, "max_steps", p["exit_reason"])
}

// A child parked by its crash policy tells its parent what happened, in the
// commit that parks it.
func TestChildEventOnPark(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: parked()})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	events := h.inbox(f.parent.ID)
	require.Len(t, events, 1)
	assert.Equal(t, domain.KindChildEvent, events[0].Kind)
	p := payloadOf(t, events[0])
	assert.Equal(t, "parked", p["event"])
	assert.Equal(t, "terminated", p["exit_reason"])
	assert.Equal(t, "boom", p["error"])
	assert.Equal(t, "running", p["status"], "the row as it was when it parked")
}

func TestChildExitReasonStalled(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForestWith(forestOpts{child: true, modules: parked()})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "cancelled")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.Equal(t, "stalled", h.eventOf(st[0], domain.LedgerEventPark)["reason"])
	events := h.inbox(f.parent.ID)
	require.Len(t, events, 1)
	assert.Equal(t, "stalled", payloadOf(t, events[0])["exit_reason"])
	assert.Equal(t, domain.ChildEventStalled, payloadOf(t, events[0])["event"], "the parent hears a stall, not a plain park")
}

func TestChildExitReasonProviderError(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: parked()})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = domain.Unavailable("model unavailable after retries", nil) })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	// Between retry attempts the parent is not told (the child_event with
	// exit_reason provider_error comes once the retry wakes are spent:
	// TestRetryWakesExhaustedParksForGood);
	// the park stages the retry wake instead.
	assert.Empty(t, h.inbox(f.parent.ID))
	assert.Equal(t, []string{"error", string(domain.KindWake), domain.LedgerEventPark}, h.sentTypes(st[0]))
	assert.EqualValues(t, 1, h.eventOf(st[0], domain.LedgerEventPark)["retry_attempt"])
}

func TestChildExitReasonTerminatedOnParkedError(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: parked()})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	events := h.inbox(f.parent.ID)
	require.Len(t, events, 1)
	assert.Equal(t, "terminated", payloadOf(t, events[0])["exit_reason"])
}

// The meter a checkpoint carries lands on the step that commits it: a
// declined checkpoint's counters ride along to the next commit, and the
// final output's are the last step's, each with the kernel's step. Agent
// and session sums roll up; the activation's view counts what the turn
// staged as it goes.
func TestCheckpointCostRollsUpThroughDeclinedAndCommittedSteps(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	priced := func(micros int64) domain.Cost {
		return domain.Cost{Priced: true, Total: micros, Source: domain.CostFromSheet}
	}
	toolCost := domain.ToolMeter(priced(50))
	llmCost := domain.ModelMeter(domain.Usage{Input: 10, Output: 2}, priced(700))
	finalCost := domain.ModelMeter(domain.Usage{Input: 12, Output: 3}, priced(900))
	var seen []int64
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// declined by the policy: its counters wait for the model response's commit
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"}]`), Meter: toolCost}); err != nil {
				return err
			}
			seen = append(seen, tc.Meter.Spent(domain.CapSession, domain.CounterCostMicros))
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Meter: llmCost}, domain.CheckpointOpts{ModelResponse: true})
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Meter: finalCost, Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	assert.Equal(t, []int64{50}, seen, "the view counts a declined checkpoint's spend at once")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.Equal(t, toolCost.Plus(llmCost).Plus(domain.Meter{domain.CounterSteps: 1}), st[0].Meter, "the declined checkpoint's counters rode along")
	assert.Equal(t, finalCost.Plus(domain.Meter{domain.CounterSteps: 1}), st[1].Meter)
	assert.EqualValues(t, 1650, h.agent(f.root.ID).Meter.Get(domain.CounterCostMicros))
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1650, ses.Meter.Get(domain.CounterCostMicros))
}

// The ledger events a checkpoint carries commit with it; a declined
// checkpoint's events ride along to the next commit, ahead of that commit's
// own, and the final output's come last. None is dropped or reordered.
func TestCheckpointEventsRideAlongInOrder(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	ev := func(kind string) domain.LedgerEventInput {
		return domain.LedgerEventInput{Kind: kind, Payload: raw(`{"k":"` + kind + `"}`)}
	}
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// declined by the policy: its event waits for the model response's commit
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"}]`), Send: []domain.Send{domain.EventSend(ev("ext.first"))}}); err != nil {
				return err
			}
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Send: []domain.Send{domain.EventSend(ev("ext.second"))}}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
				return err
			}
			// declined again: it rides with the final output
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"b"}]`), Send: []domain.Send{domain.EventSend(ev("ext.third"))}})
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.EventSend(ev("ext.fourth"))}, Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	all, err := h.coord.LedgerSince(context.Background(), f.session.ID, 0, 1000)
	require.NoError(t, err)
	var kinds []string
	for _, e := range all {
		if e.Entry == domain.EntryEvent && domain.ValidEventKind(e.Kind) {
			kinds = append(kinds, e.Kind)
		}
	}
	assert.Equal(t, []string{"ext.first", "ext.second", "ext.third", "ext.fourth"}, kinds)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2, "two commits: the model response, then the final output")
}
