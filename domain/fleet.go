package domain

import (
	"sort"
	"time"
)

// NodeReflection is what one node says about itself, written into the fleet
// hash (FleetKey) every reflect interval and read by the operator's fleet
// view. Nothing in it is authoritative: the coordination store owns leases
// and epochs; this is the node's own account, as of Seen. A node that stops
// writing goes stale, then its hash field expires with the hash's TTL.
type NodeReflection struct {
	ID        string      `json:"id"`
	Seen      time.Time   `json:"seen"`       // the node's clock when it wrote this
	StartedAt time.Time   `json:"started_at"` // when the node's run began
	Version   NodeVersion `json:"version"`    // what the node runs: build and deployment
	Hostname  string      `json:"hostname"`
	// Config is the node's effective value for every registered knob
	// (TunableKeys) as of Seen: the fleet's value where the node applies
	// it, its boot configuration otherwise. A node whose value differs from
	// the fleet's, or from another node's, has drifted.
	Config map[string]string `json:"config,omitempty"`

	// ClockOffsetMS is the coordination store's clock less this node's, in
	// milliseconds, as the last renewal tick read it (domain.StoreClock;
	// positive: the node is behind the store); absent until a tick has read
	// it, and for a node whose store keeps no clock to read. Two nodes never
	// run a turn of one actor at once only while their clocks differ by less
	// than LeaseTTL/12 (docs/wake-path.md W20); the node reports the skew and
	// refuses nothing on it.
	ClockOffsetMS *int64 `json:"clock_offset_ms,omitempty"`

	Residents []NodeResident `json:"residents"`
	Claims    int            `json:"claims"`    // leases held: len(Residents)
	InFlight  int            `json:"in_flight"` // residents in a turn right now
	Sessions  int            `json:"sessions"`  // distinct sessions among the residents
	// Lingering is the actors a notice is lingering toward a claim for
	// (docs/wake-path.md state G), sorted: no resident yet, no lease taken.
	Lingering []string `json:"lingering,omitempty"`
	// Releasing is the actors whose resident has left the table and whose
	// lease the node is giving back (state X), sorted.
	Releasing []string `json:"releasing,omitempty"`

	// Metrics is the node's compact account of its own instruments as of
	// Seen (telemetry.EncodeMetricSamples): every counter's increase and
	// histogram's observations over each of telemetry.MetricWindows, every
	// gauge's level. The fleet scope of the admin views sums it across fresh
	// nodes.
	Metrics map[string]float64 `json:"metrics,omitempty"`

	// Warnings are what the node's operator should fix about how it runs
	// (the root decides them at boot: WarningDevSecret), each a code and
	// a reason; none for a node that runs as it should.
	Warnings []NodeWarning `json:"warnings,omitempty"`

	// Stores is each store the node reaches as its last probe found it
	// (the node pings every store on its reflect tick); none for a node
	// handed no probes.
	Stores []NodeStore `json:"stores,omitempty"`
	// Placer is the placer the node places new sessions by
	// (docs/2026-11-07-design-placement.md): PlacerByApp, or PlacerCustom for one a
	// Go main wired (arbor.WithPlacer).
	Placer string `json:"placer,omitempty"`
	// Circuits is the node's model circuits that are not closed, each
	// since it left closed (the breaker's state-change hook keeps them);
	// none when every circuit is closed.
	Circuits []NodeCircuit `json:"circuits,omitempty"`
	// Coding is what the node found at boot for the coding module's
	// workspaces (docs/2026-11-09-design-coding-tools.md §3): its sandboxes, what the
	// operator allows, the browser runtime. Nil on a node without the
	// module.
	Coding *NodeCoding `json:"coding,omitempty"`
	// Typecheck is whether the node can type-check what it builds, as it
	// found at boot. Nil on a node that does not say.
	Typecheck *NodeTypecheck `json:"typecheck,omitempty"`
	// SDKTypes is whether the binary embeds the SDK's declarations (make
	// sdk-types), which the editor loads (GET /v1/admin/sdk/types); the
	// same fact arbor --version ends with. Nil on a node that does not say.
	SDKTypes *bool `json:"sdk_types,omitempty"`
	// Issuer is the outside identity issuer the node trusts
	// (--identity-issuer, docs/2026-11-11-design-identity.md §8): its URL and its key
	// set's state. Nil on a node with none.
	Issuer *NodeIssuer `json:"issuer,omitempty"`
	// StoreWait is the node's SQLite coordination store's queue as of
	// Seen (docs/read-write.md §3.1, §8): who holds its mutex, how many
	// calls wait for it, the methods that waited longest, the pool's
	// waits. Nil on a node whose store is not SQLite, or was opened
	// without a clock.
	StoreWait *NodeStoreWait `json:"store_wait,omitempty"`
	// Backlog is the stream backlog the node's last sweep read
	// (docs/read-write.md §4.3, §8): the outbox rows a stream binding has
	// yet to append to its stream, older than the sweep's repump age, as
	// the sweep found them before it re-pumped them. Nil until a sweep
	// found any, and again once one finds none.
	Backlog *NodeBacklog `json:"backlog,omitempty"`
	// Followers is how many follows of each kind the node's edge has open
	// now (an outbox's, a ledger's, a tail), counts only. Nil on a node
	// whose edge keeps no account.
	Followers *NodeFollowers `json:"followers,omitempty"`
	// Books is the node's activity books as they stand now
	// (docs/2026-11-13-design-activity-assembler.md §8, decision 8). Nil on a node
	// that keeps none.
	Books *NodeBooks `json:"books,omitempty"`
}

