package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Builds, releases, revisions (model.md §6), stages ii and iii: Save,
// Release, the operator's strict "Publish revision", and the reads behind
// the editor's builds rail and the app page.

func buildOf(e *env, t *testing.T, manifest, artifact string) usecase.Build {
	return usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte(artifact)}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
}

var oneFile = map[string]string{"app.ts": "export default 1;"}

// Save is a build row and nothing else: no release, no revision, no
// label. Saving the same program again is the same build ("unchanged").
func TestBuild_SaveStoresABuildRowOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	res, err := buildOf(e, t, manifestV2JSON, "js-1").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile})
	require.NoError(t, err)
	require.True(t, res.OK)
	require.NotNil(t, res.Build)
	assert.Equal(t, usecase.StoredBuild{Digest: res.Hash, Contract: res.Build.Contract, Reused: false}, *res.Build)
	assert.NotEmpty(t, res.Build.Contract, "the build's contract hash")
	assert.Nil(t, res.Release)
	assert.Nil(t, res.Published)
	b, err := e.cat.GetBuild(ctx, "care", res.Hash)
	require.NoError(t, err)
	require.NotNil(t, b.Source, "the build keeps the files it was built from")
	assert.Equal(t, "emp-1", b.CreatedBy)
	rels, err := e.cat.ListReleases(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, rels, "a save releases nothing")
	_, err = e.cat.GetLabel(ctx, "care", "latest")
	assert.True(t, domain.HasCode(err, "not_found"), "a save moves no label")

	e.clock.Advance(time.Minute)
	again, err := buildOf(e, t, manifestV2JSON, "js-1").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default  1;"}})
	require.NoError(t, err)
	assert.Equal(t, usecase.StoredBuild{Digest: res.Hash, Contract: res.Build.Contract, Reused: true}, *again.Build, "the same program: unchanged")
	builds, err := e.cat.ListBuilds(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, builds, 1)
}

// Release tags the build with the publisher's version and its note, and
// moves nothing. Releasing the build under the version that already tags
// it mints nothing.
func TestBuild_ReleaseTagsTheBuild(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	res, err := buildOf(e, t, manifestV2JSON, "js-1").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "1.0.0", Note: "first cut"})
	require.NoError(t, err)
	require.NotNil(t, res.Release)
	assert.Equal(t, usecase.ReleasedBuild{Version: "1.0.0", Contract: res.Build.Contract, Note: "first cut"}, *res.Release)
	assert.NotEmpty(t, res.Build.Contract)
	assert.Nil(t, res.Published, "a release is not a publish")
	rel, err := e.cat.GetRelease(ctx, "care", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, res.Hash, rel.Digest)
	assert.Equal(t, "emp-1", rel.CreatedBy)
	revs, err := e.cat.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, revs, "no revision")
	_, err = e.cat.GetLabel(ctx, "care", "latest")
	assert.True(t, domain.HasCode(err, "not_found"), "no label")

	res, err = buildOf(e, t, manifestV2JSON, "js-1").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "1.0.0", Note: "again"})
	require.NoError(t, err)
	assert.Equal(t, usecase.ReleasedBuild{Version: "1.0.0", Contract: res.Build.Contract, Note: "first cut", Reused: true}, *res.Release)

	res, err = buildOf(e, t, manifestV2JSON, "js-2").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "1.1.0"})
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", res.Release.Version)

	_, err = buildOf(e, t, manifestV2JSON, "js-3").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "1.2.0", Note: strings.Repeat("n", usecase.MaxReleaseNote+1)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	// the one-shot keeps its shape and reports the build and release too
	pub, err := buildOf(e, t, manifestV2JSON, "js-2").Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Publish: true, Version: "1.1.0"})
	require.NoError(t, err)
	require.NotNil(t, pub.Published)
	assert.True(t, pub.Build.Reused)
	assert.Equal(t, "1.1.0", pub.Release.Version, "the one-shot under the version that tags this build reuses it")
	assert.True(t, pub.Release.Reused)
}

// The operator's publish: missing blocks with one detail per item, unused
// warns, the label is the operator's choice (none: no label moves).
func TestPublishRevision_StrictBlocksMissingAndWarnsUnused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pub := usecase.PublishRevision{Coord: e.cat, Clock: e.clock}
	_, err := buildOf(e, t, manifestV2JSON, "js-1").Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "1.0.0"})
	require.NoError(t, err)

	_, err = pub.Do(as(employee), usecase.PublishRevisionCmd{App: "care", Release: "1.0.0", Strict: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	de := domain.As(err)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "var.FRONT_PROMPT", de.Details[0].Field)
	revs, _ := e.cat.ListRevisions(ctx, "care")
	assert.Empty(t, revs, "a blocked publish writes nothing")

	s := careSettings()
	s.Vars["OLD"] = "x"
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	res, err := pub.Do(as(employee), usecase.PublishRevisionCmd{App: "care", Release: "1.0.0", Strict: true, NoLabel: true})
	require.NoError(t, err)
	assert.False(t, res.Moved)
	assert.Equal(t, 1, res.Revision.Number)
	assert.Equal(t, 1, res.Revision.SettingsVersion)
	require.Len(t, res.Warnings, 1)
	assert.Equal(t, domain.Detail{Field: "var.OLD", Code: catalog.CodeUnused, Message: `var "OLD" is set but the release declares no such var`}, res.Warnings[0])
	assert.Equal(t, res.Warnings, res.Revision.Requirements, "the revision records what it warned")
	_, err = e.cat.GetLabel(ctx, "care", "latest")
	assert.True(t, domain.HasCode(err, "not_found"), "label \"\": no label moves")

	res, err = pub.Do(as(employee), usecase.PublishRevisionCmd{App: "care", Release: "1.0.0", Strict: true})
	require.NoError(t, err)
	assert.True(t, res.Moved)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0, By: "emp-1"}, res.Label)
}

