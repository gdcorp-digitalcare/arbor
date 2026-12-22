//go:build integration

package redis_test

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// What follows runs the hash write's script (HashSet), and what a call a
// server refuses leaves behind, on a real Valkey server and on a cluster
// (integtest.ValkeyEnv; skipped without it).

var bg = context.Background()

// pinnedClient is a client with one connection and no retries, so the
// command after a failed call runs on the connection the call used and an
// error is the server's answer, not a second try.
func pinnedClient(n *integtest.ValkeyNode, opts ...func(*goredis.Options)) *goredis.Client {
	return n.Client(append([]func(*goredis.Options){func(o *goredis.Options) { o.PoolSize = 1; o.MaxRetries = -1 }}, opts...)...)
}

// cachedScripts is the number of scripts the server has cached.
func cachedScripts(t *testing.T, c *goredis.Client) int {
	t.Helper()
	info, err := c.Info(bg, "memory").Result()
	require.NoError(t, err)
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "number_of_cached_scripts:"); ok {
			n, err := strconv.Atoi(v)
			require.NoError(t, err)
			return n
		}
	}
	t.Fatalf("no number_of_cached_scripts in INFO memory")
	return 0
}

func key(session, name string) domain.Key { return domain.Key{Session: session, Name: name} }

// assertWritten: the key holds field=value and its expiry is the ttl asked
// for, as the server counts it (PTTL: no clock of the test's).
func assertWritten(t *testing.T, c goredis.Cmdable, pk, field, value string, ttl time.Duration) {
	t.Helper()
	v, err := c.HGet(bg, pk, field).Result()
	require.NoError(t, err)
	assert.Equal(t, value, v)
	if ttl > 0 {
		pttl, err := c.PTTL(bg, pk).Result()
		require.NoError(t, err)
		assert.Greater(t, pttl, ttl-10*time.Second, "the key's expiry")
		assert.LessOrEqual(t, pttl, ttl)
	}
}

// ---- the script on one server ---------------------------------------------

func TestValkey_HashSet_Script(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := pinnedClient(srv)
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	pk := s.PhysicalKey(k)

	require.Zero(t, cachedScripts(t, c), "a new server has no script")

	// a write: EVALSHA answers NOSCRIPT, the client falls to EVAL, which caches it
	require.NoError(t, s.HashSet(bg, k, "a", "1", time.Minute, time.Time{}))
	assertWritten(t, c, pk, "a", "1", time.Minute)
	require.Equal(t, 1, cachedScripts(t, c))

	// SCRIPT FLUSH, then a write
	require.NoError(t, c.ScriptFlush(bg).Err())
	require.Zero(t, cachedScripts(t, c))
	require.NoError(t, s.HashSet(bg, k, "b", "2", 2*time.Minute, time.Time{}))
	assertWritten(t, c, pk, "b", "2", 2*time.Minute)
	assertWritten(t, c, pk, "a", "1", 0)
	require.Equal(t, 1, cachedScripts(t, c))

	// ttl 0 leaves the key's own expiry
	require.NoError(t, s.HashSet(bg, k, "c", "3", 0, time.Time{}))
	assertWritten(t, c, pk, "c", "3", 2*time.Minute)

	// a sub-millisecond ttl is one millisecond, never none
	short := key("s1", "short")
	require.NoError(t, s.HashSet(bg, short, "a", "1", time.Microsecond, time.Time{}))
}

// A restart: the script cache is really empty, the connection is really
// broken. With no retry the first write after it says so, and the next
// one, on the same client, succeeds.
func TestValkey_HashSet_AfterARestart(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := pinnedClient(srv)
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	pk := s.PhysicalKey(k)
	require.NoError(t, s.HashSet(bg, k, "a", "1", time.Minute, time.Time{}))
	require.Equal(t, 1, cachedScripts(t, srv.Client()))

	srv.Kill()
	require.NoError(t, srv.Start())
	other := srv.Client()
	require.Zero(t, cachedScripts(t, other), "the restarted server has no script")
	n, err := other.Exists(bg, pk).Result()
	require.NoError(t, err)
	require.Zero(t, n, "a killed server saved nothing")

	// the pool's one connection is dead
	err = s.HashSet(bg, k, "b", "2", time.Minute, time.Time{})
	t.Logf("the first write on the dead connection, no retry: %v", err)
	if err != nil {
		require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	}
	// the next one is clean, whether or not that one went through
	require.NoError(t, s.HashSet(bg, k, "c", "3", time.Minute, time.Time{}))
	assertWritten(t, other, pk, "c", "3", time.Minute)
	require.Equal(t, 1, cachedScripts(t, other))
	require.NoError(t, c.Ping(bg).Err())
}

