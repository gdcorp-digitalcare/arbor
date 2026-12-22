package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A tail is a cache of the durable outbox (docs/read-write.md §10): a
// client that gave a cursor is sent every durable entry after it, once and
// in order, whatever happened to the stream; the node heals what the
// stream does not hold from the store. These are the document's windows
// (W9, W10, W11) and the seam's orderings, on the tail's use case alone
// (Read without blocking, as a connected tail reads); each runs on the
// memory ephemeral store here and on Redis under the integration tag
// (tail_heal_integration_test.go).

var healT0 = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

// healRig is a session with one exposed root, its rows committed to a
// memory coordination store (spied: the heal's reads counted), its stream
// in the ephemeral store under test, pumped by hand as the node's pump
// does (domain.StreamFields, then MarkDelivered).
type healRig struct {
	t     *testing.T
	coord *memory.CoordinationStore
	spy   *healSpy
	eph   domain.EphemeralStore
	clock *memory.Clock
	tail  usecase.Tail
	root  domain.Agent
	ttl   time.Duration
	n     int // the replies numbered so far
}

var (
	healAlice = domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}
	healBob   = domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}
)

// healSpy counts the heal's reads of the store (StreamBacklog with
// Delivered) and can hold the next one.
type healSpy struct {
	*memory.CoordinationStore
	mu    sync.Mutex
	reads int
	hold  chan struct{} // armed: the next heal read waits for it
	held  chan struct{} // told when a heal read is held
}

func (s *healSpy) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if q.Delivered {
		s.mu.Lock()
		s.reads++
		hold := s.hold
		s.hold = nil
		s.mu.Unlock()
		if hold != nil {
			s.held <- struct{}{}
			<-hold
		}
	}
	return s.CoordinationStore.StreamBacklog(ctx, q)
}

func (s *healSpy) healReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func newHealRig(t *testing.T, eph domain.EphemeralStore, clock *memory.Clock) *healRig {
	t.Helper()
	coord := memory.NewCoordinationStore()
	tailGrant := func(subject string) domain.Grant {
		return domain.Grant{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: subject}, Actions: []domain.Action{domain.ActionTail}}
	}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: healT0,
		Grants: []domain.Grant{tailGrant("alice"), tailGrant("bob")},
		Participants: []domain.Participant{
			{ID: "p-alice", Role: "player", Subject: "alice", Audience: domain.AudienceCustomer, JoinedAt: healT0},
			{ID: "p-bob", Role: "player", Subject: "bob", Audience: domain.AudienceCustomer, JoinedAt: healT0}}}
	root := domain.Agent{ID: "s1-a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: healT0,
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}}
	require.NoError(t, coord.CreateSession(context.Background(), ses, []domain.Agent{root}, nil, nil))
	spy := &healSpy{CoordinationStore: coord, held: make(chan struct{}, 1)}
	return &healRig{t: t, coord: coord, spy: spy, eph: eph, clock: clock, root: root, ttl: time.Hour,
		tail: usecase.Tail{Coord: spy, Ephemeral: eph, Clock: clock}}
}

// reply commits one step of the root that sends one reply to the outside,
// addressed for (domain.ForAll: everyone), and is its position. The row is
// in the store; nothing is on the stream until a pump.
func (r *healRig) reply(text string, f domain.EntryFor) int64 {
	r.t.Helper()
	ctx := context.Background()
	now := r.clock.Now()
	c, ok, err := r.coord.ClaimAgent(ctx, r.root.ID, "node-a", time.Minute, now)
	require.NoError(r.t, err)
	require.True(r.t, ok)
	send := domain.OutboxSend(domain.OutboxEvent{AgentID: r.root.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(`{"text":"` + text + `"}`), For: f})
	require.NoError(r.t, coordtest.CommitStamped(ctx, r.coord, c.Due, domain.StepCommit{AgentID: r.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{send}, Done: true}}, now))
	require.NoError(r.t, r.coord.ReleaseLease(ctx, r.root.ID, c.Agent.Epoch))
	rows, err := r.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1", Stream: r.root.ID, Delivered: true})
	require.NoError(r.t, err)
	return rows[len(rows)-1].Pos
}

// replies commits n replies to everyone, numbered on from the rig's last
// (r1, r2, ...).
func (r *healRig) replies(n int) []int64 {
	r.t.Helper()
	var out []int64
	for i := 0; i < n; i++ {
		r.n++
		out = append(out, r.reply(fmt.Sprintf("r%d", r.n), domain.ForAll))
	}
	return out
}

