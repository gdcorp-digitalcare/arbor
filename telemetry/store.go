package telemetry

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Span is the stored, transport-neutral view of a finished span.
type Span struct {
	TraceID    string
	SpanID     string
	ParentID   string
	Name       string
	Start, End time.Time
	Status     string
	// StatusMessage is the status's description (an error's words; ""
	// unless the status is Error).
	StatusMessage string
	Attributes    map[attribute.Key]string
}

// Attr returns an attribute by key, or "".
func (s Span) Attr(k attribute.Key) string { return s.Attributes[k] }

// Log is the stored view of a log record. Seq is the order Export assigned
// it: monotonic across every record this store has ever exported,
// independent of Time (docs/tasks.md §2 "the log store keeps no arrival
// sequence"). A follower polls by Seq, never by Time, so a line stamped
// earlier than one already returned but exported after it is still seen.
type Log struct {
	TraceID    string
	SpanID     string
	Time       time.Time
	Seq        int64
	Severity   string
	Body       string
	Attributes map[attribute.Key]string
}

// Attr returns an attribute by key, or "".
func (l Log) Attr(k attribute.Key) string { return l.Attributes[k] }

// Query selects spans or logs. All set fields must match.
type Query struct {
	TraceID    string
	NamePrefix string
	Facet      attribute.Key
	Value      string
}

func (q Query) matchAttrs(attrs map[attribute.Key]string) bool {
	return q.Facet == "" || attrs[q.Facet] == q.Value
}

// Store keeps finished spans and log records in memory. It implements the SDK
// trace and log exporter interfaces so it can sit beside an OTLP exporter.
type Store struct {
	mu      sync.RWMutex
	mem     memory // spans and records by session (storebuckets.go)
	nextSeq int64  // the next Log.Seq Export assigns; monotonic for this store's lifetime
	faults  storeFaults
	now     func() time.Time     // the clock the erased marks are measured by (SetClock)
	erased  map[string]time.Time // session id -> the end of its erased mark (EraseMarkLifeFor(0)), pruned by age alone
}

// NewStore returns a store keeping at most max spans and max records for
// the node (0: MemoryNodeSpans and MemoryNodeLogs); a session and the
// bucket of what has no session are kept to their own caps within it
// (MemorySessionSpans and the rest, storebuckets.go).
func NewStore(max int) *Store { return &Store{mem: newMemory(max)} }

// SetMaxBytes sets the byte ceiling of the spans of sessions (the default is
// MemoryNodeBytes; 0 keeps it) and returns the store; call it before the
// store is written to.
func (s *Store) SetMaxBytes(n int) *Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n > 0 {
		s.mem.bounds.nodeBytes = n
	}
	return s
}

// Held is how many spans and records the store holds now, of sessions and
// of none.
func (s *Store) Held() (spans, logs int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	spans, logs = s.mem.sessionless.spans, s.mem.sessionless.logs
	return spans + s.mem.nodeSpans, logs + s.mem.nodeLogs
}

// scope is the traces (and the buckets whose records of no trace) a query
// can match, from the indexes: its trace id names the trace; a facet of
// session.id names the session's bucket and one of agent.id the buckets that
// hold the agent; a query with none of these (or indexed false: the test's
// full scan) takes everything.
func (m *memory) scope(q Query, indexed bool) (traces []*traceEntry, buckets []*bucket) {
	var bs []*bucket
	switch {
	case indexed && q.TraceID != "":
		if te := m.traceIdx[q.TraceID]; te != nil {
			traces = append(traces, te)
		}
		return traces, nil // a record of no trace has no trace id
	case indexed && q.Facet == KeySessionID && q.Value != "":
		if b := m.sessions[q.Value]; b != nil {
			bs = append(bs, b)
		}
	case indexed && q.Facet == KeyAgentID && q.Value != "":
		bs = m.queryBuckets(TraceQuery{AgentID: q.Value})
	default:
		bs = m.all()
	}
	for _, b := range bs {
		for e := b.traces.Front(); e != nil; e = e.Next() {
			traces = append(traces, e.Value.(*traceEntry))
		}
	}
	return traces, bs
}

// Spans returns spans matching q, oldest first (by arrival).
func (s *Store) Spans(q Query) []Span { return s.spans(q, true) }

func (s *Store) spans(q Query, indexed bool) []Span {
	s.mu.RLock()
	defer s.mu.RUnlock()
	type arrived struct {
		sp  Span
		seq int64
	}
	var got []arrived
	traces, _ := s.mem.scope(q, indexed)
	for _, te := range traces {
		for i, sp := range te.spans {
			if q.TraceID != "" && sp.TraceID != q.TraceID {
				continue
			}
			if q.NamePrefix != "" && !strings.HasPrefix(sp.Name, q.NamePrefix) {
				continue
			}
			if !q.matchAttrs(sp.Attributes) {
				continue
			}
			got = append(got, arrived{sp, te.seqs[i]})
		}
	}
	sort.Slice(got, func(i, j int) bool { return got[i].seq < got[j].seq })
	var out []Span
	for _, g := range got {
		out = append(out, g.sp)
	}
	return out
}

// Logs returns log records matching q, oldest first (by arrival).
func (s *Store) Logs(q Query) []Log { return s.logs(q, true) }

func (s *Store) logs(q Query, indexed bool) []Log {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Log
	keep := func(l Log) {
		if q.TraceID != "" && l.TraceID != q.TraceID {
			return
		}
		if q.NamePrefix != "" && !strings.HasPrefix(l.Body, q.NamePrefix) {
			return
		}
		if !q.matchAttrs(l.Attributes) {
			return
		}
		out = append(out, l)
	}
	traces, bs := s.mem.scope(q, indexed)
	for _, te := range traces {
		for _, l := range te.logs {
			keep(l)
		}
	}
	for _, b := range bs {
		for _, l := range b.loose {
			keep(l)
		}
	}
	sortLogs(out)
	return out
}

// ExportSpans implements sdktrace.SpanExporter (WriteSpans).
func (s *Store) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	return NewTraceExporter(s).ExportSpans(ctx, spans)
}

// Export implements sdklog.Exporter (WriteLogs).
func (s *Store) Export(ctx context.Context, records []sdklog.Record) error {
	return NewTraceExporter(s).Export(ctx, records)
}

// Shutdown implements both exporter interfaces.
func (s *Store) Shutdown(context.Context) error { return nil }

// ForceFlush implements sdklog.Exporter.
func (s *Store) ForceFlush(context.Context) error { return nil }
