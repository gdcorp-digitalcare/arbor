// Package integtest bootstraps the real stores for integration tests (build
// tag `integration`): an embedded Postgres 17 (or the server named by
// ARBOR_TEST_POSTGRES_URL) with a fresh, migrated database per test, and a
// miniredis per test whose server clock follows the synthetic now the
// stores are called with. No Docker, no brew services.
//
// It is test support, not a store: the store contract suites and the
// end-to-end test at the module root share it.
package integtest

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// PostgresEnv names a server to use instead of the embedded one; its role
// needs CREATEDB.
const PostgresEnv = "ARBOR_TEST_POSTGRES_URL"

// PostgresLogEnv names a file the embedded server's log is written to
// (discarded when unset).
const PostgresLogEnv = "ARBOR_TEST_POSTGRES_LOG"

// PostgresParamsEnv names settings the embedded server is started with,
// "name=value" joined by ";" (a measurement's own, as a library preloaded
// for it: shared_preload_libraries=pg_stat_statements). Unset, the server
// runs on its defaults, as every test but such a measurement has it.
const PostgresParamsEnv = "ARBOR_TEST_POSTGRES_PARAMS"

// startParams parses PostgresParamsEnv's value.
func startParams(v string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range strings.Split(v, ";") {
		if strings.TrimSpace(kv) == "" {
			continue
		}
		k, val, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("%s: %q is not name=value", PostgresParamsEnv, kv)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(val)
	}
	return out, nil
}

// StartPostgres boots one Postgres for a test binary (call it from
// TestMain): the server named by PostgresEnv when set, otherwise an
// embedded Postgres 17 on a free port with its runtime under a temp dir.
// Binaries are cached under ~/.embedded-postgres-go across runs. It returns
// the URL of a maintenance database to create test databases from, and a
// stop func to call after m.Run.
//
// Before its first embedded server a process reaps the servers earlier
// test processes left behind (orphans.go: registered, their test process
// gone, their identity checked), and every server it boots is registered
// until its stop runs.
func StartPostgres() (adminURL string, stop func(), err error) {
	return startPostgres(freePort)
}

// startAttempts is how many times startPostgres tries to start a server,
// each on a newly picked port.
const startAttempts = 4

// startPostgres is StartPostgres with the port's picker handed in (its
// test hands one whose first answer is a port already taken).
func startPostgres(pickPort func() (int, error)) (adminURL string, stop func(), err error) {
	if url := os.Getenv(PostgresEnv); url != "" {
		return url, func() {}, nil
	}
	reapOrphans(stderrf)
	var logTo io.Writer = io.Discard
	if path := os.Getenv(PostgresLogEnv); path != "" {
		// the server's log (deadlock details, statement contexts), for
		// reading a failure after the fact
		f, err := os.Create(path)
		if err != nil {
			return "", nil, err
		}
		logTo = f
	}
	// A port found free is free only until it is used: between freePort's
	// answer and the server's bind another process (a sibling package's
	// server, anything on the machine) can take it, and the server then
	// dies with "could not bind IPv4 address: Address already in use"
	// (seen on a runner, 2026-11-13). So a start that fails is tried again
	// on another port, a few times; a server that cannot start at all fails
	// every attempt and says the last error.
	params, err := startParams(os.Getenv(PostgresParamsEnv))
	if err != nil {
		return "", nil, err
	}
	var (
		pg         *embeddedpostgres.EmbeddedPostgres
		port       int
		runtimeDir string
	)
	for attempt := 1; ; attempt++ {
		port, err = pickPort()
		if err != nil {
			return "", nil, err
		}
		runtimeDir, err = os.MkdirTemp(runtimeRoot(os.Getenv(RunnerTempEnv)), "arbor-pg-")
		if err != nil {
			return "", nil, err
		}
		cfg := embeddedpostgres.DefaultConfig().
			Version(embeddedpostgres.V17).
			Port(uint32(port)).
			RuntimePath(runtimeDir).
			DataPath(cfgDataDir(runtimeDir)).
			Username("arbor").Password("arbor").Database("postgres").
			StartTimeout(60 * time.Second).
			Logger(logTo)
		if len(params) > 0 {
			cfg = cfg.StartParameters(params)
		}
		if home, err := os.UserHomeDir(); err == nil {
			// extract once per machine instead of once per run
			cfg = cfg.BinariesPath(filepath.Join(home, ".embedded-postgres-go", "bin-"+string(embeddedpostgres.V17)))
		}
		pg = embeddedpostgres.NewDatabase(cfg)
		err = pg.Start()
		if err == nil {
			break
		}
		_ = os.RemoveAll(runtimeDir)
		if attempt == startAttempts {
			return "", nil, fmt.Errorf("start embedded postgres (%d attempts, the last on port %d): %w", attempt, port, err)
		}
		stderrf("integtest: embedded postgres did not start on port %d (attempt %d of %d), trying another port: %v", port, attempt, startAttempts, err)
	}
	unregister := func() {}
	if dir, err := registryDir(); err != nil {
		stderrf("integtest: orphan guard: not registering the server: %v", err)
	} else {
		unregister = registerServer(psProcesses{}, dir, port, cfgDataDir(runtimeDir), stderrf)
	}
	stop = func() {
		stopErr := pg.Stop() // best effort at exit
		_ = os.RemoveAll(runtimeDir)
		if stopErr == nil {
			unregister() // a server that did not stop stays registered for the next run's guard
		}
	}
	return fmt.Sprintf("postgres://arbor:arbor@127.0.0.1:%d/postgres?sslmode=disable", port), stop, nil
}

