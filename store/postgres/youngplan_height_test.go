//go:build integration

package postgres_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The classifier of #12ff4e's deciding input (sessionPkeyHeight): the two
// startup costs survey12ff4e-20261214T0219Z observed, 0.14 (the shorter
// tree, run 1) and 0.27 (the taller, runs 4 and 9), fall in their bands, and
// a cost in neither band is not classified, which fails the survey.
func TestTheSessionPkeysHeightIsReadFromItsStartupCost(t *testing.T) {
	for _, c := range []struct {
		startup  float64
		tall, ok bool
	}{
		{0.14, false, true},
		{0.27, true, true},
		{0.05, false, false},
		{0.40, false, false},
	} {
		tall, ok := sessionPkeyHeight(c.startup)
		assert.Equal(t, c.ok, ok, "%.2f classified", c.startup)
		assert.Equal(t, c.tall, tall, "%.2f taller", c.startup)
	}
}

// setColumn puts a column into a verdict, or takes it out, keeping the
// others and their order; a verdict left with no column is green.
func TestSetColumnEditsOnlyItsColumn(t *testing.T) {
	want := map[string]string{"a": "red: held, fresh", "b": "red: held", "c": "red: fresh"}
	setColumn(want, "a", "fresh", false)
	setColumn(want, "b", "fresh", true)
	setColumn(want, "c", "fresh", false)
	setColumn(want, "d", "fresh", true)
	setColumn(want, "d", "held", true)
	setColumn(want, "a", "held", false)
	assert.Equal(t, map[string]string{"b": "red: held, fresh", "d": "red: held, fresh"}, want)
}

