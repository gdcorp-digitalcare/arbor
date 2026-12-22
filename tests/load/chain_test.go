package load_test

// Where the driver's turn goes (K-56), from each session's own ledger, and
// the two other readings the same run takes: the Redis pools' counters and
// the size of the nodes' Postgres pool. Nothing here is asserted of a run
// and none is a time the harness fails on; the helpers are plain functions
// over made ledgers and made metrics, so the unit suite tests them on the
// memory stores.
//
// The ledger rows a span is made of (usecase.ReadLedger, domain.LedgerEntry):
//
//	message row   At, the instant the post's commit stamped the message
//	              (its creation; a user message is due at once)
//	step row      Step.CommittedAt, the instant the step's commit returned
//	              (Step.Processed: the inbox seqs the step consumed; Step.Final:
//	              the step ended its turn)
//
// A turn is an agent's run of steps up to and including the one marked Final
// (the step whose outbox row is the reply). The message's span runs from its
// own row's At to the commit of the first step of the turn that consumed
// it, and from there to the commit of that turn's last step. The ledger's
// instants are the node's clock and the driver's are the driver's: in this
// harness the nodes and the driver are one process, so they are one clock.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// turnTimes is one posted message and the turn that consumed it, by the
// instants the ledger carries.
type turnTimes struct {
	Agent string
	Seq   int64
	// PostedAt is the message row's instant, FirstAt the commit of the
	// consuming turn's first step, LastAt the commit of its last step (zero
	// when the turn had no step marked final in the ledger).
	PostedAt, FirstAt, LastAt time.Time
	// Together is how many posted messages the same turn took (1: alone).
	Together int
	// MidTurn says the message was posted after the turn's first commit (a
	// message the running turn merged in): its wake is not a wake, so it is
	// counted and left out of the wake and work spans.
	MidTurn bool
}

// spansOfLedger finds, for every message the outside posted to the session
// (a user message from no agent), the turn that consumed it. unconsumed is
// how many posted messages no step consumed (reported, never an error: a
// run that is not finished says so elsewhere, sessionProblems).
func spansOfLedger(entries []domain.LedgerEntry) (turns []turnTimes, unconsumed int) {
	posted := map[int64]time.Time{}
	byAgent := map[string][]domain.TurnStep{}
	for _, e := range entries {
		switch {
		case e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.FromAgent == "":
			posted[e.Seq] = e.At
		case e.Entry == "step" && e.Step != nil:
			byAgent[e.Step.AgentID] = append(byAgent[e.Step.AgentID], *e.Step)
		}
	}
	taken := map[int64]bool{}
	agents := make([]string, 0, len(byAgent))
	for a := range byAgent {
		agents = append(agents, a)
	}
	sort.Strings(agents)
	flush := func(agent string, cur []domain.TurnStep, final bool) {
		first := cur[0].CommittedAt
		var last time.Time
		if final {
			last = cur[len(cur)-1].CommittedAt
		}
		var seqs []int64
		for _, s := range cur {
			for _, p := range s.Processed {
				if _, ok := posted[p]; ok && !taken[p] {
					taken[p] = true
					seqs = append(seqs, p)
				}
			}
		}
		for _, q := range seqs {
			turns = append(turns, turnTimes{Agent: agent, Seq: q, PostedAt: posted[q], FirstAt: first, LastAt: last,
				Together: len(seqs), MidTurn: posted[q].After(first)})
		}
	}
	for _, a := range agents {
		steps := byAgent[a]
		sort.SliceStable(steps, func(i, j int) bool { return steps[i].Pos < steps[j].Pos })
		var cur []domain.TurnStep
		for _, s := range steps {
			cur = append(cur, s)
			if s.Final {
				flush(a, cur, true)
				cur = nil
			}
		}
		if len(cur) > 0 {
			flush(a, cur, false)
		}
	}
	return turns, len(posted) - len(taken)
}

