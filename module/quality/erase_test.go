package quality_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// partitionArchiver is a node of sessions, each of an app and a partition
// with a head; the file of a session up to a position names the session,
// so two sessions never share a file (a real archive holds the session's
// row).
type partitionArchiver struct {
	mu       sync.Mutex
	sessions map[string]struct {
		app, partition string
		head           int64
	}
	// origins are the sessions that are imports: where their rows first came from
	origins map[string][2]string
}

func (a *partitionArchiver) Archive(_ context.Context, session string, at int64) (quality.Captured, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[session]
	if !ok {
		return quality.Captured{}, domain.NotFound("session", session)
	}
	if at == 0 {
		at = s.head
	}
	c := quality.Captured{App: s.app, Head: at, Data: []byte(fmt.Sprintf("archive of %s to %d", session, at))}
	if s.partition != "" {
		c.OriginApp, c.OriginPartition = s.app, s.partition
	}
	if o, ok := a.origins[session]; ok {
		c.OriginApp, c.OriginPartition = o[0], o[1]
	}
	return c, nil
}

type erasure struct {
	m     *quality.Module
	store *evalmem.Store
	blobs *memory.ArtifactStore
}

func newErasure(t *testing.T) *erasure {
	t.Helper()
	e := &erasure{store: evalmem.New(), blobs: memory.NewArtifactStore()}
	arch := &partitionArchiver{sessions: map[string]struct {
		app, partition string
		head           int64
	}{
		"a1": {"shop", "acme", 20}, "a2": {"shop", "acme", 20},
		"g1": {"shop", "globex", 20},
		"n1": {"shop", "", 20}, // an app with no partition's session
		"d1": {"desk", "acme", 20},
		// imports are in no partition; each records where its rows came from
		"i1": {"shop", "", 20}, // a replay of acme's a1, in the app
		"i2": {"desk", "", 20}, // an import of shop's acme archive, in another app
		"i3": {"shop", "", 20}, // a replay of globex's g1
	}, origins: map[string][2]string{"i1": {"shop", "acme"}, "i2": {"shop", "acme"}, "i3": {"shop", "globex"}}}
	m, err := quality.New(quality.Deps{Store: e.store, Blobs: e.blobs, Archiver: arch, Clock: &clock{t: time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)}, IDs: &ids{}})
	require.NoError(t, err)
	e.m = m
	for _, app := range []string{"shop", "desk"} {
		require.NoError(t, e.store.PutBenchmark(context.Background(), quality.Benchmark{App: app, Name: "smoke", Bands: quality.DefaultBands(), UpdatedAt: T0}))
	}
	return e
}

func (e *erasure) holds(t *testing.T, app, prefix string) bool {
	t.Helper()
	_, err := e.blobs.Stat(context.Background(), quality.Home(app), "art_"+prefix)
	if domain.HasCode(err, "not_found") {
		return false
	}
	require.NoError(t, err)
	return true
}

func caseIDs(t *testing.T, m *quality.Module, app string) []string {
	t.Helper()
	cs, err := m.ListCases(context.Background(), app, quality.CaseFilter{})
	require.NoError(t, err)
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// A case records the partition of the session it was cut from, a copy of
// it and a case made over its prefix carry it, and a prefix no case holds
// names no origin: it is refused.
func TestACaseRecordsItsOriginsPartition(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	c, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("one", "a1", 12))
	require.NoError(t, err)
	assert.Equal(t, "acme", c.Origin.Partition)
	assert.Equal(t, "shop", c.Origin.App, "and the app it first came from")
	got, err := e.m.GetCase(ctx, "shop", c.ID)
	require.NoError(t, err)
	assert.Equal(t, "acme", got.Origin.Partition, "stored")

	kept, err := e.m.KeepCase(ctx, "shop", "ops", c.ID, smoke)
	require.NoError(t, err)
	assert.Equal(t, "acme", kept.Origin.Partition, "a copy carries the origin")

	byPrefix, err := e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "again", Origin: quality.Origin{Prefix: c.Origin.Prefix}})
	require.NoError(t, err)
	assert.Equal(t, "acme", byPrefix.Origin.Partition, "a case over a prefix takes the partition of the cases holding it")

	_, err = e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "orphan", Origin: quality.Origin{Prefix: "0000"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "no file: %v", err)

	other, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("none", "n1", 12))
	require.NoError(t, err)
	assert.Equal(t, "", other.Origin.Partition, "a session of an app with no partition has none")

	_, err = e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "spoof", Origin: quality.Origin{Session: "a1", At: 12, Partition: "globex"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a client names no origin partition for a session's case: %v", err)
	_, err = e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "spoof app", Origin: quality.Origin{Session: "a1", At: 12, App: "desk"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "nor an origin app: %v", err)
}

