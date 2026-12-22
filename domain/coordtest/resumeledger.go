package coordtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// resumeLedgerScenarios are the Claims scenarios of what a claim's Resume
// is (docs/tasks.md K-60): the turn domain.UnfinishedTurn reads from the
// actor's own ledger at the claim's epoch, step for step, so a behavior
// the runtime hands the claim's Resume (domain.Activation.Resume) is told
// what it would have read. Each case claims by every road a claim comes by
// and compares the two read from the same store after the claim.
var resumeLedgerScenarios = map[string]func(*testing.T, ClaimsStore){
	"AFirstClaimResumesNothingAsTheLedgerSays":           testResumeLedgerFirst,
	"AReclaimAfterACutTurnResumesAsTheLedgerSays":        testResumeLedgerCut,
	"ATurnThatCrashedTwiceResumesAsTheLedgerSays":        testResumeLedgerTwice,
	"ACrashMarkerResumesAsTheLedgerSays":                 testResumeLedgerMarker,
	"AClaimAfterTheBackoffResumesAsTheLedgerSays":        testResumeLedgerBackoff,
	"AnUnparkOfAParkedOpenTurnResumesAsTheLedgerSays":    testResumeLedgerUnpark,
	"AFinishedTurnResumesNothingAsTheLedgerSays":         testResumeLedgerFinal,
	"AClaimDueResumesAsTheLedgerSaysOfEveryClaimInBatch": testResumeLedgerClaimDue,
}

// sameResume asserts the claim's Resume is the turn the actor's ledger
// gives at the claim's epoch: the same steps (agent, epoch, step number,
// position, entries, consumed seqs, meter, final, notes), oldest first, and
// nil on both sides or on neither. An empty list and a nil one are the same
// answer ("no consumed seqs").
func sameResume(t *testing.T, s ClaimsStore, c domain.Claim, why string) {
	t.Helper()
	ctx := context.Background()
	reader := domain.NewLedgerReader(s, c.Agent.SessionID, c.Agent.ID)
	want, err := domain.UnfinishedTurn(ctx, reader, c.Agent.ID, c.Agent.Epoch)
	require.NoError(t, err, why)
	if len(want) == 0 {
		assert.Empty(t, c.Resume, "%s: the ledger has no unfinished turn", why)
		return
	}
	require.Len(t, c.Resume, len(want), "%s: as many steps as the ledger gives", why)
	for i, w := range want {
		g := c.Resume[i]
		at := func(what string) string { return why + ": step " + what }
		assert.Equal(t, w.AgentID, g.AgentID, at("agent"))
		assert.Equal(t, w.Epoch, g.Epoch, at("epoch"))
		assert.Equal(t, w.Step, g.Step, at("number"))
		assert.Equal(t, w.Pos, g.Pos, at("position"))
		assert.Equal(t, w.Final, g.Final, at("final"))
		assert.Equal(t, orNoSeqs(w.Processed), orNoSeqs(g.Processed), at("consumed seqs"))
		assert.JSONEq(t, jsonOrNull(w.Entries), jsonOrNull(g.Entries), at("recorded results"))
		assert.Equal(t, w.Meter, g.Meter, at("meter"))
		assert.Equal(t, w.Notes, g.Notes, at("notes"))
		assert.True(t, w.CommittedAt.Equal(g.CommittedAt), "%s: committed at %s, not %s", at("time"), w.CommittedAt, g.CommittedAt)
	}
}

func orNoSeqs(s []int64) []int64 {
	if len(s) == 0 {
		return nil
	}
	return s
}

func jsonOrNull(r json.RawMessage) string {
	if len(r) == 0 {
		return "null"
	}
	return string(r)
}

func testResumeLedgerFirst(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	sameResume(t, s, c, "the boot claim")
}

