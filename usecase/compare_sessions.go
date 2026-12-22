package usecase

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CompareSessions sets two sessions' ledgers side by side (model.md §2.12
// "Compare"): an origin and its fork, a fork and a replay of it, or any two.
// Each side's steps from a position on (From; default: the fork point when
// one session is the other's fork, else the start) are aligned by actor
// definition and order: the n-th step of a definition's actors on one side
// against the n-th on the other. Each step is judged by the four things a
// step commits (domain.Step): the messages it consumed, the calls it
// recorded and their results, what it sent, and the state it left (the
// hash the runtime notes, domain.StateNote), each in canonical form
// (domain.Canonical: ids and timestamps do not count), so the first row
// where a slot differs is the first difference. A replay fork's branch
// point (its replay_branched fact) comes with it. Each side carries its
// spend over the steps compared, and each step and side what an intercept
// answered (CompareStep.Intercepted: marks, never a difference). An operator's read (admin:read); an
// archived session is read from its archive file.
type CompareSessions struct {
	Coord    domain.Ledger
	Archives ArchiveReader // nil: an archived session cannot be compared
}

// The slots of a step a compare judges (CompareRow.Differs).
const (
	CompareSlotConsumed = "consumed"
	CompareSlotCalls    = "calls"
	CompareSlotSent     = "sent"
	CompareSlotState    = "state"
	// CompareSlotMissing is a row one side has no step for.
	CompareSlotMissing = "missing"
)

// CompareQuery names the two sessions and where to start: From is a
// position of A's ledger (on a fork of A, its copies from there and
// everything it did itself); nil takes the default. FromB, when neither
// session is the other's fork, is B's own start (a position of B's
// ledger; on a fork, of its origin's, as SideOf reads one): two replays of
// one prefix, each imported at positions of its own; nil reads B from
// From too.
type CompareQuery struct {
	A, B  string
	From  *int64
	FromB *int64
}

// CompareSide is one session as compared: what it runs, where its steps
// start, how many it has and what they spent.
type CompareSide struct {
	SessionID  string               `json:"session_id"`
	App        string               `json:"app"`
	Revision   int                  `json:"revision"`
	Release    string               `json:"release"`
	Status     domain.SessionStatus `json:"status"`
	ForkedFrom *domain.ForkOrigin   `json:"forked_from,omitempty"`
	Replay     bool                 `json:"replay"`
	Steps      int                  `json:"steps"`
	Spend      CompareSpend         `json:"spend"`
	// Intercepted is how many of the compared steps' calls an intercept
	// answered in the real one's place (model.md §2.12 "Intercepts").
	Intercepted int `json:"intercepted"`
}

// CompareSpend is the spend of the steps compared.
type CompareSpend struct {
	ModelMicros int64 `json:"model_micros"`
	ToolMicros  int64 `json:"tool_micros"`
	TotalMicros int64 `json:"total_micros"`
	Calls       int64 `json:"calls"`
	Unpriced    int64 `json:"unpriced"`
}

func (s *CompareSpend) add(m domain.Meter) {
	sp := domain.SpendOf(m)
	s.ModelMicros += sp.LLMMicros
	s.ToolMicros += sp.ToolMicros
	s.TotalMicros += sp.TotalMicros()
	s.Calls += sp.Calls
	s.Unpriced += sp.Unpriced
}

// CompareStep is one step of a side: where it is, its four slots in
// canonical form, a line for a person (the reply or the calls), and what it
// spent.
type CompareStep struct {
	AgentID    string       `json:"agent_id"`
	Definition string       `json:"definition"`
	Epoch      int64        `json:"epoch"`
	Step       int          `json:"step"`
	Pos        int64        `json:"pos"`
	OriginPos  int64        `json:"origin_pos,omitempty"`
	Consumed   []string     `json:"consumed"`
	Calls      []string     `json:"calls"`
	Sent       []string     `json:"sent"`
	State      string       `json:"state,omitempty"`
	Summary    string       `json:"summary,omitempty"`
	Spend      CompareSpend `json:"spend"`
	// Intercepted is what answered the step's calls in the real ones'
	// place, "<cutpoint or model> <mode>" each (a result's or a response's
	// mark, an intercepted note): beside the slots, never one of them.
	Intercepted []string `json:"intercepted,omitempty"`
}

