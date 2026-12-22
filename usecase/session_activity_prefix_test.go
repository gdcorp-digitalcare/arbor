package usecase

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The every-prefix harness (docs/2026-11-13-design-activity-assembler.md §5, step 2):
// a ledger, cut at every write's end, assembled from scratch by the
// reference (assemble) and by a candidate, under each current state of a
// small grid; the two must serve the same activities, field for field.
// The incremental fold (steps 3 and 4) will be the candidate; until then
// the candidate is the reference, and the harness's own tests prove it
// catches a difference.
//
// A prefix is cut at whole writes: after each row that ends a write
// (LedgerEntry.ForkPoint), and after the last row when the head's write
// has not ended. A write is one kernel transaction, so a reader never sees
// part of one committed; and a step reads the rows after it in its own
// write (the sends it made), so a cut inside a write is a ledger that never
// existed. The head's open write is the exception the design keeps
// (decision 2: held back and served from scratch), so it is cut too.

// ledgerInput is one session's ledger and what the assembly reads beside
// it: the session's row, its actors, parks and retries as they stand, the
// instant, the grades.
type ledgerInput struct {
	name   string
	s      domain.Session
	agents []domain.Agent
	stuck  Stuck
	now    time.Time
	rows   []domain.LedgerEntry
	grades []LedgerGrade
	// view is the activities and actors the node served for the whole
	// ledger (a captured ledger's; nil for a built one)
	view, actors json.RawMessage
}

// opsRead is the input read by an operator (the ledger whole) with the
// actors, parks and retries given, at now.
func (in ledgerInput) opsRead(agents []domain.Agent, stuck Stuck, now time.Time) sessionRead {
	r := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, in.s), in.s, agents)
	if _, err := domain.ManifestOf(in.s); err != nil {
		r.hasMan = false
	}
	r.get.Stuck, r.now = stuck, now
	return r
}

// capturedLedger is a captured fixture session as the root package writes
// it (activity_view_test.go, ARBOR_WRITE_LEDGERS=1).
type capturedLedger struct {
	Session    domain.Session                 `json:"session"`
	Agents     []domain.Agent                 `json:"agents"`
	Parks      map[string]domain.Park         `json:"parks,omitempty"`
	Retries    map[string]domain.PendingRetry `json:"retries,omitempty"`
	Now        time.Time                      `json:"now"`
	Rows       []domain.LedgerEntry           `json:"rows"`
	Grades     []LedgerGrade                  `json:"grades,omitempty"`
	Actors     json.RawMessage                `json:"actors"`
	Activities json.RawMessage                `json:"activities"`
}

// capturedInputs is every captured fixture session (testdata/ledgers).
func capturedInputs(t testing.TB) []ledgerInput {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "ledgers", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "the captured ledgers (ARBOR_WRITE_LEDGERS=1 go test -run Activity . at the root)")
	var out []ledgerInput
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		var c capturedLedger
		require.NoError(t, json.Unmarshal(raw, &c), f)
		out = append(out, ledgerInput{name: strings.TrimSuffix(filepath.Base(f), ".json"), s: c.Session, agents: c.Agents,
			stuck: Stuck{Parks: c.Parks, Retries: c.Retries}, now: c.Now, rows: c.Rows, grades: c.Grades, view: c.Activities, actors: c.Actors})
	}
	return out
}

// generatedInputs is genLedger's sessions at fixed seeds.
func generatedInputs(seeds, writes int) []ledgerInput {
	var out []ledgerInput
	for seed := int64(1); seed <= int64(seeds); seed++ {
		s, agents, rows := genLedger(seed, writes)
		out = append(out, ledgerInput{name: fmt.Sprintf("gen-%d", seed), s: s, agents: agents, now: rows[len(rows)-1].At.Add(time.Minute), rows: rows})
	}
	return out
}

// writeEnds is the index of every row a prefix is cut after.
func writeEnds(rows []domain.LedgerEntry) []int {
	var out []int
	for i, e := range rows {
		if e.ForkPoint || i == len(rows)-1 {
			out = append(out, i)
		}
	}
	return out
}

// ---- the grid of current states ---------------------------------------------

// gridState is one current state, made for a prefix: the actors, parks
// and retries as they would stand at it.
type gridState struct {
	name string
	make func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck)
}

// lastEpochs is each actor's newest epoch the rows name.
func lastEpochs(rows []domain.LedgerEntry) map[string]int64 {
	out := map[string]int64{}
	for _, e := range rows {
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			out[e.Step.AgentID] = max(out[e.Step.AgentID], e.Step.Epoch)
		case e.FromAgent != "" && e.Epoch > 0:
			out[e.FromAgent] = max(out[e.FromAgent], e.Epoch)
		}
	}
	return out
}