// NodeBooks is a node's activity books (NodeReflection.Books): the
// sessions' books it holds and their estimated bytes now, the books it
// evicted (or did not keep for want of room) and the books too large to
// keep by themselves since it started, its budget in bytes, and the
// folds of the Ledger's rows that started over from the first row since it
// started (Restarts: a kept book's fold that could not continue from its
// head; zero in normal running), and the activity walk's own fallbacks
// since it started, by cause: the walks again from the first row
// (Rebuilds) and the books the reference's walk assembled from the first
// row in place of the fold (Reference).
type NodeBooks struct {
	Held      int               `json:"held"`
	Bytes     int64             `json:"bytes"`
	Evictions int64             `json:"evictions"`
	Oversized int64             `json:"oversized"`
	Budget    int64             `json:"budget"`
	Restarts  int64             `json:"restarts"`
	Rebuilds  NodeBookRebuilds  `json:"rebuilds"`
	Reference NodeBookReference `json:"reference"`
	// Waiting is how many assemblies the guard sends to the reference's walk
	// (a book over the budget, kept or not) are queued at the node's gate now, Waits how many have had to queue since
	// it started
	Waiting int64 `json:"waiting,omitempty"`
	Waits   int64 `json:"waits,omitempty"`
}

// NodeBookRebuilds is the activity walk's folds walked again from the first
// row, by cause (docs/2026-11-13-design-activity-assembler.md §9, step 4): Late, a
// write indexing what an earlier write's walk read without it (an HTTP
// exchange of an earlier write's step); Inconsistent, a session read
// disagreeing with what the walk read of the session (an actor or a
// participant it missed now there, one changed or gone, a close moved: a
// snapshot behind its ledger).
type NodeBookRebuilds struct {
	Late         int64 `json:"late"`
	Inconsistent int64 `json:"inconsistent"`
}

// NodeBookReference is the books the reference's walk assembled from the
// first row in place of the walk's fold, by cause: OpenWrite, rows ending
// inside a write; OlderHead, a book at an older head than the fold's;
// Broken, a step row with no step (the session's every later read);
// Filtered, a caller who may not read the whole ledger (decision 5);
// Grades, a view/activity read of a session with grades whose book is the
// guard's (Oversized) or on a node with no books, walked again with them
// at every read; GradesNoJudge, one whose kept book the fold's own fallback
// made (OpenWrite, OlderHead, Broken), which carries nothing to place
// grades over, so every graded read of it walks from the first row;
// GradesNotPlaced, a placement that could not find a judged activity's copy
// in its book (not reached); Oversized, a book whose estimate
// with the walk's state kept would be over the whole budget (the books'
// guard: the reference's walk, kept by its own smaller estimate, or not
// kept and counted in NodeBooks.Oversized as well when that is over too).
type NodeBookReference struct {
	OpenWrite       int64 `json:"open_write"`
	OlderHead       int64 `json:"older_head"`
	Broken          int64 `json:"broken"`
	Filtered        int64 `json:"filtered"`
	Grades          int64 `json:"grades"`
	GradesNoJudge   int64 `json:"grades_no_judge"`
	GradesNotPlaced int64 `json:"grades_not_placed"`
	Oversized       int64 `json:"oversized"`
}

// MaxBacklogSessions is how many sessions a reflection's Backlog lists:
// those whose oldest row is oldest, the rest counted, since the reflection
// is written every tick.
const MaxBacklogSessions = 8

