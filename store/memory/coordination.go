package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
)

// CoordinationStore is the in-memory domain.CoordinationStore. One mutex
// guards everything; every method is one atomic "transaction". It models the
// failure modes the Postgres implementation has: epoch fencing, lease expiry,
// step ordering, and status transitions.
type CoordinationStore struct {
	mu sync.Mutex

	sessions map[string]*domain.Session
	// erasing is the partitions marked as being erased, by {app, partition}:
	// the instant each mark ends (MarkPartitionErasing)
	erasing  map[[2]string]time.Time
	agents   map[string]*domain.Agent
	kids     map[string][]string // the ids of each actor's children, in the order they were stored (an own close and a terminate walk the subtree by it)
	messages []*domain.Message   // arrival order; Seq is a ledger position
	steps    map[string][]domain.TurnStep
	// openTurns is the agents whose newest step, in any epoch, is not final
	// (unfinished's fact, kept by every writer of steps: CommitStep,
	// ForkSession, ImportSession, removeRows), so ClaimDue reads its
	// candidates and not every agent (docs/tasks.md K-30)
	openTurns map[string]bool
	outbox    []*domain.OutboxEvent
	events    []ledgerEvent // typed platform decisions, at their positions
	// rowsOf is each session's own rows in position order (sessionRows), kept by
	// every writer of the four above, so a ledger page reads only its session's
	// rows past its position and costs its limit (docs/tasks.md K-81);
	// ledgerRead counts the rows such a read visited (the tests' proxy for it)
	rowsOf     map[string]*sessionRows
	ledgerRead int
	bindings   map[string]*domain.Binding
	// deliveries is every (binding, entry) delivered as an inbox message,
	// by DeliveryID: a repeat is a no-op.
	deliveries map[string]bool
	pos        int64 // the session-wide ledger sequence (shared by seqs, processed positions, outbox positions)
	// index is each agent's own ledger (domain.ActorIndexRow), by agent id,
	// in index order: rows point at their ledger rows by position.
	index map[string][]domain.ActorIndexRow
	// originPos maps a forked row's position to its position in the
	// origin's ledger (LedgerEntry.OriginPos).
	originPos map[int64]int64
	// writeEnds is each session's write ends, ascending (the end of every
	// write: domain.LedgerEntry.ForkPoint); writing is the write the lock
	// holds: its highest position in each session it allocated one for.
	writeEnds map[string][]int64
	writing   map[string]int64
	// blobs is the ledger's content-addressed bytes (domain.BlobRef ->
	// bytes), the databases' ledger_blob: a step's entries and an outbox
	// row's payload are stored once per content, and every row with that
	// content (a fork's copies among them) holds the one stored slice.
	// The bytes are as written; a fork's rows read them re-keyed (rekeys).
	blobs map[string]json.RawMessage
	// rekeys is each fork's rekey-on-read (domain.ForkRekey), by session id.
	rekeys map[string]domain.ForkRekey
	// owed is the lifecycle calls owed to the resource modules
	// (domain.LifecycleCall), in id order; lastCall is the newest id given.
	owed     []domain.LifecycleCall
	lastCall int64

	nextWatcher   int
	workWatchers  map[int]*domain.NoticeMailbox // a work watch is a mailbox that never drops (K-57); the evict watch keeps its buffer
	evictWatchers map[int]chan domain.EvictNotice
	silentWatches map[int]struct{} // watches that hear nothing (SilenceWatches) until PingWatches ends them

	// commitFaults are armed one-shot CommitStep failures (FailCommitWhen).
	commitFaults []commitFault
	// callFaults are armed one-shot failures of other calls (FailNext).
	callFaults map[string][]error
	// afterApply are armed one-shot failures of calls that apply first
	// (FailCommitAfterApply, FailNextAfterApply), by method.
	afterApply map[string][]error
	// forkInFlight is the armed ForkSession that fails as unavailable and is
	// applied later (FailNextForkInFlight): the call still in flight on a
	// server when the caller's read says the fork is not there.
	forkInFlight *inflightFork
	// blocked are armed one-shot waits (BlockNext), by method: each the
	// channel closed once a call waits on it.
	blocked map[string][]chan struct{}
	// dropNotices is how many work notices to lose (DropWorkNotices).
	dropNotices int
	// down refuses every call as unavailable (Unavailable): the store
	// cannot be reached, as a closed database or a closed pool.
	down atomic.Bool
	// clock and clockOffset are the store's own clock (StoreNow): SetClock's,
	// plus SetClockOffset's skew.
	clock       domain.Clock
	clockOffset time.Duration
	// betweenSnapshotReads runs inside SessionSnapshot (BetweenSnapshotReads).
	betweenSnapshotReads func()
}

// FailNext makes the next call of the named method fail with err (nil: the
// store's unavailable error), applying nothing: a renewal that never
// reached the database, a claim on a dropped connection. The methods that
// honour it are the lease and claim calls a node makes on its own clock:
// "RenewLeases", "ClaimDue", "ClaimAgent", "ReleaseLease", and
// "EnsureRootInstance" (a front door opening an instance), "ActorLedger"
// (an agent's own ledger read), the stream's calls ("ListBindings",
// "StreamBacklog", "MarkDelivered") and the outbox read ("OutsideSince"), and the named-artifact index's writes and
// reads ("PutArtifactVersion",
// "GetArtifact", "ListArtifacts", "ListArtifactVersions",
// "DeleteArtifact"), "SetCaps", "DeleteSession", "ArchiveSession",
// "SessionSnapshot", the owed lifecycle calls' list, acknowledgment and
// deferral ("OwedLifecycleCalls", "AckLifecycleCall", "DeferLifecycleCall"),
// a session's clock advanced ("AdvanceClock"), the listing's aggregate
// ("TallySessions"), and the watches ("WatchWork",
// "WatchEvict": a listener that could not connect). One shot;
// several may be armed per method and are spent in order.
func (s *CoordinationStore) FailNext(op string, err error) {
	s.mu.Lock()
	defer s.unlock()
	if err == nil {
		err = domain.Unavailable("store unavailable: "+op+" (injected)", nil)
	}
	if s.callFaults == nil {
		s.callFaults = map[string][]error{}
	}
	s.callFaults[op] = append(s.callFaults[op], err)
}

// FailNextAfterApply makes the next call of the named method apply as
// usual and then fail with err (nil: the store's unavailable error): the
// call reached the database and its reply was lost (COMMIT sent, the
// connection dropped before the answer), the one failure a caller cannot
// tell from a call that never ran. The methods that honour it are the
// lease and claim calls: "ClaimAgent", "ClaimDue", "RenewLeases",
// "ReleaseLease" (CommitStep's is FailCommitAfterApply), and "ForkSession"
// (the fork's rows stand, the caller hears a failure). Notices the call
// raised are raised. One shot; several may be armed per method.
func (s *CoordinationStore) FailNextAfterApply(op string, err error) {
	s.mu.Lock()
	defer s.unlock()
	if err == nil {
		err = domain.Unavailable("store reply lost: "+op+" applied (injected)", nil)
	}
	if s.afterApply == nil {
		s.afterApply = map[string][]error{}
	}
	s.afterApply[op] = append(s.afterApply[op], err)
}

// inflightFork is a ForkSession held back: its command, as the caller made
// it, applied when the test fires the hook FailNextForkInFlight returned.
type inflightFork struct {
	cmd domain.ForkCmd
	now time.Time
}

// FailNextForkInFlight makes the next ForkSession fail as unavailable and
// apply nothing yet: a call that timed out on the caller's side while the
// server still has it in flight (Postgres: the statement running on, the
// connection's context done). The function it returns is the server
// finishing the call: it applies the fork as the call made it and returns
// what the store answers. A caller that reads the fork's row between the
// two finds none, and the fork stands afterwards. One shot.
func (s *CoordinationStore) FailNextForkInFlight() (apply func() error) {
	held := &inflightFork{}
	s.mu.Lock()
	s.forkInFlight = held
	s.unlock()
	return func() error {
		_, err := s.ForkSession(context.Background(), held.cmd, held.now)
		return err
	}
}

// FailCommitAfterApply makes the next CommitStep that applies (passes its
// checks and writes) fail with err afterwards (nil: the store's
// unavailable error): the commit stands, its notices raised, and the
// caller hears a failure. One shot.
func (s *CoordinationStore) FailCommitAfterApply(err error) { s.FailNextAfterApply("CommitStep", err) }

// afterFault spends the first armed after-apply fault for op; caller holds
// the lock.
func (s *CoordinationStore) afterFault(op string) error {
	if q := s.afterApply[op]; len(q) > 0 {
		s.afterApply[op] = q[1:]
		return q[0]
	}
	return nil
}

// BlockNext makes the next call of the named method wait, before it reaches
// anything, until its context is done, and then fail as every call under a
// done context does (unavailable, retryable), applying nothing: a call stuck
// on a connection that never answers, which only the caller's deadline
// ends. The channel returned is closed once a call waits on it. The methods
// that honour it are "RenewLeases" (the node's renewal) and "StoreNow" (its
// clock read after it), each under a deadline of its own. One shot; several
// may be armed and are spent in order.
func (s *CoordinationStore) BlockNext(op string) <-chan struct{} {
	s.mu.Lock()
	defer s.unlock()
	if s.blocked == nil {
		s.blocked = map[string][]chan struct{}{}
	}
	ch := make(chan struct{})
	s.blocked[op] = append(s.blocked[op], ch)
	return ch
}

// blockFault spends the first armed wait for op, if any, and waits until
// ctx is done. The caller does not hold the lock.
func (s *CoordinationStore) blockFault(ctx context.Context, op string) {
	s.mu.Lock()
	q := s.blocked[op]
	if len(q) == 0 {
		s.unlock()
		return
	}
	waiting := q[0]
	s.blocked[op] = q[1:]
	s.unlock()
	close(waiting)
	<-ctx.Done()
}

// callFault spends the first armed fault for op; caller holds the lock.
func (s *CoordinationStore) callFault(op string) error {
	if q := s.callFaults[op]; len(q) > 0 {
		s.callFaults[op] = q[1:]
		return q[0]
	}
	return nil
}

// Unavailable makes every call fail as unavailable and retryable, applying
// nothing (true), or work again (false): a store that cannot be reached,
// as a SQLite store whose database is closed or a Postgres store whose pool
// is (coordtest RunDown). The watches are refused too; a watch already
// open stays open, as a listener's connection outlives its pool's.
func (s *CoordinationStore) Unavailable(down bool) { s.down.Store(down) }

// SetClock is the clock StoreNow reads: the store's own, as the database's
// would be. Without one StoreNow is refused as internal: this package reads
// no wall clock. The root sets it to its node's clock at each build, so two
// nodes sharing one memory store read the last-built node's clock: the
// comparison only reports, so that is enough.
func (s *CoordinationStore) SetClock(c domain.Clock) {
	s.mu.Lock()
	defer s.unlock()
	s.clock = c
}

// SetClockOffset skews the store's clock by d from SetClock's (negative:
// behind): the fault that drives a node's clock against the store's. The
// fault switches Unavailable and FailNext("StoreNow", err) apply to StoreNow
// as to any call.
func (s *CoordinationStore) SetClockOffset(d time.Duration) {
	s.mu.Lock()
	defer s.unlock()
	s.clockOffset = d
}

// StoreNow implements domain.StoreClock: the clock SetClock was given plus
// SetClockOffset's skew.
func (s *CoordinationStore) StoreNow(ctx context.Context) (time.Time, error) {
	s.blockFault(ctx, "StoreNow")
	if err := s.live(ctx); err != nil {
		return time.Time{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("StoreNow"); err != nil {
		return time.Time{}, err
	}
	if s.clock == nil {
		return time.Time{}, domain.Internal("memory store: StoreNow has no clock (SetClock)", nil)
	}
	return s.clock.Now().Add(s.clockOffset), nil
}

var _ domain.StoreClock = (*CoordinationStore)(nil)

// DropWorkNotices loses the next n work notices (NOTIFY is best effort: a
// listener reconnecting, a notice raised while nobody listened); n < 0
// loses every notice until DropWorkNotices(0). The work itself is
// committed as usual; only the poll (ClaimDue) can find it.
func (s *CoordinationStore) DropWorkNotices(n int) {
	s.mu.Lock()
	defer s.unlock()
	s.dropNotices = n
}

// commitFault fails the first CommitStep match accepts with err.
type commitFault struct {
	match func(domain.StepCommit) bool
	err   error
}

// FailNextCommit makes the next CommitStep fail with err, applying nothing:
// the failure mode of a real store's commit (a deadlock victim, a dropped
// connection) for tests of what the caller does next. One shot.
func (s *CoordinationStore) FailNextCommit(err error) { s.FailCommitWhen(nil, err) }

// FailCommitWhen makes the first CommitStep that match accepts (nil: any)
// fail with err, applying nothing. One shot; several may be armed, and each
// commit spends at most one, the earliest armed that matches.
func (s *CoordinationStore) FailCommitWhen(match func(domain.StepCommit) bool, err error) {
	s.mu.Lock()
	defer s.unlock()
	s.commitFaults = append(s.commitFaults, commitFault{match: match, err: err})
}

// commitFault spends the first armed fault c matches; caller holds the lock.
func (s *CoordinationStore) commitFault(c domain.StepCommit) error {
	for i, f := range s.commitFaults {
		if f.match == nil || f.match(c) {
			s.commitFaults = append(s.commitFaults[:i:i], s.commitFaults[i+1:]...)
			return f.err
		}
	}
	return nil
}

// NewCoordinationStore returns an empty store.
func NewCoordinationStore() *CoordinationStore {
	return &CoordinationStore{
		sessions:      map[string]*domain.Session{},
		erasing:       map[[2]string]time.Time{},
		agents:        map[string]*domain.Agent{},
		kids:          map[string][]string{},
		steps:         map[string][]domain.TurnStep{},
		rowsOf:        map[string]*sessionRows{},
		openTurns:     map[string]bool{},
		bindings:      map[string]*domain.Binding{},
		deliveries:    map[string]bool{},
		index:         map[string][]domain.ActorIndexRow{},
		originPos:     map[int64]int64{},
		writeEnds:     map[string][]int64{},
		blobs:         map[string]json.RawMessage{},
		rekeys:        map[string]domain.ForkRekey{},
		workWatchers:  map[int]*domain.NoticeMailbox{},
		evictWatchers: map[int]chan domain.EvictNotice{},
		silentWatches: map[int]struct{}{},
	}
}

var _ domain.CoordinationStore = (*CoordinationStore)(nil)

const watchBuffer = 256

// ---- sessions -------------------------------------------------------------

func (s *CoordinationStore) CreateSession(ctx context.Context, ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	if err := domain.RowsPlaced(ses.ID, roots, bindings); err != nil {
		return err
	}
	if err := s.live(ctx); err != nil {
		return err
	}
	kind, err := domain.ParseSessionKind(string(ses.Kind))
	if err != nil {
		return err
	}
	ses.Kind = kind
	if ses.Predecessor != "" {
		if err := domain.PlacedWith(ses.ID, ses.Predecessor, "id"); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.unlock()
	if _, ok := s.sessions[ses.ID]; ok {
		return domain.New(domain.CodeDuplicate, fmt.Sprintf("session %q already exists", ses.ID))
	}
	if ses.ExternalID != "" {
		for _, other := range s.sessions {
			if other.App == ses.App && other.ExternalID == ses.ExternalID {
				return domain.New(domain.CodeDuplicate, fmt.Sprintf("session with external_id %q already exists in app %q", ses.ExternalID, ses.App)).
					WithDetails(domain.FieldDetail("external_id", "duplicate", other.ID))
			}
		}
	}
	for _, a := range roots {
		if _, ok := s.agents[a.ID]; ok {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
		}
	}
	// A successor (model.md §2.1 "The successor") continues its
	// predecessor: linked under the lock that makes the create one step.
	var pred *domain.Session
	if ses.Predecessor != "" {
		pred = s.sessions[ses.Predecessor]
		if err := domain.SuccessorLinkRefusal(ses, pred); err != nil {
			return err
		}
	}
	// An erase's mark (MarkPartitionErasing), read under the lock that
	// makes the create one step: a mark the open's own time has not
	// reached refuses it.
	if until, ok := s.erasing[[2]string{ses.App, ses.Partition}]; ok && ses.Partition != "" && ses.CreatedAt.Before(until) {
		return domain.PartitionErasing(ses.App, ses.Partition, until)
	}
	// The partition's mode (model.md §2.1), decided under the lock that
	// makes the create one step.
	if ses.Partition != "" {
		var in []domain.Session
		for _, other := range s.sessions {
			if other.App == ses.App && other.Partition == ses.Partition {
				in = append(in, *other)
			}
		}
		if err := domain.PartitionRefusal(ses, in, s.continuing(ses.App, ses.Partition)); err != nil {
			return err
		}
	}
	// A binding's actors must be roots being created.
	rootIDs := make(map[string]bool, len(roots))
	for _, a := range roots {
		rootIDs[a.ID] = true
	}
	if err := s.checkBindings(ses.ID, bindings, func(id string) bool { return rootIDs[id] }); err != nil {
		return err
	}
	c := cloneSession(ses)
	c.Successor = ""
	s.sessions[ses.ID] = &c
	if pred != nil {
		// the link, both ways, and the owed open acknowledged in the same write
		pred.Successor = ses.ID
		s.ackSuccessor(pred.ID)
	}
	for _, a := range roots {
		ac := cloneAgent(a)
		ac.Path = "/" + ac.ID
		ac.InitialProjection = append(json.RawMessage(nil), ac.Projection...)
		s.putAgent(&ac)
	}
	for _, m := range boots {
		s.insertMessage(m, m.DeliverAt)
		s.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID})
	}
	for _, p := range c.Participants {
		s.appendEvent(ses.ID, domain.ParticipantLedgerEvent(domain.LedgerEventParticipantJoined, p), p.JoinedAt)
	}
	for _, a := range roots {
		if domain.IsExposed(a) {
			s.addBinding(domain.StreamBinding(a), "")
		}
	}
	for _, b := range bindings {
		b.Session = ses.ID
		s.addBinding(b, "")
	}
	return nil
}

// checkBindings refuses bindings no store could keep: a malformed one
// (req.invalid), a taken or repeated id (conflict.duplicate), an actor
// source or target that known says is no agent of the session
// (not_found.agent). Caller holds the lock.
func (s *CoordinationStore) checkBindings(sessionID string, bindings []domain.Binding, known func(id string) bool) error {
	seen := map[string]bool{}
	for _, b := range bindings {
		if err := b.Validate(); err != nil {
			return err
		}
		if _, ok := s.bindings[b.ID]; ok || seen[b.ID] {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("binding %q already exists", b.ID))
		}
		seen[b.ID] = true
	}
	for _, b := range bindings {
		refs := []string{b.Target.Actor + b.Target.Stream}
		if b.Source.Kind == domain.BindActor || b.Source.Kind == domain.BindForest {
			refs = append(refs, b.Source.Actor)
		}
		for _, id := range refs {
			if known(id) {
				continue
			}
			if a, ok := s.agents[id]; !ok || a.SessionID != sessionID {
				return domain.NotFound("agent", id)
			}
		}
	}
	return nil
}