// The partition's erase removes its cases, their prefix files, their
// transcripts (on the row) and the rows that hold their text; another
// partition's cases and prefix files, another app's, stay; it is
// idempotent.
func TestDeletePartitionRemovesWhatItsSessionsLeftHere(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1 early", "a1", 12))
	require.NoError(t, err)
	a1b, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1 late", "a1", 14))
	require.NoError(t, err)
	a2, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a2", "a2", 12))
	require.NoError(t, err)
	g1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("g1", "g1", 12))
	require.NoError(t, err)
	d1, err := e.m.CreateCase(ctx, "desk", "ops", smoke, cut("d1", "d1", 12))
	require.NoError(t, err)
	n1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("n1", "n1", 12))
	require.NoError(t, err)
	freshAcme, err := e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "fresh", Origin: quality.Origin{Partition: "acme"}, Feed: fresh("x").Feed})
	require.NoError(t, err)
	for _, c := range []quality.Case{a1, a1b, a2, g1} {
		require.True(t, e.holds(t, "shop", c.Origin.Prefix), c.Name)
	}
	require.NotEqual(t, a1.Origin.Prefix, g1.Origin.Prefix, "a prefix is one session's file")

	// a run over acme's and globex's cases, one over acme's alone, a probe of acme's session
	require.NoError(t, e.store.PutEval(ctx, erasedEval("shop", "calm")))
	require.NoError(t, e.store.PutEval(ctx, erasedEval("desk", "calm")))
	mixed := erasedRun("run-mixed", "shop", a1.ID, g1.ID)
	acmeOnly := erasedRun("run-acme", "shop", a1b.ID, a2.ID)
	globexOnly := erasedRun("run-globex", "shop", g1.ID)
	probe := erasedRun("run-probe", "shop", "probe-case")
	probe.Owner = quality.RunOwner{Kind: quality.OwnerProbe, ID: probe.ID}
	probe.Probe = &quality.Probe{Case: quality.Case{ID: "probe-case", App: "shop", Origin: quality.Origin{Session: "a1", At: 12, App: "shop", Partition: "acme"}, Transcript: "customer: my card is 4111"}}
	for _, r := range []quality.Run{mixed, acmeOnly, globexOnly, probe} {
		require.NoError(t, e.store.CreateRun(ctx, r))
	}
	for _, cell := range [][2]string{{"run-mixed", a1.ID}, {"run-mixed", g1.ID}, {"run-acme", a1b.ID}, {"run-acme", a2.ID}, {"run-globex", g1.ID}, {"run-probe", "probe-case"}} {
		require.NoError(t, e.store.PutReplay(ctx, quality.Replay{Run: cell[0], Case: cell[1], Arm: quality.BaseArm, State: quality.ReplayDone, At: T0,
			Compare: []byte(`{"text":"customer said 4111"}`), Transcript: "customer: my card is 4111"}))
	}
	live := erasedGrade("shop", "calm", "live-acme", "acme")
	require.NoError(t, e.store.PutGrade(ctx, live))
	require.NoError(t, e.store.PutGrade(ctx, erasedGrade("shop", "calm", "live-globex", "globex")))
	require.NoError(t, e.store.PutGrade(ctx, erasedGrade("desk", "calm", "live-desk", "acme")))

	require.NoError(t, e.m.DeletePartition(ctx, "shop", "acme"))

	assert.ElementsMatch(t, []string{g1.ID, n1.ID, freshAcme.ID}, caseIDs(t, e.m, "shop"), "acme's cases that hold its content are gone; the fresh start's (it names acme only as where its replays open), globex's and the partitionless one stay")
	assert.Equal(t, []string{d1.ID}, caseIDs(t, e.m, "desk"), "another app's acme stays")
	for _, c := range []quality.Case{a1, a1b, a2} {
		assert.False(t, e.holds(t, "shop", c.Origin.Prefix), "the prefix of %s is gone", c.Name)
	}
	assert.True(t, e.holds(t, "shop", g1.Origin.Prefix), "globex's prefix stays")
	assert.True(t, e.holds(t, "shop", n1.Origin.Prefix))
	assert.True(t, e.holds(t, "desk", d1.Origin.Prefix))

	runs, err := e.store.ListRuns(ctx, "shop", quality.RunFilter{})
	require.NoError(t, err)
	ids := []string{}
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	assert.ElementsMatch(t, []string{"run-mixed", "run-globex"}, ids, "a run left with no case is removed (a probe's too); one with another partition's cases stays")
	rs, err := e.store.ListReplays(ctx, "run-mixed")
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, g1.ID, rs[0].Case, "a kept run keeps only the replays of the cases that stay")
	rs, err = e.store.ListReplays(ctx, "run-acme")
	require.NoError(t, err)
	assert.Empty(t, rs)
	rs, err = e.store.ListReplays(ctx, "run-globex")
	require.NoError(t, err)
	assert.Len(t, rs, 1)

	gs, err := e.store.ListGrades(ctx, "shop", "calm", quality.GradeFilter{})
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, "live-globex", gs[0].Session)
	gs, err = e.store.ListGrades(ctx, "desk", "calm", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Len(t, gs, 1, "another app's")

	require.NoError(t, e.m.DeletePartition(ctx, "shop", "acme"), "idempotent")
	assert.ElementsMatch(t, []string{g1.ID, n1.ID, freshAcme.ID}, caseIDs(t, e.m, "shop"))
	require.NoError(t, e.m.DeletePartition(ctx, "shop", ""), "no partition: nothing")
	assert.ElementsMatch(t, []string{g1.ID, n1.ID, freshAcme.ID}, caseIDs(t, e.m, "shop"))
}

