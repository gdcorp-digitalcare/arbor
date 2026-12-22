package telemetry

import (
	"context"
	"runtime/metrics"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Dims are the dimensions every exported series may carry beside its own:
// the node, the app and the agent definition, and, where a session is
// known (a turn's series), the release and revision it pinned. Never a
// session or an agent id: those are unbounded, and a session's rollups are
// read from the ledger, not from metrics.
type Dims struct {
	Node, App, Definition string
	Release               string
	Revision              int
	// Ingress is the session's ingress (KeyIngress), where it has one.
	Ingress string
	// Kind is the session's kind (KeySessionKind), where a session is known.
	Kind string
}

// Attributes renders the non-empty dims under their facet keys.
func (d Dims) Attributes() []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, 8)
	if d.Node != "" {
		out = append(out, KeyNodeID.String(d.Node))
	}
	if d.App != "" {
		out = append(out, KeyBundleApp.String(d.App))
	}
	if d.Definition != "" {
		out = append(out, KeyDefinitionURN.String(d.Definition))
	}
	if d.Release != "" {
		out = append(out, KeyBundleRelease.String(d.Release))
	}
	if d.Revision != 0 {
		out = append(out, KeyBundleRevision.Int(d.Revision))
	}
	if d.Ingress != "" {
		out = append(out, KeyIngress.String(d.Ingress))
	}
	if d.Kind != "" {
		out = append(out, KeySessionKind.String(d.Kind))
	}
	return out
}

// LLMCall is one model call as the loop accounts for it: what served, how
// it ended, what it used and how long it took.
type LLMCall struct {
	Provider, Model string
	ModelProvider   string // the provider record the served (or failed) candidate named; "" for none
	Outcome         string // served | failed | cut
	Input, Output   int64  // tokens; Input excludes the cache's
	CacheRead       int64
	CacheWrite      int64
	Latency         time.Duration
}

// Metrics is the typed face of the instruments (facets.go): one method per
// thing that happened, facet attributes only. Construct it once per meter
// (Telemetry.Instruments, or NewMetrics for a bare meter); WithNode binds
// a node's id. Every method is safe on a nil *Metrics, which records
// nothing.
type Metrics struct {
	node   string
	shared *metricsShared
	// the ephemeral call histogram's attribute set per operation, built
	// once with the node (EphemeralCall)
	ephemeral map[string][]metric.RecordOption
}

type metricsShared struct {
	claims, turns, hibernates, parks, leaseLost, notices, wakeLate metric.Int64Counter
	nodeEventsDropped, traceWriteFailures                          metric.Int64Counter
	residents                                                      metric.Int64Gauge
	clockOffset                                                    metric.Float64Gauge
	turnTime, stepTime, commitTime, wakeTime, renewTime            metric.Float64Histogram
	optimizeTime                                                   metric.Float64Histogram
	tokens                                                         metric.Int64Counter
	llmLatency                                                     metric.Float64Histogram
	toolCalls                                                      metric.Int64Counter
	toolLatency                                                    metric.Float64Histogram
	cpu, gcPause                                                   metric.Float64Counter
	rss, maxRSS, heap, goroutines, fds                             metric.Int64Gauge
	storageBytes                                                   metric.Int64Gauge
	storeCalls                                                     metric.Int64Counter
	storeWork, storeWait                                           metric.Float64Counter
	booksHeld, booksBytes, booksWaiting                            metric.Int64Gauge
	booksEvictions, booksOversized, booksRestarts                  metric.Int64Counter
	booksRebuilds, booksReference, booksWaits                      metric.Int64Counter
	redisConns, redisIdle                                          metric.Int64Gauge
	redisWaits, redisTimeouts                                      metric.Int64Counter
	ephemeralTime                                                  metric.Float64Histogram

	reader *sdkmetric.ManualReader // nil without the in-memory sink
	store  *MetricStore
	// onSample are called after each Sample (OnSample)
	onSample sampleHooks

	// meter makes the meter's counters on first use (Metered): their names
	// are the producers', not known here.
	meter    metric.Meter
	metersMu sync.Mutex
	meters   map[string]metric.Int64Counter

	mu       sync.Mutex
	lastCPU  float64
	lastGC   float64
	resident map[Dims]bool // series the residents gauge has reported, so a definition that left reads zero
	storage  []StorageSource
	// the store's totals as last read (MeasureStoreCalls), by method
	storeRead func() []StoreCalls
	storeLast map[string]StoreCalls
	// the books' figures as last read (MeasureBooks)
	booksRead func() BookCounts
	booksLast BookCounts
	// the Redis pools' counters as last read (MeasureRedisPools), by pool
	redisRead func() []RedisPoolCounts
	redisLast map[string]RedisPoolCounts
}

