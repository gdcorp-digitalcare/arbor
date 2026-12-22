// Package routed is a domain.CoordinationStore over several handles (each
// a whole store: a memory store in the tests, a Postgres pool in a fleet),
// routing every call by the placement its arguments carry
// (docs/2026-11-07-design-placement.md §4): the honesty test of the kernel store's
// abstraction, and the first implementation of a router. A session id
// carries its placement (domain.PlacementOf); a message, a stream query,
// a snapshot, an instance and a fork carry their session; the per-handle
// loops (the sweep, the due-claim scan, the watches, the partition
// listing, the session listing, the owed-call listing of every session)
// are fanned out to every handle and merged. A placement the table does
// not name is the default handle's.
//
// Every id the kernel mints for a session carries the session's
// placement (domain.PlacedID): the session's own, its actors' and its
// bindings', so a call that names an actor or a binding routes by that
// id's prefix, and a lifecycle call is routed by the session it names.
// The router holds no state of its own.
//
// It imports domain only (internal/boundaries): it is a store.
package routed

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store is the router. Build it with New.
type Store struct {
	def     domain.CoordinationStore
	by      map[string]int // placement -> handle index
	handles []domain.CoordinationStore

	turn        atomic.Uint64 // where ClaimDue starts next
	backlogTurn atomic.Uint64 // where the all-sessions StreamBacklog starts next

	mu sync.Mutex

	// commitFaults are FailNextCommit's, armed on the handle the next
	// commit goes to
	commitFaults []error
}

// FailNextCommit arms the next CommitStep to fail with err, applying
// nothing: on the handle that commit routes to, through that store's own
// fault (a store without one: the router refuses the commit itself). The
// contract suite's fault scenarios reach a routed store through it.
func (r *Store) FailNextCommit(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commitFaults = append(r.commitFaults, err)
}

var _ domain.CoordinationStore = (*Store)(nil)

// New routes the placements of by to their stores and every other
// placement (the default "" among them) to def. A store named twice is one
// handle.
func New(def domain.CoordinationStore, by map[string]domain.CoordinationStore) *Store {
	r := &Store{def: def, by: map[string]int{}, handles: []domain.CoordinationStore{def}}
	placements := make([]string, 0, len(by))
	for p := range by {
		placements = append(placements, p)
	}
	sort.Strings(placements)
	for _, p := range placements {
		s := by[p]
		i := -1
		for j, h := range r.handles {
			if h == s {
				i = j
			}
		}
		if i < 0 {
			i = len(r.handles)
			r.handles = append(r.handles, s)
		}
		r.by[p] = i
	}
	return r
}

// Handles is the stores the router routes to, the default first.
func (r *Store) Handles() []domain.CoordinationStore {
	return append([]domain.CoordinationStore(nil), r.handles...)
}

// ---- routing ------------------------------------------------------------------

// placed is the handle an id's placement routes to: a session's, an
// actor's or a binding's (they carry their session's, domain.PlacedID).
func (r *Store) placed(id string) int {
	if i, ok := r.by[domain.PlacementOf(id)]; ok {
		return i
	}
	return 0
}

// on is the store an id's placement routes to.
func (r *Store) on(id string) domain.CoordinationStore { return r.handles[r.placed(id)] }

// ---- Sessions -----------------------------------------------------------------

func (r *Store) CreateSession(ctx context.Context, s domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	return r.on(s.ID).CreateSession(ctx, s, roots, boots, bindings)
}

func (r *Store) GetSession(ctx context.Context, id string) (domain.Session, error) {
	return r.on(id).GetSession(ctx, id)
}

// ForkSession runs on the origin's handle: the copy is one transaction
// beside the origin's rows, and the fork is placed with it
// (domain.PlacedWith, which the handle checks).
func (r *Store) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	return r.on(cmd.From).ForkSession(ctx, cmd, now)
}

// ImportSession runs where the new id is placed: an import reads nothing
// of its origin.
func (r *Store) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	return r.on(cmd.NewID).ImportSession(ctx, cmd, now)
}

