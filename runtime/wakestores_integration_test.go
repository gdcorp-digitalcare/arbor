//go:build integration

package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The wake path's orderings on the real stores (docs/2026-11-12-plan-wake-path.md W3):
// a reduced set of the explorer's orderings (wakeexplore_test.go) run over
// SQLite and over Postgres, with the same oracle (wakeoracle_test.go) and
// the same assertions, since the stores differ in when a notice is
// produced. A store that raises a notice where the memory store raises
// none, or none where it raises one, or an ordering that lands in another
// row, fails here: the real stores have no oracle of their own.
//
// The settle. Each ordering still runs in a synctest bubble with the fake
// timers and the injected clock, so time moves only when the explorer
// moves it, and the node settles when every goroutine of it is durably
// blocked (synctest.Wait). A goroutine in a store call (file or network
// I/O) is not durably blocked, so Wait waits for the call to return: that
// much works on both stores. What differs is the notice:
//
//   - SQLite raises its notices in process, on the committing goroutine
//     after the commit (store/sqlite/sqlite.go, notifyWork), into a channel
//     like the memory store's. The store is opened inside the bubble, its
//     watch goroutines are the bubble's, and the settle is synctest.Wait
//     alone, as on the memory store.
//   - Postgres raises a NOTIFY, which reaches a listener's own connection
//     (store/postgres/coordination.go, listen) whose goroutine sits in a
//     network read for ever: inside a bubble it is never durably blocked,
//     so synctest.Wait never returns (tried: the turn runs and commits, and
//     Wait hangs with the two listeners in IO wait). So the store, its pool
//     and its two watches are opened outside the bubble (wpPGRelay): its
//     listeners queue what they hear, and the settle, after synctest.Wait,
//     sends a sentinel NOTIFY on each channel and waits for it to come back
//     (Postgres delivers a listener's notifications in commit order, so
//     every notice raised by a call that has returned is ahead of it), then
//     hands what was queued to the nodes' watches and waits again, until a
//     round brings nothing. The wait for the sentinel is the only wait on
//     the store, under a hang guard of waitFor in real time; nothing
//     sleeps. A notice is therefore delivered later than Postgres would
//     deliver it, at the node's next rest: the asynchrony of delivery, not
//     a difference in what is raised.
//
// What the Postgres set is, and is not: because a notice is handed to the
// node only at its next rest, the set checks what the store raises and in
// which row an ordering lands; it does not explore a notice arriving in the
// middle of the node's work. That interleaving is the unit explorer's, on
// the memory store, with its named points (wakeexplore_test.go).
//
// A watch opened on Postgres first takes a round of the settle and hands
// what it brings to the watches open already (wpPostgres.open), since the
// relay hears what a node's own LISTEN, begun at that moment, would not:
// the session's creation before Run, for one.
//
// A lost notice. The memory store's DropWorkNotices has no equal on a real
// store. Both backings lose it between the store and the node instead: the
// next work notice the store raises for the actor, which the explorer
// counts and checks (wpBacking.dropped: the memory store raises one for a
// due message), so a store that raised none fails rather than passes. (On
// SQLite with no watch open, before Run, a notice reaches no channel and
// cannot be counted; the check is skipped there.) A
// lost watch (DropWatches) is the watches the nodes hold ended under them:
// on SQLite by cancelling the store's own watch, whose goroutine closes its
// channel; on Postgres by closing the channels the relay feeds.
//
// Each ordering gets a fresh database: SQLite a file in the test's temp
// directory (the store is opened inside its bubble), Postgres a database
// cloned from a template migrated once (wpPGTemplate). A shared database
// with a session per ordering would not do: the node's poll claims every
// actor with due work in the store, another ordering's among them.