// ChainRecord is a run's account of where the driver's turn goes: the spans
// from the ledgers (in ms), beside what the report already holds.
type ChainRecord struct {
	// Messages is the posted messages the ledgers hold, Consumed those a step
	// took, Unconsumed the rest; MidTurn the consumed ones posted after their
	// turn's first commit, Shared the consumed ones whose turn took more than
	// one message, NoFinal those whose turn has no final step in the ledger.
	Messages    int       `json:"messages"`
	Consumed    int       `json:"consumed"`
	Unconsumed  int       `json:"unconsumed"`
	MidTurn     int       `json:"mid_turn"`
	Shared      int       `json:"shared_turn"`
	NoFinal     int       `json:"no_final_step"`
	WakeMS      soak.Dist `json:"wake_ms"`      // message committed -> the turn's first commit
	WorkMS      soak.Dist `json:"work_ms"`      // the turn's first commit -> its last commit
	WakeOver1s  int       `json:"wake_over_1s"` // turns whose wake exceeded 1 s
	WakeOver10s int       `json:"wake_over_10s"`
	WakeMaxMS   float64   `json:"wake_max_ms"`
	// From the report: the post, the driver's turn, the node's own turn.
	PostMS       soak.Dist `json:"post_ms"`
	NodeTurnMS   soak.Dist `json:"node_turn_ms"`
	DriverTurnMS soak.Dist `json:"driver_turn_ms"`
	// UnaccountedMS is the driver's mean turn less the mean wake and the mean
	// work: the stretch from the post's sending to the message's commit and
	// the one from the last commit to the reply frame at the driver, whose
	// sum is all the ledger cannot see.
	UnaccountedMS float64 `json:"unaccounted_mean_ms"`
}

// quantile is the nearest-rank quantile of an ascending slice.
func quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(q*float64(len(sorted)))) - 1
	return sorted[max(0, min(i, len(sorted)-1))]
}

// distOfMS is the n, mean, p50, p95, p99 and max of samples in ms (nearest
// rank), the zero Dist for none.
func distOfMS(vs []float64) soak.Dist {
	if len(vs) == 0 {
		return soak.Dist{}
	}
	s := append([]float64(nil), vs...)
	sort.Float64s(s)
	var sum float64
	for _, v := range s {
		sum += v
	}
	return soak.Dist{N: len(s), Mean: sum / float64(len(s)), P50: quantile(s, 0.5), P95: quantile(s, 0.95), P99: quantile(s, 0.99), Max: s[len(s)-1]}
}

func durMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// chainOf is the record of a run: the spans of every session's ledger and
// the report's own distributions.
func chainOf(ends []sessionEnd, rep *soak.LoadReport) *ChainRecord {
	c := &ChainRecord{PostMS: rep.PostMS, DriverTurnMS: rep.TurnMS, NodeTurnMS: rep.Drive.Node.TurnMS}
	var wake, work []float64
	for _, e := range ends {
		c.Messages += e.Posted
		c.Unconsumed += e.Unconsumed
		for _, t := range e.Turns {
			c.Consumed++
			if t.Together > 1 {
				c.Shared++
			}
			if t.LastAt.IsZero() {
				c.NoFinal++
			}
			if t.MidTurn {
				c.MidTurn++
				continue
			}
			w := durMS(t.FirstAt.Sub(t.PostedAt))
			wake = append(wake, w)
			if w > 1000 {
				c.WakeOver1s++
			}
			if w > 10000 {
				c.WakeOver10s++
			}
			c.WakeMaxMS = math.Max(c.WakeMaxMS, w)
			if !t.LastAt.IsZero() {
				work = append(work, durMS(t.LastAt.Sub(t.FirstAt)))
			}
		}
	}
	c.WakeMS, c.WorkMS = distOfMS(wake), distOfMS(work)
	if c.WakeMS.N > 0 && c.WorkMS.N > 0 && c.DriverTurnMS.N > 0 {
		c.UnaccountedMS = c.DriverTurnMS.Mean - c.WakeMS.Mean - c.WorkMS.Mean
	}
	return c
}

// line is the record in a sentence: of the driver's mean turn, each span.
func (c *ChainRecord) line() string {
	if c.WakeMS.N == 0 || c.WorkMS.N == 0 {
		return fmt.Sprintf("of the driver's turn of %.1f ms at the mean: no turn could be measured from the ledgers (%d messages posted, %d consumed, %d unconsumed)",
			c.DriverTurnMS.Mean, c.Messages, c.Consumed, c.Unconsumed)
	}
	return fmt.Sprintf("of the driver's turn of %.1f ms at the mean: the post %.1f ms (of which only the part before the message's commit belongs to the turn; the rest overlaps the next span), "+
		"from the message's commit to the turn's first commit %.1f ms, from the first commit to the last %.1f ms, "+
		"unaccounted %.1f ms (the post's sending to the message's commit, plus the last commit to the reply frame at the driver); the node's own turn is %.1f ms at the mean",
		c.DriverTurnMS.Mean, c.PostMS.Mean, c.WakeMS.Mean, c.WorkMS.Mean, c.UnaccountedMS, c.NodeTurnMS.Mean)
}

