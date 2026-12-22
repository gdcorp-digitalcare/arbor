package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// FeedReplay drives a fork through what its origin was told after the fork
// point (model.md §2.12 "Intercepts" (recorded)): a fork copies the messages that arrived
// at or before its position, so a replay of a conversation needs the
// origin's later inputs, one at a time, each once the fork has done with
// the one before (as the origin did: two posted together would make one
// turn of what was two). Each call looks at the fork: when it is at rest
// (every message to a live actor consumed, every actor's newest step
// final) and the origin received an input after the fork point that the
// fork has not, it feeds that one. The inputs, in the origin's order:
//
//   - a post from outside (a user message, a client event;
//     domain.OutsidePosted), to the fork's actor that stands where the
//     origin's did (by name, parent's first), with the origin's kind and
//     payload; the fork's own posts after its position count as fed, so a
//     post an operator makes by hand counts as one;
//   - a held call's answer (a client event of subtype call_answer, or the
//     older approval) as the answer of the fork's corresponding held call:
//     the call that waits at the same place in the actor's held calls (the
//     n-th call the actor's call_waiting rows show), since the fork's call
//     ids are its own. The places are among the calls that wait on the
//     outside, whatever their kind (a client tool's, an approval, an
//     external system's), in the origin less the calls the fork's record
//     answered (below), in the fork as its ledger shows them;
//   - a participant's join (the participant_joined fact) as a join of the
//     same subject in the same role.
//
// Two answers are no inputs. A call that waits on an actor of the session
// (a workspace's call: correlated to the workspace actor, which answers it
// through its module's service) is the session's own: its answer is
// neither fed from the origin nor counted as fed in the fork, whose own
// actor answers its own call, and the call has no place among the calls
// the replay answers (a call that waits on both, a push a person approves
// and its workspace then does, keeps its place for the person's answer).
// And an answer to a call the fork answered from the origin's record (its
// fork_replayed note names the origin's call: never held in the fork) was
// spent by the record: it is passed, fed to no other call, unless the fork
// had been fed it before the record spent the call (then it stays fed).
//
// Between two inputs the origin's clock moved by a gap (its ledger's
// times: from the fork point's row to the first input, from one input to
// the next, and after the last until its last row); the fork's clock
// spends the same gap before the next input (docs/model.md §2.12 "A
// replay's clock"). Once the fork is at rest, what is left of the gap is
// the gap less the fork's real time since the input (since its creation,
// before the first) and less what its clock was advanced since then (its
// own clock_advanced facts past the input's position); while the fork's
// earliest message not yet due (a timer: a wake an actor set for itself, a
// join's deadline, a held call's or an approval's expiry, a retry, any
// send scheduled for later) is due within what is left, the replay
// advances the fork's clock to it (Sessions.AdvanceClock), and the next
// look, once the fork has taken it and is at rest again, goes on. Then it
// feeds the next input. A timer the candidate set differently fires or not
// as it would have in the origin's time: nothing corresponds a fork's timer
// to an origin's. A replay that cannot match an input (the fork holds no
// such call, or cannot take the join) stops with the reason (Stopped),
// never silently. An operator's: the edge admits it as the fork route is
// admitted.
type FeedReplay struct {
	Coord interface {
		domain.Sessions
		domain.Inbox
		domain.Bindings
		domain.Ledger
		domain.Participants
	}
	Archives ArchiveReader // nil: an archived origin has no inputs to replay
	Clock    domain.Clock
	IDs      domain.IDGen
}

// FeedReplayResult is one look at the fork: the input this call fed (nil:
// none), how many of the origin's inputs after the fork point are still to
// come, whether the fork is at rest, whether the replay is done (nothing
// left to feed and at rest, the fork closed, a strict replay branched, or
// it stopped), why it stopped when it could not match an input (Stopped),
// how far the fork's clock has been advanced and how many of its messages
// that made due (Advanced, Timers: the sums of its own clock_advanced
// facts, this look's advance included), and the fork's branch point when
// it has one.
type FeedReplayResult struct {
	Session  domain.Session
	Fed      *domain.OutsideEntry
	Left     int
	AtRest   bool
	Done     bool
	Stopped  string
	Advanced time.Duration
	Timers   int
	Branch   *domain.ReplayBranch
}

