package usecase_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

type endEnv struct {
	*env
	blobs     *memory.ArtifactStore
	ephemeral *memory.EphemeralStore
	life      *toldLifecycle
	purge     usecase.PurgeSession
	archive   usecase.ArchiveSession
	archives  usecase.Archives
}

func newEndEnv(t *testing.T) *endEnv {
	e := &endEnv{env: newEnv(t), blobs: memory.NewArtifactStore(), ephemeral: memory.NewEphemeralStore(), life: &toldLifecycle{}}
	e.purge = usecase.PurgeSession{Coord: e.coord, Artifacts: e.blobs, Ephemeral: e.ephemeral, Lifecycle: e.life}
	e.archive = usecase.ArchiveSession{Coord: e.coord, Artifacts: e.blobs, Codec: archive.Codec{}, Ephemeral: e.ephemeral, Lifecycle: e.life, Clock: e.clock}
	e.archives = usecase.Archives{Artifacts: e.blobs, Codec: archive.Codec{}}
	return e
}

// closedCare is a care session that talked a little, closed, with a blob,
// and a stream, a cache and a scratch key for its first root.
func (e *endEnv) closedCare(t *testing.T) (domain.Session, []string) {
	t.Helper()
	ctx := context.Background()
	created := e.createCare(t, customer)
	id := created.Session.ID
	_, err := e.blobs.Put(ctx, id, "text/plain", []byte("an upload"), "cust-1", e.clock.Now())
	require.NoError(t, err)
	var roots []string
	for _, r := range created.Roots {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	root := roots[0]
	_, err = call(as(customer), e.post.Coord, id, "", e.post.Do, usecase.PostMessageCmd{AgentID: created.Roots["one"], Payload: json.RawMessage(`{"text":"hello"}`)})
	require.NoError(t, err)
	_, err = e.ephemeral.AppendStream(ctx, domain.OutboxStreamKey(id, root), nil, map[string]string{"k": "v"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	require.NoError(t, e.ephemeral.Set(ctx, domain.ContextKey(id, root), []byte(`{}`), 0, e.clock.Now()))
	require.NoError(t, e.ephemeral.HashSet(ctx, domain.KVKey(id, root), "x", `1`, 0, e.clock.Now()))
	for _, r := range roots {
		_, err := e.coord.KillSubtree(ctx, r, e.clock.Now())
		require.NoError(t, err)
	}
	s, err := e.coord.GetSession(ctx, id)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, s.Status)
	return s, roots
}

func (e *endEnv) keysGone(t *testing.T, sid, root string) {
	t.Helper()
	ctx := context.Background()
	info, err := e.ephemeral.StreamInfo(ctx, domain.OutboxStreamKey(sid, root), e.clock.Now())
	require.NoError(t, err)
	assert.Zero(t, info.Length)
	_, ok, err := e.ephemeral.Get(ctx, domain.ContextKey(sid, root), e.clock.Now())
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = e.ephemeral.HashGet(ctx, domain.KVKey(sid, root), "x", e.clock.Now())
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestPurgeSession_RemovesTheSessionItsBlobsAndKeysAndTellsTheModules(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, roots := e.closedCare(t)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Equal(t, 1, res.Blobs)
	assert.Equal(t, 1+4*len(roots), res.Keys, "the session's event stream and four keys per agent")

	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, arts)
	e.keysGone(t, s.ID, roots[0])
	assert.Equal(t, []string{s.ID}, e.life.deleted)

	// a second call is a no-op: nothing to purge, no one told
	res, err = e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.Equal(t, usecase.PurgeSessionResult{}, res)
	assert.Equal(t, []string{s.ID}, e.life.deleted)
}

func TestPurgeSession_RefusesASessionNotClosed(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	created := e.createCare(t, customer)
	_, err := e.blobs.Put(ctx, created.Session.ID, "text/plain", []byte("an upload"), "cust-1", e.clock.Now())
	require.NoError(t, err)

	_, err = e.purge.Do(ctx, operatorOn(t, e.coord, created.Session.ID), created.Session.ID)
	require.True(t, domain.HasCode(err, domain.CodeSessionOpen), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "terminate it first")
	_, err = e.coord.GetSession(ctx, created.Session.ID)
	require.NoError(t, err)
	arts, err := e.blobs.List(ctx, created.Session.ID)
	require.NoError(t, err)
	assert.Len(t, arts, 1, "nothing removed")
	assert.Empty(t, e.life.deleted)
}

// The ephemeral store failing stops the purge before anything of the
// session is gone; the call is retried whole.
func TestPurgeSession_EphemeralDownRemovesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	e.ephemeral.FailNext("Del", nil)

	_, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err, "the session stands")
	assert.Empty(t, e.life.deleted)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
}

