package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A work watch never drops a notice (docs/wake-path.md W1, K-57): the
// buffer the stores gave it was 256 and a notice that found it full was
// lost, which cost an idle actor's message the rest of its idle hold. A
// watch now keeps a set of the notices not yet taken, keyed by actor and
// node hint, that is never full: a second notice for a key already waiting
// is folded into the first and counted (WorkNotice.Merged), and arrival
// order is kept. The scenarios below raise notices through the store's
// real path (a message due now), with nobody reading the watch, and read
// them after.
var workWatchScenarios = map[string]func(*testing.T, ClaimsStore){
	"AWatchUnderMoreNoticesThanTheOldBufferLosesNoneForDistinctActors": testAWatchLosesNoneForDistinctActors,
	"OneActorRaisedManyTimesWhileNobodyReadsIsHeardAndTheRestCounted":  testOneActorRaisedManyTimes,
	"ANoticeRaisedAfterOneWasHandedIsNotMergedIntoIt":                  testANoticeAfterOneWasHandedIsNew,
	"TwoHintsForOneActorAreBothKept":                                   testTwoHintsForOneActorAreBothKept,
	"EveryNoticeSentIsTakenOrCountedAsMerged":                          testEveryNoticeSentIsTakenOrMerged,
}

// manyActors makes sessions sessions (two actors each) and returns the
// forests, their actors in creation order. The boots' notices are raised
// before any watch is opened by the caller.
func manyActors(t *testing.T, s ClaimsStore, sessions int) ([]forest, []domain.Agent) {
	t.Helper()
	var fs []forest
	var as []domain.Agent
	for i := 0; i < sessions; i++ {
		f := createForest(t, s, id("ses"))
		fs = append(fs, f)
		as = append(as, f.one, f.two)
	}
	return fs, as
}

// raiseFor inserts a message due now for to, which raises its work notice.
func raiseFor(t *testing.T, s ClaimsStore, to domain.Agent) {
	t.Helper()
	m := domain.Message{ID: id("m"), SessionID: to.SessionID, ToAgent: to.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}
	_, _, err := s.InsertMessage(context.Background(), m, T0())
	require.NoError(t, err)
}

// noticesUntil reads ch, in order, until stop says the notice just read was
// the last wanted, with a hang guard; what it read comes back. A closed
// channel or a guard that ran out fails with what was read.
func noticesUntil(t *testing.T, ch <-chan domain.WorkNotice, why string, stop func(domain.WorkNotice) bool) []domain.WorkNotice {
	t.Helper()
	var got []domain.WorkNotice
	timeout := time.After(10 * time.Second)
	for {
		select {
		case n, ok := <-ch:
			require.True(t, ok, "the watch closed: %s (read %d)", why, len(got))
			got = append(got, n)
			if stop(n) {
				return got
			}
		case <-timeout:
			require.Failf(t, "timeout", "%s (read %d)", why, len(got))
		}
	}
}

// readAllRaised reads the watch until a sentinel session's two boots have
// come (a notice raised after the burst, so each one before it, kept in
// order by the watch, has come too) and returns what came before them, with
// the sentinel's own notices left out. A watch that dropped the sentinel,
// the burst having filled it, times out here.
func readAllRaised(t *testing.T, s ClaimsStore, ch <-chan domain.WorkNotice) []domain.WorkNotice {
	t.Helper()
	f := createForest(t, s, id("sentinel"))
	want := map[string]bool{f.one.ID: true, f.two.ID: true}
	seen := 0
	all := noticesUntil(t, ch, "the sentinel's notices never came: the watch lost them", func(n domain.WorkNotice) bool {
		if want[n.AgentID] {
			seen++
		}
		return seen == 2
	})
	var out []domain.WorkNotice
	for _, n := range all {
		if !want[n.AgentID] {
			out = append(out, n)
		}
	}
	return out
}

// a: a watch nobody reads while more notices than the old buffer (256) are
// raised for distinct actors loses none, and hands them in arrival order.
func testAWatchLosesNoneForDistinctActors(t *testing.T, s ClaimsStore) {
	const sessions = 500 // 1,000 actors, a notice each
	_, agents := manyActors(t, s, sessions)
	work := watchWork(t, s)
	want := make([]string, 0, len(agents))
	for _, a := range agents {
		raiseFor(t, s, a)
		want = append(want, a.ID)
	}
	got := readAllRaised(t, s, work)
	ids := make([]string, 0, len(got))
	for _, n := range got {
		ids = append(ids, n.AgentID)
		assert.Zero(t, n.Merged, "a notice of a distinct actor merged nothing: %s", n.AgentID)
	}
	assert.Equal(t, want, ids, "every notice, once, in the order raised")
}

// b: one actor raised many times while nobody reads is heard, and what the
// watch did not hand over it counted: the notices read and the ones merged
// are the ones raised.
func testOneActorRaisedManyTimes(t *testing.T, s ClaimsStore) {
	const raised = 900 // under the inbox cap of 1,000
	f := createForest(t, s, id("ses"))
	work := watchWork(t, s)
	for i := 0; i < raised; i++ {
		raiseFor(t, s, f.one)
	}
	got := readAllRaised(t, s, work)
	require.NotEmpty(t, got, "the actor is heard at least once")
	merged := 0
	for _, n := range got {
		assert.Equal(t, f.one.ID, n.AgentID)
		merged += n.Merged
	}
	assert.Equal(t, raised, len(got)+merged, "read + merged = raised (read %d, merged %d)", len(got), merged)
	assert.Less(t, len(got), raised, "a burst for one actor is folded, not delivered whole")
}

