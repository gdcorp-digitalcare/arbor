package arbor_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// stateSteps is the drawer's state of every step of sid that changed its
// actor's state, oldest first.
func stateSteps(t *testing.T, n *arbortest.Node, sid string) []usecase.StepState {
	t.Helper()
	ctx := arbortest.ServiceCaller.Context(n.Ctx)
	var out []usecase.StepState
	for i := int64(1); ; i++ {
		v, err := arbortest.Call0(ctx, n.App.Stores.Coord, sid, func(ctx context.Context, c domain.Caller) (usecase.SessionStepView, error) {
			return n.App.SessionViews.Step(ctx, c, i)
		})
		if domain.HasCode(err, "not_found.step") {
			return out
		}
		require.NoError(t, err)
		if v.State.Changed {
			out = append(out, v.State)
		}
	}
}

// State by its hash (docs/model.md §2.12): every step that changes an
// actor's state keeps its document in the session's home, so the step's
// drawer gives any step's state, the state before it and the diff, not
// only the actor's newest. The archive carries the documents; an import
// restores them; a fork reads its origin's; a purge removes them.
func TestAStepsStateIsKeptByItsHashThroughArchiveImportForkAndPurge(t *testing.T) {
	coord, eph, blobs := memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore()
	n := actorsNode(t, nil, nil, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }), arbortest.WithArborOptions(arbor.WithStores(coord, eph, blobs, nil)))
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid, front := ses.Session.ID, ses.Roots["front"]
	n.Say(sid, "front", "hello", cust)
	n.WaitLedger(sid, repliesAre(front, "count 1"))
	n.Say(sid, "front", "hello", cust)
	n.WaitLedger(sid, repliesAre(front, "count 1", "count 2"))
	n.WaitQuiet(sid)

	states := stateSteps(t, n, sid)
	require.Len(t, states, 2, "two steps changed front's state")
	first, second := states[0], states[1]
	assert.JSONEq(t, `{"n":1,"child":""}`, string(first.Document), "the first step's state, though front's moved on")
	require.NotNil(t, first.Before)
	assert.JSONEq(t, `{"n":0,"child":""}`, string(first.Before.Document), "the state front was opened with")
	assert.JSONEq(t, `{"n":1}`, string(first.Diff))
	assert.True(t, first.DiffExact)
	require.NotNil(t, second.Before)
	assert.Equal(t, first.SHA256, second.Before.SHA256)
	assert.JSONEq(t, `{"n":2}`, string(second.Diff))

	// the archive file carries the documents its steps name
	_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, 0)
	require.NoError(t, err)
	arc, err := archive.Read(bytes.NewReader(file))
	require.NoError(t, err)
	kept := map[string]bool{}
	for _, d := range arc.States {
		assert.Equal(t, d.SHA256, domain.StateHash(d.Document))
		kept[d.SHA256] = true
	}
	assert.True(t, kept[first.Before.SHA256] && kept[first.SHA256] && kept[second.SHA256], "every state the steps name")

	// an import restores them into its own home
	ops := n.Identity("ops", domain.AudienceEmployee)
	imp, err := n.App.ImportSession.Do(ops.Context(n.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file), Kind: domain.SessionReplay, Labels: map[string]string{}})
	require.NoError(t, err)
	got := stateSteps(t, n, imp.Session.ID)
	require.Len(t, got, 2)
	assert.JSONEq(t, string(first.Document), string(got[0].Document))
	assert.JSONEq(t, string(first.Diff), string(got[0].Diff))
	for h := range kept {
		_, _, err := blobs.Get(n.Ctx, imp.Session.ID, domain.StateRef(h))
		assert.NoError(t, err, "the import's own home holds %s", h)
	}

	// a fork owns the documents its copied steps name (F-5)
	ledger := n.Ledger(sid).Entries
	fc, err := arbortest.Call0(ops.Context(n.Ctx), coord, sid, func(ctx context.Context, c domain.Caller) (usecase.ForkSessionResult, error) {
		return n.App.ForkSession.Do(ctx, c, usecase.ForkSessionCmd{At: ledger[len(ledger)-1].Pos})
	})
	require.NoError(t, err)
	forked := stateSteps(t, n, fc.Session.ID)
	require.Len(t, forked, 2)
	assert.JSONEq(t, string(second.Document), string(forked[1].Document))
	own, err := blobs.List(n.Ctx, fc.Session.ID)
	require.NoError(t, err)
	ownRefs := map[string]bool{}
	for _, a := range own {
		ownRefs[a.Ref] = true
	}
	for h := range kept {
		assert.True(t, ownRefs[domain.StateRef(h)], "the fork's own home holds %s", h)
	}

	// a purge removes the session's home, its documents with it
	arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
	_, err = arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	left, err := blobs.List(n.Ctx, sid)
	require.NoError(t, err)
	assert.Empty(t, left)
	again := stateSteps(t, n, fc.Session.ID)
	require.Len(t, again, 2, "the fork keeps its states past its origin's purge")
	assert.JSONEq(t, string(second.Document), string(again[1].Document))
}