// wpReducedOrderings is the set the real stores run: depth 1 for every
// point in every hold configuration and every event of the unit suite
// (wpEvents, none of them a fault), the depth-2 orderings whose first event
// is a message (msg or msg-dropped), and the parked table; and depth 1 of
// the fault sets (each fault event alone, each fault configuration's events
// one at a time). A fault runs unchanged over a real store: faultStore
// wraps whatever store the node is handed, here the backing's, and fails
// the node's calls before they reach it. Their depth 2 stays the unit
// suite's.
func wpReducedOrderings() []wpOrdering {
	var out []wpOrdering
	for _, c := range wpConfigs {
		for _, cfg := range c.configs {
			for _, a := range wpEvents {
				out = append(out, wpOrdering{point: c.point, config: cfg, events: []string{a}})
			}
			for _, a := range []string{wpMsg, wpMsgDropped} {
				for _, b := range wpEvents {
					out = append(out, wpOrdering{point: c.point, config: cfg, events: []string{a, b}})
				}
			}
		}
	}
	for _, p := range wpParkedPoints {
		out = append(out, wpOrdering{point: p, config: wpParked, events: []string{wpUnpark}})
	}
	for _, o := range wpFaultOrderings() {
		if len(o.events) == 1 {
			out = append(out, o)
		}
	}
	return out
}

// wpSQLiteCount and wpPostgresCount pin each store's orderings: 11 point
// and hold configurations, each 8 of depth 1 and 2×8 of depth 2, the parked
// table's 3, and the fault sets' depth 1 (wpFaultDepth1).
const (
	wpSQLiteCount   = 11*(8+2*8) + 3 + wpFaultDepth1
	wpPostgresCount = 11*(8+2*8) + 3 + wpFaultDepth1
)

// wpFaultDepth1 is the fault sets' orderings of one event: the 15 fault
// events of a set alone (W6 two at asked, W7 two at the linger, W14 four at
// asking and one in the hold, W16 the shutdown twice, W17 the lapse twice,
// W20 one failed renewal twice; the parked W6 set is never alone, and the
// lapse under a behavior that honours its cancel runs at depth 2 only), the
// lapse alone after a claim off the renewal's ticks, 100 ms after one and
// past half an interval (W20; their depth 2 with the other node's poll, the
// residue and its honouring variant, stays the unit suite's), and each
// fault configuration's events one at a time: the failed release at three
// points, four events each (W12); the watchdog, four (W11); its park policy
// at three points, the unpark (W11); the stall and the crash in the first
// step, four each; the full node, four (W10); the crash, four, the
// cap's stop, three, and the cap's stop whose resume crashes, three (W15,
// K-13); before Run, three (W16).
const wpFaultDepth1 = 15 + 2 + 3*4 + 4 + 3 + 2*4 + 4 + 4 + 3 + 3 + 3 + 6 // + K-40, W24: the crash again, six events

// wpRunOn runs the reduced set, each ordering in a bubble of its own over
// a fresh store: outside builds what lives outside the bubble and returns
// what makes the backing inside it.
func wpRunOn(t *testing.T, store string, count int, orderings []wpOrdering, outside func(t *testing.T) func(t *testing.T) wpBacking) {
	require.Len(t, orderings, count, "the %s orderings changed: pin the new count with the reason", store)
	sum := &wpSummary{store: store}
	t.Cleanup(func() { sum.print(t) })
	for _, o := range orderings {
		x, err := wpCompose(o)
		require.NoError(t, err)
		t.Run(o.Name(), func(t *testing.T) {
			t.Parallel()
			inside := outside(t)
			synctest.Test(t, func(t *testing.T) {
				r := wpResult{name: o.Name(), expect: x, failed: true}
				defer func() {
					r.failed = r.failed || t.Failed()
					sum.add(r)
				}()
				r = wpExploreOn(t, o, x, inside(t))
			})
		})
	}
}

// ---- SQLite -------------------------------------------------------------------

func TestWakePathOrderingsOnSQLite(t *testing.T) {
	wpRunOn(t, "sqlite", wpSQLiteCount, wpReducedOrderings(), wpSQLiteOutside)
}

// TestWakePathClosingOrderingsOnSQLite runs the reduced closing set
// (wakeclosing_test.go, wpClosingReducedOrderings) over SQLite.
func TestWakePathClosingOrderingsOnSQLite(t *testing.T) {
	wpRunOn(t, "sqlite", wpClosingStoreCount, wpClosingReducedOrderings(), wpSQLiteOutside)
}

