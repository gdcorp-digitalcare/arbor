package check

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Side is what a session's reading gives the checks: its actors with their
// forest places, the steps past the point in canonical form, in position
// order (each with its meter), and the entry root's place, the subject a
// check without an actor reads.
type Side struct {
	Entry  string
	Actors []Actor
	Steps  []domain.CanonicalStep
}

// Actor is one actor of a side: its id (the steps' AgentID), its place in
// the forest (domain.ForestPlaces), its name and definition (the agent
// name of its URN), its parent's id and the state it ended with.
type Actor struct {
	ID         string
	Place      string
	Name       string
	Definition string
	Parent     string
	State      json.RawMessage
	// Past says the actor took a step past the window it is read for
	// (WindowSide): the state it holds now is not the one the window
	// ended with, and a state check of it is na.
	Past bool
}

// SideOf reads a session for its checks from a snapshot read with its
// ledger (domain.SnapshotQuery{Ledger: true}; with Outside too, an outbox
// entry's audience) at the session's head, the rows compare reads. The
// point is where the steps judged start: on a fork, a position of its
// origin's ledger (its ForkedFrom.At reads what the fork did itself), as
// compare reads a fork against its origin; on any other session, one of
// its own (0: every step).
func SideOf(snap domain.SessionSnapshot, point int64) Side {
	places := domain.ForestPlaces(snap.Agents)
	side := Side{Entry: places[snap.Session.EntryAgent]}
	for _, a := range snap.Agents {
		side.Actors = append(side.Actors, Actor{ID: a.ID, Place: places[a.ID], Name: a.Name, Definition: a.Template(), Parent: a.ParentID, State: a.State})
		if side.Entry == "" && a.ParentID == "" {
			side.Entry = places[a.ID]
		}
	}
	side.Steps = domain.CanonicalSteps(snap, domain.PastPoint(point, snap.Session.ForkedFrom != nil))
	return side
}

// WindowSide reads a session for checks against a window of its ledger
// (docs/2026-11-08-design-eval-v2.md §4: an eval's checks read the window only): the
// steps from from to to, both in it, its subject the actor of id subject
// (the window's own; "" the entry root, as a whole session's window reads
// it). The snapshot is read with its ledger (domain.SnapshotQuery{Ledger:
// true}; with Outside too, an outbox entry's audience). An actor's state
// is the one it holds now: an actor that stepped past the window is Past.
func WindowSide(snap domain.SessionSnapshot, from, to int64, subject string) Side {
	places := domain.ForestPlaces(snap.Agents)
	past := map[string]bool{}
	for _, e := range snap.Entries {
		if e.Entry == domain.EntryStep && e.Step != nil && e.Pos > to {
			past[e.Step.AgentID] = true
		}
	}
	side := Side{Entry: places[snap.Session.EntryAgent]}
	if subject != "" {
		side.Entry = places[subject]
	}
	for _, a := range snap.Agents {
		side.Actors = append(side.Actors, Actor{ID: a.ID, Place: places[a.ID], Name: a.Name, Definition: a.Template(), Parent: a.ParentID, State: a.State, Past: past[a.ID]})
		if side.Entry == "" && a.ParentID == "" {
			side.Entry = places[a.ID]
		}
	}
	side.Steps = domain.CanonicalSteps(snap, func(e domain.LedgerEntry) bool { return e.Pos >= from && e.Pos <= to })
	return side
}

// Status is a verdict's outcome.
type Status string

const (
	Pass Status = "pass"
	Fail Status = "fail"
	// NA is a check whose actor, or whose slot's material, does not exist
	// past the point: an actor that never stepped, no baseline.
	NA Status = "na"
)

// Verdict is one check's outcome: its name, its slot, the status, the
// step it was judged on (the scoped actor's n-th step past the point, 1
// first, and that step's ledger position; 0 for the meter and for na) and
// why. Expected is what the check asked for and Seen what it found on
// that step (the state's value, the meter's sum, what the step consumed,
// recorded or sent), each a line of text for a person; a check that could
// not be judged (na) has no Seen.
type Verdict struct {
	Name     string `json:"name"`
	Slot     string `json:"slot"`
	Status   Status `json:"status"`
	Step     int    `json:"step"`
	Pos      int64  `json:"pos,omitempty"`
	Reason   string `json:"reason"`
	Expected string `json:"expected,omitempty"`
	Seen     string `json:"seen,omitempty"`
}

