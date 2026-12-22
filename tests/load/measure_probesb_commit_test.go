//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// K-19 (docs/tasks.md; docs/read-write.md §4.6): a commit's path reads a
// whole table in two statements, each reached by the store's own calls on
// a database a node wrote:
//
//   - _check_bindings' duplicate check (reads binding): the CommitStep of
//     a root that spawns an actor with a binding (a listener's
//     subscription), in a session opened by CreateSession and claimed;
//   - (MEASURE_K19=spawn: the same commit with no binding of the behavior's own)
//   - _maybe_close_session's terminate reason (reads message): the
//     CommitStep with which the last actor of a session, its entry root,
//     closes (Status closed, after the commit that made it closing and
//     the claim that took the terminate the kernel wrote to it), the
//     session having no outcome row.
//
// The database: "rich chats" (an exposed root that spawns four children and
// a listener bound to its replies, each turn committed and its lease
// released, the reply delivered by StreamBacklog and MarkDelivered), as
// many as it takes for the table the statement reads to hold MEASURE_ROWS
// (default 1000,10000) rows. Each timed call is the one commit above in a
// fresh session (opened, claimed, and for the second statement made
// closing first, before the timing), median of MEASURE_CALLS (default 50)
// after 12 not timed; on Postgres on one held connection (so the plan is
// the kept one), with no statistics and after ANALYZE, and the statement's
// plans by auto_explain on that connection (kept), a fresh connection's
// first call and a fresh connection forced to the generic plan.
//
//	go test -tags measure -run '^TestMeasureProbesBCommit$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureProbesBCommit(t *testing.T) {
	targets := measureInts(t, "MEASURE_ROWS", []int{1000, 10000})
	calls := measureEnv(t, "MEASURE_CALLS", 50)
	stores := strings.Split(envOr("MEASURE_STORES", "sqlite,memory,postgres"), ",")
	stmts := strings.Split(envOr("MEASURE_K19", "bindings,close"), ",")
	var pgURL string
	for _, s := range stores {
		if s == "postgres" {
			url, stop, err := integtest.StartPostgres()
			require.NoError(t, err)
			t.Cleanup(stop)
			pgURL = url
		}
	}
	var table strings.Builder
	table.WriteString("| Statement | Table rows | Store | Statistics | The commit's call (median) |\n|---|---|---|---|---|\n")
	for _, stmt := range stmts {
		for _, target := range targets {
			sessions := 0
			for _, store := range stores {
				t.Run(fmt.Sprintf("%s/rows=%d/%s", stmt, target, store), func(t *testing.T) {
					k := &k19{t: t, stmt: stmt, target: target, calls: calls, store: store, sessions: sessions}
					switch store {
					case "memory":
						k.s = memory.NewCoordinationStore()
					case "sqlite":
						sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
						t.Cleanup(func() { _ = sq.Close() })
						k.s, k.sq = sq, sq
					case "postgres":
						k.pool = integtest.NewPool(t, pgURL)
						autovacuumOffEverywhere(t, k.pool)
						s, err := postgres.NewCoordinationStore(context.Background(), k.pool)
						require.NoError(t, err)
						k.s = s
					}
					k.run(&table)
					if store == "sqlite" || (store == "postgres" && sessions == 0) {
						sessions = k.sessions
					}
				})
			}
		}
	}
	t.Logf("MEASURE probes-b K-19 (load average %s, median of %d calls after 12):\n%s", loadAvg(), calls, table.String())
}

type k19 struct {
	t        *testing.T
	stmt     string
	target   int
	calls    int
	store    string
	s        domain.CoordinationStore
	sq       *sqlite.Store
	pool     *pgxpool.Pool
	sessions int // the sessions that make the target
	n        int // sessions made
	prepN    int // sessions made for the timed calls
}

func (k *k19) count(ctx context.Context, table string) int {
	var n int
	switch {
	case k.pool != nil:
		require.NoError(k.t, k.pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n))
	case k.sq != nil:
		require.NoError(k.t, k.sq.DB().QueryRow(`SELECT count(*) FROM `+table).Scan(&n))
	default:
		n = -1
	}
	return n
}

func (k *k19) table() string {
	if k.stmt == "bindings" || k.stmt == "spawn" {
		return "binding"
	}
	return "message"
}

