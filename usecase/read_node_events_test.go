package usecase_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func appendNodeEvents(t *testing.T, eph *memory.EphemeralStore, node string, n int) []domain.StreamID {
	t.Helper()
	var ids []domain.StreamID
	for i := 0; i < n; i++ {
		e := domain.NodeEvent{At: T0.Add(time.Duration(i) * time.Second), Node: node, Kind: domain.NodeEventClaim,
			Fields: map[string]string{"agent.id": "a" + strconv.Itoa(i)}}
		id, err := eph.AppendStream(context.Background(), domain.NodeEventsKey(node), nil, e.StreamFields(), domain.AppendOpts{MaxLen: 500, TTL: time.Hour}, e.At)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	return ids
}

// Without a cursor the read is the newest Limit events, oldest first; with
// one it is what came after, up to Limit. Next is the cursor for the read
// after this one.
func TestReadNodeEventsNewestLastAndAfterACursor(t *testing.T) {
	eph := memory.NewEphemeralStore()
	ids := appendNodeEvents(t, eph, "n1", 5)
	appendNodeEvents(t, eph, "n2", 1)
	u := usecase.ReadNodeEvents{Streams: eph, Clock: memory.NewClock(T0)}

	res, err := u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", Limit: 3})
	require.NoError(t, err)
	require.Len(t, res.Events, 3)
	assert.Equal(t, []string{"a2", "a3", "a4"}, agentsOf(res.Events))
	assert.Equal(t, ids[2], res.Events[0].ID)
	assert.Equal(t, "n1", res.Events[0].Node)
	assert.Equal(t, domain.NodeEventClaim, res.Events[0].Kind)
	assert.True(t, res.Events[0].At.Equal(T0.Add(2*time.Second)))
	assert.Equal(t, ids[4].String(), res.Next)

	res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", After: ids[0].String(), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"a1", "a2"}, agentsOf(res.Events))
	assert.Equal(t, ids[2].String(), res.Next)

	res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1"})
	require.NoError(t, err)
	assert.Len(t, res.Events, 5, "the default limit covers a small window")

	res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", After: ids[4].String()})
	require.NoError(t, err)
	assert.Empty(t, res.Events)
	assert.Equal(t, ids[4].String(), res.Next, "nothing new: the cursor stays")

	res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "quiet"})
	require.NoError(t, err)
	assert.Empty(t, res.Events)
	assert.Equal(t, "0-0", res.Next, "an empty window: the next read takes everything")
}

// Wait blocks until an event lands after the cursor.
func TestReadNodeEventsWaitsForTheNextEvent(t *testing.T) {
	eph := memory.NewEphemeralStore()
	ids := appendNodeEvents(t, eph, "n1", 1)
	u := usecase.ReadNodeEvents{Streams: eph, Clock: memory.NewClock(T0)}
	got := make(chan usecase.ReadNodeEventsResult, 1)
	go func() {
		res, err := u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", After: ids[0].String(), Wait: true})
		assert.NoError(t, err)
		got <- res
	}()
	appendNodeEvents(t, eph, "n1", 1)
	select {
	case res := <-got:
		require.Len(t, res.Events, 1)
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting read never returned")
	}
}

// A read names its window: the node's events (the default) or its
// notices, each with its own cursor.
func TestReadNodeEventsReadsTheNoticesWindow(t *testing.T) {
	eph := memory.NewEphemeralStore()
	appendNodeEvents(t, eph, "n1", 2)
	var ids []domain.StreamID
	for i := range 3 {
		e := domain.NodeEvent{At: T0.Add(time.Duration(i) * time.Second), Node: "n1", Kind: domain.NodeEventNotice,
			Fields: map[string]string{"agent.id": "n" + strconv.Itoa(i), domain.NodeFieldOutcome: domain.NoticeLingerStarted}}
		id, err := eph.AppendStream(context.Background(), domain.NodeNoticesKey("n1"), nil, e.StreamFields(), domain.AppendOpts{MaxLen: 500, TTL: time.Hour}, e.At)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	u := usecase.ReadNodeEvents{Streams: eph, Clock: memory.NewClock(T0)}

	res, err := u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", Window: domain.NodeWindowNotices})
	require.NoError(t, err)
	assert.Equal(t, []string{"n0", "n1", "n2"}, agentsOf(res.Events))
	assert.Equal(t, domain.NodeEventNotice, res.Events[0].Kind)
	assert.Equal(t, ids[2].String(), res.Next)

	res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", Window: domain.NodeWindowNotices, After: ids[0].String()})
	require.NoError(t, err)
	assert.Equal(t, []string{"n1", "n2"}, agentsOf(res.Events))

	for _, window := range []string{"", domain.NodeWindowEvents} {
		res, err = u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", Window: window})
		require.NoError(t, err)
		assert.Equal(t, []string{"a0", "a1"}, agentsOf(res.Events), "window %q is the events'", window)
	}
}

func TestReadNodeEventsValidates(t *testing.T) {
	u := usecase.ReadNodeEvents{Streams: memory.NewEphemeralStore(), Clock: memory.NewClock(T0)}
	for name, q := range map[string]usecase.ReadNodeEventsQuery{
		"no node":       {},
		"bad cursor":    {Node: "n1", After: "yesterday"},
		"limit too big": {Node: "n1", Limit: 5000},
		"limit < 0":     {Node: "n1", Limit: -1},
		"bad window":    {Node: "n1", Window: "everything"},
	} {
		_, err := u.Do(context.Background(), q)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
	_, err := u.Do(context.Background(), usecase.ReadNodeEventsQuery{Node: "n1", Window: "everything"})
	var de *domain.Error
	require.ErrorAs(t, err, &de)
	assert.Equal(t, domain.CodeInvalidParams, de.Code)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "window", de.Details[0].Field)
}

func agentsOf(es []usecase.NodeEventEntry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Fields["agent.id"])
	}
	return out
}
