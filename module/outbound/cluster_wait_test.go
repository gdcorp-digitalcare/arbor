package outbound_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/store/memory"
)

// slotted is the memory store as a Redis cluster serves streams: a read
// whose keys belong to more than one session is refused with CROSSSLOT, as
// store/redis reports it (internal.store, the reply's word in the details).
// It records the sessions of every blocking read.
type slotted struct {
	*memory.EphemeralStore
	mu      sync.Mutex
	refused int
	blocked [][]string
}

func (s *slotted) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	sessions := map[string]bool{}
	var names []string
	for _, r := range reads {
		if !sessions[r.Key.Session] {
			sessions[r.Key.Session] = true
			names = append(names, r.Key.Session)
		}
	}
	s.mu.Lock()
	if block {
		s.blocked = append(s.blocked, names)
	}
	if len(sessions) > 1 {
		s.refused++
		s.mu.Unlock()
		return nil, &domain.Error{Code: "internal.store", Reason: "ephemeral store: the server replied CROSSSLOT: xread (injected)",
			Details: []domain.Detail{domain.FieldDetail("reply", "crossslot", "the server refused the call")}}
	}
	s.mu.Unlock()
	return s.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

func (s *slotted) refusals() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// never is a delivery loop's timer that never fires: only an append or a
// Kick ends a wait, so a delivery the poll would make never happens.
func never(time.Duration) <-chan time.Time { return nil }

func (f *fixture) openSession(t *testing.T, id string) {
	t.Helper()
	r := module.SessionRef{ID: id, App: "support", Revision: 1}
	require.NoError(t, f.m.SessionOpening(context.Background(), r, decl(t, webhook("https://hooks.example/arbor"))))
}

func (f *fixture) emitTo(t *testing.T, session string, pos int64) {
	t.Helper()
	id := domain.StreamEntryID(pos)
	_, err := f.streams.AppendStream(context.Background(), domain.OutboxStreamKey(session, "a-front"), &id,
		domain.StreamFields(domain.StreamEntry{SessionID: session, Stream: "a-front", Pos: pos, Kind: "reply", Payload: json.RawMessage(`"hi"`), CreatedAt: t0}),
		domain.AppendOpts{}, f.clock.Now())
	require.NoError(t, err)
}

func (f *fixture) delivered(session string) int {
	n := 0
	for _, r := range f.tr.requests() {
		var b struct{ Session string }
		if json.Unmarshal([]byte(r.body), &b) == nil && b.Session == session {
			n++
		}
	}
	return n
}

// On a Redis cluster a blocked read across two sessions is refused
// (CROSSSLOT): the loop then waits on each session with a read of its own,
// for the module's life, so an append to any session's stream wakes it and
// nothing waits for the poll (here a timer that never fires).
func TestOnAClusterTheLoopWaitsOnEachSessionApart(t *testing.T) {
	f := newFixture(t)
	streams := &slotted{EphemeralStore: f.streams}
	f.m = f.build(t, func(d *outbound.Deps) { d.Streams = streams; d.After = never })
	f.openSession(t, "s1")
	f.openSession(t, "s2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	defer func() { cancel(); <-done }()

	for i, s := range []string{"s1", "s2", "s2", "s1"} {
		key := domain.OutboxStreamKey(s, "a-front")
		select {
		case <-f.streams.Waiting(key):
		case <-time.After(10 * time.Second):
			t.Fatalf("append %d: no read waits on %s's stream", i, s)
		}
		want := f.delivered(s) + 1
		f.emitTo(t, s, int64(10+i))
		require.Eventually(t, func() bool { return f.delivered(s) == want }, 10*time.Second, time.Millisecond, "append %d to %s", i, s)
	}
	assert.Equal(t, 1, streams.refusals(), "refused once: the loop waits apart from then on")
}

// On a store that serves a read across sessions (one server), the loop
// keeps its one blocked read: one connection, whatever the sessions.
func TestOnOneServerTheLoopWaitsWithOneRead(t *testing.T) {
	f := newFixture(t)
	streams := &counting{EphemeralStore: f.streams}
	f.m = f.build(t, func(d *outbound.Deps) { d.Streams = streams; d.After = never })
	f.openSession(t, "s1")
	f.openSession(t, "s2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	defer func() { cancel(); <-done }()

	for i, s := range []string{"s1", "s2"} {
		select {
		case <-f.streams.Waiting(domain.OutboxStreamKey(s, "a-front")):
		case <-time.After(10 * time.Second):
			t.Fatalf("no read waits on %s's stream", s)
		}
		f.emitTo(t, s, int64(10+i))
		require.Eventually(t, func() bool { return f.delivered(s) == 1 }, 10*time.Second, time.Millisecond)
	}
	for _, b := range streams.blockedReads() {
		assert.ElementsMatch(t, []string{"s1", "s2"}, b, "every wait is one read of both sessions")
	}
}

// counting is the memory store with the sessions of every blocking read
// recorded.
type counting struct {
	*memory.EphemeralStore
	mu      sync.Mutex
	blocked [][]string
}

func (s *counting) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	if block {
		seen := map[string]bool{}
		var names []string
		for _, r := range reads {
			if !seen[r.Key.Session] {
				seen[r.Key.Session] = true
				names = append(names, r.Key.Session)
			}
		}
		s.mu.Lock()
		s.blocked = append(s.blocked, names)
		s.mu.Unlock()
	}
	return s.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

func (s *counting) blockedReads() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.blocked...)
}

// Past WaitSessions the sessions waited on apart are the ones whose
// streams carried entries most recently (a session never read last, then
// by id); the rest are delivered at the next pass, at most Poll late.
func TestTheSessionsWaitedOnApartAreTheMostRecent(t *testing.T) {
	f := newFixture(t, func(d *outbound.Deps) { d.WaitSessions = 2 })
	for _, s := range []string{"s1", "s2", "s3", "s4"} {
		f.openSession(t, s)
	}
	f.emitTo(t, "s3", 5)
	f.pass(t)
	f.clock.Advance(time.Second)
	f.emitTo(t, "s1", 5)
	f.pass(t)

	reads, _ := f.m.Pass(context.Background())
	require.Len(t, reads, 4)
	var got []string
	for _, g := range f.m.WaitSetForTest(reads) {
		require.Len(t, g, 1)
		got = append(got, g[0].Key.Session)
	}
	assert.Equal(t, []string{"s1", "s3"}, got, "s1's entry is the newest, then s3's; s2 and s4 are past the bound")

	f.m = f.build(t)
	reads, _ = f.m.Pass(context.Background())
	assert.Len(t, f.m.WaitSetForTest(reads), 4, "under the default bound, every session")
}
