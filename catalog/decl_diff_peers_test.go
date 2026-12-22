package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A peer edge is part of what its sending root declares (model.md §2.1):
// adding, removing or turning one shows as a change of that root, the way
// a new root shows as an addition.
func TestDiffDeclarationsPeerEdges(t *testing.T) {
	m := func(peers ...domain.PeerEdge) domain.Manifest {
		return domain.Manifest{App: "support", Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}, Roots: []string{"front", "assistant"}, Peers: peers}
	}
	d := catalog.DiffDeclarations(m(), m(domain.PeerEdge{From: "assistant", To: "front"}))
	assert.False(t, d.Empty())
	assert.Equal(t, []catalog.DeclChange{{Name: "assistant", From: "root", To: "root, may send to front"}}, d.Roots.Changed)

	d = catalog.DiffDeclarations(m(domain.PeerEdge{From: "assistant", To: "front"}), m(domain.PeerEdge{From: "front", To: "assistant"}))
	assert.Equal(t, []catalog.DeclChange{
		{Name: "assistant", From: "root, may send to front", To: "root"},
		{Name: "front", From: "root", To: "root, may send to assistant"},
	}, d.Roots.Changed)

	first := catalog.DiffDeclarations(domain.Manifest{}, m(domain.PeerEdge{From: "assistant", To: "front"}))
	assert.Equal(t, []catalog.DeclItem{{Name: "assistant", Desc: "root, may send to front"}, {Name: "front", Desc: "root"}}, first.Roots.Added)
}
