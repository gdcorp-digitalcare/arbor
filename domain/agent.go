package domain

import (
	"encoding/json"
	"sort"
	"time"
)

// AgentStatus is the platform lifecycle of an agent. Residency (resident or
// hibernated) is orthogonal and lives only in the lease fields.
type AgentStatus string

const (
	AgentInitializing AgentStatus = "initializing"
	AgentRunning      AgentStatus = "running"
	AgentParked       AgentStatus = "parked" // the runtime parked it (park.go); only a terminate claims it
	AgentClosing      AgentStatus = "closing"
	AgentClosed       AgentStatus = "closed"
)

// Agent is a durable, addressable, message-driven unit: a row, optionally
// with a resident goroutine while a lease is held.
type Agent struct {
	ID            string
	SessionID     string
	ParentID      string // empty for roots
	Path          string // materialized path "/{root}/.../{self}", set by the store
	DefinitionURN string // app:name:version
	Modules       map[string]json.RawMessage
	Status        AgentStatus
	State         json.RawMessage
	// Projection is what the actor shows of itself (docs/core-model.md
	// "What a step commits"): opaque JSON its behavior returns, stored with
	// the step that returned it (Step.Projection). Its state stays private;
	// a reader reads this. Nil until a step (or the spawn) sets one.
	Projection json.RawMessage
	// InitialProjection is the projection the actor was created with
	// (what its spawn or its open gave it), kept beside Projection, which
	// each step may replace: a fork or an import shows an actor's
	// projection as of its point (ProjectionAsOf), the initial one when no
	// step by then returned one. Set once, with the row; never changed.
	InitialProjection json.RawMessage
	Epoch             int64
	LeaseHolder       string
	LeaseExpiresAt    *time.Time
	LastTurnAt        *time.Time
	TurnCount         int
	FailedTurns       int
	// FinalEpoch is the epoch of the agent's newest final step (0 = none),
	// written by the commit of that step: a claim's epoch above it is a
	// turn open (Receiving).
	FinalEpoch int64
	// Meter is the agent's own sums (Step.Meter, CounterSteps included),
	// added at every commit; Subtree the same over the agent and its
	// descendants, rolled up by every descendant's commit in its
	// transaction (docs/2026-10-04-design-kernel.md §7).
	Meter   Meter
	Subtree Meter
	// Caps are the agent's actor and subtree caps: from its spawn (the
	// child's row in the ChildSpec), or the settings for a root; SetCaps
	// changes them.
	Caps          []Cap
	MaxLifetimeAt time.Time
	// Idle is how long the agent may go without a turn before the sweeper
	// terminates it (lifetime.idle, §3), measured from its last turn or its
	// creation; 0 = never.
	Idle Duration
	// Granted is the addresses granted to the agent (domain.Holds,
	// docs/2026-10-04-design-kernel.md §4): by its parent at spawn (a peer group,
	// §7.3b), by its session's definition (the supervisor's AddressSession), or
	// by any sender holding them (Send.Grant). Its own, its parent's and its
	// children's are structural and never stored.
	Granted []Address
	// Name is the agent's handle among its siblings (model.md §7.3a): a
	// child's is given at spawn or generated (<template>-<n>), unique among
	// its parent's children, and send, close and join accept it in place of
	// the id. "" for an agent made before names; see DisplayName.
	Name string
	// InstanceKey is an instanced root's key (model.md §4 "Route modes"):
	// the participant id, role or label value it was opened for; its Name
	// is "<definition>[<key>]". "" for every other agent.
	InstanceKey string
	// Principal is who the actor acts for (ActorPrincipal,
	// docs/2026-11-10-design-connections.md §1): the app or one participant, set when
	// the row is made (RootPrincipal, SpawnPrincipal) and never changed.
	Principal ActorPrincipal
	// StateRelease is the release (its version) that last wrote State: the store
	// stamps the session's release at every final commit (model.md §6
	// "Builds, releases, revisions"), so a future upgrade knows where each
	// agent's state stands. "" = never written by a final commit.
	StateRelease string
	// LedgerHead is the index of the newest entry of the agent's own ledger
	// (ActorEntry.Index; 0 = none): every commit allocates the indexes of
	// the rows it writes from it and moves it, in the same transaction,
	// fenced by the epoch like everything else (docs/2026-10-04-design-kernel.md §2).
	LedgerHead int64
	CreatedAt  time.Time
	ClosedAt   *time.Time
	// ClosedPos is the session-ledger position at which the agent closed (0
	// while it is alive), set by the write that closes it: a child's close
	// is its child_event row, a root closed by its own step is that step's
	// row, and any other close (a kill) takes the next position for itself,
	// a position no row holds. A fork reads the agent closed as of a
	// position At exactly when 0 < ClosedPos <= At (PlanFork); what is
	// written in its name after it closed does not move it.
	ClosedPos int64
	// SpawnedSessionStep is the session step (TurnStep.SessionStep) of the
	// commit that spawned the actor: 0 for a root, and for an actor made
	// outside a step. Written by that commit on the child's row, copied
	// whole by a fork and carried by an archive.
	SpawnedSessionStep int64
	// LastSessionStep is the session step of the actor's newest committed
	// step (0 before its first): written by every commit of the actor on the
	// row the commit already updates; a fork takes the newest of the steps it
	// copies, an import the archive's.
	LastSessionStep int64
}

