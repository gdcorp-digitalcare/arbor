//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The poll, the lifetime sweep and the sweeper's chunk match as the
// database grows (docs/tasks.md K-30, K-20, K-21; docs/read-write.md
// §4.6): a database written as a node writes it (sessions opened, turns
// committed through the store's own calls, each reply delivered by the
// pump's path: StreamBacklog and MarkDelivered), of 100, 1,000 and 10,000
// actors, of which a few have due work:
//
//   - the poll: ClaimDue as runtime/dispatcher.go poll calls it (30 s
//     lease, the free slots 256 as its limit), with nothing due and with 5
//     actors due (the same 5 are claimed every call: each call's clock is
//     31 s past the last, so their leases lapse and their messages are
//     still unread);
//   - the lifetime sweep: Sweep, nothing past its lifetime or idle;
//   - the sweeper: StreamBacklog{OlderThan, Limit: 500} with 5 undelivered
//     rows in one session.
//
// Each call's time is the median of MEASURE_CALLS (default 50) single
// calls after 12 not timed (a kept plan); on Postgres the call is made on
// one held connection (a pool of one, auto_explain loaded and off), and
// the plans of the statements the rows name are auto_explain's (ANALYZE,
// BUFFERS) of one more call there (the kept plan), of a first call on a
// fresh connection and of a first call with plan_cache_mode forced generic,
// with no statistics (autovacuum off on every table since before the
// seed, never analyzed) and after the test's own ANALYZE. SQLite: the
// time, and EXPLAIN QUERY PLAN of the statements the store sends. Memory:
// the time.
//
//	go test -tags measure -run '^TestMeasureProbesBPoll$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
//
// MEASURE_ACTORS (100,1000,10000), MEASURE_STORES (memory,sqlite,postgres),
// MEASURE_CALLS. Asserts nothing about the values.
func TestMeasureProbesBPoll(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{100, 1000, 10000})
	calls := measureEnv(t, "MEASURE_CALLS", 50)
	stores := strings.Split(envOr("MEASURE_STORES", "memory,sqlite,postgres"), ",")
	var pgURL string
	if slices.Contains(stores, "postgres") {
		url, stop, err := integtest.StartPostgres()
		require.NoError(t, err)
		t.Cleanup(stop)
		pgURL = url
	}
	var table strings.Builder
	table.WriteString("| Store | Actors | Statistics | Poll, nothing due | Poll, 5 due | Lifetime sweep | Sweeper, 5 undelivered |\n|---|---|---|---|---|---|---|\n")
	for _, store := range stores {
		for _, n := range sizes {
			t.Run(fmt.Sprintf("%s/actors=%d", store, n), func(t *testing.T) {
				p := &probeB{t: t, calls: calls, name: store, n: n}
				switch store {
				case "memory":
					p.s = memory.NewCoordinationStore()
					p.run(&table)
				case "sqlite":
					sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
					t.Cleanup(func() { _ = sq.Close() })
					p.s, p.sq = sq, sq
					p.run(&table)
				case "postgres":
					p.pool = integtest.NewPool(t, pgURL)
					autovacuumOffEverywhere(t, p.pool)
					s, err := postgres.NewCoordinationStore(context.Background(), p.pool)
					require.NoError(t, err)
					p.s = s
					p.run(&table)
				}
			})
		}
	}
	t.Logf("MEASURE probes-b poll (load average %s, median of %d calls after 12):\n%s", loadAvg(), calls, table.String())
}

type probeB struct {
	t     *testing.T
	calls int
	name  string
	n     int
	s     domain.CoordinationStore
	sq    *sqlite.Store
	pool  *pgxpool.Pool
	// the poll's clock: every call 31 s past the one before
	now time.Time
}

var probeT0 = coordtest.T0()

