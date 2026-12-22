package runtime

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// idleFlushEvery is how much clock time of idle poll ticks one coalesced
// poll event covers at most.
const idleFlushEvery = 10 * time.Second

// idleTally counts idle poll ticks (ticks that claimed nothing) between
// poll events, so an idle node writes one event every idleFlushEvery
// instead of one per tick.
type idleTally struct {
	mu    sync.Mutex
	ticks int
	since time.Time // the clock at the first uncounted tick
}

// runTally holds the run of like events not yet written: notices of one
// agent, outcome and state, or wake_residents of one cause and count. It
// is written (flushRun) when an event unlike it comes, when any other event
// of the node is emitted, once it spans idleFlushEvery of clock time, and at
// the node's stop (Run's node_stop is an emit). There is one run for the
// whole node, so notices that alternate between two agents end each
// other's run and nothing coalesces: coalescing spares the window a burst
// to one actor, and is no bound on the volume of events.
type runTally struct {
	mu     sync.Mutex
	kind   string
	key    string
	fields map[string]string
	count  int
	first  time.Time
	last   time.Time
}

// emit hands one event to Deps.Activity, after the run counted so far: the
// run's lock is held across both, so the events reach the activity in the
// order they happened and a run is never overtaken by what came after it.
// It never holds n.mu: the node's locks are not the activity's business.
// The invariant this rests on: an Activity's Emit must return at once (the
// root's only queues). emit holds the run's lock across it, so an Activity
// that wrote synchronously would stall every other emit of the node, the
// dispatcher's among them.
func (n *Node) emit(kind string, fields map[string]string) {
	if n.d.Activity == nil {
		return
	}
	t := &n.run
	t.mu.Lock()
	defer t.mu.Unlock()
	n.flushRunLocked()
	n.emitAt(n.d.Clock.Now(), kind, fields)
}

// Event is the root's: it hands the node the events the edge raises about
// the node's streams (the tails' tail_healed and tail_gap,
// httpapi.Deps.NodeEvent), and writes each as the node's own are written
// (emit): stamped by the node's clock, through the run's tally (the run of
// like events counted so far is written first), so the window keeps the
// order things happened in; nothing when node.events is off. It is not a
// general way for a package to write node events: a new kind belongs to
// the node that decides it, or comes through the root as these do. Fields
// name facets where one exists and never who a caller is. It returns at
// once.
func (n *Node) Event(kind string, fields map[string]string) { n.emit(kind, fields) }

// emitAt is the write itself, stamped at.
func (n *Node) emitAt(at time.Time, kind string, fields map[string]string) {
	if !n.eventsOn() {
		return
	}
	ctx := n.ctx()
	if ctx == nil {
		ctx = context.Background()
	}
	n.d.Activity.Emit(context.WithoutCancel(ctx), domain.NodeEvent{At: at, Node: n.cfg.NodeID, Kind: kind, Fields: fields})
}

// coalesce counts one event of kind into the run, which an event of another
// kind or key ends. The run is written with its count and the instants of
// its first and last (stamped at the last) once it spans idleFlushEvery, or
// by flushRunLocked.
func (n *Node) coalesce(kind, key string, fields map[string]string) {
	n.coalesceAt(n.d.Clock.Now(), kind, key, fields)
}

// coalesceAt is coalesce for an event that happened at now, which the
// node learns of later (a store's long wait, read at the reflect tick).
func (n *Node) coalesceAt(now time.Time, kind, key string, fields map[string]string) {
	if !n.eventsOn() {
		return
	}
	t := &n.run
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.count > 0 && (t.kind != kind || t.key != key) {
		n.flushRunLocked()
	}
	if t.count == 0 {
		t.kind, t.key, t.fields, t.first = kind, key, fields, now
	}
	t.count++
	t.last = now
	if t.last.Sub(t.first) >= idleFlushEvery {
		n.flushRunLocked()
	}
}

