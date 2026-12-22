package match

import (
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The marks around the window in a transcript.
const (
	WindowBegins = "=== The part to judge begins"
	WindowEnds   = "=== The part to judge ends"
)

// Transcript is a slice's context as a judge reads it
// (docs/2026-11-08-design-eval-v2.md §4): the session's steps up to the window's end,
// one line each (the step's actor, its definition, what it consumed, the
// calls it made and their results, what it said, what it sent: the slots
// a compare reads, domain.CanonicalSteps), the window between marks.
// It is every step, narrowed by c: to the window's actors' (Actor, in
// the window too; a whole session's window has none to narrow to), and,
// before the window, to the last Turns turns (the turns whose last step
// before the window is the latest). outside is the session's outside rows when the read holds
// them (an outbox entry's audience); nil reads without.
func Transcript(agents []domain.Agent, entries []domain.LedgerEntry, outside []domain.OutsideEntry, s Slice, c Context) string {
	snap := domain.SessionSnapshot{Agents: agents, Entries: entries, Outside: outside}
	steps := domain.CanonicalSteps(snap, func(e domain.LedgerEntry) bool { return e.Pos <= s.To })
	defs := map[string]string{}
	for _, a := range agents {
		defs[a.ID] = a.Template()
	}
	mine := func(id string) bool {
		if !c.Actor || len(s.Actors) == 0 {
			return true
		}
		for _, x := range s.Actors {
			if x == id {
				return true
			}
		}
		return false
	}
	// the turns before the window: each step's turn, and the turns kept
	type turnKey struct {
		agent string
		n     int
	}
	open := map[string]int{}
	turnOf := make([]turnKey, len(steps))
	lastPos := map[turnKey]int64{}
	for i, st := range steps {
		k := turnKey{st.AgentID, open[st.AgentID]}
		turnOf[i] = k
		if st.Final {
			open[st.AgentID]++
		}
		if st.Pos < s.From && mine(st.AgentID) {
			lastPos[k] = st.Pos
		}
	}
	keep := map[turnKey]bool{}
	if c.Turns > 0 {
		ks := make([]turnKey, 0, len(lastPos))
		for k := range lastPos {
			ks = append(ks, k)
		}
		sort.Slice(ks, func(i, j int) bool { return lastPos[ks[i]] > lastPos[ks[j]] })
		for i, k := range ks {
			if i < c.Turns {
				keep[k] = true
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The session's ledger up to the end of the part to judge (positions %d to %d), one step a line.\n", s.From, s.To)
	begun := false
	for i, st := range steps {
		if st.Pos >= s.From && !begun {
			fmt.Fprintf(&b, "%s: positions %d to %d%s ===\n", WindowBegins, s.From, s.To, whose(s, defs))
			begun = true
		}
		if !mine(st.AgentID) || !begun && c.Turns > 0 && !keep[turnOf[i]] {
			continue
		}
		b.WriteString(stepLine(st, defs))
	}
	if !begun {
		fmt.Fprintf(&b, "%s: positions %d to %d%s ===\n", WindowBegins, s.From, s.To, whose(s, defs))
		b.WriteString("(no step)\n")
	}
	fmt.Fprintf(&b, "%s ===\n", WindowEnds)
	if s.Partial {
		b.WriteString("The session is still open: the part to judge is the ledger so far.\n")
	}
	return b.String()
}

// whose names the window's actors: ", of triage (c)".
func whose(s Slice, defs map[string]string) string {
	if len(s.Actors) == 0 {
		return ", the whole session"
	}
	var names []string
	for _, id := range s.Actors {
		names = append(names, actorName(id, defs))
	}
	return ", of " + strings.Join(names, ", ")
}

// actorName is "definition (id)", or the id when its definition is not
// known.
func actorName(id string, defs map[string]string) string {
	if d := defs[id]; d != "" {
		return d + " (" + id + ")"
	}
	return id
}

// stepLine is one step: "[pos] definition (id) step n: …".
func stepLine(st domain.CanonicalStep, defs map[string]string) string {
	who := actorName(st.AgentID, defs)
	var parts []string
	if ls := st.ModelConsumedLines(); len(ls) > 0 {
		parts = append(parts, "consumed "+strings.Join(ls, "; "))
	}
	parts = append(parts, st.ModelRecordedLines()...)
	if ls := st.ModelSentLines(); len(ls) > 0 {
		parts = append(parts, "sent "+strings.Join(ls, "; "))
	}
	end := ""
	if st.Final {
		end = " (ends its turn)"
	}
	return fmt.Sprintf("[%d] %s step %d%s: %s\n", st.Pos, who, st.Step, end, strings.Join(parts, " | "))
}