// Histogram bounds, in seconds.
var (
	// a wake's wait: the defaults' poll interval (1 s), lease (30 s) and idle
	// hold plus a poll (301 s) fall in three different buckets
	// a lease renewal: a healthy store answers in milliseconds; the buckets
	// resolve the call's deadline (LeaseTTL/12, 2.5 s at the defaults: 2 and
	// 2.5 and 5 sit either side of it) and end at the lease (30 s)
	renewBounds = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 2.5, 5, 10, 30}
	// a run of the SQLite store's PRAGMA optimize: microseconds when nothing
	// changed, milliseconds for an analysis under the limit (6 ms at 100,000
	// rows, 55 ms at a million); the tail is a connection held too long
	optimizeBounds = []float64{0.00001, 0.0001, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 1}
	wakeBounds     = []float64{0.001, 0.005, 0.025, 0.1, 0.3, 0.75, 1.5, 5, 20, 45, 120, 400}
	turnBounds     = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900}
	// a step on a scripted model takes a millisecond or two, a commit less
	stepBounds   = []float64{0.0005, 0.001, 0.002, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	commitBounds = []float64{0.0001, 0.00025, 0.0005, 0.001, 0.002, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	llmBounds    = []float64{0.1, 0.25, 0.5, 1, 2, 4, 8, 15, 30, 60, 120}
	// a call to the ephemeral store: 50 microseconds in memory to seconds
	// behind a blocked connection (K-55)
	ephemeralBounds = []float64{0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.1, 0.5, 5}
	toolBounds      = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
)

// NewMetrics creates the instruments on meter. Without an in-memory sink
// Sample still records the process gauges, and Window and Series read
// nothing.
func NewMetrics(meter metric.Meter) *Metrics { return newMetrics(meter, nil, nil) }

func newMetrics(meter metric.Meter, reader *sdkmetric.ManualReader, store *MetricStore) *Metrics {
	// The SDK returns a working instrument beside any registration error
	// (a duplicate name is a warning-grade one), so the errors are dropped:
	// metrics are not worth a failed boot.
	s := &metricsShared{reader: reader, store: store, resident: map[Dims]bool{}, meter: meter, meters: map[string]metric.Int64Counter{}}
	i64 := func(name, unit, desc string) metric.Int64Counter {
		c, _ := meter.Int64Counter(name, metric.WithUnit(unit), metric.WithDescription(desc))
		return c
	}
	f64 := func(name, unit, desc string) metric.Float64Counter {
		c, _ := meter.Float64Counter(name, metric.WithUnit(unit), metric.WithDescription(desc))
		return c
	}
	gauge := func(name, unit, desc string) metric.Int64Gauge {
		g, _ := meter.Int64Gauge(name, metric.WithUnit(unit), metric.WithDescription(desc))
		return g
	}
	hist := func(name, desc string, bounds []float64) metric.Float64Histogram {
		h, _ := meter.Float64Histogram(name, metric.WithUnit("s"), metric.WithDescription(desc), metric.WithExplicitBucketBoundaries(bounds...))
		return h
	}
	s.cpu = f64(MetricProcessCPU, "s", "process CPU time, user and system")
	s.gcPause = f64(MetricProcessGCPause, "s", "stop-the-world GC pause, in CPU-seconds (pause time times GOMAXPROCS)")
	s.rss = gauge(MetricProcessRSS, "By", "resident set size")
	s.maxRSS = gauge(MetricProcessMaxRSS, "By", "peak resident set size")
	s.heap = gauge(MetricProcessHeap, "By", "live heap object bytes")
	s.goroutines = gauge(MetricProcessGoroutines, "{goroutine}", "live goroutines")
	s.fds = gauge(MetricProcessFDs, "{fd}", "open file descriptors")
	s.storageBytes = gauge(MetricNodeStorage, "By", "what the node keeps on its own disk, by storage.kind")
	s.storeCalls = i64(MetricStoreCalls, "{call}", "the coordination store's calls, by method")
	s.storeWork = f64(MetricStoreCallTime, "s", "the coordination store's calls' work, from the transaction's begin to the lock's release, by method; a counter of seconds fed from the store's totals at each sample, not a histogram: the growth of a sum does not say how it was spread over the calls")
	s.storeWait = f64(MetricStoreCallWait, "s", "the coordination store's calls' waits, for its lock or its connection (store.phase), by method; a counter of seconds fed from the store's totals at each sample, not a histogram: the growth of a sum does not say how it was spread over the calls")
	s.booksHeld = gauge(MetricBooksHeld, "{book}", "the sessions' activity books the node holds")
	s.booksBytes = gauge(MetricBooksBytes, "By", "the held activity books' estimated bytes")
	s.booksWaiting = gauge(MetricBooksWaiting, "{assembly}", "activity book assemblies the guard sends to the reference's walk, queued at the node's gate now")
	s.booksWaits = i64(MetricBooksWaits, "{assembly}", "activity book assemblies the guard sends to the reference's walk that had to queue at the node's gate")
	s.booksEvictions = i64(MetricBooksEvictions, "{book}", "activity books evicted to keep the budget, or not kept for want of room")
	s.booksOversized = i64(MetricBooksOversized, "{book}", "activity books over the whole budget by themselves, served and not kept")
	s.booksRestarts = i64(MetricBooksRestarts, "{fold}", "kept activity books whose Ledger rows' fold started over from the first row")
	s.booksRebuilds = i64(MetricBooksRebuilds, "{walk}", "the activity walk's folds walked again from the first row, by books.cause")
	s.booksReference = i64(MetricBooksReference, "{book}", "activity books the reference's walk assembled from the first row in place of the walk's fold, by books.cause")
	s.redisConns = gauge(MetricRedisPoolConnections, "{connection}", "connections in a Redis client's pool now, idle or in use, by redis.pool")
	s.redisIdle = gauge(MetricRedisPoolIdle, "{connection}", "idle connections in a Redis client's pool now, by redis.pool")
	s.redisWaits = i64(MetricRedisPoolWaits, "{call}", "calls that had to wait for a connection of a Redis client's pool, by redis.pool")
	s.redisTimeouts = i64(MetricRedisPoolTimeouts, "{call}", "calls that gave up waiting for a connection of a Redis client's pool, by redis.pool")
	s.claims = i64(MetricRuntimeClaims, "{claim}", "leases taken")
	s.turns = i64(MetricRuntimeTurns, "{turn}", "turns ended, by exit")
	s.hibernates = i64(MetricRuntimeHibernates, "{lease}", "idle leases given back")
	s.parks = i64(MetricRuntimeParks, "{turn}", "turns parked, by reason")
	s.notices = i64(MetricRuntimeNotices, "{notice}", "work notices taken off the watch, by what became of them (notice.outcome)")
	s.wakeLate = i64(MetricRuntimeWakeLate, "{wake}", "late wakes the node could tell apart, by cause (wake.late.cause)")
	s.nodeEventsDropped = i64(MetricRuntimeNodeEventsDropped, "{event}", "node events dropped before they reached their window, by window (node_events.window)")
	s.traceWriteFailures = i64(MetricTraceWriteFailures, "{write}", "writes of the shared trace store that failed, by signal (telemetry.signal)")
	s.leaseLost = i64(MetricRuntimeLeaseLost, "{lease}", "leases a renewal lost")
	s.residents = gauge(MetricRuntimeResidents, "{lease}", "leases held now")
	s.clockOffset, _ = meter.Float64Gauge(MetricRuntimeClockOffset, metric.WithUnit("s"), metric.WithDescription("the coordination store's clock less the node's, as the last renewal tick read it (positive: the node is behind)"))
	s.turnTime = hist(MetricRuntimeTurnTime, "turn wall time, by exit", turnBounds)
	s.wakeTime = hist(MetricRuntimeWakeTime, "a turn's wait from its due message (or the end of the actor's previous turn, if later) to its start, by route", wakeBounds)
	s.renewTime = hist(MetricRuntimeRenewTime, "a lease renewal call's wall time on the node's clock, by outcome (renew.outcome)", renewBounds)
	s.optimizeTime = hist(MetricStoreOptimizeTime, "a run of the SQLite store's PRAGMA optimize: how long it held the store's one connection, by trigger (optimize.trigger) and outcome (optimize.outcome)", optimizeBounds)
	s.stepTime = hist(MetricRuntimeStepTime, "a committed step's wall time, from the turn's previous commit to its own, its calls included", stepBounds)
	s.commitTime = hist(MetricRuntimeCommitTime, "a successful commit's wall time in the store", commitBounds)
	s.tokens = i64(MetricLLMTokens, "{token}", "model tokens, by direction")
	s.llmLatency = hist(MetricLLMLatency, "model call wall time, fallbacks included", llmBounds)
	s.toolCalls = i64(MetricToolCalls, "{call}", "tool calls, by outcome")
	s.toolLatency = hist(MetricToolLatency, "tool call wall time", toolBounds)
	s.ephemeralTime = hist(MetricEphemeralCallTime, "a call to the ephemeral store, by operation (ephemeral.op); a blocking read is not timed", ephemeralBounds)
	return (&Metrics{shared: s}).withEphemeral()
}

// EphemeralOps are the values of KeyEphemeralOp: one per method of
// domain.EphemeralStore, in the interface's order. A blocking ReadStreams is
// not among the calls timed; the non-blocking one is read_streams.
func EphemeralOps() []string {
	return []string{"append_stream", "read_streams", "stream_info", "stream_expiry", "hash_set", "hash_get", "hash_get_all", "hash_del", "set", "get", "del"}
}

// withEphemeral builds the attribute set of each operation for m's node.
func (m *Metrics) withEphemeral() *Metrics {
	ops := EphemeralOps()
	m.ephemeral = make(map[string][]metric.RecordOption, len(ops))
	for _, op := range ops {
		m.ephemeral[op] = []metric.RecordOption{m.attrs(Dims{}, KeyEphemeralOp.String(op))}
	}
	return m
}

// EphemeralCall records one call to the ephemeral store and how long it took,
// whether it failed or not (MetricEphemeralCallTime). op is one of
// EphemeralOps.
func (m *Metrics) EphemeralCall(ctx context.Context, op string, took time.Duration) {
	if m == nil {
		return
	}
	// the option slice is built once per operation and passed whole: a
	// variadic call to an interface method would box a fresh one each call
	opts, ok := m.ephemeral[op]
	if !ok {
		opts = []metric.RecordOption{m.attrs(Dims{}, KeyEphemeralOp.String(op))}
	}
	m.shared.ephemeralTime.Record(ctx, took.Seconds(), opts...)
}

// WithNode returns m stamping node on every series whose Dims name none.
func (m *Metrics) WithNode(node string) *Metrics {
	if m == nil {
		return nil
	}
	return (&Metrics{node: node, shared: m.shared}).withEphemeral()
}

func (m *Metrics) attrs(d Dims, extra ...attribute.KeyValue) metric.MeasurementOption {
	if d.Node == "" {
		d.Node = m.node
	}
	return metric.WithAttributes(append(d.Attributes(), extra...)...)
}

// Claimed counts a lease taken.
func (m *Metrics) Claimed(ctx context.Context, d Dims) {
	if m == nil {
		return
	}
	m.shared.claims.Add(ctx, 1, m.attrs(d))
}

// TurnEnded counts a turn by how it ended and records how long it ran.
func (m *Metrics) TurnEnded(ctx context.Context, d Dims, exit string, took time.Duration) {
	if m == nil {
		return
	}
	opt := m.attrs(d, KeyTurnExit.String(exit))
	m.shared.turns.Add(ctx, 1, opt)
	m.shared.turnTime.Record(ctx, took.Seconds(), opt)
}

// WakeBounds are the wake histogram's bucket bounds, in seconds (a fresh slice).
func WakeBounds() []float64 { return append([]float64(nil), wakeBounds...) }

// Woke records the wait of a turn that has begun (MetricRuntimeWakeTime): from
// the later of its earliest due message and the end of the actor's previous
// turn, to its start. via is the route (KeyTurnVia); the series carries it and
// the node, nothing else. A negative wait (two clocks differing) records as zero.
func (m *Metrics) Woke(ctx context.Context, via string, wait time.Duration) {
	if m == nil {
		return
	}
	if wait < 0 {
		wait = 0
	}
	m.shared.wakeTime.Record(ctx, wait.Seconds(), m.attrs(Dims{}, KeyTurnVia.String(via)))
}

// RenewBounds are the renewal histogram's bucket bounds, in seconds (a fresh slice).
func RenewBounds() []float64 { return append([]float64(nil), renewBounds...) }

// Renewed records how long one lease renewal call took
// (MetricRuntimeRenewTime), by how it ended (KeyRenewOutcome: ok, failed, or
// deadline for one that ran past its deadline). The series carries the node
// and the outcome, nothing else.
func (m *Metrics) Renewed(ctx context.Context, outcome string, took time.Duration) {
	if m == nil {
		return
	}
	if took < 0 {
		took = 0
	}
	m.shared.renewTime.Record(ctx, took.Seconds(), m.attrs(Dims{}, KeyRenewOutcome.String(outcome)))
}

// StoreOptimized records one run of the SQLite store's PRAGMA optimize
// (MetricStoreOptimizeTime): what asked for it (KeyOptimizeTrigger: open or
// periodic), how it ended (KeyOptimizeOutcome: ok or failed) and how long it
// held the connection.
func (m *Metrics) StoreOptimized(ctx context.Context, trigger, outcome string, took time.Duration) {
	if m == nil {
		return
	}
	if took < 0 {
		took = 0
	}
	m.shared.optimizeTime.Record(ctx, took.Seconds(), m.attrs(Dims{}, KeyOptimizeTrigger.String(trigger), KeyOptimizeOutcome.String(outcome)))
}

// StepEnded records a committed step's wall time: from the end of the
// turn's previous commit (or its Receive's start) to its own commit
// returning (MetricRuntimeStepTime).
func (m *Metrics) StepEnded(ctx context.Context, d Dims, took time.Duration) {
	if m == nil {
		return
	}
	m.shared.stepTime.Record(ctx, took.Seconds(), m.attrs(d))
}

// Committed records one successful commit's wall time in the store
// (MetricRuntimeCommitTime).
func (m *Metrics) Committed(ctx context.Context, d Dims, took time.Duration) {
	if m == nil {
		return
	}
	m.shared.commitTime.Record(ctx, took.Seconds(), m.attrs(d))
}

// Hibernated counts an idle lease given back.
func (m *Metrics) Hibernated(ctx context.Context, d Dims) {
	if m == nil {
		return
	}
	m.shared.hibernates.Add(ctx, 1, m.attrs(d))
}

// Parked counts a turn parked, by reason.
func (m *Metrics) Parked(ctx context.Context, d Dims, reason string) {
	if m == nil {
		return
	}
	m.shared.parks.Add(ctx, 1, m.attrs(d, KeyParkReason.String(reason)))
}

// Noticed counts a work notice taken off the watch, by what became of it
// (KeyNoticeOutcome: the domain's Notice values). It carries the node alone:
// never an agent, a session or a hint.
func (m *Metrics) Noticed(ctx context.Context, outcome string) {
	if m == nil {
		return
	}
	m.shared.notices.Add(ctx, 1, m.attrs(Dims{}, KeyNoticeOutcome.String(outcome)))
}

// NoticesMerged counts work notices the store's watch folded into one it
// handed over (K-57), under the outcome Merged of the same counter: what the
// store raised is what the node took plus these.
func (m *Metrics) NoticesMerged(ctx context.Context, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.shared.notices.Add(ctx, int64(n), m.attrs(Dims{}, KeyNoticeOutcome.String("merged")))
}

// WakeLate counts a late wake by its cause (KeyWakeLateCause: the WakeLate*
// values). It carries the node alone: never an agent, a session or a message.
func (m *Metrics) WakeLate(ctx context.Context, cause string) {
	if m == nil {
		return
	}
	m.shared.wakeLate.Add(ctx, 1, m.attrs(Dims{}, KeyWakeLateCause.String(cause)))
}

// ClockOffset records the coordination store's clock less the node's, as a
// renewal tick read it (MetricRuntimeClockOffset). It carries the node alone.
func (m *Metrics) ClockOffset(ctx context.Context, offset time.Duration) {
	if m == nil {
		return
	}
	m.shared.clockOffset.Record(ctx, offset.Seconds(), m.attrs(Dims{}))
}

// NodeEventsDropped counts a node event dropped before it reached its
// window (KeyNodeEventsWindow: the NodeEventsWindow* values). It carries the
// node alone.
func (m *Metrics) NodeEventsDropped(ctx context.Context, window string) {
	if m == nil {
		return
	}
	m.shared.nodeEventsDropped.Add(ctx, 1, m.attrs(Dims{}, KeyNodeEventsWindow.String(window)))
}

// TraceWriteFailed counts one failed write of the shared trace store
// (KeyTelemetrySignal: spans or logs). It carries the node alone.
func (m *Metrics) TraceWriteFailed(ctx context.Context, signal string) {
	if m == nil {
		return
	}
	m.shared.traceWriteFailures.Add(ctx, 1, m.attrs(Dims{}, KeyTelemetrySignal.String(signal)))
}

// LeaseLost counts a lease a renewal did not keep.
func (m *Metrics) LeaseLost(ctx context.Context, d Dims) {
	if m == nil {
		return
	}
	m.shared.leaseLost.Add(ctx, 1, m.attrs(d))
}

// Residents records the leases held now, per dims. A dims reported before
// and absent now reads zero, so a definition that left does not linger at
// its last count.
func (m *Metrics) Residents(ctx context.Context, counts map[Dims]int) {
	if m == nil {
		return
	}
	s := m.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	for d := range s.resident {
		if _, ok := counts[d]; !ok {
			s.residents.Record(ctx, 0, m.attrs(d))
		}
	}
	for d, n := range counts {
		s.resident[d] = true
		s.residents.Record(ctx, int64(n), m.attrs(d))
	}
}

// LLMCalled records one model call's tokens, by direction, and latency.
// The gateway counts the call itself and its cost (MetricLLMCalls,
// MetricLLMCostMicros), one per attempt.
func (m *Metrics) LLMCalled(ctx context.Context, d Dims, c LLMCall) {
	if m == nil {
		return
	}
	model := []attribute.KeyValue{KeyLLMProvider.String(c.Provider), KeyLLMModel.String(c.Model), KeyModelProvider.String(c.ModelProvider)}
	for _, t := range []struct {
		dir string
		n   int64
	}{{"input", c.Input}, {"output", c.Output}, {"cache_read", c.CacheRead}, {"cache_write", c.CacheWrite}} {
		if t.n > 0 {
			m.shared.tokens.Add(ctx, t.n, m.attrs(d, append(model, KeyTokenDirection.String(t.dir))...))
		}
	}
	m.shared.llmLatency.Record(ctx, c.Latency.Seconds(), m.attrs(d, append(model, KeyLLMOutcome.String(c.Outcome))...))
}

// ToolCalled counts a tool call that ran (ToolOK or ToolError) and records
// its latency.
func (m *Metrics) ToolCalled(ctx context.Context, d Dims, tool, outcome string, took time.Duration) {
	if m == nil {
		return
	}
	opt := m.attrs(d, KeyToolName.String(tool), KeyToolOutcome.String(outcome))
	m.shared.toolCalls.Add(ctx, 1, opt)
	m.shared.toolLatency.Record(ctx, took.Seconds(), opt)
}

// ToolRefused counts a tool call that never ran (ToolBlocked, ToolDenied).
func (m *Metrics) ToolRefused(ctx context.Context, d Dims, tool, outcome string) {
	if m == nil {
		return
	}
	m.shared.toolCalls.Add(ctx, 1, m.attrs(d, KeyToolName.String(tool), KeyToolOutcome.String(outcome)))
}

// Metered records what a commit added to the meter's counters, one
// instrument per counter (MetricMeterPrefix + its name; a name an
// instrument cannot carry has its other characters replaced by _).
func (m *Metrics) Metered(ctx context.Context, d Dims, added map[string]int64) {
	if m == nil || len(added) == 0 {
		return
	}
	for name, n := range added {
		if n == 0 {
			continue
		}
		m.meterCounter(name).Add(ctx, n, m.attrs(d))
	}
}

func (m *Metrics) meterCounter(name string) metric.Int64Counter {
	s := m.shared
	s.metersMu.Lock()
	defer s.metersMu.Unlock()
	if c, ok := s.meters[name]; ok {
		return c
	}
	c, _ := s.meter.Int64Counter(MetricMeterPrefix+instrumentName(name), metric.WithDescription("what commits added to the meter's "+name+" counter"))
	s.meters[name] = c
	return c
}

// instrumentName keeps the characters an instrument name allows.
func instrumentName(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || c == '/') {
			b[i] = '_'
		}
	}
	if len(b) == 0 {
		return "_"
	}
	return string(b)
}

