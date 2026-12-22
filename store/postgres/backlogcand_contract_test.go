//go:build integration

package postgres_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/domain/coordtest/stress"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The candidates of the pump's page (store/plantest/backlogcand.go: a
// backlog table, A, and a row's prev written with the row, B; measured on
// copies, nothing built) run the whole contract suite as the store does,
// every writer and reader of the outbox among its cases: a candidate that
// breaks an invariant of the outbox (a row not yet delivered with no
// backlog row, a prev that differs from the search's) fails a case here.
// The suite takes minutes a candidate, so it runs only with
// ARBOR_PLAN_SURVEY=full (docs/read-write.md §10).
func TestTheBacklogCandidatesKeepTheContract(t *testing.T) {
	if os.Getenv("ARBOR_PLAN_SURVEY") != "full" {
		t.Skip("the contract suite on each candidate of the pump's page: ARBOR_PLAN_SURVEY=full")
	}
	for _, c := range []plantest.Candidate{
		{Backlog: true, DropPartials: true},
		{Backlog: true},
	} {
		t.Run(c.String(), func(t *testing.T) {
			t.Logf("the contract suite on candidate %s", c)
			var cases, backlog, rows atomic.Int64
			defer func() {
				t.Logf("candidate %s: invariants held after %d cases, over %d backlog rows and %d outbox rows left by them", c, cases.Load(), backlog.Load(), rows.Load())
			}()
			coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
				pool := newPool(t)
				plantest.InstallCandidate(t, pool, c)
				// after the case, before its database goes: the candidate's
				// invariants on whatever rows the case left
				t.Cleanup(func() {
					b, r := plantest.CheckCandidateInvariants(t, pool, c)
					cases.Add(1)
					backlog.Add(int64(b))
					rows.Add(int64(r))
				})
				s, err := postgres.NewCoordinationStore(context.Background(), pool)
				require.NoError(t, err)
				return s
			})
		})
	}
}

// invariantStore is the store on a candidate's database whose
// StreamBacklog first asserts the candidate's invariants on every row of
// the database (one statement each, so a consistent snapshot under
// concurrent writers): a failure is the read's error, which the stress
// harness reports as the store differing from the reference model.
type invariantStore struct {
	*postgres.CoordinationStore
	pool   *pgxpool.Pool
	c      plantest.Candidate
	checks *atomic.Int64
}

func (s invariantStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := plantest.CandidateInvariantError(ctx, s.pool, s.c); err != nil {
		return nil, domain.Internal("the candidate's invariant: "+err.Error(), err)
	}
	s.checks.Add(1)
	return s.CoordinationStore.StreamBacklog(ctx, q)
}

// The stress harness (docs/model.md §2 "Stress tests") on the candidates:
// the sequential mode against the reference model (every read compared,
// StreamBacklog's Prev among them) and the concurrent mode (two nodes and
// three clients at once), with the candidate's invariants asserted at
// every StreamBacklog. ARBOR_PLAN_SURVEY=full.
func TestTheBacklogCandidatesUnderStress(t *testing.T) {
	if os.Getenv("ARBOR_PLAN_SURVEY") != "full" {
		t.Skip("the stress harness on each candidate of the pump's page: ARBOR_PLAN_SURVEY=full")
	}
	for _, c := range []plantest.Candidate{{Backlog: true, DropPartials: true}} {
		t.Run(c.String(), func(t *testing.T) {
			var checks atomic.Int64
			harness := func(t *testing.T) stress.Factory {
				pool := newPool(t)
				plantest.InstallCandidate(t, pool, c)
				tables := append(slices.Clone(kernelTables), "outbox_backlog")
				truncate := `TRUNCATE ` + strings.Join(tables, ", ") + ` RESTART IDENTITY`
				return func(tb testing.TB) stress.Harness {
					ctx := context.Background()
					_, err := pool.Exec(ctx, truncate)
					require.NoError(tb, err)
					_, err = pool.Exec(ctx, `ALTER SEQUENCE ledger_pos RESTART`)
					require.NoError(tb, err)
					s, err := postgres.NewCoordinationStore(ctx, pool)
					require.NoError(tb, err)
					rows := func(ctx context.Context) (map[string]int, error) {
						out := map[string]int{}
						for _, table := range tables {
							var n int
							if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
								return nil, err
							}
							out[table] = n
						}
						return out, nil
					}
					return stress.Harness{Store: invariantStore{CoordinationStore: s, pool: pool, c: c, checks: &checks}, Rows: rows}
				}
			}
			t.Run("sequential", func(t *testing.T) {
				stress.Sequential(t, "postgres", harness(t), stress.Budget{Seeds: 8, First: 1, Ops: 150, Shrink: 200, Cover: true, Process: osProcess()})
			})
			t.Run("concurrent", func(t *testing.T) {
				stress.Concurrent(t, "postgres", harness(t), stress.Budget{Seeds: 10, First: 1, Ops: 120, Cover: true, Process: osProcess()})
			})
			t.Logf("candidate %s: the invariants held at %d reads", c, checks.Load())
		})
	}
}
