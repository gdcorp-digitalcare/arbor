package telemetry

import (
	"container/list"
	"sort"

	"go.opentelemetry.io/otel/attribute"
)

// What the node's in-memory trace store keeps (docs/bugs.md, the memory trace
// store row; measured 2026-12-14 with TestMeasureTraceMemory,
// tests/load/measure_trace_memory_test.go, on arbortest nodes with the memory
// stores and the scripted model): a turn writes 9 to 16.5 spans and 4 to 8.5
// records, one span is held in about 1.35 to 1.6 KB and one record in 1.28 to
// 1.46 KB (the heap a copy holds), so a turn is 17 to 34 KB, and a session's 20
// turns are 193 to 360 spans.
//
// A session keeps its newest MemorySessionSpans spans and MemorySessionLogs
// records, 120 to 220 turns of those shapes: its oldest whole trace goes
// first. The node keeps MemoryNodeSpans spans and MemoryNodeLogs records of
// sessions: about 50,000 x 1.6 KB + 25,000 x 1.46 KB = 116 MB at the worst
// measured bytes (the cap before this one, 10,000 of each for the whole node,
// held 27 MB, and fifty sessions read back 200 spans each, 12 to 22 turns).
// Past the ceiling the least recently written session loses its oldest trace
// first, so a busy session cannot evict another's newest traces while an idle
// one holds older ones.
//
// The count's bytes follow from it only for what was measured: spans and
// records of the default metadata mode. With --exchanges-otel content a model
// call's span also holds the instructions, the input and output messages and
// Langfuse's copies of them (ContentAttributes), each cut to
// DefaultGenAIContentCap (32 KiB), so one `arbor.llm.generate` span can weigh
// up to about 160 KiB and the 10 to 14% of a turn's spans that are model calls
// could take the 50,000 to about 1 GB. So the spans of sessions also have a
// byte ceiling, MemoryNodeBytes (SetMaxBytes): the bytes of their attributes,
// each key and each value (spanBytes), evicted as the count is, the least
// recently written session's oldest trace first. A span larger than the whole
// ceiling is dropped at its write and evicts nothing. The default mode's
// spans (1.6 KB a span, 80 MB at the count ceiling) never meet it. The store
// drops no content (the fleet's does, --trace-store-content). Records stay on
// the count: only spans carry content (ContentAttributes is stamped on the
// call span by GenAIAttributes, genai.go), and a record is a log line's body
// and its facets. The sessionless bucket stays on its own counts: what has
// no session id has no model call's content.
//
// A session is forgotten only by these bounds: an idle session is kept until
// the node's ceiling needs the room (--trace-retention is the fleet store's).
//
// What carries no session id (HTTP request spans, the node's services, boot,
// the standard library's lines) is a bucket of its own, bounded by
// MemorySessionlessSpans and MemorySessionlessLogs, so it can neither evict a
// session's traces nor be evicted by one.
const (
	MemorySessionSpans     = 2000
	MemorySessionLogs      = 1000
	MemoryNodeSpans        = 50_000
	MemoryNodeLogs         = 25_000
	MemoryNodeBytes        = 256 << 20
	MemorySessionlessSpans = 5000
	MemorySessionlessLogs  = 2500
)

type storeBounds struct {
	sessionSpans, sessionLogs         int
	nodeSpans, nodeLogs               int
	nodeBytes                         int
	sessionlessSpans, sessionlessLogs int
}

// boundsFor is the bounds of a store told to keep max of a signal for the
// node (0: the defaults above); a session and the sessionless bucket are
// never bounded above the node.
func boundsFor(max int) storeBounds {
	if max <= 0 {
		return storeBounds{MemorySessionSpans, MemorySessionLogs, MemoryNodeSpans, MemoryNodeLogs, MemoryNodeBytes, MemorySessionlessSpans, MemorySessionlessLogs}
	}
	m := func(a int) int { return min(a, max) }
	return storeBounds{m(MemorySessionSpans), m(MemorySessionLogs), max, max, MemoryNodeBytes, m(MemorySessionlessSpans), m(MemorySessionlessLogs)}
}

// A trace as the store holds it: the spans and the records written under
// one trace id, in the bucket of its session. The queue of a bucket is in
// the order the traces were first written.
type traceEntry struct {
	id    string
	home  *bucket
	elem  *list.Element
	spans []Span
	seqs  []int64 // spans' arrival numbers, beside spans
	logs  []Log
}

// A bucket is one session's traces (or, with an empty id, those of no
// session).
type bucket struct {
	id     string
	traces list.List // of *traceEntry, oldest first
	loose  []Log     // records with no trace id, oldest first
	spans  int
	logs   int
	bytes  int           // spanBytes of the spans held
	lru    *list.Element // in the store's list of session buckets, least recently written first; nil for the sessionless one
}