// NodeBacklog is a stream backlog as a node reflects it: when the sweep
// read it (SweptAt, by the node's clock) and the age bound it read with
// (rows created before OlderThan: a younger row is its committing turn's
// to pump), how many rows it found and whether the read reached its limit
// (Capped: more may wait), the oldest row's creation, and per session its
// rows and its oldest, the sessions with the oldest rows first, at most
// MaxBacklogSessions, the rest counted in SessionsLeftOut. The backlog is
// the coordination store's, every session's: on a fleet every node's sweep
// reads the same rows. Session ids only: never a participant, a subject or
// a payload.
type NodeBacklog struct {
	SweptAt         time.Time            `json:"swept_at"`
	OlderThan       time.Time            `json:"older_than,omitzero"`
	Rows            int                  `json:"rows"`
	Capped          bool                 `json:"capped,omitempty"`
	OldestAt        time.Time            `json:"oldest_at"`
	Sessions        []NodeBacklogSession `json:"sessions"`
	SessionsLeftOut int                  `json:"sessions_left_out"`
}

// NodeBacklogSession is one session's share of a backlog: its rows and
// the creation of its oldest.
type NodeBacklogSession struct {
	SessionID string    `json:"session_id"`
	Rows      int       `json:"rows"`
	OldestAt  time.Time `json:"oldest_at"`
}

// BacklogOf is the backlog a read of entries makes (StreamBacklog), read
// at sweptAt with the age bound olderThan (zero: none) and limit (0: none;
// a read that returned limit rows is Capped). Nil for no entries.
func BacklogOf(entries []StreamEntry, sweptAt, olderThan time.Time, limit int) *NodeBacklog {
	if len(entries) == 0 {
		return nil
	}
	b := &NodeBacklog{SweptAt: sweptAt, OlderThan: olderThan, Rows: len(entries), Capped: limit > 0 && len(entries) >= limit}
	by := map[string]*NodeBacklogSession{}
	var order []*NodeBacklogSession
	for _, e := range entries {
		if b.OldestAt.IsZero() || e.CreatedAt.Before(b.OldestAt) {
			b.OldestAt = e.CreatedAt
		}
		s := by[e.SessionID]
		if s == nil {
			s = &NodeBacklogSession{SessionID: e.SessionID, OldestAt: e.CreatedAt}
			by[e.SessionID] = s
			order = append(order, s)
		}
		s.Rows++
		if e.CreatedAt.Before(s.OldestAt) {
			s.OldestAt = e.CreatedAt
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if !order[i].OldestAt.Equal(order[j].OldestAt) {
			return order[i].OldestAt.Before(order[j].OldestAt)
		}
		return order[i].SessionID < order[j].SessionID
	})
	if len(order) > MaxBacklogSessions {
		b.SessionsLeftOut = len(order) - MaxBacklogSessions
		order = order[:MaxBacklogSessions]
	}
	b.Sessions = make([]NodeBacklogSession, 0, len(order))
	for _, s := range order {
		b.Sessions = append(b.Sessions, *s)
	}
	return b
}

// MaxStoreWaitMethods is how many methods a reflection's StoreWait lists:
// those that waited longest in all, the rest left out, since the
// reflection is written every tick.
const MaxStoreWaitMethods = 8

// NodeStoreWait is a SQLite store's queue as a node reflects it: the call
// holding the store's mutex now (nil when it is free), how many calls wait
// for it now, the methods that waited longest since the store opened
// (ordered by their total wait for the mutex and the connection, at most
// MaxStoreWaitMethods), and database/sql's count and total of the waits
// for the store's one connection, which take in the planes' and the
// modules' calls on the shared handle too. Durations are in milliseconds,
// measured by the node's clock.
type NodeStoreWait struct {
	Holder     *NodeStoreHolder  `json:"holder,omitempty"`
	Waiters    int               `json:"waiters"`
	Methods    []NodeStoreMethod `json:"methods,omitempty"`
	PoolWaits  int64             `json:"pool_waits"`
	PoolWaitMS float64           `json:"pool_wait_ms"`
}

// NodeStoreHolder is the store call that holds the store's mutex: its
// method (a domain method's name, CommitStep, SessionSnapshot), since when,
// and how long it had held when the reflection was read, in milliseconds,
// measured by the store's own clock (never Seen less Since: the store's
// clock need not be the node's).
type NodeStoreHolder struct {
	Method string    `json:"method"`
	Since  time.Time `json:"since,omitzero"`
	HeldMS float64   `json:"held_ms"`
}

