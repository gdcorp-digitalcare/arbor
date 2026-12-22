//go:build integration

package redis_test

import (
	"context"
	"net"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// What a real server answers a call with, and what the store makes of it
// (K-51): the server's own refusals are internal.store and not retryable,
// the ones that say "not now" and the server not being there are unavailable
// and retryable. Each class here is one a real Valkey can be made to give.

func requireNotReady(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	require.True(t, domain.IsRetryable(err), "got %v", err)
}

// WRONGTYPE: a string where the store expects a stream, a hash or a value
// of its own kind. Every kind of call refuses it, reads and writes.
func TestValkey_WRONGTYPE(t *testing.T) {
	srv := integtest.StartValkey(t)
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "wt")
	k := key("s1", "x")
	require.NoError(t, admin.Set(bg, s.PhysicalKey(k), "a string", 0).Err())
	t0 := time.Unix(10, 0)

	_, err := s.AppendStream(bg, k, &domain.StreamID{Major: 1}, map[string]string{"a": "b"}, domain.AppendOpts{}, t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{}, t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.ReadStreams(bg, []domain.StreamRead{{Key: k}}, 10, false, t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.ReadStreams(bg, []domain.StreamRead{{Key: k}}, 10, true, t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.ReadStreams(bg, []domain.StreamRead{{Key: k, Tail: true}}, 10, false, t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.StreamInfo(bg, k, t0)
	requireRefused(t, err, "wrongtype")
	err = s.HashSet(bg, k, "f", "v", time.Minute, t0) // inside the script
	t.Logf("HashSet on a string, from inside the script: %v", err)
	requireRefused(t, err, "wrongtype")
	_, _, err = s.HashGet(bg, k, "f", t0)
	requireRefused(t, err, "wrongtype")
	_, err = s.HashGetAll(bg, k, t0)
	requireRefused(t, err, "wrongtype")
	requireRefused(t, s.HashDel(bg, k, "f", t0), "wrongtype")
	// a hash where a value is expected
	h := key("s1", "h")
	require.NoError(t, s.HashSet(bg, h, "f", "v", 0, t0))
	_, _, err = s.Get(bg, h, t0)
	requireRefused(t, err, "wrongtype")
}

// A reply that is a plain ERR: an explicit stream id the server will not take
// (not the "equal or smaller" the store knows as the stream's fence).
func TestValkey_AnERRReply(t *testing.T) {
	srv := integtest.StartValkey(t)
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "er")
	_, err := s.AppendStream(bg, key("s1", "x"), &domain.StreamID{}, map[string]string{"a": "b"}, domain.AppendOpts{}, time.Unix(10, 0))
	t.Logf("XADD 0-0: %v", err)
	requireRefused(t, err, "err")
	// and the fence is still its own code
	_, err = s.AppendStream(bg, key("s1", "x"), &domain.StreamID{Major: 5}, map[string]string{"a": "b"}, domain.AppendOpts{}, time.Unix(10, 0))
	require.NoError(t, err)
	_, err = s.AppendStream(bg, key("s1", "x"), &domain.StreamID{Major: 5}, map[string]string{"a": "b"}, domain.AppendOpts{}, time.Unix(10, 0))
	require.True(t, domain.HasCode(err, domain.CodeStreamID), "got %v", err)
	require.False(t, domain.HasCode(err, "internal"))
}

// OOM: the server is at maxmemory (noeviction): its writes are refused and
// its reads are not.
func TestValkey_OOM(t *testing.T) {
	srv := integtest.StartValkey(t)
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "oom")
	k := key("s1", "x")
	t0 := time.Unix(10, 0)
	require.NoError(t, s.Set(bg, k, []byte("v"), 0, t0))
	require.NoError(t, admin.ConfigSet(bg, "maxmemory", "1").Err())
	defer func() { require.NoError(t, admin.ConfigSet(bg, "maxmemory", "0").Err()) }()

	requireNotNow(t, s.Set(bg, k, []byte("w"), 0, t0), "oom")
	_, err := s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{}, t0)
	requireNotNow(t, err, "oom")
	requireNotNow(t, s.HashSet(bg, key("s1", "h"), "f", "v", 0, t0), "oom")
	v, ok, err := s.Get(bg, k, t0)
	require.NoError(t, err, "a read of a server at maxmemory is served")
	require.True(t, ok)
	require.Equal(t, "v", string(v), "the refused write changed nothing")
}

// READONLY: a write sent to a replica. Its reads are served.
func TestValkey_READONLY(t *testing.T) {
	srv := integtest.StartValkey(t)
	admin := srv.Client()
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "ro")
	k := key("s1", "x")
	t0 := time.Unix(10, 0)
	require.NoError(t, s.Set(bg, k, []byte("v"), 0, t0))
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := dead.Addr().(*net.TCPAddr).Port
	require.NoError(t, dead.Close())
	require.NoError(t, admin.Do(bg, "REPLICAOF", "127.0.0.1", port).Err())
	defer func() { require.NoError(t, admin.Do(bg, "REPLICAOF", "NO", "ONE").Err()) }()

	requireNotNow(t, s.Set(bg, k, []byte("w"), 0, t0), "readonly")
	requireNotNow(t, s.Del(bg, k), "readonly")
	_, err = s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{}, t0)
	requireNotNow(t, err, "readonly")
	requireNotNow(t, s.HashSet(bg, key("s1", "h"), "f", "v", 0, t0), "readonly")
	requireNotNow(t, s.HashDel(bg, key("s1", "h"), "f", t0), "readonly")
	v, ok, err := s.Get(bg, k, t0)
	require.NoError(t, err, "a replica serves reads")
	require.True(t, ok)
	require.Equal(t, "v", string(v))
}