func (b *bucket) sessionless() bool { return b.id == "" }

// memory is the store's bucketed content; every method is called under
// Store.mu.
type memory struct {
	bounds      storeBounds
	sessions    map[string]*bucket
	sessionless *bucket
	lru         list.List // of *bucket, least recently written first
	traceIdx    map[string]*traceEntry
	agents      map[string]map[string]int // agent id -> bucket id -> spans and records held
	nodeSpans   int                       // spans of session buckets
	nodeLogs    int
	nodeBytes   int // bytes of the spans of session buckets
	spanArrival int64
}

func newMemory(max int) memory {
	return memory{bounds: boundsFor(max), sessions: map[string]*bucket{}, sessionless: &bucket{}, traceIdx: map[string]*traceEntry{}, agents: map[string]map[string]int{}}
}

// spanBytes is what a span weighs against the byte ceiling: the length of
// each of its attributes' keys and values. Its names, ids and times are not
// counted (a few hundred bytes the count bounds).
func spanBytes(sp Span) int {
	n := 0
	for k, v := range sp.Attributes {
		n += len(k) + len(v)
	}
	return n
}

// spanOut takes a span's bytes out of b's account.
func (m *memory) spanOut(b *bucket, sp Span) {
	n := spanBytes(sp)
	b.bytes -= n
	if !b.sessionless() {
		m.nodeBytes -= n
	}
}

func (m *memory) bucketFor(sid string) *bucket {
	if sid == "" {
		return m.sessionless
	}
	b := m.sessions[sid]
	if b == nil {
		b = &bucket{id: sid}
		b.lru = m.lru.PushBack(b)
		m.sessions[sid] = b
	}
	return b
}

// touch moves a session to the back of the list by last write, and the
// trace written to the back of its bucket's queue: what is still being
// written is the last to go.
func (m *memory) touch(b *bucket, te *traceEntry) {
	if te != nil {
		b.traces.MoveToBack(te.elem)
	}
	if b.lru != nil {
		m.lru.MoveToBack(b.lru)
	}
}

func (m *memory) agent(b *bucket, attrs map[attribute.Key]string, delta int) {
	a := attrs[KeyAgentID]
	if a == "" {
		return
	}
	by := m.agents[a]
	if by == nil {
		if delta < 0 {
			return
		}
		by = map[string]int{}
		m.agents[a] = by
	}
	by[b.id] += delta
	if by[b.id] <= 0 {
		delete(by, b.id)
		if len(by) == 0 {
			delete(m.agents, a)
		}
	}
}

// entryFor is the trace a span or a record of traceID and session sid
// belongs to, made if it is new; a trace first written with no session that
// meets one with a session moves to that session's bucket.
func (m *memory) entryFor(traceID, sid string) *traceEntry {
	if traceID != "" {
		if te := m.traceIdx[traceID]; te != nil {
			if te.home.sessionless() && sid != "" {
				m.rehome(te, m.bucketFor(sid))
			}
			return te
		}
	}
	b := m.bucketFor(sid)
	te := &traceEntry{id: traceID, home: b}
	te.elem = b.traces.PushBack(te)
	if traceID != "" {
		m.traceIdx[traceID] = te
	}
	return te
}

func (m *memory) rehome(te *traceEntry, to *bucket) {
	from := te.home
	from.traces.Remove(te.elem)
	for _, sp := range te.spans {
		m.agent(from, sp.Attributes, -1)
		m.agent(to, sp.Attributes, 1)
		n := spanBytes(sp)
		from.bytes -= n
		to.bytes += n
		m.nodeBytes += n // from was the sessionless bucket, to a session's
	}
	for _, l := range te.logs {
		m.agent(from, l.Attributes, -1)
		m.agent(to, l.Attributes, 1)
	}
	from.spans -= len(te.spans)
	from.logs -= len(te.logs)
	to.spans += len(te.spans)
	to.logs += len(te.logs)
	m.nodeSpans += len(te.spans) // from was the sessionless bucket, to a session's
	m.nodeLogs += len(te.logs)
	te.home = to
	te.elem = to.traces.PushBack(te)
}

func (m *memory) addSpan(sp Span) {
	sb := spanBytes(sp)
	if sb > m.bounds.nodeBytes {
		return // larger than the whole ceiling: dropped, and nothing evicted for it
	}
	te := m.entryFor(sp.TraceID, sp.Attributes[KeySessionID])
	b := te.home
	m.spanArrival++
	te.spans = append(te.spans, sp)
	te.seqs = append(te.seqs, m.spanArrival)
	b.spans++
	b.bytes += sb
	if !b.sessionless() {
		m.nodeSpans++
		m.nodeBytes += sb
	}
	m.agent(b, sp.Attributes, 1)
	m.touch(b, te)
	m.enforce(b)
}