// TestWakePathClosingParentOrderingsOnSQLite runs the closing parent's set
// (wakeclosing_test.go, wpChildOrderings) over SQLite: the subtree's close is
// one store write (TerminateSubtree, the commit's endSubtree), where an
// ordering could differ from the memory store's.
func TestWakePathClosingParentOrderingsOnSQLite(t *testing.T) {
	wpRunOn(t, "sqlite", wpChildCount, wpChildOrderings(), wpSQLiteOutside)
}

func wpSQLiteOutside(t *testing.T) func(t *testing.T) wpBacking {
	dir := t.TempDir()
	return func(t *testing.T) wpBacking {
		db, err := sqlite.Open(filepath.Join(dir, "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() }) // after the harness stops the node (registered first)
		return &wpSQLite{Store: db}
	}
}

// wpSQLite is the SQLite store with its watches in the explorer's hands: a
// work watch is forwarded through a goroutine of the bubble that can lose
// the next notice for an actor, and every watch is opened under a context
// dropWatches can end.
type wpSQLite struct {
	Store
	mu       sync.Mutex
	cancels  []context.CancelFunc
	watching int    // work watches open (their forwarders running)
	drop     string // the actor whose next notice to lose
	blind    bool   // no work watch was open when the drop was armed
	lost     int
}

func (b *wpSQLite) store() Store { return b }

func (b *wpSQLite) replay() (string, string) {
	return "TestWakePathOrderingsOnSQLite", " -tags integration"
}

func (b *wpSQLite) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	wctx, cancel := context.WithCancel(ctx)
	in, err := b.Store.WatchWork(wctx)
	if err != nil {
		cancel()
		return nil, err
	}
	b.mu.Lock()
	b.cancels = append(b.cancels, cancel)
	b.watching++
	b.mu.Unlock()
	out := make(chan domain.WorkNotice, watchBufferOf)
	go func() {
		defer func() {
			b.mu.Lock()
			b.watching--
			b.mu.Unlock()
			close(out)
		}()
		for n := range in {
			if b.lose(n.AgentID) {
				continue
			}
			select {
			case out <- n:
			default: // a full watcher drops it, as the store does
			}
		}
	}()
	return out, nil
}

func (b *wpSQLite) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	wctx, cancel := context.WithCancel(ctx)
	ch, err := b.Store.WatchEvict(wctx)
	if err != nil {
		cancel()
		return nil, err
	}
	b.mu.Lock()
	b.cancels = append(b.cancels, cancel)
	b.mu.Unlock()
	return ch, nil
}

func (b *wpSQLite) lose(agent string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.drop != "" && b.drop == agent {
		b.drop = ""
		b.lost++
		return true
	}
	return false
}

func (b *wpSQLite) dropNext(agent string) {
	b.mu.Lock()
	b.drop, b.lost, b.blind = agent, 0, b.watching == 0
	b.mu.Unlock()
}

// dropped is -1 when no work watch was open: SQLite hands a notice only to
// the watches open at its commit, so one raised before any (before Run) is
// lost without passing here, and what the store raised cannot be counted.
func (b *wpSQLite) dropped() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drop = ""
	if b.blind {
		return -1
	}
	return b.lost
}

// dropWatches ends every watch open now: the store's own goroutine closes
// each channel as its context ends (store/sqlite/sqlite.go, WatchWork).
func (b *wpSQLite) dropWatches() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.cancels {
		c()
	}
	b.cancels = nil
}

// pump has nothing to do: SQLite's notices are raised inside the bubble.
func (b *wpSQLite) pump(*testing.T) bool { return false }

// watchBufferOf is the stores' watch buffer (sqlite and postgres
// watchBuffer).
const watchBufferOf = 256

// ---- Postgres -----------------------------------------------------------------

func TestWakePathOrderingsOnPostgres(t *testing.T) {
	wpRunOn(t, "postgres", wpPostgresCount, wpReducedOrderings(), wpPostgresOutside)
}

// TestWakePathClosingOrderingsOnPostgres runs the reduced closing set over
// Postgres.
func TestWakePathClosingOrderingsOnPostgres(t *testing.T) {
	wpRunOn(t, "postgres", wpClosingStoreCount, wpClosingReducedOrderings(), wpPostgresOutside)
}

// TestWakePathClosingParentOrderingsOnPostgres: the closing parent's set
// over Postgres.
func TestWakePathClosingParentOrderingsOnPostgres(t *testing.T) {
	wpRunOn(t, "postgres", wpChildCount, wpChildOrderings(), wpPostgresOutside)
}

