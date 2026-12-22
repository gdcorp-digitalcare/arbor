//go:build integration && measure

package postgres_test

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// What SET enable_seqscan = off on the procedures reaches and what it does
// not (docs/read-write.md §4.6, *A plan made young and kept*), and which
// index the pump's page reads; measurements, under the measure tag as well
// as the integration one, asserting nothing about the values:
//
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureTheSettingsReach$' -count=1 -v ./store/postgres/
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureThePumpsPageIndex$' -count=1 -v -timeout 60m ./store/postgres/

// fkCheckPlan is the plan of the foreign-key check of ledger_event's
// session_id among plans, "" for none.
func fkCheckPlan(plans []explained) string {
	for _, e := range plans {
		if strings.Contains(e.plan, `FROM ONLY "public"."session" x WHERE "id" OPERATOR(pg_catalog.=) $1 FOR KEY SHARE`) {
			return e.plan
		}
	}
	return ""
}

var scanLineRe = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan)( using \S+)? on session x[^\n]*`)

// TestMeasureTheSettingsReach shows, on the young database after its
// ANALYZE and grown as the survey grows it (the statistics left young):
//
//   - the plan a connection keeps of a foreign key's check (ledger_event's
//     session_id, its trigger's saved plan) when its first firings are under
//     the setting (append_events, a procedure with it) and when they are not
//     (the same insert sent from Go, then append_events);
//   - that a function without the setting runs under its caller's (a SQL
//     function of the test's own reading current_setting, called from a
//     plpgsql function with the setting and from Go).
func TestMeasureTheSettingsReach(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	sd := newSeeder(t, pool)
	y0 := sd.young(t)
	_, err := pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	analyzedByTheTest(t, pool)
	_, err = pool.Exec(ctx, `CREATE FUNCTION reach_plain() RETURNS text LANGUAGE sql AS $$ SELECT current_setting('enable_seqscan') $$;
		CREATE FUNCTION reach_set() RETURNS text LANGUAGE plpgsql SET enable_seqscan = off AS $$ BEGIN RETURN reach_plain(); END; $$`)
	require.NoError(t, err)
	under, first := newHeld(t, pool), newHeld(t, pool)
	appendEvents := func(h *held, session string) error {
		return execTx(`SELECT append_events($1, $2::jsonb, $3)`, session, `[{"agent_id":"","kind":"note","payload":{}}]`, surveyNow())(ctx, h, nil)
	}
	fromGo := func(h *held, session string) error {
		return execTx(`INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at) VALUES ($1, '', 0, 'note', '{}', $2)`, session, surveyNow())(ctx, h, nil)
	}
	for range keptCalls {
		require.NoError(t, appendEvents(under, y0.id))
		require.NoError(t, fromGo(first, y0.id))
	}
	for range keptCalls {
		require.NoError(t, appendEvents(first, y0.id))
	}
	var b strings.Builder
	report := func(when string, h *held, name, session string) {
		for _, w := range []struct {
			name string
			run  func() error
		}{{"append_events", func() error { return appendEvents(h, session) }}, {"the insert from Go", func() error { return fromGo(h, session) }}} {
			plans, err := h.explain(t, w.run)
			require.NoError(t, err)
			p := fkCheckPlan(plans)
			line := "no plan logged"
			if m := scanLineRe.FindString(p); m != "" {
				line = m
			}
			b.WriteString(fmt.Sprintf("| %s | %s | %s | `%s` |\n", when, name, w.name, line))
		}
	}
	b.WriteString("| When | Connection | Fired by | The check's plan |\n|---|---|---|---|\n")
	report("young", under, "first firings under the setting (append_events)", y0.id)
	report("young", first, "first firings from Go, then append_events", y0.id)
	gs := newChat("gs", true)
	sd.grow(t, surveySessions, 20, 6, gs, nil)
	analyzedByTheTest(t, pool)
	report("grown, statistics young", under, "first firings under the setting (append_events)", gs.id)
	report("grown, statistics young", first, "first firings from Go, then append_events", gs.id)
	t.Logf("MEASURE the foreign-key check's kept plan (%s):\n%s", sizes(t, pool), b.String())

	var viaSet, viaGo string
	require.NoError(t, under.pool.QueryRow(ctx, `SELECT reach_set()`).Scan(&viaSet))
	require.NoError(t, under.pool.QueryRow(ctx, `SELECT reach_plain()`).Scan(&viaGo))
	t.Logf("MEASURE a function without the setting: called from a function with it, enable_seqscan = %s; called from Go, enable_seqscan = %s", viaSet, viaGo)
}

// pageRead is the pump's page step in one plan: the outbox's index, the
// rows it read (out plus removed, times loops) and the node's own time.
type pageRead struct {
	index      string
	read       float64
	removed    int
	nodeMS     float64
	medianMS   float64
	planOthers string
}

var nodeTimeRe = regexp.MustCompile(`actual time=([0-9.]+)\.\.([0-9.]+) rows=([0-9.]+) loops=([0-9]+)`)

// readPage measures the pump's read of a on h: reps calls timed (the
// median), then one explained with timing, its page step's index, rows and
// time.
func readPage(t *testing.T, h *held, a *probeArgs, reps int) pageRead {
	t.Helper()
	ctx := context.Background()
	var ds []float64
	for range reps {
		began := time.Now()
		require.NoError(t, pumpProbe(ctx, h, a))
		ds = append(ds, float64(time.Since(began).Microseconds())/1000)
	}
	sort.Float64s(ds)
	_, err := h.pool.Exec(ctx, `SET auto_explain.log_timing = on`)
	require.NoError(t, err)
	plans, err := h.explain(t, func() error { return pumpProbe(ctx, h, a) })
	require.NoError(t, err)
	_, err = h.pool.Exec(ctx, `SET auto_explain.log_timing = off`)
	require.NoError(t, err)
	out := pageRead{medianMS: ds[len(ds)/2]}
	for _, e := range plans {
		if !strings.Contains(e.plan, "WITH page AS MATERIALIZED") {
			continue
		}
		page := e.plan
		if i := strings.Index(page, "CTE bounds"); i >= 0 {
			page = page[:i]
		}
		scan, removed := pageScan(page)
		out.removed = removed
		if m := pageIndexRe.FindStringSubmatch(scan); m != nil {
			out.index = m[1]
		} else if strings.Contains(scan, "Seq Scan") {
			out.index = "Seq Scan"
		}
		if m := nodeTimeRe.FindStringSubmatch(scan); m != nil {
			var end, rows float64
			var loops int
			fmt.Sscan(m[2], &end)
			fmt.Sscan(m[3], &rows)
			fmt.Sscan(m[4], &loops)
			out.nodeMS = end * float64(loops)
			out.read = (rows + float64(removed)) * float64(loops)
		}
		out.planOthers = scan
	}
	return out
}

// forcedPage is readPage with the index drop dropped, made again after it
// from its definition (a transaction cannot hold it: the pool closes a
// connection returned inside one); the plans are made again without it,
// keptCalls calls first.
func forcedPage(t *testing.T, h *held, a *probeArgs, drop string, reps int) pageRead {
	t.Helper()
	ctx := context.Background()
	var def string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT pg_get_indexdef($1::regclass)`, drop).Scan(&def))
	_, err := h.pool.Exec(ctx, `DROP INDEX `+pgx.Identifier{drop}.Sanitize())
	require.NoError(t, err)
	defer func() {
		_, err := h.pool.Exec(ctx, def)
		require.NoError(t, err, def)
	}()
	for range keptCalls {
		require.NoError(t, pumpProbe(ctx, h, a))
	}
	return readPage(t, h, a, reps)
}

