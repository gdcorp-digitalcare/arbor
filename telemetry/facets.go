// Package telemetry owns OTEL setup, the facet vocabulary stamped on every
// span, log, and metric, and an in-memory store queryable from the CLI.
package telemetry

import (
	"context"
	"sort"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
)

// Facet keys. These are the only attribute names used for domain identifiers;
// add one here when a domain entity gains an ID rather than inventing an
// ad-hoc name at the call site.
const (
	KeySessionID attribute.Key = "session.id"
	// KeySessionKind is the session's kind (domain.SessionKind: live or
	// replay; model.md §2.12 "Replays"): bounded, so a metric carries it,
	// and the stats leave a replay's series out by it.
	KeySessionKind   attribute.Key = "session.kind"
	KeyAgentID       attribute.Key = "agent.id"
	KeyAgentParentID attribute.Key = "agent.parent_id"
	KeyDefinitionURN attribute.Key = "agent.definition_urn"
	KeyAgentPhase    attribute.Key = "agent.phase"
	KeyTurnEpoch     attribute.Key = "turn.epoch"
	KeyTurnStep      attribute.Key = "turn.step"
	KeyMessageKind   attribute.Key = "message.kind"
	KeyMessageSeq    attribute.Key = "message.seq"
	KeyNodeID        attribute.Key = "node.id"
	KeyBundleApp     attribute.Key = "bundle.app"
	KeyBundleRelease attribute.Key = "bundle.release" // the release's version (semver, "1.2.0")
	// KeyBundleRevision is the revision (rN): a release and a settings
	// snapshot, what labels name and sessions pin (model.md §6).
	KeyBundleRevision attribute.Key = "bundle.revision"
	// KeyIngress is the ingress a session was opened through (its label
	// "arbor.ingress"; docs/2026-10-23-design-ingress.md §3.3): bounded,
	// operator-named; what the stats group by. A session opened on an
	// explicit revision has none.
	KeyIngress  attribute.Key = "session.ingress"
	KeyIdentity attribute.Key = "identity.subject"
	// KeyIdentityAuthenticated is whether the authenticator chain handled a
	// credential the caller presented ("true"), as against anonymity
	// ("false"), stamped by the edge beside KeyIdentity on a request span:
	//   - authn: a bad or expired credential is 401 and never reaches the
	//     stamp (absent); no credential is "false"; a verified one "true".
	//   - publicAuthn: no credential, a bad one, or a token for another app
	//     on an app's public route is read as none, "false".
	//   - an anonymous participant's minted session token is a credential
	//     the node verified: "true" (a stated choice: their refusals carry a
	//     trace id, and sit under the session's index cap).
	// The fleet's trace store keeps a 4xx request's span only when "true"
	// (TraceFilter); a 5xx is kept whatever it says.
	KeyIdentityAuthenticated attribute.Key = "identity.authenticated"
	// KeyPartition is a session's partition (model.md §2.1): the app's
	// tenant key, control data as a label is; what a partition's erase is
	// recorded under.
	KeyPartition attribute.Key = "session.partition"
	// KeyParticipantRole is the role of the participant whose message woke
	// the turn (model.md §4 "Participants"): control data, app-declared and
	// bounded. Never the participant's subject or name.
	KeyParticipantRole attribute.Key = "participant.role"
	// KeyModule is the resource module a span or a log line is about
	// (docs/2026-10-04-design-resource.md): its name, node-registered and bounded.
	KeyModule attribute.Key = "module.name"
)

// Model call keys, stamped by the model gateway on every attempt
// (model.md §17.2). The model is the one that served, never the one the
// policy intended.
const (
	KeyLLMProvider attribute.Key = "llm.provider" // the API that served: chat | responses | anthropic
	// KeyModelProvider is the fleet's provider record the model config
	// named (docs/2026-10-08-design-providers.md), "" when it named none: the stats
	// and the price per provider group by it.
	KeyModelProvider    attribute.Key = "model.provider"
	KeyLLMModel         attribute.Key = "llm.model"         // as served
	KeyLLMRequestModel  attribute.Key = "llm.request_model" // as asked for
	KeyLLMCandidateRank attribute.Key = "llm.candidate_rank"
	KeyLLMAttempt       attribute.Key = "llm.attempt"
	KeyLLMFinish        attribute.Key = "llm.finish"
	KeyLLMErrorClass    attribute.Key = "llm.error_class"
	KeyLLMOutcome       attribute.Key = "llm.outcome" // served | retried | fell_back | refused | failed

	KeyUsageInput      attribute.Key = "llm.usage.input"
	KeyUsageOutput     attribute.Key = "llm.usage.output"
	KeyUsageCacheRead  attribute.Key = "llm.usage.cache_read"
	KeyUsageCacheWrite attribute.Key = "llm.usage.cache_write"
	KeyUsageReasoning  attribute.Key = "llm.usage.reasoning"

	KeyCostMicros       attribute.Key = "cost.micros" // absent when the cost is unpriced: unknown is not zero
	KeyCostSource       attribute.Key = "cost.source"
	KeyCostSheetVersion attribute.Key = "cost.sheet_version"
)

