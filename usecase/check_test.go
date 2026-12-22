package usecase_test

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// tamperedCoord is the memory store with a hand on the snapshots it reads:
// the seam a defect is seeded through, since a store that is right never
// holds one.
type tamperedCoord struct {
	*memory.CoordinationStore
	mutate func(call int, s *domain.SessionSnapshot)
	calls  int
	enter  chan struct{} // told when a snapshot read starts
	gate   chan struct{} // a snapshot read waits for it to close
}

func (c *tamperedCoord) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	if c.enter != nil {
		c.enter <- struct{}{}
		<-c.gate
	}
	snaps, err := c.CoordinationStore.SessionSnapshot(ctx, q)
	if err == nil && c.mutate != nil {
		c.calls++
		for i := range snaps {
			c.mutate(c.calls, &snaps[i])
		}
	}
	return snaps, err
}

type fakeModules struct {
	names []string
	pages map[string][]domain.CheckRowsPage // by module: what each call answers, in order
	seen  []domain.CheckRowsQuery
	err   map[string]error
}

func (f *fakeModules) Names() []string { return f.names }
func (f *fakeModules) CheckRows(_ context.Context, name string, _ domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	f.seen = append(f.seen, q)
	if err := f.err[name]; err != nil {
		return domain.CheckRowsPage{}, err
	}
	ps := f.pages[name]
	if len(ps) == 0 {
		return domain.CheckRowsPage{}, nil
	}
	f.pages[name] = ps[1:]
	return ps[0], nil
}

func (e *endEnv) checker(coord interface {
	domain.Sessions
	domain.SnapshotReader
}) *usecase.ConsistencyCheck {
	return &usecase.ConsistencyCheck{Coord: coord, Blobs: e.blobs, Archives: e.archives, Ephemeral: e.ephemeral, Clock: e.clock}
}

func TestCheck_AClosedSessionIsCleanAndALiveOneIsSkipped(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	closed, _ := e.closedCare(t)
	live := e.createCare(t, customer).Session

	got, err := e.checker(e.coord).Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	assert.Empty(t, got.Findings)
	assert.Empty(t, got.Next)
	assert.Equal(t, []domain.CheckSkipped{{Session: live.ID, Reason: "live"}}, got.Skipped)
	assert.Positive(t, got.Read)
	_ = closed
}

func TestCheck_ABudgetOfOneRowPagesThroughEverySession(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	for range 3 {
		e.closedCare(t)
	}
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, s *domain.SessionSnapshot) {
		for i := range s.Agents {
			s.Agents[i].TurnCount += 2 // a counter that is not what its steps add up to
		}
	}}
	c := e.checker(tamper)
	whole, err := c.Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	require.NotEmpty(t, whole.Findings)
	for _, f := range whole.Findings {
		assert.Equal(t, domain.CheckCounter, f.Check)
		assert.Equal(t, domain.CheckSeverityError, f.Severity)
	}

	var paged []domain.CheckFinding
	after, calls := "", 0
	for {
		calls++
		require.Less(t, calls, 500, "a budget of one row reaches the end")
		got, err := c.Do(ctx, usecase.CheckCmd{Limit: 1, After: after})
		require.NoError(t, err)
		paged = append(paged, got.Findings...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.ElementsMatch(t, whole.Findings, paged)
	assert.Greater(t, calls, 3)
}

func TestCheck_ACursorThatDoesNotDecodeOrIsAnotherVersionIsRefused(t *testing.T) {
	e := newEndEnv(t)
	c := e.checker(e.coord)
	for name, after := range map[string]string{
		"not base64":                 "!!!",
		"not json":                   base64.RawURLEncoding.EncodeToString([]byte("nope")),
		"version one, plain JSON":    base64.RawURLEncoding.EncodeToString([]byte(`{"v":1}`)),
		"version two, plain JSON":    base64.RawURLEncoding.EncodeToString([]byte(`{"v":2}`)),
		"version two, deflated":      craftCursor(2, []byte(`{"v":2}`)),
		"version four, deflated":     craftCursor(4, []byte(`{"v":4}`)),
		"version three, not JSON":    craftCursor(3, []byte(`nope`)),
		"version three, not deflate": base64.RawURLEncoding.EncodeToString([]byte{3, 0xff, 0xff, 0xff}),
		"a version byte alone":       base64.RawURLEncoding.EncodeToString([]byte{3}),
		"no version":                 base64.RawURLEncoding.EncodeToString([]byte(`{}`)),
	} {
		_, err := c.Do(context.Background(), usecase.CheckCmd{After: after})
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid.params"), name)
		de := domain.As(err)
		require.NotNil(t, de, name)
		assert.Equal(t, "after", de.Details[0].Field, name)
	}
	_, err := c.Do(context.Background(), usecase.CheckCmd{Limit: usecase.MaxCheckBudget + 1})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	_, err = c.Do(context.Background(), usecase.CheckCmd{Checks: []string{"nonsense"}})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

func TestCheck_AHeadThatMovedRestartsTheSessionAndSaysSo(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(call int, snap *domain.SessionSnapshot) {
		if call == 2 {
			snap.Head++ // the second read of the session sees a head that is not the first's
		}
	}}
	c := e.checker(tamper)
	// the session's ledger has a few rows: a budget that reads two of them at a time needs more than one page
	var skipped []domain.CheckSkipped
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 200)
		got, err := c.Do(ctx, usecase.CheckCmd{Limit: 4, After: after})
		require.NoError(t, err)
		skipped = append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.Contains(t, skipped, domain.CheckSkipped{Session: s.ID, Reason: "restarted: head moved"})
}