// liveRoot says the session has no root, or some root of it is neither
// closing nor closed (a session whose roots all are is ending:
// EnsureRootInstance refuses it). Caller holds the lock.
func (s *CoordinationStore) liveRoot(sessionID string) bool {
	roots := 0
	for _, a := range s.agents {
		if a.SessionID == sessionID && a.ParentID == "" {
			roots++
			if a.Status != domain.AgentClosing && a.Status != domain.AgentClosed {
				return true
			}
		}
	}
	return roots == 0
}

// EnsureRootInstance implements domain.CoordinationStore (model.md §4
// "Route modes"): under the store's one lock, the find and the create are
// one step, so concurrent ensures of a key create one row.
func (s *CoordinationStore) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	if err := domain.RowsPlaced(inst.Agent.SessionID, []domain.Agent{inst.Agent}, inst.Bindings); err != nil {
		return domain.Agent{}, false, err
	}
	if err := s.live(ctx); err != nil {
		return domain.Agent{}, false, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("EnsureRootInstance"); err != nil {
		return domain.Agent{}, false, err
	}
	a := inst.Agent
	ses, ok := s.sessions[a.SessionID]
	if !ok {
		return domain.Agent{}, false, domain.NotFound("session", a.SessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.Agent{}, false, domain.ErrSessionArchived(ses.ID)
	}
	if ses.Status != domain.SessionRunning {
		return domain.Agent{}, false, domain.Conflict(domain.CodeSessionClosing, "session "+ses.ID+" is "+string(ses.Status)+"; no instance opens in it").WithRetryable(false)
	}
	var previous *domain.Agent
	for _, cur := range s.agents {
		if cur.SessionID != a.SessionID || cur.ParentID != "" || cur.InstanceKey != a.InstanceKey || cur.Template() != inst.Definition {
			continue
		}
		if cur.Status != domain.AgentClosed && cur.Status != domain.AgentClosing {
			return cloneAgent(*cur), false, nil
		}
		if previous == nil || cur.CreatedAt.After(previous.CreatedAt) || (cur.CreatedAt.Equal(previous.CreatedAt) && cur.ID > previous.ID) {
			previous = cur
		}
	}
	if !s.liveRoot(a.SessionID) {
		return domain.Agent{}, false, domain.ErrSessionEnding(a.SessionID)
	}
	if _, ok := s.agents[a.ID]; ok {
		return domain.Agent{}, false, domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
	}
	known := func(id string) bool {
		if id == a.ID {
			return true
		}
		other, ok := s.agents[id]
		return ok && other.SessionID == a.SessionID
	}
	if err := s.checkBindings(a.SessionID, inst.Bindings, known); err != nil {
		return domain.Agent{}, false, err
	}
	start := s.pos
	ac := cloneAgent(a)
	ac.ParentID = ""
	ac.Path = "/" + ac.ID
	if ac.CreatedAt.IsZero() {
		ac.CreatedAt = now
	}
	ac.InitialProjection = append(json.RawMessage(nil), ac.Projection...)
	s.putAgent(&ac)
	s.insertMessage(inst.Boot, now)
	s.notifyWork(domain.WorkNotice{AgentID: ac.ID, SessionID: ac.SessionID})
	if domain.IsExposed(ac) {
		s.addBinding(domain.StreamBinding(ac), "")
	}
	for _, b := range inst.Bindings {
		b.Session = ac.SessionID
		s.addBinding(b, "")
	}
	payload := domain.InstanceOpenedPayload{AgentID: ac.ID, Definition: inst.Definition, Key: ac.InstanceKey}
	if previous != nil {
		payload.Previous = previous.ID
	}
	raw, _ := json.Marshal(payload)
	s.appendEvent(ac.SessionID, domain.LedgerEvent{AgentID: ac.ID, Kind: domain.LedgerEventInstanceOpened, Payload: raw}, now)
	s.deliver(start, "")
	return cloneAgent(ac), true, nil
}

// appendEvent writes one session ledger event at the next position; caller
// holds the lock.
func (s *CoordinationStore) appendEvent(sessionID string, ev domain.LedgerEvent, now time.Time) {
	s.addEvent(ledgerEvent{Pos: s.nextPos(sessionID), SessionID: sessionID, AgentID: ev.AgentID, Kind: ev.Kind,
		Payload: append(json.RawMessage(nil), ev.Payload...), At: now})
}

// ---- participants ---------------------------------------------------------

// JoinParticipant implements domain.CoordinationStore (domain.PlanJoin).
func (s *CoordinationStore) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	if err := s.live(ctx); err != nil {
		return domain.Participant{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(sessionID)
	}
	if ses.Status != domain.SessionRunning {
		return domain.Participant{}, domain.Conflict(domain.CodeSessionClosing, "session "+sessionID+" is "+string(ses.Status)+"; no one joins it").WithRetryable(false)
	}
	joined, err := domain.PlanJoin(ses.Participants, p, max)
	if err != nil {
		return domain.Participant{}, err
	}
	ses.Participants = append(domain.CloneParticipants(ses.Participants), joined)
	start := s.pos
	s.appendEvent(sessionID, domain.ParticipantLedgerEvent(domain.LedgerEventParticipantJoined, joined), joined.JoinedAt)
	s.deliver(start, "")
	return domain.CloneParticipants([]domain.Participant{joined})[0], nil
}

// LeaveParticipant implements domain.CoordinationStore (domain.PlanLeave).
func (s *CoordinationStore) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	if err := s.live(ctx); err != nil {
		return domain.Participant{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(sessionID)
	}
	out, left, changed, err := domain.PlanLeave(ses.Participants, participantID, now)
	if err != nil {
		return domain.Participant{}, err
	}
	if changed {
		ses.Participants = out
		start := s.pos
		s.appendEvent(sessionID, domain.ParticipantLedgerEvent(domain.LedgerEventParticipantLeft, left), now)
		s.deliver(start, "")
	}
	return domain.CloneParticipants([]domain.Participant{left})[0], nil
}

// IdentifyParticipant implements domain.CoordinationStore (domain.PlanIdentify).
func (s *CoordinationStore) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	if err := s.live(ctx); err != nil {
		return domain.Participant{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(sessionID)
	}
	out, p, changed, identified, err := domain.PlanIdentify(ses.Participants, participantID, subject, audience, scopes)
	if err != nil {
		return domain.Participant{}, err
	}
	if changed {
		ses.Participants = out
	}
	if identified {
		start := s.pos
		s.appendEvent(sessionID, domain.ParticipantLedgerEvent(domain.LedgerEventParticipantIdentified, p), now)
		s.deliver(start, "")
	}
	return domain.CloneParticipants([]domain.Participant{p})[0], nil
}

// ---- bindings -------------------------------------------------------------

// addBinding stores a binding and, when it starts with history (not
// StartNow, Position 0), delivers the history at once; caller holds the
// lock. node is the hint on the work notices.
func (s *CoordinationStore) addBinding(b domain.Binding, node string) {
	c := domain.CloneBinding(b)
	if c.StartNow {
		c.Position = s.pos
	}
	c.Created, c.StartNow = s.pos, false
	s.bindings[c.ID] = &c
	if c.Position == 0 && !c.IsStream() {
		s.deliverTo(0, node, &c)
	}
}

// ListBindings implements domain.CoordinationStore.
func (s *CoordinationStore) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ListBindings"); err != nil {
		return nil, err
	}
	if _, ok := s.sessions[sessionID]; !ok {
		return nil, domain.NotFound("session", sessionID)
	}
	return s.listBindings(sessionID), nil
}

