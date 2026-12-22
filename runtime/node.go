// Package runtime hosts agents on one node: it turns work notices and poll
// ticks into claims, runs turns step by step against a Behavior, commits
// each step through the kernel's store (Store), pumps outbox rows to the
// session's streams, keeps leases alive, and hibernates idle residents.
//
// The node owns residency and fencing; the store owns counters and
// transitions; the behavior owns what happens inside a step.
package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Config tunes one node.
type Config struct {
	NodeID        string
	LeaseTTL      time.Duration // renewed every LeaseTTL/3 while the resident is held or its turn shows activity
	PollInterval  time.Duration // ClaimDue fallback tick
	MaxResidents  int           // upper bound on held leases
	IdleHibernate time.Duration // lease hold after a final commit, scaled down under load
	OutboxMaxLen  int           // MAXLEN on outbox streams
	DeltaMaxLen   int           // MAXLEN on delta streams
	StreamTTL     time.Duration // TTL on both streams

	// ClaimDelayBase is the per-resident delay applied to notices hinted at
	// another node (delay = ClaimDelayBase * residents). Zero means claim
	// immediately; DefaultConfig uses 5ms.
	ClaimDelayBase time.Duration
	// SweepInterval is how often Coord.Sweep runs and unpumped outbox rows
	// are re-pumped. Zero means PollInterval*10.
	SweepInterval time.Duration
	// RepumpAge is how old an unpumped outbox row must be before the sweeper
	// re-pumps it. Zero means 2 × LeaseTTL: a row its committing node is
	// still pumping is left to it, and one whose pump never ran (the node
	// died after the commit, or the commit's reply was lost, so no pump was
	// started) reaches its stream within about a minute, not a share of the
	// stream's TTL.
	RepumpAge time.Duration

	// StallTimeout is how long a turn may go without activity (a delta, a
	// step commit, or an Activation.Activity call) before the watchdog
	// cancels it. Zero means 2 minutes.
	StallTimeout time.Duration
	// MaxTurnDuration is the absolute budget for one turn, measured on the
	// Clock; a turn that exceeds it is cancelled regardless of activity.
	// Zero means 15 minutes.
	MaxTurnDuration time.Duration

	// CommitPolicy decides which Activation.Checkpoint calls commit a
	// row. Empty means CommitEveryEvent.
	CommitPolicy CommitPolicy

	// ReflectInterval is how often the node writes its reflection (what it
	// is and what it hosts, domain.NodeReflection) into the fleet hash
	// (Deps.Fleet); the hash's TTL is refreshed to ten intervals on every
	// write. Zero disables it, as does a nil Fleet; DefaultConfig uses 2s.
	ReflectInterval time.Duration
	// Version and Hostname are stamped on the reflection. The composition
	// root sets them: the runtime reads nothing from the environment.
	Version  domain.NodeVersion
	Hostname string
	// Placer names the placer new sessions are placed by
	// (domain.PlacerByApp, domain.PlacerCustom), stamped on the reflection.
	Placer string
	// Warnings are stamped on the reflection too: what the root found
	// wrong with how the node runs (domain.WarningDevSecret).
	Warnings []domain.NodeWarning
	// Coding is the coding module's facts, stamped on the reflection as
	// the root found them at boot (nil: no module).
	Coding *domain.NodeCoding
	// SDKTypes is whether the binary embeds the SDK's declarations, as the
	// root found at boot (NodeReflection.SDKTypes); nil says nothing.
	SDKTypes *bool

	// StoreWait is how long a store call must wait for the SQLite store's
	// mutex to be a store_wait event (domain.TunableStoreWait, live): the
	// threshold the node hands Deps.StoreLongWaits at every reflect tick.
	// Zero means 250 ms.
	StoreWait time.Duration

	// Knobs are the boot values of registered knobs (domain.TunableKeys)
	// the node does not own itself (loop.*, exchanges, node.events): what
	// Tunable answers for them when the fleet sets nothing. A key missing
	// here and not owned by the node takes the registry's default.
	Knobs map[string]string
}

// CommitPolicy is the commit-point knob of model.md §7.2: how much a
// behavior's mid-step checkpoints coalesce. Anything staged (a send that is
// not a published fact, a label, a task status) always forces a commit
// (domain.Step.Staged).
type CommitPolicy string

const (
	CommitEveryEvent     CommitPolicy = "every-event"      // every checkpoint commits
	CommitEveryModelCall CommitPolicy = "every-model-call" // model responses and effects commit; tool results coalesce into the next
	CommitOnEffect       CommitPolicy = "on-effect"        // only effects commit
)

// commits reports whether a checkpoint carrying effects (or not) and
// marked as a model response (or not) lands under p.
func (p CommitPolicy) commits(effects, modelResponse bool) bool {
	switch p {
	case CommitEveryModelCall:
		return effects || modelResponse
	case CommitOnEffect:
		return effects
	}
	return true
}

// DefaultConfig returns production defaults for a node.
func DefaultConfig(nodeID string) Config {
	return Config{
		NodeID: nodeID, LeaseTTL: 30 * time.Second, PollInterval: time.Second, MaxResidents: 256,
		IdleHibernate: 5 * time.Minute, OutboxMaxLen: 1000, DeltaMaxLen: 1000, StreamTTL: time.Hour,
		ClaimDelayBase: 5 * time.Millisecond, StallTimeout: 2 * time.Minute, MaxTurnDuration: 15 * time.Minute,
		ReflectInterval: 2 * time.Second, StoreWait: defaultStoreWait,
	}
}

