// Package fleet is the telemetry read side a fleet shares
// (docs/2026-11-10-design-telemetry-read.md): traces and metric series kept in the
// ephemeral store (Redis/MemoryDB in a fleet), written by the node that
// recorded them and read by any node. It builds on domain.EphemeralStore
// alone (its streams, hashes and TTLs), so the Redis store's hash tags
// place every key, the memory ephemeral store runs the same code in the
// unit suite, and no store interface grows for it.
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Bounds of the shared trace store.
const (
	// DefaultTraceRetention is how long a trace, a session's index and its
	// logs live after their last write (--trace-retention).
	DefaultTraceRetention = telemetry.DefaultTraceRetention
	// MaxTraceEntries bounds one trace's spans and records together: past
	// it the oldest go (a turn of thousands of tool calls keeps its tail).
	MaxTraceEntries = 2000
	// MaxIndexEntries bounds a session's or an agent's index of traces.
	MaxIndexEntries = 1000
	// MaxLogEntries bounds a session's or an agent's records.
	MaxLogEntries = 5000
)

// TraceKey is one trace's spans and records, in a slot of its own.
func TraceKey(traceID string) domain.Key {
	return domain.Key{Session: "trace:" + traceID, Name: "entries"}
}

// SessionTracesKey is the session's index of its traces, in the session's
// slot beside its streams.
func SessionTracesKey(sessionID string) domain.Key {
	return domain.Key{Session: sessionID, Name: "telemetry:traces"}
}

// SessionLogsKey is the session's records in arrival order.
func SessionLogsKey(sessionID string) domain.Key {
	return domain.Key{Session: sessionID, Name: "telemetry:logs"}
}

// AgentTracesKey is an agent's index of its traces.
func AgentTracesKey(agentID string) domain.Key {
	return domain.Key{Session: "agent:" + agentID, Name: "traces"}
}

// AgentLogsKey is an agent's records in arrival order.
func AgentLogsKey(agentID string) domain.Key {
	return domain.Key{Session: "agent:" + agentID, Name: "logs"}
}

// ErasedKey is a session's erased mark: a key of its own in the session's
// slot, one field (fieldMarkEnd) holding the end of the mark (Unix
// milliseconds by the store's clock), set by one HashSet that gives the key
// telemetry.EraseMarkLifeFor(the retention) to live, so the store's expiry removes it and no
// code prunes. Not one shared hash: every node would read one slot, and a
// mark of a session nobody writes to again would never lapse out of it.
func ErasedKey(sessionID string) domain.Key {
	return domain.Key{Session: sessionID, Name: "erased"}
}

// fieldMarkEnd is the mark's one field.
const fieldMarkEnd = "end"

// The fields of an entry.
const (
	fieldKind  = "k" // kindSpan | kindLog | kindTrace
	fieldValue = "v" // the span or record as JSON, or the trace id
	kindSpan   = "span"
	kindLog    = "log"
	kindTrace  = "trace"
)

// Traces is the fleet's trace store: a telemetry.TraceWriter the node's
// exporter writes into (Telemetry.ExportTraces) and a telemetry.TraceReader
// every node reads. It keeps a span or a record that carries a session.id
// or an agent.id facet (what a session's or an agent's reader asks for);
// a node's spans of neither stay in its own in-memory store.
//
// It keeps a span's structure, not a model call's content: the content
// attributes (telemetry.ContentAttributes, which --exchanges-otel content
// stamps for the exporter) are dropped at its write unless KeepContent
// says otherwise (--trace-store-content). The data rules keep personal
// data out of shared telemetry, and this store is shared by every node
// for its retention.
type Traces struct {
	eph       domain.EphemeralStore
	clock     domain.Clock
	retention time.Duration
	content   bool
}

var (
	_ telemetry.TraceReader = (*Traces)(nil)
	_ telemetry.TraceWriter = (*Traces)(nil)
)

// NewTraces returns the store on eph; retention 0 is
// DefaultTraceRetention.
func NewTraces(eph domain.EphemeralStore, clock domain.Clock, retention time.Duration) *Traces {
	if retention <= 0 {
		retention = DefaultTraceRetention
	}
	return &Traces{eph: eph, clock: clock, retention: retention}
}

// KeepContent makes the store keep the content attributes it otherwise
// drops at its write (--trace-store-content); it returns s.
func (s *Traces) KeepContent(keep bool) *Traces {
	s.content = keep
	return s
}

func shared(attrs map[attribute.Key]string) (session, agent string, ok bool) {
	session, agent = attrs[telemetry.KeySessionID], attrs[telemetry.KeyAgentID]
	return session, agent, session != "" || agent != ""
}

