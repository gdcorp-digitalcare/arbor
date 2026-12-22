package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// successorLifecycle is runtime.Lifecycle as the root wires it, cut down to
// the successor (docs/model.md §2.1 "The successor"): Closed is where the
// node opens the successor right after the close, Retry where every sweep
// opens what is still owed. dead makes Closed do nothing: the node died
// between the close and the successor's open.
type successorLifecycle struct {
	coord interface {
		domain.Sessions
	}
	mu     sync.Mutex
	dead   bool
	closed []string
	opened []string
}

func (l *successorLifecycle) Closed(ctx context.Context, sessionID string) {
	l.mu.Lock()
	l.closed = append(l.closed, sessionID)
	dead := l.dead
	l.mu.Unlock()
	if !dead {
		l.open(ctx, sessionID)
	}
}

func (l *successorLifecycle) Retry(ctx context.Context) { l.open(ctx, "") }

// open creates the successor each owed row names, as the root's opener
// does (a session in the predecessor's partition, linked by its create).
func (l *successorLifecycle) open(ctx context.Context, sessionID string) {
	owed, err := l.coord.OwedLifecycleCalls(ctx, sessionID, 0)
	if err != nil {
		return
	}
	for _, c := range owed {
		if c.Call != domain.KernelSessionSuccessor {
			continue
		}
		pred, err := l.coord.GetSession(ctx, c.Session)
		if err != nil {
			continue
		}
		next := domain.Session{ID: id("successor"), Definition: domain.Definition{App: pred.App, Release: pred.Release, Partition: pred.Partition,
			PartitionMode: pred.PartitionMode, Params: raw(`{}`)}, Status: domain.SessionRunning, Predecessor: pred.ID, CreatedAt: t0}
		if l.coord.CreateSession(ctx, next, nil, nil, nil) == nil {
			l.mu.Lock()
			l.opened = append(l.opened, next.ID)
			l.mu.Unlock()
		}
	}
}

// heldClaims is the node's store with its claims held shut while held is
// set: no agent is claimed (ClaimAgent claims nothing, ClaimDue finds
// nothing due), so a crashed turn's retry waits until the test has read
// what the crash left and opens the gate.
type heldClaims struct {
	Store
	held atomic.Bool
}

func (c *heldClaims) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	if c.held.Load() {
		return domain.Claim{}, false, nil
	}
	return c.Store.ClaimAgent(ctx, agentID, node, ttl, now)
}

func (c *heldClaims) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	if c.held.Load() {
		return nil, nil
	}
	return c.Store.ClaimDue(ctx, node, ttl, limit, now)
}

// A crash anywhere in a successor's handover leaves a consistent state
// (docs/model.md §2.1): the close and the successor's owed open are one
// write, so a commit that fails while closing leaves neither (the session
// runs on, nothing is owed, the turn is resumed); once the close commits,
// the open is owed and holds the partition, so a node that dies before it
// opens the successor loses nothing: the next sweep opens it, and the
// create links both rows and settles what was owed.
func TestASuccessorsHandoverSurvivesACrashAtEachPoint(t *testing.T) {
	life := &successorLifecycle{dead: true}
	claims := &heldClaims{}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Lifecycle = life; claims.Store = d.Coord; d.Coord = claims })
	life.coord = h.coord
	f := h.createForestWith(forestOpts{partition: "acme", mode: domain.PartitionOne})
	h.bootDirect(f)
	h.start()
	ending := domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true, Send: []domain.Send{
		domain.OutboxSend(domain.OutboxEvent{AgentID: f.root.ID, Kind: domain.KindOutcome,
			Payload: raw(`{"status":"succeeded","end_reason":"resolved","successor":{"params":{"chapter":2}}}`)}),
		{To: domain.Address(f.root.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"resolved"}`)},
	}}
	closing := domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}
	h.beh.script(f.root.ID, ending, closing, closing)
	// the closing commit fails, and the claims shut as it does: the crashed
	// turn hands its lease back, and its retry must wait until the lost
	// close has been read (under load a retry claimed at once committed the
	// close before the reads below)
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		lost := c.AgentID == f.root.ID && c.Out.Status == domain.AgentClosed
		if lost {
			claims.held.Store(true)
		}
		return lost
	}, errInjected)
	h.post(f, "the end of chapter one", h.clock.Now())
	ctx := context.Background()

	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the turn that ends the session").Outcome)
	assert.Equal(t, ended(domain.TurnEndCrash), h.turnEndOf(f.root.ID, "the closing turn, its commit lost").Outcome)
	ses, err := h.coord.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, ses.Status, "a lost close closes nothing")
	owed, err := h.coord.OwedLifecycleCalls(ctx, f.session.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, owed, "and owes nothing")

	claims.held.Store(false)
	h.clock.Advance(time.Second)
	h.node.Kick()
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the closing turn, resumed").Outcome)
	ses, err = h.coord.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
	owed, err = h.coord.OwedLifecycleCalls(ctx, f.session.ID, 0)
	require.NoError(t, err)
	require.Len(t, owed, 1, "the close owes the successor's open, in its own write")
	assert.Equal(t, domain.KernelSessionSuccessor, owed[0].Call)
	life.mu.Lock()
	assert.Equal(t, []string{f.session.ID}, life.closed, "the node was told of the close")
	assert.Empty(t, life.opened, "and died before it opened the successor")
	life.mu.Unlock()

	// held: nothing else opens in the partition meanwhile
	other := domain.Session{ID: id("other"), Definition: domain.Definition{App: "care", Partition: "acme", PartitionMode: domain.PartitionOne}, Status: domain.SessionRunning, CreatedAt: t0}
	err = h.coord.CreateSession(ctx, other, nil, nil, nil)
	assert.True(t, domain.HasCode(err, domain.CodePartitionContinuing), "%v", err)

	// the next sweep opens it
	h.node.Sweep()
	life.mu.Lock()
	require.Len(t, life.opened, 1, "the sweep opened the successor")
	next := life.opened[0]
	life.mu.Unlock()
	ses, err = h.coord.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, next, ses.Successor, "linked")
	owed, err = h.coord.OwedLifecycleCalls(ctx, f.session.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, owed, "settled by the successor's create")
	h.node.Sweep()
	life.mu.Lock()
	assert.Len(t, life.opened, 1, "a later sweep opens nothing more")
	life.mu.Unlock()
}
