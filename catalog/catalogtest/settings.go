package catalogtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// putDoc writes one settings document unconditionally and returns it as
// stored.
func putDoc(t *testing.T, s catalog.Store, app string, kind catalog.SettingsKind, doc string, at time.Time) catalog.SettingsDoc {
	t.Helper()
	d, err := s.PutAppSettingsDoc(context.Background(), catalog.SettingsDoc{App: app, Kind: kind, Doc: json.RawMessage(doc), UpdatedAt: at, UpdatedBy: "op"})
	require.NoError(t, err)
	return d
}

// putSettings writes settings as the app's environment document (what a
// scenario that holds a whole AppSettings means by "the app's settings")
// and returns the effective settings.
func putSettings(t testing.TB, s catalog.Store, in domain.AppSettings) domain.AppSettings {
	t.Helper()
	out, err := catalog.PutSettingsAs(context.Background(), s, catalog.SettingsEnvironment, in)
	require.NoError(t, err)
	return out
}

// testSettingsDocs: each kind is its own document with its own version;
// a put with Version 0 is unconditional, a matching one conditional, a
// stale one conflict.stale_version and changes nothing; the bookkeeping
// keys never reach a document; one kind's put leaves the others alone; the
// stored copy is a snapshot.
func testSettingsDocs(t *testing.T, s catalog.Store) {
	ctx := context.Background()

	for _, k := range catalog.SettingsKinds() {
		_, err := s.GetAppSettingsDoc(ctx, "care", k)
		assert.True(t, domain.HasCode(err, "not_found.app_settings"), "%s: %v", k, err)
	}

	env := putDoc(t, s, "care", catalog.SettingsEnvironment, `{"name":"care","var":{"A":"1"},"version":9,"updated_at":"2020-01-01T00:00:00Z"}`, T0)
	assert.Equal(t, "care", env.App)
	assert.Equal(t, catalog.SettingsEnvironment, env.Kind)
	assert.Equal(t, 1, env.Version, "the first put of a kind is its version 1")
	assert.JSONEq(t, `{"var":{"A":"1"}}`, string(env.Doc), "bookkeeping keys are dropped")
	assert.Equal(t, T0, env.UpdatedAt)
	assert.Equal(t, "op", env.UpdatedBy)

	got, err := s.GetAppSettingsDoc(ctx, "care", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.Equal(t, env.Version, got.Version)
	assert.JSONEq(t, string(env.Doc), string(got.Doc))
	assert.Equal(t, T0, got.UpdatedAt)
	assert.Equal(t, "op", got.UpdatedBy)
	_, err = s.GetAppSettingsDoc(ctx, "care", catalog.SettingsOverrides)
	assert.True(t, domain.HasCode(err, "not_found.app_settings"), "another kind is still absent: %v", err)

	// each kind counts its own versions
	def := putDoc(t, s, "care", catalog.SettingsDefaults, `{"var":{"B":"2"}}`, T0)
	assert.Equal(t, 1, def.Version)
	env = putDoc(t, s, "care", catalog.SettingsEnvironment, `{"var":{"A":"2"}}`, T0.Add(time.Minute))
	assert.Equal(t, 2, env.Version)
	def, err = s.GetAppSettingsDoc(ctx, "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.Equal(t, 1, def.Version, "an environment put leaves the defaults alone")
	assert.JSONEq(t, `{"var":{"B":"2"}}`, string(def.Doc))

	// conditional and stale puts, per document
	ok, err := s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: json.RawMessage(`{"var":{"A":"3"}}`), Version: 2, UpdatedAt: T0})
	require.NoError(t, err)
	assert.Equal(t, 3, ok.Version)
	_, err = s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: json.RawMessage(`{"var":{"A":"lost"}}`), Version: 2, UpdatedAt: T0})
	require.True(t, domain.HasCode(err, domain.CodeStaleVersion), "%v", err)
	assert.False(t, domain.IsRetryable(err), "a stale version is not retryable as is")
	_, err = s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{}`), Version: 1, UpdatedAt: T0})
	assert.True(t, domain.HasCode(err, domain.CodeStaleVersion), "a version on a kind the app lacks is stale: %v", err)
	got, err = s.GetAppSettingsDoc(ctx, "care", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.Equal(t, 3, got.Version)
	assert.JSONEq(t, `{"var":{"A":"3"}}`, string(got.Doc))

	// a document is a JSON object; empty is {}
	_, err = s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`[1]`), UpdatedAt: T0})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	empty := putDoc(t, s, "care", catalog.SettingsOverrides, ``, T0)
	assert.JSONEq(t, `{}`, string(empty.Doc))

	// per app
	_, err = s.GetAppSettingsDoc(ctx, "other", catalog.SettingsEnvironment)
	assert.True(t, domain.HasCode(err, "not_found.app_settings"), "%v", err)

	// a snapshot: the caller's bytes are not the store's
	raw := json.RawMessage(`{"var":{"A":"4"}}`)
	stored, err := s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: raw, UpdatedAt: T0})
	require.NoError(t, err)
	copy(raw, `{"var":{"A":"X"}}`)
	if len(stored.Doc) > 0 {
		stored.Doc[0] = ' '
	}
	got, err = s.GetAppSettingsDoc(ctx, "care", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.JSONEq(t, `{"var":{"A":"4"}}`, string(got.Doc))
}

// testEffectiveSettings: GetAppSettings is the documents merged defaults,
// then environment, then overrides (RFC 7386, null removing a key),
// decoded with App set, Version the sum of the documents' versions and
// UpdatedAt the latest; not_found with no document.
func testEffectiveSettings(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetAppSettings(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.app_settings"), "%v", err)

	putDoc(t, s, "care", catalog.SettingsOverrides, `{"app":{"budget":{"session_micros":7}},"var":{"TONE":"warm","DROP":null}}`, T0.Add(2*time.Minute))
	got, err := s.GetAppSettings(ctx, "care")
	require.NoError(t, err, "overrides alone are settings")
	assert.Equal(t, "care", got.App)
	assert.Equal(t, 1, got.Version)
	assert.Equal(t, map[string]string{"TONE": "warm"}, got.Vars)

	putDoc(t, s, "care", catalog.SettingsDefaults, `{"role":{"user":["customer"]},"app":{"lifetime":{"idle":"30m"},"budget":{"session_micros":1,"soft_pct":70}},"var":{"TONE":"plain","DROP":"x","KEEP":"d"}}`, T0)
	putDoc(t, s, "care", catalog.SettingsEnvironment, `{"app":{"lifetime":null,"model":{"model":"m1"}},"var":{"KEEP":"e"}}`, T0.Add(time.Minute))
	got, err = s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, "care", got.App)
	assert.Equal(t, 3, got.Version, "the sum of the documents' versions")
	assert.Equal(t, T0.Add(2*time.Minute), got.UpdatedAt, "the latest document's time")
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, got.Roles, "from the defaults")
	assert.Equal(t, map[string]string{"TONE": "warm", "KEEP": "e"}, got.Vars, "overrides over environment over defaults; null removes")
	assert.Nil(t, got.Lifetime, "the environment's null removed the defaults' lifetime")
	require.NotNil(t, got.Model)
	assert.Equal(t, "m1", got.Model.Model)
	require.NotNil(t, got.Budget)
	assert.Equal(t, int64(7), got.Budget.SessionMicros, "objects merge key by key")
	assert.Equal(t, 70, got.Budget.SoftPct)

	// every put of any document grows the effective version
	putDoc(t, s, "care", catalog.SettingsDefaults, `{"role":{"user":["employee"]}}`, T0)
	got, err = s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, 4, got.Version)
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, got.Roles)
	assert.Equal(t, map[string]string{"TONE": "warm", "KEEP": "e"}, got.Vars)

	// PutSettingsAs writes what a whole AppSettings sets, nothing more: an
	// absent section stays the lower documents'
	eff, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"KEEP": "f"}, UpdatedAt: T0})
	require.NoError(t, err)
	assert.Equal(t, 5, eff.Version)
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, eff.Roles, "a nil list is not written as null")
	assert.Equal(t, map[string]string{"TONE": "warm", "KEEP": "f"}, eff.Vars)
	assert.Nil(t, eff.Model, "the environment document was replaced whole")

	// the other app is untouched
	_, err = s.GetAppSettings(ctx, "other")
	assert.True(t, domain.HasCode(err, "not_found.app_settings"), "%v", err)
}