// lateLine counts the turns whose wake passed 1 s and 10 s.
func (c *ChainRecord) lateLine() string {
	return fmt.Sprintf("wake over 1 s: %d turns; over 10 s: %d turns; the largest %.1f ms (of %d measured; %d unconsumed, %d merged into a running turn, %d sharing a turn with another message, %d with no final step)",
		c.WakeOver1s, c.WakeOver10s, c.WakeMaxMS, c.WakeMS.N, c.Unconsumed, c.MidTurn, c.Shared, c.NoFinal)
}

// chainNotes say, in the report's method notes, what the table is and what
// it cannot say.
func chainNotes() []string {
	return []string{
		"driver's turn, where it goes: from each session's ledger at the end of the run; a posted message's row instant (At) is when its commit stamped it, a step's instant (CommittedAt) is when its commit returned; a turn is an agent's steps up to the one marked final; the ledger's instants are the node's clock and the driver's are the driver's, one clock in this harness (nodes and driver are one process)",
		"not measured: the turn's start. The node's turn histogram times a whole turn (claim to end) and the step histogram pools every step, so the first step's own time is not separate; between the message's commit and the turn's first commit lie the wake (the notice, the claim, the load) and the first step's own work, together",
		"not measured: the post's sending to the message's commit, and the last commit to the reply frame at the driver; the table's unaccounted row is their sum (the driver's turn less the two ledger spans, at the mean)",
	}
}

// chainRows are the table of one run, as Markdown rows under chainHeader.
func chainRows(load string, run int, c *ChainRecord) string {
	row := func(name, src string, d soak.Dist) string {
		return fmt.Sprintf("| %s | %d | %s | %s | %d | %.1f | %.1f | %.1f | %.1f |\n", load, run, name, src, d.N, d.Mean, d.P50, d.P95, d.P99)
	}
	var b strings.Builder
	b.WriteString(row("post: sent to returned", "driver's clock (post_ms)", c.PostMS))
	b.WriteString(row("message committed to the turn's first commit", "ledger", c.WakeMS))
	b.WriteString(row("the turn's first commit to its last commit", "ledger", c.WorkMS))
	b.WriteString(row("the node's turn, claim to end", "node histogram (arbor.runtime.turn.duration_seconds)", c.NodeTurnMS))
	b.WriteString(row("the driver's turn: post sent to reply frame", "driver's clock (turn_ms)", c.DriverTurnMS))
	fmt.Fprintf(&b, "| %s | %d | unaccounted: driver's turn less the two ledger spans | derived, mean only | | %.1f | | | |\n", load, run, c.UnaccountedMS)
	return b.String()
}

const chainHeader = "| load | run | span | source | n | mean ms | p50 | p95 | p99 |\n|---|---|---|---|---|---|---|---|---|\n"

// chainMarkdown is every run's chain, a section per configuration, each
// table followed by the run's sentence and its late wakes.
func chainMarkdown(gs []*group) string {
	var b strings.Builder
	var lines []string
	started := false
	current := ""
	flush := func() {
		if len(lines) > 0 {
			b.WriteString("\n" + strings.Join(lines, "\n") + "\n")
			lines = nil
		}
	}
	for _, g := range gs {
		for _, r := range g.runs {
			if r.Chain == nil {
				continue
			}
			if !started {
				started = true
				b.WriteString("\n## Where the driver's turn goes\n\nFrom each session's ledger at the end of the run, beside the driver's own post and turn and the node's turn histogram; the chain is: post sent, message committed, (the turn starts: not measured), turn's first commit, turn's last commit, reply frame at the driver. The notes of each configuration's Method say what is and is not measured.\n")
			}
			if g.config != current {
				flush()
				current = g.config
				fmt.Fprintf(&b, "\n### Driver's turn: %s\n\n%s", g.config, chainHeader)
			}
			load := fmt.Sprintf("%d x %d, %s", g.sessions, g.turns, latencyName(msDuration(g.latencyMS)))
			b.WriteString(chainRows(load, r.Run, r.Chain))
			lines = append(lines, fmt.Sprintf("- %s, %s, run %d: %s.\n  %s", g.config, load, r.Run, r.Chain.line(), r.Chain.lateLine()))
		}
	}
	flush()
	return b.String()
}

