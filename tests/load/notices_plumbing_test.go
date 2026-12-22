package load_test

import (
	"context"
	"testing"
	"time"

	"strings"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func noticeEntry(outcome, state, count string) usecase.NodeEventEntry {
	f := map[string]string{domain.NodeFieldOutcome: outcome}
	if state != "" {
		f[domain.NodeFieldState] = state
	}
	if count != "" {
		f[domain.NodeFieldCount] = count
	}
	return usecase.NodeEventEntry{NodeEvent: domain.NodeEvent{Kind: domain.NodeEventNotice, Fields: f}}
}

// A notice event stands for its count (1 when it has none), and the tally
// splits them by outcome and, for a resident, by phase; the events window by
// kind, the poll's claims and the work watch's losses.
func TestTheTallyCountsWhatEachEventStandsFor(t *testing.T) {
	w := newWindowTally()
	w.addNotices([]usecase.NodeEventEntry{
		noticeEntry(domain.NoticeResident, domain.ResidentPhaseIdleHold, "5"),
		noticeEntry(domain.NoticeResident, domain.ResidentPhaseInTurn, ""),
		noticeEntry(domain.NoticeDeferredFull, "", "3"),
		noticeEntry(domain.NoticeLingerStarted, "", "2"),
	})
	assert.EqualValues(t, 11, w.handed())
	assert.EqualValues(t, 6, w.outcome[domain.NoticeResident])
	assert.EqualValues(t, 5, w.resident[domain.ResidentPhaseIdleHold])
	assert.EqualValues(t, 3, w.outcome[domain.NoticeDeferredFull])
	w.addEvents([]usecase.NodeEventEntry{
		{NodeEvent: domain.NodeEvent{Kind: domain.NodeEventPoll, Fields: map[string]string{domain.NodeFieldClaimed: "4"}}},
		{NodeEvent: domain.NodeEvent{Kind: domain.NodeEventClaim, Fields: map[string]string{}}},
		{NodeEvent: domain.NodeEvent{Kind: domain.NodeEventWatchLost, Fields: map[string]string{domain.NodeFieldWatch: "work"}}},
		{NodeEvent: domain.NodeEvent{Kind: domain.NodeEventWatchRestored, Fields: map[string]string{domain.NodeFieldWatch: "work"}}},
	})
	assert.EqualValues(t, 4, w.pollClaimed)
	assert.EqualValues(t, 1, w.kinds[domain.NodeEventClaim])
	assert.Equal(t, 1, w.watchLost["work"])
	assert.Equal(t, 1, w.watchRestored["work"])
}

func i64(n int64) *int64 { return &n }

// The line of a node says what the watch dropped, or none, and says so when
// its sent count is not to be trusted.
func TestTheNodesLineSaysWhatTheWatchDropped(t *testing.T) {
	base := NodeNotices{Node: "node-one", Sent: i64(4000), Handed: 4000, EventHanded: 4000, Dropped: i64(0), WatchOpens: 1, Settled: true, WindowEntries: 10, WindowCap: noticeWindowLen}
	assert.Equal(t, "the Postgres watch dropped none of 4000 notices on node-one", base.verdict())

	some := base
	some.Handed, some.Dropped = 3900, i64(100)
	assert.Equal(t, "the Postgres watch dropped 100 of 4000 notices on node-one", some.verdict())

	lost := some
	lost.WatchLost, lost.WatchOpens = 1, 2
	assert.Contains(t, lost.verdict(), "dropped 100 of 4000 notices on node-one (NOT TO BE TRUSTED")
	assert.Contains(t, lost.verdict(), "lost 1 times and opened 2 times")

	unsettled := base
	unsettled.Settled = false
	assert.Contains(t, unsettled.verdict(), "NOT TO BE TRUSTED: the readings did not settle")

	more := base
	more.Handed, more.Dropped = 4003, i64(-3)
	assert.Contains(t, more.verdict(), "dropped none of 4000")
	assert.Contains(t, more.verdict(), "handed 3 more than")

	none := NodeNotices{Node: "node-sqlite", Handed: 7}
	assert.Contains(t, none.verdict(), "no sent count")
}

// What a node's events say beside the metric: they agree, or the line says
// how many events never reached the window.
func TestTheNodesLineSaysWhereTheEventsDisagreeWithTheMetric(t *testing.T) {
	n := NodeNotices{Node: "node-one", Handed: 4000, EventHanded: 4000}
	assert.Equal(t, "", n.disagreement())
	n.EventHanded = 3500
	assert.Equal(t, "node-one: the metric counted 4000 notices, the node's events 3500: 500 events never reached the window", n.disagreement())
	n.EventHanded = 4010
	assert.Equal(t, "node-one: the metric counted 4000 notices, the node's events 4010: 10 more events than the metric counted", n.disagreement())
}

// The metric's reading: what the notice counter says, by outcome, summed
// over its series, from the body GET /v1/admin/metrics sends.
func TestTheNoticeCounterIsReadFromTheMetricsBody(t *testing.T) {
	body := `{"metrics":[
	 {"name":"arbor.runtime.notices","attributes":{"node.id":"n1","notice.outcome":"resident"},"value":3},
	 {"name":"arbor.runtime.notices","attributes":{"node.id":"n1","notice.outcome":"linger_started"},"value":4},
	 {"name":"arbor.runtime.notices","attributes":{"node.id":"n1","notice.outcome":"resident","bundle.app":"x"},"value":2},
	 {"name":"arbor.runtime.turns","attributes":{"turn.exit":"final"},"value":9}],"names":[]}`
	got, err := noticeCounts(strings.NewReader(body))
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{domain.NoticeResident: 5, domain.NoticeLingerStarted: 4}, got)
}