// pump appends the backlog to the stream as the node's pump does, the
// stream bounded at maxLen (0: unbounded); the append of a position in
// fail fails, which stops the stream for this pump, as the node's does.
func (r *healRig) pump(maxLen int, fail ...int64) {
	r.t.Helper()
	ctx := context.Background()
	backlog, err := r.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1"})
	require.NoError(r.t, err)
	for _, e := range backlog {
		for _, p := range fail {
			if p == e.Pos {
				return
			}
		}
		id := domain.StreamEntryID(e.Pos)
		_, err := r.eph.AppendStream(ctx, domain.OutboxStreamKey(e.SessionID, e.Stream), &id, domain.StreamFields(e), domain.AppendOpts{MaxLen: maxLen, TTL: r.ttl}, r.clock.Now())
		if err != nil && !domain.HasCode(err, domain.CodeStreamID) {
			require.NoError(r.t, err)
		}
		require.NoError(r.t, r.coord.MarkDelivered(ctx, e.Binding, e.Pos, r.clock.Now()))
	}
}

// healTail is one tail open on the rig's root.
type healTail struct {
	r      *healRig
	c      domain.Caller
	cur    usecase.TailCursor
	healed []usecase.TailHealed
}

// open opens a tail as the edge's SSE does: where the cursor stands
// against the stream (Gap), the open's heal decided from it (HealFrom).
func (r *healRig) open(id domain.Identity, cursor domain.StreamID) *healTail {
	r.t.Helper()
	c, err := usecase.Callers{Coord: r.coord}.Session(as(id), "s1")
	require.NoError(r.t, err)
	require.NoError(r.t, r.tail.May(c, r.root))
	gap, err := r.tail.Gap(context.Background(), r.root, cursor)
	require.NoError(r.t, err)
	ht := &healTail{r: r, c: c, cur: usecase.TailCursor{Outbox: cursor}}
	ht.cur.HealFrom(gap)
	return ht
}

// read is everything the tail is sent now: reads until one sends nothing,
// moves no cursor and finishes no heal. Each frame as "event id data".
func (h *healTail) read() []string {
	h.r.t.Helper()
	var out []string
	for i := 0; i < 1000; i++ {
		was := h.cur.Outbox
		fs, err := h.r.tail.Read(context.Background(), &h.c, h.r.root, &h.cur, false)
		require.NoError(h.r.t, err)
		healed := len(h.cur.Healed)
		h.healed = append(h.healed, h.cur.Healed...)
		h.cur.Healed = nil
		for _, f := range fs {
			out = append(out, f.Event+" "+f.ID+" "+f.Data)
		}
		if len(fs) == 0 && h.cur.Outbox == was && healed == 0 {
			return out
		}
	}
	h.r.t.Fatal("the tail never came to rest")
	return nil
}

// frames are the frames the rows at ps make, each a reply named rN by its
// place in ns.
func frames(ps []int64, names ...string) []string {
	out := []string{}
	for i, p := range ps {
		out = append(out, "reply "+domain.StreamEntryID(p).String()+` {"text":"`+names[i]+`"}`)
	}
	return out
}

func names(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, "r"+strconv.Itoa(i))
	}
	return out
}

// healEph makes the ephemeral store an ordering runs on, and the clock it
// is read by.
type healEph func(t *testing.T) (domain.EphemeralStore, *memory.Clock)

func rig(t *testing.T, e healEph) *healRig {
	s, c := e(t)
	return newHealRig(t, s, c)
}

func memoryEph(*testing.T) (domain.EphemeralStore, *memory.Clock) {
	return memory.NewEphemeralStore(), memory.NewClock(healT0)
}

// The orderings that depend on the stream store's behaviour (a trim, an
// expiry, a lost stream), run on each store.
var streamOrderings = map[string]func(*testing.T, healEph){
	"W9ATrimPastAConnectedReader":        orderingTrimPastAConnectedReader,
	"W10AnExpiryWhileAway":               orderingAnExpiryWhileAway,
	"W11ARestartOfASingleNode":           orderingARestart,
	"AFailedPumpAndTheSweepersRepump":    orderingAFailedPumpAndTheRepump,
	"ARowHealedAndThenPumpedIsSentOnce":  orderingHealedThenPumped,
	"AZeroCursorIsWhatTheStreamHolds":    orderingAZeroCursor,
	"AnEntryWithNoPrevAsksTheStore":      orderingNoPrev,
	"AHealTheStoreCannotSupplyIsTheGap":  orderingTheGap,
	"AnAddressedRowIsJudgedAsOnAStream":  orderingAddressed,
	"AHealReadsTheStoreAPageAtATime":     orderingPaged,
	"AHealedFrameIsTheFrameOfTheStream":  orderingByteForByte,
	"ACursorAtTheEndOfAGoneStreamIsSent": orderingUpToDate,
}

