//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The cost of one actor's whole ledger read (20 turns: 100 entries) beside
// other sessions' rows (20 turns each): flat in the others when the read
// probes its own rows (docs/load/2026-11-09.md, the finding). Each size
// logs the read's EXPLAIN (ANALYZE).
//
//	go test -tags integration -run '^$' -bench BenchmarkActorLedger -v ./store/postgres/
func BenchmarkActorLedger(b *testing.B) {
	for _, others := range []int{0, 100, 1000} {
		b.Run(fmt.Sprintf("others=%d", others), func(b *testing.B) {
			ctx := context.Background()
			s, err := postgres.NewCoordinationStore(ctx, newPlanPool(b))
			require.NoError(b, err)
			coordtest.SeedConversations(b, s, "other", others, 20)
			coordtest.SeedConversations(b, s, "mine", 1, 20)
			_, err = s.Pool().Exec(ctx, `ANALYZE`)
			require.NoError(b, err)
			q, args := postgres.ActorLedgerQuery("mine-s0", "mine-s0-root", 1, 0, false)
			_, text := explain(b, s, q, args...)
			b.Logf("others=%d:\n%s", others, text)
			b.ResetTimer()
			for b.Loop() {
				es, err := s.ActorLedger(ctx, "mine-s0", "mine-s0-root", 1, 0, false)
				if err != nil || len(es) != 100 {
					b.Fatalf("read %d entries: %v", len(es), err)
				}
			}
		})
	}
}
