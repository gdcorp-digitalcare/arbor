package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"sync"
)

// The meter (docs/2026-10-04-design-kernel.md §7; docs/core-model.md "Limits"): named
// counters a step adds to (Step.Meter), summed exactly in the commit on the
// actor's row (its own), on every ancestor's row (its subtree, itself
// included) and on the session's row, and held to caps the kernel evaluates
// in the same commit. The kernel does not know what a counter means; it
// counts one itself, CounterSteps. The producers own the rest: the cost
// counters are cost.go's (CounterCostMicros, ...), next to the cost record
// the model gateway, the pricers and the hosts produce.

// CounterSteps is the kernel's own counter: every committed step adds 1.
const CounterSteps = "steps"

// KernelCounters are the counters the kernel adds itself in every commit
// (CounterSteps alone): a step's own meter never names one
// (CheckCommitShape), since the commit adds it and a number derived from it
// (TurnStep.SessionStep) must be the same in every store.
func KernelCounters() []string { return []string{CounterSteps} }

// Meter is a set of named counters. A missing counter is 0; a stored meter
// keeps no zero entries.
type Meter map[string]int64

// Get is a counter's value (0 when absent).
func (m Meter) Get(counter string) int64 { return m[counter] }

// Clone is a copy without the zero entries; nil for an empty meter.
func (m Meter) Clone() Meter {
	var out Meter
	for k, v := range m {
		if v == 0 {
			continue
		}
		if out == nil {
			out = Meter{}
		}
		out[k] = v
	}
	return out
}

// Plus is m with o added, a new meter without zero entries; nil when both
// are empty.
func (m Meter) Plus(o Meter) Meter {
	out := m.Clone()
	for k, v := range o {
		if v == 0 {
			continue
		}
		if out == nil {
			out = Meter{}
		}
		out[k] += v
		if out[k] == 0 {
			delete(out, k)
		}
	}
	return out
}

