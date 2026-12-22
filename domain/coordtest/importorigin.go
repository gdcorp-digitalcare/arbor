package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An import records where its rows came from (Session.OriginApp,
// OriginPartition; docs/model.md §2.13 "Erase by partition"): an import is in
// no partition, so a partition's erase finds the copies of its ledger by the
// origin the import wrote from the archive's session row, through
// SessionFilter.OriginApp and OriginPartition.

var importOriginScenarios = map[string]func(*testing.T, SessionsStore){
	"ImportRecordsItsOriginFromTheArchive":     testImportRecordsItsOrigin,
	"ImportOfAnImportKeepsTheFirstOrigin":      testImportOfAnImportKeepsTheFirstOrigin,
	"ImportOfAnOutsideTranscriptRecordsNone":   testImportOfATranscriptRecordsNoOrigin,
	"FindSessionsByOriginFindsTheImportsAlone": testFindSessionsByOrigin,
	"FindSessionsByOriginCombinesWithTheRest":  testFindSessionsByOriginCombines,
	"TallySessionsHonoursTheOriginFilter":      testTallyHonoursOrigin,
	"ForkOfAnImportKeepsItsOrigin":             testForkOfAnImportKeepsItsOrigin,
}

// partitionedArchive is the archive of a closed session of app care in
// partition p, with its origin session's id.
func partitionedArchive(t *testing.T, s SessionsStore, p string) (domain.Archive, string) {
	t.Helper()
	f := partitionForest(id("io"), p, domain.PartitionMany, T0())
	require.NoError(t, createIn(context.Background(), s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	closeSession(t, s, f.session.ID, T0().Add(time.Hour))
	return archiveFrom(t, s, f.session.ID), f.session.ID
}

// An import's origin is the archive's app and partition, on the row it
// returns and the row a read gives back, whatever app it is imported into.
func testImportRecordsItsOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "order-7")
	for _, app := range []string{"", "other"} {
		cmd := importCmd(arc)
		cmd.App = app
		ses, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
		require.NoError(t, err)
		for _, x := range []domain.Session{ses, sessionRow(t, s, cmd.NewID)} {
			assert.Equal(t, "care", x.OriginApp, "app %q: the archive's app, not the one it is imported into", app)
			assert.Equal(t, "order-7", x.OriginPartition, "app %q", app)
			assert.Empty(t, x.Partition, "app %q: still in no partition", app)
		}
	}
	// a prefix, as a replay of a case is made, records it too
	prefix, err := arc.Prefix(arc.Head)
	require.NoError(t, err)
	cmd := importCmd(prefix)
	cmd.Kind = domain.SessionReplay
	_, err = s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	got := sessionRow(t, s, cmd.NewID)
	assert.Equal(t, "care", got.OriginApp)
	assert.Equal(t, "order-7", got.OriginPartition)
	// the origin session itself, and a fork of nothing, have none
	orig := sessionRow(t, s, arc.Session.ID)
	assert.Empty(t, orig.OriginApp)
	assert.Empty(t, orig.OriginPartition)
}

// An import of an archive of an import carries the first origin through,
// not the immediate one: the archive keeps the two fields, and a whole-archive
// import writes them again.
func testImportOfAnImportKeepsTheFirstOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "order-8")
	first := importCmd(arc)
	_, err := s.ImportSession(ctx, first, T0().Add(2*time.Hour))
	require.NoError(t, err)
	closeSession(t, s, first.NewID, T0().Add(3*time.Hour))
	again := archiveFrom(t, s, first.NewID)
	require.Equal(t, "order-8", again.Session.OriginPartition, "the archive of the import carries its origin")

	second := importCmd(again)
	second.App = "third"
	ses, err := s.ImportSession(ctx, second, T0().Add(4*time.Hour))
	require.NoError(t, err)
	for _, x := range []domain.Session{ses, sessionRow(t, s, second.NewID)} {
		assert.Equal(t, "care", x.OriginApp, "the first origin's app, not the first import's")
		assert.Equal(t, "order-8", x.OriginPartition, "the first origin's partition")
	}
}