func TestCheck_OneCheckRunsAtATime(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.closedCare(t)
	tamper := &tamperedCoord{CoordinationStore: e.coord, enter: make(chan struct{}, 1), gate: make(chan struct{})}
	c := e.checker(tamper)
	var wg sync.WaitGroup
	wg.Add(1)
	var first error
	go func() {
		defer wg.Done()
		_, first = c.Do(ctx, usecase.CheckCmd{})
	}()
	<-tamper.enter // the first call holds the lock, inside a read

	_, err := c.Do(ctx, usecase.CheckCmd{})
	require.Error(t, err)
	assert.Equal(t, usecase.CodeCheckRunning, domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))
	_, err = c.DoResidue(ctx, usecase.ResidueCmd{Sessions: []string{"x"}})
	assert.Equal(t, usecase.CodeCheckRunning, domain.CodeOf(err))

	close(tamper.gate)
	wg.Wait()
	require.NoError(t, first)
	_, err = c.Do(ctx, usecase.CheckCmd{})
	assert.NoError(t, err, "the lock is let go with the call")
}

func TestCheck_AMissingStateBlobIsAWarningAndAMissingArchiveFileAnError(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, snap *domain.SessionSnapshot) {
		// a step that names a state document the blob store does not have
		snap.Entries = append(snap.Entries, domain.LedgerEntry{Pos: snap.Head + 1, Entry: domain.EntryStep, Step: &domain.TurnStep{
			AgentID: snap.Agents[0].ID, Pos: snap.Head + 1, SessionStep: 1, Notes: []domain.Note{{Type: domain.NoteState, Body: []byte(`{"sha256":"ab"}`)}}}})
		snap.Head++
	}}
	got, err := e.checker(tamper).Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameBlobs}})
	require.NoError(t, err)
	require.Len(t, got.Findings, 1, "%v", got.Findings)
	assert.Equal(t, domain.CheckSeverityWarn, got.Findings[0].Severity)
	assert.Equal(t, s.ID, got.Findings[0].Session)

	// an archived session: its file is read through the same checks, and a file that is gone is an error
	_, err = e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	got, err = e.checker(e.coord).Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "an archive round-trips to a clean session")
	archived, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	_, err = e.blobs.Delete(ctx, s.ID, archived.Archive.Ref)
	require.NoError(t, err)
	got, err = e.checker(e.coord).Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, "blob.archive", got.Findings[0].What)
	assert.Equal(t, domain.CheckSeverityError, got.Findings[0].Severity)
	got, err = e.checker(e.coord).Do(ctx, usecase.CheckCmd{Kind: usecase.CheckKindClosed})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "kind=closed leaves the archived session out")
}

// A fork owns the state documents its steps name (F-5): the check looks for
// them in the fork's own home alone, never its origin's, so a fork whose
// home lacks one is a finding whatever its origin holds, and an origin's
// purge changes nothing.
func TestCheck_AForksStateDocumentsAreLookedForInItsOwnHome(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	fork, _ := e.closedCare(t)
	origin, _ := e.closedCare(t)
	doc := []byte(`{"n":1}`)
	sha := domain.StateHash(doc)
	kept, err := e.blobs.Put(ctx, origin.ID, domain.StateMIME, domain.StateDocument(doc), domain.StateDocCreatedBy, e.clock.Now())
	require.NoError(t, err)
	require.Equal(t, domain.StateRef(sha), kept.Ref)
	body := []byte(`{"sha256":"` + sha + `"}`)
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, snap *domain.SessionSnapshot) {
		if snap.Session.ID != fork.ID {
			return
		}
		snap.Session.ForkedFrom = &domain.ForkOrigin{Session: origin.ID, At: 2}
		snap.Entries = append(snap.Entries, domain.LedgerEntry{Pos: snap.Head + 1, Entry: domain.EntryStep, Step: &domain.TurnStep{
			AgentID: snap.Agents[0].ID, Pos: snap.Head + 1, SessionStep: 1, Notes: []domain.Note{{Type: domain.NoteState, Body: body}}}})
		snap.Head++
	}}
	c := e.checker(tamper)
	got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameBlobs}, App: fork.App})
	require.NoError(t, err)
	assert.NotEmpty(t, got.Findings, "the origin's home holds it, the fork's does not: the fork owns its documents")

	require.NoError(t, e.blobs.Copy(ctx, origin.ID, fork.ID, kept.Ref))
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameBlobs}, App: fork.App})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "its own home holds it")

	ok, err := e.coord.DeleteSession(ctx, origin.ID)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = e.blobs.DeleteSession(ctx, origin.ID)
	require.NoError(t, err)
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameBlobs}, App: fork.App})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "an origin purged since takes nothing from the fork")
}

