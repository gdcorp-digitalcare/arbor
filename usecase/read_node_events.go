package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Bounds on a node events read.
const (
	DefaultNodeEventsLimit = 200
	MaxNodeEventsLimit     = 1000
)

// ReadNodeEvents reads one node's rolling window of events (what it
// claimed, held, ran and let go: domain.NodeEvent) from the ephemeral
// store, oldest first. The window is short and advisory; an operator's view
// that the edge admits by coarse scope.
type ReadNodeEvents struct {
	Streams domain.EphemeralStore
	Clock   domain.Clock
}

// ReadNodeEventsQuery picks the events: with After empty the newest Limit,
// otherwise up to Limit after that stream id. Wait blocks until at least one
// event lands after After (or ctx ends); it needs After. Window names the
// window read (domain.NodeWindowKey): "" or events, the node's events;
// notices, its notices. A cursor is a cursor of its window.
type ReadNodeEventsQuery struct {
	Node   string
	Window string
	After  string
	Limit  int // 0 = DefaultNodeEventsLimit
	Wait   bool
}

// NodeEventEntry is one event with its stream id, the cursor a reader
// resumes after.
type NodeEventEntry struct {
	ID domain.StreamID
	domain.NodeEvent
}

// ReadNodeEventsResult is the events read and the cursor for the next read:
// the last event's id, or After when nothing came ("0-0" when the window
// is empty and no cursor was given, so the next read takes everything).
type ReadNodeEventsResult struct {
	Events []NodeEventEntry
	Next   string
}

// Do runs the query.
func (u ReadNodeEvents) Do(ctx context.Context, q ReadNodeEventsQuery) (ReadNodeEventsResult, error) {
	if q.Node == "" {
		return ReadNodeEventsResult{}, domain.Invalid("a node id is required", domain.FieldDetail("node", "required", "the node whose events to read"))
	}
	key, ok := domain.NodeWindowKey(q.Node, q.Window)
	if !ok {
		return ReadNodeEventsResult{}, domain.Invalid("unknown window", domain.FieldDetail("window", "enum", domain.NodeWindowEvents+" or "+domain.NodeWindowNotices))
	}
	if q.Limit == 0 {
		q.Limit = DefaultNodeEventsLimit
	}
	if q.Limit < 0 || q.Limit > MaxNodeEventsLimit {
		return ReadNodeEventsResult{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "between 1 and 1000"))
	}
	var after domain.StreamID
	if q.After != "" {
		id, err := domain.ParseStreamID(q.After)
		if err != nil {
			return ReadNodeEventsResult{}, domain.Invalid("after is not a stream id", domain.FieldDetail("after", "format.stream_id", q.After))
		}
		after = id
	}
	var entries []domain.Entry
	if q.After != "" {
		b, err := u.Streams.ReadStreams(ctx, []domain.StreamRead{{Key: key, After: after}}, q.Limit, q.Wait, u.Clock.Now())
		if err != nil {
			return ReadNodeEventsResult{}, err
		}
		if len(b) > 0 {
			entries = b[0].Entries
		}
	} else {
		// The newest Limit: the window is bounded, so read it through and
		// keep the tail.
		cursor := domain.StreamID{}
		for {
			b, err := u.Streams.ReadStreams(ctx, []domain.StreamRead{{Key: key, After: cursor}}, MaxNodeEventsLimit, false, u.Clock.Now())
			if err != nil {
				return ReadNodeEventsResult{}, err
			}
			if len(b) == 0 || len(b[0].Entries) == 0 {
				break
			}
			entries = append(entries, b[0].Entries...)
			if len(entries) > q.Limit {
				entries = entries[len(entries)-q.Limit:]
			}
			cursor = b[0].Entries[len(b[0].Entries)-1].ID
			if len(b[0].Entries) < MaxNodeEventsLimit {
				break
			}
		}
	}

	res := ReadNodeEventsResult{Events: make([]NodeEventEntry, 0, len(entries)), Next: after.String()}
	for _, e := range entries {
		res.Events = append(res.Events, NodeEventEntry{ID: e.ID, NodeEvent: domain.NodeEventOf(q.Node, e.Fields)})
	}
	if len(entries) > 0 {
		res.Next = entries[len(entries)-1].ID.String()
	}
	return res, nil
}
