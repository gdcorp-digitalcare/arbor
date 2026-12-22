package arbor

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

var tEvents = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

func readWindow(t *testing.T, eph *memory.EphemeralStore, node string, now time.Time) []domain.Entry {
	t.Helper()
	return readKey(t, eph, domain.NodeEventsKey(node), now)
}

func readKey(t *testing.T, eph *memory.EphemeralStore, key domain.Key, now time.Time) []domain.Entry {
	t.Helper()
	b, err := eph.ReadStreams(context.Background(), []domain.StreamRead{{Key: key}}, 10000, false, now)
	require.NoError(t, err)
	if len(b) == 0 {
		return nil
	}
	return b[0].Entries
}

// Events land in the node's window in order, flattened (kind, at, fields),
// trimmed to MaxLen and gone after the TTL measured on the event's time.
func TestNodeEventStreamWritesTheRollingWindow(t *testing.T) {
	eph := memory.NewEphemeralStore()
	s := newNodeEventStream(eph, "n1", 2, time.Minute, nil, nil)
	for i, kind := range []string{domain.NodeEventStart, domain.NodeEventPoll, domain.NodeEventClaim} {
		s.Emit(context.Background(), domain.NodeEvent{At: tEvents.Add(time.Duration(i) * time.Second), Node: "n1", Kind: kind,
			Fields: map[string]string{"agent.id": "a1"}})
	}
	s.flush()

	got := readWindow(t, eph, "n1", tEvents)
	require.Len(t, got, 2, "trimmed to MaxLen")
	assert.Equal(t, map[string]string{"kind": "poll", "at": "2026-10-01T09:00:01Z", "agent.id": "a1"}, got[0].Fields)
	assert.Equal(t, "claim", got[1].Fields["kind"])

	assert.Empty(t, readWindow(t, eph, "n1", tEvents.Add(2*time.Second+time.Minute)), "expired after the TTL")
}

// Notices land in a window of their own, trimmed and expiring as the
// events' is: a flood of them, more than the window holds, pushes no other
// kind of event out of the node's events, and each window keeps its order.
func TestNodeEventStreamKeepsNoticesInTheirOwnWindow(t *testing.T) {
	eph := memory.NewEphemeralStore()
	s := newNodeEventStream(eph, "n1", 3, time.Minute, nil, nil)
	at := func(i int) time.Time { return tEvents.Add(time.Duration(i) * time.Millisecond) }
	s.Emit(context.Background(), domain.NodeEvent{At: at(0), Node: "n1", Kind: domain.NodeEventClaim, Fields: map[string]string{"agent.id": "a1"}})
	for i := 1; i <= 2*nodeEventPending; i++ {
		s.Emit(context.Background(), domain.NodeEvent{At: at(i), Node: "n1", Kind: domain.NodeEventNotice,
			Fields: map[string]string{"agent.id": "a1", domain.NodeFieldOutcome: domain.NoticeResident, domain.NodeFieldCount: strconv.Itoa(i)}})
	}
	s.Emit(context.Background(), domain.NodeEvent{At: at(2*nodeEventPending + 1), Node: "n1", Kind: domain.NodeEventWakeResidents})
	s.flush()

	events := readWindow(t, eph, "n1", tEvents)
	require.Len(t, events, 2, "no notice in the events' window, and none pushed an event out")
	assert.Equal(t, domain.NodeEventClaim, events[0].Fields["kind"])
	assert.Equal(t, domain.NodeEventWakeResidents, events[1].Fields["kind"])

	notices := readKey(t, eph, domain.NodeNoticesKey("n1"), tEvents)
	require.Len(t, notices, 3, "trimmed to MaxLen")
	for i, e := range notices {
		assert.Equal(t, domain.NodeEventNotice, e.Fields["kind"])
		assert.Equal(t, strconv.Itoa(2*nodeEventPending-2+i), e.Fields[domain.NodeFieldCount], "oldest first, the newest kept")
	}
	assert.Empty(t, readKey(t, eph, domain.NodeNoticesKey("n1"), at(2*nodeEventPending).Add(time.Minute)), "expired after the TTL")
}

