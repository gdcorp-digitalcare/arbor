package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// erasedParts records the modules' partition deletes.
type erasedParts struct {
	calls []string
	fail  error
}

func (e *erasedParts) DeletePartition(_ context.Context, app, partition string) error {
	e.calls = append(e.calls, app+"/"+partition)
	return e.fail
}

type eraseEnv struct {
	*endEnv
	parts *erasedParts
	erase usecase.ErasePartition
}

func newEraseEnv(t *testing.T) *eraseEnv {
	e := &eraseEnv{endEnv: newEndEnv(t), parts: &erasedParts{}}
	e.purge.Lifecycle = purgingOver{e.life} // as the node's: it says what the modules answered
	e.erase = usecase.ErasePartition{Coord: e.coord, Clock: e.clock, Purge: e.purge, Modules: e.parts}
	return e
}

// seed puts a session of app in partition with the status given, one root
// and a blob.
func (e *eraseEnv) seed(t *testing.T, id, app, partition string, status domain.SessionStatus) {
	t.Helper()
	require.NoError(t, e.seedErr(t, id, app, partition, status))
}

// seedBeforeTheMark writes a session as an open admitted before the erase
// set its mark would have: the mark is cleared first (the erase sets it
// again at its next listing), so the belt of the re-listing is what the
// test reaches.
func (e *eraseEnv) seedBeforeTheMark(t *testing.T, id, app, partition string, status domain.SessionStatus) {
	t.Helper()
	require.NoError(t, e.coord.MarkPartitionErasing(context.Background(), app, partition, time.Time{}))
	e.seed(t, id, app, partition, status)
}

// seedErr is seed, answering the open's refusal.
func (e *eraseEnv) seedErr(t *testing.T, id, app, partition string, status domain.SessionStatus) error {
	t.Helper()
	ctx := context.Background()
	s := domain.Session{ID: id, Definition: domain.Definition{App: app, Release: "1.0.0", Partition: partition}, Status: status, CreatedAt: e.clock.Now()}
	agentStatus := domain.AgentRunning
	if status == domain.SessionClosed {
		now := e.clock.Now()
		s.ClosedAt = &now
		agentStatus = domain.AgentClosed
	}
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: app + ":root:1", Status: agentStatus, CreatedAt: e.clock.Now()}
	if err := e.coord.CreateSession(ctx, s, []domain.Agent{root}, nil, nil); err != nil {
		return err
	}
	_, err := e.blobs.Put(ctx, id, "text/plain", []byte("the blob of "+id), "someone", e.clock.Now())
	require.NoError(t, err)
	return nil
}

func (e *eraseEnv) exists(t *testing.T, id string) bool {
	t.Helper()
	_, err := e.coord.GetSession(context.Background(), id)
	if domain.HasCode(err, "not_found") {
		return false
	}
	require.NoError(t, err)
	return true
}

// Erase by partition (F5): every session of the partition is purged
// through the purge path (its rows, its keys, its blobs, the modules'
// session state), then each module removes what it keeps across the
// partition; another partition's sessions and another app's stay.
func TestErasePartitionPurgesItsSessionsThenTheModulesPartition(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seed(t, "s2", "care", "acme", domain.SessionClosed)
	e.seed(t, "s3", "care", "globex", domain.SessionClosed)
	e.seed(t, "s4", "other", "acme", domain.SessionClosed)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"s1", "s2"}, res.Sessions)
	assert.Equal(t, 2, res.Blobs)
	assert.False(t, e.exists(t, "s1"))
	assert.False(t, e.exists(t, "s2"))
	assert.True(t, e.exists(t, "s3"), "another partition's session stays")
	assert.True(t, e.exists(t, "s4"), "another app's session of the same partition stays")
	assert.Equal(t, []string{"care/acme"}, e.parts.calls, "then the modules' partition state")
	arts, err := e.blobs.List(context.Background(), "s3")
	require.NoError(t, err)
	assert.Len(t, arts, 1)
	assert.ElementsMatch(t, []string{"s1", "s2"}, e.life.deleted, "the modules were told each session went")

	again, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err, "an erased partition erases again: nothing is left but the modules' delete, made again")
	assert.Empty(t, again.Sessions)
	assert.Equal(t, []string{"care/acme", "care/acme"}, e.parts.calls)
}