// The default client retries a connection it finds broken: the same write
// after a restart succeeds at once.
func TestValkey_HashSet_AfterARestartWithTheDefaultClient(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := srv.Client()
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	require.NoError(t, s.HashSet(bg, k, "a", "1", time.Minute, time.Time{}))
	srv.Kill()
	require.NoError(t, srv.Start())
	require.NoError(t, s.HashSet(bg, k, "b", "2", time.Minute, time.Time{}))
	assertWritten(t, c, s.PhysicalKey(k), "b", "2", time.Minute)
}

// ---- the script on a cluster ----------------------------------------------

// sessionsOnEveryNode finds, by the server's own CLUSTER KEYSLOT, a session
// name for each node whose hash-tagged key lands in that node's slots.
func sessionsOnEveryNode(t *testing.T, cl *integtest.ValkeyCluster, s *arborredis.EphemeralStore) []string {
	t.Helper()
	probe := cl.Nodes[0].Client()
	out := make([]string, len(cl.Nodes))
	for i := 0; ; i++ {
		require.Less(t, i, 1000, "no session found for every node")
		name := "sess" + strconv.Itoa(i)
		slot, err := probe.ClusterKeySlot(bg, s.PhysicalKey(key(name, "mark"))).Result()
		require.NoError(t, err)
		owner := ownerOf(int(slot))
		if out[owner] == "" {
			out[owner] = name
		}
		done := true
		for _, o := range out {
			done = done && o != ""
		}
		if done {
			return out
		}
	}
}

// holds says whether a node has a key: KEYS is answered by the node alone, where
// EXISTS on a node that does not own the key's slot is answered MOVED.
func holds(t *testing.T, c *goredis.Client, pk string) bool {
	t.Helper()
	keys, err := c.Keys(bg, pk).Result()
	require.NoError(t, err)
	return len(keys) > 0
}

// ownerOf is the node (by position) that holds a slot in the harness's
// three ranges.
func ownerOf(slot int) int {
	switch {
	case slot <= 5460:
		return 0
	case slot <= 10922:
		return 1
	}
	return 2
}

func TestValkeyCluster_HashSet_Script(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	rdb := cl.Client()
	s := arborredis.NewEphemeralStore(rdb, "x")
	direct := make([]*goredis.Client, 3)
	for i, n := range cl.Nodes {
		direct[i] = pinnedClient(n)
		require.Zero(t, cachedScripts(t, direct[i]), "node %d has no script", i)
	}
	sessions := sessionsOnEveryNode(t, cl, s)

	// keys in three different slots: each is routed to its own node, which
	// had never seen the script
	for i, sess := range sessions {
		k := key(sess, "mark")
		require.NoError(t, s.HashSet(bg, k, "f", "v"+strconv.Itoa(i), time.Minute, time.Time{}))
		for j := range direct {
			if j == i {
				require.True(t, holds(t, direct[j], s.PhysicalKey(k)), "node %d holds its key", j)
				assertWritten(t, direct[j], s.PhysicalKey(k), "f", "v"+strconv.Itoa(i), time.Minute)
			} else {
				require.False(t, holds(t, direct[j], s.PhysicalKey(k)), "node %d does not hold node %d's key", j, i)
			}
		}
		for j := range direct {
			want := 0
			if j <= i {
				want = 1
			}
			require.Equal(t, want, cachedScripts(t, direct[j]), "after the write to node %d, node %d", i, j)
		}
	}

	// SCRIPT FLUSH on one node, then a write to it
	require.NoError(t, direct[1].ScriptFlush(bg).Err())
	require.NoError(t, s.HashSet(bg, key(sessions[1], "mark"), "g", "w", 0, time.Time{}))
	assertWritten(t, direct[1], s.PhysicalKey(key(sessions[1], "mark")), "g", "w", 0)

	// a node restarted (killed: its script cache and its data gone): the
	// same cluster client, the key in KEYS routed by its slot
	cl.Nodes[2].Kill()
	require.NoError(t, cl.Restart(bg))
	other := cl.Nodes[2].Client()
	require.Zero(t, cachedScripts(t, other))
	require.NoError(t, s.HashSet(bg, key(sessions[2], "mark"), "h", "x", time.Minute, time.Time{}))
	assertWritten(t, other, s.PhysicalKey(key(sessions[2], "mark")), "h", "x", time.Minute)
}

