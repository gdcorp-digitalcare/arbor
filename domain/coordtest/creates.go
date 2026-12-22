package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a session's create, fork and import refuse and keep, which the
// mutation triage of store/memory/coordination.go (2026-11-15,
// docs/2026-11-15-report-mutation-triage-kernel-c.md) found no case
// asserting: an id that is taken, a binding no actor can be the source of,
// the link a create never writes, the order in which a fork or an import
// refuses, and who an open actor of a copy is woken for.
var createScenarios = map[string]func(*testing.T, SessionsStore){
	"CreateRefusesATakenSessionOrActorID":                 testCreateRefusesATakenSessionOrActorID,
	"CreateWritesNoSuccessorLink":                         testCreateWritesNoSuccessorLink,
	"CreateRefusesAForestSourceNoActorHolds":              testCreateRefusesAForestSourceNoActorHolds,
	"ForkAndImportRefuseWhatIsInvalidBeforeLookup":        testForkAndImportRefuseWhatIsInvalidBeforeLookup,
	"ForkRefusesAnIDPlacedApartFromItsOrigin":             testForkRefusesAnIDPlacedApartFromItsOrigin,
	"ForkAndImportRefuseATakenBindingID":                  testForkAndImportRefuseATakenBindingID,
	"ForkAndImportWakeTheirOpenActors":                    testForkAndImportWakeTheirOpenActors,
	"ForkAndImportMoveTheLedgerOn":                        testForkAndImportMoveTheLedgerOn,
	"SetCapsRefusesAnActorOfAnotherSession":               testSetCapsRefusesAnActorOfAnotherSession,
	"SessionsWithoutRootsCloseAtOnce":                     testSessionsWithoutRootsCloseAtOnce,
	"ABindingIDTakenOrRepeatedIsRefusedWhereverItComesIn": testABindingIDTakenOrRepeatedIsRefusedWhereverItComesIn,
	"TheReasonASessionEndedIsTheEntryRootsFirstTerminate": testTheReasonASessionEndedIsTheEntryRootsFirstTerminate,
}

func createBare(s domain.Sessions, f forest) error {
	return s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil)
}

// testCreateRefusesATakenSessionOrActorID: a session id that is taken, or an
// actor id any session holds (in whichever place of the roots), is
// conflict.duplicate, and nothing of the refused create stands.
func testCreateRefusesATakenSessionOrActorID(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))

	// the session's id again, with roots of its own
	g := newForest(f.session.ID)
	err := createBare(s, g)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "a taken session id: %v", err)
	_, err = s.GetAgent(ctx, g.one.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "the refused create wrote no root: %v", err)
	agents, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "the session that holds the id is as it was")

	// an actor id another session holds, first and second of the roots
	for name, take := range map[string]func(*forest){
		"first":  func(h *forest) { h.one.ID = f.one.ID },
		"second": func(h *forest) { h.two.ID = f.two.ID },
	} {
		h := newForest(id("ses"))
		take(&h)
		err := createBare(s, h)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "a taken actor id (%s root): %v", name, err)
		_, err = s.GetSession(ctx, h.session.ID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "no session of the refused create (%s): %v", name, err)
	}
	got, err := s.GetAgent(ctx, f.two.ID)
	require.NoError(t, err)
	assert.Equal(t, f.session.ID, got.SessionID, "the taker did not move the actor")
}

// testCreateWritesNoSuccessorLink: a session's Successor is written only by
// the create of its successor; a create that carries one stores none.
func testCreateWritesNoSuccessorLink(t *testing.T, s SessionsStore) {
	f := newForest(id("ses"))
	f.session.Successor = id("elsewhere")
	require.NoError(t, createBare(s, f))
	assert.Empty(t, sessionRow(t, s, f.session.ID).Successor)
	found, err := s.FindSessions(context.Background(), domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Empty(t, found[0].Successor)
}

// testCreateRefusesAForestSourceNoActorHolds: a forest binding names the
// root whose tree it leaves out, and that root is checked as an actor's
// source is.
func testCreateRefusesAForestSourceNoActorHolds(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	b := domain.Binding{ID: id("bind"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: id("ghost")},
		Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	err := s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b})
	assert.True(t, domain.HasCode(err, "not_found.agent"), "a forest binding leaving out an actor nobody holds: %v", err)
	_, err = s.GetSession(ctx, f.session.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)

	b.Source.Actor = f.one.ID
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
}

