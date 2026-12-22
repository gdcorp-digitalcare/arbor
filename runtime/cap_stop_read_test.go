package runtime

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// readAfterCommitFails is the node's store with one fault of its own: once
// armed for an actor, the first commit of that actor that succeeds makes the
// next read of the actor fail as unavailable, or, when stale, answer with
// the row as it was before the commit parked it (status running). That read
// is the one a turn makes right after a commit that may have reached a stop
// (metered).
type readAfterCommitFails struct {
	Store
	mu    sync.Mutex
	agent string
	stale bool // answer running instead of failing
	armed bool // the next successful commit of agent arms the read's fault
	fail  bool // the next GetAgent(agent) fails
	spent bool // the fault fired
}

func (s *readAfterCommitFails) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	err := coordtest.CommitStamped(ctx, s.Store, nil, c, now)
	s.mu.Lock()
	if err == nil && s.armed && c.AgentID == s.agent {
		s.armed, s.fail = false, true
	}
	s.mu.Unlock()
	return err
}

func (s *readAfterCommitFails) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	s.mu.Lock()
	fail, stale := s.fail && id == s.agent, s.stale
	if fail {
		s.fail, s.spent = false, true
	}
	s.mu.Unlock()
	switch {
	case fail && stale:
		a, err := s.Store.GetAgent(ctx, id)
		a.Status = domain.AgentRunning
		return a, err
	case fail:
		return domain.Agent{}, domain.Unavailable("store unavailable: GetAgent (injected)", nil)
	}
	return s.Store.GetAgent(ctx, id)
}

func (s *readAfterCommitFails) fired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spent
}

// A turn that cannot learn whether its commit crossed a stop does not carry
// on as if it had not (the mutation sweep's triage, 2026-11-13): the read of
// the actor after the crossing commit fails once, and the turn is cut there,
// as a stop cuts it. Before the fix the turn ran its next step and committed
// it as final on the parked actor, spending 300 against a stop at 100.
func TestAFailedReadAfterACrossingCommitCutsTheTurn(t *testing.T) {
	var spy *readAfterCommitFails
	h := newHarnessDeps(t, nil, func(d *Deps) {
		spy = &readAfterCommitFails{Store: d.Coord}
		d.Coord = spy
	})
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	spy.mu.Lock()
	spy.agent, spy.armed = f.root.ID, true
	spy.mu.Unlock()
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[1]`), Meter: domain.Meter{domain.CounterCostMicros: 150}},
		domain.Step{Recorded: raw(`[2]`), Meter: domain.Meter{domain.CounterCostMicros: 150}, Done: true},
	)
	h.post(f, "go", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome, "cut, as a stop cuts it")
	require.True(t, spy.fired(), "the read after the crossing commit failed")
	select {
	case c := <-h.beh.steps:
		t.Fatalf("the behavior ran step %d after the stop", c.Step)
	default:
	}
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "the crossing commit is the turn's last")
	assert.False(t, st[0].Final, "the turn stays unfinished")
	held := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, held.Status, "held")
	assert.EqualValues(t, 150, held.Meter.Get(domain.CounterCostMicros), "nothing is spent past the crossing")
	assert.Empty(t, held.LeaseHolder, "the node let go")
}

// The store holds the cut whatever the turn believes: the read after the
// crossing commit answers with a row the stop has not parked (stale), so
// the turn runs its next step, and the store refuses that commit on the
// actor its stop parked in this epoch (domain.CheckNotCut). The turn ends
// as the stop's cut, with nothing written or spent after the crossing
// commit. Before the fix the second commit was accepted.
func TestTheStoreRefusesACommitAfterTheCutWhenTheTurnMissedIt(t *testing.T) {
	var spy *readAfterCommitFails
	h := newHarnessDeps(t, nil, func(d *Deps) {
		spy = &readAfterCommitFails{Store: d.Coord, stale: true}
		d.Coord = spy
	})
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	spy.mu.Lock()
	spy.agent, spy.armed = f.root.ID, true
	spy.mu.Unlock()
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[1]`), Meter: domain.Meter{domain.CounterCostMicros: 150}},
		domain.Step{Recorded: raw(`[2]`), Meter: domain.Meter{domain.CounterCostMicros: 150}, Done: true},
	)
	h.post(f, "go", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2: the turn missed the stop")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome, "the store's refusal is the cut")
	require.True(t, spy.fired())
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "the crossing commit is the turn's last")
	assert.False(t, st[0].Final)
	held := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, held.Status)
	assert.EqualValues(t, 150, held.Meter.Get(domain.CounterCostMicros), "nothing is spent past the crossing")
	assert.Empty(t, held.LeaseHolder, "the node let go")
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "a cut, not a crash")
}
