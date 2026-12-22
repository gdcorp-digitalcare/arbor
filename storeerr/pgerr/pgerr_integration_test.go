//go:build integration

package pgerr_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

var adminURL string

// TestMain boots one Postgres for the package (an embedded Postgres 17, or
// the server ARBOR_TEST_POSTGRES_URL names), as every Postgres store's
// tests do.
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// newPool is a fresh database (integtest's, with the kernel's schema),
// dropped when the test ends, with a table of the test's own.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := integtest.NewPool(t, adminURL)
	_, err := pool.Exec(context.Background(), `CREATE TABLE storeerr_p (n text PRIMARY KEY, v int)`)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `INSERT INTO storeerr_p VALUES ('a', 1)`)
	require.NoError(t, err)
	return pool
}

// poolOn is a second pool on the database pool is on, configured by edit.
func poolOn(t *testing.T, pool *pgxpool.Pool, edit func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config().Copy()
	if edit != nil {
		edit(cfg)
	}
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	return p
}

func expect(t *testing.T, ctx context.Context, name string, err error, want storeerr.Class) *pgconn.PgError {
	t.Helper()
	require.Error(t, err, "%s: no error was produced", name)
	got, pe := pgerr.Classify(ctx, err)
	t.Logf("CASE|postgres|%s|%T|%v|%s", name, err, err, got)
	require.Equal(t, want, got, "%s: %T %v", name, err, err)
	if got == storeerr.Driver {
		require.NotNil(t, pe, "%s: Driver hands back the server's error", name)
	} else {
		require.Nil(t, pe, "%s: only Driver hands back an error", name)
	}
	return pe
}

// running waits (hang guard 10s) until the server shows a statement
// containing marker as running, polling from the admin pool: no test
// sleep. It may run on a goroutine of its own, so it reports, never fails.
func running(admin *pgxpool.Pool, marker string) error {
	deadline := time.After(10 * time.Second)
	for {
		var pid int32
		err := admin.QueryRow(context.Background(),
			`SELECT pid FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%' || $1 || '%' AND pid <> pg_backend_pid() LIMIT 1`, marker).Scan(&pid)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		select {
		case <-deadline:
			return fmt.Errorf("the statement %q never showed as running", marker)
		default:
		}
	}
}

func TestClosedPool(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	closed := poolOn(t, pool, nil)
	closed.Close()

	_, err := closed.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "closed pool: Exec", err, storeerr.Unavailable)
	_, err = closed.Query(ctx, `SELECT 1`)
	expect(t, ctx, "closed pool: Query", err, storeerr.Unavailable)
	var v int
	err = closed.QueryRow(ctx, `SELECT 1`).Scan(&v)
	expect(t, ctx, "closed pool: QueryRow.Scan", err, storeerr.Unavailable)
	_, err = closed.Begin(ctx)
	expect(t, ctx, "closed pool: Begin", err, storeerr.Unavailable)
	_, err = closed.Acquire(ctx)
	expect(t, ctx, "closed pool: Acquire", err, storeerr.Unavailable)
	expect(t, ctx, "closed pool: wrapped by %w", fmt.Errorf("catalog postgres: put: %w", err), storeerr.Unavailable)
}

// A transaction or rows held across pool.Close keep their connection:
// Close waits for them to be released, so their calls succeed; once the
// transaction ended, using it is pgx.ErrTxClosed (a bug: internal).
func TestTxAndRowsHeldAcrossClose(t *testing.T) {
	ctx := context.Background()
	pool := poolOn(t, newPool(t), nil)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { pool.Close(); close(done) }()
	rows, err := tx.Query(ctx, `SELECT n FROM storeerr_p`)
	require.NoError(t, err)
	require.True(t, rows.Next(), "rows held across Close still read")
	rows.Close()
	_, err = tx.Exec(ctx, `INSERT INTO storeerr_p VALUES ('b', 2)`)
	require.NoError(t, err, "a transaction held across Close still writes")
	require.NoError(t, tx.Commit(ctx))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("pool.Close did not return once the transaction ended")
	}
	_, err = tx.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "tx after Commit, pool closed", err, storeerr.Internal)
	require.ErrorIs(t, err, pgx.ErrTxClosed)

	// rows obtained on a pool closed while they were open
	pool2 := poolOn(t, newPool(t), nil)
	rows, err = pool2.Query(ctx, `SELECT generate_series(1, 3)`)
	require.NoError(t, err)
	go pool2.Close()
	n := 0
	for rows.Next() {
		n++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 3, n, "rows held across Close still read")
}