func (p *probeB) run(table *strings.Builder) {
	t := p.t
	ctx := context.Background()
	began := time.Now()
	sessions := p.seed(ctx)
	t.Logf("MEASURE probes-b %s actors=%d: seeded %d sessions in %s (load average %s)", p.name, p.n, sessions, time.Since(began).Round(time.Millisecond), loadAvg())
	if p.pool != nil {
		t.Logf("MEASURE probes-b %s actors=%d rows: %s", p.name, p.n, p.rowCounts(ctx))
	}
	p.now = probeT0.Add(2 * time.Hour)

	stats := []string{"-"}
	if p.pool != nil {
		stats = []string{"none", "analyzed"}
	}
	// the sweeper's undelivered rows: 5 in a session of its own
	p.mine(ctx)
	dueSet := false
	for _, st := range stats {
		if st == "analyzed" {
			_, err := p.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
		}
		cs := p.measureCalls(ctx, st, &dueSet)
		fmt.Fprintf(table, "| %s | %d | %s | %s | %s | %s | %s |\n", p.name, p.n, st, cs[0], cs[1], cs[2], cs[3])
	}
	if p.sq != nil {
		p.sqlitePlans(ctx)
	}
}

// seed writes n actors: sessions of an exposed root and four children, each
// turn through ClaimAgent, CommitStep and ReleaseLease, the root's reply
// delivered as the pump delivers it. It is how many sessions it wrote.
func (p *probeB) seed(ctx context.Context) int {
	t := p.t
	sessions := p.n / 5
	for i := range sessions {
		id := fmt.Sprintf("s%05d", i)
		root := id + "-root"
		ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
		require.NoError(t, p.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: probeT0,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}}, nil))
		var sends []domain.Send
		var kids []string
		for c := 1; c <= 4; c++ {
			kid := fmt.Sprintf("%s-c%d", id, c)
			kids = append(kids, kid)
			child := domain.Agent{ID: kid, SessionID: id, ParentID: root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
				State: []byte(`{}`), MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
			sends = append(sends, domain.SpawnSend(child, domain.Message{SessionID: id, ToAgent: kid, FromAgent: root, Kind: domain.KindBoot,
				Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}))
		}
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s %s"}`, id, plantestFiller(id)))})
		p.commit(ctx, root, sends...)
		for _, kid := range kids {
			p.commit(ctx, kid)
		}
		backlog, err := p.s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
		require.NoError(t, err)
		for _, e := range backlog {
			require.NoError(t, p.s.MarkDelivered(ctx, e.Binding, e.Pos, probeT0))
		}
	}
	_ = t
	return sessions
}

func plantestFiller(key string) string { return strings.Repeat(key+"-", 8) }

func (p *probeB) commit(ctx context.Context, agent string, sends ...domain.Send) {
	t := p.t
	c, ok, err := p.s.ClaimAgent(ctx, agent, "n", time.Hour, probeT0)
	require.NoError(t, err)
	require.True(t, ok, agent)
	st := domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":1}`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(t, p.s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, probeT0))
	require.NoError(t, p.s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// mine is a session whose exposed root wrote 5 rows the pump has not
// delivered.
func (p *probeB) mine(ctx context.Context) {
	t := p.t
	id, root := "mine", "mine-root"
	ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
	require.NoError(t, p.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: probeT0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}}, nil))
	var sends []domain.Send
	for i := 1; i <= 5; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	p.commit(ctx, root, sends...)
	got, err := p.s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: probeT0.Add(time.Hour), Limit: 500})
	require.NoError(t, err)
	require.Len(t, got, 5, "the sweeper's read finds the 5 undelivered rows")
}

// due makes 5 actors, spread over the database, owe a message.
func (p *probeB) due(ctx context.Context) {
	sessions := p.n / 5
	for k := range 5 {
		id := fmt.Sprintf("s%05d", k*sessions/5)
		to := id + "-c2"
		_, _, err := p.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("due-%d", k), SessionID: id, ToAgent: to, FromAgent: "", Kind: domain.KindUserMsg,
			Payload: []byte(`{"text":"hello"}`), DeliverAt: probeT0, CreatedAt: probeT0}, probeT0)
		require.NoError(p.t, err)
	}
}

// poll is ClaimDue on s with the clock 31 s on, checked to claim want.
func (p *probeB) poll(s domain.CoordinationStore, want int) error {
	p.now = p.now.Add(31 * time.Second)
	got, err := s.ClaimDue(context.Background(), "n", 30*time.Second, 256, p.now)
	if err != nil {
		return err
	}
	if len(got) != want {
		return fmt.Errorf("claimed %d, want %d", len(got), want)
	}
	return nil
}

func (p *probeB) sweepCall(s domain.CoordinationStore) error {
	p.now = p.now.Add(31 * time.Second)
	res, err := s.Sweep(context.Background(), p.now)
	if err != nil {
		return err
	}
	if res.Terminated != 0 {
		return fmt.Errorf("the sweep terminated %d", res.Terminated)
	}
	return nil
}

