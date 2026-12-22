package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest/stress"
)

// rows counts what the store keeps, per table-like collection: after every
// session is deleted, each must be empty.
func (s *CoordinationStore) rows(context.Context) (map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	steps, index := 0, 0
	for _, st := range s.steps {
		steps += len(st)
	}
	for _, rs := range s.index {
		index += len(rs)
	}
	return map[string]int{"sessions": len(s.sessions), "agents": len(s.agents), "messages": len(s.messages), "steps": steps,
		"outbox": len(s.outbox), "events": len(s.events), "bindings": len(s.bindings), "deliveries": len(s.deliveries),
		"index": index, "origin_pos": len(s.originPos), "owed": len(s.owed), "blobs": len(s.blobs), "rekeys": len(s.rekeys)}, nil
}

// The kernel under random interleavings (docs/model.md §2 "Stress tests"):
// the sequential, exact mode against the reference model.
func TestStressSequential(t *testing.T) {
	stress.Sequential(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	}, stress.Budget{Seeds: 12, First: 1, Ops: 250, Shrink: 400, Cover: true, Consistency: nightlyRunsConsistency, Process: osProcess()})
}

// The fixed seeds and traces (stress.Fixed): each once found a defect,
// run at what reached it.
func TestStressFixed(t *testing.T) {
	stress.Fixed(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	})
}

// The concurrent mode: two nodes and three clients at once, the invariants
// at quiescence (run it under -race).
func TestStressConcurrent(t *testing.T) {
	stress.Concurrent(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	}, stress.Budget{Seeds: 10, First: 1, Ops: 150, Cover: true, Process: osProcess()})
}

// refusingCommits is the memory store refusing every commit as internal: a
// concurrent run that fails for certain.
type refusingCommits struct{ *CoordinationStore }

func (refusingCommits) CommitStep(context.Context, domain.StepCommit, time.Time) error {
	return domain.Internal("refused for the test", nil)
}

// A concurrent failure is reported with its history, written to
// ARBOR_STRESS_OUT before the report names it.
func TestAConcurrentFailureIsReportedWithItsHistory(t *testing.T) {
	dir := t.TempDir()
	p := osProcess()
	p.Getenv = func(k string) string { return map[string]string{"ARBOR_STRESS_OUT": dir}[k] }
	report := stress.ConcurrentSeed(t, "memory", func(testing.TB) stress.Harness {
		return stress.Harness{Store: refusingCommits{NewCoordinationStore()}}
	}, 7, stress.Budget{Ops: 60, Process: p}, nil)
	path := filepath.Join(dir, "stress-memory-concurrent-seed7.txt")
	require.Contains(t, report, fmt.Sprintf("stress (concurrent): memory failed on seed 7 of generator %d: ", stress.GeneratorVersion))
	require.Contains(t, report, "was refused: internal")
	require.Contains(t, report, fmt.Sprintf("replay: a concurrent failure is replayed from its history, not from the seed alone (ARBOR_STRESS_SEED=7 reproduces each worker's workload of generator %d, not the order the scheduler chose): ", stress.GeneratorVersion)+path)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	h := string(b)
	assert.Contains(t, h, fmt.Sprintf("stress (concurrent): memory failed on seed 7 of generator %d\n", stress.GeneratorVersion))
	assert.Contains(t, h, fmt.Sprintf("replayed from this history, not from the seed alone: ARBOR_STRESS_SEED=7 (generator %d)", stress.GeneratorVersion))
	// the refused commit, among the calls of the agent the message names
	assert.Regexp(t, `calls of \S+:\n(?:  .*\n)*?  +\d+-\d+ +node-[ab] +claim +node node-[ab] \S+ e\d+ at \d\d:\d\d:\d\d\.\d{3} expires \d\d:\d\d:\d\d\.\d{3} ok\n`, h)
	assert.Regexp(t, `node-[ab] +commit +node node-[ab] \S+ e\d+ s1 at \d\d:\d\d:\d\d\.\d{3} refused internal`, h)
	assert.Contains(t, h, "\nevery call (")
}

