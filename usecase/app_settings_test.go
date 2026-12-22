package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestPutAppSettings_ValidatesAgainstLatestBundle(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)

	stored, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	assert.Equal(t, 1, stored.Version)
	assert.Equal(t, T0, stored.UpdatedAt, "stamped from the injected clock")
	assert.Empty(t, stored.Warnings, "careSettings satisfies manifestV2JSON")
	got, err := e.cat.GetAppSettings(context.Background(), "care")
	require.NoError(t, err)
	assert.Equal(t, stored.AppSettings, got)

	// A second put bumps the version and the timestamp.
	e.clock.Advance(time.Minute)
	s := careSettings()
	s.Vars["FRONT_PROMPT"] = "Be kind."
	stored, err = e.putSettings.Do(as(employee), envDoc(s))
	require.NoError(t, err)
	assert.Equal(t, 2, stored.Version)
	assert.Equal(t, T0.Add(time.Minute), stored.UpdatedAt)

	// A role map naming a role the bundle does not declare is a hard error.
	s = careSettings()
	s.Roles["admin"] = []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	codes := detailCodesOf(t, err)
	assert.Equal(t, "unknown_role", codes["role.admin"])
	got, err = e.cat.GetAppSettings(context.Background(), "care")
	require.NoError(t, err)
	assert.Equal(t, 2, got.Version, "nothing stored on a validation failure")

	// A required var left out entirely is not refused: the put lands, and
	// the gap comes back as a warning instead (CreateSession is where this
	// would actually bite, with req.invalid.settings).
	s = careSettings()
	delete(s.Vars, "FRONT_PROMPT")
	s.Version = 2
	stored, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	require.Len(t, stored.Warnings, 1)
	assert.Equal(t, "var.FRONT_PROMPT", stored.Warnings[0].Field)
	assert.Equal(t, "required", stored.Warnings[0].Code)
}

func TestPutAppSettings_WithoutBundleChecksShapeOnly(t *testing.T) {
	e := newEnv(t)

	// No bundle yet: the role map may name any role and vars are unchecked,
	// but the shape must hold.
	s := careSettings()
	s.Vars = nil
	stored, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	assert.Equal(t, 1, stored.Version)

	// the document is checked as written...
	s = careSettings()
	s.Roles["Smoke-Signal"] = []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	codes := detailCodesOf(t, err)
	assert.Equal(t, "format.role", codes["role.Smoke-Signal"])
	// ...and the settings it makes with the other documents as a whole:
	// with no document mapping a role to an identity, nobody could open a session
	s = careSettings()
	s.Roles = nil
	_, err = e.putSettings.Do(as(service), envDoc(s))
	codes = detailCodesOf(t, err)
	assert.Equal(t, "required", codes["role"])
}

func TestPutAppSettings_VersionFencing(t *testing.T) {
	e := newEnv(t)
	stored, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)

	s := careSettings()
	s.Version = stored.Version
	stored, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err, "matching version: conditional put lands")
	assert.Equal(t, 2, stored.Version)

	s.Version = 1
	_, err = e.putSettings.Do(as(service), envDoc(s))
	assert.Equal(t, domain.CodeStaleVersion, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
}

func TestAppSettings_Audiences(t *testing.T) {
	e := newEnv(t)

	// who may put and read settings is the route table's (operators);
	// the use cases store and read
	_, err := e.putSettings.Do(as(employee), envDoc(careSettings()))
	require.NoError(t, err, "employee")

	got, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	assert.Equal(t, "care", got.App)
	assert.Equal(t, 1, got.Version)

	_, err = e.getSettings.Do(as(employee), "nope")
	assert.Equal(t, "not_found.app_settings", domain.CodeOf(err))
}

// GET redacts a literal credential the operator typed, but shows a
// reference ("${NAME}" or "secret:<ref>") verbatim: it is not a secret
// (docs/tasks.md §8a).
func TestGetAppSettings_RedactsLiteralsKeepsReferences(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	s.Model = &domain.ModelConfig{
		Model: "m", APIKey: "sk-literal-secret",
		Headers: map[string]string{"Authorization": "Bearer literal-header", "X-Ref": "${SOME_TOKEN}"},
		Fallbacks: []domain.ModelConfig{
			{Model: "fb", API: "chat", APIKey: "secret:fb-ref"},
		},
	}
	_, err := e.putSettings.Do(as(employee), envDoc(s))
	require.NoError(t, err)

	got, err := e.getSettings.Do(as(employee), "care")
	require.NoError(t, err)
	require.NotNil(t, got.Model)
	assert.Empty(t, got.Model.APIKey, "a literal api_key is redacted")
	assert.Equal(t, domain.Redacted, got.Model.Headers["Authorization"], "a literal header is redacted")
	assert.Equal(t, "${SOME_TOKEN}", got.Model.Headers["X-Ref"], "an env reference is not a secret")
	require.Len(t, got.Model.Fallbacks, 1)
	assert.Equal(t, "secret:fb-ref", got.Model.Fallbacks[0].APIKey, "a secret: reference is not a secret")
}

// A PUT that sends domain.Redacted back for a field (the editor's round
// trip of what GET showed it) keeps the value already stored there, at any
// depth of fallbacks; a field actually changed goes through untouched.
func TestPutAppSettings_RedactedFieldsKeepTheStoredValue(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	s.Model = &domain.ModelConfig{
		Model: "m", APIKey: "sk-original", Headers: map[string]string{"Authorization": "Bearer original"},
		Fallbacks: []domain.ModelConfig{{Model: "fb", API: "chat", APIKey: "sk-fb-original"}},
	}
	s.Models = map[string]domain.ModelConfig{"fast": {Model: "role-m", API: "chat", APIKey: "sk-role-original"}}
	stored, err := e.putSettings.Do(as(employee), envDoc(s))
	require.NoError(t, err)

	edit := careSettings()
	edit.Version = stored.Version
	edit.Model = &domain.ModelConfig{
		Model: "m2", APIKey: domain.Redacted, Headers: map[string]string{"Authorization": domain.Redacted},
		Fallbacks: []domain.ModelConfig{{Model: "fb", API: "chat", APIKey: domain.Redacted}},
	}
	edit.Models = map[string]domain.ModelConfig{"fast": {Model: "role-m2", API: "chat", APIKey: domain.Redacted}}
	stored, err = e.putSettings.Do(as(employee), envDoc(edit))
	require.NoError(t, err)
	assert.Equal(t, "m2", stored.Model.Model, "a changed field goes through")
	assert.Equal(t, "sk-original", stored.Model.APIKey, "the redacted api_key keeps what was stored")
	assert.Equal(t, "Bearer original", stored.Model.Headers["Authorization"])
	assert.Equal(t, "sk-fb-original", stored.Model.Fallbacks[0].APIKey)
	assert.Equal(t, "role-m2", stored.Models["fast"].Model)
	assert.Equal(t, "sk-role-original", stored.Models["fast"].APIKey, "a model role's redacted api_key keeps what was stored")

	// Nothing stored yet to keep: a fresh app's redacted field is
	// req.invalid, not silently empty.
	fresh := careSettings()
	fresh.App = "care2"
	fresh.Model = &domain.ModelConfig{Model: "m", APIKey: domain.Redacted}
	_, err = e.putSettings.Do(as(employee), envDoc(fresh))
	codes := detailCodesOf(t, err)
	assert.Equal(t, "redacted.nothing_stored", codes["app.model.api_key"])
}

func detailCodesOf(t *testing.T, err error) map[string]string {
	t.Helper()
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}
