//go:build integration

package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The real path, end to end: a Postgres-backed node with the store's own
// clock (WithRealStoreClock, the root's choice, storeClockFor) reads the
// server's clock_timestamp() at its renewal tick and reports the offset,
// small, with no warning. The harness's default follows the injected clock
// instead; this test is where the root's real wiring is read through a
// node. The injected clock starts one renewal interval behind the wall
// clock and is moved exactly one interval, so at the tick it stands at the
// wall time the test began: the offset is the real time the test took to
// get there. The lease TTL is long (5 min: the warning at T/24 = 12.5 s) so
// a loaded runner's seconds are no skew.
func TestAPostgresNodeReadsTheServersClock(t *testing.T) {
	const leaseTTL = 5 * time.Minute
	coord, err := postgres.NewCoordinationStore(context.Background(), integtest.NewPool(t, pgAdminURL))
	require.NoError(t, err)
	n := arbortest.New(t,
		arbortest.WithRealStoreClock(),
		arbortest.WithFakeRuntimeTimers(),
		arbortest.WithStart(time.Now().Add(-leaseTTL/3)),
		arbortest.WithConfig(func(c *arbor.Config) { c.LeaseTTL = leaseTTL }),
		arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	require.True(t, n.RuntimeTimers.Await(3, 10*time.Second), "the node's loops arm")
	require.Nil(t, n.App.Node.Reflection().ClockOffsetMS, "nothing read before the first tick")

	n.Clock.Advance(leaseTTL / 3)
	n.RuntimeTimers.Fire()
	// the tick runs on the node's loop: its reflection is read on a ticker,
	// under a hang guard, until the offset shows
	var off *int64
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	guard := time.After(10 * time.Second)
	for off == nil {
		select {
		case <-tick.C:
			off = n.App.Node.Reflection().ClockOffsetMS
		case <-guard:
			t.Fatal("the renewal tick never read the store's clock")
		}
	}
	require.NotNil(t, off, "the renewal tick read the server's clock: the root handed the runtime the store's own")
	d := time.Duration(*off) * time.Millisecond
	assert.Less(t, d.Abs(), leaseTTL/24, "small: the real time the test took, %s", d)
	assert.Positive(t, d, "the server's clock moved on while the injected clock stood: a clock that followed the node's would read zero")
	t.Logf("offset read: %s", d)
}
