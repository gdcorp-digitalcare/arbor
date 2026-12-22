//go:build integration

package arbor

import (
	"context"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// The node's Redis client (external.go: openRedis) against a real Valkey
// server and a three-primary cluster (integtest.ValkeyEnv; skipped without
// it): what the node's own client does where go-redis's defaults did
// something else (ST-16 step 2). The tests reach the connection through
// openRedisVia's dialer, which counts the dials and cuts a connection.

const redisHangGuard = 30 * time.Second

// rdial counts the connections the client dials and can cut one right after
// the command is written to it: the server has the whole command, the
// client never reads the reply.
type rdial struct {
	dials atomic.Int64
	cut   atomic.Bool
	// hold swallows the next write instead of sending it: the server never
	// sees the command, so its reply never comes and the caller waits on
	// the socket as it would on a server that holds the command. held is
	// closed when a write was swallowed.
	hold     atomic.Bool
	held     chan struct{}
	heldOnce sync.Once
}

type cutAfterWrite struct {
	net.Conn
	d *rdial
}

func (c *cutAfterWrite) Write(b []byte) (int, error) {
	if c.d.hold.Load() {
		c.d.heldOnce.Do(func() { close(c.d.held) })
		return len(b), nil
	}
	n, err := c.Conn.Write(b)
	if err == nil && c.d.cut.CompareAndSwap(true, false) {
		_ = c.Conn.Close()
	}
	return n, err
}

func (d *rdial) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.dials.Add(1)
	conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &cutAfterWrite{Conn: conn, d: d}, nil
}

func openForTest(t *testing.T, addr string, d *rdial) *arborredis.EphemeralStore {
	t.Helper()
	var dial func(context.Context, string, string) (net.Conn, error)
	if d != nil {
		dial = d.dial
	}
	s, closer, err := openRedisVia(context.Background(), addr, dial)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closer() })
	es, ok := s.(*arborredis.EphemeralStore)
	require.True(t, ok, "the node's store is %T", s)
	return es
}

func entries(t *testing.T, admin goredis.Cmdable, pk string) int64 {
	t.Helper()
	n, err := admin.XLen(context.Background(), pk).Result()
	require.NoError(t, err)
	return n
}

// K-53: a write whose reply is lost is not sent again by the client. The
// automatic-id append is the one a second send would double.
func TestRedisClient_ALostReplyIsNotSentAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   *domain.StreamID
	}{
		{"automatic id", nil},
		{"explicit id", &domain.StreamID{Major: 5000, Minor: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := integtest.StartValkey(t)
			admin := srv.Client()
			d := &rdial{held: make(chan struct{})}
			s := openForTest(t, srv.Addr(), d)
			k := domain.Key{Session: "s1", Name: "live"}
			pk := s.PhysicalKey(k)

			d.cut.Store(true)
			now := time.UnixMilli(1000)
			_, err := s.AppendStream(context.Background(), k, tc.id, map[string]string{"a": "1"}, domain.AppendOpts{}, now)
			t.Logf("%s, the connection cut after the write: err=%v", tc.name, err)

			// the cut write landed (the server had it whole): wait for it, bounded
			ctx, cancel := context.WithTimeout(context.Background(), redisHangGuard)
			defer cancel()
			for entries(t, admin, pk) == 0 {
				require.NoError(t, ctx.Err(), "the cut append never landed")
			}
			n := entries(t, admin, pk)
			t.Logf("%s: %d entries in the stream", tc.name, n)
			assert.EqualValues(t, 1, n, "the append was applied once")
			if err != nil {
				assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
			}
		})
	}
}

// K-52a: a server that is down is refused after one dial attempt.
func TestRedisClient_ADownServerIsRefusedAfterOneDial(t *testing.T) {
	srv := integtest.StartValkey(t)
	d := &rdial{held: make(chan struct{})}
	s := openForTest(t, srv.Addr(), d)
	k := domain.Key{Session: "s1", Name: "mark"}
	ctx := context.Background()
	require.NoError(t, s.Set(ctx, k, []byte("v"), time.Minute, time.Time{}))
	srv.Shutdown()

	// the pooled connection is dead: this call finds it out
	_, _, err := s.Get(ctx, k, time.Time{})
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)

	// the pool is empty: this call dials
	d.dials.Store(0)
	t0 := time.Now()
	_, _, err = s.Get(ctx, k, time.Time{})
	took := time.Since(t0)
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	t.Logf("a call to a stopped server: %d dial attempts, %v (a figure, not an assertion): %v", d.dials.Load(), took, err)
	assert.EqualValues(t, 1, d.dials.Load(), "dial attempts for one call")
}

