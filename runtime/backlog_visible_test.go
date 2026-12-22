package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The sweep keeps what its backlog read found on the reflection: the rows
// older than the repump age, the oldest, and the session, as the read
// found them before the repump. A sweep that finds none clears it. The
// read is the sweep's own: the account adds no store call.
func TestTheSweepPutsTheBacklogOnTheReflection(t *testing.T) {
	h, _ := newActivityHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.eph.Unavailable(true)
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.turnEnds, "turn end")
	require.Len(t, h.unpumped(), 1, "the append failed: the reply waits")
	created := h.unpumped()[0].CreatedAt
	assert.Nil(t, h.node.Reflection().Backlog, "no sweep yet")

	h.node.Sweep()
	assert.Nil(t, h.node.Reflection().Backlog, "younger than the repump age: the sweep's read does not count it")

	h.clock.Advance(2 * time.Minute)
	swept := h.clock.Now()
	h.node.Sweep() // the store is still down: the repump fails, the row stays
	b := h.node.Reflection().Backlog
	require.NotNil(t, b)
	assert.Equal(t, &domain.NodeBacklog{SweptAt: swept, OlderThan: swept.Add(-time.Minute), Rows: 1, OldestAt: created,
		Sessions: []domain.NodeBacklogSession{{SessionID: f.session.ID, Rows: 1, OldestAt: created}}}, b)

	h.eph.Unavailable(false)
	h.clock.Advance(time.Second)
	h.node.Sweep() // read before its repump: the row is still counted, then delivered
	require.NotNil(t, h.node.Reflection().Backlog)
	assert.Empty(t, h.unpumped())
	h.node.Sweep()
	assert.Nil(t, h.node.Reflection().Backlog, "a sweep that found none clears it")
}

// A failed append on a binding is a pump_failed event: the stream's
// session and actor, the row's position, the stage and the error's code,
// never its text. The turn's own events still follow it.
func TestAFailedAppendIsAPumpFailedEvent(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.eph.FailWhen("AppendStream", func(k domain.Key) bool { return k == domain.OutboxStreamKey(f.session.ID, f.root.ID) },
		domain.Unavailable("the words of the failure", nil))
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.turnEnds, "turn end")
	h.node.FlushEvents()

	failed := rec.of(domain.NodeEventPumpFailed)
	require.Len(t, failed, 1)
	at := h.clock.Now().UTC().Format(time.RFC3339Nano)
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, "position": itoa(h.unpumped()[0].Pos),
		"stage": "append", "code": "unavailable", "count": "1", "first": at, "last": at}, failed[0].Fields)
	assert.Empty(t, rec.of(domain.NodeEventPump), "nothing appended")
}

// A failed delivery mark after the append is a pump_failed event of the
// mark stage.
func TestAFailedMarkIsAPumpFailedEvent(t *testing.T) {
	h, fs := newFaultHarness(t, nil)
	rec := &recordingActivity{}
	h.node.d.Activity = rec
	f := bootedForest(h, exposed())
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	fs.arm("MarkDelivered", failError)
	h.post(f, "hi", h.clock.Now())
	failedWith(t, fs, "MarkDelivered")
	recv(t, h.turnEnds, "turn end")
	h.node.FlushEvents()

	failed := rec.of(domain.NodeEventPumpFailed)
	require.Len(t, failed, 1)
	assert.Equal(t, "mark", failed[0].Fields["stage"])
	assert.Equal(t, "unavailable", failed[0].Fields["code"])
	assert.Equal(t, itoa(h.unpumped()[0].Pos), failed[0].Fields["position"])
	assert.Equal(t, f.root.ID, failed[0].Fields[agentKey])
}

// Two failures of one stream at one stage with nothing between them are
// one event that counts them; the sweep's own event ends a run, so each
// failed repump after it is its own.
func TestPumpFailuresInARowCoalesce(t *testing.T) {
	h, rec := newActivityHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	key := domain.OutboxStreamKey(f.session.ID, f.root.ID)
	entries := []domain.StreamEntry{
		{Binding: domain.StreamBindingID(f.root.ID), SessionID: f.session.ID, Stream: f.root.ID, Pos: 41, Kind: "reply", CreatedAt: h.clock.Now()},
	}
	only := func(k domain.Key) bool { return k == key }
	h.eph.FailWhen("AppendStream", only, nil)
	h.eph.FailWhen("AppendStream", only, nil)
	h.node.deliver(h.ctx, entries, "")
	h.node.deliver(h.ctx, entries, "")
	h.node.FlushEvents()
	failed := rec.of(domain.NodeEventPumpFailed)
	require.Len(t, failed, 1)
	assert.Equal(t, "2", failed[0].Fields["count"])
	assert.Equal(t, "41", failed[0].Fields["position"])
}

// Event is how the node's collaborators (the edge's tails) write into its
// window: stamped by the node's clock with its id, written after the run
// of like events counted so far, so the window keeps the order things
// happened in.
func TestEventWritesIntoTheNodesWindowInOrder(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	h.start()
	h.node.coalesce(domain.NodeEventNotice, "k", map[string]string{"outcome": "resident"})
	h.node.Event(domain.NodeEventTailGap, map[string]string{"session.id": "s1", "agent.id": "a1", "cursor": "3-0", "stream_first": "5-0"})
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventNotice, domain.NodeEventTailGap}, rec.kinds())
	gap := rec.of(domain.NodeEventTailGap)[0]
	assert.Equal(t, nodeA, gap.Node)
	assert.True(t, gap.At.Equal(h.clock.Now()))
	assert.Equal(t, "5-0", gap.Fields["stream_first"])
}

// The reflection carries the edge's count of the follows open now, read
// when the reflection is.
func TestTheReflectionCarriesTheFollowersOpenNow(t *testing.T) {
	open := &domain.NodeFollowers{Outbox: 2, Ledger: 1}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Followers = func() *domain.NodeFollowers { return open } })
	h.start()
	assert.Equal(t, open, h.node.Reflection().Followers)
	none := newHarness(t, nil)
	none.start()
	assert.Nil(t, none.node.Reflection().Followers, "an edge that keeps no account: none")
}

// The reflection carries the activity books' figures (the root's
// ActivityBooks.Reflect), read when the reflection is.
func TestTheReflectionCarriesTheBooks(t *testing.T) {
	books := &domain.NodeBooks{Held: 3, Bytes: 4 << 20, Evictions: 2, Oversized: 1, Budget: 256 << 20, Restarts: 1,
		Rebuilds: domain.NodeBookRebuilds{Inconsistent: 1}, Reference: domain.NodeBookReference{Grades: 2}}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Books = func() *domain.NodeBooks { return books } })
	h.start()
	assert.Equal(t, books, h.node.Reflection().Books)
	none := newHarness(t, nil)
	none.start()
	assert.Nil(t, none.node.Reflection().Books, "a node that keeps no books: none")
}