// NodeStoreMethod is one store method's calls since the store opened: how
// many, and the sum and the largest one call had of each of its waits (for
// the store's mutex, for its connection) and of its work, in milliseconds.
type NodeStoreMethod struct {
	Method         string  `json:"method"`
	Calls          int64   `json:"calls"`
	MutexWaitMS    float64 `json:"mutex_wait_ms"`
	ConnWaitMS     float64 `json:"connection_wait_ms"`
	WorkMS         float64 `json:"work_ms"`
	MaxMutexWaitMS float64 `json:"max_mutex_wait_ms"`
	MaxConnWaitMS  float64 `json:"max_connection_wait_ms"`
	MaxWorkMS      float64 `json:"max_work_ms"`
}

// StoreLongWait is one store call whose wait for the store's mutex reached
// the node's threshold (TunableStoreWait): its method, when it began to
// wait and how long it waited, and the call holding the mutex when it began
// (Holder, "" when none) with how long that one had held it by then.
type StoreLongWait struct {
	Method string
	At     time.Time
	Waited time.Duration
	Holder string
	Held   time.Duration
}

// NodeIssuer is a node's outside issuer as its last read found it: the
// issuer's URL, when its key set was last fetched (zero: never), and,
// while the last fetch failed, that failure's class ("key set:
// unreachable", "discovery: status 503") and when that attempt failed
// (LastFailureAt; both absent once a fetch succeeded). ClientKid is the
// kid of the fleet's active key (docs/2026-11-11-design-identity.md §9.2) as the
// node's token source last read it: at boot, when the node ensures the
// key, and at each assertion it signs, so a change of the active key made
// elsewhere shows at the node's next assertion; absent on a node with no
// token source (--identity-client) or before the key is read. Never the
// URL of a failed fetch, a query, a token or a body; never a key.
type NodeIssuer struct {
	URL           string    `json:"url"`
	KeysFetchedAt time.Time `json:"keys_fetched_at,omitzero"`
	LastFailure   string    `json:"last_failure,omitempty"`
	LastFailureAt time.Time `json:"last_failure_at,omitzero"`
	ClientKid     string    `json:"client_kid,omitempty"`
}

// NodeCoding is a node's coding facts: each sandbox strategy as the boot's
// probe found it, the strategies the operator allows (--coding-sandbox),
// what auto resolves to ("" when nothing: every command is refused), and
// the browser runtime (--coding-browser; "" when there is none).
type NodeCoding struct {
	Sandboxes []NodeSandbox `json:"sandboxes"`
	Allowed   []string      `json:"allowed"`
	Auto      string        `json:"auto,omitempty"`
	Browser   string        `json:"browser,omitempty"`
}

// NodeTypecheck is whether a node's builds can be type-checked: the node's
// own tsc, found at boot beside the SDK the node builds against
// (node_modules/.bin from the SDK's directory upward) and in the
// directories on its PATH and Homebrew's (/opt/homebrew/bin,
// /usr/local/bin). An app built in its own project may find a tsc of its
// own (node_modules/.bin beside the app, or sdk/node_modules/.bin above
// it), which the node cannot know at boot: Available false says only that
// a build finding none of its own is not type-checked, and its result
// says so (the diagnostic typecheck/skipped).
type NodeTypecheck struct {
	// Available: a tsc was found and answered --version.
	Available bool `json:"available"`
	// TSC is the tsc found: its path and what --version printed (empty,
	// with Reason, when it did not run).
	TSC *NodeTSC `json:"tsc,omitempty"`
	// Looked is the directories looked in for a tsc, in order, when none
	// was found.
	Looked []string `json:"looked,omitempty"`
	// Reason is why a tsc found is not available (its --version failed).
	Reason string `json:"reason,omitempty"`
}

// NodeTSC is the tsc a node found (NodeTypecheck.TSC).
type NodeTSC struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

// NodeSandbox is one sandbox strategy on a node: whether it can sandbox a
// command here, and if not, why.
type NodeSandbox struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// NodeWarning is one thing wrong with how a node runs: a code a console
// keys on and the reason in plain language, and since when the node has
// raised it (its run's start: the root decides warnings at boot).
type NodeWarning struct {
	Code   string    `json:"code"`
	Reason string    `json:"reason"`
	Since  time.Time `json:"since,omitzero"`
}

// MaxLiveWarnings is the most live warnings MergeWarnings takes: past it
// the rest are dropped, so a misbehaving source cannot grow a reflection.
const MaxLiveWarnings = 8

