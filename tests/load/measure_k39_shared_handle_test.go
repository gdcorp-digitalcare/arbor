//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catsqlite "github.com/loaapp/arbor/catalog/store/sqlite"
	dirsqlite "github.com/loaapp/arbor/directory/store/sqlite"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingsqlite "github.com/loaapp/arbor/module/coding/store/sqlite"
	connsqlite "github.com/loaapp/arbor/module/connections/store/sqlite"
	memmod "github.com/loaapp/arbor/module/memory"
	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	outsqlite "github.com/loaapp/arbor/module/outbound/store/sqlite"
	qualitysqlite "github.com/loaapp/arbor/module/quality/store/sqlite"
	schedsqlite "github.com/loaapp/arbor/module/schedules/store/sqlite"
	secsqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// K-39 (docs/tasks.md): what the kernel's calls wait because the catalog, the
// directory, the secret plane and the modules share the SQLite store's one
// connection. Two arms over one workload, alternated:
//
//	shared    every plane and module on the kernel's handle ((*sqlite.Store).DB()),
//	          as a node on SQLite is built;
//	separate  the same stores on a second handle, a file of its own.
//
// Both arms hand the node the same stores through the root's options
// (WithCatalog, WithDirectory, WithSecretStore, WithOutboundStore,
// WithSchedulesStore, WithQualityStore, WithCodingStore, WithConnectionsStore,
// and the memory module through WithModule), so the only difference is the
// handle. The kernel's store is wrapped (k39Coord) to time every call by the
// wall clock, so the per-call distribution, which sqlite.Contention keeps only
// as a sum and a largest, can be had; the store's own counters (Contention:
// the mutex wait, the connection wait, the work, the pool's WaitCount and
// WaitDuration) are read as a growth over the run. The wrapper's time is a
// call's whole span (the wait for the mutex, for the connection and the
// work), so the kernel's wait is read as the difference between the arms, and
// the mean mutex wait and the largest from the counters.
//
// The workload: one agent whose turn reads the app's definition from the
// catalog, its settings, the memory module's declared note (pushed into each
// model call) and recalls and remembers it with the memory module's tools,
// the scripted model answering at once. N sessions run at once, each sending
// MEASURE_K39_TURNS messages (default 200) and waiting for the commit of the
// reply to each before the next. Not run in any suite (build tag measure):
//
//	go test -tags 'integration measure' -run '^TestMeasureK39SharedHandle$' -count=1 -v -timeout 60m ./tests/load/
//
// MEASURE_K39_SESSIONS (default "1,4"), MEASURE_K39_ROUNDS (default 2: each
// round runs both arms, the order swapped on every round), MEASURE_K39_JSON
// (a file for the results). It asserts nothing about the values.

const k39App = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You answer in one line.' })
  .wake({ debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25 });