// An archived session of the partition (archived through the archive use
// case) is purged too: erasing is the partition's end, past retention.
func TestErasePartitionPurgesAnArchivedSession(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	a, err := e.archive.Do(as(service), domain.SessionCaller(service, mustSession(t, e, "s1")), "s1")
	require.NoError(t, err)
	require.True(t, a.Archived)
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, res.Sessions)
	assert.False(t, e.exists(t, "s1"))
}

// An archived session of the partition that a node with no codec purges
// (its actors cannot be named) is listed in KeysKept, and the erase succeeds.
func TestErasePartitionNamesAnArchivedSessionWhoseKeysStay(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	_, err := e.archive.Do(as(service), domain.SessionCaller(service, mustSession(t, e, "s1")), "s1")
	require.NoError(t, err)
	e.purge.Codec = nil
	e.erase.Purge = e.purge
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, res.Sessions)
	assert.Equal(t, []string{"s1"}, res.KeysKept)
}

// Refused while a session of the partition runs: nothing is removed, and
// the refusal names the running sessions.
func TestErasePartitionIsRefusedWhileASessionRuns(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seed(t, "s2", "care", "acme", domain.SessionRunning)
	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "s2", de.Details[0].Value)
	assert.True(t, e.exists(t, "s1"), "nothing removed")
	assert.True(t, e.exists(t, "s2"))
	assert.Empty(t, e.parts.calls)
}

func TestErasePartitionValidatesAndStandsInTheClaim(t *testing.T) {
	e := newEraseEnv(t)
	for name, cmd := range map[string]usecase.ErasePartitionCmd{
		"no app":       {Partition: "acme"},
		"no partition": {App: "care"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.erase.Do(as(service), cmd)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		})
	}
	bound := service
	bound.Partition = "globex"
	_, err := e.erase.Do(as(bound), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a token bound to another partition: %v", err)
}

// A module's failure is returned after the sessions went: erasing again
// finishes it.
func TestErasePartitionReturnsAModulesFailure(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.parts.fail = errors.New("the store is down")
	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.False(t, e.exists(t, "s1"), "the sessions went first")
	e.parts.fail = nil
	_, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
}

func mustSession(t *testing.T, e *eraseEnv, id string) domain.Session {
	t.Helper()
	s, err := e.coord.GetSession(context.Background(), id)
	require.NoError(t, err)
	return s
}

// An erase by partition reaches the trace store through the purge: each
// session's spans and records erased, and a session whose erase failed
// named in the answer (purge it again to finish) without failing it.
func TestErasePartitionErasesItsSessionsTraces(t *testing.T) {
	e := newEraseEnv(t)
	traces := &recordingEraser{coord: e.coord}
	e.purge.Traces = traces
	e.erase.Purge = e.purge
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seed(t, "s2", "care", "acme", domain.SessionClosed)

	traces.fail = errors.New("the trace store is down")
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"s1", "s2"}, traces.calls, "every session's traces erased")
	require.Len(t, res.TracesKept, 1, "the one whose erase failed is named")
	assert.Contains(t, []string{"s1", "s2"}, res.TracesKept[0])
}

// keysLeftPurger answers a purge as the real one does and says one session's
// per-actor keys were not removed.
type keysLeftPurger struct {
	inner usecase.SessionPurger
	left  string
}

func (k keysLeftPurger) Do(ctx context.Context, c domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	r, err := k.inner.Do(ctx, c, id)
	if id == k.left {
		r.KeysError = "session " + id + "'s per-actor keys are not removed"
	}
	return r, err
}

// A session whose purge left per-actor keys behind (KeysError) is named in
// the erase's answer, KeysKept, and the erase still succeeds.
func TestErasePartitionNamesTheSessionsWhoseKeysStay(t *testing.T) {
	e := newEraseEnv(t)
	e.erase.Purge = keysLeftPurger{inner: e.purge, left: "s2"}
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seed(t, "s2", "care", "acme", domain.SessionClosed)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"s1", "s2"}, res.Sessions)
	assert.Equal(t, []string{"s2"}, res.KeysKept)
}

// openingPurger opens (seeds) a session in the partition right after its
// first purge, as an open admitted between the erase's listing and its end.
type openingPurger struct {
	inner usecase.SessionPurger
	open  func()
	done  bool
}

func (o *openingPurger) Do(ctx context.Context, c domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	r, err := o.inner.Do(ctx, c, id)
	if !o.done {
		o.done = true
		o.open()
	}
	return r, err
}

