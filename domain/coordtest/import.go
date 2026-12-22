package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Importing a session from its archive (model.md §2.13 "Import";
// Sessions.ImportSession): the inverse of archive. The archive's rows up to
// its head become a new session with fresh ids, as a fork at the head
// would copy them, with no origin on the store.

var importScenarios = map[string]func(*testing.T, SessionsStore){
	"ImportRoundTrip":                              testImportRoundTrip,
	"ImportAPrefix":                                testImportAPrefix,
	"ImportTwiceIsTwoSessions":                     testImportTwiceIsTwoSessions,
	"ImportRefusals":                               testImportRefusals,
	"ImportDerivesTheIndex":                        testImportDerivesTheIndex,
	"ImportAddsCaps":                               testImportAddsCaps,
	"ImportHasNoPartitionNorParticipants":          testImportHasNoPartitionNorParticipants,
	"ImportKindIsTheCommands":                      testImportKindIsTheCommands,
	"ImportRekeysTheOwedChildrenOfTheActivityNote": testImportRekeysTheOwedChildrenOfTheActivityNote,
	"ImportRekeysAHeldCallWhoseIdNamesItsActor":    testImportRekeysAHeldCallWhoseIdNamesItsActor,
}

// archiveFrom is session sessionID as its archive holds it, read at its
// head: what the archive use case writes (the row, the actors, the
// bindings, the ledger, the exchange with the outside, each actor's own
// ledger).
func archiveFrom(t *testing.T, s SessionsStore, sessionID string) domain.Archive {
	t.Helper()
	ctx := context.Background()
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	a := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := s.ActorLedger(ctx, sessionID, ag.ID, 0, 0, false)
		require.NoError(t, err)
		a.Index = append(a.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	return a
}

// importCmd is an import of a with fresh ids for every actor and binding.
func importCmd(a domain.Archive) domain.ImportCmd {
	cmd := domain.ImportCmd{Archive: a, NewID: sid("imported", id("imp")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, ag := range a.Actors {
		cmd.AgentIDs[ag.ID] = beside(cmd.NewID, rawID("iag"))
	}
	for _, b := range a.Bindings {
		cmd.BindingIDs[b.ID] = beside(cmd.NewID, rawID("ibind"))
	}
	return cmd
}

// checkImportCopy: the imported session's ledger is the imported event,
// then the archive's rows up to its head, row for row modulo ids and
// positions, with their flags; each actor's own ledger is its archived
// actor's, entry for entry; each actor is closed exactly when its archived
// one had closed by the head; the session is born closed exactly when
// every actor is, and it has no origin.
func checkImportCopy(t *testing.T, s SessionsStore, cmd domain.ImportCmd, origin domain.Archive) {
	t.Helper()
	checkCounterIsSteps(t, s, cmd.NewID)
	ctx := context.Background()
	head := cmd.Archive.Head
	il, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var want []domain.LedgerEntry
	for _, e := range origin.Entries {
		if e.Pos <= head {
			want = append(want, e)
		}
	}
	require.Len(t, il, len(want)+1, "the imported event, then every row up to the head")
	assert.Equal(t, domain.EntryEvent, il[0].Entry)
	assert.Equal(t, domain.LedgerEventImported, il[0].Kind)
	assert.JSONEq(t, `{"digest":"`+origin.Session.Build+`","head":`+itoa(head)+`}`, string(il[0].Payload))
	consumed := map[int64]bool{}
	for _, e := range want {
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
	}
	for i, oe := range want {
		ie := il[i+1]
		wantShape, gotShape := shapeOf(t, oe, cmd.AgentIDs), shapeOf(t, ie, nil)
		if oe.Entry == "message" && !consumed[oe.Seq] {
			wantShape.Epoch, gotShape.Epoch = 0, 0
		}
		assert.Equal(t, wantShape, gotShape, "row %d (%s %s)", oe.Pos, oe.Entry, oe.Kind)
		assert.Zero(t, ie.OriginPos, "row %d: an import claims no origin position", oe.Pos)
		assert.Greater(t, ie.Pos, il[i].Pos, "positions allocated in order")
		if oe.Pos < head {
			assert.Equal(t, oe.ForkPoint, ie.ForkPoint, "row %d keeps its flag", oe.Pos)
		}
	}
	assert.True(t, il[len(il)-1].ForkPoint, "the import's own write ends at its last row")

	ses, err := s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Nil(t, ses.ForkedFrom, "an import has no origin on this store")
	assert.Equal(t, cmd.Kind.OrLive(), ses.Kind)
	assert.Equal(t, origin.Session.Build, ses.Build, "it runs the archived pin")
	assert.Equal(t, cmd.Archive.Session.App, ses.App)
	assert.Empty(t, ses.Partition, "the archive's partition is its node's")
	var spent int64
	for _, e := range want {
		if e.Step != nil {
			spent += e.Step.Meter.Get(domain.CounterCostMicros)
		}
	}
	assert.Equal(t, spent, ses.Meter.Get(domain.CounterCostMicros), "the meter carries the history it carries")

	agents, err := s.ListAgents(ctx, cmd.NewID)
	require.NoError(t, err)
	byOld := map[string]domain.Agent{}
	for _, a := range origin.Actors {
		byOld[a.ID] = a
	}
	ownOf := map[string][]domain.ActorIndexRow{}
	for _, r := range origin.Index {
		if r.Pos <= head {
			ownOf[r.AgentID] = append(ownOf[r.AgentID], r)
		}
	}
	allClosed := len(agents) > 0
	for _, a := range agents {
		var o domain.Agent
		for old, n := range cmd.AgentIDs {
			if n == a.ID {
				o = byOld[old]
			}
		}
		require.NotEmpty(t, o.ID, "%s imports an archived actor", a.ID)
		assert.Equal(t, cmd.NewID, a.SessionID)
		assert.Equal(t, o.DefinitionURN, a.DefinitionURN)
		assert.Equal(t, normJSON(t, domain.RekeyJSON(o.State, cmd.AgentIDs)), normJSON(t, a.State), "%s: state re-keyed", a.ID)
		closed := o.ClosedPos > 0 && o.ClosedPos <= head
		assert.Equal(t, closed, a.Status == domain.AgentClosed, "%s (archived %s closed at %d) is %s", a.ID, o.ID, o.ClosedPos, a.Status)
		allClosed = allClosed && closed
		own, err := s.ActorLedger(ctx, cmd.NewID, a.ID, 0, 0, false)
		require.NoError(t, err)
		assert.Equal(t, int64(len(own)), a.LedgerHead, "%s: its head counts its own rows", a.ID)
		require.Len(t, own, len(ownOf[o.ID]), "%s: its own ledger is its archived actor's", a.ID)
		for i, r := range own {
			assert.Equal(t, int64(i+1), r.Index)
			assert.Equal(t, ownOf[o.ID][i].Entry, r.Entry, "%s: entry %d", a.ID, i+1)
			assert.Equal(t, ownOf[o.ID][i].Step, r.Step, "%s: entry %d", a.ID, i+1)
		}
	}
	assert.Equal(t, allClosed, ses.Status == domain.SessionClosed, "born closed exactly when every actor is")
}

// A closed session archived away imports back from its archive: the
// session, its ledger, actors, own ledgers, bindings and meter as the
// archive holds them, modulo ids; the import owes each module the app uses
// its session_imported with that module's export, then its close's; the
// imported session forks like any other.
func testImportRoundTrip(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	arc := archiveFrom(t, s, s1ID)
	require.NoError(t, s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art", Size: 1, Head: arc.Head, At: T0().Add(2 * time.Hour)}))

	cmd := importCmd(arc)
	cmd.Params = raw(`{"uses":{"memory":{}},"import":{"digest":"d1","head":` + itoa(arc.Head) + `}}`)
	cmd.Archive.Modules = []domain.ModuleExport{{Module: "memory", Data: raw(`{"notes": [ {"key":"k"} ]}`)}}
	cmd.Kind = domain.SessionReplay
	cmd.Labels = map[string]string{"case": "c1"}
	at := T0().Add(3 * time.Hour)
	ses, err := s.ImportSession(ctx, cmd, at)
	require.NoError(t, err)
	checkCounterIsSteps(t, s, cmd.NewID)
	assert.Equal(t, cmd.NewID, ses.ID)
	assert.Equal(t, domain.SessionClosed, ses.Status, "every archived actor had closed")
	assert.Equal(t, domain.SessionReplay, ses.Kind)
	assert.Equal(t, at, ses.CreatedAt.UTC())
	assert.Equal(t, map[string]string{"correlation_id": "abc", "case": "c1"}, ses.Labels, "the import's labels over the archive's")
	require.NotEmpty(t, ses.Grants)
	assert.Equal(t, domain.Principal{Kind: domain.PrincipalSubject, Value: "op-1"}, ses.Grants[0].Principal, "the importing subject replaces the creator")
	assert.JSONEq(t, string(cmd.Params), string(ses.Params))
	checkImportCopy(t, s, cmd, arc)

	binds, err := s.ListBindings(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Len(t, binds, len(arc.Bindings), "every binding, under its new id")
	for _, b := range binds {
		assert.Equal(t, cmd.NewID, b.Session)
		for old := range cmd.AgentIDs {
			assert.NotContains(t, []string{b.Source.Actor, b.Target.Actor, b.Target.Stream}, old, "binding %s names no archived actor", b.ID)
		}
	}

	owed, err := s.OwedLifecycleCalls(ctx, cmd.NewID, 0)
	require.NoError(t, err)
	require.Len(t, owed, 2, "the import's call, then the close's")
	assert.Equal(t, domain.ModuleSessionImported, owed[0].Call)
	assert.Equal(t, "memory", owed[0].Module)
	assert.Equal(t, s1ID, owed[0].From)
	assert.Equal(t, arc.Head, owed[0].At)
	assert.Equal(t, `{"notes": [ {"key":"k"} ]}`, string(owed[0].Export), "the module's export, byte for byte")
	assert.Equal(t, cmd.AgentIDs[fx.f.one.ID], owed[0].Actors[fx.f.one.ID])
	assert.Equal(t, domain.ModuleSessionClosed, owed[1].Call)
	assert.Nil(t, owed[1].Export)

	// an imported session forks like any other (a closed one too)
	il, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	fork := domain.ForkCmd{From: cmd.NewID, At: il[len(il)-1].Pos, NewID: beside(cmd.NewID, id("fork")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, a := range cmd.AgentIDs {
		fork.AgentIDs[a] = beside(cmd.NewID, rawID("fag"))
	}
	for _, b := range binds {
		fork.BindingIDs[b.ID] = beside(cmd.NewID, rawID("fbind"))
	}
	f, err := s.ForkSession(ctx, fork, at.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, f.ForkedFrom)
	assert.Equal(t, cmd.NewID, f.ForkedFrom.Session)
}

// A prefix of an archive (domain.Archive.Prefix at a write end) imports
// as the fork at that point would be: the rows up to it, the actors as of
// it (one spawned after it absent), a running session whose actors are
// claimable, the history past it nowhere.
func testImportAPrefix(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(fx.at)
	require.NoError(t, err)
	assert.Equal(t, fx.at, prefix.Head)
	cmd := importCmd(prefix)
	ses, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	checkCounterIsSteps(t, s, cmd.NewID)
	assert.Equal(t, domain.SessionRunning, ses.Status)
	checkImportCopy(t, s, cmd, arc)
	assert.Equal(t, int64(150), ses.Meter.Get(domain.CounterCostMicros), "not what came after the head")

	// its root runs: the next turn of the root is the import's to take
	one := cmd.AgentIDs[fx.f.one.ID]
	now := T0().Add(time.Hour + time.Minute)
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: cmd.NewID, ToAgent: one, Kind: domain.KindUserMsg, Payload: raw(`{"text":"again"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok, "the imported root is claimable")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, now))
	own, err := s.ActorLedger(ctx, cmd.NewID, one, 0, 0, false)
	require.NoError(t, err)
	require.NotEmpty(t, own)
	assert.Equal(t, int64(len(own)), own[len(own)-1].Index, "its own ledger goes on from the imported one")

	// a position that ends no write is no prefix
	_, err = arc.Prefix(fx.step1 - 1)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

// The same archive imported twice is two sessions; an id that exists (the
// session's, an actor's) is conflict.duplicate and writes nothing.
func testImportTwiceIsTwoSessions(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)
	a, b := importCmd(arc), importCmd(arc)
	_, err := s.ImportSession(ctx, a, T0().Add(time.Hour))
	require.NoError(t, err)
	_, err = s.ImportSession(ctx, b, T0().Add(time.Hour))
	require.NoError(t, err)
	checkImportCopy(t, s, a, arc)
	checkImportCopy(t, s, b, arc)

	again := importCmd(arc)
	again.NewID = a.NewID
	_, err = s.ImportSession(ctx, again, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "a session id that exists: %v", err)

	clash := importCmd(arc)
	clash.AgentIDs = a.AgentIDs
	_, err = s.ImportSession(ctx, clash, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "an actor id that exists: %v", err)
	_, err = s.GetSession(ctx, clash.NewID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)
}

// An import is refused, writing nothing: with no head, a head that ends
// no write of the archive, an actor with no new id, no importing subject,
// a done context.
func testImportRefusals(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)
	refused := func(cmd domain.ImportCmd, code string, why string) {
		t.Helper()
		_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
		assert.True(t, domain.HasCode(err, code), "%s: %v", why, err)
		_, err = s.GetSession(ctx, cmd.NewID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: nothing written: %v", why, err)
	}
	cmd := importCmd(arc)
	cmd.Archive.Head = 0
	refused(cmd, domain.CodeInvalidParams, "no head")
	cmd = importCmd(arc)
	cmd.Archive.Head = fx.step1 - 1
	refused(cmd, domain.CodeInvalidParams, "a head that ends no write")
	cmd = importCmd(arc)
	delete(cmd.AgentIDs, fx.child.ID)
	refused(cmd, domain.CodeInvalidParams, "an actor with no new id")
	cmd = importCmd(arc)
	cmd.By = ""
	refused(cmd, domain.CodeInvalidParams, "no subject")
	cmd = importCmd(arc)
	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.ImportSession(done, cmd, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context: %v", err)
	_, err = s.GetSession(ctx, cmd.NewID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)
}

// An archive with no index (a transcript written outside) gives each actor
// the own ledger its steps would have written (domain.DeriveActorIndex):
// here, the kernel's own.
func testImportDerivesTheIndex(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(fx.at)
	require.NoError(t, err)
	bare := prefix
	bare.Index = nil
	cmd := importCmd(bare)
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	checkImportCopy(t, s, cmd, prefix)
}

// An import's caps (ImportCmd.Caps, an until's stop) are written with it,
// after the archive's own; the meter carries the archive's steps, so the
// first step past the head that reaches the stop parks its actor.
func testImportAddsCaps(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	origin := domain.StepsConfig{Cap: 1000, Grace: 10}.Caps()
	require.NoError(t, s.SetCaps(ctx, s1ID, "", origin))
	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(fx.at)
	require.NoError(t, err)
	var carried int64
	for _, e := range prefix.Entries {
		if e.Entry == domain.EntryStep && e.Step != nil {
			carried += e.Step.Meter.Get(domain.CounterSteps)
		}
	}
	require.Positive(t, carried)
	until := domain.Until{Steps: 1}.Cap(carried)
	cmd := importCmd(prefix)
	cmd.Kind = domain.SessionReplay
	cmd.Caps = []domain.Cap{until}
	ses, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	checkCounterIsSteps(t, s, cmd.NewID)
	want := append(domain.CloneCaps(origin), until)
	for _, x := range []domain.Session{ses, sessionRow(t, s, cmd.NewID)} {
		assert.Equal(t, want, x.Caps, "the archive's caps, then the import's")
		assert.Equal(t, carried, x.Meter.Get(domain.CounterSteps), "the meter carries the steps through the head")
		assert.Equal(t, domain.StepsConfig{Cap: 1000, Grace: 10}, domain.StepsOf(x), "the steps cap reads past the until")
	}

	one := cmd.AgentIDs[fx.f.one.ID]
	f := fx.f
	f.session.ID = cmd.NewID
	_, _, err = s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: one}, "again", T0().Add(time.Hour)), T0().Add(time.Hour))
	require.NoError(t, err)
	meterStep(t, s, one, T0().Add(time.Hour), nil)
	assert.Equal(t, domain.AgentParked, agentRow(t, s, one).Status, "the first step past the head reaches the until: held")

	bad := importCmd(prefix)
	bad.Caps = []domain.Cap{{Counter: domain.CounterSteps, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapStop}}}}
	_, err = s.ImportSession(ctx, bad, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "an import's caps are session caps: %v", err)
	_, err = s.GetSession(ctx, bad.NewID)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// An import of a partitioned session with a participant is in no
// partition and has no participant (model.md §2.13 "Import"): the
// archive's partition is its node's, and its participants are not the
// importer's. It takes nothing from the origin's partition, so a live
// import beside the running origin of a once partition is not refused.
func testImportHasNoPartitionNorParticipants(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := partitionForest(id("ip"), "order-3", domain.PartitionOnce, T0())
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	_, err := s.JoinParticipant(ctx, f.session.ID, domain.Participant{Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: T0()}, 0)
	require.NoError(t, err)
	arc := archiveFrom(t, s, f.session.ID)
	require.Equal(t, "order-3", arc.Session.Partition)
	require.NotEmpty(t, arc.Session.Participants, "the archive holds the participant")

	for _, kind := range []domain.SessionKind{domain.SessionReplay, ""} {
		cmd := importCmd(arc)
		cmd.Kind = kind
		ses, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
		require.NoError(t, err, "kind %q: a running once partition refuses nothing an import writes", kind)
		for _, x := range []domain.Session{ses, sessionRow(t, s, cmd.NewID)} {
			assert.Empty(t, x.Partition, "kind %q: no partition", kind)
			assert.Empty(t, x.PartitionMode, "kind %q", kind)
			assert.Empty(t, x.Participants, "kind %q: no participant of the archive's", kind)
		}
	}
	parts, err := s.ListPartitions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, parts, 1)
	assert.Equal(t, f.session.ID, parts[0].RunningSession, "the partition's running session is still the origin")
}

// The kind is the command's, never the archive's: a replay's archive
// imports live when the command names no kind, and a live one as a replay
// when it names replay.
func testImportKindIsTheCommands(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sKtID)
	f.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	arc := archiveFrom(t, s, f.session.ID)
	require.Equal(t, domain.SessionReplay, arc.Session.Kind)
	cmd := importCmd(arc)
	ses, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	checkCounterIsSteps(t, s, cmd.NewID)
	assert.Equal(t, domain.SessionLive, ses.Kind, "no kind named: live, whatever the archive was")
	assert.Equal(t, domain.SessionLive, sessionRow(t, s, cmd.NewID).Kind)

	bad := importCmd(arc)
	bad.Kind = "trial"
	_, err = s.ImportSession(ctx, bad, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = s.GetSession(ctx, bad.NewID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "a refused kind writes nothing: %v", err)
}

// checkCounterIsSteps holds an imported session to what the session step
// promises after every import: the session's counter is the number of its
// steps (k), and the newest step is numbered k.
func checkCounterIsSteps(t *testing.T, s SessionsStore, sessionID string) {
	t.Helper()
	steps := sessionSteps(t, s, sessionID)
	k := int64(len(steps))
	assert.Equal(t, k, sessionRow(t, s, sessionID).Meter.Get(domain.CounterSteps), "the imported session's counter is its steps' count")
	if k > 0 {
		assert.Equal(t, k, steps[k-1].SessionStep, "the newest step is numbered k")
	}
}
