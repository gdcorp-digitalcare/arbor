package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The version and contract rules at publish (docs/2026-10-10-design-application.md
// §4): the version is the publisher's, never the node's; a released
// version never changes; within a line (a major, or below 1.0 a minor) the
// contract may not change; -dev.N prereleases are disposable and skip the
// contract rule.

// versionBuild builds manifest+artifact through a Build whose fake builder
// produced them.
func versionBuild(t *testing.T, e *env, manifest, artifact string, cmd usecase.BuildCmd) (usecase.BuildResult, error) {
	t.Helper()
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte(artifact)}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
	cmd.Entry = "app.ts"
	if cmd.Files == nil {
		cmd.Files = map[string]string{}
	}
	cmd.Files["app.ts"] = artifact
	return b.Do(as(employee), cmd)
}

func mustVersion(t *testing.T, e *env, manifest, artifact string, cmd usecase.BuildCmd) usecase.BuildResult {
	t.Helper()
	res, err := versionBuild(t, e, manifest, artifact, cmd)
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	return res
}

// withInput is manifestJSON declaring one more input: a contract change.
func withInput(name string) string {
	return strings.Replace(manifestJSON, `"inputs": {"greeting": {"type": "boolean"}}`, `"inputs": {"greeting": {"type": "boolean"}, "`+name+`": {"type": "string"}}`, 1)
}

func TestBuild_ReleaseNeedsAVersion(t *testing.T) {
	e := newEnv(t)
	for _, cmd := range []usecase.BuildCmd{{Publish: true}, {Release: true}} {
		_, err := versionBuild(t, e, manifestJSON, "js", cmd)
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		assert.Contains(t, domain.As(err).Details, domain.FieldDetail("version", "required", "a release carries the project's version: give one, or a package.json with a version, or publish a dev build"))
	}
	_, err := versionBuild(t, e, manifestJSON, "js", usecase.BuildCmd{Publish: true, Version: "v1.0"})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "version", domain.As(err).Details[0].Field)
	_, err = versionBuild(t, e, manifestJSON, "js", usecase.BuildCmd{Publish: true, Files: map[string]string{"package.json": `{"version":"one"}`}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a package.json version that is not semver: %v", err)

	// a save needs none
	res := mustVersion(t, e, manifestJSON, "js", usecase.BuildCmd{})
	assert.Nil(t, res.Release)
}

func TestBuild_VersionFromTheCommandOrPackageJSON(t *testing.T) {
	e := newEnv(t)
	res := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	assert.Equal(t, "1.0.0", res.Published.Version)
	assert.Equal(t, "1.0.0", res.Release.Version)

	pkg := map[string]string{"package.json": `{"name":"care","version":"1.1.0"}`}
	res = mustVersion(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Files: pkg})
	assert.Equal(t, "1.1.0", res.Published.Version, "package.json's version when the command names none")

	pkg = map[string]string{"package.json": `{"name":"care","version":"1.1.0"}`}
	res = mustVersion(t, e, manifestJSON, "js-3", usecase.BuildCmd{Publish: true, Version: "1.2.0", Files: pkg})
	assert.Equal(t, "1.2.0", res.Published.Version, "the command's version wins")

	// a package.json below the root is not the project's
	_, err := versionBuild(t, e, manifestJSON, "js-4", usecase.BuildCmd{Publish: true, Files: map[string]string{"lib/package.json": `{"version":"9.0.0"}`}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

func TestBuild_DevVersionsCountUpPerBase(t *testing.T) {
	e := newEnv(t)
	res := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Dev: true})
	assert.Equal(t, "0.1.0-dev.1", res.Published.Version, "no version anywhere: 0.1.0's first dev build")
	res = mustVersion(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Dev: true})
	assert.Equal(t, "0.1.0-dev.2", res.Published.Version)
	assert.False(t, res.Published.Reused)
	res = mustVersion(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Dev: true})
	assert.Equal(t, "0.1.0-dev.2", res.Published.Version, "unchanged: the newest dev build is reused")
	assert.True(t, res.Published.Reused)

	res = mustVersion(t, e, withInput("topic"), "js-3", usecase.BuildCmd{Publish: true, Dev: true})
	assert.Equal(t, "0.1.0-dev.3", res.Published.Version, "a dev build skips the contract rule")

	res = mustVersion(t, e, manifestJSON, "js-4", usecase.BuildCmd{Publish: true, Dev: true, Version: "1.2.0"})
	assert.Equal(t, "1.2.0-dev.1", res.Published.Version, "the base is the command's version")
	res = mustVersion(t, e, manifestJSON, "js-5", usecase.BuildCmd{Release: true, Dev: true,
		Files: map[string]string{"package.json": `{"version":"1.2.0"}`}})
	assert.Equal(t, "1.2.0-dev.2", res.Release.Version, "else package.json's")

	_, err := versionBuild(t, e, manifestJSON, "js-6", usecase.BuildCmd{Publish: true, Dev: true, Version: "1.2.0-rc.1"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a dev build's base is a release: %v", err)
}

func TestBuild_AReleasedVersionNeverChanges(t *testing.T) {
	e := newEnv(t)
	first := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	again := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	assert.True(t, again.Published.Reused, "the same sources under the same version reuse the release")
	assert.Equal(t, first.Published.Revision, again.Published.Revision)

	_, err := versionBuild(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	require.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "%v", err)
	de := domain.As(err)
	values := map[string]string{}
	for _, d := range de.Details {
		values[d.Field] = d.Value
	}
	taken, _ := versionDetail(err, "version", "taken")
	assert.Equal(t, "1.0.0", taken.Value)
	assert.Equal(t, first.Hash, values["released_digest"])
	assert.Equal(t, domain.BundleHash([]byte(manifestJSON), []byte("js-2")), values["digest"])

	_, err = versionBuild(t, e, manifestJSON, "js-2", usecase.BuildCmd{Release: true, Version: "1.0.0"})
	assert.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "a release alone obeys it too: %v", err)
	res := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Release: true, Version: "1.0.0"})
	assert.True(t, res.Release.Reused)
}