// Summary counts verdicts.
type Summary struct {
	Pass int `json:"pass"`
	Fail int `json:"fail"`
	NA   int `json:"na"`
}

// OK says no verdict failed.
func (s Summary) OK() bool { return s.Fail == 0 }

// Summarize counts the verdicts by status.
func Summarize(verdicts []Verdict) Summary {
	var s Summary
	for _, v := range verdicts {
		switch v.Status {
		case Pass:
			s.Pass++
		case Fail:
			s.Fail++
		default:
			s.NA++
		}
	}
	return s
}

// Evaluate judges each check against the replay's side, and a state hash
// against the baseline's (nil: there is none, and such a check is na). A
// check passes on the first of its actor's steps past the point that holds
// what it says, and fails on the last when none does; Not inverts pass and
// fail, never na. A recovered check reads Not itself: the actor never
// faulted.
func Evaluate(checks []Check, replay Side, baseline *Side) []Verdict {
	out := make([]Verdict, 0, len(checks))
	for _, c := range checks {
		v := evaluate(c, replay, baseline)
		v.Slot = c.Slot
		v.Expected = expectedOf(c, replay, baseline)
		if v.Name = c.Name; v.Name == "" {
			v.Name = c.Label()
		}
		if c.Not && v.Status != NA && c.Slot != SlotRecovered {
			if v.Status == Pass {
				v.Status = Fail
			} else {
				v.Status = Pass
			}
			v.Reason = "not: " + v.Reason
		}
		out = append(out, v)
	}
	return out
}

// judged is one of the scoped actor's steps, with its order.
type judged struct {
	n    int
	step domain.CanonicalStep
}

func evaluate(c Check, replay Side, baseline *Side) Verdict {
	a, ok := replay.actor(c.Actor)
	if !ok {
		return Verdict{Status: NA, Reason: fmt.Sprintf("no actor at %s", replay.scopeName(c.Actor))}
	}
	if c.Slot == SlotMeter {
		return meter(c, replay, a)
	}
	steps := replay.stepsOf(a.ID)
	if len(steps) == 0 {
		return Verdict{Status: NA, Reason: fmt.Sprintf("%s took no step past the point", a.Place)}
	}
	last := steps[len(steps)-1]
	switch {
	case c.Slot == SlotState:
		return state(c, a, last, baseline)
	case c.Slot == SlotRecovered:
		return recovered(c, a, steps)
	case c.Slot == SlotSent && c.Once:
		return sentOnce(c, replay, a, steps)
	}
	var holds func(domain.CanonicalStep) bool
	switch c.Slot {
	case SlotConsumed:
		holds = func(st domain.CanonicalStep) bool {
			for _, m := range st.Consumed {
				if !m.Missing && (c.Kind == "" || m.Kind == c.Kind) && (c.From == "" || replay.names(m.From, c.From)) {
					return true
				}
			}
			return false
		}
	case SlotRecorded:
		args := decode(c.Args)
		text, _ := compile(c.Text)
		holds = func(st domain.CanonicalStep) bool {
			for _, r := range st.Recorded {
				if c.Call != "" && r.Kind == domain.RecordedCall && r.Name == c.Call && (args == nil || subset(args, r.Value)) {
					return true
				}
				if c.Text != "" && r.Kind == domain.RecordedReply && text.match(r.Text) {
					return true
				}
			}
			return false
		}
	case SlotSent:
		match, _ := compile(c.Match)
		holds = func(st domain.CanonicalStep) bool {
			for _, x := range st.Sent {
				if (c.Kind == "" || x.Kind == c.Kind) && (c.To == "" || replay.reaches(x, c.To)) && (c.Match == "" || matches(match, x)) {
					return true
				}
			}
			return false
		}
	}
	for _, j := range steps {
		if holds(j.step) {
			return Verdict{Status: Pass, Step: j.n, Pos: j.step.Pos, Seen: seenOn(c.Slot, replay, j.step), Reason: fmt.Sprintf("step %d of %s", j.n, a.Place)}
		}
	}
	return Verdict{Status: Fail, Step: last.n, Pos: last.step.Pos, Seen: seenOn(c.Slot, replay, last.step), Reason: fmt.Sprintf("none of the %d steps of %s past the point", len(steps), a.Place)}
}