// Sample records the process gauges and the node's storage
// (MeasureStorage), then (with the in-memory sink) reads
// every instrument into the metric store at now. The node calls it every
// reflect tick; now comes from its clock.
func (m *Metrics) Sample(ctx context.Context, now time.Time) error {
	if m == nil {
		return nil
	}
	s := m.shared
	p := readProcess()
	opt := m.attrs(Dims{})
	s.mu.Lock()
	if p.cpuOK && p.cpu >= s.lastCPU {
		s.cpu.Add(ctx, p.cpu-s.lastCPU, opt)
		s.lastCPU = p.cpu
	}
	if p.gcPause >= s.lastGC {
		s.gcPause.Add(ctx, p.gcPause-s.lastGC, opt)
		s.lastGC = p.gcPause
	}
	s.mu.Unlock()
	if p.rssOK {
		s.rss.Record(ctx, p.rss, opt)
	}
	if p.maxRSSOK {
		s.maxRSS.Record(ctx, p.maxRSS, opt)
	}
	if p.fdsOK {
		s.fds.Record(ctx, p.fds, opt)
	}
	s.heap.Record(ctx, p.heap, opt)
	s.goroutines.Record(ctx, p.goroutines, opt)
	m.sampleStorage(ctx)
	m.sampleStoreCalls(ctx)
	m.sampleBooks(ctx)
	m.sampleRedisPools(ctx)
	if s.reader == nil {
		return nil
	}
	var rm metricdata.ResourceMetrics
	if err := s.reader.Collect(ctx, &rm); err != nil {
		return err
	}
	s.store.Record(now, &rm)
	m.sampled(ctx, now)
	return nil
}

