package arbor_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A case cut from a copy of a partition's session (a replay, an import of its
// archive, in the app or in another) holds a prefix of the partition's ledger
// too, so the partition's erase finds it by the origin the copy recorded: the
// case, its prefix file and its transcript go, wherever the case lives.
func TestErasingAPartitionTakesTheCasesCutFromItsCopies(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	other := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(arbortest.KeeperApp, "app: 'keeper'", "app: 'keeper2'", 1))}})
	require.NotEqual(t, app, other)
	for _, a := range []string{app, other} {
		n.PutSettings(domain.AppSettings{App: a, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	}
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}
	type made struct {
		id   string
		head int64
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

	imp := func(into string, from made, head int64) string {
		t.Helper()
		_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, from.id, head)
		require.NoError(t, err)
		cmd := usecase.ImportSessionCmd{App: into, File: bytes.NewReader(file), Kind: domain.SessionReplay}
		if into != app {
			cmd.Label = "latest"
		}
		res, err := n.App.ImportSession.Do(ops.Context(n.Ctx), cmd)
		require.NoError(t, err)
		arbortest.CloseAndWait(t, n, res.Session.ID, svc)
		return res.Session.ID
	}
	_, err := n.App.Quality.PutBenchmark(ops.Context(n.Ctx), app, "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	_, err = n.App.Quality.PutBenchmark(ops.Context(n.Ctx), other, "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	cut := func(in, session string, at int64) quality.Case {
		t.Helper()
		c, err := n.App.Quality.CreateCase(ops.Context(n.Ctx), in, "ops", quality.Owner{Benchmark: "smoke"},
			quality.Case{Name: "mill-" + session, Origin: quality.Origin{Session: session, At: at}, Until: quality.Until{Kind: quality.UntilReply}})
		require.NoError(t, err)
		require.NotEmpty(t, c.Origin.Prefix, "the case holds a prefix file")
		return c
	}

	// the case, its replay (an import of its prefix), a case cut from the replay
	first := cut(app, mine.id, mine.head)
	replay := imp(app, mine, mine.head)
	fromReplay := cut(app, replay, 0)
	// the archive imported into another app, a case cut there
	across := imp(other, mine, 0)
	inOther := cut(other, across, 0)
	// another partition's copy and case
	keptReplay := imp(app, theirs, theirs.head)
	keptCase := cut(app, keptReplay, 0)

	home := func(a string) int {
		t.Helper()
		files, err := n.App.Stores.Artifacts.List(n.Ctx, quality.Home(a))
		require.NoError(t, err)
		return len(files)
	}
	require.Equal(t, 3, home(app), "a prefix file per case: a prefix is one session's file")
	require.Equal(t, 1, home(other))

	res, err := n.App.ErasePartition.Do(svc.Context(n.Ctx), usecase.ErasePartitionCmd{App: app, Partition: "ashfall"})
	require.NoError(t, err)
	assert.Contains(t, res.ImportedSessions, replay)
	assert.Contains(t, res.ImportedSessions, across)

	for _, c := range []struct {
		app string
		c   quality.Case
	}{{app, first}, {app, fromReplay}, {other, inOther}} {
		_, err := n.App.Quality.GetCase(n.Ctx, c.app, c.c.ID)
		assert.True(t, domain.HasCode(err, "not_found"), "the case %s of %s is erased: %v", c.c.ID, c.app, err)
	}
	_, err = n.App.Quality.GetCase(n.Ctx, app, keptCase.ID)
	assert.NoError(t, err, "another partition's case stays")
	assert.Equal(t, 1, home(app), "only the other partition's prefix file stays")
	assert.Equal(t, 0, home(other), "the case in the other app took its prefix file with it")
}
