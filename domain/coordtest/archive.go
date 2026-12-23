package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Archiving a closed session (docs/2026-10-04-design-archive.md §3, §4):
// ArchiveSession removes every row the session owns but its own, checking
// the ledger head its archive was read at, and marks the row archived;
// every write that names the archived session is refused; a purge
// (DeleteSession) removes the row.

var archiveScenarios = map[string]func(*testing.T, SessionsStore){
	"ArchiveSession":              testArchiveSession,
	"ArchiveSessionRefusals":      testArchiveSessionRefusals,
	"ArchivedSessionTakesNoWrite": testArchivedTakesNoWrite,
	"ASessionReadIsItsOwn":        testASessionReadIsItsOwn,
}

// testASessionReadIsItsOwn: what a read of a session hands back is the
// reader's: a write to the record's pointed-to data (the archive's outcome,
// its artifacts and successor) changes no stored row (731d: memory's
// cloneSession copied the record, not what it points to).
func testASessionReadIsItsOwn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	richSession(t, s, s1ID, "ashfall")
	at := T0().Add(time.Hour)
	closeSession(t, s, s1ID, at)
	rec := archiveOf(t, s, s1ID, "art_own", at.Add(time.Minute))
	rec.Outcome.Artifacts = []string{"a1"}
	rec.Outcome.Successor = &domain.SuccessorSpec{Params: raw(`{"k":1}`), Labels: map[string]string{"l": "v"}}
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec))

	// the caller's own record is not the stored one either
	rec.Outcome.Summary = "changed after"
	rec.Outcome.Artifacts[0] = "changed"

	got, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.NotNil(t, got.Archive)
	require.NotNil(t, got.Archive.Outcome)
	assert.Equal(t, "renewed", got.Archive.Outcome.Summary)
	assert.Equal(t, []string{"a1"}, got.Archive.Outcome.Artifacts)
	got.Archive.Outcome.Summary = "scribbled"
	got.Archive.Outcome.Artifacts[0] = "scribbled"
	got.Archive.Outcome.Successor.Labels["l"] = "scribbled"
	got.Archive.Outcome.Successor.Params[0] = 'X'
	got.Archive.Ref = "scribbled"

	again, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.NotNil(t, again.Archive)
	assert.Equal(t, "art_own", again.Archive.Ref)
	assert.Equal(t, "renewed", again.Archive.Outcome.Summary, "a reader's write to the archive's outcome changes no row")
	assert.Equal(t, []string{"a1"}, again.Archive.Outcome.Artifacts)
	assert.Equal(t, map[string]string{"l": "v"}, again.Archive.Outcome.Successor.Labels)
	assert.JSONEq(t, `{"k":1}`, string(again.Archive.Outcome.Successor.Params))
}

// archiveOf is an archive record for session s read at its head now.
func archiveOf(t *testing.T, s SessionsStore, sessionID, ref string, at time.Time) domain.SessionArchive {
	t.Helper()
	snap, err := domain.SessionSnapshotOf(context.Background(), s, domain.SnapshotQuery{SessionIDs: []string{sessionID}})
	require.NoError(t, err)
	require.NotZero(t, snap.Head)
	return domain.SessionArchive{Ref: ref, Size: 123, Head: snap.Head, At: at,
		Outcome: &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: "resolved", Summary: "renewed"}}
}

// An archived session keeps its row (status archived, its archive record
// with the outcome it ended with, its labels and participants) and nothing else: every read answers as for
// a session with no rows; another session is exactly as it was; a listing
// shows it only when it asks for archived ones; archiving it again with the
// same archive is a no-op, with another refused.
func testArchiveSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, agents := richSession(t, s, s1ID, "ashfall")
	richSession(t, s, s2ID, "ashfall")
	at := T0().Add(time.Hour)
	closeSession(t, s, s1ID, at)
	other := sessionViewOf(t, s, s2ID)
	before, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)

	rec := archiveOf(t, s, s1ID, "art_one", at.Add(time.Minute))
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec))

	got, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	require.NotNil(t, got.Archive)
	assert.Equal(t, rec, *got.Archive)
	got.Status, got.Archive = before.Status, nil
	assert.Equal(t, before, got, "the row is as it was, its status and archive record aside")

	reads := readsOf(t, s, s1ID, agents)
	for name, o := range reads {
		switch name {
		case "GetSession":
			assert.Equal(t, outcome{}, o)
		default:
			if o.Code != "" {
				assert.True(t, domain.HasCode(domain.New(o.Code, ""), "not_found.agent"), "%s: %s", name, o.Code)
			}
			assert.Zero(t, o.Rows, "%s reads no row of an archived session", name)
		}
	}
	snap, err := domain.SessionSnapshotOf(ctx, s, everything(s1ID))
	require.NoError(t, err)
	assert.Empty(t, snap.Agents)
	assert.Empty(t, snap.Entries)
	assert.Zero(t, snap.Head, "no row left to hold a position")
	assert.Equal(t, other, sessionViewOf(t, s, s2ID), "another session is untouched")

	ids := func(f domain.SessionFilter) []string {
		t.Helper()
		ss, err := s.FindSessions(ctx, f)
		require.NoError(t, err)
		return sessionIDs(ss)
	}
	assert.Equal(t, []string{s2ID}, ids(domain.SessionFilter{App: "care"}), "a listing leaves archived sessions out")
	assert.Equal(t, []string{s1ID}, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived}), "unless it asks for them")
	assert.Equal(t, []string{s1ID}, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived, Labels: f.session.Labels, Partition: "ashfall"}), "its labels and partition still filter")
	assert.Empty(t, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived, ArchivedBefore: rec.At}))
	assert.Equal(t, []string{s1ID}, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived, ArchivedBefore: rec.At.Add(time.Second)}))
	assert.Empty(t, ids(domain.SessionFilter{App: "care", ArchivedBefore: rec.At.Add(time.Second)}), "ArchivedBefore matches only archived sessions")

	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec), "archiving again with the same archive is a no-op")
	err = s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art_two", Head: rec.Head, At: rec.At})
	assert.True(t, domain.HasCode(err, domain.CodeSessionArchived), "%v", err)
	again, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, rec, *again.Archive)

	// a purge removes the row
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.True(t, deleted)
	_, err = s.GetSession(ctx, s1ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	assert.Empty(t, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived}))
}