// A session opened (and ended) after the erase's first listing is purged by
// its re-listing (F5).
func TestErasePartitionPurgesASessionOpenedWhileItRuns(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.erase.Purge = &openingPurger{inner: e.purge, open: func() { e.seedBeforeTheMark(t, "s2", "care", "acme", domain.SessionClosed) }}
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"s1", "s2"}, res.Sessions)
	assert.False(t, e.exists(t, "s1"))
	assert.False(t, e.exists(t, "s2"))
	assert.Equal(t, []string{"care/acme"}, e.parts.calls)
}

// One opened while the erase runs and still running at the re-listing
// refuses the erase, and is never purged; the earlier purges stay.
func TestErasePartitionRefusesASessionOpenedWhileItRunsThatIsRunning(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.erase.Purge = &openingPurger{inner: e.purge, open: func() { e.seedBeforeTheMark(t, "s2", "care", "acme", domain.SessionRunning) }}
	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	assert.False(t, e.exists(t, "s1"))
	assert.True(t, e.exists(t, "s2"))
	assert.Empty(t, e.parts.calls)
}

// openingModules opens a session after the erase's last (empty) listing: the
// modules' delete runs after it.
type openingModules struct {
	erasedParts
	open func()
}

func (o *openingModules) DeletePartition(ctx context.Context, app, partition string) error {
	o.open()
	return o.erasedParts.DeletePartition(ctx, app, partition)
}

// The escape the re-listing could not close: an open admitted before the
// last listing whose row is written after it. The erasing mark closes it:
// the open's write is refused (conflict.partition_erasing) while the erase
// runs, so nothing survives it.
func TestErasePartitionRefusesAnOpenWrittenAfterTheLastListing(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	var refused error
	m := &openingModules{open: func() { refused = e.seedErr(t, "s2", "care", "acme", domain.SessionClosed) }}
	e.erase.Modules = m
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, res.Sessions)
	require.Error(t, refused)
	assert.True(t, domain.HasCode(refused, domain.CodePartitionErasing), "%v", refused)
	assert.False(t, e.exists(t, "s2"), "the open was refused, nothing was written")
	// the mark is cleared at the end: the partition opens again
	require.NoError(t, e.seedErr(t, "s3", "care", "acme", domain.SessionRunning))
}

// The mark is cleared on every path, an error's included: a module that
// fails, a session still running, a refused claim after the mark.
func TestErasePartitionClearsItsMarkOnAnErrorPath(t *testing.T) {
	e := newEraseEnv(t)
	e.parts.fail = errors.New("a module is down")
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	require.NoError(t, e.seedErr(t, "s2", "care", "acme", domain.SessionRunning), "a failed erase leaves no mark")

	_, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	require.NoError(t, e.seedErr(t, "s3", "care", "acme", domain.SessionRunning), "a refused erase leaves no mark")
}

// A mark outlives nothing but a crashed erase: with no renewal and no
// clear, it ends at its until and the opens are admitted again.
func TestAnErasingMarkLeftByACrashedEraseEndsAtItsUntil(t *testing.T) {
	e := newEraseEnv(t)
	require.NoError(t, e.coord.MarkPartitionErasing(context.Background(), "care", "acme", e.clock.Now().Add(usecase.ErasingMarkFor)))
	err := e.seedErr(t, "s1", "care", "acme", domain.SessionRunning)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePartitionErasing))
	e.clock.Advance(usecase.ErasingMarkFor)
	require.NoError(t, e.seedErr(t, "s1", "care", "acme", domain.SessionClosed), "past its until the open is admitted")
	// a re-run of the erase finishes the job
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, res.Sessions)
}

// clockedPurger advances the clock after each purge, as a long erase's
// time passing, and tries an open at that instant: it must be refused,
// past the first mark's until as well.
type clockedPurger struct {
	inner   usecase.SessionPurger
	e       *eraseEnv
	t       *testing.T
	step    time.Duration
	opens   int
	extra   func()
	crossed bool
}

func (c *clockedPurger) Do(ctx context.Context, cl domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	r, err := c.inner.Do(ctx, cl, id)
	c.e.clock.Advance(c.step)
	if c.extra != nil {
		c.extra()
		c.extra = nil
	}
	if !c.e.clock.Now().Before(T0.Add(usecase.ErasingMarkFor)) {
		c.crossed = true
	}
	c.opens++
	oerr := c.e.seedErr(c.t, fmt.Sprintf("open-%d", c.opens), "care", "acme", domain.SessionRunning)
	require.Error(c.t, oerr, "an open at %s is admitted mid-erase", c.e.clock.Now())
	assert.True(c.t, domain.HasCode(oerr, domain.CodePartitionErasing), "%v", oerr)
	return r, err
}