func TestTheQualityModuleErasesPartitions(t *testing.T) {
	var _ module.PartitionDeleter = (*quality.Module)(nil)
	var _ module.PartitionQuiescer = (*quality.Module)(nil)
}

func erasedRun(id, app string, cases ...string) quality.Run {
	return quality.Run{ID: id, App: app, Owner: quality.OfBenchmark("smoke"), Cases: cases, Arms: []quality.Arm{{Name: quality.BaseArm, Revision: 1}},
		Status: quality.RunDone, CreatedAt: T0}
}

func erasedEval(app, name string) quality.Eval {
	return quality.Eval{App: app, Name: name, Version: 1, Matcher: match.MustParse(`{"when":{"actor_ran":{"definition":"front"}}}`), Rule: quality.RuleDefault, CreatedAt: T0}
}

func erasedGrade(app, eval, session, partition string) quality.Grade {
	v := 1.0
	return quality.Grade{App: app, Eval: eval, Version: 1, Session: session, Partition: partition, Slice: match.Slice{From: 3, To: 5, Fork: 2}, Value: &v,
		Judge: &quality.JudgeGrade{Agent: "g", App: "arbor-quality", Reason: "the customer gave a card number"}, Source: quality.GradeSource{Kind: quality.SourceOnDemand}, MatchedAt: T0, At: T0}
}