// defaultStoreWait is Config.StoreWait's default (domain.TunableStoreWait).
const defaultStoreWait = 250 * time.Millisecond

// Streams is the slice of the ephemeral edge the node writes: outbox rows
// under explicit ids and delta fragments. Any domain.EphemeralStore
// satisfies it.
type Streams interface {
	AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error)
}

// Fleet is the hash every node reflects itself into (domain.FleetKey). Any
// domain.EphemeralStore satisfies it.
type Fleet interface {
	HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error
	HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error
}

// Activity receives the node's events (domain.NodeEvent): polls that found
// work, claims, holds, turn starts and ends, hibernations, lost leases,
// sweeps, pumps. The node calls Emit inline at each decision point, so an
// implementation must be cheap and must never block: buffer, drop, or both.
type Activity interface {
	Emit(ctx context.Context, e domain.NodeEvent)
}

// Store is what the node uses of the kernel's store: it claims and
// renews (Claims), reads what is due (Inbox), commits steps (Steps), reads
// the actors and their sessions (Actors, Sessions), hands a behavior its
// own ledger (Ledger), and pumps the stream's backlog (Bindings). Of the
// kernel's eight it never touches Participants, and it never reads the
// catalog or the directory.
type Store interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// Deps are the node's collaborators. Coord, Streams, Behavior, and Clock
// are required; a nil Fleet disables the reflection; the rest default to
// no-op tracing, a discarding logger, DefaultPolicy, and wall-clock timers.
type Deps struct {
	// CheckPrior, when set (tests), is handed each Activation.Prior the
	// node gives with the store's own steps of that epoch beside it
	// (LoadSteps); an error withholds the prior, so the turn walks its
	// ledger as without one.
	CheckPrior func(ctx context.Context, given, stored []domain.TurnStep) error
	// UnregisteredInTurn, when set (tests), is told of a resident that left
	// the table with its turn still running: never, since every unregister
	// runs on the resident's host goroutine after runTurn has returned. The
	// node logs it at Error either way.
	UnregisteredInTurn func(agentID string)
	Coord              Store
	Streams            Streams
	Fleet              Fleet
	Behavior           domain.Behavior
	Clock              domain.Clock
	Tracer             trace.Tracer
	Logger             *slog.Logger
	Policy             WakePolicy
	Timers             TimerSource
	// ReflectTimers, when set, is where the reflect loop alone arms its
	// tick (the tests' seam: arbortest hands it a source it fires by an
	// explicit call, so a sample never depends on how long a test took).
	// nil, as on every real node, arms it on Timers like the other loops.
	ReflectTimers TimerSource
	// Metrics records the runtime's instruments (claims, turns by exit and
	// their duration, hibernations, parks by reason, lost leases,
	// residents) and samples the process and the in-memory metric store
	// every ReflectInterval; the reflection carries the node's account of
	// it (NodeReflection.Metrics). Nil records nothing.
	Metrics  *telemetry.Metrics
	Activity Activity // the node's event window; nil emits nothing
	Tunables Tunables // the fleet's settings, read every ReflectInterval; nil (or read-only) runs the boot values
	// Lifecycle is told of sessions a step may have closed, and retries on
	// every sweep (lifecycle.go); nil tells no one.
	Lifecycle Lifecycle
	// Retention deletes what the apps keep no longer, on every sweep
	// (lifecycle.go); nil keeps everything.
	Retention Retention
	// Services are loops the composition runs with the node (the outbound
	// module's delivery): each started by Run with Run's context, waited
	// for before Run returns.
	Services []func(ctx context.Context)
	// Probes are the stores the node pings on every reflect tick
	// (probe.go); the reflection carries what each said
	// (NodeReflection.Stores). None probes nothing.
	Probes []StoreProbe
	// Circuits is the model circuits that are not closed, as the
	// breaker's state-change hook keeps them, read into every reflection
	// (NodeReflection.Circuits); nil reads none.
	Circuits func() []domain.NodeCircuit
	// Issuer is the outside identity issuer's state (its URL and its key
	// set's last fetch), read into every reflection
	// (NodeReflection.Issuer); nil reads none: a node with no issuer.
	Issuer func() *domain.NodeIssuer
	// LiveWarnings are warnings decided now rather than at boot (the
	// outside issuer's key set failing), read into every reflection after
	// the fixed ones (Config.Warnings) by domain.MergeWarnings. It is called
	// on the reflection's path, so it must be cheap, must never block and
	// must never call a store or the network: it reads state someone else
	// keeps. Nil reads none: the fixed list alone.
	LiveWarnings func() []domain.NodeWarning
	// StoreWait is the coordination store's queue (a SQLite store's: who
	// holds its mutex, the waiters, the methods that waited longest, the
	// pool's waits), read into every reflection (NodeReflection.StoreWait).
	// Like LiveWarnings it is on the reflection's path: cheap, never
	// blocking, never a store call. Nil reads none: a store that keeps no
	// such account.
	StoreWait func() *domain.NodeStoreWait
	// StoreLongWaits is the store calls whose wait for the store's mutex
	// reached floor since the last call, oldest first, called at every
	// reflect tick with the node's threshold (Config.StoreWait, the live
	// tunable); the node writes each as a store_wait event, like ones in a
	// row coalesced. The same rules as StoreWait. Nil reads none.
	StoreLongWaits func(floor time.Duration) []domain.StoreLongWait
	// Followers is how many follows of each kind the edge has open now
	// (the root's: httpapi.Follows.Counts), read into every reflection
	// (NodeReflection.Followers). The same rules as StoreWait. Nil reads
	// none.
	Followers func() *domain.NodeFollowers
	// Books is the activity books' figures (the root's:
	// usecase.ActivityBooks.Reflect), read into every reflection
	// (NodeReflection.Books). The same rules as StoreWait. Nil reads none.
	Books func() *domain.NodeBooks
	// Typecheck is whether the node's own builds can be type-checked, as
	// the root found it (domain.NodeTypecheck); nil reflects none.
	Typecheck func() *domain.NodeTypecheck
	// StoreClock, when set, is the coordination store's own clock: each
	// renewal tick reads it and the node reports its clock against it
	// (clock.go: the gauge, one warning past LeaseTTL/24, the reflection's
	// ClockOffsetMS), and the lapse widens its margin by the offset's size,
	// capped (skewLocked). Nil compares nothing and widens nothing.
	StoreClock domain.StoreClock
	// States keeps an actor's state documents (docs/model.md §2.12 "State
	// by its hash"): a step whose state hash differs from the actor's
	// previous one puts the document (domain.StateDocument) into the
	// session's home in the blob store before its commit, content-addressed
	// by the hash the step's note records; a put that fails fails the step
	// as a refused commit does. Nil keeps none.
	States StateDocs
	// Unparked is told when an operator's unpark returns an actor of app to
	// service (a message's unpark is not): the composition releases the
	// model gateway's budget holds for the app on this node, so a topped-up
	// tenant is not kept waiting (docs/model.md §3.2 "Fallback"). Nil tells
	// no one.
	Unparked func(ctx context.Context, app string)
}

