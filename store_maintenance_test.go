package arbor_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// A node says when its Postgres is not maintained (docs/read-write.md
// §4.6): the root's service reads the store's account when the node runs
// (never in the boot) and again once it is five minutes old by the node's clock, on the node's timers, and the
// reflection and /healthz read what it kept. The store here is the memory
// store with a scripted account (maintenanceStore); the tests move the
// node's clock and fire its fake timers (arbortest.WithFakeTimers), so no
// test waits on the wall clock.

// The words of the two warnings, as an operator reads them.
const (
	serverOffWords = "Postgres autovacuum is off (or statistics are not collected). Table statistics are not refreshed, so a connection can keep a plan made when a table was small for as long as it lives, up to an hour, and reads slow down as the tables grow. Turn autovacuum on, or run ANALYZE on a schedule."
	sevenOffWords  = "Autovacuum is disabled on 7 tables by storage parameter: t1, t2, t3, t4, t5 and 2 more. Their statistics are not refreshed, so a connection can keep a plan made when one of them was small for as long as the connection lives, up to an hour, and reads of them slow down as they grow. Reset autovacuum_enabled on them (ALTER TABLE … RESET (autovacuum_enabled)), or run ANALYZE on them on a schedule."
	oneOffWords    = "Autovacuum is disabled on 1 table by storage parameter: agent. Its statistics are not refreshed, so a connection can keep a plan made when it was small for as long as the connection lives, up to an hour, and reads of it slow down as it grows. Reset autovacuum_enabled on it (ALTER TABLE … RESET (autovacuum_enabled)), or run ANALYZE on it on a schedule."
)

// maintained is the account of a database that is maintained.
func maintained() postgres.Maintenance {
	return postgres.Maintenance{Autovacuum: true, TrackCounts: true, Schema: "public"}
}

// maintenanceStore is the memory store with a scripted account of its
// maintenance: every read answers the account (or the error) last set,
// and is counted.
type maintenanceStore struct {
	*memory.CoordinationStore

	mu     sync.Mutex
	answer postgres.Maintenance
	err    error
	reads  int
	// gate, when set, holds every read until it is closed (or the read's
	// context is done); entered is told of each read that waits on it
	gate     chan struct{}
	entered  chan struct{}
	inFlight int // reads begun and not returned
}

func newMaintenanceStore(m postgres.Maintenance) *maintenanceStore {
	return &maintenanceStore{CoordinationStore: memory.NewCoordinationStore(), answer: m}
}

func (s *maintenanceStore) Maintenance(ctx context.Context) (postgres.Maintenance, error) {
	s.mu.Lock()
	s.reads++
	gate, entered := s.gate, s.entered
	s.mu.Unlock()
	if gate != nil {
		s.mu.Lock()
		s.inFlight++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.inFlight--
			s.mu.Unlock()
		}()
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return postgres.Maintenance{}, domain.Unavailable("the read's context is done", ctx.Err())
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answer, s.err
}

func (s *maintenanceStore) set(m postgres.Maintenance, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer, s.err = m, err
}

func (s *maintenanceStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// maintenanceLog keeps the node's text log lines that speak of the
// store's maintenance.
type maintenanceLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *maintenanceLog) Write(p []byte) (int, error) {
	s := string(p)
	if strings.Contains(s, "utovacuum") || strings.Contains(s, "never analyzed") || strings.Contains(s, "maintenance") {
		l.mu.Lock()
		l.lines = append(l.lines, s)
		l.mu.Unlock()
	}
	return len(p), nil
}

// matching is the lines holding every one of want.
func (l *maintenanceLog) matching(want ...string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range l.lines {
		ok := true
		for _, w := range want {
			ok = ok && strings.Contains(line, w)
		}
		if ok {
			out = append(out, line)
		}
	}
	return out
}

// maintenanceNode boots a node on s with fake timers, its log in logs,
// and returns once the holder's service has made its first read, which it
// makes when the node runs, never in the boot: the next wait is armed on
// the node's timers once that read is done.
func maintenanceNode(t *testing.T, s *maintenanceStore, logs *maintenanceLog) *arbortest.Node {
	t.Helper()
	n := maintenanceNodeUnread(t, s, logs)
	require.True(t, n.Timers.Await(1, 20*time.Second), "the service's first read is done and its next wait armed")
	return n
}

