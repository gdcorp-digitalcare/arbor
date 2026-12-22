//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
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
)

// The cost of an actor's own close (docs/tasks.md K-5), before and after
// the cure, on each store: the commit that moves an actor to closing with
// 0, 1, 10 and 100 live descendants, in a session of 1, 100 and 1,000
// actors (the target, its descendants, and the rest roots of their own,
// live and untouched; a cell whose descendants do not fit grows the session
// to hold them), beside an ordinary commit of the same actor in the same
// session, which must not move. Every cell is the median of
// MEASURE_COMMITS (default 50) commits, each in a session of its own, three
// runs (MEASURE_RUNS) of it, read with the wall clock around the store's
// CommitStep; and, for the cells with descendants, the wake side: the time
// from the closing commit's return until the last of the descendants (and
// the target) is closed, by a node's loop on the store's own calls (ClaimDue
// then a committing closed turn for each claim: the store's side of a node,
// no behavior, no model). On Postgres the rows of the agent table the two
// commits read (seq_tup_read + idx_tup_fetch of pg_stat_user_tables over the
// call, the pool of one connection so the counters are the call's), the
// closing commit's beside the ordinary one's. It asserts nothing; it prints
// the machine's load average before and after, and the tables:
//
//	go test -tags measure -run '^TestMeasureOwnClose$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureOwnClose(t *testing.T) {
	commits := measureEnv(t, "MEASURE_COMMITS", 50)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	ctx := context.Background()
	t.Logf("load average before: %s", loadAverage())
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	type opened struct {
		s    domain.CoordinationStore
		pool *pgxpool.Pool
	}
	stores := []struct {
		name string
		open func(t *testing.T) opened
	}{
		{"memory", func(t *testing.T) opened { return opened{s: memory.NewCoordinationStore()} }},
		{"SQLite", func(t *testing.T) opened {
			st := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = st.Close() })
			return opened{s: st}
		}},
		{"Postgres", func(t *testing.T) opened {
			pool := integtest.NewPool(t, url)
			cfg := pool.Config()
			cfg.MaxConns = 1
			one, err := pgxpool.NewWithConfig(ctx, cfg)
			require.NoError(t, err)
			t.Cleanup(one.Close)
			st, err := postgres.NewCoordinationStore(ctx, one)
			require.NoError(t, err)
			return opened{s: st, pool: one}
		}},
	}
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	seqsOf := func(ms []domain.Message) []int64 {
		out := make([]int64, 0, len(ms))
		for _, m := range ms {
			out = append(out, m.Seq)
		}
		return out
	}
	median := func(d []time.Duration) time.Duration {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	us := func(d time.Duration) string { return fmt.Sprintf("%.0f", float64(d.Nanoseconds())/1000) }
	const node = "node-measure"
	for _, st := range stores {
		var b strings.Builder
		b.WriteString("| Session | Descendants | Ordinary commit, us (3 runs) | Closing commit, us (3 runs) | Wake: closing commit to last closed, us (3 runs) | Postgres: agent rows read, ordinary / closing |\n|---|---|---|---|---|---|\n")
		for _, size := range []int{1, 100, 1000} {
			for _, desc := range []int{0, 1, 10, 100} {
				if size == 1 && desc > 0 {
					continue
				}
				total := max(size, desc+1)
				t.Run(fmt.Sprintf("%s/session=%d/desc=%d", st.name, total, desc), func(t *testing.T) {
					o := st.open(t)
					s := o.s
					var ordinary, closing, wake [][]time.Duration
					rowsOrd, rowsClose := -1, -1
					lost := 0
					n := 0
					var cancels []context.CancelFunc
					defer func() {
						for _, c := range cancels {
							c()
						}
					}()
					watch := func() <-chan domain.WorkNotice {
						wctx, cancel := context.WithCancel(ctx)
						cancels = append(cancels, cancel)
						ch, err := s.WatchWork(wctx)
						require.NoError(t, err)
						return ch
					}
					work := watch()
					for r := 0; r < runs; r++ {
						var ord, clo, wak []time.Duration
						for i := 0; i < commits; i++ {
							n++
							if st.name == "memory" {
								// the memory store scans what it holds: a store of its own
								// for each commit, so that its size is the session's
								s = st.open(t).s
								work = watch()
							}
							ses := fmt.Sprintf("k5-%d", n)
							now := t0.Add(time.Duration(n) * time.Second)
							mk := func(id string) domain.Agent {
								return domain.Agent{ID: id, SessionID: ses, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: raw(`{}`),
									MaxLifetimeAt: now.Add(24 * time.Hour), CreatedAt: now}
							}
							target := mk(ses + "-t")
							roots := []domain.Agent{target}
							for f := 0; f < total-1-desc; f++ {
								roots = append(roots, mk(fmt.Sprintf("%s-f%d", ses, f)))
							}
							require.NoError(t, s.CreateSession(ctx, domain.Session{ID: ses, EntryAgent: target.ID, Status: domain.SessionRunning, CreatedAt: now,
								Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots,
								[]domain.Message{{ID: ses + "-boot", SessionID: ses, ToAgent: target.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}}, nil))
							turn := func(out func(c domain.Claim) domain.Step) func() time.Duration {
								c, ok, err := s.ClaimAgent(ctx, target.ID, node, time.Hour, now)
								require.NoError(t, err)
								require.True(t, ok)
								return func() time.Duration {
									o := out(c)
									o.Recorded = raw(`[]`)
									o.Consumed = seqsOf(c.Due)
									start := time.Now()
									require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: target.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: o}, now))
									d := time.Since(start)
									require.NoError(t, s.ReleaseLease(ctx, target.ID, c.Agent.Epoch))
									return d
								}
							}
							var sends []domain.Send
							for k := 0; k < desc; k++ {
								cid := fmt.Sprintf("%s-d%d", ses, k)
								sends = append(sends, domain.SpawnSend(domain.Agent{ID: cid, SessionID: ses, ParentID: target.ID, DefinitionURN: "seed:child:1",
									Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(24 * time.Hour), CreatedAt: now},
									domain.Message{ID: "boot-" + cid, SessionID: ses, ToAgent: cid, FromAgent: target.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}))
							}
							// the boot turn spawns the descendants and runs; then an
							// ordinary commit; then the closing one
							turn(func(domain.Claim) domain.Step {
								return domain.Step{Status: domain.AgentRunning, Done: true, Send: sends}
							})()
							var rowsBefore int
							read := func() int { return agentRowsRead(t, ctx, o.pool) }
							if o.pool != nil && i == 0 && r == 0 {
								_, _ = o.pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
								rowsBefore = read()
							}
							d1 := turn(func(domain.Claim) domain.Step { return domain.Step{Status: domain.AgentRunning, Done: true} })()
							if o.pool != nil && i == 0 && r == 0 {
								_, _ = o.pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
								rowsOrd = read() - rowsBefore
								rowsBefore = read()
							}
							ord = append(ord, d1)
							d2 := turn(func(domain.Claim) domain.Step { return domain.Step{Status: domain.AgentClosing, Done: true} })()
							clo = append(clo, d2)
							if o.pool != nil && i == 0 && r == 0 {
								_, _ = o.pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
								rowsClose = read() - rowsBefore
							}
							// the wake side: a node's loop, claim what is due and close it
							// (before the cure the descendants are not ended by the commit:
							// there is nothing due to drain, and the cell reads "-")
							if desc > 0 {
								first, err := s.GetAgent(ctx, fmt.Sprintf("%s-d0", ses))
								require.NoError(t, err)
								if first.Status != domain.AgentClosing {
									continue
								}
								// the node's wake: each work notice the commit raised is a claim
								// of that actor and its closing turn (a notice lost for a
								// guard's 30s is claimed by id: counted)
								ids := map[string]bool{target.ID: true}
								for k := 0; k < desc; k++ {
									ids[fmt.Sprintf("%s-d%d", ses, k)] = true
								}
								start := time.Now()
								closeIt := func(id string) {
									c, ok, err := s.ClaimAgent(ctx, id, node, time.Hour, now)
									require.NoError(t, err)
									if !ok {
										return
									}
									require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: node,
										Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentClosed, Done: true}}, now))
									delete(ids, id)
								}
								for len(ids) > 0 {
									select {
									case n := <-work:
										if ids[n.AgentID] {
											closeIt(n.AgentID)
										}
									case <-time.After(30 * time.Second): // a hang guard
										for id := range ids {
											lost++
											closeIt(id)
										}
									}
								}
								wak = append(wak, time.Since(start))
							}
						}
						ordinary, closing = append(ordinary, ord), append(closing, clo)
						wake = append(wake, wak)
					}
					col := func(rs [][]time.Duration) string {
						var cells []string
						for _, r := range rs {
							if len(r) == 0 {
								return "-"
							}
							cells = append(cells, us(median(r)))
						}
						return strings.Join(cells, " / ")
					}
					rows := "-"
					if o.pool != nil {
						rows = fmt.Sprintf("%d / %d", rowsOrd, rowsClose)
					}
					fmt.Fprintf(&b, "| %d | %d | %s | %s | %s | %s |\n", total, desc, col(ordinary), col(closing), col(wake), rows)
					if lost > 0 {
						t.Logf("%d notices lost for the guard's 30s and claimed by id", lost)
					}
					t.Logf("%s session=%d desc=%d: ordinary %s, closing %s, wake %s, rows %s", st.name, total, desc, col(ordinary), col(closing), col(wake), rows)
				})
			}
		}
		t.Logf("%s (medians of %d commits, %d runs):\n%s", st.name, commits, runs, b.String())
	}
	t.Logf("load average after: %s", loadAverage())
}

// agentRowsRead is the rows of the agent table the database has read so far
// (sequential and by index), from the statistics of the one connection.
func agentRowsRead(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = 'agent'`).Scan(&n))
	return int(n)
}