func (p *probeB) backlogCall(s domain.CoordinationStore) error {
	got, err := s.StreamBacklog(context.Background(), domain.StreamQuery{OlderThan: probeT0.Add(time.Hour), Limit: 500})
	if err != nil {
		return err
	}
	if len(got) != 5 {
		return fmt.Errorf("the sweeper's read returned %d, want 5", len(got))
	}
	return nil
}

// medianOf is the median of calls single calls of f after 12 not timed.
func (p *probeB) medianOf(f func() error) time.Duration {
	for range 12 {
		require.NoError(p.t, f())
	}
	var ds []time.Duration
	for range p.calls {
		began := time.Now()
		require.NoError(p.t, f())
		ds = append(ds, time.Since(began))
	}
	return median(ds)
}

func msOf(d time.Duration) string { return fmt.Sprintf("%.3f ms", float64(d.Microseconds())/1000) }

// measureCalls times the four reads in the current statistics state and, on
// Postgres, reads their plans.
func (p *probeB) measureCalls(ctx context.Context, stats string, dueSet *bool) [4]string {
	t := p.t
	var out [4]string
	var kept *heldStore
	if p.pool != nil {
		kept = newHeldStore(t, p.pool)
	}
	var s domain.CoordinationStore = p.s
	if kept != nil {
		s = kept.s
	}
	if !*dueSet { // nothing due, the first state
		out[0] = msOf(p.medianOf(func() error { return p.poll(s, 0) }))
		if kept != nil {
			p.pgPlans(ctx, "poll, nothing due", stats, kept, func(h domain.CoordinationStore) error { return p.poll(h, 0) },
				[]string{"WITH due AS"})
		}
		p.due(ctx)
		*dueSet = true
		// a new connection: the plan kept for nothing due is not the subject
		if kept != nil {
			kept = newHeldStore(t, p.pool)
			s = kept.s
		}
	} else {
		out[0] = "(measured in the none state)"
	}
	out[1] = msOf(p.medianOf(func() error { return p.poll(s, 5) }))
	if kept != nil {
		p.pgPlans(ctx, "poll, 5 due", stats, kept, func(h domain.CoordinationStore) error { return p.poll(h, 5) }, []string{"WITH due AS"})
	}
	out[2] = msOf(p.medianOf(func() error { return p.sweepCall(s) }))
	if kept != nil {
		p.pgPlans(ctx, "lifetime sweep", stats, kept, p.sweepCall, []string{"SELECT 1 FROM session s", "SELECT x.id, CASE WHEN x.max_lifetime_at"})
	}
	out[3] = msOf(p.medianOf(func() error { return p.backlogCall(s) }))
	if kept != nil {
		p.pgPlans(ctx, "sweeper", stats, kept, p.backlogCall, []string{"SELECT c.pos, c.kind, c.for_whom"})
	}
	t.Logf("MEASURE probes-b %s actors=%d stats=%s: poll nothing due %s, poll 5 due %s, lifetime sweep %s, sweeper %s (load average %s)",
		p.name, p.n, stats, out[0], out[1], out[2], out[3], loadAvg())
	return out
}

// pgPlans logs, for each marker, the plan of the statement holding it: on
// kept's connection (its kept plan, after the calls the timing made), on a
// fresh connection's first call and on a fresh connection's first call
// with plan_cache_mode forced generic; and what each reads.
func (p *probeB) pgPlans(ctx context.Context, what, stats string, kept *heldStore, call func(domain.CoordinationStore) error, markers []string) {
	t := p.t
	fresh := newHeldStore(t, p.pool)
	generic := newHeldStore(t, p.pool)
	_, err := generic.pool.Exec(ctx, `SET plan_cache_mode = force_generic_plan`)
	require.NoError(t, err)
	for _, c := range []struct {
		name string
		h    *heldStore
	}{{"first call", fresh}, {"kept plan", kept}, {"generic plan", generic}} {
		plans := c.h.explain(t, func() { require.NoError(t, call(c.h.s)) })
		for _, m := range markers {
			var hit []string
			for _, pl := range plans {
				if strings.Contains(pl, m) {
					hit = append(hit, pl)
				}
			}
			t.Logf("MEASURE probes-b PLAN %s actors=%d stats=%s | %s | %s | %q: %d statement(s); reads: %s\n%s",
				p.name, p.n, stats, what, c.name, m, len(hit), relFacts(strings.Join(hit, "\n")), strings.Join(hit, "\n----\n"))
		}
	}
}

