package stress

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Violation is one invariant that does not hold, and why.
type Violation struct {
	Invariant string
	Detail    string
}

// Facts are what the invariants need beyond the state: where each binding
// started (its entries at or below never deliver; a binding missing from
// Starts is checked for at-most-once only), and the agents of deleted
// sessions. Positions are the snapshot's own (normalized or raw alike).
type Facts struct {
	Starts map[string]int64
	Gone   map[string]string
	// Closed is where each closed agent's close certainly happened after
	// (an entry at or below it reached a live target); an agent missing
	// from it closed somewhere after its last own row.
	Closed map[string]int64
	// Acked is the owed lifecycle calls acknowledged since their session's
	// latest end (session|module|call), and Purged the modules each purged
	// session's app used (nil in a run that does neither).
	Acked  map[string]bool
	Purged map[string][]string
	// MadeClosing is the bindings made by the commit that closed their
	// target (a closing actor's last step subscribing), and their copies in
	// forks and imports: owed nothing, since what such a binding is made
	// with (its source's history, delivered at its creation) reaches a
	// target already closed, and nothing reaches it after.
	MadeClosing map[string]bool
	// Consistency adds the consistency checker's checks (ConsistencyInvariant)
	// to Check. Off: nothing sets it in a run's own facts yet, so the stress
	// harness runs as it did (switching it on in the nightly is its own
	// change, on the conductor's word).
	Consistency bool
}

// Invariant is a named check over one store's state.
type Invariant struct {
	Name  string
	Check func(*Snapshot, Facts) []string
}

// Invariants are the kernel's invariants, each a named function with a
// clear failure message (docs/model.md §2 "Stress tests").
func Invariants() []Invariant {
	return []Invariant{
		{"PositionsAreUnique", positionsAreUnique},
		{"ConsumedAtMostOnce", consumedAtMostOnce},
		{"ActorLedgerIsGapless", actorLedgerIsGapless},
		{"FinalEpochIsTheNewestFinalStep", finalEpochIsTheNewestFinalStep},
		{"DeliveredExactlyOnce", deliveredExactlyOnce},
		{"MeterIsTheSumOfSteps", meterIsTheSumOfSteps},
		{"CapsFireOnce", capsFireOnce},
		{"ParkHolds", parkHolds},
		{"SentOnlyToHeld", sentOnlyToHeld},
		{"WhisperReachesOnlyItsAudience", whisperReachesOnlyItsAudience},
		{"GoneIsGone", goneIsGone},
		{"LifecycleCallsOwedOrAcked", lifecycleCallsOwedOrAcked},
		{"NothingSentIsLostAtAClose", nothingSentIsLostAtAClose},
		{"HeldCallsKeepTheirTimers", heldCallsKeepTheirTimers},
		{"NoCallMessageAfterAClose", noCallMessageAfterAClose},
	}
}

// every message an actor's step sent another actor (domain.Bounces) that
// its addressee closed without reading is bounced to its sender, unless
// the sender had closed first (nobody to tell): every message is consumed
// by a turn, refused to its caller, or bounced. Counted per signature
// (sender, addressee, kind, payload): the ledger does not carry a
// message's id, and a bounce of a send to an actor already closed has no
// stored original, so bounces may outnumber what they must cover.
func nothingSentIsLostAtAClose(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		agents := agentsByID(v)
		sent := map[int64]bool{}
		for agent, own := range v.Own {
			for _, e := range own {
				if e.Kind == domain.ActorSent && e.Entry == "message" && e.From == agent {
					sent[e.Pos] = true
				}
			}
		}
		consumed := map[int64]bool{}
		for _, e := range v.Ledger {
			if e.Entry == "processed" {
				consumed[e.Seq] = true
			}
		}
		type sig struct{ from, to, kind, body string }
		must := map[sig][]int64{}
		got := map[sig]int{}
		// a spawn's first message is known by its place (domain.SpawnMessageID):
		// the first message row an actor with a parent was sent
		first := map[string]int64{}
		for _, e := range v.Ledger {
			if e.Entry == "message" && e.Kind != string(domain.KindUndeliverable) {
				if _, ok := first[e.ToAgent]; !ok {
					first[e.ToAgent] = e.Pos
				}
			}
		}
		for _, e := range v.Ledger {
			if e.Entry != "message" {
				continue
			}
			if e.Kind == string(domain.KindUndeliverable) {
				u, err := domain.ParseUndeliverable(e.Payload)
				if err != nil {
					out = append(out, fmt.Sprintf("%s: bounce %d: %v", v.Session.ID, e.Pos, err))
					continue
				}
				got[sig{e.ToAgent, e.FromAgent, string(u.Kind), string(Canon(u.Payload))}]++
				continue
			}
			to, from := agents[e.ToAgent], agents[e.FromAgent]
			m := domain.Message{FromAgent: e.FromAgent, ToAgent: e.ToAgent, Kind: domain.MessageKind(e.Kind)}
			if to != nil && to.ParentID == e.FromAgent && first[e.ToAgent] == e.Pos {
				m.ID = domain.SpawnMessageID(e.ToAgent)
			}
			if !sent[e.Pos] || consumed[e.Seq] || !domain.Bounces(m) || to == nil || from == nil ||
				to.Status != domain.AgentClosed || to.ClosedPos == 0 {
				continue
			}
			if from.Status == domain.AgentClosed && from.ClosedPos > 0 && from.ClosedPos < to.ClosedPos {
				continue // its sender closed first
			}
			k := sig{e.FromAgent, e.ToAgent, e.Kind, string(Canon(e.Payload))}
			must[k] = append(must[k], e.Pos)
		}
		for k, ps := range must {
			if got[k] < len(ps) {
				out = append(out, fmt.Sprintf("%s: %s closed without reading %s %v from %s (%s), and %d of them bounced",
					v.Session.ID, k.to, k.kind, ps, k.from, k.body, got[k]))
			}
		}
	}
	return out
}

