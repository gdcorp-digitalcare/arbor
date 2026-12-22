package quality_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// setClock is a clock that stays where it is set.
type setClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *setClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *setClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// liveSessions is the node's sessions as the live reading sees them: each
// a whole reading, of which the rows through upto are written so far; the
// host's reading of each follows it (open until closed).
type liveSessions struct {
	mu     sync.Mutex
	host   *fakeHost
	full   map[string]quality.Reading
	upto   map[string]int64
	closed map[string]bool
	reads  int
}

func newLiveSessions(h *fakeHost) *liveSessions {
	return &liveSessions{host: h, full: map[string]quality.Reading{}, upto: map[string]int64{}, closed: map[string]bool{}}
}

// write makes the rows of session through pos written (its reading id is
// liveSession's, renamed).
func (l *liveSessions) write(id string, pos int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.full[id]; !ok {
		l.full[id] = liveSession(id)
	}
	l.upto[id] = pos
	l.publishLocked(id)
}

// close closes the session (every row written).
func (l *liveSessions) close(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.upto[id] = 1 << 30
	l.closed[id] = true
	l.publishLocked(id)
}

func (l *liveSessions) publishLocked(id string) {
	rd := l.full[id]
	snap := rd.Snapshot
	var entries []domain.LedgerEntry
	for _, e := range snap.Entries {
		if e.Pos <= l.upto[id] {
			entries = append(entries, e)
		}
	}
	snap.Entries = entries
	snap.Session.Status = domain.SessionRunning
	if l.closed[id] {
		snap.Session.Status = domain.SessionClosed
	}
	l.host.mu.Lock()
	l.host.ledgers[id] = quality.Reading{Snapshot: snap, AtRest: true}
	l.host.mu.Unlock()
}

