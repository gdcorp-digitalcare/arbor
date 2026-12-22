package runtime

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// K-87: a configured node id shared by two live processes. The other
// process's claim takes this one's lease under the same holder name, so a
// commit refused stale finds this node's own id in lease_holder at an epoch
// this process never claimed. One error line an episode says so.

const sharedIDLine = "a node id must be unique among live processes"

// staleCommitBy runs the zombie scenario (TestStaleCommitEndsTurn): the lease
// lapses and taker claims the actor (the evict notice is lost); the turn's
// commit is then refused. failGet makes the read the check does fail.
func staleCommitBy(t *testing.T, taker string, failGet bool) string {
	t.Helper()
	logs := &lockedBuffer{}
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Coord = deafCoord{d.Coord}
		if failGet {
			d.Coord = &getAgentAfterStale{Store: d.Coord}
		}
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + 1)
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, taker, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "%s takes the lapsed lease", taker)
	close(c1.Release)
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndStale), end.Outcome)
	return logs.String()
}

func TestSharedNodeIDIsNamedWhenAStaleCommitFindsOurIDAtAnEpochWeNeverClaimed(t *testing.T) {
	out := staleCommitBy(t, nodeA, false)
	assert.Contains(t, out, sharedIDLine)
	assert.Contains(t, out, "level=ERROR")
	assert.Contains(t, out, "node.id="+nodeA)
	assert.Equal(t, 1, countOf(out, sharedIDLine), "one line")
}

func TestADifferentNodeIDTakingTheLeaseIsNotASharedID(t *testing.T) {
	out := staleCommitBy(t, nodeB, false)
	assert.Contains(t, out, "zombie", "the turn still ends stale")
	assert.NotContains(t, out, sharedIDLine)
}

func TestAFailingGetAgentLogsNothingNewAndTheTurnEndsStale(t *testing.T) {
	out := staleCommitBy(t, nodeA, true)
	assert.Contains(t, out, "zombie")
	assert.NotContains(t, out, sharedIDLine)
}

// getAgentAfterStale fails every GetAgent made after a commit was refused
// stale: the read the shared-id check makes.
type getAgentAfterStale struct {
	Store
	stale atomic.Bool
}

func (s *getAgentAfterStale) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	err := s.Store.CommitStep(ctx, c, now)
	if domain.HasCode(err, domain.CodeStaleEpoch) {
		s.stale.Store(true)
	}
	return err
}

func (s *getAgentAfterStale) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	if s.stale.Load() {
		return domain.Agent{}, errors.New("store: no answer")
	}
	return s.Store.GetAgent(ctx, id)
}

func countOf(s, sub string) int {
	n := 0
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			n++
		}
	}
	return n
}
