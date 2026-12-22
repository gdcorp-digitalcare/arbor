//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25's red sequence (store/postgres/plans/blob_plan_test.go) measured at
// two sizes: a connection that analyzed (or never analyzed) a quiet database
// whose replies shared one body and swept twelve times, then an outage of
// MEASURE_DELIVERED delivered and 600 undelivered replies, each its own
// blob, written through the store, then the same connection's sweep (call
// 12, and four more on the kept plan): for the statements that read
// ledger_blob the rows read of it, and the time of call 12 and the median
// of calls 12 to 16. MEASURE_DELIVERED 1000 is about 1,600 blobs, 24400
// about 25,000.
//
//	MEASURE_DELIVERED=24400 go test -tags measure -run '^TestMeasureK25RedSequence$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureK25RedSequence(t *testing.T) {
	delivered := measureEnv(t, "MEASURE_DELIVERED", 1000)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Bodies | Statistics | ledger_blob rows | Call 12's time | Median of calls 12 to 16 | ledger_blob rows read by call 12, per statement | Returned |\n|---|---|---|---|---|---|---|\n")
	for _, shape := range []string{"few blobs kept", "distinct from the start"} {
		for _, analyzed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/analyzed=%v", strings.ReplaceAll(shape, " ", "_"), analyzed), func(t *testing.T) {
				// the sequence twice on a database of its own each: once
				// under auto_explain (the rows read of ledger_blob), once on
				// a bare connection (the time: auto_explain logs a plan for
				// every statement a function runs, which costs by itself)
				var calls [][]string
				var ds []time.Duration
				var blobs int
				for _, explain := range []bool{true, false} {
					ctx := plantest.ReadGuard(t)
					pool := plantest.NewPlanPool(t, url)
					s, err := postgres.NewCoordinationStore(ctx, pool)
					require.NoError(t, err)
					w := &k25Writer{t: t, s: s, distinct: shape == "distinct from the start"}
					for i := range 20 {
						w.chatty(fmt.Sprintf("other-%d", i), 4, 0)
					}
					w.chatty("mine", 4, 5)
					if analyzed {
						_, err := pool.Exec(ctx, `ANALYZE`)
						require.NoError(t, err)
						plantest.AnalyzedByTheTest(t, pool)
					} else {
						plantest.NeverAnalyzed(t, pool)
					}
					older := coordtest.T0().Add(time.Hour)
					call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)`
					each := func(i int) (string, []any) {
						if i == 12 {
							w.distinct = true
							w.outage(30, delivered, 600)
						}
						return call, []any{older}
					}
					if explain {
						calls = plantest.ExplainedCallsEach(t, pool, "auto", 17, each)
						require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&blobs))
						continue
					}
					conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
					require.NoError(t, err)
					defer conn.Close(ctx)
					for i := range 17 {
						c, args := each(i)
						began := time.Now()
						r, err := conn.Query(ctx, c, args...)
						require.NoError(t, err)
						for r.Next() {
						}
						require.NoError(t, r.Err())
						r.Close()
						if i >= 12 {
							ds = append(ds, time.Since(began))
						}
					}
				}
				first := ds[0]
				sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
				stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
				fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | 500 |\n", shape, stats, blobs, first, ds[len(ds)/2], k25BlobReads(calls[12]))
			})
		}
	}
	t.Logf("MEASURE K-25 red sequence, %d delivered (load average %s):\n%s", delivered, loadAvg(), b.String())
}

var (
	k25NodeRe    = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan|Bitmap Index Scan)( using (\S+))? on ledger_blob\b`)
	k25RowsRe    = regexp.MustCompile(`actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=([0-9]+)`)
	k25RemovedRe = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck|Join Filter): ([0-9]+)`)
	k25FirstDur  = regexp.MustCompile(`duration: ([0-9.]+) ms`)
)

// k25BlobReads is, per statement that reads ledger_blob (a statement of the
// function itself, or a lookup the function _blob_body ran once for a row,
// each its own plan under auto_explain's nested statements: counted and
// summed), its access path and the rows it read of ledger_blob (rows
// returned plus those a filter removed, times the loops).
func k25BlobReads(plans []string) string {
	type agg struct {
		plans, read, loops int
		paths              map[string]bool
	}
	by := map[string]*agg{}
	var order []string
	for _, p := range plans {
		lines := strings.Split(p, "\n")
		label := "?"
		for i, l := range lines {
			if _, rest, ok := strings.Cut(l, "Query Text:"); ok {
				label = strings.TrimSpace(rest)
				if label == "" && i+1 < len(lines) {
					label = strings.TrimSpace(lines[i+1])
				}
				if len(label) > 40 {
					label = label[:40]
				}
				break
			}
		}
		for i, l := range lines {
			m := k25NodeRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			a := k25RowsRe.FindStringSubmatch(l)
			if a == nil {
				continue
			}
			rows, _ := strconv.Atoi(a[1])
			loops, _ := strconv.Atoi(a[2])
			gone := 0
			for _, n := range lines[i+1 : min(i+8, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				if r := k25RemovedRe.FindStringSubmatch(n); r != nil {
					v, _ := strconv.Atoi(r[1])
					gone += v
				}
			}
			path := m[1] + m[2]
			if strings.Contains(strings.Join(lines[i:min(i+3, len(lines))], "\n"), "Index Cond: (sha") {
				path += " by key"
			}
			g := by[label]
			if g == nil {
				g = &agg{paths: map[string]bool{}}
				by[label] = g
				order = append(order, label)
			}
			g.plans++
			g.read += (rows + gone) * loops
			g.loops += loops
			g.paths[path] = true
		}
	}
	if len(order) == 0 {
		return "none read ledger_blob"
	}
	var parts []string
	for _, l := range order {
		g := by[l]
		var ps []string
		for p := range g.paths {
			ps = append(ps, p)
		}
		sort.Strings(ps)
		parts = append(parts, fmt.Sprintf("[%s] %s: %d read / %d loops in %d plans", l, strings.Join(ps, ", "), g.read, g.loops, g.plans))
	}
	return strings.Join(parts, " ; ")
}

// k25Writer writes the seed through the store's own calls: a root's reply
// turn by turn, each delivered as the pump delivers it.
type k25Writer struct {
	t        *testing.T
	s        *postgres.CoordinationStore
	distinct bool
	n        int
}

func (w *k25Writer) body() []byte {
	w.n++
	if !w.distinct {
		return []byte(`{"text":"a reply"}`)
	}
	return []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, w.n, strings.Repeat("x", 40)))
}

func (w *k25Writer) session(id string) string {
	ctx := context.Background()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(w.t, w.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	return root.ID
}

func (w *k25Writer) commit(agent string, sends ...domain.Send) {
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := w.s.ClaimAgent(ctx, agent, "n", time.Hour, at)
	require.NoError(w.t, err)
	require.True(w.t, ok)
	st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(w.t, w.s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// deliver is the pump's delivery of a session's rows.
func (w *k25Writer) deliver(id string) {
	ctx := context.Background()
	backlog, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
	require.NoError(w.t, err)
	for _, e := range backlog {
		require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
	}
}

// chatty is a session whose root replied in each of turns turns, each
// delivered, then burst lines not delivered.
func (w *k25Writer) chatty(id string, turns, burst int) {
	root := w.session(id)
	for range turns {
		w.commit(root, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
		w.deliver(id)
	}
	var sends []domain.Send
	for i := 1; i <= burst; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: w.body()})
	}
	if len(sends) > 0 {
		w.commit(root, sends...)
	}
}

// outage is sessions new sessions, delivered replies of theirs delivered
// and undelivered not, 50 a commit across the sessions.
func (w *k25Writer) outage(sessions, delivered, undelivered int) {
	var ids, roots []string
	for i := range sessions {
		id := fmt.Sprintf("o-%d", i)
		ids = append(ids, id)
		roots = append(roots, w.session(id))
	}
	write := func(rows int, deliver bool) {
		for c := 0; c*50 < rows; c++ {
			var sends []domain.Send
			for range min(50, rows-c*50) {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(roots[c%len(roots)], sends...)
			if deliver {
				w.deliver(ids[c%len(ids)])
			}
		}
	}
	write(delivered, true)
	write(undelivered, false)
}
