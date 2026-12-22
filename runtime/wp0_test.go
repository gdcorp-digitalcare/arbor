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

// ---- a parked resume parks, whatever the crash policy says -----------------

// A behavior that refuses to resume (a destructive tool call was in flight
// when the runtime restarted) returns conflict.parked from Receive. Under
// the default retry policy the runtime used to treat that as a crash: release
// the lease, get reclaimed, park again, forever. The park is a decision, not
// a failure: commit the park step and stop.
func TestParkedResumeParksUnderRetryPolicy(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed()) // lifetime module absent: DefaultLifetime, onCrash retry
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.startFail = domain.Conflict(domain.CodeParked, "destructive tool call x was in flight when the runtime restarted").WithRetryable(false)
	})
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "one final park step")
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed, "the batch is consumed, not retried")
	assert.Equal(t, "parked_resume", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	assert.Equal(t, "error", entries[0].Fields["kind"])
	assert.Contains(t, entries[0].Fields["payload"], "destructive tool call")

	// Nothing is left to resume: another poll claims nothing and the
	// behavior is not asked again.
	h.node.Kick()
	assert.Empty(t, h.steps(f.root.ID, 3), "no new epoch")
	select {
	case <-h.beh.started:
		t.Fatal("Receive was called again: the park was not honored")
	default:
	}
}

// ---- lifetime.maxRetries bounds resumes ------------------------------------

// An agent whose turn has crashed maxRetries times is parked on the next
// claim without running the behavior: a final step whose park event says max_retries,
// an error outbox event, and the batch consumed.
func TestMaxRetriesParksWithoutRunningTheBehavior(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)

	// One crash, simulated directly on the store: claim, commit a non-final
	// marker step (as crashMarker would), release without a final step.
	ctx := context.Background()
	seq := h.post(f, "hi", h.clock.Now())
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Send: crashMarker(c.Agent.Epoch, 1)}}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))

	h.start()
	h.node.Kick() // the unfinished turn is due work
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran although the retry budget was spent")
	default:
	}

	a := h.agent(f.root.ID)
	assert.EqualValues(t, 3, a.Epoch)
	st := h.steps(f.root.ID, 3)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Equal(t, "max_retries", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	assert.Equal(t, "error", entries[0].Fields["kind"])
	assert.Contains(t, entries[0].Fields["payload"], "max_retries")
	assert.Equal(t, 0, a.FailedTurns, "the park is a final commit; the count resets")
}

