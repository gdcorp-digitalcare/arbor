package integtest

import (
	"context"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Proxy is an in-process TCP proxy in front of a Postgres server that can
// be told to go silent, as a connection does when its peer is gone with no
// FIN or RST (K-64): the connections open when Silence is called go on
// reading from their client and from the server, and discard it all; none
// is ever closed, so the client's read blocks and its write succeeds. A
// connection made afterwards is forwarded as before.
type Proxy struct {
	ln       net.Listener
	upstream string

	mu    sync.Mutex
	conns []*proxyConn
	hit   chan struct{}
	once  sync.Once
}

type proxyConn struct {
	client, server net.Conn
	silent         atomic.Bool
}

// NewProxy listens on loopback and forwards to the server pool is on; it is
// closed when the test ends.
func NewProxy(t testing.TB, pool *pgxpool.Pool) *Proxy {
	t.Helper()
	cc := pool.Config().ConnConfig
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &Proxy{ln: ln, upstream: net.JoinHostPort(cc.Host, strconv.Itoa(int(cc.Port))), hit: make(chan struct{})}
	go p.accept()
	t.Cleanup(p.close)
	return p
}

// Via is a pool on the proxy: pool's configuration with its server the
// proxy's address (closed when the test ends).
func (p *Proxy) Via(t testing.TB, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	host, port, err := net.SplitHostPort(p.ln.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	cfg.ConnConfig.Host, cfg.ConnConfig.Port = host, uint16(n)
	cfg.ConnConfig.Fallbacks = nil
	via, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(via.Close)
	return via
}

// Silence makes every connection open now go silent.
func (p *Proxy) Silence() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.silent.Store(true)
	}
}

// Swallowed receives (closed) once a silent connection has had bytes sent
// to it and discarded them: the client's write went out and nothing will
// answer it.
func (p *Proxy) Swallowed() <-chan struct{} { return p.hit }

func (p *Proxy) accept() {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		server, err := net.Dial("tcp", p.upstream)
		if err != nil {
			_ = client.Close()
			continue
		}
		c := &proxyConn{client: client, server: server}
		p.mu.Lock()
		p.conns = append(p.conns, c)
		p.mu.Unlock()
		go p.pipe(c, client, server, true)
		go p.pipe(c, server, client, false)
	}
}

// pipe copies from src to dst until either ends; silent, it reads and
// discards (the client's bytes are the ones whose arrival is signalled).
func (p *Proxy) pipe(c *proxyConn, src, dst net.Conn, fromClient bool) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if c.silent.Load() {
				if fromClient {
					p.once.Do(func() { close(p.hit) })
				}
			} else if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF || !c.silent.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

func (p *Proxy) close() {
	_ = p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.client.Close()
		_ = c.server.Close()
	}
}

// ManualPing is a domain.ListenerPing a test drives: Tick sends one ping
// tick (blocking until the watch's loop takes it, so each send means the
// previous ping is over), and Late makes every ping late from then on.
type ManualPing struct {
	tick   chan time.Time
	within chan time.Time
	late   sync.Once
}

// NewManualPing is a ManualPing whose pings are never late until Late.
func NewManualPing() *ManualPing {
	return &ManualPing{tick: make(chan time.Time), within: make(chan time.Time)}
}

// Ping is the trigger to hand a store.
func (m *ManualPing) Ping() domain.ListenerPing {
	return domain.ListenerPing{
		Tick:   func() (<-chan time.Time, func()) { return m.tick, func() {} },
		Within: func() (<-chan time.Time, func()) { return m.within, func() {} },
	}
}

// Tick sends one tick, failing the test past a hang guard.
func (m *ManualPing) Tick(t testing.TB) {
	t.Helper()
	select {
	case m.tick <- time.Time{}:
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the watch never took a ping tick")
	}
}

// Late makes the pings late (the deadline's channel closed).
func (m *ManualPing) Late() { m.late.Do(func() { close(m.within) }) }