// NOPERM, NOAUTH and WRONGPASS: the credentials or the permissions are
// wrong, and a retry meets them again.
func TestValkey_Credentials(t *testing.T) {
	srv := integtest.StartValkey(t)
	root := srv.Client()
	require.NoError(t, root.Do(bg, "ACL", "SETUSER", "limited", "on", ">pw", "~*", "&*", "+@all", "-set").Err())
	as := func(user, pass string) *arborredis.EphemeralStore {
		c := srv.Client(failFast, func(o *goredis.Options) { o.Username, o.Password = user, pass })
		return arborredis.NewEphemeralStore(c, "cr")
	}
	t0 := time.Unix(10, 0)
	k := key("s1", "x")

	// NOPERM: a user that may not run SET
	lim := as("limited", "pw")
	err := lim.Set(bg, k, []byte("v"), 0, t0)
	t.Logf("NOPERM: %v", err)
	requireRefused(t, err, "noperm")
	_, _, err = lim.Get(bg, k, t0)
	require.NoError(t, err, "what the user may run it runs")

	// WRONGPASS: a user that does not exist, or a wrong password
	_, _, err = as("limited", "wrong").Get(bg, k, t0)
	t.Logf("WRONGPASS: %v", err)
	requireRefused(t, err, "wrongpass")

	// NOAUTH: a server that wants a password and a client with none
	require.NoError(t, root.ConfigSet(bg, "requirepass", "secret").Err())
	_, _, err = as("", "").Get(bg, k, t0)
	t.Logf("NOAUTH: %v", err)
	require.Error(t, err)
	require.True(t, domain.HasCode(err, "internal.store"), "got %v", err)
	require.False(t, domain.IsRetryable(err), "got %v", err)
	de := domain.As(err)
	require.NotEmpty(t, de.Details)
	require.Contains(t, []string{"noauth", "wrongpass"}, de.Details[0].Code, "got %v", err)
}

// BUSY: a script holds the server (past busy-reply-threshold every other
// command is answered BUSY until the script ends or is killed): unavailable,
// retryable, because it ends.
func TestValkey_BUSY(t *testing.T) {
	srv := integtest.StartValkey(t)
	admin := srv.Client()
	require.NoError(t, admin.ConfigSet(bg, "busy-reply-threshold", "10").Err())
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "busy")
	k := key("s1", "x")
	t0 := time.Unix(10, 0)

	spin := srv.Client()
	ended := make(chan error, 1)
	go func() { ended <- spin.Eval(bg, "while true do end", nil).Err() }()
	guard, stop := context.WithTimeout(bg, 30*time.Second)
	defer stop()
	for { // the script is running once the server answers BUSY
		_, _, err := s.Get(guard, k, t0)
		if err != nil {
			t.Logf("BUSY: %v", err)
			requireNotReady(t, err)
			require.Contains(t, err.Error(), "BUSY")
			break
		}
		require.NoError(t, guard.Err(), "the script never held the server")
	}
	requireNotReady(t, s.Set(bg, k, []byte("v"), 0, t0))
	_, err := s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{}, t0)
	requireNotReady(t, err)
	require.NoError(t, admin.Do(bg, "SCRIPT", "KILL").Err())
	<-ended
	require.NoError(t, s.Set(bg, k, []byte("v"), 0, t0), "the server is back once the script is gone")
}

