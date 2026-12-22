//go:build integration

package redis_test

import (
	"context"
	"os"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
)

// The ephemeral store's contract on a real Valkey server
// (integtest.ValkeyEnv; skipped without it). One server per test function,
// a prefix per case; the synthetic now the suite passes is carried to the
// server by integtest.ValkeyClockBridge.
//
// The store is built as the node builds it, two clients: a commands' pool of
// two connections, below ephemeraltest.BlockedReaders, and a readers' pool of
// sixteen, above it, so the suite's case about readers and commands (a
// command is served while that many reads are parked) can only pass if a
// blocking read takes its connection from the readers' pool.
func TestValkey_EphemeralContract(t *testing.T) {
	srv := integtest.StartValkey(t)
	commands := srv.Client(commandsPoolOf(2))
	readers := srv.Client(readersPoolOf(16))
	admin := srv.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return integtest.NewValkeyStoreWithReaders(t, commands, readers, admin)
	})
}

func commandsPoolOf(n int) func(*goredis.Options) {
	return func(o *goredis.Options) { o.PoolSize = n; o.MaxRetries = -1 }
}

func readersPoolOf(n int) func(*goredis.Options) {
	return func(o *goredis.Options) { o.PoolSize = n; o.MaxRetries = -1 }
}

// The same on a cluster of three primaries on loopback, through the
// cluster client.
// A cluster client's pool is one a node; a session's keys share one slot, so
// the suite's readers and commands meet on one node's pools, two and sixteen.
func TestValkeyCluster_EphemeralContract(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	commands := cl.Client(func(o *goredis.ClusterOptions) { o.PoolSize = 2; o.MaxRetries = -1 })
	readers := cl.Client(func(o *goredis.ClusterOptions) { o.PoolSize = 16; o.MaxRetries = -1 })
	admin := cl.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return integtest.NewValkeyStoreWithReaders(t, commands, readers, admin)
	})
}

// ARBOR_VALKEY_UNBRIDGED=1 runs the suite with no clock bridge: the
// classification's first step (which cases pass on a real server as they
// are). Skipped otherwise; with it set, failures are the point.
func TestValkey_EphemeralContractWithoutTheClockBridge(t *testing.T) {
	if os.Getenv("ARBOR_VALKEY_UNBRIDGED") != "1" {
		t.Skip("ARBOR_VALKEY_UNBRIDGED=1 runs the suite on a real server with no clock bridge, to classify its cases")
	}
	srv := integtest.StartValkey(t)
	rdb := srv.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return integtest.NewValkeyStore(t, rdb, false)
	})
}

func TestValkeyCluster_EphemeralContractWithoutTheClockBridge(t *testing.T) {
	if os.Getenv("ARBOR_VALKEY_UNBRIDGED") != "1" {
		t.Skip("ARBOR_VALKEY_UNBRIDGED=1 runs the suite on a real cluster with no clock bridge, to classify its cases")
	}
	cl := integtest.StartValkeyCluster(t)
	rdb := cl.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return integtest.NewValkeyStore(t, rdb, false)
	})
}

// failFast makes a client give up on a refused connection at once. With
// go-redis's defaults (3 retries, 5 dial attempts a connection) a call to a
// server that is down takes about a second and a half, and the fault suite's
// fourteen calls about twenty seconds.
func failFast(o *goredis.Options) { o.MaxRetries = -1; o.DialerRetries = 1 }

func failFastCluster(o *goredis.ClusterOptions) { o.MaxRetries = -1; o.DialerRetries = 1 }

// The fault suite needs a switch that takes the store down and back. A real
// server has no SetError: the switch is the server stopped (SHUTDOWN SAVE,
// connection refused for every call) and started again from the same
// directory (what it held is loaded back).
func TestValkey_Faults(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		srv := integtest.StartValkey(t)
		s := integtest.NewValkeyStore(t, srv.Client(failFast), true)
		return s, func(down bool) {
			if down {
				srv.Shutdown()
				return
			}
			require.NoError(t, srv.Start())
		}
	})
}

// The same on a cluster: all three primaries stopped, then started again
// and waited for until the cluster is ok.
func TestValkeyCluster_Faults(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		cl := integtest.StartValkeyCluster(t)
		s := integtest.NewValkeyStore(t, cl.Client(failFastCluster), true)
		return s, func(down bool) {
			if down {
				cl.Shutdown()
				return
			}
			require.NoError(t, cl.Restart(context.Background()))
		}
	})
}

// The harness's own times, logged (go test -v): a server from start to
// ready, a restart, a cluster from start to converged (and the rounds of
// reads the wait took), a cluster restarted.
func TestValkey_StartTimes(t *testing.T) {
	integtest.RequireValkey(t)
	t0 := time.Now()
	srv := integtest.StartValkey(t)
	t.Logf("one server, start to ready: %v", time.Since(t0))
	srv.Shutdown()
	t0 = time.Now()
	require.NoError(t, srv.Start())
	t.Logf("one server, restart to ready: %v", time.Since(t0))

	t0 = time.Now()
	cl := integtest.StartValkeyCluster(t)
	t.Logf("three-node cluster, start to converged: %v (%d rounds of reads)", time.Since(t0), cl.Polls)
	cl.Shutdown()
	t0 = time.Now()
	require.NoError(t, cl.Restart(context.Background()))
	t.Logf("three-node cluster, restart to converged: %v (%d rounds of reads)", time.Since(t0), cl.Polls)
}
