package usecase

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The activity walk as a fold (step 4) held to the reference: at every cut
// of every input under every state of the grid, the book the fold serves
// (its activities, and what view/ledger and the forward reads take from
// it: the links, the turns, their activities and order, the serves, the
// join answers, each turn's activity and the steps an act claimed) is the
// reference's walk from the first row over the reference's rows.

// bookDigest is what a book serves beside its activities, as text.
func bookDigest(b *activityBook) string {
	var out strings.Builder
	link := b.linkMap()
	steps := make([]int64, 0, len(link))
	for s := range link {
		steps = append(steps, s)
	}
	sort.Slice(steps, func(i, j int) bool { return steps[i] < steps[j] })
	for _, s := range steps {
		l := link[s]
		fmt.Fprintf(&out, "link %d %s %s\n", s, l.ID, l.Key)
	}
	for _, k := range b.order {
		t := b.turn(k)
		i, _ := b.turnIndex(k)
		fmt.Fprintf(&out, "turn %s@%d %s %s %v %d\n", k.agent, k.epoch, t.activity, jsonOfAny(t.ActivityTurn), t.steps, i)
		if ab := b.turnAct(k); ab != nil {
			var owned []int64
			for _, n := range t.steps {
				if ab.owner[n] != nil {
					owned = append(owned, n)
				}
			}
			fmt.Fprintf(&out, "  of %s owned %v\n", ab.a.ID, owned)
		}
	}
	agents := b.agentMap()
	for _, a := range sortedKeys(agents) {
		fmt.Fprintf(&out, "agent %s %v\n", a, agents[a])
	}
	fmt.Fprintf(&out, "serves %s\njoins %s\n", jsonOfAny(b.servesMap()), jsonOfAny(b.joinsMap()))
	for _, ab := range b.activities().Each() {
		fmt.Fprintf(&out, "activity %s first %d turns %s\n", ab.a.ID, ab.firstPos, jsonOfAny(ab.stepTurn))
	}
	return out.String()
}

func jsonOfAny(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// bookDiff is the difference between two books: their activities, then
// the rest.
func bookDiff(want, got *activityBook) []string {
	if d := activityDiff(shownActivities(want), shownActivities(got)); len(d) > 0 {
		return d
	}
	w, g := strings.Split(bookDigest(want), "\n"), strings.Split(bookDigest(got), "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return []string{fmt.Sprintf("book line %d: want %q, got %q", i, a, b)}
		}
	}
	return nil
}

// gradesTo is the grades whose window ends at or before cut.
func gradesTo(grades []LedgerGrade, cut int64) []LedgerGrade {
	var out []LedgerGrade
	for _, g := range grades {
		if g.ToPos <= cut {
			out = append(out, g)
		}
	}
	return out
}

// references is the reference's book at each (input, state, cut, grades)
// as text, walked once and shared by the fold's tests (they compare the
// fold at the same cuts from different histories).
var references sync.Map

// bookText is a book as the fold's tests compare it.
func bookText(b *activityBook) string { return jsonOfAny(shownActivities(b)) + "\n" + bookDigest(b) }

// checkBook is got's difference from the reference at the input's first
// k+1 rows read as r under st with grades (nil: none).
func (in *ledgerInput) checkBook(st gridState, k int, r sessionRead, grades []LedgerGrade, got *activityBook) []string {
	key := fmt.Sprintf("%s|%s|%d|%d", in.name, st.name, k, len(grades))
	want, ok := references.Load(key)
	if !ok {
		want = bookText(r.walkOver(in.rows[:k+1], grades, nil, nil).book)
		references.Store(key, want)
	}
	if got == nil || want.(string) == bookText(got) {
		return nil // nil: the reference walked, nothing compared
	}
	if d := bookDiff(r.walkOver(in.rows[:k+1], grades, nil, nil).book, got); len(d) > 0 {
		return d
	}
	return []string{"the books' text differs"}
}