// A long erase renews its mark as it goes: its rounds run past the first
// until (driven by the clock between them) and no open is admitted at any
// point.
func TestAnEraseRenewsItsMarkSoALongEraseAdmitsNoOpen(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	cp := &clockedPurger{inner: e.purge, e: e, t: t, step: usecase.ErasingMarkFor * 4 / 5}
	// the second round: a session the first listing did not see
	// (written as an open admitted before the mark was set; the first
	// mark's until, the only one so far, is put back after it)
	first := T0.Add(usecase.ErasingMarkFor)
	cp.extra = func() {
		e.seedBeforeTheMark(t, "s2", "care", "acme", domain.SessionClosed)
		require.NoError(t, e.coord.MarkPartitionErasing(context.Background(), "care", "acme", first))
	}
	e.erase.Purge = cp
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"s1", "s2"}, res.Sessions)
	assert.True(t, cp.crossed, "the erase ran past the first mark's until")
	assert.Equal(t, 2, cp.opens)
}

// modulesFailedPurger answers a purge as the real one does and says one
// module's purge-only call failed for one session.
type modulesFailedPurger struct {
	inner usecase.SessionPurger
	left  string
}

func (m modulesFailedPurger) Do(ctx context.Context, c domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	r, err := m.inner.Do(ctx, c, id)
	if id == m.left {
		r.Modules = append(r.Modules, domain.ModuleOutcome{Module: "quality", OK: true}, domain.ModuleOutcome{Module: "schedules", OK: false, Error: "store down"})
	}
	return r, err
}

// A module whose purge call failed for a session (it stays owed and the
// node's sweep makes it again) is named in the erase's answer, and the
// erase still succeeds.
func TestErasePartitionNamesAModuleWhosePurgeFailed(t *testing.T) {
	e := newEraseEnv(t)
	e.erase.Purge = modulesFailedPurger{inner: e.purge, left: "s2"}
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seed(t, "s2", "care", "acme", domain.SessionClosed)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []usecase.ErasedModuleFailure{{Session: "s2", Module: "schedules", Error: "store down"}}, res.ModuleFailures)
}

// pausedSchedules is the schedules module as the erase reaches it.
type pausedSchedules struct{ calls []string }

func (p *pausedSchedules) PausePartition(_ context.Context, app, partition string) ([]usecase.PausedSchedule, []usecase.PausedSchedule, error) {
	p.calls = append(p.calls, app+"/"+partition)
	return []usecase.PausedSchedule{{App: app, Name: "nightly"}}, nil, nil
}

func (p *pausedSchedules) Resume(context.Context, string, string) (bool, error) { return false, nil }

// The partition's schedules are paused before the running-session check,
// so an erase refused for a running session has paused them already, and
// they stay paused.
func TestErasePartitionPausesSchedulesEvenWhenRefused(t *testing.T) {
	e := newEraseEnv(t)
	sch := &pausedSchedules{}
	e.erase.Schedules = sch
	e.seed(t, "s1", "care", "acme", domain.SessionRunning)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	assert.Equal(t, []string{"care/acme"}, sch.calls, "paused before the refusal")
	assert.Equal(t, []usecase.PausedSchedule{{App: "care", Name: "nightly"}}, res.SchedulesPaused, "the answer names them even on the refusal")
}

// A refused erase says in its error which schedules it paused and that they
// stay paused, with the command that resumes them: the details carry one per
// schedule (the route's body is the error envelope, which drops the result).
func TestARefusedErasesErrorNamesThePausedSchedules(t *testing.T) {
	e := newEraseEnv(t)
	e.erase.Schedules = &pausedSchedules{}
	e.seed(t, "s1", "care", "acme", domain.SessionRunning)

	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	require.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	var paused []domain.Detail
	for _, d := range de.Details {
		if d.Field == "schedules_paused" {
			paused = append(paused, d)
		}
	}
	require.Len(t, paused, 1, "one detail per paused schedule: %+v", de.Details)
	assert.Equal(t, "nightly", paused[0].Value)
	assert.Contains(t, paused[0].Message, "arbor schedule resume nightly --app care")
	var running []string
	for _, d := range de.Details {
		if d.Field == "sessions" {
			running = append(running, d.Value)
		}
	}
	assert.Equal(t, []string{"s1"}, running, "the refusal's own details stay")
}