// An archive that names no partition (a session outside any, or a transcript
// from outside) records no origin.
func testImportOfATranscriptRecordsNoOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sid("care", id("io-none")))
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	arc := archiveFrom(t, s, f.session.ID)
	require.Empty(t, arc.Session.Partition)
	cmd := importCmd(arc)
	ses, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	for _, x := range []domain.Session{ses, sessionRow(t, s, cmd.NewID)} {
		assert.Empty(t, x.OriginApp)
		assert.Empty(t, x.OriginPartition)
	}
	found, err := s.FindSessions(ctx, domain.SessionFilter{OriginApp: "care", Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Empty(t, found, "nothing is found by an origin it does not have")
}

func importCmdInto(a domain.Archive, newID string) domain.ImportCmd {
	cmd := domain.ImportCmd{Archive: a, NewID: newID, AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, ag := range a.Actors {
		cmd.AgentIDs[ag.ID] = beside(newID, rawID("iag"))
	}
	for _, b := range a.Bindings {
		cmd.BindingIDs[b.ID] = beside(newID, rawID("ibind"))
	}
	return cmd
}

func sessionIDsOf(ss []domain.Session) []string {
	out := make([]string, 0, len(ss))
	for _, x := range ss {
		out = append(out, x.ID)
	}
	return out
}

// FindSessions by the origin lists the imports made from that partition of
// that app, and nothing else: not the origin, not another partition's
// imports, not another app's with the same partition name, not the imports
// of an archive with no partition.
func testFindSessionsByOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	a, aID := partitionedArchive(t, s, "p-a")
	b, _ := partitionedArchive(t, s, "p-b")
	c := inApp(partitionForest(id("io"), "p-a", domain.PartitionMany, T0()), "sales")
	require.NoError(t, createIn(ctx, s, c))
	bootAgent(t, s, c.one, T0())
	bootAgent(t, s, c.two, T0())
	closeSession(t, s, c.session.ID, T0().Add(time.Hour))
	ca := archiveFrom(t, s, c.session.ID)

	var wantA []string
	for i, arc := range []domain.Archive{a, a, b, ca} {
		cmd := importCmdInto(arc, sid("care", id("imp-x")))
		if i == 1 {
			cmd.Kind = domain.SessionReplay
		}
		_, err := s.ImportSession(ctx, cmd, T0().Add(time.Duration(2+i)*time.Hour))
		require.NoError(t, err)
		if i < 2 {
			wantA = append(wantA, cmd.NewID)
		}
	}
	none := importCmdInto(archiveFrom(t, s, aID), sid("care", id("imp-none")))
	none.Archive.Session.Partition = ""
	_, err := s.ImportSession(ctx, none, T0().Add(9*time.Hour))
	require.NoError(t, err)

	got, err := s.FindSessions(ctx, domain.SessionFilter{OriginApp: "care", OriginPartition: "p-a", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll})
	require.NoError(t, err)
	assert.ElementsMatch(t, wantA, sessionIDsOf(got), "the two imports of care's p-a, the replay too; not the origin, not b's, not sales's p-a's")

	got, err = s.FindSessions(ctx, domain.SessionFilter{OriginApp: "sales", OriginPartition: "p-a", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll})
	require.NoError(t, err)
	assert.Len(t, got, 1, "another app's partition of the same name is its own")
	got, err = s.FindSessions(ctx, domain.SessionFilter{OriginApp: "care", OriginPartition: "p-none", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll})
	require.NoError(t, err)
	assert.Empty(t, got)
	// the partition filter is the session's own and finds no import
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "p-a", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll})
	require.NoError(t, err)
	assert.Equal(t, []string{aID}, sessionIDsOf(got), "an import is in no partition")
}

