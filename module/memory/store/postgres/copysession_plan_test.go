//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/postgres"
)

func memRowsRead(ctx context.Context, t *testing.T, p *pgxpool.Pool, table string) int64 {
	t.Helper()
	_, _ = p.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
	var n int64
	require.NoError(t, p.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = $1`, table).Scan(&n))
	return n
}

// A fork's copy of a session's notes reads each revision about once, on the
// plan a connection keeps from when the tables were a few rows
// (docs/tasks.md K-23: the copy's check of what the target already has
// scanned the revisions once for every revision copied, 204 against 6.4 ms
// at 1,000 revisions), for one note written many times and for many notes
// written once.
func TestCopyingASessionReadsEachRevisionOnceOnAKeptYoungPlan(t *testing.T) {
	for _, shape := range []string{"one note rewritten", "notes written once"} {
		t.Run(shape, func(t *testing.T) {
			ctx := context.Background()
			pool := newPool(t)
			s, err := postgres.New(ctx, pool)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `ALTER TABLE memory_note SET (autovacuum_enabled = false); ALTER TABLE memory_note_revision SET (autovacuum_enabled = false)`)
			require.NoError(t, err)
			at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
			seq := 0
			write := func(session string) {
				seq++
				key := "notes"
				if shape == "notes written once" {
					key = fmt.Sprintf("note-%05d", seq)
				}
				_, err := s.Put(ctx, mem.Write{Ref: mem.Ref{App: "app", Session: session, Among: mem.AmongActor, Owner: "a1", Key: key},
					Text: fmt.Sprintf("body %d", seq), Call: mem.Call{App: "app", Session: session, By: "a1", ID: fmt.Sprintf("c%d", seq), At: at.Add(time.Duration(seq) * time.Millisecond)}})
				require.NoError(t, err)
			}
			for range 3 {
				write("from")
			}
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			cfg := pool.Config()
			cfg.MaxConns = 1
			one, err := pgxpool.NewWithConfig(ctx, cfg)
			require.NoError(t, err)
			t.Cleanup(one.Close)
			held, err := postgres.New(ctx, one)
			require.NoError(t, err)
			for i := range 7 { // past the five custom plans: the generic plan the connection keeps
				require.NoError(t, held.CopySession(ctx, "app", "from", fmt.Sprintf("young-%d", i), map[string]string{"a1": "b1"}, time.Time{}))
			}
			const revisions = 1000
			for range revisions {
				write("from")
			}
			var total int64
			require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM memory_note_revision`).Scan(&total))
			before := memRowsRead(ctx, t, one, "memory_note_revision")
			require.NoError(t, held.CopySession(ctx, "app", "from", "to", map[string]string{"a1": "b1"}, time.Time{}))
			read := memRowsRead(ctx, t, one, "memory_note_revision") - before
			t.Logf("%s: memory_note_revision rows read by one copy, %d revisions in the table: %d", shape, total, read)
			notes, err := held.List(ctx, mem.Filter{App: "app", Sessions: []string{"to"}})
			require.NoError(t, err)
			assert.NotEmpty(t, notes, "the copy is made")
			assert.Less(t, read, 6*total, "each revision read a few times, not once for every revision copied")
		})
	}
}
