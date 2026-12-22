package runtime

import (
	"context"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// dispatch turns work notices and poll ticks into claims.
// poll is the first tick, armed by Run. A work watch lost under a live
// node is reopened (watch); while it is down every poll tick also has the
// residents re-read their inboxes, since the poll does not claim a leased
// actor and an idle resident hears of new work only by a notice. Once it
// is back, the poll runs and the residents re-read at once: notices raised
// while nobody listened are gone.
func (n *Node) dispatch(ctx context.Context, work <-chan domain.WorkNotice, poll <-chan time.Time) {
	defer n.wg.Done()
	w := newWatch(loopDispatch, watchWork, n.d.Coord.WatchWork, work)
	for {
		select {
		case <-ctx.Done():
			return
		case notice, ok := <-w.ch:
			if !ok {
				if ctx.Err() != nil {
					return
				}
				w.lost(ctx, n)
				continue
			}
			n.d.Metrics.NoticesMerged(ctx, notice.Merged) // what the watch folded into it: sent = taken + merged
			n.onNotice(ctx, notice)
		case <-w.retry:
			if w.reopen(ctx, n) {
				n.poll(ctx)
				n.wakeResidents(domain.WakeCauseWatchRestored)
				n.watchHook(w.name, "restored")
			}
			n.pass(loopDispatch, nil)
		case <-poll:
			poll = n.loopTimer(loopDispatch, n.cfg.PollInterval) // from the tick, as the renewal does (leases)
			n.poll(ctx)
			if w.down() {
				n.wakeResidents(domain.WakeCauseWatchLost)
			}
			n.pass(loopDispatch, nil)
		}
	}
}

// onNotice routes a notice: a resident agent is woken in place (its host
// loop re-checks the inbox), an agent already lingering toward a claim is
// left alone, a full node drops the notice (the poll tick is the durable
// fallback), and anything else starts a linger toward a claim. Each is a
// notice event (noticeEvent), counted once n.mu is let go and before the
// notice has any effect, so it is written before whatever it led to; a
// resident's says the phase it was in when the notice came.
func (n *Node) onNotice(ctx context.Context, w domain.WorkNotice) {
	n.mu.Lock()
	if r := n.residents[w.AgentID]; r != nil {
		notice := r.notice
		state, session := r.shown(), r.session
		n.mu.Unlock()
		n.noticeEvent(w, session, domain.NoticeResident, state)
		if notice != nil {
			notice() // a turn that escalates new messages hears of it now
		}
		select {
		case r.wake <- struct{}{}:
		default:
		}
		return
	}
	if _, lingering := n.pending[w.AgentID]; lingering {
		n.mu.Unlock()
		n.noticeEvent(w, "", domain.NoticeLingerJoined, "")
		return
	}
	residents := len(n.residents)
	if residents+len(n.pending) >= n.maxResidents() {
		n.mu.Unlock()
		n.d.Logger.DebugContext(ctx, "node full; notice deferred to poll", slog.String(string(telemetry.KeyAgentID), w.AgentID))
		n.noticeEvent(w, "", domain.NoticeDeferredFull, "")
		return
	}
	n.lingerSeq++
	tok := n.lingerSeq
	n.pending[w.AgentID] = tok
	n.mu.Unlock()
	n.noticeEvent(w, "", domain.NoticeLingerStarted, "")

	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		n.claimAfterLinger(ctx, w, residents, tok)
	}()
}

// claimAfterLinger applies the wake policy's linger plus the load-scaled
// delay for unhinted notices, then claims. tok is the linger's token in
// n.pending (onNotice); its entry is removed when the linger ends unless it
// is gone already (register took it) or another linger's by now.
func (n *Node) claimAfterLinger(ctx context.Context, w domain.WorkNotice, residents int, tok uint64) {
	defer func() {
		n.mu.Lock()
		if n.pending[w.AgentID] == tok {
			delete(n.pending, w.AgentID)
		}
		n.mu.Unlock()
	}()
	log := n.d.Logger.With(slog.String(string(telemetry.KeyAgentID), w.AgentID))
	a, err := n.d.Coord.GetAgent(ctx, w.AgentID)
	if err != nil {
		log.WarnContext(ctx, "notice for unknown agent", slog.Any("error", err))
		return
	}
	wake, err := domain.WakeOf(a)
	if err != nil {
		log.WarnContext(ctx, "malformed wake config; using default", slog.Any("error", err))
	}
	// The linger depends on what is due (DefaultPolicy.Linger: a user
	// message in the first turns is answered at once, events are not); a
	// failed peek lingers as for events, and the claim peeks again.
	due, _, err := n.peekBatch(ctx, a)
	if err != nil {
		log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))
	}
	delay := n.d.Policy.Linger(a, wake, due)
	if w.NodeHint != n.cfg.NodeID {
		delay += n.cfg.ClaimDelayBase * time.Duration(residents)
	}
	if !n.linger(ctx, a.ID, delay) {
		return
	}
	n.claimOne(ctx, a, wake, tok)
}