// A purged session takes its grades, matches and follow as a live session;
// the cases cut from it stay, each a deliberate copy that outlives the purge
// (removed by deleting the case or erasing its partition), with their
// prefix files, runs and replays, and the purge names them (KeptAfterPurge).
// A replay's own grades, another session's, and an archive (SessionDeleted)
// leave what they are. Told again it removes nothing.
func TestAPurgedSessionKeepsItsCasesAndTakesItsGrades(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1 early", "a1", 12))
	require.NoError(t, err)
	a1b, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1 late", "a1", 14))
	require.NoError(t, err)
	a1copy, err := e.m.KeepCase(ctx, "shop", "ops", a1.ID, smoke)
	require.NoError(t, err)
	a2, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a2", "a2", 12))
	require.NoError(t, err)

	require.NoError(t, e.store.PutEval(ctx, erasedEval("shop", "calm")))
	live := erasedGrade("shop", "calm", "a1", "acme")
	replay := erasedGrade("shop", "calm", "a1", "acme")
	replay.Run, replay.Slice.From = "run-keep", 30
	other := erasedGrade("shop", "calm", "a2", "acme")
	for _, g := range []quality.Grade{live, replay, other} {
		require.NoError(t, e.store.PutGrade(ctx, g))
	}
	mixed := erasedRun("run-mixed", "shop", a1.ID, a2.ID)
	require.NoError(t, e.store.CreateRun(ctx, mixed))
	for _, c := range []string{a1.ID, a2.ID} {
		require.NoError(t, e.store.PutReplay(ctx, quality.Replay{Run: "run-mixed", Case: c, Arm: quality.BaseArm, State: quality.ReplayDone, At: T0, Transcript: "customer: my card is 4111"}))
	}

	// an archive keeps the grading history
	require.NoError(t, e.m.SessionDeleted(ctx, module.SessionRef{ID: "a2", App: "shop"}))
	gs, err := e.store.ListGrades(ctx, "shop", "calm", quality.GradeFilter{Session: "a2"})
	require.NoError(t, err)
	assert.Len(t, gs, 1, "SessionDeleted at an archive removes no grade")

	all := []string{a1.ID, a1b.ID, a1copy.ID, a2.ID}
	require.NoError(t, e.m.SessionPurged(ctx, module.SessionRef{ID: "a1", App: "shop"}))
	assert.ElementsMatch(t, all, caseIDs(t, e.m, "shop"), "every case stays: a case is a deliberate copy that outlives a purge")
	for _, c := range []quality.Case{a1, a1b, a1copy, a2} {
		assert.True(t, e.holds(t, "shop", c.Origin.Prefix), "the prefix of %s stays", c.Name)
	}
	gs, err = e.store.ListGrades(ctx, "shop", "calm", quality.GradeFilter{})
	require.NoError(t, err)
	got := []string{}
	for _, g := range gs {
		got = append(got, g.Session+"/"+g.Run)
	}
	assert.ElementsMatch(t, []string{"a1/run-keep", "a2/"}, got, "the live grade of a1 goes, the run's and a2's stay")
	rs, err := e.store.ListReplays(ctx, "run-mixed")
	require.NoError(t, err)
	assert.Len(t, rs, 2, "the replays of the kept cases stay")

	kept, err := e.m.KeptAfterPurge(ctx, module.SessionRef{ID: "a1", App: "shop"})
	require.NoError(t, err)
	require.NotNil(t, kept, "the purge names the copies left of a1")
	assert.Equal(t, "quality cases holding a prefix of the purged session", kept.What)
	assert.Equal(t, 3, kept.Count)
	assert.ElementsMatch(t, []string{a1.ID, a1b.ID, a1copy.ID}, kept.IDs)
	assert.NotEmpty(t, kept.Remove, "and how each is removed")
	none, err := e.m.KeptAfterPurge(ctx, module.SessionRef{ID: "unknown", App: "shop"})
	require.NoError(t, err)
	assert.Nil(t, none, "a session no case was cut from keeps nothing")

	require.NoError(t, e.m.SessionPurged(ctx, module.SessionRef{ID: "a1", App: "shop"}), "idempotent")
	assert.ElementsMatch(t, all, caseIDs(t, e.m, "shop"))
	require.NoError(t, e.m.SessionPurged(ctx, module.SessionRef{ID: "unknown", App: "shop"}), "a session it knows nothing of is no error")
}

// A prefix file that stays fails the erase and leaves the case, so the
// erase made again finds the file and removes it.
func TestDeletePartitionFailsWhenAPrefixFileStaysAndFinishesOnRetry(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	require.True(t, e.holds(t, "shop", a1.Origin.Prefix))

	e.blobs.FailNext("Delete", nil)
	err = e.m.DeletePartition(ctx, "shop", "acme")
	require.Error(t, err, "the file stayed: the erase says so")
	assert.Equal(t, []string{a1.ID}, caseIDs(t, e.m, "shop"), "the case stays, so a retry finds the file")
	assert.True(t, e.holds(t, "shop", a1.Origin.Prefix))

	require.NoError(t, e.m.DeletePartition(ctx, "shop", "acme"))
	assert.Empty(t, caseIDs(t, e.m, "shop"))
	assert.False(t, e.holds(t, "shop", a1.Origin.Prefix))
}