// withHeld is projection with its held calls set to held (none: removed).
func withHeld(projection json.RawMessage, held []domain.HeldCall) json.RawMessage {
	obj := map[string]json.RawMessage{}
	_ = json.Unmarshal(projection, &obj)
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	delete(obj, "held")
	if len(held) > 0 {
		obj["held"], _ = json.Marshal(held)
	}
	raw, _ := json.Marshal(obj)
	return raw
}

// namedIn says the rows name the call (its id anywhere in a row).
func namedIn(rows []domain.LedgerEntry, call string) bool {
	for _, e := range rows {
		if strings.Contains(string(e.Payload), call) {
			return true
		}
		if e.Step != nil && (strings.Contains(string(e.Step.Entries), call) || strings.Contains(fmt.Sprint(e.Step.Notes), call)) {
			return true
		}
	}
	return false
}

// settledAgents is every actor at rest at its newest epoch the rows name,
// holding only the held calls of held that the rows name.
func settledAgents(in ledgerInput, rows []domain.LedgerEntry, keepHeld bool) []domain.Agent {
	epochs := lastEpochs(rows)
	out := make([]domain.Agent, len(in.agents))
	for i, a := range in.agents {
		a.Epoch, a.FinalEpoch = epochs[a.ID], epochs[a.ID]
		a.LeaseHolder, a.LeaseExpiresAt = "", nil
		if a.Status == domain.AgentParked {
			a.Status = domain.AgentRunning
		}
		var held []domain.HeldCall
		if keepHeld {
			for _, h := range domain.Shown(a).Held {
				if namedIn(rows, h.CallID) {
					held = append(held, h)
				}
			}
		}
		a.Projection = withHeld(a.Projection, held)
		out[i] = a
	}
	return out
}

// stateGrid is the current states every prefix is assembled under
// (docs/2026-11-13-design-activity-assembler.md §5 "Current state"): as captured;
// every actor at rest; each receiving at its newest epoch; the held calls
// the prefix names held; every actor parked, resumable or not; a retry
// pending for every actor. Both sides of a comparison get the same.
func stateGrid() []gridState {
	rest := func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
		return settledAgents(in, rows, false), Stuck{}
	}
	parked := func(resumable bool) func(ledgerInput, []domain.LedgerEntry) ([]domain.Agent, Stuck) {
		return func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
			agents := settledAgents(in, rows, true)
			parks := map[string]domain.Park{}
			for i := range agents {
				if agents[i].Status == domain.AgentClosed {
					continue
				}
				agents[i].Status = domain.AgentParked
				parks[agents[i].ID] = domain.Park{Reason: "crash", Error: "boom", RetryExhausted: resumable}
			}
			return agents, Stuck{Parks: parks}
		}
	}
	return []gridState{
		{"captured", func(in ledgerInput, _ []domain.LedgerEntry) ([]domain.Agent, Stuck) { return in.agents, in.stuck }},
		{"at-rest", rest},
		{"receiving", func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
			agents := settledAgents(in, rows, false)
			until := in.now.Add(time.Hour)
			for i := range agents {
				if agents[i].Status == domain.AgentClosed {
					continue
				}
				agents[i].FinalEpoch = agents[i].Epoch - 1
				agents[i].LeaseHolder, agents[i].LeaseExpiresAt = "node-1", &until
			}
			return agents, Stuck{}
		}},
		{"held", func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
			return settledAgents(in, rows, true), Stuck{}
		}},
		{"parked", parked(false)},
		{"parked-resumable", parked(true)},
		{"retry-pending", func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
			agents := settledAgents(in, rows, false)
			retries := map[string]domain.PendingRetry{}
			for _, a := range agents {
				retries[a.ID] = domain.PendingRetry{Attempt: 1, Reason: "crash", DueAt: in.now.Add(time.Minute)}
			}
			return agents, Stuck{Retries: retries}
		}},
	}
}

// ---- the cases ----------------------------------------------------------------

// prefixCase is one (prefix, state) pair: the rows up to a write's end
// and the read that assembles them, under one state of the grid. A later
// test (the forward read with a state print) walks consecutive cases of
// one state, from the previous prefix to this one.
type prefixCase struct {
	in     *ledgerInput
	i      int   // the prefix's index among the write ends
	cut    int64 // the position of its last row
	rows   []domain.LedgerEntry
	grades []LedgerGrade // the grades whose window the prefix holds
	state  string
	r      sessionRead
}