// flushRunLocked writes the run counted so far, if any. The caller holds
// n.run.mu.
func (n *Node) flushRunLocked() {
	t := &n.run
	if t.count == 0 {
		return
	}
	f := make(map[string]string, len(t.fields)+3)
	for k, v := range t.fields {
		f[k] = v
	}
	f[domain.NodeFieldCount] = strconv.Itoa(t.count)
	f[domain.NodeFieldFirst] = t.first.UTC().Format(time.RFC3339Nano)
	f[domain.NodeFieldLast] = t.last.UTC().Format(time.RFC3339Nano)
	n.emitAt(t.last, t.kind, f)
	t.kind, t.key, t.fields, t.count = "", "", nil, 0
}

// flushCoalesced writes the run counted so far, if any.
func (n *Node) flushCoalesced() {
	if n.d.Activity == nil {
		return
	}
	n.run.mu.Lock()
	defer n.run.mu.Unlock()
	n.flushRunLocked()
}

// ActivityFlusher is an Activity that can wait until what it was handed is
// written (the root's event stream).
type ActivityFlusher interface {
	Flush()
}

// FlushEvents writes the run of like events counted so far (notices,
// wake_residents), then, when the activity can, waits until it has written
// everything: for a reader that cannot wait for the next event to end the
// run, such as a test's dump after a wait that ran out.
func (n *Node) FlushEvents() {
	n.flushCoalesced()
	if f, ok := n.d.Activity.(ActivityFlusher); ok {
		f.Flush()
	}
}

// noticeEvent counts a work notice and what became of it (domain.Notice*;
// state, a resident's phase, only for NoticeResident). The caller does not
// hold n.mu. session is the resident's when the notice names none.
func (n *Node) noticeEvent(w domain.WorkNotice, session, outcome, state string) {
	n.d.Metrics.Noticed(context.Background(), outcome) // exact, where the events' window is bounded
	if n.d.Activity != nil {
		if w.SessionID != "" {
			session = w.SessionID
		}
		f := agentFields(w.AgentID, session, 0)
		f[domain.NodeFieldOutcome] = outcome
		if state != "" {
			f[domain.NodeFieldState] = state
		}
		n.coalesce(domain.NodeEventNotice, w.AgentID+"\x00"+outcome+"\x00"+state, f)
	}
	if n.hooks.notice != nil {
		n.hooks.notice(w.AgentID, outcome, state)
	}
}

// wakeEvent counts a wake of the residents (domain.WakeCause*) that told
// residents of them. The caller does not hold n.mu.
func (n *Node) wakeEvent(cause string, residents int) {
	if n.d.Activity == nil {
		return
	}
	told := strconv.Itoa(residents)
	n.coalesce(domain.NodeEventWakeResidents, cause+"\x00"+told, map[string]string{domain.NodeFieldCause: cause, domain.NodeFieldResidents: told})
}

// storeWaitEvents writes the store's long waits since the last tick
// (Deps.StoreLongWaits, handed the node's threshold) as store_wait events,
// each stamped when its call began to wait; like ones in a row (one method
// behind one holder) coalesce. The holder and how long it had held are
// left out for a call that began to wait on a free mutex.
func (n *Node) storeWaitEvents() {
	if n.d.StoreLongWaits == nil {
		return
	}
	for _, w := range n.d.StoreLongWaits(n.storeWait()) {
		if n.d.Activity == nil {
			continue
		}
		f := map[string]string{domain.NodeFieldMethod: w.Method, domain.NodeFieldWaited: w.Waited.String()}
		if w.Holder != "" {
			f[domain.NodeFieldHolder] = w.Holder
			f[domain.NodeFieldHeld] = w.Held.String()
		}
		n.coalesceAt(w.At, domain.NodeEventStoreWait, w.Method+"\x00"+w.Holder, f)
	}
}