// The interleaving behind seed 2077000256's LeaseExclusive (the nightly
// run, 2026-11-13), on the store: a claim under node-a's name at 16.198,
// node-a's renewal carrying 02.000 applied after it. The store holds what
// it applied last, so the lease ends at 32.000 and node-b's claim at 32.217
// is granted; the claim's hand-back then finds a newer epoch. The
// harness's lease check reads this history as no violation
// (domain/coordtest/stress, TestLeaseChecks).
func TestARenewalCarryingAnOlderTimeShortensTheLease(t *testing.T) {
	ctx := context.Background()
	t0 := stress.T0()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	r2 := domain.Agent{ID: "r2", SessionID: "s1", DefinitionURN: "care:r2:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{r2}, nil, nil))
	_, ok, err := s.ClaimAgent(ctx, "r2", "node-a", stress.TTL, at(1000))
	require.NoError(t, err)
	require.True(t, ok)
	c2, ok, err := s.ClaimAgent(ctx, "r2", "node-a", stress.TTL, at(16198))
	require.NoError(t, err)
	require.True(t, ok)
	renewed, err := s.RenewLeases(ctx, "node-a", []string{"r2"}, stress.TTL, at(2000))
	require.NoError(t, err)
	require.Equal(t, []string{"r2"}, renewed)
	a, err := s.GetAgent(ctx, "r2")
	require.NoError(t, err)
	assert.Equal(t, "node-a", a.LeaseHolder)
	assert.Equal(t, int64(2), a.Epoch)
	assert.Equal(t, at(32000), *a.LeaseExpiresAt, "the renewal applied last sets the lease")
	c3, ok, err := s.ClaimAgent(ctx, "r2", "node-b", stress.TTL, at(32217))
	require.NoError(t, err)
	require.True(t, ok, "past the lease the store holds, node-b's claim is granted")
	assert.Equal(t, int64(3), c3.Agent.Epoch)
	err = s.ReleaseLease(ctx, "r2", c2.Agent.Epoch)
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "%v", err)
}

// Found by the stress test (seed 1051, once "fork-resurrects-closed"): a
// closed root, then a session fact, then a fact appended in the root's
// name; a fork at the session fact has the root closed, as it was there (a
// close takes a position, domain.Agent.ClosedPos).
func TestForkKeepsAClosedAgentClosed(t *testing.T) {
	ctx := context.Background()
	t0 := stress.T0()
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	one := domain.Agent{ID: "one", SessionID: "s1", DefinitionURN: "care:one:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	two := domain.Agent{ID: "two", SessionID: "s1", DefinitionURN: "care:two:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{one, two}, nil, nil))
	_, err := s.KillSubtree(ctx, "two", t0)
	require.NoError(t, err)
	p, err := s.JoinParticipant(ctx, "s1", domain.Participant{Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: t0}, 0)
	require.NoError(t, err)
	require.NoError(t, s.AppendEvents(ctx, "s1", []domain.LedgerEvent{{AgentID: "two", Kind: domain.LedgerEventModuleFailed, Payload: json.RawMessage(`{}`)}}, t0))
	l, err := s.LedgerEvents(ctx, "s1", []string{domain.LedgerEventParticipantJoined}, 0, 0)
	require.NoError(t, err)
	require.Len(t, l, 1, p.ID)
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: "s1", At: l[0].Pos, NewID: "f1", AgentIDs: map[string]string{"one": "f-one", "two": "f-two"}, By: "op"}, t0.Add(time.Minute))
	require.NoError(t, err)
	got, err := s.GetAgent(ctx, "f-two")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, got.Status, "two was closed at the fork point")
}

// Found by the stress test (concurrent, seed 10: "teardown delete f148:
// conflict.session_open"): a fork taken where every actor it copies was
// closed (a finished session forked at its end) was born running with no
// one alive. Nothing closed it on its own, so the teardown, which kills
// every actor not closed and then deletes the session, found nothing to
// kill and the delete was refused. The shape replayed in order, with no
// scheduler: a fork is now born in the state its actors put it in, so the
// liveness check passes at once and the teardown deletes it.
func TestAForkOfClosedActorsIsBornClosedAndTornDown(t *testing.T) {
	ctx := context.Background()
	t0 := stress.T0()
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	one := domain.Agent{ID: "one", SessionID: "s1", DefinitionURN: "care:one:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	two := domain.Agent{ID: "two", SessionID: "s1", DefinitionURN: "care:two:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{one, two}, nil, nil))
	for _, id := range []string{"one", "two"} {
		_, err := s.KillSubtree(ctx, id, t0)
		require.NoError(t, err)
	}
	l, err := s.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	head := l[len(l)-1].Pos
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: "s1", At: head, NewID: "f148", AgentIDs: map[string]string{"one": "one~f148", "two": "two~f148"}, By: "u2"}, t0.Add(time.Minute))
	require.NoError(t, err)

	now := t0.Add(time.Hour)
	snap, err := stress.Observe(ctx, s, []string{"s1", "f148"}, nil, now)
	require.NoError(t, err)
	assert.Empty(t, stress.Quiescent(snap, now), "no session is left running with every actor closed")

	// the concurrent mode's teardown: kill what is not closed, then delete
	for _, sid := range []string{"s1", "f148"} {
		agents, err := s.ListAgents(ctx, sid)
		require.NoError(t, err)
		for _, a := range agents {
			assert.Equal(t, domain.AgentClosed, a.Status, "%s: nothing to kill", a.ID)
		}
		ok, err := s.DeleteSession(ctx, sid)
		require.NoError(t, err, sid)
		assert.True(t, ok, sid)
	}
}