func (k *k19) run(table *strings.Builder) {
	t := k.t
	ctx := context.Background()
	began := time.Now()
	if k.sessions > 0 { // the count another store found
		for range k.sessions {
			k.rich(ctx, k.s)
		}
	} else {
		for k.count(ctx, k.table()) < k.target {
			for range 25 {
				k.rich(ctx, k.s)
			}
		}
		k.sessions = k.n
	}
	rows := "(the sessions of the store that counted)"
	if n := k.count(ctx, k.table()); n >= 0 {
		rows = strconv.Itoa(n)
	}
	t.Logf("MEASURE probes-b K-19 %s %s rows=%d: %d rich chats, %s rows in %s, written in %s (load average %s)", k.store, k.stmt, k.target, k.n, k.table(), rows,
		time.Since(began).Round(time.Millisecond), loadAvg())
	if k.pool != nil {
		t.Logf("MEASURE probes-b K-19 %s rows=%d: %s", k.stmt, k.target, (&probeB{t: t, pool: k.pool}).rowCounts(ctx))
	}
	stats := []string{"-"}
	if k.pool != nil {
		stats = []string{"none", "analyzed"}
	}
	for _, st := range stats {
		if st == "analyzed" {
			_, err := k.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
		}
		d := k.measure(ctx, st)
		fmt.Fprintf(table, "| %s | %s (%d chats) | %s | %s | %s |\n", k.stmt, rows, k.n, k.store, st, msOf(d))
	}
	if k.sq != nil {
		k.sqlitePlans(ctx)
	}
}

// rich is a session as a node writes one: the chat of plantest, through s.
func (k *k19) rich(ctx context.Context, s domain.CoordinationStore) {
	t := k.t
	id := fmt.Sprintf("r%05d", k.n)
	k.n++
	root, listener := id+"-root", id+"-l"
	ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: probeT0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}}, nil))
	boot := func(to string) domain.Message {
		return domain.Message{SessionID: id, ToAgent: to, FromAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}
	}
	child := func(cid string) domain.Agent {
		return domain.Agent{ID: cid, SessionID: id, ParentID: root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
	}
	var sends []domain.Send
	var kids []string
	for c := 1; c <= 4; c++ {
		kid := fmt.Sprintf("%s-c%d", id, c)
		kids = append(kids, kid)
		sends = append(sends, domain.SpawnSend(child(kid), boot(kid)))
	}
	sub := domain.Binding{ID: id + "-sub", Session: id, Source: domain.BindingSource{Kind: domain.BindActor, Actor: root},
		Types: []string{"reply"}, Made: domain.MadeByDefinition, StartNow: true}
	sends = append(sends, domain.SpawnSend(child(listener), boot(listener), sub))
	kids = append(kids, listener)
	sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s %s"}`, id, plantestFiller(id)))})
	k.commit(ctx, s, root, domain.Step{Send: sends})
	for _, kid := range kids {
		k.commit(ctx, s, kid, domain.Step{})
	}
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
	require.NoError(t, err)
	for _, e := range backlog {
		require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, probeT0))
	}
}

// commit is one claimed step of agent through s, the lease released.
func (k *k19) commit(ctx context.Context, s domain.CoordinationStore, agent string, step domain.Step) {
	c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, probeT0)
	require.NoError(k.t, err)
	require.True(k.t, ok, agent)
	k.stepOf(ctx, s, agent, c, step)
	require.NoError(k.t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

func (k *k19) stepOf(ctx context.Context, s domain.CoordinationStore, agent string, c domain.Claim, step domain.Step) {
	step.Recorded = []byte(`[]`)
	step.State = []byte(`{"n":1}`)
	step.Done = true
	for _, m := range c.Due {
		step.Consumed = append(step.Consumed, m.Seq)
	}
	if step.Status == "" && c.Agent.Status == domain.AgentInitializing {
		step.Status = domain.AgentRunning
	}
	require.NoError(k.t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: step}, probeT0))
}

