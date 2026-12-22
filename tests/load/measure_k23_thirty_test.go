//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catstore "github.com/loaapp/arbor/catalog/store/postgres"
	mem "github.com/loaapp/arbor/module/memory"
	mempg "github.com/loaapp/arbor/module/memory/store/postgres"
	"github.com/loaapp/arbor/store/integtest"
)

// The three statements K-23's measure cancelled at 30 s (docs/tasks.md K-23,
// docs/2026-11-17-report-young-plans-remaining.md), at shapes an app makes
// through the stores' own calls: the catalog's ListPrompts over one prompt
// of N versions; the memory module's CopySession (a fork's copy of a
// session's notes) of one note written N times, and of N notes written once.
// Each at N = 1,000, 10,000, 100,000 (MEASURE_N), three ways: the
// connection that ran the call while the tables were a few rows after an
// ANALYZE (its kept plan), a fresh connection (the young statistics), and a
// fresh connection after an ANALYZE of the grown tables; autovacuum off
// everywhere. One call each (MEASURE_CALLS more for the median), cut at 60 s;
// the plan of the slowest from auto_explain.
//
//	go test -tags measure -run '^TestMeasureK23ThirtySeconds$' -count=1 -v -timeout 180m ./tests/load/
func TestMeasureK23ThirtySeconds(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	sizes := measureInts(t, "MEASURE_N", []int{1000, 10000, 100000})
	calls := measureEnv(t, "MEASURE_CALLS", 5)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	for _, shape := range []string{"prompt versions", "one note rewritten", "notes written once"} {
		for _, n := range sizes {
			t.Run(fmt.Sprintf("%s/%d", shape, n), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				autovacuumOffEverywhere(t, pool)
				cat, err := catstore.New(ctx, pool)
				require.NoError(t, err)
				ms, err := mempg.New(ctx, pool)
				require.NoError(t, err)
				seq := 0
				grow := func(count int) {
					for range count {
						seq++
						switch shape {
						case "prompt versions":
							_, _, err := cat.PutPrompt(ctx, catalog.Prompt{App: "app", ID: "greeting", Text: fmt.Sprintf("hello %d", seq), By: "op", CreatedAt: at})
							require.NoError(t, err)
						default:
							key := "notes"
							if shape == "notes written once" {
								key = fmt.Sprintf("note-%07d", seq)
							}
							_, err := ms.Put(ctx, mem.Write{Ref: mem.Ref{App: "app", Session: "from", Among: mem.AmongActor, Owner: "a1", Key: key},
								Text: fmt.Sprintf("body %d", seq), Call: mem.Call{App: "app", Session: "from", By: "a1", ID: fmt.Sprintf("c%d", seq), At: at.Add(time.Duration(seq) * time.Millisecond)}})
							require.NoError(t, err)
						}
					}
				}
				copies := 0
				// call is the statement's call on e's connection, through a
				// store made once on it
				call := func(e *explainPool) error {
					cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
					defer cancel()
					switch shape {
					case "prompt versions":
						if e.cat == nil {
							s, err := catstore.New(cctx, e.p)
							if err != nil {
								return err
							}
							e.cat = s
						}
						_, err := e.cat.ListPrompts(cctx, "app")
						return err
					default:
						if e.mem == nil {
							s, err := mempg.New(cctx, e.p)
							if err != nil {
								return err
							}
							e.mem = s
						}
						copies++
						return e.mem.CopySession(cctx, "app", "from", fmt.Sprintf("to-%d", copies), map[string]string{"a1": "b1"}, time.Time{})
					}
				}
				grow(3)
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				held := heldPool(t, pool)
				for range 7 { // past five calls: the generic plan the connection keeps
					require.NoError(t, call(held))
				}
				grow(n - 3)
				type way struct {
					name string
					p    *explainPool
				}
				ways := []way{{"kept young", held}, {"fresh, young statistics", heldPool(t, pool)}}
				for _, w := range ways {
					report(t, shape, n, w.name, w.p, calls, call)
				}
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				report(t, shape, n, "fresh, analyzed grown", heldPool(t, pool), calls, call)
			})
		}
	}
}

// explainPool is a pool of one connection with auto_explain logging every
// statement's plan as a notice, which it keeps.
type explainPool struct {
	p       *pgxpool.Pool
	notices []string
	cat     *catstore.Store
	mem     *mempg.Store
}

func heldPool(t *testing.T, base *pgxpool.Pool) *explainPool {
	t.Helper()
	e := &explainPool{}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { e.notices = append(e.notices, n.Message) }
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`, `SET auto_explain.log_timing = off`} {
			if _, err := c.Exec(ctx, set); err != nil {
				return err
			}
		}
		return nil
	}
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	e.p = p
	return e
}

func report(t *testing.T, shape string, n int, way string, e *explainPool, calls int, call func(*explainPool) error) {
	t.Helper()
	var times []time.Duration
	var slowest time.Duration
	var plan string
	for range calls {
		e.notices = nil
		start := time.Now()
		err := call(e)
		d := time.Since(start)
		if err != nil {
			t.Logf("MEASURE k23-30s %s n=%d %s: cut after %s: %v (load average %s)", shape, n, way, d.Round(time.Millisecond), err, loadAvg())
			return
		}
		times = append(times, d)
		if d >= slowest {
			slowest = d
			var keep []string
			for _, x := range e.notices {
				if !strings.Contains(x, "CREATE ") && !strings.Contains(x, "pg_advisory") {
					keep = append(keep, x)
				}
			}
			plan = strings.Join(keep, "\n")
		}
	}
	t.Logf("MEASURE k23-30s %s n=%d %s: median %s of %d (load average %s); the slowest call's plans:\n%s",
		shape, n, way, msOf(medianOfDurations(times)), len(times), loadAvg(), plan)
}

func medianOfDurations(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s[len(s)/2]
}