// Two nodes in one process keep their metrics apart: a notice counted by
// one is not in the other's GET /v1/admin/metrics.
func TestEachNodeServesItsOwnNoticeCounter(t *testing.T) {
	mk := func(id string) *arbortest.Node {
		return node(t, id, 0, arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))
	}
	one, two := mk("node-one"), mk("node-two")
	one.App.Telemetry.Instruments().Noticed(context.Background(), domain.NoticeResident)
	one.App.Telemetry.Instruments().Noticed(context.Background(), domain.NoticeResident)
	two.App.Telemetry.Instruments().Noticed(context.Background(), domain.NoticeDeferredFull)
	got, err := readNoticeCounters(context.Background(), []*arbortest.Node{one, two})
	require.NoError(t, err)
	assert.Equal(t, []map[string]int64{{domain.NoticeResident: 2}, {domain.NoticeDeferredFull: 1}}, got)
}

// A reading is repeated until two agree, never slept between; one that never
// agrees ends at its guard and says so.
func TestAReadingIsRepeatedUntilTwoAgree(t *testing.T) {
	calls := 0
	read := func(context.Context) (noticeReading, error) {
		calls++
		return noticeReading{sent: int64(min(calls, 3))}, nil
	}
	r, ok, err := settleReadings(context.Background(), read)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.EqualValues(t, 3, r.sent)
	assert.Equal(t, 4, calls, "1, 2, 3, 3")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	n := int64(0)
	_, ok, err = settleReadings(ctx, func(context.Context) (noticeReading, error) { n++; return noticeReading{sent: n}, nil })
	require.NoError(t, err)
	assert.False(t, ok, "a count that keeps moving never settles")
}

// A run on the memory stores records each node's notices: the dispatcher
// took some, each as one outcome, none of them dropped by a store that has
// no listener, and no sent count.
func TestTheMemoryRunRecordsTheNodesNotices(t *testing.T) {
	mem := config{name: "memory", nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
		return []*arbortest.Node{node(t, "node-memory", latency,
			arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))}
	}}
	res := measureRun(t, load{cfg: mem, sessions: 3, turns: 3, run: 1}, "the test's")
	require.NotNil(t, res.Notices)
	require.Len(t, res.Notices.Nodes, 1)
	n := res.Notices.Nodes[0]
	assert.Equal(t, "node-memory", n.Node)
	assert.Nil(t, n.Sent)
	assert.Positive(t, n.Handed, "the dispatcher took the notices the posts raised")
	var sum int64
	for _, c := range n.ByOutcome {
		sum += c
	}
	assert.Equal(t, n.Handed, sum)
	assert.Equal(t, n.Handed, n.EventHanded, "the events' window held them all")
	assert.Equal(t, "", n.disagreement())
	assert.True(t, n.Settled)
	assert.Equal(t, 1, n.WatchOpens)
	assert.Equal(t, 256, n.MaxResidents)
	assert.EqualValues(t, 1000, n.PollInterval)
	assert.EqualValues(t, 30000, n.LeaseTTL)
	assert.Positive(t, n.Events[domain.NodeEventClaim]+n.Events[domain.NodeEventTurnStart])
	assert.Contains(t, res.Report.Method, noticeNotes(false, 1)[0])
	assert.Contains(t, noticeMarkdown([]noticeRun{{config: "memory", sessions: 3, turns: 3, latency: "at once", run: 1, rec: res.Notices}}), "no sent count")
}

// A node whose sent count can be trusted is a problem when sent is not
// handed + merged (K-57); a merged notice is not a dropped one.
func TestAMissingNoticeIsAProblemAndAMergedOneIsNot(t *testing.T) {
	n := NodeNotices{Node: "node-one", Sent: i64(4200), Handed: 4128, Merged: 72, Dropped: i64(0), WatchOpens: 1, Settled: true}
	assert.Empty(t, noticeProblems(&NoticeRecord{Nodes: []NodeNotices{n}}))
	n.Merged, n.Dropped = 0, i64(72)
	got := noticeProblems(&NoticeRecord{Nodes: []NodeNotices{n}})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "sent 4200")
	n.WatchLost = 1
	assert.Empty(t, noticeProblems(&NoticeRecord{Nodes: []NodeNotices{n}}), "a lost watch's count is not to be trusted")
	assert.Empty(t, noticeProblems(nil))
}