// Evictions do not count toward lifetime.maxRetries, however many of them
// the store has already tallied: nobody is left to mark a lost epoch as
// lease_lost at the moment it happens (silentCrash does that belatedly, on
// the turn that resumes it), so the policy reads an unmarked last step the
// same way as silentCrash does, and does not park on the strength of it
// alone. Two evictions push the store's count to lifetime.maxRetries by
// themselves; the third claim still runs the behavior, which then crashes
// for real.
func TestEvictedResumesDoNotCountTowardMaxRetries(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":2}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	ctx := context.Background()
	seq := h.post(f, "hi", h.clock.Now())

	// Evicted once: claimed, committed one step of real work, then lost the
	// lease. No release, no marker: nobody is there to write one.
	c1, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: c1.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)

	// Evicted again, resuming the first eviction the same way.
	c2, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 1, c2.Agent.FailedTurns, "the store already counted the first eviction")
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`)}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)

	// The store's count has already reached maxRetries from the two
	// evictions alone; the policy must not hold them against the agent.
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.start()
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive: two evictions are not two failures")
	assert.Equal(t, 2, tc.Agent.FailedTurns, "the store still counted both evictions")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome,
		"it crashes once, for real, now that it was let through")

	marker := h.steps(f.root.ID, tc.Agent.Epoch)
	require.NotEmpty(t, marker)
	last := marker[len(marker)-1]
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(last).Reason)
	// The same commit records the evicted epoch it resumed (silentCrash).
	var resumed []domain.TurnCrashedPayload
	for _, e := range h.sentBy(last) {
		var p domain.TurnCrashedPayload
		if e.Type == domain.LedgerEventTurnCrashed && json.Unmarshal(e.Body, &p) == nil && p.Recorded == "resume" {
			resumed = append(resumed, p)
		}
	}
	require.Len(t, resumed, 1)
	assert.Equal(t, domain.TurnEndLeaseLost, resumed[0].Reason)
	assert.Equal(t, c2.Agent.Epoch, resumed[0].Epoch)
}

// Three real crashes still park at maxRetries: unlike an eviction, each one
// leaves its own marker (a turn_crashed event, reason crash), so the policy counts every one of
// them.
func TestThreeRealCrashesStillPark(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":2}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	ctx := context.Background()
	seq := h.post(f, "hi", h.clock.Now())

	// Two real crashes, simulated directly on the store.
	c1, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: c1.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Send: crashMarker(c1.Agent.Epoch, 1)}}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, f.root.ID, c1.Agent.Epoch))

	// asserted the retry at once (K-40: a repeated crash waits its backoff)
	h.advanceToNotBefore(f.session.ID, f.root.ID)
	c2, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 1, c2.Agent.FailedTurns)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Send: crashMarker(c2.Agent.Epoch, 1)}}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, f.root.ID, c2.Agent.Epoch))

	// The third resume sees FailedTurns == maxRetries, and the last marker
	// really was a crash: it parks without running the behavior.
	h.start()
	// asserted the retry at once (K-40: a repeated crash waits its backoff)
	h.advanceToNotBefore(f.session.ID, f.root.ID)
	h.node.Kick()
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran although the retry budget was spent")
	default:
	}
}

// A crash under retry with budget remaining still retries. The crash leaves a
// non-final marker step in the journal (so the store counts it and the ledger
// shows it), the batch stays due and is re-delivered, and the behavior sees
// the count on the reclaim.
func TestRetryWithinBudgetRerunsTheBehavior(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":2}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)
	marker := h.steps(f.root.ID, 2)
	require.Len(t, marker, 1, "the crash is a non-final marker step")
	assert.False(t, marker[0].Final)
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(marker[0]).Reason)
	assert.Empty(t, marker[0].Processed, "nothing consumed: the batch is retried")

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive on reclaim")
	assert.Equal(t, 1, tc.Agent.FailedTurns)
	assert.Len(t, tc.Batch, 1, "the batch is re-delivered under retry")
	assert.Len(t, unfinishedOf(t, tc), 1, "the marker step is what is resumed")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, 0, h.agent(f.root.ID).FailedTurns)
}

// ---- a declined checkpoint carries its entries into the next commit --------

// Under every-model-call and on-effect the runtime declines some checkpoints.
// The entries handed to a declined checkpoint must still reach the journal
// exactly once, ahead of whatever commits next.
func TestDeclinedCheckpointEntriesCarryIntoNextCommit(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// tool results: declined under every-model-call
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"},{"role":"tool","id":"b"}]`)})
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"done"}]`), Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "one commit: the declined entries ride with the final step")
	assert.JSONEq(t, `[{"role":"tool","id":"a"},{"role":"tool","id":"b"},{"role":"assistant","text":"done"}]`, string(st[0].Entries))
}

// A checkpoint that carries the agent's state (a module tool changed its
// key of it) is never declined, and the state lands with it: a resumed
// turn finds it.
func TestACheckpointCarryingStateCommitsIt(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	var mid domain.Agent
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"pin"}]`), State: raw(`{"artifacts":{"pinned":[{"kind":"lore","name":"mill"}]}}`)}); err != nil {
				return err
			}
			var err error
			mid, err = h.coord.GetAgent(ctx, f.root.ID)
			return err
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"done"}]`), Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	assert.JSONEq(t, `{"artifacts":{"pinned":[{"kind":"lore","name":"mill"}]}}`, string(mid.State), "committed with the checkpoint, before the final step")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2, "the checkpoint was not declined")
}

// ---- the engine drains merged messages through the turn context ------------

// A behavior that runs the whole loop inside one step still sees what
// arrived mid-turn: Drain hands over the due messages the wake policy lets
// in, and the step that consumes them commits them.
func TestDrainHandsMidTurnMessagesToTheStep(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	var drained []domain.Message
	h.beh.set(func(b *fakeBehavior) {
		b.gated = true
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			drained = tc.Drain(ctx)
			return nil
		}
	})
	first := h.post(f, "first", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	second := h.post(f, "second", h.clock.Now()) // arrives mid-step
	close(call.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	require.Len(t, drained, 1)
	assert.Equal(t, second, drained[0].Seq)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.ElementsMatch(t, []int64{first, second}, st[0].Processed, "both messages are consumed by the step that saw them")
}

// A step's subtree terminations and label changes reach the store with the
// commit: the child closes, the session carries the label.
func TestStepEffectsTerminateSubtreeAndSetLabels(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{labels: map[string]string{"channel": "web"}})
	h.bootDirect(f)
	h.start()
	child := domain.Agent{ID: id("child"), DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: raw(`{}`),
		Modules: modulesOf(zeroWake), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	// the child's boot is far off, so it never runs here and stays inspectable
	boot := domain.Message{ID: id("boot"), Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: t0.Add(100 * time.Hour), CreatedAt: t0}
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Done: true},
		domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.TerminateSend(child.ID)}, Labels: map[string]string{"sale_captured": "true"}, Done: true},
	)
	h.post(f, "spawn", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	spawned, err := h.coord.GetAgent(context.Background(), child.ID)
	require.NoError(t, err)
	assert.Equal(t, f.root.ID, spawned.ParentID)
	assert.Equal(t, domain.AgentInitializing, spawned.Status)

	h.post(f, "wrap up", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	closing, err := h.coord.GetAgent(context.Background(), child.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, closing.Status, "the child's subtree closed with the commit")
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "true", ses.Labels["sale_captured"])
	assert.Equal(t, "web", ses.Labels["channel"], "other labels kept")
	root, err := h.coord.GetAgent(context.Background(), f.root.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, root.Status)
}

func modulesOf(wake string) map[string]json.RawMessage {
	return map[string]json.RawMessage{domain.ModuleWake: raw(wake)}
}

// The boot turn sees only the boot (§3): a message that arrived before the
// agent booted is the next turn's, delivered right after.
func TestBootTurnSeesOnlyTheBoot(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	h.start()
	// The notice for this message is what makes the node claim; the boot
	// has been due since the session was created, so the claim hands both.
	h.post(f, "early", h.clock.Now())

	tc := recv(t, h.beh.started, "boot Receive")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindBoot, tc.Batch[0].Kind)
	assert.Equal(t, domain.AgentInitializing, tc.Agent.Status)
	recv(t, h.beh.steps, "boot step")
	recv(t, h.turnEnds, "boot turn end")

	tc = recv(t, h.beh.started, "next Receive")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindUserMsg, tc.Batch[0].Kind)
	assert.Equal(t, domain.AgentRunning, tc.Agent.Status)
	recv(t, h.beh.steps, "next step")
	recv(t, h.turnEnds, "next turn end")

	boot := h.steps(f.root.ID, 1)
	require.Len(t, boot, 1)
	assert.Len(t, boot[0].Processed, 1, "the boot turn consumed the boot alone")
	next := h.steps(f.root.ID, 2)
	require.Len(t, next, 1)
	assert.Len(t, next[0].Processed, 1, "the early message was consumed by the turn after")
}