func (m *memory) addLog(l Log) {
	var b *bucket
	var te *traceEntry
	if l.TraceID == "" {
		b = m.bucketFor(l.Attributes[KeySessionID])
		b.loose = append(b.loose, l)
	} else {
		te = m.entryFor(l.TraceID, l.Attributes[KeySessionID])
		b = te.home
		te.logs = append(te.logs, l)
	}
	b.logs++
	if !b.sessionless() {
		m.nodeLogs++
	}
	m.agent(b, l.Attributes, 1)
	m.touch(b, te)
	m.enforce(b)
}

func (b *bucket) spanCap(bd storeBounds) int {
	if b.sessionless() {
		return bd.sessionlessSpans
	}
	return bd.sessionSpans
}

func (b *bucket) logCap(bd storeBounds) int {
	if b.sessionless() {
		return bd.sessionlessLogs
	}
	return bd.sessionLogs
}

// enforce brings the bucket under its caps, then the node under its
// ceilings. The only trace of a bucket is trimmed from its front, never
// dropped whole, so a turn longer than the cap still reads back its newest
// spans.
func (m *memory) enforce(b *bucket) {
	for b.spans > b.spanCap(m.bounds) {
		if !m.evictOldest(b) {
			break
		}
	}
	for b.logs > b.logCap(m.bounds) {
		// records of no trace go before a trace does
		if len(b.loose) > 0 {
			m.trimLoose(b, b.logs-b.logCap(m.bounds))
		} else if !m.evictOldest(b) {
			break
		}
	}
	for (m.nodeSpans > m.bounds.nodeSpans || m.nodeLogs > m.bounds.nodeLogs || m.nodeBytes > m.bounds.nodeBytes) && m.lru.Len() > 0 {
		victim := m.lru.Front().Value.(*bucket)
		if !m.evictOldest(victim) {
			m.drop(victim)
		}
	}
}

// evictOldest drops b's oldest trace whole (its loose records first, when it
// has no trace); a bucket whose only trace is the one written is trimmed
// from the front of that trace instead. It reports false when there is
// nothing left to drop.
func (m *memory) evictOldest(b *bucket) bool {
	if b.traces.Len() == 0 {
		if len(b.loose) == 0 {
			return false
		}
		m.trimLoose(b, max(1, b.logs-b.logCap(m.bounds)))
		if !b.sessionless() && len(b.loose) == 0 {
			m.remove(b)
		}
		return true
	}
	front := b.traces.Front()
	te := front.Value.(*traceEntry)
	if b.traces.Len() == 1 {
		// the only trace: trim its oldest spans and records, never drop it
		cs, cl := b.spans-b.spanCap(m.bounds), b.logs-b.logCap(m.bounds)
		cs, cl = max(cs, 0), max(cl, 0)
		cs, cl = min(cs, len(te.spans)), min(cl, len(te.logs))
		if cs == 0 && cl == 0 {
			// over the node's ceiling alone: the trace goes
			m.dropTrace(b, te)
			return true
		}
		for i := 0; i < cs; i++ {
			m.agent(b, te.spans[i].Attributes, -1)
			m.spanOut(b, te.spans[i])
		}
		for i := 0; i < cl; i++ {
			m.agent(b, te.logs[i].Attributes, -1)
		}
		for i := 0; i < cs; i++ {
			te.spans[i] = Span{}
		}
		for i := 0; i < cl; i++ {
			te.logs[i] = Log{}
		}
		te.spans, te.seqs, te.logs = te.spans[cs:], te.seqs[cs:], te.logs[cl:]
		b.spans -= cs
		b.logs -= cl
		if !b.sessionless() {
			m.nodeSpans -= cs
			m.nodeLogs -= cl
		}
		return true
	}
	m.dropTrace(b, te)
	return true
}

// trimLoose drops b's n oldest records of no trace.
func (m *memory) trimLoose(b *bucket, n int) {
	n = min(n, len(b.loose))
	for i := range b.loose[:n] {
		m.agent(b, b.loose[i].Attributes, -1)
		b.loose[i] = Log{} // let go of what the slice's head still points at
	}
	b.loose = b.loose[n:]
	b.logs -= n
	if !b.sessionless() {
		m.nodeLogs -= n
	}
}

