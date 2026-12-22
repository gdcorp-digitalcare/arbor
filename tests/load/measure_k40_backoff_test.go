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

// K-40: the poll with 3 open turns waiting their backoff (each crashed, was
// resumed and crashed again: failed_turns 1, not-before 5 s after its
// marker), at MEASURE_ACTORS (2,000 and 20,000) on each store, at a fixed
// instant 1 s into the wait so every poll passes over them and claims
// nothing; the median of MEASURE_CALLS calls after 12. On Postgres one held
// connection, no statistics. The figure beside the store's poll with
// nothing due (TestMeasureProbesBPoll) is the cost of the open turns'
// probes.
//
//	go test -tags measure -run '^TestMeasureK40Backoff$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureK40Backoff(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{2000, 20000})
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
	table.WriteString("| Store | Actors | Poll, nothing due, 3 open turns waiting |\n|---|---|---|\n")
	for _, store := range stores {
		for _, n := range sizes {
			t.Run(fmt.Sprintf("%s/actors=%d", store, n), func(t *testing.T) {
				ctx := context.Background()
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
					s, err := postgres.NewCoordinationStore(ctx, p.pool)
					require.NoError(t, err)
					p.s = s
				}
				sessions := p.seed(ctx)
				at := probeT0.Add(2 * time.Hour)
				crash := func(id string, claimAt time.Time) {
					c, ok, err := p.s.ClaimAgent(ctx, id, "n", time.Minute, claimAt)
					require.NoError(t, err)
					require.True(t, ok, id)
					require.NoError(t, p.s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
						Out: domain.Step{Recorded: []byte(`[]`)}}, claimAt))
					require.NoError(t, p.s.ReleaseLease(ctx, id, c.Agent.Epoch))
				}
				for k := range 3 {
					id := fmt.Sprintf("s%05d-c3", (k*sessions/3+1)%sessions)
					crash(id, at)                  // the first crash: failed_turns 0, resumed at once
					crash(id, at.Add(time.Second)) // the resume crashes again: failed_turns 1
				}
				now := at.Add(2 * time.Second) // 1 s into each 5 s wait
				var s domain.CoordinationStore = p.s
				if p.pool != nil {
					s = newHeldStore(t, p.pool).s
				}
				poll := func() error {
					got, err := s.ClaimDue(ctx, "n", 30*time.Second, 256, now)
					if err != nil {
						return err
					}
					if len(got) != 0 {
						return fmt.Errorf("claimed %d during the wait", len(got))
					}
					return nil
				}
				med := p.medianOf(poll)
				fmt.Fprintf(&table, "| %s | %d | %s |\n", store, n, msOf(med))
				t.Logf("MEASURE k40 %s %d actors: poll with 3 open turns waiting %s (load average %s)", store, n, msOf(med), loadAvg())
			})
		}
	}
	t.Logf("MEASURE k40 backoff (median of %d calls after 12):\n%s", calls, table.String())
}