// walkInputs is every input the walk's fold is held to.
func walkInputs(t testing.TB) []*ledgerInput {
	return append(foldInputs(t), builtWalkLedgers(t)...)
}

// builtWalkLedgers is sessions built for what the walk folds across writes,
// each an area the captures reach in one session and at the cut shapes
// that session happens to pass through (docs/2026-11-13-design-activity-assembler.md
// "The harness's known reach"); every test of the fold runs them under the
// grid and the lagging read (the snapshot behind its ledger by a write):
//
//   - built-workspace-again: the workspace capture's shell call (held, the
//     inline workspace serving it across three writes, its coding.* facts
//     the act's words, answered) once more, so an inline child serves its
//     parent in an activity the fold holds settled from earlier writes;
//   - built-join-again: the join that times out (two children spawned, one
//     reports, the deadline wakes the parent) joined again;
//   - built-door: refusals at the door before the actor's first step (an
//     idle actor's activity of its own until that step takes them), while
//     its activity is open, and after it closed;
//   - built-parks: crashes and a park, an unpark, crashes and a park again;
//   - built-crashes: a crash mid-turn and its retry, twice;
//   - built-timers: timers set and withdrawn, then the ticker's, again;
//   - built-late-schedule: a schedule's firing recorded a write after the
//     turn that read its message (FireSchedule appends it on its own), so
//     the fold walks again from the first row, as the reference reads it;
//   - built-approval-again: an approval asked of a person and answered,
//     twice;
//   - built-grades: grades for closed activities, one judging a window that
//     ends mid-activity (its act inserted before later acts);
//   - built-relay-again: the relay's re-emissions, again;
//   - built-grades-cases: every case of the grades' overlay (step 6;
//     builtGradeCases says each).
func builtWalkLedgers(t testing.TB) []*ledgerInput {
	again := func(name, from string, tail func(e domain.LedgerEntry) bool, copies int) *ledgerInput {
		in := *capturedNamed(t, from)
		n := 0
		for _, e := range in.rows {
			if tail(e) {
				n++
			}
		}
		out := repeatedLedger(in, tail, len(in.rows)+copies*n)
		out.name, out.view, out.actors = name, nil, nil
		return &out
	}
	between := func(lo, hi int64) func(domain.LedgerEntry) bool {
		return func(e domain.LedgerEntry) bool { return e.Pos >= lo && e.Pos <= hi }
	}
	var out []*ledgerInput
	out = append(out, again("built-workspace-again", "workspace", between(13, 30), 1))
	out = append(out, again("built-join-again", "join-timed-out", between(14, 31), 1))
	out = append(out, builtDoor())
	// parked, then unparked, then crashed and parked again
	parked := *capturedNamed(t, "parked")
	last := parked.rows[len(parked.rows)-1]
	parked.rows = append(append([]domain.LedgerEntry(nil), parked.rows...), domain.LedgerEntry{Pos: last.Pos + 1, Entry: domain.EntryEvent,
		Kind: domain.LedgerEventUnpark, FromAgent: last.FromAgent, At: last.At.Add(time.Second), ForkPoint: true})
	parks := repeatedLedger(parked, func(e domain.LedgerEntry) bool { return e.Pos >= 6 }, len(parked.rows)+11)
	parks.name, parks.view, parks.actors = "built-parks", nil, nil
	out = append(out, &parks)
	out = append(out, again("built-crashes", "crash-retry", between(3, 11), 1))
	timers := again("built-timers", "timers", between(3, 19), 1)
	out = append(out, timers)
	// the schedule's firing after the turn that read its message
	sched := *capturedNamed(t, "schedule")
	sched.name, sched.view, sched.actors = "built-late-schedule", nil, nil
	var rows []domain.LedgerEntry
	var fired domain.LedgerEntry
	for _, e := range sched.rows {
		if e.Kind == domain.LedgerEventScheduleFired {
			fired = e
			continue
		}
		rows = append(rows, e)
	}
	fired.Pos, fired.At, fired.ForkPoint = rows[len(rows)-1].Pos+1, rows[len(rows)-1].At.Add(time.Second), true
	sched.rows = append(rows, fired)
	out = append(out, &sched)
	out = append(out, again("built-approval-again", "approval", between(3, 19), 1))
	grades := again("built-grades", "judged", func(e domain.LedgerEntry) bool { return e.Pos == 3 || e.Pos >= 6 }, 1)
	value, threshold := 0.9, 0.7
	grades.grades = append(append([]LedgerGrade(nil), grades.grades...),
		LedgerGrade{Eval: "mid", Version: 1, Actors: []string{grades.agents[0].ID}, FromPos: 6, ToPos: 8, Value: &value, Threshold: &threshold, ID: "g-mid", At: grades.rows[len(grades.rows)-1].At},
		LedgerGrade{Eval: "late", Version: 2, Actors: []string{grades.agents[0].ID}, FromPos: 20, ToPos: 25, Value: &threshold, ID: "g-late", At: grades.rows[len(grades.rows)-1].At},
		LedgerGrade{Eval: "whole", Version: 1, FromPos: 1, ToPos: grades.rows[len(grades.rows)-1].Pos, Value: &value})
	out = append(out, grades)
	out = append(out, again("built-relay-again", "relay", between(33, 39), 1))
	out = append(out, builtGradeCases(t))
	return out
}

