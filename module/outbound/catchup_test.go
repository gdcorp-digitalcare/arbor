package outbound_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
)

// ledger is the root's outbox as the kernel keeps it (outbound.Ledger):
// every entry emitted, whatever the stream still holds.
type ledger struct {
	mu      sync.Mutex
	entries map[string][]domain.Entry // by actor, in position order
	reads   int
	missing bool // the session is not written yet: not_found.session, as the kernel's read answers
}

func (l *ledger) Since(_ context.Context, session, actor string, after int64, limit int) ([]domain.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reads++
	if l.missing {
		return nil, domain.NotFound("session", session)
	}
	var out []domain.Entry
	for _, e := range l.entries[actor] {
		if e.ID.Major > after && session == ref.ID && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

// emitBounded appends to the root's stream bounded at maxLen, as a pump
// with a small OutboxMaxLen does, and to the ledger.
func (f *fixture) emitBounded(t *testing.T, l *ledger, actor string, pos int64, payload string, maxLen int) {
	t.Helper()
	id := domain.StreamEntryID(pos)
	fields := domain.StreamFields(domain.StreamEntry{SessionID: ref.ID, Stream: actor, Pos: pos, Kind: "reply", Payload: json.RawMessage(payload), CreatedAt: t0})
	_, err := f.streams.AppendStream(context.Background(), domain.OutboxStreamKey(ref.ID, actor), &id, fields, domain.AppendOpts{MaxLen: maxLen}, f.clock.Now())
	require.NoError(t, err)
	l.mu.Lock()
	if l.entries == nil {
		l.entries = map[string][]domain.Entry{}
	}
	l.entries[actor] = append(l.entries[actor], domain.Entry{ID: id, Fields: fields})
	l.mu.Unlock()
}

// A slow receiver whose cursor fell behind the stream's bound
// (docs/2026-10-04-design-resource.md §5): the stream trimmed the entries after the
// cursor, and the module, seeing the stream's first entry past the
// cursor's (domain.StreamInfo.First), delivers them from the root's ledger
// (the hook the root hands it) until it reaches the stream again, then
// follows the stream. Nothing is lost, nothing goes twice, and the ledger
// is read only when the stream no longer holds the cursor's next entry.
func TestATrimmedStreamIsCaughtUpFromTheLedger(t *testing.T) {
	l := &ledger{}
	f := newFixture(t, func(d *outbound.Deps) { d.Ledger = l })
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 2)
	f.pass(t)
	require.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))
	reads := l.reads

	f.emitBounded(t, l, "a-front", 4, `"two"`, 2)
	f.pass(t)
	assert.Equal(t, reads, l.reads, "the stream holds the cursor's entry: the ledger is not read")

	// the receiver is away while four more land; the stream keeps two
	for _, p := range []int64{5, 6, 7, 8} {
		f.emitBounded(t, l, "a-front", p, `"more"`, 2)
	}
	for range 4 {
		f.pass(t)
	}
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4", "s1:sms:5", "s1:sms:6", "s1:sms:7", "s1:sms:8"}, keys(f.tr.requests()),
		"5 and 6 from the ledger, 7 and 8 from the stream, each once, in order")
	assert.Equal(t, int64(8), f.cursor(t).Position)
}

// A stream that expired whole (its TTL, a flushed store) holds nothing past
// a closing cursor: before the cursor is done, what the ledger holds past
// it is delivered.
func TestAClosingCursorDeliversWhatTheStreamLost(t *testing.T) {
	l := &ledger{}
	f := newFixture(t, func(d *outbound.Deps) { d.Ledger = l })
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	// written to the ledger, never to the stream (the stream is gone)
	l.mu.Lock()
	id := domain.StreamEntryID(4)
	l.entries["a-front"] = append(l.entries["a-front"], domain.Entry{ID: id,
		Fields: domain.StreamFields(domain.StreamEntry{SessionID: ref.ID, Stream: "a-front", Pos: 4, Kind: "reply", Payload: json.RawMessage(`"last"`), CreatedAt: t0})})
	l.mu.Unlock()
	require.NoError(t, f.streams.Del(context.Background(), domain.OutboxStreamKey(ref.ID, "a-front")))
	require.NoError(t, f.m.SessionClosed(context.Background(), ref))
	f.pass(t)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	assert.True(t, f.cursor(t).Done)
}

// ledgerOnly writes an entry to the ledger alone, as a step whose pump
// failed leaves it (the stream never had it).
func ledgerOnly(l *ledger, actor string, pos int64, payload string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries[actor] = append(l.entries[actor], domain.Entry{ID: domain.StreamEntryID(pos),
		Fields: domain.StreamFields(domain.StreamEntry{SessionID: ref.ID, Stream: actor, Pos: pos, Kind: "reply", Payload: json.RawMessage(payload), CreatedAt: t0})})
}