// testForkAndImportRefuseWhatIsInvalidBeforeLookup: a command that is wrong
// in itself is req.invalid whatever else is wrong with what it names (an
// origin that is not there, a new id that is taken).
func testForkAndImportRefuseWhatIsInvalidBeforeLookup(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	ghost := beside(f.session.ID, "no-such-origin")
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: ghost, At: 5, NewID: beside(ghost, id("fork")), By: ""}, T0())
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "a fork naming no subject, of an origin that is not there: %v", err)

	cmd := importCmd(archiveFrom(t, s, f.session.ID))
	cmd.NewID = f.session.ID // taken
	cmd.AgentIDs = map[string]string{}
	for _, a := range cmd.Archive.Actors {
		cmd.AgentIDs[a.ID] = beside(cmd.NewID, rawID("iag"))
	}
	cmd.BindingIDs = map[string]string{}
	for _, b := range cmd.Archive.Bindings {
		cmd.BindingIDs[b.ID] = beside(cmd.NewID, rawID("ibind"))
	}
	cmd.By = ""
	_, err = s.ImportSession(ctx, cmd, T0())
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "an import naming no subject, onto an id that is taken: %v", err)
	cmd.By = "op-1"
	_, err = s.ImportSession(ctx, cmd, T0())
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "and with its subject named, the taken id: %v", err)
}

// testForkRefusesAnIDPlacedApartFromItsOrigin: a fork is one transaction
// beside its origin's rows (domain.PlacedWith), so a new id with another
// placement is refused, and nothing is written.
func testForkRefusesAnIDPlacedApartFromItsOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	at := lastPos(t, s, f.session.ID)
	apart := sid("elsewhere", id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: f.session.ID, At: at, NewID: apart,
		AgentIDs: map[string]string{f.one.ID: beside(apart, rawID("f1")), f.two.ID: beside(apart, rawID("f2"))}, By: "op-1"}, T0().Add(time.Hour))
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "a fork placed apart: %v", err)
	_, err = s.GetSession(ctx, apart)
	assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)
}

// testForkAndImportRefuseATakenBindingID: a binding id a copy would take
// from another session's binding is conflict.duplicate, and nothing of the
// copy stands.
func testForkAndImportRefuseATakenBindingID(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	bind := func(f forest, bid string) domain.Binding {
		return domain.Binding{ID: bid, Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
			Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	}
	f := newForest(id("ses"))
	origin := bind(f, id("bind"))
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{origin}))

	other := newForest(id("ses"))
	takenForFork := beside(f.session.ID, rawID("taken"))
	takenForImport := sid("imported", rawID("taken"))
	require.NoError(t, s.CreateSession(ctx, other.session, []domain.Agent{other.one, other.two}, []domain.Message{boot(other, other.one), boot(other, other.two)}, []domain.Binding{bind(other, takenForFork)}))
	elsewhere := inApp(newForest(id("ses")), "imported")
	require.NoError(t, s.CreateSession(ctx, elsewhere.session, []domain.Agent{elsewhere.one, elsewhere.two}, []domain.Message{boot(elsewhere, elsewhere.one), boot(elsewhere, elsewhere.two)}, []domain.Binding{bind(elsewhere, takenForImport)}))

	at := lastPos(t, s, f.session.ID)
	forkID := beside(f.session.ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: f.session.ID, At: at, NewID: forkID,
		AgentIDs:   map[string]string{f.one.ID: beside(forkID, rawID("f1")), f.two.ID: beside(forkID, rawID("f2"))},
		BindingIDs: map[string]string{origin.ID: takenForFork}, By: "op-1"}, T0().Add(time.Hour))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "a fork onto a taken binding id: %v", err)
	_, err = s.GetSession(ctx, forkID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "no fork: %v", err)

	cmd := importCmd(archiveFrom(t, s, f.session.ID))
	cmd.BindingIDs = map[string]string{origin.ID: takenForImport}
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "an import onto a taken binding id: %v", err)
	_, err = s.GetSession(ctx, cmd.NewID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "no import: %v", err)
}