// The gateway's detours within one call, as events on the call span
// (GenAIEvents): a candidate passed over, output withdrawn.
const (
	EventLLMFallback = "arbor.llm.fallback"
	EventLLMRetract  = "arbor.llm.retract"

	KeyLLMDetourReason  attribute.Key = "llm.detour.reason"
	KeyLLMRetractedText attribute.Key = "llm.retracted_text" // content mode only
	// KeyGenAIContentTruncated says a content attribute was cut to the cap.
	KeyGenAIContentTruncated attribute.Key = "llm.content_truncated"
)

// OpenTelemetry GenAI semantic conventions (semantic-conventions-genai,
// docs/gen-ai/gen-ai-spans.md, the inference client span), stamped on
// every model call span so any OTel backend (Langfuse included) reads the
// call as a generation. gen_ai.system is gone from the registry;
// gen_ai.provider.name replaced it.
const (
	KeyGenAIOperation          attribute.Key = "gen_ai.operation.name" // "chat"
	KeyGenAIProvider           attribute.Key = "gen_ai.provider.name"
	KeyGenAIRequestModel       attribute.Key = "gen_ai.request.model"
	KeyGenAIResponseModel      attribute.Key = "gen_ai.response.model"
	KeyGenAIResponseID         attribute.Key = "gen_ai.response.id"
	KeyGenAITemperature        attribute.Key = "gen_ai.request.temperature"
	KeyGenAITopP               attribute.Key = "gen_ai.request.top_p"
	KeyGenAIMaxTokens          attribute.Key = "gen_ai.request.max_tokens"
	KeyGenAIReasoningLevel     attribute.Key = "gen_ai.request.reasoning.level"
	KeyGenAIStream             attribute.Key = "gen_ai.request.stream"
	KeyGenAIFinishReasons      attribute.Key = "gen_ai.response.finish_reasons"
	KeyGenAIInputTokens        attribute.Key = "gen_ai.usage.input_tokens" // cached tokens included
	KeyGenAIOutputTokens       attribute.Key = "gen_ai.usage.output_tokens"
	KeyGenAICacheReadTokens    attribute.Key = "gen_ai.usage.cache_read.input_tokens"
	KeyGenAICacheWriteTokens   attribute.Key = "gen_ai.usage.cache_write.input_tokens"
	KeyGenAIReasoningTokens    attribute.Key = "gen_ai.usage.reasoning.output_tokens"
	KeyGenAIConversationID     attribute.Key = "gen_ai.conversation.id" // the Arbor session
	KeyGenAISystemInstructions attribute.Key = "gen_ai.system_instructions"
	KeyGenAIInputMessages      attribute.Key = "gen_ai.input.messages"
	KeyGenAIOutputMessages     attribute.Key = "gen_ai.output.messages"
	KeyErrorType               attribute.Key = "error.type" // the exchange error's code; a failed store statement's SQLSTATE class (SpanStoreQuery)

	GenAIOperationChat = "chat"
)

// Langfuse's OpenTelemetry attributes (langfuse.com/integrations/native/
// opentelemetry): what makes the call span a generation in the session's
// Langfuse trace, with what the gen_ai keys do not say.
const (
	KeyLangfuseObservationType attribute.Key = "langfuse.observation.type" // "generation"
	KeyLangfuseSessionID       attribute.Key = "langfuse.session.id"
	KeyLangfuseTraceName       attribute.Key = "langfuse.trace.name"
	KeyLangfuseUserID          attribute.Key = "langfuse.user.id"
	KeyLangfuseInput           attribute.Key = "langfuse.observation.input"
	KeyLangfuseOutput          attribute.Key = "langfuse.observation.output"
	KeyLangfuseCostDetails     attribute.Key = "langfuse.observation.cost_details" // JSON, dollars
	KeyLangfuseLevel           attribute.Key = "langfuse.observation.level"
	KeyLangfuseStatusMessage   attribute.Key = "langfuse.observation.status_message"

	LangfuseGeneration = "generation"
)

// LangfuseMetadataKey is langfuse.observation.metadata.<name>.
func LangfuseMetadataKey(name string) attribute.Key {
	return attribute.Key("langfuse.observation.metadata." + name)
}

