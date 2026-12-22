package telemetry

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// LeafCallThreshold is how long a store call (SpanEphemeralCall,
// SpanStoreQuery) runs before the fleet's trace store keeps its span:
// ST-9's soak, 2026-12-13: ~15 ephemeral calls and ~8 store queries a turn,
// 62% of a turn's entries; the threshold keeps the slow ones a reader looks
// for.
const LeafCallThreshold = 10 * time.Millisecond

// SpanHTTPPrefix begins the name of an HTTP request's server span
// (arbor.http.<route>, the edge's).
const SpanHTTPPrefix = "arbor.http."

// What a parent says it was left without: the calls of each kind the fleet's
// trace store did not keep under it and their summed duration in
// milliseconds, stamped on the parent when it is written (TraceFilter).
const (
	KeyTraceDroppedEphemeralCalls attribute.Key = "arbor.trace.dropped.ephemeral_calls"
	KeyTraceDroppedEphemeralMs    attribute.Key = "arbor.trace.dropped.ephemeral_ms"
	KeyTraceDroppedStoreQueries   attribute.Key = "arbor.trace.dropped.store_queries"
	KeyTraceDroppedStoreMs        attribute.Key = "arbor.trace.dropped.store_ms"
)

// The filter's memory is bounded: the parents a kept span has named and the
// dropped calls' tallies of parents not yet written, each evicting the
// oldest past its cap.
const (
	filterParentsCap = 8192
	filterTalliesCap = 4096
)

// TraceFilter is a TraceWriter in front of the fleet's trace store that
// keeps what a person reads a trace for (docs/bugs.md K-84); only the fleet
// store is written through it, the node's memory and the OTLP exporter see
// every span.
//
//   - An HTTP request's span (SpanHTTPPrefix) is kept when the node failed
//     (status 500 or more, whoever the caller, an authentication that could
//     not run included), and when it refused an authenticated caller (400
//     to 499, KeyIdentityAuthenticated), so a trace id handed out in an
//     error envelope resolves; a refusal of a caller with no verified
//     credential is never written, so nobody can fill the store from
//     outside.
//   - A store call's span (SpanEphemeralCall, SpanStoreQuery) is kept only
//     when it failed or ran at least LeafCallThreshold.
//   - A span that a kept span names as its parent is always kept, so no
//     kept span is left without its parent: the calls are leaves, and this
//     holds that if one ever has a child.
//   - The parent of dropped calls, when written, carries their count and
//     summed duration by kind (the KeyTraceDropped keys).
//
// Spans arrive in the order they ended, children before their parent, so
// one pass decides each span knowing its kept children, in the batch or in
// an earlier one (the parents of kept spans are remembered, bounded). What a
// reader may miss: a call that ends after its parent was exported adds
// nothing to that parent's counts, and a child that ended after its parent
// in the same or a later batch cannot save the parent; and the memory is
// bounded, so a parent written after more than the caps' worth of other
// spans loses its tally and a kept child's parent no longer remembered is
// dropped if it is a call or a request.
type TraceFilter struct {
	w TraceWriter

	mu      sync.Mutex
	parents idRing
	tallies map[string]*tally
	order   []string // tallies' keys, oldest first
}

var _ TraceWriter = (*TraceFilter)(nil)

type tally struct{ ephemeral, store droppedKind }

type droppedKind struct {
	n int
	d time.Duration
}

// NewTraceFilter returns the filter writing the spans it keeps into w; logs
// and erasures go through whole.
func NewTraceFilter(w TraceWriter) *TraceFilter {
	return &TraceFilter{w: w, parents: newIDRing(filterParentsCap), tallies: map[string]*tally{}}
}

// WriteSpans implements TraceWriter.
func (f *TraceFilter) WriteSpans(ctx context.Context, spans []Span) error {
	kept := f.filter(spans)
	if len(kept) == 0 {
		return nil
	}
	return f.w.WriteSpans(ctx, kept)
}

// WriteLogs implements TraceWriter.
func (f *TraceFilter) WriteLogs(ctx context.Context, logs []Log) error {
	return f.w.WriteLogs(ctx, logs)
}