// Check runs every invariant.
func Check(s *Snapshot, f Facts) []Violation {
	var out []Violation
	invs := Invariants()
	if f.Consistency {
		invs = append(invs, ConsistencyInvariant())
	}
	for _, inv := range invs {
		for _, d := range inv.Check(s, f) {
			out = append(out, Violation{Invariant: inv.Name, Detail: d})
		}
	}
	return out
}

func views(s *Snapshot) []*SessionView {
	ids := make([]string, 0, len(s.Sessions))
	for id, v := range s.Sessions {
		if v != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]*SessionView, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.Sessions[id])
	}
	return out
}

func agentsByID(v *SessionView) map[string]*domain.Agent {
	out := map[string]*domain.Agent{}
	for i := range v.Agents {
		out[v.Agents[i].ID] = &v.Agents[i]
	}
	return out
}

// a session-wide position is unique and the ledger reads in order.
func positionsAreUnique(s *Snapshot, _ Facts) []string {
	var out []string
	seen := map[int64]string{}
	for _, v := range views(s) {
		for i, e := range v.Ledger {
			if i > 0 && e.Pos <= v.Ledger[i-1].Pos {
				out = append(out, fmt.Sprintf("session %s: ledger position %d (%s %s) does not follow %d", v.Session.ID, e.Pos, e.Entry, e.Kind, v.Ledger[i-1].Pos))
			}
			if other, dup := seen[e.Pos]; dup {
				out = append(out, fmt.Sprintf("position %d is two rows: %s and %s/%s %s", e.Pos, other, v.Session.ID, e.Entry, e.Kind))
			}
			seen[e.Pos] = v.Session.ID + "/" + e.Entry + " " + e.Kind
		}
	}
	return out
}

// a message is consumed by at most one committed step, and a consumed
// message is never due again.
func consumedAtMostOnce(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		processed := map[int64]int{} // seq -> processed rows
		for _, e := range v.Ledger {
			if e.Entry == "processed" {
				processed[e.Seq]++
			}
		}
		received := map[int64]int{}
		for agent, own := range v.Own {
			steps := map[string][]int64{}
			for _, st := range v.Steps {
				if st.AgentID == agent {
					steps[fmt.Sprintf("%d/%d", st.Epoch, st.Step)] = st.Processed
				}
			}
			for _, e := range own {
				if e.Kind != domain.ActorReceived {
					continue
				}
				received[e.Seq]++
				if e.To != agent {
					out = append(out, fmt.Sprintf("%s's ledger received message %d addressed to %s", agent, e.Seq, e.To))
				}
				if ps, ok := steps[fmt.Sprintf("%d/%d", e.Epoch, e.Step)]; ok && !slices.Contains(ps, e.Seq) {
					out = append(out, fmt.Sprintf("%s received message %d in epoch %d step %d, which does not list it consumed (%v)", agent, e.Seq, e.Epoch, e.Step, ps))
				}
			}
			for _, m := range v.Due[agent] {
				if processed[m.Seq] > 0 {
					out = append(out, fmt.Sprintf("message %d to %s is consumed and due again", m.Seq, agent))
				}
			}
		}
		for seq, n := range processed {
			if n > 1 {
				out = append(out, fmt.Sprintf("message %d was consumed %d times", seq, n))
			}
			if received[seq] != n {
				out = append(out, fmt.Sprintf("message %d has %d consumption rows and %d received entries in actor ledgers", seq, n, received[seq]))
			}
		}
	}
	return out
}

// each actor's row carries the epoch of its newest final step (0 for none),
// a fork's and an import's copies included (domain.Receiving reads it).
func finalEpochIsTheNewestFinalStep(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		for _, a := range v.Agents {
			var want int64
			for _, st := range v.Steps {
				if st.AgentID == a.ID && st.Final && st.Epoch > want {
					want = st.Epoch
				}
			}
			if a.FinalEpoch != want {
				out = append(out, fmt.Sprintf("%s: final epoch %d but its newest final step is of epoch %d", a.ID, a.FinalEpoch, want))
			}
		}
	}
	return out
}