// KeyLogSource marks a log record that did not originate from an slog call
// of ours: a dependency writing through the standard library logger.
const (
	KeyLogSource    attribute.Key = "source"
	LogSourceStdlog               = "stdlog"
)

// LabelKey returns the facet key for a session label: session.label.<name>.
func LabelKey(name string) attribute.Key { return attribute.Key("session.label." + name) }

// LabelAttributes renders session labels as session.label.<k> attributes,
// sorted by key so the set is deterministic. Empty values are skipped for
// the same reason zero-valued facets are: an empty string is no facet.
func LabelAttributes(labels map[string]string) []attribute.KeyValue {
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]attribute.KeyValue, 0, len(keys))
	for _, k := range keys {
		out = append(out, LabelKey(k).String(labels[k]))
	}
	return out
}

// Facets is the typed set of domain identifiers stamped on telemetry. Zero
// values are omitted so a partially known context never emits empty strings.
type Facets struct {
	SessionID     string
	SessionKind   string // live or replay, the session's kind
	AgentID       string
	AgentParentID string
	DefinitionURN string
	Phase         string
	Epoch         int64
	Step          int
	MessageKind   string
	MessageSeq    int64
	NodeID        string
	BundleApp     string
	BundleRelease string
	// BundleRevision is the revision (rN) a session pinned or a label names.
	BundleRevision int
	// Ingress is the ingress the session was opened through, when it was.
	Ingress  string
	Identity string
	// ParticipantRole is the waking message's speaker role, when it has one.
	ParticipantRole string
}

// Attributes renders the non-zero facets as OTEL attributes.
func (f Facets) Attributes() []attribute.KeyValue {
	var out []attribute.KeyValue
	str := func(k attribute.Key, v string) {
		if v != "" {
			out = append(out, k.String(v))
		}
	}
	str(KeySessionID, f.SessionID)
	str(KeySessionKind, f.SessionKind)
	str(KeyAgentID, f.AgentID)
	str(KeyAgentParentID, f.AgentParentID)
	str(KeyDefinitionURN, f.DefinitionURN)
	str(KeyAgentPhase, f.Phase)
	if f.Epoch != 0 {
		out = append(out, KeyTurnEpoch.String(strconv.FormatInt(f.Epoch, 10)))
	}
	if f.Step != 0 {
		out = append(out, KeyTurnStep.Int(f.Step))
	}
	str(KeyMessageKind, f.MessageKind)
	if f.MessageSeq != 0 {
		out = append(out, KeyMessageSeq.Int64(f.MessageSeq))
	}
	str(KeyNodeID, f.NodeID)
	str(KeyBundleApp, f.BundleApp)
	if f.BundleRelease != "" {
		out = append(out, KeyBundleRelease.String(f.BundleRelease))
	}
	if f.BundleRevision != 0 {
		out = append(out, KeyBundleRevision.Int(f.BundleRevision))
	}
	str(KeyIngress, f.Ingress)
	str(KeyIdentity, f.Identity)
	str(KeyParticipantRole, f.ParticipantRole)
	return out
}

