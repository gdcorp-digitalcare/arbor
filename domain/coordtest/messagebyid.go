package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Inbox.MessageByID (K-63): the message of a session stored under an id,
// whether a turn consumed it or not; the keyed post's repeat is answered
// from it before any refusal.
var messageByIDScenarios = map[string]func(*testing.T, InboxStore){
	"MessageByIDTwoRowsUnderOneIDIsTheFirst": testMessageByIDTwoRowsUnderOneIDIsTheFirst,
	"AMessageWithNoIDIsRefused":              testAMessageWithNoIDIsRefused,
	"MessageByIDFound":                       testMessageByIDFound,
	"MessageByIDNotFound":                    testMessageByIDNotFound,
	"MessageByIDAfterConsumed":               testMessageByIDAfterConsumed,
	"MessageByIDOtherSession":                testMessageByIDOtherSession,
	"MessageByIDInAFork":                     testMessageByIDInAFork,
	"MessageByIDRefusesADoneCtx":             testMessageByIDDoneContext,
	"MessageByIDKeepsItsFields":              testMessageByIDFields,
}

// testAMessageWithNoIDIsRefused: the id is the idempotence key, so an
// insert with none is req.invalid (field id) on every store and writes
// nothing (731b: memory stored two rows, SQLite and Postgres one).
func testAMessageWithNoIDIsRefused(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	before, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		m := userMsg(f, one, "no id", T0())
		m.ID = ""
		seq, stored, err := s.InsertMessage(ctx, m, T0())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		de := domain.As(err)
		require.NotNil(t, de)
		require.NotEmpty(t, de.Details)
		assert.Equal(t, "id", de.Details[0].Field)
		assert.Zero(t, seq)
		assert.False(t, stored)
	}
	after, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Len(t, after, len(before), "nothing was written")
	_, found, err := s.MessageByID(ctx, s1ID, "")
	require.NoError(t, err)
	assert.False(t, found)
}

func testMessageByIDFound(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := userMsg(f, one, "hi", T0())
	seq, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)

	got, ok, err := s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, m.ID, got.ID)
	assert.Equal(t, seq, got.Seq)
	assert.Equal(t, s1ID, got.SessionID)
	assert.Equal(t, one.ID, got.ToAgent)
	assert.Equal(t, domain.KindUserMsg, got.Kind)
	assert.JSONEq(t, `{"text":"hi"}`, string(got.Payload))
	assert.Nil(t, got.ProcessedAt, "a message no turn consumed")
}

func testMessageByIDNotFound(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	_, ok, err := s.MessageByID(ctx, s1ID, id("nobody"))
	require.NoError(t, err, "no message is an answer, not an error")
	assert.False(t, ok)
	_, ok, err = s.MessageByID(ctx, "no-such-session", id("msg"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func testMessageByIDAfterConsumed(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := userMsg(f, one, "hi", T0())
	seq, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, due, "a turn consumed it")

	got, ok, err := s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok, "a consumed message is still the one stored under its id")
	assert.Equal(t, seq, got.Seq)
	assert.JSONEq(t, `{"text":"hi"}`, string(got.Payload))
	assert.NotNil(t, got.ProcessedAt)
}

func testMessageByIDOtherSession(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	g := createForest(t, s, s2ID)
	other := bootAgent(t, s, g.one, T0())
	m := userMsg(f, one, "mine", T0())
	_, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)

	_, ok, err := s.MessageByID(ctx, s2ID, m.ID)
	require.NoError(t, err)
	assert.False(t, ok, "another session's id is not found")

	same := userMsg(g, other, "theirs", T0())
	same.ID = m.ID
	_, _, err = s.InsertMessage(ctx, same, T0())
	require.NoError(t, err)
	got, ok, err := s.MessageByID(ctx, s2ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.JSONEq(t, `{"text":"theirs"}`, string(got.Payload), "the same id in another session is another message")
	got, ok, err = s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.JSONEq(t, `{"text":"mine"}`, string(got.Payload))
}

// testMessageByIDInAFork: a fork copies the origin's messages up to its
// point under the same ids (a delivery's id aside), each the fork's own,
// its session the fork's. The fork's id finds its copy, the origin's finds
// the origin's, and neither finds the other's row.
func testMessageByIDInAFork(t *testing.T, s InboxStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	// a message that arrives after the fixture's first turn, pending at the
	// fork point, then the fork at the end of its write
	m := userMsg(fx.f, fx.f.one, "later", T0().Add(2*time.Minute))
	hi := m.ID
	_, _, err := s.InsertMessage(ctx, m, T0().Add(2*time.Minute))
	require.NoError(t, err)
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	last := ledger[len(ledger)-1]
	require.True(t, last.ForkPoint, "the end of the insert's write is a fork point")
	orig, ok, err := s.MessageByID(ctx, s1ID, hi)
	require.NoError(t, err)
	require.True(t, ok)

	cmd, ids := fx.forkCmd(last.Pos)
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)

	got, ok, err := s.MessageByID(ctx, cmd.NewID, hi)
	require.NoError(t, err)
	require.True(t, ok, "the copy is found under the fork's session id")
	assert.Equal(t, cmd.NewID, got.SessionID)
	assert.Equal(t, ids[fx.f.one.ID], got.ToAgent)
	assert.Equal(t, orig.Kind, got.Kind)
	assert.JSONEq(t, string(orig.Payload), string(got.Payload))

	again, ok, err := s.MessageByID(ctx, s1ID, hi)
	require.NoError(t, err)
	require.True(t, ok, "the origin's own is found under the origin's id")
	assert.Equal(t, s1ID, again.SessionID)
	assert.Equal(t, orig.Seq, again.Seq, "the fork changed nothing of the origin's")

	_, ok, err = s.MessageByID(ctx, cmd.NewID, id("never"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func testMessageByIDFields(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := userMsg(f, one, "hi", T0())
	m.Speaker = &domain.Speaker{Participant: "p1", Role: "user"}
	_, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	got, ok, err := s.MessageByID(ctx, s1ID, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, got.Speaker)
	assert.Equal(t, *m.Speaker, *got.Speaker)
	assert.Equal(t, "00-abc-def-01", got.TraceContext)
}

// testMessageByIDDoneContext: a done context is unavailable and retryable,
// as every kernel read's (the store down is RunDown's, downCalls).
func testMessageByIDDoneContext(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := userMsg(f, one, "hi", T0())
	_, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, ok, err := s.MessageByID(dead, s1ID, m.ID)
	assert.False(t, ok)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}

// testMessageByIDTwoRowsUnderOneIDIsTheFirst: a post made again under an id
// the session holds stores nothing new (InsertMessage answers the stored
// row's seq on every store), so MessageByID answers the first: its seq, its
// payload. Were two rows ever stored under one id, every store would answer
// the lowest seq (domain.Inbox), and this read is the same either way.
func testMessageByIDTwoRowsUnderOneIDIsTheFirst(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	first := userMsg(f, one, "first", T0())
	seq1, _, err := s.InsertMessage(ctx, first, T0())
	require.NoError(t, err)
	again := userMsg(f, one, "second", T0())
	again.ID = first.ID
	seq2, _, err := s.InsertMessage(ctx, again, T0())
	require.NoError(t, err)
	assert.Equal(t, seq1, seq2, "a repeat under the id answers the stored row")

	got, ok, err := s.MessageByID(ctx, s1ID, first.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, seq1, got.Seq, "the one stored first")
	assert.JSONEq(t, `{"text":"first"}`, string(got.Payload), "the repeat's payload was never stored")
}
