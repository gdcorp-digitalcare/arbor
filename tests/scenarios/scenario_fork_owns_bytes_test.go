package scenarios_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A fork owns the bytes its copied steps name (F-5): the state documents of
// its steps are copied into its own home when it is made, so the origin's
// purge takes nothing from it. The fork, never run, reads its state, its
// prefix is cut at a step it never rewrote, it archives with its states, and
// a fork of it has its state too.
func scnAForkOwnsItsStateDocumentsPastItsOriginsPurge(t *testing.T, boot booter) {
	n, _, sid, _, at := counterAt(t, boot)
	svc := arbortest.Caller{Identity: arbortest.Service}
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	fid := fork.Session.ID

	// the documents the fork's copied steps name, as the origin keeps them
	forkLedger := n.Ledger(fid)
	headF := forkLedger.Entries[len(forkLedger.Entries)-1].Pos
	var named []string
	for _, h := range domain.StateHashesOf(forkLedger.Entries) {
		if _, err := n.App.Stores.Artifacts.Stat(n.Ctx, sid, domain.StateRef(h)); err == nil {
			named = append(named, h)
		}
	}
	require.NotEmpty(t, named, "the origin kept the documents the fork's steps name")

	arbortest.CloseAndWait(t, n, sid, svc)
	purged, err := arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	require.True(t, purged.Purged)

	// the state read path: the fork, never run, reads each document from its own home
	forkRow, err := n.App.Stores.Coord.GetSession(n.Ctx, fid)
	require.NoError(t, err)
	docs := usecase.StateDocs{Artifacts: n.App.Stores.Artifacts}
	for _, h := range named {
		_, ok, err := docs.Read(n.Ctx, forkRow, h)
		require.NoError(t, err)
		assert.True(t, ok, "the fork reads state %s after its origin's purge", h)
	}

	// a prefix of the fork, cut at a step whose state it never rewrote
	_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, fid, headF)
	require.NoError(t, err, "a prefix of the fork at a copied step")
	cut, err := archive.Read(bytes.NewReader(file))
	require.NoError(t, err)
	assert.Len(t, cut.States, len(named), "the prefix carries the states its steps name")

	// a fork of the fork has its state
	svcCtx := svc.Context(n.Ctx)
	grand, err := arbortest.CallAs(svcCtx, n.App.ForkSession.Coord, fid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: headF})
	require.NoError(t, err, "a fork of the fork")
	for _, h := range named {
		_, err := n.App.Stores.Artifacts.Stat(n.Ctx, grand.Session.ID, domain.StateRef(h))
		assert.NoError(t, err, "the fork's fork holds state %s", h)
	}

	// the fork archives with its states
	arbortest.CloseAndWait(t, n, fid, svc)
	_, err = arbortest.ArchiveAs(n.Ctx, n.App, fid)
	require.NoError(t, err)
	_, file, err = arbortest.ArchiveFileAs(n.Ctx, n.App, fid, 0)
	require.NoError(t, err)
	whole, err := archive.Read(bytes.NewReader(file))
	require.NoError(t, err)
	assert.Len(t, whole.States, len(named), "the archive keeps the states its steps name, none left out")
}