// Instruments (model.md §11 "Metrics and views", §17.4): stamped with the
// same facet keys as spans, so a metric slices the way a trace does. The
// dimensions are bounded: node.id, bundle.app, agent.definition_urn and the
// instrument's own (provider, model, tool, outcome); never session.id or
// agent.id. Every series but the gateway's (model/gateway) is recorded
// through Metrics (metrics.go).
const (
	// The model gateway's, one per attempt: by llm.provider, llm.model (what
	// served, falling back to what was asked for when nothing served),
	// llm.outcome, llm.error_class (cost and unpriced by the same llm.model
	// and cost.source), with node.id, bundle.app and agent.definition_urn
	// from the call's facets. Every series shares llm.model so a view can
	// group a model's calls and its spend on one row (the soak rerun,
	// 2026-10-02); llm.request_model stays on the attempt span only.
	MetricLLMCalls           = "arbor.llm.calls"
	MetricLLMCostMicros      = "arbor.llm.cost_micros"
	MetricLLMUnpriced        = "arbor.llm.unpriced"        // calls no sheet could price, by llm.provider, llm.model
	MetricBreakerTransitions = "arbor.breaker.transitions" // by breaker.circuit, breaker.state
	// MetricTurns was the runtime's turn counter by turn.outcome; the
	// runtime now counts MetricRuntimeTurns by turn.exit.
	MetricTurns = "arbor.turns"

	// The process, sampled every reflect tick (Metrics.Sample).
	MetricProcessCPU        = "arbor.process.cpu.seconds"          // counter: user+system CPU
	MetricProcessRSS        = "arbor.process.memory.rss_bytes"     // gauge (Linux)
	MetricProcessMaxRSS     = "arbor.process.memory.max_rss_bytes" // gauge: the peak resident set (getrusage; every Unix)
	MetricProcessHeap       = "arbor.process.memory.heap_bytes"    // gauge: live heap objects
	MetricProcessGoroutines = "arbor.process.goroutines"           // gauge
	MetricProcessGCPause    = "arbor.process.gc.pause_seconds"     // counter: stop-the-world GC pause time
	MetricProcessFDs        = "arbor.process.fds"                  // gauge: open descriptors (Linux)
	// MetricNodeStorage is what the node keeps on its own disk, by
	// storage.kind (database | blobs) and storage.backend: the SQLite file
	// with its WAL, the local artifact directory's total; zero where the
	// node cannot measure it (Postgres, S3). Sampled every reflect tick.
	MetricNodeStorage       = "arbor.node.storage_bytes"
	MetricRuntimeClaims     = "arbor.runtime.claims"                // counter: leases taken
	MetricRuntimeTurns      = "arbor.runtime.turns"                 // counter by turn.exit
	MetricRuntimeHibernates = "arbor.runtime.hibernates"            // counter: idle leases given back
	MetricRuntimeParks      = "arbor.runtime.parks"                 // counter by park.reason
	MetricRuntimeLeaseLost  = "arbor.runtime.lease.lost"            // counter: renewals that lost the lease
	MetricRuntimeNotices    = "arbor.runtime.notices"               // counter by notice.outcome: work notices taken off the watch
	MetricRuntimeResidents  = "arbor.runtime.residents"             // gauge: leases held now
	MetricRuntimeTurnTime   = "arbor.runtime.turn.duration_seconds" // histogram by turn.exit
	// MetricRuntimeWakeTime is the wait from the later of a turn's earliest
	// due message and the end of the actor's previous turn on this node to
	// the turn's start, by turn.via (notice | poll | resident); docs/model.md.
	MetricRuntimeWakeTime = "arbor.runtime.wake.duration_seconds" // histogram by turn.via
	// MetricRuntimeWakeLate counts the late wakes a node can tell apart from
	// what it already reads, by wake.late.cause (WakeLate*); K-59.
	MetricRuntimeWakeLate = "arbor.runtime.wake.late" // counter by wake.late.cause
	// MetricRuntimeNodeEventsDropped counts the node events dropped before
	// they reached their window (a queue full under a slow ephemeral store,
	// the oldest dropped), by node_events.window (NodeEventsWindow*); L830.
	MetricRuntimeNodeEventsDropped = "arbor.runtime.node_events.dropped" // counter by node_events.window
	// MetricRuntimeClockOffset is the node's clock against the coordination
	// store's, as the last renewal tick read it: the store's time less the
	// node's, in seconds, signed (positive: the node is behind the store).
	// Two nodes never run a turn of one actor at once only while their
	// clocks differ by less than LeaseTTL/12 (docs/wake-path.md W20).
	MetricRuntimeClockOffset = "arbor.runtime.clock_offset_seconds" // gauge: the store's clock less the node's
	// MetricTraceWriteFailures counts the writes of the shared trace store
	// (Telemetry.ExportTraces) that failed, by telemetry.signal (spans |
	// logs): the export runs off the commit path, so a failing store costs
	// the node its traces and nothing else, and this is where it shows.
	MetricTraceWriteFailures = "arbor.telemetry.trace_write_failures" // counter by telemetry.signal
	// MetricRuntimeRenewTime is how long each lease renewal call took on the
	// node's clock, by renew.outcome (ok | failed | deadline); K-14.
	MetricRuntimeRenewTime = "arbor.runtime.lease.renew.duration_seconds" // histogram by renew.outcome
	// MetricStoreOptimizeTime is how long a run of the SQLite store's
	// PRAGMA optimize held its connection, by optimize.trigger (open |
	// periodic) and optimize.outcome (ok | failed).
	MetricStoreOptimizeTime = "arbor.store.optimize.duration_seconds" // histogram by optimize.trigger, optimize.outcome
	// MetricRuntimeStepTime is each committed step's wall time on the
	// node's clock (a checkpoint's commit is a step of its own): from the
	// end of the turn's previous commit, or the start of the behavior's
	// Receive for the first, to its own commit returning, so whatever the
	// step waited on (a model call, a tool call) is in it;
	// MetricRuntimeCommitTime is each successful CommitStep's, the store's
	// call alone. arbor.meter.steps (MetricMeterPrefix) counts the same
	// steps.
	MetricRuntimeStepTime   = "arbor.runtime.step.duration_seconds"   // histogram
	MetricRuntimeCommitTime = "arbor.runtime.commit.duration_seconds" // histogram
	MetricLLMTokens         = "arbor.llm.tokens"                      // counter by llm.token.direction, llm.provider, llm.model
	MetricLLMLatency        = "arbor.llm.latency_seconds"             // histogram by llm.provider, llm.model, llm.outcome
	MetricToolCalls         = "arbor.tool.calls"                      // counter by gen_ai.tool.name, tool.outcome
	MetricToolLatency       = "arbor.tool.latency_seconds"            // histogram by gen_ai.tool.name, tool.outcome
	// MetricMeterPrefix names one counter per meter counter (domain.Meter,
	// docs/2026-10-04-design-kernel.md §8): arbor.meter.<counter> (cost_micros,
	// tokens_in, steps, ...), what each commit added, by the usual
	// dimensions. Telemetry reads the meter; caps never read telemetry.
	MetricMeterPrefix = "arbor.meter."
	// The SQLite coordination store's calls (docs/read-write.md §8), from the
	// totals the store keeps per method (MeasureStoreCalls), the growth
	// added at every sample: how many calls, the seconds of their work, and
	// the seconds they waited, by store.phase (mutex: the store's lock;
	// connection: its one connection). Counters, not histograms: a total's
	// growth does not say how it was spread over the calls.
	MetricStoreCalls    = "arbor.store.calls"                 // counter by store.method
	MetricStoreCallTime = "arbor.store.call.duration_seconds" // counter of seconds by store.method: the work, from the transaction's begin to the lock's release
	MetricStoreCallWait = "arbor.store.call.wait_seconds"     // counter of seconds by store.method, store.phase
	// The activity books (docs/2026-11-13-design-activity-assembler.md §8, decision
	// 8), read at every sample (MeasureBooks): the books held and their
	// estimated bytes, and the growth of the evictions and of the books too
	// large to keep.
	MetricBooksHeld      = "arbor.views.books.held"      // gauge
	MetricBooksBytes     = "arbor.views.books.bytes"     // gauge: the held books' estimated bytes
	MetricBooksEvictions = "arbor.views.books.evictions" // counter
	MetricBooksOversized = "arbor.views.books.oversized" // counter: books over the whole budget, served and not kept
	MetricBooksWaiting   = "arbor.views.books.waiting"   // gauge: assemblies the guard sends to the reference's walk queued at the node's gate now (one runs at a time)
	MetricBooksWaits     = "arbor.views.books.waits"     // counter: assemblies that had to queue at the gate
	MetricBooksRestarts  = "arbor.views.books.restarts"  // counter: kept books' folds that started over from the first row
	MetricBooksRebuilds  = "arbor.views.books.rebuilds"  // counter by books.cause (late | inconsistent): the activity walk's fold walked again from the first row
	MetricBooksReference = "arbor.views.books.reference" // counter by books.cause (open_write | older_head | broken | filtered | grades): a book the reference's walk assembled in place of the fold
	// The node's Redis connection pools (docs/model.md, the ephemeral store
	// on Redis), read at every sample (MeasureRedisPools) from the client's
	// own counters, by redis.pool: commands (every call but a blocking
	// read) and readers (the blocking reads of the tails). Connections in
	// use is connections less idle.
	MetricRedisPoolConnections = "arbor.redis.pool.connections" // gauge by redis.pool: connections in the pool now
	MetricRedisPoolIdle        = "arbor.redis.pool.idle"        // gauge by redis.pool: of them, idle
	MetricRedisPoolWaits       = "arbor.redis.pool.waits"       // counter by redis.pool: calls that waited for a connection
	MetricRedisPoolTimeouts    = "arbor.redis.pool.timeouts"    // counter by redis.pool: calls that gave up waiting

	// The node's calls to its ephemeral store, timed by the root
	// (ephemeral_timed.go) whatever the store: a histogram of seconds by
	// ephemeral.op, one series an operation and nothing finer. A blocking
	// read is not timed: its length is the caller's wait, not the store's.
	MetricEphemeralCallTime = "arbor.ephemeral.call.duration_seconds" // histogram by ephemeral.op
)