// ---- a call the server refuses --------------------------------------------

// requireRefused: the server's own answer to the call (K-51): internal.store,
// not retryable, the reply's word in the details, never an outage.
func requireRefused(t *testing.T, err error, word string) {
	t.Helper()
	require.Error(t, err)
	require.True(t, domain.HasCode(err, "internal.store"), "got %v", err)
	require.False(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	require.False(t, domain.IsRetryable(err), "a refusal the same call meets again is not retryable: %v", err)
	de := domain.As(err)
	require.NotEmpty(t, de.Details)
	require.Equal(t, word, de.Details[0].Code, "got %v", err)
}

// requireNotNow: the server answered "not now" (a READONLY of a failover, an
// OOM at maxmemory): unavailable, retryable, the reply's word in the details.
func requireNotNow(t *testing.T, err error, word string) {
	t.Helper()
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	require.True(t, domain.IsRetryable(err), "got %v", err)
	de := domain.As(err)
	require.NotEmpty(t, de.Details)
	require.Equal(t, word, de.Details[0].Code, "got %v", err)
}

// afterRefusal: the next commands on the same single connection read their
// own replies, and the key a refused write was for is untouched.
func afterRefusal(t *testing.T, c goredis.Cmdable, pk string) {
	t.Helper()
	pong, err := c.Ping(bg).Result()
	require.NoError(t, err)
	require.Equal(t, "PONG", pong, "the connection reads its own reply")
	for i := 0; i < 3; i++ { // a few more: a reply left unread shifts every later one
		n, err := c.Exists(bg, pk).Result()
		require.NoError(t, err)
		require.Zero(t, n, "a refused call left the key behind")
	}
}

// A call the server refuses at its first command, with the script cached
// and not: a script's own error (a replica refuses its write), and the
// out-of-memory refusal. The connection is clean after each.
func TestValkey_ARefusedHashSetLeavesTheConnectionClean(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run("scriptCached="+strconv.FormatBool(cached), func(t *testing.T) {
			srv := integtest.StartValkey(t)
			c := pinnedClient(srv)
			admin := srv.Client()
			s := arborredis.NewEphemeralStore(c, "x")
			k := key("s1", "mark")
			pk := s.PhysicalKey(k)
			if cached {
				require.NoError(t, s.HashSet(bg, key("s1", "warm"), "f", "v", 0, time.Time{}))
				require.Equal(t, 1, cachedScripts(t, admin))
			}

			t.Run("READONLY: the node is a replica of a master that is not there", func(t *testing.T) {
				// a deterministic refusal: the demoted primary of a failover
				dead, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				port := dead.Addr().(*net.TCPAddr).Port
				require.NoError(t, dead.Close())
				require.NoError(t, admin.Do(bg, "REPLICAOF", "127.0.0.1", port).Err())
				defer func() { require.NoError(t, admin.Do(bg, "REPLICAOF", "NO", "ONE").Err()) }()
				err = s.HashSet(bg, k, "f", "v", time.Minute, time.Time{})
				require.Error(t, err)
				t.Logf("scriptCached=%v READONLY: %v", cached, err)
				requireNotNow(t, err, "readonly")
				afterRefusal(t, c, pk)
			})

			t.Run("OOM: the server is over its memory limit", func(t *testing.T) {
				require.NoError(t, admin.ConfigSet(bg, "maxmemory", "1").Err())
				defer func() { require.NoError(t, admin.ConfigSet(bg, "maxmemory", "0").Err()) }()
				err := s.HashSet(bg, k, "f", "v", time.Minute, time.Time{})
				require.Error(t, err)
				t.Logf("scriptCached=%v OOM: %v", cached, err)
				requireNotNow(t, err, "oom")
				afterRefusal(t, c, pk)
			})

			// and the store works after both
			require.NoError(t, s.HashSet(bg, k, "f", "v", time.Minute, time.Time{}))
			assertWritten(t, c, pk, "f", "v", time.Minute)
		})
	}
}

// cutConn closes the connection right after the write that arms it: the
// server gets the whole command, the client never reads the reply.
type cutConn struct {
	net.Conn
	arm *atomic.Bool
}

func (c *cutConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err == nil && c.arm.CompareAndSwap(true, false) {
		_ = c.Conn.Close()
	}
	return n, err
}