// replayInput says the origin's outside entry e is an input a replay
// feeds: a post from outside, or a participant's join.
func replayInput(e domain.OutsideEntry) bool {
	return e.Entry == domain.OutsidePosted || e.Entry == domain.OutsideFact && e.Kind == domain.LedgerEventParticipantJoined
}

// Do runs the use case for the caller, resolved against the fork.
func (u FeedReplay) Do(ctx context.Context, c domain.Caller) (FeedReplayResult, error) {
	fork, err := callerSession(c)
	if err != nil {
		return FeedReplayResult{}, err
	}
	if !c.ReadsLedger() {
		return FeedReplayResult{}, c.Refuse("a replay is an operator's")
	}
	mark, ok := domain.ForkOf(fork.Params)
	if !ok || mark.From == "" {
		return FeedReplayResult{}, domain.Invalid("not a fork", domain.FieldDetail("session", "fork", "only a fork replays its origin's inputs"))
	}
	if fork.Status == domain.SessionArchived {
		return FeedReplayResult{Session: fork, Done: true}, nil
	}
	snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{fork.ID}, Ledger: true, Steps: true, Outside: true})
	if err != nil {
		return FeedReplayResult{}, err
	}
	now := u.Clock.Now()
	res := FeedReplayResult{Session: snap.Session, AtRest: AtRest(snap.Agents, snap.Entries, snap.Steps, now), Branch: domain.ReplayBranchOf(snap.Entries)}
	origin, err := snapshotOf(ctx, u.Coord, u.Archives, domain.SnapshotQuery{SessionIDs: []string{mark.From}, Outside: true, Ledger: true},
		func(domain.Session) error { return nil })
	if err != nil {
		return FeedReplayResult{}, err
	}
	// a call held for an actor of the session (a workspace's, correlated
	// to the workspace actor) is answered by that actor, in the origin and
	// in the fork alike: its answer is the session's own, never an input
	originHolds, forkHolds := holdsOf(origin.Entries, origin.Agents), holdsOf(snap.Entries, snap.Agents)
	copied, inputs := 0, []domain.OutsideEntry(nil)
	for _, e := range origin.Outside {
		switch {
		case !replayInput(e):
		case e.Pos <= mark.At:
			copied++
		case !originHolds.own(e):
			inputs = append(inputs, e)
		}
	}
	var own []domain.OutsideEntry // the fork's own inputs, past its copies
	n := 0
	for _, e := range snap.Outside {
		if !replayInput(e) {
			continue
		}
		if n++; n > copied && !forkHolds.own(e) {
			own = append(own, e)
		}
	}
	fedOwn := len(own)
	// the origin's answers the fork's record spent: the origin's held calls
	// the fork answered from the record (its fork_replayed notes), each
	// with where the fork's actor stood and the position it was spent at
	spent := recordSpent(snap.Steps)
	places := map[string]string{}
	spentAt := func(e domain.OutsideEntry) (int64, bool) {
		call, ok := heldAnswer(e)
		if !ok {
			return 0, false
		}
		to, seen := places[e.Agent]
		if !seen {
			to, _ = counterpart(origin.Agents, e.Agent, snap.Agents)
			places[e.Agent] = to
		}
		pos, ok := spent[spentKey{to, call}]
		return pos, ok
	}
	// the origin's inputs in its order, each the fork's next own input,
	// or passed: an answer the record spent before the fork was fed
	// anything in its place, never fed to another call
	next, prev, fed := 0, -1, 0
	answered := map[spentKey]bool{} // the origin's calls whose answers the fork was fed, by the origin's actor
	for next < len(inputs) {
		at, isSpent := spentAt(inputs[next])
		if fed < fedOwn {
			if isSpent && at < own[fed].Pos {
				next++
				continue
			}
			if call, ok := heldAnswer(inputs[next]); ok {
				answered[spentKey{inputs[next].Agent, call}] = true
			}
			prev, next, fed = next, next+1, fed+1
			continue
		}
		if !isSpent {
			break
		}
		next++
	}
	for _, e := range inputs[next:] {
		if _, isSpent := spentAt(e); !isSpent {
			res.Left++
		}
	}
	// the fork's clock since the input it was last fed (since its
	// creation, before the first)
	anchorAt, anchorPos := snap.Session.CreatedAt, int64(0)
	if fedOwn > 0 {
		anchorAt, anchorPos = own[fedOwn-1].At, own[fedOwn-1].Pos
	}
	var since time.Duration
	res.Advanced, res.Timers, since = clockAdvanced(snap.Entries, anchorPos)
	switch {
	case snap.Session.Status != domain.SessionRunning, res.Branch != nil && res.Branch.Strict:
		res.Done = true
		return res, nil
	case !res.AtRest:
		return res, nil
	}
	// the gap the origin's clock moved by before its next input, less
	// what the fork has spent of it: real time and its clock's advances
	left := originGap(origin, mark.At, inputs, prev, next) - now.Sub(anchorAt) - since
	if due, ok := nextTimer(snap, now); ok {
		if by := ceilMS(due.Sub(now)); by <= left {
			adv, err := u.Coord.AdvanceClock(ctx, fork.ID, by, now)
			if err != nil {
				return FeedReplayResult{}, err
			}
			res.Advanced, res.Timers, res.AtRest = res.Advanced+by, res.Timers+adv.Due, false
			return res, nil
		}
	}
	if res.Left == 0 {
		res.Done = true
		return res, nil
	}
	input := inputs[next]
	stop := func(reason string) (FeedReplayResult, error) {
		res.Done, res.Stopped = true, reason
		return res, nil
	}
	if input.Entry == domain.OutsideFact {
		var p domain.ParticipantEventPayload
		if err := json.Unmarshal(input.Payload, &p); err != nil {
			return FeedReplayResult{}, domain.Internal("read the origin's join", err)
		}
		if _, err := u.Coord.JoinParticipant(ctx, fork.ID, domain.Participant{Role: p.Role, Subject: p.Subject, Audience: p.Audience, JoinedAt: now}, 0); err != nil {
			if domain.HasCode(err, "conflict") {
				return stop(fmt.Sprintf("the origin's join of %s as %s cannot be replayed: %s", p.Subject, p.Role, domain.As(err).Reason))
			}
			return FeedReplayResult{}, err
		}
		res.Fed, res.Left, res.AtRest = &input, res.Left-1, false
		return res, nil
	}
	to, err := counterpart(origin.Agents, input.Agent, snap.Agents)
	if err != nil {
		return FeedReplayResult{}, err
	}
	payload := input.Payload
	var answering *domain.HeldCall // the fork's call the input answers, as its state holds it
	if call, ok := heldAnswer(input); ok {
		// the place among the origin's held calls the record did not
		// spend (an answer fed before the record spent its call keeps its
		// place)
		var theirs []string
		for _, id := range heldCalls(origin.Entries, input.Agent, originHolds) {
			if _, gone := spent[spentKey{to, id}]; !gone || answered[spentKey{input.Agent, id}] {
				theirs = append(theirs, id)
			}
		}
		n := slices.Index(theirs, call)
		mine := heldCalls(snap.Entries, to, forkHolds)
		if n < 0 || n >= len(mine) {
			return stop(fmt.Sprintf("the origin answered its %s call %s, and the fork holds no call at that place (it held %d)", ordinal(n+1), call, len(mine)))
		}
		if payload, err = withCallID(payload, mine[n]); err != nil {
			return FeedReplayResult{}, err
		}
		// one answer a hold, in a fork as at the door: the answer goes in
		// under the fork's call's answer id, so a person's answer to it is
		// the door's repeat or its refusal, and one that came first is
		// found here
		if held, ok := forkHeld(snap.Agents, to, mine[n]); ok {
			answering = &held
		}
	}
	id := u.IDs.NewID()
	if answering != nil {
		id = CallAnswerID(to, *answering)
	}
	m := domain.Message{ID: id, SessionID: fork.ID, ToAgent: to, Kind: domain.MessageKind(input.Kind), Payload: payload,
		DeliverAt: now, CreatedAt: now, TraceContext: domain.TraceContextFrom(ctx)}
	seq, _, err := u.Coord.InsertMessage(ctx, m, now)
	if err != nil {
		return FeedReplayResult{}, err
	}
	if answering != nil {
		// the insert is idempotent on the id: what is stored there is this
		// answer, its repeat, or another's that came first
		stored, found, err := storedAnswerAt(ctx, u.Coord, fork.ID, seq)
		if err != nil {
			return FeedReplayResult{}, err
		}
		fed, _ := domain.IsCallAnswer(m)
		if !found || !sameAnswer(stored, fed) {
			by := "another answer"
			if found && stored.By != "" {
				by = stored.By
			}
			return stop(fmt.Sprintf("the fork's call %s was answered before the origin's answer could be fed (by %s), so the replay cannot follow the origin from here", answering.CallID, by))
		}
	}
	res.Fed, res.Left, res.AtRest = &input, res.Left-1, false
	return res, nil
}