func (l *liveSessions) Since(_ context.Context, session string, after int64, limit int) ([]domain.LedgerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reads++
	rd, ok := l.full[session]
	if !ok {
		return nil, domain.NotFound("session", session)
	}
	var out []domain.LedgerEntry
	for _, e := range rd.Snapshot.Entries {
		if e.Pos > after && e.Pos <= l.upto[session] && (limit <= 0 || len(out) < limit) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (l *liveSessions) Actors(_ context.Context, session string) ([]domain.Agent, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.full[session].Snapshot.Agents, nil
}

func (l *liveSessions) List(context.Context, string, quality.SessionQuery) ([]domain.Session, error) {
	return nil, nil
}

// liveFixture is the module over a fake host and the live sessions, on a
// clock that stays where it is set, its passes made by the test.
type liveFixture struct {
	m        *quality.Module
	blobs    *memory.ArtifactStore
	arch     *archiver
	store    *evalmem.Store
	host     *fakeHost
	sessions *liveSessions
	clock    *setClock
}

func newLiveFixture(t *testing.T, node string, store *evalmem.Store) *liveFixture {
	t.Helper()
	h := newFakeHost()
	if store == nil {
		store = evalmem.New()
	}
	lf := &liveFixture{store: store, host: h, sessions: newLiveSessions(h), clock: &setClock{t: T0}, blobs: memory.NewArtifactStore(),
		arch: &archiver{sessions: map[string]struct {
			app  string
			head int64
		}{"s1": {"shop", 20}, "s2": {"shop", 20}}}}
	m, err := quality.New(quality.Deps{Store: store, Blobs: lf.blobs, Archiver: lf.arch, Host: h, Node: node,
		Clock: lf.clock, IDs: &ids{}, Sessions: lf.sessions})
	require.NoError(t, err)
	lf.m = m
	shopEvals(t, m)
	return lf
}

func (lf *liveFixture) monitor(t *testing.T, id string, b quality.MonitorBody) quality.Monitor {
	t.Helper()
	mo, err := lf.m.PutMonitor(context.Background(), "shop", "ops", id, b)
	require.NoError(t, err)
	return mo
}

// open opens session id of shop on revision 3 through the web ingress as
// the kernel does: it asks whether the module follows it, pins what it
// answers and tells it of the opening.
func (lf *liveFixture) open(t *testing.T, id string, labels map[string]string) module.SessionRef {
	t.Helper()
	ref := module.SessionRef{ID: id, App: "shop", Revision: 3, Kind: domain.SessionLive}
	if labels == nil {
		labels = map[string]string{domain.LabelIngress: "web"}
	}
	decl, err := lf.m.SessionFollows(context.Background(), ref, labels)
	require.NoError(t, err)
	if decl != nil {
		require.NoError(t, lf.m.SessionOpening(context.Background(), ref, decl))
	}
	lf.sessions.write(id, 0)
	return ref
}

func (lf *liveFixture) pass(t *testing.T) {
	t.Helper()
	require.NoError(t, lf.m.PassMonitors(context.Background()))
}

func (lf *liveFixture) matches(t *testing.T, f quality.MatchFilter) []quality.Match {
	t.Helper()
	xs, err := lf.store.ListMatches(context.Background(), "shop", f)
	require.NoError(t, err)
	return xs
}

// grades is app shop's grades a monitor took, every eval's.
func (lf *liveFixture) grades(t *testing.T, monitor string) []quality.Grade {
	t.Helper()
	var out []quality.Grade
	for _, e := range []string{"refunds", "calm"} {
		gs, err := lf.store.ListGrades(context.Background(), "shop", e, quality.GradeFilter{})
		require.NoError(t, err)
		for _, g := range gs {
			if g.Source == (quality.GradeSource{Kind: quality.SourceMonitor, Monitor: monitor}) {
				out = append(out, g)
			}
		}
	}
	return out
}

func (lf *liveFixture) counts(t *testing.T, monitor string) quality.Counts {
	t.Helper()
	cs, err := lf.store.ListCounts(context.Background(), "shop", monitor, time.Time{}, time.Time{})
	require.NoError(t, err)
	var out quality.Counts
	for _, c := range cs {
		out = out.Add(c.Counts)
	}
	return out
}

var onMatch = quality.Trigger{Kind: quality.TriggerOnMatch}

// A monitor follows the live sessions its filter admits at their open (by
// revision, partition and ingress): the module pins itself on them, and
// on nothing else (a replay, a judge's session, a session no monitor that
// is on admits).
func TestAMonitorFollowsTheSessionsItsFilterAdmits(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	lf.monitor(t, "web", quality.MonitorBody{Evals: []string{"refunds"}, Filter: quality.MonitorFilter{Ingress: "web", Revision: 3}, Trigger: onMatch})
	lf.monitor(t, "app", quality.MonitorBody{Evals: []string{"calm"}, Filter: quality.MonitorFilter{Ingress: "app"}, Trigger: onMatch})
	lf.monitor(t, "idle", quality.MonitorBody{Evals: []string{"calm"}, On: ptr(false), Trigger: onMatch})

	ref := module.SessionRef{ID: "s1", App: "shop", Revision: 3, Kind: domain.SessionLive}
	decl, err := lf.m.SessionFollows(ctx, ref, map[string]string{domain.LabelIngress: "web"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"monitors":["web"],"labels":{"arbor.ingress":"web"}}`, string(decl), "the monitors on that admit it")
	other := ref
	other.Revision = 4
	decl, err = lf.m.SessionFollows(ctx, other, map[string]string{domain.LabelIngress: "web"})
	require.NoError(t, err)
	assert.Nil(t, decl, "no monitor admits revision 4 through web")
	replay := ref
	replay.Kind = domain.SessionReplay
	decl, err = lf.m.SessionFollows(ctx, replay, map[string]string{domain.LabelIngress: "web"})
	require.NoError(t, err)
	assert.Nil(t, decl, "a replay is not followed")
	decl, err = lf.m.SessionFollows(ctx, ref, map[string]string{domain.LabelIngress: "web", quality.LabelRole: quality.RoleJudge})
	require.NoError(t, err)
	assert.Nil(t, decl, "nor a judge's session")

	lf.open(t, "s1", nil)
	f, err := lf.store.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, f.Monitors)
	assert.Equal(t, "web", f.Ingress)
	assert.Equal(t, 3, f.Revision)
	require.NoError(t, lf.m.SessionOpening(ctx, ref, []byte(`{"monitors":["app"]}`)), "an opening told again")
	f, err = lf.store.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, f.Monitors, "keeps the follow it opened")
}

// A pass between the opening and the kernel's write of the session (the
// node's service, woken by the opening, on a loaded node) finds no
// session yet: the follow is kept, and the next pass reads and grades the
// session once it is written. A follow whose session never came (its
// creation failed after the opening) is dropped once it is older than
// FollowOrphanAge.
func TestAPassBeforeTheSessionIsWrittenKeepsItsFollow(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	lf.monitor(t, "web", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: onMatch})
	opening := func(id string) {
		t.Helper()
		ref := module.SessionRef{ID: id, App: "shop", Revision: 3, Kind: domain.SessionLive}
		decl, err := lf.m.SessionFollows(ctx, ref, map[string]string{domain.LabelIngress: "web"})
		require.NoError(t, err)
		require.NoError(t, lf.m.SessionOpening(ctx, ref, decl))
	}
	opening("s1")
	lf.pass(t) // the service's pass, before the kernel writes s1
	_, err := lf.store.GetFollow(ctx, "s1")
	require.NoError(t, err, "a young follow of a session not yet written is kept")

	lf.sessions.write("s1", 9)
	lf.pass(t)
	xs := lf.matches(t, quality.MatchFilter{Session: "s1"})
	require.Len(t, xs, 1, "the session read once written")
	assert.Equal(t, quality.MatchGraded, xs[0].Status)

	opening("s2") // its creation fails: never written
	lf.pass(t)
	_, err = lf.store.GetFollow(ctx, "s2")
	require.NoError(t, err, "young: kept")
	lf.clock.set(T0.Add(quality.FollowOrphanAge))
	lf.pass(t)
	_, err = lf.store.GetFollow(ctx, "s2")
	assert.True(t, domain.HasCode(err, quality.CodeFollowNotFound), "the session never came: dropped (%v)", err)
}

// The live reading: as the session's rows are written, each monitor's
// evals' matchers are fed from the follow's cursor; a slice completed is a
// match, graded on the match (its source the monitor), counted; nothing is
// matched twice, and a node that reads it again from the start (a
// restart) records nothing again.
func TestTheLiveReadingGradesOnTheMatch(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	lf.monitor(t, "web", quality.MonitorBody{Evals: []string{"refunds", "calm"}, Filter: quality.MonitorFilter{Ingress: "web"}, Trigger: onMatch})
	lf.open(t, "s1", nil)
	lf.clock.set(T0.Add(time.Hour))

	lf.sessions.write("s1", 9)
	lf.pass(t)
	xs := lf.matches(t, quality.MatchFilter{})
	require.Len(t, xs, 2, "triage's first turn and front's first")
	byEval := map[string]quality.Match{}
	for _, x := range xs {
		byEval[x.Eval] = x
	}
	refund := byEval["refunds"]
	assert.Equal(t, quality.MatchGraded, refund.Status)
	assert.Equal(t, int64(5), refund.Slice.From)
	require.NotNil(t, refund.Value)
	assert.Equal(t, 1.0, *refund.Value, "it called refund")
	assert.Equal(t, "on match", refund.Reason)
	assert.Equal(t, 3, refund.Revision)
	assert.Equal(t, "web", refund.Ingress)

	gs, err := lf.m.ListGrades(ctx, "shop", "refunds", quality.GradeFilter{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, quality.GradeSource{Kind: quality.SourceMonitor, Monitor: "web"}, gs[0].Source)
	assert.Equal(t, int64(5), gs[0].Slice.From)

	lf.pass(t)
	assert.Len(t, lf.matches(t, quality.MatchFilter{}), 2, "nothing new read, nothing new matched")
	lf.sessions.write("s1", 16)
	lf.pass(t)
	xs = lf.matches(t, quality.MatchFilter{Eval: "refunds"})
	require.Len(t, xs, 2)
	assert.Equal(t, int64(14), xs[0].Slice.From, "triage's second turn")
	require.NotNil(t, xs[0].Value)
	assert.Equal(t, 0.0, *xs[0].Value, "no refund called")
	assert.Equal(t, quality.Counts{Matched: 4}, lf.counts(t, "web"))
	assert.Len(t, lf.grades(t, "web"), 4, "what it graded is its grades")

	// another node, the first's lease run out: it reads the session again
	// from its start and records nothing twice
	m2, err := quality.New(quality.Deps{Store: lf.store, Blobs: memory.NewArtifactStore(), Archiver: &archiver{}, Host: lf.host, Node: "n2",
		Clock: lf.clock, IDs: &ids{}, Sessions: lf.sessions})
	require.NoError(t, err)
	lf.clock.set(T0.Add(2 * time.Hour))
	require.NoError(t, m2.PassMonitors(ctx))
	assert.Len(t, lf.matches(t, quality.MatchFilter{}), 4)
	assert.Equal(t, quality.Counts{Matched: 4}, lf.counts(t, "web"), "counted once")
	assert.Len(t, lf.grades(t, "web"), 4, "graded once")
	f, err := lf.store.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, "n2", f.Owner)
	assert.Equal(t, int64(16), f.Position)
}

// The sample is decided after the match, at grading time: a rate of 0
// grades none and counts each sampled out; the ceiling grades the hour's
// first and clips the rest; an off monitor records nothing.
func TestTheSampleDecidesAfterTheMatch(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	lf.monitor(t, "none", quality.MonitorBody{Evals: []string{"refunds"}, Sample: quality.SampleBody{Rate: ptr(0.0)}, Trigger: onMatch})
	lf.monitor(t, "one", quality.MonitorBody{Evals: []string{"refunds"}, Sample: quality.SampleBody{Ceiling: 1}, Trigger: onMatch})
	lf.monitor(t, "quiet", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: onMatch})
	lf.open(t, "s1", nil)
	_, err := lf.m.SetMonitorOn(context.Background(), "shop", "quiet", false)
	require.NoError(t, err)
	lf.clock.set(T0.Add(time.Hour))
	lf.sessions.write("s1", 16)
	lf.pass(t)

	assert.Equal(t, quality.Counts{Matched: 2, SampledOut: 2}, lf.counts(t, "none"))
	for _, x := range lf.matches(t, quality.MatchFilter{Monitor: "none"}) {
		assert.Equal(t, quality.MatchSampledOut, x.Status)
		assert.Nil(t, x.Value)
	}
	assert.Equal(t, quality.Counts{Matched: 2, Clipped: 1}, lf.counts(t, "one"))
	assert.Len(t, lf.grades(t, "one"), 1, "the hour's first, graded")
	assert.Empty(t, lf.grades(t, "none"))
	one := lf.matches(t, quality.MatchFilter{Monitor: "one"})
	require.Len(t, one, 2)
	assert.Equal(t, quality.MatchClipped, one[0].Status, "the hour's second")
	assert.Equal(t, quality.MatchGraded, one[1].Status, "the hour's first")
	assert.Empty(t, lf.matches(t, quality.MatchFilter{Monitor: "quiet"}), "an off monitor records nothing")
	assert.Equal(t, quality.Counts{}, lf.counts(t, "quiet"))
}

// A label filter is read as the session goes: a match counts once the
// session's labels hold what the filter names.
func TestALabelFilterIsReadAsTheSessionGoes(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	lf.monitor(t, "gold", quality.MonitorBody{Evals: []string{"refunds"}, Filter: quality.MonitorFilter{Labels: map[string]string{"tier": "gold"}}, Trigger: onMatch})
	lf.open(t, "s1", map[string]string{domain.LabelIngress: "web", "tier": "gold"})
	lf.open(t, "s2", map[string]string{domain.LabelIngress: "web", "tier": "basic"})
	lf.sessions.write("s1", 16)
	lf.sessions.write("s2", 16)
	lf.pass(t)
	assert.Len(t, lf.matches(t, quality.MatchFilter{Session: "s1"}), 2)
	assert.Empty(t, lf.matches(t, quality.MatchFilter{Session: "s2"}), "its labels do not hold")
}

// A delayed trigger makes a due grade, with its reason, fired once its
// time has come; quiet re-arms on each row; at_close waits for the close,
// and a close pulls every due grade of the session forward; the session's
// archive waits until its monitors are done with it.
func TestDueGradesFireWhenTheirTriggerSays(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	lf.monitor(t, "later", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(24 * time.Hour)}})
	lf.monitor(t, "hush", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerQuiet, Duration: domain.Duration(30 * time.Minute)}})
	lf.monitor(t, "end", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerAtClose}})
	ref := lf.open(t, "s1", nil)
	lf.sessions.write("s1", 9)
	lf.clock.set(T0.Add(10 * time.Minute))
	lf.pass(t)

	due, err := lf.m.ListDue(ctx, "shop", "later")
	require.NoError(t, err)
	require.Len(t, due, 1)
	matched := T0.Add(9 * time.Minute) // the turn's last row: its outbox entry
	assert.Equal(t, "after 24h since the match at "+matched.Format(time.RFC3339), due[0].Reason)
	assert.True(t, due[0].DueAt.Equal(matched.Add(24*time.Hour)))
	hush, err := lf.m.ListDue(ctx, "shop", "hush")
	require.NoError(t, err)
	require.Len(t, hush, 1)
	assert.True(t, hush[0].DueAt.Equal(T0.Add(39*time.Minute)), "30m past the newest row (9): %v", hush[0].DueAt)
	assert.Equal(t, "quiet since "+T0.Add(9*time.Minute).Format(time.RFC3339), hush[0].Reason)
	end, err := lf.m.ListDue(ctx, "shop", "end")
	require.NoError(t, err)
	require.Len(t, end, 1)
	assert.Nil(t, end[0].DueAt, "at close")
	assert.Equal(t, "at close", end[0].Reason)
	assert.Equal(t, quality.Counts{Matched: 1, Due: 1}, lf.counts(t, "later"))

	// a row at 12: quiet re-arms; nothing is due yet at 40m
	lf.sessions.write("s1", 12)
	lf.clock.set(T0.Add(40 * time.Minute))
	lf.pass(t)
	hush, err = lf.m.ListDue(ctx, "shop", "hush")
	require.NoError(t, err)
	require.Len(t, hush, 1, "re-armed, still due")
	assert.True(t, hush[0].DueAt.Equal(T0.Add(42*time.Minute)), "%v", hush[0].DueAt)
	lf.clock.set(T0.Add(43 * time.Minute))
	lf.pass(t)
	hush, err = lf.m.ListDue(ctx, "shop", "hush")
	require.NoError(t, err)
	assert.Empty(t, hush, "quiet 30m: graded")
	assert.Equal(t, quality.Counts{Matched: 1, Due: 1}, lf.counts(t, "hush"))
	assert.Len(t, lf.grades(t, "hush"), 1)

	assert.True(t, domain.HasCode(lf.m.SessionDrained(ctx, ref), quality.CodeUndrained), "an archive waits")

	// the close: what is left is read, and every due grade is due now
	lf.clock.set(T0.Add(2 * time.Hour))
	lf.sessions.close("s1")
	require.NoError(t, lf.m.SessionClosed(ctx, ref))
	due, err = lf.m.ListDue(ctx, "shop", "later")
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.True(t, due[0].DueAt.Equal(T0.Add(2*time.Hour)), "pulled forward")
	assert.Contains(t, due[0].Reason, "; the session closed at ")
	lf.pass(t)
	for _, id := range []string{"later", "end"} {
		left, err := lf.m.ListDue(ctx, "shop", id)
		require.NoError(t, err)
		assert.Empty(t, left, "%s: nothing waits on a closed session", id)
	}
	graded := lf.matches(t, quality.MatchFilter{Monitor: "later", Status: quality.MatchGraded})
	assert.Len(t, graded, 2, "the first turn's, and the second's read after the close")
	f, err := lf.store.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.True(t, f.Done)
	require.NoError(t, lf.m.SessionDrained(ctx, ref), "done with it")
	require.NoError(t, lf.m.SessionDeleted(ctx, ref))
	_, err = lf.store.GetFollow(ctx, "s1")
	assert.True(t, domain.HasCode(err, quality.CodeFollowNotFound))
}

// A due grade one node leased is another's only once its lease ran out;
// a grade that could not be taken is tried again later; a monitor gone
// drops what it had due.
func TestADueGradeIsOneNodes(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	lf.monitor(t, "later", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(time.Hour)}})
	lf.monitor(t, "gone", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(time.Hour)}})
	lf.open(t, "s1", nil)
	lf.sessions.write("s1", 9)
	lf.pass(t)
	require.NoError(t, lf.m.DeleteMonitor(ctx, "shop", "gone"))

	lf.clock.set(T0.Add(3 * time.Hour))
	held, err := lf.store.ClaimDue(ctx, "n2", lf.clock.Now(), lf.clock.Now().Add(time.Minute), 0)
	require.NoError(t, err)
	require.Len(t, held, 2, "n2 leased both")
	lf.pass(t)
	assert.Len(t, lf.matches(t, quality.MatchFilter{Status: quality.MatchDue}), 2, "n1 waits for n2's lease")

	lf.clock.set(T0.Add(3*time.Hour + 2*time.Minute))
	lf.host.mu.Lock()
	delete(lf.host.ledgers, "s1") // the session cannot be read
	lf.host.mu.Unlock()
	lf.pass(t)
	x := lf.matches(t, quality.MatchFilter{Monitor: "later"})[0]
	assert.Equal(t, quality.MatchDue, x.Status, "tried again later")
	assert.Equal(t, 1, x.Attempts)
	assert.NotEmpty(t, x.Error)
	gone := lf.matches(t, quality.MatchFilter{Monitor: "gone"})[0]
	assert.Equal(t, quality.MatchDropped, gone.Status)
	assert.Equal(t, "the monitor is gone", gone.Error)

	lf.sessions.write("s1", 9)
	lf.clock.set(T0.Add(4 * time.Hour))
	lf.pass(t)
	x = lf.matches(t, quality.MatchFilter{Monitor: "later"})[0]
	assert.Equal(t, quality.MatchGraded, x.Status)
}

// The due list and what was graded are the monitor's routes.
func TestTheDueAndGradedRoutes(t *testing.T) {
	lf := newLiveFixture(t, "n1", nil)
	lf.monitor(t, "later", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(time.Hour)}})
	lf.monitor(t, "now", quality.MonitorBody{Evals: []string{"refunds"}, Trigger: onMatch})
	lf.open(t, "s1", nil)
	lf.sessions.write("s1", 16)
	lf.pass(t)
	_, due, err := serve(t, lf.m, "GET", "/monitors/later/due?limit=1", "")
	require.NoError(t, err)
	items := due["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "due", items[0].(map[string]any)["status"])
	assert.Contains(t, items[0].(map[string]any)["reason"], "after 1h since the match at ")
	assert.NotEmpty(t, due["next"], "paged")
	_, graded, err := serve(t, lf.m, "GET", "/monitors/now/graded", "")
	require.NoError(t, err)
	assert.Len(t, graded["items"], 2)
	_, _, err = serve(t, lf.m, "GET", "/monitors/none/due", "")
	assert.True(t, domain.HasCode(err, quality.CodeMonitorNotFound), "%v", err)
}