// The kernel's delete failing leaves the session, its blobs and the
// modules as they were.
func TestPurgeSession_KernelFailureRemovesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	e.coord.FailNext("DeleteSession", nil)

	_, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Len(t, arts, 1)
	assert.Empty(t, e.life.deleted)
}

// lateDelivery is the coordination store with a hook run just before the
// kernel's delete: what a pump delivery still in flight does when the purge
// removed the keys while it was between its backlog read and its append.
type lateDelivery struct {
	*memory.CoordinationStore
	before func()
}

func (l lateDelivery) DeleteSession(ctx context.Context, id string) (bool, error) {
	l.before()
	return l.CoordinationStore.DeleteSession(ctx, id)
}

// A delivery that lands after the purge removed the session's keys and
// before the kernel's rows went re-creates a stream for a session that is
// about to not exist: the purge removes the keys again once the rows are
// gone, so none is left (the stream's TTL bounds a delivery that lands later
// still).
func TestPurgeSession_ADeliveryInFlightDoesNotLeaveAStream(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, roots := e.closedCare(t)
	e.purge.Coord = lateDelivery{CoordinationStore: e.coord, before: func() {
		_, err := e.ephemeral.AppendStream(ctx, domain.OutboxStreamKey(s.ID, roots[0]), nil, map[string]string{"late": "1"}, domain.AppendOpts{}, e.clock.Now())
		require.NoError(t, err)
	}}

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	e.keysGone(t, s.ID, roots[0])
}

// The blob store failing after the kernel's delete is returned; the
// session is gone, and a second call finishes the blobs.
func TestPurgeSession_BlobFailureIsFinishedByASecondCall(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	e.blobs.FailNext("DeleteSession", nil)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	assert.Contains(t, err.Error(), "purge it again")
	assert.True(t, res.Purged, "the kernel's delete stood")
	assert.Equal(t, []string{s.ID}, e.life.deleted, "the modules were told before the blobs")

	res, err = e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.False(t, res.Purged)
	assert.Equal(t, 1, res.Blobs, "the second call removed the blobs")
	assert.Equal(t, []string{s.ID}, e.life.deleted, "and told no one again")
}