// The converse: a root killed after the fork point writes no row of its
// own, and a fork before its kill has it as it was there, alive (the old
// rule read "closed now, and nothing of it past the point" as closed then).
func TestForkKeepsARootKilledLaterAlive(t *testing.T) {
	ctx := context.Background()
	t0 := stress.T0()
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	one := domain.Agent{ID: "one", SessionID: "s1", DefinitionURN: "care:one:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	two := domain.Agent{ID: "two", SessionID: "s1", DefinitionURN: "care:two:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{one, two}, nil, nil))
	_, err := s.JoinParticipant(ctx, "s1", domain.Participant{Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: t0}, 0)
	require.NoError(t, err)
	l, err := s.LedgerEvents(ctx, "s1", []string{domain.LedgerEventParticipantJoined}, 0, 0)
	require.NoError(t, err)
	require.Len(t, l, 1)
	_, err = s.KillSubtree(ctx, "two", t0)
	require.NoError(t, err)
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: "s1", At: l[0].Pos, NewID: "f1", AgentIDs: map[string]string{"one": "f-one", "two": "f-two"}, By: "op"}, t0.Add(time.Minute))
	require.NoError(t, err)
	got, err := s.GetAgent(ctx, "f-two")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentInitializing, got.Status, "two was alive at the fork point")
	assert.Zero(t, got.ClosedPos)
}

// Found by the stress test (seed 10191, once "fork-index-gap"): a step
// sent to a child, then spawned it, and a fork between the two left a gap
// in the sender's own ledger. A send to a child now follows its spawn
// (domain.CheckSpawnOrder): the commit is refused whole and writes nothing.
func TestCommitRefusesASendAheadOfItsSpawn(t *testing.T) {
	ctx := context.Background()
	t0 := stress.T0()
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:root:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	c, ok, err := s.ClaimAgent(ctx, "root", "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	kid := domain.Agent{ID: "kid", DefinitionURN: "care:kid:1", MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	before, err := s.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, Send: []domain.Send{
		{To: "kid", Type: string(domain.KindPeerMsg), Body: json.RawMessage(`{}`)},
		{To: domain.ToOutside, Type: "note"},
		domain.SpawnSend(kid, domain.Message{ID: "boot", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`)}),
	}}}, t0)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	after, err := s.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, before, after, "nothing written")
	_, err = s.GetAgent(ctx, "kid")
	assert.True(t, domain.HasCode(err, "not_found.agent"))
}

// osProcess is the process the stress harness reads ARBOR_STRESS_* from
// and writes a failing trace into (stress.Process).
func osProcess() stress.Process {
	return stress.Process{Getenv: os.Getenv, ReadFile: os.ReadFile, TempDir: os.TempDir,
		WriteFile: func(path string, b []byte) error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, b, 0o644)
		}}
}

// heldChecks' clauses for a closed actor, shown on this store (K-8): a
// store that renews one is caught, and this one is not reported.
func TestStressRenewalChecks(t *testing.T) {
	stress.RenewalChecks(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	})
}

// The held-call invariants, shown on this store (K-7): a store that commits
// a hold without its timer, or loses the withdrawal that settles a call, is
// caught, and this one is not reported.
func TestStressHeldCallChecks(t *testing.T) {
	stress.HeldCallChecks(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	})
}

// The sequential run with the consistency checker's checks on
// (stress.Budget.Consistency): over what the kernel writes under random
// operations, the positions are in order and the counters are what the
// steps add up to, at a fixed small budget whatever the nightly sets: its
// name does not match the nightly's -run TestStress and its process gives no
// Getenv. The nightly's own run carries the invariant through
// TestStressSequential when nightlyRunsConsistency is on.
func TestConsistencyInvariantUnderSequentialStress(t *testing.T) {
	p := osProcess()
	p.Getenv = nil
	stress.Sequential(t, "memory", func(testing.TB) stress.Harness {
		s := NewCoordinationStore()
		return stress.Harness{Store: s, Rows: s.rows}
	}, stress.Budget{Seeds: 6, First: 1, Ops: 250, Shrink: 100, Consistency: true, Process: p})
}