// FindSessions is scattered and merged (§3.6): every handle's page, newest
// first (then by id, descending, as every store orders), cut to the limit.
func (r *Store) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	out := []domain.Session{}
	for _, h := range r.handles {
		got, err := h.FindSessions(ctx, f)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	sort.SliceStable(out, func(i, j int) bool {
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

// TallySessions is scattered and merged (§3.6): every handle's tally of the
// same filter, summed by key (domain.MergeTallies). The sessions of a
// placement are on one handle, so the handles' sets are disjoint: the counts
// and the placements add up, and the partitions are unioned.
func (r *Store) TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error) {
	if err := q.Check(f); err != nil {
		return domain.SessionTally{}, err
	}
	q = q.Normalize()
	parts := make([]domain.SessionTally, 0, len(r.handles))
	for _, h := range r.handles {
		got, err := h.TallySessions(ctx, f, q)
		if err != nil {
			return domain.SessionTally{}, err
		}
		parts = append(parts, got)
	}
	return domain.MergeTallies(parts, q), nil
}

// MarkPartitionErasing is sent to every handle (a loop, not a routed
// call): the router holds no placer, so a partition's placement is not
// derivable from its app and partition, and a partition's sessions are
// one handle's. Every handle holds the mark, and the one the partition's
// opens go to refuses them. The first handle's refusal stops it; a handle
// that failed leaves the others marked (a re-set is idempotent: the later
// until wins, a clear is a no-op where nothing is set).
func (r *Store) MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error {
	for _, h := range r.handles {
		if err := h.MarkPartitionErasing(ctx, app, partition, until); err != nil {
			return err
		}
	}
	return nil
}

// ListPartitions is scattered and merged per partition, by value. A
// partition's sessions share a placement, so a partition is one handle's;
// one met on two (a placement table that moved) is summed, its running
// session and its activity the latest's.
func (r *Store) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	by := map[string]*domain.PartitionSummary{}
	for _, h := range r.handles {
		got, err := h.ListPartitions(ctx, app)
		if err != nil {
			return nil, err
		}
		for _, p := range got {
			have := by[p.Partition]
			if have == nil {
				c := p
				by[p.Partition] = &c
				continue
			}
			have.Sessions += p.Sessions
			have.Running += p.Running
			have.Notes += p.Notes
			if p.LastActivity.After(have.LastActivity) {
				have.LastActivity = p.LastActivity
				if p.RunningSession != "" {
					have.RunningSession = p.RunningSession
				}
			} else if have.RunningSession == "" {
				have.RunningSession = p.RunningSession
			}
		}
	}
	out := make([]domain.PartitionSummary, 0, len(by))
	for _, p := range by {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Partition < out[j].Partition })
	return out, nil
}

func (r *Store) SetCaps(ctx context.Context, sessionID, agentID string, caps []domain.Cap) error {
	return r.on(sessionID).SetCaps(ctx, sessionID, agentID, caps)
}

func (r *Store) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	return r.on(sessionID).TerminateSession(ctx, sessionID, now)
}

func (r *Store) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	return r.on(sessionID).ArchiveSession(ctx, sessionID, rec)
}

func (r *Store) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	return r.on(sessionID).DeleteSession(ctx, sessionID)
}

// OwedLifecycleCalls is one session's handle's, or (sessionID "") every
// handle's merged: those never attempted first, then the attempted by
// their last attempt, then by id. Ids are each handle's own sequence (two
// handles may give one id; a call is named by its session and its id),
// so the order among handles' never-attempted calls is by id only.
func (r *Store) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	if sessionID != "" {
		return r.on(sessionID).OwedLifecycleCalls(ctx, sessionID, limit)
	}
	var out []domain.LifecycleCall
	for _, h := range r.handles {
		got, err := h.OwedLifecycleCalls(ctx, "", limit)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.AttemptedAt == nil) != (b.AttemptedAt == nil) {
			return a.AttemptedAt == nil
		}
		if a.AttemptedAt != nil && !a.AttemptedAt.Equal(*b.AttemptedAt) {
			return a.AttemptedAt.Before(*b.AttemptedAt)
		}
		return a.ID < b.ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *Store) DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error {
	return r.on(sessionID).DeferLifecycleCall(ctx, sessionID, id, at)
}

func (r *Store) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	return r.on(sessionID).AckLifecycleCall(ctx, sessionID, id)
}

func (r *Store) AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	return r.on(sessionID).AdvanceClock(ctx, sessionID, by, now)
}

// ---- Actors -------------------------------------------------------------------

func (r *Store) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	return r.on(sessionID).ListAgents(ctx, sessionID)
}

func (r *Store) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	return r.on(id).GetAgent(ctx, id)
}

func (r *Store) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	return r.on(inst.Agent.SessionID).EnsureRootInstance(ctx, inst, now)
}

func (r *Store) TerminateSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	return r.on(rootID).TerminateSubtree(ctx, rootID, now)
}

func (r *Store) KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	return r.on(rootID).KillSubtree(ctx, rootID, now)
}