// An operator deleting a case to remove its content is told when the
// file stayed, and the case is still there to delete again.
func TestDeleteCaseFailsWhenItsPrefixFileStays(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)

	e.blobs.FailNext("Delete", nil)
	require.Error(t, e.m.DeleteCase(ctx, "shop", a1.ID))
	assert.Equal(t, []string{a1.ID}, caseIDs(t, e.m, "shop"))

	require.NoError(t, e.m.DeleteCase(ctx, "shop", a1.ID))
	assert.Empty(t, caseIDs(t, e.m, "shop"))
	assert.False(t, e.holds(t, "shop", a1.Origin.Prefix))
}

// endsOnDone is a context that reads as live until something selects on
// its Done channel, which is closed: the erase's wait for a run to settle
// meets a context that ended, as a caller's would mid-wait.
type endsOnDone struct {
	context.Context
	mu    sync.Mutex
	asked bool
	done  chan struct{}
}

func (c *endsOnDone) Done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.asked {
		c.asked = true
		close(c.done)
	}
	return c.done
}

func (c *endsOnDone) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.asked {
		return context.Canceled
	}
	return nil
}

// An erase that waits for a running run to settle gives up when its
// context ends, returning the context's error rather than hanging.
func TestDeletePartitionDoesNotHangOnARunThatNeverSettles(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	r := erasedRun("run-live", "shop", a1.ID)
	r.Status = quality.RunRunning
	require.NoError(t, e.store.CreateRun(ctx, r))
	release := quality.HoldSettledForTest(e.m, "run-live")
	defer release()

	errc := make(chan error, 1)
	go func() {
		errc <- e.m.DeletePartition(&endsOnDone{Context: ctx, done: make(chan struct{})}, "shop", "acme")
	}()
	select {
	case err := <-errc:
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("the erase hangs on a run that never settles")
	}
}

// A case cut from a copy of the partition's session (a replay, an import of
// its archive, in the app or in another app) holds a prefix of the
// partition's ledger, so the partition's erase takes it, with its prefix file
// from its own app's home; a case cut from a copy of another partition's
// session stays.
func TestDeletePartitionTakesTheCasesCutFromItsCopies(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	fromReplay, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("of the replay", "i1", 12))
	require.NoError(t, err)
	assert.Equal(t, "acme", fromReplay.Origin.Partition, "the replay's origin, not its own (it has none)")
	assert.Equal(t, "shop", fromReplay.Origin.App)
	across, err := e.m.CreateCase(ctx, "desk", "ops", smoke, cut("of the import in desk", "i2", 12))
	require.NoError(t, err)
	assert.Equal(t, "shop", across.Origin.App, "the origin's app, not the case's")
	assert.Equal(t, "acme", across.Origin.Partition)
	kept, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("of globex's replay", "i3", 12))
	require.NoError(t, err)
	deskOwn, err := e.m.CreateCase(ctx, "desk", "ops", smoke, cut("desk's own acme", "d1", 12))
	require.NoError(t, err)

	require.NoError(t, e.m.DeletePartition(ctx, "shop", "acme"))
	assert.Equal(t, []string{kept.ID}, caseIDs(t, e.m, "shop"), "the case of the copy goes with the case of the session")
	assert.Equal(t, []string{deskOwn.ID}, caseIDs(t, e.m, "desk"), "desk's case of the import goes; desk's own acme is another partition")
	for _, c := range []quality.Case{a1, fromReplay} {
		assert.False(t, e.holds(t, "shop", c.Origin.Prefix), "the prefix of %s is gone", c.Name)
	}
	assert.False(t, e.holds(t, "desk", across.Origin.Prefix), "the prefix file in the app that holds the case")
	assert.True(t, e.holds(t, "shop", kept.Origin.Prefix))
	assert.True(t, e.holds(t, "desk", deskOwn.Origin.Prefix))
}