func TestCheck_AnOwedCallAttemptedLongAgoIsStale(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	ok, err := e.coord.DeleteSession(ctx, s.ID)
	require.NoError(t, err)
	require.True(t, ok)
	owed, err := e.coord.OwedLifecycleCalls(ctx, s.ID, 0)
	require.NoError(t, err)
	require.NotEmpty(t, owed, "a purge owes the purge-only call")
	c := e.checker(e.coord)

	got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "never attempted: not stale")

	require.NoError(t, e.coord.DeferLifecycleCall(ctx, s.ID, owed[0].ID, e.clock.Now().Add(-30*time.Minute)))
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "attempted recently: not stale")

	require.NoError(t, e.coord.DeferLifecycleCall(ctx, s.ID, owed[0].ID, e.clock.Now().Add(-2*time.Hour)))
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}})
	require.NoError(t, err)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, domain.CheckStale, got.Findings[0].Check)
	assert.Equal(t, s.ID, got.Findings[0].Session)
	assert.Equal(t, domain.CheckSeverityError, got.Findings[0].Severity)

	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNamePositions}})
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "a check not asked for is not run")
}

func TestCheck_TheModulesOrphansArePagedThroughTheCursor(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	orphan := func(mod, session string) domain.CheckFinding {
		return domain.CheckFinding{Check: domain.CheckOrphan, Severity: domain.CheckSeverityError, Session: session, What: mod + ".row", Detail: "a row of no session"}
	}
	mods := &fakeModules{names: []string{"a", "b", "c"}, pages: map[string][]domain.CheckRowsPage{
		"a": {{Findings: []domain.CheckFinding{orphan("a", "s1")}, Next: "a1", Read: 3}, {Next: "", Read: 1}},
		"b": {{Findings: []domain.CheckFinding{orphan("b", "s2")}, Read: 2}},
	}, err: map[string]error{"c": assert.AnError}}
	c := e.checker(e.coord)
	c.Modules = mods

	var all []domain.CheckFinding
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 20)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameOrphans}, Limit: 3, After: after})
		require.NoError(t, err)
		all = append(all, got.Findings...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	require.Len(t, all, 3)
	assert.Equal(t, "a.row", all[0].What)
	assert.Equal(t, "b.row", all[1].What)
	assert.Equal(t, "orphan.module_failed", all[2].What, "one module's failure does not stop the others")
	assert.Equal(t, domain.CheckSeverityError, all[2].Severity, "a check that could not run is not a clean one")
	assert.Equal(t, "a1", mods.seen[1].After, "a module continues from the cursor it gave")
	assert.Equal(t, domain.CheckRowsOrphans, mods.seen[0].What)
}

func TestCheck_ResidueOfAPurgeFindsWhatCameBackAndTheKeysOfItsActors(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, roots := e.closedCare(t)
	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	require.True(t, res.Purged)
	mods := &fakeModules{names: []string{"m"}, pages: map[string][]domain.CheckRowsPage{}}
	c := e.checker(e.coord)
	c.Modules = mods
	cmd := usecase.ResidueCmd{App: s.App, Partition: s.Partition, Sessions: []string{s.ID}, Actors: res.Actors}

	got, err := c.DoResidue(ctx, cmd)
	require.NoError(t, err)
	assert.Empty(t, got.Findings, "a purge that finished leaves nothing")
	assert.Empty(t, got.Skipped)
	require.Len(t, mods.seen, 1)
	assert.Equal(t, domain.CheckRowsResidue, mods.seen[0].What)
	assert.Equal(t, []string{s.ID}, mods.seen[0].Residue.Sessions)

	// a blob, a session key, an actor's key and an owed call that is not the purge's come back
	_, err = e.blobs.Put(ctx, s.ID, "text/plain", []byte("back"), "x", e.clock.Now())
	require.NoError(t, err)
	_, err = e.ephemeral.AppendStream(ctx, domain.EventStreamKey(s.ID), nil, map[string]string{"k": "v"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	require.NoError(t, e.ephemeral.Set(ctx, domain.ContextKey(s.ID, roots[0]), []byte(`{}`), 0, e.clock.Now()))
	got, err = c.DoResidue(ctx, cmd)
	require.NoError(t, err)
	var whats []string
	for _, f := range got.Findings {
		assert.Equal(t, domain.CheckResidue, f.Check)
		assert.Equal(t, domain.CheckSeverityError, f.Severity)
		whats = append(whats, f.What)
	}
	assert.ElementsMatch(t, []string{"residue.blob", "residue.key", "residue.key"}, whats)

	// without the actors (an erase names none) the per-actor key is not looked for, and the answer says so
	cmd.Actors = nil
	got, err = c.DoResidue(ctx, cmd)
	require.NoError(t, err)
	assert.Len(t, got.Findings, 2, "the blob and the session-level key")
	require.Len(t, got.Skipped, 1)
	assert.Contains(t, got.Skipped[0].Reason, "per-actor")

	// a session that is still there is residue
	live := e.createCare(t, customer).Session
	got, err = c.DoResidue(ctx, usecase.ResidueCmd{Sessions: []string{live.ID}})
	require.NoError(t, err)
	require.NotEmpty(t, got.Findings)
	assert.Equal(t, "residue.session", got.Findings[0].What)

	_, err = c.DoResidue(ctx, usecase.ResidueCmd{Sessions: make([]string, usecase.MaxResidueSessions+1)})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

// archivesFailing reads every archive but the named sessions', which answer err.
type archivesFailing struct {
	usecase.ArchiveReader
	fail map[string]error
}

func (a archivesFailing) Read(ctx context.Context, s domain.Session) (domain.Archive, error) {
	if err := a.fail[s.ID]; err != nil {
		return domain.Archive{}, err
	}
	return a.ArchiveReader.Read(ctx, s)
}

// One session's own data that cannot be read is a finding, and the sweep goes
// on to the sessions past it; only a retryable error fails the call.
func TestCheck_AnArchiveThatCannotBeReadIsAFindingAndTheSweepGoesOn(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	var ids []string
	for range 3 {
		s, _ := e.closedCare(t)
		_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
		require.NoError(t, err)
		ids = append(ids, s.ID)
	}
	// one of them is a closed session whose snapshot cannot be read either
	bad := ids[1]
	c := e.checker(e.coord)
	c.Archives = archivesFailing{ArchiveReader: e.archives, fail: map[string]error{bad: domain.New("internal.archive", "the archive does not decode")}}

	got, err := c.Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err, "a session's own undecodable data does not fail the call")
	require.Len(t, got.Findings, 1, "%v", got.Findings)
	assert.Equal(t, "blob.archive_unreadable", got.Findings[0].What)
	assert.Equal(t, domain.CheckSeverityError, got.Findings[0].Severity)
	assert.Equal(t, bad, got.Findings[0].Session)
	assert.Empty(t, got.Next)
	assert.Greater(t, got.Read, 3, "the others were read")

	// a budget of one row, paged: the sweep passes the bad session in the same way
	var all []domain.CheckFinding
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 500)
		p, err := c.Do(ctx, usecase.CheckCmd{Limit: 1, After: after})
		require.NoError(t, err)
		all = append(all, p.Findings...)
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	require.Len(t, all, 1)

	// a retryable error fails the call: the same cursor asks again
	c.Archives = archivesFailing{ArchiveReader: e.archives, fail: map[string]error{bad: domain.New("unavailable.store", "down").WithRetryable(true)}}
	_, err = c.Do(ctx, usecase.CheckCmd{})
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))
	c.Archives = e.archives
	got, err = c.Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	assert.Empty(t, got.Findings)
}

