package arbor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Defaults for the node event window (Config.NodeEvents*).
const (
	DefaultNodeEventsMaxLen = 500
	DefaultNodeEventsTTL    = time.Hour
)

// nodeEventPending bounds the events waiting for the stream: past it the
// oldest are dropped, so a stalled store costs memory once and never blocks
// the node. A drop is counted (arbor.runtime.node_events.dropped, by window)
// and the first of a run warns.
const nodeEventPending = 1024

// eventAppender is the slice of the ephemeral store the window writes; any
// domain.EphemeralStore satisfies it.
type eventAppender interface {
	AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error)
}

// nodeEventStream is the node's runtime.Activity: every event lands in the
// node's rolling window (domain.NodeEventsKey), and a notice
// (domain.NodeEventNotice) in the notices' window beside it
// (domain.NodeNoticesKey), each trimmed to MaxLen and expiring after TTL, so
// a run of notices never pushes another kind of event out. Emit only
// queues, a queue per window each bounded on its own; one writer goroutine,
// started when there is something to write and gone when both queues are
// empty, appends each window's in order. Append failures are logged at
// Debug and dropped: the window is a view, not a record.
type nodeEventStream struct {
	store   eventAppender
	key     domain.Key
	notices domain.Key
	opts    domain.AppendOpts
	logger  *slog.Logger
	metrics *telemetry.Metrics // the dropped events' counter; nil counts nothing

	mu      sync.Mutex
	queue   []queuedEvent // for key
	nqueue  []queuedEvent // for notices
	writing bool
	drained *sync.Cond // signalled when the writer goes idle
	// dropping says a run of drops is under way, per window: its first
	// drop warned, and the writer's next drain ends it (write)
	dropping, ndropping bool
}

type queuedEvent struct {
	ctx context.Context
	e   domain.NodeEvent
}

func newNodeEventStream(store eventAppender, nodeID string, maxLen int, ttl time.Duration, logger *slog.Logger, metrics *telemetry.Metrics) *nodeEventStream {
	if maxLen <= 0 {
		maxLen = DefaultNodeEventsMaxLen
	}
	if ttl <= 0 {
		ttl = DefaultNodeEventsTTL
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s := &nodeEventStream{store: store, key: domain.NodeEventsKey(nodeID), notices: domain.NodeNoticesKey(nodeID), opts: domain.AppendOpts{MaxLen: maxLen, TTL: ttl}, logger: logger, metrics: metrics}
	s.drained = sync.NewCond(&s.mu)
	return s
}

// Emit queues e for its window and returns at once.
func (s *nodeEventStream) Emit(ctx context.Context, e domain.NodeEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, dropping, window := &s.queue, &s.dropping, telemetry.NodeEventsWindowEvents
	if e.Kind == domain.NodeEventNotice {
		q, dropping, window = &s.nqueue, &s.ndropping, telemetry.NodeEventsWindowNotices
	}
	if len(*q) >= nodeEventPending {
		// the oldest goes: counted, and the first of a run says so, since
		// a reader of the window cannot tell a gap from a quiet node
		*q = (*q)[1:]
		s.metrics.NodeEventsDropped(ctx, window)
		if !*dropping {
			*dropping = true
			s.logger.WarnContext(ctx, "node events dropped: the window's queue is full, the oldest go first",
				slog.String(string(telemetry.KeyNodeEventsWindow), window), slog.Int("pending", nodeEventPending))
		}
	}
	*q = append(*q, queuedEvent{ctx: context.WithoutCancel(ctx), e: e})
	if !s.writing {
		s.writing = true
		go s.write()
	}
}

// write appends queued events until both queues are empty.
func (s *nodeEventStream) write() {
	for {
		s.mu.Lock()
		batch, notices := s.queue, s.nqueue
		s.queue, s.nqueue = nil, nil
		if len(batch) == 0 && len(notices) == 0 {
			s.writing = false
			s.dropping, s.ndropping = false, false // drained: a run of drops is over
			s.drained.Broadcast()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		s.append(s.key, batch)
		s.append(s.notices, notices)
	}
}

// append writes one window's batch in order.
func (s *nodeEventStream) append(key domain.Key, batch []queuedEvent) {
	for _, q := range batch {
		// The event's own time is the TTL's now: the clock stays injected.
		if _, err := s.store.AppendStream(q.ctx, key, nil, q.e.StreamFields(), s.opts, q.e.At); err != nil {
			s.logger.DebugContext(q.ctx, "node event dropped", slog.String("kind", q.e.Kind), slog.Any("error", err))
		}
	}
}

// Flush is flush, for runtime.ActivityFlusher.
func (s *nodeEventStream) Flush() { s.flush() }

// flush blocks until everything emitted so far has been written.
func (s *nodeEventStream) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.writing {
		s.drained.Wait()
	}
}