// K-52b: a caller's cancelled context ends a blocking read. The store reads
// in slices of 250 ms and looks at its context between them, so a read
// parked on a healthy server ends within a slice of the cancel. A read the
// server does not answer (its reply never comes) waits on the socket, which
// a bare cancel does not interrupt: the client's own bound is the one that
// ends it.
func TestRedisClient_ACancelledContextEndsABlockingRead(t *testing.T) {
	type res struct {
		b   []domain.StreamBatch
		err error
	}
	k := domain.Key{Session: "s1", Name: "live"}
	run := func(t *testing.T, d *rdial, s *arborredis.EphemeralStore, parked func()) (time.Duration, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		out := make(chan res, 1)
		go func() {
			b, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, true, time.Time{})
			out <- res{b, err}
		}()
		parked()
		t0 := time.Now()
		cancel()
		select {
		case r := <-out:
			return time.Since(t0), r.err
		case <-time.After(redisHangGuard):
			t.Fatalf("the cancelled read did not return within %v", redisHangGuard)
		}
		return 0, nil
	}
	t.Run("parked on a healthy server", func(t *testing.T) {
		srv := integtest.StartValkey(t)
		admin := srv.Client()
		s := openForTest(t, srv.Addr(), nil)
		took, err := run(t, nil, s, func() {
			ctx, cancel := context.WithTimeout(context.Background(), redisHangGuard)
			defer cancel()
			for {
				info, err := admin.Info(ctx, "clients").Result()
				require.NoError(t, err, "the read never parked on the server")
				if strings.Contains(info, "blocked_clients:1") {
					return
				}
			}
		})
		t.Logf("cancel to return: %v (a figure), err=%v", took, err)
	})
	t.Run("a reply that never comes", func(t *testing.T) {
		srv := integtest.StartValkey(t)
		d := &rdial{held: make(chan struct{})}
		s := openForTest(t, srv.Addr(), d)
		d.hold.Store(true)
		took, err := run(t, d, s, func() {
			select {
			case <-d.held:
			case <-time.After(redisHangGuard):
				t.Fatal("the read never reached the socket")
			}
		})
		t.Logf("cancel to return: %v (a figure), err=%v", took, err)
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	})
}

// ownerOfSlot is the harness's node (by position) holding a slot: three ranges.
func ownerOfSlot(slot int) int {
	switch {
	case slot <= 5460:
		return 0
	case slot <= 10922:
		return 1
	}
	return 2
}

// sessionsOnEveryShard finds, with CLUSTER KEYSLOT, one session whose keys
// live on each of the three nodes.
func sessionsOnEveryShard(t *testing.T, cl *integtest.ValkeyCluster, s *arborredis.EphemeralStore) []string {
	t.Helper()
	probe := cl.Nodes[0].Client()
	out := make([]string, 3)
	for i := 0; i < 1000; i++ {
		name := "sess" + strconv.Itoa(i)
		slot, err := probe.ClusterKeySlot(context.Background(), s.PhysicalKey(domain.Key{Session: name, Name: "live"})).Result()
		require.NoError(t, err)
		if o := ownerOfSlot(int(slot)); out[o] == "" {
			out[o] = name
		}
		if out[0] != "" && out[1] != "" && out[2] != "" {
			return out
		}
	}
	t.Fatalf("no session found for every node")
	return nil
}

// K-49: given the address of ONE node of a cluster, the node finds out by
// asking the server that it is a cluster, and reaches every shard.
func TestRedisClient_AClusterIsFoundByAskingTheServer(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	s := openForTest(t, cl.Nodes[0].Addr(), nil)
	ctx := context.Background()
	for i, name := range sessionsOnEveryShard(t, cl, s) {
		k := domain.Key{Session: name, Name: "live"}
		id, err := s.AppendStream(ctx, k, nil, map[string]string{"a": "1"}, domain.AppendOpts{}, time.UnixMilli(1000))
		require.NoError(t, err, "a write to shard %d (session %s)", i, name)
		b, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, false, time.Time{})
		require.NoError(t, err, "a read on shard %d", i)
		require.Len(t, b, 1)
		require.Equal(t, id, b[0].Entries[0].ID)
		require.NoError(t, s.Set(ctx, domain.Key{Session: name, Name: "mark"}, []byte("v"), time.Minute, time.Time{}), "a set on shard %d", i)
	}
}