// faultOf is the kernel's record of a fault a step carries: a turn_crashed
// (a crash marker's, or a resumed turn's record of the epoch it lost) or a
// park; "" for none.
func faultOf(st domain.CanonicalStep) string {
	for _, x := range st.Sent {
		if x.Kind == domain.LedgerEventTurnCrashed || x.Kind == domain.LedgerEventPark {
			return x.Kind
		}
	}
	return ""
}

// recovered judges the actor's faults past the point: it recovered when a
// final step that parks nothing came at or after the step carrying its
// last fault's record (a resumed turn's first step may be its final one);
// it fails when that never came, and when it never faulted (nothing was
// recovered from). Not: the actor never faulted.
func recovered(c Check, a Actor, steps []judged) Verdict {
	first, last := -1, -1
	for i, j := range steps {
		if faultOf(j.step) != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if c.Not {
		if first < 0 {
			return Verdict{Status: Pass, Seen: "never faulted", Reason: fmt.Sprintf("%s never faulted in its %d steps past the point", a.Place, len(steps))}
		}
		f := steps[first]
		return Verdict{Status: Fail, Step: f.n, Pos: f.step.Pos, Seen: faultedSeen(f), Reason: fmt.Sprintf("%s faulted at step %d (%s)", a.Place, f.n, faultOf(f.step))}
	}
	if last < 0 {
		return Verdict{Status: Fail, Seen: "never faulted", Reason: fmt.Sprintf("%s never faulted in its %d steps past the point: nothing to recover from", a.Place, len(steps))}
	}
	f := steps[last]
	for _, j := range steps[last:] {
		if j.step.Final && faultOf(j.step) != domain.LedgerEventPark {
			return Verdict{Status: Pass, Step: j.n, Pos: j.step.Pos, Seen: faultedSeen(f) + ", turn ended at step " + strconv.Itoa(j.n), Reason: fmt.Sprintf("%s faulted at step %d (%s) and ended its turn at step %d", a.Place, f.n, faultOf(f.step), j.n)}
		}
	}
	end := steps[len(steps)-1]
	return Verdict{Status: Fail, Step: end.n, Pos: end.step.Pos, Seen: faultedSeen(f) + ", no turn ended after", Reason: fmt.Sprintf("%s faulted at step %d (%s) and no turn ended after it", a.Place, f.n, faultOf(f.step))}
}

// sentOnce judges that no two of the actor's sent entries past the point
// that the check names (its kind, audience, match) are alike: the same
// entry, kind, target or audience and canonical payload. It fails on the
// step of the first second copy.
func sentOnce(c Check, side Side, a Actor, steps []judged) Verdict {
	match, _ := compile(c.Match)
	seen := map[string]int{}
	n := 0
	for _, j := range steps {
		for _, x := range j.step.Sent {
			if c.Kind != "" && x.Kind != c.Kind || c.To != "" && !side.reaches(x, c.To) || c.Match != "" && !matches(match, x) {
				continue
			}
			n++
			key := strings.Join([]string{x.Entry, x.Kind, x.To, string(x.For), x.Payload}, "\x00")
			if first, ok := seen[key]; ok {
				return Verdict{Status: Fail, Step: j.n, Pos: j.step.Pos, Seen: fmt.Sprintf("%s sent at step %d and again at step %d", x.Kind, first, j.n), Reason: fmt.Sprintf("%s sent %s %s at step %d and again at step %d", a.Place, x.Kind, x.Payload, first, j.n)}
			}
			seen[key] = j.n
		}
	}
	last := steps[len(steps)-1]
	return Verdict{Status: Pass, Step: last.n, Pos: last.step.Pos, Seen: fmt.Sprintf("%d sent, none twice", n), Reason: fmt.Sprintf("none of the %d entries %s sent past the point was sent twice", n, a.Place)}
}

// state judges a state check on the actor's last step past the point,
// over the state it ended with.
func state(c Check, a Actor, last judged, baseline *Side) Verdict {
	v := Verdict{Step: last.n, Pos: last.step.Pos}
	if c.Hash != "" {
		if baseline == nil {
			return Verdict{Status: NA, Reason: "no baseline to compare the state's hash with"}
		}
		b, ok := baseline.actor(a.Place)
		if !ok {
			return Verdict{Status: NA, Reason: fmt.Sprintf("the baseline has no actor at %s", a.Place)}
		}
		th, bh := domain.StateHash(a.State), domain.StateHash(b.State)
		v.Seen = "state hash " + short(th)
		if th == bh {
			v.Status, v.Reason = Pass, "the state's hash is the baseline's "+short(bh)
		} else {
			v.Status, v.Reason = Fail, fmt.Sprintf("the state's hash %s, the baseline's %s", short(th), short(bh))
		}
		return v
	}
	if a.Past {
		return Verdict{Status: NA, Reason: fmt.Sprintf("%s stepped past the window: the state it holds now is not the window's", a.Place)}
	}
	path, _ := parsePath(c.Path)
	got, ok := at(decode(a.State), path)
	want := decode(c.Equals)
	if v.Seen = "absent"; ok {
		v.Seen = render(got)
	}
	switch {
	case !ok:
		v.Status, v.Reason = Fail, fmt.Sprintf("%s is not in the state of %s", c.Path, a.Place)
	case reflect.DeepEqual(got, want):
		v.Status, v.Reason = Pass, fmt.Sprintf("%s is %s", c.Path, render(got))
	default:
		v.Status, v.Reason = Fail, fmt.Sprintf("%s is %s, not %s", c.Path, render(got), render(want))
	}
	return v
}

// meter judges a counter summed over the actor's and its descendants'
// steps past the point.
func meter(c Check, side Side, a Actor) Verdict {
	var sum domain.Meter
	n := 0
	for _, st := range side.Steps {
		if x, ok := side.byID(st.AgentID); ok && (x.ID == a.ID || strings.HasPrefix(x.Place, a.Place+"/")) {
			sum = sum.Plus(st.Meter)
			n++
		}
	}
	if n == 0 {
		return Verdict{Status: NA, Reason: fmt.Sprintf("%s and its descendants took no step past the point", a.Place)}
	}
	var v int64
	switch c.Counter {
	case CounterCalls:
		v = sum.Get(domain.CounterModelCalls) + sum.Get(domain.CounterToolCalls)
	case CounterTokens:
		v = sum.Get(domain.CounterTokensIn) + sum.Get(domain.CounterTokensOut)
	default:
		v = sum.Get(c.Counter)
	}
	limit := int64(0)
	if c.Max != nil {
		limit = *c.Max
	}
	seen := strconv.FormatInt(v, 10)
	if v <= limit {
		return Verdict{Status: Pass, Seen: seen, Reason: fmt.Sprintf("%s %d <= %d over %d steps", c.Counter, v, limit, n)}
	}
	return Verdict{Status: Fail, Seen: seen, Reason: fmt.Sprintf("%s %d > %d over %d steps", c.Counter, v, limit, n)}
}

// actor is the actor a check's scope names: the entry root for none, else
// the one at that forest place, else the first (in creation order) of that
// name or definition.
func (s Side) actor(scope string) (Actor, bool) {
	if scope == "" {
		scope = s.Entry
	}
	for _, a := range s.Actors {
		if a.Place == scope {
			return a, true
		}
	}
	for _, a := range s.Actors {
		if a.Name == scope || a.Definition == scope {
			return a, true
		}
	}
	return Actor{}, false
}

func (s Side) scopeName(scope string) string {
	if scope == "" {
		return "the entry root"
	}
	return scope
}

func (s Side) byID(id string) (Actor, bool) {
	for _, a := range s.Actors {
		if a.ID == id {
			return a, true
		}
	}
	return Actor{}, false
}

// stepsOf is the actor's steps past the point, numbered from 1.
func (s Side) stepsOf(id string) []judged {
	var out []judged
	for _, st := range s.Steps {
		if st.AgentID == id {
			out = append(out, judged{n: len(out) + 1, step: st})
		}
	}
	return out
}

// names says the actor id (a sender or a target; "" a client) is the one
// a check names: its forest place, its name or its definition, "client"
// for a client's message.
func (s Side) names(id, name string) bool {
	if id == "" {
		return name == "client"
	}
	a, ok := s.byID(id)
	return ok && (a.Place == name || a.Name == name || a.Definition == name)
}

// reaches says a sent row is for the audience a check names: an outbox
// entry's a root's Gateway carries ("all" for every participant, a role by
// its name or "role:<r>", "participant" for any one participant, or the
// audience as written; an entry no Gateway carries is no audience's), a
// message's target actor.
func (s Side) reaches(x domain.SentEntry, to string) bool {
	switch x.Entry {
	case "outbox":
		switch {
		case x.NoStream:
			return false
		case to == "all":
			return x.For == domain.ForAll
		case x.For == domain.EntryFor(to) || x.For == domain.ForRole(to):
			return true
		case to == "participant":
			return strings.HasPrefix(string(x.For), "participant:")
		}
		return false
	case "message":
		return s.names(x.To, to)
	}
	return false
}

// matches says a sent row's payload matches: its canonical rendering, or
// any string in its canonical value.
func matches(p pattern, x domain.SentEntry) bool {
	if p.match(x.Payload) {
		return true
	}
	found := false
	var walk func(v any)
	walk = func(v any) {
		switch y := v.(type) {
		case string:
			found = found || p.match(y)
		case map[string]any:
			for _, e := range y {
				walk(e)
			}
		case []any:
			for _, e := range y {
				walk(e)
			}
		}
	}
	walk(x.Value)
	return found
}

// subset says want is held by got: every key of an object with a value
// that is a subset of got's, an array element by element at the same
// length, anything else equal.
func subset(want, got any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok || !subset(wv, gv) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subset(w[i], g[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, got)
}

func decode(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	return v
}

func render(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// faultedSeen is what a recovered check saw of a fault: the step and the
// kernel's record of it.
func faultedSeen(f judged) string {
	return fmt.Sprintf("faulted at step %d (%s)", f.n, faultOf(f.step))
}

// expectedOf is what a check asks for, in a line: its label with the
// slot's own words (a state path equals its value, a counter's cap, the
// baseline's hash, a call with the arguments it holds), "not " first when
// inverted.
func expectedOf(c Check, replay Side, baseline *Side) string {
	var l string
	switch {
	case c.Slot == SlotRecorded && c.Call != "":
		l = "recorded call " + c.Call
		if len(c.Args) > 0 {
			l += " " + render(decode(c.Args))
		}
	case c.Slot == SlotState && c.Hash != "":
		l = "state hash " + c.Hash
		if a, ok := replay.actor(c.Actor); ok && baseline != nil {
			if b, ok := baseline.actor(a.Place); ok {
				l = "the baseline's state hash " + short(domain.StateHash(b.State))
			}
		}
	case c.Slot == SlotState:
		l = c.Path + " = " + render(decode(c.Equals))
	case c.Slot == SlotMeter:
		limit := int64(0)
		if c.Max != nil {
			limit = *c.Max
		}
		l = c.Counter + " <= " + strconv.FormatInt(limit, 10)
	default:
		return c.Label()
	}
	if c.Actor != "" {
		l += " of " + c.Actor
	}
	if c.Not {
		l = "not " + l
	}
	return l
}

// seenOn is what one step held in the slot a check reads: the messages it
// consumed, the calls and replies it recorded, the entries it sent.
func seenOn(slot string, side Side, st domain.CanonicalStep) string {
	var parts []string
	switch slot {
	case SlotConsumed:
		for _, m := range st.Consumed {
			from := "client"
			if m.From != "" {
				from = m.From
				if a, ok := side.byID(m.From); ok {
					from = a.Place
				}
			}
			parts = append(parts, m.Kind+" from "+from)
		}
	case SlotRecorded:
		for _, r := range st.Recorded {
			switch r.Kind {
			case domain.RecordedCall:
				parts = append(parts, strings.TrimSpace("call "+r.Name+" "+r.Body))
			case domain.RecordedReply:
				parts = append(parts, "reply "+strconv.Quote(r.Text))
			}
		}
	case SlotSent:
		for _, x := range st.Sent {
			to := string(x.For)
			if x.Entry == "message" {
				to = x.To
				if a, ok := side.byID(x.To); ok {
					to = a.Place
				}
			}
			prep := "for"
			if x.Entry == "message" {
				prep = "to"
			}
			parts = append(parts, strings.TrimSpace(x.Entry+" "+x.Kind+" "+prep+" "+to))
		}
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, "; ")
}