func runStreamOrderings(t *testing.T, eph healEph) {
	for name, o := range streamOrderings {
		t.Run(name, func(t *testing.T) { o(t, eph) })
	}
}

func TestTailHealOrderings_Memory(t *testing.T) { runStreamOrderings(t, memoryEph) }

// W9: a connected reader falls more than the stream's bound behind (a slow
// client); the trimmed entries come from the store, then the stream's, each
// once, in order: a hole the next entry's prev shows.
func orderingTrimPastAConnectedReader(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(2)
	r.pump(2)
	tl := r.open(healAlice, domain.StreamID{})
	require.Equal(t, frames(ps, names(1, 2)...), tl.read())

	more := r.replies(4)
	r.pump(2) // the stream holds the last two: r3 and r4 are trimmed past the reader
	assert.Equal(t, frames(more, names(3, 6)...), tl.read(), "every durable entry, once, in order")
	require.Len(t, tl.healed, 1)
	assert.Equal(t, usecase.TailHealed{Cause: domain.TailHealHole, From: domain.StreamEntryID(ps[1]), To: domain.StreamEntryID(more[1]), Count: 2}, tl.healed[0])
	assert.Empty(t, tl.read(), "nothing twice")
}

// W10: the stream expired while the client was away; its reconnect with
// its cursor is sent the entries after it from the store, then the new
// stream's.
func orderingAnExpiryWhileAway(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(3)
	r.pump(0)
	tl := r.open(healAlice, domain.StreamID{})
	require.Equal(t, frames(ps, names(1, 3)...), tl.read())
	cursor := tl.cur.Outbox

	more := r.replies(2)
	r.pump(0)
	r.clock.Advance(2 * r.ttl) // away past the stream's expiry
	back := r.open(healAlice, cursor)
	assert.Equal(t, frames(more, names(4, 5)...), back.read(), "the entries after the cursor, from the store")
	require.Len(t, back.healed, 1)
	assert.Equal(t, domain.TailHealEmpty, back.healed[0].Cause)
	assert.Equal(t, cursor, back.healed[0].From)
	assert.Equal(t, 2, back.healed[0].Count)

	last := r.reply("r6", domain.ForAll)
	r.pump(0)
	assert.Equal(t, frames([]int64{last}, "r6"), back.read(), "then the stream's, from where the heal left it")
}

// W11: a single node restarts and its streams (the memory ephemeral store's)
// are gone; a reconnect with a cursor is sent what it had not read from the
// store, then the stream's.
func orderingARestart(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(4)
	r.pump(0)
	tl := r.open(healAlice, domain.StreamID{})
	require.Len(t, tl.read(), 4)
	cursor := domain.StreamEntryID(ps[1]) // it had read two when the node went
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))

	back := r.open(healAlice, cursor)
	assert.Equal(t, frames(ps[2:], names(3, 4)...), back.read())
	more := r.replies(2)
	r.pump(0)
	assert.Equal(t, frames(more, names(5, 6)...), back.read())
	require.Len(t, back.healed, 1)
	assert.Equal(t, domain.TailHealEmpty, back.healed[0].Cause)
}

// W6 beside a tail: a pump fails, a later one stops at the same row; the
// connected tail is sent nothing until the sweeper's repump, then each
// entry once, in order, with no heal (each entry's prev is its cursor).
func orderingAFailedPumpAndTheRepump(t *testing.T, eph healEph) {
	r := rig(t, eph)
	first := r.replies(1)
	r.pump(0)
	tl := r.open(healAlice, domain.StreamEntryID(first[0]))
	require.Empty(t, tl.read())

	ps := r.replies(1)
	r.pump(0, ps[0]) // the append fails: the row waits for the sweeper
	more := r.replies(1)
	r.pump(0, ps[0]) // the turn's next pump stops at it again
	assert.Empty(t, tl.read(), "nothing reached the stream")

	r.pump(0) // the sweeper's repump
	assert.Equal(t, frames(append(ps, more...), names(2, 3)...), tl.read(), "no duplicate, no hole")
	assert.Empty(t, tl.healed, "the stream held every entry after the cursor")
}