// Counters are the meter's counter names, sorted.
func (m Meter) Counters() []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v != 0 {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// MergeMeters is a plus b, nil when both are empty.
func MergeMeters(a, b Meter) Meter { return a.Plus(b) }

// Committed is what a commit of s adds to the sums: the step's own counters
// and the kernel's CounterSteps.
func (s Step) Committed() Meter { return s.Meter.Plus(Meter{CounterSteps: 1}) }

// CapScope is what a cap counts.
type CapScope string

const (
	CapActor   CapScope = "actor"   // the actor alone: its own row's meter
	CapSubtree CapScope = "subtree" // the actor and its descendants: its row's subtree sums
	CapSession CapScope = "session" // the whole forest: the session row's meter
)

// CapAction is what reaching a threshold does.
type CapAction string

const (
	// CapNotify emits cap_reached on the actor's outbox (to no participant: its
	// parent hears through the spawn binding) and shows in the meter view.
	// It refuses nothing.
	CapNotify CapAction = "notify"
	// CapRefuse refuses, from then on, any recorded call that declares the
	// counter (MeterView.Allows), before it runs. Other steps go on.
	CapRefuse CapAction = "refuse"
	// CapStop ends the turn after the step that reached it and holds the
	// actor (parked, reason cap_reached) until the cap is raised or an
	// operator unparks it; it also refuses like CapRefuse.
	CapStop CapAction = "stop"
	// CapTell is a session cap's notify that is also told: the commit that
	// reaches it writes the cap_reached fact and sends the same body to the
	// session's entry root (a kernel notice in its inbox, while the root is
	// live). It refuses nothing. The steps cap's first line (StepsConfig).
	CapTell CapAction = "tell"
)

// Threshold is one line on a cap.
type Threshold struct {
	At     int64     `json:"at" arbor:"required"`
	Action CapAction `json:"action" arbor:"required"`
}

// Cap holds one counter to thresholds at one scope. A soft cap with a hard
// stop behind it is two thresholds on one cap.
type Cap struct {
	Counter    string      `json:"counter" arbor:"required"`
	Scope      CapScope    `json:"scope" arbor:"required"`
	Thresholds []Threshold `json:"thresholds" arbor:"required"`
}

// Validate checks a cap's shape (field names are under prefix).
func (c Cap) Validate(prefix string) []Detail {
	var out []Detail
	if c.Counter == "" {
		out = append(out, FieldDetail(prefix+".counter", "required", "a cap names the counter it holds"))
	}
	switch c.Scope {
	case CapActor, CapSubtree, CapSession:
	default:
		out = append(out, FieldDetail(prefix+".scope", "unknown_value", fmt.Sprintf("unknown scope %q; want actor, subtree or session", c.Scope)))
	}
	if len(c.Thresholds) == 0 {
		out = append(out, FieldDetail(prefix+".thresholds", "required", "a cap has one threshold or more"))
	}
	for i, t := range c.Thresholds {
		p := fmt.Sprintf("%s.thresholds[%d]", prefix, i)
		if t.At <= 0 {
			out = append(out, FieldDetail(p+".at", "range", "a threshold is a positive count"))
		}
		switch t.Action {
		case CapNotify, CapRefuse, CapStop:
		case CapTell:
			if c.Scope != CapSession && c.Scope != "" {
				out = append(out, FieldDetail(p+".action", "range", "tell is a session cap's: it tells the session's entry root"))
			}
		default:
			out = append(out, FieldDetail(p+".action", "unknown_value", fmt.Sprintf("unknown action %q; want notify, tell, refuse or stop", t.Action)))
		}
	}
	return out
}

// ValidateCaps checks caps for a row: an actor's row takes actor and
// subtree caps, a session's session caps.
func ValidateCaps(caps []Cap, session bool, prefix string) error {
	var details []Detail
	for i, c := range caps {
		p := fmt.Sprintf("%s[%d]", prefix, i)
		details = append(details, c.Validate(p)...)
		if c.Scope == "" {
			continue
		}
		if session != (c.Scope == CapSession) {
			want := "actor or subtree"
			if session {
				want = "session"
			}
			details = append(details, FieldDetail(p+".scope", "range", fmt.Sprintf("a %s cap does not belong here; want %s", c.Scope, want)))
		}
	}
	if len(details) > 0 {
		return Invalid("invalid caps", details...)
	}
	return nil
}

// CloneCaps is a deep copy.
func CloneCaps(caps []Cap) []Cap {
	if caps == nil {
		return nil
	}
	out := make([]Cap, len(caps))
	for i, c := range caps {
		c.Thresholds = slices.Clone(c.Thresholds)
		out[i] = c
	}
	return out
}

// CapsOf is the caps among caps of one scope.
func CapsOf(caps []Cap, scope CapScope) []Cap {
	var out []Cap
	for _, c := range caps {
		if c.Scope == scope {
			out = append(out, c)
		}
	}
	return out
}

// TypeCapReached is the kernel's entry when a threshold is reached: on the
// committing actor's outbox, addressed to no participant (ToNoOne), so its
// parent hears through the spawn binding (DefaultReportTypes) and any
// listener may bind it.
const TypeCapReached = "cap_reached"

// ParkReasonCapReached is the park reason of an actor a stop threshold
// holds (Park.Reason).
const ParkReasonCapReached = "cap_reached"

// CodeCapStopped refuses a commit on an actor a stop holds, in the epoch
// whose commit parked it (CheckNotCut): that commit was the turn's cut
// (docs/model.md §2.7), and nothing more of the turn is written until an
// unpark resumes it at a new epoch.
const CodeCapStopped = "conflict.cap_stopped"

// CheckNotCut is the commit's check that a stop's cut holds: a commit of
// step on a parked actor, when its epoch has already committed a step
// (step > 1, once the step order is checked), is refused. Every park but a
// stop's is a final step, after which the store refuses the epoch's next
// commit as turn_final; so an actor that is parked with its epoch still open
// is one a stop's crossing commit parked in this epoch, and the commit is
// its turn going on past the cut. A claim of a parked actor (an unpark, a
// terminate's close) starts a new epoch, whose first commit carries the
// unpark or the close and is not refused. Every store applies it after the
// step order's check; the crossing commit itself is never refused (the
// actor is not parked before it).
func CheckNotCut(a Agent, step int) error {
	if a.Status == AgentParked && step > 1 {
		return Conflict(CodeCapStopped, fmt.Sprintf("agent %q is held by a cap's stop: the epoch's commit that parked it was the turn's last", a.ID)).WithRetryable(false)
	}
	return nil
}

// CapReached is a cap_reached entry's body: which counter, whose cap at
// which scope (Actor is the cap's actor, "" for the session's), the
// threshold and its action, and the sum when the commit reached it.
type CapReached struct {
	Counter string    `json:"counter"`
	Scope   CapScope  `json:"scope"`
	Actor   string    `json:"actor,omitempty"`
	At      int64     `json:"at"`
	Spent   int64     `json:"spent"`
	Action  CapAction `json:"action"`
	// Turn marks the runtime's per-turn step limit (the wake policy's
	// max_steps, expressed as a cap on CounterSteps): the turn was ended,
	// the actor is not held.
	Turn bool `json:"turn,omitempty"`
}

// CapReachedSend is the entry's send.
func CapReachedSend(r CapReached) Send {
	body, _ := json.Marshal(r)
	return Send{To: ToNoOne, Type: TypeCapReached, Body: body}
}

// CapReachedOf reads a cap_reached body; ok is false for anything else.
func CapReachedOf(raw json.RawMessage) (CapReached, bool) {
	var r CapReached
	if json.Unmarshal(raw, &r) != nil || r.Counter == "" {
		return CapReached{}, false
	}
	return r, true
}

// MeterScope is one scope's sums and caps as a commit evaluates them: the
// actor's own (its row's meter and actor caps), a subtree (an actor's
// subtree sums and subtree caps; the committing actor's, then each
// ancestor's, nearest first), the session's.
type MeterScope struct {
	Scope CapScope
	Actor string // the row's actor; "" for the session
	Spent Meter
	Caps  []Cap // of Scope only
}

// MeterScopes are the scopes a commit by a evaluates, in the kernel's order:
// a's actor caps, a's subtree, each ancestor's subtree nearest first, the
// session. ancestors are a's, nearest first (its parent, then the parent's
// parent, ...).
func MeterScopes(a Agent, ancestors []Agent, s Session) []MeterScope {
	out := []MeterScope{{Scope: CapActor, Actor: a.ID, Spent: a.Meter, Caps: CapsOf(a.Caps, CapActor)},
		{Scope: CapSubtree, Actor: a.ID, Spent: a.Subtree, Caps: CapsOf(a.Caps, CapSubtree)}}
	for _, x := range ancestors {
		out = append(out, MeterScope{Scope: CapSubtree, Actor: x.ID, Spent: x.Subtree, Caps: CapsOf(x.Caps, CapSubtree)})
	}
	return append(out, MeterScope{Scope: CapSession, Spent: s.Meter, Caps: CapsOf(s.Caps, CapSession)})
}

// AncestorIDs are the ids on an actor's path above it, nearest first.
func AncestorIDs(a Agent) []string {
	parts := splitPath(a.Path)
	var out []string
	for i := len(parts) - 2; i >= 0; i-- {
		out = append(out, parts[i])
	}
	return out
}

func splitPath(p string) []string {
	var out []string
	start := -1
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			if start >= 0 && i > start {
				out = append(out, p[start:i])
			}
			start = i + 1
		}
	}
	return out
}