// listBindings is a session's bindings by id. Caller holds the lock.
func (s *CoordinationStore) listBindings(sessionID string) []domain.Binding {
	var out []domain.Binding
	for _, b := range s.bindings {
		if b.Session == sessionID {
			out = append(out, domain.CloneBinding(*b))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// entriesAfter is every entry a binding may match past position after, in
// position order: outbox rows and event rows.
// Caller holds the lock.
func (s *CoordinationStore) entriesAfter(after int64) []domain.BoundEntry {
	var out []domain.BoundEntry
	for _, e := range s.outbox {
		if e.Pos > after {
			out = append(out, domain.BoundEntry{Pos: e.Pos, Source: e.AgentID, Entry: domain.BoundOutbox, Type: e.Kind, Body: s.payloadOf(e), For: e.For, Trace: e.TraceContext, At: e.CreatedAt, Speaker: domain.CloneSpeaker(e.Speaker)})
		}
	}
	for _, ev := range s.events {
		if ev.Pos > after {
			out = append(out, domain.BoundEntry{Pos: ev.Pos, Source: ev.AgentID, Entry: domain.BoundEvent, Type: ev.Kind, Body: ev.Payload, For: domain.ForNone, At: ev.At})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out
}

// sessionOf is the session an entry belongs to; caller holds the lock.
func (s *CoordinationStore) sessionOf(pos int64, source string) string {
	if a, ok := s.agents[source]; ok {
		return a.SessionID
	}
	for _, ev := range s.events {
		if ev.Pos == pos {
			return ev.SessionID
		}
	}
	return ""
}

// rootOf is the root of a's tree; caller holds the lock.
func (s *CoordinationStore) rootOf(a *domain.Agent) *domain.Agent {
	if a == nil {
		return nil
	}
	segs := strings.Split(strings.Trim(a.Path, "/"), "/")
	if r, ok := s.agents[segs[0]]; ok {
		return r
	}
	return a
}

// deliver is the binder: every entry written past after is matched against
// its session's actor-target bindings and delivered as one inbox message
// per (binding, entry), in entry order; caller holds the lock.
func (s *CoordinationStore) deliver(after int64, node string) { s.deliverTo(after, node, nil) }

// deliverTo is deliver, for one binding when only is set.
func (s *CoordinationStore) deliverTo(after int64, node string, only *domain.Binding) {
	entries := s.entriesAfter(after)
	if len(entries) == 0 {
		return
	}
	var binds []*domain.Binding
	if only != nil {
		binds = []*domain.Binding{only}
	} else {
		for _, b := range s.bindings {
			if !b.IsStream() {
				binds = append(binds, b)
			}
		}
		sort.Slice(binds, func(i, j int) bool { return binds[i].ID < binds[j].ID })
	}
	woken := map[string]bool{}
	for _, e := range entries {
		session := s.sessionOf(e.Pos, e.Source)
		src := s.agents[e.Source]
		root := s.rootOf(src)
		for _, b := range binds {
			if b.Session != session || e.Pos <= b.Position {
				continue
			}
			target, ok := s.agents[b.Target.Actor]
			if !ok || target.Status == domain.AgentClosed {
				continue
			}
			depth, ok := domain.MatchBinding(*b, e, src, root)
			if !ok {
				continue
			}
			m := domain.DeliveryMessage(*b, e, src, depth)
			if !s.deliveries[m.ID] {
				s.deliveries[m.ID] = true
				s.insertMessage(m, e.At)
				woken[target.ID] = true
			}
			b.Position = e.Pos
		}
	}
	for _, id := range s.sortedIDs(woken) {
		a := s.agents[id]
		s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: node})
	}
}

func (s *CoordinationStore) sortedIDs(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// streamBindingOf is the stream binding that delivers outbox row e, or nil;
// caller holds the lock.
func (s *CoordinationStore) streamBindingOf(e *domain.OutboxEvent) *domain.Binding {
	src := s.agents[e.AgentID]
	if src == nil {
		return nil
	}
	entry := domain.BoundEntry{Pos: e.Pos, Source: e.AgentID, Entry: domain.BoundOutbox, Type: e.Kind, Body: s.payloadOf(e)}
	var found *domain.Binding
	for _, b := range s.bindings {
		if !b.IsStream() || b.Session != src.SessionID {
			continue
		}
		if _, ok := domain.MatchBinding(*b, entry, src, s.rootOf(src)); ok && (found == nil || b.ID < found.ID) {
			found = b
		}
	}
	return found
}

// StreamBacklog implements domain.CoordinationStore: every row a stream
// binding carries, in position order, each one's Prev the binding's
// previous row (delivered or not), then the query's narrowing.
func (s *CoordinationStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("StreamBacklog"); err != nil {
		return nil, err
	}
	rows := slices.Clone(s.outbox)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Pos < rows[j].Pos })
	last := map[string]int64{} // a stream binding's previous row
	var out []domain.StreamEntry
	for _, e := range rows {
		if e.For == domain.ForNone || (e.Uncarried && !q.Delivered) {
			continue // the sweeper's read never reads an uncarried row
		}
		if src := s.agents[e.AgentID]; src == nil || (q.Session != "" && src.SessionID != q.Session) {
			continue
		}
		b := s.streamBindingOf(e)
		if b == nil {
			continue
		}
		if q.Skips(b.ID) {
			continue
		}
		prev := last[b.ID]
		last[b.ID] = e.Pos
		switch {
		case q.Stream != "" && b.Target.Stream != q.Stream, e.Pos <= q.After,
			e.PumpedAt != nil && !q.Delivered, !q.OlderThan.IsZero() && !e.CreatedAt.Before(q.OlderThan):
			continue
		}
		out = append(out, domain.StreamEntry{Binding: b.ID, SessionID: b.Session, Stream: b.Target.Stream, Pos: e.Pos, Kind: e.Kind,
			Payload: s.payloadOf(e), For: e.For, TraceContext: e.TraceContext, CreatedAt: e.CreatedAt, Prev: prev})
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

// MarkDelivered implements domain.CoordinationStore.
func (s *CoordinationStore) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("MarkDelivered"); err != nil {
		return err
	}
	b, ok := s.bindings[bindingID]
	if !ok {
		return domain.NotFound("binding", bindingID)
	}
	for _, e := range s.outbox {
		if e.Pos == pos && e.PumpedAt == nil {
			t := now
			e.PumpedAt = &t
		}
	}
	if pos > b.Position {
		b.Position = pos
	}
	return nil
}

// OutsideSince implements domain.CoordinationStore.
func (s *CoordinationStore) OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("OutsideSince"); err != nil {
		return nil, err
	}
	if _, ok := s.sessions[sessionID]; !ok {
		return nil, domain.NotFound("session", sessionID)
	}
	return s.outsideSince(sessionID, afterPos, limit), nil
}

// outsideSince is OutsideSince's read. Caller holds the lock.
func (s *CoordinationStore) outsideSince(sessionID string, afterPos int64, limit int) []domain.OutsideEntry {
	var out []domain.OutsideEntry
	for _, e := range s.outbox {
		if e.Pos <= afterPos || e.For == domain.ForNone {
			continue
		}
		b := s.streamBindingOf(e)
		if b == nil || b.Session != sessionID {
			continue
		}
		out = append(out, domain.OutsideEntry{Pos: e.Pos, Entry: domain.OutsideEmitted, Agent: e.AgentID, Kind: e.Kind,
			Payload: s.payloadOf(e), For: e.For, At: e.CreatedAt})
	}
	for _, m := range s.messages {
		if m.SessionID != sessionID || m.Seq <= afterPos || m.FromAgent != "" || m.Via != nil || !domain.OutsidePostKind(m.Kind) {
			continue
		}
		out = append(out, domain.OutsideEntry{Pos: m.Seq, Entry: domain.OutsidePosted, Agent: m.ToAgent, Kind: string(m.Kind),
			Payload: append(json.RawMessage(nil), m.Payload...), At: m.CreatedAt, Speaker: domain.CloneSpeaker(m.Speaker), MessageID: m.ID})
	}
	for _, ev := range s.events {
		if ev.SessionID != sessionID || ev.Pos <= afterPos || ev.AgentID != "" || !domain.IsSessionFact(ev.Kind) {
			continue
		}
		out = append(out, domain.OutsideEntry{Pos: ev.Pos, Entry: domain.OutsideFact, Kind: ev.Kind,
			Payload: append(json.RawMessage(nil), ev.Payload...), At: ev.At})
	}
	// by position alone: every kind's position is the one nextPos's, so none ties
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *CoordinationStore) GetSession(ctx context.Context, id string) (domain.Session, error) {
	if err := s.live(ctx); err != nil {
		return domain.Session{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	ses, ok := s.sessions[id]
	if !ok {
		return domain.Session{}, domain.NotFound("session", id)
	}
	return cloneSession(*ses), nil
}

func (s *CoordinationStore) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	if err := f.Check(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	var out []domain.Session
	for _, ses := range s.sessions {
		if !f.MatchesAfter(*ses) {
			continue
		}
		agents := func() []domain.Agent { return s.listAgents(ses.ID) }
		if !f.MatchesSession(*ses, agents) {
			continue
		}
		if len(f.States) > 0 && !f.MatchesStates(*ses, s.listAgents(ses.ID)) {
			continue
		}
		out = append(out, cloneSession(*ses))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// TallySessions implements domain.Sessions: the rule of domain.TallyOf over
// the sessions held (FailNext("TallySessions") honoured).
func (s *CoordinationStore) TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error) {
	if err := s.live(ctx); err != nil {
		return domain.SessionTally{}, err
	}
	if err := q.Check(f); err != nil {
		return domain.SessionTally{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("TallySessions"); err != nil {
		return domain.SessionTally{}, err
	}
	all := make([]domain.Session, 0, len(s.sessions))
	for _, ses := range s.sessions {
		all = append(all, *ses)
	}
	return domain.TallyOf(all, func(ses domain.Session) []domain.Agent { return s.listAgents(ses.ID) }, f, q)
}

// ListPartitions implements domain.CoordinationStore.
func (s *CoordinationStore) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	by := map[string]*domain.PartitionSummary{}
	of := map[string]string{}              // session id -> partition
	newest := map[string]*domain.Session{} // partition -> its newest running session, not a fork
	for _, ses := range s.sessions {
		if ses.App != app || ses.Partition == "" {
			continue
		}
		p := by[ses.Partition]
		if p == nil {
			p = &domain.PartitionSummary{Partition: ses.Partition}
			by[ses.Partition] = p
		}
		p.Sessions++
		if ses.Status == domain.SessionRunning {
			p.Running++
			if n := newest[ses.Partition]; ses.ForkedFrom == nil && ses.Kind != domain.SessionReplay && (n == nil || ses.CreatedAt.After(n.CreatedAt) || ses.CreatedAt.Equal(n.CreatedAt) && ses.ID > n.ID) {
				newest[ses.Partition] = ses
			}
		}
		if ses.CreatedAt.After(p.LastActivity) {
			p.LastActivity = ses.CreatedAt
		}
		of[ses.ID] = ses.Partition
	}
	for _, a := range s.agents {
		part, ok := of[a.SessionID]
		if !ok || a.LastTurnAt == nil {
			continue
		}
		if p := by[part]; a.LastTurnAt.After(p.LastActivity) {
			p.LastActivity = *a.LastTurnAt
		}
	}
	out := make([]domain.PartitionSummary, 0, len(by))
	for _, p := range by {
		if n := newest[p.Partition]; n != nil {
			p.RunningSession = n.ID
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Partition < out[j].Partition })
	return out, nil
}

// ForkSession implements domain.CoordinationStore: the origin read whole,
// domain.PlanFork's rows written, all under the one lock.
func (s *CoordinationStore) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	if err := s.live(ctx); err != nil {
		return domain.Session{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	if held := s.forkInFlight; held != nil {
		s.forkInFlight = nil
		held.cmd, held.now = cmd, now
		return domain.Session{}, domain.Unavailable("store unavailable: ForkSession in flight (injected)", nil)
	}
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	if err := domain.PlacedWith(cmd.NewID, cmd.From, "new_id"); err != nil {
		return domain.Session{}, err
	}
	origin, ok := s.sessions[cmd.From]
	if !ok {
		return domain.Session{}, domain.NotFound("session", cmd.From)
	}
	if origin.Status == domain.SessionArchived {
		return domain.Session{}, domain.ErrSessionArchived(cmd.From)
	}
	if _, ok := s.sessions[cmd.NewID]; ok {
		return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("session %q already exists", cmd.NewID))
	}
	src := domain.ForkSource{Session: cloneSession(*origin)}
	inSession := map[string]bool{}
	for _, a := range s.sortedAgents() {
		if a.SessionID == cmd.From {
			src.Agents = append(src.Agents, cloneAgent(*a))
			inSession[a.ID] = true
		}
	}
	for _, m := range s.messages {
		if m.SessionID == cmd.From {
			mc := *m
			mc.Via = domain.CloneDelivery(m.Via)
			mc.Speaker = domain.CloneSpeaker(m.Speaker)
			src.Messages = append(src.Messages, mc)
		}
	}
	// the plan reads the steps and the outbox as a read of the origin
	// returns them; the fork's rows hold the origin's stored bytes, by
	// origin position (stored), and read them with the plan's Rekey
	stored := map[int64]json.RawMessage{}
	for _, steps := range s.steps {
		for _, st := range steps {
			if inSession[st.AgentID] {
				src.Steps = append(src.Steps, s.readSteps([]domain.TurnStep{st})[0])
				stored[st.Pos] = st.Entries
			}
		}
	}
	for _, e := range s.outbox {
		if inSession[e.AgentID] {
			ec := *e
			ec.Payload = s.payloadOf(e)
			src.Outbox = append(src.Outbox, ec)
			stored[e.Pos] = e.Payload
		}
	}
	src.Rekey = s.rekeys[cmd.From]
	for _, ev := range s.events {
		if ev.SessionID == cmd.From {
			src.Events = append(src.Events, domain.ForkEventRow{Pos: ev.Pos, AgentID: ev.AgentID, Epoch: ev.Epoch, Kind: ev.Kind, Payload: ev.Payload, At: ev.At})
		}
	}
	for _, b := range s.bindings {
		if b.Session == cmd.From {
			src.Bindings = append(src.Bindings, domain.CloneBinding(*b))
		}
	}
	for agentID, rows := range s.index {
		if inSession[agentID] {
			src.Index = append(src.Index, rows...)
		}
	}
	src.WriteEnds = slices.Clone(s.writeEnds[cmd.From])
	// plan against a scratch counter: nothing is allocated unless it applies
	next := s.pos
	plan, err := domain.PlanFork(src, cmd, now, func() int64 { next++; return next })
	if err != nil {
		return domain.Session{}, err
	}
	for _, a := range plan.Agents {
		if _, ok := s.agents[a.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
		}
	}
	for _, b := range plan.Bindings {
		if _, ok := s.bindings[b.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("binding %q already exists", b.ID))
		}
	}

	s.pos = next
	ses := cloneSession(plan.Session)
	s.sessions[ses.ID] = &ses
	for _, a := range plan.Agents {
		ac := cloneAgent(a)
		s.putAgent(&ac)
	}
	for _, m := range plan.Messages {
		mc := m
		mc.Payload = append(json.RawMessage(nil), m.Payload...)
		mc.Via = domain.CloneDelivery(m.Via)
		mc.Speaker = domain.CloneSpeaker(m.Speaker)
		if mc.Via != nil {
			s.deliveries[mc.ID] = true
		}
		s.addMessage(&mc)
	}
	for _, st := range plan.Steps {
		key := stepKey(st.AgentID, st.Epoch)
		sc := cloneSteps([]domain.TurnStep{st})[0]
		sc.Entries = stored[plan.OriginPos[st.Pos]] // shared, not copied
		s.addStep(key, sc)
	}
	s.markOpenTurns(plan.Agents)
	for _, e := range plan.Outbox {
		ec := e
		ec.Payload = stored[plan.OriginPos[e.Pos]]
		s.addOutbox(&ec)
	}
	if plan.Rekey.IDs != nil {
		s.rekeys[ses.ID] = plan.Rekey
	}
	for _, ev := range plan.Events {
		s.addEvent(ledgerEvent{Pos: ev.Pos, SessionID: ses.ID, AgentID: ev.AgentID, Epoch: ev.Epoch, Kind: ev.Kind, Payload: ev.Payload, At: ev.At})
	}
	for _, b := range plan.Bindings {
		bc := domain.CloneBinding(b)
		s.bindings[bc.ID] = &bc
	}
	for p, o := range plan.OriginPos {
		s.originPos[p] = o
	}
	for _, r := range plan.Index { // in index order per agent
		s.index[r.AgentID] = append(s.index[r.AgentID], r)
	}
	oe := plan.OriginEvent
	s.addEvent(ledgerEvent{Pos: oe.Pos, SessionID: cmd.From, Kind: oe.Kind, Payload: oe.Payload, At: oe.At})
	// the fork's writes are its origin's up to At, the last its own; the
	// origin's write is its fork event
	s.writeEnds[ses.ID] = slices.Clone(plan.WriteEnds)
	s.writeEnds[cmd.From] = append(s.writeEnds[cmd.From], oe.Pos)
	s.owe(ses, domain.ModuleSessionForked, domain.ForkRenames(cmd, plan.Agents))
	if ses.Status == domain.SessionClosed {
		// born closed (domain.ForkBornClosed): the close's calls, after the fork's
		s.owe(ses, domain.ModuleSessionClosed, nil)
	}
	for _, a := range plan.Agents {
		if a.Status != domain.AgentClosed {
			s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: ses.ID})
		}
	}
	if err := s.afterFault("ForkSession"); err != nil {
		return domain.Session{}, err // applied, its reply lost
	}
	return cloneSession(ses), nil
}

// ImportSession implements domain.CoordinationStore: domain.PlanImport's
// rows written, the plan's bytes stored as the session's own blobs, all
// under the one lock.
func (s *CoordinationStore) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	if err := s.live(ctx); err != nil {
		return domain.Session{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	if _, ok := s.sessions[cmd.NewID]; ok {
		return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("session %q already exists", cmd.NewID))
	}
	// plan against a scratch counter: nothing is allocated unless it applies
	next := s.pos
	plan, err := domain.PlanImport(cmd, now, func() int64 { next++; return next })
	if err != nil {
		return domain.Session{}, err
	}
	for _, a := range plan.Agents {
		if _, ok := s.agents[a.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
		}
	}
	for _, b := range plan.Bindings {
		if _, ok := s.bindings[b.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, fmt.Sprintf("binding %q already exists", b.ID))
		}
	}

	s.pos = next
	ses := cloneSession(plan.Session)
	s.sessions[ses.ID] = &ses
	for _, a := range plan.Agents {
		ac := cloneAgent(a)
		s.putAgent(&ac)
	}
	for _, m := range plan.Messages {
		mc := m
		mc.Payload = append(json.RawMessage(nil), m.Payload...)
		mc.Via = domain.CloneDelivery(m.Via)
		mc.Speaker = domain.CloneSpeaker(m.Speaker)
		if mc.Via != nil {
			s.deliveries[mc.ID] = true
		}
		s.addMessage(&mc)
	}
	for _, st := range plan.Steps {
		key := stepKey(st.AgentID, st.Epoch)
		sc := cloneSteps([]domain.TurnStep{st})[0]
		sc.Entries = s.blob(st.Entries) // the session's own bytes
		s.addStep(key, sc)
	}
	s.markOpenTurns(plan.Agents)
	for _, e := range plan.Outbox {
		ec := e
		ec.Payload = s.blob(e.Payload)
		s.addOutbox(&ec)
	}
	for _, ev := range plan.Events {
		s.addEvent(ledgerEvent{Pos: ev.Pos, SessionID: ses.ID, AgentID: ev.AgentID, Epoch: ev.Epoch, Kind: ev.Kind, Payload: ev.Payload, At: ev.At})
	}
	for _, b := range plan.Bindings {
		bc := domain.CloneBinding(b)
		s.bindings[bc.ID] = &bc
	}
	for _, r := range plan.Index { // in index order per agent
		s.index[r.AgentID] = append(s.index[r.AgentID], r)
	}
	s.writeEnds[ses.ID] = slices.Clone(plan.WriteEnds)
	s.oweCalls(domain.ImportCallsOf(ses, cmd, domain.ImportRenames(cmd, plan.Agents)))
	if ses.Status == domain.SessionClosed {
		// born closed (domain.ForkBornClosed): the close's calls, after the import's
		s.owe(ses, domain.ModuleSessionClosed, nil)
	}
	for _, a := range plan.Agents {
		if a.Status != domain.AgentClosed {
			s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: ses.ID})
		}
	}
	return cloneSession(ses), nil
}

// AdvanceClock implements domain.Sessions: the session's messages due
// later than now moved earlier by by, its offset grown, a clock_advanced
// fact, a work notice for each actor whose message became due
// (FailNext("AdvanceClock") honoured).
func (s *CoordinationStore) AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	if err := domain.ValidClockAdvance(by); err != nil {
		return domain.ClockAdvance{}, err
	}
	if err := s.live(ctx); err != nil {
		return domain.ClockAdvance{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("AdvanceClock"); err != nil {
		return domain.ClockAdvance{}, err
	}
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.ClockAdvance{}, domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.ClockAdvance{}, domain.ErrSessionArchived(sessionID)
	}
	n := 0
	for _, m := range s.messages {
		if m.SessionID != sessionID || m.ProcessedAt != nil || !m.DeliverAt.After(now) {
			continue
		}
		m.DeliverAt = m.DeliverAt.Add(-by)
		if !m.DeliverAt.After(now) {
			n++
			s.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID})
		}
	}
	ses.ClockOffset += by
	start := s.pos
	s.appendEvent(sessionID, domain.ClockAdvancedEvent(by, ses.ClockOffset, n), now)
	s.deliver(start, "")
	return domain.ClockAdvance{Offset: ses.ClockOffset, Due: n}, nil
}

