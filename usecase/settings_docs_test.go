package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Settings are three documents (docs/2026-10-10-design-application.md §5): each put
// names the one it writes, and what comes back is the effective settings,
// the three merged defaults, environment, overrides.
func TestPutAppSettings_ThreeDocuments(t *testing.T) {
	e := newEnv(t)
	put := func(kind catalog.SettingsKind, doc string) usecase.PutAppSettingsResult {
		t.Helper()
		res, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: kind, Doc: json.RawMessage(doc)})
		require.NoError(t, err)
		return res
	}
	put(catalog.SettingsDefaults, `{"role":{"user":["customer"]},"app":{"budget":{"session_micros":5}},"var":{"TONE":"plain","GONE":"x"}}`)
	put(catalog.SettingsEnvironment, `{"app":{"model":{"model":"m","api":"chat"}},"var":{"REGION":"eu"}}`)
	res := put(catalog.SettingsOverrides, `{"var":{"TONE":"warm","GONE":null}}`)
	assert.Equal(t, catalog.SettingsOverrides, res.Doc.Kind)
	assert.Equal(t, 1, res.Doc.Version, "the overrides' own version")
	assert.Equal(t, service.Subject, res.Doc.UpdatedBy, "the caller's subject")
	assert.Equal(t, T0, res.Doc.UpdatedAt)
	assert.Equal(t, 3, res.Version, "the effective version is the documents' sum")
	assert.Equal(t, map[string]string{"TONE": "warm", "REGION": "eu"}, res.Vars, "overrides over environment over defaults; null removes")
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, res.Roles)
	require.NotNil(t, res.Model)
	assert.Equal(t, "m", res.Model.Model)

	live, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	assert.Equal(t, res.Vars, live.Vars)

	doc, err := usecase.GetAppSettingsDoc{Coord: e.cat}.Do(as(service), "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.JSONEq(t, `{"role":{"user":["customer"]},"app":{"budget":{"session_micros":5}},"var":{"TONE":"plain","GONE":"x"}}`, string(doc.Doc), "the defaults are untouched")
}

// The defaults may not carry what lives only in the environment: a
// credential, a provider's or a model's configuration, a host name, the
// capabilities. The environment and the overrides accept every field.
func TestPutAppSettings_DefaultsRefuseEnvironmentOnlyFields(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsDefaults,
		Doc: json.RawMessage(`{"role":{"user":["customer"]},"model":{"smart":{"model":"x"}},"http":{"crm":{"url":"https://crm.example","timeout":"5s"}}}`)})
	codes := detailCodesOf(t, err)
	assert.Equal(t, map[string]string{"model.smart": catalog.CodeEnvironmentOnly, "http.crm.url": catalog.CodeEnvironmentOnly}, codes)
	_, err = e.cat.GetAppSettings(context.Background(), "care")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing stored: %v", err)

	for _, kind := range []catalog.SettingsKind{catalog.SettingsEnvironment, catalog.SettingsOverrides} {
		_, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: kind,
			Doc: json.RawMessage(`{"role":{"user":["customer"]},"model":{"smart":{"model":"x"}},"http":{"crm":{"url":"https://crm.example"}}}`)})
		require.NoError(t, err, kind)
	}

	_, err = e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: "live", Doc: json.RawMessage(`{}`)})
	assert.Equal(t, "enum", detailCodesOf(t, err)["kind"])
}

// A document's redacted credential keeps what the stored document of the
// same kind holds there; the GET of a document shows it redacted.
func TestPutAppSettings_RedactedKeepsTheKindsValue(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsEnvironment,
		Doc: json.RawMessage(`{"role":{"user":["customer"]},"app":{"model":{"model":"m","api_key":"sk-original","headers":{"X":"hdr"}}}}`)})
	require.NoError(t, err)
	doc, err := usecase.GetAppSettingsDoc{Coord: e.cat}.Do(as(service), "care", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.JSONEq(t, `{"role":{"user":["customer"]},"app":{"model":{"model":"m","api_key":"[redacted]","headers":{"X":"[redacted]"}}}}`, string(doc.Doc))

	res, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsEnvironment, Doc: doc.Doc, Version: doc.Version})
	require.NoError(t, err)
	assert.Equal(t, "sk-original", res.Model.APIKey, "the round trip keeps the stored credential")
	assert.Equal(t, "hdr", res.Model.Headers["X"])

	_, err = e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsOverrides, Doc: doc.Doc})
	assert.Equal(t, "redacted.nothing_stored", detailCodesOf(t, err)["app.model.api_key"], "another kind's value is not kept")
}

// A deploy carries its defaults: on publish they are written before the
// revision, which snapshots them; a redeploy of the same defaults writes
// nothing; a deploy whose defaults carry an environment-only field is
// refused before anything builds, the path named under defaults.
func TestBuild_PublishWritesTheDefaults(t *testing.T) {
	b := &fakeBuilder{out: okOutput()}
	e, build := buildEnv(t, b)
	defaults := json.RawMessage(`{"role":{"user":["employee","customer"]},"app":{"budget":{"session_micros":7}}}`)
	res, err := build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0", Defaults: defaults})
	require.NoError(t, err)
	require.NotNil(t, res.Published)
	rev, err := e.cat.GetRevision(context.Background(), "care", res.Published.Revision)
	require.NoError(t, err)
	require.NotNil(t, rev.Settings.Budget)
	assert.Equal(t, int64(7), rev.Settings.Budget.SessionMicros, "the revision snapshots the defaults")
	doc, err := e.cat.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.Equal(t, 1, doc.Version)

	again, err := build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0", Defaults: defaults})
	require.NoError(t, err)
	assert.Equal(t, res.Published.Revision, again.Published.Revision, "unchanged defaults: the revision is reused")
	doc, err = e.cat.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.Equal(t, 1, doc.Version, "and no version is written")

	calls := b.calls
	_, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0",
		Defaults: json.RawMessage(`{"app":{"model":{"model":"m"}},"http":{"crm":{"credential":"secret:c"}}}`)})
	codes := detailCodesOf(t, err)
	assert.Equal(t, map[string]string{"defaults.app.model": catalog.CodeEnvironmentOnly, "defaults.http.crm.credential": catalog.CodeEnvironmentOnly}, codes)
	assert.Equal(t, calls, b.calls, "refused before anything builds")

	// a Save (neither release nor publish) never writes them
	_, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Defaults: json.RawMessage(`{"var":{"A":"b"}}`)})
	require.NoError(t, err)
	doc, err = e.cat.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.Equal(t, 1, doc.Version)
}