// StateDocs is where the node keeps state documents: a domain.ArtifactStore
// (its Put; the same bytes in a session are one blob).
type StateDocs interface {
	Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error)
}

// Tunables is the fleet's settings store as the node reads it (any
// domain.Tunables satisfies it). A store that is not Writable is static:
// what it holds was set at boot, so the node runs its boot configuration.
type Tunables interface {
	Writable() bool
	All(ctx context.Context) (map[string]domain.TunableValue, error)
}

// Node is one runtime instance. Construct with New, drive with Run.
type Node struct {
	cfg Config
	d   Deps

	mu        sync.Mutex
	residents map[string]*resident // agent id -> held lease
	// pending is, per agent, the linger a notice started toward a claim:
	// the token (lingerSeq) of the one linger that may claim it. A linger
	// whose entry is gone or is another's has been overtaken (the poll
	// hosted the agent) and claims nothing (claimOne).
	pending   map[string]uint64
	lingerSeq uint64 // the last linger's token, under mu
	// claiming is how many claimOne calls hold a slot of the node between
	// their admission and the registration of what they claimed, under mu:
	// the residents' bound counts them (claimOne).
	claiming int
	// releasing is, per agent, the epoch a hibernation is giving back: set
	// where the resident leaves the table, cleared when the release has
	// returned (docs/wake-path.md X); the reflection's alone
	releasing map[string]int64
	// gaveBack is, per agent this node's resident gave back at the end of
	// its hold, what the late-wake count needs of it (lateWake): cleared by
	// the next claim of the agent, pruned by the poll, under mu
	gaveBack map[string]gaveBack
	// hosts is, per agent, the latest host on this node: closed when it has
	// returned (hostAlone)
	hosts     map[string]chan struct{}
	runCtx    context.Context
	startedAt time.Time           // when Run began, on the Clock
	stores    []domain.NodeStore  // each probe's last answer (probe.go), under mu
	backlog   *domain.NodeBacklog // what the last sweep's backlog read found (Sweep), under mu
	// clockOffset is the store's clock less the node's as the last renewal
	// tick read it, clockRead whether one has; clockSkewed whether a skew
	// episode is on, begun at clockSkewSince: warned, not yet ended (clock.go). Under mu.
	clockOffset    time.Duration
	clockRead      bool
	clockSkewed    bool // a skew episode is on: warned past skewCap, not yet back within it
	clockSkewSince time.Time

	// claimMu is the node's claim lock. A start takes it shared: a
	// resident's re-claim (nextTurn) and a linger's claim (claimOne) run side
	// by side, and what keeps them from racing is per actor (a resident's
	// own host asks for it; a linger's claim is the one its pending token
	// names) and a bound on the residents counted under mu (claiming). The
	// poll takes it exclusively around ClaimDue and the registrations it
	// leads to: it excludes every start, so a poll that re-hosts an actor
	// whose lease lapsed (lose, then a fresh register) is seen whole by a
	// re-claim (nextTurn's isLost) and by a linger's claim. Nothing waits
	// under it but one actor's own store call.
	claimMu sync.RWMutex
	idle    idleTally  // idle poll ticks not yet written (Deps.Activity)
	outages outageBook // the periodic store calls now unavailable (outage_log.go)
	run     runTally   // like notices or wake_residents in a row not yet written (Deps.Activity)
	wg      sync.WaitGroup
	ready   chan struct{}
	once    sync.Once
	stopped chan struct{} // closed when Run returns, on every path
	stopOne sync.Once
	hooks   hooks
	knobs   knobs // boot and fleet values of the registered knobs (Tunable)
}

