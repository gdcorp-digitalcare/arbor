package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Two hand-written cases of a stream's prev, each cheap on every store (the
// generated case, streamprev.go, is not: a SQLite run of it takes seconds
// under the race detector). Each holds one shape that a store's way of
// finding a prev got wrong or could.

var streamPrevHandScenarios = map[string]func(*testing.T, BindingsStore){
	"StreamPrevOfABackloggedRowNamesTheDeliveredRowBeforeIt":          testStreamPrevAcrossADeliveredRow,
	"StreamPrevOfAnUndeliveredBacklogPagedByTheLimitIsTheDefinitions": testStreamPrevOfAPagedBacklog,
	"StreamPrevOfAnAgeBoundedReadNamesTheYoungerRowBeforeIt":          testStreamPrevAcrossAYoungerRow,
}

// testStreamPrevAcrossADeliveredRow: two streams delivered to different
// points, then a binding made with history over both (it has position 0
// and the lowest id, so it takes over every row, those delivered under the
// others included): a backlog read (no Delivered) shows two rows not yet
// delivered with a delivered row between them, and the second's prev is
// that delivered row, never the first (SQLite served the first: its
// shortcut took the previous row of the read as the answer, trusting that
// no delivered row lies above a binding's position).
func testStreamPrevAcrossADeliveredRow(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.two.Modules = map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)} // a second exposed root: a second stream
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	// in position order: a1 (one), b1 (two), a2 (one), b2 (two)
	emit(t, s, one, T0(), out("a1", `{}`))
	emit(t, s, two, T0(), out("b1", `{}`))
	emit(t, s, one, T0(), out("a2", `{}`))
	emit(t, s, two, T0(), out("b2", `{}`))
	// two's stream is delivered through b2; one's, not at all
	own, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: two.ID})
	require.NoError(t, err)
	require.Len(t, own, 2)
	for _, e := range own {
		require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, T0().Add(time.Second)))
	}
	// a binding made with history, over every root, its id below the streams'
	inst := instance(f, "all", "k")
	all := domain.Binding{ID: id("a-all"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: inst.Agent.ID, Descendants: true},
		Target: domain.BindingTarget{Stream: inst.Agent.ID}, Made: domain.MadeByDefinition}
	inst.Bindings = []domain.Binding{all}
	_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)

	every, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: inst.Agent.ID, Delivered: true})
	require.NoError(t, err)
	kinds := []string{}
	for _, e := range every {
		kinds = append(kinds, e.Kind)
	}
	require.Equal(t, []string{"a1", "b1", "a2", "b2"}, kinds, "the binding took every row over, its prev the row before it on it")
	byKind := map[string]domain.StreamEntry{}
	for _, e := range every {
		byKind[e.Kind] = e
	}
	assert.Zero(t, byKind["a1"].Prev)
	assert.Equal(t, byKind["a1"].Pos, byKind["b1"].Prev)
	assert.Equal(t, byKind["b1"].Pos, byKind["a2"].Prev)
	assert.Equal(t, byKind["a2"].Pos, byKind["b2"].Prev)

	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: inst.Agent.ID})
	require.NoError(t, err)
	require.Len(t, backlog, 2, "a1 and a2 are not delivered; b1 and b2 are")
	assert.Equal(t, "a1", backlog[0].Kind)
	assert.Equal(t, "a2", backlog[1].Kind)
	assert.Zero(t, backlog[0].Prev)
	assert.Equal(t, byKind["b1"].Pos, backlog[1].Prev, "a2's prev is b1, delivered, not a1, the row before it in the read")
}

// testStreamPrevOfAPagedBacklog: a long backlog not yet delivered but for one row, read as
// the pump reads it, a page after another, each page marked delivered before
// the next: every row's prev is the row before it on the stream, the first
// page's first row's 0, a page's first row's the last row of the page
// before. Facts between the rows (no outbox row of a stream, a position
// each) spread the rows over more than a store's windows of positions, so a
// store that checks the rows it reads in steps of positions (SQLite's
// prevCheckWindow, 2,048) crosses a step.
func testStreamPrevOfAPagedBacklog(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	const commits, rowsEach, factsBetween = 4, 25, 22
	for c := range commits {
		var sends []domain.Send
		for r := range rowsEach {
			sends = append(sends, out("line", fmt.Sprintf(`{"n":%d}`, c*rowsEach+r)))
			for range factsBetween {
				sends = append(sends, fact("noise", `{}`))
			}
		}
		emit(t, s, one, T0(), sends...)
	}
	// the definition: the rows of the root's stream in position order
	rows, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var pos []int64
	for _, e := range rows {
		if e.Entry == "outbox" && e.Kind == "line" {
			pos = append(pos, e.Pos)
		}
	}
	require.Len(t, pos, commits*rowsEach)
	require.Greater(t, pos[len(pos)-1]-pos[0], int64(2048), "the rows span more than a window of positions")
	// one row far into the backlog is delivered already (a later window of
	// positions than the first page's), the rest are not
	const early = 70
	all, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Delivered: true})
	require.NoError(t, err)
	require.Equal(t, pos[early], all[early].Pos)
	require.NoError(t, s.MarkDelivered(ctx, all[early].Binding, all[early].Pos, T0().Add(time.Second)))
	var seen []domain.StreamEntry
	for {
		page, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Limit: 30})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		seen = append(seen, page...)
		for _, e := range page {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, T0().Add(time.Second)))
		}
	}
	require.Len(t, seen, len(pos)-1, "every row but the one delivered, once")
	i := 0
	for n, p := range pos {
		if n == early {
			continue
		}
		e := seen[i]
		i++
		want := int64(0)
		if n > 0 {
			want = pos[n-1]
		}
		require.Equal(t, p, e.Pos, "row %d", n)
		require.Equal(t, want, e.Prev, "row %d (pos %d): its prev is the row before it on the stream, delivered or not", n, e.Pos)
	}
}

// testStreamPrevAcrossAYoungerRow: a stream's rows, the middle one written
// after the age bound and the others before it: a read bounded by age (the
// sweeper's, OlderThan) leaves the middle one out, and the last row's prev
// is that younger row, never the first, the row before it in the read;
// with Delivered and without. A store whose shortcut takes the previous row
// of the read as the answer must also find the rows the bound left out
// between the two (K-32: SQLite's shortcut was off under any age bound).
func testStreamPrevAcrossAYoungerRow(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bound := T0().Add(time.Hour)
	emit(t, s, one, T0(), out("old1", `{}`))
	emit(t, s, one, bound.Add(time.Minute), out("young", `{}`))
	emit(t, s, one, T0().Add(time.Minute), out("old2", `{}`))
	all, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Delivered: true})
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.Equal(t, []string{"old1", "young", "old2"}, []string{all[0].Kind, all[1].Kind, all[2].Kind})
	for _, delivered := range []bool{false, true} {
		got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Delivered: delivered, OlderThan: bound})
		require.NoError(t, err)
		require.Len(t, got, 2, "delivered=%v: the younger row is left out", delivered)
		assert.Equal(t, "old1", got[0].Kind)
		assert.Equal(t, "old2", got[1].Kind)
		assert.Zero(t, got[0].Prev)
		assert.Equal(t, all[1].Pos, got[1].Prev, "delivered=%v: old2's prev is the younger row, not old1, the row before it in the read", delivered)
	}
}