// MarkPartitionErasing implements domain.Sessions: the partition's mark
// set (the later until of the two when one stands) or, at a zero until,
// cleared (FailNext("MarkPartitionErasing") honoured).
func (s *CoordinationStore) MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error {
	if err := domain.ValidPartitionMark(app, partition); err != nil {
		return err
	}
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("MarkPartitionErasing"); err != nil {
		return err
	}
	key := [2]string{app, partition}
	if until.IsZero() {
		delete(s.erasing, key)
		return nil
	}
	until = until.Truncate(time.Microsecond)
	if have, ok := s.erasing[key]; !ok || until.After(have) {
		s.erasing[key] = until
	}
	return nil
}

// AppendEvents implements domain.CoordinationStore: events outside a step,
// at the next positions, all or nothing.
func (s *CoordinationStore) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if ses, ok := s.sessions[sessionID]; !ok {
		return domain.NotFound("session", sessionID)
	} else if ses.Status == domain.SessionArchived {
		return domain.ErrSessionArchived(sessionID)
	}
	for _, ev := range events {
		if ev.AgentID == "" {
			continue
		}
		if a, ok := s.agents[ev.AgentID]; !ok || a.SessionID != sessionID {
			return domain.NotFound("agent", ev.AgentID)
		}
	}
	start := s.pos
	for _, ev := range events {
		s.addEvent(ledgerEvent{Pos: s.nextPos(sessionID), SessionID: sessionID, AgentID: ev.AgentID, Kind: ev.Kind,
			Payload: append(json.RawMessage(nil), ev.Payload...), At: now})
	}
	s.deliver(start, "")
	return nil
}

func (s *CoordinationStore) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if _, ok := s.sessions[sessionID]; !ok {
		return nil, domain.NotFound("session", sessionID)
	}
	return s.listAgents(sessionID), nil
}

// listAgents is a session's agents in creation order. Caller holds the lock.
func (s *CoordinationStore) listAgents(sessionID string) []domain.Agent {
	var out []domain.Agent
	for _, a := range s.agents {
		if a.SessionID == sessionID {
			out = append(out, cloneAgent(*a))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *CoordinationStore) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	if err := s.live(ctx); err != nil {
		return domain.Agent{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, ok := s.agents[id]
	if !ok {
		return domain.Agent{}, domain.NotFound("agent", id)
	}
	return cloneAgent(*a), nil
}

// ---- messages -------------------------------------------------------------

func (s *CoordinationStore) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if err := domain.CheckMessageID(m); err != nil {
		return 0, false, err
	}
	if err := s.live(ctx); err != nil {
		return 0, false, err
	}
	s.mu.Lock()
	defer s.unlock()
	to, ok := s.agents[m.ToAgent]
	if !ok {
		if ses := s.sessions[m.SessionID]; ses != nil && ses.Status == domain.SessionArchived {
			return 0, false, domain.ErrSessionArchived(ses.ID)
		}
		return 0, false, domain.NotFound("agent", m.ToAgent)
	}
	// idempotent on the message's id within its session: a post made
	// again under the same id answers the stored one
	for i := len(s.messages) - 1; i >= 0; i-- {
		if cur := s.messages[i]; cur.ID == m.ID && cur.SessionID == m.SessionID {
			return cur.Seq, false, nil
		}
	}
	// the insert's precondition (Message.IfLedgerHead, docs/held-calls.md
	// H5), after the id probe so a repeat is answered as it was. The head
	// moves only in a commit (CommitStep, `own`), and a commit takes this
	// same lock (s.mu: taken at line 1397 here, in CommitStep at 1751), so the head read
	// here is the one the insert is made on.
	if m.IfLedgerHead != nil && to.LedgerHead != *m.IfLedgerHead {
		return 0, false, domain.ErrActorMoved(to.ID)
	}
	m.IfLedgerHead = nil                 // never stored
	if to.Status == domain.AgentClosed { // never claimed again: stored, it would never be consumed
		return 0, false, domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", to.ID)).WithRetryable(false)
	}
	if to.Status == domain.AgentClosing { // its close would consume it unread (defect pass P6)
		return 0, false, domain.ErrAgentClosing(to.ID)
	}
	if err := s.addressable(m.FromAgent, to); err != nil {
		return 0, false, err
	}
	pending := 0
	for _, cur := range s.messages {
		if cur.ToAgent == to.ID && cur.ProcessedAt == nil {
			pending++
		}
	}
	if pending >= domain.MaxInbox {
		return 0, false, domain.ErrInboxFull(to.ID)
	}
	seq := s.insertMessage(m, now)
	if s.messages[len(s.messages)-1].Due(now) {
		s.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID})
	}
	return seq, true, nil
}

// MessageByID implements domain.Inbox: the session's message stored under
// the id, a consumed one too (FailNext("MessageByID") honoured).
func (s *CoordinationStore) MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error) {
	if err := s.live(ctx); err != nil {
		return domain.Message{}, false, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("MessageByID"); err != nil {
		return domain.Message{}, false, err
	}
	if id == "" {
		return domain.Message{}, false, nil
	}
	// the one stored first under the id, the lowest seq (domain.Inbox)
	var first *domain.Message
	for _, m := range s.messages {
		if m.ID == id && m.SessionID == sessionID && (first == nil || m.Seq < first.Seq) {
			first = m
		}
	}
	if first == nil {
		return domain.Message{}, false, nil
	}
	mc := *first
	mc.Payload = append(json.RawMessage(nil), first.Payload...)
	mc.Via = domain.CloneDelivery(first.Via)
	mc.Speaker = domain.CloneSpeaker(first.Speaker)
	return mc, true, nil
}

func (s *CoordinationStore) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if _, ok := s.agents[agentID]; !ok {
		return nil, domain.NotFound("agent", agentID)
	}
	return s.due(agentID, now), nil
}

// ---- claims ---------------------------------------------------------------

func (s *CoordinationStore) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (c domain.Claim, ok bool, err error) {
	if err := s.live(ctx); err != nil {
		return domain.Claim{}, false, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ClaimAgent"); err != nil {
		return domain.Claim{}, false, err
	}
	defer func() {
		if err == nil {
			if err = s.afterFault("ClaimAgent"); err != nil {
				c, ok = domain.Claim{}, false
			}
		}
	}()
	a, ok := s.agents[agentID]
	if !ok {
		return domain.Claim{}, false, domain.NotFound("agent", agentID)
	}
	if domain.ParkHolds(*a, s.due(a.ID, now)) {
		return domain.Claim{}, false, nil // a parked agent is claimed only to close or to come back
	}
	c, ok = s.claim(a, node, ttl, now)
	return c, ok, nil
}

func (s *CoordinationStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) (out []domain.Claim, err error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ClaimDue"); err != nil {
		return nil, err
	}
	defer func() {
		if err == nil {
			if err = s.afterFault("ClaimDue"); err != nil {
				out = nil
			}
		}
	}()
	cands, byID := s.dueCandidates(now)
	for _, c := range cands {
		if limit > 0 && len(out) >= limit {
			break
		}
		if cl, ok := s.claim(byID[c.AgentID], node, ttl, now); ok {
			out = append(out, cl)
		}
	}
	return out, nil
}

// dueCandidates is what ClaimDue claims at now, in domain.ClaimDueOrder, and
// each candidate's agent. Caller holds the lock.
func (s *CoordinationStore) dueCandidates(now time.Time) ([]domain.DueCandidate, map[string]*domain.Agent) {
	// Candidates in domain.ClaimDueOrder: an unfinished turn first (an
	// agent whose lease expired mid-turn, its newest committed step not
	// final: due work even with an empty inbox), then by the oldest due
	// message, then by id. A parked agent is claimed only to close or to
	// come back (domain.ParkHolds), never because its turn is unfinished: a
	// cap's stop leaves it so, and its unpark resumes the turn.
	// The candidates are the agents with a due message (one pass over the
	// messages) and the agents with an open turn: never every agent
	// (docs/tasks.md K-30).
	ids := map[string]bool{}
	for _, m := range s.messages {
		if m.Due(now) {
			ids[m.ToAgent] = true
		}
	}
	for id := range s.openTurns {
		ids[id] = true
	}
	var cands []domain.DueCandidate
	byID := map[string]*domain.Agent{}
	for id := range ids {
		a, ok := s.agents[id]
		if !ok || !a.Claimable() || a.LeaseLive(now) {
			continue
		}
		due := s.due(a.ID, now)
		if domain.ParkHolds(*a, due) {
			continue
		}
		c := domain.DueCandidate{AgentID: a.ID, Unfinished: s.openTurns[a.ID]}
		if len(due) > 0 {
			c.Oldest = due[0].Seq
		} else if !c.Unfinished {
			continue
		}
		cands = append(cands, c)
		byID[a.ID] = a
	}
	domain.ClaimDueOrder(cands)
	return cands, byID
}

// claim is the shared claim logic; caller holds the lock.
func (s *CoordinationStore) claim(a *domain.Agent, node string, ttl time.Duration, now time.Time) (domain.Claim, bool) {
	if !a.Claimable() {
		return domain.Claim{}, false
	}
	if a.LeaseLive(now) && a.LeaseHolder != node {
		return domain.Claim{}, false
	}
	stolenFrom := ""
	if a.LeaseHolder != "" && a.LeaseHolder != node {
		stolenFrom = a.LeaseHolder
	}
	resume := s.openTurn(a)
	if len(resume) > 0 && domain.OpenTurnWaits(*a, nil, resume[len(resume)-1].CommittedAt, now) &&
		domain.OpenTurnWaits(*a, s.due(a.ID, now), resume[len(resume)-1].CommittedAt, now) {
		return domain.Claim{}, false // an open turn waits its backoff (domain.OpenTurnBackoff)
	}
	if len(resume) > 0 && a.Status != domain.AgentParked {
		// the previous holders never finished: a crash, counted toward
		// lifetime.maxRetries. A parked agent's unfinished turn is a cap's
		// stop, the kernel's hold, not a crash.
		a.FailedTurns++
	}
	a.Epoch++
	a.LeaseHolder = node
	exp := domain.LeaseEnd(now, ttl)
	a.LeaseExpiresAt = &exp
	if stolenFrom != "" {
		s.notifyEvict(domain.EvictNotice{AgentID: a.ID, NewEpoch: a.Epoch})
	}
	return domain.Claim{Agent: cloneAgent(*a), Due: s.due(a.ID, now), Resume: resume}, true
}

// openTurn is a's unfinished turn: every step committed since its newest
// final step, across however many epochs the turn took, oldest first; nil
// when its newest step is final (or it has none). Caller holds the lock.
func (s *CoordinationStore) openTurn(a *domain.Agent) []domain.TurnStep {
	var turn []domain.TurnStep
	for e := a.Epoch; e >= 1; e-- {
		st := s.steps[stepKey(a.ID, e)]
		for i := len(st) - 1; i >= 0; i-- {
			if st[i].Final {
				return s.readSteps(reversed(turn))
			}
			turn = append(turn, st[i])
		}
	}
	return s.readSteps(reversed(turn))
}

// reversed is st cloned, in reverse order.
func reversed(st []domain.TurnStep) []domain.TurnStep {
	if len(st) == 0 {
		return nil
	}
	out := cloneSteps(st)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (s *CoordinationStore) RenewLeases(ctx context.Context, node string, agentIDs []string, ttl time.Duration, now time.Time) (kept []string, err error) {
	s.blockFault(ctx, "RenewLeases")
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("RenewLeases"); err != nil {
		return nil, err
	}
	defer func() {
		if err == nil {
			if err = s.afterFault("RenewLeases"); err != nil {
				kept = nil
			}
		}
	}()
	var renewed []string
	for _, id := range agentIDs {
		a, ok := s.agents[id]
		if !ok || a.LeaseHolder != node || !a.Claimable() {
			continue
		}
		exp := domain.LeaseEnd(now, ttl)
		a.LeaseExpiresAt = &exp
		renewed = append(renewed, id)
	}
	return renewed, nil
}

func (s *CoordinationStore) ReleaseLease(ctx context.Context, agentID string, epoch int64) (err error) {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ReleaseLease"); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			err = s.afterFault("ReleaseLease")
		}
	}()
	a, ok := s.agents[agentID]
	if !ok {
		return domain.NotFound("agent", agentID)
	}
	if a.Epoch != epoch {
		return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d is stale; current is %d", epoch, a.Epoch))
	}
	a.LeaseHolder = ""
	a.LeaseExpiresAt = nil
	return nil
}

// SetCaps implements domain.CoordinationStore: the caps of one agent of the
// session, or the session's own (agentID ""). FailNext("SetCaps") fails one
// call, changing nothing.
func (s *CoordinationStore) SetCaps(ctx context.Context, sessionID, agentID string, caps []domain.Cap) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	if err := domain.ValidateCaps(caps, agentID == "", "caps"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("SetCaps"); err != nil {
		return err
	}
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return domain.ErrSessionArchived(sessionID)
	}
	if agentID == "" {
		ses.Caps = domain.CloneCaps(caps)
		return nil
	}
	a, ok := s.agents[agentID]
	if !ok || a.SessionID != sessionID {
		return domain.NotFound("agent", agentID)
	}
	a.Caps = domain.CloneCaps(caps)
	return nil
}

// ---- commit ---------------------------------------------------------------