// hooks are test observation points; nil in production.
type hooks struct {
	turnEnd       func(agentID string, epoch int64, exit turnExit)
	idle          func(agentID string)
	hibernated    func(agentID string)
	unregistered  func(agentID string)
	stallSampled  func(agentID string)                  // between the watchdog's stall sample and its abort
	reflected     func()                                // after each reflection write
	checkpointing func()                                // a checkpoint has begun, before it takes the turn's lock
	activityPage  func(agentID string)                  // after each page of its actor's ledger a claim reads for its activity (stampingReader)
	linger        func(agentID string, d time.Duration) // before a notice's linger toward a claim
	// claimSection is the measure's: told before a claim section takes
	// claimMu (section "next", "claim" or "poll"), it returns what to call
	// once the lock is held and once it is let go (nil: nothing). Nil in
	// production and set only under the measure build tag.
	claimSection func(section string) (acquired, released func())
	waitingAlone func(agentID string)                   // a re-host starts waiting for the previous host to leave (hostAlone)
	watch        func(name, state string)               // a store watch lost, a reopen refused, a watch restored (watch.go)
	notice       func(agentID, outcome, state string)   // a work notice routed, its event counted (onNotice)
	leaving      func(agentID string)                   // a hibernating resident before it leaves the table (docs/wake-path.md O)
	asking       func(agentID string)                   // the top of nextTurn, before the wake is drained and any store read (docs/wake-path.md A)
	asked        func(agentID string)                   // host, nextTurn returned not ok, before idleFor (docs/wake-path.md A)
	turnStarting func(agentID string)                   // runTurn, after the claim and before its lock reads whether the resident was lost
	backingOff   func(agentID string, d time.Duration)  // host, a crash its marker could not record: its wait armed (backOff)
	renewed      func()                                 // a renewal tick's verdicts and its lapse check are done (renew)
	drained      func(batch int)                        // the sweeper delivered batch number batch of a pass (1 the first), before it decides on the next read (drainBacklog)
	passed       func(loop string, ch <-chan time.Time) // a timer loop's pass is done, its next timer already armed (the loop names below); ch is the timer that started it where a loop has several instances (the watchdog), else nil
	armed        func(loop string, ch <-chan time.Time) // a timer loop armed its timer, before it is used (loopTimer)
	disarmed     func(loop string, ch <-chan time.Time) // a loop instance ended (the watchdog, at its turn's end): ch, the timer it last armed, will never start a pass (loopGone)
}

// The timer loops, as the armed and passed hooks name them. A watch's
// reopen timer carries the name of the loop that owns the watch.
const (
	loopDispatch = "dispatch"
	loopLeases   = "leases"
	loopSweeper  = "sweeper"
	loopReflect  = "reflect"
	loopWatchdog = "watchdog"
)

// loopTimer arms a timer of d for loop on the node's timers and tells the
// armed hook (nil in production) which loop's it is.
func (n *Node) loopTimer(loop string, d time.Duration) <-chan time.Time {
	src := n.d.Timers
	if loop == loopReflect && n.d.ReflectTimers != nil {
		src = n.d.ReflectTimers
	}
	ch := src.After(d)
	if n.hooks.armed != nil {
		n.hooks.armed(loop, ch)
	}
	return ch
}

// pass tells the passed hook that loop has finished the pass a timer of its
// own started (ch: that timer, for a loop with many instances; else nil);
// nil in production.
func (n *Node) pass(loop string, ch <-chan time.Time) {
	if n.hooks.passed != nil {
		n.hooks.passed(loop, ch)
	}
}

// loopGone tells the disarmed hook that this instance of loop has ended and
// its timer ch will never start a pass; nil in production.
func (n *Node) loopGone(loop string, ch <-chan time.Time) {
	if n.hooks.disarmed != nil {
		n.hooks.disarmed(loop, ch)
	}
}

