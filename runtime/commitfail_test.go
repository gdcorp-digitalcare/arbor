package runtime

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step commit the store refuses (found by the e2e: a Postgres deadlock
// victim) loses that step and nothing before it. The runtime takes the
// crash path: the turn ends crashed with its crash marker (a turn_crashed
// record, reason crash) in the failed step's place, the lease goes back,
// and the next claim (the next poll) resumes the epoch with the committed
// steps as Resume, the marker last, the failed step's work not among them. The behavior redoes the lost step from there: these use a
// journal-driven stand-in for the loop (a "model call" is a step that has
// to produce an entry the journal lacks), and the seed team app runs the
// same two cases through the real loop (commit_failure_test.go at the
// module root).

var errInjected = domain.Internal("store: deadlock detected (injected)", nil)

// journaled reports whether the resumed steps journal an entry containing s.
func journaled(resume []domain.TurnStep, s string) bool {
	for _, st := range resume {
		if bytes.Contains(st.Entries, []byte(s)) {
			return true
		}
	}
	return false
}

// (i) A child loses a non-final step (its second model response): it
// resumes, asks again, and completes the turn with the calls of an
// unbroken run plus the retried one.
func TestCommitFailureLosingANonFinalStepResumesAndRedoesIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true})
	h.bootDirect(f)
	h.start()
	var calls atomic.Int32
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if !journaled(unfinishedOf(t, tc), "call:set_status") {
				calls.Add(1) // model call 1: a tool call, then its result
				if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["call:set_status"]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
					return err
				}
				if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["result:set_status"]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
					return err
				}
			}
			calls.Add(1) // model call 2: the report
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["reply:report"]`)}, domain.CheckpointOpts{ModelResponse: true})
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("report"), ToAgent: f.parent.ID, Kind: domain.KindChildReport, Payload: raw(`{"text":"report"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()})}})
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && bytes.Contains(c.Out.Recorded, []byte("reply:report"))
	}, errInjected)
	seq := h.post(f, "research this", h.clock.Now())

	first := recv(t, h.beh.started, "Receive")
	end := recv(t, h.turnEnds, "the turn whose commit failed")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome, "a refused commit is a crash")
	committed := h.steps(f.root.ID, first.Agent.Epoch)
	require.Len(t, committed, 3, "the steps before the failed one stand; the failed one left its crash marker only")
	assert.JSONEq(t, `[]`, string(committed[2].Entries))
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(committed[2]).Reason, "the lost turn is on the record")
	assert.Equal(t, []int64{seq}, committed[0].Processed, "the batch went with the first checkpoint")
	assert.Equal(t, "", h.agent(f.root.ID).LeaseHolder, "the lease is released for the resume")

	h.clock.Advance(time.Second)
	h.node.Kick() // the next poll
	resumed := recv(t, h.beh.started, "the resuming Receive")
	assert.Equal(t, first.Agent.Epoch+1, resumed.Agent.Epoch)
	require.Len(t, unfinishedOf(t, resumed), 3, "Resume is the committed steps, the marker last")
	assert.Empty(t, resumed.Batch, "nothing to re-deliver: the batch was committed with step 1")
	end = recv(t, h.turnEnds, "the resumed turn")
	assert.Equal(t, exitFinal, end.Outcome)

	assert.EqualValues(t, 2+1, calls.Load(), "an unbroken run's two calls plus the retried one")
	redo := h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, redo, 2, "the redone report, then the final step")
	assert.JSONEq(t, `["reply:report"]`, string(redo[0].Entries))
	assert.NotContains(t, eventKinds(t, redo[0].Pos-1, h, f), domain.LedgerEventTurnCrashed, "the marker said it; the resume owes no record")
	reports := 0
	for _, m := range h.inbox(f.parent.ID) {
		if m.Kind == domain.KindChildReport && m.FromAgent == f.root.ID {
			reports++
		}
	}
	assert.Equal(t, 1, reports, "the child reported, once")
}

