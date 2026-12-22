package load_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func at(msec int) time.Time { return t0.Add(time.Duration(msec) * time.Millisecond) }

func userMsg(seq int64, msec int) domain.LedgerEntry {
	return domain.LedgerEntry{Entry: "message", Kind: string(domain.KindUserMsg), Seq: seq, At: at(msec)}
}

func stepRow(pos int64, msec int, final bool, processed ...int64) domain.LedgerEntry {
	return domain.LedgerEntry{Pos: pos, Entry: "step", Step: &domain.TurnStep{AgentID: "desk", Pos: pos, Processed: processed, Final: final, CommittedAt: at(msec)}}
}

// A posted message's turn: the wake is from its row to the turn's first
// commit, the work from the first commit to the commit of the step marked
// final; a turn that took two messages is each one's, with its own wake;
// a message posted after the turn's first commit (merged in) is counted and
// has no wake; a message no step took is counted, not an error.
func TestTheSpansAreMadeFromTheLedgersInstants(t *testing.T) {
	spans, unconsumed := spansOfLedger([]domain.LedgerEntry{
		userMsg(1, 0),
		stepRow(3, 30, false, 1), // turn A: first commit at 30
		stepRow(4, 80, true),     // and its last at 80
		userMsg(5, 100), userMsg(6, 104),
		stepRow(8, 150, false, 5, 6), // turn B took two messages
		stepRow(9, 190, true),
		userMsg(10, 200),           // never consumed either: turn C's first step took nothing
		stepRow(12, 220, false),    // turn C: first commit at 220
		userMsg(13, 230),           // posted after it
		stepRow(14, 260, true, 13), // and consumed by its last step
		userMsg(15, 300),           // never consumed
		{Entry: "message", Kind: string(domain.KindUserMsg), FromAgent: "other", Seq: 99, At: at(1)}, // not posted from outside
	})
	assert.Equal(t, 2, unconsumed, "messages 10 and 15: no step took them")
	byseq := map[int64]turnTimes{}
	for _, s := range spans {
		byseq[s.Seq] = s
	}
	require.Len(t, byseq, 4, "an unconsumed message has no turn here, only the count")
	a := byseq[1]
	assert.Equal(t, 30*time.Millisecond, a.FirstAt.Sub(a.PostedAt))
	assert.Equal(t, 50*time.Millisecond, a.LastAt.Sub(a.FirstAt))
	assert.False(t, a.MidTurn)
	assert.Equal(t, 1, a.Together)
	b5, b6 := byseq[5], byseq[6]
	assert.Equal(t, 2, b5.Together)
	assert.Equal(t, b5.FirstAt, b6.FirstAt, "one turn")
	assert.Equal(t, 50*time.Millisecond, b5.FirstAt.Sub(b5.PostedAt))
	assert.Equal(t, 46*time.Millisecond, b6.FirstAt.Sub(b6.PostedAt))
	assert.Equal(t, at(190), b5.LastAt)
	m := byseq[13]
	assert.True(t, m.MidTurn, "posted after its turn's first commit")
}