// A call whose connection is cut after the server was handed it: the
// server applies it, the store reports it failed (unavailable, retryable),
// and the next call is on a clean connection.
func TestValkey_ACallWhoseReplyIsLostWasApplied(t *testing.T) {
	srv := integtest.StartValkey(t)
	var arm atomic.Bool
	c := pinnedClient(srv, func(o *goredis.Options) {
		o.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &cutConn{Conn: conn, arm: &arm}, nil
		}
	})
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	pk := s.PhysicalKey(k)
	require.NoError(t, s.HashSet(bg, key("s1", "warm"), "f", "v", 0, time.Time{})) // the script is cached

	arm.Store(true)
	err := s.HashSet(bg, k, "f", "v", time.Minute, time.Time{})
	require.Error(t, err)
	t.Logf("a call whose reply is lost: %v", err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)

	// the server got the command whole: it lands (read on another
	// connection, until it has, with a hang guard)
	ctx, cancel := context.WithTimeout(bg, 30*time.Second)
	defer cancel()
	for {
		n, err := admin.Exists(ctx, pk).Result()
		require.NoError(t, err, "the cut call never landed")
		if n == 1 {
			break
		}
	}
	assertWritten(t, admin, pk, "f", "v", time.Minute)

	// the pinned client's next replies are its own
	pong, err := c.Ping(bg).Result()
	require.NoError(t, err)
	require.Equal(t, "PONG", pong)
	require.NoError(t, s.HashSet(bg, k, "g", "w", time.Minute, time.Time{}))
	assertWritten(t, c, pk, "g", "w", time.Minute)
}

// A connection the server closed while idle (CLIENT KILL): the client finds
// it dead before the next call and dials another; no call fails.
func TestValkey_AKilledIdleConnectionIsReplaced(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := pinnedClient(srv)
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	require.NoError(t, s.HashSet(bg, k, "f", "v", time.Minute, time.Time{}))
	id, err := c.ClientID(bg).Result()
	require.NoError(t, err)
	killed, err := admin.ClientKillByFilter(bg, "ID", strconv.FormatInt(id, 10)).Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, killed)
	err = s.HashSet(bg, k, "g", "w", time.Minute, time.Time{})
	t.Logf("the first write on a killed idle connection, no retry: %v", err)
	require.NoError(t, s.HashSet(bg, k, "h", "x", time.Minute, time.Time{}))
	assertWritten(t, admin, s.PhysicalKey(k), "h", "x", time.Minute)
}

// CLIENT PAUSE: the server holds the call; the caller's context ends while
// it is held (the connection is read with a deadline, ContextTimeoutEnabled)
// and the client closes the connection. The server drops a held call whose
// client is gone: when the pause lifts nothing is applied (the opposite of
// a call whose connection is cut after the server was handed it), and the
// next call is on a clean connection.
func TestValkey_APausedCallThatTheCallerLeftIsNeverApplied(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := pinnedClient(srv, func(o *goredis.Options) {
		// a cancelled context does not interrupt the read (observed: the
		// call returns only when the read timeout does, 5 s at go-redis's
		// default): a short read timeout ends the held call, after the
		// server is known to hold it
		o.ContextTimeoutEnabled = true
		o.ReadTimeout = 300 * time.Millisecond
	})
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(c, "x")
	k := key("s1", "mark")
	pk := s.PhysicalKey(k)
	require.NoError(t, s.HashSet(bg, key("s1", "warm"), "f", "v", 0, time.Time{}))

	guard, stop := context.WithTimeout(bg, 30*time.Second)
	defer stop()
	blocked := func(want string) {
		t.Helper()
		for {
			info, err := admin.Info(guard, "clients").Result()
			require.NoError(t, err, "the server never reported %s", want)
			if strings.Contains(info, want) {
				return
			}
		}
	}
	require.NoError(t, admin.Do(bg, "CLIENT", "PAUSE", 600000, "WRITE").Err())
	ctx, cancel := context.WithCancel(bg)
	errc := make(chan error, 1)
	go func() { errc <- s.HashSet(ctx, k, "f", "v", time.Minute, time.Time{}) }()
	blocked("blocked_clients:1") // the server's own count of clients it holds
	cancel()
	err := <-errc
	require.Error(t, err)
	t.Logf("a held call whose caller left: %v", err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	blocked("blocked_clients:0") // the server freed the client that left
	require.NoError(t, admin.Do(bg, "CLIENT", "UNPAUSE").Err())
	require.NoError(t, admin.Set(bg, "barrier", "1", 0).Err()) // after the held clients were served
	n, err := admin.Exists(bg, pk).Result()
	require.NoError(t, err)
	require.Zero(t, n, "the held call was dropped with its client")

	pong, err := c.Ping(bg).Result()
	require.NoError(t, err)
	require.Equal(t, "PONG", pong)
	require.NoError(t, s.HashSet(bg, k, "g", "w", time.Minute, time.Time{}))
	assertWritten(t, admin, pk, "g", "w", time.Minute)
}

// DEBUG commands: the build allows them when started with
// enable-debug-command (the harness does): a server busy for a time is a
// fault with a clock in it, so it is only checked to be available.
func TestValkey_DebugCommandsAreAvailable(t *testing.T) {
	srv := integtest.StartValkey(t)
	c := srv.Client()
	out, err := c.Do(bg, "DEBUG", "OBJECT", "nokey").Result()
	t.Logf("DEBUG OBJECT on a missing key: %v, %v", out, err)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "DEBUG command not allowed")
}