// (ii) A parent loses its final step, the one carrying a join's state and
// deadline wake: the resumed turn sees the join answered in its journal,
// asks the model nothing, and commits the join again, wake scheduled.
func TestCommitFailureLosingTheFinalJoinStepResumesWithoutAModelCall(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	var calls atomic.Int32
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if journaled(unfinishedOf(t, tc), "result:join") {
				return nil // the journal already ended the turn
			}
			calls.Add(1)
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["call:join"]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
				return err
			}
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["result:join"]`)}, domain.CheckpointOpts{ModelResponse: true})
		}
	})
	joinFinal := func() domain.Step {
		return domain.Step{Recorded: raw(`[]`), Done: true, State: raw(`{"join":{"id":"j1","children":["c1"]}}`), Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("join-wake"), ToAgent: f.root.ID, Kind: domain.KindWake,
			Payload: raw(`{"kind":"` + domain.WakeJoinTimeout + `","join":"j1"}`), DeliverAt: h.clock.Now().Add(2 * time.Minute), CreatedAt: h.clock.Now()})}}
	}
	h.beh.script(f.root.ID, joinFinal(), joinFinal())
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == f.root.ID && c.Out.Done }, errInjected)
	h.post(f, "ask two children", h.clock.Now())

	first := recv(t, h.beh.started, "Receive")
	end := recv(t, h.turnEnds, "the turn whose final commit failed")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	lost := h.steps(f.root.ID, first.Agent.Epoch)
	require.Len(t, lost, 3, "the join call and its result stand, then the crash marker")
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(lost[2]).Reason)
	for _, m := range h.inbox(f.root.ID) {
		assert.False(t, domain.IsJoinTimeout(m), "the lost final step's wake was never written")
	}

	h.clock.Advance(time.Second)
	h.node.Kick()
	resumed := recv(t, h.beh.started, "the resuming Receive")
	require.Len(t, unfinishedOf(t, resumed), 3)
	end = recv(t, h.turnEnds, "the resumed turn")
	assert.Equal(t, exitFinal, end.Outcome)
	assert.EqualValues(t, 1, calls.Load(), "the model was not asked again past the join")
	wakes := 0
	for _, m := range h.inbox(f.root.ID) {
		if domain.IsJoinTimeout(m) {
			wakes++
		}
	}
	assert.Equal(t, 1, wakes, "the join's timeout is scheduled")
	assert.True(t, strings.Contains(string(h.agent(f.root.ID).State), `"join"`), "and its state committed")
}

// eventKinds is the kinds of the agent's ledger events after position pos.
func eventKinds(t *testing.T, pos int64, h *harness, f forest) []string {
	t.Helper()
	es, err := h.coord.LedgerSince(context.Background(), f.session.ID, 0, 1000)
	require.NoError(t, err)
	var out []string
	for _, e := range es {
		if e.Entry == domain.EntryEvent && e.Pos > pos && e.FromAgent == f.root.ID {
			out = append(out, e.Kind)
		}
	}
	return out
}

// A store that refuses a turn's final commit every time (a commit-only
// outage, a step it will not take) must not re-run the behavior forever:
// the refused commit is a crash like any other, so the turn writes its
// crash marker, the resumed epochs count toward lifetime.max_retries, and
// the agent parks once they are spent (docs/model.md §2.4, §2.9). Here the
// epoch commits nothing before the refused final step, the case where no
// resume would ever be counted without a marker.
func TestARefusedCommitCountsTowardMaxRetries(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":2}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	for range 10 { // the faults are one shot each: the store refuses ten final commits
		h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
			return c.AgentID == f.root.ID && c.Out.Done && c.Out.Status != domain.AgentParked
		}, errInjected)
	}
	seq := h.post(f, "hi", h.clock.Now())

	receives := 0
	drain := func() {
		for {
			select {
			case <-h.beh.started:
				receives++
				continue
			default:
			}
			return
		}
	}
	for {
		end := recv(t, h.turnEnds, "a turn's end")
		drain() // a Receive that ran did so before its turn ended
		if end.Outcome == exitParked {
			break
		}
		require.Equal(t, ended(domain.TurnEndCrash), end.Outcome, "a refused commit is a crash")
		first := h.steps(f.root.ID, h.agent(f.root.ID).Epoch)
		require.NotEmpty(t, first, "the crash leaves its marker")
		assert.Equal(t, domain.TurnEndCrash, h.crashOf(first[len(first)-1]).Reason)
		require.Less(t, receives, 4, "the behavior re-runs without bound")
		// asserted the retry at once (K-40: a repeated crash waits its backoff)
		h.advanceToNotBefore(f.session.ID, f.root.ID)
		h.node.Kick()
	}
	assert.Equal(t, 2, receives, "lifetime.max_retries crashed turns, then the park without running the behavior")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	st := h.steps(f.root.ID, a.Epoch)
	require.NotEmpty(t, st)
	assert.Equal(t, "max_retries", h.eventOf(st[len(st)-1], domain.LedgerEventPark)["reason"])
	assert.Contains(t, st[len(st)-1].Processed, seq, "the park consumes the batch")
}

// A commit the store refuses for its content and will refuse again (a
// conflict that is not retryable: the step itself is wrong for the store)
// parks the agent at once, whatever the crash policy: a retry would run the
// behavior, model calls included, only to be refused again.
func TestANonRetryableCommitRefusalParksAtOnce(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed()) // DefaultLifetime: onCrash retry
	h.bootDirect(f)
	h.start()
	refusal := domain.Conflict(domain.CodeStepOrder, "expected step 3, got 2 (injected)").WithRetryable(false)
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && c.Out.Done && c.Out.Status != domain.AgentParked
	}, refusal)
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	st := h.steps(f.root.ID, a.Epoch)
	require.Len(t, st, 1, "one final park step")
	park := h.eventOf(st[0], domain.LedgerEventPark)
	assert.Equal(t, "commit_refused", park["reason"])
	assert.Contains(t, park["error"], "injected")
	assert.Equal(t, []int64{seq}, st[0].Processed)
}