// A plain server keeps the single-node client; several comma-separated seeds
// of a cluster are accepted.
func TestRedisClient_PlainServerAndSeeds(t *testing.T) {
	srv := integtest.StartValkey(t)
	s := openForTest(t, srv.Addr(), nil)
	require.NoError(t, s.Set(context.Background(), domain.Key{Session: "s", Name: "m"}, []byte("v"), time.Minute, time.Time{}))

	cl := integtest.StartValkeyCluster(t)
	c := openForTest(t, strings.Join(cl.Addrs(), ", "), nil)
	for _, name := range sessionsOnEveryShard(t, cl, c) {
		require.NoError(t, c.Set(context.Background(), domain.Key{Session: name, Name: "m"}, []byte("v"), time.Minute, time.Time{}))
	}
}

// The ephemeral contract suite through the client the node builds, on a
// cluster of three primaries (the clock bridge carries the suite's synthetic
// time to the server; the node's own store, not one built by the test, is
// what the suite runs on).
func TestRedisClient_ClusterContractThroughTheNodesClient(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	admin := cl.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		// the node's store has one prefix: each case starts from empty shards
		require.NoError(t, admin.ForEachMaster(context.Background(), func(ctx context.Context, c *goredis.Client) error {
			return c.FlushAll(ctx).Err()
		}))
		return integtest.NewValkeyBridge(openForTest(t, cl.Nodes[0].Addr(), nil), admin)
	})
}

// K-53 on a cluster: the cluster client has a retry loop of its own
// (ClusterClient.process: MOVED and ASK, and a network error tried again on
// the same node, then another), apart from MaxRetries. A write whose reply
// is lost must not be sent again there either.
func TestRedisClient_ALostReplyIsNotSentAgainOnACluster(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   *domain.StreamID
	}{
		{"automatic id", nil},
		{"explicit id", &domain.StreamID{Major: 5000, Minor: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cl := integtest.StartValkeyCluster(t)
			d := &rdial{held: make(chan struct{})}
			s := openForTest(t, cl.Nodes[0].Addr(), d)
			ctx := context.Background()
			// a session on node 1, not the node the client was given
			session := sessionsOnEveryShard(t, cl, s)[1]
			k := domain.Key{Session: session, Name: "live"}
			pk := s.PhysicalKey(k)
			require.NoError(t, s.Set(ctx, domain.Key{Session: session, Name: "warm"}, []byte("v"), time.Minute, time.Time{})) // slots loaded, a connection to node 1
			admin := cl.Nodes[1].Client()

			d.cut.Store(true)
			_, err := s.AppendStream(ctx, k, tc.id, map[string]string{"a": "1"}, domain.AppendOpts{}, time.UnixMilli(1000))
			t.Logf("%s on a cluster, the connection cut after the write: err=%v", tc.name, err)

			gctx, cancel := context.WithTimeout(ctx, redisHangGuard)
			defer cancel()
			for entries(t, admin, pk) == 0 {
				require.NoError(t, gctx.Err(), "the cut append never landed")
			}
			n := entries(t, admin, pk)
			t.Logf("%s on a cluster: %d entries in the stream", tc.name, n)
			assert.EqualValues(t, 1, n, "the append was applied once")
			if err != nil {
				assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
			}
		})
	}
}

// A node of a cluster that is down is refused after one dial there too.
func TestRedisClient_ADownNodeOfAClusterIsRefusedAfterOneDial(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	d := &rdial{held: make(chan struct{})}
	s := openForTest(t, cl.Nodes[0].Addr(), d)
	ctx := context.Background()
	session := sessionsOnEveryShard(t, cl, s)[1]
	k := domain.Key{Session: session, Name: "mark"}
	require.NoError(t, s.Set(ctx, k, []byte("v"), time.Minute, time.Time{}))
	cl.Nodes[1].Shutdown()

	_, _, err := s.Get(ctx, k, time.Time{}) // the pooled connection is dead
	require.Error(t, err)
	d.dials.Store(0)
	t0 := time.Now()
	_, _, err = s.Get(ctx, k, time.Time{})
	t.Logf("a call to a stopped node of a cluster: %d dial attempts, %v (a figure): %v", d.dials.Load(), time.Since(t0), err)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.EqualValues(t, 1, d.dials.Load(), "dial attempts for one call")
}