// maintenanceNodeUnread boots a node on s with fake timers, its log in
// logs, and returns without waiting for the holder's first read.
func maintenanceNodeUnread(t *testing.T, s *maintenanceStore, logs *maintenanceLog) *arbortest.Node {
	t.Helper()
	return arbortest.New(t, arbortest.WithFakeTimers(),
		arbortest.WithConfig(func(c *arbor.Config) { c.LogWriter = logs }),
		arbortest.WithArborOptions(arbor.WithStores(s, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
}

// reread moves the node's clock five minutes and fires the holder's wait,
// and returns once the read is done and the next wait armed.
func reread(t *testing.T, n *arbortest.Node, s *maintenanceStore) {
	t.Helper()
	require.True(t, n.Timers.Await(1, 20*time.Second), "the holder waits on the node's timers")
	reads := s.readCount()
	n.Clock.Advance(5 * time.Minute)
	require.Equal(t, 1, n.Timers.Fire(), "the holder's wait")
	require.True(t, n.Timers.Await(1, 20*time.Second), "the next wait is armed once the read is done")
	require.Equal(t, reads+1, s.readCount(), "one read")
}

// storeWarnings is the node's warnings of the two codes, from the
// reflection, asserted the same on /healthz's operator view.
func storeWarnings(t *testing.T, n *arbortest.Node) []domain.NodeWarning {
	t.Helper()
	pick := func(ws []domain.NodeWarning) []domain.NodeWarning {
		var out []domain.NodeWarning
		for _, w := range ws {
			if w.Code == domain.WarningStoreAutovacuumOff || w.Code == domain.WarningStoreNeverAnalyzed {
				out = append(out, w)
			}
		}
		return out
	}
	ws := pick(n.App.Node.Reflection().Warnings)
	assert.Equal(t, ws, pick(healthWarnings(t, n)), "/healthz shows what the reflection shows")
	return ws
}

// The server's autovacuum off is raised by the service's first read, made
// when the node runs with the clock where the boot left it, since that
// read, on the reflection and /healthz, with one warning line; reflections
// and /healthz reads call no store.
// track_counts off raises the same.
func TestStoreMaintenance_AutovacuumOffIsRaisedByTheFirstRead(t *testing.T) {
	off := maintained()
	off.Autovacuum = false
	s := newMaintenanceStore(off)
	logs := &maintenanceLog{}
	n := maintenanceNode(t, s, logs)
	firstRead := n.Clock.Now() // the clock has not moved since the boot

	ws := storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, domain.NodeWarning{Code: domain.WarningStoreAutovacuumOff, Reason: serverOffWords, Since: firstRead}, ws[0])
	assert.Len(t, logs.matching("level=WARN", "Postgres autovacuum is off", "warning="+domain.WarningStoreAutovacuumOff), 1, "one line at the first read")

	reads := s.readCount()
	require.Equal(t, 1, reads, "one read, the service's first")
	for range 5 {
		_ = n.App.Node.Reflection()
		_ = healthWarnings(t, n)
	}
	assert.Equal(t, reads, s.readCount(), "a reflection and /healthz read the holder, never the store")

	noCounts := maintained()
	noCounts.TrackCounts = false
	noCounts.NeverAnalyzedUnknown = "the server collects no statistics (track_counts is off), so no analyze is recorded"
	n2 := maintenanceNode(t, newMaintenanceStore(noCounts), &maintenanceLog{})
	ws = storeWarnings(t, n2)
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningStoreAutovacuumOff, ws[0].Code)
	assert.Equal(t, serverOffWords, ws[0].Reason)
}

// Tables with autovacuum disabled by storage parameter: named, five then
// "and N more"; one table in the singular; with the server's off too, one
// warning whose words say both.
func TestStoreMaintenance_TablesDisabledByStorageParameter(t *testing.T) {
	seven := maintained()
	seven.Disabled = []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7"}
	ws := storeWarnings(t, maintenanceNode(t, newMaintenanceStore(seven), &maintenanceLog{}))
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningStoreAutovacuumOff, ws[0].Code)
	assert.Equal(t, sevenOffWords, ws[0].Reason)

	one := maintained()
	one.Disabled = []string{"agent"}
	ws = storeWarnings(t, maintenanceNode(t, newMaintenanceStore(one), &maintenanceLog{}))
	require.Len(t, ws, 1)
	assert.Equal(t, oneOffWords, ws[0].Reason)

	both := one
	both.Autovacuum = false
	ws = storeWarnings(t, maintenanceNode(t, newMaintenanceStore(both), &maintenanceLog{}))
	require.Len(t, ws, 1, "one warning")
	assert.Equal(t, serverOffWords+" "+oneOffWords, ws[0].Reason)
}