// builtDoor is a back office refusing a customer at its door before its
// first step, while it works, and after.
func builtDoor() *ledgerInput {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	var rows []domain.LedgerEntry
	pos := int64(0)
	add := func(e domain.LedgerEntry) int64 {
		pos++
		e.Pos, e.At = pos, t0.Add(time.Duration(pos)*time.Second)
		if e.Entry == "message" {
			e.Seq = pos
		}
		rows = append(rows, e)
		return pos
	}
	end := func() { rows[len(rows)-1].ForkPoint = true }
	refuse := func(why string) int64 {
		add(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventRefusedAtDoor, FromAgent: "back-1",
			Payload: json.RawMessage(`{"participant":"p1","role":"customer","reason":"` + why + `"}`)})
		seq := add(domain.LedgerEntry{Entry: "message", Kind: string(domain.KindInboxRefused), ToAgent: "back-1", Payload: json.RawMessage(`{"role":"customer"}`)})
		end()
		return seq
	}
	consume := func(seqs ...int64) {
		for _, seq := range seqs {
			for _, e := range rows {
				if e.Pos == seq {
					add(domain.LedgerEntry{Entry: "processed", Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Seq: seq, Payload: e.Payload, Speaker: e.Speaker})
				}
			}
		}
	}
	step := func(epoch int64, n int, final bool, summary string) {
		var notes []domain.Note
		if summary != "" {
			notes = append(notes, domain.SummaryNote(summary))
		}
		add(domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: "back-1", Step: &domain.TurnStep{AgentID: "back-1", Epoch: epoch, Step: n, Final: final, Notes: notes}})
		end()
	}
	// refused before its first step: an activity of its own while idle
	r1 := refuse("closed for the night")
	r2 := refuse("still closed")
	// a handoff wakes it; its first step counts the refusals
	h := add(domain.LedgerEntry{Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Payload: json.RawMessage(`{"text":"look"}`)})
	end()
	consume(r1, r2, h)
	step(1, 1, false, "looking")
	// refused while it works
	r3 := refuse("busy")
	consume(r3)
	step(1, 2, true, "filed it")
	// refused after its activity closed, then a later turn counts it
	r4 := refuse("filed")
	h2 := add(domain.LedgerEntry{Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Payload: json.RawMessage(`{"text":"again"}`)})
	end()
	consume(r4, h2)
	step(2, 1, true, "filed again")
	agents[1].Epoch, agents[1].FinalEpoch = 2, 2
	return &ledgerInput{name: "built-door", s: s, agents: agents, now: rows[len(rows)-1].At.Add(time.Minute), rows: rows}
}

