package arbor_test

import (
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	codingmod "github.com/loaapp/arbor/module/coding"
	connmod "github.com/loaapp/arbor/module/connections"
	outmod "github.com/loaapp/arbor/module/outbound"
	qualitymod "github.com/loaapp/arbor/module/quality"
	schedmod "github.com/loaapp/arbor/module/schedules"
)

// TestEveryModuleLoopWaitsOnTheSeamTheTestsReplace is what the boundaries
// list cannot prove: that a node's module loops really arm their waits on
// arbor.WithCodingAfter and arbor.WithModuleAfter, the two seams arbortest
// gives a never-firing wait. A seam declared and never read leaves the loop on
// the wall's time beside the injected clock; here each loop's first wait
// reaches the recorder, or the test fails at its hang guard.
func TestEveryModuleLoopWaitsOnTheSeamTheTestsReplace(t *testing.T) {
	var mu sync.Mutex
	seen := map[time.Duration]bool{}
	asked := make(chan time.Duration, 1024)
	record := func(d time.Duration) <-chan time.Time {
		mu.Lock()
		first := !seen[d]
		seen[d] = true
		mu.Unlock()
		if first {
			asked <- d
		}
		return nil
	}
	arbortest.New(t, arbortest.WithArborOptions(arbor.WithCodingAfter(record), arbor.WithModuleAfter(record)))

	want := map[string]time.Duration{
		"coding watch":      codingmod.DefaultWatchEvery,
		"coding prune":      codingmod.DefaultPruneEvery,
		"schedules poll":    schedmod.DefaultPoll,
		"quality monitors":  qualitymod.DefaultMonitorPoll,
		"outbound delivery": outmod.DefaultPoll,
		"connections sweep": connmod.DefaultSweepEvery,
	}
	missing := map[time.Duration][]string{}
	for name, d := range want {
		missing[d] = append(missing[d], name)
	}
	guard := time.After(30 * time.Second)
	for len(missing) > 0 {
		select {
		case d := <-asked:
			delete(missing, d)
		case <-guard:
			t.Fatalf("these loops never armed their wait on the seam (still on the wall's time, or not run): %v", missing)
		}
	}
}
