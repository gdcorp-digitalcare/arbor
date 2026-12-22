//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-83's first reading: the plans of a ledger page's two statements
// (ledger_since_rows, ledger_since_steps), each body explained as a statement
// with ANALYZE and BUFFERS, under the function's own settings, as a custom plan
// (the arguments bound) and as the generic one a plpgsql function's cached plan
// may become. A long session (two actors) and a wide one (MEASURE_WIDE actors,
// default 1,000), each of about MEASURE_ROWS ledger rows (default 100,000), with
// sessions written before and after, then ANALYZE. Pages of 100 and 1000, from
// row 50 and from the middle.
//
//	go test -tags measure -run '^TestMeasurePostgresLedgerPagePlans$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresLedgerPagePlans(t *testing.T) {
	rows := measureEnv(t, "MEASURE_ROWS", 100000)
	wide := measureEnv(t, "MEASURE_WIDE", 1000)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	pool := ledgerDB(t, url, fmt.Sprintf("k83_%d", os.Getpid()), "")
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "early", 3, 20)
	seedPGWidth(t, s, "long", 2, max(1, rows/(2*5)))
	seedPGWidth(t, s, "wide", wide, max(1, rows/(wide*5)))
	coordtest.SeedConversations(t, s, "late", 3, 20)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)

	for _, sid := range []string{"long", "wide"} {
		all, err := s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		fmt.Printf("MEASURE k83 | session %s | %d ledger rows\n", sid, len(all))
		for _, limit := range []int{100, 1000} {
			for _, from := range []int{50, len(all) / 2} {
				if from+limit > len(all) {
					continue
				}
				for _, fn := range []string{"ledger_since_rows", "ledger_since_steps"} {
					for _, generic := range []bool{false, true} {
						plan := explainLedgerBody(t, pool, fn, generic, sid, all[from].Pos, limit)
						fmt.Printf("MEASURE k83 | %s | session %s | limit %d | from %d | generic %v\n%s\n", fn, sid, limit, from, generic, plan)
					}
				}
			}
		}
	}
}

var plpgsqlReturnQuery = regexp.MustCompile(`(?s)RETURN QUERY\s*(.*?);\s*END;`)

// explainLedgerBody explains fn's one statement, its arguments $1..$3, under
// the function's SET clauses, in a transaction rolled back after.
func explainLedgerBody(t *testing.T, pool *pgxpool.Pool, fn string, generic bool, sid string, after int64, limit int) string {
	t.Helper()
	ctx := context.Background()
	var src string
	var cfg []string
	require.NoError(t, pool.QueryRow(ctx, `SELECT prosrc, coalesce(proconfig, '{}') FROM pg_proc WHERE proname = $1`, fn).Scan(&src, &cfg))
	m := plpgsqlReturnQuery.FindStringSubmatch(src)
	require.NotNil(t, m, "%s's body is one RETURN QUERY", fn)
	body := strings.NewReplacer("p_session", "$1", "p_after", "$2", "p_limit", "$3").Replace(m[1])
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	for _, c := range cfg {
		k, v, _ := strings.Cut(c, "=")
		_, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL %s = %s", k, v))
		require.NoError(t, err)
	}
	var q string
	args := []any{sid, after, limit}
	if generic {
		_, err := tx.Exec(ctx, `SET LOCAL plan_cache_mode = force_generic_plan`)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, fmt.Sprintf("PREPARE k83q(text, bigint, integer) AS %s", body))
		require.NoError(t, err)
		q = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE k83q('%s', %d, %d)", sid, after, limit)
		args = nil
	} else {
		q = "EXPLAIN (ANALYZE, BUFFERS) " + body
	}
	r, err := tx.Query(ctx, q, args...)
	require.NoError(t, err)
	var b strings.Builder
	for r.Next() {
		var line string
		require.NoError(t, r.Scan(&line))
		b.WriteString(line + "\n")
	}
	require.NoError(t, r.Err())
	if generic {
		_, err = tx.Exec(ctx, `DEALLOCATE k83q`)
		require.NoError(t, err)
	}
	return b.String()
}