// Sweep is every handle's, summed (§3.5: a sweep holds no cross-handle
// state). A handle that fails does not stop the others; the first
// failure is the call's.
func (r *Store) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	var sum domain.SweepResult
	var first error
	for _, h := range r.handles {
		got, err := h.Sweep(ctx, now)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		sum.Terminated += got.Terminated
	}
	return sum, first
}

// ---- Participants -------------------------------------------------------------

func (r *Store) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	return r.on(sessionID).JoinParticipant(ctx, sessionID, p, max)
}

func (r *Store) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	return r.on(sessionID).LeaveParticipant(ctx, sessionID, participantID, now)
}

func (r *Store) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	return r.on(sessionID).IdentifyParticipant(ctx, sessionID, participantID, subject, audience, scopes, now)
}

// ---- Inbox --------------------------------------------------------------------

func (r *Store) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	return r.on(m.SessionID).InsertMessage(ctx, m, now)
}

func (r *Store) MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error) {
	return r.on(sessionID).MessageByID(ctx, sessionID, id)
}

func (r *Store) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	return r.on(agentID).PeekDue(ctx, agentID, now)
}

// ---- Bindings -----------------------------------------------------------------

func (r *Store) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	return r.on(sessionID).ListBindings(ctx, sessionID)
}

// StreamBacklog is one session's handle's, or (Session "", the re-pump's)
// every handle's, as the router's other loops are: each handle is asked
// for up to the limit, and the limit is dealt out among them in turn,
// starting one further each call, so a handle whose backlog alone fills
// it leaves the others their share, and a share one leaves unused goes to
// the rest. Each handle's entries keep their order, one handle's after
// another's. A handle that fails leaves the others' entries standing; its
// error is the call's only when nothing came back.
func (r *Store) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	if q.Session != "" {
		return r.on(q.Session).StreamBacklog(ctx, q)
	}
	n := len(r.handles)
	start := int(r.backlogTurn.Add(1)-1) % n
	got := make([][]domain.StreamEntry, n)
	var first error
	total := 0
	for k := 0; k < n; k++ {
		i := (start + k) % n
		es, err := r.handles[i].StreamBacklog(ctx, q)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		got[k] = es
		total += len(es)
	}
	if total == 0 && first != nil {
		return nil, first
	}
	share := make([]int, n)
	if q.Limit <= 0 || total <= q.Limit {
		for k := range got {
			share[k] = len(got[k])
		}
	} else {
		for dealt := 0; dealt < q.Limit; {
			for k := 0; k < n && dealt < q.Limit; k++ {
				if share[k] < len(got[k]) {
					share[k]++
					dealt++
				}
			}
		}
	}
	out := make([]domain.StreamEntry, 0, total)
	for k := range got {
		out = append(out, got[k][:share[k]]...)
	}
	return out, nil
}

func (r *Store) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	return r.on(bindingID).MarkDelivered(ctx, bindingID, pos, now)
}

func (r *Store) OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	return r.on(sessionID).OutsideSince(ctx, sessionID, afterPos, limit)
}

// ---- Claims -------------------------------------------------------------------

func (r *Store) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	return r.on(agentID).ClaimAgent(ctx, agentID, node, ttl, now)
}

// ClaimDue asks the handles in turn, starting one further each call so no
// handle's work waits behind another's, each for what the limit leaves
// (0: no limit). A handle that fails leaves the others' claims standing;
// its error is the call's only when nothing was claimed. The store's order
// (unfinished turns first, then the oldest due message) holds within a
// handle, not across them.
func (r *Store) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	n := len(r.handles)
	start := int(r.turn.Add(1)-1) % n
	var out []domain.Claim
	var first error
	for k := 0; k < n; k++ {
		want := 0
		if limit > 0 {
			if want = limit - len(out); want <= 0 {
				break
			}
		}
		got, err := r.handles[(start+k)%n].ClaimDue(ctx, node, ttl, want, now)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		out = append(out, got...)
	}
	if len(out) == 0 && first != nil {
		return nil, first
	}
	return out, nil
}

// RenewLeases renews each agent on its handle; the renewed ids, in the
// order asked.
func (r *Store) RenewLeases(ctx context.Context, node string, agentIDs []string, ttl time.Duration, now time.Time) ([]string, error) {
	groups := map[int][]string{}
	for _, id := range agentIDs {
		i := r.placed(id)
		groups[i] = append(groups[i], id)
	}
	if len(groups) <= 1 {
		return r.on(firstOf(agentIDs)).RenewLeases(ctx, node, agentIDs, ttl, now)
	}
	renewed := map[string]bool{}
	for i := range r.handles {
		ids, ok := groups[i]
		if !ok {
			continue
		}
		got, err := r.handles[i].RenewLeases(ctx, node, ids, ttl, now)
		if err != nil {
			return nil, err
		}
		for _, id := range got {
			renewed[id] = true
		}
	}
	out := []string{}
	for _, id := range agentIDs {
		if renewed[id] {
			out = append(out, id)
			delete(renewed, id)
		}
	}
	return out, nil
}

