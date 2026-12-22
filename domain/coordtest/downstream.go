package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The refusals the runtime relies on a store to give, so that a branch of
// its own that only repeats them can be left out without a change (the
// mutation triage of 2026-11-15 reads them as the reason a mutant of the
// dispatcher or of the actor's unfinished turn changes nothing): an actor id
// that names nothing, the empty one among them, is refused as
// not_found.agent by a read and by a claim, and the claim changes nothing; a
// refused claim hands nothing back; a
// backward read from an index of zero or less starts at the head.
var emptyIDScenarios = map[string]func(*testing.T, ClaimsStore){
	"AClaimOfAnEmptyActorIDIsRefusedAsUnknown": testAClaimOfAnEmptyActorIDIsRefusedAsUnknown,
	"ARefusedClaimHandsNothingBack":            testARefusedClaimHandsNothingBack,
}

var negativeIndexScenarios = map[string]func(*testing.T, LedgerStore){
	"LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage": testLedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage,
	"ActorLedgerFromAndBackOfANonPositiveIndex":                testActorLedgerFromAndBackOfANonPositiveIndex,
}

func testAClaimOfAnEmptyActorIDIsRefusedAsUnknown(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)

	_, err := s.GetAgent(ctx, "")
	assert.True(t, domain.HasCode(err, "not_found.agent"), "an empty id is no actor: %v", err)

	c, ok, err := s.ClaimAgent(ctx, "", nodeA, ttl, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"), "a claim of an empty id is refused as unknown: %v", err)
	assert.False(t, ok)
	assert.Empty(t, c.Agent.ID)

	// nothing was claimed: a real actor is still free for another node
	won, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, T0())
	require.NoError(t, err)
	assert.True(t, ok)
	assert.EqualValues(t, 1, won.Agent.Epoch)
}

// testARefusedClaimHandsNothingBack: a claim that fails (here under a done
// context, the refusal every store gives) returns the zero claim and no
// win, and ClaimDue no claims, whatever is due. The dispatcher goes on after
// a failed claim as after a lost one, and after a failed ClaimDue as after
// an empty one, and relies on it.
func testARefusedClaimHandsNothingBack(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	dead, cancel := context.WithCancel(ctx)
	cancel()
	c, ok, err := s.ClaimAgent(dead, one.ID, nodeA, ttl, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.False(t, ok, "no win on a refused claim")
	assert.Empty(t, c.Agent.ID)
	assert.Empty(t, c.Due)
	claims, err := s.ClaimDue(dead, nodeA, ttl, 10, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.Empty(t, claims)

	dueNow, err := s.PeekDue(dead, one.ID, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.Empty(t, dueNow, "a refused read hands no rows back")

	// what was due is still claimable by a live call
	won, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NotEmpty(t, won.Due)
}

// testActorLedgerFromAndBackOfANonPositiveIndex: From an index of zero or
// less starts at 1 and Back from one starts at the head, whatever the
// number (LedgerReader's contract).
func testActorLedgerFromAndBackOfANonPositiveIndex(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	for i := 1; i <= 3; i++ {
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: i, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: i == 3}}, T0()))
	}
	h := head(t, s, s1ID, one.ID)
	require.Greater(t, h, int64(3))
	for _, page := range []int{1, 3, 200} {
		r := domain.NewLedgerReaderPaged(s, s1ID, one.ID, page)
		for _, k := range []int64{-1, -7, -1 << 40} {
			back, err := domain.ReadAll(ctx, r.Back(ctx, k))
			require.NoError(t, err)
			require.Len(t, back, int(h), "Back(%d), page %d", k, page)
			assert.Equal(t, h, back[0].Index, "Back(%d), page %d: from the head", k, page)
			assert.EqualValues(t, 1, back[len(back)-1].Index)
			fwd, err := domain.ReadAll(ctx, r.From(ctx, k))
			require.NoError(t, err)
			require.Len(t, fwd, int(h), "From(%d), page %d", k, page)
			assert.EqualValues(t, 1, fwd[0].Index, "From(%d), page %d: from the first", k, page)
		}
	}
}

// testLedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage: every row of
// a session's ledger has a position of its own, strictly increasing in the
// order read, and the row that consumes a message is after the message's
// own (so at position 2 or later). A fork copies by position and relies on it
// (domain.PlanFork: its sorts, its comparisons of a consumption with a
// position, its re-keying of a position by its row).
func testLedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	_ = kid
	for i := 0; i < 3; i++ {
		_, _, err := s.InsertMessage(ctx, userMsg(f, one, "again", T0()), T0())
		require.NoError(t, err)
	}
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{}`)})}}}, T0()))

	rows, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(rows), 8)
	messagePos := map[int64]int64{}
	consumed := 0
	for i, r := range rows {
		assert.Positive(t, r.Pos)
		if i > 0 {
			assert.Greater(t, r.Pos, rows[i-1].Pos, "row %d (%s) follows row %d", i, r.Entry, i-1)
		}
		switch r.Entry {
		case "message":
			messagePos[r.Seq] = r.Pos
		case "processed":
			consumed++
			at, ok := messagePos[r.Seq]
			require.True(t, ok, "a message row precedes the row that consumed it")
			assert.Greater(t, r.Pos, at)
			assert.GreaterOrEqual(t, r.Pos, int64(2))
		}
	}
	assert.NotZero(t, consumed)
}