// A declared target (an ingress's outbound target, its cursor opened at
// position 0 with the session and kept in the module's store) across a
// restart that flushed the stream cache mid-session: what it delivered
// before is not sent again, and what it had not delivered is, each once,
// in order.
func TestADeclaredTargetAcrossAFlushedStream(t *testing.T) {
	// entries pumped but not yet delivered when the node stopped are gone
	// from the stream with it; the first pass after the restart finds the
	// stream quiet and the ledger supplies them (K-15: before, they waited
	// for the session's next entry)
	t.Run("UndeliveredEntriesComeFromTheLedger", func(t *testing.T) {
		l := &ledger{}
		withLedger := func(d *outbound.Deps) { d.Ledger = l }
		f := newFixture(t, withLedger)
		f.open(t, webhook("https://hooks.example/arbor"))
		f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
		f.emitBounded(t, l, "a-front", 4, `"two"`, 0)
		f.pass(t)
		require.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
		f.emitBounded(t, l, "a-front", 5, `"three"`, 0)
		f.emitBounded(t, l, "a-front", 6, `"four"`, 0)

		// the node stops before a pass; its stream cache does not survive
		require.NoError(t, f.streams.Del(context.Background(), domain.OutboxStreamKey(ref.ID, "a-front")))
		f.m = f.build(t, withLedger)
		f.pass(t)
		f.pass(t)
		assert.Equal(t, []string{"s1:sms:3", "s1:sms:4", "s1:sms:5", "s1:sms:6"}, keys(f.tr.requests()),
			"an empty stream and an open cursor: 5 and 6 from the ledger at once")

		f.emitBounded(t, l, "a-front", 7, `"five"`, 0)
		for range 3 {
			f.pass(t)
		}
		assert.Equal(t, []string{"s1:sms:3", "s1:sms:4", "s1:sms:5", "s1:sms:6", "s1:sms:7"}, keys(f.tr.requests()),
			"5 and 6 from the ledger, 7 from the stream; 3 and 4 not again")
		assert.Equal(t, int64(7), f.cursor(t).Position)
	})

	// an entry whose pump failed before the restart is repumped by the
	// sweeper after it, at its own position: it is delivered once, and
	// nothing the target had delivered goes again
	t.Run("ARepumpedEntryIsDeliveredOnce", func(t *testing.T) {
		l := &ledger{}
		withLedger := func(d *outbound.Deps) { d.Ledger = l }
		f := newFixture(t, withLedger)
		f.open(t, webhook("https://hooks.example/arbor"))
		f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
		f.emitBounded(t, l, "a-front", 4, `"two"`, 0)
		f.pass(t)
		require.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
		ledgerOnly(l, "a-front", 5, `"three"`)

		require.NoError(t, f.streams.Del(context.Background(), domain.OutboxStreamKey(ref.ID, "a-front")))
		f.m = f.build(t, withLedger)
		f.pass(t)
		// the sweeper's repump appends it at its position
		id := domain.StreamEntryID(5)
		_, err := f.streams.AppendStream(context.Background(), domain.OutboxStreamKey(ref.ID, "a-front"), &id,
			domain.StreamFields(domain.StreamEntry{SessionID: ref.ID, Stream: "a-front", Pos: 5, Kind: "reply", Payload: json.RawMessage(`"three"`), CreatedAt: t0}),
			domain.AppendOpts{}, f.clock.Now())
		require.NoError(t, err)
		f.emitBounded(t, l, "a-front", 6, `"four"`, 0)
		for range 3 {
			f.pass(t)
		}
		assert.Equal(t, []string{"s1:sms:3", "s1:sms:4", "s1:sms:5", "s1:sms:6"}, keys(f.tr.requests()))
		assert.Equal(t, int64(6), f.cursor(t).Position)
	})
}

// TestAQuietSessionsEntriesArriveAfterAFlushedStream: K-15. Entries pumped
// but not delivered when the node stopped are gone from the stream with
// it; on a session that writes nothing more, the webhook is still owed
// them. Wanted: they arrive within a poll or two of the restart, from the
// ledger, with no new entry to start the catch-up.
func TestAQuietSessionsEntriesArriveAfterAFlushedStream(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	require.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))
	f.emitBounded(t, l, "a-front", 4, `"two"`, 0)

	// the node stops before a pass; its stream cache does not survive it
	require.NoError(t, f.streams.Del(context.Background(), domain.OutboxStreamKey(ref.ID, "a-front")))
	f.m = f.build(t, withLedger)
	// an hour of passes on a session that writes nothing more
	for range 60 {
		f.clock.Advance(time.Minute)
		f.pass(t)
	}
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()), "the entry the restart left undelivered reaches the webhook")
}