func firstOf(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func (r *Store) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	return r.on(agentID).ReleaseLease(ctx, agentID, epoch)
}

// WatchWork is every handle's notices on one channel, closed once every
// handle's has closed (they close when ctx is done). A handle that refuses
// the watch refuses it whole: the watches already opened are ended.
func (r *Store) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	return watchAll(ctx, r, func(ctx context.Context, h domain.CoordinationStore) (<-chan domain.WorkNotice, error) {
		return h.WatchWork(ctx)
	})
}

// WatchEvict is WatchWork's merge for the evict notices.
func (r *Store) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	return watchAll(ctx, r, func(ctx context.Context, h domain.CoordinationStore) (<-chan domain.EvictNotice, error) {
		return h.WatchEvict(ctx)
	})
}

func watchAll[T any](ctx context.Context, r *Store, open func(context.Context, domain.CoordinationStore) (<-chan T, error)) (<-chan T, error) {
	wctx, cancel := context.WithCancel(ctx)
	chans := make([]<-chan T, 0, len(r.handles))
	for _, h := range r.handles {
		ch, err := open(wctx, h)
		if err != nil {
			cancel()
			return nil, err
		}
		chans = append(chans, ch)
	}
	out := make(chan T, 64)
	var wg sync.WaitGroup
	for _, ch := range chans {
		wg.Add(1)
		go func(ch <-chan T) {
			defer wg.Done()
			for v := range ch {
				select {
				case out <- v:
				case <-wctx.Done():
					// keep draining so the handle's sender is never stuck
				}
			}
		}(ch)
	}
	go func() {
		wg.Wait()
		cancel()
		close(out)
	}()
	return out, nil
}

// ---- Steps --------------------------------------------------------------------

// CommitStep goes to the committing agent's handle; what it spawns and the
// bindings it makes are placed with it (the handle checks).
func (r *Store) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	h := r.on(c.AgentID)
	r.mu.Lock()
	var armed error
	if len(r.commitFaults) > 0 {
		armed, r.commitFaults = r.commitFaults[0], r.commitFaults[1:]
	}
	r.mu.Unlock()
	if armed != nil {
		f, ok := h.(interface{ FailNextCommit(error) })
		if !ok {
			return armed
		}
		f.FailNextCommit(armed)
	}
	return h.CommitStep(ctx, c, now)
}

func (r *Store) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	return r.on(sessionID).AppendEvents(ctx, sessionID, events, now)
}

func (r *Store) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	return r.on(agentID).LoadSteps(ctx, agentID, epoch)
}

// ---- Ledger -------------------------------------------------------------------

func (r *Store) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	return r.on(sessionID).LedgerSince(ctx, sessionID, afterPos, limit)
}

func (r *Store) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	return r.on(sessionID).LedgerEvents(ctx, sessionID, kinds, afterPos, limit)
}

// SessionSnapshot splits the ids by placement, asks each handle for its own
// (one call a handle, in the handle's one snapshot) and merges the answers in
// the ids' order. A handle that holds none of its ids answers not_found.session,
// which is no snapshot of its own; the call is not_found.session only when no
// handle held one (domain.SnapshotQuery). Sessions of two handles are two
// snapshots: nothing orders a commit of one against the other.
func (r *Store) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	ids, err := q.Sessions()
	if err != nil {
		return nil, err
	}
	byHandle := make([][]string, len(r.handles))
	for _, id := range ids {
		i := r.placed(id)
		byHandle[i] = append(byHandle[i], id)
	}
	found := make(map[string]domain.SessionSnapshot, len(ids))
	for i, group := range byHandle {
		if len(group) == 0 {
			continue
		}
		hq := q
		hq.SessionIDs = group
		got, err := r.handles[i].SessionSnapshot(ctx, hq)
		if domain.HasCode(err, "not_found.session") {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, snap := range got {
			found[snap.Session.ID] = snap
		}
	}
	var out []domain.SessionSnapshot
	for _, id := range ids {
		if snap, ok := found[id]; ok {
			out = append(out, snap)
		}
	}
	if len(out) == 0 {
		return nil, domain.NotFound("session", ids[0])
	}
	return out, nil
}

func (r *Store) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	return r.on(sessionID).ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}
