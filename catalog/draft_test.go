package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The draft's diff is by flat key against the base: objects by key, a list
// or a prompt's value one leaf; empty and absent are
// the same; the record's bookkeeping is not a change; a credential shows
// as changed but never by value.
func TestDiffConfiguration(t *testing.T) {
	base := domain.AppSettings{App: "care", Version: 3, UpdatedAt: time.Unix(1, 0),
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"TONE": "warm", "GONE": "x"},
		Tools:           map[string]domain.ToolTuning{"lookup": {Description: "Finds an order."}},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Model: "m", APIKey: "sk-old"}}}
	proposed := domain.AppSettings{App: "care", Version: 9, Vars: map[string]string{"TONE": "terse"},
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceAnonymous)}},
		Tools:           map[string]domain.ToolTuning{"lookup": {Description: "Finds one order."}},
		Prompts:         map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@latest")},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Model: "m", APIKey: "sk-new"}, Caps: []domain.Cap{}}}
	got := catalog.DiffConfiguration(nil, base, proposed)
	assert.Equal(t, []catalog.DraftChange{
		{Kind: "configuration", Path: "app.model.api_key", From: domain.Redacted, To: domain.Redacted, Scopes: []string{"env", "actor"}},
		{Kind: "configuration", Path: "prompt.style", From: nil, To: "store:style@latest", Scopes: []string{"app"}},
		{Kind: "configuration", Path: "role.user", From: []any{"customer"}, To: []any{"customer", "anonymous"}, Scopes: []string{"app"}},
		{Kind: "configuration", Path: "tool.lookup.description", From: "Finds an order.", To: "Finds one order.", Scopes: []string{"app"}},
		{Kind: "configuration", Path: "var.GONE", From: "x", To: nil, Scopes: []string{"app"}},
		{Kind: "configuration", Path: "var.TONE", From: "warm", To: "terse", Scopes: []string{"app"}},
	}, got)

	assert.True(t, catalog.SameConfiguration(domain.AppSettings{App: "care", Version: 1}, domain.AppSettings{Version: 2, Vars: map[string]string{}, AppWideSettings: domain.AppWideSettings{Caps: []domain.Cap{}}}),
		"bookkeeping aside, empty is none")
	assert.False(t, catalog.SameConfiguration(base, proposed))
}

func TestDiffLabels(t *testing.T) {
	got := catalog.DiffLabels(map[string]int{"stable": 3, "old": 1}, map[string]int{"stable": 4, "old": catalog.LabelRemove, "same": 2, "absent": catalog.LabelRemove})
	assert.Equal(t, []catalog.DraftChange{
		{Kind: "label", Path: "old", From: 1, To: nil},
		{Kind: "label", Path: "same", From: nil, To: 2},
		{Kind: "label", Path: "stable", From: 3, To: 4},
	}, got, "removing an unset label is no change")
}

// A configuration change in the draft's review names its key's policy: the
// scopes it may be set at and whether a session reads it live.
func TestDiffConfigurationNamesScopeAndLive(t *testing.T) {
	base := domain.AppSettings{App: "a"}
	proposed := domain.AppSettings{App: "a", Vars: map[string]string{"A": "1"},
		Schedules:       map[string]domain.ScheduleSettings{"m": {Spec: "0 7 * * *"}},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Model: "x"}}}
	got := map[string]catalog.DraftChange{}
	for _, c := range catalog.DiffConfiguration(nil, base, proposed) {
		got[c.Path] = c
	}
	assert.Equal(t, []string{"app"}, got["var.A"].Scopes)
	assert.False(t, got["var.A"].Live)
	assert.Equal(t, []string{"env"}, got["schedule.m.spec"].Scopes)
	assert.True(t, got["schedule.m.spec"].Live)
	assert.Equal(t, []string{"env", "actor"}, got["app.model.model"].Scopes)
}

// An app with no draft is not_found.draft (exit 4 on the CLI, a 404 at the
// edge), and its reason says what that means and what makes one: a caller
// reviewing a draft that is not there learns that nothing is staged, not
// only that something was not found.
func TestDraftNotFoundSaysNothingIsStaged(t *testing.T) {
	err := catalog.DraftNotFound("support-desk")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
	reason := domain.As(err).Reason
	assert.Contains(t, reason, "support-desk has no draft: nothing is staged")
	assert.Contains(t, reason, "arbor settings set")
}