// Never analyzed is raised on the second read, never the first, and only
// for the tables in both; it keeps the Since of the read that first
// raised it while its words change, and goes with the read that finds
// none, each change one log line.
func TestStoreMaintenance_NeverAnalyzedNeedsTwoReads(t *testing.T) {
	first := maintained()
	first.NeverAnalyzed = []string{"agent", "outbox"}
	s := newMaintenanceStore(first)
	logs := &maintenanceLog{}
	n := maintenanceNode(t, s, logs)
	assert.Empty(t, storeWarnings(t, n), "a first read raises nothing")

	second := maintained()
	second.NeverAnalyzed = []string{"inbox", "outbox"}
	s.set(second, nil)
	reread(t, n, s)
	raisedAt := n.Clock.Now()
	ws := storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, domain.NodeWarning{Code: domain.WarningStoreNeverAnalyzed, Since: raisedAt,
		Reason: "1 table has grown past a page and was never analyzed: outbox. Plans for it are made without statistics. Run ANALYZE, and check that autovacuum reaches this database."}, ws[0],
		"only the table in both reads")
	assert.Len(t, logs.matching("level=WARN", "was never analyzed: outbox", "warning="+domain.WarningStoreNeverAnalyzed), 1)

	s.set(second, nil)
	reread(t, n, s)
	ws = storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, domain.NodeWarning{Code: domain.WarningStoreNeverAnalyzed, Since: raisedAt,
		Reason: "2 tables have grown past a page and were never analyzed: inbox, outbox. Plans for them are made without statistics. Run ANALYZE, and check that autovacuum reaches this database."}, ws[0],
		"its words change; its Since does not")
	assert.Len(t, logs.matching("level=WARN", "were never analyzed: inbox, outbox"), 1, "a change of words is one line")

	reread(t, n, s)
	assert.Len(t, logs.matching("never analyzed"), 2, "the same words again log nothing")

	s.set(maintained(), nil)
	reread(t, n, s)
	assert.Empty(t, storeWarnings(t, n), "cleared")
	assert.Len(t, logs.matching("level=INFO", "were never analyzed: inbox, outbox", "warning="+domain.WarningStoreNeverAnalyzed), 1, "one line when it clears")
}

// The warning clears with the first read that does not find it, and is
// raised again since the read that finds it again; a read that fails
// keeps the last answer, its Since too; nothing is read before the answer
// is five minutes old.
func TestStoreMaintenance_ClearedAndFailedReads(t *testing.T) {
	off := maintained()
	off.Autovacuum = false
	s := newMaintenanceStore(off)
	n := maintenanceNode(t, s, &maintenanceLog{})
	firstRead := n.Clock.Now() // the clock has not moved since the boot

	require.True(t, n.Timers.Await(1, 20*time.Second))
	n.Clock.Advance(5*time.Minute - time.Second)
	assert.Zero(t, n.Timers.Fire(), "not before five minutes")
	assert.Equal(t, 1, s.readCount())

	s.set(postgres.Maintenance{}, domain.Unavailable("postgres unavailable (injected)", nil))
	reread(t, n, s)
	ws := storeWarnings(t, n)
	require.Len(t, ws, 1, "a failed read keeps the last answer")
	assert.Equal(t, firstRead, ws[0].Since)

	s.set(off, nil)
	reread(t, n, s)
	ws = storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, firstRead, ws[0].Since, "still since the read that first raised it")

	s.set(maintained(), nil)
	reread(t, n, s)
	assert.Empty(t, storeWarnings(t, n), "cleared")

	s.set(off, nil)
	reread(t, n, s)
	ws = storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, n.Clock.Now(), ws[0].Since, "raised again since this read")
}