// resident is one held lease and the goroutine hosting it.
type resident struct {
	id      string
	session string
	urn     string // the agent's definition, for the reflection
	epoch   int64
	// minted is the last few epochs this process claimed for the actor
	// (mint), and sharedReported says the shared-node-id line was logged this
	// episode (reset by the next claim); both under n.mu
	minted         []int64
	sharedReported bool
	cancel         context.CancelCauseFunc // cancels the current turn with why (errLeaseLost, ...); nil between turns
	wake           chan struct{}           // a notice arrived while resident
	lost           bool                    // the lease is no longer ours: never release it
	lostCh         chan struct{}           // closed when lost
	act            *activity               // the latest turn's progress record; the renewal follows it (renewable). nil before the first turn
	// activity is the actor's activity after its last committed step
	// (domain.ActivityState, activity_note.go): what its next step's
	// NoteActivity note is computed from; nil until a commit reads it
	activity *domain.ActivityState
	// activityStale says the last commit failed and may have applied: the
	// next one reads the activity from the ledger again, or fails
	activityStale bool
	// prior is the steps this resident committed at its newest epoch, every
	// one, for the next turn's Activation.Prior; broken once a commit at that
	// epoch failed (it may have applied, its reply lost), so none is given
	prior   priorSteps
	turn    bool          // a turn is running now
	held    bool          // claimed but never run: the wake policy declined the batch (see hold)
	waiting bool          // re-hosted, waiting for the previous host's turn to leave the behavior (hostAlone); never renewed
	prev    chan struct{} // the previous host of the agent on this node when r was registered (nil: none); hostAlone waits for it
	done    chan struct{} // closed when r's host has returned (and prev has): the next host's prev
	notice  func()        // the running turn listens for new messages (onNewMessage); nil otherwise
	phase   phase         // where on the wake path it is, for the reflection and the notice events (phase.go)
	until   time.Time     // the end of its hold while it holds (idle_hold, held_by_policy); zero otherwise
	// proven is the now handed to the last store call that gave or kept
	// r's lease (the claim that registered it, a re-claim in nextTurn, a
	// renewal that kept it): the store wrote the lease's end from that same
	// now, so by this node's clock the lease ends at proven + LeaseTTL.
	proven time.Time
	// claim is the claim of the turn the host runs next (claimSpan)
	claim claimTiming
	// read is the instant of the resident's last read of its inbox for the
	// wake policy (nextTurn): a message due after it and before the lease was
	// given back was never read by this resident (lateWake). Under n.mu.
	read time.Time
	// closed says a step this node committed for r's agent moved it to
	// closed (docs/wake-path.md §9, C11): the close cleared the lease and
	// nothing can come due for a closed actor, so the host stands down
	// when the turn ends instead of holding it idle.
	closed bool
	// markerLost says the turn that just ended crashed with a marker the
	// store refused (crashMarker), and unrecorded counts such crashes in a
	// row: the host's wait before the next turn (backOff). Under n.mu.
	markerLost bool
	unrecorded int
}

// New builds a node. It panics on a missing required dependency because that
// is a wiring bug, not a runtime condition.
func New(cfg Config, d Deps) *Node {
	switch {
	case d.Coord == nil:
		panic("runtime: Deps.Coord is required")
	case d.Streams == nil:
		panic("runtime: Deps.Streams is required")
	case d.Behavior == nil:
		panic("runtime: Deps.Behavior is required")
	case d.Clock == nil:
		panic("runtime: Deps.Clock is required")
	}
	if d.Tracer == nil {
		d.Tracer = noop.NewTracerProvider().Tracer("arbor.runtime")
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Policy == nil {
		d.Policy = DefaultPolicy{}
	}
	if d.Timers == nil {
		d.Timers = RealTimers()
	}
	d.Metrics = d.Metrics.WithNode(cfg.NodeID)
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 30 * time.Second
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.MaxResidents <= 0 {
		cfg.MaxResidents = 256
	}
	if cfg.SweepInterval <= 0 {
		cfg.SweepInterval = cfg.PollInterval * 10
	}
	if cfg.RepumpAge <= 0 {
		cfg.RepumpAge = 2 * cfg.LeaseTTL
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = 2 * time.Minute
	}
	if cfg.MaxTurnDuration <= 0 {
		cfg.MaxTurnDuration = 15 * time.Minute
	}
	if cfg.StoreWait <= 0 {
		cfg.StoreWait = defaultStoreWait
	}
	switch cfg.CommitPolicy {
	case "":
		cfg.CommitPolicy = CommitEveryEvent
	case CommitEveryEvent, CommitEveryModelCall, CommitOnEffect:
	default:
		panic(fmt.Sprintf("runtime: unknown Config.CommitPolicy %q", cfg.CommitPolicy))
	}
	d.Logger = d.Logger.With(slog.String(string(telemetry.KeyNodeID), cfg.NodeID))
	return &Node{
		cfg: cfg, d: d,
		residents: map[string]*resident{}, pending: map[string]uint64{}, hosts: map[string]chan struct{}{}, releasing: map[string]int64{}, gaveBack: map[string]gaveBack{},
		ready: make(chan struct{}), stopped: make(chan struct{}),
		knobs: newKnobs(cfg),
	}
}

// Run blocks until ctx is done. On shutdown the node stops claiming and
// renewing, cancels in-flight turn contexts (a behavior that honors ctx
// abandons; committed steps stand), releases idle leases, and returns once
// every goroutine has exited.
func (n *Node) Run(ctx context.Context) error {
	defer n.stopOne.Do(func() { close(n.stopped) })
	n.mu.Lock()
	n.runCtx = ctx
	n.startedAt = n.d.Clock.Now()
	n.mu.Unlock()

	work, err := n.d.Coord.WatchWork(ctx)
	if err != nil {
		return err
	}
	evict, err := n.d.Coord.WatchEvict(ctx)
	if err != nil {
		return err
	}
	n.emit(domain.NodeEventStart, nil) // before anything that can emit
	// Every loop's first tick is armed here, before Ready: a timer armed
	// only once its goroutine is scheduled would read a clock a caller may
	// already have moved (an injected clock, FakeTimers) and never fire
	// when expected. Each loop re-arms from its tick.
	poll := n.loopTimer(loopDispatch, n.cfg.PollInterval)
	renew := n.loopTimer(loopLeases, n.cfg.LeaseTTL/3)
	sweep := n.loopTimer(loopSweeper, n.cfg.SweepInterval)
	n.wg.Add(3)
	go n.dispatch(ctx, work, poll)
	go n.leases(ctx, evict, renew)
	go n.sweeper(ctx, sweep)
	if n.cfg.ReflectInterval > 0 && (n.d.Fleet != nil || n.d.Tunables != nil || n.d.Metrics != nil) {
		tick := n.loopTimer(loopReflect, n.cfg.ReflectInterval)
		n.wg.Add(1)
		go n.reflect(ctx, tick)
	}
	for _, svc := range n.d.Services {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			svc(ctx)
		}()
	}
	n.once.Do(func() { close(n.ready) })
	n.d.Logger.InfoContext(ctx, "node running")

	<-ctx.Done()
	n.wg.Wait()
	n.flushIdle()
	n.emit(domain.NodeEventStop, nil)
	n.d.Logger.InfoContext(ctx, "node stopped")
	return nil
}