func (s *CoordinationStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) (err error) {
	if err := domain.CommitPlaced(c); err != nil {
		return err
	}
	if err := domain.CheckCommitShape(c); err != nil {
		return err
	}
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.commitFault(c); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			err = s.afterFault("CommitStep") // applied, its reply lost
		}
	}()
	a, ok := s.agents[c.AgentID]
	if !ok {
		return domain.NotFound("agent", c.AgentID)
	}
	if a.Status == domain.AgentClosed {
		return domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", a.ID)).WithRetryable(false)
	}
	if a.Epoch != c.Epoch {
		return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d is stale; current is %d", c.Epoch, a.Epoch))
	}
	// no claim behind the commit: epoch 0, or a released claim (the lease
	// holder is empty); a lapsed lease that names its holder is the runtime's
	if a.LeaseHolder == "" {
		return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d has no claim behind it", c.Epoch))
	}
	key := stepKey(a.ID, c.Epoch)
	prev := s.steps[key]
	if len(prev) > 0 && prev[len(prev)-1].Final {
		return domain.Conflict(domain.CodeTurnFinal, "turn already committed its final step").WithRetryable(false)
	}
	if want := len(prev) + 1; c.Step != want {
		return domain.Conflict(domain.CodeStepOrder, fmt.Sprintf("expected step %d, got %d", want, c.Step)).WithRetryable(false)
	}
	// a stop's cut: nothing more of the epoch on the actor it parked
	if err := domain.CheckNotCut(*a, c.Step); err != nil {
		return err
	}
	// A park, a start or an unpark that lands on an agent a terminate
	// already moved to closing leaves it closing: the terminate wins and
	// its close turn still runs.
	if domain.TerminateOvertakes(a.Status, c.Out.Status) {
		c.Out.Status = ""
	}
	if c.Out.Status != "" && c.Out.Status != a.Status && !validTransition(a.Status, c.Out.Status) {
		return domain.Conflict(domain.CodeInvalidTransition, fmt.Sprintf("%s -> %s", a.Status, c.Out.Status)).WithRetryable(false)
	}
	// an end's targets (domain.EndSessionSend) are the session's rows as
	// they are under this lock, not as the ending turn read them
	expanded, err := domain.ExpandEndSession(*a, c.Epoch, c.Step, c.Out.Send, func() ([]domain.Agent, error) { return s.listAgents(a.SessionID), nil })
	if err != nil {
		return err
	}
	c.Out.Send = expanded
	sends := c.Sends()
	spawns := domain.SentSpawns(sends)
	if len(spawns) > 0 && domain.DepthOf(a.Path)+1 > domain.MaxTreeDepth {
		return domain.ErrTreeTooDeep(a.Path)
	}
	for _, sp := range spawns {
		if _, exists := s.agents[string(sp.To)]; exists {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", sp.To))
		}
	}
	// A spawn's bindings target the child and name agents that exist once
	// the spawns are inserted: any agent of the session or any spawn of
	// this commit, in either order.
	spawnIDs := make(map[string]bool, len(spawns))
	for _, sp := range spawns {
		spawnIDs[string(sp.To)] = true
	}
	var binds []domain.Binding
	for _, sp := range spawns {
		binds = append(binds, domain.SpawnBinding(domain.Agent{ID: string(sp.To)}, *a, sp.Spawn))
		for _, b := range sp.Spawn.Bindings {
			b.Session, b.Target = a.SessionID, domain.BindingTarget{Actor: string(sp.To)}
			binds = append(binds, b)
		}
	}
	if err := s.checkBindings(a.SessionID, binds, func(id string) bool { return spawnIDs[id] }); err != nil {
		return err
	}
	for _, b := range c.Out.Subscribe {
		b.Session = a.SessionID
		if err := domain.CheckSubscribe(*a, b, domain.WithSpawned(*a, sends, func(id string) (*domain.Agent, error) {
			if x, ok := s.agents[id]; ok && x.SessionID == a.SessionID {
				cp := cloneAgent(*x)
				return &cp, nil
			}
			return nil, nil
		})); err != nil {
			return err
		}
	}
	if err := s.checkBindings(a.SessionID, append(append([]domain.Binding(nil), binds...), c.Out.Subscribe...), func(id string) bool { return spawnIDs[id] }); err != nil {
		return err
	}
	// The address rule (domain.CheckSends): every send to an address the
	// agent holds, every grant of one it holds.
	if err := domain.CheckSends(*a, sends, func(id string) (*domain.Agent, error) {
		if x, ok := s.agents[id]; ok {
			cp := cloneAgent(*x)
			return &cp, nil
		}
		return nil, nil
	}); err != nil {
		return err
	}
	// What it consumes: its own inbox's, due, not yet consumed.
	for _, seq := range c.Out.Consumed {
		switch m := s.messageBySeq(seq); {
		case m == nil || m.ToAgent != a.ID:
			return domain.NotConsumable(a.ID, seq, "it is not in its inbox")
		case m.ProcessedAt != nil:
			return domain.NotConsumable(a.ID, seq, "it is consumed already")
		case m.DeliverAt.After(now):
			return domain.NotConsumable(a.ID, seq, "it is not due until "+m.DeliverAt.Format(time.RFC3339Nano))
		}
	}
	// What it withdraws (domain.CheckWithdrawal): its own messages to
	// itself; one consumed or withdrawn already, or an id the session does
	// not know, is nothing to withdraw.
	var withdraw []*domain.Message
	for _, wid := range domain.WithdrawIDs(c.Out.Withdraw) {
		for _, m := range s.messages {
			if m.SessionID != a.SessionID || m.ID != wid {
				continue
			}
			ok, err := domain.CheckWithdrawal(a.ID, *m)
			if err != nil {
				return err
			}
			if ok && !slices.Contains(withdraw, m) {
				withdraw = append(withdraw, m)
			}
		}
	}

	// All checks passed: apply. Every row the agent owns takes the next
	// index of its own ledger with its position, in the order received
	// (what it consumed), recorded (the step), sent (what it sent, in the
	// order of its sends), so positions and indexes agree
	// (domain.ActorEntry). What the kernel then does on its own (a
	// terminate's cascade over the child's descendants) takes none.
	own := func(entry string, pos int64) {
		a.LedgerHead++
		s.index[a.ID] = append(s.index[a.ID], domain.ActorIndexRow{AgentID: a.ID, Index: a.LedgerHead, Pos: pos, Entry: entry, Epoch: c.Epoch, Step: c.Step})
	}
	start := s.pos
	for _, seq := range c.Out.Consumed {
		if m := s.messageBySeq(seq); m != nil && m.ToAgent == a.ID && m.ProcessedAt == nil {
			t := now
			m.ProcessedAt = &t
			m.ProcessedEpoch = c.Epoch
			m.ProcessedPos = s.nextPos(a.SessionID)
			s.noteProcessed(m)
			own("processed", m.ProcessedPos)
		}
	}
	stepPos := s.nextPos(a.SessionID)
	own(domain.EntryStep, stepPos)
	for _, m := range withdraw {
		if m.ProcessedAt != nil {
			continue // consumed by this same step
		}
		t := now
		m.ProcessedAt, m.ProcessedEpoch, m.Withdrawn = &t, c.Epoch, true
		m.ProcessedPos = s.nextPos(a.SessionID)
		s.noteProcessed(m)
		own(domain.EntryWithdrawn, m.ProcessedPos)
	}
	if len(c.Out.State) > 0 {
		a.State = append(json.RawMessage(nil), c.Out.State...)
	}
	if c.Out.Projection != nil {
		a.Projection = append(json.RawMessage(nil), c.Out.Projection...)
	}
	// The meter (docs/2026-10-04-design-kernel.md §7): what the step adds goes on the
	// step row, the agent's own sums, every ancestor's subtree sums (itself
	// included) and the session's; the caps of each scope are evaluated
	// against the sums before and after, and what they reach is written
	// after the step's own sends (domain.Crossings, domain.HoldSends).
	added := c.Out.Committed()
	ses := s.sessions[a.SessionID]
	var ancestors []*domain.Agent
	var ancRows []domain.Agent
	for _, id := range domain.AncestorIDs(*a) {
		if x, ok := s.agents[id]; ok {
			ancestors = append(ancestors, x)
			ancRows = append(ancRows, *x)
		}
	}
	reached, stops := domain.Crossings(domain.MeterScopes(*a, ancRows, *ses), added)
	status := c.Out.Status
	if status == "" {
		status = a.Status
	}
	capSends, held := domain.HoldSends(reached, stops, status, c.Step, s.tellTo(ses))
	sends = append(sends, capSends...)
	if held {
		c.Out.Status = domain.AgentParked
	}
	a.Meter, a.Subtree = a.Meter.Plus(added), a.Subtree.Plus(added)
	for _, x := range ancestors {
		x.Subtree = x.Subtree.Plus(added)
	}
	// the step's number among its session's: the counter before this
	// commit, plus one (a step's own meter never names steps,
	// domain.CheckCommitShape), under the session this commit holds
	sessionStep := ses.Meter.Get(domain.CounterSteps) + 1
	ses.Meter = ses.Meter.Plus(added)
	a.LastSessionStep = sessionStep
	s.addStep(key, domain.TurnStep{
		AgentID: a.ID, Epoch: c.Epoch, Step: c.Step, Pos: stepPos, SessionStep: sessionStep,
		Entries:   s.blob(c.Out.Recorded),
		Processed: append([]int64(nil), c.Out.Consumed...), Meter: added, Final: c.Out.Done, CommittedAt: now,
		Notes: notesOrNil(c.Out.Notes), Projection: append(json.RawMessage(nil), c.Out.Projection...),
	})
	// the step is the agent's newest (its epoch fenced above): its turn is
	// open until a final step
	if c.Out.Done {
		delete(s.openTurns, a.ID)
	} else {
		s.openTurns[a.ID] = true
	}
	for i, x := range sends {
		switch {
		case x.Spawn != nil:
			child := cloneAgent(x.Spawn.Agent)
			child.ID, child.SessionID, child.ParentID = string(x.To), a.SessionID, a.ID
			child.Granted = append([]domain.Address(nil), x.Grant...)
			if child.Status == "" {
				child.Status = domain.AgentInitializing
			}
			child.Path = a.Path + "/" + child.ID
			child.Meter, child.Subtree = nil, nil
			child.SpawnedSessionStep, child.LastSessionStep = sessionStep, 0
			child.InitialProjection = append(json.RawMessage(nil), child.Projection...)
			s.putAgent(&child)
			s.addEvent(ledgerEvent{Pos: s.nextPos(a.SessionID), SessionID: a.SessionID, AgentID: a.ID, Epoch: c.Epoch, Kind: domain.LedgerEventSpawn,
				Payload: spawnEventPayload(child), At: now})
			own(domain.EntryEvent, s.pos)
			own("message", s.insertMessage(domain.SendMessage(*a, c.Epoch, c.Step, i, x, now), now))
			s.notifyWork(domain.WorkNotice{AgentID: child.ID, SessionID: child.SessionID, NodeHint: c.Node})
		case x.To.IsActor():
			m := domain.SendMessage(*a, c.Epoch, c.Step, i, x, now)
			if to := s.agents[m.ToAgent]; to != nil && (to.Status == domain.AgentClosed || to.Status == domain.AgentClosing) {
				// never claimed again, or closing (its close would consume
				// it unread): not stored for it; the sender hears of it in
				// this write (domain.Bounces), a row of the kernel's
				if domain.BouncesTo(m, a) {
					s.insertMessage(domain.BounceOf(m, *to, domain.UndeliverableClosed, now), now)
					s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: c.Node})
				}
				continue
			}
			own("message", s.insertMessage(m, now))
			if m.Due(now) && !x.IsTerminate(a.ID) {
				s.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID, NodeHint: c.Node})
			}
		case x.To.IsOutside():
			ec := domain.OutboxEvent{AgentID: x.To.OutsideActor(a.ID), Epoch: c.Epoch, For: x.For, Kind: x.Type,
				Payload: s.blob(x.Body), TraceContext: x.Trace, CreatedAt: now, Pos: s.nextPos(a.SessionID), Speaker: domain.CloneSpeaker(x.Speaker)}
			if ec.AgentID != a.ID {
				ec.Epoch = s.agents[ec.AgentID].Epoch // a root's stream, at its epoch (the supervisor's reply, §7.8)
			}
			s.addOutbox(&ec)
			own("outbox", ec.Pos)
		default: // ToNoOne
			s.addEvent(ledgerEvent{Pos: s.nextPos(a.SessionID), SessionID: a.SessionID, AgentID: a.ID, Epoch: c.Epoch, Kind: x.Type,
				Payload: append(json.RawMessage(nil), x.Body...), At: now})
			own(domain.EntryEvent, s.pos)
		}
	}
	// Once every row of the step is written (every child it spawns among
	// them): the grants join their recipients' sets, in the order sent; a
	// terminate to a child is the child's terminate, and the kernel closes
	// it and its descendants (§7.6), on its own, after the step's rows.
	for _, x := range sends {
		if x.Spawn != nil || !x.To.IsActor() {
			continue
		}
		to := s.agents[string(x.To)]
		if to != nil && (to.Status == domain.AgentClosed || to.Status == domain.AgentClosing) {
			continue // not delivered: its grants with it
		}
		for _, g := range x.Grant {
			if to != nil && !slices.Contains(to.Granted, g) {
				to.Granted = append(to.Granted, g)
			}
		}
	}
	var closed []string // the actors this commit closes by a terminate (domain.NoteClosed)
	for _, x := range sends {
		if to := s.agents[string(x.To)]; x.Spawn == nil && x.To.IsActor() && to != nil && domain.Terminates(*a, *to, x) {
			closed = append(closed, s.terminateBy(to, now)...)
		} else if x.IsTerminate(a.ID) && to != nil && to.Status != domain.AgentClosed {
			s.notifyWork(domain.WorkNotice{AgentID: to.ID, SessionID: to.SessionID, NodeHint: c.Node})
		}
	}
	// A closing agent's spawns are born closing: the terminate closing it
	// reaches them too (a turn the terminate overtook may still spawn).
	if a.Status == domain.AgentClosing {
		for _, x := range spawns {
			if child := s.agents[string(x.To)]; child != nil && child.Status == domain.AgentInitializing {
				s.transitionWithReason(child, domain.AgentClosing, now, domain.EndReasonTerminated)
				closed = append(closed, child.ID)
			}
		}
	}
	if len(c.Out.Labels) > 0 {
		ses := s.sessions[a.SessionID]
		if ses.Labels == nil {
			ses.Labels = map[string]string{}
		}
		for k, v := range c.Out.Labels {
			ses.Labels[k] = v
		}
	}
	if c.Out.Done {
		a.TurnCount++
		a.FailedTurns = 0
		a.FinalEpoch = c.Epoch
		t := now
		a.LastTurnAt = &t
		if ses, ok := s.sessions[a.SessionID]; ok {
			a.StateRelease = ses.Release // the release that last wrote the state (model.md §6)
		}
	}
	if c.Out.Status != "" && c.Out.Status != a.Status {
		if c.Out.Status == domain.AgentClosing && domain.TerminatesItself(a.ID, sends) {
			// its own terminate, sent with this step, is the one its final
			// turn reads: the kernel adds none (domain.TerminatesItself)
			a.Status = domain.AgentClosing
			s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: a.LeaseHolder})
		} else {
			// a root's closing step is where it closes (Agent.ClosedPos)
			s.transitionAt(a, c.Out.Status, now, domain.EndReasonTerminated, stepPos)
		}
		if a.Status == domain.AgentClosing {
			// an actor's own close ends its live descendants in the same
			// commit, after its own transition, as a terminate does
			closed = append(closed, s.endSubtree(a, now)...)
		}
	}
	if len(closed) > 0 {
		// the step says what it closed, last among its notes
		rows := s.steps[key]
		rows[len(rows)-1].Notes = domain.WithClosed(rows[len(rows)-1].Notes, closed)
	}
	// bindings after every spawn row, so a sibling reference resolves; then
	// the binder over everything the commit wrote
	s.deliver(start, c.Node)
	for _, b := range binds {
		s.addBinding(b, c.Node)
	}
	for _, b := range c.Out.Subscribe {
		b.Session = a.SessionID
		s.addBinding(b, c.Node)
	}
	return nil
}

func validTransition(from, to domain.AgentStatus) bool { return domain.ValidAgentTransition(from, to) }

// transition applies a status change and its side effects; caller holds the lock.
// addressable applies the address rule (domain.Holds, §7.3b) to an
// agent's message; a client's (no sender) passes, grants having judged it.
func (s *CoordinationStore) addressable(from string, to *domain.Agent) error {
	if from == "" {
		return nil
	}
	sender, ok := s.agents[from]
	if !ok {
		return nil // not an agent of this store: the edge's business
	}
	if !domain.Holds(*sender, *to) {
		return domain.NotAddressable(from, domain.Address(to.ID))
	}
	return nil
}

// idleSince is the instant an agent's idle clock counts from.
func idleSince(a *domain.Agent) time.Time {
	if a.LastTurnAt != nil {
		return *a.LastTurnAt
	}
	return a.CreatedAt
}

func (s *CoordinationStore) transition(a *domain.Agent, to domain.AgentStatus, now time.Time) {
	s.transitionAt(a, to, now, domain.EndReasonTerminated, 0)
}

func (s *CoordinationStore) transitionWithReason(a *domain.Agent, to domain.AgentStatus, now time.Time, reason string) {
	s.transitionAt(a, to, now, reason, 0)
}

