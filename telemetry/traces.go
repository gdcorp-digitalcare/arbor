package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// The trace read (docs/2026-11-10-design-telemetry-read.md §2): what the node's readers
// ask of its finished spans and log records, behind one interface so a
// single node reads its own in-memory store and a fleet reads one shared by
// every node (telemetry/fleet, on the ephemeral store), and a turn another
// node ran reads the same from any node. OpenTelemetry standardizes the
// write; the exporter beside it (OTLP) is untouched.

// TraceQuery selects the spans or the records of a trace, a session or an
// agent: every field set must match, and at least one is set (an empty
// query matches nothing). What the admin traces route, arbor trace and the
// diagnostics views ask.
type TraceQuery struct {
	TraceID   string
	SessionID string // the session.id facet
	AgentID   string // the agent.id facet
}

// IsZero is the query that names nothing.
func (q TraceQuery) IsZero() bool { return q.TraceID == "" && q.SessionID == "" && q.AgentID == "" }

// Matches says whether a span or a record of traceID with attrs is one q selects.
func (q TraceQuery) Matches(traceID string, attrs map[attribute.Key]string) bool {
	if q.IsZero() {
		return false
	}
	return (q.TraceID == "" || traceID == q.TraceID) &&
		(q.SessionID == "" || attrs[KeySessionID] == q.SessionID) &&
		(q.AgentID == "" || attrs[KeyAgentID] == q.AgentID)
}

// SessionLogQuery selects one session's records as LogQuery does, its
// cursor in the reader's own wire form (a SessionLog's ID): opaque to the
// caller, which hands back the last one it saw.
type SessionLogQuery struct {
	SessionID string
	AgentID   string
	MinLevel  string
	After     string
	Limit     int // 0 = DefaultLogLimit, capped at MaxLogLimit
}

// SessionLog is one session's record with its cursor and normalized level.
type SessionLog struct {
	Log
	ID    string // the cursor to read on after this record
	Level string // debug|info|warn|error ("" when the severity is unknown)
}

// ErrLogCursor is a SessionLogQuery's After that is not a cursor of this
// reader (the edge's req.invalid).
var ErrLogCursor = errors.New("not a log cursor of this reader")

// TraceReader reads finished spans and log records. Every implementation
// meets the contract suite (telemetry/telemetrytest.RunTraces):
//
//   - a span or a record carrying a session.id or an agent.id facet, once
//     written, is read by its trace, its session and its agent, every
//     attribute as written, until the store's retention or bound drops it;
//   - spans come oldest first by start (then span id), records in arrival
//     order, and a session's records page forward by cursor without loss
//     or repeat, a record stamped earlier but written later still after the
//     cursor of one already read;
//   - a store that is down fails every read and write and keeps nothing
//     written while down; what it held before is there after.
//
// A store may keep more (the in-memory store keeps a node's spans of no
// session too); a reader never answers what another implementation would
// refuse to hold: no attribute beyond what the span carried. A shared
// store may keep less: the fleet's drops a model call's content
// (ContentAttributes) at its write unless the node keeps it.
type TraceReader interface {
	// TraceSpans are the spans q matches, oldest first by start.
	TraceSpans(ctx context.Context, q TraceQuery) ([]Span, error)
	// TraceLogs are the records q matches, in arrival order.
	TraceLogs(ctx context.Context, q TraceQuery) ([]Log, error)
	// SessionLogs are one session's records, newest last: with no cursor
	// the newest Limit, after one the oldest Limit past it. A malformed
	// cursor is ErrLogCursor.
	SessionLogs(ctx context.Context, q SessionLogQuery) ([]SessionLog, error)
}

// TraceWriter is a trace store's write side: what the node's exporter
// hands it as spans end and records are emitted (TraceExporter), and the
// purge's erase. A store that is down returns an error and keeps none of
// the batch, and erases nothing.
type TraceWriter interface {
	WriteSpans(ctx context.Context, spans []Span) error
	WriteLogs(ctx context.Context, logs []Log) error
	// EraseSession removes every span and record the store holds of a
	// session (its session.id facet) and of its agents (agentIDs, and any
	// agent the store finds on the session's own spans and records): what
	// a purge calls once the kernel's rows are gone. A session the store
	// never held is no error. It first leaves the session's erased mark
	// (EraseMarkLife), before deleting anything; a mark that cannot be
	// written fails the erase with nothing deleted. While the mark lives
	// the store drops every span and record of the session written to it.
	EraseSession(ctx context.Context, sessionID string, agentIDs []string) error
}