// blockingAppender holds every append until released, and can fail.
type blockingAppender struct {
	release chan struct{}
	mu      sync.Mutex
	n       int
	fail    bool
}

func (b *blockingAppender) AppendStream(context.Context, domain.Key, *domain.StreamID, map[string]string, domain.AppendOpts, time.Time) (domain.StreamID, error) {
	<-b.release
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	if b.fail {
		return domain.StreamID{}, errors.New("store down")
	}
	return domain.StreamID{Major: int64(b.n)}, nil
}

// Emit never waits on the store: a stuck append leaves the caller free,
// and what queues up past the bound drops oldest first. Failed appends are
// dropped, not retried.
func TestNodeEventStreamNeverBlocksTheCaller(t *testing.T) {
	b := &blockingAppender{release: make(chan struct{}), fail: true}
	s := newNodeEventStream(b, "n1", 0, 0, nil, nil)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 3*nodeEventPending; i++ {
			s.Emit(context.Background(), domain.NodeEvent{At: tEvents, Kind: domain.NodeEventPoll})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Emit blocked on a stuck store")
	}
	close(b.release)
	s.flush()
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.LessOrEqual(t, b.n, 2*nodeEventPending, "bounded: the batch in flight plus a full queue, never all of them")
	assert.Positive(t, b.n)
}

// heldAppender holds every append until released and says when the writer
// has entered one, so a test knows the batch in flight left the queue.
type heldAppender struct {
	entered chan struct{}
	release chan struct{}
}

func (h *heldAppender) AppendStream(context.Context, domain.Key, *domain.StreamID, map[string]string, domain.AppendOpts, time.Time) (domain.StreamID, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-h.release
	return domain.StreamID{}, nil
}

// An event dropped because its window's queue is full is not silent: it is
// counted, by window (arbor.runtime.node_events.dropped), and the first of a
// run of drops logs one warning; the run ends when the queue next drains,
// so the next run warns again.
func TestADroppedNodeEventIsCountedAndARunOfThemWarnsOnce(t *testing.T) {
	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "t", InMemory: true})
	require.NoError(t, err)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := &heldAppender{entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := newNodeEventStream(h, "n1", 0, 0, logger, tel.Instruments())
	ev := domain.NodeEvent{At: tEvents, Kind: domain.NodeEventPoll}
	dropped := func() float64 {
		ms, err := tel.Metrics(ctx)
		require.NoError(t, err)
		for _, m := range ms {
			if m.Name == telemetry.MetricRuntimeNodeEventsDropped && m.Attributes[string(telemetry.KeyNodeEventsWindow)] == telemetry.NodeEventsWindowEvents {
				return m.Value
			}
		}
		return 0
	}

	s.Emit(ctx, ev) // the writer takes it and holds in its append
	select {
	case <-h.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer never appended")
	}
	for range nodeEventPending + 2 { // a full queue, then two more: two dropped
		s.Emit(ctx, ev)
	}
	assert.Equal(t, 2.0, dropped(), "each dropped event is counted")
	assert.Equal(t, 1, strings.Count(logs.String(), "node events dropped"), "one warning for the run")

	close(h.release)
	s.flush() // the queue drains: the run is over
	h.release = make(chan struct{})
	h.entered = make(chan struct{}, 1)
	s.Emit(ctx, ev)
	select {
	case <-h.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer never appended")
	}
	for range nodeEventPending + 1 {
		s.Emit(ctx, ev)
	}
	close(h.release)
	s.flush()
	assert.Equal(t, 3.0, dropped())
	assert.Equal(t, 2, strings.Count(logs.String(), "node events dropped"), "a new run warns again")
}