func wpPostgresOutside(t *testing.T) func(t *testing.T) wpBacking {
	r := newPGRelay(t)
	return func(t *testing.T) wpBacking { return r.backing(t) }
}

// wpPGTemplate is a database migrated once, which every ordering's
// database is cloned from.
var wpPGTemplate struct {
	once sync.Once
	name string
	err  error
	mu   sync.Mutex // CREATE DATABASE … TEMPLATE refuses while another clone reads the template
}

func wpTemplate(t *testing.T) string {
	t.Helper()
	wpPGTemplate.once.Do(func() {
		// every call under the guard (wpPGCall): an ordering waiting on this
		// Once waits as long as it, and no longer
		ctx, cancel := wpPGCtx()
		defer cancel()
		name := fmt.Sprintf("arbor_wp_template_%d", os.Getpid())
		admin, err := pgx.Connect(ctx, pgAdminURL)
		if err != nil {
			wpPGTemplate.err = fmt.Errorf("template: connect: %w", err)
			return
		}
		defer admin.Close(context.Background())
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
			wpPGTemplate.err = fmt.Errorf("template: create: %w", err)
			return
		}
		cfg, err := postgres.ParsePoolConfig(pgAdminURL)
		if err != nil {
			wpPGTemplate.err = err
			return
		}
		cfg.ConnConfig.Database = name
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			wpPGTemplate.err = fmt.Errorf("template: pool: %w", err)
			return
		}
		defer pool.Close()
		if err := postgres.Migrate(ctx, pool, ""); err != nil {
			wpPGTemplate.err = fmt.Errorf("template: migrate: %w", err)
			return
		}
		wpPGTemplate.name = name
	})
	require.NoError(t, wpPGTemplate.err)
	return wpPGTemplate.name
}

// wpPGConns is each ordering's pool size, every connection made before the
// bubble (wpPGRelay): a connection made inside a bubble would carry the
// bubble's channels out of it.
const wpPGConns = 8

// wpPGRelay is what of an ordering's Postgres lives outside its bubble:
// the database, the pool (every connection made here), the store and its
// two watches, whose notices it queues, and its own connection for the
// sentinels.
type wpPGRelay struct {
	coord *postgres.CoordinationStore
	conn  *pgx.Conn // the sentinels' own connection, never the bubble's

	mu        sync.Mutex
	work      []domain.WorkNotice
	evict     []domain.EvictNotice
	sentWork  chan string // sentinels heard on agent_work
	sentEvict chan string // and on agent_evict
	seq       int

	rounds sync.Mutex
	req    chan struct{}  // a round of the settle: from the bubble
	rep    chan wpPGRound // its answer: what was queued up to the sentinels
	end    context.CancelFunc
}

type wpPGRound struct {
	work  []domain.WorkNotice
	evict []domain.EvictNotice
	err   error
}

const wpSentinel = "wp-sentinel-"

// wpPGDatabases numbers the orderings' databases.
var wpPGDatabases atomic.Int64

func newPGRelay(t *testing.T) *wpPGRelay {
	t.Helper()
	tmpl := wpTemplate(t)
	name := fmt.Sprintf("arbor_wp_%d_%d", os.Getpid(), wpPGDatabases.Add(1))
	var cl wpCleanups
	t.Cleanup(cl.run)
	wpPGAdmit(t, &cl)
	require.NoError(t, wpPGCreateDB(context.Background(), name, tmpl, &cl))
	cfg, err := postgres.ParsePoolConfig(pgAdminURL)
	require.NoError(t, err)
	cfg.ConnConfig.Database = name
	r, err := wpPGOpen(context.Background(), cfg, &cl)
	require.NoError(t, err)
	return r
}

