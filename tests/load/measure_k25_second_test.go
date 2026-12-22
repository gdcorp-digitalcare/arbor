//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25's remainder, the coordinator's changes (docs/read-write.md §4.6): a
// backward page of 10 from index 20 of an actor's ledger of 2,000 entries
// (actor_ledger_page's bound, the generic plan walking the index from the
// head), a page of 10 forward from index 1980, the snapshot's read of every
// step of a session of 600 steps (session_steps), and the claim's
// read of the turn it resumes (resume_steps, an agent with 400 steps), each
// on the connection that kept its plan (12 calls first) and on a fresh
// connection's first call, no statistics and analyzed: the median of 50.
//
//	go test -tags measure -run '^TestMeasureK25Second$' -count=1 -v -timeout 40m ./tests/load/ > out.txt
func TestMeasureK25Second(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Statistics | Connection | Read | Median of 50 | Rows returned |\n|---|---|---|---|---|\n")
	for _, analyzed := range []bool{false, true} {
		t.Run(fmt.Sprintf("analyzed=%v", analyzed), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, pool)
			seed, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			coordtest.SeedConversations(t, seed, "other", 20, 3)
			coordtest.SeedConversations(t, seed, "long", 1, 400)
			w := &loopWriter{t: t, s: seed, distinct: true}
			w.chatty("mine", 600, 0)
			if analyzed {
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
			}
			stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
			all, err := seed.ActorLedger(ctx, "long-s0", "long-s0-root", 1, 0, false)
			require.NoError(t, err)
			head := all[len(all)-1].Index
			reads := []struct {
				name string
				run  func(*heldStore) (int, error)
			}{
				{"ActorLedger backward from index 20, 10 rows (ledger of 2,000)", func(h *heldStore) (int, error) {
					r, err := h.s.ActorLedger(ctx, "long-s0", "long-s0-root", 20, 10, true)
					return len(r), err
				}},
				{"ActorLedger backward from the head, 10 rows (ledger of 2,000)", func(h *heldStore) (int, error) {
					r, err := h.s.ActorLedger(ctx, "long-s0", "long-s0-root", 0, 10, true)
					return len(r), err
				}},
				{"ActorLedger forward from index head-20, 10 rows", func(h *heldStore) (int, error) {
					r, err := h.s.ActorLedger(ctx, "long-s0", "long-s0-root", head-20, 10, false)
					return len(r), err
				}},
				{"snapshot's steps, a session of 600 steps", func(h *heldStore) (int, error) {
					r, err := domain.SessionSnapshotOf(ctx, h.s, domain.SnapshotQuery{SessionIDs: []string{"mine"}, Steps: true})
					return len(r.Steps), err
				}},
				{"claim's resume_steps, an agent of 400 steps", func(h *heldStore) (int, error) {
					rows, err := h.pool.Query(ctx, `SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.meter, t.pos, t.notes FROM resume_steps($1, $2) t`, "long-s0-root", int64(99))
					if err != nil {
						return 0, err
					}
					n := 0
					for rows.Next() {
						n++
					}
					rows.Close()
					return n, rows.Err()
				}},
			}
			for _, r := range reads {
				kept := newHeldStore(t, pool)
				var rows int
				for range 12 {
					rows, err = r.run(kept)
					require.NoError(t, err)
				}
				before := loadAvg()
				var ds []time.Duration
				for range 50 {
					began := time.Now()
					_, err := r.run(kept)
					ds = append(ds, time.Since(began))
					require.NoError(t, err)
				}
				fmt.Fprintf(&b, "| %s | kept | %s | %s | %d |\n", stats, r.name, median(ds), rows)
				t.Logf("MEASURE K-25 second %s kept %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
				ds = nil
				before = loadAvg()
				for range 50 {
					f := newHeldStore(t, pool)
					began := time.Now()
					_, err := r.run(f)
					ds = append(ds, time.Since(began))
					require.NoError(t, err)
					f.pool.Close()
				}
				fmt.Fprintf(&b, "| %s | fresh, first call | %s | %s | %d |\n", stats, r.name, median(ds), rows)
				t.Logf("MEASURE K-25 second %s fresh %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
			}
		})
	}
	t.Logf("MEASURE K-25 second (load average %s):\n%s", loadAvg(), b.String())
}