// Window reads every series over the window since (MetricStore.Window);
// nil without the in-memory sink.
func (m *Metrics) Window(since time.Time) []WindowStat {
	if m == nil || m.shared.store == nil {
		return nil
	}
	return m.shared.store.Window(since)
}

// Series reads the series named name since since (MetricStore.Series);
// nil without the in-memory sink.
func (m *Metrics) Series(name string, since time.Time) []MetricSeries {
	if m == nil || m.shared.store == nil {
		return nil
	}
	return m.shared.store.Series(name, since)
}

// process is one reading of the process; a field the platform cannot
// supply is not ok and is not recorded.
type process struct {
	cpu          float64
	cpuOK        bool
	rss, fds     int64
	rssOK, fdsOK bool
	maxRSS       int64
	maxRSSOK     bool
	heap         int64
	goroutines   int64
	gcPause      float64
}

func readProcess() process {
	var p process
	p.cpu, p.cpuOK = processCPU()
	p.rss, p.rssOK = processRSS()
	p.maxRSS, p.maxRSSOK = processMaxRSS()
	p.fds, p.fdsOK = processFDs()
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/sched/goroutines:goroutines"},
		{Name: "/cpu/classes/gc/pause:cpu-seconds"},
	}
	metrics.Read(samples)
	if v := samples[0].Value; v.Kind() == metrics.KindUint64 {
		p.heap = int64(v.Uint64())
	}
	if v := samples[1].Value; v.Kind() == metrics.KindUint64 {
		p.goroutines = int64(v.Uint64())
	}
	if v := samples[2].Value; v.Kind() == metrics.KindFloat64 {
		p.gcPause = v.Float64()
	}
	return p
}
