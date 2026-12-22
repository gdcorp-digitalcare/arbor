package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A definition's describe and an exposed root's annotations show in the
// diff, each in its own section, and neither is a contract change: they
// document the app, they do not bind a client.
func TestDiffDeclarationsDescribeAndAnnotations(t *testing.T) {
	with := func(d *domain.Describe, ann map[string]json.RawMessage) domain.Manifest {
		return domain.Manifest{App: "desk", Roots: []string{"front"},
			Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front", Annotations: ann}}},
			Agents:  map[string]domain.AgentDef{"front": {Modules: map[string]json.RawMessage{}, Describe: d}}}
	}
	plain := with(nil, nil)
	said := with(&domain.Describe{Summary: "The desk", Tags: []string{"support"}}, map[string]json.RawMessage{"a2a.provider": json.RawMessage(`{"url": "https://acme.test", "organization": "Acme"}`)})

	d := catalog.DiffDeclarations(plain, said)
	assert.Equal(t, []catalog.DeclItem{{Name: "front", Desc: `{"summary":"The desk","tags":["support"]}`}}, d.Describe.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "front.a2a.provider", Desc: `{"organization":"Acme","url":"https://acme.test"}`}}, d.Annotations.Added)
	assert.False(t, d.ContractChanged(), "documentation is not the contract")
	assert.False(t, d.Empty(), "but the diff shows it")

	d = catalog.DiffDeclarations(said, with(&domain.Describe{Summary: "The front desk", Tags: []string{"support"}}, nil))
	assert.Len(t, d.Describe.Changed, 1)
	assert.Equal(t, []catalog.DeclItem{{Name: "front.a2a.provider", Desc: `{"organization":"Acme","url":"https://acme.test"}`}}, d.Annotations.Removed)
	assert.False(t, d.ContractChanged())

	assert.True(t, catalog.DiffDeclarations(said, said).Empty())
}