// Crossings is what adding added to scopes reaches, in the kernel's order
// (scope, then cap, then threshold): every threshold the sum crosses
// (before < At <= after), and the stop thresholds that hold the committing
// actor (a stop whose At the sum reaches with this commit adding to its
// counter, newly or not: a hard cutoff keeps holding whoever spends past
// it). Every store applies the same rule; the order is the order the
// cap_reached entries are written in.
func Crossings(scopes []MeterScope, added Meter) (reached, stops []CapReached) {
	for _, sc := range scopes {
		for _, c := range sc.Caps {
			add := added.Get(c.Counter)
			before := sc.Spent.Get(c.Counter)
			after := before + add
			for _, t := range c.Thresholds {
				r := CapReached{Counter: c.Counter, Scope: sc.Scope, Actor: sc.Actor, At: t.At, Spent: after, Action: t.Action}
				if before < t.At && after >= t.At {
					reached = append(reached, r)
				}
				if t.Action == CapStop && add > 0 && after >= t.At {
					stops = append(stops, r)
				}
			}
		}
	}
	return reached, stops
}

// HoldSends are what a commit writes for its crossings, after its own
// sends: one cap_reached per threshold reached (a tell's followed by the
// same body sent to tellTo, the session's entry root when it is live, ""
// for none), then, when a stop holds an actor that is not already held, a
// cap_reached for each stop not newly reached (the parent hears why) and
// the park's published fact. held says the commit parks the actor: its
// resulting status (the step's, else the row's) is running or initializing
// and a stop applies.
func HoldSends(reached, stops []CapReached, status AgentStatus, step int, tellTo string) (sends []Send, held bool) {
	for _, r := range reached {
		sends = append(sends, CapReachedSend(r))
		if r.Action == CapTell && tellTo != "" {
			told := CapReachedSend(r)
			told.To = Address(tellTo)
			sends = append(sends, told)
		}
	}
	if len(stops) == 0 || (status != AgentRunning && status != AgentInitializing) {
		return sends, false
	}
	for _, s := range stops {
		if !slices.Contains(reached, s) {
			sends = append(sends, CapReachedSend(s))
		}
	}
	first := stops[0]
	park, _ := json.Marshal(map[string]any{"reason": ParkReasonCapReached, "step": step,
		"error": fmt.Sprintf("the %s cap on %s was reached", first.Scope, first.Counter)})
	return append(sends, Send{To: ToNoOne, Type: LedgerEventPark, Body: park}), true
}