// prep makes the session of one timed call on s and returns the call.
func (k *k19) prep(ctx context.Context, s domain.CoordinationStore, i int) func() error {
	t := k.t
	id := fmt.Sprintf("m-%06d", i)
	root := id + "-root"
	ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: probeT0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}}, nil))
	if k.stmt == "bindings" || k.stmt == "spawn" {
		c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, probeT0)
		require.NoError(t, err)
		require.True(t, ok)
		lid := id + "-l"
		l := domain.Agent{ID: lid, SessionID: id, ParentID: root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
		sub := domain.Binding{ID: id + "-sub", Session: id, Source: domain.BindingSource{Kind: domain.BindActor, Actor: root},
			Types: []string{"reply"}, Made: domain.MadeByDefinition, StartNow: true}
		bound := []domain.Binding{sub}
		if k.stmt == "spawn" { // a spawn with no binding of the behavior's own
			bound = nil
		}
		send := domain.SpawnSend(l, domain.Message{SessionID: id, ToAgent: lid, FromAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}, bound...)
		return func() error {
			step := domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":1}`), Send: []domain.Send{send}, Done: true, Status: domain.AgentRunning}
			for _, m := range c.Due {
				step.Consumed = append(step.Consumed, m.Seq)
			}
			return s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: step}, probeT0)
		}
	}
	// the entry root made closing, its terminate due: the call closes it
	k.commit(ctx, s, root, domain.Step{})
	k.commit(ctx, s, root, domain.Step{Status: domain.AgentClosing})
	c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, probeT0)
	require.NoError(t, err)
	require.True(t, ok)
	return func() error {
		step := domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":1}`), Done: true, Status: domain.AgentClosed}
		for _, m := range c.Due {
			step.Consumed = append(step.Consumed, m.Seq)
		}
		return s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: step}, probeT0)
	}
}

// measure times the call on s (a held connection on Postgres) and reads
// the statement's plans.
func (k *k19) measure(ctx context.Context, stats string) time.Duration {
	t := k.t
	var kept *heldStore
	s := k.s
	if k.pool != nil {
		kept = newHeldStore(t, k.pool)
		s = kept.s
	}
	next := func(s domain.CoordinationStore) func() error { k.prepN++; return k.prep(ctx, s, k.prepN) }
	// 12 + calls prepared before the timing
	var todo []func() error
	for range 12 + k.calls {
		todo = append(todo, next(s))
	}
	var ds []time.Duration
	for j, f := range todo {
		began := time.Now()
		require.NoError(t, f())
		if j >= 12 {
			ds = append(ds, time.Since(began))
		}
	}
	d := median(ds)
	t.Logf("MEASURE probes-b K-19 %s rows=%d %s stats=%s: the commit's call %s (load average %s)", k.stmt, k.target, k.store, stats, msOf(d), loadAvg())
	if kept != nil {
		k.pgPlans(ctx, stats, kept, next)
	}
	return d
}

func (k *k19) pgPlans(ctx context.Context, stats string, kept *heldStore, next func(domain.CoordinationStore) func() error) {
	t := k.t
	marker := "m.payload ->> 'reason'"
	if k.stmt == "bindings" || k.stmt == "spawn" {
		marker = "FROM binding x WHERE x.id = "
	}
	fresh := newHeldStore(t, k.pool)
	generic := newHeldStore(t, k.pool)
	_, err := generic.pool.Exec(ctx, `SET plan_cache_mode = force_generic_plan`)
	require.NoError(t, err)
	for _, c := range []struct {
		name string
		h    *heldStore
	}{{"first call", fresh}, {"kept plan", kept}, {"generic plan", generic}} {
		call := next(c.h.s)
		plans := c.h.explain(t, func() { require.NoError(t, call()) })
		var hit []string
		for _, pl := range plans {
			if strings.Contains(pl, marker) {
				hit = append(hit, pl)
			}
		}
		stmtMS := ""
		for _, h := range hit {
			stmtMS += " " + topTime(h)
		}
		t.Logf("MEASURE probes-b K-19 PLAN %s rows=%d stats=%s | %s | %d statement(s), time(ms)%s; reads: %s\n%s",
			k.stmt, k.target, stats, c.name, len(hit), stmtMS, relFacts(strings.Join(hit, "\n")), strings.Join(hit, "\n----\n"))
	}
}

var topTimeRe = regexp.MustCompile(`actual time=[0-9.]+\.\.([0-9.]+) rows=`)

// topTime is the statement's own time: its top node's.
func topTime(plan string) string {
	if m := topTimeRe.FindStringSubmatch(plan); m != nil {
		return m[1]
	}
	return "?"
}

func (k *k19) sqlitePlans(ctx context.Context) {
	t := k.t
	plan := func(q string, args ...any) string {
		rows, err := k.sq.DB().QueryContext(ctx, `EXPLAIN QUERY PLAN `+q, args...)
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
	t.Logf("MEASURE probes-b K-19 sqlite PLAN the duplicate check: %s", plan(`SELECT count(*) FROM binding WHERE id = ?`, "x"))
	t.Logf("MEASURE probes-b K-19 sqlite PLAN the terminate reason: %s", plan(`SELECT coalesce(payload, '') FROM message WHERE to_agent = ? AND kind = 'terminate' ORDER BY seq LIMIT 1`, "x"))
}