// The values of optimize.trigger and optimize.outcome (MetricStoreOptimizeTime).
const (
	OptimizeOpen     = "open"
	OptimizePeriodic = "periodic"
	OptimizeOK       = "ok"
	OptimizeFailed   = "failed"
)

// Attribute keys the instruments use beyond the facets.
const (
	KeyBreakerCircuit   attribute.Key = "breaker.circuit"
	KeyBreakerState     attribute.Key = "breaker.state"
	KeyTurnOutcome      attribute.Key = "turn.outcome"
	KeyTurnVia          attribute.Key = "turn.via"            // notice | poll | resident: the route that started the turn
	KeyTurnExit         attribute.Key = "turn.exit"           // final | crash | lease_lost | watchdog | shutdown | stale
	KeyRenewOutcome     attribute.Key = "renew.outcome"       // how a lease renewal call ended: ok | failed | deadline (ran past LeaseTTL/12)
	KeyOptimizeTrigger  attribute.Key = "optimize.trigger"    // what asked for a run of the SQLite store's PRAGMA optimize: open | periodic
	KeyOptimizeOutcome  attribute.Key = "optimize.outcome"    // how it ended: ok | failed
	KeyWakeLateCause    attribute.Key = "wake.late.cause"     // why a wake was late: hold_ended_with_due | missed_due (WakeLate*)
	KeyTelemetrySignal  attribute.Key = "telemetry.signal"    // what a failed trace write carried: spans | logs
	KeyNodeEventsWindow attribute.Key = "node_events.window"  // the node's window an event was bound for: events | notices (NodeEventsWindow*)
	KeyParkReason       attribute.Key = "park.reason"         // why a turn parked
	KeyNoticeOutcome    attribute.Key = "notice.outcome"      // what became of a work notice: resident | linger_started | linger_joined | deferred_full | merged (domain.Notice*; merged counts notices the watch folded into one handed over, not notices taken)
	KeyTokenDirection   attribute.Key = "llm.token.direction" // input | output | cache_read | cache_write
	KeyToolName         attribute.Key = "gen_ai.tool.name"    // also on the arbor.tool.call span
	KeyToolCallID       attribute.Key = "gen_ai.tool.call.id" // spans only: unbounded
	KeyToolOutcome      attribute.Key = "tool.outcome"        // ok | error | blocked | denied
	KeyStorageKind      attribute.Key = "storage.kind"        // database | blobs (MetricNodeStorage)
	KeyStorageBackend   attribute.Key = "storage.backend"     // sqlite | postgres | localfs | memory | s3
	KeyStoreMethod      attribute.Key = "store.method"        // the coordination store's method (CommitStep, SessionSnapshot): bounded, the domain's
	KeyStorePhase       attribute.Key = "store.phase"         // mutex | connection (MetricStoreCallWait)
	KeyEphemeralOp      attribute.Key = "ephemeral.op"        // the ephemeral store's method, snake case (EphemeralOps; MetricEphemeralCallTime): bounded, the interface's
	KeyDBSystem         attribute.Key = "db.system.name"      // the store's technology on its call's span (the OTEL semantic convention's name): DBSystem…
	KeyStoreStatement   attribute.Key = "store.statement"     // a Postgres statement on its span: the store's procedure it calls (commit_step), begin, commit or rollback, else "statement" (StoreStatementOther): bounded, the store's own
	KeyRedisPool        attribute.Key = "redis.pool"          // commands | readers (RedisPool…; the arbor.redis.pool.* metrics)
	KeyBooksCause       attribute.Key = "books.cause"         // why the activity walk fell back (MetricBooksRebuilds, MetricBooksReference): BooksCause…
)