// The server's connections are what the orderings share. A relay holds
// wpPGConns of its pool, the sentinels' connection and a connection for each
// of its two watches (the store dials its own for a LISTEN: store/postgres,
// listen), and the create and the drop of its database each take one more
// for a moment: wpPGPerRelay at most. The orderings run in parallel, up to
// -parallel of them (GOMAXPROCS by default), and the server's
// max_connections (100 by default; integtest sets none) answers the one past
// it with SQLSTATE 53300 "too many clients already". Measured here, relays
// are short and the clones serial, so three or four are alive at once at any
// -parallel up to 24 (44 to 75 backends), and 64 fails; a host where an
// ordering lasts longer against a clone stacks more of them (CI's hyperv
// host, 2026-11-14: eleven failed at their pool's connections). So a relay
// is admitted only while the server has the room for it: wpPGAdmit.
const (
	wpPGPerRelay = wpPGConns + 4
	// wpPGOthers is what the package's other tests may hold at once beside
	// the relays (a pool each, integtest.NewPool, and the nodes' stores).
	wpPGOthers = 20
	// wpPGGateWait is how long an ordering waits for a place without any
	// relay having finished: a hang guard, not a measure (a relay that ends
	// lets the wait start again, as the orderings queue on a small server).
	wpPGGateWait = 5 * time.Minute
)

var wpPGGate struct {
	once     sync.Once
	places   chan struct{}
	err      error
	finished atomic.Int64 // relays that gave their place back
}

// wpPGAdmit takes a place for a relay, and registers its return in cl first,
// so it is the last thing undone: after the relay's connections and its
// database are gone.
func wpPGAdmit(t *testing.T, cl *wpCleanups) {
	t.Helper()
	wpPGGate.once.Do(func() {
		ctx, cancel := wpPGCtx()
		defer cancel()
		conn, err := pgx.Connect(ctx, pgAdminURL)
		if err != nil {
			wpPGGate.err = fmt.Errorf("connections gate: connect: %w", err)
			return
		}
		defer conn.Close(context.Background())
		var limit, reserved int
		if err := conn.QueryRow(ctx, `SELECT current_setting('max_connections')::int, current_setting('superuser_reserved_connections')::int`).Scan(&limit, &reserved); err != nil {
			wpPGGate.err = fmt.Errorf("connections gate: read the limit: %w", err)
			return
		}
		wpPGGate.places = make(chan struct{}, max(1, (limit-reserved-wpPGOthers)/wpPGPerRelay))
	})
	require.NoError(t, wpPGGate.err)
	for {
		seen := wpPGGate.finished.Load()
		select {
		case wpPGGate.places <- struct{}{}:
			cl.add(func() {
				<-wpPGGate.places
				wpPGGate.finished.Add(1)
			})
			return
		case <-time.After(wpPGGateWait):
			if wpPGGate.finished.Load() == seen {
				t.Fatalf("no place for a relay on the server (%d at once) and none given back in %s: the relays holding them do not end",
					cap(wpPGGate.places), wpPGGateWait)
			}
		}
	}
}

// wpCleanups is what a setup undoes, last in first out, however far it got:
// run is a test's cleanup, and a setup that fails part way leaves a list
// that is still run.
type wpCleanups struct{ fns []func() }

func (c *wpCleanups) add(f func()) { c.fns = append(c.fns, f) }

func (c *wpCleanups) run() {
	for len(c.fns) > 0 {
		f := c.fns[len(c.fns)-1]
		c.fns = c.fns[:len(c.fns)-1]
		f()
	}
}

// wpPGCall is the end of every call of the setup and its cleanup that
// touches Postgres, a hang guard and not a measure: a host that is loaded or
// swapping answers late, a server that does not answer at all ends the test
// with the error's text instead of holding the package to its timeout
// (seen on CI's hyperv host, 2026-11-14).
const wpPGCall = 90 * time.Second

// wpPGCtx is the context of one call of the setup.
func wpPGCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), wpPGCall)
}

// wpPGCreateDB clones the template into the database name, and registers its
// drop.
func wpPGCreateDB(ctx context.Context, name, tmpl string, cl *wpCleanups) error {
	ctx, cancel := context.WithTimeout(ctx, wpPGCall)
	defer cancel()
	admin, err := pgx.Connect(ctx, pgAdminURL)
	if err != nil {
		return fmt.Errorf("connect to create %s: %w", name, err)
	}
	defer admin.Close(context.Background())
	wpPGTemplate.mu.Lock()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE "+pgx.Identifier{tmpl}.Sanitize())
	wpPGTemplate.mu.Unlock()
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	cl.add(func() {
		ctx, cancel := wpPGCtx()
		defer cancel()
		admin, err := pgx.Connect(ctx, pgAdminURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "drop %s: %v\n", name, err)
			return
		}
		defer admin.Close(context.Background())
		if _, err := admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			fmt.Fprintf(os.Stderr, "drop %s: %v\n", name, err)
		}
	})
	return nil
}

