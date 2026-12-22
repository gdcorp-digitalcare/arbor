//go:build integration

package redis_test

import (
	"context"
	"io"
	"net"
	"sync"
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

// A blocking read ends when its caller leaves (within one slice on a server
// that answers) and, when the server holds the reply (a connection cut with
// its socket left open, CLIENT PAUSE), at a bound of the store's own
// (K-52): arborredis.BlockedReadBound, a slice and two seconds, where
// go-redis's own rule is the block plus ten seconds. No test here asserts a
// duration: the first counts the commands the store sends after the cancel,
// the second reads the deadlines the store gave the socket and orders the
// call's return before the server is let go.

// countXReads counts the XREADs a client sends.
type countXReads struct{ n atomic.Int64 }

func (c *countXReads) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (c *countXReads) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if cmd.Name() == "xread" {
			c.n.Add(1)
		}
		return next(ctx, cmd)
	}
}
func (c *countXReads) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

// A read parked on a server that answers, its caller leaves: the slice in
// flight ends at its BLOCK and the store sends no other: the XREADs sent
// after the cancel are none, or the one that was already on its way.
func TestValkey_ACancelledBlockingReadSendsNoSliceAfterIt(t *testing.T) {
	srv := integtest.StartValkey(t)
	readers := srv.Client(readersPoolOf(4), func(o *goredis.Options) { o.ContextTimeoutEnabled = true })
	count := &countXReads{}
	readers.AddHook(count)
	admin := srv.Client()
	store := arborredis.NewEphemeralStoreWithReaders(srv.Client(commandsPoolOf(2)), readers, "cancel")
	bridge := integtest.NewValkeyBridge(store, admin).(interface {
		domain.EphemeralStore
		ReadersWaiting([]domain.Key) <-chan struct{}
	})
	k := domain.OutboxStreamKey("s1", "a1")

	ctx, cancel := context.WithCancel(bg)
	done := make(chan error, 1)
	var got []domain.StreamBatch
	go func() {
		var err error
		got, err = store.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, true, time.Time{})
		done <- err
	}()
	select {
	case <-bridge.ReadersWaiting([]domain.Key{k}):
	case <-time.After(30 * time.Second):
		t.Fatal("the read did not park")
	}
	before := count.n.Load()
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "a caller that left is not an error")
		require.Empty(t, got)
	case <-time.After(30 * time.Second):
		t.Fatal("the read did not end after its caller left")
	}
	assert.LessOrEqual(t, count.n.Load(), before+1, "no slice was started after the cancel but the one on its way")
	assert.GreaterOrEqual(t, count.n.Load(), int64(1))
}

// ---- a server that holds the reply ----------------------------------------

// proxy forwards a server's connections and, once muted, stops forwarding
// what the server sends while keeping every socket open: a cut that leaves
// the socket open, as a held reply looks to the client.
type proxy struct {
	ln    net.Listener
	to    string
	muted atomic.Bool
	wg    sync.WaitGroup
}

func startProxy(t *testing.T, to string) *proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &proxy{ln: ln, to: to}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", to)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.wg.Add(2)
			go func() { defer p.wg.Done(); _, _ = io.Copy(s, c); _ = s.Close() }()
			go func() {
				defer p.wg.Done()
				buf := make([]byte, 4096)
				for {
					n, err := s.Read(buf)
					if n > 0 && !p.muted.Load() {
						if _, werr := c.Write(buf[:n]); werr != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				_ = c.Close()
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); p.wg.Wait() })
	return p
}

// spyDialer counts dials and, once armed, records the longest deadline a
// read of its connections was given (as time from the moment it was set) and
// closes sent at the first write after it.
type spyDialer struct {
	dials   atomic.Int64
	armed   atomic.Bool
	longest atomic.Int64 // nanoseconds
	sentOne sync.Once
	sent    chan struct{}
}

func (d *spyDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.dials.Add(1)
	var nd net.Dialer
	c, err := nd.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &spyConn{Conn: c, d: d}, nil
}

type spyConn struct {
	net.Conn
	d *spyDialer
}

func (c *spyConn) SetReadDeadline(t time.Time) error {
	if c.d.armed.Load() && !t.IsZero() {
		rem := int64(time.Until(t))
		for {
			cur := c.d.longest.Load()
			if rem <= cur || c.d.longest.CompareAndSwap(cur, rem) {
				break
			}
		}
	}
	return c.Conn.SetReadDeadline(t)
}

func (c *spyConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if c.d.armed.Load() {
		c.d.sentOne.Do(func() { close(c.d.sent) })
	}
	return n, err
}