// agentFields are the facet-named fields every agent-level event carries.
func agentFields(agentID, sessionID string, epoch int64) map[string]string {
	f := map[string]string{string(telemetry.KeyAgentID): agentID}
	if sessionID != "" {
		f[string(telemetry.KeySessionID)] = sessionID
	}
	if epoch != 0 {
		f[string(telemetry.KeyTurnEpoch)] = strconv.FormatInt(epoch, 10)
	}
	return f
}

// idleTick counts a poll tick that claimed nothing; once the run of idle
// ticks spans idleFlushEvery it is written as one poll event.
func (n *Node) idleTick(now time.Time) {
	if n.d.Activity == nil {
		return
	}
	// The tally's lock is held across the emit so a flush is never
	// overtaken by an event that happened after it.
	t := &n.idle
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ticks == 0 {
		t.since = now
	}
	t.ticks++
	if now.Sub(t.since) >= idleFlushEvery {
		n.emit(domain.NodeEventPoll, map[string]string{domain.NodeFieldIdleTicks: strconv.Itoa(t.ticks)})
		t.ticks = 0
	}
}

// flushIdle writes the idle ticks counted so far, if any, so the window
// shows them before whatever happens next.
func (n *Node) flushIdle() {
	if n.d.Activity == nil {
		return
	}
	t := &n.idle
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ticks > 0 {
		n.emit(domain.NodeEventPoll, map[string]string{domain.NodeFieldIdleTicks: strconv.Itoa(t.ticks)})
		t.ticks = 0
	}
}

// pollEvent writes a poll tick that found work, with the idle ticks before
// it folded in.
func (n *Node) pollEvent(due, claimed, skipped, held int) {
	if n.d.Activity == nil {
		return
	}
	f := map[string]string{
		domain.NodeFieldDue: strconv.Itoa(due), domain.NodeFieldClaimed: strconv.Itoa(claimed),
		domain.NodeFieldSkipped: strconv.Itoa(skipped), domain.NodeFieldHeld: strconv.Itoa(held),
	}
	t := &n.idle
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ticks > 0 {
		f[domain.NodeFieldIdleTicks] = strconv.Itoa(t.ticks)
		t.ticks = 0
	}
	n.emit(domain.NodeEventPoll, f)
}

// claimEvent writes a claim taken to run a turn.
func (n *Node) claimEvent(c domain.Claim) {
	if n.d.Activity == nil {
		return
	}
	f := agentFields(c.Agent.ID, c.Agent.SessionID, c.Agent.Epoch)
	f[domain.NodeFieldDue] = strconv.Itoa(len(c.Due))
	n.emit(domain.NodeEventClaim, f)
}

// supervisorEvents writes a `supervisor` node activity event for every diagnosis
// and action a supervisor's step committed (§7.8): the operator's ping, on the
// feed every node already writes. Nothing for any other agent's events.
func (n *Node) supervisorEvents(a domain.Agent, events []domain.LedgerEventInput) {
	if n.d.Activity == nil || !a.IsSupervisor() {
		return
	}
	for _, ev := range events {
		var p struct {
			AgentID string `json:"agent_id"`
			Action  string `json:"action"`
			Cause   string `json:"cause"`
		}
		switch ev.Kind {
		case domain.LedgerEventSupervisorDiagnosis:
			_ = json.Unmarshal(ev.Payload, &p)
			p.Action = "diagnosis"
		case domain.LedgerEventSupervisorAction:
			_ = json.Unmarshal(ev.Payload, &p)
		default:
			continue
		}
		f := agentFields(a.ID, a.SessionID, a.Epoch)
		f[domain.NodeFieldAction] = p.Action
		if p.AgentID != "" {
			f[domain.NodeFieldTarget] = p.AgentID
		}
		if p.Cause != "" {
			f[domain.NodeFieldCause] = p.Cause
		}
		n.emit(domain.NodeEventSupervisor, f)
	}
}