// wpPGOpen makes the relay over the database cfg names: the pool with all
// its connections, the store, the sentinels' connection and the two watches.
// Whatever it made is registered in cl before the next step, so a failure at
// any step leaves a list that undoes what was made, and every connection
// the pool lent is back before the pool is closed (Close waits for them).
func wpPGOpen(ctx context.Context, cfg *pgxpool.Config, cl *wpCleanups) (*wpPGRelay, error) {
	cfg = cfg.Copy()
	cfg.MaxConns = wpPGConns
	cctx, cancel := context.WithTimeout(ctx, wpPGCall)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(cctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pool: %w", err)
	}
	cl.add(pool.Close)
	// every connection made now, outside the bubble
	if err := wpPGWarm(cctx, pool, wpPGConns); err != nil {
		return nil, err
	}
	// a retry's backoff would wait on a timer of the bubble, which lets
	// synctest.Wait return with the call unfinished: retries go at once
	coord, err := postgres.NewCoordinationStore(cctx, pool, postgres.WithBackoff(func(int) time.Duration { return 0 }),
		postgres.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	conn, err := pgx.ConnectConfig(cctx, cfg.ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("sentinels' connection: %w", err)
	}
	cl.add(func() {
		closeCtx, cancel := wpPGCtx()
		defer cancel()
		_ = conn.Close(closeCtx)
	})

	// the watches live as long as the relay: their context is ended by its
	// cleanup, and by the guard while they are being opened
	wctx, end := context.WithCancel(context.Background())
	cl.add(end)
	guard := time.AfterFunc(wpPGCall, end)
	defer guard.Stop()
	r := &wpPGRelay{coord: coord, conn: conn, sentWork: make(chan string, 64), sentEvict: make(chan string, 64),
		req: make(chan struct{}), rep: make(chan wpPGRound), end: end}
	work, err := coord.WatchWork(wctx)
	if err != nil {
		return nil, fmt.Errorf("work watch: %w", err)
	}
	evict, err := coord.WatchEvict(wctx)
	if err != nil {
		return nil, fmt.Errorf("evict watch: %w", err)
	}
	go func() {
		for n := range work {
			if strings.HasPrefix(n.AgentID, wpSentinel) {
				r.sentWork <- n.AgentID
				continue
			}
			r.mu.Lock()
			r.work = append(r.work, n)
			r.mu.Unlock()
		}
	}()
	go func() {
		for n := range evict {
			if strings.HasPrefix(n.AgentID, wpSentinel) {
				r.sentEvict <- n.AgentID
				continue
			}
			r.mu.Lock()
			r.evict = append(r.evict, n)
			r.mu.Unlock()
		}
	}()
	go r.serve(wctx)
	return r, nil
}

// wpPGWarm makes n connections of the pool and gives them all back, on
// every path: a connection still lent when an Acquire fails would keep the
// pool's Close waiting for ever.
func wpPGWarm(ctx context.Context, pool *pgxpool.Pool, n int) error {
	held := make([]*pgxpool.Conn, 0, n)
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for i := range n {
		c, err := pool.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("connection %d of %d: %w", i+1, n, err)
		}
		held = append(held, c)
	}
	return nil
}

// serve answers the settle's rounds outside the bubble, where its hang
// guard is real time: a sentinel NOTIFY on each channel, the wait for both
// to come back, and what was queued ahead of them.
func (r *wpPGRelay) serve(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.req:
		}
		r.seq++
		id := fmt.Sprintf("%s%d", wpSentinel, r.seq)
		var round wpPGRound
		if _, err := r.conn.Exec(ctx, `SELECT pg_notify('agent_work', json_build_object('agent_id', $1::text)::text),
			pg_notify('agent_evict', json_build_object('agent_id', $1::text, 'new_epoch', 0)::text)`, id); err != nil {
			round.err = err
		} else {
			guard := time.After(waitFor)
			for _, ch := range []chan string{r.sentWork, r.sentEvict} {
			wait:
				for {
					select {
					case got := <-ch:
						if got == id {
							break wait
						}
					case <-guard:
						round.err = fmt.Errorf("the sentinel %s did not come back within %s", id, waitFor)
						break wait
					}
				}
			}
		}
		r.mu.Lock()
		round.work, round.evict = r.work, r.evict
		r.work, r.evict = nil, nil
		r.mu.Unlock()
		r.rep <- round
	}
}

