package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// heldFiring is FireSchedule's Events with between run before the firing's
// row is appended: the window FireSchedule leaves between its post and its
// record (schedules.go: Post.reach, then AppendEvents in a write of its own).
type heldFiring struct {
	inner interface {
		AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error
	}
	between func(sessionID string, events []domain.LedgerEvent)
}

func (h heldFiring) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	h.between(sessionID, events)
	return h.inner.AppendEvents(ctx, sessionID, events, now)
}

// The order forced: a schedule fires, the root's turn consumes the posted
// message and commits before the firing's row is appended, and the views
// are read through the books in the window and after it. The firing's row
// lands after the step that read its message, and the books' fold names
// the schedule at that row: each read is the reference's (a node with no
// books), and no walk starts again from the first row
// (docs/2026-11-13-design-activity-assembler.md §9, step 4's late firing).
func TestAFiringAfterItsTurnIsFoldedNotRebuilt(t *testing.T) {
	e := newScheduledEnv(t)
	books := usecase.NewActivityBooks(0)
	views := func(b *usecase.ActivityBooks) usecase.SessionViews {
		return usecase.SessionViews{Books: b, Get: e.get.Do, ReadLedger: usecase.ReadLedger{Coord: e.coord}.Do, Clock: e.clock}
	}
	ctx := context.Background()
	read := func(id string) {
		t.Helper()
		s, err := e.coord.GetSession(ctx, id)
		require.NoError(t, err)
		ops := domain.SessionCaller(employee, s)
		got, err := views(books).Activity(ctx, ops, usecase.ActivityViewQuery{})
		require.NoError(t, err)
		want, err := views(nil).Activity(ctx, ops, usecase.ActivityViewQuery{})
		require.NoError(t, err)
		wb, _ := json.Marshal(want.Activities)
		gb, _ := json.Marshal(got.Activities)
		require.JSONEq(t, string(wb), string(gb), "the books' activities are the reference's")
		gl, err := views(books).Ledger(ctx, ops, usecase.LedgerViewQuery{})
		require.NoError(t, err)
		wl, err := views(nil).Ledger(ctx, ops, usecase.LedgerViewQuery{})
		require.NoError(t, err)
		wb, _ = json.Marshal(wl.Rows)
		gb, _ = json.Marshal(gl.Rows)
		require.JSONEq(t, string(wb), string(gb), "the books' rows are the reference's")
	}
	var consumed bool
	fire := e.fireSchedule()
	fire.Clock = e.clock
	fire.Events = heldFiring{inner: e.coord, between: func(id string, events []domain.LedgerEvent) {
		require.Len(t, events, 1)
		require.Equal(t, domain.LedgerEventScheduleFired, events[0].Kind)
		read(id) // a book before the turn: the message alone
		seqs := stepAt(t, e.coord, events[0].AgentID, e.clock.Now())
		require.NotEmpty(t, seqs, "the posted message is due to the root before its firing is recorded")
		consumed = true
		read(id) // a book in the window: the turn read the message, no firing yet
	}}
	recap := scheduleNamed(t, e, "rpg", "recap")
	res, err := fire.Do(ctx, recap, tick(1), "")
	require.NoError(t, err)
	require.True(t, consumed)
	rows, err := e.coord.LedgerSince(ctx, res.Session.ID, 0, 0)
	require.NoError(t, err)
	var processed, fired int64
	for _, r := range rows {
		switch {
		case r.Entry == "processed" && r.Seq == res.Posted.Seq:
			processed = r.Pos
		case r.Entry == domain.EntryEvent && r.Kind == domain.LedgerEventScheduleFired:
			fired = r.Pos
		}
	}
	require.NotZero(t, processed)
	require.Greater(t, fired, processed, "the firing's row after the step that consumed its message")
	read(res.Session.ID) // the firing landed
	f := books.Reflect()
	assert.Equal(t, domain.NodeBookRebuilds{}, f.Rebuilds, "the late firing is folded at its own row")
	assert.Equal(t, domain.NodeBookReference{}, f.Reference)
	assert.Zero(t, f.Restarts)
}