// each actor's ledger index is 1..head with no gap and no duplicate,
// ordered received, recorded, withdrawn, sent within a commit, and equals what its
// committed steps say.
func actorLedgerIsGapless(s *Snapshot, _ Facts) []string {
	var out []string
	rank := map[domain.ActorEntryKind]int{domain.ActorReceived: 0, domain.ActorRecorded: 1, domain.ActorWithdrawn: 2, domain.ActorSent: 3}
	for _, v := range views(s) {
		rows := map[int64]domain.LedgerEntry{}
		for _, e := range v.Ledger {
			rows[e.Pos] = e
		}
		for _, a := range v.Agents {
			own := v.Own[a.ID]
			if int64(len(own)) != a.LedgerHead {
				out = append(out, fmt.Sprintf("%s: ledger head %d but %d entries", a.ID, a.LedgerHead, len(own)))
			}
			recorded := map[string]int{}
			for i, e := range own {
				if e.Index != int64(i+1) {
					out = append(out, fmt.Sprintf("%s: entry %d has index %d", a.ID, i+1, e.Index))
					break
				}
				if i > 0 {
					p := own[i-1]
					switch {
					case e.Pos <= p.Pos:
						out = append(out, fmt.Sprintf("%s: index %d at position %d does not follow index %d at %d", a.ID, e.Index, e.Pos, p.Index, p.Pos))
					case p.Epoch == e.Epoch && p.Step == e.Step && rank[e.Kind] < rank[p.Kind]:
						out = append(out, fmt.Sprintf("%s: in epoch %d step %d, a %s entry follows a %s one", a.ID, e.Epoch, e.Step, e.Kind, p.Kind))
					case (p.Epoch != e.Epoch || p.Step != e.Step) && (e.Epoch < p.Epoch || (e.Epoch == p.Epoch && e.Step < p.Step)):
						out = append(out, fmt.Sprintf("%s: index %d is epoch %d step %d, after epoch %d step %d", a.ID, e.Index, e.Epoch, e.Step, p.Epoch, p.Step))
					}
				}
				row, ok := rows[e.Pos]
				switch {
				case !ok:
					out = append(out, fmt.Sprintf("%s: index %d points at position %d, which is no row of the session", a.ID, e.Index, e.Pos))
				case row.Entry != e.Entry:
					out = append(out, fmt.Sprintf("%s: index %d is a %s entry, but position %d is a %s row", a.ID, e.Index, e.Entry, e.Pos, row.Entry))
				case e.Kind == domain.ActorRecorded && (row.Step == nil || row.Step.AgentID != a.ID || row.Step.Epoch != e.Epoch || row.Step.Step != e.Step):
					out = append(out, fmt.Sprintf("%s: recorded index %d is not its own step's row", a.ID, e.Index))
				case e.Kind == domain.ActorSent && e.Entry == "message" && row.FromAgent != a.ID:
					out = append(out, fmt.Sprintf("%s: sent index %d is a message from %q", a.ID, e.Index, row.FromAgent))
				case e.Kind == domain.ActorWithdrawn && (row.FromAgent != a.ID || row.ToAgent != a.ID):
					out = append(out, fmt.Sprintf("%s: withdrawn index %d is a message from %q to %q, not its own to itself", a.ID, e.Index, row.FromAgent, row.ToAgent))
				}
				if e.Kind == domain.ActorRecorded {
					recorded[fmt.Sprintf("%d/%d", e.Epoch, e.Step)]++
				}
			}
			for _, st := range v.Steps {
				if st.AgentID != a.ID {
					continue
				}
				if n := recorded[fmt.Sprintf("%d/%d", st.Epoch, st.Step)]; n != 1 {
					out = append(out, fmt.Sprintf("%s: step %d/%d has %d recorded entries in its ledger", a.ID, st.Epoch, st.Step, n))
				}
			}
			if back := v.Back[a.ID]; len(own) > 0 {
				want := slices.Clone(own[max(0, len(own)-3):])
				slices.Reverse(want)
				if JSON(back) != JSON(want) {
					out = append(out, fmt.Sprintf("%s: reading back from the head is not the last entries reversed", a.ID))
				}
			}
		}
	}
	return out
}