func testResumeLedgerCut(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	sameResume(t, s, c, "the claim of a new turn")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"call":"one","n":1}]`), Consumed: []int64{seq}, Meter: domain.Meter{"units": 2}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	r, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, r.Resume, 1, "the cut turn")
	assert.Equal(t, []int64{seq}, r.Resume[0].Processed)
	sameResume(t, s, r, "the re-claim of a turn cut after one step")
}

func testResumeLedgerTwice(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	now := T0()
	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"call":"one"}]`), Consumed: []int64{seq}}}, now))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[{"call":"two"}]`)}}, now))

	now = now.Add(ttl)
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	sameResume(t, s, cB, "the first resume")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"call":"three"}]`)}}, now))

	now = now.Add(ttl)
	cC, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, cC.Resume, 3, "both epochs' steps")
	sameResume(t, s, cC, "the second resume, across two epochs")

	// a node that commits nothing: the third claim resumes the same three
	now = now.Add(ttl)
	cD, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, cD.Resume, 3)
	sameResume(t, s, cD, "a resume after a claim that committed nothing")
}

func testResumeLedgerMarker(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"call":"one"}]`), Consumed: []int64{seq}}}, T0()))
	// the marker the ending node writes: a step recording nothing, and the
	// turn_crashed event beside it
	crashed := raw(`{"epoch":` + itoa(c.Agent.Epoch) + `,"step":2,"reason":"crash","error":"boom","recorded":"crash"}`)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventTurnCrashed, Payload: crashed})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	r, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, r.Resume)
	sameResume(t, s, r, "the claim after a crash marker")

	// the resumed turn crashes with a marker of its own, and is resumed again
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: r.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventTurnCrashed, Payload: crashed})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, r.Agent.Epoch))
	r2, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(backoffFirst))
	require.NoError(t, err)
	require.True(t, ok)
	sameResume(t, s, r2, "the claim after two markers")
}

func testResumeLedgerBackoff(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	_, one := twiceCut(t, s)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(backoffFirst))
	require.NoError(t, err)
	require.True(t, ok, "taken at the not-before")
	require.Len(t, c.Resume, 2)
	sameResume(t, s, c, "the claim of an open turn at its backoff")
}

func testResumeLedgerUnpark(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0(), stopAt(1))
	seq, _, err := s.InsertMessage(ctx, userMsg(f, child, "work", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"call":"unit"}]`), Consumed: []int64{seq}, Meter: domain.Meter{"units": 1}}}, T0()))
	require.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status, "the crossing commit holds the actor")

	later := T0().Add(3 * ttl)
	require.NoError(t, s.SetCaps(ctx, s1ID, child.ID, []domain.Cap{stopAt(100)}))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"cap","reason":"cap_reached"}`), DeliverAt: later, CreatedAt: later}, later)
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, later)
	require.NoError(t, err)
	got := claimsOf(claims, child.ID)
	require.Len(t, got, 1, "a due unpark claims it")
	require.Len(t, got[0].Resume, 1)
	sameResume(t, s, got[0], "the unpark of a parked actor's open turn")
}

func testResumeLedgerFinal(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"call":"one"}]`), Consumed: []int64{seq}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	next := T0().Add(time.Second)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "again", next), next)
	require.NoError(t, err)
	n, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, next)
	require.NoError(t, err)
	require.True(t, ok)
	sameResume(t, s, n, "the claim after a final step")
}

// ClaimDue hands several claims at once: each one's Resume is its own
// actor's turn.
func testResumeLedgerClaimDue(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	cutTurn(t, s, one.ID, nodeA, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, two, "hello", T0()), T0())
	require.NoError(t, err)
	now := T0().Add(ttl)
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, now)
	require.NoError(t, err)
	require.Len(t, claims, 2)
	for _, c := range claims {
		sameResume(t, s, c, "ClaimDue's claim of "+c.Agent.ID)
	}
	assert.Len(t, claimsOf(claims, one.ID)[0].Resume, 1)
	assert.Empty(t, claimsOf(claims, two.ID)[0].Resume)
}