// A closed session whose snapshot or whose blob probe fails for good is a
// finding too.
func TestCheck_ASessionWhoseRowsCannotBeReadIsAFindingAndTheSweepGoesOn(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	bad, _ := e.closedCare(t)
	e.closedCare(t)
	c := e.checker(&snapshotFailing{CoordinationStore: e.coord, fail: map[string]error{bad.ID: domain.New("internal.store", "a row does not scan")}})
	got, err := c.Do(ctx, usecase.CheckCmd{})
	require.NoError(t, err)
	require.Len(t, got.Findings, 1, "%v", got.Findings)
	assert.Equal(t, "position.unreadable", got.Findings[0].What)
	assert.Equal(t, bad.ID, got.Findings[0].Session)
	assert.Equal(t, domain.CheckSeverityError, got.Findings[0].Severity)

	c = e.checker(&snapshotFailing{CoordinationStore: e.coord, fail: map[string]error{bad.ID: domain.New("unavailable.store", "down").WithRetryable(true)}})
	_, err = c.Do(ctx, usecase.CheckCmd{})
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))
}

type snapshotFailing struct {
	*memory.CoordinationStore
	fail map[string]error
}

func (c *snapshotFailing) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	for _, id := range q.SessionIDs {
		if err := c.fail[id]; err != nil {
			return nil, err
		}
	}
	return c.CoordinationStore.SessionSnapshot(ctx, q)
}

// bindingSeeding adds a binding delivered past the head to a snapshot that
// asked for the session's bindings, as a store that kept a bad one would
// answer; a query that does not ask gets none, so a check that never asks
// never sees it.
type bindingSeeding struct{ *memory.CoordinationStore }

func (c bindingSeeding) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	snaps, err := c.CoordinationStore.SessionSnapshot(ctx, q)
	if err == nil && q.Bindings {
		for i := range snaps {
			snaps[i].Bindings = append(snaps[i].Bindings, domain.Binding{ID: "b-bad", Session: snaps[i].Session.ID, Position: snaps[i].Head + 5})
		}
	}
	return snaps, err
}

func TestCheck_AClosedSessionsBindingPastTheHeadIsFound(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	c := e.checker(bindingSeeding{e.coord})
	for _, limit := range []int{0, 1} { // one page, and a ledger paged to its last
		var all []domain.CheckFinding
		after := ""
		for i := 0; ; i++ {
			require.Less(t, i, 500)
			got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNamePositions}, Limit: limit, After: after})
			require.NoError(t, err)
			all = append(all, got.Findings...)
			if got.Next == "" {
				break
			}
			after = got.Next
		}
		require.Len(t, all, 1, "limit %d: %v", limit, all)
		assert.Equal(t, "position.binding", all[0].What)
		assert.Equal(t, s.ID, all[0].Session)
	}
}