// laggingState is the session read before the prefix's last write
// committed: the actors that write named first (a child it spawned, or
// whose first row it is) and the participants it let join are not read
// yet, and a close it made is not (the snapshot behind its ledger, as
// step 3's built ledgers have it, and catching up at the next prefix).
func laggingState() gridState {
	return gridState{"lagging", func(in ledgerInput, rows []domain.LedgerEntry) ([]domain.Agent, Stuck) {
		agents, stuck := in.agents, in.stuck
		start := len(rows) - 1
		for start > 0 && !rows[start-1].ForkPoint {
			start--
		}
		seen := map[string]bool{}
		for _, e := range rows[:start] {
			seen[e.FromAgent], seen[e.ToAgent] = true, true
			if e.Step != nil {
				seen[e.Step.AgentID] = true
			}
		}
		last := rows[start:]
		lo, hi := last[0].Pos, last[len(last)-1].Pos
		var out []domain.Agent
		for _, a := range agents {
			if a.ParentID != "" && !seen[a.ID] {
				continue // spawned in the write the read did not see, or later
			}
			if a.ClosedPos >= lo && a.ClosedPos <= hi {
				a.ClosedPos, a.ClosedAt, a.Status = 0, nil, domain.AgentRunning
			}
			out = append(out, a)
		}
		return out, stuck
	}}
}

// walkGrid is the harness's states and the lagging read.
func walkGrid() []gridState { return append(stateGrid(), laggingState()) }

// readAt is the input read at a prefix under a state.
func (in *ledgerInput) readAt(st gridState, rows []domain.LedgerEntry) sessionRead {
	agents, stuck := st.make(*in, rows)
	r := in.opsRead(agents, stuck, in.now)
	if st.name == "lagging" {
		r.get.Session.Participants = laggedPeople(in.s.Participants, rows)
	}
	return r
}

