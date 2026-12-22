package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func after(p int64) *int64 { return &p }

// ledgerState is the state print view/ledger serves now: what a page that
// read it holds, so a forward read sending it resends nothing for the
// state.
func ledgerState(t *testing.T, v usecase.SessionViews, c domain.Caller) string {
	t.Helper()
	whole, err := v.Ledger(context.Background(), c, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	require.NotNil(t, whole.Newer)
	require.NotEmpty(t, whole.Newer.State)
	return whole.Newer.State
}

func positions(rows []usecase.LedgerRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.Pos)
	}
	return out
}

// answered is the fixture past the scout's held refund: the customer's
// approval posted (16), consumed with the call's result in the scout's
// next step (17-18), the hold released; and the archivist resumed, its
// next turn's step (19-20) ending its park.
func (f *journalFixture) answered() {
	at := f.rows[len(f.rows)-1].At
	approve, _ := json.Marshal(domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: "c1", Kind: domain.AnswerApprove})
	items, _ := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCallResult, CallID: "c1", Name: "refund"}})
	f.rows = append(f.rows,
		domain.LedgerEntry{Pos: 16, Entry: "message", Kind: string(domain.KindClientEvent), ToAgent: "scout-1", Seq: 16, Payload: approve, At: at, ForkPoint: true},
		domain.LedgerEntry{Pos: 17, Entry: "processed", Kind: string(domain.KindClientEvent), ToAgent: "scout-1", Seq: 16, Payload: approve, At: at},
		domain.LedgerEntry{Pos: 18, Entry: domain.EntryStep, FromAgent: "scout-1", At: at, ForkPoint: true,
			Step: &domain.TurnStep{AgentID: "scout-1", Epoch: 1, Step: 2, Pos: 18, Entries: items}},
		domain.LedgerEntry{Pos: 19, Entry: "message", Kind: "wake", ToAgent: "archivist-1", Seq: 19, At: at, ForkPoint: true},
		domain.LedgerEntry{Pos: 20, Entry: domain.EntryStep, FromAgent: "archivist-1", At: at, ForkPoint: true,
			Step: &domain.TurnStep{AgentID: "archivist-1", Epoch: 2, Step: 1, Pos: 20, Final: true}},
	)
	f.agents[1].Status, f.agents[1].Epoch = domain.AgentRunning, 2
	f.agents[2].Projection = nil
	f.session.Meter = domain.Meter{domain.CounterSteps: 6}
}

func (f *journalFixture) headViews() usecase.SessionViews {
	v := f.views()
	v.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: f.rows[len(f.rows)-1].Pos}, nil
	}
	return v
}

// A forward read is the steps whose writes reach past the position, and
// no earlier row its rows leave as they were: the peer's park and front's
// done lookup are not sent again; newer is the head as read.
func TestSessionLedgerView_ReadsForwardPastAPosition(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	state := ledgerState(t, f.headViews(), ops)
	v, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(11), State: state})
	require.NoError(t, err)
	assert.Equal(t, []int64{12, 14}, positions(v.Rows))
	assert.Equal(t, []int64{3, 4}, []int64{v.Rows[0].SessionStep, v.Rows[1].SessionStep}, "numbered across the session")
	assert.Equal(t, &usecase.LedgerNewer{After: 15, State: state}, v.Newer)
	assert.Nil(t, v.Next)

	// a position inside a write reads the write whole
	v, err = f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(13 - 1), State: state})
	require.NoError(t, err)
	assert.Equal(t, []int64{12, 14}, positions(v.Rows), "the scout's write ends at 13, past 12")
}

// Rows past the position resolve earlier ones: the scout's held refund,
// open when first served, is sent again done with the step that recorded
// its result and its hold closed; the archivist's park, closed by its
// next turn, again with its marks closed; front's untouched rows are not.
func TestSessionLedgerView_AForwardReadResendsTheRowsItResolves(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	first, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	require.True(t, first.Rows[2].Calls[0].Open, "the refund is open when first served")
	require.Equal(t, &usecase.LedgerNewer{After: 15, State: ledgerState(t, f.headViews(), ops)}, first.Newer, "the newest page says where to follow from")

	f.answered()
	v, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(first.Newer.After), State: first.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, []int64{9, 12, 18, 20}, positions(v.Rows), "the resolved earlier rows, then the new ones, oldest first")
	scout := v.Rows[1]
	assert.Equal(t, []usecase.LedgerCall{{Tool: "refund", CallID: "c1", State: "done", ResultStep: 5}}, scout.Calls)
	for _, m := range scout.Marks {
		assert.False(t, m.Open, "the hold is answered: %+v", m)
	}
	arch := v.Rows[0]
	for _, m := range arch.Marks {
		assert.False(t, m.Open, "the park is over: %+v", m)
	}
	assert.Equal(t, &usecase.LedgerNewer{After: 20, State: ledgerState(t, f.headViews(), ops)}, v.Newer)
	assert.NotEqual(t, first.Newer.State, v.Newer.State, "the answer moved the state")

	whole, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1000})
	require.NoError(t, err)
	byPos := map[int64]usecase.LedgerRow{}
	for _, r := range whole.Rows {
		byPos[r.Pos] = r
	}
	for _, r := range v.Rows {
		assert.Equal(t, byPos[r.Pos], r, "row %d as a whole read serves it", r.Pos)
	}
	// the turns of the rows, whole and current: as the whole read has them
	turns := map[string]usecase.LedgerTurn{}
	for _, t := range whole.Turns {
		turns[t.Agent+" "+fmt.Sprint(t.Epoch)] = t
	}
	require.NotEmpty(t, v.Turns)
	for _, tn := range v.Turns {
		assert.Equal(t, turns[tn.Agent+" "+fmt.Sprint(tn.Epoch)], tn)
	}
}