// The origin combines with the filter's other fields as they combine with
// one another: every set field must match.
func testFindSessionsByOriginCombines(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "p-c")
	var made []string
	for i := 0; i < 3; i++ {
		cmd := importCmdInto(arc, sid("care", id("imp-c")))
		if i == 2 {
			cmd.Kind = domain.SessionReplay
			cmd.Labels = map[string]string{"case": "c9"}
		}
		_, err := s.ImportSession(ctx, cmd, T0().Add(time.Duration(2+i)*time.Hour))
		require.NoError(t, err)
		made = append(made, cmd.NewID)
	}
	base := domain.SessionFilter{OriginApp: "care", OriginPartition: "p-c"}
	got, err := s.FindSessions(ctx, base)
	require.NoError(t, err)
	assert.ElementsMatch(t, made[:2], sessionIDsOf(got), "a replay is listed only when asked for, as for every filter")

	any := base
	any.Kind = domain.SessionKindAny
	got, err = s.FindSessions(ctx, any)
	require.NoError(t, err)
	assert.ElementsMatch(t, made, sessionIDsOf(got))

	byLabel := any
	byLabel.Labels = map[string]string{"case": "c9"}
	got, err = s.FindSessions(ctx, byLabel)
	require.NoError(t, err)
	assert.Equal(t, made[2:], sessionIDsOf(got))

	wrongApp := any
	wrongApp.App = "sales"
	got, err = s.FindSessions(ctx, wrongApp)
	require.NoError(t, err)
	assert.Empty(t, got, "the importing app is the session's own App")

	page := any
	page.Limit = 2
	got, err = s.FindSessions(ctx, page)
	require.NoError(t, err)
	require.Len(t, got, 2)
	c := domain.CursorOf(got[1])
	page.After = &c
	rest, err := s.FindSessions(ctx, page)
	require.NoError(t, err)
	assert.Len(t, rest, 1, "the keyset pages under the origin")

	one := any
	one.Status = domain.SessionClosed
	got, err = s.FindSessions(ctx, one)
	require.NoError(t, err)
	for _, x := range got {
		assert.Equal(t, domain.SessionClosed, x.Status)
	}
	// each filter agrees with the domain's own rule over what the store lists
	all, err := s.FindSessions(ctx, domain.SessionFilter{Kind: domain.SessionKindAny, Status: domain.SessionStatusAll, Limit: 1000})
	require.NoError(t, err)
	var rule []string
	for _, x := range all {
		if any.MatchesSession(x, func() []domain.Agent { return nil }) && any.MatchesStatus(x) {
			rule = append(rule, x.ID)
		}
	}
	assert.ElementsMatch(t, made, rule, "the rule the stores apply")
}

// The listing's aggregate honours the origin as it honours every filter
// but States, After and Limit.
func testTallyHonoursOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "p-t")
	for i := 0; i < 2; i++ {
		cmd := importCmdInto(arc, sid("care", id("imp-t")))
		_, err := s.ImportSession(ctx, cmd, T0().Add(time.Duration(2+i)*time.Hour))
		require.NoError(t, err)
	}
	f := domain.SessionFilter{OriginApp: "care", OriginPartition: "p-t", Now: T0().Add(10 * time.Hour)}
	tally, err := s.TallySessions(ctx, f, domain.TallyQuery{Counts: true})
	require.NoError(t, err)
	assert.Equal(t, 2, tally.Total, "the imports; not the origin")
	f.OriginPartition = "p-none"
	tally, err = s.TallySessions(ctx, f, domain.TallyQuery{Counts: true})
	require.NoError(t, err)
	assert.Zero(t, tally.Total)
}

// A fork of an import copies the rows the import copied, so it is found by the
// same origin: the fork carries it, as it carries the partition of a session
// it forks.
func testForkOfAnImportKeepsItsOrigin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "p-f")
	cmd := importCmdInto(arc, sid("care", id("imp-f")))
	_, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	il, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	fork := domain.ForkCmd{From: cmd.NewID, At: il[len(il)-1].Pos, NewID: beside(cmd.NewID, id("fork")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, a := range cmd.AgentIDs {
		fork.AgentIDs[a] = beside(cmd.NewID, rawID("fag"))
	}
	for _, b := range cmd.BindingIDs {
		fork.BindingIDs[b] = beside(cmd.NewID, rawID("fbind"))
	}
	f, err := s.ForkSession(ctx, fork, T0().Add(3*time.Hour))
	require.NoError(t, err)
	for _, x := range []domain.Session{f, sessionRow(t, s, fork.NewID)} {
		assert.Equal(t, "care", x.OriginApp)
		assert.Equal(t, "p-f", x.OriginPartition)
	}
	got, err := s.FindSessions(ctx, domain.SessionFilter{OriginApp: "care", OriginPartition: "p-f", Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{cmd.NewID, fork.NewID}, sessionIDsOf(got), "the import and its fork")
}
