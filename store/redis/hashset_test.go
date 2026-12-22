package redis_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// pinned is a store over a miniredis through a client with one connection,
// so the command after a refused call runs on the connection the call used.
func pinned(t *testing.T) (*arborredis.EphemeralStore, *goredis.Client, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr(), PoolSize: 1, MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	return arborredis.NewEphemeralStore(rdb, "arbor"), rdb, mr
}

// refuseFirst makes the server answer the first command of a hash write
// (MULTI, EVALSHA or EVAL: not the client's own HELLO and CLIENT SETINFO)
// with a LOADING error and every later one normally: the fault lifted
// between two commands of one write, as a restarted server does, with no
// timing.
func refuseFirst(mr *miniredis.Miniredis) {
	var done atomic.Bool
	mr.Server().SetPreHook(func(c *server.Peer, cmd string, _ ...string) bool {
		switch cmd {
		case "MULTI", "EVALSHA", "EVAL":
		default:
			return false
		}
		if done.CompareAndSwap(false, true) {
			c.WriteError("LOADING Redis is loading the dataset in memory (injected)")
			return true
		}
		return false
	})
}

// A hash write the server refuses at its first command leaves the pooled
// connection clean (the next command reads its own reply) and the key
// untouched: no fields, and no field without its expiry.
func TestHashSet_ARefusedCallLeavesTheConnectionAndTheKeyClean(t *testing.T) {
	ctx := context.Background()
	s, rdb, mr := pinned(t)
	key := domain.Key{Session: "s1", Name: "mark"}
	pk := s.PhysicalKey(key)

	refuseFirst(mr)
	err := s.HashSet(ctx, key, "f", "v", time.Minute, time.Time{})
	require.Error(t, err)
	require.True(t, domain.HasCode(err, "unavailable"), "got %v", err)

	// the same connection: its next replies are its own
	require.NoError(t, rdb.Ping(ctx).Err())
	n, err := rdb.Exists(ctx, pk).Result()
	require.NoError(t, err)
	require.Zero(t, n, "a refused call left fields behind")
	_, ok, err := s.HashGet(ctx, key, "f", time.Time{})
	require.NoError(t, err)
	require.False(t, ok)

	// and the store works after it
	require.NoError(t, s.HashSet(ctx, key, "f", "v", time.Minute, time.Time{}))
	v, ok, err := s.HashGet(ctx, key, "f", time.Time{})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "v", v)
	require.Equal(t, time.Minute, mr.TTL(pk))
}

// After a restart or failover the server's script cache is empty: the call
// still succeeds, its hash and expiry right, with and without a ttl.
func TestHashSet_SucceedsAfterTheScriptCacheIsFlushed(t *testing.T) {
	ctx := context.Background()
	s, rdb, mr := pinned(t)
	key := domain.Key{Session: "s1", Name: "mark"}
	pk := s.PhysicalKey(key)

	require.NoError(t, s.HashSet(ctx, key, "a", "1", time.Minute, time.Time{}))
	require.NoError(t, rdb.ScriptFlush(ctx).Err())

	require.NoError(t, s.HashSet(ctx, key, "b", "2", 2*time.Minute, time.Time{}))
	require.Equal(t, "1", mr.HGet(pk, "a"))
	require.Equal(t, "2", mr.HGet(pk, "b"))
	require.Equal(t, 2*time.Minute, mr.TTL(pk))

	// ttl <= 0 sets no expiry and leaves the key's own
	require.NoError(t, rdb.ScriptFlush(ctx).Err())
	require.NoError(t, s.HashSet(ctx, key, "c", "3", 0, time.Time{}))
	require.Equal(t, "3", mr.HGet(pk, "c"))
	require.Equal(t, 2*time.Minute, mr.TTL(pk))

	other := domain.Key{Session: "s1", Name: "plain"}
	require.NoError(t, s.HashSet(ctx, other, "x", "y", 0, time.Time{}))
	require.Zero(t, mr.TTL(s.PhysicalKey(other)))
}