func TestDoneContext(t *testing.T) {
	pool := newPool(t)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := pool.Exec(cancelled, `SELECT 1`)
	expect(t, cancelled, "context cancelled before Exec", err, storeerr.Unavailable)
	expect(t, context.Background(), "context cancelled before Exec, classified without the call's context", err, storeerr.Unavailable)
	_, err = pool.Begin(cancelled)
	expect(t, cancelled, "context cancelled before Begin", err, storeerr.Unavailable)

	past, cancel2 := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel2()
	var v int
	err = pool.QueryRow(past, `SELECT 1`).Scan(&v)
	expect(t, past, "deadline already past: QueryRow.Scan", err, storeerr.Unavailable)
	expect(t, context.Background(), "deadline already past, classified without the call's context", err, storeerr.Unavailable)
}

func TestCancelledDuringAStatement(t *testing.T) {
	pool := newPool(t)
	admin := poolOn(t, pool, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := running(admin, "storeerr_cancel_mid"); err != nil {
			t.Error(err)
		}
		cancel()
	}()
	_, err := pool.Exec(ctx, `SELECT pg_sleep(30) /* storeerr_cancel_mid */`)
	expect(t, ctx, "context cancelled during pg_sleep", err, storeerr.Unavailable)
	expect(t, context.Background(), "context cancelled during pg_sleep, classified without the call's context", err, storeerr.Unavailable)

	// the pool is still good afterwards
	_, err = pool.Exec(context.Background(), `SELECT 1`)
	require.NoError(t, err)
}

func TestConnectionRefused(t *testing.T) {
	ctx := context.Background()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	pool := poolOn(t, newPool(t), func(c *pgxpool.Config) {
		c.ConnConfig.Port = uint16(port)
		c.MinConns = 0
	})
	_, err = pool.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "connection refused (a closed local port)", err, storeerr.Unavailable)
	var ce *pgconn.ConnectError
	require.ErrorAs(t, err, &ce)
	err = pool.Ping(ctx)
	expect(t, ctx, "connection refused: Ping", err, storeerr.Unavailable)
}

// A backend terminated (pg_terminate_backend from a second connection):
// under a live call, the next call on that connection, and the next call
// on a pool whose idle connection was terminated.
func TestBackendTerminated(t *testing.T) {
	ctx := context.Background()
	base := newPool(t)
	admin := poolOn(t, base, nil)
	pool := poolOn(t, base, func(c *pgxpool.Config) { c.MaxConns = 1; c.MinConns = 0 })

	// under a live call
	c, err := pool.Acquire(ctx)
	require.NoError(t, err)
	pid := c.Conn().PgConn().PID()
	go func() {
		if err := running(admin, "storeerr_terminate_live"); err != nil {
			t.Error(err)
		}
		_, _ = admin.Exec(context.Background(), `SELECT pg_terminate_backend($1)`, pid)
	}()
	_, err = c.Exec(ctx, `SELECT pg_sleep(30) /* storeerr_terminate_live */`)
	expect(t, ctx, "backend terminated under a live call", err, storeerr.Unavailable)
	_, err = c.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "the next call on the terminated connection", err, storeerr.Unavailable)
	c.Release()
	_, err = pool.Exec(ctx, `SELECT 1`)
	require.NoError(t, err, "the pool replaces a connection it saw die")

	// an idle connection terminated: the pool's next call takes it
	var idle int32
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&idle))
	var ok bool
	require.NoError(t, admin.QueryRow(ctx, `SELECT pg_terminate_backend($1)`, idle).Scan(&ok))
	require.True(t, ok)
	// wait (hang guard) until the server has removed the backend
	deadline := time.After(10 * time.Second)
	for {
		var n int
		require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, idle).Scan(&n))
		if n == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the terminated backend never left")
		default:
		}
	}
	_, err = pool.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "the pool's next call after its idle connection was terminated", err, storeerr.Unavailable)
}

