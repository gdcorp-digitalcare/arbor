package load_test

// The load harness's plumbing (docs/model.md §2.4 "A whole node under
// load"): booting a configuration's nodes in process, running `arbor soak
// --load` against them through the command tree a binary runs, and writing
// the day's reports under docs/load/. The measurements themselves are
// load_test.go, under the load build tag (make load); this file is in the
// unit run, and its test drives the same plumbing on the memory stores.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// loadApp is the app every load drives: one agent that answers in one
// model call, exposed as the session's root. Its wake policy lingers on
// nothing: the 'chat' preset waits 300ms after the first turn so a burst of
// messages becomes one turn, a policy's wait that would add 300ms to every
// later turn and say nothing of the node.
const loadApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You answer in one line.' })
  .wake({ debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25 });

export default bundle({ app: 'load-desk', roots: [desk], session: { exposed: [desk] } });
`

// loadTurns are short user messages, cycled: the load measures the node,
// so the history each model call carries stays small.
var loadTurns = []string{
	"Hello, I have a question about my order.",
	"It was placed last Tuesday.",
	"Can you check where it is?",
	"Thanks. And the return policy?",
	"Great, that is all.",
}

// answer is the scripted model: one line back, at once (the latency is the
// provider's, SetLatency).
func answer(req model.Request) scripted.Reply {
	return scripted.Text("noted: " + scripted.LastUserText(req))
}

// config is one store configuration: how its nodes boot and what the
// report says of them.
type config struct {
	name  string
	nodes func(t *testing.T, latency time.Duration) []*arbortest.Node
	notes []string
	// needs is the environment variable the configuration cannot run
	// without (empty: none); see selectConfigs.
	needs string
	// stream, when set, says what the stream store of the nodes the last
	// call of nodes booted is (the server's version and settings, the
	// client's options); read by measureRun after nodes.
	stream func() *streamFacts
}

// streamFacts is what a configuration with a real server says of its stream
// store: one line for the report's head and the notes of the run.
type streamFacts struct {
	Head  string   `json:"head"`
	Notes []string `json:"notes"`
}

// selectConfigs is the configurations a run measures. LOAD_CONFIGS (want)
// narrows them. One that needs an environment variable (getenv) which is
// not set is an error when it was asked for by name (a run meant for a real
// server must not silently measure nothing) and is left out, with a note
// for the report, when every configuration was asked for.
func selectConfigs(all []config, want map[string]bool, getenv func(string) string) (run []config, notes []string, err error) {
	for _, c := range all {
		if len(want) > 0 && !want[c.name] {
			continue
		}
		if c.needs != "" && strings.TrimSpace(getenv(c.needs)) == "" {
			if want[c.name] {
				return nil, nil, fmt.Errorf("LOAD_CONFIGS asks for %s, which needs %s (the path of a valkey-server binary) and it is not set: the run would measure nothing", c.name, c.needs)
			}
			notes = append(notes, fmt.Sprintf("%s was left out of this run for want of %s", c.name, c.needs))
			continue
		}
		run = append(run, c)
	}
	return run, notes, nil
}

// node boots one in-process node on stores, on the wall clock (the
// node's own timings are what the load reads) and random ids (two nodes
// on one database must not mint the same).
func node(t *testing.T, id string, latency time.Duration, stores arbor.Option) *arbortest.Node {
	t.Helper()
	n := arbortest.New(t, arbortest.WithResponder(answer),
		arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = id; c.NodeEventsMaxLen = noticeWindowLen }),
		arbortest.WithArborOptions(stores, arbor.WithClock(arbor.SystemClock{}), arbor.WithIDs(arbor.UUIDGen{})))
	n.Model.SetLatency(latency)
	return n
}

// publish puts the load app on n with settings that let an employee open
// and talk; it returns the app's name.
func publish(n *arbortest.Node) string {
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(loadApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})
	return app
}

// load is one measurement: a configuration at a number of sessions and a
// model latency.
type load struct {
	cfg      config
	sessions int
	turns    int
	latency  time.Duration
	run      int
}

func (l load) label() string {
	return fmt.Sprintf("%s, %d sessions x %d turns, model %s, run %d", l.cfg.name, l.sessions, l.turns, latencyName(l.latency), l.run)
}

func latencyName(d time.Duration) string {
	if d == 0 {
		return "at once"
	}
	return d.String()
}

// followersFor is how many passive tails a load attaches: one for every
// five sessions, at least one.
func followersFor(sessions int) int { return max(sessions/5, 1) }

// measure is measureRun's report alone.
func measure(t *testing.T, l load, machine string) *soak.LoadReport {
	t.Helper()
	return measureRun(t, l, machine).Report
}

// result is a run as it was measured: the driver's report, the outbox's
// record where the store is Postgres, and what the nodes said of the
// sessions at the end (found of them, each in Ends).
type result struct {
	Report  *soak.LoadReport
	Outbox  *OutboxRecord
	Notices *NoticeRecord
	Found   int
	Ends    []sessionEnd
	Stream  *streamFacts
	Tool    *ToolRead
	// Chain is where the driver's turn went (chainOf), RedisPools the
	// Redis pools' counters, PgPool the line about the Postgres pools.
	Chain      *ChainRecord
	RedisPools *RedisPoolRecord
	PgPool     string
	// PgPools is each node's Postgres pool's own account of the drive
	// (pgxpool's Stat, its growth).
	PgPools []PgPoolCount
	// Statements is the server's own account of the drive's statements
	// (LOAD_PG_STATEMENTS).
	Statements *StatementRecord
}

// problems are what makes the run a failure, none a time (reportProblems,
// sessionProblems).
func (r result) problems(l load) []string {
	return append(append(reportProblems(l, r.Report), sessionProblems(l, r.Found, r.Ends)...), noticeProblems(r.Notices)...)
}

// noticeProblems says, for every node whose sent count can be trusted, that
// what the server sent is not what the node took and the watch merged: a
// work notice was dropped (K-57: sent = handed + merged, on every node of
// every run).
func noticeProblems(rec *NoticeRecord) []string {
	if rec == nil {
		return nil
	}
	var out []string
	for _, n := range rec.Nodes {
		if n.Sent == nil || n.Dropped == nil || !n.Settled || n.WatchLost > 0 || n.WatchOpens != 1 {
			continue
		}
		if *n.Dropped != 0 {
			out = append(out, fmt.Sprintf("%s: the server sent %d work notices, the node's dispatcher took %d and the watch merged %d: %d differ", n.Node, *n.Sent, n.Handed, n.Merged, *n.Dropped))
		}
	}
	return out
}

// measureRun boots the configuration's nodes, publishes the app on the
// first, reads the outbox (Postgres), runs `arbor soak --load` across every
// node, reads the outbox and the sessions again and returns it all. It
// asserts nothing of the run: the caller records it, then fails it.
func measureRun(t *testing.T, l load, machine string) result {
	t.Helper()
	nodes := l.cfg.nodes(t, l.latency)
	sections := observeClaims(nodes)
	var stream *streamFacts
	if l.cfg.stream != nil {
		stream = l.cfg.stream()
	}
	app := publish(nodes[0])
	pool := pgPool(nodes[0])
	var pgLine string
	{
		var all []*pgxpool.Pool
		for _, n := range nodes {
			all = append(all, pgPool(n))
		}
		if pools := distinctPools(all); len(pools) > 0 {
			set, err := pgPoolSize(os.Getenv)
			require.NoError(t, err)
			var serverMax int
			require.NoError(t, pools[0].QueryRow(nodes[0].Ctx, "SELECT current_setting('max_connections')::int").Scan(&serverMax))
			var sizes []int32
			for _, p := range pools {
				sizes = append(sizes, p.Config().MaxConns)
			}
			require.NoError(t, checkPoolLimit(sizes, serverMax))
			pgLine = pgPoolLine(sizes, set, serverMax)
		}
	}
	var outbox *OutboxRecord
	if pool != nil {
		var err error
		outbox, err = startOutbox(nodes[0].Ctx, pool)
		require.NoError(t, err)
	}
	// the listener is open and the first reading taken before the drive
	watch, err := startNotices(nodes[0].Ctx, nodes)
	require.NoError(t, err)
	defer watch.stop()
	first, _, err := watch.settle(nodes[0].Ctx, settleGuard)
	require.NoError(t, err)
	toolBefore, err := readToolCalls(nodes[0].Ctx, nodes)
	require.NoError(t, err)
	poolsBefore, err := readNodeMetrics(nodes[0].Ctx, nodes)
	require.NoError(t, err)
	if pool != nil && statementsOn(os.Getenv) {
		require.NoError(t, resetStatements(nodes[0].Ctx, pool))
	}
	pgBefore := readPgPools(nodes)
	loader := nodes[0].Identity("loader", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead)
	out := t.TempDir()
	args := []string{"soak", "--load", "--server", nodes[0].URL(), "--token", loader.Token, "--app", app,
		"--sessions", strconv.Itoa(l.sessions), "--max-turns", strconv.Itoa(l.turns), "--followers", strconv.Itoa(followersFor(l.sessions)),
		"--turn-timeout", "2m", "--out", out, "--label", l.label()}
	turns := filepath.Join(t.TempDir(), "turns.txt")
	require.NoError(t, os.WriteFile(turns, []byte(strings.Join(loadTurns, "\n")+"\n"), 0o644))
	args = append(args, "--turns", turns)
	if len(nodes) > 1 {
		var more []string
		for _, n := range nodes[1:] {
			more = append(more, n.URL())
		}
		args = append(args, "--servers", strings.Join(more, ","))
	}
	notes := append([]string{}, l.cfg.notes...)
	if stream != nil {
		notes = append(notes, stream.Notes...)
	}
	notes = append(notes, outboxNote(pool != nil))
	if pgLine != "" {
		notes = append(notes, pgLine)
	}
	notes = append(notes, chainNotes()...)
	notes = append(notes, redisPoolNotes()...)
	notes = append(notes, noticeNotes(pool != nil, len(nodes))...)
	if outbox != nil {
		notes = append(notes, outbox.autovacuumNote())
	}
	notes = append(notes,
		fmt.Sprintf("model: the scripted provider (no network, no spend), answering one line %s", map[bool]string{true: "at once", false: "after a fixed " + l.latency.String()}[l.latency == 0]),
		"app: one agent answering in one model call, its wake policy lingering on nothing (the 'chat' preset's 300ms debounce after the first turn is a policy's wait, left out)",
		"nodes in the driver's process (tests/load, an httptest server on each node's listener; the driver reaches them over loopback HTTP); exchanges recorded as artifacts (the default) in the memory artifact store",
		"machine: "+machine)
	for _, n := range notes {
		args = append(args, "--note", n)
	}
	root := cli.NewRoot()
	root.SetArgs(args)
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	sections.begin()
	require.NoError(t, root.ExecuteContext(ctx), "%s\n%s", stdout.String(), stderr.String())
	sections.end()
	t.Log(stdout.String())
	raw, err := os.ReadFile(filepath.Join(out, "load.json"))
	require.NoError(t, err)
	var rep soak.LoadReport
	require.NoError(t, json.Unmarshal(raw, &rep))
	res := result{Report: &rep, Outbox: outbox, Stream: stream, PgPool: pgLine}
	last, settled, err := watch.settle(nodes[0].Ctx, settleGuard)
	require.NoError(t, err)
	toolAfter, err := readToolCalls(nodes[0].Ctx, nodes)
	require.NoError(t, err)
	res.Tool = &ToolRead{N: toolAfter.N - toolBefore.N, SumMS: toolAfter.SumMS - toolBefore.SumMS}
	res.Notices = noticeRecord(nodes, first, last, settled)
	if pool != nil {
		var err error
		res.Outbox.End, err = readOutbox(nodes[0].Ctx, pool)
		require.NoError(t, err)
	}
	poolsAfter, err := readNodeMetrics(nodes[0].Ctx, nodes)
	require.NoError(t, err)
	var ids []string
	for _, n := range nodes {
		ids = append(ids, n.App.Cfg.NodeID)
	}
	res.RedisPools = redisPoolRecord(ids, poolsBefore, poolsAfter)
	res.PgPools = pgPoolRecord(ids, pgBefore, readPgPools(nodes))
	if pool != nil && statementsOn(os.Getenv) {
		res.Statements, err = readStatements(nodes[0].Ctx, pool, rep.Posts)
		require.NoError(t, err)
	}
	res.Found, res.Ends = readEnds(t, nodes[0], app)
	res.Chain = chainOf(res.Ends, res.Report)
	actors := -1
	if pool != nil {
		if err := pool.QueryRow(nodes[0].Ctx, "SELECT count(*) FROM agent").Scan(&actors); err != nil {
			actors = -1
		}
	}
	sections.report(t, l, actors)
	return res
}

// Run is one measurement as the day's report keeps it.
type Run struct {
	Config    string           `json:"config"`
	Sessions  int              `json:"sessions"`
	Turns     int              `json:"turns"`
	LatencyMS int64            `json:"model_latency_ms"`
	Run       int              `json:"run"`
	Report    *soak.LoadReport `json:"report"`
	// Machine is what the runner is, as LOAD_MACHINE said it; Outbox the
	// outbox's record on a Postgres configuration (nil on SQLite); Found
	// the sessions the nodes listed at the end; Problems what failed the
	// run, none a time (empty for a clean run).
	Machine  string            `json:"machine,omitempty"`
	Outbox   *OutboxRecord     `json:"outbox,omitempty"`
	Notices  *NoticeRecord     `json:"notices,omitempty"`
	Found    int               `json:"sessions_found,omitempty"`
	Problems []string          `json:"problems,omitempty"`
	Extra    map[string]string `json:"extra,omitempty"`
	// Time is where the drive's turns spent their time (timeTable), from
	// the nodes' own histograms; filled by record when not given.
	Time *TimeTable `json:"time,omitempty"`
	// Chain is where the driver's turn goes, from the sessions' ledgers
	// (K-56); RedisPools the Redis pools' counters per node.
	Chain      *ChainRecord     `json:"chain,omitempty"`
	RedisPools *RedisPoolRecord `json:"redis_pools,omitempty"`
	// PgPools is each node's Postgres pool over the drive (pgxpool's Stat).
	PgPools []PgPoolCount `json:"pg_pools,omitempty"`
	// Statements is the server's statements over the drive (pg_stat_statements).
	Statements *StatementRecord `json:"statements,omitempty"`
}

// Day is the day's runs: docs/load/<date>.json, and docs/load/<date>.md
// rendered from it. A later `make load` the same day adds its runs.
type Day struct {
	Date  string   `json:"date"`
	Runs  []Run    `json:"runs"`
	Notes []string `json:"notes,omitempty"` // what the day's run left out, and why
}

// dayFiles are the day's report paths under dir.
func dayFiles(dir string, day time.Time) (jsonPath, mdPath string) {
	d := day.Format("2006-01-02")
	return filepath.Join(dir, d+".json"), filepath.Join(dir, d+".md")
}

// record adds runs to the day's JSON under dir (creating it) and rewrites
// its markdown from every run it holds.
func record(dir string, day time.Time, runs ...Run) error {
	return recordWith(dir, day, nil, runs...)
}

// recordWith is record with notes for the day's head (each kept once).
func recordWith(dir string, day time.Time, notes []string, runs ...Run) error {
	jp, mp := dayFiles(dir, day)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	d := Day{Date: day.Format("2006-01-02")}
	if raw, err := os.ReadFile(jp); err == nil {
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("%s: %w", jp, err)
		}
	}
	for i := range runs {
		if runs[i].Time == nil && runs[i].Report != nil {
			runs[i].Time = timeTable(runs[i].Report, nil)
		}
	}
	d.Runs = append(d.Runs, runs...)
	for _, n := range notes {
		if !slices.Contains(d.Notes, n) {
			d.Notes = append(d.Notes, n)
		}
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(jp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(mp, []byte(dayMarkdown(d)), 0o644)
}

// group is one configuration at one load: its runs side by side.
type group struct {
	config    string
	sessions  int
	turns     int
	latencyMS int64
	runs      []Run
}

func groups(d Day) []*group {
	by := map[string]*group{}
	var order []*group
	for _, r := range d.Runs {
		k := fmt.Sprintf("%s|%d|%d|%d", r.Config, r.Sessions, r.Turns, r.LatencyMS)
		g := by[k]
		if g == nil {
			g = &group{config: r.Config, sessions: r.Sessions, turns: r.Turns, latencyMS: r.LatencyMS}
			by[k] = g
			order = append(order, g)
		}
		g.runs = append(g.runs, r)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.config != b.config {
			if configRank(a.config) != configRank(b.config) {
				return configRank(a.config) < configRank(b.config)
			}
			return a.config < b.config
		}
		if a.latencyMS != b.latencyMS {
			return a.latencyMS < b.latencyMS
		}
		return a.sessions < b.sessions
	})
	return order
}

func configRank(name string) int {
	order := []string{"sqlite", "postgres", "two-nodes", "two-nodes-valkey"}
	if i := slices.Index(order, name); i >= 0 {
		return i
	}
	return len(order)
}

// pairLimit is the most two runs of a row may differ by: 20% of the larger.
const pairLimit = 0.2

// apart is how far values lie apart, as a share of the larger:
// (max - min) / max. Zero when there is no larger than zero.
func apart(vs []float64) float64 {
	lo, hi := math.Inf(1), 0.0
	for _, v := range vs {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	if hi <= 0 || math.IsInf(lo, 1) {
		return 0
	}
	return (hi - lo) / hi
}

// spread is how far a group's runs' turns/s lie apart, of the larger.
func (g *group) spread() float64 {
	var vs []float64
	for _, r := range g.runs {
		vs = append(vs, r.Report.Drive.TurnsPerSec)
	}
	return apart(vs)
}

// p99Spread is how far a group's runs' turn p99 (the driver's) lie apart,
// of the larger, with the smallest and the largest.
func (g *group) p99Spread() (share, lo, hi float64) {
	var vs []float64
	lo = math.Inf(1)
	for _, r := range g.runs {
		v := r.Report.TurnMS.P99
		vs = append(vs, v)
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	return apart(vs), lo, hi
}

// dayMarkdown renders the day: per configuration a table of every run,
// the spread between a load's runs flagged past 20%, the method of the
// first run of each configuration.
func dayMarkdown(d Day) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Load test, %s\n\n", d.Date)
	for _, line := range headLines(d) {
		fmt.Fprintf(&b, "- %s\n", line)
	}
	b.WriteString("\n")
	b.WriteString("Written by `make load` (tests/load, build tag `load`) from the runs in the JSON beside this file; each run is `arbor soak --load` (docs/soak.md \"Load\") against nodes booted in the test's process. Numbers per second are over the drive phase's wall time; node numbers are the nodes' own metrics.\n\n")
	gs := groups(d)
	method := map[string][]string{}
	var outbox []string
	var failed []string
	var notices []noticeRun
	var info []string
	current := ""
	for _, g := range gs {
		if g.config != current {
			current = g.config
			fmt.Fprintf(&b, "## %s\n\n", g.config)
			b.WriteString("| sessions x turns | model | run | opens/s | posts/s | turns/s (node) | steps/s (node) | commits/s | turn p50 / p95 / p99 ms (driver) | step p50 / p95 / p99 ms (node) | commit p50 / p99 ms (node) | follower lag p50 / p99 ms | timeouts, errors |\n")
			b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
		}
		for _, r := range g.runs {
			p := r.Report
			if method[g.config] == nil {
				method[g.config] = p.Method
			}
			lat := latencyName(time.Duration(g.latencyMS) * time.Millisecond)
			if r.Outbox != nil {
				outbox = append(outbox, fmt.Sprintf("| %s | %d x %d | %s | %d | %d | %d | %d | %d | %d | %d |", g.config, g.sessions, g.turns, lat, r.Run,
					r.Outbox.Start.IndexPages[outboxAgentIdx], r.Outbox.End.IndexPages[outboxAgentIdx],
					r.Outbox.Start.IndexPages[outboxPosIndex], r.Outbox.End.IndexPages[outboxPosIndex], r.Outbox.Start.Rows, r.Outbox.End.Rows))
			}
			if r.Notices != nil {
				notices = append(notices, noticeRun{config: g.config, sessions: g.sessions, turns: g.turns, latency: lat, run: r.Run, rec: r.Notices})
			}
			for _, p := range r.Problems {
				failed = append(failed, fmt.Sprintf("- %s, %d x %d, model %s, run %d: %s", g.config, g.sessions, g.turns, lat, r.Run, p))
			}
			fmt.Fprintf(&b, "| %d x %d | %s | %d | %.0f | %.0f | %.0f | %.0f | %.0f | %.1f / %.1f / %.1f | %.2f / %.2f / %.2f | %.2f / %.2f | %.1f / %.1f | %d, %d |\n",
				g.sessions, g.turns, latencyName(time.Duration(g.latencyMS)*time.Millisecond), r.Run, p.OpensPerSec, p.PostsPerSec, p.Drive.TurnsPerSec, p.Drive.StepsPerSec, p.Drive.CommitsPerSec,
				p.TurnMS.P50, p.TurnMS.P95, p.TurnMS.P99, p.Drive.Node.StepMS.P50, p.Drive.Node.StepMS.P95, p.Drive.Node.StepMS.P99,
				p.Drive.Node.CommitMS.P50, p.Drive.Node.CommitMS.P99, p.Lag.MS.P50, p.Lag.MS.P99, p.Timeouts, len(p.Errors))
		}
		if len(g.runs) > 1 {
			if share, lo, hi := g.p99Spread(); share > pairLimit {
				info = append(info, fmt.Sprintf("- %s, %d x %d, model %s: turn p99 is %.1f ms in one run and %.1f ms in another, %.0f%% of the larger (information only, no failure)",
					g.config, g.sessions, g.turns, latencyName(time.Duration(g.latencyMS)*time.Millisecond), lo, hi, 100*share))
			}
		}
		if len(g.runs) > 1 && g.spread() > pairLimit {
			fmt.Fprintf(&b, "| | | | | | **runs differ by %.0f%% in turns/s** | | | | | | | |\n", 100*g.spread())
		}
	}
	if len(info) > 0 {
		b.WriteString("\n### Turn p99 of a row's runs, apart by more than 20% of the larger\n\n")
		b.WriteString(strings.Join(info, "\n") + "\n")
	}
	b.WriteString(timeMarkdown(gs))
	b.WriteString(chainMarkdown(gs))
	b.WriteString(poolsMarkdown(gs))
	b.WriteString(pgPoolsMarkdown(gs))
	b.WriteString(statementsMarkdown(gs))
	if len(failed) > 0 {
		b.WriteString("\n### Failed runs\n\n")
		b.WriteString(strings.Join(failed, "\n") + "\n")
	}
	if len(outbox) > 0 {
		b.WriteString("\n### Outbox, at the start and the end of each run (Postgres configurations)\n\n")
		fmt.Fprintf(&b, "Pages of the outbox's two partial indexes (`%s`, the agent index; `%s`) read live as `pg_relation_size / block_size`, and the rows of `%s`, with autovacuum at the server's defaults (the Method notes say them). The start is after the nodes boot and the app is published, before the drive; the end is after the drive and its settling.\n\n", outboxAgentIdx, outboxPosIndex, outboxTable)
		b.WriteString("| config | sessions x turns | model | run | agent index pages, start | end | position index pages, start | end | rows, start | end |\n|---|---|---|---|---|---|---|---|---|---|\n")
		b.WriteString(strings.Join(outbox, "\n") + "\n")
	}
	b.WriteString(noticeMarkdown(notices))
	for _, g := range gs {
		if m := method[g.config]; m != nil {
			fmt.Fprintf(&b, "\n### Method: %s\n\n", g.config)
			for _, line := range m {
				fmt.Fprintf(&b, "- %s\n", line)
			}
			delete(method, g.config)
		}
	}
	return b.String()
}

// others lists what else runs on the machine that would disturb a
// measurement: a gate, another go test or test binary, an arbor process
// other than the owner's play node on 8787. This run's own processes (this
// process and its ancestors: the go test, make, the shell that ran it) are
// not counted.
func others() []string {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		return []string{"ps: " + err.Error()}
	}
	return busy(string(out), os.Getpid())
}

// busy is others over a ps listing (pid, ppid and command per line); pid
// is this process.
func busy(listing string, pid int) []string {
	type proc struct {
		ppid string
		line string
		f    []string
	}
	procs := map[string]proc{}
	var order []string
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		procs[f[0]] = proc{ppid: f[1], line: line, f: f}
		order = append(order, f[0])
	}
	self := map[string]bool{}
	for p := strconv.Itoa(pid); p != "" && p != "0" && !self[p]; p = procs[p].ppid {
		self[p] = true
	}
	var found []string
	for _, id := range order {
		p := procs[id]
		if self[id] {
			continue
		}
		f := p.f
		cmd := strings.Join(f[2:], " ")
		bin := filepath.Base(f[2])
		switch {
		case strings.Contains(cmd, "scripts/gate.sh"):
		case bin == "go" && len(f) > 3 && f[3] == "test":
		case strings.HasSuffix(bin, ".test"):
		case bin == "arbor" && !strings.Contains(cmd, ":8787"):
		default:
			continue
		}
		found = append(found, p.line)
	}
	return found
}

// headLines are the first lines of the day's report: what the runs were
// on. The machine is as LOAD_MACHINE said it for each run ("not stated"
// when it was not set); the stores are said for the configurations the day
// holds.
func headLines(d Day) []string {
	var machines []string
	seen := map[string]bool{}
	has := map[string]bool{}
	for _, r := range d.Runs {
		m := r.Machine
		if m == "" {
			m = "not stated"
		}
		if !seen[m] {
			seen[m] = true
			machines = append(machines, m)
		}
		has[r.Config] = true
	}
	lines := []string{"Machine: " + strings.Join(machines, "; ") + " (LOAD_MACHINE, as whoever launched the run said it)"}
	if has["postgres"] || has["two-nodes"] {
		var which []string
		for _, c := range []string{"postgres", "two-nodes"} {
			if has[c] {
				which = append(which, c)
			}
		}
		lines = append(lines, "Stream store: miniredis in the test's process, not Redis (for "+strings.Join(which, " and ")+")")
	}
	if has["postgres"] || has["two-nodes"] || has["two-nodes-valkey"] {
		lines = append(lines, "Postgres: the embedded one, started by the test, at its default configuration")
	}
	if has["two-nodes"] {
		lines = append(lines, "two-nodes: both nodes on the one embedded Postgres database and the one miniredis")
	}
	var streams []string
	for _, r := range d.Runs {
		if h := r.Extra["stream_store"]; h != "" && !slices.Contains(streams, r.Config+": "+h) {
			streams = append(streams, r.Config+": "+h)
		}
	}
	for _, s := range streams {
		lines = append(lines, "Stream store, "+s)
	}
	var pgPools []string
	for _, r := range d.Runs {
		if h := r.Extra["pg_pool"]; h != "" && !slices.Contains(pgPools, r.Config+": "+h) {
			pgPools = append(pgPools, r.Config+": "+h)
		}
	}
	for _, s := range pgPools {
		lines = append(lines, s)
	}
	if has["two-nodes-valkey"] {
		lines = append(lines, "two-nodes-valkey: both nodes on the one embedded Postgres database and the one real Valkey server, each node with its own client")
	}
	if has["sqlite"] {
		lines = append(lines, "sqlite: SQLite on a file, the memory store for the stream (no Redis, no miniredis)")
	}
	return append(lines, d.Notes...)
}
