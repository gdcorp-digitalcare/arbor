package load_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/store/memory"
)

// What would disturb a measurement is a gate, another go test or test
// binary, or an arbor process other than the play node on 8787; this run's
// own processes (itself and its ancestors, the shell that started it even
// when its command line names a gate) and anything else are not.
func TestBusyNamesWhatWouldDisturbAMeasurement(t *testing.T) {
	listing := strings.Join([]string{
		"  101 1 /bin/bash scripts/gate.sh",
		"  102 101 /opt/homebrew/bin/go test -race ./...",
		"  103 102 /var/folders/x/b001/runtime.test -test.v",
		"  104 1 bin/arbor serve --dev --listen 127.0.0.1:8787 --data-dir /Users/x/.arbor/play",
		"  105 1 ./bin/arbor serve --listen 127.0.0.1:9100",
		"  106 1 /bin/zsh -c ps | grep scripts/gate.sh; make load",
		"  107 106 make load",
		"  108 107 /opt/homebrew/bin/go test -tags load -run TestLoad ./tests/load/",
		"  110 108 /var/folders/x/b001/load.test -test.run TestLoad",
		"  111 1 node vite.js --port 5174",
		"  112 1 /opt/homebrew/bin/go build ./...",
	}, "\n")
	got := busy(listing, 110)
	require.Len(t, got, 4, "%v", got)
	assert.Contains(t, got[0], "gate.sh")
	assert.Contains(t, got[1], "go test -race")
	assert.Contains(t, got[2], "runtime.test")
	assert.Contains(t, got[3], ":9100")
}

func fakeRun(config string, sessions int, latency time.Duration, run int, turnsPerSec float64) Run {
	r := &soak.LoadReport{Label: config, Method: []string{"method of " + config}}
	r.Drive.TurnsPerSec = turnsPerSec
	r.Drive.Node.StepMS = soak.Dist{N: 10, P50: 1.25, P95: 2, P99: 3}
	r.TurnMS = soak.Dist{N: 10, P50: 4, P95: 5, P99: 6}
	return Run{Config: config, Sessions: sessions, Turns: 20, LatencyMS: latency.Milliseconds(), Run: run, Report: r}
}

// The day's report: docs/load/<date>.json holds every run, a later run the
// same day is added to it, and <date>.md is rendered from all of them, a
// configuration's loads in order, two runs more than 20% apart flagged.
func TestTheDaysReportKeepsEveryRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs", "load")
	day := time.Date(2026, 11, 8, 15, 4, 5, 0, time.UTC)
	require.NoError(t, record(dir, day, fakeRun("postgres", 50, 0, 1, 900), fakeRun("sqlite", 10, 0, 1, 500)))
	require.NoError(t, record(dir, day, fakeRun("sqlite", 10, 0, 2, 520), fakeRun("postgres", 50, 0, 2, 600), fakeRun("sqlite", 10, 200*time.Millisecond, 1, 40)))

	jp, mp := dayFiles(dir, day)
	assert.Equal(t, filepath.Join(dir, "2026-11-08.json"), jp)
	assert.Equal(t, filepath.Join(dir, "2026-11-08.md"), mp)
	raw, err := os.ReadFile(mp)
	require.NoError(t, err)
	md := string(raw)
	assert.Less(t, strings.Index(md, "## sqlite"), strings.Index(md, "## postgres"), "configurations in their order")
	assert.Less(t, strings.Index(md, "| 10 x 20 | at once | 2 |"), strings.Index(md, "| 10 x 20 | 200ms | 1 |"), "at once before the model's latency")
	assert.Contains(t, md, "| 10 x 20 | at once | 1 | 0 | 0 | 500 |")
	assert.Contains(t, md, "runs differ by 33% in turns/s", "900 against 600: 300 is a third of the larger")
	assert.Equal(t, 1, strings.Count(md, "runs differ"), "520 against 500 is within 20%")
	assert.Contains(t, md, "### Method: sqlite\n\n- method of sqlite")
}