// CodeCapRefused is a recorded call refused before it ran: a counter it
// declares is at a refuse or stop threshold (MeterView.Allows).
const CodeCapRefused = "conflict.cap_refused"

// MeterView is the meter as an activation sees it (Activation.Meter): the
// sums and caps of every scope the actor's commits count in, as read at
// the claim, plus what the turn has staged since (Add). It is the kernel's
// answer to "may this recorded call run" (Allows); other actors spend
// beside it, so a refusal can come one call late (overspend is bounded by
// what one call costs). A nil view allows everything.
type MeterView struct {
	mu     sync.Mutex
	scopes []MeterScope
}

// NewMeterView is the view of a's scopes (MeterScopes) at the claim.
func NewMeterView(a Agent, ancestors []Agent, s Session) *MeterView {
	sc := MeterScopes(a, ancestors, s)
	for i := range sc {
		sc[i].Spent = sc[i].Spent.Clone()
		sc[i].Caps = CloneCaps(sc[i].Caps)
	}
	return &MeterView{scopes: sc}
}

// Add counts what the turn staged: it adds to every scope, all of which
// contain this actor.
func (v *MeterView) Add(m Meter) {
	if v == nil || len(m) == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.scopes {
		v.scopes[i].Spent = v.scopes[i].Spent.Plus(m)
	}
}

// Spent is the sum of counter at a scope: the actor's own, its subtree, or
// the session's.
func (v *MeterView) Spent(scope CapScope, counter string) int64 {
	if v == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, sc := range v.scopes {
		if sc.Scope == scope {
			return sc.Spent.Get(counter) // the first subtree is the actor's own
		}
	}
	return 0
}

// Scopes is a copy of the scopes, with their sums as the turn sees them.
func (v *MeterView) Scopes() []MeterScope {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]MeterScope, len(v.scopes))
	for i, sc := range v.scopes {
		sc.Spent = sc.Spent.Clone()
		sc.Caps = CloneCaps(sc.Caps)
		out[i] = sc
	}
	return out
}

// Reached is every threshold the sums have reached: what notify flags.
func (v *MeterView) Reached() []CapReached {
	var out []CapReached
	for _, sc := range v.Scopes() {
		for _, c := range sc.Caps {
			spent := sc.Spent.Get(c.Counter)
			for _, t := range c.Thresholds {
				if spent >= t.At {
					out = append(out, CapReached{Counter: c.Counter, Scope: sc.Scope, Actor: sc.Actor, At: t.At, Spent: spent, Action: t.Action})
				}
			}
		}
	}
	return out
}

// Allows says a recorded call that declares counters may run: nil, or
// conflict.cap_refused naming the first refuse or stop threshold one of
// them has reached.
func (v *MeterView) Allows(counters ...string) error {
	for _, r := range v.Reached() {
		if (r.Action == CapRefuse || r.Action == CapStop) && slices.Contains(counters, r.Counter) {
			where := "the session's"
			if r.Actor != "" {
				where = fmt.Sprintf("%s's %s", r.Actor, r.Scope)
			}
			return Conflict(CodeCapRefused, fmt.Sprintf("%s has reached %s cap (%d of %d): the call is refused", r.Counter, where, r.Spent, r.At)).WithRetryable(false)
		}
	}
	return nil
}

// Headroom is how much of counter the tightest refuse or stop threshold
// still allows (0 once one is reached); ok is false when none applies.
func (v *MeterView) Headroom(counter string) (int64, bool) {
	var head int64
	ok := false
	for _, sc := range v.Scopes() {
		spent := sc.Spent.Get(counter)
		for _, c := range sc.Caps {
			if c.Counter != counter {
				continue
			}
			for _, t := range c.Thresholds {
				if t.Action != CapRefuse && t.Action != CapStop {
					continue
				}
				h := max(t.At-spent, 0)
				if !ok || h < head {
					head, ok = h, true
				}
			}
		}
	}
	return head, ok
}

// MayStop says committing added could reach a stop threshold: one applies
// to a counter added touches. The runtime reads the row back after such a
// commit to learn whether the kernel held the actor.
func (v *MeterView) MayStop(added Meter) bool {
	for _, sc := range v.Scopes() {
		for _, c := range sc.Caps {
			if added.Get(c.Counter) == 0 {
				continue
			}
			for _, t := range c.Thresholds {
				if t.Action == CapStop {
					return true
				}
			}
		}
	}
	return false
}
