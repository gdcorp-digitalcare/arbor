package usecase

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// everyCut carries the walk's fold over in's rows cut by cut (every row: a
// write's end or inside a write) under st, each book the reference's at its
// cut, and no walk again from the first row but under the lagging read;
// the fold's counts at the end.
func everyCut(t *testing.T, in *ledgerInput, st gridState) walkStats {
	t.Helper()
	fold := testFold()
	placed := 0
	for k := range in.rows {
		rows := in.rows[:k+1]
		r := in.readAt(st, rows)
		grades := gradesTo(in.grades, rows[k].Pos)
		v, lrows, _ := fold.advance(r, rows)
		got := r.assembledOverCounted(rows, grades, v, lrows, &placed).book
		if d := in.checkBook(st, k, r, grades, got); len(d) > 0 {
			t.Fatalf("%s, state %s, cut at row %d (pos %d), the write ended %v:\n  %s", in.name, st.name, k, rows[k].Pos, rows[k].ForkPoint, strings.Join(d, "\n  "))
		}
	}
	s := fold.walk.stats()
	s.judged = placed
	if st.name != "lagging" {
		require.Zero(t, s.rebuilds, "%s, state %s: the fold walked again from the first row", in.name, st.name)
	}
	return s
}

// everyCutSubset is the unit suite's share of the every-cut walk
// (TestWalkTheWalkFoldIsTheReferenceAtEveryCut runs every input under every
// state, under the integration tag): each of the ten built ledgers under one
// named state, every state of the grid and the lagging read at least once.
// Fixed, never drawn: a failure here reproduces as it is.
var everyCutSubset = []struct{ input, state string }{
	{"built-workspace-again", "held"},
	{"built-join-again", "receiving"},
	{"built-door", "at-rest"},
	{"built-parks", "parked"},
	{"built-crashes", "retry-pending"},
	{"built-timers", "lagging"},
	{"built-late-schedule", "captured"},
	{"built-approval-again", "parked-resumable"},
	{"built-grades", "lagging"},
	{"built-relay-again", "receiving"},
	{"built-grades-cases", "held"},
}

// The walk's fold is the reference at every cut of each built ledger under
// its named state (everyCutSubset), under -race in the unit suite.
func TestWalkTheWalkFoldAtEveryCutOfTheBuiltLedgers(t *testing.T) {
	ins := map[string]*ledgerInput{}
	for _, in := range builtWalkLedgers(t) {
		ins[in.name] = in
	}
	states := map[string]gridState{}
	for _, st := range walkGrid() {
		states[st.name] = st
	}
	covered := map[string]bool{}
	for _, c := range everyCutSubset {
		in, st := ins[c.input], states[c.state]
		require.NotNil(t, in, c.input)
		require.NotEmpty(t, st.name, c.state)
		covered[c.input], covered[c.state] = true, true
		t.Run(c.input+"/"+c.state, func(t *testing.T) {
			t.Parallel()
			everyCut(t, in, st)
		})
	}
	for name := range ins {
		require.True(t, covered[name], "built ledger %s has no state in the subset", name)
	}
	for name := range states {
		require.True(t, covered[name], "state %s has no built ledger in the subset", name)
	}
}