// The causes of the activity walk's fallbacks (KeyBooksCause): its fold
// walked again from the first row (MetricBooksRebuilds), or a book of the
// reference's walk in its place (MetricBooksReference); oversized, the
// books' guard's: a book whose estimate with the walk's state kept would be
// over the whole budget, assembled by the reference's walk; grades, a
// graded read of the guard's book or of a node with no books;
// grades_no_judge, a graded read of a book the fold's own fallback made
// (open_write, older_head, broken), which carries nothing to place grades
// over; grades_not_placed, a placement that could not find a judged
// activity's copy in its book.
const (
	BooksCauseLate            = "late"
	BooksCauseInconsistent    = "inconsistent"
	BooksCauseOpenWrite       = "open_write"
	BooksCauseOlderHead       = "older_head"
	BooksCauseBroken          = "broken"
	BooksCauseFiltered        = "filtered"
	BooksCauseGrades          = "grades"
	BooksCauseGradesNoJudge   = "grades_no_judge"
	BooksCauseGradesNotPlaced = "grades_not_placed"
	BooksCauseOversized       = "oversized"
)

// The stores' calls as spans (store_trace.go in the root, docs/bugs.md's trace
// row): a Postgres statement, and an ephemeral store's call, each a child of
// its caller's span, made only under a span that records (a turn, a request,
// a module's call), so a node's idle loops make none. A span carries no
// argument or value, and nothing is sent to the server: a statement's text is
// the key of its plan (K-23), which a comment in it would make every call's
// own.
const (
	SpanStoreQuery    = "arbor.store.query"    // KeyDBSystem, KeyStoreStatement
	SpanEphemeralCall = "arbor.ephemeral.call" // KeyDBSystem (redis or memory), KeyEphemeralOp

	DBSystemPostgres = "postgresql"
	DBSystemRedis    = "redis"
	DBSystemMemory   = "memory"

	StoreStatementOther = "statement" // a statement that calls none of the store's procedures
)