// reads is what an operator reads of a session's ledger and a participant
// of its outbox, as JSON (the wire's comparison).
func (e *endEnv) reads(t *testing.T, sid string) (string, string) {
	t.Helper()
	led := usecase.ReadLedger{Coord: e.coord, Archives: e.archives}
	l, err := call(as(employee), e.coord, sid, "", led.Do, usecase.ReadLedgerQuery{Limit: 1000})
	require.NoError(t, err)
	l.Session = domain.Session{} // the row moves to archived; the rest must not
	out := usecase.ReadOutbox{Coord: e.coord, Archives: e.archives}
	o, err := call(as(customer), e.coord, sid, "", out.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	lb, err := json.Marshal(l)
	require.NoError(t, err)
	ob, err := json.Marshal(o)
	require.NoError(t, err)
	return string(lb), string(ob)
}

// An archive (docs/2026-10-04-design-archive.md §3): the session's rows leave for one
// archive file in its home, beside its blobs; its row is archived and
// points at the file; the modules were asked for their exports and told
// the rows are gone; its keys are removed. Its ledger and outbox read back
// the same, from the file, paged as before. A second call is a no-op, and
// a purge then removes the row and the whole home.
func TestArchiveSession_ArchivesAndReadsBack(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.life.exports = []domain.ModuleExport{{Module: "memory", Data: json.RawMessage(`{"notes":[]}`)}}
	s, roots := e.closedCare(t)
	ledger, outbox := e.reads(t, s.ID)
	page := usecase.ReadLedger{Coord: e.coord, Archives: e.archives}
	first, err := call(as(employee), e.coord, s.ID, "", page.Do, usecase.ReadLedgerQuery{Limit: 2})
	require.NoError(t, err)
	next, err := call(as(employee), e.coord, s.ID, "", page.Do, usecase.ReadLedgerQuery{Limit: 2, AfterPos: first.LastPos})
	require.NoError(t, err)

	closed, err := e.coord.LedgerSince(ctx, s.ID, 0, 0)
	require.NoError(t, err)
	ended, ok := domain.OutcomeOf(closed)
	require.True(t, ok, "the close wrote its outcome")

	e.clock.Advance(time.Minute)
	res, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Archived)
	assert.Equal(t, &ended, res.Archive.Outcome, "the archive record keeps how the session ended")
	got, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	require.NotNil(t, got.Archive)
	assert.Equal(t, res.Archive, *got.Archive)
	assert.Equal(t, e.clock.Now(), got.Archive.At)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	require.Len(t, arts, 2, "the upload stays, beside the archive file")
	assert.Equal(t, []string{s.ID}, e.life.exported)
	assert.Equal(t, []string{s.ID}, e.life.deleted, "the modules are told the rows are gone")
	e.keysGone(t, s.ID, roots[0])
	agents, err := e.coord.ListAgents(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, agents, "no row of it is left in the kernel's tables")

	arc, err := e.archives.Read(ctx, got)
	require.NoError(t, err)
	assert.Equal(t, e.life.exports, arc.Modules)
	assert.Equal(t, got.Archive.Head, arc.Head)
	l2, o2 := e.reads(t, s.ID)
	assert.JSONEq(t, ledger, l2, "the ledger reads back the same from the archive")
	assert.JSONEq(t, outbox, o2, "the outbox reads back the same, as the participant read it")
	first2, err := call(as(employee), e.coord, s.ID, "", page.Do, usecase.ReadLedgerQuery{Limit: 2})
	require.NoError(t, err)
	next2, err := call(as(employee), e.coord, s.ID, "", page.Do, usecase.ReadLedgerQuery{Limit: 2, AfterPos: first2.LastPos})
	require.NoError(t, err)
	assert.Equal(t, first.Entries, first2.Entries, "paged the same")
	assert.Equal(t, next.Entries, next2.Entries)
	assert.Equal(t, next.Steps, next2.Steps)
	_, err = call(as(customer), e.coord, s.ID, "", page.Do, usecase.ReadLedgerQuery{})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a participant reads the outbox, never the ledger: %v", err)

	_, err = call(as(customer), e.post.Coord, s.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: roots[0], Payload: json.RawMessage(`{"text":"anyone?"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeSessionArchived), "a post is refused: %v", err)

	again, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.False(t, again.Archived)
	assert.Equal(t, res.Archive, again.Archive)

	p, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, p.Purged)
	assert.Equal(t, 2, p.Blobs, "the upload and the archive file")
	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

func TestArchiveSession_RefusesASessionNotClosed(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	created := e.createCare(t, customer)
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, created.Session.ID), created.Session.ID)
	require.True(t, domain.HasCode(err, domain.CodeSessionOpen), "%v", err)
	arts, err := e.blobs.List(ctx, created.Session.ID)
	require.NoError(t, err)
	assert.Empty(t, arts, "no archive written")
	assert.Empty(t, e.life.exported)
	_, err = e.archive.Do(ctx, operatorOn(t, e.coord, ""), "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = e.archive.Do(ctx, operatorOn(t, e.coord, "nope"), "nope")
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

// lateCoord appends a fact (a module's failed lifecycle call) to the
// session just before the first archive, after the session was read: the
// archive is stale and the use case reads the session again.
type lateCoord struct {
	*memory.CoordinationStore
	clock domain.Clock
	late  int
}

func (c *lateCoord) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	if c.late > 0 {
		c.late--
		if err := c.AppendEvents(ctx, sessionID, []domain.LedgerEvent{{Kind: domain.LedgerEventModuleFailed, Payload: json.RawMessage(`{"module":"m","call":"session_closed","error":"late"}`)}}, c.clock.Now()); err != nil {
			return err
		}
	}
	return c.CoordinationStore.ArchiveSession(ctx, sessionID, rec)
}

// A late write between the read and the kernel's archive makes it stale:
// the use case reads the session again, writes a newer archive holding the
// late fact, and removes the stale file no row points to. Late writes that
// keep coming stop it after a few attempts with conflict.archive_stale,
// the session closed and whole.
func TestArchiveSession_AStaleArchiveIsReadAgain(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	late := &lateCoord{CoordinationStore: e.coord, clock: e.clock, late: 1}
	u := e.archive
	u.Coord = late

	res, err := u.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Archived)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	var files []string
	for _, a := range arts {
		if a.Mime == domain.ArchiveMime {
			files = append(files, a.Ref)
		}
	}
	assert.Equal(t, []string{res.Archive.Ref}, files, "the stale file is gone; the row's stays")
	got, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	arc, err := e.archives.Read(ctx, got)
	require.NoError(t, err)
	var lateFact bool
	for _, en := range arc.Entries {
		lateFact = lateFact || en.Kind == domain.LedgerEventModuleFailed
	}
	assert.True(t, lateFact, "the newer archive holds the late fact")

	t2, _ := e.closedCare(t)
	late.late = 10
	_, err = u.Do(ctx, operatorOn(t, e.coord, t2.ID), t2.ID)
	assert.True(t, domain.HasCode(err, domain.CodeArchiveStale), "%v", err)
	still, err := e.coord.GetSession(ctx, t2.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, still.Status)
}

// A module's export failing stops the archive before anything is written;
// the call is retried whole.
func TestArchiveSession_AModuleExportFailingWritesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	e.life.exportErr = domain.Unavailable("memory: down", nil)
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Len(t, arts, 1, "no archive written")
	res, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Archived)
}

// ApplyRetention archives, through ArchiveSession, the sessions of an app
// whose settings archive closed sessions after a while, and purges,
// through PurgeSession, those archived longer than purge_after; an app
// with no retention keeps everything.
func TestApplyRetention_ArchivesThenPurges(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	old, _ := e.closedCare(t)
	e.clock.Advance(2 * time.Hour)
	recent, _ := e.closedCare(t)
	open := e.createCare(t, customer)
	retention := usecase.ApplyRetention{Catalog: e.cat, Coord: e.coord, Archive: e.archive, Purge: e.purge, Clock: e.clock}

	res, err := retention.Do(ctx)
	require.NoError(t, err)
	assert.Empty(t, res.Archived, "no retention set: everything is kept")
	assert.Empty(t, res.Purged)

	settings, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	settings.Retention = &domain.RetentionSettings{ArchiveAfter: domain.Retain(time.Hour), PurgeAfter: domain.Retain(24 * time.Hour)}
	_, err = e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)

	status := func(id string) domain.SessionStatus {
		t.Helper()
		s, err := e.coord.GetSession(ctx, id)
		if domain.HasCode(err, "not_found.session") {
			return "purged"
		}
		require.NoError(t, err)
		return s.Status
	}
	e.clock.Advance(30 * time.Minute) // old closed 2.5h ago, recent 30m ago
	res, err = retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Archived)
	assert.Equal(t, domain.SessionArchived, status(old.ID), "closed longer than an hour: archived")
	assert.Equal(t, domain.SessionClosed, status(recent.ID), "closed half an hour ago: kept")
	assert.Equal(t, domain.SessionRunning, status(open.Session.ID))

	e.clock.Advance(time.Hour)
	res, err = retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Archived)
	assert.Empty(t, res.Purged, "archived an hour ago, kept a day")
	assert.Equal(t, domain.SessionArchived, status(recent.ID))

	e.clock.Advance(23*time.Hour + 31*time.Minute) // old archived 24.5h ago, recent 23.5h ago
	res, err = retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Purged)
	assert.Equal(t, domain.SessionStatus("purged"), status(old.ID), "archived longer than a day: purged")
	assert.Equal(t, domain.SessionArchived, status(recent.ID))
	assert.Equal(t, domain.SessionRunning, status(open.Session.ID), "a running session is never touched")
	arts, err := e.blobs.List(ctx, old.ID)
	require.NoError(t, err)
	assert.Empty(t, arts, "the purge removed the home, archive file included")
}

// An archive whose key removal fails leaves the session closed, so the
// retention sweep (which lists closed sessions) archives it again and the
// keys go then: nothing fallible is left after the archive commits but the
// owed module calls, which the node's sweep makes (docs/2026-10-04-design-archive.md
// §3, "a failure at any point leaves something a second call finishes").
func TestArchiveSession_AKeyRemovalFailingLeavesItClosedForTheNextPass(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, roots := e.closedCare(t)
	e.ephemeral.FailNext("Del", nil)
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.Error(t, err, "the keys could not be removed")
	got, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, got.Status, "not archived: the next pass, which lists closed sessions, finishes it")

	res, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Archived)
	e.keysGone(t, s.ID, roots[0])
	files, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	n := 0
	for _, f := range files {
		if f.Mime == domain.ArchiveMime {
			n++
		}
	}
	assert.Equal(t, 1, n, "one archive file: the first attempt's, the same bytes, or none of it left")
}

// A purge removes the session's keys whatever its state: an archived
// session's are named by the actors its archive file holds (a key a late
// writer left behind the archive outlives it otherwise, the context cache
// for good: it has no TTL).
func TestPurgeSession_RemovesAnArchivedSessionsKeys(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.purge.Codec = archive.Codec{}
	s, roots := e.closedCare(t)
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	root := roots[0]
	require.NoError(t, e.ephemeral.Set(ctx, domain.ContextKey(s.ID, root), []byte(`{}`), 0, e.clock.Now()))
	require.NoError(t, e.ephemeral.HashSet(ctx, domain.KVKey(s.ID, root), "x", `1`, 0, e.clock.Now()))
	_, err = e.ephemeral.AppendStream(ctx, domain.OutboxStreamKey(s.ID, root), nil, map[string]string{"k": "v"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Positive(t, res.Keys)
	e.keysGone(t, s.ID, root)
}

// purgeBeforePut runs a purge of the session just before the archive's
// file is written: the purge lands between the archive's read and its Put.
type purgeBeforePut struct {
	*memory.ArtifactStore
	purge func()
}

func (p *purgeBeforePut) Put(ctx context.Context, sessionID, mime string, data []byte, by string, now time.Time) (domain.Artifact, error) {
	if p.purge != nil {
		purge := p.purge
		p.purge = nil
		purge()
	}
	return p.ArtifactStore.Put(ctx, sessionID, mime, data, by, now)
}

// A purge racing an archive (docs/2026-10-04-design-archive.md §3): the purge lands
// after the archive read the session and before it wrote the file, so the
// file re-creates the home the purge emptied, and the kernel's archive
// finds no session. The archive removes the file it wrote: nothing of the
// purged session is left in the blob store, whose home no later pass
// would list.
func TestArchiveSession_APurgeBetweenTheReadAndTheFileLeavesNoFile(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	blobs := &purgeBeforePut{ArtifactStore: e.blobs}
	u := e.archive
	u.Artifacts = blobs
	blobs.purge = func() {
		res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
		require.NoError(t, err)
		require.True(t, res.Purged)
	}

	_, err := u.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "the session was purged: %v", err)
	left, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, left, "the archive's file does not outlive the purged session")
}

// recordingEraser is a trace store's erase: each call's session and
// agents, whether the kernel still held the session then, and a failure
// for the next call.
type recordingEraser struct {
	coord    domain.Sessions
	calls    []string
	agents   [][]string
	rowsLeft []bool
	fail     error
}

func (r *recordingEraser) EraseSession(ctx context.Context, sessionID string, agentIDs []string) error {
	_, err := r.coord.GetSession(ctx, sessionID)
	r.calls, r.agents, r.rowsLeft = append(r.calls, sessionID), append(r.agents, agentIDs), append(r.rowsLeft, err == nil)
	if f := r.fail; f != nil {
		r.fail = nil
		return f
	}
	return nil
}

// A purge erases the session's spans and records from the node's trace
// store once the kernel's rows are gone, naming its agents.
func TestPurgeSession_ErasesTheSessionsTracesAfterItsRows(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	traces := &recordingEraser{coord: e.coord}
	e.purge.Traces = traces
	s, roots := e.closedCare(t)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.True(t, res.TracesErased)
	assert.Empty(t, res.TracesError)
	require.Equal(t, []string{s.ID}, traces.calls)
	assert.Equal(t, []bool{false}, traces.rowsLeft, "after the kernel's rows are gone")
	agents := append([]string(nil), traces.agents[0]...)
	sort.Strings(agents)
	assert.Equal(t, roots, agents, "the session's agents named")
}

// A trace store that fails the erase does not fail the purge: the answer
// says so, and a second purge, which finds no session, erases them.
func TestPurgeSession_ATraceEraseFailureIsReportedAndASecondPurgeFinishesIt(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	traces := &recordingEraser{coord: e.coord, fail: domain.Unavailable("the trace store is down", nil)}
	e.purge.Traces = traces
	s, _ := e.closedCare(t)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err, "the session is purged")
	assert.True(t, res.Purged)
	assert.False(t, res.TracesErased)
	assert.Contains(t, res.TracesError, "purge it again")

	res, err = e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.False(t, res.Purged)
	assert.True(t, res.TracesErased, "the second purge erases them")
	assert.Equal(t, []string{s.ID, s.ID}, traces.calls)
}

// A stored archive of another version than this node reads, read through
// either path (Archives.Read, the archive file of a prefix), is
// conflict.archive_outdated with the versions in its details and a reason
// that says to purge the session: never internal.
func TestAnArchiveOfAnotherVersionIsOutdatedNotInternal(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	closed, _ := e.closedCare(t)
	l, err := e.coord.LedgerSince(ctx, closed.ID, 0, 0)
	require.NoError(t, err)
	head := l[len(l)-1].Pos

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err = gz.Write([]byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":20,"head":` + fmt.Sprint(head) + `}}` + "\n"))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	art, err := e.blobs.Put(ctx, closed.ID, "application/gzip", buf.Bytes(), "node", e.clock.Now())
	require.NoError(t, err)
	require.NoError(t, e.coord.ArchiveSession(ctx, closed.ID, domain.SessionArchive{Ref: art.Ref, Size: int64(buf.Len()), Head: head, At: e.clock.Now()}))
	s, err := e.coord.GetSession(ctx, closed.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionArchived, s.Status)

	check := func(path string, err error) {
		t.Helper()
		require.Error(t, err, path)
		assert.True(t, domain.HasCode(err, domain.CodeArchiveOutdated), "%s: %v", path, err)
		assert.False(t, domain.HasCode(err, "internal"), "%s: %v", path, err)
		assert.False(t, domain.IsRetryable(err), path)
		de := domain.As(err)
		require.NotNil(t, de, path)
		assert.Contains(t, de.Reason, "is version 20")
		assert.Contains(t, de.Reason, fmt.Sprintf("reads version %d", archive.Version))
		assert.Contains(t, de.Reason, "purge the session")
		assert.Contains(t, de.Reason, closed.ID)
		byField := map[string]string{}
		for _, d := range de.Details {
			byField[d.Field] = d.Value
		}
		assert.Equal(t, map[string]string{"found": "20", "reads": fmt.Sprint(archive.Version)}, byField, path)
	}
	_, err = e.archives.Read(ctx, s)
	check("Archives.Read", err)
	_, _, err = usecase.ArchiveFile{Coord: e.coord, Artifacts: e.blobs, Codec: archive.Codec{}, Clock: e.clock}.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, head-1)
	check("ArchiveFile.Do with a head", err)
}