// PoolCount is one Redis pool of one node: the waits and timeouts over the
// drive (the counters' growth) and the connections and idle at its end.
type PoolCount struct {
	Waits       int64 `json:"waits"`
	Timeouts    int64 `json:"timeouts"`
	Connections int64 `json:"connections"`
	Idle        int64 `json:"idle"`
}

// NodePools is one node's two pools, by name (redis.pool).
type NodePools struct {
	Node  string               `json:"node"`
	Pools map[string]PoolCount `json:"pools"`
}

// RedisPoolRecord is a run's Redis pools: each node's, or NA saying why
// there are none.
type RedisPoolRecord struct {
	NA    string      `json:"n_a,omitempty"`
	Nodes []NodePools `json:"nodes,omitempty"`
}

// redisPoolReading is one node's arbor.redis.pool.* series by pool, as the
// metrics body holds them.
func redisPoolReading(ms []telemetry.Metric) map[string]PoolCount {
	out := map[string]PoolCount{}
	for _, m := range ms {
		pool := m.Attributes[string(telemetry.KeyRedisPool)]
		if pool == "" {
			continue
		}
		c := out[pool]
		switch m.Name {
		case telemetry.MetricRedisPoolWaits:
			c.Waits += int64(m.Value)
		case telemetry.MetricRedisPoolTimeouts:
			c.Timeouts += int64(m.Value)
		case telemetry.MetricRedisPoolConnections:
			c.Connections += int64(m.Value)
		case telemetry.MetricRedisPoolIdle:
			c.Idle += int64(m.Value)
		default:
			continue
		}
		out[pool] = c
	}
	return out
}

// redisPoolRecord is the delta of the two counters over the drive and the
// gauges at its end, per node and pool, from each node's metrics read before
// the drive (before) and after it (after). No pool series on any node after
// it: n/a (the stream store is not Redis).
func redisPoolRecord(nodes []string, before, after [][]telemetry.Metric) *RedisPoolRecord {
	rec := &RedisPoolRecord{}
	any := false
	for i, id := range nodes {
		var b, a map[string]PoolCount
		if i < len(before) {
			b = redisPoolReading(before[i])
		}
		if i < len(after) {
			a = redisPoolReading(after[i])
		}
		np := NodePools{Node: id, Pools: map[string]PoolCount{}}
		for _, pool := range []string{telemetry.RedisPoolCommands, telemetry.RedisPoolReaders} {
			end, ok := a[pool]
			if !ok {
				continue
			}
			any = true
			start := b[pool]
			np.Pools[pool] = PoolCount{Waits: end.Waits - start.Waits, Timeouts: end.Timeouts - start.Timeouts, Connections: end.Connections, Idle: end.Idle}
		}
		rec.Nodes = append(rec.Nodes, np)
	}
	if !any {
		return &RedisPoolRecord{NA: "n/a: this configuration's stream store is not Redis (no node reports an arbor.redis.pool.* series)"}
	}
	return rec
}

func redisPoolNotes() []string {
	return []string{"Redis pools: each node's own arbor.redis.pool.waits and .timeouts (calls that waited for a connection and calls that gave up), the growth over the drive, and arbor.redis.pool.connections and .idle at its end, for the commands' pool and the blocking reads' (readers), read from each node's GET /v1/admin/metrics after the node's reflect tick sampled them (the tick is fired by the harness before the drive and after it, not by a timer); n/a where the stream store is not Redis"}
}

