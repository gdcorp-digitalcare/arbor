//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The lifetime sweep's two tests split into two statements (docs/tasks.md
// K-20, docs/read-write.md 4.6 "The lifetime sweep"): Sweep's time on a
// database written as a node writes it (the probes' seed, probeB.seed:
// sessions opened and turns committed through the store's own calls), of
// MEASURE_ACTORS live actors (default 1000, 10000; Postgres also 100000
// when asked), with nothing due and with 5 due.
//
// "5 due" is a mix: before each call (not timed) a session of five actors
// is made, two past their lifetime, two idle past their idle limit and one
// both, and the call must close exactly those five; the closed ones stay in
// the table (5 a call, 62 calls: 310 actors by the end, none live), which
// the live count of every size outlasts. Each call's time is the median of
// MEASURE_CALLS (default 50) single calls after 12 not timed, the clock 31 s
// on from the call before; on Postgres on one held connection, and the rows
// each statement of the sweep read are auto_explain's (ANALYZE, BUFFERS) of
// one more call there, in the none and the analyzed states.
//
//	go test -tags measure -run '^TestMeasureSweepSplit$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
//
// MEASURE_STORES (memory,sqlite,postgres), MEASURE_ACTORS, MEASURE_CALLS.
// Asserts nothing about the values.
func TestMeasureSweepSplit(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{1000, 10000})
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
	table.WriteString("| Store | Actors | Statistics | Sweep, nothing due | Sweep, 5 due |\n|---|---|---|---|---|\n")
	for _, store := range stores {
		for _, n := range sizes {
			t.Run(fmt.Sprintf("%s/actors=%d", store, n), func(t *testing.T) {
				p := &probeB{t: t, calls: calls, name: store, n: n}
				switch store {
				case "memory":
					p.s = memory.NewCoordinationStore()
				case "sqlite":
					sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
					t.Cleanup(func() { _ = sq.Close() })
					p.s, p.sq = sq, sq
				case "postgres":
					p.pool = integtest.NewPool(t, pgURL)
					autovacuumOffEverywhere(t, p.pool)
					s, err := postgres.NewCoordinationStore(context.Background(), p.pool)
					require.NoError(t, err)
					p.s = s
				}
				p.runSweepSplit(&table)
			})
		}
	}
	t.Logf("MEASURE sweep-split (load average %s, median of %d calls after 12):\n%s", loadAvg(), calls, table.String())
}

func (p *probeB) runSweepSplit(table *strings.Builder) {
	t := p.t
	ctx := context.Background()
	began := time.Now()
	sessions := p.seed(ctx)
	t.Logf("MEASURE sweep-split %s actors=%d: seeded %d sessions in %s (load average %s)", p.name, p.n, sessions, time.Since(began).Round(time.Millisecond), loadAvg())
	if p.pool != nil {
		t.Logf("MEASURE sweep-split %s actors=%d rows: %s", p.name, p.n, p.rowCounts(ctx))
	}
	p.now = probeT0.Add(2 * time.Hour)
	stats := []string{"-"}
	if p.pool != nil {
		stats = []string{"none", "analyzed"}
	}
	made := 0
	for _, st := range stats {
		if st == "analyzed" {
			_, err := p.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
		}
		var kept *heldStore
		var s domain.CoordinationStore = p.s
		if p.pool != nil {
			kept = newHeldStore(t, p.pool)
			s = kept.s
		}
		none := msOf(p.medianOf(func() error { return p.sweepCall(s) }))
		if kept != nil {
			p.pgPlans(ctx, "sweep, nothing due", st, kept, p.sweepCall, sweepSplitMarkers)
		}
		due := func(s domain.CoordinationStore) (time.Duration, error) { made++; return p.dueSweep(ctx, s, made) }
		five := msOf(p.medianDue(func() (time.Duration, error) { return due(s) }))
		if kept != nil {
			p.pgPlans(ctx, "sweep, 5 due", st, kept, func(s domain.CoordinationStore) error { _, err := due(s); return err }, sweepSplitMarkers)
		}
		fmt.Fprintf(table, "| %s | %d | %s | %s | %s |\n", p.name, p.n, st, none, five)
		t.Logf("MEASURE sweep-split %s actors=%d stats=%s: nothing due %s, 5 due %s (load average %s)", p.name, p.n, st, none, five, loadAvg())
	}
}

// the statements of the sweep: the session rows it takes and its walk
var sweepSplitMarkers = []string{"SELECT 1 FROM session s", "ORDER BY x.created_at, x.id"}

// dueSweep makes a session of five actors due and sweeps (the time
// returned is the sweep's alone).
func (p *probeB) dueSweep(ctx context.Context, s domain.CoordinationStore, k int) (time.Duration, error) {
	id := fmt.Sprintf("sweepdue-%d", k)
	var ags []domain.Agent
	for i := range 5 {
		a := domain.Agent{ID: fmt.Sprintf("%s-a%d", id, i), SessionID: id, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: probeT0.Add(30 * 24 * time.Hour), CreatedAt: probeT0.Add(time.Duration(i) * time.Second)}
		switch i {
		case 0, 1: // past its lifetime
			a.MaxLifetimeAt = probeT0.Add(time.Hour)
		case 2, 3: // idle past its limit
			a.Idle = domain.Duration(time.Minute)
		case 4: // both
			a.MaxLifetimeAt = probeT0.Add(time.Hour)
			a.Idle = domain.Duration(time.Minute)
		}
		ags = append(ags, a)
	}
	if err := s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: probeT0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, ags, nil, nil); err != nil {
		return 0, err
	}
	p.now = p.now.Add(31 * time.Second)
	began := time.Now()
	res, err := s.Sweep(ctx, p.now)
	d := time.Since(began)
	if err != nil {
		return 0, err
	}
	if res.Terminated != 5 {
		return 0, fmt.Errorf("the sweep terminated %d, want 5", res.Terminated)
	}
	return d, nil
}

// medianDue is the median of calls timed calls of f (the time it returns)
// after 12 not timed.
func (p *probeB) medianDue(f func() (time.Duration, error)) time.Duration {
	for range 12 {
		_, err := f()
		require.NoError(p.t, err)
	}
	var ds []time.Duration
	for range p.calls {
		d, err := f()
		require.NoError(p.t, err)
		ds = append(ds, d)
	}
	return median(ds)
}