// Ready is closed once Run has established its watches; notices emitted
// before that are only reachable through the poll tick.
func (n *Node) Ready() <-chan struct{} { return n.ready }

// Stopped is closed once Run has returned (after a shutdown or a failed
// start), so a supervisor waits on the node itself, not on a value read
// from a shared channel.
func (n *Node) Stopped() <-chan struct{} { return n.stopped }

// Kick runs one poll tick synchronously: claim due agents up to the free
// resident slots. Turns it starts run in the background. A no-op before Run.
func (n *Node) Kick() {
	if ctx := n.ctx(); ctx != nil {
		n.poll(ctx)
	}
}

// WakeResidents has every resident ask its wake policy again, as a work
// notice would. A resident that holds its lease idle waits for a notice or
// for a timer set from the clock's reading when the hold began; a clock that
// is moved (a test's, advanced past a message's due time) sends no notice,
// so whoever moves it calls this. The node calls it too while its work
// watch is lost (each poll tick) and once the watch is back (dispatch),
// since the notices of that time are gone. A resident in a turn hears it
// at the turn's end.
func (n *Node) WakeResidents() { n.wakeResidents(domain.WakeCauseAsked) }

// wakeResidents is WakeResidents for a cause (domain.WakeCause*), written as
// a wake_residents event once the lock is let go.
func (n *Node) wakeResidents(cause string) {
	n.mu.Lock()
	told := 0
	for _, r := range n.residents {
		select {
		case r.wake <- struct{}{}:
		default:
		}
		told++
	}
	n.mu.Unlock()
	n.wakeEvent(cause, told)
}

// Residents returns how many leases the node currently holds.
func (n *Node) Residents() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.residents)
}

func (n *Node) ctx() context.Context {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.runCtx
}

// linger waits d for more messages to arrive. It arms the timer BEFORE it
// tells the hook, so whoever hears the hook may advance the clock: the
// deadline is already fixed. (Arming after the hook let a test fire the
// timers before the timer existed, and the linger then never ended.)
func (n *Node) linger(ctx context.Context, agentID string, d time.Duration) bool {
	var timer <-chan time.Time
	if d > 0 {
		timer = n.d.Timers.After(d)
	}
	if n.hooks.linger != nil {
		n.hooks.linger(agentID, d)
	}
	if d <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-timer:
		return true
	}
}

// claimSpan is what a claim section's measure hook (hooks.claimSection)
// handed back; the zero value does nothing.
type claimSpan struct{ acquired, released func() }

// spanOf asks the measure hook (nil in production) for section's span.
func (n *Node) spanOf(section string) claimSpan {
	if n.hooks.claimSection == nil {
		return claimSpan{}
	}
	a, r := n.hooks.claimSection(section)
	return claimSpan{a, r}
}

func (s claimSpan) held() {
	if s.acquired != nil {
		s.acquired()
	}
}

func (s claimSpan) done() {
	if s.released != nil {
		s.released()
	}
}

// maxMinted is how many of the epochs this process claimed for an actor a
// resident remembers (shared node id detection, turn.go sharedNodeID).
const maxMinted = 8

// mint records an epoch this process's claim gave the actor and starts a new
// episode for the shared-node-id line. The caller holds n.mu, or owns r alone
// (it is not yet in the table).
func (r *resident) mint(epoch int64) {
	r.sharedReported = false
	if r.mintedEpoch(epoch) {
		return
	}
	if len(r.minted) >= maxMinted {
		r.minted = append(r.minted[:0], r.minted[1:]...)
	}
	r.minted = append(r.minted, epoch)
}

func (r *resident) mintedEpoch(epoch int64) bool {
	for _, e := range r.minted {
		if e == epoch {
			return true
		}
	}
	return false
}

// register records a fresh claim as a resident; the caller holds claimMu
// (shared for a linger's claim, exclusively for the poll's). slotted says the
// claim holds one of claiming's slots (claimOne's), which the resident now
// takes over in the same section of mu. Its first phase is in a turn, the claim's reason to be (hold makes it
// asking), or waiting when a previous host of the agent is still here.
// proven is the now the claim was handed (resident.proven).
func (n *Node) register(c domain.Claim, proven time.Time) *resident {
	return n.registerSlot(c, proven, false)
}