// RunWithPostgres is a TestMain body: start Postgres, hand its admin URL to
// set, run the tests, stop it, and exit with their code.
func RunWithPostgres(m *testing.M, set func(adminURL string)) {
	url, stop, err := StartPostgres()
	if err != nil {
		fmt.Fprintln(os.Stderr, "postgres integration bootstrap:", err)
		os.Exit(1)
	}
	set(url)
	code := m.Run()
	stop()
	os.Exit(code)
}

// RunnerTempEnv is the job's own temp directory on a GitHub Actions runner.
const RunnerTempEnv = "RUNNER_TEMP"

// runtimeRoot is the directory a server's runtime directory is made in: the
// runner's own temp (runnerTemp, RUNNER_TEMP's value) when it names an
// existing directory, the system temp otherwise. Several runners on one host
// share one user and one /tmp; under its own RUNNER_TEMP a job's server
// directory is apart from every other runner's. The server's unix socket is
// not in it: the embedded binaries' compiled default, /tmp, is kept, so the
// socket's path stays short whatever this root is.
func runtimeRoot(runnerTemp string) string {
	if runnerTemp != "" && filepath.IsAbs(runnerTemp) {
		if fi, err := os.Stat(runnerTemp); err == nil && fi.IsDir() {
			return runnerTemp
		}
	}
	return os.TempDir()
}

// cfgDataDir is the data directory under a server's runtime directory.
func cfgDataDir(runtimeDir string) string { return filepath.Join(runtimeDir, "data") }

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

var dbCounter atomic.Int64

// PoolOption changes a pool's configuration before it is opened (a test's
// choice of the pool's size, never the server's settings).
type PoolOption func(*pgxpool.Config)

// WithMaxConns sets the pool's largest number of connections (pgx's default
// is max(4, CPUs)).
func WithMaxConns(n int32) PoolOption { return func(c *pgxpool.Config) { c.MaxConns = n } }

// NewPool creates a fresh database on the server at adminURL, migrates it
// from the embedded SQL, and drops it when the test ends.
func NewPool(t testing.TB, adminURL string, opts ...PoolOption) *pgxpool.Pool {
	t.Helper()
	pool := newBlankPool(t, adminURL, opts...)
	require.NoError(t, postgres.Migrate(context.Background(), pool, ""))
	return pool
}

// NewSiblingPool is another pool on the database pool is on (a second node's
// own), closed when the test ends. The database is dropped by pool's own
// cleanup, which runs after this one (cleanups run last in, first out).
func NewSiblingPool(t testing.TB, pool *pgxpool.Pool, opts ...PoolOption) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	for _, o := range opts {
		o(cfg)
	}
	sib, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(sib.Close)
	return sib
}

// newBlankPool is a fresh, empty database (dropped when the test ends).
func newBlankPool(t testing.TB, adminURL string, opts ...PoolOption) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("arbor_test_%d_%d", os.Getpid(), dbCounter.Add(1))

	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	require.NoError(t, admin.Close(ctx))

	cfg, err := postgres.ParsePoolConfig(adminURL)
	require.NoError(t, err)
	cfg.ConnConfig.Database = name
	for _, o := range opts {
		o(cfg)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		pool.Close()
		admin, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			t.Logf("drop %s: %v", name, err)
			return
		}
		defer admin.Close(ctx)
		if _, err := admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
	return pool
}

// NewCoordinationStore is the Postgres CoordinationStore on a fresh database.
func NewCoordinationStore(t testing.TB, adminURL string) domain.CoordinationStore {
	t.Helper()
	s, err := postgres.NewCoordinationStore(context.Background(), NewPool(t, adminURL))
	require.NoError(t, err)
	return s
}