// A running turn's summary in turns is current: the scout's turn, which
// held and was answered, is told whole with the step that ended its wait.
func TestSessionLedgerView_AForwardReadTellsARunningTurnAsItStands(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	before, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(11)})
	require.NoError(t, err)
	f.answered()
	now, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(15)})
	require.NoError(t, err)
	find := func(ts []usecase.LedgerTurn) usecase.LedgerTurn {
		for _, t := range ts {
			if t.Agent == "scout-1" {
				return t
			}
		}
		return usecase.LedgerTurn{}
	}
	was, is := find(before.Turns), find(now.Turns)
	require.NotEmpty(t, is.Agent, "the scout's turn is told")
	assert.NotEqual(t, was.ActivityTurn, is.ActivityTurn, "its summary moved with the answer")
	whole, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1000})
	require.NoError(t, err)
	assert.Equal(t, find(whole.Turns), is)
}

// Nothing new: no rows, newer the position read from (the head is not
// past it), and a read from newer returns nothing again.
func TestSessionLedgerView_AForwardReadWithNothingNew(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	state := ledgerState(t, f.headViews(), ops)
	v, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(15), State: state})
	require.NoError(t, err)
	assert.Empty(t, v.Rows)
	assert.Empty(t, v.Turns)
	assert.Equal(t, &usecase.LedgerNewer{After: 15, State: state}, v.Newer)
	v, err = f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(v.Newer.After), State: v.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, v.Rows)
	v, err = f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(40), State: state})
	require.NoError(t, err)
	assert.Equal(t, &usecase.LedgerNewer{After: 40, State: state}, v.Newer, "never back past the request's position")
}

// Reads chained from 0 by newer with a small limit, each applied (a new
// row appended, a resent one replacing its position), reassemble exactly
// the rows of one whole read; more says when to read on.
func TestSessionLedgerView_ForwardReadsChainedReassembleTheWholeRead(t *testing.T) {
	for _, limit := range []int{1, 2, 3} {
		f := newJournalFixture()
		f.answered()
		ops := domain.SessionCaller(employee, f.session)
		views := f.headViews()
		whole, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1000})
		require.NoError(t, err)
		got := map[int64]usecase.LedgerRow{}
		cur := int64(0)
		for i := 0; i < 20; i++ {
			v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(cur), Limit: limit})
			require.NoError(t, err)
			fresh := 0
			for _, r := range v.Rows {
				if r.Pos > cur {
					fresh++
				}
				got[r.Pos] = r
			}
			assert.LessOrEqual(t, fresh, limit, "at most limit new steps a read")
			require.NotNil(t, v.Newer)
			cur = v.Newer.After
			if !v.Newer.More {
				break
			}
		}
		assert.EqualValues(t, 20, cur, "read to the head")
		var rows []usecase.LedgerRow
		for _, r := range got {
			rows = append(rows, r)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Pos < rows[j].Pos })
		assert.Equal(t, whole.Rows, rows, "limit %d", limit)
	}
}

// The cursors are one or the other; a position is never negative.
func TestSessionLedgerView_AForwardReadsCursor(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	_, err := f.views().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(3), BeforeStep: 2})
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "after", de.Details[0].Field)
	_, err = f.views().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(-1)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.views().Ledger(context.Background(), domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session), usecase.LedgerViewQuery{After: after(3)})
	assert.True(t, domain.HasCode(err, "auth"), "a ledger reader's, as the page is: %v", err)
}

// An older page says where its rows end, so a reader can read on from it.
func TestSessionLedgerView_AnOlderPageSaysWhereItEnds(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{BeforeStep: 3, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, &usecase.LedgerNewer{After: 11, State: ledgerState(t, f.headViews(), ops), More: true}, v.Newer, "the end of its last write, and steps past it")
	on, err := f.headViews().Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(v.Newer.After), State: v.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, []int64{12, 14}, positions(on.Rows))
}