// A probe of a copy is found by the copy's origin: erased with the
// partition, in whichever app it was run.
func TestDeletePartitionTakesTheProbesOfItsCopies(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	probe := func(id, app, session, originApp, partition string) quality.Run {
		r := erasedRun(id, app, "pc-"+id)
		r.Owner = quality.RunOwner{Kind: quality.OwnerProbe, ID: id}
		r.Probe = &quality.Probe{Case: quality.Case{ID: "pc-" + id, App: app, Origin: quality.Origin{Session: session, At: 12, App: originApp, Partition: partition}}}
		return r
	}
	for _, r := range []quality.Run{probe("p-own", "shop", "a1", "shop", "acme"), probe("p-copy", "desk", "i2", "shop", "acme"), probe("p-other", "shop", "i3", "shop", "globex")} {
		require.NoError(t, e.store.CreateRun(ctx, r))
	}
	require.NoError(t, e.m.DeletePartition(ctx, "shop", "acme"))
	left := func(app string) []string {
		rs, err := e.store.ListRuns(ctx, app, quality.RunFilter{})
		require.NoError(t, err)
		out := []string{}
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	assert.Equal(t, []string{"p-other"}, left("shop"))
	assert.Empty(t, left("desk"), "the probe of the import in another app")
}

// A purged session takes the probe runs of it, found by the session: the
// purge reads none of the app's other runs (it would fail on a ListRuns).
func TestAPurgeFindsTheProbesOfItsSessionWithoutListingTheRuns(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	mk := func(id, session string) quality.Run {
		r := erasedRun(id, "shop", "pc-"+id)
		r.Owner = quality.RunOwner{Kind: quality.OwnerProbe, ID: id}
		r.Probe = &quality.Probe{Case: quality.Case{ID: "pc-" + id, App: "shop", Origin: quality.Origin{Session: session, At: 12, App: "shop", Partition: "acme"}}}
		return r
	}
	require.NoError(t, e.store.CreateRun(ctx, mk("p-a1", "a1")))
	require.NoError(t, e.store.CreateRun(ctx, mk("p-a2", "a2")))
	e.store.FailNext(evalmem.OpListRuns, 1)
	require.NoError(t, e.m.SessionPurged(ctx, module.SessionRef{ID: "a1", App: "shop"}), "no read of every run of the app")
	_, err := e.store.ListRuns(ctx, "shop", quality.RunFilter{})
	require.Error(t, err, "the armed failure is still waiting: the purge never listed the runs")
	rs, err := e.store.ListRuns(ctx, "shop", quality.RunFilter{})
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "p-a2", rs[0].ID, "the purged session's probe is gone, another session's stays")
}

// DeleteCase takes the file first, then the row. The row's delete failing
// after the file went leaves a case whose file is gone; the delete made again
// finds no file (a delete of a missing file is no error) and removes the row.
func TestDeleteCaseIsRepeatableAfterItsRowDeleteFails(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	require.True(t, e.holds(t, "shop", a1.Origin.Prefix))

	e.store.FailNext(evalmem.OpDeleteCase, 1)
	require.Error(t, e.m.DeleteCase(ctx, "shop", a1.ID), "the row stayed: the delete says so")
	assert.Equal(t, []string{a1.ID}, caseIDs(t, e.m, "shop"), "the case stays")
	assert.False(t, e.holds(t, "shop", a1.Origin.Prefix), "the file went first")

	require.NoError(t, e.m.DeleteCase(ctx, "shop", a1.ID), "made again: the missing file is no error")
	assert.Empty(t, caseIDs(t, e.m, "shop"))
	require.True(t, domain.HasCode(e.m.DeleteCase(ctx, "shop", a1.ID), quality.CodeCaseNotFound), "and a third time: no such case")
}

