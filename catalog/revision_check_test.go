package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func fieldsOf(ds []domain.Detail) map[string]string {
	out := map[string]string{}
	for _, d := range ds {
		out[d.Field] = d.Code
	}
	return out
}

// Publishing a revision (model.md §6): missing blocks, unused warns.
func TestCheckRevisionMissingBlocks(t *testing.T) {
	m := reqManifest(t)
	c := catalog.CheckRevision(nil, m, domain.AppSettings{App: "care"}, nil, []string{"arbor:crypto"})
	assert.Equal(t, map[string]string{
		"var.GREETING":          "required",
		"capability.arbor:http": "absent",
		"prompt.welcome":        "not_found",
	}, fieldsOf(c.Blocking), "one detail per missing item")
	err := c.Err()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Len(t, domain.As(err).Details, 3)
	assert.Equal(t, "not_admitted", fieldsOf(c.Warnings)["role.user"], "a role the role map admits nobody to is policy, not breakage")

	// a var set to a value its spec refuses blocks too
	calm := "calm"
	m.Vars["TONE"] = domain.LabelSpec{Type: "string", Enum: []string{"calm", "brisk"}, Default: &calm}
	c = catalog.CheckRevision(nil, m, domain.AppSettings{App: "care", Vars: map[string]string{"GREETING": "hi", "TONE": "loud"}},
		[]catalog.PromptSummary{{ID: "welcome", Latest: 1}}, nil)
	assert.Equal(t, map[string]string{"var.TONE": "enum"}, fieldsOf(c.Blocking))
}

func TestCheckRevisionSatisfiedWithUnusedWarnings(t *testing.T) {
	m := reqManifest(t)
	s := domain.AppSettings{
		App: "care",
		Roles: map[string][]domain.Admit{
			"user":  {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceEmployee)},
			"ghost": {domain.AdmitAudience(domain.AudienceService)},
		},
		Vars:    map[string]string{"GREETING": "hi", "LEGACY_URL": "http://x"},
		Prompts: map[string]domain.PromptValue{"welcome": domain.PromptPointer("store:welcome@stable"), "gone": domain.PromptPointer("store:gone@v1")},
		Actors:  map[string]domain.ActorTuning{"front": {}, "retired": {}},
	}
	stored := []catalog.PromptSummary{{ID: "welcome", Latest: 1, Tags: map[string]int{"latest": 1, "stable": 1}}}
	c := catalog.CheckRevision(nil, m, s, stored, nil)
	assert.Empty(t, c.Blocking)
	require.NoError(t, c.Err())
	assert.Equal(t, map[string]string{
		"var.LEGACY_URL": catalog.CodeUnused,
		"role.ghost":     catalog.CodeUnused,
		"prompt.gone":    catalog.CodeUnused,
		"actor.retired":  catalog.CodeUnused,
	}, fieldsOf(c.Warnings))
	raw, err := json.Marshal(catalog.CheckRevision(nil, m, s, stored, nil))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"blocking":[]`, "lists are never null on the wire")
}

func TestDiffDeclarations(t *testing.T) {
	from := reqManifest(t)
	to := reqManifest(t)
	hi := "hi"
	to.Vars = map[string]domain.LabelSpec{
		"GREETING": {Type: "string", Default: &hi},   // no longer required: it has a default
		"TENANT":   {Type: "string", Required: true}, // added, the operator's
	} // TONE removed
	to.Imports = []string{"arbor:crypto", "arbor:http", "arbor:kv"}
	to.Prompts = append(to.Prompts, domain.PromptDecl{ID: "fresh", Source: "store"})

	d := catalog.DiffDeclarations(from, to)
	assert.False(t, d.Empty())
	assert.Equal(t, []catalog.DeclItem{{Name: "TENANT", Desc: "string, required", NeedsSettings: true}}, d.Vars.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "TONE", Desc: `string, default "calm"`}}, d.Vars.Removed)
	assert.Equal(t, []catalog.DeclChange{{Name: "GREETING", From: "string, required", To: `string, default "hi"`}}, d.Vars.Changed)
	assert.Equal(t, []catalog.DeclItem{{Name: "arbor:kv", Desc: "host module"}}, d.Imports.Added, "the import is the grant: settings give nothing")
	assert.Equal(t, []catalog.DeclItem{{Name: "store:fresh", Desc: "store", NeedsSettings: true}}, d.Prompts.Added)
	assert.Empty(t, d.Inputs.Added)
	assert.NotNil(t, d.Inputs.Added, "never nil on the wire")

	assert.True(t, catalog.DiffDeclarations(from, from).Empty())

	// nothing before: everything is added
	first := catalog.DiffDeclarations(domain.Manifest{}, to)
	assert.Len(t, first.Vars.Added, 2)
	assert.Equal(t, []catalog.DeclItem{{Name: "user", Desc: "max 1, principal, join self", NeedsSettings: true}}, first.Roles.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "front", Desc: "root"}}, first.Roots.Added)
}

// A named prompt override that does not resolve blocks a publish; a model
// role mapped but undeclared is unused.
func TestCheckRevisionPromptOverrideAndRoles(t *testing.T) {
	m := reqManifest(t)
	s := domain.AppSettings{App: "care", Vars: map[string]string{"GREETING": "hi"}, Prompts: map[string]domain.PromptValue{"sign_off": domain.PromptPointer("store:sign_off@stable"), "welcome": domain.PromptPointer("store:welcome")},
		Models: map[string]domain.ModelConfig{"fast": {Model: "x"}}}
	stored := []catalog.PromptSummary{{ID: "welcome", Latest: 1, Tags: map[string]int{"latest": 1}}}
	c := catalog.CheckRevision(nil, m, s, stored, nil)
	assert.Equal(t, map[string]string{"prompt.sign_off": "not_found"}, fieldsOf(c.Blocking))
	assert.Contains(t, c.Blocking[0].Message, "store:sign_off@stable")
	assert.Equal(t, catalog.CodeUnused, fieldsOf(c.Warnings)["model.fast"])
}