// A part the store could not read raises nothing, and is logged once per
// reason at warning level: the same reason read again logs nothing, a new
// one logs once.
func TestStoreMaintenance_UnknownRaisesNothingAndLogsOnce(t *testing.T) {
	why := "the node's role resolves no schema (current_schema() is null: it has USAGE on no schema of its search_path); grant it USAGE on the node's schema"
	unknown := postgres.Maintenance{Autovacuum: true, TrackCounts: true, DisabledUnknown: why, NeverAnalyzedUnknown: why}
	s := newMaintenanceStore(unknown)
	logs := &maintenanceLog{}
	n := maintenanceNode(t, s, logs)
	assert.Empty(t, storeWarnings(t, n))
	lines := logs.matching("level=WARN", "could not be read", "USAGE")
	require.Len(t, lines, 1, "logged once: %v", logs.matching())

	reread(t, n, s)
	reread(t, n, s)
	assert.Empty(t, storeWarnings(t, n))
	assert.Len(t, logs.matching("could not be read"), 1, "the same reason logs nothing more")

	settings := postgres.Maintenance{AutovacuumUnknown: "the server does not report autovacuum", TrackCounts: true, Schema: "public"}
	s.set(settings, nil)
	reread(t, n, s)
	assert.Empty(t, storeWarnings(t, n), "an unknown setting is not off")
	assert.Len(t, logs.matching("could not be read", "does not report autovacuum"), 1, "a new reason logs once")
}

// A node on the memory store or on SQLite has no account to read and
// raises neither warning, and arms no wait for one. A SQLite node's one wait
// is the statistics service's (store_optimize.go): six hours, not the five
// minutes of an account's read, so five minutes on the node's clock fire
// nothing.
func TestStoreMaintenance_NoneOnTheMemoryStoreOrSQLite(t *testing.T) {
	mem := arbortest.New(t, arbortest.WithFakeTimers())
	assert.Empty(t, storeWarnings(t, mem), "memory")
	assert.Zero(t, mem.Timers.Pending(), "memory: no wait armed")

	n := arbortest.New(t, arbortest.WithFakeTimers(), arbortest.WithSQLite())
	assert.Empty(t, storeWarnings(t, n), "sqlite")
	require.True(t, n.Timers.Await(1, 20*time.Second), "sqlite: the statistics service's wait")
	assert.Equal(t, 1, n.Timers.Pending(), "sqlite: that wait alone")
	n.Clock.Advance(5 * time.Minute)
	assert.Zero(t, n.Timers.Fire(), "sqlite: no wait of an account's read, which is five minutes")
}

// A boot never waits on the store's account: with the reader blocked, the
// node is built and runs, its reflection and /healthz are served with no
// store_* warning and without a read of their own, and the warning is
// raised once the service's first read, made after boot, returns.
func TestStoreMaintenance_TheBootDoesNotWait(t *testing.T) {
	off := maintained()
	off.Autovacuum = false
	s := newMaintenanceStore(off)
	s.gate, s.entered = make(chan struct{}), make(chan struct{}, 1)
	released := false
	release := func() {
		if !released {
			released = true
			close(s.gate)
		}
	}
	t.Cleanup(release) // a boot that waited is let go when the test ends

	booted := make(chan *arbortest.Node, 1)
	go func() { booted <- maintenanceNodeUnread(t, s, &maintenanceLog{}) }()
	var n *arbortest.Node
	select {
	case n = <-booted:
	case <-time.After(20 * time.Second):
		t.Fatalf("the boot waits on the blocked reader (reads begun: %d)", s.readCount())
	}

	select {
	case <-s.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the service's first read never began")
	}
	s.mu.Lock()
	reads, inFlight := s.reads, s.inFlight
	s.mu.Unlock()
	require.Equal(t, 1, inFlight, "the first read is still blocked once the boot is done (reads begun: %d): a read made in Build would have ended, by its bound, before Build returned", reads)
	assert.Empty(t, storeWarnings(t, n), "nothing raised while the first read is blocked")
	assert.Equal(t, reads, s.readCount(), "a reflection and /healthz call no reader")

	release()
	require.True(t, n.Timers.Await(1, 20*time.Second), "the next wait is armed once the first read returns")
	ws := storeWarnings(t, n)
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningStoreAutovacuumOff, ws[0].Code)
	assert.Equal(t, serverOffWords, ws[0].Reason)
}