// claimOne claims a single agent if the policy still wants it and hosts it.
// It runs beside every other claim but the poll's: what it reads (the
// inbox, the policy's answer) it reads before the lock, and under claimMu,
// shared, it does only what must not meet the poll: take its slot, claim,
// register. Two claimOne calls for one actor cannot be in the store at once
// because an actor's linger is the one n.pending names (tok): onNotice puts
// an entry only for an actor neither resident nor pending, only register
// (once the claim is made) or the linger's own end takes it out, and a
// linger that finds the entry gone or another's claims nothing (admit).
func (n *Node) claimOne(ctx context.Context, a domain.Agent, wake domain.WakeConfig, tok uint64) {
	// A resident, an overtaken linger or a full node reads nothing: the
	// answer is asked again under the lock, where it counts.
	if !n.admit(a.ID, tok, false) {
		return
	}
	log := n.d.Logger.With(slog.String(string(telemetry.KeyAgentID), a.ID))
	batch, inbox, err := n.peekBatch(ctx, a)
	if err != nil {
		log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))
		return
	}
	if !n.d.Policy.ShouldClaim(a, wake, batch, inbox, n.d.Clock.Now()) {
		return
	}
	span := n.spanOf("claim")
	n.claimMu.RLock()
	span.held()
	defer func() {
		n.claimMu.RUnlock()
		span.done()
	}()
	if !n.admit(a.ID, tok, true) {
		return
	}
	at := n.d.Clock.Now() // the claim's now: the lease ends at at + LeaseTTL (resident.proven)
	c, ok, err := n.d.Coord.ClaimAgent(ctx, a.ID, n.cfg.NodeID, n.cfg.LeaseTTL, at)
	if err != nil || !ok {
		n.unslot()
		if err != nil {
			log.WarnContext(ctx, "claim failed", slog.Any("error", err))
		} else {
			log.DebugContext(ctx, "claim lost")
		}
		return
	}
	n.lateWake(ctx, c)
	n.claimEvent(c)
	n.start(ctx, c, at, viaNotice, true)
}

// admit answers whether a linger's claim of agentID (token tok) may go on:
// the agent is not resident, the linger is the one n.pending names, and the
// node has a slot for it, counting the residents and the claims in flight
// (claiming). With take it takes the slot, which register (or unslot, when
// the claim made nothing) gives back; the caller then holds claimMu shared.
func (n *Node) admit(agentID string, tok uint64, take bool) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, resident := n.residents[agentID]; resident {
		return false
	}
	if n.pending[agentID] != tok {
		return false
	}
	if len(n.residents)+n.claiming >= n.maxResidents() {
		return false
	}
	if take {
		n.claiming++
	}
	return true
}

// unslot gives back a slot admit took, for a claim that made no resident.
func (n *Node) unslot() {
	n.mu.Lock()
	n.claiming--
	n.mu.Unlock()
}

