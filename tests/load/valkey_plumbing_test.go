package load_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/cli/soak"
)

// A configuration that needs a real server is left out, with a note for the
// report, when every configuration was asked for and the variable is unset;
// it fails with a plain message when it was asked for by name; and runs when
// the variable is set.
func TestAConfigurationNeedingAServerIsLeftOutOrFails(t *testing.T) {
	all := []config{{name: "sqlite"}, {name: "two-nodes"}, {name: "two-nodes-valkey", needs: "ARBOR_VALKEY_SERVER"}}
	unset := func(string) string { return "" }
	set := func(string) string { return "/x/valkey-server" }
	names := func(cs []config) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.name)
		}
		return out
	}

	run, notes, err := selectConfigs(all, nil, unset)
	require.NoError(t, err)
	assert.Equal(t, []string{"sqlite", "two-nodes"}, names(run))
	assert.Equal(t, []string{"two-nodes-valkey was left out of this run for want of ARBOR_VALKEY_SERVER"}, notes)

	_, _, err = selectConfigs(all, map[string]bool{"two-nodes-valkey": true}, unset)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LOAD_CONFIGS asks for two-nodes-valkey, which needs ARBOR_VALKEY_SERVER")
	assert.Contains(t, err.Error(), "the run would measure nothing")

	run, notes, err = selectConfigs(all, map[string]bool{"two-nodes": true}, unset)
	require.NoError(t, err)
	assert.Equal(t, []string{"two-nodes"}, names(run))
	assert.Empty(t, notes, "a configuration not asked for is not a note")

	run, notes, err = selectConfigs(all, nil, set)
	require.NoError(t, err)
	assert.Equal(t, []string{"sqlite", "two-nodes", "two-nodes-valkey"}, names(run))
	assert.Empty(t, notes)

	// the day's report keeps the note once, in its head
	dir := t.TempDir()
	day := time.Date(2026, 11, 16, 1, 2, 3, 0, time.UTC)
	require.NoError(t, recordWith(dir, day, notes, fakeRun("sqlite", 10, 0, 1, 500)))
	require.NoError(t, recordWith(dir, day, []string{"two-nodes-valkey was left out of this run for want of ARBOR_VALKEY_SERVER"}, fakeRun("sqlite", 10, 0, 2, 500)))
	require.NoError(t, recordWith(dir, day, []string{"two-nodes-valkey was left out of this run for want of ARBOR_VALKEY_SERVER"}, fakeRun("sqlite", 10, 0, 3, 500)))
	jp, mp := dayFiles(dir, day)
	_ = jp
	raw := readFile(t, mp)
	assert.Equal(t, 1, strings.Count(raw, "two-nodes-valkey was left out"))
}

func timedRun(turn, llm, commit, step soak.Dist) Run {
	r := fakeRun("two-nodes-valkey", 50, 0, 1, 100)
	r.Report.Drive.Node.TurnMS, r.Report.Drive.Node.LLMMS = turn, llm
	r.Report.Drive.Node.CommitMS, r.Report.Drive.Node.StepMS = commit, step
	return r
}