// CompareRow is one aligned pair: the definition, the step's order among
// that definition's steps, each side's step (nil when a side has none) and
// the slots that differ.
type CompareRow struct {
	Definition string       `json:"definition"`
	Index      int          `json:"index"`
	A          *CompareStep `json:"a,omitempty"`
	B          *CompareStep `json:"b,omitempty"`
	Differs    []string     `json:"differs"`
}

// CompareResult is the comparison: the sides, where each starts, the rows,
// the first row that differs (-1: none) and the branch point a replay fork
// recorded.
type CompareResult struct {
	A               CompareSide          `json:"a"`
	B               CompareSide          `json:"b"`
	From            int64                `json:"from"`
	Rows            []CompareRow         `json:"rows"`
	FirstDifference int                  `json:"first_difference"`
	Branch          *domain.ReplayBranch `json:"branch,omitempty"`
}

// Do runs the comparison for c, the caller resolved against A: both sides'
// steps are their ledgers', so c must read A's ledger, and read B's judged
// against B (Caller.Against).
func (u CompareSessions) Do(ctx context.Context, c domain.Caller, q CompareQuery) (CompareResult, error) {
	var details []domain.Detail
	if q.A == "" {
		details = append(details, domain.FieldDetail("id", "required", "the session to compare"))
	}
	if q.B == "" {
		details = append(details, domain.FieldDetail("with", "required", "the session to compare it with"))
	}
	if q.A != "" && q.A == q.B {
		details = append(details, domain.FieldDetail("with", "distinct", "a session compared with itself is the same"))
	}
	if q.From != nil && *q.From < 0 {
		details = append(details, domain.FieldDetail("from", "range.min", "a ledger position (>= 0)"))
	}
	if q.FromB != nil && *q.FromB < 0 {
		details = append(details, domain.FieldDetail("from_b", "range.min", "a ledger position (>= 0)"))
	}
	if len(details) > 0 {
		return CompareResult{}, domain.Invalid("invalid compare", details...)
	}
	// the edge resolved the caller against A; both sides must stand in a
	// bound caller's partition (domain.Identity.StandsIn), and the caller
	// must read each side's ledger, judged against that side
	identity := c.Identity
	read := func(id string) (domain.SessionSnapshot, error) {
		check := func(s domain.Session) error {
			if err := identity.StandsIn(s.Partition); err != nil {
				return err
			}
			side := c
			if c.Session == nil || c.Session.ID != s.ID {
				side = c.Against(s)
				side.AnonymousOK = domain.ParamsOf(s).Anonymous
			}
			if !side.ReadsLedger() {
				return side.Refuse("comparing sessions reads their ledgers: a ledger reader's")
			}
			return nil
		}
		snap, err := snapshotOf(ctx, u.Coord, u.Archives, domain.SnapshotQuery{SessionIDs: []string{id}, Ledger: true, Steps: true}, check)
		if err == nil {
			err = check(snap.Session)
		}
		return snap, err
	}
	a, err := read(q.A)
	if err != nil {
		return CompareResult{}, err
	}
	b, err := read(q.B)
	if err != nil {
		return CompareResult{}, err
	}
	// where each side starts: a fork's own rows (and its copies past From),
	// the origin's rows past the fork point (or From)
	aIn, bIn := domain.PastPoint(0, false), domain.PastPoint(0, false)
	var from int64
	switch {
	case forkOf(b.Session, q.A) != nil:
		from = forkOf(b.Session, q.A).At
		if q.From != nil {
			from = *q.From
		}
		aIn, bIn = domain.PastPoint(from, false), domain.PastPoint(from, true)
	case forkOf(a.Session, q.B) != nil:
		from = forkOf(a.Session, q.B).At
		if q.From != nil {
			from = *q.From
		}
		aIn, bIn = domain.PastPoint(from, true), domain.PastPoint(from, false)
	case q.FromB != nil:
		if q.From != nil {
			from = *q.From
		}
		aIn, bIn = domain.PastPoint(from, a.Session.ForkedFrom != nil), domain.PastPoint(*q.FromB, b.Session.ForkedFrom != nil)
	case q.From != nil:
		from = *q.From
		aIn, bIn = domain.PastPoint(from, false), domain.PastPoint(from, false)
	}
	res := CompareResult{From: from, FirstDifference: -1}
	var as, bs []CompareStep
	res.A, as = compareSide(a, aIn)
	res.B, bs = compareSide(b, bIn)
	res.Rows = alignSteps(as, bs)
	for i, r := range res.Rows {
		if len(r.Differs) > 0 {
			res.FirstDifference = i
			break
		}
	}
	if res.Branch = domain.ReplayBranchOf(b.Entries); res.Branch == nil {
		res.Branch = domain.ReplayBranchOf(a.Entries)
	}
	return res, nil
}