// forkHeld is call as agent's state holds it among agents, the record its
// answer id is made from (CallAnswerID); false when the state holds none.
func forkHeld(agents []domain.Agent, agent, call string) (domain.HeldCall, bool) {
	for _, a := range agents {
		if a.ID != agent {
			continue
		}
		if hs, ok := domain.HeldOf(a.State); ok {
			return hs.Find(call)
		}
	}
	return domain.HeldCall{}, false
}

// heldAnswer is the call the origin's input e answers, when it is a held
// call's answer: a client event of subtype call_answer, or the older
// approval.
func heldAnswer(e domain.OutsideEntry) (string, bool) {
	if e.Entry != domain.OutsidePosted || domain.MessageKind(e.Kind) != domain.KindClientEvent {
		return "", false
	}
	var ans struct {
		Subtype string `json:"subtype"`
		CallID  string `json:"call_id"`
	}
	if json.Unmarshal(e.Payload, &ans) != nil || ans.CallID == "" ||
		(ans.Subtype != domain.ClientEventCallAnswer && ans.Subtype != domain.ClientEventApproval) {
		return "", false
	}
	return ans.CallID, true
}

// spentKey is a held call by the actor that held it (in the fork's
// record's spent calls: the fork's actor, the origin's call).
type spentKey struct{ actor, call string }