export default bundle({
  app: 'k39-desk', roots: [desk], session: { exposed: [desk] },
  uses: { memory: { notes: { profile: { description: 'what the customer told us' } } } },
});
`

// k39Respond: the first model call of a turn recalls and remembers the
// profile note; the second answers.
func k39Respond(req model.Request) scripted.Reply {
	if scripted.Offers(req, "remember") && !scripted.CalledSinceUser(req, "remember") {
		return scripted.Calls(
			scripted.Call{Name: "recall", Args: map[string]any{"key": "profile"}},
			scripted.Call{Name: "remember", Args: map[string]any{"key": "profile", "text": "last: " + scripted.LastUserText(req)}})
	}
	return scripted.Text("noted")
}

// k39Rec keeps the wall time of every kernel call by method, and tells a
// session when its root's reply has been committed.
type k39Rec struct {
	mu      sync.Mutex
	on      bool
	calls   map[string][]time.Duration
	replies map[string]chan struct{}
}

func (r *k39Rec) start(method string) func() {
	t0 := time.Now()
	return func() {
		d := time.Since(t0)
		r.mu.Lock()
		if r.on {
			r.calls[method] = append(r.calls[method], d)
		}
		r.mu.Unlock()
	}
}

func (r *k39Rec) reset(on bool) {
	r.mu.Lock()
	r.on, r.calls = on, map[string][]time.Duration{}
	r.mu.Unlock()
}

func (r *k39Rec) replyChan(agent string) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := make(chan struct{}, 4096)
	r.replies[agent] = ch
	return ch
}

type k39Coord struct {
	domain.CoordinationStore
	rec *k39Rec
}

func (c *k39Coord) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	defer c.rec.start("CommitStep")()
	err := c.CoordinationStore.CommitStep(ctx, cm, now)
	if err == nil {
		for _, s := range cm.Out.Send {
			if s.To == domain.ToOutside {
				c.rec.mu.Lock()
				ch := c.rec.replies[cm.AgentID]
				c.rec.mu.Unlock()
				if ch != nil {
					ch <- struct{}{}
				}
				break
			}
		}
	}
	return err
}

// k39Dist is a distribution of durations in milliseconds.
type k39Dist struct {
	N       int     `json:"n"`
	P50     float64 `json:"p50_ms"`
	P99     float64 `json:"p99_ms"`
	Max     float64 `json:"max_ms"`
	Mean    float64 `json:"mean_ms"`
	TotalMS float64 `json:"total_ms"`
}

func k39Of(ds []time.Duration) k39Dist {
	if len(ds) == 0 {
		return k39Dist{}
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	at := func(q float64) float64 {
		i := int(float64(len(s))*q + 0.5)
		if i >= len(s) {
			i = len(s) - 1
		}
		return float64(s[i].Microseconds()) / 1000
	}
	var sum time.Duration
	for _, d := range s {
		sum += d
	}
	tot := float64(sum.Microseconds()) / 1000
	return k39Dist{N: len(s), P50: at(0.5), P99: at(0.99), Max: float64(s[len(s)-1].Microseconds()) / 1000, Mean: tot / float64(len(s)), TotalMS: tot}
}

// k39Result is one arm at one concurrency, one round.
type k39Result struct {
	Arm         string  `json:"arm"`
	Sessions    int     `json:"sessions"`
	Round       int     `json:"round"`
	TurnsEach   int     `json:"turns_each"`
	WallMS      float64 `json:"wall_ms"`
	TurnsPerSec float64 `json:"turns_per_sec"`
	Turn        k39Dist `json:"turn"`
	KernelCall  k39Dist `json:"kernel_call_wall_all"`
	Commit      k39Dist `json:"kernel_call_wall_commit_step"`
	// the kernel store's own counters, grown over the run
	Calls            int64   `json:"kernel_calls"`
	MutexWaitTotalMS float64 `json:"kernel_mutex_wait_total_ms"`
	MutexWaitMeanMS  float64 `json:"kernel_mutex_wait_mean_ms"`
	MutexWaitMaxMS   float64 `json:"kernel_mutex_wait_max_ms"` // the largest since the store opened (warm-up included)
	ConnWaitTotalMS  float64 `json:"kernel_connection_wait_total_ms"`
	WorkTotalMS      float64 `json:"kernel_work_total_ms"`
	PoolWaitCount    int64   `json:"kernel_pool_wait_count"`
	PoolWaitMS       float64 `json:"kernel_pool_wait_ms"`
	// the second handle's pool (separate arm): the planes' and modules' own
	PlanePoolWaitCount int64   `json:"planes_pool_wait_count,omitempty"`
	PlanePoolWaitMS    float64 `json:"planes_pool_wait_ms,omitempty"`
}

func k39Sum(c sqlite.Contention) (calls int64, mutex, conn, work, maxMutex time.Duration) {
	for _, m := range c.Methods {
		calls += m.Calls
		mutex += m.MutexWait
		conn += m.ConnWait
		work += m.Work
		maxMutex = max(maxMutex, m.MaxMutexWait)
	}
	return
}

func k39Ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func k39Run(t *testing.T, arm string, sessions, turns, round int) k39Result {
	t.Helper()
	dir := t.TempDir()
	// arbortest.OpenSQLite, never a bare open (TestNoTestUnderTestsOpensSQLiteBare);
	// the separate arm's planes take a store of their own on a second file
	kernel := arbortest.OpenSQLite(t, filepath.Join(dir, "kernel.db"))
	closers := []func() error{kernel.Close}
	planes := kernel
	if arm == "separate" {
		planes = arbortest.OpenSQLite(t, filepath.Join(dir, "planes.db"))
		closers = append(closers, planes.Close)
	}
	db := planes.DB()
	cat, err := catsqlite.New(db)
	require.NoError(t, err)
	dirs, err := dirsqlite.New(db)
	require.NoError(t, err)
	sec, err := secsqlite.New(db)
	require.NoError(t, err)
	mem, err := memsqlite.New(db)
	require.NoError(t, err)
	out, err := outsqlite.New(db)
	require.NoError(t, err)
	sched, err := schedsqlite.New(db)
	require.NoError(t, err)
	qual, err := qualitysqlite.New(db)
	require.NoError(t, err)
	cod, err := codingsqlite.New(db)
	require.NoError(t, err)
	conn, err := connsqlite.New(db)
	require.NoError(t, err)

	rec := &k39Rec{calls: map[string][]time.Duration{}, replies: map[string]chan struct{}{}}
	coord := &k39Coord{CoordinationStore: kernel, rec: rec}
	n := arbortest.New(t, arbortest.WithResponder(k39Respond),
		arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = "node-k39" }),
		arbortest.WithArborOptions(
			arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), func(context.Context) error {
				var errs []error
				for i := len(closers) - 1; i >= 0; i-- {
					errs = append(errs, closers[i]())
				}
				return errors.Join(errs...)
			}),
			arbor.WithClock(arbor.SystemClock{}), arbor.WithIDs(arbor.UUIDGen{}),
			arbor.WithCatalog(cat), arbor.WithDirectory(dirs), arbor.WithSecretStore(sec),
			arbor.WithOutboundStore(out), arbor.WithSchedulesStore(sched), arbor.WithQualityStore(qual),
			arbor.WithCodingStore(cod), arbor.WithConnectionsStore(conn),
			arbor.WithModule(memmod.New(mem, arbor.SystemClock{}))))
	return k39Drive(t, n, rec, kernel, planes, arm, sessions, turns, round)
}

func k39Drive(t *testing.T, n *arbortest.Node, rec *k39Rec, kernel, planes *sqlite.Store, arm string, sessions, turns, round int) k39Result {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(k39App)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})

	type seat struct {
		sid, agent string
		ch         chan struct{}
	}
	seats := make([]seat, sessions)
	for i := range seats {
		ses := n.Open(app, nil)
		seats[i] = seat{sid: ses.Session.ID, agent: ses.Roots["desk"]}
		seats[i].ch = rec.replyChan(seats[i].agent)
	}
	say := func(s seat, i int) time.Duration {
		t0 := time.Now()
		n.Say(s.sid, "desk", loadTurns[i%len(loadTurns)], arbortest.ServiceCaller)
		select {
		case <-s.ch:
		case <-time.After(2 * time.Minute): // a hang guard
			require.FailNow(t, "no reply", "session %s turn %d", s.sid, i)
		}
		return time.Since(t0)
	}
	// warm-up: a few turns of each session, not measured
	for _, s := range seats {
		for i := range 5 {
			say(s, i)
		}
	}
	for _, s := range seats {
		n.WaitQuiet(s.sid)
	}
	rec.reset(true)
	before, planesBefore := kernel.Contention(), planes.Contention()
	durs := make([][]time.Duration, sessions)
	var wg sync.WaitGroup
	began := time.Now()
	for k, s := range seats {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range turns {
				durs[k] = append(durs[k], say(s, i))
			}
		}()
	}
	wg.Wait()
	wall := time.Since(began)
	after, planesAfter := kernel.Contention(), planes.Contention()
	rec.mu.Lock()
	rec.on = false
	var all []time.Duration
	for _, ds := range rec.calls {
		all = append(all, ds...)
	}
	commit := rec.calls["CommitStep"]
	rec.mu.Unlock()
	var turnDs []time.Duration
	for _, ds := range durs {
		turnDs = append(turnDs, ds...)
	}
	c0, m0, k0, w0, _ := k39Sum(before)
	c1, m1, k1, w1, mx := k39Sum(after)
	r := k39Result{Arm: arm, Sessions: sessions, Round: round, TurnsEach: turns, WallMS: k39Ms(wall),
		TurnsPerSec: float64(len(turnDs)) / wall.Seconds(), Turn: k39Of(turnDs), KernelCall: k39Of(all), Commit: k39Of(commit),
		Calls: c1 - c0, MutexWaitTotalMS: k39Ms(m1 - m0), ConnWaitTotalMS: k39Ms(k1 - k0), WorkTotalMS: k39Ms(w1 - w0), MutexWaitMaxMS: k39Ms(mx),
		PoolWaitCount: after.Pool.WaitCount - before.Pool.WaitCount, PoolWaitMS: k39Ms(after.Pool.WaitDuration - before.Pool.WaitDuration)}
	r.MutexWaitMeanMS = r.MutexWaitTotalMS / float64(max(r.Calls, 1))
	if planes != kernel {
		r.PlanePoolWaitCount = planesAfter.Pool.WaitCount - planesBefore.Pool.WaitCount
		r.PlanePoolWaitMS = k39Ms(planesAfter.Pool.WaitDuration - planesBefore.Pool.WaitDuration)
	}
	return r
}

func k39Lines(r k39Result) []string {
	p := fmt.Sprintf("MEASURE k39 arm=%s sessions=%d round=%d", r.Arm, r.Sessions, r.Round)
	f := func(name string, v any) string { return fmt.Sprintf("%s %s=%v", p, name, v) }
	g := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	out := []string{
		f("turns", r.Turn.N), f("turns_per_sec", g(r.TurnsPerSec)),
		f("turn_p50_ms", g(r.Turn.P50)), f("turn_p99_ms", g(r.Turn.P99)), f("turn_max_ms", g(r.Turn.Max)),
		f("kernel_calls", r.Calls),
		f("kernel_call_wall_p50_ms", g(r.KernelCall.P50)), f("kernel_call_wall_p99_ms", g(r.KernelCall.P99)), f("kernel_call_wall_max_ms", g(r.KernelCall.Max)),
		f("commit_wall_p50_ms", g(r.Commit.P50)), f("commit_wall_p99_ms", g(r.Commit.P99)), f("commit_wall_max_ms", g(r.Commit.Max)),
		f("kernel_mutex_wait_mean_ms", g(r.MutexWaitMeanMS)), f("kernel_mutex_wait_total_ms", g(r.MutexWaitTotalMS)), f("kernel_mutex_wait_max_ms", g(r.MutexWaitMaxMS)),
		f("kernel_connection_wait_total_ms", g(r.ConnWaitTotalMS)), f("kernel_work_total_ms", g(r.WorkTotalMS)),
		f("kernel_pool_wait_count", r.PoolWaitCount), f("kernel_pool_wait_ms", g(r.PoolWaitMS)),
	}
	if r.Arm == "separate" {
		out = append(out, f("planes_pool_wait_count", r.PlanePoolWaitCount), f("planes_pool_wait_ms", g(r.PlanePoolWaitMS)))
	}
	return out
}

func TestMeasureK39SharedHandle(t *testing.T) {
	turns := measureEnv(t, "MEASURE_K39_TURNS", 200)
	rounds := measureEnv(t, "MEASURE_K39_ROUNDS", 2)
	counts := measureInts(t, "MEASURE_K39_SESSIONS", []int{1, 4})
	t.Logf("load average before: %s", loadAverage())
	var results []k39Result
	for _, sessions := range counts {
		for round := 1; round <= rounds; round++ {
			arms := []string{"shared", "separate"}
			if round%2 == 0 {
				arms = []string{"separate", "shared"}
			}
			for _, arm := range arms {
				t.Run(fmt.Sprintf("%s/sessions=%d/round=%d", arm, sessions, round), func(t *testing.T) {
					r := k39Run(t, arm, sessions, turns, round)
					results = append(results, r)
					for _, l := range k39Lines(r) {
						t.Log(l)
					}
				})
			}
		}
	}
	// the figure the question needs: per concurrency, the arms' medians over the rounds
	for _, sessions := range counts {
		for _, arm := range []string{"shared", "separate"} {
			var rs []k39Result
			for _, r := range results {
				if r.Arm == arm && r.Sessions == sessions {
					rs = append(rs, r)
				}
			}
			if len(rs) == 0 {
				continue
			}
			med := func(f func(k39Result) float64) float64 {
				var v []float64
				for _, r := range rs {
					v = append(v, f(r))
				}
				sort.Float64s(v)
				return v[len(v)/2]
			}
			t.Logf("MEASURE k39 summary arm=%s sessions=%d rounds=%d turn_p50_ms=%.3f turn_p99_ms=%.3f turns_per_sec=%.1f kernel_call_wall_p50_ms=%.3f kernel_call_wall_p99_ms=%.3f commit_wall_p99_ms=%.3f kernel_mutex_wait_mean_ms=%.4f kernel_pool_wait_count=%.0f kernel_pool_wait_ms=%.3f (median of rounds)",
				arm, sessions, len(rs),
				med(func(r k39Result) float64 { return r.Turn.P50 }), med(func(r k39Result) float64 { return r.Turn.P99 }), med(func(r k39Result) float64 { return r.TurnsPerSec }),
				med(func(r k39Result) float64 { return r.KernelCall.P50 }), med(func(r k39Result) float64 { return r.KernelCall.P99 }), med(func(r k39Result) float64 { return r.Commit.P99 }),
				med(func(r k39Result) float64 { return r.MutexWaitMeanMS }), med(func(r k39Result) float64 { return float64(r.PoolWaitCount) }), med(func(r k39Result) float64 { return r.PoolWaitMS }))
		}
	}
	t.Logf("load average after: %s", loadAverage())
	if path := os.Getenv("MEASURE_K39_JSON"); path != "" {
		raw, err := json.MarshalIndent(results, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}
}

func (c *k39Coord) AckLifecycleCall(a0 context.Context, a1 string, a2 int64) error {
	defer c.rec.start("AckLifecycleCall")()
	return c.CoordinationStore.AckLifecycleCall(a0, a1, a2)
}

func (c *k39Coord) ActorLedger(a0 context.Context, a1 string, a2 string, a3 int64, a4 int, a5 bool) ([]domain.ActorEntry, error) {
	defer c.rec.start("ActorLedger")()
	return c.CoordinationStore.ActorLedger(a0, a1, a2, a3, a4, a5)
}

func (c *k39Coord) AdvanceClock(a0 context.Context, a1 string, a2 time.Duration, a3 time.Time) (domain.ClockAdvance, error) {
	defer c.rec.start("AdvanceClock")()
	return c.CoordinationStore.AdvanceClock(a0, a1, a2, a3)
}

func (c *k39Coord) AppendEvents(a0 context.Context, a1 string, a2 []domain.LedgerEvent, a3 time.Time) error {
	defer c.rec.start("AppendEvents")()
	return c.CoordinationStore.AppendEvents(a0, a1, a2, a3)
}

func (c *k39Coord) ArchiveSession(a0 context.Context, a1 string, a2 domain.SessionArchive) error {
	defer c.rec.start("ArchiveSession")()
	return c.CoordinationStore.ArchiveSession(a0, a1, a2)
}

func (c *k39Coord) ClaimAgent(a0 context.Context, a1 string, a2 string, a3 time.Duration, a4 time.Time) (domain.Claim, bool, error) {
	defer c.rec.start("ClaimAgent")()
	return c.CoordinationStore.ClaimAgent(a0, a1, a2, a3, a4)
}

func (c *k39Coord) ClaimDue(a0 context.Context, a1 string, a2 time.Duration, a3 int, a4 time.Time) ([]domain.Claim, error) {
	defer c.rec.start("ClaimDue")()
	return c.CoordinationStore.ClaimDue(a0, a1, a2, a3, a4)
}

func (c *k39Coord) CreateSession(a0 context.Context, a1 domain.Session, a2 []domain.Agent, a3 []domain.Message, a4 []domain.Binding) error {
	defer c.rec.start("CreateSession")()
	return c.CoordinationStore.CreateSession(a0, a1, a2, a3, a4)
}

func (c *k39Coord) DeferLifecycleCall(a0 context.Context, a1 string, a2 int64, a3 time.Time) error {
	defer c.rec.start("DeferLifecycleCall")()
	return c.CoordinationStore.DeferLifecycleCall(a0, a1, a2, a3)
}

func (c *k39Coord) DeleteSession(a0 context.Context, a1 string) (bool, error) {
	defer c.rec.start("DeleteSession")()
	return c.CoordinationStore.DeleteSession(a0, a1)
}

func (c *k39Coord) EnsureRootInstance(a0 context.Context, a1 domain.RootInstance, a2 time.Time) (domain.Agent, bool, error) {
	defer c.rec.start("EnsureRootInstance")()
	return c.CoordinationStore.EnsureRootInstance(a0, a1, a2)
}

func (c *k39Coord) FindSessions(a0 context.Context, a1 domain.SessionFilter) ([]domain.Session, error) {
	defer c.rec.start("FindSessions")()
	return c.CoordinationStore.FindSessions(a0, a1)
}

func (c *k39Coord) ForkSession(a0 context.Context, a1 domain.ForkCmd, a2 time.Time) (domain.Session, error) {
	defer c.rec.start("ForkSession")()
	return c.CoordinationStore.ForkSession(a0, a1, a2)
}

func (c *k39Coord) GetAgent(a0 context.Context, a1 string) (domain.Agent, error) {
	defer c.rec.start("GetAgent")()
	return c.CoordinationStore.GetAgent(a0, a1)
}

func (c *k39Coord) GetSession(a0 context.Context, a1 string) (domain.Session, error) {
	defer c.rec.start("GetSession")()
	return c.CoordinationStore.GetSession(a0, a1)
}

func (c *k39Coord) IdentifyParticipant(a0 context.Context, a1 string, a2 string, a3 string, a4 domain.Audience, a5 []string, a6 time.Time) (domain.Participant, error) {
	defer c.rec.start("IdentifyParticipant")()
	return c.CoordinationStore.IdentifyParticipant(a0, a1, a2, a3, a4, a5, a6)
}

func (c *k39Coord) ImportSession(a0 context.Context, a1 domain.ImportCmd, a2 time.Time) (domain.Session, error) {
	defer c.rec.start("ImportSession")()
	return c.CoordinationStore.ImportSession(a0, a1, a2)
}

func (c *k39Coord) InsertMessage(a0 context.Context, a1 domain.Message, a2 time.Time) (int64, bool, error) {
	defer c.rec.start("InsertMessage")()
	return c.CoordinationStore.InsertMessage(a0, a1, a2)
}

func (c *k39Coord) JoinParticipant(a0 context.Context, a1 string, a2 domain.Participant, a3 int) (domain.Participant, error) {
	defer c.rec.start("JoinParticipant")()
	return c.CoordinationStore.JoinParticipant(a0, a1, a2, a3)
}

func (c *k39Coord) KillSubtree(a0 context.Context, a1 string, a2 time.Time) (int, error) {
	defer c.rec.start("KillSubtree")()
	return c.CoordinationStore.KillSubtree(a0, a1, a2)
}

func (c *k39Coord) LeaveParticipant(a0 context.Context, a1 string, a2 string, a3 time.Time) (domain.Participant, error) {
	defer c.rec.start("LeaveParticipant")()
	return c.CoordinationStore.LeaveParticipant(a0, a1, a2, a3)
}

func (c *k39Coord) LedgerEvents(a0 context.Context, a1 string, a2 []string, a3 int64, a4 int) ([]domain.LedgerEntry, error) {
	defer c.rec.start("LedgerEvents")()
	return c.CoordinationStore.LedgerEvents(a0, a1, a2, a3, a4)
}

func (c *k39Coord) LedgerSince(a0 context.Context, a1 string, a2 int64, a3 int) ([]domain.LedgerEntry, error) {
	defer c.rec.start("LedgerSince")()
	return c.CoordinationStore.LedgerSince(a0, a1, a2, a3)
}

func (c *k39Coord) ListAgents(a0 context.Context, a1 string) ([]domain.Agent, error) {
	defer c.rec.start("ListAgents")()
	return c.CoordinationStore.ListAgents(a0, a1)
}

func (c *k39Coord) ListBindings(a0 context.Context, a1 string) ([]domain.Binding, error) {
	defer c.rec.start("ListBindings")()
	return c.CoordinationStore.ListBindings(a0, a1)
}

func (c *k39Coord) ListPartitions(a0 context.Context, a1 string) ([]domain.PartitionSummary, error) {
	defer c.rec.start("ListPartitions")()
	return c.CoordinationStore.ListPartitions(a0, a1)
}

func (c *k39Coord) LoadSteps(a0 context.Context, a1 string, a2 int64) ([]domain.TurnStep, error) {
	defer c.rec.start("LoadSteps")()
	return c.CoordinationStore.LoadSteps(a0, a1, a2)
}

func (c *k39Coord) MarkDelivered(a0 context.Context, a1 string, a2 int64, a3 time.Time) error {
	defer c.rec.start("MarkDelivered")()
	return c.CoordinationStore.MarkDelivered(a0, a1, a2, a3)
}

func (c *k39Coord) OutsideSince(a0 context.Context, a1 string, a2 int64, a3 int) ([]domain.OutsideEntry, error) {
	defer c.rec.start("OutsideSince")()
	return c.CoordinationStore.OutsideSince(a0, a1, a2, a3)
}

func (c *k39Coord) OwedLifecycleCalls(a0 context.Context, a1 string, a2 int) ([]domain.LifecycleCall, error) {
	defer c.rec.start("OwedLifecycleCalls")()
	return c.CoordinationStore.OwedLifecycleCalls(a0, a1, a2)
}

func (c *k39Coord) PeekDue(a0 context.Context, a1 string, a2 time.Time) ([]domain.Message, error) {
	defer c.rec.start("PeekDue")()
	return c.CoordinationStore.PeekDue(a0, a1, a2)
}

func (c *k39Coord) ReleaseLease(a0 context.Context, a1 string, a2 int64) error {
	defer c.rec.start("ReleaseLease")()
	return c.CoordinationStore.ReleaseLease(a0, a1, a2)
}

func (c *k39Coord) RenewLeases(a0 context.Context, a1 string, a2 []string, a3 time.Duration, a4 time.Time) ([]string, error) {
	defer c.rec.start("RenewLeases")()
	return c.CoordinationStore.RenewLeases(a0, a1, a2, a3, a4)
}

func (c *k39Coord) SessionSnapshot(a0 context.Context, a1 domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	defer c.rec.start("SessionSnapshot")()
	return c.CoordinationStore.SessionSnapshot(a0, a1)
}

func (c *k39Coord) SetCaps(a0 context.Context, a1 string, a2 string, a3 []domain.Cap) error {
	defer c.rec.start("SetCaps")()
	return c.CoordinationStore.SetCaps(a0, a1, a2, a3)
}

func (c *k39Coord) StreamBacklog(a0 context.Context, a1 domain.StreamQuery) ([]domain.StreamEntry, error) {
	defer c.rec.start("StreamBacklog")()
	return c.CoordinationStore.StreamBacklog(a0, a1)
}

func (c *k39Coord) Sweep(a0 context.Context, a1 time.Time) (domain.SweepResult, error) {
	defer c.rec.start("Sweep")()
	return c.CoordinationStore.Sweep(a0, a1)
}

func (c *k39Coord) TallySessions(a0 context.Context, a1 domain.SessionFilter, a2 domain.TallyQuery) (domain.SessionTally, error) {
	defer c.rec.start("TallySessions")()
	return c.CoordinationStore.TallySessions(a0, a1, a2)
}

func (c *k39Coord) TerminateSession(a0 context.Context, a1 string, a2 time.Time) (int, error) {
	defer c.rec.start("TerminateSession")()
	return c.CoordinationStore.TerminateSession(a0, a1, a2)
}

func (c *k39Coord) TerminateSubtree(a0 context.Context, a1 string, a2 time.Time) (int, error) {
	defer c.rec.start("TerminateSubtree")()
	return c.CoordinationStore.TerminateSubtree(a0, a1, a2)
}