// The phases of a store call's wait (KeyStorePhase).
const (
	StorePhaseMutex      = "mutex"
	StorePhaseConnection = "connection"
)

// The outbound target (docs/2026-10-04-design-resource.md §5): one span per attempt
// to deliver an entry of the stream an ingress pushes, with the session
// and ingress facets (session.ingress is the ingress's name), linked to the
// entry's trace; the deliveries counted by outcome and their latency, by
// ingress.
const (
	SpanOutboundDeliver      = "arbor.outbound.deliver"
	MetricOutboundDeliveries = "arbor.outbound.deliveries"      // counter by outbound.outcome, session.ingress, bundle.app
	MetricOutboundLatency    = "arbor.outbound.latency_seconds" // histogram by outbound.outcome, session.ingress, bundle.app

	KeyOutboundOutcome attribute.Key = "outbound.outcome" // delivered | retry | dead_letter
	KeyOutboundPos     attribute.Key = "outbound.pos"     // spans only: the entry's position (unbounded)
)

// Schedules (docs/2026-10-04-design-resource.md §6): one span per firing of a
// schedule's tick (a skip included), with the app, the module and the
// schedule's name, and the session it reached once known; the firings
// counted by outcome. schedule.name is bounded (a bundle's declarations).
const (
	SpanSchedulesFire      = "arbor.schedules.fire"
	MetricSchedulesFirings = "arbor.schedules.firings" // counter by schedule.outcome, schedule.name, bundle.app, module.name

	KeyScheduleName    attribute.Key = "schedule.name"
	KeyScheduleOutcome attribute.Key = "schedule.outcome" // fired | skipped | failed
)

// Authentication (docs/2026-11-11-design-identity.md §10): every judgement a link of
// the node's chain makes, counted by the link and its outcome, and the
// outside issuer's key set fetches as spans. auth.provider is the link's
// name in the advertised chain (users, jwt, local, none, custom, oidc);
// auth.outcome is ok, a refusal's class (expired, signature, key,
// algorithm, …, other), unavailable or internal, and on a key set fetch's
// span ok, the status class (4xx, 5xx) or the error's class. Never a
// subject, a token, a name or a URL's path (the first issuer's holds a
// tenant id): the host alone, as server.address.
const (
	MetricAuthVerify = "arbor.auth.verify" // counter by auth.provider, auth.outcome; a link stepping aside is not counted
	SpanAuthJWKS     = "arbor.auth.jwks"

	KeyAuthProvider attribute.Key = "auth.provider"
	KeyAuthOutcome  attribute.Key = "auth.outcome"
)

// The token source (docs/2026-11-11-design-identity.md §9.1, §10): every request it
// makes of the outside issuer (the token endpoint, and the discovery
// document it reads the endpoint from) as a span. token.audience is the
// audience the token was asked for (edge:uplink, a fixed word per
// consumer; none on the discovery read); token.outcome is ok, the status
// class (4xx, 5xx) or the error's class (refused, unresolved, timeout,
// cancelled, unreachable). Never the token, the assertion, the app's
// secret or the URL's path: the host alone, as server.address.
const (
	SpanTokensFetch = "arbor.tokens.fetch"

	KeyTokenAudience attribute.Key = "token.audience"
	KeyTokenOutcome  attribute.Key = "token.outcome"
)

// Outbound HTTP (arbor:http, docs/2026-10-10-design-http.md §5): the span
// SpanEgressRequest carries Arbor's own endpoint id and the OpenTelemetry
// HTTP client semantic conventions' keys. Never the query, never a
// credential.
const (
	SpanEgressRequest = "arbor.egress.request"

	KeyHTTPEndpoint         attribute.Key = "http.endpoint" // the bundle's endpoint name
	KeyHTTPRequestMethod    attribute.Key = "http.request.method"
	KeyHTTPResponseStatus   attribute.Key = "http.response.status_code"
	KeyServerAddress        attribute.Key = "server.address"
	KeyServerPort           attribute.Key = "server.port"
	KeyURLPath              attribute.Key = "url.path"
	KeyHTTPRequestBodySize  attribute.Key = "http.request.body.size"
	KeyHTTPResponseBodySize attribute.Key = "http.response.body.size"
	KeyHTTPReplayed         attribute.Key = "arbor.http.replayed" // resume: served from the record, nothing sent
	// KeyConnection and KeyConnectionHolder are a credentialed call's
	// (docs/2026-11-10-design-connections.md §5): the connection named and whose
	// token it carried; KeyHTTPHeld the connection a call held for. Never
	// the token.
	KeyConnection       attribute.Key = "connection.name"
	KeyConnectionHolder attribute.Key = "connection.holder"
	KeyHTTPHeld         attribute.Key = "arbor.http.held"
)