// recordSpent is the origin's calls a fork's actors answered from the
// origin's record (their steps' fork_replayed notes: a fork's call answered
// without running, so never held, the origin's call it spent named), each
// at the position of the first step that spent it.
func recordSpent(steps []domain.TurnStep) map[spentKey]int64 {
	out := map[spentKey]int64{}
	for _, st := range steps {
		for _, n := range domain.NotesOf(st, domain.LoopNoteType(domain.LedgerEventForkReplayed)) {
			var p domain.ForkReplayedPayload
			if json.Unmarshal(n.Body, &p) != nil || p.OriginCallID == "" {
				continue
			}
			if p.AgentID == "" {
				p.AgentID = st.AgentID
			}
			k := spentKey{p.AgentID, p.OriginCallID}
			if at, ok := out[k]; !ok || st.Pos < at {
				out[k] = st.Pos
			}
		}
	}
	return out
}

// heldCalls is the calls actor held for an answer from outside, by id, in
// the order its ledger shows them waiting (its call_waiting outbox rows,
// each call once): a call that only ever waited on an actor of the session
// (holds.own) left out.
func heldCalls(entries []domain.LedgerEntry, actor string, h holds) []string {
	var out []string
	for _, w := range waitingRows(entries) {
		if w.agent == actor && h.outside(spentKey{w.agent, w.call}) && !slices.Contains(out, w.call) {
			out = append(out, w.call)
		}
	}
	return out
}