func (c prefixCase) String() string {
	return fmt.Sprintf("%s, state %s, prefix %d (rows to pos %d)", c.in.name, c.state, c.i, c.cut)
}

// full is the reference's whole read at the case: the activities the
// caller reaches, as view/activity serves them.
func (c prefixCase) full() []Activity { return referenceActivities(c.r, c.rows, c.grades) }

// prefixCases is every case of an input: for each state of the grid, its
// prefixes in order.
func prefixCases(in *ledgerInput) [][]prefixCase {
	var out [][]prefixCase
	for _, st := range stateGrid() {
		var cases []prefixCase
		for i, end := range writeEnds(in.rows) {
			rows := in.rows[:end+1]
			cut := rows[len(rows)-1].Pos
			var grades []LedgerGrade
			for _, g := range in.grades {
				if g.ToPos <= cut {
					grades = append(grades, g)
				}
			}
			agents, stuck := st.make(*in, rows)
			cases = append(cases, prefixCase{in: in, i: i, cut: cut, rows: rows, grades: grades, state: st.name, r: in.opsRead(agents, stuck, in.now)})
		}
		out = append(out, cases)
	}
	return out
}

// activityCandidate is an implementation of view/activity's activities
// under test: those the read reaches, in order, for rows read as r.
type activityCandidate func(r sessionRead, rows []domain.LedgerEntry, grades []LedgerGrade) []Activity

// referenceActivities is the reference: assemble from the first row, over
// the reference's Ledger rows (ledgerRows).
func referenceActivities(r sessionRead, rows []domain.LedgerEntry, grades []LedgerGrade) []Activity {
	return shownActivities(r.assembledOverGraded(rows, grades, nil, nil).book)
}

// shownActivities is a book's activities the read reaches.
func shownActivities(b *activityBook) []Activity {
	out := []Activity{}
	for _, ab := range b.activities().Each() {
		if b.reaches(ab.a.Actor) {
			out = append(out, ab.public())
		}
	}
	return out
}

// equalsReference is the candidate's differences from the reference at
// every case of an input, each named by its case: the first six cases that
// differ (the first is the one to read).
func equalsReference(in *ledgerInput, cand activityCandidate) []string {
	var diffs []string
	for _, cases := range prefixCases(in) {
		for _, c := range cases {
			if len(diffs) > 5 {
				return diffs
			}
			want, got := c.full(), cand(c.r, c.rows, c.grades)
			if d := activityDiff(want, got); len(d) > 0 {
				diffs = append(diffs, c.String()+":\n  "+strings.Join(d, "\n  "))
			}
		}
	}
	return diffs
}

// activityDiff is a small, readable diff of two reads: each differing
// field by its path (the activity by its index and id, the act by its
// index and kind), at most ten.
func activityDiff(want, got []Activity) []string {
	var w, g any
	wb, _ := json.Marshal(want)
	gb, _ := json.Marshal(got)
	if string(wb) == string(gb) {
		return nil
	}
	_ = json.Unmarshal(wb, &w)
	_ = json.Unmarshal(gb, &g)
	var out []string
	jsonDiff("activities", w, g, &out)
	return out
}

func jsonDiff(path string, w, g any, out *[]string) {
	if len(*out) >= 10 {
		return
	}
	switch wv := w.(type) {
	case map[string]any:
		gv, ok := g.(map[string]any)
		if !ok {
			break
		}
		keys := map[string]bool{}
		for k := range wv {
			keys[k] = true
		}
		for k := range gv {
			keys[k] = true
		}
		var sorted []string
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			jsonDiff(path+"."+k, wv[k], gv[k], out)
		}
		return
	case []any:
		gv, ok := g.([]any)
		if !ok {
			break
		}
		for i := 0; i < max(len(wv), len(gv)); i++ {
			var a, b any
			if i < len(wv) {
				a = wv[i]
			}
			if i < len(gv) {
				b = gv[i]
			}
			jsonDiff(path+elemName(i, a, b), a, b, out)
		}
		return
	}
	wb, _ := json.Marshal(w)
	gb, _ := json.Marshal(g)
	if string(wb) != string(gb) {
		*out = append(*out, fmt.Sprintf("%s: want %s, got %s", path, clip(string(wb), 120), clip(string(gb), 120)))
	}
}