// testForkAndImportWakeTheirOpenActors: the actors of a copy that are not
// closed are woken, each once; a closed one is not.
func testForkAndImportWakeTheirOpenActors(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	_, err := s.KillSubtree(ctx, f.two.ID, T0())
	require.NoError(t, err)
	work := watchWork(t, s)

	at := lastPos(t, s, f.session.ID)
	forkID := beside(f.session.ID, id("fork"))
	fa, fb := beside(forkID, rawID("f1")), beside(forkID, rawID("f2"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f.session.ID, At: at, NewID: forkID,
		AgentIDs: map[string]string{f.one.ID: fa, f.two.ID: fb}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	got := awaitWork(t, work, fa)
	assert.False(t, agentIDs(got)[fb], "a closed actor is not woken")

	imp := importCmd(archiveFrom(t, s, f.session.ID))
	_, err = s.ImportSession(ctx, imp, T0().Add(2*time.Hour))
	require.NoError(t, err)
	awaitWork(t, work, imp.AgentIDs[one.ID])
}

// testForkAndImportMoveTheLedgerOn: what is written after a copy takes
// positions after the copy's own, in the copy and in the origin, each row
// with a position of its own.
func testForkAndImportMoveTheLedgerOn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	at := lastPos(t, s, f.session.ID)

	forkID := beside(f.session.ID, id("fork"))
	fa, fb := beside(forkID, rawID("f1")), beside(forkID, rawID("f2"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: f.session.ID, At: at, NewID: forkID,
		AgentIDs: map[string]string{f.one.ID: fa, f.two.ID: fb}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	imp := importCmd(archiveFrom(t, s, f.session.ID))
	imported, err := s.ImportSession(ctx, imp, T0().Add(2*time.Hour))
	require.NoError(t, err)

	for _, c := range []struct {
		name, session, agent string
	}{{"fork", forkID, fa}, {"import", imported.ID, imp.AgentIDs[one.ID]}, {"origin", f.session.ID, one.ID}} {
		before := lastPos(t, s, c.session)
		_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: c.session, ToAgent: c.agent, Kind: domain.KindUserMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
		require.NoError(t, err, c.name)
		rows, err := s.LedgerSince(ctx, c.session, 0, 0)
		require.NoError(t, err, c.name)
		seen := map[int64]bool{}
		for _, r := range rows {
			assert.False(t, seen[r.Pos], "%s: position %d is held by two rows", c.name, r.Pos)
			seen[r.Pos] = true
		}
		assert.Greater(t, rows[len(rows)-1].Pos, before, "%s: the row written after the copy is at a position of its own", c.name)
	}
}

// testSetCapsRefusesAnActorOfAnotherSession: an actor's caps are set through
// its own session, and an id of another session's actor is no actor of it.
func testSetCapsRefusesAnActorOfAnotherSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	g := createForest(t, s, id("ses"))
	cap := domain.Cap{Counter: domain.CounterSteps, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 50, Action: domain.CapStop}}}
	err := s.SetCaps(ctx, g.session.ID, f.one.ID, []domain.Cap{cap})
	assert.True(t, domain.HasCode(err, "not_found.agent"), "an actor of another session: %v", err)
	assert.Empty(t, agentRow(t, s, f.one.ID).Caps, "its caps are untouched")
	err = s.SetCaps(ctx, g.session.ID, beside(g.session.ID, "no-such-actor"), []domain.Cap{cap})
	assert.True(t, domain.HasCode(err, "not_found.agent"), "an actor nobody holds: %v", err)
	require.NoError(t, s.SetCaps(ctx, f.session.ID, f.one.ID, []domain.Cap{cap}))
	assert.Len(t, agentRow(t, s, f.one.ID).Caps, 1)
}

// testSessionsWithoutRootsCloseAtOnce: a session that holds no actor ends the
// moment it is terminated, and no actor of it outcomes nothing; a root
// instance cannot open in it afterwards.
func testSessionsWithoutRootsCloseAtOnce(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.EntryAgent = ""
	f.session.Grants = nil
	require.NoError(t, s.CreateSession(ctx, f.session, nil, nil, nil))
	n, err := s.TerminateSession(ctx, f.session.ID, T0())
	require.NoError(t, err)
	assert.Zero(t, n, "no actor to close")
	got := sessionRow(t, s, f.session.ID)
	assert.Equal(t, domain.SessionClosed, got.Status, "nothing is left to end: it closes in the terminate")
	assert.Nil(t, got.Outcome, "no actor's outcome to keep")

	a := domain.Agent{ID: id("late"), SessionID: f.session.ID, DefinitionURN: "care:assist:1", Name: "assist[k]", InstanceKey: "k",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	_, created, err := s.EnsureRootInstance(ctx, domain.RootInstance{Agent: a, Definition: "assist",
		Boot: domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: a.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}}, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "no instance opens in a closed session: %v", err)
	assert.False(t, created)
	_, err = s.GetAgent(ctx, a.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "no row: %v", err)
}