// outdatedArchive plants, for a closed session, an archived record whose
// stored file is version 20 of the format (written by an older Arbor): a
// header and one actor line per agent the kernel held, or the lines given.
func (e *endEnv) outdatedArchive(t *testing.T, s domain.Session, actorLines ...string) []string {
	t.Helper()
	ctx := context.Background()
	agents, err := e.coord.ListAgents(ctx, s.ID)
	require.NoError(t, err)
	l, err := e.coord.LedgerSince(ctx, s.ID, 0, 0)
	require.NoError(t, err)
	head := l[len(l)-1].Pos
	var ids []string
	text := `{"kind":"header","header":{"format":"arbor.session-archive","version":20,"head":` + fmt.Sprint(head) + `}}` + "\n"
	if len(actorLines) == 0 {
		for _, a := range agents {
			b, err := json.Marshal(a)
			require.NoError(t, err)
			ids = append(ids, a.ID)
			text += `{"kind":"actor","actor":` + string(b) + "}\n"
		}
	}
	for _, x := range actorLines {
		text += x + "\n"
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err = gz.Write([]byte(text))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	art, err := e.blobs.Put(ctx, s.ID, "application/gzip", buf.Bytes(), "node", e.clock.Now())
	require.NoError(t, err)
	require.NoError(t, e.coord.ArchiveSession(ctx, s.ID, domain.SessionArchive{Ref: art.Ref, Size: int64(buf.Len()), Head: head, At: e.clock.Now()}))
	sort.Strings(ids)
	return ids
}

// conflict.archive_outdated tells the operator to purge the session, so the
// purge works: the session goes, its blobs go, and the keys of every actor
// the stored file names go (read without decoding the file whole: an actor
// row has always carried its id), the traces told the same actors.
func TestPurgeSession_AnArchiveOfAnotherVersionIsPurged(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.purge.Codec = archive.Codec{}
	traces := &recordingEraser{coord: e.coord}
	e.purge.Traces = traces
	s, roots := e.closedCare(t)
	ids := e.outdatedArchive(t, s)
	require.NotEmpty(t, ids)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Empty(t, res.KeysError)
	assert.Equal(t, 1+4*len(ids), res.Keys, "the session's event stream and four keys per actor the file names")
	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, arts, "the blobs are removed")
	e.keysGone(t, s.ID, roots[0])
	require.Len(t, traces.agents, 1)
	got := append([]string(nil), traces.agents[0]...)
	sort.Strings(got)
	assert.Equal(t, ids, got, "the traces are told the file's actors")
	assert.Equal(t, []string{s.ID}, e.life.deleted)
}

