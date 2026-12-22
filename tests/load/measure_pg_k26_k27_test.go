//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/usecase"
)

// K-26 and K-27 (docs/tasks.md, docs/read-write.md §4.6): what one actor's
// outbox costs the heal's reads and the pump's read as the actor's rows
// grow, in three states of the planner:
//
//   - none: autovacuum off on every table before the seed, never analyzed;
//   - analyzed: the same database after ANALYZE, a fresh connection;
//   - kept: a held connection whose plans were made when the actor held
//     150 rows (ANALYZEd then), kept while the table grew to 1,000,
//     10,000 and 100,000 with no statistics since (autovacuum off).
//
// The actor is the session's exposed root, replying to the outside 50 rows
// a commit; every row but the last delivered. The reads: a heal one row
// behind, a heal's first call from position 0, a heal 100 behind (each
// StreamBacklog with Delivered and a page of usecase.TailHealPage), and the
// pump's read (Session, Limit 500; one undelivered row). Plans are read off
// the connection that keeps them (auto_explain, newHeldStore), per
// statement that reads the outbox: _stream_prev's (the search's chunk or
// the seek), the page's.
//
//	go test -tags 'integration measure' -run '^TestMeasurePostgresK26K27$' -count=1 -v -timeout 60m ./tests/load/
//
// MEASURE_K_SIZES (default 1000,10000,100000). It asserts nothing about
// the values.

var (
	k2627NodeRe = regexp.MustCompile(`^\s*(?:->\s+)?(.*?)\s+\(cost=[^)]*\)\s+\(actual time=[0-9.]+\.\.([0-9.]+) rows=([0-9]+) loops=([0-9]+)\)`)
	k2627BufRe  = regexp.MustCompile(`Buffers: shared hit=([0-9]+)(?: read=([0-9]+))?`)
)

// k2627Statement labels a plan by the statement it is of, "" for one that
// does not read the outbox.
func k2627Statement(plan string) string {
	if !strings.Contains(plan, " on outbox_event") {
		return ""
	}
	switch {
	case strings.Contains(plan, "WITH page AS MATERIALIZED"):
		return "page"
	case strings.Contains(plan, "ORDER BY o.pos DESC LIMIT 64"):
		return "prev search chunk"
	case strings.Contains(plan, "prev_pos FROM (SELECT o.agent_id"):
		return "prev seek"
	case strings.Contains(plan, "r.pos BETWEEN x.lo AND x.hi"):
		return "range (others)"
	}
	return "other"
}

// k2627Facts reads a plan's outbox nodes (the node's type, the rows it
// read as rows x loops and the rows a filter removed), the statement's
// time and its buffers.
func k2627Facts(plan string) (node string, read, removed int, ms float64, buffers int) {
	lines := strings.Split(plan, "\n")
	if m := durationRe.FindStringSubmatch(plan); m != nil {
		fmt.Sscanf(m[1], "%f", &ms)
	}
	if m := k2627BufRe.FindStringSubmatch(plan); m != nil {
		var h, r int
		fmt.Sscanf(m[1], "%d", &h)
		fmt.Sscanf(m[2], "%d", &r)
		buffers = h + r
	}
	var nodes []string
	for i, l := range lines {
		m := k2627NodeRe.FindStringSubmatch(l)
		if m == nil || !strings.Contains(m[1], " on outbox_event") {
			continue
		}
		kind, _, _ := strings.Cut(m[1], " on ")
		var r, k int
		fmt.Sscanf(m[3], "%d", &r)
		fmt.Sscanf(m[4], "%d", &k)
		read += r * k
		nodes = append(nodes, kind)
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if mm := pgRemovedRe.FindStringSubmatch(n); mm != nil {
				var x int
				fmt.Sscanf(mm[1], "%d", &x)
				removed += x
			}
		}
	}
	return strings.Join(nodes, "+"), read, removed, ms, buffers
}

type k2627DB struct {
	d    *pumpDB
	rows int
}

func newK2627DB(t *testing.T, url string, typed bool) *k2627DB {
	t.Helper()
	pool := integtest.NewPool(t, url)
	autovacuumOffEverywhere(t, pool)
	s, err := postgres.NewCoordinationStore(context.Background(), pool)
	require.NoError(t, err)
	d := &pumpDB{pool: pool, s: s, at: coordtest.T0()}
	if n := measureEnv(t, "MEASURE_K_AGENTS", 0); n > 0 {
		// a database of many actors beside the measured session (the
		// survey's grown one holds about 2,000 agent rows), in sessions of
		// two, written before it: what a plan that reads every agent row pays
		coordtest.SeedConversations(t, s, "others", (n+1)/2, 1)
	}
	newPumpSession(t, d, 0)
	if typed {
		// a stream binding that names types, so _stream_prev runs its
		// search (_stream_prev_search), as typedBind does
		at := d.at
		inst := domain.Agent{ID: "k-inst", SessionID: pumpSID, DefinitionURN: "seed:inst:1", Name: domain.InstanceName("inst", "k"), InstanceKey: "k",
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, Status: domain.AgentInitializing, State: []byte(`{}`),
			MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		ri := domain.RootInstance{Agent: inst, Definition: "inst",
			Boot: domain.Message{ID: "k-inst-boot", SessionID: pumpSID, ToAgent: inst.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			Bindings: []domain.Binding{{ID: "a-typed", Session: pumpSID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: pumpRoot}, Types: []string{"reply"},
				Target: domain.BindingTarget{Stream: pumpRoot}, Made: domain.MadeByDefinition}}}
		_, _, err := s.EnsureRootInstance(context.Background(), ri, at)
		require.NoError(t, err)
	}
	return &k2627DB{d: d}
}

// growTo writes the root's replies, 50 a commit, to n rows, and leaves
// every row but the last delivered.
func (k *k2627DB) growTo(t *testing.T, n int) {
	t.Helper()
	for k.rows < n {
		var sends []domain.Send
		for i := range 50 {
			sends = append(sends, pumpReply(k.rows+i))
		}
		k.d.commit(t, pumpRoot, sends...)
		k.rows += 50
	}
	_, err := k.d.pool.Exec(context.Background(), `UPDATE outbox_event SET pumped_at = $2 WHERE agent_id = $1 AND pumped_at IS NULL
		AND pos < (SELECT max(pos) FROM outbox_event WHERE agent_id = $1)`, pumpRoot, k.d.at)
	require.NoError(t, err)
}

// positions are the root's rows' positions in order.
func (k *k2627DB) positions(t *testing.T) []int64 {
	t.Helper()
	rows, err := k.d.pool.Query(context.Background(), `SELECT pos FROM outbox_event WHERE agent_id = $1 AND for_whom <> '@none' ORDER BY pos`, pumpRoot)
	require.NoError(t, err)
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var p int64
		require.NoError(t, rows.Scan(&p))
		out = append(out, p)
	}
	require.NoError(t, rows.Err())
	return out
}

