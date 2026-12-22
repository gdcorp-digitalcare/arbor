package schedules_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/schedules"
	schedmem "github.com/loaapp/arbor/module/schedules/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// t0 is a Sunday, 08:59 UTC.
var t0 = time.Date(2026, 10, 11, 8, 59, 0, 0, time.UTC)

// source gives the schedules it holds.
type source struct {
	mu     sync.Mutex
	scheds []domain.Schedule
	err    error
}

func (s *source) Schedules(context.Context) ([]domain.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.Schedule(nil), s.scheds...), s.err
}

func (s *source) set(scheds ...domain.Schedule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheds = scheds
}

// post is one post the poster was asked for.
type post struct {
	app, name, partition string
	tick                 time.Time
}

// poster records the posts and answers with its script: the running
// session Running reports, the errors the next posts fail with.
type poster struct {
	mu       sync.Mutex
	running  string
	lasts    []string
	errs     []error
	posts    []post
	sessions int
	opened   map[string]string // the session a schedule's tick post opened
}

// Running answers as the use case does: the session this tick's own post
// opened is running and its own; the scripted one is an earlier tick's.
func (p *poster) Running(_ context.Context, s domain.Schedule, last string, tick time.Time) (string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lasts = append(p.lasts, last)
	if id, ok := p.opened[firingKey(s, tick)]; ok {
		return id, true, nil
	}
	return p.running, false, nil
}

func (p *poster) Post(_ context.Context, s domain.Schedule, tick time.Time) (schedules.Posted, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, post{s.App, s.Name, s.Partition, tick})
	if len(p.errs) > 0 {
		err := p.errs[0]
		p.errs = p.errs[1:]
		if err != nil {
			return schedules.Posted{}, err
		}
	}
	key := firingKey(s, tick)
	if id, ok := p.opened[key]; ok { // idempotent on the tick
		return schedules.Posted{Session: id}, nil
	}
	p.sessions++
	id := "s" + string(rune('0'+p.sessions))
	if p.opened == nil {
		p.opened = map[string]string{}
	}
	p.opened[key] = id
	return schedules.Posted{Session: id, Opened: true}, nil
}

func (p *poster) made() []post {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]post(nil), p.posts...)
}

func firingKey(s domain.Schedule, tick time.Time) string { return s.Name + "@" + tick.String() }

// observer records the outcomes.
type observer struct {
	mu       sync.Mutex
	outcomes []string
}

func (o *observer) Fire(ctx context.Context, _ domain.Schedule, _ time.Time) (context.Context, func(string, string, error)) {
	return ctx, func(outcome, _ string, _ error) {
		o.mu.Lock()
		o.outcomes = append(o.outcomes, outcome)
		o.mu.Unlock()
	}
}

type fixture struct {
	m      *schedules.Module
	store  *schedmem.Store
	clock  *memory.Clock
	source *source
	poster *poster
	obs    *observer
}

func newFixture(t *testing.T, scheds ...domain.Schedule) *fixture {
	t.Helper()
	f := &fixture{store: schedmem.New(), clock: memory.NewClock(t0), source: &source{scheds: scheds}, poster: &poster{}, obs: &observer{}}
	f.m = f.node(t, "n1")
	return f
}

// node is a module on the fixture's store, source and poster: another
// node of the same deployment.
func (f *fixture) node(t *testing.T, id string) *schedules.Module {
	t.Helper()
	m, err := schedules.New(schedules.Deps{Store: f.store, Source: f.source, Poster: f.poster, Clock: f.clock, Observer: f.obs, Node: id,
		BackoffBase: 10 * time.Second, BackoffMax: time.Minute, Keep: 10})
	require.NoError(t, err)
	return m
}

func (f *fixture) status(t *testing.T, name string) schedules.Status {
	t.Helper()
	st, err := f.m.Status(context.Background(), "brief", 0)
	require.NoError(t, err)
	s, ok := st[name]
	require.True(t, ok, "no run of %s", name)
	return s
}