// A stored file whose actor lines cannot be read at all (not JSON) still
// lets the purge go, since the operator was told to purge it, and says what
// was not removed and why: the per-actor keys, which expire with their TTL.
func TestPurgeSession_AnArchiveWhoseActorsCannotBeNamedIsPurgedAndSaysWhatRemains(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.purge.Codec = archive.Codec{}
	s, _ := e.closedCare(t)
	e.outdatedArchive(t, s, `{"kind":"actor","actor": nope`)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Equal(t, 1, res.Keys, "the session's event stream, the one key the session names itself")
	assert.Contains(t, res.KeysError, s.ID)
	assert.Contains(t, res.KeysError, "per-actor keys")
	assert.Contains(t, res.KeysError, "not removed")
	// the outbox and delta streams expire (Config.StreamTTL), but the
	// context cache and the scratch hash can be written with no expiry
	// (loop/history.go writeContextCache, script/vm.go scratch.set): they
	// are named, and said to stay until removed
	assert.Contains(t, res.KeysError, "context:")
	assert.Contains(t, res.KeysError, "kv:")
	assert.Contains(t, res.KeysError, "until removed")
	assert.NotContains(t, res.KeysError, "expire with their TTL")
	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	arts, err := e.blobs.List(ctx, s.ID)
	require.NoError(t, err)
	assert.Empty(t, arts)
}

