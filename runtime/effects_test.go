package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// events is the session's ledger events of kind, in position order.
func (h *harness) events(sessionID, kind string) []domain.LedgerEntry {
	h.t.Helper()
	all, err := domain.SessionEvents(context.Background(), h.coord, sessionID, func(k string) bool { return k == kind })
	require.NoError(h.t, err)
	return all
}

func childSpawn(f forest, name string) domain.Send {
	child := domain.Agent{
		ID: id(name), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	return domain.SpawnSend(child, domain.Message{ID: id(name + "-boot"), Kind: domain.KindBoot, Payload: raw(`{"task":"go"}`)})
}

// Found by the soak (#5): a checkpoint carries the effects its call staged,
// and they commit with that row (§7.2 "effects land at the step boundary"),
// whatever the commit policy, so a crash after a spawn's result was
// journaled still leaves the child, its boot, and the spawn event.
func TestCheckpointCommitsTheCallsSpawnWithItsRow(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitOnEffect; c.ClaimDelayBase = time.Hour })
	f := h.createForest(nil)
	h.bootDirect(f)
	sp := childSpawn(f, "child")
	peer := domain.Message{ID: id("wake"), ToAgent: f.root.ID, Kind: domain.KindWake, Payload: raw(`{"kind":"checkup"}`), DeliverAt: t0.Add(time.Hour)}
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant","tool_calls":["k1"]}]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
				return err
			}
			if err := tc.Checkpoint(ctx, domain.Step{
				Recorded: raw(`[{"role":"tool","id":"k1"}]`),
				Send:     []domain.Send{sp, domain.MessageSend(peer)}, Labels: map[string]string{"stage": "research"},
			}); err != nil {
				return err
			}
			return errors.New("killed after the spawn's result was journaled")
		}
	})
	h.start()
	h.post(f, "research", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	tc := recv(t, h.beh.started, "the child boots while the parent's turn has not finished")
	assert.Equal(t, sp.Spawn.Agent.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindBoot, tc.Batch[0].Kind)
	assert.Equal(t, sp.ID, tc.Batch[0].ID)

	st := h.steps(f.root.ID, 2)
	require.NotEmpty(t, st)
	assert.JSONEq(t, `[{"role":"assistant","tool_calls":["k1"]},{"role":"tool","id":"k1"}]`, string(st[0].Entries),
		"the effect forced the commit; the declined model response rides ahead of it")
	assert.False(t, st[0].Final)

	child := h.agent(sp.Spawn.Agent.ID)
	assert.Equal(t, f.root.ID, child.ParentID)
	assert.Equal(t, h.agent(f.root.ID).Path+"/"+child.ID, child.Path)
	spawns := h.events(f.session.ID, domain.LedgerEventSpawn)
	require.Len(t, spawns, 1)
	assert.Contains(t, string(spawns[0].Payload), sp.Spawn.Agent.ID)
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "research", ses.Labels["stage"], "labels land with the row too")
	assert.NotEmpty(t, h.inbox(f.root.ID), "the staged wake was inserted")
}

// #13: a crash the node sees under retry commits its marker with a
// turn_crashed event {epoch, step, reason, error, policy}.
func TestCrashMarkerRecordsTurnCrashed(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)

	ev := h.events(f.session.ID, domain.LedgerEventTurnCrashed)
	require.Len(t, ev, 1)
	var p domain.TurnCrashedPayload
	require.NoError(t, json.Unmarshal(ev[0].Payload, &p))
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: 2, Step: 1, Reason: domain.TurnEndCrash, Error: "boom", Policy: "retry", Recorded: "crash", Crash: &domain.CrashCause{Reason: "boom"}, Batch: batchSeqs(tc.Batch)}, p, "the batch the turn held, by seq")
	assert.EqualValues(t, 2, ev[0].Epoch)
}

// #13: a turn that crashed without a word (a killed node, a lease lost) is
// recorded by the turn that resumes it, with its first commit, naming the
// crashed epoch and the last step it committed.
func TestResumeRecordsTheSilentCrash(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	ctx := context.Background()
	s1 := h.post(f, "one", h.clock.Now())
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[{"partial":true}]`), Consumed: []int64{s1}}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)

	h.start()
	h.post(f, "two", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")

	ev := h.events(f.session.ID, domain.LedgerEventTurnCrashed)
	require.Len(t, ev, 1)
	var p domain.TurnCrashedPayload
	require.NoError(t, json.Unmarshal(ev[0].Payload, &p))
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: c.Agent.Epoch, Step: 1, Reason: domain.TurnEndLeaseLost, Recorded: "resume"}, p)
	assert.Equal(t, tc.Agent.Epoch, ev[0].Epoch, "written by the resuming turn's commit")
}

// A crash the marker already recorded is not recorded again on resume.
func TestResumeAfterAMarkerRecordsNothingMore(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.post(f, "again", h.clock.Now())
	tc := recv(t, h.beh.started, "resumed Receive")
	require.NotEmpty(t, unfinishedOf(t, tc))
	recv(t, h.beh.steps, "resumed step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Len(t, h.events(f.session.ID, domain.LedgerEventTurnCrashed), 1)
}

// A behavior that will not resume a destructive call in flight (the loop's
// resume table, §7.2) parks the agent whatever onCrash says, with reason
// parked_resume; no crash marker, no retry.
func TestDestructiveResumeParks(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil) // onCrash: retry (the default)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.fail = domain.Conflict(domain.CodeParked, "destructive tool call k1 (delete_account) was in flight when the runtime restarted").WithRetryable(false)
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "parked_resume", p.Reason)
	assert.Contains(t, p.Error, "delete_account")
	assert.Empty(t, h.events(f.session.ID, domain.LedgerEventTurnCrashed), "a park is its own record")
	assert.Len(t, h.events(f.session.ID, domain.LedgerEventPark), 1)
}

// unfinishedOf is the turn an activation resumes, as a behavior reads it:
// from its ledger (domain.UnfinishedTurn).
func unfinishedOf(t testing.TB, tc domain.Activation) []domain.TurnStep {
	t.Helper()
	steps, err := domain.UnfinishedTurn(context.Background(), tc.Ledger, tc.Agent.ID, tc.Agent.Epoch)
	require.NoError(t, err)
	return steps
}

// batchSeqs is a claim's batch as a turn_crashed row records it: its
// messages' seqs.
func batchSeqs(ms []domain.Message) []int64 {
	var out []int64
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}