// transitionAt is transition with where a close is (Agent.ClosedPos): a
// child's close is its child_event row; a root's is at (the closing step's
// row) when there is one, else the next position, taken for itself.
func (s *CoordinationStore) transitionAt(a *domain.Agent, to domain.AgentStatus, now time.Time, reason string, at int64) {
	a.Status = to
	switch to {
	case domain.AgentClosing:
		payload, _ := json.Marshal(map[string]string{"reason": reason})
		seq := s.insertMessage(domain.Message{
			SessionID: a.SessionID, ToAgent: a.ID, FromAgent: a.ID, Kind: domain.KindTerminate, Payload: payload,
			DeliverAt: now, CreatedAt: now,
		}, now)
		// its id names the seq it took, as the databases name it
		s.messages[len(s.messages)-1].ID = fmt.Sprintf("terminate-%s-%d", a.ID, seq)
		s.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: a.LeaseHolder})
	case domain.AgentClosed:
		a.LeaseHolder = ""
		a.LeaseExpiresAt = nil
		t := now
		a.ClosedAt = &t
		var unread []domain.Message
		for _, m := range s.messages {
			if m.ToAgent == a.ID && m.ProcessedAt == nil {
				pt := now
				m.ProcessedAt = &pt
				m.ProcessedEpoch = a.Epoch
				unread = append(unread, *m)
			}
		}
		// the child publishes its close in the same write (§7.3a): its spawn
		// binding delivers it to the parent
		switch {
		case a.ParentID != "":
			a.ClosedPos = s.nextPos(a.SessionID)
			s.addEvent(ledgerEvent{Pos: a.ClosedPos, SessionID: a.SessionID, AgentID: a.ID, Epoch: a.Epoch, Kind: string(domain.KindChildEvent),
				Payload: domain.ChildEventPayload(*a, domain.ChildEvent{Event: domain.ChildEventClosed}), At: now})
		case at > 0:
			a.ClosedPos = at
		default:
			a.ClosedPos = s.nextPos(a.SessionID)
		}
		// what another actor sent it and it never read goes back to its
		// sender (domain.Bounces), after the close's own row, in the order
		// received
		for _, m := range unread {
			if sender := s.agents[m.FromAgent]; domain.BouncesTo(m, sender) {
				s.insertMessage(domain.BounceOf(m, *a, domain.UndeliverableClosed, now), now)
				s.notifyWork(domain.WorkNotice{AgentID: sender.ID, SessionID: sender.SessionID, NodeHint: sender.LeaseHolder})
			}
		}
		s.maybeCloseSession(a.SessionID, now)
	}
}

// tellTo is who a tell crossing is told: the session's entry root while it
// is live, else no one. Caller holds the lock.
func (s *CoordinationStore) tellTo(ses *domain.Session) string {
	if a, ok := s.agents[ses.EntryAgent]; ok && a.Status.Live() {
		return a.ID
	}
	return ""
}

func (s *CoordinationStore) maybeCloseSession(sessionID string, now time.Time) {
	ses, ok := s.sessions[sessionID]
	if !ok || ses.Status == domain.SessionClosed {
		return
	}
	for _, a := range s.agents {
		if a.SessionID == sessionID && a.Status != domain.AgentClosed {
			return
		}
	}
	ses.Status = domain.SessionClosed
	t := now
	ses.ClosedAt = &t
	s.recordOutcome(ses, now)
	ses.Outcome = s.outcomeOf(ses.ID)
	s.owe(*ses, domain.ModuleSessionClosed, nil)
	// a root that ended the session naming a successor: its open is owed
	// by the same write (domain.SuccessorCallOf)
	for _, e := range s.outbox {
		if a, ok := s.agents[e.AgentID]; ok && a.SessionID == ses.ID && e.Kind == domain.KindOutcome {
			if c, ok := domain.SuccessorCallOf(*ses, s.payloadOf(e)); ok {
				s.lastCall++
				c.ID = s.lastCall
				s.owed = append(s.owed, c)
				break
			}
		}
	}
}

// continuing is the sessions of the app's partition that owe their
// successor's open (domain.PartitionRefusal's continuing). Caller holds
// the lock.
func (s *CoordinationStore) continuing(app, partition string) []string {
	var out []string
	for _, c := range s.owed {
		if c.Call == domain.KernelSessionSuccessor && c.App == app && c.Partition == partition {
			out = append(out, c.Session)
		}
	}
	return out
}

// ackSuccessor removes the owed successor open of sessionID: its
// successor was created. Caller holds the lock.
func (s *CoordinationStore) ackSuccessor(sessionID string) {
	kept := s.owed[:0:0]
	for _, c := range s.owed {
		if c.Session != sessionID || c.Call != domain.KernelSessionSuccessor {
			kept = append(kept, c)
		}
	}
	s.owed = kept
}

// outcomeOf is the outcome of the session's last outcome event (the one a
// hook staged, or the close's own): what the close keeps on the session's
// row (Session.Outcome). nil when none was written. Caller holds the lock.
func (s *CoordinationStore) outcomeOf(sessionID string) *domain.Outcome {
	var out *domain.Outcome
	for _, e := range s.outbox {
		if a, ok := s.agents[e.AgentID]; ok && a.SessionID == sessionID && e.Kind == domain.KindOutcome {
			if o, ok := domain.OutcomeFromPayload(s.payloadOf(e)); ok {
				out = &o
			} else {
				out = nil
			}
		}
	}
	return out
}

// recordOutcome derives the session's outcome event at close when no hook
// staged one (§7.5a): the entry root's first terminate reason says why it
// ended (later ones repeat the cause: the commit that closes an agent adds
// its own terminate row); an entry root closed without one was killed.
func (s *CoordinationStore) recordOutcome(ses *domain.Session, now time.Time) {
	for _, e := range s.outbox {
		if a, ok := s.agents[e.AgentID]; ok && a.SessionID == ses.ID && e.Kind == domain.KindOutcome {
			return
		}
	}
	var entry *domain.Agent
	if ses.EntryAgent != "" {
		entry = s.agents[ses.EntryAgent]
	}
	if entry == nil {
		for _, a := range s.sortedAgents() {
			if a.SessionID == ses.ID && a.ParentID == "" {
				entry = a
				break
			}
		}
	}
	if entry == nil {
		return
	}
	reason := domain.EndReasonCrashed
	for _, m := range s.messages {
		if m.ToAgent == entry.ID && m.Kind == domain.KindTerminate {
			var p struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(m.Payload, &p)
			if p.Reason != "" {
				reason = p.Reason
			}
			break
		}
	}
	payload, _ := json.Marshal(domain.Outcome{Status: domain.OutcomeStatusFor(reason), EndReason: reason})
	s.addOutbox(&domain.OutboxEvent{AgentID: entry.ID, Epoch: entry.Epoch, Pos: s.nextPos(ses.ID),
		Kind: domain.KindOutcome, Payload: s.blob(payload), CreatedAt: now})
}

func (s *CoordinationStore) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if _, ok := s.agents[agentID]; !ok {
		return nil, domain.NotFound("agent", agentID)
	}
	return s.readSteps(s.steps[stepKey(agentID, epoch)]), nil
}

// ActorLedger implements domain.CoordinationStore: a slice of the agent's
// index, each row joined to the ledger row at its position.
func (s *CoordinationStore) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ActorLedger"); err != nil {
		return nil, err
	}
	a, ok := s.agents[agentID]
	if !ok || a.SessionID != sessionID {
		return nil, nil
	}
	rows := s.index[agentID] // rows[i].Index == i+1
	var out []domain.ActorEntry
	add := func(i int) bool {
		out = append(out, s.actorEntry(rows[i]))
		return limit <= 0 || len(out) < limit
	}
	if backward {
		i := len(rows) - 1
		if from > 0 && from <= int64(len(rows)) {
			i = int(from) - 1
		}
		for ; i >= 0 && add(i); i-- {
		}
		return out, nil
	}
	if from < 1 {
		from = 1
	}
	for i := int(from) - 1; i < len(rows) && add(i); i++ {
	}
	return out, nil
}

// actorEntry joins an index row to its ledger row; caller holds the lock.
func (s *CoordinationStore) actorEntry(r domain.ActorIndexRow) domain.ActorEntry {
	e := domain.ActorEntry{Index: r.Index, Kind: domain.ActorEntryKindOf(r.Entry), Entry: r.Entry, Epoch: r.Epoch, Step: r.Step, Pos: r.Pos}
	switch r.Entry {
	case "processed", domain.EntryWithdrawn, "message":
		for _, m := range s.messages {
			if (r.Entry == "message" && m.Seq == r.Pos) || (r.Entry != "message" && m.ProcessedPos == r.Pos && m.ToAgent == r.AgentID) {
				e.Type, e.Seq, e.From, e.To = string(m.Kind), m.Seq, m.FromAgent, m.ToAgent
				e.Body = append(json.RawMessage(nil), m.Payload...)
				e.At = m.CreatedAt
				if r.Entry != "message" && m.ProcessedAt != nil {
					e.At = *m.ProcessedAt
				}
				break
			}
		}
	case domain.EntryStep:
		for _, st := range s.steps[stepKey(r.AgentID, r.Epoch)] {
			if st.Step == r.Step {
				sc := s.readSteps([]domain.TurnStep{st})[0]
				sc.Projection = nil // the ledger shows a step without its projection (every store's ledger read does)
				e.Type, e.From, e.Body, e.At, e.Recorded = domain.EntryStep, st.AgentID, sc.Entries, st.CommittedAt, &sc
				break
			}
		}
	case "outbox":
		for _, o := range s.outbox {
			if o.Pos == r.Pos {
				e.Type, e.From, e.At = o.Kind, o.AgentID, o.CreatedAt
				e.Body = s.payloadOf(o)
				break
			}
		}
	case domain.EntryEvent:
		for _, ev := range s.events {
			if ev.Pos == r.Pos {
				e.Type, e.From, e.At = ev.Kind, ev.AgentID, ev.At
				e.Body = append(json.RawMessage(nil), ev.Payload...)
				break
			}
		}
	}
	return e
}

// ---- teardown -------------------------------------------------------------

func (s *CoordinationStore) TerminateSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	if err := s.live(ctx); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.unlock()
	root, ok := s.agents[rootID]
	if !ok {
		return 0, domain.NotFound("agent", rootID)
	}
	start := s.pos
	defer s.deliver(start, "")
	return s.terminateSubtree(root, now, domain.EndReasonTerminated), nil
}

// terminateSubtree closes root and its descendants top-down; reason goes on
// each terminate message.
func (s *CoordinationStore) terminateSubtree(root *domain.Agent, now time.Time, reason string) int {
	n := 0
	for _, a := range s.subtree(root) {
		if a.Status.Live() {
			s.transitionWithReason(a, domain.AgentClosing, now, reason)
			n++
		}
	}
	return n
}

func (s *CoordinationStore) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	if err := s.live(ctx); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.unlock()
	ses, ok := s.sessions[sessionID]
	if !ok {
		return 0, domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		return 0, domain.ErrSessionArchived(sessionID)
	}
	if ses.Status == domain.SessionRunning {
		ses.Status = domain.SessionClosing
	}
	start := s.pos
	defer s.deliver(start, "")
	n := 0
	for _, a := range s.sortedAgents() {
		if a.SessionID == sessionID && a.ParentID == "" {
			n += s.terminateSubtree(a, now, domain.EndReasonClosedByClient)
		}
	}
	s.maybeCloseSession(sessionID, now)
	return n, nil
}

// DeleteSession implements domain.Sessions: every row the session owns
// goes, under the one lock. It honours FailNext("DeleteSession").
func (s *CoordinationStore) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	if err := s.live(ctx); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("DeleteSession"); err != nil {
		return false, err
	}
	ses, ok := s.sessions[sessionID]
	if !ok {
		return false, nil
	}
	if ses.Status != domain.SessionClosed && ses.Status != domain.SessionArchived {
		return false, domain.SessionOpen(sessionID, ses.Status)
	}
	s.removeRows(sessionID)
	delete(s.sessions, sessionID)
	s.owe(*ses, domain.ModuleSessionDeleted, nil)
	s.oweCalls([]domain.LifecycleCall{domain.PurgedCallOf(*ses)})
	return true, nil
}

// ArchiveSession implements domain.Sessions: the rows go as DeleteSession
// removes them, under the one lock, and the row stays, archived. It
// honours FailNext("ArchiveSession").
func (s *CoordinationStore) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("ArchiveSession"); err != nil {
		return err
	}
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.NotFound("session", sessionID)
	}
	if ses.Status == domain.SessionArchived {
		if ses.Archive != nil && ses.Archive.Ref == rec.Ref {
			return nil
		}
		return domain.ErrSessionArchived(sessionID)
	}
	if ses.Status != domain.SessionClosed {
		return domain.SessionOpen(sessionID, ses.Status)
	}
	if head := s.head(sessionID); head != rec.Head {
		return domain.ArchiveStale(sessionID, rec.Head, head)
	}
	s.removeRows(sessionID)
	ses.Status = domain.SessionArchived
	r := rec
	r.At = r.At.UTC()
	r.Outcome = rec.Outcome.Clone()
	ses.Archive = &r
	s.owe(*ses, domain.ModuleSessionDeleted, nil)
	return nil
}

// removeRows removes every row session sessionID owns but its own row.
// Caller holds the lock.
func (s *CoordinationStore) removeRows(sessionID string) {
	agents := map[string]bool{}
	for id, a := range s.agents {
		if a.SessionID == sessionID {
			agents[id] = true
		}
	}
	// positions is every ledger position the session's rows hold: what a
	// fork recorded of their origin (originPos) is keyed by them.
	positions := map[int64]bool{}
	messages := s.messages[:0:0]
	for _, m := range s.messages {
		if m.SessionID != sessionID {
			messages = append(messages, m)
			continue
		}
		positions[m.Seq] = true
		if m.ProcessedPos > 0 {
			positions[m.ProcessedPos] = true
		}
		delete(s.deliveries, m.ID)
	}
	s.messages = messages
	// refs is every blob the departing rows hold: the ones no remaining
	// row holds go with them
	refs := map[string]bool{}
	outbox := s.outbox[:0:0]
	for _, e := range s.outbox {
		if agents[e.AgentID] {
			positions[e.Pos] = true
			refs[domain.BlobRef(e.Payload)] = true
			continue
		}
		outbox = append(outbox, e)
	}
	s.outbox = outbox
	events := s.events[:0:0]
	for _, e := range s.events {
		if e.SessionID == sessionID {
			positions[e.Pos] = true
			continue
		}
		events = append(events, e)
	}
	s.events = events
	for k, steps := range s.steps {
		if len(steps) > 0 && agents[steps[0].AgentID] {
			for _, st := range steps {
				positions[st.Pos] = true
				refs[domain.BlobRef(st.Entries)] = true
			}
			delete(s.steps, k)
		}
	}
	for id := range agents {
		delete(s.openTurns, id)
	}
	for id, b := range s.bindings {
		if b.Session == sessionID {
			delete(s.bindings, id)
		}
	}
	for id := range agents {
		delete(s.agents, id)
		delete(s.kids, id)
		delete(s.index, id)
	}
	for pos := range positions {
		delete(s.originPos, pos)
	}
	delete(s.writeEnds, sessionID)
	delete(s.rekeys, sessionID)
	delete(s.rowsOf, sessionID)
	delete(refs, "")
	if len(refs) > 0 {
		for _, e := range s.outbox {
			delete(refs, domain.BlobRef(e.Payload))
		}
		for _, steps := range s.steps {
			for _, st := range steps {
				delete(refs, domain.BlobRef(st.Entries))
			}
		}
		for ref := range refs {
			delete(s.blobs, ref)
		}
	}
}

// blob is raw stored once (domain.BlobRef): the bytes every row with this
// content holds; nil for none. Caller holds the lock.
func (s *CoordinationStore) blob(raw json.RawMessage) json.RawMessage {
	ref := domain.BlobRef(raw)
	if ref == "" {
		return nil
	}
	if b, ok := s.blobs[ref]; ok {
		return b
	}
	b := append(json.RawMessage(nil), raw...)
	s.blobs[ref] = b
	return b
}

// rekeyOf is the rekey-on-read of agentID's session (zero unless it is a
// fork). Caller holds the lock.
func (s *CoordinationStore) rekeyOf(agentID string) domain.ForkRekey {
	if a, ok := s.agents[agentID]; ok {
		return s.rekeys[a.SessionID]
	}
	return domain.ForkRekey{}
}

// readSteps is steps as a read returns them: cloned, a fork's copied
// entries re-keyed. Caller holds the lock.
func (s *CoordinationStore) readSteps(in []domain.TurnStep) []domain.TurnStep {
	out := cloneSteps(in)
	for i := range out {
		out[i].Entries = s.rekeyOf(out[i].AgentID).JSON(out[i].Pos, out[i].Entries)
	}
	return out
}

// payloadOf is outbox row e's payload as a read returns it: a copy, re-keyed
// when the row is a fork's copy. Caller holds the lock.
func (s *CoordinationStore) payloadOf(e *domain.OutboxEvent) json.RawMessage {
	return append(json.RawMessage(nil), s.rekeyOf(e.AgentID).JSON(e.Pos, e.Payload)...)
}