// elemName names a list's element by its index and, for an activity or an
// act, what it is: [2 id=front-1:3], [4 said].
func elemName(i int, a, b any) string {
	m, _ := a.(map[string]any)
	if m == nil {
		m, _ = b.(map[string]any)
	}
	if id, ok := m["id"].(string); ok && m["actor"] != nil {
		return fmt.Sprintf("[%d id=%s]", i, id)
	}
	if kind, ok := m["kind"].(string); ok && m["lead"] != nil {
		return fmt.Sprintf("[%d %s]", i, kind)
	}
	return fmt.Sprintf("[%d]", i)
}

// requireEqualsReference fails the test with the candidate's differences.
func requireEqualsReference(t *testing.T, in *ledgerInput, cand activityCandidate) {
	t.Helper()
	if d := equalsReference(in, cand); len(d) > 0 {
		if len(d) > 5 {
			d = append(d[:5], "… and more cases")
		}
		t.Fatalf("the candidate differs from the reference:\n%s", strings.Join(d, "\n"))
	}
}

// harnessInputs is every input the harness runs on: the captured fixture
// sessions and six generated ones (each of 30 writes: about 60 rows and 25
// prefixes; run once at 200 seeds of 40 writes when the harness was built,
// with the same exceptions).
func harnessInputs(t testing.TB) []*ledgerInput {
	var out []*ledgerInput
	for _, in := range append(capturedInputs(t), generatedInputs(6, 30)...) {
		out = append(out, &in)
	}
	return out
}

// ---- the tests ----------------------------------------------------------------

// A captured fixture's inputs give back the view the node served for it:
// the capture is whole, and what the harness assembles is what a node
// serves.
func TestACapturedLedgerGivesBackItsView(t *testing.T) {
	for _, in := range capturedInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			r := in.opsRead(in.agents, in.stuck, in.now)
			got, err := json.Marshal(referenceActivities(r, in.rows, in.grades))
			require.NoError(t, err)
			require.JSONEq(t, string(in.view), string(got))
			actors, err := json.Marshal(r.assemble(in.rows, nil).actors)
			require.NoError(t, err)
			require.JSONEq(t, string(in.actors), string(actors))
		})
	}
}

// The harness catches a candidate that differs: an act's words, an
// activity dropped, an id moved, a total off by one, each named by its
// case, its activity, its act and its field.
func TestWalkTheHarnessCatchesADifference(t *testing.T) {
	in := capturedNamed(t, "team")
	broken := func(change func(as []Activity) []Activity) activityCandidate {
		return func(r sessionRead, rows []domain.LedgerEntry, grades []LedgerGrade) []Activity {
			return change(referenceActivities(r, rows, grades))
		}
	}
	cases := []struct {
		name string
		cand activityCandidate
		want string
	}{
		{"words", broken(func(as []Activity) []Activity {
			if len(as) > 0 && len(as[0].Acts) > 0 {
				as[0].Acts[0].Lead.Verb += "!"
			}
			return as
		}), ".acts[0 "},
		{"dropped", broken(func(as []Activity) []Activity {
			if len(as) > 1 {
				return as[:len(as)-1]
			}
			return as
		}), "]: want {"},
		{"id", broken(func(as []Activity) []Activity {
			if len(as) > 0 {
				as[len(as)-1].ID += "x"
			}
			return as
		}), ".id: want "},
		{"total", broken(func(as []Activity) []Activity {
			if len(as) > 0 {
				as[0].Steps++
			}
			return as
		}), ".steps: want "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := equalsReference(in, c.cand)
			require.NotEmpty(t, d)
			require.Contains(t, d[0], "team, state captured, prefix ")
			require.Contains(t, d[0], c.want)
			t.Log(d[0])
		})
	}
}

// capturedNamed is one captured fixture session.
func capturedNamed(t testing.TB, name string) *ledgerInput {
	for _, in := range capturedInputs(t) {
		if in.name == name {
			return &in
		}
	}
	t.Fatalf("no captured ledger %s", name)
	return nil
}

// cases at every prefix of one state, the iteration the forward read's
// test will walk: each case's full read, its predecessor's beside it.
func TestWalkThePrefixCasesWalkInOrder(t *testing.T) {
	in := capturedNamed(t, "approval")
	grid := prefixCases(in)
	require.Len(t, grid, len(stateGrid()))
	for _, cases := range grid {
		require.Len(t, cases, len(writeEnds(in.rows)))
		for i := 1; i < len(cases); i++ {
			require.Greater(t, cases[i].cut, cases[i-1].cut)
			require.Equal(t, cases[i].state, cases[i-1].state)
		}
		require.Equal(t, in.rows[len(in.rows)-1].Pos, cases[len(cases)-1].cut, "the last prefix is the whole ledger")
	}
}
