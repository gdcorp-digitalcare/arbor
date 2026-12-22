//go:build measure

package usecase

import (
	"runtime"
	"slices"
	"testing"
	"time"
)

// TestMeasureTheColdFoldTime: the walk's fold of the long ledger from the
// first row, with the Ledger rows' fold (keptBook), three times each: the
// fold's time a row, which the counting the estimate does as activities
// settle is part of.
func TestMeasureTheColdFoldTime(t *testing.T) {
	for _, n := range []int{10_000, 100_000} {
		in := longLedger(t, n)
		r := in.opsRead(in.agents, in.stuck, in.now)
		var ds []time.Duration
		for i := 0; i < 3; i++ {
			t0 := time.Now()
			e := keptBook(r, in.rows)
			ds = append(ds, time.Since(t0))
			runtime.KeepAlive(e)
		}
		slices.Sort(ds)
		t.Logf("COLD rows=%d: %v %v %v (%.2f us a row at the median)", len(in.rows), ds[0], ds[1], ds[2], float64(ds[1].Microseconds())/float64(len(in.rows)))
	}
}