// The server stopped: a second embedded server of the test's own (the
// package's is shared), stopped under an idle pool and then called.
func TestServerStopped(t *testing.T) {
	if os.Getenv(integtest.PostgresEnv) != "" {
		t.Skip("a server named by " + integtest.PostgresEnv + " is not the test's to stop")
	}
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	stopped := false
	defer func() {
		if !stopped {
			stop()
		}
	}()
	pool, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	defer pool.Close()
	_, err = pool.Exec(ctx, `SELECT 1`)
	require.NoError(t, err)
	stop()
	stopped = true
	_, err = pool.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "server stopped: the next call on an idle connection", err, storeerr.Unavailable)
	_, err = pool.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "server stopped: a call that must connect", err, storeerr.Unavailable)
}

func TestTooManyConnections(t *testing.T) {
	ctx := context.Background()
	base := newPool(t)
	role := fmt.Sprintf("storeerr_limited_%d_%d", os.Getpid(), roleN.Add(1))
	_, err := base.Exec(ctx, `CREATE ROLE `+role+` LOGIN PASSWORD 'x' CONNECTION LIMIT 1`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = base.Exec(context.Background(), `DROP ROLE IF EXISTS `+role) })
	limited := poolOn(t, base, func(c *pgxpool.Config) {
		c.ConnConfig.User = role
		c.ConnConfig.Password = "x"
		c.MinConns = 0
		c.MaxConns = 2
	})
	held, err := limited.Acquire(ctx)
	require.NoError(t, err)
	defer held.Release()
	_, err = limited.Exec(ctx, `SELECT 1`)
	pe := expect(t, ctx, "too many connections for a role (CONNECTION LIMIT 1)", err, storeerr.Unavailable)
	require.Nil(t, pe)
	var got *pgconn.PgError
	require.ErrorAs(t, err, &got)
	require.Equal(t, "53300", got.Code)
}

var roleN atomic.Int64