// waitingRow is a call_waiting outbox row: the call, the actor holding
// it, what it is correlated to, and its position.
type waitingRow struct {
	call, agent, correlation string
	pos                      int64
}

// waitingRows is a ledger's call_waiting rows, in its order.
func waitingRows(entries []domain.LedgerEntry) []waitingRow {
	var out []waitingRow
	for _, e := range entries {
		if e.Entry != "outbox" || e.Kind != domain.OutboxCallWaiting {
			continue
		}
		var w struct {
			CallID      string `json:"call_id"`
			AgentID     string `json:"agent_id"`
			Correlation string `json:"correlation"`
		}
		if json.Unmarshal(e.Payload, &w) != nil || w.CallID == "" {
			continue
		}
		if w.AgentID == "" {
			w.AgentID = e.FromAgent
		}
		out = append(out, waitingRow{call: w.CallID, agent: w.AgentID, correlation: w.Correlation, pos: e.Pos})
	}
	return out
}

// holds is a session's held calls, by the actor holding each, as its
// ledger shows each wait in order: the position of its call_waiting row
// and whether an actor of the session answers it (a wait correlated to an
// actor of the session: a workspace's call, correlated to the workspace
// actor, which answers it through its module's service). One call may
// wait more than once, on different answerers (a push approved by a
// person, then done by its workspace).
type holds map[spentKey][]holdWait

// holdWait is one wait of a held call.
type holdWait struct {
	pos int64
	own bool
}

// holdsOf is a session's holds, read off its ledger and its actors.
func holdsOf(entries []domain.LedgerEntry, agents []domain.Agent) holds {
	ids := map[string]bool{}
	for _, a := range agents {
		ids[a.ID] = true
	}
	out := holds{}
	for _, w := range waitingRows(entries) {
		k := spentKey{w.agent, w.call}
		out[k] = append(out[k], holdWait{pos: w.pos, own: w.correlation != "" && ids[w.correlation]})
	}
	return out
}

// own says the posted entry e answers a wait of the session's own: the
// latest wait of its call before it is one an actor of the session
// answers. Such an answer is never an input from outside.
func (h holds) own(e domain.OutsideEntry) bool {
	call, ok := heldAnswer(e)
	if !ok {
		return false
	}
	own := false
	for _, w := range h[spentKey{e.Agent, call}] {
		if w.pos < e.Pos {
			own = w.own
		}
	}
	return own
}

// outside says the call k waited, at least once, on an answer from
// outside the session.
func (h holds) outside(k spentKey) bool {
	ws := h[k]
	for _, w := range ws {
		if !w.own {
			return true
		}
	}
	return len(ws) == 0
}

// withCallID is a call answer's payload naming id as its call.
func withCallID(payload json.RawMessage, id string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, domain.Internal("read the origin's answer", err)
	}
	fields["call_id"], _ = json.Marshal(id)
	return json.Marshal(fields)
}

// originGap is how far the origin's clock moved before its input
// inputs[next] (the inputs after the fork point at at): from inputs[prev],
// the last the fork was fed, or from the fork point's row when it was fed
// none (prev < 0); after the last, until its last row of its own (a fork
// taken of it, a fork's or an import's bookkeeping, aside). An input
// between the two the fork was never fed (an answer its record spent) is
// in the gap. Never below zero.
func originGap(origin domain.SessionSnapshot, at int64, inputs []domain.OutsideEntry, prev, next int) time.Duration {
	var from, to time.Time
	var last domain.LedgerEntry
	var point int64
	for _, e := range origin.Entries {
		if e.Pos <= at && e.Pos >= point {
			point, from = e.Pos, e.At
		}
		if e.Pos > last.Pos && !forkBookkeeping(e) {
			last = e
		}
	}
	if prev >= 0 {
		from = inputs[prev].At
	}
	if next < len(inputs) {
		to = inputs[next].At
	} else {
		to = last.At
	}
	if from.IsZero() || !to.After(from) {
		return 0
	}
	return to.Sub(from)
}