// The plumbing end to end on the memory stores: a node booted as a
// measurement boots one, the app published, `arbor soak --load` run
// through the command tree against it, its report read back with the
// node's own numbers in it.
func TestLoadOnTheMemoryStores(t *testing.T) {
	mem := config{name: "memory", notes: []string{"store: the memory stores"}, nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
		return []*arbortest.Node{node(t, "node-memory", latency,
			arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))}
	}}
	rep := measure(t, load{cfg: mem, sessions: 3, turns: 3, run: 1}, "the test's")
	assert.Equal(t, 3, rep.Opened)
	assert.Equal(t, 9, rep.Posts)
	assert.Equal(t, 9, rep.Replies, "%v", rep.Errors)
	assert.Zero(t, rep.Timeouts)
	assert.Empty(t, rep.Errors)
	assert.GreaterOrEqual(t, rep.Drive.Node.Turns, 9.0, "the node counted the turns it ran")
	assert.GreaterOrEqual(t, rep.Drive.Node.Steps, 9.0)
	assert.Positive(t, rep.Drive.Node.Commits)
	assert.Positive(t, rep.Drive.Node.StepMS.P50, "the node's clock is the wall's")
	assert.Positive(t, rep.Drive.Node.LLMMS.N, "the model's calls")
	assert.Equal(t, 1, rep.Lag.Followers)
	assert.Equal(t, 3, rep.Lag.Matched, "the follower saw its session's three replies, each matched to its row")
	assert.Contains(t, rep.Method, "store: the memory stores")
	assert.Contains(t, rep.Method, "machine: the test's")
}

func cleanReport(l load) *soak.LoadReport {
	return &soak.LoadReport{Opened: l.sessions, Posts: l.sessions * l.turns, Replies: l.sessions * l.turns}
}

func finished(id string, turns int) sessionEnd {
	return sessionEnd{ID: id, Posted: turns, Consumed: turns, Replied: turns, Quiet: true}
}

// A run fails on a timeout, an error, a count short of what the run set out
// to do, or a session not finished, naming what; a clean run passes. None
// of it is a time.
func TestARunFailsOnATimeoutAnErrorOrAnUnfinishedSession(t *testing.T) {
	l := load{cfg: config{name: "two-nodes"}, sessions: 2, turns: 3, latency: 200 * time.Millisecond, run: 2}
	clean := []sessionEnd{finished("s-1", 3), finished("s-2", 3)}
	rep := cleanReport(l)
	res := result{Report: rep, Found: 2, Ends: clean}
	assert.Empty(t, res.problems(l))
	assert.Empty(t, failure(l, rep, res.problems(l)))

	timedOut := cleanReport(l)
	timedOut.Timeouts, timedOut.Replies = 1, 5
	p := reportProblems(l, timedOut)
	require.Len(t, p, 2, "%v", p)
	assert.Contains(t, p[0], "1 timeouts")
	assert.Contains(t, p[1], "5 of 6 posted turns answered")
	msg := failure(l, timedOut, p)
	for _, want := range []string{"two-nodes, 2 sessions x 3 turns, model 200ms, run 2", "timeouts 1", "errors 0", "replies 5"} {
		assert.Contains(t, msg, want)
	}

	errored := cleanReport(l)
	errored.Errors = []string{"session s-2 turn 2: post: boom"}
	p = reportProblems(l, errored)
	require.Len(t, p, 1, "%v", p)
	assert.Contains(t, p[0], "1 errors")
	assert.Contains(t, p[0], "session s-2 turn 2: post: boom")

	short := cleanReport(l)
	short.Opened, short.Posts, short.Replies = 1, 3, 3
	assert.Len(t, reportProblems(l, short), 2, "one session not opened, half the turns not posted")

	for name, bad := range map[string]sessionEnd{
		"unconsumed": {ID: "s-2", Posted: 3, Consumed: 2, Replied: 3, Quiet: false},
		"unreplied":  {ID: "s-2", Posted: 3, Consumed: 3, Replied: 2, Quiet: true},
		"live turn":  {ID: "s-2", Posted: 3, Consumed: 3, Replied: 3, Quiet: false},
		"unposted":   {ID: "s-2", Posted: 2, Consumed: 2, Replied: 2, Quiet: true},
	} {
		got := sessionProblems(l, 2, []sessionEnd{finished("s-1", 3), bad})
		require.Len(t, got, 1, "%s: %v", name, got)
		assert.Contains(t, got[0], "session s-2 not finished", name)
		assert.NotContains(t, got[0], "s-1", name)
	}
	got := sessionProblems(l, 1, clean[:1])
	require.Len(t, got, 1, "%v", got)
	assert.Contains(t, got[0], "lists 1 sessions", "a session missing from the node")
}