// for every binding and every emitted entry that matches it past its
// start, exactly one delivery; none for an entry no binding matches. A
// delivery is a message row no actor's step wrote (it is in no actor's own
// ledger) from the entry's source, of its type, body and time; the ledger
// does not name the binding, so deliveries are counted per entry
// signature: between the pairs that must deliver and those that may.
func deliveredExactlyOnce(s *Snapshot, f Facts) []string {
	var out []string
	for _, v := range views(s) {
		agents := agentsByID(v)
		owned := map[int64]bool{}
		lastOwn := map[string]int64{}
		for agent, own := range v.Own {
			for _, e := range own {
				owned[e.Pos] = true
				if e.Pos > lastOwn[agent] {
					lastOwn[agent] = e.Pos
				}
			}
		}
		type sig struct{ to, from, kind, body, at string }
		got := map[sig][]int64{}
		for _, e := range v.Ledger {
			if e.Entry != "message" || owned[e.Pos] || e.FromAgent == e.ToAgent || notDelivered[e.Kind] {
				continue
			}
			k := sig{e.ToAgent, e.FromAgent, e.Kind, string(Canon(e.Payload)), e.At.UTC().Format(time.RFC3339Nano)}
			got[k] = append(got[k], e.Pos)
		}
		type bound struct{ must, may int }
		want := map[sig]*bound{}
		for _, e := range v.Ledger {
			if e.Entry != "outbox" && e.Entry != domain.EntryEvent {
				continue
			}
			for _, bd := range v.Bindings {
				if bd.Target.Actor == "" {
					continue
				}
				if _, match := matchEntry(bd, e, agents); !match {
					continue
				}
				k := sig{bd.Target.Actor, e.FromAgent, e.Kind, string(Canon(e.Payload)), e.At.UTC().Format(time.RFC3339Nano)}
				w := want[k]
				if w == nil {
					w = &bound{}
					want[k] = w
				}
				w.may++
				if f.MadeClosing[bd.ID] {
					continue
				}
				start, known := f.Starts[bd.ID]
				if known && e.Pos <= start {
					continue
				}
				target := agents[bd.Target.Actor]
				alive := target != nil && target.Status != domain.AgentClosed
				if !alive && target != nil {
					closedAt, ok := f.Closed[target.ID]
					if !ok {
						closedAt = lastOwn[target.ID]
					}
					alive = e.Pos <= closedAt
				}
				if known && alive {
					w.must++
				}
			}
		}
		for k, ps := range got {
			w := want[k]
			if w == nil || len(ps) > w.may {
				may := 0
				if w != nil {
					may = w.may
				}
				out = append(out, fmt.Sprintf("%s: %d deliveries %v of %s %s from %q to %s, but only %d binding(s) match such an entry", v.Session.ID, len(ps), ps, k.kind, k.body, k.from, k.to, may))
			}
		}
		for k, w := range want {
			if n := len(got[k]); n < w.must {
				out = append(out, fmt.Sprintf("%s: %s %s from %q reached %s %d time(s); %d binding(s) must deliver it", v.Session.ID, k.kind, k.body, k.from, k.to, n, w.must))
			}
		}
		// a delivery the inbox shows names its binding and its entry, and
		// the binding matches that entry
		entries := map[int64]domain.LedgerEntry{}
		for _, e := range v.Ledger {
			if e.Entry == "outbox" || e.Entry == domain.EntryEvent {
				entries[e.Pos] = e
			}
		}
		for _, due := range v.Due {
			for _, m := range due {
				if m.Via == nil {
					continue
				}
				bd := findBinding(v.Bindings, m.Via.Binding)
				e, ok := entries[m.Via.Pos]
				switch {
				case bd == nil:
					out = append(out, fmt.Sprintf("%s: message %d names binding %s, which the session does not have", v.Session.ID, m.Seq, m.Via.Binding))
				case !ok:
					out = append(out, fmt.Sprintf("%s: message %d names entry %d, which is no outbox or event row", v.Session.ID, m.Seq, m.Via.Pos))
				case bd.Target.Actor != m.ToAgent || e.Kind != string(m.Kind) || e.FromAgent != m.FromAgent:
					out = append(out, fmt.Sprintf("%s: message %d (%s %s→%s) is not binding %s's delivery of entry %d (%s from %s)", v.Session.ID, m.Seq, m.Kind, m.FromAgent, m.ToAgent, bd.ID, e.Pos, e.Kind, e.FromAgent))
				default:
					if _, match := matchEntry(*bd, e, agents); !match {
						out = append(out, fmt.Sprintf("%s: binding %s delivered entry %d (%s from %q), which it does not match", v.Session.ID, bd.ID, e.Pos, e.Kind, e.FromAgent))
					}
				}
			}
		}
	}
	return out
}

// notDelivered are the message kinds no binding delivers in the stress
// world: what the outside posts, a boot, the kernel's terminate.
var notDelivered = map[string]bool{
	string(domain.KindBoot): true, string(domain.KindUserMsg): true, string(domain.KindClientEvent): true,
	string(domain.KindUnpark): true, string(domain.KindTerminate): true, string(domain.KindPeerMsg): true, string(domain.KindWake): true,
	string(domain.KindUndeliverable): true, // the kernel's bounce (domain.BounceOf), no binding's
}

func findBinding(bs []domain.Binding, id string) *domain.Binding {
	for i := range bs {
		if bs[i].ID == id {
			return &bs[i]
		}
	}
	return nil
}

// matchEntry is the binding rule over a ledger row (the stress test's own
// reading of it, model.md §2.6).
func matchEntry(b domain.Binding, e domain.LedgerEntry, agents map[string]*domain.Agent) (int, bool) {
	if !domain.BindingTypeMatches(b.Types, e.Kind, e.Payload) {
		return 0, false
	}
	if b.Source.Kind == domain.BindSession {
		return 0, e.FromAgent == "" && domain.FactRoleMatches(b.Source.Roles, e.Payload)
	}
	src := agents[e.FromAgent]
	if src == nil || src.ID == b.Target.Actor {
		return 0, false
	}
	path := strings.Split(strings.Trim(src.Path, "/"), "/")
	depth := 0
	switch b.Source.Kind {
	case domain.BindActor:
		i := slices.Index(path, b.Source.Actor)
		if i < 0 {
			return 0, false
		}
		depth = len(path) - 1 - i
	case domain.BindForest:
		if path[0] == b.Source.Actor {
			return 0, false
		}
		depth = len(path) - 1
	default:
		return 0, false
	}
	if depth > 0 && !b.Source.Descendants {
		return 0, false
	}
	return depth, true
}