// forkOf is s's fork origin when s is a fork of origin.
func forkOf(s domain.Session, origin string) *domain.ForkOrigin {
	if s.ForkedFrom != nil && s.ForkedFrom.Session == origin {
		return s.ForkedFrom
	}
	return nil
}

// compareSide reads one side's steps from its rows, in position order:
// the canonical reading (domain.CanonicalSteps, ids numbered across the
// side) rendered as the slots' lines.
func compareSide(snap domain.SessionSnapshot, keep func(domain.LedgerEntry) bool) (CompareSide, []CompareStep) {
	s := snap.Session
	side := CompareSide{SessionID: s.ID, App: s.App, Revision: s.Revision, Release: s.Release, Status: s.Status, ForkedFrom: s.ForkedFrom,
		Replay: s.Kind == domain.SessionReplay}
	defs := map[string]string{}
	for _, a := range snap.Agents {
		defs[a.ID] = a.Template()
	}
	var steps []CompareStep
	for _, st := range domain.CanonicalSteps(snap, keep) {
		cs := CompareStep{AgentID: st.AgentID, Definition: defs[st.AgentID], Epoch: st.Epoch, Step: st.Step, Pos: st.Pos, OriginPos: st.OriginPos,
			Consumed: st.ConsumedLines(), Calls: st.RecordedLines(), Sent: st.SentLines(), State: st.State, Summary: st.Summary, Intercepted: st.Intercepted}
		if cs.Definition == "" {
			cs.Definition = "?"
		}
		side.Intercepted += len(cs.Intercepted)
		cs.Spend.add(st.Meter)
		side.Spend.add(st.Meter)
		steps = append(steps, cs)
	}
	side.Steps = len(steps)
	return side, steps
}

// alignSteps pairs the n-th step of each definition on one side with the
// n-th on the other, in A's order, B's unpaired steps after, and judges
// each pair.
func alignSteps(as, bs []CompareStep) []CompareRow {
	type key struct {
		def string
		n   int
	}
	count := map[string]int{}
	index := map[key]int{}
	var rows []CompareRow
	for i := range as {
		k := key{as[i].Definition, count[as[i].Definition]}
		count[as[i].Definition]++
		index[k] = len(rows)
		rows = append(rows, CompareRow{Definition: k.def, Index: k.n, A: &as[i]})
	}
	count = map[string]int{}
	for i := range bs {
		k := key{bs[i].Definition, count[bs[i].Definition]}
		count[bs[i].Definition]++
		if at, ok := index[k]; ok {
			rows[at].B = &bs[i]
			continue
		}
		rows = append(rows, CompareRow{Definition: k.def, Index: k.n, B: &bs[i]})
	}
	for i := range rows {
		rows[i].Differs = differs(rows[i].A, rows[i].B)
	}
	return rows
}

// differs is the slots in which two steps differ.
func differs(a, b *CompareStep) []string {
	out := []string{}
	if a == nil || b == nil {
		return append(out, CompareSlotMissing)
	}
	eq := func(x, y []string) bool { return strings.Join(x, "\x00") == strings.Join(y, "\x00") }
	if !eq(a.Consumed, b.Consumed) {
		out = append(out, CompareSlotConsumed)
	}
	if !eq(a.Calls, b.Calls) {
		out = append(out, CompareSlotCalls)
	}
	if !eq(a.Sent, b.Sent) {
		out = append(out, CompareSlotSent)
	}
	if a.State != b.State {
		out = append(out, CompareSlotState)
	}
	return out
}
