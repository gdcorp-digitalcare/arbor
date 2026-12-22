package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A keyed post's repeat is answered from the message the key stored,
// before any refusal a first post would meet (K-63 rows 2 and 3): the
// client whose reply was lost is told its post landed, whatever became of
// the session or the actor since. The repeat writes nothing: no refusal
// record, no unpark, no event. A different body under the key is the key's
// refusal, and a new key is judged as a first post is.

// ledgerRows is how many rows the session's ledger holds.
func ledgerRows(t *testing.T, e *env, sid string) int {
	t.Helper()
	rows, err := e.coord.LedgerSince(context.Background(), sid, 0, 0)
	require.NoError(t, err)
	return len(rows)
}

func TestPostMessage_AKeyedRepeatAfterTheSessionClosedIsAnswered(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	first, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	require.False(t, first.Repeated)
	_, err = call0(as(customer), e.terminate.Coord, sid, e.terminate.Do)
	require.NoError(t, err)
	rows := ledgerRows(t, e, sid)

	again, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err, "the repeat is the first post's answer, not a refusal of the closed session")
	assert.True(t, again.Repeated)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)

	_, err = postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"bye"}`)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err), "another body under the key")
	_, err = postKeyed(t, e, customer, sid, "", one, "k-new", `{"text":"hi"}`)
	assert.Equal(t, domain.CodeSessionClosing, domain.CodeOf(err), "a new key is refused as a first post is")
	assert.Equal(t, rows, ledgerRows(t, e, sid), "nothing written by the repeat or the refusals")
}

func TestPostMessage_AKeyedRepeatAfterTheBudgetWasSpentIsAnswered(t *testing.T) {
	e := newEnv(t)
	sid, one := e.budgetSession(t, domain.BudgetConfig{SessionMicros: 1000, OnExhausted: domain.OnExhaustedRefuse})
	first, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	e.spend(t, one, 1000)
	rows := ledgerRows(t, e, sid)

	again, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	assert.Equal(t, rows, ledgerRows(t, e, sid), "the repeat wrote nothing")

	_, err = postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"bye"}`)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	_, err = postKeyed(t, e, customer, sid, "", one, "k-new", `{"text":"hi"}`)
	assert.Equal(t, domain.CodeBudgetExhausted, domain.CodeOf(err), "a new key is refused")
}

func TestPostMessage_AKeyedRepeatAfterTheInboxControlRefusedItsRoleIsAnswered(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	first, err := postKeyed(t, e.env, customer, sid, "", front, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	e.refuse(t, front, &domain.InboxState{Refuse: []string{"customer"}, Reason: "resolved", Message: "This conversation is closed.", At: T0, By: domain.InboxBySelf})
	rows := ledgerRows(t, e.env, sid)

	again, err := postKeyed(t, e.env, customer, sid, "", front, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	assert.Equal(t, rows, ledgerRows(t, e.env, sid), "no refusal event")
	for _, m := range e.dueFor(t, front) {
		assert.NotEqual(t, domain.KindInboxRefused, m.Kind, "no refusal record")
	}

	_, err = postKeyed(t, e.env, customer, sid, "", front, "k-1", `{"text":"bye"}`)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	_, err = postKeyed(t, e.env, customer, sid, "", front, "k-new", `{"text":"hi"}`)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err), "a new key is refused")
}