// an actor's meter is the sum of its committed steps' counters; a
// subtree's is its own plus its descendants'; the session's the sum over
// its actors.
func meterIsTheSumOfSteps(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		if v.Session.Status == domain.SessionArchived {
			continue // its rows are in its archive; its row keeps the meter it ended with
		}
		own := map[string]domain.Meter{}
		for _, st := range v.Steps {
			if st.Meter.Get(domain.CounterSteps) != 1 {
				out = append(out, fmt.Sprintf("%s step %d/%d counts %d steps", st.AgentID, st.Epoch, st.Step, st.Meter.Get(domain.CounterSteps)))
			}
			own[st.AgentID] = own[st.AgentID].Plus(st.Meter)
		}
		var session domain.Meter
		for _, a := range v.Agents {
			if JSON(a.Meter.Clone()) != JSON(own[a.ID].Clone()) {
				out = append(out, fmt.Sprintf("%s's meter is %s; its steps add up to %s", a.ID, JSON(a.Meter), JSON(own[a.ID])))
			}
			sub := a.Meter
			for _, d := range v.Agents {
				if d.ParentID == a.ID {
					sub = sub.Plus(d.Subtree)
				}
			}
			if JSON(a.Subtree.Clone()) != JSON(sub.Clone()) {
				out = append(out, fmt.Sprintf("%s's subtree is %s; its own plus its children's subtrees is %s", a.ID, JSON(a.Subtree), JSON(sub)))
			}
			session = session.Plus(a.Meter)
		}
		if JSON(v.Session.Meter.Clone()) != JSON(session.Clone()) {
			out = append(out, fmt.Sprintf("session %s's meter is %s; its actors' add up to %s", v.Session.ID, JSON(v.Session.Meter), JSON(session)))
		}
	}
	return out
}

// a cap threshold fires once, when first reached, by the commit that
// reached it.
func capsFireOnce(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		fired := map[string]int{}
		steps := map[string][]domain.TurnStep{}
		for _, st := range v.Steps {
			steps[st.AgentID] = append(steps[st.AgentID], st)
		}
		for _, e := range v.Ledger {
			if e.Entry != domain.EntryEvent || e.Kind != domain.TypeCapReached {
				continue
			}
			r, ok := domain.CapReachedOf(e.Payload)
			if !ok || r.Turn {
				continue
			}
			// the commit that wrote it: the actor's last step before it
			var by *domain.TurnStep
			for i, st := range steps[e.FromAgent] {
				if st.Pos < e.Pos && (by == nil || st.Pos > by.Pos) {
					by = &steps[e.FromAgent][i]
				}
			}
			if by == nil {
				out = append(out, fmt.Sprintf("cap_reached at %d by %s follows no step of it", e.Pos, e.FromAgent))
				continue
			}
			added := by.Meter.Get(r.Counter)
			before := r.Spent - added
			switch {
			case r.Spent < r.At:
				out = append(out, fmt.Sprintf("cap_reached at %d: %s spent %d is below the threshold %d", e.Pos, r.Counter, r.Spent, r.At))
			case before >= r.At && r.Action != domain.CapStop:
				out = append(out, fmt.Sprintf("cap_reached at %d: %s's %s %s threshold %d was already reached (%d before the step)", e.Pos, r.Actor, r.Scope, r.Counter, r.At, before))
			case r.Action == domain.CapStop && added == 0:
				out = append(out, fmt.Sprintf("cap_reached at %d: a stop on %s held a step that added none of it", e.Pos, r.Counter))
			}
			if before < r.At {
				fired[fmt.Sprintf("%s/%s/%s/%d/%s", r.Scope, r.Actor, r.Counter, r.At, r.Action)]++
			}
		}
		for k, n := range fired {
			if n > 1 {
				out = append(out, fmt.Sprintf("session %s: threshold %s fired %d times", v.Session.ID, k, n))
			}
		}
	}
	return out
}

// a park (a stop cap's) holds the actor: after it, nothing of the actor's
// inbox is consumed but an unpark or a terminate (a turn may still end, an
// unfinished one be finished, with steps that consume nothing), and the
// first such consumption releases it, as does a terminate that reached it
// (it closes: its closing turn takes what is due).
func parkHolds(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		kinds := map[int64]string{}
		for _, e := range v.Ledger {
			if e.Entry == "message" {
				kinds[e.Seq] = e.Kind
			}
		}
		for _, e := range v.Ledger {
			if e.Entry != domain.EntryEvent || e.Kind != domain.LedgerEventPark {
				continue
			}
			var after []domain.TurnStep
			for _, st := range v.Steps {
				if st.AgentID == e.FromAgent && st.Pos > e.Pos {
					after = append(after, st)
				}
			}
			sort.Slice(after, func(i, j int) bool { return after[i].Pos < after[j].Pos })
			for _, st := range after {
				// what the step really consumed: its received entries
				var got []int64
				for _, x := range v.Own[e.FromAgent] {
					if x.Kind == domain.ActorReceived && x.Epoch == st.Epoch && x.Step == st.Step {
						got = append(got, x.Seq)
					}
				}
				if len(got) == 0 {
					continue
				}
				// a terminate to it, arrived before the step, moved it to
				// closing: its closing turn takes what is due
				released := false
				for _, m := range v.Ledger {
					if m.Entry == "message" && m.ToAgent == e.FromAgent && m.Kind == string(domain.KindTerminate) && m.Pos > e.Pos && m.Pos < st.Pos {
						released = true
					}
				}
				var held []string
				for _, seq := range got {
					switch k := kinds[seq]; k {
					case string(domain.KindUnpark), string(domain.KindTerminate):
						released = true
					default:
						held = append(held, fmt.Sprintf("%d (%s)", seq, k))
					}
				}
				if !released {
					out = append(out, fmt.Sprintf("%s was parked at %d, and epoch %d step %d consumed %v with no unpark or terminate", e.FromAgent, e.Pos, st.Epoch, st.Step, held))
				}
				break
			}
		}
	}
	return out
}