// The same for a failure after the pause that is not a refusal: a purge that
// failed, whose wrapped message and code the caller still reads.
func TestAFailedErasesErrorNamesThePausedSchedulesToo(t *testing.T) {
	e := newEraseEnv(t)
	e.erase.Schedules = &pausedSchedules{}
	e.erase.Modules = failingModules{err: domain.Unavailable("the modules are down", nil)}
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)

	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "the code stays: %v", err)
	assert.Contains(t, err.Error(), "erase it again to finish", "the message stays")
	de := domain.As(err)
	require.NotNil(t, de)
	found := false
	for _, d := range de.Details {
		found = found || d.Field == "schedules_paused" && d.Value == "nightly"
	}
	assert.True(t, found, "%+v", de.Details)
}

type failingModules struct{ err error }

func (f failingModules) DeletePartition(context.Context, string, string) error { return f.err }

// The answer says whether every purge call succeeded: complete is true when
// they all did, false when a module's failed (the call stays owed; the node's
// sweep makes it again) or could not be confirmed.
func TestErasePartitionSaysWhetherItIsComplete(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.True(t, res.Complete, "nothing failed")

	e = newEraseEnv(t)
	e.erase.Purge = modulesFailedPurger{inner: e.purge, left: "s2"}
	e.seed(t, "s2", "care", "acme", domain.SessionClosed)
	res, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err, "the erase itself went on")
	assert.False(t, res.Complete, "a purge call failed")
	assert.NotEmpty(t, res.ModuleFailures)
}

// purgingOver is the env's lifecycle answering the purge-only call as the
// node's does (usecase.SessionPurging): every module said ok.
type purgingOver struct{ *toldLifecycle }

func (p purgingOver) Purged(ctx context.Context, s domain.Session) []domain.ModuleOutcome {
	p.toldLifecycle.Deleted(ctx, s)
	return nil
}

// quiescer is the modules' own work in the partition as the erase reaches it
// (usecase.PartitionQuiescer): it ends what runs there, here by running end.
type quiescer struct {
	calls []string
	end   func()
	err   error
}

func (q *quiescer) QuiescePartition(_ context.Context, app, partition string) error {
	q.calls = append(q.calls, app+"/"+partition)
	if q.end != nil {
		q.end()
	}
	return q.err
}

// A module that works in the partition (the quality module's runs, whose
// replays are sessions of it) is asked to stop before the kernel's check for
// running sessions, so a replay a run still holds does not refuse the erase.
func TestErasePartitionAsksTheModulesToQuiesceBeforeItChecksRunningSessions(t *testing.T) {
	e := newEraseEnv(t)
	sch := &pausedSchedules{}
	e.erase.Schedules = sch
	// a replay still running, its only actor already done: ending it closes it
	replay := domain.Session{ID: "replay", Definition: domain.Definition{App: "care", Release: "1.0.0", Partition: "acme"}, Status: domain.SessionRunning, CreatedAt: e.clock.Now()}
	require.NoError(t, e.coord.CreateSession(context.Background(), replay, []domain.Agent{{ID: "replay-root", SessionID: "replay", DefinitionURN: "care:root:1", Status: domain.AgentClosed, CreatedAt: e.clock.Now()}}, nil, nil))
	q := &quiescer{end: func() { // the run's cancel ends its replay
		_, err := e.coord.TerminateSession(context.Background(), "replay", e.clock.Now())
		require.NoError(t, err)
	}}
	e.erase.Quiesce = q
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err, "the replay was ended first")
	assert.ElementsMatch(t, []string{"replay", "s1"}, res.Sessions)
	assert.Equal(t, []string{"care/acme"}, q.calls)
	assert.Equal(t, []string{"care/acme"}, sch.calls, "the schedules were paused too")

	// without the module's help the same session refuses the erase
	e = newEraseEnv(t)
	e.seed(t, "replay", "care", "acme", domain.SessionRunning)
	_, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
}

// A module that cannot quiesce fails the erase before anything is purged,
// naming the schedules it paused, and made again it finishes.
func TestErasePartitionFailsWhenAModuleCannotQuiesce(t *testing.T) {
	e := newEraseEnv(t)
	e.erase.Schedules = &pausedSchedules{}
	q := &quiescer{err: domain.Unavailable("the run did not settle", nil)}
	e.erase.Quiesce = q
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)

	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.True(t, e.exists(t, "s1"), "nothing was purged")
	found := false
	for _, d := range domain.As(err).Details {
		found = found || d.Field == "schedules_paused"
	}
	assert.True(t, found, "the schedules stay paused and the error says so")

	q.err = nil
	_, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.False(t, e.exists(t, "s1"))
}