// laggedPeople is the participants without those the prefix's last write
// let join.
func laggedPeople(people []domain.Participant, rows []domain.LedgerEntry) []domain.Participant {
	start := len(rows) - 1
	for start > 0 && !rows[start-1].ForkPoint {
		start--
	}
	joined := map[string]bool{}
	for _, e := range rows[start:] {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventParticipantJoined {
			var p struct {
				Participant string `json:"participant"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			joined[p.Participant] = true
		}
	}
	var out []domain.Participant
	for _, p := range people {
		if !joined[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

// Readers of a session's books at older heads (as the floor holds them)
// while one assembly folds the walk on: each reader's book is the
// reference at its own head, read whole and forward, every time, under
// -race; and none waits on a fold it does not need: with the walk's mutex
// held (by the test, the folding assembly stopped at it before its next
// book), every reader reads every book it has to the end, and only then is
// the mutex let go. Nothing sends on a channel while the fold holds it.
func TestWalkReadersOfOlderBooksWhileTheWalkFolds(t *testing.T) {
	for _, name := range []string{"workspace", "team", "approval", "gen-3"} {
		var in *ledgerInput
		for _, x := range walkInputs(t) {
			if x.name == name {
				in = x
			}
		}
		require.NotNil(t, in, name)
		t.Run(name, func(t *testing.T) {
			ends := writeEnds(in.rows)
			type head struct {
				rows       []domain.LedgerEntry
				r          sessionRead
				want, fwd  string
				book       *activityBook
				cut, first int64
			}
			heads := make([]*head, len(ends))
			read := func(h *head, b *activityBook) (string, string) {
				var shown []*activityB
				for _, ab := range b.activities().Each() {
					if b.reaches(ab.a.Actor) {
						shown = append(shown, ab)
					}
				}
				f := activityForward(SessionActivityView{}, h.rows, b, shown, h.first, MaxActivityViewLimit, h.r.seenTo(h.rows), "", b.overlaidActivities(h.r, stateMoved{overlay: true}, h.first))
				return jsonOfAny(shownActivities(b)) + bookDigest(b), jsonOfAny(f.Activities)
			}
			for i, e := range ends {
				rows := in.rows[:e+1]
				h := &head{rows: rows, r: in.readAt(stateGrid()[0], rows), cut: rows[e].Pos, first: in.rows[ends[max(i-1, 0)]].Pos}
				h.want, h.fwd = read(h, h.r.walkOver(rows, gradesTo(in.grades, h.cut), nil, nil).book)
				heads[i] = h
			}
			fold := testFold()
			mid := len(ends) / 2
			reached, locked := make(chan struct{}), make(chan struct{})
			var mu sync.Mutex
			published := 0
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i, h := range heads {
					if i == mid {
						// the books before it published: the test takes the
						// walk's mutex, and this book waits on it
						reached <- struct{}{}
						<-locked
					}
					v, lrows, _ := fold.advance(h.r, h.rows)
					b := h.r.assembledOverGraded(h.rows, gradesTo(in.grades, h.cut), v, lrows).book
					mu.Lock()
					heads[i].book, published = b, i+1
					mu.Unlock()
				}
			}()
			pass := func() error {
				mu.Lock()
				n := published
				mu.Unlock()
				for _, h := range heads[:n] {
					if got, fwd := read(h, h.book); got != h.want || fwd != h.fwd {
						return fmt.Errorf("the book at pos %d is not the reference's", h.cut)
					}
				}
				return nil
			}
			var wg sync.WaitGroup
			errs := make(chan error, 8)
			stop := make(chan struct{})
			for k := 0; k < 4; k++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						if err := pass(); err != nil {
							errs <- err
							return
						}
						select {
						case <-stop:
							return
						default:
						}
					}
				}()
			}
			select {
			case <-reached:
			case <-time.After(30 * time.Second):
				t.Fatal("the fold never reached the hold")
			}
			fold.walk.mu.Lock()
			close(locked)
			// the walk's mutex is held, the fold stopped at it: older books
			// are read to the end
			passed := make(chan error, 1)
			go func() { passed <- pass() }()
			select {
			case err := <-passed:
				require.NoError(t, err)
			case <-time.After(30 * time.Second):
				t.Fatal("a reader of an older book waited on the fold")
			}
			mu.Lock()
			require.Equal(t, mid, published, "the books before the hold")
			mu.Unlock()
			fold.walk.mu.Unlock()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the fold never finished")
			}
			close(stop)
			wg.Wait()
			close(errs)
			for err := range errs {
				require.NoError(t, err)
			}
			require.NoError(t, pass())
		})
	}
}

// The built ledgers make what they are built for, as the reference reads
// them: each area's acts at least twice, in the shapes the list above says.
func TestTheBuiltWalkLedgersMakeWhatTheyAreBuiltFor(t *testing.T) {
	ins := map[string]*ledgerInput{}
	for _, in := range builtWalkLedgers(t) {
		ins[in.name] = in
	}
	whole := func(name string) []Activity {
		in := ins[name]
		require.NotNil(t, in, name)
		return referenceActivities(in.opsRead(in.agents, in.stuck, in.now), in.rows, in.grades)
	}
	count := func(as []Activity, ok func(Act) bool) int {
		n := 0
		for _, a := range as {
			for _, act := range a.Acts {
				if ok(act) {
					n++
				}
			}
		}
		return n
	}
	require.GreaterOrEqual(t, count(whole("built-workspace-again"), func(a Act) bool { return a.Kind == ActAsked && a.Served != nil && a.Served.Steps > 1 }), 2)
	require.GreaterOrEqual(t, count(whole("built-join-again"), func(a Act) bool { return a.Kind == ActWaited && a.Ended == "timed_out" }), 2)
	door := ins["built-door"]
	idle := referenceActivities(door.opsRead(door.agents, door.stuck, door.now), door.rows[:2], nil)
	require.Len(t, idle, 1, "refused before its first step: an activity of its own")
	require.Equal(t, ActRefused, idle[0].Acts[0].Kind)
	require.Equal(t, 4, count(whole("built-door"), func(a Act) bool { return a.Kind == ActRefused }))
	require.GreaterOrEqual(t, count(whole("built-parks"), func(a Act) bool { return a.Kind == ActParked }), 2)
	require.GreaterOrEqual(t, count(whole("built-crashes"), func(a Act) bool { return a.Kind == ActCrashed && a.Failure.Retrying }), 2)
	require.GreaterOrEqual(t, count(whole("built-timers"), func(a Act) bool { return len(a.Timers) > 0 }), 2)
	require.GreaterOrEqual(t, count(whole("built-approval-again"), func(a Act) bool { return a.Type == "approval" && a.Answer != "" }), 2)
	require.GreaterOrEqual(t, count(whole("built-relay-again"), func(a Act) bool { return a.Copy != nil && a.Copy.Kind == CopyRelay }), 2)
	// a schedule's firing after its turn: the cause names it once it lands,
	// and the fold names it at the firing's own row (walkTrack.fire), never
	// walking again from the first row, the reference's at every write's end
	sched := whole("built-late-schedule")
	named := false
	for _, a := range sched {
		for _, c := range a.Causes {
			named = named || c.Kind == "schedule" && c.Schedule != ""
		}
	}
	require.True(t, named, "the late firing names the tick's schedule")
	in := ins["built-late-schedule"]
	fold := testFold()
	for _, e := range writeEnds(in.rows) {
		r := in.opsRead(in.agents, in.stuck, in.now)
		v, lrows, _ := fold.advance(r, in.rows[:e+1])
		got := r.assembledOver(in.rows[:e+1], v, lrows).book
		if d := bookDiff(r.walkOver(in.rows[:e+1], nil, nil, nil).book, got); len(d) > 0 {
			t.Fatalf("built-late-schedule at row %d:\n  %s", e, strings.Join(d, "\n  "))
		}
	}
	require.Zero(t, fold.walk.stats().rebuilds, "the late firing is folded at its own row")
	require.Zero(t, fold.walk.stats().refs)
	// a judged act inserted before a later act of a closed activity
	mid := false
	for i, a := range whole("built-grades") {
		for k, act := range a.Acts {
			if act.Kind == ActJudged && act.Grade != nil && act.Grade.ID == "g-mid" {
				mid = k < len(a.Acts)-1 && a.EndedAt != nil && i < len(whole("built-grades"))-1
			}
		}
	}
	require.True(t, mid, "g-mid's act is inside a closed activity")
}

// Grades move at one head with no row: one fold read with every grade,
// without one (removed), with it again, and with one replaced (a regrade:
// its value and time), each the reference's.
func TestWalkAGradeRemovedAndReplacedAtOneHead(t *testing.T) {
	for _, name := range []string{"built-grades", "judged"} {
		var in *ledgerInput
		for _, x := range walkInputs(t) {
			if x.name == name {
				in = x
			}
		}
		require.NotNil(t, in)
		r := in.opsRead(in.agents, in.stuck, in.now)
		all := in.grades
		regraded := append([]LedgerGrade(nil), all...)
		v0 := 0.1
		regraded[0].Value, regraded[0].At = &v0, regraded[0].At.Add(time.Hour)
		fold := testFold()
		for k, grades := range [][]LedgerGrade{all, all[1:], all[:len(all)-1], nil, all, regraded, all} {
			v, lrows, _ := fold.advance(r, in.rows)
			got := r.assembledOverGraded(in.rows, grades, v, lrows).book
			if d := bookDiff(r.walkOver(in.rows, grades, nil, nil).book, got); len(d) > 0 {
				t.Fatalf("%s, read %d with %d grades:\n  %s", name, k, len(grades), strings.Join(d, "\n  "))
			}
		}
		require.Zero(t, fold.walk.stats().rebuilds)
	}
}