// K-15's cost: a quiet cursor reads the ledger once at a position after a
// start, not on every pass.
func TestAQuietCursorReadsTheLedgerOncePerPosition(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	require.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))
	reads := func() int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads }
	before := reads()
	for range 30 {
		f.clock.Advance(time.Minute)
		f.pass(t)
	}
	assert.Equal(t, before+1, reads(), "one ledger read at position 3, then none")

	// a restart reads again, once
	f.m = f.build(t, withLedger)
	for range 30 {
		f.clock.Advance(time.Minute)
		f.pass(t)
	}
	assert.Equal(t, before+2, reads(), "a start checks the position again, once")
	assert.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()), "nothing delivered twice")
}

// K-15, the stream present but missing the in-flight entry: the stream
// still holds what the cursor delivered (its first entry at or before the
// cursor), and the entry past it is only in the ledger. A test of the
// stream's length would take it for caught up.
func TestAQuietCursorWhoseStreamLacksTheInFlightEntryIsCaughtUp(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	require.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))
	ledgerOnly(l, "a-front", 4, `"two"`)

	f.m = f.build(t, withLedger) // a restart; the stream is not flushed
	for range 3 {
		f.clock.Advance(time.Minute)
		f.pass(t)
	}
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	assert.Equal(t, int64(4), f.cursor(t).Position)
}

// K-15's bound: a start with more quiet cursors than a batch catches them
// up over several passes, at most a batch of ledger reads a pass.
func TestQuietCatchUpsAreBoundedPerPass(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	const n = outbound.ReadBatchForTest + 20
	for i := range n {
		r := ref
		r.ID = fmt.Sprintf("s%03d", i)
		require.NoError(t, f.m.SessionOpening(context.Background(), r, decl(t, webhook("https://hooks.example/arbor"))))
	}
	f.m = f.build(t, withLedger)
	reads := func() int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads }
	_, due := f.m.Pass(context.Background())
	assert.Equal(t, outbound.ReadBatchForTest, reads(), "a batch of quiet cursors read the ledger in the first pass")
	assert.Equal(t, f.clock.Now(), due, "the rest are due at once")
	f.m.Pass(context.Background())
	assert.Equal(t, n, reads(), "the rest in the next pass")
	f.m.Pass(context.Background())
	assert.Equal(t, n, reads(), "then none")
}

// K-15's mark is dropped with its cursor: a cursor that finishes (closed
// and drained) or a session deleted leaves nothing behind in the module.
func TestACursorsCatchUpMarkGoesWithIt(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	f.pass(t)
	require.Equal(t, 1, f.m.CheckedForTest(), "the quiet cursor was caught up at its position")
	require.NoError(t, f.m.SessionClosed(context.Background(), ref))
	f.pass(t)
	require.True(t, f.cursor(t).Done)
	assert.Zero(t, f.m.CheckedForTest(), "a finished cursor keeps no mark")

	other := ref
	other.ID = "s2"
	require.NoError(t, f.m.SessionOpening(context.Background(), other, decl(t, webhook("https://hooks.example/arbor"))))
	f.pass(t)
	require.Equal(t, 1, f.m.CheckedForTest())
	require.NoError(t, f.m.SessionDeleted(context.Background(), other))
	assert.Zero(t, f.m.CheckedForTest(), "a deleted session keeps no mark")
}

// 397's regression (main's red at b7fcf06d): a cursor is opened before the
// kernel writes its session (module.SessionOpener), so a pass in between
// reads the ledger of a session that is not there yet (not_found.session).
// That is "nothing yet", not a store failure: the cursor is not held back a
// poll, and its first entry is delivered on the next pass, with no clock
// moved.
func TestAQuietCatchUpBeforeTheSessionIsWrittenHoldsNothingBack(t *testing.T) {
	l := &ledger{missing: true}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.pass(t) // the session's row is not written yet
	require.Equal(t, 1, l.reads)

	l.mu.Lock()
	l.missing = false
	l.mu.Unlock()
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()), "the first entry goes on the next pass, the clock not moved")
}

// 407's bound: a not_found that never ends. A cursor that delivered
// entries of a session now gone (its purge's SessionDeleted missed) is
// dropped at the first quiet read, so its ledger is not read for ever; one
// that delivered nothing goes by the orphan check (OrphanAge).
func TestAQuietCursorOfAGoneSessionIsDropped(t *testing.T) {
	l := &ledger{}
	withLedger := func(d *outbound.Deps) { d.Ledger = l }
	f := newFixture(t, withLedger)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emitBounded(t, l, "a-front", 3, `"one"`, 0)
	f.pass(t)
	require.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))

	l.mu.Lock()
	l.missing = true // purged, the module never told
	l.mu.Unlock()
	f.m = f.build(t, withLedger) // a start: the position is quiet and unchecked
	f.pass(t)
	cs, _, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	assert.Empty(t, cs, "the gone session's cursors are dropped")
	reads := func() int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads }
	before := reads()
	for range 10 {
		f.pass(t)
	}
	assert.Equal(t, before, reads(), "no more ledger reads")
}