// A run scoped to an app does not fail on another app's orphan, nor on a
// stale call of another app: a module's finding names the app its row names;
// another app's is left out, one that names none cannot be judged against the
// scope and is a warning.
func TestCheck_AScopedRunLeavesOutAnotherAppsOrphansAndStaleCalls(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	orphan := func(app, session string) domain.CheckFinding {
		return domain.CheckFinding{Check: domain.CheckOrphan, Severity: domain.CheckSeverityError, App: app, Session: session, What: "m.orphan", Detail: "a row of no session"}
	}
	newMods := func() *fakeModules {
		return &fakeModules{names: []string{"m"}, pages: map[string][]domain.CheckRowsPage{"m": {{Findings: []domain.CheckFinding{orphan("care", "s1"), orphan("other", "s2"), orphan("", "s3")}, Read: 3}}}}
	}
	c := e.checker(e.coord)
	c.Modules = newMods()
	got, err := c.Do(ctx, usecase.CheckCmd{App: "care", Checks: []string{usecase.CheckNameOrphans}})
	require.NoError(t, err)
	require.Len(t, got.Findings, 2, "%v", got.Findings)
	assert.Equal(t, "s1", got.Findings[0].Session)
	assert.Equal(t, domain.CheckSeverityError, got.Findings[0].Severity)
	assert.Equal(t, "s3", got.Findings[1].Session)
	assert.Equal(t, domain.CheckSeverityWarn, got.Findings[1].Severity, "no app to judge against the scope")

	c.Modules = newMods()
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameOrphans}})
	require.NoError(t, err)
	assert.Len(t, got.Findings, 3, "an unscoped run reports every one")
	for _, f := range got.Findings {
		assert.Equal(t, domain.CheckSeverityError, f.Severity)
	}

	// a stale owed call of another app
	s, _ := e.closedCare(t)
	ok, err := e.coord.DeleteSession(ctx, s.ID)
	require.NoError(t, err)
	require.True(t, ok)
	owed, err := e.coord.OwedLifecycleCalls(ctx, s.ID, 0)
	require.NoError(t, err)
	require.NotEmpty(t, owed)
	require.NoError(t, e.coord.DeferLifecycleCall(ctx, s.ID, owed[0].ID, e.clock.Now().Add(-2*time.Hour)))
	c = e.checker(e.coord)
	got, err = c.Do(ctx, usecase.CheckCmd{App: "nobody", Checks: []string{usecase.CheckNameStale}})
	require.NoError(t, err)
	assert.Empty(t, got.Findings)
	got, err = c.Do(ctx, usecase.CheckCmd{App: s.App, Checks: []string{usecase.CheckNameStale}})
	require.NoError(t, err)
	assert.Len(t, got.Findings, 1)
}

// A module that cannot be reached fails the call, with the cursor the caller
// holds still good: the retry resumes at the same module. One that fails for
// good is an error finding, and so is a residue check's.
func TestCheck_AModuleThatCannotBeCheckedFailsTheCallOrIsAnErrorFinding(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	down := domain.New("unavailable.store", "the module's store is down").WithRetryable(true)
	mods := &fakeModules{names: []string{"a", "b"}, pages: map[string][]domain.CheckRowsPage{"a": {{Read: 1}}, "b": {{Read: 1}}}, err: map[string]error{"b": down}}
	c := e.checker(e.coord)
	c.Modules = mods

	first, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameOrphans}, Limit: 1})
	require.NoError(t, err)
	require.NotEmpty(t, first.Next, "module a took the budget")
	got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameOrphans}, After: first.Next})
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))
	assert.Empty(t, got.Findings)

	// the module is back: a retry of the call that failed answers, and the rest of the sweep is done
	delete(mods.err, "b")
	mods.pages["b"] = []domain.CheckRowsPage{{Read: 1}}
	got, err = c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameOrphans}, After: first.Next})
	require.NoError(t, err)
	assert.Empty(t, got.Findings)
	assert.Empty(t, got.Next)
	require.Len(t, mods.seen, 3)

	// residue: the same
	mods.err["b"] = down
	_, err = c.DoResidue(ctx, usecase.ResidueCmd{Sessions: []string{"x"}})
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))
	mods.err["b"] = assert.AnError
	res, err := c.DoResidue(ctx, usecase.ResidueCmd{Sessions: []string{"x"}})
	require.NoError(t, err)
	var failed []domain.CheckFinding
	for _, f := range res.Findings {
		if f.What == "residue.module_failed" {
			failed = append(failed, f)
		}
	}
	require.Len(t, failed, 1)
	assert.Equal(t, domain.CheckSeverityError, failed[0].Severity)
}

// What a module says it did not check goes into the answer's skipped.
func TestCheck_AModulesSkippedEntriesReachTheAnswer(t *testing.T) {
	e := newEndEnv(t)
	c := e.checker(e.coord)
	c.Modules = &fakeModules{names: []string{"m"}, pages: map[string][]domain.CheckRowsPage{"m": {{Skipped: []domain.CheckSkipped{{Reason: "m: not checked"}}}}}}
	got, err := c.DoResidue(context.Background(), usecase.ResidueCmd{Sessions: []string{"x"}, Actors: []string{"a"}})
	require.NoError(t, err)
	assert.Equal(t, []domain.CheckSkipped{{Reason: "m: not checked"}}, got.Skipped)
}

