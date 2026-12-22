//go:build integration && measure

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/postgres"
)

// TestMeasureAPreparedStatementKeptYoung is the young-plan question
// (docs/read-write.md §4.6, *A plan made young and kept*) outside plpgsql,
// on one plain statement of a module's store: the memory module's Get
// (SELECT … FROM memory_note WHERE app = $1 AND partition_id = $2 AND
// session_id = $3 AND among = $4 AND owner = $5 AND note_key = $6, its
// primary key), which pgx sends as a prepared statement it caches per
// connection (QueryExecModeCacheStatement, the default), so the server
// plans it as it plans a plpgsql statement: custom plans for its first five
// executions, then perhaps one generic plan for the statement's life on
// that connection. A store on a pool of one connection Gets a note
// keptCalls times in a young table (a few notes, after ANALYZE); the table
// then grows through another pool to MEASURE_NOTES rows (default 100,000;
// autovacuum off on the table, no ANALYZE); the same connection Gets a note
// again, and a fresh connection the same note 11 times; auto_explain
// (ANALYZE) logs each Get's plan. It asserts nothing about the values.
//
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureAPreparedStatementKeptYoung$' -count=1 -v ./module/memory/store/postgres/
func TestMeasureAPreparedStatementKeptYoung(t *testing.T) {
	ctx := context.Background()
	base := newPool(t)
	_, err := postgres.New(ctx, base)
	require.NoError(t, err)
	_, err = base.Exec(ctx, `ALTER TABLE memory_note SET (autovacuum_enabled = false, toast.autovacuum_enabled = false)`)
	require.NoError(t, err)
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	seed, err := postgres.New(ctx, base)
	require.NoError(t, err)
	put := func(session, key string) {
		_, err := seed.Put(ctx, mem.Write{Ref: mem.Ref{App: "app", Session: session, Among: "session", Key: key}, Text: "a note " + session + "/" + key,
			Call: mem.Call{App: "app", Session: session, By: "a", ID: session + "/" + key, At: at}})
		require.NoError(t, err)
	}
	for i := range 3 {
		put(fmt.Sprintf("s%d", i), "k")
	}
	_, err = base.Exec(ctx, `ANALYZE memory_note`)
	require.NoError(t, err)

	open := func() (*postgres.Store, *pgxpool.Pool, func() []string) {
		var mu sync.Mutex
		var notices []string
		cfg := base.Config().Copy()
		cfg.MaxConns, cfg.MinConns = 1, 1
		cfg.MaxConnLifetime, cfg.MaxConnIdleTime = 24*time.Hour, 24*time.Hour
		cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
			mu.Lock()
			defer mu.Unlock()
			notices = append(notices, n.Message)
		}
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			for _, s := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`, `SET auto_explain.log_level = notice`} {
				if _, err := c.Exec(ctx, s); err != nil {
					return err
				}
			}
			return nil
		}
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(p.Close)
		s, err := postgres.New(ctx, p)
		require.NoError(t, err)
		return s, p, func() []string {
			mu.Lock()
			defer mu.Unlock()
			out := notices
			notices = nil
			return out
		}
	}
	plan := func(notices []string) string {
		for _, n := range notices {
			if strings.Contains(n, "FROM memory_note WHERE") {
				i := strings.Index(n, "\n")
				_, rest, _ := strings.Cut(n[i+1:], "Query Parameters")
				if j := strings.Index(rest, "\n"); j >= 0 {
					rest = rest[j+1:]
				}
				return strings.TrimSpace(rest)
			}
		}
		return "?"
	}
	ref := func(session string) mem.Ref { return mem.Ref{App: "app", Session: session, Among: "session", Key: "k"} }
	held, _, heldNotices := open()
	var young []string
	for i := range 11 {
		_, ok, err := held.Get(ctx, ref("s1"))
		require.NoError(t, err)
		require.True(t, ok)
		p := plan(heldNotices())
		if i == 0 || i == 10 {
			young = append(young, fmt.Sprintf("call %d: %s", i+1, p))
		}
	}
	t.Logf("MEASURE prepared, young (3 notes, analyzed), the held connection:\n%s", strings.Join(young, "\n"))

	rows := 100000
	_, err = base.Exec(ctx, `INSERT INTO memory_note (app, partition_id, session_id, among, owner, note_key, description, body, written_by, call_id, version, updated_at)
		SELECT 'app', '', 'g' || g, 'session', '', 'k', '', 'a note ' || md5(g::text), 'a', 'c' || g, 1, $1 FROM generate_series(1, $2) g`, at, rows)
	require.NoError(t, err)
	var reltuples float64
	var relpages int
	require.NoError(t, base.QueryRow(ctx, `SELECT reltuples, relpages FROM pg_class WHERE relname = 'memory_note'`).Scan(&reltuples, &relpages))
	t.Logf("MEASURE prepared: grown to %d rows; the statistics still say reltuples %v, relpages %d", rows+3, reltuples, relpages)

	began := time.Now()
	_, ok, err := held.Get(ctx, ref("g99999"))
	require.NoError(t, err)
	require.True(t, ok)
	heldMS := time.Since(began)
	heldPlan := plan(heldNotices())
	fresh, _, freshNotices := open()
	var freshPlan string
	var freshMS time.Duration
	for range 11 {
		began := time.Now()
		_, ok, err := fresh.Get(ctx, ref("g99999"))
		freshMS = time.Since(began)
		require.NoError(t, err)
		require.True(t, ok)
		freshPlan = plan(freshNotices())
	}
	t.Logf("MEASURE prepared, grown: the held connection (%v under auto_explain):\n%s\nMEASURE prepared, grown: a fresh connection, its 11th Get (%v):\n%s", heldMS, heldPlan, freshMS, freshPlan)
}
