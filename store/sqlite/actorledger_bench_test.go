package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The cost of one actor's whole ledger read (20 turns: 100 entries) beside
// other sessions' rows (20 turns each): flat in the others when the read
// seeks its own rows (docs/load/2026-11-09.md, the finding).
//
//	go test -run '^$' -bench BenchmarkActorLedger ./store/sqlite/
func BenchmarkActorLedger(b *testing.B) {
	for _, others := range []int{0, 100, 1000} {
		b.Run(fmt.Sprintf("others=%d", others), func(b *testing.B) {
			s, err := sqlite.Open(filepath.Join(b.TempDir(), "arbor.db"))
			require.NoError(b, err)
			b.Cleanup(func() { _ = s.Close() })
			coordtest.SeedConversations(b, s, "other", others, 20)
			coordtest.SeedConversations(b, s, "mine", 1, 20)
			ctx := context.Background()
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
