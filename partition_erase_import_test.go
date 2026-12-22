package arbor_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// An import of a partition's archive is in no partition (domain.PlanImport),
// but it holds a copy of the partition's ledger, so the partition's erase
// finds it by the origin the import recorded and purges it with the rest
// (usecase.ErasePartitionResult.ImportedSessions): the import of the whole
// archive and the import of a prefix, as a quality replay of a case makes one,
// each with its rows and its blob home gone; another partition's import stays.
func TestErasingAPartitionPurgesTheImportsOfItsArchives(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}
	type made struct {
		id   string
		head int64 // the write end after the first reply
	}
	open := func(campaign string) made {
		t.Helper()
		res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"` + campaign + `"}`)})
		require.NoError(t, err)
		sid := res.Session.ID
		root := n.Say(sid, "table", "keep the mill", svc)
		r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
		head := r.Entries[len(r.Entries)-1].Pos
		arbortest.CloseAndWait(t, n, sid, svc)
		return made{id: sid, head: head}
	}
	mine, theirs := open("ashfall"), open("emberfall")

	imp := func(from made, head int64) string {
		t.Helper()
		_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, from.id, head)
		require.NoError(t, err)
		res, err := n.App.ImportSession.Do(ops.Context(n.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file), Kind: domain.SessionReplay})
		require.NoError(t, err)
		require.Empty(t, res.Session.Partition, "an import is in no partition")
		return res.Session.ID
	}
	whole, prefix, other := imp(mine, 0), imp(mine, mine.head), imp(theirs, 0)
	for _, id := range []string{whole, prefix, other} {
		arbortest.CloseAndWait(t, n, id, svc)
	}
	for _, id := range []string{whole, prefix} {
		_, err := n.App.Stores.Artifacts.Put(n.Ctx, id, "text/plain", []byte("a copy of the mill"), "ops", arbortest.Start)
		require.NoError(t, err)
		blobs, err := n.App.Stores.Artifacts.List(n.Ctx, id)
		require.NoError(t, err)
		require.NotEmpty(t, blobs, "the import's home holds what a copy of the partition's data would")
	}

	// The quality module's half: a case cut from the partition's session
	// holds a prefix file of it under quality.Home(app) and its transcript;
	// the erase takes both, and another partition's case stays.
	_, err := n.App.Quality.PutBenchmark(ops.Context(n.Ctx), app, "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	cut := func(from made) quality.Case {
		t.Helper()
		c, err := n.App.Quality.CreateCase(ops.Context(n.Ctx), app, "ops", quality.Owner{Benchmark: "smoke"},
			quality.Case{Name: "mill-" + from.id, Origin: quality.Origin{Session: from.id, At: from.head}, Until: quality.Until{Kind: quality.UntilReply}})
		require.NoError(t, err)
		require.NotEmpty(t, c.Origin.Prefix, "the case holds a prefix file")
		return c
	}
	mineCase, theirCase := cut(mine), cut(theirs)
	prefixes, err := n.App.Stores.Artifacts.List(n.Ctx, quality.Home(app))
	require.NoError(t, err)
	require.Len(t, prefixes, 2, "one prefix file per case")

	res, err := n.App.ErasePartition.Do(svc.Context(n.Ctx), usecase.ErasePartitionCmd{App: app, Partition: "ashfall"})
	require.NoError(t, err)
	assert.Equal(t, []string{mine.id}, res.Sessions, "the partition's own session")
	assert.ElementsMatch(t, []string{whole, prefix}, res.ImportedSessions, "its imports, named apart")

	for _, id := range []string{mine.id, whole, prefix} {
		_, err := n.App.Stores.Coord.GetSession(n.Ctx, id)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: %v", id, err)
		entries, err := n.App.Stores.Coord.LedgerSince(n.Ctx, id, 0, 0)
		assert.True(t, err == nil && len(entries) == 0 || domain.HasCode(err, "not_found"), "%s: no row of its ledger: %d rows, %v", id, len(entries), err)
		agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, id)
		assert.True(t, err == nil && len(agents) == 0 || domain.HasCode(err, "not_found"), "%s: no actor: %d, %v", id, len(agents), err)
		blobs, err := n.App.Stores.Artifacts.List(n.Ctx, id)
		require.NoError(t, err)
		assert.Empty(t, blobs, "%s: nothing in its home", id)
	}
	_, err = n.App.Quality.GetCase(n.Ctx, app, mineCase.ID)
	assert.True(t, domain.HasCode(err, "not_found"), "the partition's case is erased: %v", err)
	_, err = n.App.Quality.GetCase(n.Ctx, app, theirCase.ID)
	assert.NoError(t, err, "another partition's case stays")
	prefixes, err = n.App.Stores.Artifacts.List(n.Ctx, quality.Home(app))
	require.NoError(t, err)
	assert.Len(t, prefixes, 1, "only the other partition's prefix file stays")

	for _, id := range []string{theirs.id, other} {
		_, err := n.App.Stores.Coord.GetSession(n.Ctx, id)
		assert.NoError(t, err, "another partition's session and its import stay")
	}
}