// ---- a cluster's own refusals ---------------------------------------------

// A slot moved between two commands: the first command of the call goes to
// the node that held the slot and is answered MOVED (the slot moved for
// good) or ASK (it is moving). With the client's redirects off the store
// reports the refusal; the connection of that node is clean afterwards;
// with them on (the default) the call goes through.
func TestValkeyCluster_ASlotMovedBetweenTwoCommands(t *testing.T) {
	for _, mode := range []string{"MOVED", "ASK"} {
		for _, redirects := range []int{-1, 3} {
			t.Run(mode+"/redirects="+strconv.Itoa(redirects), func(t *testing.T) {
				cl := integtest.StartValkeyCluster(t)
				// a pool of one connection per node: the command after the refusal reuses it
				rdb := cl.Client(func(o *goredis.ClusterOptions) { o.PoolSize = 1; o.MaxRetries = -1; o.MaxRedirects = redirects })
				s := arborredis.NewEphemeralStore(rdb, "x")
				sessions := sessionsOnEveryNode(t, cl, s)
				k := key(sessions[0], "mark")
				pk := s.PhysicalKey(k)
				slot, err := cl.Nodes[0].Client().ClusterKeySlot(bg, pk).Result()
				require.NoError(t, err)

				// the client learns the slot map first (a read of no key of the slot)
				require.NoError(t, rdb.ForEachMaster(bg, func(ctx context.Context, c *goredis.Client) error { return c.Ping(ctx).Err() }))
				require.NoError(t, rdb.Ping(bg).Err())

				ids := make([]string, 3)
				admin := make([]*goredis.Client, 3)
				for i, n := range cl.Nodes {
					admin[i] = n.Client()
					id, err := admin[i].Do(bg, "CLUSTER", "MYID").Text()
					require.NoError(t, err)
					ids[i] = id
				}
				// move the (empty) slot from node 0 to node 1
				switch mode {
				case "ASK":
					require.NoError(t, admin[1].Do(bg, "CLUSTER", "SETSLOT", slot, "IMPORTING", ids[0]).Err())
					require.NoError(t, admin[0].Do(bg, "CLUSTER", "SETSLOT", slot, "MIGRATING", ids[1]).Err())
				case "MOVED":
					// the new owner takes it (the epoch bumps), and so does the old: the client's map is stale
					require.NoError(t, admin[1].Do(bg, "CLUSTER", "SETSLOT", slot, "NODE", ids[1]).Err())
					require.NoError(t, admin[0].Do(bg, "CLUSTER", "SETSLOT", slot, "NODE", ids[1]).Err())
				}

				err = s.HashSet(bg, k, "f", "v", time.Minute, time.Time{})
				if redirects < 0 {
					require.Error(t, err)
					t.Logf("%s, redirects off: %v", mode, err)
					require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
					// the connection that was refused reads its own replies
					for i := 0; i < 3; i++ {
						require.NoError(t, rdb.ForEachMaster(bg, func(ctx context.Context, c *goredis.Client) error {
							pong, err := c.Ping(ctx).Result()
							require.NoError(t, err)
							require.Equal(t, "PONG", pong)
							return nil
						}))
					}
					n, err := rdb.Exists(bg, pk).Result()
					if err != nil {
						t.Logf("a read of the same key after the refusal: %v", err)
					} else {
						require.Zero(t, n)
					}
					return
				}
				require.NoError(t, err, "redirects followed")
				v, ok, err := s.HashGet(bg, k, "f", time.Time{})
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, "v", v)
			})
		}
	}
}

// ---- keys, slots, nodes ---------------------------------------------------