// MergeWarnings is a node's warnings as the reflection and /healthz show
// them: the fixed ones (decided at boot) first, then the live ones (read
// now), at most MaxLiveWarnings of them, the rest dropped. A live warning
// whose code a fixed one has replaces it in place, and of two live ones
// of one code the first is taken. A live warning keeps its own Since; any
// warning with a zero Since is stamped with since (the run's start). The
// lists given are not written. Nil when both are empty.
func MergeWarnings(fixed, live []NodeWarning, since time.Time) []NodeWarning {
	if len(fixed) == 0 && len(live) == 0 {
		return nil
	}
	out := make([]NodeWarning, len(fixed), len(fixed)+min(len(live), MaxLiveWarnings))
	copy(out, fixed)
	taken := map[string]bool{}
	n := 0
	for _, w := range live {
		if n == MaxLiveWarnings {
			break
		}
		if taken[w.Code] {
			continue
		}
		taken[w.Code], n = true, n+1
		replaced := false
		for i := range fixed {
			if out[i].Code == w.Code {
				out[i], replaced = w, true
				break
			}
		}
		if !replaced {
			out = append(out, w)
		}
	}
	for i := range out {
		if out[i].Since.IsZero() {
			out[i].Since = since
		}
	}
	return out
}

// The stores a node probes (NodeStore.Kind).
const (
	StoreCoordination = "coordination"
	StoreEphemeral    = "ephemeral"
	StoreArtifact     = "artifact"
)

