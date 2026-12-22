package runtime

import (
	"bytes"
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Found by the two-node Postgres tests (TestPostgresEvictedTurnEndsWithoutCrashing,
// 2026-10-03): a step that returns after its turn context was cancelled was
// committed under that cancelled context. The memory store ignored the
// context and fenced the commit (stale); Postgres failed the call as
// unavailable, which ended the turn as a crash with an ERROR log. The
// runtime now asks why the turn context is done before it commits: an
// evicted turn commits nothing, a shutdown commits the finished step on a
// detached context so "committed steps stand" (model.md §8).

// countingCoord counts the CommitStep calls the node makes.
type countingCoord struct {
	Store
	mu      sync.Mutex
	commits []error
}

func (c *countingCoord) CommitStep(ctx context.Context, sc domain.StepCommit, now time.Time) error {
	err := coordtest.CommitStamped(ctx, c.Store, nil, sc, now)
	c.mu.Lock()
	c.commits = append(c.commits, err)
	c.mu.Unlock()
	return err
}

func (c *countingCoord) calls() []error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]error(nil), c.commits...)
}

// lockedBuffer is a log sink safe to read while the node writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newCountingHarness(t *testing.T) (*harness, *countingCoord, *lockedBuffer) {
	t.Helper()
	logs := &lockedBuffer{}
	var cc *countingCoord
	h := newHarnessDeps(t, nil, func(d *Deps) {
		cc = &countingCoord{Store: d.Coord}
		d.Coord = cc
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	return h, cc, logs
}

// An evict notice cancels the turn mid-step; the step then returns a
// finished output. The runtime does not try to commit it (the store would
// fence it, or, on Postgres, fail the cancelled call): the turn ends
// lease_lost, no commit reaches the store, and nothing is logged at ERROR.
func TestEvictedMidStepCommitsNothing(t *testing.T) {
	h, cc, logs := newCountingHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + time.Second)
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "node-b takes the lapsed lease; the store sends the evict notice")
	recv(t, call.Ctx.Done(), "the evict notice cancels the turn")
	close(call.Release) // the step returns a finished, final output anyway

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	assert.Equal(t, tc.Agent.Epoch, end.Epoch)
	assert.Empty(t, cc.calls(), "no commit reaches the store after the evict")
	assert.Empty(t, h.steps(f.root.ID, tc.Agent.Epoch), "nothing written under the evicted epoch")
	assert.Equal(t, nodeB, h.agent(f.root.ID).LeaseHolder, "the new holder's lease is untouched")
	assert.Equal(t, 0, h.node.Residents())
	assert.NotContains(t, logs.String(), "level=ERROR")
}

// Shutdown begins while a step is in flight; the step finishes. Its commit
// runs on a context detached from the cancelled turn, so the finished work
// lands ("committed steps stand"); then the lease is handed back.
func TestShutdownMidStepCommitsTheFinishedStep(t *testing.T) {
	h, cc, logs := newCountingHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	seq := h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.cancel() // shutdown begins
	recv(t, call.Ctx.Done(), "shutdown cancels the turn")
	close(call.Release)

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome)
	h.stop()

	calls := cc.calls()
	require.Len(t, calls, 1, "exactly one commit")
	assert.NoError(t, calls[0])
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "the finished step stands")
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed)
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "shutdown hands the lease back")
	assert.NotContains(t, logs.String(), "level=ERROR")
}

// Shutdown mid-step on a non-final step: the finished step commits, and
// the turn ends there (shutdown) rather than running another step on a
// cancelled context, recording why with a marker step; the next claim
// resumes after it.
func TestShutdownMidStepEndsTheTurnAfterTheCommit(t *testing.T) {
	h, cc, logs := newCountingHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"thinking"}]`)})
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.cancel()
	recv(t, call.Ctx.Done(), "shutdown cancels the turn")
	close(call.Release)

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndShutdown), end.Outcome)
	h.stop()

	require.Len(t, cc.calls(), 2, "the finished step commits, then the shutdown's marker")
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	assert.False(t, st[0].Final)
	assert.False(t, st[1].Final)
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: tc.Agent.Epoch, Step: 2, Reason: domain.TurnEndShutdown, Recorded: domain.TurnCrashedMarked, Batch: batchSeqs(tc.Batch)}, h.crashOf(st[1]))
	select {
	case c := <-h.beh.steps:
		t.Fatalf("no further step runs after shutdown; got step %d", c.Step)
	default:
	}
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "shutdown hands the lease back")
	assert.NotContains(t, logs.String(), "level=ERROR")
}

// deafCoord never delivers an evict notice (NOTIFY is best effort; a lost
// one leaves the epoch fence as the only guard), so a test can reach the
// fence deterministically: with notices, the memory store's evict races
// the step's release, and since an evicted turn no longer commits, the
// fence would only be reached when the notice lost the race.
type deafCoord struct{ Store }

func (deafCoord) WatchEvict(context.Context) (<-chan domain.EvictNotice, error) {
	return make(chan domain.EvictNotice), nil
}