// round is one round of the settle, asked from inside the bubble (by the
// settle, and by a node opening a watch), one at a time.
func (r *wpPGRelay) round() wpPGRound {
	r.rounds.Lock()
	defer r.rounds.Unlock()
	r.req <- struct{}{}
	return <-r.rep
}

// backing is the ordering's store as its bubble sees it.
func (r *wpPGRelay) backing(*testing.T) wpBacking {
	return &wpPostgres{Store: r.coord, r: r, work: map[int]chan domain.WorkNotice{}, evict: map[int]chan domain.EvictNotice{}}
}

// wpPostgres is the Postgres store with its watches fed by the relay: a
// node's WatchWork and WatchEvict are channels of the bubble, which the
// settle's pump hands the relay's notices to.
type wpPostgres struct {
	Store
	r *wpPGRelay

	mu    sync.Mutex
	next  int
	work  map[int]chan domain.WorkNotice
	evict map[int]chan domain.EvictNotice
	drop  string
	lost  int
	err   error // a round a node's watch asked for that failed
}

func (b *wpPostgres) store() Store { return b }

func (b *wpPostgres) replay() (string, string) {
	return "TestWakePathOrderingsOnPostgres", " -tags integration"
}

func (b *wpPostgres) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	b.open()
	ch := make(chan domain.WorkNotice, watchBufferOf)
	b.mu.Lock()
	id := b.next
	b.next++
	b.work[id] = ch
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.work[id]; ok {
			delete(b.work, id)
			close(ch)
		}
	}()
	return ch, nil
}

func (b *wpPostgres) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	b.open()
	ch := make(chan domain.EvictNotice, watchBufferOf)
	b.mu.Lock()
	id := b.next
	b.next++
	b.evict[id] = ch
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.evict[id]; ok {
			delete(b.evict, id)
			close(ch)
		}
	}()
	return ch, nil
}

// open is what a watch opened now has not heard: what the store raised
// before it is handed to the watches open already, as a LISTEN begun now
// hears nothing sent before it.
func (b *wpPostgres) open() {
	round := b.r.round()
	b.mu.Lock()
	defer b.mu.Unlock()
	if round.err != nil && b.err == nil {
		b.err = round.err
	}
	b.handLocked(round)
}

func (b *wpPostgres) dropNext(agent string) {
	b.mu.Lock()
	b.drop, b.lost = agent, 0
	b.mu.Unlock()
}

func (b *wpPostgres) dropped() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drop = ""
	return b.lost
}

// dropWatches ends every watch the nodes hold now; what the store raises
// while none is open reaches nobody (pump).
func (b *wpPostgres) dropWatches() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, ch := range b.work {
		delete(b.work, id)
		close(ch)
	}
	for id, ch := range b.evict {
		delete(b.evict, id)
		close(ch)
	}
}

func (b *wpPostgres) pump(t *testing.T) bool {
	round := b.r.round()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, err := range []error{round.err, b.err} {
		if err != nil {
			t.Fatalf("the settle on Postgres: %v", err)
		}
	}
	return b.handLocked(round)
}

// handLocked hands a round's notices to the watches open now, losing the
// one dropNext armed; the caller holds b.mu.
func (b *wpPostgres) handLocked(round wpPGRound) bool {
	for _, n := range round.work {
		if b.drop != "" && b.drop == n.AgentID {
			b.drop = ""
			b.lost++
			continue
		}
		for _, ch := range b.work {
			select {
			case ch <- n:
			default:
			}
		}
	}
	for _, n := range round.evict {
		for _, ch := range b.evict {
			select {
			case ch <- n:
			default:
			}
		}
	}
	return len(round.work)+len(round.evict) > 0
}