// poolsMarkdown is the Redis pools' table over every run holding a record.
func poolsMarkdown(gs []*group) string {
	var rows []string
	for _, g := range gs {
		for _, r := range g.runs {
			if r.RedisPools == nil {
				continue
			}
			load := fmt.Sprintf("%d x %d | %s", g.sessions, g.turns, latencyName(msDuration(g.latencyMS)))
			if r.RedisPools.NA != "" {
				rows = append(rows, fmt.Sprintf("| %s | %s | %d | n/a | n/a | n/a | n/a | n/a | n/a | n/a | n/a | n/a |", g.config, load, r.Run))
				continue
			}
			for _, n := range r.RedisPools.Nodes {
				c, rd := n.Pools[telemetry.RedisPoolCommands], n.Pools[telemetry.RedisPoolReaders]
				rows = append(rows, fmt.Sprintf("| %s | %s | %d | %s | %d | %d | %d | %d | %d | %d | %d | %d |", g.config, load, r.Run, n.Node,
					c.Waits, c.Timeouts, c.Connections, c.Idle, rd.Waits, rd.Timeouts, rd.Connections, rd.Idle))
			}
		}
	}
	if len(rows) == 0 {
		return ""
	}
	return "\n## Redis pools, per node\n\nThe growth of the waits and the timeouts over the drive, and the connections and the idle ones at its end (the Method notes say how they are read).\n\n" +
		"| config | sessions x turns | model | run | node | commands: waits | timeouts | connections | idle | readers: waits | timeouts | connections | idle |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|\n" +
		strings.Join(rows, "\n") + "\n"
}

// pgPoolSize is LOAD_PG_POOL: the most connections of each node's Postgres
// pool; 0 when unset (pgx's default, max(4, CPUs)); an error when it is not
// a positive integer.
func pgPoolSize(getenv func(string) string) (int32, error) {
	v := strings.TrimSpace(getenv("LOAD_PG_POOL"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("LOAD_PG_POOL must be a positive integer (the most connections of each node's Postgres pool), not %q", v)
	}
	return int32(n), nil
}

// harnessConns are the connections of the harness itself on the server: the
// notices' LISTEN connection.
const harnessConns = 1

// checkPoolLimit fails, in plain words, when the pools together (and the
// harness's own connection) could hold more connections than the server
// allows.
func checkPoolLimit(sizes []int32, serverMax int) error {
	sum := harnessConns
	for _, s := range sizes {
		sum += int(s)
	}
	if sum > serverMax {
		return fmt.Errorf("the run's Postgres pools could hold %d connections (%v, and %d for the harness's listener) and the server allows %d (max_connections): lower LOAD_PG_POOL; the server's settings are not changed by the test", sum, sizes, harnessConns, serverMax)
	}
	return nil
}

// pgPoolLine says the pools in force and the server's limit, for the head
// and the method notes.
func pgPoolLine(sizes []int32, set int32, serverMax int) string {
	how := "LOAD_PG_POOL unset: pgx's default, max(4, CPUs)"
	if set > 0 {
		how = fmt.Sprintf("LOAD_PG_POOL=%d", set)
	}
	return fmt.Sprintf("Postgres pools: %d, one a node, each with MaxConns %v as the pool reports it (%s); the server's max_connections is %d (current_setting, as SHOW reports it)", len(sizes), sizes, how, serverMax)
}

// distinctPools are the Postgres pools of nodes' stores, each once.
func distinctPools(pools []*pgxpool.Pool) []*pgxpool.Pool {
	var out []*pgxpool.Pool
	for _, p := range pools {
		if p == nil {
			continue
		}
		dup := false
		for _, q := range out {
			dup = dup || q == p
		}
		if !dup {
			out = append(out, p)
		}
	}
	return out
}

// readNodeMetrics reads each node's own GET /v1/admin/metrics after firing
// the node's reflect tick, the sample that reads the Redis pools (a node of
// the harness has no timer of its own for it).
func readNodeMetrics(ctx context.Context, nodes []*arbortest.Node) ([][]telemetry.Metric, error) {
	var all [][]telemetry.Metric
	for _, n := range nodes {
		n.ReflectNow()
		who := n.Identity("pool-reader", domain.AudienceEmployee, domain.ScopeAdminRead)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+"/v1/admin/metrics", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+who.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("read %s's metrics: %w", n.App.Cfg.NodeID, err)
		}
		var got struct {
			Metrics []telemetry.Metric `json:"metrics"`
		}
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("read %s's metrics: %s, %v", n.App.Cfg.NodeID, resp.Status, err)
		}
		all = append(all, got.Metrics)
	}
	return all, nil
}