// A row healed from the store and then appended by the pump (it had not
// reached the stream when the tail healed) is sent once: the stream is
// read strictly after the cursor the heal left.
func orderingHealedThenPumped(t *testing.T, eph healEph) {
	r := rig(t, eph)
	first := r.replies(1)
	r.pump(0)
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	ps := r.replies(2)
	r.pump(0, ps[0]) // not pumped yet: undelivered rows

	tl := r.open(healAlice, domain.StreamEntryID(first[0]))
	assert.Equal(t, frames(ps, names(2, 3)...), tl.read(), "healed from the store, delivered or not")
	r.pump(0) // now the pump appends them
	last := r.reply("r4", domain.ForAll)
	r.pump(0)
	assert.Equal(t, frames([]int64{last}, "r4"), tl.read(), "the pumped rows are not sent again")
}

// A tail opened with no cursor is from now and what the stream holds,
// whatever the store holds: nothing is healed, on an empty stream or on
// one that was trimmed, and the store's rows are never read.
func orderingAZeroCursor(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(3)
	r.pump(0)
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	empty := r.open(healAlice, domain.StreamID{})
	assert.Empty(t, empty.read(), "an empty stream: nothing")

	more := r.replies(3)
	r.pump(2) // the stream holds the last two
	trimmed := r.open(healAlice, domain.StreamID{})
	assert.Equal(t, frames(more[1:], names(5, 6)...), trimmed.read(), "what the stream holds, nothing before it")
	assert.Equal(t, frames(more[1:], names(5, 6)...), empty.read(), "the first tail is sent what the stream holds, from its start")
	assert.Empty(t, empty.healed)
	assert.Empty(t, trimmed.healed)
	assert.Zero(t, r.spy.healReads(), "a zero cursor never reads the store")
	_ = ps
}

// An entry with no prev (a pump that could not know) is not known: the
// store is asked for the rows between the cursor and it, and a hole found
// there is healed; with no hole nothing is sent twice.
func orderingNoPrev(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(3)
	key := domain.OutboxStreamKey("s1", r.root.ID)
	rows, err := r.coord.StreamBacklog(context.Background(), domain.StreamQuery{Session: "s1"})
	require.NoError(t, err)
	appendBare := func(e domain.StreamEntry) {
		id := domain.StreamEntryID(e.Pos)
		f := domain.StreamFields(e)
		delete(f, domain.StreamFieldPrev)
		_, err := r.eph.AppendStream(context.Background(), key, &id, f, domain.AppendOpts{TTL: r.ttl}, r.clock.Now())
		require.NoError(t, err)
	}
	appendBare(rows[0])
	appendBare(rows[2]) // rows[1] never reached the stream
	tl := r.open(healAlice, domain.StreamEntryID(ps[0]))
	assert.Equal(t, frames(ps[1:], names(2, 3)...), tl.read(), "the hole the store shows, healed")
	require.Len(t, tl.healed, 1)
	assert.Equal(t, 1, tl.healed[0].Count)

	again := r.open(healAlice, domain.StreamEntryID(ps[1]))
	before := r.spy.healReads()
	assert.Equal(t, frames(ps[2:], "r3"), again.read(), "no hole: the entry once")
	assert.Equal(t, before+1, r.spy.healReads(), "the store was asked")
	require.Len(t, again.healed, 1)
	assert.Zero(t, again.healed[0].Count)
}

// The gap frame is the last resort: the store cannot supply the rows an
// entry's prev names once the session's rows left the kernel's tables (it
// was archived while followed). The tail is told, and goes on.
func orderingTheGap(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(4)
	r.pump(0)
	tl := r.open(healAlice, domain.StreamEntryID(ps[0]))
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	// the stream again holds only the last; the store none, once archived
	ctx := context.Background()
	rows, err := r.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1", Delivered: true, After: ps[2]})
	require.NoError(t, err)
	id := domain.StreamEntryID(ps[3])
	_, err = r.eph.AppendStream(ctx, domain.OutboxStreamKey("s1", r.root.ID), &id, domain.StreamFields(rows[0]), domain.AppendOpts{TTL: r.ttl}, r.clock.Now())
	require.NoError(t, err)
	_, err = r.coord.KillSubtree(ctx, r.root.ID, r.clock.Now())
	require.NoError(t, err)
	snap, err := domain.SessionSnapshotOf(ctx, r.coord, domain.SnapshotQuery{SessionIDs: []string{"s1"}})
	require.NoError(t, err)
	require.NoError(t, r.coord.ArchiveSession(ctx, "s1", domain.SessionArchive{Ref: "art", Size: 1, Head: snap.Head, At: r.clock.Now()}))

	got := tl.read()
	assert.Equal(t, []string{"gap  {\"first\":\"" + id.String() + "\"}", frames(ps[3:], "r4")[0]}, got)
	require.Len(t, tl.healed, 1)
	require.NotNil(t, tl.healed[0].Gap)
	assert.Equal(t, id, *tl.healed[0].Gap)
	assert.Equal(t, domain.StreamEntryID(ps[0]), tl.healed[0].To)
}

