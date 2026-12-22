package domain_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// goodSnapshot is a session of one root that took two turns: a final step
// at 3 and another at 6, the first with a state note, every counter as the
// steps add up.
func goodSnapshot() domain.SessionSnapshot {
	step := func(pos int64, n int64, final bool, state string) domain.LedgerEntry {
		notes := []domain.Note(nil)
		if state != "" {
			body, _ := json.Marshal(map[string]string{"sha256": state})
			notes = append(notes, domain.Note{Type: domain.NoteState, Body: body})
		}
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, Step: &domain.TurnStep{
			AgentID: "root", Pos: pos, SessionStep: n, Final: final, Notes: notes,
			Processed: []int64{pos - 1}, Meter: domain.Meter{domain.CounterSteps: 1, "tokens": 10},
		}}
	}
	return domain.SessionSnapshot{
		Session: domain.Session{ID: "s1", Status: domain.SessionClosed, Meter: domain.Meter{domain.CounterSteps: 2, "tokens": 20}},
		Agents: []domain.Agent{{ID: "root", SessionID: "s1", TurnCount: 2, LastSessionStep: 2,
			Meter: domain.Meter{domain.CounterSteps: 2, "tokens": 20}}},
		Head: 6,
		Entries: []domain.LedgerEntry{
			{Pos: 2, Entry: "message", Seq: 2}, step(3, 1, true, "aa"),
			{Pos: 5, Entry: "message", Seq: 5}, step(6, 2, true, "bb"),
		},
	}
}

func has(string) (bool, error) { return true, nil }

func check(t *testing.T, snap domain.SessionSnapshot, present func(string) (bool, error)) []domain.CheckFinding {
	t.Helper()
	acc := domain.CheckAcc{}
	got, err := domain.CheckSnapshot(context.Background(), snap, &acc, true, func(_ context.Context, ref string) (bool, error) { return present(ref) })
	require.NoError(t, err)
	return got
}

func whats(fs []domain.CheckFinding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Check+":"+f.What)
	}
	return out
}

func TestACleanSnapshotHasNoFindings(t *testing.T) {
	assert.Empty(t, check(t, goodSnapshot(), has))
}

func TestAMissingStateBlobIsAWarning(t *testing.T) {
	got := check(t, goodSnapshot(), func(ref string) (bool, error) { return ref != domain.StateRef("bb"), nil })
	require.Len(t, got, 1)
	assert.Equal(t, domain.CheckBlob, got[0].Check)
	assert.Equal(t, domain.CheckSeverityWarn, got[0].Severity)
	assert.Equal(t, "s1", got[0].Session)
	assert.Contains(t, got[0].Detail, domain.StateRef("bb"))
}

func TestPositionDefects(t *testing.T) {
	for name, mutate := range map[string]func(*domain.SessionSnapshot){
		"a row past the head":              func(s *domain.SessionSnapshot) { s.Head = 5 },
		"positions that do not increase":   func(s *domain.SessionSnapshot) { s.Entries[2].Pos = 3 },
		"a step that consumed a later row": func(s *domain.SessionSnapshot) { s.Entries[1].Step.Processed = []int64{9} },
		"a step number that skips":         func(s *domain.SessionSnapshot) { s.Entries[3].Step.SessionStep = 4; s.Agents[0].LastSessionStep = 4 },
		"an actor closed past the head":    func(s *domain.SessionSnapshot) { s.Agents[0].ClosedPos = 99 },
		"a binding past the head":          func(s *domain.SessionSnapshot) { s.Bindings = []domain.Binding{{ID: "b", Position: 99}} },
	} {
		t.Run(name, func(t *testing.T) {
			snap := goodSnapshot()
			mutate(&snap)
			got := check(t, snap, has)
			require.NotEmpty(t, got)
			for _, f := range got {
				assert.Equal(t, domain.CheckPosition, f.Check, whats(got))
				assert.Equal(t, domain.CheckSeverityError, f.Severity)
			}
		})
	}
}

func TestCounterDefects(t *testing.T) {
	for name, mutate := range map[string]func(*domain.SessionSnapshot){
		"a turn count one high": func(s *domain.SessionSnapshot) { s.Agents[0].TurnCount = 3 },
		"an actor meter one high": func(s *domain.SessionSnapshot) {
			s.Agents[0].Meter = domain.Meter{domain.CounterSteps: 2, "tokens": 21}
		},
		"the session's steps high": func(s *domain.SessionSnapshot) { s.Session.Meter = domain.Meter{domain.CounterSteps: 3, "tokens": 20} },
		"an actor's last step":     func(s *domain.SessionSnapshot) { s.Agents[0].LastSessionStep = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			snap := goodSnapshot()
			mutate(&snap)
			got := check(t, snap, has)
			require.NotEmpty(t, got)
			assert.Equal(t, domain.CheckCounter, got[0].Check, whats(got))
			assert.Equal(t, domain.CheckSeverityError, got[0].Severity)
		})
	}
}