// dropTrace removes te from its bucket and every index; an emptied session
// bucket goes with it.
func (m *memory) dropTrace(b *bucket, te *traceEntry) {
	b.traces.Remove(te.elem)
	if te.id != "" {
		delete(m.traceIdx, te.id)
	}
	for _, sp := range te.spans {
		m.agent(b, sp.Attributes, -1)
		m.spanOut(b, sp)
	}
	for _, l := range te.logs {
		m.agent(b, l.Attributes, -1)
	}
	b.spans -= len(te.spans)
	b.logs -= len(te.logs)
	if !b.sessionless() {
		m.nodeSpans -= len(te.spans)
		m.nodeLogs -= len(te.logs)
		if b.traces.Len() == 0 && len(b.loose) == 0 {
			m.remove(b)
		}
	}
}

func (m *memory) remove(b *bucket) {
	if b.lru != nil {
		m.lru.Remove(b.lru)
		b.lru = nil
		delete(m.sessions, b.id)
	}
}

// drop removes a session's bucket whole.
func (m *memory) drop(b *bucket) {
	for e := b.traces.Front(); e != nil; {
		next := e.Next()
		m.dropTrace(b, e.Value.(*traceEntry))
		e = next
	}
	for _, l := range b.loose {
		m.agent(b, l.Attributes, -1)
	}
	if !b.sessionless() {
		m.nodeLogs -= len(b.loose)
	}
	b.logs -= len(b.loose)
	b.loose = nil
	m.remove(b)
}

// candidates are the traces a query can match: its trace, its session's or
// the agent's (the buckets that hold the agent).
func (m *memory) candidates(q TraceQuery) []*traceEntry {
	if q.TraceID != "" {
		if te := m.traceIdx[q.TraceID]; te != nil {
			return []*traceEntry{te}
		}
		return nil
	}
	bs := m.queryBuckets(q)
	var out []*traceEntry
	for _, b := range bs {
		for e := b.traces.Front(); e != nil; e = e.Next() {
			out = append(out, e.Value.(*traceEntry))
		}
	}
	return out
}

// every bucket, the sessionless one first.
func (m *memory) all() []*bucket {
	out := []*bucket{m.sessionless}
	for e := m.lru.Front(); e != nil; e = e.Next() {
		out = append(out, e.Value.(*bucket))
	}
	return out
}

func sortLogs(ls []Log) {
	sort.Slice(ls, func(i, j int) bool { return ls[i].Seq < ls[j].Seq })
}

// appendLogs adds b's records (traced and loose) to dst, in no order: the
// reader sorts once, by arrival (Seq).
func (b *bucket) appendLogs(dst []Log) []Log {
	for e := b.traces.Front(); e != nil; e = e.Next() {
		dst = append(dst, e.Value.(*traceEntry).logs...)
	}
	return append(dst, b.loose...)
}

// filter keeps of b's spans and records only those keep says yes to.
func (m *memory) filter(b *bucket, keep func(map[attribute.Key]string) bool) {
	for e := b.traces.Front(); e != nil; {
		next := e.Next()
		te := e.Value.(*traceEntry)
		spans, seqs := te.spans[:0:0], te.seqs[:0:0]
		for i, sp := range te.spans {
			if keep(sp.Attributes) {
				spans, seqs = append(spans, sp), append(seqs, te.seqs[i])
			} else {
				m.agent(b, sp.Attributes, -1)
				m.spanOut(b, sp)
				b.spans--
				if !b.sessionless() {
					m.nodeSpans--
				}
			}
		}
		logs := te.logs[:0:0]
		for _, l := range te.logs {
			if keep(l.Attributes) {
				logs = append(logs, l)
			} else {
				m.agent(b, l.Attributes, -1)
				b.logs--
				if !b.sessionless() {
					m.nodeLogs--
				}
			}
		}
		te.spans, te.seqs, te.logs = spans, seqs, logs
		if len(spans) == 0 && len(logs) == 0 {
			m.dropTrace(b, te)
		}
		e = next
	}
	loose := b.loose[:0:0]
	for _, l := range b.loose {
		if keep(l.Attributes) {
			loose = append(loose, l)
		} else {
			m.agent(b, l.Attributes, -1)
			b.logs--
			if !b.sessionless() {
				m.nodeLogs--
			}
		}
	}
	b.loose = loose
	if !b.sessionless() && b.traces.Len() == 0 && len(b.loose) == 0 {
		m.remove(b)
	}
}

// queryBuckets are the buckets whose records a trace query can match.
func (m *memory) queryBuckets(q TraceQuery) []*bucket {
	var bs []*bucket
	if q.SessionID != "" {
		if b := m.sessions[q.SessionID]; b != nil {
			bs = append(bs, b)
		}
	} else if q.AgentID != "" {
		for id := range m.agents[q.AgentID] {
			if id == "" {
				bs = append(bs, m.sessionless)
			} else if b := m.sessions[id]; b != nil {
				bs = append(bs, b)
			}
		}
	}
	return bs
}