// c: the ordering that must never fail. A message is committed and its
// notice handed over, the resident reads its inbox, a second message is
// committed: its notice arrives, and is not folded into the one already
// taken. The watch is made to hold the tail of a burst (more notices than
// the old buffer) so the notices are handed one at a time and the next
// message is committed after each one is taken, the order forced.
func testANoticeAfterOneWasHandedIsNew(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	const sessions = 150 // 300 actors
	_, agents := manyActors(t, s, sessions)
	work := watchWork(t, s)
	byID := map[string]domain.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
		raiseFor(t, s, a) // M1
	}
	arrived := map[string]int{}
	total := 0
	noticesUntil(t, work, "a second message's notice did not arrive", func(n domain.WorkNotice) bool {
		arrived[n.AgentID] += 1 + n.Merged
		total++
		if arrived[n.AgentID] == 1 { // M1's notice, handed: the resident reads its inbox, then M2 is committed
			due, err := s.PeekDue(ctx, n.AgentID, T0())
			require.NoError(t, err)
			require.NotEmpty(t, due, "M1 is in the inbox when its notice is handed")
			raiseFor(t, s, byID[n.AgentID]) // M2
		}
		return total == 2*len(agents)
	})
	for _, a := range agents {
		assert.Equal(t, 2, arrived[a.ID], "%s: a notice for M1 and one for M2", a.ID)
	}
}

// d: two hints for one actor are two keys: both are kept.
func testTwoHintsForOneActorAreBothKept(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	sp := childSpawn(one, T0())
	child := sp.Spawn.Agent
	child.SessionID = f.session.ID // the store sets it on the row; the message needs it
	work := watchWork(t, s)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp}}}, T0()))
	raiseFor(t, s, child) // from outside a step: no hint
	got := readAllRaised(t, s, work)
	hints := map[string]bool{}
	for _, n := range got {
		if n.AgentID == child.ID {
			hints[n.NodeHint] = true
		}
	}
	assert.Equal(t, map[string]bool{nodeA: true, "": true}, hints, "the child's notice of the commit (hint %q) and of the message (no hint) are both kept", nodeA)
}

// e: what is sent is what is taken or merged, over a mixed burst: actors
// raised unevenly (some once, some many times), nobody reading, then read.
// For each actor the notices read and the ones merged are the ones raised.
func testEveryNoticeSentIsTakenOrMerged(t *testing.T, s ClaimsStore) {
	const actors, raised = 20, 1500
	_, agents := manyActors(t, s, actors/2)
	work := watchWork(t, s)
	sent := map[string]int{}
	for i := 0; i < raised; i++ {
		a := agents[(i*7+i/3)%actors]
		if i%5 == 0 {
			a = agents[i%3] // a few actors take most
		}
		raiseFor(t, s, a)
		sent[a.ID]++
	}
	got := readAllRaised(t, s, work)
	taken, merged := map[string]int{}, map[string]int{}
	for _, n := range got {
		taken[n.AgentID]++
		merged[n.AgentID] += n.Merged
	}
	totalSent, totalTaken, totalMerged := 0, 0, 0
	for id, n := range sent {
		totalSent += n
		totalTaken += taken[id]
		totalMerged += merged[id]
		assert.Equal(t, n, taken[id]+merged[id], "%s: sent = taken + merged (taken %d, merged %d)", id, taken[id], merged[id])
	}
	assert.Equal(t, totalSent, totalTaken+totalMerged, fmt.Sprintf("sent %d = taken %d + merged %d", totalSent, totalTaken, totalMerged))
}

// ownCloseBurstScenarios is the burst an actor's own close makes an ordinary
// event (K-5): one commit raises a notice for the actor and each live
// descendant.
var ownCloseBurstScenarios = map[string]func(*testing.T, StepsStore){
	"AParentWith300ChildrenClosingItselfRaisesEveryNoticeToAWatcherNotReading": testAParentWith300ChildrenClosesItself,
}

// A parent with more live children than the old buffer (256) closes itself
// in one commit while the one watcher is not reading: every child's notice
// arrives, none dropped, and what the commit raised (one notice for the
// parent and one for each child) is what was taken plus what was merged.
func testAParentWith300ChildrenClosesItself(t *testing.T, s StepsStore) {
	const children = 300
	f := createForest(t, s, s1ID)
	tick := T0()
	at := func() time.Time { tick = tick.Add(time.Second); return tick }
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, at()), tick)
	var kids []domain.Agent
	for i := 0; i < children; i++ {
		kids = append(kids, kin(t, s, f, p, at()))
	}
	work := watchWork(t, s)
	noticesUntilQuiet(t, s, work) // nothing of the setup is left in the watch

	closingCommit(t, s, p, nil, at()) // one commit; nobody reads the watch meanwhile

	got := noticesUntilQuiet(t, s, work)
	taken, merged := map[string]int{}, 0
	for _, n := range got {
		taken[n.AgentID]++
		merged += n.Merged
	}
	for _, k := range kids {
		assert.Equal(t, 1, taken[k.ID], "the notice of child %s, once", k.ID)
	}
	assert.Equal(t, 1, taken[p.ID], "and the parent's own")
	assert.Equal(t, children+1, len(got)+merged, "sent = taken + merged (taken %d, merged %d)", len(got), merged)
}
