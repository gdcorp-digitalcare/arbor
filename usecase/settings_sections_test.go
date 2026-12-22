package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A put of a settings document checks a component's section with the walk the
// node composed: the environment's binding keys in the environment document,
// an agent's own coding.check in its actor section, never an actor's
// repository nor an unknown section, and never a literal credential; the
// defaults may not carry the section at all (it is the environment's).
func TestPutAppSettingsChecksAComponentsSection(t *testing.T) {
	e := newEnv(t)
	put := e.putSettings
	put.Settings = shippedWalk()
	doc := func(kind catalog.SettingsKind, raw string) usecase.PutAppSettingsCmd {
		return usecase.PutAppSettingsCmd{App: "care", Kind: kind, Doc: json.RawMessage(raw)}
	}
	_, err := put.Do(as(service), doc(catalog.SettingsEnvironment, `{"name":"care","role":{"user":["customer"]},
		"coding":{"repo":{"app":{"url":"/srv/app.git","auth":"secret:gh"}},"check":{"go":"gofmt -l"}},
		"actor":{"coder":{"coding":{"check":{"go":"go vet"}}}}}`))
	require.NoError(t, err)
	got, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	assert.JSONEq(t, `{"check":{"go":"go vet"}}`, string(got.Actors["coder"].Sections["coding"]))
	v, from := shippedWalk().Resolve(&got, "coder", nil, "coding.check.go")
	assert.Equal(t, domain.LevelActor, from)
	assert.JSONEq(t, `"go vet"`, string(v))

	codes := func(err error) map[string]string {
		require.Error(t, err)
		out := map[string]string{}
		for _, d := range domain.As(err).Details {
			out[d.Field] = d.Code
		}
		return out
	}
	assert.Equal(t, map[string]string{"actor.coder.coding.repo.app.url": "scope"},
		codes(func() error {
			_, err := put.Do(as(service), doc(catalog.SettingsOverrides, `{"actor":{"coder":{"coding":{"repo":{"app":{"url":"/x"}}}}}}`))
			return err
		}()))
	assert.Equal(t, map[string]string{"coding.repo.app.auth": "format.secret_ref"},
		codes(func() error {
			_, err := put.Do(as(service), doc(catalog.SettingsOverrides, `{"coding":{"repo":{"app":{"url":"/x","auth":"ghp_literal"}}}}`))
			return err
		}()))
	assert.Equal(t, map[string]string{"codign": "unknown_section"},
		codes(func() error {
			_, err := put.Do(as(service), doc(catalog.SettingsOverrides, `{"codign":{"repo":{}}}`))
			return err
		}()))
	assert.Equal(t, map[string]string{"coding": catalog.CodeEnvironmentOnly, "actor.coder.coding": catalog.CodeEnvironmentOnly},
		codes(func() error {
			_, err := put.Do(as(service), doc(catalog.SettingsDefaults, `{"coding":{"sandbox":"none"},"actor":{"coder":{"coding":{"check":{"go":"x"}}}}}`))
			return err
		}()))
}

// A draft patches an actor's override of a component's key by its flat key,
// as it patches a kernel's; a key the section does not tag actor is refused.
func TestADraftPatchesAnActorsComponentKey(t *testing.T) {
	e := newEnv(t)
	put := e.putSettings
	put.Settings = shippedWalk()
	_, err := put.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsEnvironment,
		Doc: json.RawMessage(`{"name":"care","role":{"user":["customer"]},"coding":{"repo":{"app":{"url":"/srv/app.git"}}}}`)})
	require.NoError(t, err)
	patch := usecase.PatchDraft{Coord: e.cat, Clock: e.clock, Settings: shippedWalk()}
	d, err := patch.Do(as(service), usecase.PatchDraftCmd{App: "care", Overlay: domain.Overlay{"actor.coder.coding.check.go": json.RawMessage(`"go vet"`)}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"check":{"go":"go vet"}}`, string(d.Settings.Actors["coder"].Sections["coding"]))

	_, err = patch.Do(as(service), usecase.PatchDraftCmd{App: "care", Overlay: domain.Overlay{"actor.coder.coding.repo.app.url": json.RawMessage(`"/x"`)}})
	require.Error(t, err)
	assert.Equal(t, "actor.coder.coding.repo.app.url", domain.As(err).Details[0].Field)
	_, err = patch.Do(as(service), usecase.PatchDraftCmd{App: "care", Overlay: domain.Overlay{"codign.repo.app.url": json.RawMessage(`"/x"`)}})
	require.Error(t, err)
	assert.Equal(t, "unknown", domain.As(err).Details[0].Code)
}

// coding.network.connections was removed (2026-11-14) with no special
// handling: a whole document that carries it is refused req.invalid as any
// section with a member its struct has not (format, on the section), live
// or staged; a draft's flat key under it is a key the configuration has not.
func TestASettingsWriteRefusesCodingNetworkConnections(t *testing.T) {
	e := newEnv(t)
	put := e.putSettings
	put.Settings = shippedWalk()
	for _, kind := range []catalog.SettingsKind{catalog.SettingsEnvironment, catalog.SettingsOverrides} {
		_, err := put.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: kind, Doc: json.RawMessage(`{"name":"care","role":{"user":["customer"]},
			"coding":{"repo":{"app":{"url":"/srv/app.git"}},"network":{"allow":["ok.test"],"connections":{"jira.internal":{"connection":"jira","scheme":"http"}}}}}`)})
		require.Error(t, err, kind)
		assert.True(t, domain.HasCode(err, "req.invalid"), kind)
		details := domain.As(err).Details
		require.Len(t, details, 1, kind)
		assert.Equal(t, "coding", details[0].Field, kind)
		assert.Equal(t, "format", details[0].Code, kind)
		assert.Contains(t, details[0].Message, `unknown field "connections"`, kind)
	}
	_, err := put.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsEnvironment,
		Doc: json.RawMessage(`{"name":"care","role":{"user":["customer"]},"coding":{"repo":{"app":{"url":"/srv/app.git"}}}}`)})
	require.NoError(t, err)
	patch := usecase.PatchDraft{Coord: e.cat, Clock: e.clock, Settings: shippedWalk()}
	_, err = patch.Do(as(service), usecase.PatchDraftCmd{App: "care", Overlay: domain.Overlay{"coding.network.connections.jira.internal.connection": json.RawMessage(`"jira"`)}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, domain.Detail{Field: "coding.network.connections.jira.internal.connection", Code: "unknown",
		Message: "the configuration has no key coding.network.connections.jira.internal.connection"}, domain.As(err).Details[0])
}