// The stale phase has its own cursor: a backlog of owed calls never attempted
// (they sort first) at least as large as the budget does not hide the stale
// ones past it, and the sweep is not done until the owed list was read to the
// end.
func TestCheck_TheStalePhasePagesThroughTheOwedListToItsEnd(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	var stale []string
	for i := range 4 {
		s, _ := e.closedCare(t)
		ok, err := e.coord.DeleteSession(ctx, s.ID)
		require.NoError(t, err)
		require.True(t, ok)
		if i < 2 {
			continue // never attempted: sorts before every stale one
		}
		owed, err := e.coord.OwedLifecycleCalls(ctx, s.ID, 0)
		require.NoError(t, err)
		require.NotEmpty(t, owed)
		for _, c := range owed {
			require.NoError(t, e.coord.DeferLifecycleCall(ctx, s.ID, c.ID, e.clock.Now().Add(-2*time.Hour)))
		}
		stale = append(stale, s.ID)
	}
	all, err := e.coord.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 2)

	c := e.checker(e.coord)
	var found []string
	after, calls := "", 0
	for {
		calls++
		require.Less(t, calls, 100)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}, Limit: 1, After: after})
		require.NoError(t, err)
		for _, f := range got.Findings {
			found = append(found, f.Session)
		}
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.Greater(t, calls, 2, "a budget of one row reads the owed list a row a call")
	assert.ElementsMatch(t, stale, slicesCompact(found), "every stale session was found")
	assert.Len(t, found, len(all)-countNever(all), "one finding for each stale call")
}

func countNever(calls []domain.LifecycleCall) int {
	n := 0
	for _, c := range calls {
		if c.AttemptedAt == nil {
			n++
		}
	}
	return n
}

func slicesCompact(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// A retryable failure leaves the caller's cursor as it was: the same after,
// asked again, answers what it would have answered.
func TestCheck_ARetryableFailureLeavesTheCursorGood(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	var ids []string
	for range 3 {
		s, _ := e.closedCare(t)
		_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
		require.NoError(t, err)
		ids = append(ids, s.ID)
	}
	c := e.checker(e.coord)
	first, err := c.Do(ctx, usecase.CheckCmd{Limit: 1})
	require.NoError(t, err)
	require.NotEmpty(t, first.Next, "a cursor in the middle of the sweep")
	want, err := c.Do(ctx, usecase.CheckCmd{Limit: 1, After: first.Next})
	require.NoError(t, err)

	down := archivesFailing{ArchiveReader: e.archives, fail: map[string]error{}}
	for _, id := range ids {
		down.fail[id] = domain.New("unavailable.store", "down").WithRetryable(true)
	}
	c.Archives = down
	_, err = c.Do(ctx, usecase.CheckCmd{Limit: 1, After: first.Next})
	require.Error(t, err)
	c.Archives = e.archives
	again, err := c.Do(ctx, usecase.CheckCmd{Limit: 1, After: first.Next})
	require.NoError(t, err)
	assert.Equal(t, want, again)
}

// A session with more actors than the cap is folded in rounds: the findings
// are the unbounded ones, the cursor carries at most the cap's actors, and
// the answer says the ledger is read again.
func TestCheck_ASessionWithMoreActorsThanTheCapIsFoldedInRounds(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	agents, err := e.coord.ListAgents(ctx, s.ID)
	require.NoError(t, err)
	require.Greater(t, len(agents), 1, "the care session has several actors")
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, snap *domain.SessionSnapshot) {
		for i := range snap.Agents {
			snap.Agents[i].TurnCount += 2
		}
	}}
	whole, err := e.checker(tamper).Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameCounters}})
	require.NoError(t, err)
	require.NotEmpty(t, whole.Findings)

	c := e.checker(tamper)
	c.ActorCap = 1
	var all []domain.CheckFinding
	var skipped []domain.CheckSkipped
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 500)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameCounters}, Limit: 3, After: after})
		require.NoError(t, err)
		all = append(all, got.Findings...)
		skipped = append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.ElementsMatch(t, whole.Findings, all)
	require.Len(t, skipped, 1)
	assert.Equal(t, s.ID, skipped[0].Session)
	assert.Contains(t, skipped[0].Reason, "read again")
}

// A residue check is paged by the same budget and a cursor over the list the
// caller sends: each call looks at some of the sessions, the modules are asked
// about those alone, the lock is held for one call, and the pages together
// find what one unpaged call finds.
func TestCheck_AResidueCheckPagesThroughTheSessionsItIsGiven(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	var ids []string
	for i := range 5 {
		id := "gone-" + string(rune('a'+i))
		ids = append(ids, id)
		if i%2 == 0 { // a blob came back for every other one
			_, err := e.blobs.Put(ctx, id, "text/plain", []byte("back"), "x", e.clock.Now())
			require.NoError(t, err)
		}
	}
	mods := &fakeModules{names: []string{"m"}, pages: map[string][]domain.CheckRowsPage{}}
	c := e.checker(e.coord)
	c.Modules = mods
	cmd := usecase.ResidueCmd{App: "care", Sessions: ids, Actors: []string{"a"}}

	whole, err := c.DoResidue(ctx, cmd)
	require.NoError(t, err)
	require.Len(t, whole.Findings, 3)
	require.Empty(t, whole.Next)

	mods.seen = nil
	var all []domain.CheckFinding
	calls := 0
	for {
		calls++
		require.Less(t, calls, 50)
		cmd.Limit = 1
		got, err := c.DoResidue(ctx, cmd)
		require.NoError(t, err)
		all = append(all, got.Findings...)
		if got.Next == "" {
			break
		}
		cmd.After = got.Next
	}
	assert.Greater(t, calls, 1, "a budget of one row takes several calls")
	assert.ElementsMatch(t, whole.Findings, all)
	var asked []string
	for _, q := range mods.seen {
		assert.Less(t, len(q.Residue.Sessions), len(ids), "a module is asked about a page, not the whole list")
		asked = append(asked, q.Residue.Sessions...)
	}
	assert.ElementsMatch(t, ids, asked, "and every session once")

	cmd.After = "!!!"
	_, err = c.DoResidue(ctx, cmd)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	cmd.After = ""
	cmd.Limit = 1
	first, err := c.DoResidue(ctx, cmd)
	require.NoError(t, err)
	cmd.After = first.Next
	cmd.Sessions = ids[:3] // not the list the cursor was made over
	_, err = c.DoResidue(ctx, cmd)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))

	// the same number of sessions, others: refused as well
	cmd.Sessions = append([]string{"another"}, ids[1:]...)
	require.Len(t, cmd.Sessions, len(ids))
	_, err = c.DoResidue(ctx, cmd)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	assert.Equal(t, "after", domain.As(err).Details[0].Field)
}