// A session that is not closed is refused (conflict.session_open); one
// whose head moved since its archive was read is refused
// (conflict.archive_stale) and keeps every row; no such session is
// not_found; a done context is unavailable. Each refusal changes nothing.
func testArchiveSessionRefusals(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	richSession(t, s, s1ID, "")
	rec := archiveOf(t, s, s1ID, "art_x", T0().Add(time.Hour))
	err := s.ArchiveSession(ctx, s1ID, rec)
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "a running session: %v", err)
	_, err = s.TerminateSession(ctx, s1ID, T0().Add(time.Hour))
	require.NoError(t, err)
	err = s.ArchiveSession(ctx, s1ID, archiveOf(t, s, s1ID, "art_x", T0().Add(time.Hour)))
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "a closing session: %v", err)

	closeSession(t, s, s1ID, T0().Add(time.Hour))
	rec = archiveOf(t, s, s1ID, "art_x", T0().Add(2*time.Hour))
	// a late fact (a module's failed lifecycle call) moves the head after the read
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{Kind: domain.LedgerEventModuleFailed, Payload: raw(`{"module":"m","call":"session_closed","error":"late"}`)}}, T0().Add(2*time.Hour)))
	view := sessionViewOf(t, s, s1ID)
	err = s.ArchiveSession(ctx, s1ID, rec)
	assert.True(t, domain.HasCode(err, domain.CodeArchiveStale), "%v", err)
	assert.Equal(t, view, sessionViewOf(t, s, s1ID), "a stale archive changes nothing")
	err = s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art_x", Head: rec.Head + 1000, At: rec.At})
	assert.True(t, domain.HasCode(err, domain.CodeArchiveStale), "a head past the session's: %v", err)

	dead, cancel := context.WithCancel(ctx)
	cancel()
	fresh := archiveOf(t, s, s1ID, "art_x", T0().Add(2*time.Hour))
	err = s.ArchiveSession(dead, s1ID, fresh)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.Equal(t, view, sessionViewOf(t, s, s1ID))

	err = s.ArchiveSession(ctx, "nope", fresh)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	require.NoError(t, s.ArchiveSession(ctx, s1ID, fresh), "read again at the new head, it archives")
}

// Every write that names an archived session is refused with
// conflict.session_archived and changes nothing: a post to one of its
// former actors, a participant joining, leaving or identified, a fact,
// caps, a terminate, an instance, a fork of it.
func testArchivedTakesNoWrite(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, _ := richSession(t, s, s1ID, "")
	at := T0().Add(time.Hour)
	closeSession(t, s, s1ID, at)
	require.NoError(t, s.ArchiveSession(ctx, s1ID, archiveOf(t, s, s1ID, "art_x", at)))
	row, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	pid := row.Participants[0].ID

	archived := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeSessionArchived), "%s: %v", what, err)
	}
	_, _, err = s.InsertMessage(ctx, userMsg(f, f.one, "anyone there?", at), at)
	archived("a post", err)
	_, err = s.AdvanceClock(ctx, s1ID, time.Hour, at)
	archived("a clock advanced", err)
	_, err = s.JoinParticipant(ctx, s1ID, staff("late", at), 0)
	archived("a join", err)
	_, err = s.LeaveParticipant(ctx, s1ID, pid, at)
	archived("a leave", err)
	_, err = s.IdentifyParticipant(ctx, s1ID, pid, "someone", domain.AudienceCustomer, nil, at)
	archived("an identify", err)
	archived("a fact", s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{Kind: "x.fact", Payload: raw(`{}`)}}, at))
	archived("caps", s.SetCaps(ctx, s1ID, "", nil))
	_, err = s.TerminateSession(ctx, s1ID, at)
	archived("a terminate", err)
	inst := domain.Agent{ID: id("inst"), SessionID: s1ID, DefinitionURN: "care:one:1", InstanceKey: "k", Name: domain.InstanceName("one", "k"),
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	_, _, err = s.EnsureRootInstance(ctx, domain.RootInstance{Agent: inst, Definition: "one",
		Boot: domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: inst.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}}, at)
	archived("an instance", err)
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: 1, NewID: f1ID, By: "u", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}, at)
	archived("a fork", err)

	after, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, row, after, "nothing changed")
	_, err = s.GetSession(ctx, f1ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "no fork was made: %v", err)
}