// TraceExporter adapts a TraceWriter to the SDK's span and log exporter
// interfaces (Telemetry.ExportTraces batches into it).
type TraceExporter struct {
	w     TraceWriter
	watch *traceWriteWatch // nil: a failure goes back to the SDK as it is
}

// NewTraceExporter returns the exporter writing into w.
func NewTraceExporter(w TraceWriter) *TraceExporter { return &TraceExporter{w: w} }

// ExportSpans implements sdktrace.SpanExporter.
func (e *TraceExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	out := make([]Span, 0, len(spans))
	for _, ro := range spans {
		out = append(out, SpanOf(ro))
	}
	return e.watch.done(ctx, SignalSpans, e.w.WriteSpans(ctx, out))
}

// Export implements sdklog.Exporter.
func (e *TraceExporter) Export(ctx context.Context, records []sdklog.Record) error {
	out := make([]Log, 0, len(records))
	for i := range records {
		out = append(out, LogOf(&records[i]))
	}
	return e.watch.done(ctx, SignalLogs, e.w.WriteLogs(ctx, out))
}

// Shutdown implements both exporter interfaces.
func (e *TraceExporter) Shutdown(context.Context) error { return nil }

// ForceFlush implements sdklog.Exporter.
func (e *TraceExporter) ForceFlush(context.Context) error { return nil }

// SpanOf is the stored view of a finished span.
func SpanOf(ro sdktrace.ReadOnlySpan) Span {
	sp := Span{
		TraceID:       ro.SpanContext().TraceID().String(),
		SpanID:        ro.SpanContext().SpanID().String(),
		Name:          ro.Name(),
		Start:         ro.StartTime(),
		End:           ro.EndTime(),
		Status:        ro.Status().Code.String(),
		StatusMessage: ro.Status().Description,
		Attributes:    make(map[attribute.Key]string, len(ro.Attributes())),
	}
	if ro.Parent().IsValid() {
		sp.ParentID = ro.Parent().SpanID().String()
	}
	for _, kv := range ro.Attributes() {
		sp.Attributes[kv.Key] = kv.Value.Emit()
	}
	return sp
}

// LogOf is the stored view of a log record (its Seq is the store's to
// assign).
func LogOf(r *sdklog.Record) Log {
	l := Log{
		Time:       r.Timestamp(),
		Severity:   r.SeverityText(),
		Body:       r.Body().Emit(),
		Attributes: make(map[attribute.Key]string, r.AttributesLen()),
	}
	if r.TraceID().IsValid() {
		l.TraceID = r.TraceID().String()
		l.SpanID = r.SpanID().String()
	}
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		l.Attributes[kv.Key] = kv.Value.Emit()
		return true
	})
	return l
}

// SortSpans orders spans oldest first by start, then by span id.
func SortSpans(spans []Span) {
	sort.SliceStable(spans, func(i, j int) bool {
		if !spans[i].Start.Equal(spans[j].Start) {
			return spans[i].Start.Before(spans[j].Start)
		}
		return spans[i].SpanID < spans[j].SpanID
	})
}

// PageSessionLogs applies a SessionLogQuery's filters and limit to one
// session's records in arrival order, each with its cursor (ids[i] is
// logs[i]'s), the records at or before the cursor after already left out
// by the caller: what every reader shares.
func PageSessionLogs(logs []Log, ids []string, q SessionLogQuery, fromCursor bool) []SessionLog {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLogLimit
	}
	if limit > MaxLogLimit {
		limit = MaxLogLimit
	}
	min := levelRank(q.MinLevel)
	out := make([]SessionLog, 0)
	for i, l := range logs {
		if l.Attributes[KeySessionID] != q.SessionID {
			continue
		}
		if q.AgentID != "" && l.Attributes[KeyAgentID] != q.AgentID {
			continue
		}
		r := SessionLog{Log: l, ID: ids[i], Level: NormalizeLevel(l.Severity)}
		if min > 0 && levelRank(r.Level) < min {
			continue
		}
		out = append(out, r)
	}
	if len(out) > limit {
		if fromCursor {
			out = out[:limit]
		} else {
			out = out[len(out)-limit:]
		}
	}
	return out
}

// storeFaults is the in-memory store's failure modes (tests): down fails
// every read and write until cleared, next fails one call.
type storeFaults struct {
	mu   sync.Mutex
	down error
	next error
}

func (f *storeFaults) fault() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next != nil {
		err := f.next
		f.next = nil
		return err
	}
	return f.down
}