// A row addressed to one participant in the healed range is judged exactly
// as on the stream: sent to that participant, hidden from another, and the
// cursor past it for both.
func orderingAddressed(t *testing.T, eph healEph) {
	r := rig(t, eph)
	first := r.replies(1)
	toAlice := r.reply("psst", domain.ForParticipant("p-alice"))
	r.pump(0)
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	alice := r.open(healAlice, domain.StreamEntryID(first[0]))
	bob := r.open(healBob, domain.StreamEntryID(first[0]))
	assert.Equal(t, []string{"reply " + domain.StreamEntryID(toAlice).String() + ` {"text":"psst"}`}, alice.read())
	assert.Empty(t, bob.read(), "hidden from bob")
	assert.Equal(t, domain.StreamEntryID(toAlice), alice.cur.Outbox)
	assert.Equal(t, domain.StreamEntryID(toAlice), bob.cur.Outbox, "the cursor past it for both")
	require.Len(t, bob.healed, 1)
	assert.Equal(t, 1, bob.healed[0].Count, "a hidden row is read and counted")

	all := r.reply("both", domain.ForAll)
	r.pump(0)
	assert.Equal(t, frames([]int64{all}, "both"), alice.read())
	assert.Equal(t, frames([]int64{all}, "both"), bob.read(), "the next entry's prev is bob's cursor: no hole")
	assert.Len(t, bob.healed, 1)
}

// A heal longer than one page reads the store a page at a time
// (usecase.TailHealPage): each page's frames are handed out before the
// next page is read, in order, the store called once per page.
func orderingPaged(t *testing.T, eph healEph) {
	r := rig(t, eph)
	first := r.replies(1)
	r.pump(0)
	n := 2*usecase.TailHealPage + 50
	ps := r.replies(n)
	r.pump(0)
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	tl := r.open(healAlice, domain.StreamEntryID(first[0]))

	var got []string
	for page := 1; page <= 3; page++ {
		fs, err := r.tail.Read(context.Background(), &tl.c, r.root, &tl.cur, false)
		require.NoError(t, err)
		assert.Equal(t, page, r.spy.healReads(), "one store read a page")
		want := usecase.TailHealPage
		if page == 3 {
			want = 50
		}
		require.Len(t, fs, want, "page %d", page)
		for _, f := range fs {
			got = append(got, f.Event+" "+f.ID+" "+f.Data)
		}
	}
	assert.Equal(t, frames(ps, names(2, n+1)...), got, "in order")
	require.Len(t, tl.cur.Healed, 1)
	assert.Equal(t, n, tl.cur.Healed[0].Count)
	assert.Equal(t, 3, r.spy.healReads())
}

// A healed frame is byte for byte the frame the stream gives for the same
// row: the row's fields are the ones the pump writes.
func orderingByteForByte(t *testing.T, eph healEph) {
	r := rig(t, eph)
	first := r.replies(1)
	r.pump(0)
	r.reply(`a \"quoted\" line`, domain.ForParticipant("p-alice"))
	r.reply("for all", domain.ForAll)
	r.pump(0)
	fromStream := r.open(healAlice, domain.StreamEntryID(first[0]))
	streamed := fromStream.read()
	require.Len(t, streamed, 2)
	require.Empty(t, fromStream.healed, "read from the stream")

	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	healed := r.open(healAlice, domain.StreamEntryID(first[0]))
	assert.Equal(t, streamed, healed.read())
	require.Len(t, healed.healed, 1)
}

// A cursor at the end of a stream that expired heals nothing and sends
// nothing; the next entry is the first frame.
func orderingUpToDate(t *testing.T, eph healEph) {
	r := rig(t, eph)
	ps := r.replies(2)
	r.pump(0)
	require.NoError(t, r.eph.Del(context.Background(), domain.OutboxStreamKey("s1", r.root.ID)))
	tl := r.open(healAlice, domain.StreamEntryID(ps[1]))
	assert.Empty(t, tl.read())
	require.Len(t, tl.healed, 1)
	assert.Zero(t, tl.healed[0].Count)
	next := r.reply("r3", domain.ForAll)
	r.pump(0)
	assert.Equal(t, frames([]int64{next}, "r3"), tl.read())
}