// keysStay asserts the purge went through and said which keys stay, with
// why in the text and the same words about expiry as every KeysError.
func keysStay(t *testing.T, res usecase.PurgeSessionResult, sessionID, why string) {
	t.Helper()
	assert.True(t, res.Purged)
	assert.Contains(t, res.KeysError, sessionID)
	assert.Contains(t, res.KeysError, "per-actor keys are not removed")
	assert.Contains(t, res.KeysError, why)
	assert.Contains(t, res.KeysError, "context:")
	assert.Contains(t, res.KeysError, "kv:")
	assert.Contains(t, res.KeysError, "until removed")
}

// An archived session whose archive file is gone (not_found) is purged, and
// the answer says its actors cannot be named, so their per-actor keys stay:
// never silently.
func TestPurgeSession_AnArchiveFileThatIsGoneIsPurgedAndSaysWhatRemains(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	e.purge.Codec = archive.Codec{}
	s, _ := e.closedCare(t)
	l, err := e.coord.LedgerSince(ctx, s.ID, 0, 0)
	require.NoError(t, err)
	head := l[len(l)-1].Pos
	require.NoError(t, e.coord.ArchiveSession(ctx, s.ID, domain.SessionArchive{Ref: "no-such-blob", Size: 1, Head: head, At: e.clock.Now()}))

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	keysStay(t, res, s.ID, "the archive file is gone")
	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

// A node that reads no archives (no codec) purges an archived session that
// has an archive record, and says its actors' per-actor keys stay.
func TestPurgeSession_ANodeThatReadsNoArchivesPurgesAndSaysWhatRemains(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	e.purge.Codec = nil

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	keysStay(t, res, s.ID, "this node reads no archives")
	_, err = e.coord.GetSession(ctx, s.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

// purgingLifecycle is a lifecycle that answers what each module said to the
// purge-only call (usecase.SessionPurging), as the node's does.
type purgingLifecycle struct {
	toldLifecycle
	out []domain.ModuleOutcome
}

func (l *purgingLifecycle) Purged(ctx context.Context, s domain.Session) []domain.ModuleOutcome {
	l.toldLifecycle.Deleted(ctx, s)
	return l.out
}

func TestPurgeSession_NamesEachModulesOutcome(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	life := &purgingLifecycle{out: []domain.ModuleOutcome{{Module: "grades", OK: true}, {Module: "notes", Error: "down"}}}
	e.purge.Lifecycle = life
	s, _ := e.closedCare(t)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Equal(t, life.out, res.Modules)
	assert.Equal(t, []string{s.ID}, life.deleted, "the purging lifecycle is told once, in place of Deleted")
}

// A lifecycle that cannot say what the modules answered the purge-only call
// is reported as a failure of that call (owed, not confirmed), never as
// nothing.
func TestPurgeSession_ALifecycleThatCannotSayIsNotConfirmed(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	life := &toldLifecycle{}
	e.purge.Lifecycle = life
	s, _ := e.closedCare(t)

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	require.Len(t, res.Modules, 1)
	assert.False(t, res.Modules[0].OK)
	assert.Contains(t, res.Modules[0].Error, "owed, not confirmed")
	assert.Equal(t, []string{s.ID}, life.deleted, "and Deleted was made")
}

// A purge's answer names the actors whose per-actor keys it removed, so a
// residue check can look for them (docs/2026-12-16-design-consistency-checker.md,
// ruling a); a purge of a session already gone names none.
func TestPurgeSession_NamesTheActorsWhoseKeysItRemoved(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	agents, err := e.coord.ListAgents(ctx, s.ID)
	require.NoError(t, err)
	var want []string
	for _, a := range agents {
		want = append(want, a.ID)
	}

	res, err := e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, want, res.Actors)
	assert.Equal(t, 1+4*len(want), res.Keys)

	res, err = e.purge.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	assert.Empty(t, res.Actors)
}