// The node's own API from actor code (arbor:node, docs/2026-10-11-design-node.md §3):
// the span SpanNodeCall carries the method and the app it acts on.
const (
	SpanNodeCall = "arbor.node.call"

	KeyNodeMethod   attribute.Key = "node.method"         // sessions.find, settings.put, ...
	KeyNodeApp      attribute.Key = "node.app"            // the app the call acts on
	KeyNodeReplayed attribute.Key = "arbor.node.replayed" // resume: served from the record, nothing called
)

// A tool's retry (docs/2026-10-04-design-agent.md "Retry on a tool"): one span per
// attempt under the call's arbor.tool.call span, with the call's keys, the
// attempt's number and, when it failed, its code (KeyErrorType).
const (
	SpanToolAttempt = "arbor.tool.attempt"

	KeyToolAttempt attribute.Key = "tool.attempt" // spans only: the attempt's number, from 1
)

// Tool call outcomes (KeyToolOutcome).
const (
	ToolOK      = "ok"
	ToolError   = "error"
	ToolBlocked = "blocked" // a guardrail or the repeat-failure guard refused it
	ToolDenied  = "denied"  // its approval was denied or timed out
	ToolHeld    = "held"    // the tool asked for approval or returned pending (model.md §7.3c)
)

// WithFacets carries f in ctx as OTEL baggage, so the layers below the
// domain (the model gateway, providers, stores) stamp the same facets on
// their spans without knowing what a session or an agent is. Baggage rides
// the trace context, which every call already carries.
func WithFacets(ctx context.Context, f Facets) context.Context {
	members := make([]baggage.Member, 0, 14)
	add := func(k attribute.Key, v string) {
		if v == "" {
			return
		}
		if m, err := baggage.NewMemberRaw(string(k), v); err == nil {
			members = append(members, m)
		}
	}
	for _, kv := range f.Attributes() {
		add(kv.Key, kv.Value.Emit())
	}
	b := baggage.FromContext(ctx)
	for _, m := range members {
		b, _ = b.SetMember(m)
	}
	return baggage.ContextWithBaggage(ctx, b)
}

// FacetsFrom reads the facets WithFacets put in ctx; zero when none.
func FacetsFrom(ctx context.Context) Facets {
	b := baggage.FromContext(ctx)
	get := func(k attribute.Key) string { return b.Member(string(k)).Value() }
	num := func(k attribute.Key) int64 {
		n, _ := strconv.ParseInt(get(k), 10, 64)
		return n
	}
	return Facets{
		SessionID: get(KeySessionID), SessionKind: get(KeySessionKind), AgentID: get(KeyAgentID), AgentParentID: get(KeyAgentParentID),
		DefinitionURN: get(KeyDefinitionURN), Phase: get(KeyAgentPhase),
		Epoch: num(KeyTurnEpoch), Step: int(num(KeyTurnStep)),
		MessageKind: get(KeyMessageKind), MessageSeq: num(KeyMessageSeq),
		NodeID: get(KeyNodeID), BundleApp: get(KeyBundleApp), BundleRelease: get(KeyBundleRelease),
		BundleRevision: int(num(KeyBundleRevision)),
		Ingress:        get(KeyIngress),
		Identity:       get(KeyIdentity), ParticipantRole: get(KeyParticipantRole),
	}
}

// The Redis pools (KeyRedisPool).
const (
	RedisPoolCommands = "commands" // every call but a blocking read
	RedisPoolReaders  = "readers"  // the blocking reads of the node's tails
)

// The node's two event windows (KeyNodeEventsWindow,
// MetricRuntimeNodeEventsDropped): every kind but the notices, and the
// notices beside them.
const (
	NodeEventsWindowEvents  = "events"
	NodeEventsWindowNotices = "notices"
)

// The causes of a late wake (KeyWakeLateCause, MetricRuntimeWakeLate).
const (
	// WakeLateHoldEnded: a resident gave its lease back (its hold ended) and
	// the claim that followed, the poll's or a later notice's, handed a
	// message that came due while the resident held the lease and that the
	// resident never read: its notice was lost, or came as the resident left.
	WakeLateHoldEnded = "hold_ended_with_due"
	// WakeLateMissedDue: a message came due between the wake policy's read of
	// the inbox and the idle hold's, and the resident asked again in place
	// (idleFor's missed): late by the moment between the two reads.
	WakeLateMissedDue = "missed_due"
)