func TestBuild_TheContractMayNotChangeWithinALine(t *testing.T) {
	e := newEnv(t)
	mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	mustVersion(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Version: "1.1.0"})

	_, err := versionBuild(t, e, withInput("topic"), "js-3", usecase.BuildCmd{Publish: true, Version: "1.2.0"})
	require.True(t, domain.HasCode(err, catalog.CodeContractChanged), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	var lowest, diff string
	for _, d := range domain.As(err).Details {
		switch d.Field {
		case "version":
			lowest = d.Value
		case "diff":
			diff = d.Value
		}
	}
	assert.Equal(t, "2.0.0", lowest, "the lowest version that would be accepted")
	var dd catalog.DeclarationDiff
	require.NoError(t, json.Unmarshal([]byte(diff), &dd), diff)
	assert.Equal(t, []catalog.DeclItem{{Name: "topic", Desc: "string"}}, dd.Inputs.Added, "the declaration diff names the change")
	_, err = e.cat.GetRelease(context.Background(), "care", "1.2.0")
	assert.True(t, domain.HasCode(err, "not_found"), "refused: nothing released")

	_, err = versionBuild(t, e, withInput("topic"), "js-3", usecase.BuildCmd{Release: true, Version: "1.2.0"})
	assert.True(t, domain.HasCode(err, catalog.CodeContractChanged), "a release alone obeys it too: %v", err)

	res := mustVersion(t, e, withInput("topic"), "js-3", usecase.BuildCmd{Publish: true, Version: "2.0.0"})
	assert.Equal(t, "2.0.0", res.Published.Version, "a new line takes any contract")
	mustVersion(t, e, withInput("topic"), "js-4", usecase.BuildCmd{Publish: true, Version: "2.1.0"})
	mustVersion(t, e, manifestJSON, "js-5", usecase.BuildCmd{Publish: true, Version: "1.3.0"})

	// a prerelease of the line is held to it; a dev build is not
	_, err = versionBuild(t, e, withInput("other"), "js-6", usecase.BuildCmd{Publish: true, Version: "2.2.0-rc.1"})
	assert.True(t, domain.HasCode(err, catalog.CodeContractChanged), "%v", err)
	mustVersion(t, e, withInput("other"), "js-6", usecase.BuildCmd{Publish: true, Dev: true, Version: "2.2.0"})
}