func hourly(name string) domain.Schedule {
	return domain.Schedule{App: "brief", Name: name, Spec: "0 * * * *", Partition: "acme", Overlap: domain.ScheduleOverlapSkip,
		Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"brief me"}`), Armed: true}
}

func TestModulePassesTheHarness(t *testing.T) {
	f := newFixture(t)
	moduletest.Run(t, f.m, moduletest.Spec{})
}

// A bundle never declares the module under uses: its schedules are
// bundle({ schedules }).
func TestDeclareRefusesUses(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Declare(json.RawMessage(`{"morning":{"text":"x"}}`))
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// Armed, the run waits for its tick; at the tick it fires once, a post to
// the partition, and moves to the next tick.
func TestATickFiresOnce(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	ctx := context.Background()
	due := f.m.Pass(ctx)
	assert.Equal(t, t0.Add(time.Minute), due, "armed: due at 09:00")
	assert.Empty(t, f.poster.made())
	run := f.status(t, "morning").Run
	assert.Equal(t, "0 * * * *", run.Spec)
	assert.Equal(t, t0.Add(time.Minute), schedules.NextRun(run))

	f.clock.Set(t0.Add(time.Minute))
	due = f.m.Pass(ctx)
	require.Len(t, f.poster.made(), 1)
	assert.Equal(t, post{"brief", "morning", "acme", t0.Add(time.Minute)}, f.poster.made()[0])
	assert.Equal(t, t0.Add(61*time.Minute), due, "the next tick: 10:00")
	st := f.status(t, "morning")
	assert.Equal(t, domain.ScheduleFired, st.Run.LastOutcome)
	assert.Equal(t, "s1", st.Run.LastSession)
	require.Len(t, st.Firings, 1)
	assert.Equal(t, schedules.Firing{App: "brief", Name: "morning", Tick: t0.Add(time.Minute), At: t0.Add(time.Minute), Outcome: domain.ScheduleFired, Session: "s1", Opened: true}, st.Firings[0])
	assert.Equal(t, []string{domain.ScheduleFired}, f.obs.outcomes)

	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 1, "a pass again in the same minute fires nothing")
}

// skip, the default: a running session in the partition drops the
// firing, recorded as skipped with the session it deferred to; allow
// posts anyway.
func TestOverlapSkipAndAllow(t *testing.T) {
	skip := hourly("skip")
	allow := hourly("allow")
	allow.Overlap = domain.ScheduleOverlapAllow
	f := newFixture(t, skip, allow)
	f.poster.running = "s-running"
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(time.Minute))
	f.m.Pass(ctx)

	posts := f.poster.made()
	require.Len(t, posts, 1, "only allow posted")
	assert.Equal(t, "allow", posts[0].name)
	st := f.status(t, "skip")
	assert.Equal(t, domain.ScheduleSkipped, st.Run.LastOutcome)
	assert.Equal(t, "s-running", st.Run.LastSession)
	assert.Equal(t, t0.Add(61*time.Minute), st.Run.NextAt, "a skip moves to the next tick")
	assert.Equal(t, domain.ScheduleSkipped, st.Firings[0].Outcome)
	assert.Equal(t, domain.ScheduleFired, f.status(t, "allow").Run.LastOutcome)
	assert.ElementsMatch(t, []string{domain.ScheduleSkipped, domain.ScheduleFired}, f.obs.outcomes)

	// the overlap question carries the session the schedule last reached
	f.poster.running = ""
	f.clock.Set(t0.Add(61 * time.Minute))
	f.m.Pass(ctx)
	assert.Contains(t, f.poster.lasts, "s-running")
}

// A node that posted a tick (opening its session) and died before the
// record: the tick taken again after the lease finds that session running
// and records fired with it, not skipped, and posts nothing more.
func TestAFiringMadeAgainAfterANodesDeathIsFiredNotSkipped(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	n2 := f.node(t, "n2")
	ctx := context.Background()
	f.m.Pass(ctx)
	tick := t0.Add(time.Minute)
	f.clock.Set(tick)
	f.store.FailNext(schedmem.OpRecord, 1) // n1 posts, then dies before its record
	f.m.Pass(ctx)
	require.Len(t, f.poster.made(), 1)
	assert.Empty(t, f.status(t, "morning").Firings)

	f.clock.Set(tick.Add(schedules.DefaultLeaseTTL + time.Second))
	n2.Pass(ctx)
	assert.Len(t, f.poster.made(), 1, "the firing made again posts nothing new")
	st := f.status(t, "morning")
	require.Len(t, st.Firings, 1)
	assert.Equal(t, domain.ScheduleFired, st.Firings[0].Outcome)
	assert.Equal(t, "s1", st.Firings[0].Session, "the session the first post opened")
	assert.True(t, st.Firings[0].Opened)
	assert.Equal(t, "s1", st.Run.LastSession)
}

// A session still running from an earlier tick skips the tick even when an
// own session of another tick exists.
func TestARunningSessionOfAnEarlierTickStillSkips(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	f.poster.running = "s-earlier"
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(time.Minute))
	f.m.Pass(ctx)
	assert.Empty(t, f.poster.made())
	st := f.status(t, "morning")
	assert.Equal(t, domain.ScheduleSkipped, st.Run.LastOutcome)
	assert.Equal(t, "s-earlier", st.Run.LastSession)
}

// A paused schedule computes its next run but does not fire, and logs
// nothing; resumed, it fires at its next tick, not at once.
func TestAPausedScheduleDoesNotFire(t *testing.T) {
	s := hourly("morning")
	s.Paused = true
	f := newFixture(t, s)
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(2 * time.Minute))
	due := f.m.Pass(ctx)
	assert.Empty(t, f.poster.made())
	assert.Equal(t, t0.Add(61*time.Minute), due)
	st := f.status(t, "morning")
	assert.Equal(t, t0.Add(61*time.Minute), schedules.NextRun(st.Run), "the next run is shown")
	assert.Empty(t, st.Firings)

	s.Paused = false
	f.source.set(s)
	f.clock.Set(t0.Add(30 * time.Minute))
	f.m.Pass(ctx)
	assert.Empty(t, f.poster.made(), "resumed: it waits for its tick")
	f.clock.Set(t0.Add(61 * time.Minute))
	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 1)
}

// A node down across several ticks fires the missed tick once on its next
// pass, then waits for the next tick after now.
func TestAMissedTickFiresOnce(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(3*time.Hour + 30*time.Second)) // 11:59:30: the 09:00, 10:00 and 11:00 ticks passed
	due := f.m.Pass(ctx)
	posts := f.poster.made()
	require.Len(t, posts, 1, "once, not once per missed tick")
	assert.Equal(t, t0.Add(time.Minute), posts[0].tick, "the tick it was due at")
	assert.Equal(t, t0.Add(181*time.Minute), due, "the next: 12:00")
	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 1)
}

// Another node holding the tick's lease fires it; this node does not, and
// takes the tick over only once that lease has run out.
func TestTheLeaseHeldByAnotherNode(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	ctx := context.Background()
	f.m.Pass(ctx)
	tick := t0.Add(time.Minute)
	f.clock.Set(tick)
	ok, err := f.store.Claim(ctx, "brief", "morning", tick, "n2", tick.Add(30*time.Second), tick)
	require.NoError(t, err)
	require.True(t, ok)

	due := f.m.Pass(ctx)
	assert.Empty(t, f.poster.made(), "n2 holds the tick")
	assert.Equal(t, tick.Add(30*time.Second), due, "this node looks again when the lease runs out")

	f.clock.Set(tick.Add(31 * time.Second)) // n2 died before recording
	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 1, "the tick is taken over")
}

// Two nodes passing at the tick: one fires it.
func TestTwoNodesFireATickOnce(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	n2 := f.node(t, "n2")
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(time.Minute))
	var wg sync.WaitGroup
	for _, m := range []*schedules.Module{f.m, n2} {
		wg.Add(1)
		go func() { defer wg.Done(); m.Pass(ctx) }()
	}
	wg.Wait()
	assert.Len(t, f.poster.made(), 1)
}

// A failed post is recorded and retried on its tick with backoff, then
// recorded as fired; a failure no retry cures waits for the next tick.
func TestAFailingPostIsRetriedWithBackoff(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	f.poster.errs = []error{domain.Unavailable("the store is down", nil), domain.Unavailable("still down", nil)}
	ctx := context.Background()
	f.m.Pass(ctx)
	tick := t0.Add(time.Minute)
	f.clock.Set(tick)

	due := f.m.Pass(ctx)
	assert.Equal(t, tick.Add(10*time.Second), due, "the first retry after the base")
	st := f.status(t, "morning")
	assert.Equal(t, domain.ScheduleFailed, st.Run.LastOutcome)
	assert.Equal(t, 1, st.Run.Attempts)
	assert.Equal(t, tick, st.Run.NextAt, "still on its tick")
	assert.Equal(t, tick.Add(10*time.Second), schedules.NextRun(st.Run))

	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 1, "never before the backoff: no tight loop")

	f.clock.Set(tick.Add(10 * time.Second))
	due = f.m.Pass(ctx)
	assert.Equal(t, tick.Add(30*time.Second), due, "doubled")
	f.clock.Set(tick.Add(30 * time.Second))
	due = f.m.Pass(ctx)
	assert.Equal(t, t0.Add(61*time.Minute), due)
	posts := f.poster.made()
	require.Len(t, posts, 3)
	for _, p := range posts {
		assert.Equal(t, tick, p.tick, "every attempt is the same tick's")
	}
	st = f.status(t, "morning")
	assert.Equal(t, domain.ScheduleFired, st.Run.LastOutcome)
	assert.Zero(t, st.Run.Attempts)
	outcomes := []string{}
	for _, fr := range st.Firings {
		outcomes = append(outcomes, fr.Outcome)
	}
	assert.Equal(t, []string{domain.ScheduleFired, domain.ScheduleFailed, domain.ScheduleFailed}, outcomes, "every attempt is logged, newest first")
	assert.Equal(t, "unavailable: the store is down", st.Firings[2].Error)

	// a failure a retry would not cure (the app has no such root) gives
	// the tick up
	f.poster.errs = []error{domain.Invalid("no such root")}
	f.clock.Set(t0.Add(61 * time.Minute))
	due = f.m.Pass(ctx)
	assert.Equal(t, t0.Add(121*time.Minute), due)
	st = f.status(t, "morning")
	assert.Equal(t, domain.ScheduleFailed, st.Run.LastOutcome)
	assert.Equal(t, t0.Add(121*time.Minute), st.Run.NextAt)
}

// A retry is never pushed past the next tick: it is given up for it.
func TestARetryNeverPassesTheNextTick(t *testing.T) {
	s := hourly("tick")
	s.Spec = "* * * * *"
	f := newFixture(t, s)
	f.poster.errs = []error{domain.Unavailable("down", nil)}
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(time.Minute + 55*time.Second))
	due := f.m.Pass(ctx)
	assert.Equal(t, t0.Add(2*time.Minute), due, "the next tick comes before the backoff would")
	assert.Equal(t, t0.Add(2*time.Minute), f.status(t, "tick").Run.NextAt)
}

// A spec that changes moves the run to the new spec's next tick; a schedule
// no longer armed is disarmed and never fires.
func TestSpecChangesAndDisarms(t *testing.T) {
	s := hourly("morning")
	f := newFixture(t, s)
	ctx := context.Background()
	f.m.Pass(ctx)
	s.Spec = "every 15m"
	f.source.set(s)
	f.clock.Set(t0.Add(30 * time.Second))
	assert.Equal(t, t0.Add(time.Minute), f.m.Pass(ctx), "every 15m from 08:59:30: 09:00")
	assert.Equal(t, "every 15m0s", f.status(t, "morning").Run.Spec)

	s.Armed, s.Spec = false, ""
	f.source.set(s)
	assert.True(t, f.m.Pass(ctx).IsZero(), "nothing armed")
	run := f.status(t, "morning").Run
	assert.Empty(t, run.Spec)
	assert.True(t, schedules.NextRun(run).IsZero())
	f.clock.Set(t0.Add(2 * time.Hour))
	f.m.Pass(ctx)
	assert.Empty(t, f.poster.made())

	s.Armed, s.Spec = true, "0 * * * *"
	f.source.set(s)
	f.m.Pass(ctx)
	assert.Empty(t, f.poster.made(), "armed again: its next tick, not a missed one")
	assert.Equal(t, t0.Add(121*time.Minute), f.status(t, "morning").Run.NextAt)
}

// A store that is down holds the passes back for one poll; a failure on
// one schedule's claim stops that schedule only.
func TestStoreFailures(t *testing.T) {
	f := newFixture(t, hourly("a"), hourly("b"))
	ctx := context.Background()
	f.m.Pass(ctx)
	f.clock.Set(t0.Add(time.Minute))
	f.store.Unavailable(true)
	due := f.m.Pass(ctx)
	assert.Equal(t, t0.Add(time.Minute+schedules.DefaultPoll), due)
	f.store.Unavailable(false)
	f.m.Pass(ctx)
	assert.Empty(t, f.poster.made(), "held back for a poll")

	f.clock.Set(t0.Add(time.Minute + schedules.DefaultPoll))
	f.store.FailNext(schedmem.OpClaim, 1)
	f.m.Pass(ctx)
	posts := f.poster.made()
	require.Len(t, posts, 1, "a's claim failed, b fired")
	assert.Equal(t, "b", posts[0].name)
	f.m.Pass(ctx)
	assert.Len(t, f.poster.made(), 2, "a fires on the next pass")
}

// Run waits on the timer it is given, never a sleep: a Kick wakes it.
func TestRunWaitsOnItsTimer(t *testing.T) {
	f := newFixture(t, hourly("morning"))
	timer := make(chan time.Time)
	asked := make(chan time.Duration, 8)
	m, err := schedules.New(schedules.Deps{Store: f.store, Source: f.source, Poster: f.poster, Clock: f.clock, Node: "n1", Poll: 5 * time.Minute,
		After: func(d time.Duration) <-chan time.Time { asked <- d; return timer }})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	assert.Equal(t, time.Minute, <-asked, "until the tick at 09:00")
	f.clock.Set(t0.Add(time.Minute))
	timer <- t0.Add(time.Minute)
	assert.Equal(t, 5*time.Minute, <-asked, "the next tick is an hour off: a poll")
	assert.Len(t, f.poster.made(), 1)
	m.Kick()
	<-asked
	cancel()
	<-done
}

// A purged session leaves the schedules' firing log whole but for its id and
// error text, however often the purge is told.
func TestAPurgedSessionLeavesTheFiringLogWithoutItsLink(t *testing.T) {
	f := newFixture(t, hourly("brief"))
	ctx := context.Background()
	tick := t0.Add(time.Hour)
	_, err := f.store.Arm(ctx, "brief", "brief", "0 * * * *", tick, t0)
	require.NoError(t, err)
	ok, err := f.store.Claim(ctx, "brief", "brief", tick, "n1", tick.Add(time.Minute), tick)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, f.store.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "brief", Tick: tick, At: tick, Outcome: domain.ScheduleFired, Session: "s9", Opened: true}, tick.Add(time.Hour), time.Time{}, 0))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s9", App: "brief"}))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s9", App: "brief"}), "idempotent")
	st := f.status(t, "brief")
	require.Len(t, st.Firings, 1)
	assert.Empty(t, st.Firings[0].Session)
	assert.Equal(t, domain.ScheduleFired, st.Firings[0].Outcome)
}
