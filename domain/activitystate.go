package domain

import (
	"encoding/json"
	"slices"
	"strconv"
)

// ActivityState is an actor's activity as the Activity view's busy rule
// reads it (docs/2026-11-10-design-activity.md §2): which activity it is in
// (its id, its number among the actor's), and what it has outstanding, which
// keeps that activity open. An activity is an actor's busy period: it begins
// when an idle actor's turn begins and ends when the actor is idle again,
// with no call, child or join outstanding, no crash not yet retried, no park,
// no turn without its final step and no close of its own pending. Its own
// timers do not hold it open (a held call's timeout and a join's deadline
// never mattered on their own: the call or the join holds it).
//
// The rule is written once, here: the session's activity walk applies it as
// it passes an actor's rows (usecase's assembler), and a step's commit can
// apply it to the actor's previous state. The zero state is an actor before
// its first activity.
type ActivityState struct {
	// ID is the current activity's id, "<actor>:<epoch of its first turn>";
	// "" before the actor's first.
	ID string
	// Epoch is the epoch of the current activity's first turn.
	Epoch int64
	// N is the current activity's number among the actor's, from 1.
	N int
	// FirstPos is the position of the current activity's first row.
	FirstPos int64
	// held are the calls requested and not settled, by call id.
	held map[string]bool
	// children are the children that report and owe it a report, by id.
	children map[string]bool
	// calls are the calls pending: recorded as the actor's own function call
	// (a run tool's inner call is none) and not yet resulted. Only such a
	// call is held: its function_call is journaled at the model checkpoint
	// and its hold in the turn's final step, a crash between them resumed
	// by a turn that holds it. A note carries them (ActivityNote.Pending).
	calls    map[string]bool
	Crashed  bool // a turn crashed since its last step
	Parked   bool
	TurnOpen bool // its newest turn has no final step yet
	Closing  bool // it sent itself a terminate and has not closed yet
}

// Open says the actor's activity is not over.
func (s *ActivityState) Open() bool {
	return len(s.held) > 0 || len(s.children) > 0 || s.Crashed || s.Parked || s.TurnOpen || s.Closing
}

// Begin starts agent's next activity at its turn epoch and the row at pos.
func (s *ActivityState) Begin(agent string, epoch, pos int64) {
	s.N++
	s.calls = nil
	s.ID = ActivityID(agent, epoch)
	s.Epoch = epoch
	s.FirstPos = pos
}

// ActivityStateAt is agent's activity n, whose first turn is epoch, with
// nothing outstanding: what a step's note says of an activity that is over.
func ActivityStateAt(agent string, epoch int64, n int) *ActivityState {
	return &ActivityState{ID: ActivityID(agent, epoch), Epoch: epoch, N: n}
}

// Clone is a copy of s that shares nothing with it.
func (s *ActivityState) Clone() *ActivityState {
	c := *s
	c.held, c.children, c.calls = nil, nil, nil
	for k := range s.calls {
		c.Recorded(k)
	}
	for k := range s.held {
		c.Hold(k)
	}
	for k := range s.children {
		c.Spawned(k)
	}
	return &c
}

// ActivityID is the id of agent's activity whose first turn is epoch.
func ActivityID(agent string, epoch int64) string {
	return agent + ":" + strconv.FormatInt(epoch, 10)
}

// Recorded records a call the actor's step recorded as its own function call
// (pending until a result of it is recorded).
func (s *ActivityState) Recorded(call string) {
	if s.calls == nil {
		s.calls = map[string]bool{}
	}
	s.calls[call] = true
}

// Resulted records a result of call recorded: it is pending no more.
func (s *ActivityState) Resulted(call string) { delete(s.calls, call) }

// IsPending says call is recorded as the actor's own and not yet resulted.
func (s *ActivityState) IsPending(call string) bool { return s.calls[call] }

// Hold records a call requested (or an approval asked) and not settled.
func (s *ActivityState) Hold(call string) {
	if s.held == nil {
		s.held = map[string]bool{}
	}
	s.held[call] = true
}

// Settle records a call answered, timed out, or its approval decided.
func (s *ActivityState) Settle(call string) { delete(s.held, call) }

// Spawned records a child that reports, and so owes the actor a report.
func (s *ActivityState) Spawned(child string) {
	if s.children == nil {
		s.children = map[string]bool{}
	}
	s.children[child] = true
}

// Reported records a child's report (or its child event) taken.
func (s *ActivityState) Reported(child string) { delete(s.children, child) }

// Stepped records a step of the actor: a crash is retried by it, and its
// turn is open until a final step.
func (s *ActivityState) Stepped(final bool) {
	s.Crashed = false
	s.TurnOpen = !final
}

// Closed records the actor's close: nothing it had outstanding will ever be
// settled.
func (s *ActivityState) Closed() {
	s.held, s.children, s.calls = nil, nil, nil
	s.Closing, s.TurnOpen = false, false
}

// CrashedTurn records a turn that crashed.
func (s *ActivityState) CrashedTurn() { s.Crashed, s.TurnOpen = true, false }

// Pending is the calls recorded as the actor's own and not resulted, sorted.
func (s *ActivityState) Pending() []string { return sortedSet(s.calls) }

// Held is the calls outstanding, sorted.
func (s *ActivityState) Held() []string { return sortedSet(s.held) }

// OwedBy is the children that owe a report, sorted.
func (s *ActivityState) OwedBy() []string { return sortedSet(s.children) }

// Holds says whether call is outstanding.
func (s *ActivityState) Holds(call string) bool { return s.held[call] }

// Owes says whether child owes the actor a report.
func (s *ActivityState) Owes(child string) bool { return s.children[child] }

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// activityStateJSON is ActivityState as a step's note carries it, its sets
// sorted.
type activityStateJSON struct {
	ID       string   `json:"id"`
	Epoch    int64    `json:"epoch"`
	N        int      `json:"n"`
	FirstPos int64    `json:"first_pos"`
	Held     []string `json:"held,omitempty"`
	Children []string `json:"children,omitempty"`
	Crashed  bool     `json:"crashed,omitempty"`
	Parked   bool     `json:"parked,omitempty"`
	TurnOpen bool     `json:"turn_open,omitempty"`
	Closing  bool     `json:"closing,omitempty"`
}

func (s ActivityState) MarshalJSON() ([]byte, error) {
	return json.Marshal(activityStateJSON{ID: s.ID, Epoch: s.Epoch, N: s.N, FirstPos: s.FirstPos, Held: s.Held(), Children: s.OwedBy(),
		Crashed: s.Crashed, Parked: s.Parked, TurnOpen: s.TurnOpen, Closing: s.Closing})
}

func (s *ActivityState) UnmarshalJSON(b []byte) error {
	var j activityStateJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*s = ActivityState{ID: j.ID, Epoch: j.Epoch, N: j.N, FirstPos: j.FirstPos, Crashed: j.Crashed, Parked: j.Parked, TurnOpen: j.TurnOpen, Closing: j.Closing}
	for _, c := range j.Held {
		s.Hold(c)
	}
	for _, c := range j.Children {
		s.Spawned(c)
	}
	return nil
}