// LeaseEnd is the end of a lease taken or renewed at now for ttl, as every
// store writes it: the kernel's time contract, whole microseconds, now and
// ttl each cut to the microsecond and added (what Postgres computes from the
// instants its driver hands it at that resolution), so a lease reads back
// the same on every store whatever its caller's now carries below one.
func LeaseEnd(now time.Time, ttl time.Duration) time.Time {
	return now.Truncate(time.Microsecond).Add(ttl.Truncate(time.Microsecond))
}

// LeaseLive reports whether the agent's lease is held and unexpired at now.
func (a Agent) LeaseLive(now time.Time) bool {
	return a.LeaseHolder != "" && a.LeaseExpiresAt != nil && a.LeaseExpiresAt.After(now)
}

// Claimable reports whether the agent may be claimed at all (closed agents
// never are).
func (a Agent) Claimable() bool { return a.Status != AgentClosed }

// DueCandidate is an actor ClaimDue may claim, with what orders it: whether
// its turn is unfinished, and the seq of its oldest due message (0: none
// due).
type DueCandidate struct {
	AgentID    string
	Unfinished bool
	Oldest     int64
}

// ClaimDueOrder sorts cs in the order ClaimDue claims (Claims.ClaimDue):
// an unfinished turn first, then by the oldest due message (none due first,
// since only an unfinished turn is due work without one), then by id
// (bytewise). A store whose query orders natively orders the same.
func ClaimDueOrder(cs []DueCandidate) {
	sort.Slice(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.Unfinished != b.Unfinished {
			return a.Unfinished
		}
		if a.Oldest != b.Oldest {
			return a.Oldest < b.Oldest
		}
		return a.AgentID < b.AgentID
	})
}

// TapDirection says which side of a watched actor a wiretap message came
// from, as the loop and the SDK's agent() present a listener's delivery:
// what it emitted to its outbox (out), a fact it published (event), or
// what it heard (in: a TypeHeard entry).
type TapDirection string

const (
	TapIn  TapDirection = "in"
	TapOut TapDirection = "out"
)

// TurnStep is one committed step of a turn: the journal row.
type TurnStep struct {
	AgentID string
	Epoch   int64
	Step    int
	// Pos is the step's position in the session ledger, allocated by
	// CommitStep from the same sequence as every other ledger row (message
	// seqs, processed positions, outbox positions, event positions): after
	// the messages it consumed and before whatever it caused (a spawn, a
	// message, an outbox event, a platform event), the order of the
	// agent's own index (ActorEntry: received, recorded, sent). LedgerSince
	// reads it back as a "step" entry.
	Pos int64
	// SessionStep is the step's number among its session's steps: 1-based
	// and dense, the session meter's CounterSteps after the commit's own
	// count, written by CommitStep under the session row it holds (so unique
	// per session). A fork copies steps whole and keeps their numbers, so
	// the session's counter continues from the last it carries. It is the
	// stored row's, not Step's: what a behavior returns does not name it.
	SessionStep int64
	Entries     json.RawMessage // what the step recorded (Step.Recorded): transcript entries; placeholders, never blobs
	Processed   []int64         // inbox seqs consumed by this step (Step.Consumed)
	Meter       Meter           // what the step added to the counters (Step.Meter and CounterSteps)
	Final       bool            // the step ended its turn (Step.Done)
	// Notes are the behavior's own typed records of the step
	// (Step.Notes), beside Entries; the kernel ignores them.
	Notes []Note
	// Projection is the projection the step returned (Step.Projection),
	// nil when it returned none: a fork or an import takes an actor's as of
	// its point from its newest step at or before it (ProjectionAsOf). The
	// stored row's, not Step's: what a behavior returns is Step.Projection.
	Projection  json.RawMessage
	CommittedAt time.Time
}

// ProjectionAsOf is the projection an actor showed at position at: the
// one its newest step at or before at returned, else the one it was
// created with (initial). steps may hold other actors' and later steps.
func ProjectionAsOf(agentID string, initial json.RawMessage, steps []TurnStep, at int64) json.RawMessage {
	out, best := initial, int64(-1)
	for _, st := range steps {
		if st.AgentID == agentID && st.Pos <= at && st.Pos > best && st.Projection != nil {
			out, best = st.Projection, st.Pos
		}
	}
	return out
}

// OutboxEvent is an entry of an actor's outbox. Pos is its position in the
// session ledger, allocated by the store at commit from the same sequence as
// message positions; its stream's stream id is {pos}-0 (StreamEntryID).
// PumpedAt is when its stream appended it (set at once for an entry no
// stream delivers: For none, or an actor with no stream).
type OutboxEvent struct {
	AgentID      string
	Epoch        int64
	Pos          int64
	For          EntryFor
	Kind         string
	Payload      json.RawMessage
	TraceContext string
	CreatedAt    time.Time
	PumpedAt     *time.Time
	// Speaker is the speaker of the turn that emitted the entry
	// (Send.Speaker): not part of what the outside reads, but what a
	// binding's delivery of the entry carries (BoundEntry.Speaker), so a
	// child's report speaks as who woke the child.
	Speaker *Speaker
	// Uncarried says no stream binding of the row's session can carry it:
	// the sweeper's read of the rows not yet delivered never reads it again.
	// False for every row a commit writes today; a store keeps it with the
	// row, and a fork, an import and an archive carry it.
	Uncarried bool
}