// forkBookkeeping says e is a fork's or an import's own record, never
// the session's time: the fork fact a fork leaves on its origin, a fork's
// forked, fork_replayed and replay_branched facts, an import's imported.
func forkBookkeeping(e domain.LedgerEntry) bool {
	if e.Entry != domain.EntryEvent {
		return false
	}
	switch e.Kind {
	case domain.LedgerEventFork, domain.LedgerEventForked, domain.LedgerEventForkReplayed, domain.LedgerEventReplayBranched, domain.LedgerEventImported:
		return true
	}
	return false
}

// clockAdvanced is what a fork's own clock_advanced facts say: how far
// its clock was advanced and how many messages that made due, in all, and
// how far past position after.
func clockAdvanced(entries []domain.LedgerEntry, after int64) (all time.Duration, timers int, since time.Duration) {
	for _, e := range entries {
		if e.Entry != domain.EntryEvent || e.Kind != domain.LedgerEventClockAdvanced || e.OriginPos != 0 {
			continue
		}
		var p domain.ClockAdvancedPayload
		if json.Unmarshal(e.Payload, &p) != nil {
			continue
		}
		by := time.Duration(p.ByMS) * time.Millisecond
		all, timers = all+by, timers+p.Due
		if e.Pos > after {
			since += by
		}
	}
	return all, timers, since
}

// nextTimer is the earliest due of a session's messages not yet due at
// now: unconsumed, to an actor that is not closed and would wake on it.
func nextTimer(snap domain.SessionSnapshot, now time.Time) (time.Time, bool) {
	closed := map[string]bool{}
	wake := map[string]domain.WakeConfig{}
	for _, a := range snap.Agents {
		closed[a.ID] = a.Status == domain.AgentClosed
		if cfg, err := domain.WakeOf(a); err == nil {
			wake[a.ID] = cfg
		}
	}
	consumed := map[int64]bool{}
	for _, e := range snap.Entries {
		if e.Entry == "processed" || e.Entry == domain.EntryWithdrawn {
			consumed[e.Seq] = true // gone from the inbox: consumed, or withdrawn by its sender
		}
	}
	var due time.Time
	for _, e := range snap.Entries {
		if e.Entry != "message" || e.DeliverAt == nil || !e.DeliverAt.After(now) || e.ToAgent == "" || closed[e.ToAgent] || consumed[e.Seq] ||
			!wakesOn(wake[e.ToAgent], e) {
			continue
		}
		if due.IsZero() || e.DeliverAt.Before(due) {
			due = *e.DeliverAt
		}
	}
	return due, !due.IsZero()
}

// ceilMS is d rounded up to a whole millisecond (a clock advances by
// whole milliseconds).
func ceilMS(d time.Duration) time.Duration {
	return (d + time.Millisecond - 1).Truncate(time.Millisecond)
}

// ordinal is n as an ordinal: 1st, 2nd, 3rd, 4th.
func ordinal(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 13:
		return fmt.Sprintf("%dth", n)
	case n%10 == 1:
		return fmt.Sprintf("%dst", n)
	case n%10 == 2:
		return fmt.Sprintf("%dnd", n)
	case n%10 == 3:
		return fmt.Sprintf("%drd", n)
	}
	return fmt.Sprintf("%dth", n)
}

// counterpart is the fork's actor standing where the origin's actor id
// stood: the same definition and name, under the counterpart of its
// parent, with the same instance key.
func counterpart(originAgents []domain.Agent, actor string, forkAgents []domain.Agent) (string, error) {
	place := domain.ForestPlaces(originAgents)[actor]
	for id, p := range domain.ForestPlaces(forkAgents) {
		if p == place && place != "" {
			return id, nil
		}
	}
	return "", domain.Conflict("conflict.replay_target", fmt.Sprintf("the fork has no actor where the origin's %s stood", actor)).WithRetryable(false)
}