// A slot that moved between two commands: the node's client still follows
// MOVED and ASK though it never sends a command again after a network error,
// and the write lands once. The last case is the alternative that was not
// taken (MaxRedirects -1 in a client the test builds), measured: the
// redirect is not followed, one call fails and the next is routed right.
func TestRedisClient_ASlotMovedBetweenTwoCommands(t *testing.T) {
	for _, mode := range []string{"MOVED", "ASK"} {
		t.Run(mode, func(t *testing.T) {
			cl := integtest.StartValkeyCluster(t)
			s := openForTest(t, cl.Nodes[0].Addr(), nil)
			ctx := context.Background()
			sessions := sessionsOnEveryShard(t, cl, s)
			k := domain.Key{Session: sessions[0], Name: "live"}
			pk := s.PhysicalKey(k)
			slot, err := cl.Nodes[0].Client().ClusterKeySlot(ctx, pk).Result()
			require.NoError(t, err)
			// the client learns the slot map first
			require.NoError(t, s.Set(ctx, domain.Key{Session: sessions[1], Name: "warm"}, []byte("v"), time.Minute, time.Time{}))

			ids := make([]string, 3)
			admin := make([]*goredis.Client, 3)
			for i, n := range cl.Nodes {
				admin[i] = n.Client()
				ids[i], err = admin[i].Do(ctx, "CLUSTER", "MYID").Text()
				require.NoError(t, err)
			}
			if mode == "ASK" {
				require.NoError(t, admin[1].Do(ctx, "CLUSTER", "SETSLOT", slot, "IMPORTING", ids[0]).Err())
				require.NoError(t, admin[0].Do(ctx, "CLUSTER", "SETSLOT", slot, "MIGRATING", ids[1]).Err())
			} else {
				require.NoError(t, admin[1].Do(ctx, "CLUSTER", "SETSLOT", slot, "NODE", ids[1]).Err())
				require.NoError(t, admin[0].Do(ctx, "CLUSTER", "SETSLOT", slot, "NODE", ids[1]).Err())
			}
			_, err = s.AppendStream(ctx, k, nil, map[string]string{"a": "1"}, domain.AppendOpts{}, time.UnixMilli(1000))
			require.NoError(t, err, "%s followed", mode)
			n, err := s.StreamInfo(ctx, k, time.Time{})
			require.NoError(t, err)
			assert.EqualValues(t, 1, n.Length, "one entry")

			if mode != "MOVED" {
				return
			}
			// the alternative: a client with redirects off, over the same cluster, a slot moved again
			alt := cl.Client(func(o *goredis.ClusterOptions) { o.MaxRetries = -1; o.MaxRedirects = -1 })
			as := arborredis.NewEphemeralStore(alt, "arbor")
			require.NoError(t, as.Set(ctx, domain.Key{Session: sessions[1], Name: "warm"}, []byte("v"), time.Minute, time.Time{}))
			k2 := domain.Key{Session: sessions[2], Name: "mark"}
			slot2, err := admin[0].ClusterKeySlot(ctx, as.PhysicalKey(k2)).Result()
			require.NoError(t, err)
			require.NoError(t, admin[0].Do(ctx, "CLUSTER", "SETSLOT", slot2, "NODE", ids[0]).Err()) // node 2 owns it: hand it to node 0
			require.NoError(t, admin[2].Do(ctx, "CLUSTER", "SETSLOT", slot2, "NODE", ids[0]).Err())
			var fails int
			var first error
			for i := 0; i < 3; i++ {
				if err := as.Set(ctx, k2, []byte("v"), time.Minute, time.Time{}); err != nil {
					fails++
					if first == nil {
						first = err
					}
				}
			}
			t.Logf("MaxRedirects -1, a slot that moved: %d of 3 calls failed, the first with: %v", fails, first)
		})
	}
}

