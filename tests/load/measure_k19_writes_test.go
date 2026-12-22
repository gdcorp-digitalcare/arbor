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

// K-19 (docs/tasks.md), the write paths of message_terminate_idx (message
// (to_agent, seq) where kind = 'terminate'): what the index costs the
// writes that touch a terminate row, on a database the store wrote ("rich
// chats", as TestMeasureProbesBCommit), with the index dropped and with it
// in place, alternated round by round so that the machine's drift falls on
// both. Each path is one call on a held connection (so its plans are the
// kept ones), in a session made for it, median of MEASURE_CALLS (default
// 50) after 12 not timed:
//
//   - InsertMessage of a terminate (the index gains a row) and, as the
//     control, of a user message (the index is not touched);
//
//   - TerminateSubtree of a root with two children (a terminate to each of
//     three actors);
//
//   - the CommitStep of a child that consumes its terminate and closes
//     (the row is updated: processed_at, processed_epoch, processed_pos),
//     the session staying open;
//
//   - the CommitStep that closes the session by its entry root's terminate
//     (the statement the index serves).
//
//     go test -tags measure -run '^TestMeasureK19IndexWrites$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureK19IndexWrites(t *testing.T) {
	targets := measureInts(t, "MEASURE_ROWS", []int{1000, 10000})
	calls := measureEnv(t, "MEASURE_CALLS", 50)
	rounds := measureEnv(t, "MEASURE_ROUNDS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	pool := integtest.NewPool(t, url)
	autovacuumOffEverywhere(t, pool)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	k := &k19{t: t, stmt: "close", calls: calls, store: "postgres", s: s, pool: pool}
	var table strings.Builder
	table.WriteString("| Message rows | Path | Index | Rounds (median ms each) | Median of rounds (ms) |\n|---|---|---|---|---|\n")
	n := 0
	mk := func(st domain.CoordinationStore, id string) (root string) {
		root = id + "-root"
		ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0}
		require.NoError(t, st.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: probeT0,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}}, nil))
		return root
	}
	spawn := func(st domain.CoordinationStore, id, root string, kids int) []string {
		var sends []domain.Send
		var ids []string
		for c := range kids {
			kid := fmt.Sprintf("%s-k%d", id, c)
			ids = append(ids, kid)
			sends = append(sends, domain.SpawnSend(domain.Agent{ID: kid, SessionID: id, ParentID: root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
				State: []byte(`{}`), MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0},
				domain.Message{SessionID: id, ToAgent: kid, FromAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: probeT0, CreatedAt: probeT0}))
		}
		k.commit(ctx, st, root, domain.Step{Send: sends})
		return ids
	}
	term := func(id, to string, kind domain.MessageKind) domain.Message {
		return domain.Message{ID: id + "-x-" + to, SessionID: id, ToAgent: to, Kind: kind, Payload: []byte(`{"reason":"terminated"}`), DeliverAt: probeT0, CreatedAt: probeT0}
	}
	type path struct {
		name string
		prep func(st domain.CoordinationStore, n int) func() error
	}
	paths := []path{
		{"InsertMessage, a terminate", func(st domain.CoordinationStore, n int) func() error {
			id := fmt.Sprintf("w-%07d", n)
			root := mk(st, id)
			return func() error {
				_, _, err := st.InsertMessage(ctx, term(id, root, domain.KindTerminate), probeT0)
				return err
			}
		}},
		{"InsertMessage, a user message (the control)", func(st domain.CoordinationStore, n int) func() error {
			id := fmt.Sprintf("w-%07d", n)
			root := mk(st, id)
			return func() error {
				_, _, err := st.InsertMessage(ctx, term(id, root, domain.KindUserMsg), probeT0)
				return err
			}
		}},
		{"TerminateSubtree, a root and two children", func(st domain.CoordinationStore, n int) func() error {
			id := fmt.Sprintf("w-%07d", n)
			root := mk(st, id)
			k.commit(ctx, st, root, domain.Step{})
			spawn(st, id, root, 2)
			return func() error { _, err := st.TerminateSubtree(ctx, root, probeT0); return err }
		}},
		{"CommitStep, a child consumes its terminate and closes", func(st domain.CoordinationStore, n int) func() error {
			id := fmt.Sprintf("w-%07d", n)
			root := mk(st, id)
			k.commit(ctx, st, root, domain.Step{})
			kid := spawn(st, id, root, 1)[0]
			k.commit(ctx, st, kid, domain.Step{})
			k.commit(ctx, st, kid, domain.Step{Status: domain.AgentClosing}) // the kernel writes its terminate
			c, ok, err := st.ClaimAgent(ctx, kid, "n", time.Hour, probeT0)
			require.NoError(t, err)
			require.True(t, ok)
			return func() error {
				step := domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":1}`), Done: true, Status: domain.AgentClosed}
				for _, m := range c.Due {
					step.Consumed = append(step.Consumed, m.Seq)
				}
				return st.CommitStep(ctx, domain.StepCommit{AgentID: kid, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: step}, probeT0)
			}
		}},
		{"CommitStep, the entry root closes the session", func(st domain.CoordinationStore, n int) func() error { return k.prep(ctx, st, n) }},
	}
	toggle := func(on bool) {
		q := `DROP INDEX IF EXISTS message_terminate_idx`
		if on {
			q = `CREATE INDEX IF NOT EXISTS message_terminate_idx ON message (to_agent, seq) WHERE kind = 'terminate'`
		}
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	for _, target := range targets {
		for k.count(ctx, "message") < target {
			for range 25 {
				k.rich(ctx, s)
			}
		}
		rows := k.count(ctx, "message")
		t.Logf("MEASURE K-19 writes: %d message rows, %s (load average %s)", rows, (&probeB{t: t, pool: pool}).rowCounts(ctx), loadAvg())
		got := map[string][]time.Duration{}
		for r := range rounds {
			for _, on := range []bool{false, true} {
				toggle(on)
				held := newHeldStore(t, pool)
				for _, p := range paths {
					var todo []func() error
					for range 12 + calls {
						n++
						todo = append(todo, p.prep(held.s, n))
					}
					var ds []time.Duration
					for j, f := range todo {
						began := time.Now()
						require.NoError(t, f())
						if j >= 12 {
							ds = append(ds, time.Since(began))
						}
					}
					key := fmt.Sprintf("%s|%v", p.name, on)
					got[key] = append(got[key], median(ds))
					t.Logf("MEASURE K-19 writes: %d rows round %d index=%v %s: %s (load average %s)", rows, r+1, on, p.name, msOf(median(ds)), loadAvg())
				}
			}
		}
		for _, p := range paths {
			for _, on := range []bool{false, true} {
				ds := got[fmt.Sprintf("%s|%v", p.name, on)]
				var each []string
				for _, d := range ds {
					each = append(each, fmt.Sprintf("%.3f", float64(d.Microseconds())/1000))
				}
				idx := "without"
				if on {
					idx = "with"
				}
				fmt.Fprintf(&table, "| %d | %s | %s | %s | %s |\n", rows, p.name, idx, strings.Join(each, ", "), msOf(median(ds)))
			}
		}
		toggle(true)
		var terms, idxBytes, pkBytes, dead int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM message WHERE kind = 'terminate'`).Scan(&terms))
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_relation_size('message_terminate_idx'), pg_relation_size('message_pkey')`).Scan(&idxBytes, &pkBytes))
		require.NoError(t, pool.QueryRow(ctx, `SELECT n_dead_tup FROM pg_stat_user_tables WHERE relname = 'message'`).Scan(&dead))
		t.Logf("MEASURE K-19 writes: %d message rows: %d terminate rows, message_terminate_idx %d bytes, message_pkey %d bytes, message n_dead_tup %d", rows, terms, idxBytes, pkBytes, dead)
	}
	t.Logf("MEASURE K-19 writes (load average %s, median of %d calls after 12, %d rounds):\n%s", loadAvg(), calls, rounds, table.String())
}