// BlobCount is how many distinct blobs the store holds (the databases'
// ledger_blob rows), for a test of the sharing and the garbage rule.
func (s *CoordinationStore) BlobCount() int {
	s.mu.Lock()
	defer s.unlock()
	return len(s.blobs)
}

func (s *CoordinationStore) KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	if err := s.live(ctx); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.unlock()
	root, ok := s.agents[rootID]
	if !ok {
		return 0, domain.NotFound("agent", rootID)
	}
	start := s.pos
	defer s.deliver(start, "")
	n := 0
	for _, a := range s.subtree(root) {
		if a.Status == domain.AgentClosed {
			continue
		}
		a.Epoch++
		s.transition(a, domain.AgentClosed, now)
		s.notifyEvict(domain.EvictNotice{AgentID: a.ID, NewEpoch: a.Epoch})
		n++
	}
	return n, nil
}

func (s *CoordinationStore) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	if err := s.live(ctx); err != nil {
		return domain.SweepResult{}, err
	}
	s.mu.Lock()
	defer s.unlock()
	res := domain.SweepResult{}
	start := s.pos
	defer s.deliver(start, "")
	for _, a := range s.sortedAgents() {
		if !a.Status.Live() {
			continue
		}
		switch {
		case !a.MaxLifetimeAt.After(now):
			res.Terminated += s.terminateSubtree(a, now, domain.EndReasonMaxLifetime)
		case a.Idle > 0 && !idleSince(a).Add(a.Idle.D()).After(now):
			res.Terminated += s.terminateSubtree(a, now, domain.EndReasonIdle)
		}
	}
	return res, nil
}

// ---- observation ----------------------------------------------------------

func (s *CoordinationStore) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	return s.ledgerSince(sessionID, afterPos, limit), nil
}

// sessionRows is one session's rows of the four ledger sources, each in
// position order: its messages by seq and, apart, those consumed by their
// processed position; its outbox rows and events by position; its steps by
// position, as references into steps (a step is read as it stands).
type sessionRows struct {
	messages  []*domain.Message
	processed []*domain.Message
	outbox    []*domain.OutboxEvent
	events    []ledgerEvent
	steps     []stepRef
}

// stepRef is a step in s.steps[key] at idx, at ledger position pos.
type stepRef struct {
	key string
	idx int
	pos int64
}

// sessionRowsOf is session's rows, made when it has none.
func (s *CoordinationStore) sessionRowsOf(session string) *sessionRows {
	r := s.rowsOf[session]
	if r == nil {
		r = &sessionRows{}
		s.rowsOf[session] = r
	}
	return r
}

// insertBy puts x into xs, ordered by key: at the end when it is the
// highest (the writers allocate positions in order), else where it belongs.
func insertBy[T any](xs []T, x T, key func(T) int64) []T {
	k := key(x)
	if n := len(xs); n == 0 || key(xs[n-1]) <= k {
		return append(xs, x)
	}
	i := sort.Search(len(xs), func(i int) bool { return key(xs[i]) > k })
	xs = append(xs, x)
	copy(xs[i+1:], xs[i:])
	xs[i] = x
	return xs
}

// afterPos is the index of the first of xs, ordered by key, past pos.
func afterPos[T any](xs []T, pos int64, key func(T) int64) int {
	return sort.Search(len(xs), func(i int) bool { return key(xs[i]) > pos })
}

func msgSeq(m *domain.Message) int64        { return m.Seq }
func msgProcessed(m *domain.Message) int64  { return m.ProcessedPos }
func outboxPos(e *domain.OutboxEvent) int64 { return e.Pos }
func eventPos(e ledgerEvent) int64          { return e.Pos }
func refPos(r stepRef) int64                { return r.pos }

// addMessage stores a message (one with a processed position joins the
// consumed ones). Caller holds the lock.
func (s *CoordinationStore) addMessage(m *domain.Message) {
	s.messages = append(s.messages, m)
	r := s.sessionRowsOf(m.SessionID)
	r.messages = insertBy(r.messages, m, msgSeq)
	if m.ProcessedPos > 0 && m.ProcessedAt != nil {
		r.processed = insertBy(r.processed, m, msgProcessed)
	}
}

// noteProcessed records that m was given its processed position.
func (s *CoordinationStore) noteProcessed(m *domain.Message) {
	r := s.sessionRowsOf(m.SessionID)
	r.processed = insertBy(r.processed, m, msgProcessed)
}

// addOutbox stores an outbox row, in its agent's session. Caller holds the lock.
func (s *CoordinationStore) addOutbox(e *domain.OutboxEvent) {
	s.outbox = append(s.outbox, e)
	if a, ok := s.agents[e.AgentID]; ok {
		r := s.sessionRowsOf(a.SessionID)
		r.outbox = insertBy(r.outbox, e, outboxPos)
	}
}

// addEvent stores a ledger event. Caller holds the lock.
func (s *CoordinationStore) addEvent(ev ledgerEvent) {
	s.events = append(s.events, ev)
	r := s.sessionRowsOf(ev.SessionID)
	r.events = insertBy(r.events, ev, eventPos)
}

// addStep stores a step under key, in its agent's session. Caller holds the lock.
func (s *CoordinationStore) addStep(key string, st domain.TurnStep) {
	s.steps[key] = append(s.steps[key], st)
	if a, ok := s.agents[st.AgentID]; ok {
		r := s.sessionRowsOf(a.SessionID)
		r.steps = insertBy(r.steps, stepRef{key: key, idx: len(s.steps[key]) - 1, pos: st.Pos}, refPos)
	}
}

// ledgerSince is LedgerSince's read. Caller holds the lock. It reads only
// the session's rows past the position, and of each source at most limit
// (a source cannot give the merged first limit more): s.ledgerRead counts
// what it visited.
func (s *CoordinationStore) ledgerSince(sessionID string, afterPos_ int64, limit int) []domain.LedgerEntry {
	r := s.rowsOf[sessionID]
	if r == nil {
		return nil
	}
	after := afterPos_
	// window is the part of n rows from start that one source reads
	window := func(start, n int) int {
		if limit > 0 && n-start > limit {
			n = start + limit
		}
		s.ledgerRead += n - start
		return n
	}
	var out []domain.LedgerEntry
	ms := r.messages
	i := afterPos(ms, after, msgSeq)
	for _, m := range ms[i:window(i, len(ms))] {
		out = append(out, domain.LedgerEntry{Pos: m.Seq, Entry: "message", Kind: string(m.Kind), FromAgent: m.FromAgent, ToAgent: m.ToAgent, Seq: m.Seq,
			Payload: append(json.RawMessage(nil), m.Payload...), At: m.CreatedAt, Epoch: m.ProcessedEpoch, TraceContext: m.TraceContext,
			Speaker: domain.CloneSpeaker(m.Speaker), DeliverAt: domain.DueLater(m.DeliverAt, m.CreatedAt)})
	}
	ps := r.processed
	i = afterPos(ps, after, msgProcessed)
	for _, m := range ps[i:window(i, len(ps))] {
		out = append(out, domain.LedgerEntry{Pos: m.ProcessedPos, Entry: domain.ProcessedEntry(*m), Kind: string(m.Kind), FromAgent: m.FromAgent, ToAgent: m.ToAgent, Seq: m.Seq,
			Payload: append(json.RawMessage(nil), m.Payload...), At: *m.ProcessedAt, Epoch: m.ProcessedEpoch, TraceContext: m.TraceContext})
	}
	os := r.outbox
	i = afterPos(os, after, outboxPos)
	for _, e := range os[i:window(i, len(os))] {
		out = append(out, domain.LedgerEntry{Pos: e.Pos, Entry: "outbox", Kind: e.Kind, FromAgent: e.AgentID,
			Payload: s.payloadOf(e), At: e.CreatedAt, Epoch: e.Epoch, TraceContext: e.TraceContext, Speaker: domain.CloneSpeaker(e.Speaker), For: e.For, Uncarried: e.Uncarried})
	}
	es := r.events
	i = afterPos(es, after, eventPos)
	for _, ev := range es[i:window(i, len(es))] {
		out = append(out, domain.LedgerEntry{Pos: ev.Pos, Entry: domain.EntryEvent, Kind: ev.Kind, FromAgent: ev.AgentID,
			Payload: append(json.RawMessage(nil), ev.Payload...), At: ev.At, Epoch: ev.Epoch})
	}
	ss := r.steps
	i = afterPos(ss, after, refPos)
	for _, ref := range ss[i:window(i, len(ss))] {
		st := s.steps[ref.key][ref.idx]
		sc := s.readSteps([]domain.TurnStep{st})[0]
		out = append(out, domain.LedgerEntry{Pos: st.Pos, Entry: domain.EntryStep, FromAgent: st.AgentID,
			At: st.CommittedAt, Epoch: st.Epoch, Step: &sc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].OriginPos, out[i].ForkPoint = s.originPos[out[i].Pos], s.forkPoint(sessionID, out[i].Pos)
	}
	return out
}

func (s *CoordinationStore) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	return s.ledgerEvents(sessionID, kinds, afterPos, limit), nil
}

// ledgerEvents is LedgerEvents's read. Caller holds the lock.
func (s *CoordinationStore) ledgerEvents(sessionID string, kinds []string, afterPos int64, limit int) []domain.LedgerEntry {
	var keep map[string]bool
	if len(kinds) > 0 {
		keep = make(map[string]bool, len(kinds))
		for _, k := range kinds {
			keep[k] = true
		}
	}
	var out []domain.LedgerEntry
	for _, ev := range s.events {
		if ev.SessionID != sessionID || ev.Pos <= afterPos {
			continue
		}
		if keep != nil && !keep[ev.Kind] {
			continue
		}
		out = append(out, domain.LedgerEntry{Pos: ev.Pos, Entry: domain.EntryEvent, Kind: ev.Kind, FromAgent: ev.AgentID,
			Payload: append(json.RawMessage(nil), ev.Payload...), At: ev.At, Epoch: ev.Epoch})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].OriginPos, out[i].ForkPoint = s.originPos[out[i].Pos], s.forkPoint(sessionID, out[i].Pos)
	}
	return out
}

// sessionSteps is the snapshot's read of a session's steps, by position:
// those committed after since (zero: any time), at most limit (0: every
// one). Caller holds the lock.
func (s *CoordinationStore) sessionSteps(sessionID string, since time.Time, limit int) []domain.TurnStep {
	var out []domain.TurnStep
	for _, steps := range s.steps {
		for _, st := range steps {
			if a, ok := s.agents[st.AgentID]; !ok || a.SessionID != sessionID {
				continue
			}
			if !since.IsZero() && !st.CommittedAt.After(since) {
				continue
			}
			out = append(out, s.readSteps([]domain.TurnStep{st})[0])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:] // the newest
	}
	return out
}

// SessionSnapshot implements domain.Ledger: every part under the one lock.
// It honours FailNext("SessionSnapshot"), and runs the hook
// BetweenSnapshotReads sets between its parts (the lock held: a write the
// hook starts lands after the read).
func (s *CoordinationStore) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	ids, err := q.Sessions()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("SessionSnapshot"); err != nil {
		return nil, err
	}
	var out []domain.SessionSnapshot
	for _, id := range ids {
		ses, ok := s.sessions[id]
		if !ok {
			continue
		}
		out = append(out, s.snapshotOf(cloneSession(*ses), q))
	}
	if len(out) == 0 {
		return nil, domain.NotFound("session", ids[0])
	}
	return out, nil
}

// snapshotOf is one session's snapshot on q; the caller holds the lock.
func (s *CoordinationStore) snapshotOf(ses domain.Session, q domain.SnapshotQuery) domain.SessionSnapshot {
	id := ses.ID
	out := domain.SessionSnapshot{Session: ses, Agents: s.listAgents(id), Head: s.head(id)}
	if q.Ledger {
		out.Entries = s.ledgerSince(id, q.AfterPos, q.Limit)
	}
	if s.betweenSnapshotReads != nil {
		s.betweenSnapshotReads()
	}
	switch {
	case q.Steps && q.Ledger:
		out.Steps = q.StepsOfRows(out.Entries)
	case q.Steps:
		out.Steps = s.sessionSteps(id, q.StepsCommittedSince, q.StepLimit)
	}
	if len(q.EventKinds) > 0 {
		out.Events = s.ledgerEvents(id, q.EventKinds, 0, 0)
	}
	if q.Wakes {
		for _, m := range s.messages {
			if m.SessionID == id && m.Kind == domain.KindWake && m.ProcessedAt == nil {
				mc := *m
				mc.Via = domain.CloneDelivery(m.Via)
				mc.Speaker = domain.CloneSpeaker(m.Speaker)
				out.Wakes = append(out.Wakes, mc)
			}
		}
	}
	if q.Outside {
		out.Outside = s.outsideSince(id, q.OutsideAfter, q.OutsideLimit)
	}
	if q.Bindings {
		out.Bindings = s.listBindings(id)
	}
	return out
}

// BetweenSnapshotReads sets f, run in SessionSnapshot between its read of
// the ledger and its reads of the rest, for a test that starts a write
// there (coordtest SessionSnapshotIsOneRead). The store's one lock is held
// while f runs, so the write waits for the read and f's done channel is not
// waited on.
func (s *CoordinationStore) BetweenSnapshotReads(f func() <-chan struct{}) {
	s.mu.Lock()
	defer s.unlock()
	s.betweenSnapshotReads = func() { _ = f() }
}

// head is a session's ledger head: the highest position a row of it holds.
// Caller holds the lock.
func (s *CoordinationStore) head(sessionID string) int64 {
	var head int64
	for _, m := range s.messages {
		if m.SessionID == sessionID {
			head = max(head, m.Seq, m.ProcessedPos)
		}
	}
	for _, e := range s.outbox {
		if a, ok := s.agents[e.AgentID]; ok && a.SessionID == sessionID {
			head = max(head, e.Pos)
		}
	}
	for _, ev := range s.events {
		if ev.SessionID == sessionID {
			head = max(head, ev.Pos)
		}
	}
	for _, steps := range s.steps {
		for _, st := range steps {
			if a, ok := s.agents[st.AgentID]; ok && a.SessionID == sessionID {
				head = max(head, st.Pos)
			}
		}
	}
	for _, a := range s.agents {
		if a.SessionID == sessionID {
			head = max(head, a.ClosedPos)
		}
	}
	return head
}

// ---- outbox ---------------------------------------------------------------

func (s *CoordinationStore) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	if s.down.Load() {
		return nil, domain.Unavailable("store unavailable (down)", nil)
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("WatchWork"); err != nil {
		return nil, err
	}
	mb := domain.NewNoticeMailbox()
	id := s.nextWatcher
	s.nextWatcher++
	s.workWatchers[id] = mb
	// The mailbox's pump is this watch's one goroutine: it ends with ctx or
	// with DropWatches (mb.Close), and takes the watch out of the map as it
	// goes. It never waits for the store's lock while the lock is held by
	// a call that waits for it (Close waits for nothing).
	go func() {
		mb.Pump(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.workWatchers[id] == mb {
			delete(s.workWatchers, id)
		}
	}()
	return mb.Chan(), nil
}

func (s *CoordinationStore) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	if s.down.Load() {
		return nil, domain.Unavailable("store unavailable (down)", nil)
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("WatchEvict"); err != nil {
		return nil, err
	}
	return openWatch(s, s.evictWatchers, ctx), nil
}

// openWatch registers a watcher in watchers until ctx is done; the caller
// holds the lock. The watcher's channel is closed by whoever removes it
// from watchers, under the lock: its context's end, or DropWatches.
func openWatch[T any](s *CoordinationStore, watchers map[int]chan T, ctx context.Context) <-chan T {
	ch := make(chan T, watchBuffer)
	id := s.nextWatcher
	s.nextWatcher++
	watchers[id] = ch
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		if ch, ok := watchers[id]; ok {
			delete(watchers, id)
			close(ch)
		}
	}()
	return ch
}