// The node's constructor yields a store with two pools of the configured
// sizes (external.go: openRedisPools; --redis-readers reaches it through
// Config.RedisReaders and OpenStores), on a single server and on a cluster
// (a cluster client's pool is one a server node), the commands' pool at
// ten a CPU unless given and the readers' at DefaultRedisReaders unless
// given; a blocking read holds a connection of the readers' pool.
func TestRedisClient_TwoPoolsOfTheConfiguredSizes(t *testing.T) {
	cases := []struct {
		name string
		addr func(t *testing.T) string
	}{
		{"single server", func(t *testing.T) string { return integtest.StartValkey(t).Addr() }},
		{"cluster", func(t *testing.T) string { return strings.Join(integtest.StartValkeyCluster(t).Addrs(), ",") }},
	}
	sizes := func(t *testing.T, s domain.EphemeralStore) (commands, readers arborredis.PoolStat) {
		t.Helper()
		es, ok := s.(*arborredis.EphemeralStore)
		require.True(t, ok, "the node's store is %T", s)
		ps := es.PoolStats()
		require.Len(t, ps, 2, "two pools")
		require.Equal(t, arborredis.PoolCommands, ps[0].Pool)
		require.Equal(t, arborredis.PoolReaders, ps[1].Pool)
		return ps[0], ps[1]
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := tc.addr(t)
			given, closer, err := openRedisPools(context.Background(), addr, redisPools{Commands: 6, Readers: 11}, nil)
			require.NoError(t, err)
			defer func() { _ = closer() }()
			c, r := sizes(t, given)
			assert.Equal(t, 6, c.Size)
			assert.Equal(t, 11, r.Size)

			def, closeDef, err := openRedis(context.Background(), addr)
			require.NoError(t, err)
			defer func() { _ = closeDef() }()
			c, r = sizes(t, def)
			assert.Equal(t, redisCommandsPoolPerCPU*runtime.GOMAXPROCS(0), c.Size, "ten a CPU")
			assert.Equal(t, DefaultRedisReaders, r.Size)

			// --redis-readers: Config.RedisReaders through OpenStores
			st, err := OpenStores(context.Background(), Config{Store: "memory", Ephemeral: "redis:" + addr, RedisReaders: 9})
			require.NoError(t, err)
			defer func() { _ = st.Close(context.Background()) }()
			c, r = sizes(t, st.Ephemeral)
			assert.Equal(t, 9, r.Size, "the flag's value is the readers' pool")
			assert.Equal(t, redisCommandsPoolPerCPU*runtime.GOMAXPROCS(0), c.Size)

			// a blocking read holds a connection of the readers' pool, not the commands'
			rctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			key := domain.OutboxStreamKey("s-pools", "a1")
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = given.ReadStreams(rctx, []domain.StreamRead{{Key: key}}, 10, true, ephemeraltest.T0())
			}()
			ctx, stop := context.WithTimeout(context.Background(), redisHangGuard)
			defer stop()
			es := given.(*arborredis.EphemeralStore)
			for es.PoolStats()[1].Stats.TotalConns == 0 {
				require.NoError(t, ctx.Err(), "the blocking read never took a connection of the readers' pool")
			}
			assert.Zero(t, es.PoolStats()[0].Stats.TotalConns-es.PoolStats()[0].Stats.IdleConns, "the commands' pool has no connection in use: the read is not on it")
			cancel()
			<-done
		})
	}
}

// A negative readers' pool is refused at the node's boot.
func TestRedisClient_ANegativeReadersPoolIsRefused(t *testing.T) {
	srv := integtest.StartValkey(t)
	_, err := OpenStores(context.Background(), Config{Store: "memory", Ephemeral: "redis:" + srv.Addr(), RedisReaders: -1})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "got %v", err)
}

// A node on a Redis ephemeral store reflects its two pools: after a sample
// the connections and idle gauges and the waits and timeouts counters are
// there for each pool of redis.pool, commands and readers.
func TestRedisClient_TheNodeReflectsBothPools(t *testing.T) {
	srv := integtest.StartValkey(t)
	ctx := context.Background()
	a, err := New(ctx, Config{Secret: "test", NodeID: "n1", Behavior: "script", Auth: "jwt", Store: "memory", Ephemeral: "redis:" + srv.Addr(), RedisReaders: 5})
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(ctx); _ = a.Telemetry.Shutdown(ctx) })
	m := a.Telemetry.Instruments().WithNode("n1")
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	require.NoError(t, m.Sample(ctx, now))
	seen := map[string]map[string]bool{}
	for _, w := range m.Window(now.Add(-time.Second)) {
		if p := w.Attributes["redis.pool"]; p != "" {
			if seen[p] == nil {
				seen[p] = map[string]bool{}
			}
			seen[p][w.Name] = true
		}
	}
	for _, pool := range []string{"commands", "readers"} {
		for _, name := range []string{"arbor.redis.pool.connections", "arbor.redis.pool.idle", "arbor.redis.pool.waits", "arbor.redis.pool.timeouts"} {
			assert.True(t, seen[pool][name], "%s of the %s pool after a sample (saw %v)", name, pool, seen)
		}
	}
}