// NewEphemeralStore is the Redis EphemeralStore on a fresh miniredis whose
// clock starts at t0 and follows the now each call passes (ClockBridge),
// so TTLs expire server-side as synthetic time moves. The miniredis is
// returned for direct inspection.
func NewEphemeralStore(t testing.TB, t0 time.Time) (domain.EphemeralStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	mr.SetTime(t0)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	b := &ClockBridge{EphemeralStore: arborredis.NewEphemeralStore(rdb, "arbor"), MR: mr, last: t0}
	// every XREAD the server is handed marks the read in flight as waiting
	// (Waiting); SetError replaces the hook, which the fault scenarios use
	mr.Server().SetPreHook(func(_ *server.Peer, cmd string, _ ...string) bool {
		if cmd == "XREAD" {
			b.xread()
		}
		return false
	})
	return b, mr
}

// ClockBridge advances the miniredis clock to the synthetic now each call
// passes, so TTL scenarios exercise real server-side expiry. Time never
// moves backwards.
type ClockBridge struct {
	domain.EphemeralStore
	MR   *miniredis.Miniredis
	mu   sync.Mutex
	last time.Time

	// Waiting's books: reads is how many ReadStreams calls began, sent the
	// latest of them to have handed the server its XREAD, used the latest
	// a Waiting returned for
	wmu        sync.Mutex
	reads      int
	sent, used int
	waiters    []chan struct{}
}

// Waiting returns a channel closed once the next blocking read not yet
// waited for has handed the server its XREAD: its tail cursors are
// resolved, so an append from then on wakes it (ephemeraltest orders its
// appends with it). The key is not consulted: the suite runs one read at a
// time.
func (b *ClockBridge) Waiting(domain.Key) <-chan struct{} {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	ch := make(chan struct{})
	if b.sent > b.used {
		b.used = b.sent
		close(ch)
		return ch
	}
	b.waiters = append(b.waiters, ch)
	return ch
}

// KeyCount is the keys the server holds (ephemeraltest.Counter): miniredis
// drops an expired key when its clock is moved past it, which the bridge does
// on every call with a later now, so this is the server's own expiry at work.
func (b *ClockBridge) KeyCount() (int, error) { return len(b.MR.Keys()), nil }

func (b *ClockBridge) xread() {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if b.reads <= b.sent {
		return // a later slice of a read already counted
	}
	b.sent = b.reads
	if len(b.waiters) > 0 {
		b.used = b.sent
		for _, w := range b.waiters {
			close(w)
		}
		b.waiters = nil
	}
}

func (b *ClockBridge) sync(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.After(b.last) {
		b.MR.SetTime(now)
		b.MR.FastForward(now.Sub(b.last))
		b.last = now
	}
}

func (b *ClockBridge) AppendStream(ctx context.Context, k domain.Key, id *domain.StreamID, f map[string]string, o domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	b.sync(now)
	return b.EphemeralStore.AppendStream(ctx, k, id, f, o, now)
}
func (b *ClockBridge) ReadStreams(ctx context.Context, r []domain.StreamRead, l int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	b.sync(now)
	if block {
		b.wmu.Lock()
		b.reads++
		b.wmu.Unlock()
	}
	return b.EphemeralStore.ReadStreams(ctx, r, l, block, now)
}
func (b *ClockBridge) StreamInfo(ctx context.Context, k domain.Key, now time.Time) (domain.StreamInfo, error) {
	b.sync(now)
	return b.EphemeralStore.StreamInfo(ctx, k, now)
}
func (b *ClockBridge) StreamExpiry(ctx context.Context, k domain.Key, now time.Time) (time.Time, error) {
	b.sync(now)
	return b.EphemeralStore.StreamExpiry(ctx, k, now)
}
func (b *ClockBridge) HashSet(ctx context.Context, k domain.Key, f, v string, ttl time.Duration, now time.Time) error {
	b.sync(now)
	return b.EphemeralStore.HashSet(ctx, k, f, v, ttl, now)
}
func (b *ClockBridge) HashGet(ctx context.Context, k domain.Key, f string, now time.Time) (string, bool, error) {
	b.sync(now)
	return b.EphemeralStore.HashGet(ctx, k, f, now)
}
func (b *ClockBridge) HashGetAll(ctx context.Context, k domain.Key, now time.Time) (map[string]string, error) {
	b.sync(now)
	return b.EphemeralStore.HashGetAll(ctx, k, now)
}
func (b *ClockBridge) HashDel(ctx context.Context, k domain.Key, f string, now time.Time) error {
	b.sync(now)
	return b.EphemeralStore.HashDel(ctx, k, f, now)
}
func (b *ClockBridge) Set(ctx context.Context, k domain.Key, v []byte, ttl time.Duration, now time.Time) error {
	b.sync(now)
	return b.EphemeralStore.Set(ctx, k, v, ttl, now)
}
func (b *ClockBridge) Get(ctx context.Context, k domain.Key, now time.Time) ([]byte, bool, error) {
	b.sync(now)
	return b.EphemeralStore.Get(ctx, k, now)
}