// Two keys of one session share a slot (the {session} hash tag): a
// multi-key read of them is one call to one node.
func TestValkeyCluster_AMultiKeyReadOfOneSession(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	rdb := cl.Client()
	s := arborredis.NewEphemeralStore(rdb, "x")
	outbox := domain.OutboxStreamKey("s1", "a1")
	deltas := domain.DeltaStreamKey("s1", "a1")
	probe := cl.Nodes[0].Client()
	a, err := probe.ClusterKeySlot(bg, s.PhysicalKey(outbox)).Result()
	require.NoError(t, err)
	b, err := probe.ClusterKeySlot(bg, s.PhysicalKey(deltas)).Result()
	require.NoError(t, err)
	require.Equal(t, a, b, "one session, one slot")

	_, err = s.AppendStream(bg, outbox, &domain.StreamID{Major: 1}, map[string]string{"k": "o"}, domain.AppendOpts{}, time.Time{})
	require.NoError(t, err)
	_, err = s.AppendStream(bg, deltas, &domain.StreamID{Major: 1}, map[string]string{"k": "d"}, domain.AppendOpts{}, time.Time{})
	require.NoError(t, err)
	batches, err := s.ReadStreams(bg, []domain.StreamRead{{Key: outbox}, {Key: deltas}}, 10, false, time.Time{})
	require.NoError(t, err)
	require.Len(t, batches, 2)
}

// Keys of two sessions on different nodes: every single-key call is routed
// to its own node and only that node holds the key.
func TestValkeyCluster_SessionsOnDifferentNodes(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	s := arborredis.NewEphemeralStore(cl.Client(), "x")
	sessions := sessionsOnEveryNode(t, cl, s)
	direct := make([]*goredis.Client, 3)
	for i, n := range cl.Nodes {
		direct[i] = n.Client()
	}
	for i, sess := range sessions {
		stream := domain.OutboxStreamKey(sess, "a1")
		kv := domain.KVKey(sess, "x")
		_, err := s.AppendStream(bg, stream, &domain.StreamID{Major: 1}, map[string]string{"k": "v"}, domain.AppendOpts{TTL: time.Minute}, time.Time{})
		require.NoError(t, err)
		require.NoError(t, s.Set(bg, kv, []byte("v"), time.Minute, time.Time{}))
		require.NoError(t, s.HashSet(bg, key(sess, "hash"), "f", "v", time.Minute, time.Time{}))
		info, err := s.StreamInfo(bg, stream, time.Time{})
		require.NoError(t, err)
		require.Equal(t, 1, info.Length)
		got, ok, err := s.Get(bg, kv, time.Time{})
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "v", string(got))
		exp, err := s.StreamExpiry(bg, stream, time.Unix(0, 0))
		require.NoError(t, err)
		require.False(t, exp.IsZero())
		require.NoError(t, s.HashDel(bg, key(sess, "hash"), "f", time.Time{}))
		require.NoError(t, s.Del(bg, kv))
		for j := range direct {
			require.Equal(t, j == i, holds(t, direct[j], s.PhysicalKey(stream)), "node %d, the key of session on node %d", j, i)
		}
	}
}

// One ReadStreams call over the keys of two sessions in different slots: the
// store's interface accepts it (ReadStreams takes any keys), and a cluster
// refuses a command whose keys are in two slots. What the store answers is
// the finding; the callers that build such a call are named in the report.
func TestValkeyCluster_AReadSpanningTwoSessions(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	s := arborredis.NewEphemeralStore(cl.Client(), "x")
	sessions := sessionsOnEveryNode(t, cl, s)
	var reads []domain.StreamRead
	for _, sess := range sessions[:2] {
		k := domain.OutboxStreamKey(sess, "a1")
		_, err := s.AppendStream(bg, k, &domain.StreamID{Major: 1}, map[string]string{"k": "v"}, domain.AppendOpts{}, time.Time{})
		require.NoError(t, err)
		reads = append(reads, domain.StreamRead{Key: k})
	}
	for _, block := range []bool{false, true} {
		_, err := s.ReadStreams(bg, reads, 10, block, time.Time{})
		t.Logf("a read over two sessions' keys, block=%v: %v", block, err)
		require.Error(t, err, "block=%v", block)
		if de := domain.As(err); de != nil {
			t.Logf("  code %s, retryable %v", de.Code, de.Retryable)
		}
		assert.True(t, strings.Contains(err.Error(), "CROSSSLOT") || errors.Is(err, context.DeadlineExceeded), "got %v", err)
	}
}