func TestReleaseAndRevisionReads(t *testing.T) {
	e := newEnv(t)
	ctx := as(employee)
	_, err := buildOf(e, t, manifestV2JSON, "js-0").Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: oneFile}) // a save, never released
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	e.publishManifest(t, manifestV2JSON) // 0.1.0-dev.1 r1 (no settings yet), latest
	e.putCare(t, careSettings())         // r2 = (0.1.0-dev.1, s1)
	e.clock.Advance(time.Minute)
	v2 := strings.Replace(manifestV2JSON, `"TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}`, `"TENANT": {"type": "string", "required": true}`, 1)
	_, err = buildOf(e, t, v2, "js-2").Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "0.2.0", Note: "tenants"})
	require.NoError(t, err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)

	builds, err := usecase.ListBuilds{Coord: e.cat}.Do(ctx, "care")
	require.NoError(t, err)
	require.Len(t, builds, 3)
	assert.Equal(t, []string{"0.2.0"}, builds[0].Releases, "newest first")
	assert.Equal(t, []string{"0.1.0-dev.1"}, builds[1].Releases)
	assert.Equal(t, []string{}, builds[2].Releases, "the save no release tags")
	assert.NotEmpty(t, builds[0].Contract, "a build carries its contract hash")

	rels, err := usecase.ListReleases{Coord: e.cat}.Do(ctx, "care")
	require.NoError(t, err)
	require.Len(t, rels, 2)
	assert.Equal(t, "0.2.0", rels[0].Version, "highest version first")
	assert.Equal(t, "tenants", rels[0].Note)
	assert.Equal(t, []int{}, rels[0].Revisions)
	assert.Equal(t, &usecase.CheckCounts{Blocking: 1, Warnings: 1}, rels[0].Check, "TENANT is missing; TONE is now unused")
	assert.Equal(t, []int{1, 2}, rels[1].Revisions)
	assert.Equal(t, []string{"latest"}, rels[1].Labels)
	assert.Equal(t, &usecase.CheckCounts{}, rels[1].Check)

	rel, err := usecase.GetRelease{Coord: e.cat}.Do(ctx, "care", "0.2.0")
	require.NoError(t, err)
	assert.Equal(t, 1, rel.SettingsVersion)
	assert.Equal(t, "var.TENANT", rel.Check.Blocking[0].Field)
	assert.Equal(t, "var.TONE", rel.Check.Warnings[0].Field)
	assert.NotEmpty(t, rel.Requirements.Vars)
	latest, err := usecase.GetRelease{Coord: e.cat}.Do(ctx, "care", "")
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", latest.Version, "no version is the release latest runs")
	_, err = usecase.GetRelease{Coord: e.cat}.Do(ctx, "care", "9.0.0")
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)

	diff, err := usecase.DiffReleases{Coord: e.cat}.Do(ctx, "care", "0.2.0", nil)
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", diff.From, "from the release latest runs")
	assert.Equal(t, []catalog.DeclItem{{Name: "TENANT", Desc: "string, required", NeedsSettings: true}}, diff.Diff.Vars.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "TONE", Desc: `string, one of warm|terse, default "warm"`}}, diff.Diff.Vars.Removed)
	nothing := ""
	all, err := usecase.DiffReleases{Coord: e.cat}.Do(ctx, "care", "0.2.0", &nothing)
	require.NoError(t, err)
	assert.Len(t, all.Diff.Vars.Added, 2, "from nothing: everything is added")

	revs, err := usecase.ListRevisions{Coord: e.coord, Catalog: e.cat}.Do(ctx, "care")
	require.NoError(t, err)
	require.Len(t, revs, 2)
	assert.Equal(t, 2, revs[0].Number)
	require.Len(t, revs[0].Labels, 1)
	assert.Equal(t, "latest", revs[0].Labels[0].Label)
	assert.Equal(t, 2, revs[0].Labels[0].Revision)
	assert.Equal(t, 1, revs[0].SessionsRunning)
	assert.Equal(t, []catalog.Label{}, revs[1].Labels)
	one, err := usecase.GetRevision{Coord: e.coord, Catalog: e.cat}.Do(ctx, "care", 2)
	require.NoError(t, err)
	assert.Equal(t, "Be brief.", one.Revision.Settings.Vars["FRONT_PROMPT"])
	_, err = usecase.GetRevision{Coord: e.coord, Catalog: e.cat}.Do(ctx, "care", 7)
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
}