// The erase asks the module to stop the runs that hold the partition's
// content before the kernel's check for running sessions: a run with a case
// cut from the partition (or from a copy of it, or a fresh start opened
// there), and a probe of it, is cancelled and settled; another partition's
// run is left running.
func TestQuiescePartitionCancelsTheRunsThatHoldIt(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	copyCase, err := e.m.CreateCase(ctx, "desk", "ops", smoke, cut("of the import in desk", "i2", 12))
	require.NoError(t, err)
	g1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("g1", "g1", 12))
	require.NoError(t, err)
	freshAcme, err := e.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "fresh", Origin: quality.Origin{Partition: "acme"}, Feed: fresh("x").Feed})
	require.NoError(t, err)
	running := func(id, app string, cases ...string) quality.Run {
		r := erasedRun(id, app, cases...)
		r.Status = quality.RunRunning
		return r
	}
	probe := running("run-probe", "shop", "pc")
	probe.Owner = quality.RunOwner{Kind: quality.OwnerProbe, ID: probe.ID}
	probe.Probe = &quality.Probe{Case: quality.Case{ID: "pc", App: "shop", Origin: quality.Origin{Session: "a1", At: 12, App: "shop", Partition: "acme"}}}
	for _, r := range []quality.Run{running("run-acme", "shop", a1.ID), running("run-desk", "desk", copyCase.ID), running("run-globex", "shop", g1.ID),
		running("run-fresh", "shop", freshAcme.ID), probe} {
		require.NoError(t, e.store.CreateRun(ctx, r))
	}

	require.NoError(t, e.m.QuiescePartition(ctx, "shop", "acme"))
	status := func(app, id string) quality.RunStatus {
		r, err := e.store.GetRun(ctx, app, id)
		require.NoError(t, err)
		return r.Status
	}
	assert.Equal(t, quality.RunCancelled, status("shop", "run-acme"))
	assert.Equal(t, quality.RunCancelled, status("desk", "run-desk"), "a run in the app that holds a copy's case")
	assert.Equal(t, quality.RunCancelled, status("shop", "run-fresh"), "a fresh start opens its replays in the partition")
	assert.Equal(t, quality.RunCancelled, status("shop", "run-probe"))
	assert.Equal(t, quality.RunRunning, status("shop", "run-globex"), "another partition's run runs on")
	require.NoError(t, e.m.QuiescePartition(ctx, "shop", "acme"), "made again: nothing running")
	require.NoError(t, e.m.QuiescePartition(ctx, "shop", ""), "no partition: nothing")
}

// A run that does not settle before the erase's context ends fails the
// quiesce with the context's error, not a hang.
func TestQuiescePartitionDoesNotHangOnARunThatNeverSettles(t *testing.T) {
	ctx := context.Background()
	e := newErasure(t)
	a1, err := e.m.CreateCase(ctx, "shop", "ops", smoke, cut("a1", "a1", 12))
	require.NoError(t, err)
	r := erasedRun("run-live", "shop", a1.ID)
	r.Status = quality.RunRunning
	require.NoError(t, e.store.CreateRun(ctx, r))
	release := quality.HoldSettledForTest(e.m, "run-live")
	defer release()

	errc := make(chan error, 1)
	go func() {
		errc <- e.m.QuiescePartition(&endsOnDone{Context: ctx, done: make(chan struct{})}, "shop", "acme")
	}()
	select {
	case err := <-errc:
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("the quiesce hangs on a run that never settles")
	}
}

// A node that died after CancelRun wrote cancelled and before the run's
// goroutine let go of its replays leaves a final run whose replay sessions
// are still live. Boot resumes no final run, so the quiesce of the next
// erase lets them go itself: recovery is automatic, never a hand-run
// terminate.
func TestQuiescePartitionLetsGoTheReplaysOfARunCancelledBeforeItsEnd(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "fresh", Origin: quality.Origin{Partition: "acme"}, Feed: fresh("x").Feed})
	require.NoError(t, err)
	started, err := h.Open(ctx, quality.SessionSpec{App: "shop", Partition: "acme"})
	require.NoError(t, err)
	r := erasedRun("run-died", "shop", c.ID)
	r.Status = quality.RunCancelled
	require.NoError(t, f.store.CreateRun(ctx, r))
	require.NoError(t, f.store.PutReplay(ctx, quality.Replay{Run: r.ID, Case: c.ID, Arm: quality.BaseArm, State: quality.ReplayRunning, Session: started.Session, At: T0}))

	require.NoError(t, f.m.QuiescePartition(ctx, "shop", "acme"))
	assert.Equal(t, 1, h.count(&h.purged), "the live replay was let go")
	res, err := f.store.GetReplay(ctx, r.ID, c.ID, quality.BaseArm)
	require.NoError(t, err)
	assert.Empty(t, res.Session, "and the record names no session")
	require.NoError(t, f.m.QuiescePartition(ctx, "shop", "acme"), "made again: nothing left")
	assert.Equal(t, 1, h.count(&h.purged))
}