// A reply the server never sends: with the caller still there the store
// gives the call up at its bound and says unavailable (never the ten seconds
// go-redis would wait), with the caller gone it ends the same, at the bound; both
// leave the connection discarded and the next call on a new one.
func TestValkey_AHeldBlockingReadEndsAtTheBound(t *testing.T) {
	for _, tc := range []struct {
		name         string
		callerLeaves bool
	}{{"the caller stays", false}, {"the caller leaves", true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := integtest.StartValkey(t)
			p := startProxy(t, srv.Addr())
			spy := &spyDialer{sent: make(chan struct{})}
			readers := goredis.NewClient(&goredis.Options{Addr: p.ln.Addr().String(), PoolSize: 2, MaxRetries: -1, DialerRetries: 1,
				ContextTimeoutEnabled: true, Dialer: spy.dial})
			t.Cleanup(func() { _ = readers.Close() })
			store := arborredis.NewEphemeralStoreWithReaders(srv.Client(commandsPoolOf(2)), readers, "held")
			k := domain.OutboxStreamKey("s1", "a1")

			// a warm connection in the readers' pool, then the server goes mute on it
			require.NoError(t, readers.Ping(bg).Err())
			dialsBefore := spy.dials.Load()
			p.muted.Store(true)
			spy.armed.Store(true)

			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := store.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, true, time.Time{})
				done <- err
			}()
			select {
			case <-spy.sent: // the server has the command and will not answer it
			case <-time.After(30 * time.Second):
				t.Fatal("the read was never sent")
			}
			if tc.callerLeaves {
				cancel()
			}
			var err2 error
			select {
			case err2 = <-done:
			case <-time.After(60 * time.Second): // a hang guard, not the bound
				t.Fatal("the read did not end with the server holding its reply")
			}
			// it ended with the server still mute: the proxy is let go only now
			require.True(t, p.muted.Load())
			// a read the client could not finish is unavailable whoever has left
			// (a read parked on a healthy server whose caller leaves ends with
			// nothing, as it always did)
			require.Error(t, err2)
			t.Logf("a held read, caller leaves=%v: %v", tc.callerLeaves, err2)
			assert.True(t, domain.HasCode(err2, domain.CodeUnavailable), "got %v", err2)
			assert.True(t, domain.IsRetryable(err2))
			if !tc.callerLeaves {
				assert.NoError(t, ctx.Err(), "it was the bound that ended the call, not the caller")
			}
			// the deadline the store gave the socket: at most the bound
			longest := time.Duration(spy.longest.Load())
			t.Logf("the longest deadline given to a read of the held connection: %v (the bound %v)", longest, arborredis.BlockedReadBound)
			assert.LessOrEqual(t, longest, arborredis.BlockedReadBound, "no read was given longer than the bound")
			assert.Greater(t, longest, 250*time.Millisecond, "the read had a deadline of its own")

			// the connection went with it: the pool holds none, and the next call dials
			spy.armed.Store(false)
			p.muted.Store(false)
			assert.Zero(t, readers.PoolStats().TotalConns, "the connection that timed out was closed, not returned")
			require.NoError(t, readers.Ping(bg).Err())
			assert.EqualValues(t, dialsBefore+1, spy.dials.Load(), "one new connection after the held one")
			assert.EqualValues(t, 1, readers.PoolStats().TotalConns)
		})
	}
}

// The same with a real server's own hold: CLIENT PAUSE ... ALL (nothing is
// answered, an unpause included, so it is never lifted: the test ends with
// the server). The call ends at the bound with the server still paused.
func TestValkey_ABlockingReadOnAPausedServerEndsAtTheBound(t *testing.T) {
	srv := integtest.StartValkey(t)
	spy := &spyDialer{sent: make(chan struct{})}
	readers := srv.Client(func(o *goredis.Options) {
		o.PoolSize, o.MaxRetries, o.ContextTimeoutEnabled, o.Dialer = 2, -1, true, spy.dial
	})
	store := arborredis.NewEphemeralStoreWithReaders(srv.Client(commandsPoolOf(2)), readers, "paused")
	k := domain.OutboxStreamKey("s1", "a1")
	require.NoError(t, readers.Ping(bg).Err())
	require.NoError(t, srv.Client().Do(bg, "CLIENT", "PAUSE", 600000, "ALL").Err())
	spy.armed.Store(true)

	_, err := store.ReadStreams(bg, []domain.StreamRead{{Key: k}}, 10, true, time.Time{})
	require.Error(t, err)
	t.Logf("a read on a paused server: %v", err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.True(t, domain.IsRetryable(err))
	longest := time.Duration(spy.longest.Load())
	assert.LessOrEqual(t, longest, arborredis.BlockedReadBound)
	assert.Greater(t, longest, 250*time.Millisecond)
	assert.Zero(t, readers.PoolStats().TotalConns, "the connection was discarded")
}