var (
	relNodeRe    = regexp.MustCompile(`(Seq Scan|Index Only Scan|Bitmap Index Scan|Index Scan|Bitmap Heap Scan)( using (\S+))? on (\S+)`)
	recheckRe    = regexp.MustCompile(`Rows Removed by Index Recheck: ([0-9]+)`)
	filterGoneRe = regexp.MustCompile(`Rows Removed by Filter: ([0-9]+)`)
	actualRe     = regexp.MustCompile(`actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=([0-9]+)`)
)

// relFacts is what a plan's scans of tables read: per node, the rows its
// scan returned and its filter and recheck removed, times its loops.
func relFacts(plan string) string {
	lines := strings.Split(plan, "\n")
	type key struct{ rel, node string }
	reads := map[key]int{}
	var order []key
	for i, l := range lines {
		m := relNodeRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		a := actualRe.FindStringSubmatch(l)
		if a == nil {
			continue
		}
		rows, _ := strconv.Atoi(a[1])
		loops, _ := strconv.Atoi(a[2])
		gone := 0
		for _, n := range lines[i+1 : min(i+10, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			for _, re := range []*regexp.Regexp{filterGoneRe, recheckRe} {
				if r := re.FindStringSubmatch(n); r != nil {
					v, _ := strconv.Atoi(r[1])
					gone += v
				}
			}
		}
		k := key{m[4], m[1] + m[2]}
		if _, ok := reads[k]; !ok {
			order = append(order, k)
		}
		reads[k] += (rows + gone) * loops
	}
	var parts []string
	for _, k := range order {
		parts = append(parts, fmt.Sprintf("%s by %s: %d", k.rel, k.node, reads[k]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}

func (p *probeB) rowCounts(ctx context.Context) string {
	var out []string
	for _, tb := range []string{"session", "agent", "message", "turn_step", "ledger_blob", "outbox_event", "binding", "ledger_event"} {
		var n int
		require.NoError(p.t, p.pool.QueryRow(ctx, `SELECT count(*) FROM `+tb).Scan(&n))
		out = append(out, fmt.Sprintf("%s %d", tb, n))
	}
	return strings.Join(out, ", ")
}

// sqlitePlans logs EXPLAIN QUERY PLAN of the statements the store sends.
func (p *probeB) sqlitePlans(ctx context.Context) {
	t := p.t
	plan := func(q string, args ...any) string {
		rows, err := p.sq.DB().QueryContext(ctx, `EXPLAIN QUERY PLAN `+q, args...)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			out = append(out, detail)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, " | ")
	}
	var live, all int
	require.NoError(t, p.sq.DB().QueryRow(`SELECT count(*) FROM agent WHERE status <> 'closed'`).Scan(&live))
	require.NoError(t, p.sq.DB().QueryRow(`SELECT count(*) FROM agent`).Scan(&all))
	t.Logf("MEASURE probes-b sqlite actors=%d: live agents %d of %d", p.n, live, all)
	t.Logf("MEASURE probes-b sqlite PLAN agents (ClaimDue's first statement; Sweep's with its status list): %s",
		plan(`SELECT * FROM agent WHERE status <> 'closed' ORDER BY created_at, id`))
	t.Logf("MEASURE probes-b sqlite PLAN Sweep's agents: %s", plan(`SELECT * FROM agent WHERE status IN ('initializing', 'running', 'parked') ORDER BY created_at, id`))
	t.Logf("MEASURE probes-b sqlite PLAN due, once per live agent: %s",
		plan(`SELECT * FROM message WHERE to_agent = ? AND processed_at IS NULL AND deliver_at <= ?`, "s00000-c2", probeT0.UnixNano()))
	t.Logf("MEASURE probes-b sqlite PLAN unfinished, once per live agent: %s",
		plan(`SELECT final FROM turn_step WHERE agent_id = ? ORDER BY epoch DESC, step DESC LIMIT 1`, "s00000-c2"))
	t.Logf("MEASURE probes-b sqlite PLAN the sweeper's read (the store's, copied): %s", plan(sweepStatement, probeT0.Add(time.Hour).UnixNano(), 0, 500))
}
