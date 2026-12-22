package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// S10: a turn's first step says what woke it: a message (and who sent
// it), an answer to a held call (its call and tool), a timer, the boot, a
// stop; a later step of the turn says nothing. A hold whose request names
// an actor of the session as its correlation (a ws_ call's workspace) says
// who serves it.
func TestALedgerRowSaysWhatWokeItsTurn(t *testing.T) {
	f := newJournalFixture()
	// the scout's held call is served by the archivist (its correlation)
	f.rows[11].Step.Notes = []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: json.RawMessage(`{"call_id":"c1","tool":"refund","reason":"external","correlation":"archivist-1"}`)}}
	// front's second turn is woken by the answer to its call k1
	f.rows = append(f.rows[:13], append([]domain.LedgerEntry{
		{Pos: 16, Entry: "processed", Kind: string(domain.KindClientEvent), ToAgent: "front-1", Seq: 16, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"k1","kind":"result","result":{}}`), At: f.rows[13].At},
	}, f.rows[13:]...)...)
	// the answer is consumed before front's step: the step and its reply follow it
	f.rows[14].Pos, f.rows[14].Step.Pos, f.rows[15].Pos = 17, 17, 18
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 18}, nil
	}
	v, err := views.Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	require.Len(t, v.Rows, 4)
	assert.Equal(t, &usecase.LedgerWoke{Kind: "message"}, v.Rows[0].Woke, "the customer's message, from outside")
	assert.Equal(t, &usecase.LedgerWoke{Kind: "message", FromAgent: "front-1"}, v.Rows[1].Woke, "the peer's message")
	assert.Nil(t, v.Rows[2].Woke, "the scout's step consumed nothing")
	assert.Equal(t, &usecase.LedgerWoke{Kind: "answer", CallID: "k1", Tool: "lookup"}, v.Rows[3].Woke)

	require.Len(t, v.Rows[2].Marks, 1)
	assert.Equal(t, "archivist-1", v.Rows[2].Marks[0].ServedBy)
}

// The other causes: the boot, a stop, a timer (a wake, or a held call's
// timeout with its call); a step past a turn's first says none.
func TestALedgerRowsWokeKinds(t *testing.T) {
	for kind, want := range map[string]usecase.LedgerWoke{
		string(domain.KindBoot):      {Kind: "boot"},
		string(domain.KindTerminate): {Kind: "stop"},
		string(domain.KindWake):      {Kind: "timer"},
	} {
		f := newJournalFixture()
		f.rows[3].Kind = kind
		v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
		require.NoError(t, err)
		assert.Equal(t, &want, v.Rows[0].Woke, kind)
	}
	f := newJournalFixture()
	f.rows[3].Kind, f.rows[3].Payload = string(domain.KindWake), json.RawMessage(`{"kind":"`+domain.WakeCallTimeout+`","call_id":"k1"}`)
	v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, &usecase.LedgerWoke{Kind: "timer", CallID: "k1"}, v.Rows[0].Woke)

	f = newJournalFixture()
	f.rows[4].Step.Step = 2
	v, err = f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	assert.Nil(t, v.Rows[0].Woke, "not the turn's first step")
}