// registerSlot is register for a claim that may hold a slot (slotted).
func (n *Node) registerSlot(c domain.Claim, proven time.Time, slotted bool) *resident {
	r := &resident{
		id: c.Agent.ID, session: c.Agent.SessionID, urn: c.Agent.DefinitionURN, epoch: c.Agent.Epoch,
		wake: make(chan struct{}, 1), lostCh: make(chan struct{}), phase: phaseInTurn, proven: proven,
	}
	r.mint(c.Agent.Epoch)
	n.mu.Lock()
	// a re-host whose previous host here has not returned waits for it
	// (hostAlone), unrenewed from the start: the renewal may run before the
	// hosting goroutine does. Which host it waits for is decided here, at
	// registration, not when its goroutine first runs: by then the previous
	// host may have returned (its stuck call released), and a re-host that
	// found no host to wait for would enter the behavior without the renewal
	// that tells it whether the actor is still its own.
	r.prev, r.done = n.hosts[r.id], make(chan struct{})
	n.hosts[r.id] = r.done
	r.waiting = r.prev != nil
	if r.waiting {
		r.phase = phaseWaiting
	}
	n.residents[r.id] = r
	delete(n.pending, r.id)
	if slotted {
		n.claiming--
	}
	n.mu.Unlock()
	n.d.Metrics.Claimed(context.Background(), n.dims(r.urn))
	return r
}

// hostAlone hosts r once the agent's previous host on this node has
// returned. A poll re-hosts an agent whose lease lapsed while its turn was
// still running here (lose cancels that turn, and the store fences its
// commits), but a behavior call stuck in something that does not heed its
// context has not necessarily returned: the new turn waits for it, so one
// actor's behavior never runs twice at once on a node. Meanwhile the new
// resident is registered but its lease is not renewed (renewable): a call
// that never returns would otherwise pin the actor to this node until the
// process restarts. A short wait, the usual one, ends well inside the TTL;
// a long one lets the lease expire, another node (or this one's next poll)
// claims the actor, and the waiting resident, lost, gives up its wait
// without entering the behavior.
func (n *Node) hostAlone(ctx context.Context, r *resident, c domain.Claim, run bool, via turnVia) {
	n.mu.Lock()
	prev, done := r.prev, r.done
	n.mu.Unlock()
	finish := func() {
		n.mu.Lock()
		if n.hosts[r.id] == done {
			delete(n.hosts, r.id)
		}
		n.mu.Unlock()
		close(done)
	}
	if prev != nil {
		if n.hooks.waitingAlone != nil {
			n.hooks.waitingAlone(r.id)
		}
		select {
		case <-prev:
		case <-r.lostCh:
			// Given up, but the previous host's call may still be in the
			// behavior: whoever hosts the actor here next waits for it too,
			// so done closes only once prev has.
			n.unregister(r)
			go func() { <-prev; finish() }()
			return
		case <-ctx.Done():
			n.unregister(r)
			go func() { <-prev; finish() }()
			return
		}
		// The lease went unrenewed while it waited: renew it once before
		// entering the behavior, and give the actor up if it is no longer
		// ours (another node claimed it once it expired). A failed call
		// says nothing either way; the fence still guards the commits. It
		// has the renewal tick's deadline (renewDeadline): a renewal that
		// hangs is a failed one, never a re-host held outside the behavior.
		at := n.d.Clock.Now()
		call, stop := n.renewDeadline(ctx)
		kept, err := n.d.Coord.RenewLeases(call, n.cfg.NodeID, []string{r.id}, n.cfg.LeaseTTL, at)
		stop()
		if err == nil && slices.Contains(kept, r.id) {
			n.prove(r, at)
		}
		n.mu.Lock()
		r.waiting = false
		r.phase = phaseAsking
		if run {
			r.phase = phaseInTurn
		}
		n.mu.Unlock()
		if err == nil && !slices.Contains(kept, r.id) {
			n.d.Logger.InfoContext(ctx, "re-hosted resident lost its lease while it waited; giving the actor up",
				slog.String(string(telemetry.KeyAgentID), r.id), slog.Int64(string(telemetry.KeyTurnEpoch), r.epoch))
			n.lose(r)
			n.unregister(r)
			finish()
			return
		}
	}
	defer finish()
	n.host(ctx, r, c, run, via)
}

// unregister drops r from the residents. A resident whose lease lapsed may
// already have been replaced by a fresh claim for the same agent; that
// entry stays.
func (n *Node) unregister(r *resident) { n.unregisterReleasing(r, false, 0) }