// an actor only ever sent to addresses it held.
func sentOnlyToHeld(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		agents := agentsByID(v)
		for _, a := range v.Agents {
			for _, e := range v.Own[a.ID] {
				if e.Kind != domain.ActorSent || e.Entry != "message" {
					continue
				}
				to := agents[e.To]
				if to == nil {
					out = append(out, fmt.Sprintf("%s sent %s to %s, no actor of its session", a.ID, e.Type, e.To))
					continue
				}
				if !domain.Holds(a, *to) && to.ParentID != a.ID {
					out = append(out, fmt.Sprintf("%s sent %s to %s, an address it does not hold", a.ID, e.Type, e.To))
				}
			}
		}
	}
	return out
}

// an entry addressed to one participant reaches no other: the outbox read
// keeps every entry's audience, never shows a fact, and the admission rule
// lets each participant see exactly what is addressed to it.
func whisperReachesOnlyItsAudience(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		outbox := map[int64]domain.LedgerEntry{}
		for _, e := range v.Ledger {
			if e.Entry == "outbox" {
				outbox[e.Pos] = e
			}
		}
		check := func(where string, pos int64, f domain.EntryFor) {
			if f == domain.ForNone {
				out = append(out, fmt.Sprintf("%s: %s carries entry %d addressed to no one", v.Session.ID, where, pos))
			}
			for _, p := range v.Session.Participants {
				want := f == domain.ForAll || f == domain.ForParticipant(p.ID) || f == domain.ForRole(p.Role)
				if got := f.Admits(&p, false); got != want {
					out = append(out, fmt.Sprintf("%s: entry %d for %q: participant %s (%s) admitted=%v, want %v", v.Session.ID, pos, f, p.ID, p.Role, got, want))
				}
			}
			if f != domain.ForAll && f.Admits(nil, false) {
				out = append(out, fmt.Sprintf("%s: entry %d for %q is admitted to a reader who is no participant", v.Session.ID, pos, f))
			}
		}
		for _, e := range v.Outside {
			if e.Entry != domain.OutsideEmitted {
				continue
			}
			check("the outbox read", e.Pos, e.For)
			if _, ok := outbox[e.Pos]; !ok {
				out = append(out, fmt.Sprintf("%s: the outbox read shows %d, which is no outbox row", v.Session.ID, e.Pos))
			}
		}
		for _, e := range v.Backlog {
			check("the stream backlog", e.Pos, e.For)
		}
	}
	return out
}

// every end of a session whose app uses modules has, for each module, its
// lifecycle call owed or acknowledged, never neither: a closed session its
// session_closed, a fork its session_forked, an archived or purged session
// its session_deleted (which supersedes the others).
func lifecycleCallsOwedOrAcked(s *Snapshot, f Facts) []string {
	owed := map[string]bool{}
	for _, c := range s.Owed {
		owed[lifecycleKey(c)] = true
	}
	var out []string
	due := func(session string, modules []string, call string) {
		for _, m := range modules {
			k := session + "|" + m + "|" + call
			if !owed[k] && !f.Acked[k] {
				out = append(out, fmt.Sprintf("%s: its %s to module %s is neither owed nor acknowledged", session, call, m))
			}
		}
	}
	for _, v := range views(s) {
		modules := usesOf(v.Session)
		switch v.Session.Status {
		case domain.SessionArchived:
			due(v.Session.ID, modules, domain.ModuleSessionDeleted)
			continue
		case domain.SessionClosed:
			due(v.Session.ID, modules, domain.ModuleSessionClosed)
		}
		if v.Session.ForkedFrom != nil {
			due(v.Session.ID, modules, domain.ModuleSessionForked)
		}
	}
	ids := make([]string, 0, len(f.Purged))
	for id := range f.Purged {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if v, ok := s.Sessions[id]; ok && v == nil {
			due(id, f.Purged[id], domain.ModuleSessionDeleted)
		}
	}
	return out
}

// a deleted session's agents read not_found.
func goneIsGone(s *Snapshot, _ Facts) []string {
	var out []string
	for agent, code := range s.Gone {
		if code != "not_found.agent/not_found.agent" {
			out = append(out, fmt.Sprintf("agent %s of a deleted session still reads (GetAgent/PeekDue: %s)", agent, code))
		}
	}
	return out
}