func TestBuild_BelowOneTheMinorIsTheLine(t *testing.T) {
	e := newEnv(t)
	mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	_, err := versionBuild(t, e, withInput("topic"), "js-2", usecase.BuildCmd{Publish: true, Version: "0.1.1"})
	require.True(t, domain.HasCode(err, catalog.CodeContractChanged), "%v", err)
	assert.Contains(t, domain.As(err).Details, domain.Detail{Field: "version", Code: "contract_changed",
		Message: "the contract changed since 0.1.0: release it as 0.2.0 or later", Value: "0.2.0"})
	mustVersion(t, e, withInput("topic"), "js-2", usecase.BuildCmd{Publish: true, Version: "0.2.0"})
}

func TestBuild_StoresTheContractHash(t *testing.T) {
	e := newEnv(t)
	res := mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{})
	m, err := domain.ParseManifest(json.RawMessage(manifestJSON))
	require.NoError(t, err)
	want := domain.ContractOf(m).Hash()
	assert.Equal(t, want, res.Build.Contract)
	b, err := e.cat.GetBuild(context.Background(), "care", res.Hash)
	require.NoError(t, err)
	assert.Equal(t, want, b.Contract)
}

func TestDevUnlessVersioned(t *testing.T) {
	assert.True(t, usecase.DevUnlessVersioned(map[string]string{"app.ts": "x"}))
	assert.True(t, usecase.DevUnlessVersioned(map[string]string{"package.json": `{"name":"x"}`}))
	assert.False(t, usecase.DevUnlessVersioned(map[string]string{"package.json": `{"name":"x","version":"0.1.0"}`}))
}

// versionDetail is the detail of err on field with code ("" when absent).
func versionDetail(err error, field, code string) (domain.Detail, bool) {
	for _, d := range domain.As(err).Details {
		if d.Field == field && d.Code == code {
			return d, true
		}
	}
	return domain.Detail{}, false
}

// A taken version names, in the same refusal, the lowest version the next
// release must take (field report 2026-10-28, finding 4): the next patch of
// the line when the contract is unchanged since the line's newest release,
// the next line, with the declaration diff, when it changed.
func TestBuild_ATakenVersionNamesTheNextAcceptable(t *testing.T) {
	e := newEnv(t)
	mustVersion(t, e, manifestJSON, "js-1", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	mustVersion(t, e, manifestJSON, "js-2", usecase.BuildCmd{Publish: true, Version: "0.1.3"})

	_, err := versionBuild(t, e, manifestJSON, "js-3", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	require.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "%v", err)
	next, ok := versionDetail(err, "version", "next")
	require.True(t, ok, "%v", domain.As(err).Details)
	assert.Equal(t, "0.1.4", next.Value, "the contract is unchanged: the next patch of the line's newest release")
	_, ok = versionDetail(err, "diff", "declaration_diff")
	assert.False(t, ok, "no diff when the contract is unchanged")
	taken, ok := versionDetail(err, "version", "taken")
	require.True(t, ok)
	assert.Equal(t, "0.1.0", taken.Value)
	mustVersion(t, e, manifestJSON, "js-3", usecase.BuildCmd{Publish: true, Version: next.Value})

	_, err = versionBuild(t, e, withInput("topic"), "js-4", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	require.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "%v", err)
	next, ok = versionDetail(err, "version", "next")
	require.True(t, ok, "%v", domain.As(err).Details)
	assert.Equal(t, "0.2.0", next.Value, "the contract changed: the next line")
	diff, ok := versionDetail(err, "diff", "declaration_diff")
	require.True(t, ok, "the diff when the contract changed")
	var dd catalog.DeclarationDiff
	require.NoError(t, json.Unmarshal([]byte(diff.Value), &dd), diff.Value)
	assert.Equal(t, []catalog.DeclItem{{Name: "topic", Desc: "string"}}, dd.Inputs.Added)
	mustVersion(t, e, withInput("topic"), "js-4", usecase.BuildCmd{Publish: true, Version: next.Value})

	// the next line already released: its own contract decides
	_, err = versionBuild(t, e, withInput("topic"), "js-5", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	next, _ = versionDetail(err, "version", "next")
	assert.Equal(t, "0.2.1", next.Value, "0.2's contract is the build's: the next patch there")
	_, err = versionBuild(t, e, withInput("other"), "js-6", usecase.BuildCmd{Publish: true, Version: "0.1.0"})
	next, _ = versionDetail(err, "version", "next")
	assert.Equal(t, "0.3.0", next.Value, "neither line's contract: the line after the newest")
	mustVersion(t, e, withInput("other"), "js-6", usecase.BuildCmd{Publish: true, Version: next.Value})
}