type k2627Read struct {
	name string
	q    func(pos []int64) domain.StreamQuery
}

var k2627Reads = []k2627Read{
	{"heal one row behind", func(p []int64) domain.StreamQuery {
		return domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: p[len(p)-2], Delivered: true, Limit: usecase.TailHealPage}
	}},
	{"heal first call from 0", func(p []int64) domain.StreamQuery {
		return domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: 0, Delivered: true, Limit: usecase.TailHealPage}
	}},
	{"heal 100 behind", func(p []int64) domain.StreamQuery {
		return domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: p[len(p)-101], Delivered: true, Limit: usecase.TailHealPage}
	}},
	{"pump read", func(p []int64) domain.StreamQuery {
		return domain.StreamQuery{Session: pumpSID, Limit: 500}
	}},
}

// warm runs every read n times on h (the plans a connection keeps).
func (k *k2627DB) warm(t *testing.T, h *heldStore, n int) {
	t.Helper()
	pos := k.positions(t)
	for _, r := range k2627Reads {
		for range n {
			_, err := h.s.StreamBacklog(context.Background(), r.q(pos))
			require.NoError(t, err)
		}
	}
}

// measure reads every read on h: the statements' plans, and the whole
// call's time (mean of 10 after 3).
func (k *k2627DB) measure(t *testing.T, h *heldStore, size int, state string, out *strings.Builder) {
	t.Helper()
	ctx := context.Background()
	pos := k.positions(t)
	for _, r := range k2627Reads {
		q := r.q(pos)
		var got []domain.StreamEntry
		plans := h.explain(t, func() {
			var err error
			got, err = h.s.StreamBacklog(ctx, q)
			require.NoError(t, err)
		})
		mean := timedReads(t, 3, 10, 3, func() error { _, err := h.s.StreamBacklog(ctx, q); return err })
		fmt.Fprintf(out, "| %d | %s | %s | %d returned | whole call %s | | | | |\n", size, state, r.name, len(got), mean.Round(10*time.Microsecond))
		for _, p := range plans {
			st := k2627Statement(p)
			if st == "" {
				continue
			}
			node, read, removed, ms, bufs := k2627Facts(p)
			t.Logf("MEASURE k26k27 size=%d state=%s read=%q statement=%q\n%s", size, state, r.name, st, p)
			fmt.Fprintf(out, "| %d | %s | %s | | | %s | %s | %d read, %d removed | %.2f ms, %d buffers |\n", size, state, r.name, st, node, read, removed, ms, bufs)
		}
	}
}

func TestMeasurePostgresK26K27(t *testing.T) {
	sizes := measureInts(t, "MEASURE_K_SIZES", []int{1000, 10000, 100000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var out strings.Builder
	out.WriteString("| Actor's rows | State | Read | Returned | Whole call | Statement | Plan node | Outbox rows | Statement time, buffers |\n|---|---|---|---|---|---|---|---|---|\n")
	ctx := context.Background()
	for _, typed := range []bool{false, true} {
		shape, name := "", "plain"
		if typed {
			shape, name = " (typed binding)", "typed"
		}
		for _, size := range sizes {
			t.Run(fmt.Sprintf("%s/none-analyzed/rows=%d", name, size), func(t *testing.T) {
				k := newK2627DB(t, url, typed)
				k.growTo(t, size)
				var reltuples float64
				require.NoError(t, k.d.pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'outbox_event'`).Scan(&reltuples))
				require.Equal(t, float64(-1), reltuples, "no statistics")
				h := newHeldStore(t, k.d.pool)
				k.warm(t, h, 10)
				k.measure(t, h, size, "no statistics"+shape, &out)
				_, err := k.d.pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				h2 := newHeldStore(t, k.d.pool)
				k.warm(t, h2, 10)
				k.measure(t, h2, size, "after ANALYZE"+shape, &out)
			})
		}
		t.Run(name+"/kept", func(t *testing.T) {
			k := newK2627DB(t, url, typed)
			k.growTo(t, 150)
			_, err := k.d.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			h := newHeldStore(t, k.d.pool)
			k.warm(t, h, 10)
			for _, size := range sizes {
				k.growTo(t, size)
				k.measure(t, h, size, "kept young plan"+shape, &out)
			}
		})
	}
	t.Logf("MEASURE pg K-26 and K-27:\n%s", out.String())
}