// Down makes every read and write of the store fail with err (and keep
// nothing written) until called with nil: the failure mode a shared store
// has, modeled for the contract suite's faults.
func (s *Store) Down(err error) {
	s.faults.mu.Lock()
	defer s.faults.mu.Unlock()
	s.faults.down = err
}

// FailNext makes the store's next read or write fail with err, changing
// nothing. One shot.
func (s *Store) FailNext(err error) {
	s.faults.mu.Lock()
	defer s.faults.mu.Unlock()
	s.faults.next = err
}

var (
	_ TraceReader = (*Store)(nil)
	_ TraceWriter = (*Store)(nil)
)

// TraceSpans implements TraceReader over this node's spans.
func (s *Store) TraceSpans(_ context.Context, q TraceQuery) ([]Span, error) {
	if err := s.faults.fault(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	var out []Span
	for _, te := range s.mem.candidates(q) {
		for _, sp := range te.spans {
			if q.Matches(sp.TraceID, sp.Attributes) {
				out = append(out, sp)
			}
		}
	}
	s.mu.RUnlock()
	SortSpans(out)
	return out, nil
}

// TraceLogs implements TraceReader over this node's records.
func (s *Store) TraceLogs(_ context.Context, q TraceQuery) ([]Log, error) {
	if err := s.faults.fault(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Log
	for _, te := range s.mem.candidates(q) {
		for _, l := range te.logs {
			if q.Matches(l.TraceID, l.Attributes) {
				out = append(out, l)
			}
		}
	}
	if q.TraceID == "" { // records of no trace belong to a session or an agent, not to a trace
		for _, b := range s.mem.queryBuckets(q) {
			for _, l := range b.loose {
				if q.Matches(l.TraceID, l.Attributes) {
					out = append(out, l)
				}
			}
		}
	}
	sortLogs(out)
	return out, nil
}

// SessionLogs implements TraceReader: QueryLogs with the cursor in its
// wire form (a bare sequence number, LogCursor).
func (s *Store) SessionLogs(_ context.Context, q SessionLogQuery) ([]SessionLog, error) {
	if err := s.faults.fault(); err != nil {
		return nil, err
	}
	var after LogCursor
	if q.After != "" {
		c, err := ParseLogCursor(q.After)
		if err != nil {
			return nil, errors.Join(ErrLogCursor, err)
		}
		after = c
	}
	if q.SessionID == "" {
		return []SessionLog{}, nil
	}
	s.mu.RLock()
	var logs []Log
	var ids []string
	if b := s.mem.sessions[q.SessionID]; b != nil {
		held := b.appendLogs(nil)
		sortLogs(held)
		for _, l := range held {
			if !after.IsZero() && l.Seq <= after.Seq {
				continue
			}
			logs = append(logs, l)
			ids = append(ids, LogCursor{Seq: l.Seq}.String())
		}
	}
	s.mu.RUnlock()
	return PageSessionLogs(logs, ids, q, !after.IsZero()), nil
}

// WriteSpans implements TraceWriter: the spans appended, the oldest
// dropped past the store's bound.
func (s *Store) WriteSpans(_ context.Context, spans []Span) error {
	if err := s.faults.fault(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowLocked()
	for _, sp := range spans {
		if s.markedLocked(sp.Attributes[KeySessionID], now) {
			continue
		}
		s.mem.addSpan(sp)
	}
	return nil
}

// WriteLogs implements TraceWriter: each record given the next arrival
// sequence (Log.Seq), the oldest dropped past the store's bound.
func (s *Store) WriteLogs(_ context.Context, logs []Log) error {
	if err := s.faults.fault(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowLocked()
	for _, l := range logs {
		if s.markedLocked(l.Attributes[KeySessionID], now) {
			continue
		}
		s.nextSeq++
		l.Seq = s.nextSeq
		s.mem.addLog(l)
	}
	return nil
}

// EraseSession implements TraceWriter: the spans and records of the
// session, and of its agents (those named and those on its own spans and
// records), dropped from this node's memory. The session's erased mark
// (EraseMarkLife) is set first, before anything is deleted, so no write
// lands between the delete and the mark.
func (s *Store) EraseSession(_ context.Context, sessionID string, agentIDs []string) error {
	if err := s.faults.fault(); err != nil {
		return err
	}
	if sessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowLocked()
	for id, end := range s.erased {
		if !now.Before(end) {
			delete(s.erased, id)
		}
	}
	if s.erased == nil {
		s.erased = map[string]time.Time{}
	}
	// the default retention's life: this store keeps by count, not by
	// age, and its marks are pruned only once they lapse (above), never
	// by their number, so no burst of purges ends a live one
	s.erased[sessionID] = now.Add(EraseMarkLifeFor(0))
	agents := map[string]bool{}
	for _, a := range agentIDs {
		if a != "" {
			agents[a] = true
		}
	}
	// the agents on the session's own spans and records (its bucket's), and
	// the buckets that hold any agent named
	if b := s.mem.sessions[sessionID]; b != nil {
		for e := b.traces.Front(); e != nil; e = e.Next() {
			te := e.Value.(*traceEntry)
			for _, sp := range te.spans {
				if sp.Attributes[KeySessionID] == sessionID && sp.Attributes[KeyAgentID] != "" {
					agents[sp.Attributes[KeyAgentID]] = true
				}
			}
			for _, l := range te.logs {
				if l.Attributes[KeySessionID] == sessionID && l.Attributes[KeyAgentID] != "" {
					agents[l.Attributes[KeyAgentID]] = true
				}
			}
		}
		for _, l := range b.loose {
			if l.Attributes[KeySessionID] == sessionID && l.Attributes[KeyAgentID] != "" {
				agents[l.Attributes[KeyAgentID]] = true
			}
		}
	}
	of := func(attrs map[attribute.Key]string) bool {
		return attrs[KeySessionID] == sessionID || agents[attrs[KeyAgentID]]
	}
	hold := map[*bucket]bool{}
	if b := s.mem.sessions[sessionID]; b != nil {
		hold[b] = true
	}
	for a := range agents {
		for id := range s.mem.agents[a] {
			if id == "" {
				hold[s.mem.sessionless] = true
			} else if b := s.mem.sessions[id]; b != nil {
				hold[b] = true
			}
		}
	}
	for b := range hold {
		s.mem.filter(b, func(attrs map[attribute.Key]string) bool { return !of(attrs) })
	}
	return nil
}

// SetClock gives the store the clock its erased marks are measured by (the
// root hands it the node's, traceRead); it returns s. A store with none
// reads every moment as the zero time, so its marks never lapse: only a
// test that builds a store by hand and never sets one meets that.
func (s *Store) SetClock(now func() time.Time) *Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
	return s
}

func (s *Store) nowLocked() time.Time {
	if s.now == nil {
		return time.Time{}
	}
	return s.now()
}

// markedLocked says whether sessionID carries an erased mark at now.
func (s *Store) markedLocked(sessionID string, now time.Time) bool {
	if sessionID == "" {
		return false
	}
	end, ok := s.erased[sessionID]
	return ok && now.Before(end)
}

// deferredLogs is a log processor the root fills after boot
// (Telemetry.ExportTraces): until then it processes nothing, so the
// logger provider is built once with a slot for a trace store opened
// later.
type deferredLogs struct {
	mu    sync.RWMutex
	inner sdklog.Processor
}

func (d *deferredLogs) get() sdklog.Processor {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.inner
}

func (d *deferredLogs) Enabled(ctx context.Context, p sdklog.EnabledParameters) bool {
	if in := d.get(); in != nil {
		return in.Enabled(ctx, p)
	}
	return false
}

func (d *deferredLogs) OnEmit(ctx context.Context, r *sdklog.Record) error {
	if in := d.get(); in != nil {
		return in.OnEmit(ctx, r)
	}
	return nil
}

func (d *deferredLogs) Shutdown(ctx context.Context) error {
	if in := d.get(); in != nil {
		return in.Shutdown(ctx)
	}
	return nil
}

func (d *deferredLogs) ForceFlush(ctx context.Context) error {
	if in := d.get(); in != nil {
		return in.ForceFlush(ctx)
	}
	return nil
}

// TraceExportBatch is how long a shared trace store's batch waits before
// it is written (Telemetry.ExportTraces): a turn's spans reach another
// node's reader within about this.
const TraceExportBatch = time.Second

// The erased mark (TraceWriter.EraseSession): a purge erases a session's
// telemetry and leaves a mark, and a trace store drops every span and
// record of a marked session that arrives. Telemetry trails the commit a
// purge saw, and a purge on one node cannot flush another node's batch, so
// without the mark a turn's last record ("turn final", logged after its
// commit) and its span's end would be stored after the erase and read
// until retention. The mark is a guard for what is late, not a ban: its
// life is the longest a write of the session can trail the erase, named
// from its terms.
const (
	// TraceExportTimeout bounds one export of a batch to a shared trace
	// store (set on both batch processors; the SDK's own default is the
	// same 30 s): a batch whose export began before the erase can land
	// after it, up to this later.
	TraceExportTimeout = 30 * time.Second
	// TurnEndAllowance is how long a turn's last record and its span's end
	// may trail the commit the purge saw, before they reach a processor.
	// Nothing in the code bounds it: after the last commit the turn only
	// logs, returns and ends its span, in process, but on a goroutine the
	// scheduler or a stalled node may hold back. A generous allowance.
	TurnEndAllowance = time.Minute
	// EraseMarkMargin multiplies the terms: they are stated bounds, not
	// measured ones, and a mark that lapses early stores late telemetry.
	EraseMarkMargin = 2
	// EraseMarkLife is how long an erased session's mark lives: the batch
	// wait, the export's bound and a turn's end, with the margin. A write
	// for the session after it is stored again.
	EraseMarkLife = (TraceExportBatch + TraceExportTimeout + TurnEndAllowance) * EraseMarkMargin
)

// DefaultTraceRetention is how long a shared trace store keeps a trace when
// the node names no retention (--trace-retention).
const DefaultTraceRetention = 6 * time.Hour

// The signals a trace write carries (KeyTelemetrySignal).
const (
	SignalSpans = "spans"
	SignalLogs  = "logs"
)

// TraceWriteFailureLogEvery is the most often a failing trace store is
// logged: one line an interval, with the count since the last line.
const TraceWriteFailureLogEvery = time.Minute

// traceWriteWatch is what the export of a shared trace store does with a
// failed write: it counts it (MetricTraceWriteFailures), logs at most one
// line a TraceWriteFailureLogEvery with the failures since the last line, and
// swallows the error. The export is off the commit path and a failing store
// costs the node its traces and nothing else; returning the error would have
// the SDK log every one through its global handler and count none.
type traceWriteWatch struct {
	metrics *Metrics
	logger  *slog.Logger
	now     func() time.Time // nil: no line is logged, the counter alone

	mu      sync.Mutex
	last    time.Time
	logged  bool
	pending int
}

// done is the export's answer for a write's err.
func (w *traceWriteWatch) done(ctx context.Context, signal string, err error) error {
	if w == nil || err == nil {
		return err
	}
	w.metrics.TraceWriteFailed(ctx, signal)
	if w.now == nil || w.logger == nil {
		return nil
	}
	w.mu.Lock()
	w.pending++
	now := w.now()
	if w.logged && now.Sub(w.last) < TraceWriteFailureLogEvery {
		w.mu.Unlock()
		return nil
	}
	n := w.pending
	w.pending, w.last, w.logged = 0, now, true
	w.mu.Unlock()
	w.logger.WarnContext(ctx, "the shared trace store refused a write; traces are being lost until it recovers",
		slog.String("telemetry.signal", signal), slog.Int("failures", n), slog.String("error", err.Error()))
	return nil
}

// EraseMarkLifeFor is how long an erased session's mark lives on a store
// that keeps a trace for retention (zero or less is DefaultTraceRetention):
// the retention beside EraseMarkLife, so a write of the session is dropped
// for as long as any record of it written before the erase could still be
// alive, not only while the exports can trail it. What is left: a record
// later still (a node stalled past it) is stored, and expires a retention
// after.
func EraseMarkLifeFor(retention time.Duration) time.Duration {
	if retention <= 0 {
		retention = DefaultTraceRetention
	}
	return retention + EraseMarkLife
}

// ExportTraces writes every finished span and every record into w as well,
// batched off the span's end (TraceExportBatch), beside the in-memory
// store and the OTLP exporter: how a node shares its traces with a fleet
// store. Called once, after boot (the store is opened after telemetry);
// a second call is ignored.
//
// A failed write is counted (MetricTraceWriteFailures), logged at most once
// a TraceWriteFailureLogEvery by now (the node's clock; nil logs none) and
// swallowed, so the SDK's own handler never sees it.
func (t *Telemetry) ExportTraces(w TraceWriter, now func() time.Time) {
	exp := NewTraceExporter(w)
	exp.watch = &traceWriteWatch{metrics: t.inst, logger: t.logger, now: now}
	t.deferred.mu.Lock()
	defer t.deferred.mu.Unlock()
	if t.deferred.inner != nil {
		return
	}
	t.deferred.inner = sdklog.NewBatchProcessor(exp, sdklog.WithExportInterval(TraceExportBatch), sdklog.WithExportTimeout(TraceExportTimeout))
	t.tp.RegisterSpanProcessor(sdktrace.NewBatchSpanProcessor(exp, sdktrace.WithBatchTimeout(TraceExportBatch), sdktrace.WithExportTimeout(TraceExportTimeout)))
}