// pgPoolPoint is one reading of a node's Postgres pool (pgxpool's Stat).
type pgPoolPoint struct {
	Acquires, Empty, Canceled int64
	Acquire, EmptyWait        time.Duration
	Total, Max                int32
}

// PgPoolCount is one node's Postgres pool over a drive, by the pool's own
// account: the growth of its acquires, of those that found no idle
// connection (the pool opened one or the call waited), of those cancelled,
// of the summed time acquires took and of the time the ones that found the
// pool empty waited; and at the end the connections it holds open and its
// limit. The pool keeps no peak: it opens a connection only when an acquire
// needs one and closes none within a run, so the connections open at the
// end are the most it held at once.
type PgPoolCount struct {
	Node        string  `json:"node"`
	Acquires    int64   `json:"acquires"`
	Empty       int64   `json:"empty_acquires"`
	Canceled    int64   `json:"canceled_acquires"`
	AcquireMS   float64 `json:"acquire_ms"`
	EmptyWaitMS float64 `json:"empty_wait_ms"`
	Open        int32   `json:"open_at_end"`
	Max         int32   `json:"max"`
}

// readPgPools reads each node's Postgres pool now (nil for a node whose
// store is not Postgres).
func readPgPools(nodes []*arbortest.Node) []*pgPoolPoint {
	out := make([]*pgPoolPoint, len(nodes))
	for i, n := range nodes {
		if p := pgPool(n); p != nil {
			s := p.Stat()
			out[i] = &pgPoolPoint{Acquires: s.AcquireCount(), Empty: s.EmptyAcquireCount(), Canceled: s.CanceledAcquireCount(),
				Acquire: s.AcquireDuration(), EmptyWait: s.EmptyAcquireWaitTime(), Total: s.TotalConns(), Max: s.MaxConns()}
		}
	}
	return out
}

// pgPoolRecord is each node's pool over the drive: after less before.
func pgPoolRecord(ids []string, before, after []*pgPoolPoint) []PgPoolCount {
	var out []PgPoolCount
	for i, id := range ids {
		if i >= len(before) || i >= len(after) || before[i] == nil || after[i] == nil {
			continue
		}
		b, a := before[i], after[i]
		out = append(out, PgPoolCount{Node: id, Acquires: a.Acquires - b.Acquires, Empty: a.Empty - b.Empty, Canceled: a.Canceled - b.Canceled,
			AcquireMS: float64(a.Acquire-b.Acquire) / float64(time.Millisecond), EmptyWaitMS: float64(a.EmptyWait-b.EmptyWait) / float64(time.Millisecond),
			Open: a.Total, Max: a.Max})
	}
	return out
}

// pgPoolsMarkdown is the Postgres pools' table over every run holding one.
func pgPoolsMarkdown(gs []*group) string {
	var rows []string
	for _, g := range gs {
		for _, r := range g.runs {
			for _, n := range r.PgPools {
				mean := 0.0
				if n.Acquires > 0 {
					mean = n.AcquireMS / float64(n.Acquires)
				}
				rows = append(rows, fmt.Sprintf("| %s | %d x %d | %s | %d | %s | %d | %d | %d | %d | %.1f | %.3f | %.1f |", g.config, g.sessions, g.turns,
					latencyName(msDuration(g.latencyMS)), r.Run, n.Node, n.Max, n.Open, n.Acquires, n.Empty, n.AcquireMS, mean, n.EmptyWaitMS))
			}
		}
	}
	if len(rows) == 0 {
		return ""
	}
	return "\n## Postgres pools, per node\n\nEach node's pool by its own account (pgxpool's Stat), as growth over the drive: the acquires, those that found no idle connection (the pool opened one or the call waited), the summed time all acquires took with its mean, and the time the ones that found the pool empty waited. \"open\" is the connections held at the end: the pool opens one only when an acquire needs it and closes none within a run, so it is the most held at once; the pool keeps no peak of its own. node-one's pool also carries the harness's few reads before and after the drive. Cancelled acquires are in the JSON.\n\n" +
		"| config | sessions x turns | model | run | node | max | open | acquires | found empty | acquire ms, summed | mean ms | empty wait ms, summed |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n" +
		strings.Join(rows, "\n") + "\n"
}