// What a node says of its sessions at the end of a run is read from the
// ledger: on the memory stores a finished run's every session is finished.
func TestTheEndOfARunIsReadFromTheNodesLedgers(t *testing.T) {
	mem := config{name: "memory", nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
		return []*arbortest.Node{node(t, "node-memory", latency,
			arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))}
	}}
	l := load{cfg: mem, sessions: 3, turns: 2, run: 1}
	res := measureRun(t, l, "the test's")
	assert.Nil(t, res.Outbox, "the memory store has no Postgres indexes to record")
	assert.Equal(t, 3, res.Found)
	require.Len(t, res.Ends, 3)
	for _, e := range res.Ends {
		assert.Equal(t, 2, e.Posted, "%+v", e)
		assert.Equal(t, 2, e.Consumed, "%+v", e)
		assert.GreaterOrEqual(t, e.Replied, 2, "%+v", e)
		assert.True(t, e.Quiet, "%+v", e)
	}
	assert.Empty(t, res.problems(l))
	assert.Contains(t, res.Report.Method, outboxNote(false), "SQLite and the memory stores say they record nothing")
}

// The report's first lines say what the runs are on: the machine as
// LOAD_MACHINE says it, miniredis and the embedded Postgres where a
// configuration uses them; the outbox's record and the failed runs are in
// the Markdown.
func TestTheReportHeadSaysWhatTheRunIsOn(t *testing.T) {
	t.Setenv("LOAD_MACHINE", "")
	assert.Equal(t, "not stated", loadMachine())
	t.Setenv("LOAD_MACHINE", " m8g.4xlarge, 16 vCPU ")
	assert.Equal(t, "m8g.4xlarge, 16 vCPU", loadMachine())

	day := Day{Date: "2026-11-15"}
	sq := fakeRun("sqlite", 10, 0, 1, 500)
	sq.Machine = loadMachine()
	assert.Equal(t, []string{
		"Machine: m8g.4xlarge, 16 vCPU (LOAD_MACHINE, as whoever launched the run said it)",
		"sqlite: SQLite on a file, the memory store for the stream (no Redis, no miniredis)",
	}, headLines(Day{Runs: []Run{sq}}))

	pg := fakeRun("postgres", 10, 0, 1, 500)
	two := fakeRun("two-nodes", 10, 0, 1, 500)
	two.Outbox = &OutboxRecord{
		Start: OutboxPoint{Rows: 11, IndexPages: map[string]int64{outboxAgentIdx: 2, outboxPosIndex: 3}},
		End:   OutboxPoint{Rows: 2011, IndexPages: map[string]int64{outboxAgentIdx: 40, outboxPosIndex: 50}},
	}
	two.Problems = []string{"session s-9 not finished: work left"}
	day.Runs = []Run{pg, two}
	head := headLines(day)
	assert.Equal(t, "Machine: not stated (LOAD_MACHINE, as whoever launched the run said it)", head[0])
	assert.Contains(t, head, "Stream store: miniredis in the test's process, not Redis (for postgres and two-nodes)")
	assert.Contains(t, head, "Postgres: the embedded one, started by the test, at its default configuration")
	assert.Contains(t, head, "two-nodes: both nodes on the one embedded Postgres database and the one miniredis")

	md := dayMarkdown(day)
	assert.Less(t, strings.Index(md, "- Machine: not stated"), strings.Index(md, "## postgres"), "the head comes first")
	assert.Contains(t, md, "| two-nodes | 10 x 20 | at once | 1 | 2 | 40 | 3 | 50 | 11 | 2011 |")
	assert.Contains(t, md, "- two-nodes, 10 x 20, model at once, run 1: session s-9 not finished: work left")
}
