package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Whether a root may end its own session (model.md §7.5) is part of what it
// declares: granting or withdrawing it shows as a change of that root.
func TestDiffDeclarationsEndsSession(t *testing.T) {
	m := func(ends bool) domain.Manifest {
		return domain.Manifest{App: "support", Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}, Roots: []string{"front", "lifecycle"},
			Agents: map[string]domain.AgentDef{"front": {}, "lifecycle": {Kind: domain.DefinitionActor, EndsSession: ends}}}
	}
	d := catalog.DiffDeclarations(m(false), m(true))
	assert.False(t, d.Empty())
	assert.Equal(t, []catalog.DeclChange{{Name: "lifecycle", From: "root", To: "root, ends its session"}}, d.Roots.Changed)
	assert.True(t, catalog.DiffDeclarations(m(true), m(true)).Empty())
}
