package catalog_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The documents merge by RFC 7386 (§3's examples whose target and patch
// are objects, as documents are): objects key by key, null removes, the
// rest replaces.
func TestMergeSettingsDocs(t *testing.T) {
	for _, tc := range []struct{ target, patch, want string }{
		{`{"a":"b"}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"b"}`, `{"b":"c"}`, `{"a":"b","b":"c"}`},
		{`{"a":"b"}`, `{"a":null}`, `{}`},
		{`{"a":"b","b":"c"}`, `{"a":null}`, `{"b":"c"}`},
		{`{"a":["b"]}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"c"}`, `{"a":["b"]}`, `{"a":["b"]}`},
		{`{"a":{"b":"c"}}`, `{"a":{"b":"d","c":null}}`, `{"a":{"b":"d"}}`},
		{`{"a":[{"b":"c"}]}`, `{"a":[1]}`, `{"a":[1]}`},
		{`{}`, `{"a":{"bb":{"ccc":null}}}`, `{"a":{"bb":{}}}`},
		{``, `{"a":1}`, `{"a":1}`},
		{`{"n":9007199254740993}`, `{}`, `{"n":9007199254740993}`},
	} {
		got, err := catalog.MergeSettingsDocs(json.RawMessage(tc.target), json.RawMessage(tc.patch))
		require.NoError(t, err)
		assert.JSONEq(t, tc.want, string(got), "%s + %s", tc.target, tc.patch)
	}
	none, err := catalog.MergeSettingsDocs()
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(none))
}

// SettingsPatch is the overrides a whole proposed configuration needs over
// the documents below: merged back over them, it says what the proposal
// says, and it holds only the differences.
func TestSettingsPatch(t *testing.T) {
	base := json.RawMessage(`{"role":{"user":["customer"]},"app":{"budget":{"session_micros":5,"soft_pct":80},"lifetime":{"idle":"30m"}},"var":{"A":"1","B":"2"}}`)
	target := domain.AppSettings{App: "care", Version: 4,
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"A": "1", "C": "3"},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 5, SoftPct: 60}, Model: &domain.ModelConfig{Model: "m"}}}
	patch, err := catalog.SettingsPatch(base, target)
	require.NoError(t, err)
	assert.JSONEq(t, `{"app":{"budget":{"soft_pct":60},"lifetime":null,"model":{"model":"m"}},"var":{"B":null,"C":"3"}}`, string(patch))

	merged, err := catalog.MergeSettingsDocs(base, patch)
	require.NoError(t, err)
	var got domain.AppSettings
	require.NoError(t, json.Unmarshal(merged, &got))
	assert.True(t, catalog.SameConfiguration(target, got), "%s", merged)

	same, err := catalog.SettingsPatch(base, func() domain.AppSettings {
		var s domain.AppSettings
		require.NoError(t, json.Unmarshal(base, &s))
		return s
	}())
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(same), "no change, no overrides")
}

// SettingsDocOf writes what a whole AppSettings sets and nothing more: no
// bookkeeping, no null for an absent field.
func TestSettingsDocOf(t *testing.T) {
	doc := catalog.SettingsDocOf(domain.AppSettings{App: "care", Version: 3, Vars: map[string]string{"A": "1"}})
	assert.JSONEq(t, `{"var":{"A":"1"}}`, string(doc))
	assert.True(t, catalog.SameSettingsDoc(json.RawMessage(`{"schedule":{},"var":{"A":"1"}}`), doc))
	assert.False(t, catalog.SameSettingsDoc(json.RawMessage(`{"var":{"A":"2"}}`), doc))
}

// A lifetime that leaves onCrash, maxRetries and retry_wakes at zero (the
// defaults) writes none of them: "onCrash": "" is not in the schema's enum,
// and the configuration editor would flag every Go-built document.
func TestSettingsDocOfOmitsDefaultLifetimeFields(t *testing.T) {
	life := &domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour)}
	doc := catalog.SettingsDocOf(domain.AppSettings{App: "care", Actors: map[string]domain.ActorTuning{"front": {Lifetime: life}}, AppWideSettings: domain.AppWideSettings{Lifetime: life}})
	assert.JSONEq(t, `{"app":{"lifetime":{"max":"2h0m0s"}},"actor":{"front":{"lifetime":{"max":"2h0m0s"}}}}`, string(doc))
}

// A kind is one of three.
func TestParseSettingsKind(t *testing.T) {
	for _, k := range catalog.SettingsKinds() {
		got, err := catalog.ParseSettingsKind(string(k))
		require.NoError(t, err)
		assert.Equal(t, k, got)
	}
	_, err := catalog.ParseSettingsKind("live")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, []catalog.SettingsKind{catalog.SettingsDefaults, catalog.SettingsEnvironment, catalog.SettingsOverrides}, catalog.SettingsKinds(), "in merge order")
}
