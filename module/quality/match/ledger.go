package match

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Slice is one match: the window graded, From to To (ledger positions,
// both in it), the fork point (the end of the write just before the
// condition's turn, where a replay of a case made from it begins; 0 the
// session's start), the window's actors (the condition's first, then
// those the window widened over; none: the whole session) and whether the
// window reached past the end of the read of a session still open
// (Partial: graded as the ledger stands).
type Slice struct {
	From    int64    `json:"from"`
	To      int64    `json:"to"`
	Fork    int64    `json:"fork"`
	Actors  []string `json:"actors,omitempty"`
	Partial bool     `json:"partial,omitempty"`
}

// Actor is what the matcher knows of an actor: its id, its definition
// (the agent name of its URN) and its parent's id ("" a root).
type Actor struct {
	ID, Definition, Parent string
}

// Actors finds an actor by id (false: unknown, matched by nothing).
type Actors func(id string) (Actor, bool)

// ActorsOf is the actors of a session's rows.
func ActorsOf(agents []domain.Agent) Actors {
	by := make(map[string]Actor, len(agents))
	for _, a := range agents {
		by[a.ID] = Actor{ID: a.ID, Definition: a.Template(), Parent: a.ParentID}
	}
	return func(id string) (Actor, bool) {
		a, ok := by[id]
		return a, ok
	}
}

// facts is what a step row records that the vocabulary reads: the calls it
// made (id → name), the results it took (ids), the labels it set.
type facts struct {
	calls   [][2]string
	results []string
	labels  map[string]string
}

func factsOf(st *domain.TurnStep) facts {
	var f facts
	if st == nil {
		return f
	}
	var items []domain.Item
	if json.Unmarshal(st.Entries, &items) == nil {
		for _, it := range items {
			switch it.Kind() {
			case domain.ItemFunctionCall:
				f.calls = append(f.calls, [2]string{it.CallID, it.Name})
			case domain.ItemFunctionCallResult:
				f.results = append(f.results, it.CallID)
			}
		}
	}
	f.labels = domain.LabelsOf(st.Notes)
	return f
}

// isRoot says the actor is a root of the definition.
func (as Actors) isRoot(id, def string) bool {
	a, ok := as(id)
	return ok && a.Parent == "" && a.Definition == def
}

// is says the actor is of the definition.
func (as Actors) is(id, def string) bool {
	a, ok := as(id)
	return ok && a.Definition == def
}

// under says id is root or one of its descendants.
func (as Actors) under(id, root string) bool {
	for seen := 0; id != "" && seen < 1024; seen++ {
		if id == root {
			return true
		}
		a, ok := as(id)
		if !ok {
			return false
		}
		id = a.Parent
	}
	return false
}

// overlaps says b is in a's span, of the same actor unless either is the
// whole session's.
func overlaps(a, b Slice) bool {
	if a.From > b.To || b.From > a.To {
		return false
	}
	if len(a.Actors) == 0 || len(b.Actors) == 0 {
		return true
	}
	for _, x := range a.Actors {
		if slices.Contains(b.Actors, x) {
			return true
		}
	}
	return false
}

// order is the slices' one order: by from, to, actors.
func less(a, b Slice) bool {
	switch {
	case a.From != b.From:
		return a.From < b.From
	case a.To != b.To:
		return a.To < b.To
	}
	return strings.Join(a.Actors, ",") < strings.Join(b.Actors, ",")
}

// same says two slices are one match.
func same(a, b Slice) bool {
	return a.From == b.From && a.To == b.To && a.Fork == b.Fork && a.Partial == b.Partial && slices.Equal(a.Actors, b.Actors)
}

func sortSlices(ss []Slice) {
	sort.SliceStable(ss, func(i, j int) bool { return less(ss[i], ss[j]) })
}

// String is a slice for a person: "5..13 of c".
func (s Slice) String() string {
	out := fmt.Sprintf("%d..%d", s.From, s.To)
	if len(s.Actors) > 0 {
		out += " of " + strings.Join(s.Actors, ", ")
	}
	if s.Partial {
		out += " (so far)"
	}
	return out
}

// isCap says a row is the kernel's cap_reached entry.
func isCap(e domain.LedgerEntry) bool {
	return e.Entry == "outbox" && e.Kind == domain.TypeCapReached
}

// commitOf says a row starts or belongs to a commit of an actor: a
// consumption is its consumer's, a step row its actor's ("" for anything
// else).
func commitOf(e domain.LedgerEntry) string {
	switch e.Entry {
	case "processed":
		return e.ToAgent
	case domain.EntryStep:
		if e.Step != nil {
			return e.Step.AgentID
		}
		return e.FromAgent
	}
	return ""
}

func stepAgent(e domain.LedgerEntry) (string, bool) {
	if e.Entry != domain.EntryStep {
		return "", false
	}
	if e.Step != nil {
		return e.Step.AgentID, true
	}
	return e.FromAgent, true
}