// The check of #12ff4e's analyzed young cell (heightExpected), both columns,
// both bands: each column's colour is reported as observed, whichever tree
// was read at the end (the held column's plan was kept from a moment the
// test cannot name), and anything that is not the near tie fails: a red for
// another node or table, a red in analyzed grown, another state, a startup
// cost in neither band.
func TestTheHeightDecidesBothColumns(t *testing.T) {
	seq := func(startup float64, red bool) heightColumn {
		return heightColumn{startup: startup, red: red, node: "Seq Scan on session", table: "session"}
	}
	for _, c := range []struct {
		name     string
		state    string
		cols     [2]heightColumn
		grownRed bool
		want     [2]bool
		fail     string
	}{
		{"tall tree, held and fresh red", watchedState, [2]heightColumn{seq(0.27, true), seq(0.27, true)}, false, [2]bool{true, true}, ""},
		{"short tree, green", watchedState, [2]heightColumn{seq(0.14, false), seq(0.14, false)}, false, [2]bool{false, false}, ""},
		{"fresh red on a short tree", watchedState, [2]heightColumn{seq(0.14, false), seq(0.14, true)}, false, [2]bool{false, true}, ""},
		{"held red for a bitmap scan", watchedState, [2]heightColumn{{startup: 0.27, red: true, node: "Bitmap Heap Scan on session", table: "session"}, seq(0.27, true)}, false, [2]bool{}, "Bitmap Heap Scan"},
		{"fresh red on another table", watchedState, [2]heightColumn{seq(0.27, true), {startup: 0.27, red: true, node: "Seq Scan on agent", table: "agent"}}, false, [2]bool{}, "agent"},
		{"red in analyzed grown", watchedState, [2]heightColumn{seq(0.27, true), seq(0.27, true)}, true, [2]bool{}, "analyzed grown"},
		{"another state", "no statistics", [2]heightColumn{seq(0.27, true), seq(0.27, true)}, false, [2]bool{}, "no statistics"},
		{"held startup below the bands", watchedState, [2]heightColumn{seq(0.05, true), seq(0.27, true)}, false, [2]bool{}, "neither band"},
		{"fresh startup above the bands", watchedState, [2]heightColumn{seq(0.27, true), seq(0.40, true)}, false, [2]bool{}, "neither band"},
		{"tall tree, held listed red", watchedState, [2]heightColumn{{startup: 0.27, red: true, node: "Seq Scan on session", table: "session", listed: true}, seq(0.27, true)}, false, [2]bool{false, true}, ""},
		// pull request 881's stress run 49528492767: the taller tree measured
		// at the end (0.2700 on both connections), the held connection's
		// kept page plan the index scan (green), the fresh one red; its
		// integration run 49528487052 read 0.1400 and both green. The held
		// verdict follows Postgres's generic-or-custom choice of its kept
		// plan, made at another moment than the reading: reported, not
		// asserted.
		{"881: tall tree, held kept green, fresh red", watchedState, [2]heightColumn{seq(0.27, false), seq(0.27, true)}, false, [2]bool{false, true}, ""},
		{"a kept plan from the taller moment, read on the shorter tree", watchedState, [2]heightColumn{seq(0.14, true), seq(0.14, false)}, false, [2]bool{true, false}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := heightExpected(c.state, c.cols, c.grownRed)
			if c.fail != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), c.fail)
				}
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// decideWatched reads the watched cell from the survey's results the way
// surveyState keys them, without the state, and reports each column's
// colour into the verdicts, which carry the state. PR 880 looked the cell up
// by the verdict's key, never found it, and so saw every column green, and
// none of its tripwires could fire. Here every tripwire is made to fire
// through the same lookup, and a cell the lookup cannot find fails loudly.
// The first case is PR 881's stress run 49528492767: the taller tree on both
// connections, held kept green, fresh red, which must come out as red on
// fresh alone.
func TestDecideWatchedReadsTheCellAndEveryTripwireFires(t *testing.T) {
	seq := func(red bool) *cellOf {
		return &cellOf{red: red, worst: scanRead{node: "Seq Scan on session", table: "session"}}
	}
	index := &cellOf{worst: scanRead{node: "Index Scan using session_pkey on session", table: "session"}}
	result := func(held, fresh, grown *cellOf, startup float64) surveyResult {
		var r surveyResult
		r.cells = [3]map[string]*cellOf{{}, {}, {}}
		for i, c := range []*cellOf{held, fresh, grown} {
			if c != nil {
				r.cells[i][watchedKey] = c
			}
		}
		r.pkeyStartup = [2]float64{startup, startup}
		return r
	}
	k := watchedState + " | " + watchedKey
	for _, c := range []struct {
		name  string
		r     surveyResult
		state string
		want  map[string]string
		fail  string
	}{
		{"881: held kept green, fresh red", result(index, seq(true), index, 0.27), watchedState, map[string]string{k: "red: fresh"}, ""},
		{"both green on the shorter tree", result(index, index, index, 0.14), watchedState, map[string]string{}, ""},
		{"a red on another node", result(&cellOf{red: true, worst: scanRead{node: "Bitmap Heap Scan on session", table: "session"}}, index, index, 0.27), watchedState, nil, "Bitmap Heap Scan"},
		{"a red on another table", result(index, &cellOf{red: true, worst: scanRead{node: "Seq Scan on agent", table: "agent"}}, index, 0.27), watchedState, nil, "on agent"},
		{"a red in analyzed grown", result(index, index, seq(true), 0.27), watchedState, nil, "analyzed grown"},
		{"a startup cost in neither band", result(index, index, index, 0.40), watchedState, nil, "neither band"},
		{"another state", result(index, index, index, 0.14), "no statistics", nil, "no statistics"},
		{"the held column without the cell", result(nil, index, index, 0.14), watchedState, nil, "held column holds no cell"},
		{"the fresh column without the cell", result(index, nil, index, 0.14), watchedState, nil, "fresh column holds no cell"},
		{"analyzed grown without the cell", result(index, index, nil, 0.14), watchedState, nil, "analyzed grown column holds no cell"},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := map[string]string{}
			_, err := decideWatched(want, c.state, c.r)
			if c.fail != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), c.fail)
				}
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, c.want, want)
		})
	}
}
