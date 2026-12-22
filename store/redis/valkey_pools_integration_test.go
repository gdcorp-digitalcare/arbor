//go:build integration

package redis_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// The commands' pool is asserted by counting (go-redis's PoolStats): with
// a pool of two connections and ephemeraltest.BlockedReaders reads parked
// on the server, the appends and gets of a node never waited for a
// connection (WaitCount) and never gave up (Timeouts); the same store built
// over ONE client, with the same two connections, did wait.
const appendsWhileParked = 40

func parkReaders(t *testing.T, s domain.EphemeralStore, n int) (keys []domain.Key, stop func()) {
	t.Helper()
	rctx, cancel := context.WithCancel(context.Background())
	for i := 0; i < n; i++ {
		k := domain.OutboxStreamKey("s-pools", fmt.Sprintf("r%d", i))
		keys = append(keys, k)
		go func() {
			_, _ = s.ReadStreams(rctx, []domain.StreamRead{{Key: k}}, 10, true, ephemeraltest.T0())
		}()
	}
	return keys, cancel
}

func appendsAndGets(t *testing.T, s domain.EphemeralStore, m int) {
	t.Helper()
	ctx := context.Background()
	other := domain.OutboxStreamKey("s-pools", "other")
	kv := domain.KVKey("s-pools", "kv")
	for i := 0; i < m; i++ {
		_, err := s.AppendStream(ctx, other, nil, map[string]string{"n": fmt.Sprint(i)}, domain.AppendOpts{}, ephemeraltest.T0())
		require.NoError(t, err, "append %d", i)
		_, ok, err := s.Get(ctx, kv, ephemeraltest.T0())
		require.NoError(t, err, "get %d", i)
		require.False(t, ok)
	}
}

func TestValkey_CommandsNeverWaitBehindReaders(t *testing.T) {
	srv := integtest.StartValkey(t)
	commands := srv.Client(commandsPoolOf(2))
	readers := srv.Client(readersPoolOf(16))
	admin := srv.Client()
	store := arborredis.NewEphemeralStoreWithReaders(commands, readers, "pools2")
	bridge := integtest.NewValkeyBridge(store, admin).(interface {
		domain.EphemeralStore
		ReadersWaiting([]domain.Key) <-chan struct{}
	})

	keys, stop := parkReaders(t, store, ephemeraltest.BlockedReaders)
	defer stop()
	select {
	case <-bridge.ReadersWaiting(keys):
	case <-time.After(30 * time.Second):
		t.Fatal("the readers did not all park")
	}
	appendsAndGets(t, store, appendsWhileParked)

	st := commands.PoolStats()
	assert.Zero(t, st.WaitCount, "no command waited for a connection of the commands' pool")
	assert.Zero(t, st.Timeouts, "no command gave up waiting")
	rs := readers.PoolStats()
	assert.GreaterOrEqual(t, int(rs.TotalConns), ephemeraltest.BlockedReaders, "the readers hold their connections in their own pool")
}

// Today's shape, built in the test: one client of two connections for the
// commands and the readers alike. Its readers wait for a connection (the
// pool is smaller than they are), and so does everything else. The appends
// start only once the server holds two of the readers, the pool's two
// connections: started sooner, a fast moment let them through before any
// reader had a connection, and nothing waited (integration run 44663471314).
func TestValkey_OnePoolMakesCommandsWaitBehindReaders(t *testing.T) {
	srv := integtest.StartValkey(t)
	one := srv.Client(commandsPoolOf(2), func(o *goredis.Options) { o.PoolTimeout = 30 * time.Second })
	store := arborredis.NewEphemeralStore(one, "pools1")
	bridge := integtest.NewValkeyBridge(store, srv.Client()).(interface {
		ReadersWaiting([]domain.Key) <-chan struct{}
	})

	keys, stop := parkReaders(t, store, ephemeraltest.BlockedReaders)
	defer stop()
	select {
	case <-bridge.ReadersWaiting(keys[:2]): // the pool's two connections, each held by a parked reader
	case <-time.After(30 * time.Second):
		t.Fatal("two readers did not park")
	}
	appendsAndGets(t, store, 5)

	st := one.PoolStats()
	assert.NotZero(t, st.WaitCount, "with one pool, readers and commands waited for the two connections (wait count %d, timeouts %d)", st.WaitCount, st.Timeouts)
	t.Logf("one pool of 2, %d readers, 5 appends and 5 gets: WaitCount %d, Timeouts %d, WaitDuration %v", ephemeraltest.BlockedReaders, st.WaitCount, st.Timeouts, time.Duration(st.WaitDurationNs))
}

// What a wait past the pool's timeout does (go-redis gives up after
// PoolTimeout and returns an error): the store maps it to unavailable, which
// is retryable, and the pool counts it in Timeouts. This is what every
// command did, before the readers had a pool of their own, when the tails
// held every connection of the one pool; the callers' answers to that error
// are theirs (runtime deltaSink.append drops the delta, deliver leaves the
// entry to the sweeper, the fleet breaker's read fails open, a tail's read
// ends its stream). Built here with ONE client of one connection, held by a
// blocked pop, and a short PoolTimeout, the shape that reaches the timeout;
// no duration is asserted.
func TestValkey_APoolTimeoutIsUnavailableAndCounted(t *testing.T) {
	srv := integtest.StartValkey(t)
	one := srv.Client(commandsPoolOf(1), func(o *goredis.Options) { o.PoolTimeout = 20 * time.Millisecond })
	admin := srv.Client()
	store := arborredis.NewEphemeralStore(one, "timeout")
	bridge := integtest.NewValkeyBridge(store, admin).(interface {
		domain.EphemeralStore
		ReadersWaiting([]domain.Key) <-chan struct{}
	})
	// a blocked list pop holds the pool's one connection until it is
	// cancelled, with no slice that gives it back, as a reader never lets go
	// of a connection for good
	hold, release := context.WithCancel(context.Background())
	defer release()
	go func() { _ = one.BLPop(hold, 0, "never").Err() }()
	select {
	case <-bridge.ReadersWaiting([]domain.Key{{}}):
	case <-time.After(30 * time.Second):
		t.Fatal("the reader did not park")
	}
	ctx := context.Background()
	_, err := store.AppendStream(ctx, domain.OutboxStreamKey("s-pools", "other"), nil, map[string]string{"a": "1"}, domain.AppendOpts{}, ephemeraltest.T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "connection pool timeout")
	_, _, err = store.Get(ctx, domain.KVKey("s-pools", "kv"), ephemeraltest.T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.GreaterOrEqual(t, int(one.PoolStats().Timeouts), 2)
}