// Quiescent is the liveness check after the drain: no live actor has a due
// message it could be handed (a parked one keeps what its park holds), no
// turn is unfinished but a parked actor's (a cap's stop cut it, and only
// its unpark resumes it), nothing closing is stuck: no actor is closing
// with nothing due and no turn to finish (nothing would ever claim it
// again: its terminate was consumed by a turn that did not close it), and
// no session is running or closing once every actor of it is closed (a
// fork of closed actors is born closed).
func Quiescent(s *Snapshot, now time.Time) []Violation {
	var out []Violation
	for _, v := range views(s) {
		newest := map[string]domain.TurnStep{} // each actor's newest step, whichever epoch
		for _, st := range v.Steps {
			if cur, ok := newest[st.AgentID]; !ok || st.Pos > cur.Pos {
				newest[st.AgentID] = st
			}
		}
		open := 0
		for _, a := range v.Agents {
			if a.Status == domain.AgentClosed {
				continue
			}
			open++
			due := v.Due[a.ID]
			if len(due) > 0 && !domain.ParkHolds(a, due) {
				var kinds []string
				for _, m := range due {
					kinds = append(kinds, string(m.Kind))
				}
				out = append(out, Violation{"Liveness", fmt.Sprintf("%s (%s) still has due messages %v at quiescence", a.ID, a.Status, kinds)})
			}
			st, ok := newest[a.ID]
			if ok && !st.Final && a.Status != domain.AgentParked {
				out = append(out, Violation{"Liveness", fmt.Sprintf("%s's turn (newest step: epoch %d step %d) is unfinished at quiescence", a.ID, st.Epoch, st.Step)})
			}
			if v.Session.Status == domain.SessionClosing && a.Status != domain.AgentClosing {
				out = append(out, Violation{"ClosingCloses", fmt.Sprintf("%s is %s in closing session %s: the session's terminate did not reach it", a.ID, a.Status, v.Session.ID)})
			}
			if a.Status == domain.AgentClosing && len(due) == 0 && (!ok || st.Final) {
				out = append(out, Violation{"ClosingCloses", fmt.Sprintf("%s is closing with nothing due and no turn to finish (lease %q): nothing will claim it to close", a.ID, a.LeaseHolder)})
			}
		}
		// a session closes with its last actor, and a fork is born in the
		// state its actors put it in: none is left running or closing with
		// every actor closed (a session with no actor row yet is not one)
		if open == 0 && len(v.Agents) > 0 && (v.Session.Status == domain.SessionClosing || v.Session.Status == domain.SessionRunning) {
			out = append(out, Violation{"ClosingCloses", fmt.Sprintf("session %s is %s with every actor closed", v.Session.ID, v.Session.Status)})
		}
		out = append(out, spawnsAfterATerminate(v)...)
	}
	return out
}

