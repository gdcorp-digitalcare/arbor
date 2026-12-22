//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestMeasureKeyedPost measures what a keyed post asks of the store beyond
// an unkeyed one (K-62, usecase.PostMessage): the session's ledger head,
// read before the insert (SessionSnapshot with nothing asked for: the
// session row, its actors and session_head, in one repeatable-read
// transaction on Postgres). An unkeyed post's store work is GetAgent and
// InsertMessage; a keyed one adds SessionSnapshot (3 calls, not 2; the
// callers' own reads are the same for both and left out). The session is
// MEASURE_ROWS ledger rows long (events appended to one session; default
// 200 and 20,000), on SQLite and on the embedded Postgres; each cell is
// the median of MEASURE_RUNS (default 3) means of MEASURE_POSTS (default
// 30) posts after a warmup. Run: go test -tags measure -run
// TestMeasureKeyedPost -v ./tests/load
func TestMeasureKeyedPost(t *testing.T) {
	posts := measureEnv(t, "MEASURE_POSTS", 30)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	sizes := measureInts(t, "MEASURE_ROWS", []int{200, 20000})
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	n := 0
	fmt.Fprintln(os.Stdout, "| store | ledger rows | unkeyed (calls, time) | keyed (calls, time) | difference |\n|---|---|---|---|---|")
	for _, store := range []string{"sqlite", "postgres"} {
		for _, size := range sizes {
			n++
			var s domain.CoordinationStore
			if store == "sqlite" {
				db := arbortest.OpenSQLite(t, "")
				t.Cleanup(func() { _ = db.Close() })
				s = db
			} else {
				pool := ledgerDB(t, url, fmt.Sprintf("keyed_post_%d_%d", os.Getpid(), n), "")
				s, err = postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
			}
			coordtest.SeedConversations(t, s, "mine", 1, 3)
			const sid, agent = "mine-s0", "mine-s0-root"
			at := coordtest.T0().Add(time.Hour)
			for done := 0; done < size; done += 500 {
				evs := make([]domain.LedgerEvent, min(500, size-done))
				for i := range evs {
					evs[i] = domain.LedgerEvent{AgentID: agent, Kind: "measure.row", Payload: []byte(`{"n":1}`)}
				}
				require.NoError(t, s.AppendEvents(ctx, sid, evs, at))
			}
			seq := 0
			post := func(keyed bool) func() error {
				return func() error {
					seq++
					if _, err := s.GetAgent(ctx, agent); err != nil {
						return err
					}
					if keyed {
						if _, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}}); err != nil {
							return err
						}
					}
					_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m-%d", seq), SessionID: sid, ToAgent: agent, Kind: domain.KindUserMsg,
						Payload: []byte(`{"text":"x"}`), DeliverAt: at, CreatedAt: at}, at)
					return err
				}
			}
			// alternate the two so growth and cache warmth fall on both alike
			var plain, keyed []time.Duration
			for range 5 {
				require.NoError(t, post(false)())
				require.NoError(t, post(true)())
			}
			for range runs {
				for _, k := range []bool{false, true} {
					began := time.Now()
					for range posts {
						require.NoError(t, post(k)())
					}
					d := time.Since(began) / time.Duration(posts)
					if k {
						keyed = append(keyed, d)
					} else {
						plain = append(plain, d)
					}
				}
			}
			slices.Sort(plain)
			slices.Sort(keyed)
			p, k := plain[len(plain)/2], keyed[len(keyed)/2]
			fmt.Fprintf(os.Stdout, "| %s | %d | 2 calls, %v | 3 calls, %v | %v |\n", store, size, p, k, k-p)
			t.Logf("%s %d rows: unkeyed runs %v keyed runs %v", store, size, plain, keyed)
		}
	}
}