func (s *Traces) append(ctx context.Context, key domain.Key, kind, value string, maxLen int) error {
	_, err := s.eph.AppendStream(ctx, key, nil, map[string]string{fieldKind: kind, fieldValue: value},
		domain.AppendOpts{MaxLen: maxLen, TTL: s.retention}, s.clock.Now())
	return err
}

// WriteSpans implements telemetry.TraceWriter: each kept span appended to
// its trace, and each trace indexed once per batch under its session and
// its agent.
func (s *Traces) WriteSpans(ctx context.Context, spans []telemetry.Span) error {
	var sessions []string
	for _, sp := range spans {
		if session, _, ok := shared(sp.Attributes); ok && sp.TraceID != "" && session != "" {
			sessions = append(sessions, session)
		}
	}
	erased, err := s.erased(ctx, sessions)
	if err != nil {
		return err
	}
	indexed := map[domain.Key]map[string]bool{}
	index := func(session string, key domain.Key, traceID string) error {
		if indexed[key] == nil {
			indexed[key] = map[string]bool{}
		}
		if indexed[key][traceID] {
			return nil
		}
		indexed[key][traceID] = true
		if key == SessionTracesKey(session) {
			if err := s.dropTrimmed(ctx, key, traceID); err != nil {
				return err
			}
		}
		return s.append(ctx, key, kindTrace, traceID, MaxIndexEntries)
	}
	for _, sp := range spans {
		session, agent, ok := shared(sp.Attributes)
		if !ok || sp.TraceID == "" || erased[session] {
			continue
		}
		if !s.content {
			sp = telemetry.WithoutContent(sp)
		}
		raw, err := json.Marshal(sp)
		if err != nil {
			return err
		}
		if err := s.append(ctx, TraceKey(sp.TraceID), kindSpan, string(raw), MaxTraceEntries); err != nil {
			return err
		}
		if session != "" {
			if err := index(session, SessionTracesKey(session), sp.TraceID); err != nil {
				return err
			}
		}
		if agent != "" {
			if err := index("", AgentTracesKey(agent), sp.TraceID); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropTrimmed deletes the traces the next append to a session's index trims
// off it, so a trace that leaves the index does not outlive it as a stream
// nobody can name until its retention ends. Under MaxIndexEntries the append
// trims nothing and this is one StreamInfo; at the cap it reads the index
// and deletes the traces named by the oldest entries the append will trim,
// except those a kept entry or the incoming one names too (a trace is
// indexed once per batch, so the same id may stand in the index more than
// once). The deletes come before the append: a crash between them leaves
// ids in the index of traces already gone, which a read of a missing stream
// already answers with nothing. An agent's index is never passed here: its
// trim deletes nothing.
func (s *Traces) dropTrimmed(ctx context.Context, key domain.Key, incoming string) error {
	info, err := s.eph.StreamInfo(ctx, key, s.clock.Now())
	if err != nil {
		return err
	}
	trim := info.Length - MaxIndexEntries + 1
	if trim <= 0 {
		return nil
	}
	entries, err := s.read(ctx, key, domain.StreamID{}, info.Length)
	if err != nil {
		return err
	}
	if trim > len(entries) {
		trim = len(entries)
	}
	kept := map[string]bool{incoming: true}
	for _, e := range entries[trim:] {
		kept[e.Fields[fieldValue]] = true
	}
	gone := map[string]bool{}
	for _, e := range entries[:trim] {
		id := e.Fields[fieldValue]
		if e.Fields[fieldKind] != kindTrace || id == "" || kept[id] || gone[id] {
			continue
		}
		gone[id] = true
		if err := s.eph.Del(ctx, TraceKey(id)); err != nil {
			return err
		}
	}
	return nil
}

// WriteLogs implements telemetry.TraceWriter: each kept record appended to
// its trace (when it has one), its session's records and its agent's.
func (s *Traces) WriteLogs(ctx context.Context, logs []telemetry.Log) error {
	var sessions []string
	for _, l := range logs {
		if session, _, ok := shared(l.Attributes); ok && session != "" {
			sessions = append(sessions, session)
		}
	}
	erased, err := s.erased(ctx, sessions)
	if err != nil {
		return err
	}
	for _, l := range logs {
		session, agent, ok := shared(l.Attributes)
		if !ok || erased[session] {
			continue
		}
		l.Seq = 0 // the store's own arrival is its stream's
		if !s.content {
			l = telemetry.LogWithoutContent(l)
		}
		raw, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if l.TraceID != "" {
			if err := s.append(ctx, TraceKey(l.TraceID), kindLog, string(raw), MaxTraceEntries); err != nil {
				return err
			}
		}
		if session != "" {
			if err := s.append(ctx, SessionLogsKey(session), kindLog, string(raw), MaxLogEntries); err != nil {
				return err
			}
		}
		if agent != "" {
			if err := s.append(ctx, AgentLogsKey(agent), kindLog, string(raw), MaxLogEntries); err != nil {
				return err
			}
		}
	}
	return nil
}

// erased are the sessions among sessions that carry a live erased mark: one
// HashGet per distinct session of the batch (never a read of every mark),
// none for a batch that names no session. A mark whose end the clock has
// passed (the key outliving it, as a store's expiry may) reads as absent and
// is deleted, best effort: one HashDel, its error ignored. A read error
// fails the write.
func (s *Traces) erased(ctx context.Context, sessions []string) (map[string]bool, error) {
	out := map[string]bool{}
	seen := map[string]bool{}
	now := s.clock.Now()
	for _, id := range sessions {
		if seen[id] {
			continue
		}
		seen[id] = true
		v, ok, err := s.eph.HashGet(ctx, ErasedKey(id), fieldMarkEnd, now)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if end, perr := strconv.ParseInt(v, 10, 64); perr == nil && now.UnixMilli() < end {
			out[id] = true
			continue
		}
		_ = s.eph.HashDel(ctx, ErasedKey(id), fieldMarkEnd, now)
	}
	return out, nil
}

// mark leaves the session's erased mark: one HashSet, nothing else. It is
// the erase's first act, and no delete of the erase reaches its key.
func (s *Traces) mark(ctx context.Context, sessionID string) error {
	now := s.clock.Now()
	life := telemetry.EraseMarkLifeFor(s.retention)
	end := now.Add(life)
	return s.eph.HashSet(ctx, ErasedKey(sessionID), fieldMarkEnd, strconv.FormatInt(end.UnixMilli(), 10), life, now)
}

// EraseSession implements telemetry.TraceWriter: it leaves the session's
// erased mark first (telemetry.EraseMarkLifeFor the retention; the writes above drop what
// arrives for a marked session, and a mark that cannot be written fails
// the erase before anything is deleted), then reads the session's
// index, its records and each trace the index names for the session's
// agents (beside agentIDs) and each agent's index for its traces, then
// deletes every trace found, each agent's index and records, the
// session's records and, last, its index, so an erase a failure stopped
// is finished by the next one. A trace is deleted whole: it is one turn
// of one session.
func (s *Traces) EraseSession(ctx context.Context, sessionID string, agentIDs []string) error {
	if sessionID == "" {
		return nil
	}
	if err := s.mark(ctx, sessionID); err != nil {
		return err
	}
	var agents []string
	seenAgent := map[string]bool{}
	agent := func(attrs map[attribute.Key]string) {
		if a := attrs[telemetry.KeyAgentID]; a != "" && attrs[telemetry.KeySessionID] == sessionID && !seenAgent[a] {
			seenAgent[a] = true
			agents = append(agents, a)
		}
	}
	for _, a := range agentIDs {
		if a != "" && !seenAgent[a] {
			seenAgent[a] = true
			agents = append(agents, a)
		}
	}
	traces, err := s.traces(ctx, telemetry.TraceQuery{SessionID: sessionID})
	if err != nil {
		return err
	}
	entries, err := s.read(ctx, SessionLogsKey(sessionID), domain.StreamID{}, MaxLogEntries)
	if err != nil {
		return err
	}
	logs, _ := logsOf(entries)
	for _, l := range logs {
		agent(l.Attributes)
	}
	for _, id := range traces {
		entries, err := s.read(ctx, TraceKey(id), domain.StreamID{}, MaxTraceEntries)
		if err != nil {
			return err
		}
		for _, e := range entries {
			var v struct {
				Attributes map[attribute.Key]string
			}
			if json.Unmarshal([]byte(e.Fields[fieldValue]), &v) == nil {
				agent(v.Attributes)
			}
		}
	}
	seenTrace := map[string]bool{}
	for _, id := range traces {
		seenTrace[id] = true
	}
	for _, a := range agents {
		ids, err := s.traces(ctx, telemetry.TraceQuery{AgentID: a})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !seenTrace[id] {
				seenTrace[id] = true
				traces = append(traces, id)
			}
		}
	}
	var keys []domain.Key
	for _, id := range traces {
		keys = append(keys, TraceKey(id))
	}
	for _, a := range agents {
		keys = append(keys, AgentTracesKey(a), AgentLogsKey(a))
	}
	keys = append(keys, SessionLogsKey(sessionID), SessionTracesKey(sessionID))
	for _, k := range keys {
		if err := s.eph.Del(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

// read returns key's entries after after, at most limit.
func (s *Traces) read(ctx context.Context, key domain.Key, after domain.StreamID, limit int) ([]domain.Entry, error) {
	batches, err := s.eph.ReadStreams(ctx, []domain.StreamRead{{Key: key, After: after}}, limit, false, s.clock.Now())
	if err != nil {
		return nil, err
	}
	var out []domain.Entry
	for _, b := range batches {
		out = append(out, b.Entries...)
	}
	return out, nil
}

// traces are the trace ids q names: its own, else its session's index,
// else its agent's, each once in the index's order.
func (s *Traces) traces(ctx context.Context, q telemetry.TraceQuery) ([]string, error) {
	if q.TraceID != "" {
		return []string{q.TraceID}, nil
	}
	key := AgentTracesKey(q.AgentID)
	if q.SessionID != "" {
		key = SessionTracesKey(q.SessionID)
	}
	entries, err := s.read(ctx, key, domain.StreamID{}, MaxIndexEntries)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		if id := e.Fields[fieldValue]; e.Fields[fieldKind] == kindTrace && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// TraceSpans implements telemetry.TraceReader: one read of the index and
// one of each trace it names (a cluster's traces are in slots of their own,
// so never one multi-key read).
func (s *Traces) TraceSpans(ctx context.Context, q telemetry.TraceQuery) ([]telemetry.Span, error) {
	if q.IsZero() {
		return nil, nil
	}
	ids, err := s.traces(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []telemetry.Span
	seen := map[[2]string]bool{}
	for _, id := range ids {
		entries, err := s.read(ctx, TraceKey(id), domain.StreamID{}, MaxTraceEntries)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Fields[fieldKind] != kindSpan {
				continue
			}
			var sp telemetry.Span
			if err := json.Unmarshal([]byte(e.Fields[fieldValue]), &sp); err != nil {
				continue // advisory: one bad entry hides nothing else
			}
			k := [2]string{sp.TraceID, sp.SpanID}
			if seen[k] || !q.Matches(sp.TraceID, sp.Attributes) {
				continue
			}
			seen[k] = true
			out = append(out, sp)
		}
	}
	telemetry.SortSpans(out)
	return out, nil
}

// logsOf decodes a stream's records, each with its entry's id.
func logsOf(entries []domain.Entry) ([]telemetry.Log, []string) {
	var logs []telemetry.Log
	var ids []string
	for _, e := range entries {
		if e.Fields[fieldKind] != kindLog {
			continue
		}
		var l telemetry.Log
		if err := json.Unmarshal([]byte(e.Fields[fieldValue]), &l); err != nil {
			continue
		}
		logs = append(logs, l)
		ids = append(ids, e.ID.String())
	}
	return logs, ids
}

// TraceLogs implements telemetry.TraceReader: the trace's records, else
// the session's, else the agent's, filtered by the rest of q.
func (s *Traces) TraceLogs(ctx context.Context, q telemetry.TraceQuery) ([]telemetry.Log, error) {
	var key domain.Key
	limit := MaxLogEntries
	switch {
	case q.TraceID != "":
		key, limit = TraceKey(q.TraceID), MaxTraceEntries
	case q.SessionID != "":
		key = SessionLogsKey(q.SessionID)
	case q.AgentID != "":
		key = AgentLogsKey(q.AgentID)
	default:
		return nil, nil
	}
	entries, err := s.read(ctx, key, domain.StreamID{}, limit)
	if err != nil {
		return nil, err
	}
	logs, _ := logsOf(entries)
	var out []telemetry.Log
	for _, l := range logs {
		if q.Matches(l.TraceID, l.Attributes) {
			out = append(out, l)
		}
	}
	return out, nil
}

// SessionLogs implements telemetry.TraceReader: the session's records
// after the cursor, the cursor its stream's entry id ("<ms>-<n>").
func (s *Traces) SessionLogs(ctx context.Context, q telemetry.SessionLogQuery) ([]telemetry.SessionLog, error) {
	var after domain.StreamID
	if q.After != "" {
		id, err := domain.ParseStreamID(q.After)
		if err != nil {
			return nil, errors.Join(telemetry.ErrLogCursor, err)
		}
		after = id
	}
	if q.SessionID == "" {
		return []telemetry.SessionLog{}, nil
	}
	entries, err := s.read(ctx, SessionLogsKey(q.SessionID), after, MaxLogEntries)
	if err != nil {
		return nil, err
	}
	logs, ids := logsOf(entries)
	return telemetry.PageSessionLogs(logs, ids, q, !after.IsZero()), nil
}

// afterTime is the stream cursor just before t: every entry appended at
// or after t's millisecond reads past it.
func afterTime(t time.Time) domain.StreamID {
	return domain.StreamID{Major: t.UnixMilli() - 1, Minor: math.MaxInt64}
}