// The stale phase counts every row it touches, the rows it reads again
// included: a budget smaller than the owed list ends each call with a cursor,
// the sweep still reaches the end (a call advances at least one row), and each
// answer's read is what the call read.
func TestCheck_TheStalePhaseCountsEveryRowItReads(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	for range 3 {
		s, _ := e.closedCare(t)
		ok, err := e.coord.DeleteSession(ctx, s.ID)
		require.NoError(t, err)
		require.True(t, ok)
	}
	all, err := e.coord.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	n := len(all)
	require.Greater(t, n, 2)

	c := e.checker(e.coord)
	var reads []int
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 100)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}, Limit: 1, After: after})
		require.NoError(t, err)
		reads = append(reads, got.Read)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	var want []int
	for i := 1; i <= n; i++ {
		want = append(want, i)
	}
	want = append(want, n) // the short read that ends it
	assert.Equal(t, want, reads, "each call reads the rows before its place again, and says so")

	// a cap on the rows one sweep examines: past it the phase ends and says so
	c.StaleCap = 2
	var skipped []domain.CheckSkipped
	after = ""
	for i := 0; ; i++ {
		require.Less(t, i, 100)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}, Limit: 1, After: after})
		require.NoError(t, err)
		skipped = append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	require.Len(t, skipped, 1)
	assert.Contains(t, skipped[0].Reason, "first 2")
	assert.Contains(t, skipped[0].Reason, "most recently attempted", "the never-attempted sort first, so these are the hidden ones")

	// a list of exactly the cap's length has nothing past it: no skip
	c.StaleCap = n
	skipped = nil
	after = ""
	for i := 0; ; i++ {
		require.Less(t, i, 100)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameStale}, Limit: 1, After: after})
		require.NoError(t, err)
		skipped = append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.Empty(t, skipped, "the list is exactly as long as the cap")
}

// blobsFailing is a blob store whose Stat fails for good.
type blobsFailing struct {
	*memory.ArtifactStore
}

func (b blobsFailing) Stat(context.Context, string, string) (domain.Artifact, error) {
	return domain.Artifact{}, domain.New("internal.blob", "the blob store cannot read this home")
}

// A blob probe that fails for good says so once for the session in a call,
// however many state documents its steps name.
func TestCheck_AFailingBlobProbeIsOneFindingForTheSession(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, snap *domain.SessionSnapshot) {
		for i, sha := range []string{"aa", "bb", "cc"} {
			pos := snap.Head + int64(i) + 1
			body := []byte(`{"sha256":"` + sha + `"}`)
			snap.Entries = append(snap.Entries, domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, Step: &domain.TurnStep{
				AgentID: snap.Agents[0].ID, Pos: pos, SessionStep: int64(i + 1), Notes: []domain.Note{{Type: domain.NoteState, Body: body}}}})
		}
		snap.Head += 3
	}}
	c := e.checker(tamper)
	c.Blobs = blobsFailing{e.blobs}
	got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameBlobs}})
	require.NoError(t, err)
	var unreadable []domain.CheckFinding
	for _, f := range got.Findings {
		if f.What == "blob.unreadable" {
			unreadable = append(unreadable, f)
		}
	}
	require.Len(t, unreadable, 1, "%v", got.Findings)
	assert.Equal(t, s.ID, unreadable[0].Session)
}

// A session whose cursor would pass the bound is a finding and a skipped
// entry, and the sweep goes on past it: it checks the sessions after it and
// completes.
func TestCheck_ASessionWhoseCursorIsPastTheBoundIsSkippedWithAFinding(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	for range 3 {
		e.closedCare(t)
	}
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, s *domain.SessionSnapshot) {
		for i := range s.Agents {
			s.Agents[i].TurnCount += 2 // each session has a counter defect to find
		}
	}}
	c := e.checker(tamper)
	whole, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameCounters}})
	require.NoError(t, err)
	require.NotEmpty(t, whole.Findings)

	c.MaxCursorBytes = 150 // a cursor with a session in hand does not fit; one without does
	var all []domain.CheckFinding
	var skipped []domain.CheckSkipped
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 200)
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameCounters}, Limit: 1, After: after})
		require.NoError(t, err, "an oversize cursor is never an error")
		all = append(all, got.Findings...)
		skipped = append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	var oversize int
	for _, f := range all {
		if f.What == "position.cursor_oversize" {
			oversize++
			assert.Equal(t, domain.CheckSeverityWarn, f.Severity)
			assert.NotEmpty(t, f.Session)
			assert.Contains(t, f.Detail, "bytes")
			assert.Equal(t, "care", f.App, "the warning names the app of the session")
			row, err := e.coord.GetSession(ctx, f.Session)
			require.NoError(t, err)
			assert.Equal(t, row.Partition, f.Partition)
		}
	}
	assert.Positive(t, oversize, "a session was skipped for its cursor")
	assert.Len(t, skipped, oversize, "each said in skipped")
}

