package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Message.IfLedgerHead (docs/held-calls.md H5): an insert-time precondition
// of Inbox.InsertMessage, checked in the insert's own transaction after the
// id probe, refused conflict.actor_moved when the target's LedgerHead is
// another value, never stored and never read back. A commit of the actor
// moves the head; an insert, a claim and a release do not.
var ifLedgerHeadScenarios = map[string]func(*testing.T, InboxStore){
	"IfLedgerHeadNilInsertsAsToday":           testIfLedgerHeadNil,
	"IfLedgerHeadEqualInserts":                testIfLedgerHeadEqual,
	"IfLedgerHeadUnequalIsRefused":            testIfLedgerHeadUnequal,
	"IfLedgerHeadAfterTheIDProbe":             testIfLedgerHeadAfterTheIDProbe,
	"IfLedgerHeadIsNeverStored":               testIfLedgerHeadNeverStored,
	"IfLedgerHeadOnlyCommitsMoveTheHead":      testIfLedgerHeadOnlyCommitsMove,
	"IfLedgerHeadTwoInsertsOnOneHeadBothLand": testIfLedgerHeadTwoBothLand,
}

func ledgerHeadOf(t *testing.T, s InboxStore, id string) int64 {
	t.Helper()
	a, err := s.GetAgent(context.Background(), id)
	require.NoError(t, err)
	return a.LedgerHead
}

func ifHead(m domain.Message, h int64) domain.Message {
	m.IfLedgerHead = &h
	return m
}

func testIfLedgerHeadNil(t *testing.T, s InboxStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, stored, err := s.InsertMessage(context.Background(), userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	assert.True(t, stored)
}

func testIfLedgerHeadEqual(t *testing.T, s InboxStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	h := ledgerHeadOf(t, s, one.ID)
	require.NotZero(t, h)
	seq, stored, err := s.InsertMessage(context.Background(), ifHead(userMsg(f, one, "hi", T0()), h), T0())
	require.NoError(t, err)
	assert.True(t, stored)
	assert.NotZero(t, seq)
}

func testIfLedgerHeadUnequal(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	h := ledgerHeadOf(t, s, one.ID)
	require.NoError(t, commitSends(t, s, one, T0(), domain.Step{}))
	require.Greater(t, ledgerHeadOf(t, s, one.ID), h, "a commit moves the head")

	m := ifHead(userMsg(f, one, "late", T0()), h)
	_, stored, err := s.InsertMessage(ctx, m, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeActorMoved), "got %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.False(t, stored)
	_, found, err := s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	assert.False(t, found, "a refused insert stores nothing")
	assert.Zero(t, pendingOf(t, s, one.ID), "and notifies nothing to take")
	// the head given is wrong the other way too
	_, _, err = s.InsertMessage(ctx, ifHead(userMsg(f, one, "ahead", T0()), ledgerHeadOf(t, s, one.ID)+5), T0())
	assert.True(t, domain.HasCode(err, domain.CodeActorMoved))
}

// The id probe comes first (K-63): the answer posted again after the head
// moved is the stored one, not actor_moved.
func testIfLedgerHeadAfterTheIDProbe(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	h := ledgerHeadOf(t, s, one.ID)
	m := ifHead(userMsg(f, one, "answer", T0()), h)
	seq, stored, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	require.True(t, stored)
	require.NoError(t, commitSends(t, s, one, T0(), domain.Step{}))
	require.Greater(t, ledgerHeadOf(t, s, one.ID), h)

	again, stored, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err, "a repeat of a held id is answered before the precondition")
	assert.False(t, stored)
	assert.Equal(t, seq, again)
}

func testIfLedgerHeadNeverStored(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := ifHead(userMsg(f, one, "hi", T0()), ledgerHeadOf(t, s, one.ID))
	_, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	got, ok, err := s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Nil(t, got.IfLedgerHead, "read back by id")
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Nil(t, due[0].IfLedgerHead, "read from the inbox")
}

// Which head: only the actor's commits move it (a received row lands at
// consume), never an insert, a claim or a release.
func testIfLedgerHeadOnlyCommitsMove(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	h := ledgerHeadOf(t, s, one.ID)
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "a", T0()), T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "b", T0()), T0())
	require.NoError(t, err)
	assert.Equal(t, h, ledgerHeadOf(t, s, one.ID), "an insert does not move it")
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, h, ledgerHeadOf(t, s, one.ID), "a claim does not")
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Equal(t, h, ledgerHeadOf(t, s, one.ID), "a release does not")
}

// Two answers to different calls of one actor, both judged on one head,
// both land: an insert never moves it.
func testIfLedgerHeadTwoBothLand(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	h := ledgerHeadOf(t, s, one.ID)
	_, st1, err := s.InsertMessage(ctx, ifHead(userMsg(f, one, "first", T0()), h), T0())
	require.NoError(t, err)
	_, st2, err := s.InsertMessage(ctx, ifHead(userMsg(f, one, "second", T0()), h), T0())
	require.NoError(t, err)
	assert.True(t, st1 && st2)
}