// spawnsAfterATerminate: a child an actor spawned after a terminate to it
// (its subtree's, its session's, its own) reached it is closed too: the
// terminate reaches what a closing actor spawns.
func spawnsAfterATerminate(v *SessionView) []Violation {
	agents := agentsByID(v)
	// actor -> the position of its first terminate that moved it to closing:
	// the kernel's own (from itself) or a parent's, the @session holder's or
	// a root's that ends its session (domain.MayTerminate), written in this session (a fork's copied row is
	// its origin's: the copy may be running, fork.go)
	terminated := map[string]int64{}
	for _, e := range v.Ledger {
		if e.Entry != "message" || e.Kind != string(domain.KindTerminate) || e.OriginPos != 0 {
			continue
		}
		to, from := agents[e.ToAgent], agents[e.FromAgent]
		kernels := e.FromAgent == e.ToAgent || (to != nil && from != nil && domain.MayTerminate(*from, *to))
		if _, ok := terminated[e.ToAgent]; !ok && kernels {
			terminated[e.ToAgent] = e.Pos
		}
	}
	var out []Violation
	for _, e := range v.Ledger {
		if e.Entry != domain.EntryEvent || e.Kind != domain.LedgerEventSpawn || e.OriginPos != 0 {
			continue
		}
		at, ok := terminated[e.FromAgent]
		if !ok || at > e.Pos {
			continue
		}
		var p struct {
			Child string `json:"child"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		if c := agents[p.Child]; c != nil && c.Status != domain.AgentClosed {
			out = append(out, Violation{"ClosingCloses", fmt.Sprintf("%s spawned %s at %d, after its terminate at %d, and %s is %s", e.FromAgent, p.Child, e.Pos, at, p.Child, c.Status)})
		}
	}
	return out
}

// forkChecks: a fork equals its origin up to the fork position and leaves
// the origin as it was but for the fork fact.
func forkChecks(op Op, before, after *Snapshot) []Violation {
	var out []Violation
	add := func(format string, args ...any) {
		out = append(out, Violation{Invariant: "ForkCopiesItsOrigin", Detail: fmt.Sprintf(format, args...)})
	}
	origin, was := after.Sessions[op.Fork.From], before.Sessions[op.Fork.From]
	fork := after.Sessions[op.Fork.NewID]
	if origin == nil || was == nil || fork == nil {
		add("the fork %s of %s reads as missing", op.Fork.NewID, op.Fork.From)
		return out
	}
	// the origin: the same, and one fork fact more
	if len(origin.Ledger) != len(was.Ledger)+1 {
		add("forking %s changed its ledger from %d rows to %d", op.Fork.From, len(was.Ledger), len(origin.Ledger))
	} else if JSON(origin.Ledger[:len(was.Ledger)]) != JSON(was.Ledger) || origin.Ledger[len(was.Ledger)].Kind != domain.LedgerEventFork {
		add("forking %s changed its ledger beyond the fork fact\n%s", op.Fork.From, Diff(JSON(was.Ledger), JSON(origin.Ledger), 30))
	}
	if JSON(origin.Agents) != JSON(was.Agents) {
		add("forking %s changed its actors\n%s", op.Fork.From, Diff(JSON(was.Agents), JSON(origin.Agents), 30))
	}
	// the fork: every copied row is the origin's row at its origin position
	rows := map[int64]domain.LedgerEntry{}
	for _, e := range was.Ledger {
		rows[e.Pos] = e
	}
	// and keeps its flag: the origin's writes up to the fork position are
	// the fork's, whole (a fork is taken at a write's end, so the origin's
	// row there is one)
	ids := op.Fork.AgentIDs
	if o, ok := rows[op.Fork.At]; ok && !o.ForkPoint {
		add("the fork %s was taken at %d, a row of %s that ends no write", op.Fork.NewID, op.Fork.At, op.Fork.From)
	}
	copiedRows := 0
	for _, e := range fork.Ledger {
		if e.OriginPos == 0 {
			if e.ForkPoint {
				add("fork row %d (%s %s) is no copy, yet ends a write", e.Pos, e.Entry, e.Kind)
			}
			continue
		}
		copiedRows++
		o, ok := rows[e.OriginPos]
		switch {
		case !ok:
			add("fork row %d claims origin position %d, which is no row of %s", e.Pos, e.OriginPos, op.Fork.From)
		case e.OriginPos > op.Fork.At:
			add("fork row %d copies origin position %d, past the fork position %d", e.Pos, e.OriginPos, op.Fork.At)
		case o.Entry != e.Entry || o.Kind != e.Kind:
			add("fork row %d (%s %s) copies origin %d, a %s %s", e.Pos, e.Entry, e.Kind, e.OriginPos, o.Entry, o.Kind)
		case e.Entry != domain.EntryStep && e.Kind != domain.LedgerEventFork && string(Canon(domain.RekeyJSON(o.Payload, ids))) != string(Canon(e.Payload)):
			add("fork row %d's payload differs from origin %d's: %s vs %s", e.Pos, e.OriginPos, e.Payload, o.Payload)
		case o.ForkPoint != e.ForkPoint:
			add("fork row %d copies origin %d, which ends a write: %v, and does not keep it", e.Pos, e.OriginPos, o.ForkPoint)
		}
	}
	// every row up to the fork position is copied
	upTo := 0
	for _, e := range was.Ledger {
		if e.Pos <= op.Fork.At {
			upTo++
		}
	}
	if copiedRows != upTo {
		add("the fork %s at %d copies %d rows of the %d at or before it", op.Fork.NewID, op.Fork.At, copiedRows, upTo)
	}
	// the close rule: a copy is closed exactly when its origin's close is
	// at or before the fork position, and then its own close is a
	// position of the fork, before every copied row the origin's close
	// preceded
	copies := map[string]domain.Agent{}
	for _, a := range fork.Agents {
		copies[a.ID] = a
	}
	for _, o := range was.Agents {
		c, ok := copies[ids[o.ID]]
		if !ok {
			continue
		}
		closedThen := o.ClosedPos > 0 && o.ClosedPos <= op.Fork.At
		if closedThen != (c.Status == domain.AgentClosed) || closedThen != (c.ClosedPos > 0) {
			add("%s closed at %d (status %s); the fork at %d has its copy %s %s, closed at %d", o.ID, o.ClosedPos, o.Status, op.Fork.At, c.ID, c.Status, c.ClosedPos)
			continue
		}
		if !closedThen {
			continue
		}
		for _, e := range fork.Ledger {
			if e.OriginPos == 0 {
				continue
			}
			if (e.OriginPos < o.ClosedPos) != (e.Pos < c.ClosedPos) {
				add("%s's close at %d and the row at %d are ordered otherwise in the fork (%d, %d)", o.ID, o.ClosedPos, e.OriginPos, c.ClosedPos, e.Pos)
				break
			}
		}
	}
	// born in the state its actors put it in: closed, with one outcome,
	// exactly when it has an actor and every one is closed
	bornClosed := len(fork.Agents) > 0
	for _, a := range fork.Agents {
		if a.Status != domain.AgentClosed {
			bornClosed = false
		}
	}
	if bornClosed != (fork.Session.Status == domain.SessionClosed) {
		add("the fork %s of %d actors (every one closed: %v) is born %s", op.Fork.NewID, len(fork.Agents), bornClosed, fork.Session.Status)
	}
	if bornClosed {
		outcomes := 0
		for _, e := range fork.Ledger {
			if e.Entry == "outbox" && e.Kind == domain.KindOutcome {
				outcomes++
			}
		}
		if outcomes != 1 {
			add("the fork %s is born closed with %d outcomes", op.Fork.NewID, outcomes)
		}
	}
	return out
}

// ConsistencyInvariant is the in-node consistency checker's checks over
// the snapshot's sessions (docs/2026-12-16-design-consistency-checker.md): positions in
// order and not past the head, dense session steps, and every counter what
// the steps add up to (domain.CheckSnapshot over each session's rows). A
// finding of severity error is a violation; a warning is not. It is not in
// Invariants(): Check adds it when Facts.Consistency is set.
func ConsistencyInvariant() Invariant {
	return Invariant{"ConsistencyChecksHold", consistencyChecksHold}
}

func consistencyChecksHold(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		if v.Session.Status == domain.SessionArchived {
			continue // its rows are in its archive file: the archive's round trip is read through domain.SnapshotOfArchive
		}
		snap := domain.SessionSnapshot{Session: v.Session, Agents: v.Agents, Head: v.Head, Entries: v.Ledger, Bindings: v.Bindings}
		found, err := domain.CheckSnapshot(context.Background(), snap, &domain.CheckAcc{}, true, nil)
		if err != nil {
			out = append(out, fmt.Sprintf("%s: the check could not run: %v", v.Session.ID, err))
			continue
		}
		for _, f := range found {
			if f.Severity == domain.CheckSeverityError {
				out = append(out, fmt.Sprintf("%s: %s %s: %s", v.Session.ID, f.Actor, f.What, f.Detail))
			}
		}
	}
	return out
}