// EraseSession implements TraceWriter.
func (f *TraceFilter) EraseSession(ctx context.Context, sessionID string, agentIDs []string) error {
	return f.w.EraseSession(ctx, sessionID, agentIDs)
}

func isLeafCall(name string) bool { return name == SpanEphemeralCall || name == SpanStoreQuery }

func (f *TraceFilter) filter(spans []Span) []Span {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Span, 0, len(spans))
	for _, sp := range spans {
		named := f.parents.has(sp.SpanID)
		keep := true
		switch {
		case named:
		case isLeafCall(sp.Name):
			keep = sp.Status == "Error" || sp.End.Sub(sp.Start) >= LeafCallThreshold
		case strings.HasPrefix(sp.Name, SpanHTTPPrefix):
			keep = keptHTTP(sp)
		}
		if !keep {
			if isLeafCall(sp.Name) && sp.ParentID != "" {
				f.tally(sp)
			}
			f.forget(sp.SpanID)
			continue
		}
		if sp.ParentID != "" {
			f.parents.add(sp.ParentID)
		}
		if t, ok := f.tallies[sp.SpanID]; ok {
			sp = withTally(sp, t)
			f.forget(sp.SpanID)
		}
		out = append(out, sp)
	}
	return out
}

// keptHTTP is whether a request's span is kept: an error response to a
// caller whose credential was verified.
func keptHTTP(sp Span) bool {
	status, err := strconv.Atoi(sp.Attr(KeyHTTPResponseStatus))
	switch {
	case err != nil:
		return false
	case status >= 500:
		return true // the node's own failure, whoever asked: an operator reads these first
	default:
		return status >= 400 && sp.Attr(KeyIdentityAuthenticated) == "true"
	}
}

func (f *TraceFilter) tally(sp Span) {
	t := f.tallies[sp.ParentID]
	if t == nil {
		if len(f.order) >= filterTalliesCap {
			delete(f.tallies, f.order[0])
			f.order = f.order[1:]
		}
		t = &tally{}
		f.tallies[sp.ParentID] = t
		f.order = append(f.order, sp.ParentID)
	}
	k := &t.ephemeral
	if sp.Name == SpanStoreQuery {
		k = &t.store
	}
	k.n++
	k.d += sp.End.Sub(sp.Start)
}

// forget removes the tally of a parent that has been written or dropped.
func (f *TraceFilter) forget(id string) {
	if _, ok := f.tallies[id]; !ok {
		return
	}
	delete(f.tallies, id)
	for i, k := range f.order {
		if k == id {
			f.order = append(f.order[:i], f.order[i+1:]...)
			break
		}
	}
}

// withTally is sp with the dropped calls' counts, on a copy of its
// attributes.
func withTally(sp Span, t *tally) Span {
	attrs := make(map[attribute.Key]string, len(sp.Attributes)+4)
	for k, v := range sp.Attributes {
		attrs[k] = v
	}
	if t.ephemeral.n > 0 {
		attrs[KeyTraceDroppedEphemeralCalls] = strconv.Itoa(t.ephemeral.n)
		attrs[KeyTraceDroppedEphemeralMs] = strconv.FormatInt(t.ephemeral.d.Milliseconds(), 10)
	}
	if t.store.n > 0 {
		attrs[KeyTraceDroppedStoreQueries] = strconv.Itoa(t.store.n)
		attrs[KeyTraceDroppedStoreMs] = strconv.FormatInt(t.store.d.Milliseconds(), 10)
	}
	sp.Attributes = attrs
	return sp
}

// idRing is a set of span ids that remembers the last n added.
type idRing struct {
	set  map[string]int // id -> times held in ring
	ring []string
	next int
	full bool
}

func newIDRing(n int) idRing { return idRing{set: map[string]int{}, ring: make([]string, n)} }

func (r *idRing) has(id string) bool { return r.set[id] > 0 }

func (r *idRing) add(id string) {
	if r.full || r.next < len(r.ring) && r.ring[r.next] != "" {
		old := r.ring[r.next]
		if r.set[old]--; r.set[old] <= 0 {
			delete(r.set, old)
		}
	}
	r.ring[r.next] = id
	r.set[id]++
	r.next++
	if r.next == len(r.ring) {
		r.next, r.full = 0, true
	}
}