func TestPostMessage_AKeyedRepeatToAParkedActorIsAnswered(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	first, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	e.park(t, one)
	rows := ledgerRows(t, e, sid)

	again, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	assert.Equal(t, rows, ledgerRows(t, e, sid), "the repeat wrote nothing")

	_, err = postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"bye"}`)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	_, err = postKeyed(t, e, customer, sid, "", one, "k-new", `{"text":"hi"}`)
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err), "a new key is refused")
}

// A resumably parked actor comes back at the next message: a first post
// under a new key unparks it, a repeat does not (it is no new message).
func TestPostMessage_AKeyedRepeatToAResumablyParkedActorDoesNotUnparkIt(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	first, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	park := domain.Park{Reason: "model_unavailable", Error: "chat: quota (HTTP 429)", Step: 2, RetryAttempt: 6, RetryExhausted: true}
	require.True(t, park.Resumable())
	e.parkFor(t, one, park)
	rows := ledgerRows(t, e, sid)
	dueBefore := len(e.dueFor(t, one))

	again, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	a, err := e.coord.GetAgent(context.Background(), one)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentParked, a.Status, "the repeat unparked nothing")
	assert.Equal(t, rows, ledgerRows(t, e, sid), "the repeat wrote nothing")
	assert.Len(t, e.dueFor(t, one), dueBefore, "no unpark message")

	_, err = postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"bye"}`)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	assert.Equal(t, rows, ledgerRows(t, e, sid), "nor did the refused body")

	_, err = postKeyed(t, e, customer, sid, "", one, "k-new", `{"text":"hi"}`)
	require.NoError(t, err, "a new key is a first post: it brings the actor back")
	assert.Greater(t, ledgerRows(t, e, sid), rows)
}

// An archived session's rows have left the kernel's tables: the lookup
// finds nothing, and the archived refusal stands (ruling 7).
func TestPostMessage_AKeyedRepeatToAnArchivedSessionIsStillRefusedAsArchived(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	_, err := postKeyed(t, e.env, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	for _, r := range created.Roots {
		_, err := e.coord.KillSubtree(ctx, r, e.clock.Now())
		require.NoError(t, err)
	}
	_, err = e.archive.Do(ctx, operatorOn(t, e.coord, sid), sid)
	require.NoError(t, err)
	s, err := e.coord.GetSession(ctx, sid)
	require.NoError(t, err)
	require.Equal(t, domain.SessionArchived, s.Status)

	for _, key := range []string{"k-1", "k-new"} {
		_, err = postKeyed(t, e.env, customer, sid, "", one, key, `{"text":"hi"}`)
		assert.Equal(t, domain.CodeSessionArchived, domain.CodeOf(err), "key %s: %v", key, err)
	}
}

// A keyed message's id is its sender's (KeyedMessageID: the caller of
// record, the target and the key), so another caller reusing the key never
// reaches it: not answered as that caller's success, and not told it exists
// (no conflict.idempotency_key, which would say so). While the session runs
// the other caller's post is a first post of its own; once it closed, the
// other caller is refused as any first post is, whatever its body.
func TestPostMessage_AnotherCallersKeyNeverReachesTheFirstCallersMessage(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]

	mine, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	theirs, err := postKeyed(t, e, service, sid, "", one, "k-1", `{"text":"another body"}`)
	require.NoError(t, err, "another caller's body under the same key is no conflict: the key is not theirs")
	assert.False(t, theirs.Repeated)
	assert.NotEqual(t, mine.MessageID, theirs.MessageID)

	_, err = postKeyed(t, e, customer, sid, "", one, "k-2", `{"text":"only mine"}`)
	require.NoError(t, err)
	_, err = call0(as(customer), e.terminate.Coord, sid, e.terminate.Do)
	require.NoError(t, err)
	rows := ledgerRows(t, e, sid)
	for _, body := range []string{`{"text":"only mine"}`, `{"text":"a guess"}`} {
		_, err := postKeyed(t, e, service, sid, "", one, "k-2", body)
		assert.Equal(t, domain.CodeSessionClosing, domain.CodeOf(err), "%s: refused as a first post on a closed session, never the other caller's repeat nor its key's conflict", body)
	}
	mineAgain, err := postKeyed(t, e, customer, sid, "", one, "k-2", `{"text":"only mine"}`)
	require.NoError(t, err)
	assert.True(t, mineAgain.Repeated, "the sender's own repeat is still answered")
	assert.Equal(t, rows, ledgerRows(t, e, sid), "nothing written")
}