// The server not there and a connection cut under the call: still an
// outage, unavailable and retryable.
func TestValkey_ADownServerAndACutConnectionAreUnavailable(t *testing.T) {
	srv := integtest.StartValkey(t)
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "down")
	k := key("s1", "x")
	t0 := time.Unix(10, 0)
	require.NoError(t, s.Set(bg, k, []byte("v"), 0, t0))
	srv.Kill()
	_, _, err := s.Get(bg, k, t0) // the pooled connection is dead
	requireNotReady(t, err)
	_, _, err = s.Get(bg, k, t0) // the dial is refused
	requireNotReady(t, err)
	requireNotReady(t, s.Set(bg, k, []byte("v"), 0, t0))
	_, err = s.ReadStreams(bg, []domain.StreamRead{{Key: k}}, 10, true, t0)
	requireNotReady(t, err)
}

// The shared suite's refusals, on a real server: the ACL of the default user
// is taken away (every command refused: NOPERM) and given back, by an admin
// user the harness made first.
func TestValkey_Refusals(t *testing.T) {
	ephemeraltest.RunRefusals(t, func(t *testing.T) (domain.EphemeralStore, func(bool), func(bool)) {
		srv := integtest.StartValkey(t)
		root := srv.Client()
		require.NoError(t, root.Do(bg, "ACL", "SETUSER", "admin", "on", ">adm", "~*", "&*", "+@all").Err())
		admin := srv.Client(func(o *goredis.Options) { o.Username, o.Password = "admin", "adm" })
		require.NoError(t, admin.Ping(bg).Err())
		s := integtest.NewValkeyStore(t, srv.Client(failFast), true)
		refuse := func(on bool) {
			rule := "+@all"
			if on {
				rule = "-@all"
			}
			require.NoError(t, admin.Do(bg, "ACL", "SETUSER", "default", rule).Err())
		}
		return s, refuse, func(down bool) {
			if down {
				srv.Shutdown()
				return
			}
			require.NoError(t, srv.Start())
		}
	})
}

// ---- a cluster ------------------------------------------------------------

// CROSSSLOT: one read over the keys of two sessions in two slots is refused
// by the server, a refusal the same call meets again (K-51; the outbound
// module's wait is where such a call is made, K-54).
func TestValkeyCluster_CROSSSLOT(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	s := arborredis.NewEphemeralStore(cl.Client(failFastCluster), "cs")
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
		requireRefused(t, err, "crossslot")
	}
}

// MOVED reaching a client that is not a cluster client: the cluster will
// send it away again for ever, so the store's own refusal; the same MOVED
// reaching a cluster client that was told not to follow (redirects off) is a
// map that is stale, unavailable (valkey_script_integration_test.go,
// TestValkeyCluster_ASlotMovedBetweenTwoCommands).
func TestValkeyCluster_AMovedKeyAtASingleNodeClient(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	probe := arborredis.NewEphemeralStore(cl.Client(failFastCluster), "mv")
	sessions := sessionsOnEveryNode(t, cl, probe)
	// a single-node client of node 0, and a key of node 2
	s := arborredis.NewEphemeralStore(cl.Nodes[0].Client(failFast), "mv")
	k := key(sessions[2], "x")
	err := s.Set(bg, k, []byte("v"), 0, time.Time{})
	t.Logf("a key of another node, at a single-node client: %v", err)
	requireRefused(t, err, "moved")
	_, _, err = s.Get(bg, k, time.Time{})
	requireRefused(t, err, "moved")
	// a key of its own node is served
	require.NoError(t, s.Set(bg, key(sessions[0], "x"), []byte("v"), 0, time.Time{}))
}