// unregisterReleasing is unregister for a resident whose lease is released
// next (hibernate): in the same section it marks the agent releasing at
// epoch (docs/wake-path.md X), until released clears it.
func (n *Node) unregisterReleasing(r *resident, releasing bool, epoch int64) {
	n.mu.Lock()
	if n.residents[r.id] == r {
		delete(n.residents, r.id)
	}
	if releasing {
		n.releasing[r.id] = epoch
	}
	inTurn := r.turn
	n.mu.Unlock()
	if inTurn {
		// No turn runs for a resident leaving the table: unregister is the
		// host's, after runTurn has returned (and cancelled its context). A
		// turn still running here would go on for an actor nothing renews.
		n.d.Logger.ErrorContext(context.Background(), "a resident left the table with its turn still running",
			slog.String(string(telemetry.KeyAgentID), r.id), slog.Int64(string(telemetry.KeyTurnEpoch), r.epoch))
		if n.d.UnregisteredInTurn != nil {
			n.d.UnregisteredInTurn(r.id)
		}
	}
	if n.hooks.unregistered != nil {
		n.hooks.unregistered(r.id)
	}
}

// prove records that a store call handed now kept or gave r's lease
// (resident.proven): a re-claim, a re-host's own renewal. Its own short
// section of n.mu.
func (n *Node) prove(r *resident, now time.Time) {
	n.mu.Lock()
	r.proven = now
	n.mu.Unlock()
}

// lose marks a resident's lease as no longer ours and cancels its turn.
func (n *Node) lose(r *resident) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.loseLocked(r)
}

// loseLocked is lose for a caller that holds n.mu.
func (n *Node) loseLocked(r *resident) {
	if r.lost {
		return
	}
	r.lost = true
	close(r.lostCh)
	n.d.Metrics.LeaseLost(context.Background(), n.dims(r.urn))
	if r.cancel != nil {
		r.cancel(errLeaseLost)
	}
}

func (n *Node) isLost(r *resident) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return r.lost
}

// released ends the releasing mark a hibernation set at epoch, once its
// release has returned. Its own short section of n.mu.
func (n *Node) released(id string, epoch int64) {
	n.mu.Lock()
	if n.releasing[id] == epoch {
		delete(n.releasing, id)
	}
	n.mu.Unlock()
}

// release gives a lease back. A stale epoch means someone else already owns
// the agent, which is fine.
func (n *Node) release(r *resident, epoch int64) {
	ctx := n.ctx()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := n.d.Coord.ReleaseLease(context.WithoutCancel(ctx), r.id, epoch); err != nil && !domain.HasCode(err, domain.CodeStaleEpoch) {
		n.d.Logger.WarnContext(ctx, "release lease failed", slog.String(string(telemetry.KeyAgentID), r.id), slog.Any("error", err))
	}
}

// facets builds the telemetry facets for an agent at an epoch and step.
func (n *Node) facets(a domain.Agent, epoch int64, step int) telemetry.Facets {
	return telemetry.Facets{
		SessionID: a.SessionID, AgentID: a.ID, AgentParentID: a.ParentID, DefinitionURN: a.DefinitionURN,
		Epoch: epoch, Step: step, NodeID: n.cfg.NodeID, BundleApp: domain.AppOf(a),
	}
}

// dims are the metric dimensions of an agent of definition urn on this
// node (the node itself is bound by Metrics.WithNode).
func (n *Node) dims(urn string) telemetry.Dims {
	app, _, _, _ := domain.ParseDefinitionURN(urn)
	return telemetry.Dims{App: app, Definition: urn}
}

// logger returns the node logger carrying f as slog attributes and
// source=runtime (the session logs view tells layers apart by it).
func (n *Node) logger(f telemetry.Facets) *slog.Logger {
	attrs := f.Attributes()
	args := make([]any, 0, len(attrs)+1)
	args = append(args, slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceRuntime))
	for _, kv := range attrs {
		if kv.Key == telemetry.KeyNodeID {
			continue // already on the base logger
		}
		args = append(args, slog.Any(string(kv.Key), kv.Value.AsInterface()))
	}
	return n.d.Logger.With(args...)
}

// PriorBytes bounds a resident's record of its commits at one epoch
// (priorSteps): its steps' entries and notes, which a resident holds from its
// turn's end to its next claim or its hibernation (IdleHibernate). A record
// past it is given up, and the next turn walks its ledger as without one.
const PriorBytes = 256 << 10

// priorSteps is a resident's record of its commits at one epoch.
type priorSteps struct {
	epoch  int64
	steps  []domain.TurnStep
	bytes  int
	broken bool
}

// committed records a commit at epoch c.Epoch, its error nil when it
// committed: a commit at a newer epoch starts the record over.
func (p *priorSteps) committed(c domain.StepCommit, at time.Time, err error) {
	if c.Epoch != p.epoch {
		*p = priorSteps{epoch: c.Epoch}
	}
	if err != nil {
		p.broken = true
		p.steps = nil
		return
	}
	if p.broken {
		return
	}
	st := domain.CommittedStep(c, at)
	p.bytes += len(st.Entries)
	for _, n := range st.Notes {
		p.bytes += len(n.Type) + len(n.Body)
	}
	if p.bytes > PriorBytes {
		// too much to hold between turns: the next turn walks
		p.broken, p.steps = true, nil
		return
	}
	p.steps = append(p.steps, st)
}

// before is the record for a claim at epoch: the steps of the epoch before
// it, when every commit there succeeded; false otherwise.
func (p priorSteps) before(epoch int64) ([]domain.TurnStep, bool) {
	if p.broken || len(p.steps) == 0 || p.epoch != epoch-1 {
		return nil, false
	}
	return p.steps, true
}