// The time table's sums are n x mean, its shares are of the turn's sum, per
// turn is a sum over the turns, and the two derived rows are differences.
func TestTheTimeTableAddsUp(t *testing.T) {
	// 10 turns of mean 100 ms (1000 ms); 20 steps of mean 40 ms (800 ms), of
	// which 10 model calls of mean 50 ms (500 ms) and 20 commits of mean 5 ms (100 ms)
	r := timedRun(soak.Dist{N: 10, Mean: 100, P50: 90, P95: 150, P99: 200},
		soak.Dist{N: 10, Mean: 50, P50: 48, P95: 60, P99: 70},
		soak.Dist{N: 20, Mean: 5, P50: 4, P95: 9, P99: 12},
		soak.Dist{N: 20, Mean: 40, P50: 35, P95: 80, P99: 90})
	tt := timeTable(r.Report, &ToolRead{N: 0})
	require.NotNil(t, tt)
	require.Len(t, tt.Rows, 6)
	byName := map[string]TimeRow{}
	for _, row := range tt.Rows {
		byName[row.Name] = row
	}
	turn := byName["turn"]
	assert.InDelta(t, 1000, turn.SumMS, 1e-9)
	assert.InDelta(t, 1.0, turn.Share, 1e-9)
	assert.Equal(t, 200.0, turn.P99MS)
	m := byName["model call"]
	assert.InDelta(t, 500, m.SumMS, 1e-9)
	assert.InDelta(t, 0.5, m.Share, 1e-9)
	assert.InDelta(t, 50, m.PerTurn, 1e-9, "a sum over the 10 turns")
	c := byName["commit"]
	assert.InDelta(t, 100, c.SumMS, 1e-9)
	assert.InDelta(t, 0.1, c.Share, 1e-9)
	assert.InDelta(t, 10, c.PerTurn, 1e-9)
	assert.InDelta(t, 800, byName["step"].SumMS, 1e-9)
	rest := byName["rest of the turn (turn - model call - commit)"]
	assert.InDelta(t, 400, rest.SumMS, 1e-9)
	assert.InDelta(t, 0.4, rest.Share, 1e-9)
	assert.InDelta(t, 40, rest.PerTurn, 1e-9)
	assert.Equal(t, "derived", rest.Metric)
	assert.InDelta(t, 200, byName["outside the steps (turn - step)"].SumMS, 1e-9)
	assert.Equal(t, "of a turn's mean of 100.00 ms: the model call 50.00 ms, the commits 10.00 ms, the rest 40.00 ms", tt.line())

	assert.Nil(t, timeTable(fakeRun("sqlite", 10, 0, 1, 1).Report, nil), "no turn counted, no table")

	// in the report: JSON and Markdown both carry it, a metric by its name
	dir := t.TempDir()
	day := time.Date(2026, 11, 16, 1, 2, 3, 0, time.UTC)
	require.NoError(t, record(dir, day, r))
	jp, mp := dayFiles(dir, day)
	assert.Contains(t, readFile(t, jp), `"per_turn_ms": 50`)
	md := readFile(t, mp)
	assert.Contains(t, md, "### Time of a turn: two-nodes-valkey")
	assert.Contains(t, md, "| 50 x 20, at once | 1 | model call | arbor.llm.latency_seconds | 10 | 50.00 | 48.00 | 60.00 | 70.00 | 500 | 50.00 | 50% |")
	assert.Contains(t, md, "of a turn's mean of 100.00 ms: the model call 50.00 ms, the commits 10.00 ms, the rest 40.00 ms")
}

// Two runs of a row are within the limit when they differ by at most 20% of
// the LARGER: 800 against 650 is 18.75% of the larger (23% of the smaller,
// which was the old base), 900 against 600 a third. A turn p99 that differs
// by more is a line of information, never a failure and never "runs differ".
func TestThePairRuleIsOfTheLarger(t *testing.T) {
	pair := func(a, b float64, p99a, p99b float64) string {
		x, y := fakeRun("postgres", 50, 0, 1, a), fakeRun("postgres", 50, 0, 2, b)
		x.Report.TurnMS.P99, y.Report.TurnMS.P99 = p99a, p99b
		return dayMarkdown(Day{Runs: []Run{x, y}})
	}
	md := pair(800, 650, 6, 6)
	assert.NotContains(t, md, "runs differ", "18.75% of the larger")
	md = pair(900, 600, 6, 6)
	assert.Contains(t, md, "runs differ by 33% in turns/s")

	assert.NotContains(t, pair(800, 800, 10, 8.5), "turn p99", "15% of the larger")
	md = pair(800, 800, 10, 6)
	assert.Contains(t, md, "- postgres, 50 x 20, model at once: turn p99 is 6.0 ms in one run and 10.0 ms in another, 40% of the larger (information only, no failure)")
	assert.NotContains(t, md, "runs differ", "the information line is not the turns/s flag")
}

// The head says, for each configuration that has one, what its stream store
// is, and does not say miniredis of a configuration that is not on it.
func TestTheHeadSaysEachConfigurationsStreamStore(t *testing.T) {
	v := fakeRun("two-nodes-valkey", 10, 0, 1, 500)
	v.Extra = map[string]string{"stream_store": "one real server on loopback, valkey_version 7.2.15"}
	head := headLines(Day{Runs: []Run{v}})
	assert.Contains(t, head, "Stream store, two-nodes-valkey: one real server on loopback, valkey_version 7.2.15")
	assert.Contains(t, head, "two-nodes-valkey: both nodes on the one embedded Postgres database and the one real Valkey server, each node with its own client")
	for _, l := range head {
		assert.NotContains(t, l, "miniredis")
	}
	both := headLines(Day{Runs: []Run{fakeRun("postgres", 10, 0, 1, 1), v}})
	assert.Contains(t, both, "Stream store: miniredis in the test's process, not Redis (for postgres)")

	md := dayMarkdown(Day{Runs: []Run{v, fakeRun("two-nodes", 10, 0, 1, 1)}})
	assert.Less(t, strings.Index(md, "## two-nodes\n"), strings.Index(md, "## two-nodes-valkey\n"), "two-nodes before its Valkey twin, each its own section")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}