// poll claims due agents up to the free slots; the durable fallback for
// dropped notices and for timers.
func (n *Node) poll(ctx context.Context) {
	span := n.spanOf("poll")
	n.claimMu.Lock()
	span.held()
	defer func() {
		n.claimMu.Unlock()
		span.done()
	}()
	now := n.d.Clock.Now()
	n.pruneGaveBack(now)
	n.mu.Lock()
	limit := n.maxResidents() - len(n.residents) - len(n.pending)
	n.mu.Unlock()
	if limit <= 0 {
		n.idleTick(now)
		return
	}
	claims, err := n.d.Coord.ClaimDue(ctx, n.cfg.NodeID, n.cfg.LeaseTTL, limit, now)
	if err != nil {
		if n.observeCall(ctx, "claim due", err) {
			n.d.Logger.WarnContext(ctx, "claim due failed", slog.Any("error", err))
		}
		n.idleTick(now)
		return
	}
	n.observeCall(ctx, "claim due", nil)
	if len(claims) == 0 {
		n.idleTick(now)
		return
	}
	// Decide every claim first so the poll event precedes what it led to.
	type decision struct {
		c      domain.Claim
		prev   *resident // a resident whose lapsed lease this claim replaces
		hold   bool
		parked bool // handed back at once (domain.ParkHolds)
	}
	var todo []decision
	due, held, released := 0, 0, 0
	for _, c := range claims {
		due += len(c.Due)
		n.lateWake(ctx, c)
		// A claim for an agent we still hold resident means the store saw
		// its lease expire (a stalled turn the renewal passed over, or renewals that
		// fell behind the TTL) and handed it out again at a newer epoch: the
		// resident is fenced off. The claim is re-hosted below; skipping it
		// would leave its lease held by no turn until it expired in turn.
		n.mu.Lock()
		prev := n.residents[c.Agent.ID]
		n.mu.Unlock()
		// ClaimDue cannot ask the policy first; a crashed turn always
		// resumes, anything else the policy declines is held. ClaimDue
		// passes over a parked agent (domain.ParkHolds); should one reach
		// us anyway, it is handed back at once, never held as a resident.
		hold := len(c.Resume) == 0 && !n.wants(ctx, c, now)
		parked := hold && domain.ParkHolds(c.Agent, c.Due)
		if hold && !parked {
			held++
		}
		if parked {
			released++
		}
		todo = append(todo, decision{c: c, prev: prev, hold: hold, parked: parked})
	}
	n.pollEvent(due, len(todo)-held-released, released, held)
	for _, d := range todo {
		c, prev := d.c, d.prev
		if prev != nil {
			// The resident's lease expired and the store handed the agent
			// back to us: its old residency is over, the new epoch resumes
			// from the last committed step like any other reclaim.
			n.d.Logger.InfoContext(ctx, "re-hosting a resident agent after its lease expired",
				slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Int64(string(telemetry.KeyTurnEpoch), c.Agent.Epoch))
			n.lose(prev)
		}
		if d.parked {
			n.d.Logger.WarnContext(ctx, "claimed a parked agent; handing it back",
				slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Int64(string(telemetry.KeyTurnEpoch), c.Agent.Epoch))
			if err := n.d.Coord.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch); err != nil && !domain.HasCode(err, domain.CodeStaleEpoch) {
				n.d.Logger.WarnContext(ctx, "release lease failed", slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Any("error", err))
			}
			continue
		}
		if d.hold {
			n.hold(ctx, c, now)
			continue
		}
		n.claimEvent(c)
		n.start(ctx, c, now, viaPoll, false)
	}
}

// wants applies the wake policy to what a claim handed us (over the whole
// inbox, read once), and the hold of a pending retry wake
// (domain.RetryHolds), which ClaimDue does not apply: the batch a provider
// park left unprocessed is due at once, its wake not. An inbox that cannot
// be read leaves the policy without it (no join is seen pending) and skips
// the retry check.
func (n *Node) wants(ctx context.Context, c domain.Claim, now time.Time) bool {
	wake, err := domain.WakeOf(c.Agent)
	if err != nil {
		n.d.Logger.WarnContext(ctx, "malformed wake config; using default", slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Any("error", err))
	}
	inbox, ierr := n.inbox(ctx, c.Agent.ID, now)
	if ierr != nil {
		inbox = nil
	}
	if !n.d.Policy.ShouldClaim(c.Agent, wake, c.Due, inbox, now) {
		return false
	}
	if ierr != nil {
		n.d.Logger.WarnContext(ctx, "inbox read failed; claiming without the retry check", slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Any("error", ierr))
		return true
	}
	return !domain.RetryHolds(inbox, now)
}

// start registers a claim made at proven (the now the claim was handed) and
// hosts it; the caller holds claimMu, shared for a linger's claim (slotted:
// it holds one of claiming's slots) and exclusively for the poll's.
func (n *Node) start(ctx context.Context, c domain.Claim, proven time.Time, via turnVia, slotted bool) {
	r := n.registerSlot(c, proven, slotted)
	// the claim's span is the turn's first (runTurn), from the claim's now
	// to here
	r.claim = claimTiming{began: proven, ended: n.d.Clock.Now(), via: via}
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		n.hostAlone(ctx, r, c, true, via)
	}()
}
