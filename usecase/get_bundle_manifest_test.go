package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func TestGetBundleManifest_LatestResolution(t *testing.T) {
	e := newEnv(t)
	query := usecase.GetBundleManifest{Coord: e.cat}
	e.publishCare(t)      // 0.1.0-dev.1
	e.publishCareAgain(t) // 0.1.0-dev.2, latest now points here

	// No version follows the "latest" label.
	res, err := query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "care", res.App)
	assert.Equal(t, "0.1.0-dev.2", res.Version)
	assert.JSONEq(t, manifestJSON, string(res.Manifest))

	// An explicit version is read as given, latest or not.
	res, err = query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care", Version: "0.1.0-dev.1"})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", res.Version)
	assert.JSONEq(t, manifestJSON, string(res.Manifest))
}

func TestGetBundleManifest_SettingsRedaction(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	settings := careSettings()
	settings.Model = &domain.ModelConfig{Model: "m", APIKey: "sk-secret"}
	_, err := e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)

	query := usecase.GetBundleManifest{Coord: e.cat}
	res, err := query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care", Version: "0.1.0-dev.1"})
	require.NoError(t, err)
	require.NotNil(t, res.Settings)
	require.NotNil(t, res.Settings.Model)
	assert.Empty(t, res.Settings.Model.APIKey, "the api_key never reaches a reader")
	assert.Equal(t, settings.Roles, res.Settings.Roles, "the role map is kept")

	// An app with no settings record carries no settings, not an error.
	e2 := newEnv(t)
	e2.publishManifest(t, manifestV2JSON)
	query2 := usecase.GetBundleManifest{Coord: e2.cat}
	res, err = query2.Do(as(employee), usecase.GetBundleManifestQuery{App: "care"})
	require.NoError(t, err)
	assert.Nil(t, res.Settings, "no settings record means nil, not an empty one")
}

// TestGetBundleManifest_Requirements checks the "Needs" panel's data: what
// manifestV2JSON asks of settings (two vars, one required: TONE has a default) against an app
// with no settings record, and against careSettings, which supplies both.
func TestGetBundleManifest_Requirements(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	query := usecase.GetBundleManifest{Coord: e.cat}

	res, err := query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care"})
	require.NoError(t, err)
	require.Len(t, res.Requirements.Vars, 2)
	byName := map[string]catalog.VarRequirement{}
	for _, v := range res.Requirements.Vars {
		byName[v.Name] = v
	}
	assert.False(t, byName["FRONT_PROMPT"].Satisfied, "required and unset")
	assert.True(t, byName["TONE"].Satisfied, "a default and unset is fine")
	require.Len(t, res.Requirements.Inputs, 3)

	_, err = e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	res, err = query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care"})
	require.NoError(t, err)
	for _, v := range res.Requirements.Vars {
		assert.True(t, v.Satisfied, "var %s: careSettings supplies both", v.Name)
	}
}

func TestGetBundleManifest_NotFound(t *testing.T) {
	e := newEnv(t)
	query := usecase.GetBundleManifest{Coord: e.cat}
	e.publishCare(t) // 0.1.0-dev.1 only

	_, err := query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care", Version: "0.1.0-dev.2"})
	assert.Equal(t, "not_found.release", domain.CodeOf(err), "the version is missing")

	_, err = query.Do(as(employee), usecase.GetBundleManifestQuery{App: "nope"})
	assert.Equal(t, "not_found.label", domain.CodeOf(err), "no latest label for an app that never published")

	_, err = query.Do(as(employee), usecase.GetBundleManifestQuery{})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "app is required, %v", err)

	_, err = query.Do(as(employee), usecase.GetBundleManifestQuery{App: "care", Version: "2"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a version that is not semver is a request error, %v", err)
}