// TestMeasureThePumpsPageIndex compares the two indexes the pump's page
// can read the outbox by, outbox_pos_idx (agent_id, pos) and
// outbox_unpumped_agent_pos_idx (the same over the rows not yet
// delivered), each forced by dropping the other and making it
// again after it, in three shapes: TestMeasureYoungPlanCures' quiet shape
// (1,000 sessions of the seeder, the subject's root 120 replies, analyzed),
// the same with the subject's root at 1,200 replies, and the pump's plan
// test's own seed (pumpSeed, analyzed). The page's index as the planner
// chose it, the rows its node read, its time (with auto_explain's timing)
// and the read's median of 50.
func TestMeasureThePumpsPageIndex(t *testing.T) {
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Shape | Plan | The page by | Rows the page step read | Removed by its filter | The page step's time (ms) | The read's median (ms) |\n|---|---|---|---|---|---|---|\n")
	row := func(shape, plan string, r pageRead) {
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %d | %.3f | %.3f |\n", shape, plan, r.index, fmtN(r.read), r.removed, r.nodeMS, r.medianMS))
	}
	measure := func(shape string, pool *pgxpool.Pool, a func() *probeArgs) {
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, pool)
		h := newHeld(t, pool)
		args := a()
		for range 20 {
			require.NoError(t, pumpProbe(ctx, h, args))
		}
		row(shape, "as the planner chose", readPage(t, h, args, 50))
		row(shape, "outbox_unpumped_agent_pos_idx forced (outbox_pos_idx dropped)", forcedPage(t, h, args, "outbox_pos_idx", 50))
		row(shape, "outbox_pos_idx forced (outbox_unpumped_agent_pos_idx dropped)", forcedPage(t, h, args, "outbox_unpumped_agent_pos_idx", 50))
		t.Logf("PAGE INDEX so far (%s: %s):\n%s", shape, sizes(t, pool), b.String())
	}
	for _, perRound := range []int{6, 60} {
		t.Run(fmt.Sprintf("the subject's root %d replies", 20*perRound), func(t *testing.T) {
			pool := newPlanPool(t)
			sd := newSeeder(t, pool)
			gs := newChat("gs", true)
			sd.grow(t, 1000, 20, perRound, gs, nil)
			measure(fmt.Sprintf("1,000 sessions, the subject's root %d replies", 20*perRound), pool, func() *probeArgs { return argsOf(t, sd.s, pool, gs) })
		})
	}
	t.Run("the pump plan test's seed", func(t *testing.T) {
		pool, s, _ := pumpSeed(t)
		measure("pumpSeed (mine: 20 delivered, 5 not; 120 others of 20)", pool, func() *probeArgs {
			return &probeArgs{c: &chat{id: "mine", root: "mine-root"}}
		})
		_ = s
	})
	t.Logf("MEASURE the pump's page index:\n%s", b.String())
}
