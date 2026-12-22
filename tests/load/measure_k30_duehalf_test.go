//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// K-30 step 2: what the poll's candidate statement (the due messages and the
// open turns, an array) reads with nothing due at 2,000 and 20,000 actors,
// as seeded (autovacuum off: every consumed message's old row still has its
// entry in message_inbox_idx) and after a VACUUM of message; the median of
// 50 polls on a held connection and the candidate statement's plan.
//
//	go test -tags measure -run '^TestMeasureK30DueHalf$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureK30DueHalf(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, n := range measureInts(t, "MEASURE_ACTORS", []int{2000, 20000}) {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			ctx := context.Background()
			p := &probeB{t: t, calls: 50, name: "postgres", n: n}
			p.pool = integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, p.pool)
			h := newHeldStore(t, p.pool)
			p.s = h.s
			p.seed(ctx)
			p.now = probeT0.Add(2 * time.Hour)
			for _, state := range []string{"as seeded", "after VACUUM message"} {
				if state != "as seeded" {
					_, err := p.pool.Exec(ctx, `VACUUM message`)
					require.NoError(t, err)
				}
				var entries int64
				require.NoError(t, p.pool.QueryRow(ctx, `SELECT count(*) FROM message WHERE processed_at IS NULL`).Scan(&entries))
				med := p.medianOf(func() error { return p.poll(h.s, 0) })
				plans := h.explain(t, func() { require.NoError(t, p.poll(h.s, 0)) })
				var cand string
				for _, pl := range plans {
					if strings.Contains(pl, "FROM agent_open_turn o") {
						cand = pl
					}
				}
				t.Logf("MEASURE k30 due half %d actors, %s: %d messages unconsumed; poll nothing due %s (load average %s); the candidate statement:\n%s",
					n, state, entries, msOf(med), loadAvg(), cand)
			}
		})
	}
}