func TestProgrammingErrorsAreInternal(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	var v int
	var s string

	err := pool.QueryRow(ctx, `SELECT n FROM storeerr_p`).Scan(&v)
	expect(t, ctx, "Scan text into int", err, storeerr.Internal)
	err = pool.QueryRow(ctx, `SELECT n, v FROM storeerr_p`).Scan(&s)
	expect(t, ctx, "wrong number of Scan destinations", err, storeerr.Internal)
	_, err = pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ($1, $2)`, "b")
	expect(t, ctx, "too few arguments", err, storeerr.Internal)
	_, err = pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ($1, $2)`, "b", 2, 3)
	expect(t, ctx, "too many arguments", err, storeerr.Internal)
	_, err = pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ($1, $2)`, "b", struct{ X chan int }{})
	expect(t, ctx, "an argument that cannot be encoded", err, storeerr.Internal)
	err = pool.QueryRow(ctx, `SELECT v FROM storeerr_p WHERE n = 'none'`).Scan(&v)
	expect(t, ctx, "pgx.ErrNoRows reaching the helper", err, storeerr.Internal)
	require.ErrorIs(t, err, pgx.ErrNoRows)

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
	_, err = tx.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "tx used after Commit", err, storeerr.Internal)
	require.ErrorIs(t, err, pgx.ErrTxClosed)
	err = tx.Commit(ctx)
	expect(t, ctx, "tx committed twice", err, storeerr.Internal)

	rows, err := pool.Query(ctx, `SELECT v FROM storeerr_p`)
	require.NoError(t, err)
	rows.Close()
	err = rows.Scan(&v)
	expect(t, ctx, "Rows.Scan after Rows.Close", err, storeerr.Internal)

	_, err = pgx.CollectExactlyOneRow(mustQuery(t, pool, `SELECT v FROM storeerr_p UNION ALL SELECT 2`), pgx.RowTo[int])
	expect(t, ctx, "pgx.ErrTooManyRows", err, storeerr.Internal)
}

func mustQuery(t *testing.T, pool *pgxpool.Pool, sql string) pgx.Rows {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql)
	require.NoError(t, err)
	return rows
}

func TestTheServersOwnAnswer(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)

	_, err := pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ('a', 2)`)
	pe := expect(t, ctx, "unique violation", err, storeerr.Driver)
	require.Equal(t, "23505", pe.Code)
	_, err = pool.Exec(ctx, `DO $$ BEGIN RAISE EXCEPTION 'not_found.thing: no such thing'; END $$`)
	pe = expect(t, ctx, "a raised exception", err, storeerr.Driver)
	require.Equal(t, "P0001", pe.Code)
	_, err = pool.Exec(ctx, `SELEC 1`)
	pe = expect(t, ctx, "syntax error", err, storeerr.Driver)
	require.Equal(t, "42601", pe.Code)
	_, err = pool.Exec(ctx, `SELECT * FROM storeerr_nope`)
	pe = expect(t, ctx, "undefined table", err, storeerr.Driver)
	require.Equal(t, "42P01", pe.Code)

	// statement_timeout: the server cancels the statement on its own, the
	// call's context is live, so it is the server's answer
	c, err := pool.Acquire(ctx)
	require.NoError(t, err)
	_, err = c.Exec(ctx, `SET statement_timeout = '50ms'`)
	require.NoError(t, err)
	_, err = c.Exec(ctx, `SELECT pg_sleep(30)`)
	pe = expect(t, ctx, "statement_timeout (the server cancels, the context is live)", err, storeerr.Driver)
	require.Equal(t, "57014", pe.Code)
	_, err = c.Exec(ctx, `RESET statement_timeout`)
	require.NoError(t, err)
	c.Release()
}

