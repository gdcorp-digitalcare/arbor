//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The reads docs/read-write.md §4.6 measured for the collation of the id
// columns (2026-11-13): the two that join a session's actors to their
// outbox rows (outside_since, the outbox follow's read; _deliver, in the
// commit of a session with an actor-target binding), and
// claim_due_agents, the poll tick's claim, by the number of agents.
// Reproduce them with:
//
//	go test -tags measure -run '^TestMeasurePostgresActorOutboxReads$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasurePostgresClaimDueAgents$' -count=1 -v -timeout 60m ./tests/load/
//
// They assert nothing about the values.

const (
	watchSID      = "w-s0"
	watchRoot     = watchSID + "-root"
	watchListener = watchSID + "-listener"
)

// watched adds to d a session whose exposed root's replies an
// actor-target binding delivers to a listener, so its commits run
// _deliver's read of the outbox.
func (d *pumpDB) watched(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	at := d.at
	agent := func(id string, modules map[string]json.RawMessage) domain.Agent {
		return domain.Agent{ID: id, SessionID: watchSID, DefinitionURN: "seed:" + id + ":1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: modules, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	}
	root, listener := agent(watchRoot, map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}), agent(watchListener, nil)
	boot := func(a domain.Agent) domain.Message {
		return domain.Message{ID: a.ID + "-boot", SessionID: watchSID, ToAgent: a.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
	}
	b := domain.Binding{ID: watchSID + "-sub", Session: watchSID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: watchRoot}, Types: []string{"reply"},
		Target: domain.BindingTarget{Actor: watchListener}, Made: domain.MadeByDefinition}
	require.NoError(t, d.s.CreateSession(ctx, domain.Session{ID: watchSID, EntryAgent: watchRoot, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root, listener}, []domain.Message{boot(root), boot(listener)}, []domain.Binding{b}))
	d.commit(t, watchRoot, pumpReply(d.n))
}

// TestMeasurePostgresActorOutboxReads is, on the 1,000-position session
// beside 1,000, 9,000 and 90,000 delivered rows of other sessions (with
// no statistics, then after ANALYZE): OutsideSince through the store from
// the start and from the session's last position but one, and the
// CommitStep of one reply by a root whose replies an actor-target binding
// carries (the commit runs _deliver), each the median of MEASURE_RUNS
// means of MEASURE_READS calls after MEASURE_WARMUP; with the kept plan's
// read of the outbox.
func TestMeasurePostgresActorOutboxReads(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Other sessions' rows | Statistics | Read | Returned | Mean (median of runs) | The kept plan's read of the outbox | Rows read / removed by filter | Buffers |\n|---|---|---|---|---|---|---|---|\n")
	for _, others := range measureInts(t, "MEASURE_PUMP_OTHERS", []int{1000, 9000, 90000}) {
		t.Run(fmt.Sprintf("others=%d", others), func(t *testing.T) {
			ctx := context.Background()
			d := newPumpDB(t, url, 1000, true)
			_, err := d.pool.Exec(ctx, `ALTER TABLE message SET (autovacuum_enabled = false)`)
			require.NoError(t, err)
			_, err = d.pool.Exec(ctx, `ALTER TABLE ledger_event SET (autovacuum_enabled = false)`)
			require.NoError(t, err)
			d.watched(t)
			d.others(t, others, false)
			var head int64
			require.NoError(t, d.pool.QueryRow(ctx, `SELECT max(o.pos) FROM outbox_event o WHERE o.agent_id = $1`, pumpRoot).Scan(&head))
			for _, way := range []string{"none", "analyzed"} {
				if way == "analyzed" {
					_, err := d.pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				} else {
					var reltuples float64
					require.NoError(t, d.pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'outbox_event'`).Scan(&reltuples))
					require.Equal(t, float64(-1), reltuples, "no statistics")
				}
				for _, cur := range []struct {
					name  string
					after int64
				}{{"OutsideSince from the start", 0}, {"OutsideSince one row behind", head - 1}} {
					got, err := d.s.OutsideSince(ctx, pumpSID, cur.after, 0)
					require.NoError(t, err)
					mean := timedReads(t, warmup, reads, runs, func() error { _, err := d.s.OutsideSince(ctx, pumpSID, cur.after, 0); return err })
					plan := keptPlan(t, d.pool, warmup, fmt.Sprintf(`SELECT * FROM outside_since('%s', %d, 0)`, pumpSID, cur.after), "'emitted'")["'emitted'"]
					scan, removed, buffers := pgPlanFacts(plan)
					t.Logf("MEASURE pg outside_since others=%d stats=%s %s rows=%d mean=%s\n%s", others, way, cur.name, len(got), mean, plan)
					fmt.Fprintf(&b, "| %d | %s | %s | %d | %s | %s | %s / %s | %s |\n", others, way, cur.name, len(got), mean, accessPath(plan), strings.TrimPrefix(scan, "outbox node "), removed, buffers)
				}
				// the commit of a reply the binding carries: _deliver reads
				// the session's entries past the commit's start
				commit := func() error {
					d.commit(t, watchRoot, pumpReply(d.n))
					return nil
				}
				mean := timedReads(t, warmup, reads, runs, commit)
				var after int64
				require.NoError(t, d.pool.QueryRow(ctx, `SELECT max(pos) FROM outbox_event`).Scan(&after))
				plan := keptPlan(t, d.pool, warmup, fmt.Sprintf(`SELECT _deliver('%s', %d, 'n', NULL)`, watchSID, after), "WITH e AS")["WITH e AS"]
				scan, removed, buffers := pgPlanFacts(plan)
				t.Logf("MEASURE pg deliver others=%d stats=%s mean=%s\n%s", others, way, mean, plan)
				fmt.Fprintf(&b, "| %d | %s | %s | %d | %s | %s | %s / %s | %s |\n", others, way, "a claim and CommitStep of a reply an actor-target binding carries (_deliver)", 1, mean, accessPath(plan), strings.TrimPrefix(scan, "outbox node "), removed, buffers)
			}
		})
	}
	t.Logf("MEASURE pg actor outbox reads (median of %d runs of %d calls after %d):\n%s", runs, reads, warmup, b.String())
}

// TestMeasurePostgresClaimDueAgents is the poll tick's claim
// (runtime/dispatcher.go poll: ClaimDue through the store, the node's
// free slots as its limit, 256 at most) on a database of 1,000, 10,000 and
// 100,000 live agents (100 a session, each running, idle, its lease
// released, nothing due: the tick's common case, which claims none),
// with no statistics and after ANALYZE: the median of MEASURE_RUNS means
// of MEASURE_READS calls after MEASURE_WARMUP, and the kept plan's read of
// the agents.
func TestMeasurePostgresClaimDueAgents(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 5)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Agents | Statistics | ClaimDue (median of runs) | The kept plan's read of the agents | Rows read / removed by filter |\n|---|---|---|---|---|\n")
	for _, agents := range measureInts(t, "MEASURE_AGENTS", []int{1000, 10000, 100000}) {
		t.Run(fmt.Sprintf("agents=%d", agents), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			for _, tbl := range []string{"agent", "message", "turn_step", "session"} {
				_, err := pool.Exec(ctx, `ALTER TABLE `+tbl+` SET (autovacuum_enabled = false)`)
				require.NoError(t, err)
			}
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
			_, err = pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at)
				SELECT 'cd-' || s, 'seed', 'running', $1 FROM generate_series(0, $2 - 1) s`, now, (agents+99)/100)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at)
				SELECT 'cd-' || (g / 100) || '-a' || g, 'cd-' || (g / 100), '/cd-' || (g / 100) || '-a' || g, 'seed:a:1', 'running', $1::timestamptz + interval '1 day', $1
				  FROM generate_series(0, $2 - 1) g`, now, agents)
			require.NoError(t, err)
			for _, way := range []string{"none", "analyzed"} {
				if way == "analyzed" {
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				got, err := s.ClaimDue(ctx, "n", 30*time.Second, 256, now)
				require.NoError(t, err)
				require.Empty(t, got, "nothing due")
				mean := timedReads(t, warmup, reads, runs, func() error { _, err := s.ClaimDue(ctx, "n", 30*time.Second, 256, now); return err })
				call := fmt.Sprintf(`SELECT * FROM claim_due_agents('n', interval '30 seconds', 256, '%s'::timestamptz)`, now.Format(time.RFC3339))
				plan := keptPlan(t, pool, warmup, call, "WITH due AS")["WITH due AS"]
				node, read, removed := "?", "?", "0"
				lines := strings.Split(plan, "\n")
				for i, l := range lines {
					if !strings.Contains(l, " on agent ") {
						continue
					}
					node = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
					node, _, _ = strings.Cut(node, "  (cost")
					if m := pgRowsRe.FindStringSubmatch(l); m != nil {
						read = m[1] + " × " + m[2]
					}
					for _, n := range lines[i+1 : min(i+8, len(lines))] {
						if strings.Contains(n, "->") {
							break
						}
						if m := pgRemovedRe.FindStringSubmatch(n); m != nil {
							removed = m[1]
						}
					}
					break
				}
				t.Logf("MEASURE pg claim_due_agents agents=%d stats=%s mean=%s\n%s", agents, way, mean, plan)
				fmt.Fprintf(&b, "| %d | %s | %s | %s | %s / %s |\n", agents, way, mean, node, read, removed)
			}
		})
	}
	t.Logf("MEASURE pg claim_due_agents (median of %d runs of %d calls after %d):\n%s", runs, reads, warmup, b.String())
}

// accessPath is pgAccessPath without the planner's estimates.
func accessPath(plan string) string {
	node, _, _ := strings.Cut(pgAccessPath(plan), "  (cost")
	return node
}