// A ledger read in pages, the accumulators carried through the cursor's JSON,
// finds what one whole read finds, and the counters are judged only on the last page.
func TestPagedCheckEqualsWholeCheck(t *testing.T) {
	snap := goodSnapshot()
	snap.Agents[0].TurnCount = 3 // a defect only the fold sees
	whole := check(t, snap, has)
	require.NotEmpty(t, whole)

	acc := domain.CheckAcc{}
	var paged []domain.CheckFinding
	for i := 0; i < len(snap.Entries); i++ {
		part := snap
		part.Entries = snap.Entries[i : i+1]
		raw, err := json.Marshal(acc)
		require.NoError(t, err)
		acc = domain.CheckAcc{}
		require.NoError(t, json.Unmarshal(raw, &acc))
		got, err := domain.CheckSnapshot(context.Background(), part, &acc, i == len(snap.Entries)-1,
			func(context.Context, string) (bool, error) { return true, nil })
		require.NoError(t, err)
		paged = append(paged, got...)
	}
	assert.Equal(t, whats(whole), whats(paged))
}

func TestSnapshotOfArchiveIsTheSnapshotOfItsRows(t *testing.T) {
	snap := goodSnapshot()
	arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Entries: snap.Entries, Bindings: snap.Bindings}
	got := domain.SnapshotOfArchive(arc)
	assert.Equal(t, snap.Session.ID, got.Session.ID)
	assert.Equal(t, snap.Head, got.Head)
	assert.Equal(t, snap.Entries, got.Entries)
	assert.Len(t, got.Steps, 2)
	assert.Empty(t, check(t, got, has))
}

// manyActors is a closed session of n actors that each took two turns, their
// steps interleaved, every counter as the steps add up.
func manyActors(n int) domain.SessionSnapshot {
	snap := domain.SessionSnapshot{Session: domain.Session{ID: "s1", Status: domain.SessionClosed}}
	pos, stepNo := int64(1), int64(0)
	total := domain.Meter{}
	for round := range 2 {
		for i := range n {
			id := "a" + string(rune('a'+i))
			pos++
			stepNo++
			m := domain.Meter{domain.CounterSteps: 1, "tokens": int64(10 * (i + 1))}
			total = total.Plus(m)
			note, _ := json.Marshal(map[string]string{"sha256": fmt.Sprintf("st-%s-%d", id, round)})
			snap.Entries = append(snap.Entries, domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, Step: &domain.TurnStep{
				AgentID: id, Pos: pos, SessionStep: stepNo, Final: round == 1, Processed: []int64{pos - 1}, Meter: m,
				Notes: []domain.Note{{Type: domain.NoteState, Body: note}}}})
		}
	}
	for i := range n {
		snap.Agents = append(snap.Agents, domain.Agent{ID: "a" + string(rune('a'+i)), SessionID: "s1", TurnCount: 1, LastSessionStep: int64(n + i + 1),
			Meter: domain.Meter{domain.CounterSteps: 2, "tokens": int64(20 * (i + 1))}})
	}
	snap.Session.Meter = total
	snap.Head = pos
	return snap
}

// A session with more actors than the cap is folded in rounds: the ledger is
// read again from its start for the next actors, the accumulators the cursor
// carries never pass the cap, nothing is counted twice, and the findings are
// those of the unbounded fold.
func TestACappedFoldFindsWhatTheUnboundedFoldFindsAndCarriesAtMostTheCap(t *testing.T) {
	ctx := context.Background()
	snap := manyActors(7)
	snap.Agents[5].TurnCount = 9                     // a counter defect on an actor of the last round
	snap.Agents[1].Meter = domain.Meter{"tokens": 1} // and one on the first
	snap.Entries[10].Pos = snap.Entries[9].Pos       // a position that does not increase
	snap.Bindings = []domain.Binding{{ID: "b", Position: 99}}
	lost := domain.StateRef("st-ag-1") // the last actor by id lost a state document
	present := func(_ context.Context, ref string) (bool, error) { return ref != lost, nil }
	want := check(t, snap, func(ref string) (bool, error) { return present(context.Background(), ref) })
	require.NotEmpty(t, want)
	assert.Contains(t, whats(want), "blob:blob.state")

	const capActors = 3
	for _, pageSize := range []int{100, 4, 1} {
		acc := domain.CheckAcc{Cap: capActors}
		var got []domain.CheckFinding
		rounds, idx := 0, 0
		for guard := 0; ; guard++ {
			require.Less(t, guard, 1000, "the fold ends")
			page := snap.Entries[idx:min(idx+pageSize, len(snap.Entries))]
			p := snap
			p.Entries = page
			idx += len(page)
			last := len(page) < pageSize
			fs, err := domain.CheckSnapshot(ctx, p, &acc, last, present)
			require.NoError(t, err)
			got = append(got, fs...)
			assert.LessOrEqual(t, len(acc.Actors), capActors, "the cursor carries at most the cap")
			if !last {
				continue
			}
			rounds++
			if !acc.Again {
				break
			}
			idx = 0 // the next round reads the ledger again from its start
		}
		assert.Equal(t, 3, rounds, "seven actors at three a round: three reads of the ledger (page size %d)", pageSize)
		assert.ElementsMatch(t, whats(want), whats(got), "page size %d", pageSize)
	}
}