// A cursor whose fields are out of range is refused like one that does not
// decode, and never reaches a slice index.
func TestCheck_ACursorWithAFieldOutOfRangeIsRefused(t *testing.T) {
	e := newEndEnv(t)
	e.closedCare(t)
	c := e.checker(e.coord)
	c.Modules = &fakeModules{names: []string{"m"}}
	for name, cursor := range map[string]string{
		"a negative round":          `{"v":3,"session":{"id":"x","acc":{"round":-1}}}`,
		"a round past the ceiling":  `{"v":3,"session":{"id":"x","acc":{"round":1000000000}}}`,
		"a negative module index":   `{"v":3,"phase":"modules","mod":-1}`,
		"a negative stale position": `{"v":3,"phase":"stale","stale_pos":-5}`,
		"a stale position too big":  `{"v":3,"phase":"stale","stale_pos":1000000000}`,
		"a negative position":       `{"v":3,"session":{"id":"x","pos":-1}}`,
		"an unknown phase":          `{"v":3,"phase":"nonsense"}`,
	} {
		after := craftCursor(3, []byte(cursor))
		assert.NotPanics(t, func() {
			_, err := c.Do(context.Background(), usecase.CheckCmd{After: after})
			require.Error(t, err, name)
			assert.True(t, domain.HasCode(err, "req.invalid.params"), name)
			de := domain.As(err)
			require.NotNil(t, de, name)
			assert.Equal(t, "after", de.Details[0].Field, name)
		}, name)
	}
}

// craftCursor is a cursor of the given version byte over the deflated body.
func craftCursor(version byte, body []byte) string {
	var buf bytes.Buffer
	buf.WriteByte(version)
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	_, _ = w.Write(body)
	_ = w.Close()
	return base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

// A cursor that inflates past the cap is refused without being inflated
// further than the cap (a few MB of zeros deflate to a few KB).
func TestCheck_ACursorThatInflatesPastTheCapIsRefused(t *testing.T) {
	e := newEndEnv(t)
	c := e.checker(e.coord)
	bomb := craftCursor(3, append(append([]byte(`{"v":3,"phase":"","x":"`), bytes.Repeat([]byte("a"), 8<<20)...), []byte(`"}`)...))
	require.Less(t, len(bomb), 64<<10, "the crafted cursor is small")
	_, err := c.Do(context.Background(), usecase.CheckCmd{After: bomb})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	assert.Equal(t, "after", domain.As(err).Details[0].Field)
	assert.Contains(t, domain.As(err).Reason, "larger than a cursor of this node can be", "the cap refused it, not the parser")
}

// A session restarted for a moved head keeps the creation time the listing's
// cursor needs: when it is then skipped for its cursor's size, the sweep goes
// on to the older sessions rather than ending.
func TestCheck_ARestartedSessionSkippedForItsCursorLetsTheSweepReachTheOlderOnes(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	for range 3 {
		e.closedCare(t)
	}
	first, err := e.coord.FindSessions(ctx, domain.SessionFilter{Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Limit: 1})
	require.NoError(t, err)
	require.Len(t, first, 1)
	newest := first[0].ID // the sweep takes the listing's first
	reads := 0
	tamper := &tamperedCoord{CoordinationStore: e.coord, mutate: func(_ int, snap *domain.SessionSnapshot) {
		for i := range snap.Agents {
			snap.Agents[i].TurnCount += 2 // a counter defect in every session
		}
		if snap.Session.ID == newest {
			reads++
			if reads == 1 {
				snap.Head++ // the head the first read saw is not the next read's: the session restarts
			}
		}
	}}
	c := e.checker(tamper)
	counted := map[string]bool{}
	oversize := false
	after := ""
	for i := 0; ; i++ {
		require.Less(t, i, 500)
		if i == 2 {
			c.MaxCursorBytes = 120 // the call that restarts the newest session ends with it in hand, past the bound
		}
		got, err := c.Do(ctx, usecase.CheckCmd{Checks: []string{usecase.CheckNameCounters}, Limit: 3, After: after})
		require.NoError(t, err)
		for _, f := range got.Findings {
			switch f.What {
			case "position.cursor_oversize":
				oversize = oversize || f.Session == newest
				c.MaxCursorBytes = 0 // the bound has done its work: the older sessions are checked whole
			case "counter.turns":
				counted[f.Session] = true
			}
		}
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	assert.True(t, oversize, "the restarted newest session was skipped for its cursor")
	assert.Len(t, counted, 2, "the two older sessions were checked after it: %v", counted)
	assert.False(t, counted[newest])
}