// NodeStore is one store as a node's probe found it: its kind and
// backend, whether its last ping answered, since when that has been so,
// how many pings failed since the node started and the last failure, and
// when it was last pinged.
type NodeStore struct {
	Kind    string `json:"kind"`
	Backend string `json:"backend"`
	// Address is where the store is (host and database, the file, the
	// bucket), never a credential; "" for an in-process store or one the
	// root did not open itself.
	Address   string    `json:"address,omitempty"`
	Reachable bool      `json:"reachable"`
	Since     time.Time `json:"since"`
	Errors    int64     `json:"errors"`
	LastError string    `json:"last_error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// NodeCircuit is one model circuit a node's breaker holds other than
// closed: its key (domain.CircuitKey), its state (open, half_open,
// throttled) and since when it has not been closed.
type NodeCircuit struct {
	Key   string    `json:"key"`
	State string    `json:"state"`
	Since time.Time `json:"since"`
}

// WarningDevSecret is a node running managed identities (the users
// authenticator) on the development token secret: anyone who knows it
// forges any identity's token.
const WarningDevSecret = "dev_secret"

// WarningIdentityIssuer is a node whose outside identity issuer's key set
// could not be fetched at boot (--identity-issuer): its tokens are refused
// unavailable until a fetch succeeds; the node's own callers are not
// affected.
const WarningIdentityIssuer = "identity_issuer_unreachable"

// WarningFleetKey is a node with a token source (--identity-client) whose
// fleet key is not there (docs/2026-11-11-design-identity.md §9.2): the node stores
// secrets in clear, so the key is never kept, or the store was
// unavailable when the node ensured it. Live: gone once the node has read
// the key.
const WarningFleetKey = "fleet_key_unavailable"

// WarningCodingSandboxNone is a node that allows coding.sandbox none
// (--coding-sandbox lists none): a workspace's commands may run with no OS
// isolation, a dev box's choice.
const WarningCodingSandboxNone = "coding_sandbox_none"

// WarningStoreAutovacuumOff is a node whose Postgres does not refresh its
// tables' statistics (docs/read-write.md §4.6): the server's autovacuum is
// off or it collects no statistics (track_counts), or tables of the node's
// schema have autovacuum disabled by storage parameter, named. A plan a
// connection made while a table was small is then kept for the
// connection's life. Live: read by a node service once the node runs
// (never in the boot) and every five minutes, since the read that first
// found it, gone with the first read that does not.
const WarningStoreAutovacuumOff = "store_autovacuum_off"

// WarningStoreNeverAnalyzed is a node whose Postgres has tables of the
// node's schema grown past a page and never analyzed, by hand or by
// autovacuum, on two reads in a row (so a new database's first minutes,
// before its first autoanalyze, raise nothing): their plans are made
// without statistics. Live, as WarningStoreAutovacuumOff.
const WarningStoreNeverAnalyzed = "store_never_analyzed"

// NodeVersion is what a node says it runs: the binary's build (version,
// VCS commit, build time) and, where the platform says so, the image and
// the platform itself (Provider: "ecs", "k8s", "env"). Metadata carries the
// provider's own facts (task ARN, task family and revision, pod name).
type NodeVersion struct {
	Version  string            `json:"version"`
	Commit   string            `json:"commit,omitempty"`
	BuiltAt  string            `json:"built_at,omitempty"`
	Image    string            `json:"image,omitempty"`
	Provider string            `json:"provider,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// NodeResident is one held lease as the node sees it. State is the coarse
// account (in a turn, idle, held); Phase is where on the wake path the
// resident is (docs/wake-path.md §3.1, ResidentPhase*), and Until the end
// of its hold by the node's clock while it holds (idle_hold,
// held_by_policy).
type NodeResident struct {
	AgentID       string     `json:"agent_id"`
	SessionID     string     `json:"session_id"`
	DefinitionURN string     `json:"definition_urn"`
	Epoch         int64      `json:"epoch"`
	State         string     `json:"state"` // ResidentTurn | ResidentIdle | ResidentHeld
	Phase         string     `json:"phase"` // ResidentPhase*
	Until         *time.Time `json:"until,omitempty"`
}

// Resident states: in a turn, holding the lease idle between turns, or held
// without a turn because the wake policy declined its batch.
const (
	ResidentTurn = "turn"
	ResidentIdle = "idle"
	ResidentHeld = "held"
)

// Resident phases, the states of docs/wake-path.md §3.1 in words: what a
// resident's reflection and a notice to it say.
const (
	ResidentPhaseWaiting      = "waiting_for_previous_host" // W: re-hosted, the previous host of the actor here has not returned
	ResidentPhaseInTurn       = "in_turn"                   // T: a turn is running (or claimed to run)
	ResidentPhaseAsking       = "asking"                    // A: between turns, asking the wake policy and computing the hold
	ResidentPhaseIdleHold     = "idle_hold"                 // I: holding its lease idle until the hold ends or a wake
	ResidentPhaseHeldByPolicy = "held_by_policy"            // Hd: claimed and held, the wake policy declined its batch
	ResidentPhaseLeaving      = "leaving"                   // O: decided to give its lease up, not yet out of the table
	ResidentPhaseLost         = "lost"                      // Lo: the lease is no longer ours; shown over any other phase
)

// NodeEvent is one thing a node did that an operator watching it wants to
// see: a poll that found work, a claim, a hold, a turn's start and end, a
// hibernation, a lost lease, a sweep. Nodes write them into a short rolling
// window (NodeEventsKey) that is trimmed by length and expires by TTL:
// nothing in it is authoritative and nothing keeps it forever.
type NodeEvent struct {
	At     time.Time
	Node   string
	Kind   string
	Fields map[string]string // facet names where one exists (agent.id, session.id, turn.epoch)
}

// Node event kinds.
const (
	NodeEventPoll      = "poll"       // a poll tick that found work, or a run of idle ticks coalesced (idle_ticks)
	NodeEventClaim     = "claim"      // the node took a lease to run a turn
	NodeEventHeld      = "held"       // a claim kept without a turn: the wake policy declined the batch
	NodeEventTurnStart = "turn_start" // a turn began
	NodeEventTurnFinal = "turn_final" // a turn ended, however it ended (exit)
	NodeEventHibernate = "hibernate"  // an idle resident gave its lease back
	NodeEventLeaseLost = "lease_lost" // the resident's lease is no longer the node's (cause: LeaseLostCause*)
	NodeEventEvicted   = "evicted"    // another node holds a newer epoch
	NodeEventSweep     = "sweep"      // a maintenance pass that did something
	NodeEventPump      = "pump"       // outbox rows appended to a session's stream
	NodeEventStart     = "node_start" // Run began
	NodeEventStop      = "node_stop"  // Run is returning
	// NodeEventWatchLost: a watch on the store (work or evict notices)
	// ended under a live node, its listener lost; the node reopens it.
	NodeEventWatchLost = "watch_lost"
	// NodeEventWatchRestored: a lost watch is open again (attempts).
	NodeEventWatchRestored = "watch_restored"
	// NodeEventNotice: work notices that reached the node, with what became
	// of them (outcome; state for a resident). Like ones in a row are one
	// event (count, first, last). Written to their own window,
	// NodeNoticesKey, never to NodeEventsKey.
	NodeEventNotice = "notice"
	// NodeEventWakeResidents: the node had every resident re-read its inbox
	// (cause, residents); like ones in a row are one event (count, first,
	// last). Not a notice.
	NodeEventWakeResidents = "wake_residents"
	// NodeEventStoreWait: a store call waited for the SQLite store's mutex
	// at least the node's threshold (TunableStoreWait): method, waited,
	// holder, held. Like ones in a row (one method behind one holder) are
	// one event (count, first, last).
	NodeEventStoreWait = "store_wait"
	// NodeEventPumpFailed: an append of an outbox row to its stream, or the
	// mark that it was delivered, failed on a stream binding (stage,
	// position, code; the binding's rows wait for the sweeper). Like ones in
	// a row (one stream, one stage) are one event (count, first, last), the
	// first's position and code on it.
	NodeEventPumpFailed = "pump_failed"
	// NodeEventTailHealed: a tail opened with a cursor, or connected, was
	// sent from the durable store what its stream did not hold past its
	// cursor (cursor: where the heal began; count: the rows read from the
	// store, sent or hidden from the caller; cause: TailHeal*).
	NodeEventTailHealed = "tail_healed"
	// NodeEventTailGap: a tail was sent a gap frame: the store could not
	// supply the rows between its cursor and the entry the stream holds
	// after them (cursor, stream_first), because the session's rows left
	// the kernel's tables while it was followed (archived or purged).
	NodeEventTailGap = "tail_gap"
)

// Why a tail healed from the durable store (NodeFieldCause on
// tail_healed).
const (
	TailHealBehind = "behind" // at the open, the cursor below the stream's first entry (a trim)
	TailHealEmpty  = "empty"  // at the open, the stream empty or gone (an expiry, a restart)
	TailHealHole   = "hole"   // while connected, an entry whose prev is past the cursor, or that names none
)

// The stages of a pump a pump_failed names (NodeFieldStage).
const (
	PumpStageAppend = "append" // the append to the stream in the ephemeral store
	PumpStageMark   = "mark"   // the delivery mark in the coordination store
)

// What became of a work notice (NodeFieldOutcome).
const (
	NoticeResident      = "resident"       // the actor is resident here: its state says where it is
	NoticeLingerStarted = "linger_started" // a linger toward a claim began
	NoticeLingerJoined  = "linger_joined"  // a linger toward a claim was already under way
	NoticeDeferredFull  = "deferred_full"  // the node is full: left to the poll
	NoticeMerged        = "merged"         // not a notice taken: notices the watch folded into one it handed over (WorkNotice.Merged)
)

// Why the node woke its residents (NodeFieldCause on wake_residents).
const (
	WakeCauseWatchLost     = "watch_lost"     // a poll tick while the work watch is lost
	WakeCauseWatchRestored = "watch_restored" // the work watch is back
	WakeCauseAsked         = "asked"          // called from outside the node (a harness that moved its clock)
)

// Why a resident's lease is no longer the node's (NodeFieldCause on
// lease_lost).
const (
	// LeaseLostCauseNotKept: a renewal answered and did not keep the lease
	// (another node took it once it lapsed).
	LeaseLostCauseNotKept = "not_kept"
	// LeaseLostCauseLapsed: the node can no longer prove it holds the lease
	// by its own clock: the lease's end (the now of the last call that gave
	// or kept it, plus LeaseTTL) is within one renewal interval
	// (LeaseTTL/3) of the renewal tick, renewals having failed meanwhile.
	LeaseLostCauseLapsed = "lapsed"
)

// Node event field names that are not facets. Facet-named fields (agent.id,
// session.id, turn.epoch) use the telemetry facet strings.
const (
	NodeFieldDue         = "due"          // messages due in the claim or poll
	NodeFieldClaimed     = "claimed"      // claims a poll started turns for
	NodeFieldSkipped     = "skipped"      // claims a poll handed back unused (a parked agent)
	NodeFieldHeld        = "held"         // claims a poll held for the wake policy; on store_wait, how long the holder had held the store's mutex when the call began to wait
	NodeFieldIdleTicks   = "idle_ticks"   // idle poll ticks since the last poll event
	NodeFieldSteps       = "steps"        // steps a turn ran
	NodeFieldExit        = "exit"         // how a turn ended: final, or the reason it did not (TurnEnd*)
	NodeFieldIdleFor     = "idle_for"     // how long the resident held its lease idle
	NodeFieldReason      = "reason"       // why (held: policy; evicted: newer_epoch)
	NodeFieldTerminated  = "terminated"   // agents a sweep terminated
	NodeFieldRepumped    = "repumped"     // outbox rows a sweep re-pumped
	NodeFieldEvents      = "events"       // outbox rows a pump appended
	NodeFieldWatch       = "watch"        // which store watch: work or evict (watch_lost, watch_restored)
	NodeFieldAttempts    = "attempts"     // the reopens a restored watch took
	NodeFieldOutcome     = "outcome"      // what became of a notice (Notice*)
	NodeFieldState       = "state"        // a resident's phase when a notice reached it (ResidentPhase*)
	NodeFieldCount       = "count"        // like events in a row this one stands for (notice, wake_residents); tail_healed: the rows read from the store
	NodeFieldFirst       = "first"        // the first of them, RFC 3339 with nanoseconds
	NodeFieldLast        = "last"         // the last of them, RFC 3339 with nanoseconds
	NodeFieldJudged      = "judged"       // a lapsed lease_lost: the renewal tick's clock reading the node judged by (the event is stamped at the cancel that followed), RFC 3339 with nanoseconds
	NodeFieldLeaseEnd    = "lease_end"    // a lapsed lease_lost: the lease's end by the node's clock (proven + LeaseTTL), RFC 3339 with nanoseconds
	NodeFieldResidents   = "residents"    // residents a wake_residents told
	NodeFieldMethod      = "method"       // store_wait: the store method that waited (CommitStep, SessionSnapshot)
	NodeFieldWaited      = "waited"       // store_wait: how long it waited for the store's mutex, as Go prints a duration
	NodeFieldHolder      = "holder"       // store_wait: the method holding the mutex when it began to wait ("" when none)
	NodeFieldPosition    = "position"     // pump_failed: the ledger position of the row that failed
	NodeFieldStage       = "stage"        // pump_failed: where it failed (PumpStage*)
	NodeFieldCode        = "code"         // pump_failed: the failure's code (domain.CodeOf), never its text
	NodeFieldCursor      = "cursor"       // tail_*: the follow's cursor, a stream id ({pos}-0)
	NodeFieldStreamFirst = "stream_first" // tail_gap: the entry the stream holds after the rows the store could not supply
)

// The stream fields a NodeEvent is flattened into beside its own fields.
const (
	NodeEventFieldKind = "kind"
	NodeEventFieldAt   = "at" // RFC 3339 with nanoseconds
)

// NodeEventsKey is the rolling window of one node's events, in the fleet's
// hash slot like FleetKey.
func NodeEventsKey(nodeID string) Key { return Key{"fleet", "node-events:" + nodeID} }

// NodeNoticesKey is the rolling window of one node's notice events
// (NodeEventNotice), beside NodeEventsKey so a run of notices never pushes
// another kind of event out of that window.
func NodeNoticesKey(nodeID string) Key { return Key{"fleet", "node-notices:" + nodeID} }

// The windows of a node's events a read names.
const (
	NodeWindowEvents  = "events"  // NodeEventsKey; the default
	NodeWindowNotices = "notices" // NodeNoticesKey
)

// NodeWindowKey is the key of a node's window by its name ("" is
// NodeWindowEvents); false for a name that is none.
func NodeWindowKey(nodeID, window string) (Key, bool) {
	switch window {
	case "", NodeWindowEvents:
		return NodeEventsKey(nodeID), true
	case NodeWindowNotices:
		return NodeNoticesKey(nodeID), true
	}
	return Key{}, false
}

// StreamFields flattens e for NodeEventsKey: kind, at, then its own fields.
// A field named kind or at is shadowed by the event's own.
func (e NodeEvent) StreamFields() map[string]string {
	out := make(map[string]string, len(e.Fields)+2)
	for k, v := range e.Fields {
		out[k] = v
	}
	out[NodeEventFieldKind] = e.Kind
	out[NodeEventFieldAt] = e.At.UTC().Format(time.RFC3339Nano)
	return out
}

// NodeEventOf reads a NodeEventsKey entry back. A malformed at reads as the
// zero time: the window is advisory and one bad entry hides nothing else.
func NodeEventOf(node string, fields map[string]string) NodeEvent {
	e := NodeEvent{Node: node, Kind: fields[NodeEventFieldKind], Fields: make(map[string]string, len(fields))}
	e.At, _ = time.Parse(time.RFC3339Nano, fields[NodeEventFieldAt])
	for k, v := range fields {
		if k != NodeEventFieldKind && k != NodeEventFieldAt {
			e.Fields[k] = v
		}
	}
	return e
}

// The placers a node names on its reflection (NodeReflection.Placer).
const (
	PlacerByApp  = "by_app" // domain.PlaceByApp, the default
	PlacerCustom = "custom" // one a Go main wired
)