func TestSerializationAndDeadlock(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ('b', 2)`)
	require.NoError(t, err)

	// serialization failure: a repeatable-read transaction updates a row
	// another transaction changed since its snapshot
	t1, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	require.NoError(t, err)
	var v int
	require.NoError(t, t1.QueryRow(ctx, `SELECT v FROM storeerr_p WHERE n = 'a'`).Scan(&v))
	_, err = pool.Exec(ctx, `UPDATE storeerr_p SET v = v + 10 WHERE n = 'a'`)
	require.NoError(t, err)
	_, err = t1.Exec(ctx, `UPDATE storeerr_p SET v = v + 1 WHERE n = 'a'`)
	pe := expect(t, ctx, "serialization failure", err, storeerr.Driver)
	require.Equal(t, "40001", pe.Code)
	require.NoError(t, t1.Rollback(ctx))

	// deadlock: two transactions lock two rows in opposite orders
	a, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer a.Rollback(ctx)
	b, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer b.Rollback(ctx)
	for _, tx := range []pgx.Tx{a, b} {
		_, err = tx.Exec(ctx, `SET LOCAL deadlock_timeout = '50ms'`)
		require.NoError(t, err)
	}
	_, err = a.Exec(ctx, `UPDATE storeerr_p SET v = 0 WHERE n = 'a'`)
	require.NoError(t, err)
	_, err = b.Exec(ctx, `UPDATE storeerr_p SET v = 0 WHERE n = 'b'`)
	require.NoError(t, err)
	aErr := make(chan error, 1)
	go func() {
		_, err := a.Exec(ctx, `UPDATE storeerr_p SET v = 1 WHERE n = 'b' /* storeerr_deadlock */`)
		aErr <- err
	}()
	admin := poolOn(t, pool, nil)
	require.NoError(t, running(admin, "storeerr_deadlock"))
	_, errB := b.Exec(ctx, `UPDATE storeerr_p SET v = 1 WHERE n = 'a'`)
	var errA error
	select {
	case errA = <-aErr:
	case <-time.After(10 * time.Second):
		t.Fatal("the deadlock was never broken")
	}
	lost := errA
	if lost == nil {
		lost = errB
	}
	pe = expect(t, ctx, "deadlock", lost, storeerr.Driver)
	require.Equal(t, "40P01", pe.Code)
}

// fail is a store's helper in the shape the stores' will take: the class
// decides, the store maps the server's answers by SQLSTATE, anything else
// is internal.
func fail(ctx context.Context, op string, err error) error {
	if err == nil || domain.As(err) != nil {
		return err
	}
	switch class, pe := pgerr.Classify(ctx, err); class {
	case storeerr.Unavailable:
		return domain.Unavailable("example postgres: "+op, err)
	case storeerr.Driver:
		switch pe.Code {
		case "23505":
			return domain.New(domain.CodeDuplicate, "example postgres: "+op+": "+pe.Message)
		case "40001", "40P01":
			return &domain.Error{Code: domain.CodeStoreRetry, Reason: "example postgres: " + op + ": " + pe.Message, Retryable: true, Cause: err}
		}
	}
	return domain.Internal("example postgres: "+op, err)
}

func TestAStoresHelperOverTheClassifier(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `INSERT INTO storeerr_p VALUES ('a', 2)`)
	require.True(t, domain.HasCode(fail(ctx, "put", err), domain.CodeDuplicate))
	var v int
	err = pool.QueryRow(ctx, `SELECT n FROM storeerr_p`).Scan(&v)
	de := domain.As(fail(ctx, "get", err))
	require.True(t, domain.HasCode(de, "internal"), "a Scan error is a bug, not an outage: %v", de)
	require.False(t, de.Retryable)
	closed := poolOn(t, pool, nil)
	closed.Close()
	_, err = closed.Exec(ctx, `SELECT 1`)
	de = domain.As(fail(ctx, "get", err))
	require.True(t, domain.HasCode(de, "unavailable"))
	require.True(t, de.Retryable)
	require.False(t, errors.Is(err, context.Canceled))
}

// proxy forwards one local port to the server; cut closes every socket it
// carries at once, as a network that drops a connection does (no FATAL
// message from the server: the stream just ends).
type proxy struct {
	l     net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func startProxy(t *testing.T, target string) *proxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &proxy{l: l}
	t.Cleanup(func() { _ = l.Close(); p.cut() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, c, s)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(s, c); _ = s.Close() }()
			go func() { _, _ = io.Copy(c, s); _ = c.Close() }()
		}
	}()
	return p
}

func (p *proxy) port() int { return p.l.Addr().(*net.TCPAddr).Port }

func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.Close()
	}
	p.conns = nil
}

// A connection dropped by the network under a live call, then the next
// call on it.
func TestConnectionDropped(t *testing.T) {
	ctx := context.Background()
	base := newPool(t)
	admin := poolOn(t, base, nil)
	cfg := base.Config()
	p := startProxy(t, fmt.Sprintf("%s:%d", cfg.ConnConfig.Host, cfg.ConnConfig.Port))
	pool := poolOn(t, base, func(c *pgxpool.Config) {
		c.ConnConfig.Host = "127.0.0.1"
		c.ConnConfig.Port = uint16(p.port())
		c.MaxConns = 1
		c.MinConns = 0
	})
	c, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer c.Release()
	go func() {
		if err := running(admin, "storeerr_dropped_live"); err != nil {
			t.Error(err)
		}
		p.cut()
	}()
	_, err = c.Exec(ctx, `SELECT pg_sleep(30) /* storeerr_dropped_live */`)
	expect(t, ctx, "connection dropped under a live call", err, storeerr.Unavailable)
	_, err = c.Exec(ctx, `SELECT 1`)
	expect(t, ctx, "the next call on the dropped connection", err, storeerr.Unavailable)
}