// The run's record: the means and quantiles of the spans over every
// message, the late wakes counted and the largest named, the unaccounted
// stretch the driver's mean turn less the two spans; a ledger with no turn
// says so in the sentence and does not divide by zero.
func TestTheChainOfARunAddsUp(t *testing.T) {
	mk := func(wake, work int, posted bool) turnTimes {
		return turnTimes{PostedAt: at(0), FirstAt: at(wake), LastAt: at(wake + work), Together: 1}
	}
	ends := []sessionEnd{
		{ID: "s1", Posted: 3, Turns: []turnTimes{mk(100, 40, true), mk(1500, 60, true), {PostedAt: at(0), FirstAt: at(10), Together: 1, MidTurn: true}}},
		{ID: "s2", Posted: 2, Unconsumed: 1, Turns: []turnTimes{mk(12000, 20, true)}},
	}
	rep := &soak.LoadReport{PostMS: soak.Dist{N: 5, Mean: 20}, TurnMS: soak.Dist{N: 5, Mean: 4600}}
	rep.Drive.Node.TurnMS = soak.Dist{N: 5, Mean: 50}
	c := chainOf(ends, rep)
	assert.Equal(t, 5, c.Messages)
	assert.Equal(t, 4, c.Consumed)
	assert.Equal(t, 1, c.Unconsumed)
	assert.Equal(t, 1, c.MidTurn)
	assert.Equal(t, 3, c.WakeMS.N)
	assert.InDelta(t, (100+1500+12000)/3.0, c.WakeMS.Mean, 1e-9)
	assert.Equal(t, 1500.0, c.WakeMS.P50)
	assert.Equal(t, 12000.0, c.WakeMS.P99)
	assert.Equal(t, 2, c.WakeOver1s)
	assert.Equal(t, 1, c.WakeOver10s)
	assert.Equal(t, 12000.0, c.WakeMaxMS)
	assert.InDelta(t, 40.0, c.WorkMS.Mean, 1e-9)
	assert.InDelta(t, 4600-(100+1500+12000)/3.0-40, c.UnaccountedMS, 1e-9)
	line := c.line()
	assert.Contains(t, line, "of the driver's turn of 4600.0 ms at the mean: the post 20.0 ms")
	assert.Contains(t, line, "unaccounted")
	assert.Contains(t, c.lateLine(), "over 1 s: 2 turns; over 10 s: 1 turns; the largest 12000.0 ms")

	empty := chainOf([]sessionEnd{{ID: "s", Posted: 2, Unconsumed: 2}}, rep)
	assert.Zero(t, empty.WakeMS.N)
	assert.Contains(t, empty.line(), "no turn could be measured")
	// and a record is in the JSON and the day's Markdown
	run := fakeRun("two-nodes-valkey", 10, 0, 1, 500)
	run.Chain = c
	raw, err := json.Marshal(run)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"wake_over_1s":2`)
	md := dayMarkdown(Day{Date: "2026-11-16", Runs: []Run{run}})
	assert.Contains(t, md, "## Where the driver's turn goes")
	assert.Contains(t, md, "| 10 x 20, at once | 1 | message committed to the turn's first commit | ledger | 3 | 4533.3 |")
	assert.Contains(t, md, "wake over 1 s: 2 turns")
}

func poolMetric(name, pool string, v float64) telemetry.Metric {
	return telemetry.Metric{Name: name, Attributes: map[string]string{"redis.pool": pool, "node.id": "n"}, Value: v}
}

// The Redis pools of a node over a drive: the counters' growth, the gauges
// at the end, one row per node and pool; a node with none says n/a.
func TestTheRedisPoolsTableIsMadeFromTheMetrics(t *testing.T) {
	before := [][]telemetry.Metric{
		{poolMetric(telemetry.MetricRedisPoolWaits, "readers", 5), poolMetric(telemetry.MetricRedisPoolConnections, "commands", 2), {Name: "arbor.other", Value: 9}},
		{poolMetric(telemetry.MetricRedisPoolWaits, "readers", 0)},
	}
	after := [][]telemetry.Metric{
		{poolMetric(telemetry.MetricRedisPoolWaits, "readers", 12), poolMetric(telemetry.MetricRedisPoolTimeouts, "readers", 1),
			poolMetric(telemetry.MetricRedisPoolConnections, "readers", 120), poolMetric(telemetry.MetricRedisPoolIdle, "readers", 100),
			poolMetric(telemetry.MetricRedisPoolWaits, "commands", 3), poolMetric(telemetry.MetricRedisPoolConnections, "commands", 8), poolMetric(telemetry.MetricRedisPoolIdle, "commands", 8)},
		{poolMetric(telemetry.MetricRedisPoolWaits, "commands", 0), poolMetric(telemetry.MetricRedisPoolConnections, "commands", 4), poolMetric(telemetry.MetricRedisPoolIdle, "commands", 1)},
	}
	rec := redisPoolRecord([]string{"node-one", "node-two"}, before, after)
	require.Len(t, rec.Nodes, 2)
	assert.Equal(t, PoolCount{Waits: 7, Timeouts: 1, Connections: 120, Idle: 100}, rec.Nodes[0].Pools["readers"], "5 before, 12 after: 7 over the drive")
	assert.Equal(t, PoolCount{Waits: 3, Connections: 8, Idle: 8}, rec.Nodes[0].Pools["commands"])
	assert.Equal(t, PoolCount{Connections: 4, Idle: 1}, rec.Nodes[1].Pools["commands"])
	_, has := rec.Nodes[1].Pools["readers"]
	assert.False(t, has, "node-two reported no readers' series after the drive")

	run := fakeRun("two-nodes-valkey", 10, 0, 1, 500)
	run.RedisPools = rec
	na := fakeRun("sqlite", 10, 0, 1, 500)
	na.RedisPools = redisPoolRecord([]string{"node-sqlite"}, [][]telemetry.Metric{{}}, [][]telemetry.Metric{{{Name: "arbor.other", Value: 1}}})
	assert.Contains(t, na.RedisPools.NA, "n/a")
	md := dayMarkdown(Day{Date: "2026-11-16", Runs: []Run{run, na}})
	assert.Contains(t, md, "| two-nodes-valkey | 10 x 20 | at once | 1 | node-one | 3 | 0 | 8 | 8 | 7 | 1 | 120 | 100 |")
	assert.Contains(t, md, "| sqlite | 10 x 20 | at once | 1 | n/a | n/a |")
}

// LOAD_PG_POOL is a positive integer or unset; the pools together may not
// outnumber the server's connections.
func TestThePostgresPoolKnobIsParsedAndBounded(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	n, err := pgPoolSize(env(""))
	require.NoError(t, err)
	assert.Zero(t, n, "unset: pgx's default")
	n, err = pgPoolSize(env(" 32 "))
	require.NoError(t, err)
	assert.EqualValues(t, 32, n)
	for _, bad := range []string{"0", "-3", "eight", "2.5", "99999999999"} {
		_, err := pgPoolSize(env(bad))
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "LOAD_PG_POOL must be a positive integer", bad)
	}
	assert.NoError(t, checkPoolLimit([]int32{32, 32}, 100))
	err = checkPoolLimit([]int32{64, 64}, 100)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could hold 129 connections")
	assert.Contains(t, err.Error(), "allows 100")

	line := pgPoolLine([]int32{32, 32}, 32, 100)
	assert.Contains(t, line, "LOAD_PG_POOL=32")
	assert.Contains(t, line, "max_connections is 100")
	assert.Contains(t, pgPoolLine([]int32{8, 8}, 0, 100), "LOAD_PG_POOL unset: pgx's default")
	run := fakeRun("two-nodes", 10, 0, 1, 500)
	run.Extra = map[string]string{"pg_pool": line}
	assert.Contains(t, headLines(Day{Runs: []Run{run}}), "two-nodes: "+line)
}

// A node's Postgres pool over a drive is the growth of the pool's own
// counters, its open connections and limit as they stand at the end; a node
// with no Postgres pool has no row.
func TestThePostgresPoolsTableIsTheStatsGrowth(t *testing.T) {
	before := []*pgPoolPoint{{Acquires: 10, Empty: 1, Acquire: 5 * time.Millisecond, EmptyWait: time.Millisecond, Total: 1, Max: 4}, nil}
	after := []*pgPoolPoint{{Acquires: 110, Empty: 41, Canceled: 2, Acquire: 255 * time.Millisecond, EmptyWait: 201 * time.Millisecond, Total: 4, Max: 4}, nil}
	rec := pgPoolRecord([]string{"node-one", "node-sqlite"}, before, after)
	require.Equal(t, []PgPoolCount{{Node: "node-one", Acquires: 100, Empty: 40, Canceled: 2, AcquireMS: 250, EmptyWaitMS: 200, Open: 4, Max: 4}}, rec)

	run := fakeRun("two-nodes-valkey", 10, 0, 1, 500)
	run.PgPools = rec
	md := dayMarkdown(Day{Date: "2026-11-16", Runs: []Run{run, fakeRun("sqlite", 10, 0, 1, 500)}})
	assert.Contains(t, md, "| two-nodes-valkey | 10 x 20 | at once | 1 | node-one | 4 | 4 | 100 | 40 | 250.0 | 2.500 | 200.0 |")
	assert.Equal(t, 1, strings.Count(md, "| node-one | 4 |"), "the SQLite run has no row")
}

// A drive's statements: the top-level ones are the round trips, totalled
// apart from those run inside them, and the table gives each a turn.
func TestTheStatementsRecordTotalsTheRoundTripsApart(t *testing.T) {
	rec := statementRecord([]Statement{
		{TopLevel: true, Calls: 200, TotalMS: 400, Rows: 200, Hit: 2000, Query: "SELECT * FROM commit_step($1,\n  $2) | x"},
		{TopLevel: false, Calls: 600, TotalMS: 300, Query: "UPDATE agent SET epoch = $1"},
		{TopLevel: true, Calls: 100, TotalMS: 50, Query: "SELECT due_messages($1)"},
	}, 100)
	assert.Equal(t, int64(300), rec.TopCalls)
	assert.Equal(t, 450.0, rec.TopMS)
	assert.Equal(t, int64(600), rec.NestedCalls)
	assert.Equal(t, 3, rec.Distinct)

	run := fakeRun("postgres", 10, 0, 1, 500)
	run.Statements = rec
	md := dayMarkdown(Day{Date: "2026-11-16", Runs: []Run{run}})
	assert.Contains(t, md, "300 statements sent by the nodes and the harness (top level: each is one round trip), 3.0 a turn, 450.0 ms of the server's execution time in sum, 4.50 ms a turn; 600 statements run inside them (6.0 a turn); 3 distinct statements.")
	assert.Contains(t, md, "| top | 200 | 2.00 | 400.0 | 2.000 | 4.000 | 200 | 2000 | 10.0 | `SELECT * FROM commit_step($1, $2) \\| x` |")
	assert.Contains(t, md, "| inside | 600 | 6.00 | 300.0 | 0.500 | 3.000 | 0 | 0 | 0.0 | `UPDATE agent SET epoch = $1` |")

	assert.True(t, statementsOn(func(string) string { return "1" }))
	assert.False(t, statementsOn(func(string) string { return "" }))
}