// DropWatches ends every watch open now as a lost listener does (the
// LISTEN connection dropped under a live node): each channel closes while
// its caller's context is still live, and hears nothing more. A watch
// opened afterwards works as usual. The notices raised while nobody
// listens are gone; only the poll (ClaimDue) and a resident's own read of
// its inbox find that work.
func (s *CoordinationStore) DropWatches() {
	s.mu.Lock()
	defer s.unlock()
	for id, mb := range s.workWatchers {
		delete(s.workWatchers, id)
		mb.Close()
	}
	for id, ch := range s.evictWatchers {
		delete(s.evictWatchers, id)
		close(ch)
	}
}

// SilenceWatches makes every watch open now deaf and leaves it open, as a
// half-open LISTEN connection does (K-64: the peer gone with no FIN or RST):
// its channel stays open while its caller's context is live and no notice
// reaches it. Only PingWatches, the store's own ping tick, ends such a
// watch (its channel closes, as DropWatches closes it), or its context. A
// watch opened afterwards is not silent. The notices raised meanwhile are
// gone for it, as with DropWatches.
func (s *CoordinationStore) SilenceWatches() {
	s.mu.Lock()
	defer s.unlock()
	for id := range s.workWatchers {
		s.silentWatches[id] = struct{}{}
	}
	for id := range s.evictWatchers {
		s.silentWatches[id] = struct{}{}
	}
}

// PingWatches is the store's ping tick (domain.ListenerPing's, as the
// Postgres store's watches have it): each silent watch fails its ping and
// ends as a lost listener does; a watch that hears is not touched.
func (s *CoordinationStore) PingWatches() {
	s.mu.Lock()
	defer s.unlock()
	for id := range s.silentWatches {
		delete(s.silentWatches, id)
		if mb, ok := s.workWatchers[id]; ok {
			delete(s.workWatchers, id)
			mb.Close()
		}
		if ch, ok := s.evictWatchers[id]; ok {
			delete(s.evictWatchers, id)
			close(ch)
		}
	}
}

// notifyWork fans out without blocking and never drops to a watcher: each
// watch's mailbox keeps the notices it has not handed over, merging those
// for one actor and hint (domain.NoticeMailbox). DropWorkNotices still loses
// them on purpose, as a lost NOTIFY would.
func (s *CoordinationStore) notifyWork(n domain.WorkNotice) {
	if s.dropNotices != 0 {
		if s.dropNotices > 0 {
			s.dropNotices--
		}
		return
	}
	for id, mb := range s.workWatchers {
		if _, silent := s.silentWatches[id]; !silent {
			mb.Put(n)
		}
	}
}

func (s *CoordinationStore) notifyEvict(n domain.EvictNotice) {
	for id, ch := range s.evictWatchers {
		if _, silent := s.silentWatches[id]; silent {
			continue
		}
		select {
		case ch <- n:
		default:
		}
	}
}

// ---- helpers --------------------------------------------------------------

func stepKey(agentID string, epoch int64) string { return fmt.Sprintf("%s/%d", agentID, epoch) }

// insertMessage assigns the next seq and stores a copy; caller holds the lock.
func (s *CoordinationStore) insertMessage(m domain.Message, now time.Time) int64 {
	mc := m
	mc.Payload = append(json.RawMessage(nil), m.Payload...)
	mc.Via = domain.CloneDelivery(m.Via)
	mc.Speaker = domain.CloneSpeaker(m.Speaker)
	if mc.DeliverAt.IsZero() {
		mc.DeliverAt = now
	}
	if mc.CreatedAt.IsZero() {
		mc.CreatedAt = now
	}
	mc.ProcessedAt = nil
	mc.ProcessedEpoch = 0
	mc.ProcessedPos = 0
	mc.Withdrawn = false
	mc.Seq = s.nextPos(mc.SessionID)
	s.addMessage(&mc)
	return mc.Seq
}

// ledgerEvent is a typed platform decision at its ledger position.
type ledgerEvent struct {
	Pos       int64
	SessionID string
	AgentID   string
	Epoch     int64
	Kind      string
	Payload   json.RawMessage
	At        time.Time
}

// spawnEventPayload is what a spawn ledger event says about the child.
func spawnEventPayload(child domain.Agent) json.RawMessage {
	caps := child.Caps
	if caps == nil {
		caps = []domain.Cap{}
	}
	raw, _ := json.Marshal(map[string]any{"child": child.ID, "definition": child.DefinitionURN, "caps": caps, "granted": orNoAddresses(child.Granted)})
	return raw
}

// nextPos allocates the next ledger position, for a row of session (or an
// actor's close in it); caller holds the lock. The write's highest position
// in each session is its end (endWrites).
func (s *CoordinationStore) nextPos(session string) int64 {
	s.pos++
	if s.writing == nil {
		s.writing = map[string]int64{}
	}
	s.writing[session] = s.pos
	return s.pos
}

// endWrites records the end of the write the lock held in every session it
// allocated a position for (domain.LedgerEntry.ForkPoint); caller holds the
// lock, at the end of the method (unlock).
func (s *CoordinationStore) endWrites() {
	for session, end := range s.writing {
		s.writeEnds[session] = append(s.writeEnds[session], end)
	}
	clear(s.writing)
}

// unlock ends the method's write (endWrites) and releases the lock: every
// method that takes the lock defers it, after anything else it defers
// (the binder), so the write's end is its last position.
func (s *CoordinationStore) unlock() {
	s.endWrites()
	s.mu.Unlock()
}

// forkPoint says pos ends a write of session; caller holds the lock.
func (s *CoordinationStore) forkPoint(session string, pos int64) bool {
	return domain.IsForkPoint(s.writeEnds[session], pos)
}

func (s *CoordinationStore) messageBySeq(seq int64) *domain.Message {
	for _, m := range s.messages {
		if m.Seq == seq {
			return m
		}
	}
	return nil
}

// markOpenTurns records which of a fork's or an import's agents has its
// newest copied step not final. Caller holds the lock.
func (s *CoordinationStore) markOpenTurns(agents []domain.Agent) {
	for _, x := range agents {
		if a, ok := s.agents[x.ID]; ok && s.unfinished(a) {
			s.openTurns[a.ID] = true
		}
	}
}

// unfinished reports whether the agent's newest committed step, whichever
// epoch committed it, is not final (a crashed turn, however many claims
// ago).
func (s *CoordinationStore) unfinished(a *domain.Agent) bool {
	for e := a.Epoch; e >= 1; e-- {
		if st := s.steps[stepKey(a.ID, e)]; len(st) > 0 {
			return !st[len(st)-1].Final
		}
	}
	return false
}

func (s *CoordinationStore) due(agentID string, now time.Time) []domain.Message {
	var out []domain.Message
	for _, m := range s.messages {
		if m.ToAgent == agentID && m.Due(now) {
			mc := *m
			mc.Via = domain.CloneDelivery(m.Via)
			mc.Speaker = domain.CloneSpeaker(m.Speaker)
			out = append(out, mc)
		}
	}
	return out
}

// terminateBy closes the actor a commit just sent a terminate (§7.6): that
// message is its terminate, so it gets none of its own; its live
// descendants close as TerminateSubtree closes them, by the kernel, with
// rows of the store's own. Caller holds the lock.
func (s *CoordinationStore) terminateBy(to *domain.Agent, now time.Time) (closed []string) {
	for _, x := range s.subtree(to) {
		switch {
		case !x.Status.Live():
		case x == to:
			x.Status = domain.AgentClosing
			s.notifyWork(domain.WorkNotice{AgentID: x.ID, SessionID: x.SessionID, NodeHint: x.LeaseHolder})
			closed = append(closed, x.ID)
		default:
			s.transitionWithReason(x, domain.AgentClosing, now, domain.EndReasonTerminated)
			closed = append(closed, x.ID)
		}
	}
	return closed
}

// endSubtree ends the live descendants of a, which this commit moved to
// closing (an actor's own close, docs/model.md §2.8): each moves to
// closing with the kernel's terminate, parents first, level by level,
// oldest first, as terminateBy closes the descendants of a child a commit
// terminated. An actor with no child writes nothing and reads no more
// than whether it has one. Caller holds the lock.
func (s *CoordinationStore) endSubtree(a *domain.Agent, now time.Time) (closed []string) {
	if len(s.kids[a.ID]) == 0 {
		return nil
	}
	for _, x := range s.subtree(a) {
		if x != a && x.Status.Live() {
			s.transitionWithReason(x, domain.AgentClosing, now, domain.EndReasonTerminated)
			closed = append(closed, x.ID)
		}
	}
	return closed
}

// orNoAddresses is the addresses, [] for none (a payload's list).
func orNoAddresses(as []domain.Address) []domain.Address {
	if as == nil {
		return []domain.Address{}
	}
	return as
}

// putAgent stores a, and links it to its parent. Caller holds the lock.
func (s *CoordinationStore) putAgent(a *domain.Agent) {
	s.agents[a.ID] = a
	if a.ParentID != "" {
		s.kids[a.ParentID] = append(s.kids[a.ParentID], a.ID)
	}
}

func (s *CoordinationStore) subtree(root *domain.Agent) []*domain.Agent {
	out := []*domain.Agent{root}
	for i := 0; i < len(out); i++ {
		for _, id := range s.kids[out[i].ID] {
			if a, ok := s.agents[id]; ok {
				out = append(out, a)
			}
		}
	}
	// parents before children, level by level, oldest first within a
	// level: every store walks a subtree in this order
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := domain.DepthOf(out[i].Path), domain.DepthOf(out[j].Path)
		if di != dj {
			return di < dj
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *CoordinationStore) sortedAgents() []*domain.Agent {
	out := make([]*domain.Agent, 0, len(s.agents))
	for _, a := range s.agents {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func cloneSession(s domain.Session) domain.Session {
	c := s
	// the placement is the id's (domain.PlacementOf), never what a write
	// says: the SQL stores derive the column the same way
	c.Placement = domain.PlacementOf(s.ID)
	c.Grants = append([]domain.Grant(nil), s.Grants...)
	if s.Labels != nil {
		c.Labels = make(map[string]string, len(s.Labels))
		for k, v := range s.Labels {
			c.Labels[k] = v
		}
	}
	c.Params = append(json.RawMessage(nil), s.Params...)
	c.Manifest = append(json.RawMessage(nil), s.Manifest...)
	c.Participants = domain.CloneParticipants(s.Participants)
	c.Meter, c.Caps = s.Meter.Clone(), domain.CloneCaps(s.Caps)
	if s.ForkedFrom != nil {
		o := *s.ForkedFrom
		c.ForkedFrom = &o
	}
	if s.ClosedAt != nil {
		t := *s.ClosedAt
		c.ClosedAt = &t
	}
	if s.Archive != nil {
		a := *s.Archive
		a.Outcome = s.Archive.Outcome.Clone()
		c.Archive = &a
	}
	c.Outcome = s.Outcome.Clone()
	return c
}

func cloneAgent(a domain.Agent) domain.Agent {
	c := a
	if a.Modules != nil {
		c.Modules = make(map[string]json.RawMessage, len(a.Modules))
		for k, v := range a.Modules {
			c.Modules[k] = append(json.RawMessage(nil), v...)
		}
	}
	c.State = append(json.RawMessage(nil), a.State...)
	c.Projection = append(json.RawMessage(nil), a.Projection...)
	c.InitialProjection = append(json.RawMessage(nil), a.InitialProjection...)
	c.Granted = append([]domain.Address(nil), a.Granted...)
	c.Meter, c.Subtree, c.Caps = a.Meter.Clone(), a.Subtree.Clone(), domain.CloneCaps(a.Caps)
	for _, p := range []**time.Time{&c.LeaseExpiresAt, &c.LastTurnAt, &c.ClosedAt} {
		if *p != nil {
			t := **p
			*p = &t
		}
	}
	return c
}

func cloneSteps(in []domain.TurnStep) []domain.TurnStep {
	out := make([]domain.TurnStep, len(in))
	for i, st := range in {
		out[i] = st
		out[i].Entries = append(json.RawMessage(nil), st.Entries...)
		out[i].Processed = append([]int64(nil), st.Processed...)
		out[i].Meter = st.Meter.Clone()
		out[i].Notes = notesOrNil(st.Notes)
		out[i].Projection = append(json.RawMessage(nil), st.Projection...)
	}
	return out
}

// notesOrNil deep-copies a step's notes, none reading back as nil (the
// databases' empty list).
func notesOrNil(ns []domain.Note) []domain.Note {
	if len(ns) == 0 {
		return nil
	}
	return domain.CloneNotes(ns)
}

// live refuses a call whose context is already done, before it touches
// anything: the Postgres store's call fails the same way (the connection
// is never acquired), so a caller that gave up learns nothing about fences
// or rows and nothing is applied (coordtest CancelledContextChangesNothing).
// It refuses every call of a store that is down (Unavailable) the same way.
func (s *CoordinationStore) live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("store unavailable: the caller's context is done", err)
	}
	if s.down.Load() {
		return domain.Unavailable("store unavailable (down)", nil)
	}
	return nil
}

// ---- the lifecycle calls owed to the resource modules -------------------------------------

// owe writes the calls a lifecycle change of ses owes (one per module its
// app uses, domain.LifecycleCallsOf), in the change's own "transaction":
// caller holds the lock. A deleted call first removes the session's other
// owed calls (it supersedes them).
func (s *CoordinationStore) owe(ses domain.Session, call string, actors map[string]string) {
	calls := domain.LifecycleCallsOf(ses, call, actors)
	if len(calls) == 0 {
		return
	}
	if call == domain.ModuleSessionDeleted {
		kept := s.owed[:0:0]
		for _, c := range s.owed {
			// the successor's open outlives the rows (its opener finds the
			// session archived, and links, or purged, and gives up)
			if c.Session != ses.ID || c.Call == domain.KernelSessionSuccessor || c.Call == domain.ModuleSessionPurged {
				kept = append(kept, c)
			}
		}
		s.owed = kept
	}
	s.oweCalls(calls)
}

// oweCalls appends calls to the owed ones, each with the next id. Caller
// holds the lock.
func (s *CoordinationStore) oweCalls(calls []domain.LifecycleCall) {
	for _, c := range calls {
		s.lastCall++
		c.ID = s.lastCall
		s.owed = append(s.owed, c)
	}
}

// OwedLifecycleCalls implements domain.Sessions. It honours
// FailNext("OwedLifecycleCalls").
func (s *CoordinationStore) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("OwedLifecycleCalls"); err != nil {
		return nil, err
	}
	out := []domain.LifecycleCall{}
	for _, c := range domain.OwedOrder(s.owed) {
		if sessionID != "" && c.Session != sessionID {
			continue
		}
		if limit > 0 && len(out) >= limit {
			break
		}
		if c.AttemptedAt != nil {
			at := *c.AttemptedAt
			c.AttemptedAt = &at
		}
		if c.Actors != nil {
			c.Actors = domain.CloneActorMap(c.Actors)
		}
		c.Successor = append(json.RawMessage(nil), c.Successor...)
		if len(c.Successor) == 0 {
			c.Successor = nil
		}
		c.Export = append(json.RawMessage(nil), c.Export...)
		if len(c.Export) == 0 {
			c.Export = nil
		}
		out = append(out, c)
	}
	return out, nil
}

// DeferLifecycleCall implements domain.Sessions: the row's last attempt
// is at; an id owed no more is a no-op. It honours
// FailNext("DeferLifecycleCall").
func (s *CoordinationStore) DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("DeferLifecycleCall"); err != nil {
		return err
	}
	for i := range s.owed {
		if s.owed[i].ID == id && s.owed[i].Session == sessionID {
			t := at
			s.owed[i].AttemptedAt = &t
			return nil
		}
	}
	return nil
}

// AckLifecycleCall implements domain.Sessions: the row goes; an id owed no
// more is a no-op. It honours FailNext("AckLifecycleCall").
func (s *CoordinationStore) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	if err := s.live(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.unlock()
	if err := s.callFault("AckLifecycleCall"); err != nil {
		return err
	}
	for i, c := range s.owed {
		if c.ID == id && c.Session == sessionID {
			s.owed = append(s.owed[:i:i], s.owed[i+1:]...)
			return nil
		}
	}
	return nil
}
