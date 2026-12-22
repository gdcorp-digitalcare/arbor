//go:build integration

package fleet_test

import (
	"context"
	"os"
	"testing"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

// The fleet's suites on a real Valkey server and on a cluster of three
// primaries (integtest.ValkeyEnv; skipped without it). The synthetic
// clock the suites keep is carried to the server by the clock bridge; the
// down switch is the server (every node) stopped and started again.

// target is one real deployment shape: the client, and what takes it down
// and brings it back.
type target struct {
	rdb  goredis.UniversalClient
	down func(down bool)
}

func failFast(o *goredis.Options)               { o.MaxRetries = -1; o.DialerRetries = 1 }
func failFastCluster(o *goredis.ClusterOptions) { o.MaxRetries = -1; o.DialerRetries = 1 }

func single(t *testing.T) func() target {
	srv := integtest.StartValkey(t)
	rdb := srv.Client(failFast)
	return func() target {
		return target{rdb: rdb, down: func(down bool) {
			if down {
				srv.Shutdown()
			} else {
				require.NoError(t, srv.Start())
			}
		}}
	}
}

func cluster(t *testing.T) func() target {
	cl := integtest.StartValkeyCluster(t)
	rdb := cl.Client(failFastCluster)
	return func() target {
		return target{rdb: rdb, down: func(down bool) {
			if down {
				cl.Shutdown()
			} else {
				require.NoError(t, cl.Restart(context.Background()))
			}
		}}
	}
}

func runTraces(t *testing.T, mk func() target) {
	build := func(t *testing.T) telemetrytest.TraceStore {
		tg := mk()
		f := &failOnce{EphemeralStore: integtest.NewValkeyStore(t, tg.rdb, bridged())}
		clock := memory.NewClock(telemetrytest.T0())
		s := fleet.NewTraces(f, clock, 0)
		return telemetrytest.TraceStore{Reader: s, Writer: s, Down: tg.down, FailNext: f.arm, FailNextMark: f.armMark, Advance: clock.Advance}
	}
	telemetrytest.RunTraces(t, build)
	telemetrytest.RunTraceFilter(t, build)
	telemetrytest.RunBound(t, build, telemetrytest.Bound{Traces: fleet.MaxIndexEntries, SpansPerTrace: 2, Logs: fleet.MaxLogEntries, ForgetsByAge: true})
}

func runIndexTrim(t *testing.T, mk func() target) {
	telemetrytest.RunSessionIndexTrim(t, func(t *testing.T) telemetrytest.TraceStore {
		tg := mk()
		s := fleet.NewTraces(integtest.NewValkeyStore(t, tg.rdb, bridged()), memory.NewClock(telemetrytest.T0()), 0)
		return telemetrytest.TraceStore{Reader: s, Writer: s, Down: tg.down}
	}, fleet.MaxIndexEntries)
}

func runSeries(t *testing.T, mk func() target) {
	telemetrytest.RunSeries(t, func(t *testing.T) telemetrytest.SeriesStore {
		tg := mk()
		f := &failOnce{EphemeralStore: integtest.NewValkeyStore(t, tg.rdb, bridged())}
		s := fleet.NewSeries(f, memory.NewClock(telemetrytest.T0()), telemetrytest.SeriesNode)
		return telemetrytest.SeriesStore{Reader: s, Writer: s, Down: tg.down, FailNext: f.arm}
	})
}

// bridged is false only when ARBOR_VALKEY_UNBRIDGED=1: the suites then run
// on the server with no clock bridge, which is how their cases were
// classified (the ones that pass as they are).
func bridged() bool { return os.Getenv("ARBOR_VALKEY_UNBRIDGED") != "1" }

var _ domain.EphemeralStore = (*failOnce)(nil)

func TestTraces_ValkeyContract(t *testing.T)                { runTraces(t, single(t)) }
func TestSeries_ValkeyContract(t *testing.T)                { runSeries(t, single(t)) }
func TestTraces_ValkeyClusterContract(t *testing.T)         { runTraces(t, cluster(t)) }
func TestSeries_ValkeyClusterContract(t *testing.T)         { runSeries(t, cluster(t)) }
func TestTraces_ValkeySessionIndexTrim(t *testing.T)        { runIndexTrim(t, single(t)) }
func TestTraces_ValkeyClusterSessionIndexTrim(t *testing.T) { runIndexTrim(t, cluster(t)) }