// AtRest says a session has nothing left to do at now: every message due
// by now addressed to an actor that is not closed consumed (a message not
// yet due aside: a timer, which the session's clock reaches in its time;
// and a message the actor's wake policy will not act on: one its wake.on
// excludes, which waits for a listed kind and is never consumed without
// one), and every live actor's newest step final. Each actor's policy is
// its row's (domain.WakeOf), as the runtime reads it.
func AtRest(agents []domain.Agent, entries []domain.LedgerEntry, steps []domain.TurnStep, now time.Time) bool {
	closed := map[string]bool{}
	wake := map[string]domain.WakeConfig{}
	for _, a := range agents {
		closed[a.ID] = a.Status == domain.AgentClosed
		if cfg, err := domain.WakeOf(a); err == nil {
			wake[a.ID] = cfg
		}
	}
	consumed := map[int64]bool{}
	for _, e := range entries {
		if e.Entry == "processed" || e.Entry == domain.EntryWithdrawn {
			consumed[e.Seq] = true // gone from the inbox: consumed, or withdrawn by its sender
		}
	}
	for _, e := range entries {
		if e.Entry == "message" && (e.DeliverAt == nil || !e.DeliverAt.After(now)) && e.ToAgent != "" && !closed[e.ToAgent] && !consumed[e.Seq] &&
			wakesOn(wake[e.ToAgent], e) {
			return false
		}
	}
	type at struct {
		epoch int64
		step  int
	}
	newest, final := map[string]at{}, map[string]bool{}
	for _, st := range steps {
		if n, ok := newest[st.AgentID]; !ok || st.Epoch > n.epoch || (st.Epoch == n.epoch && st.Step > n.step) {
			newest[st.AgentID], final[st.AgentID] = at{st.Epoch, st.Step}, st.Final
		}
	}
	for id, f := range final {
		if !f && !closed[id] {
			return false
		}
	}
	return true
}

// wakesOn says the unconsumed message e would wake an actor of wake policy
// cfg, as runtime/policy.go decides: what always wakes, an immediate
// client event, a held call's answer, or a kind On lists; anything when On
// is empty. The ledger row does not say which binding delivered it, so a
// kind On reads off a delivery (domain.WakeKindMatches) is taken to match
// whatever it could: client_event any message from no actor, wiretap any
// from one. The guess errs toward not at rest, which a cell's deadline
// bounds.
func wakesOn(cfg domain.WakeConfig, e domain.LedgerEntry) bool {
	if len(cfg.On) == 0 {
		return true
	}
	m := domain.Message{Kind: domain.MessageKind(e.Kind), FromAgent: e.FromAgent, ToAgent: e.ToAgent, Payload: e.Payload}
	if domain.AlwaysWakes(m) || cfg.WakesImmediately(m) || domain.IsHeldCallMessage(m) {
		return true
	}
	for _, k := range cfg.On {
		switch {
		case domain.WakeKindMatches(m, k),
			k == domain.KindClientEvent && e.FromAgent == "",
			k == domain.KindWiretap && e.FromAgent != "":
			return true
		}
	}
	return false
}

// withBranch is a replay fork's session with its branch point as
// params.fork.branch, read from its replay_branched fact (the fork is
// written before its branch is found; the fact is the record).
func withBranch(s domain.Session, events []domain.LedgerEntry) domain.Session {
	b := domain.ReplayBranchOf(events)
	mark, ok := domain.ForkOf(s.Params)
	if b == nil || !ok || !strings.Contains(string(s.Params), `"fork"`) {
		return s
	}
	mark.Branch = b
	if p, err := forkParams(s.Params, mark); err == nil {
		s.Params = p
	}
	return s
}
