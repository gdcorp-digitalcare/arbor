//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain/coordtest"
)

// K-82 on SQLite: a ledger page's time by the session's width and its count of
// rows, the shapes of docs/bugs.md K-82's figures (1,000 actors at 15,000 and
// 100,000 rows, a page of 1000 from row 50; 32 actors at 100,000 rows, a page
// of 100), with sessions written before and after. Medians of 5. The same
// file runs before and after the change.
//
//	go test -tags measure -run '^TestMeasureSQLiteLedgerWidth$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureSQLiteLedgerWidth(t *testing.T) {
	ctx := context.Background()
	fmt.Printf("MEASURE sqlite width | rows | width | limit | from | median | best |\n")
	for _, c := range []struct{ total, width, limit int }{
		{15000, 1000, 1000}, {100000, 1000, 1000}, {100000, 32, 100}, {100000, 2, 100}, {100000, 2, 1000},
	} {
		s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), fmt.Sprintf("w-%d-%d.db", c.total, c.width)))
		coordtest.SeedConversations(t, s, "early", 3, 20)
		sid := fmt.Sprintf("sqw-%d-%d", c.total, c.width)
		seedPGWidth(t, s, sid, c.width, max(1, c.total/(c.width*5)))
		coordtest.SeedConversations(t, s, "late", 3, 20)
		all, err := s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		for _, from := range []int{50, len(all) / 2} {
			if from+c.limit > len(all) {
				continue
			}
			var ds []time.Duration
			for range 5 {
				t0 := time.Now()
				page, err := s.LedgerSince(ctx, sid, all[from].Pos, c.limit)
				ds = append(ds, time.Since(t0))
				require.NoError(t, err)
				require.Len(t, page, c.limit)
			}
			slices.Sort(ds)
			fmt.Printf("MEASURE sqlite width | %d | %d | %d | %d | %s | %s |\n", len(all), c.width, c.limit, from, ds[2], ds[0])
		}
	}
}
