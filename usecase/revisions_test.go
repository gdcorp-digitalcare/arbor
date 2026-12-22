package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Builds, releases, revisions (model.md §6, stage i): the use-case contract.

// v2Inputs satisfies manifestV2JSON's declared inputs.
var v2Inputs = json.RawMessage(`{"customer_id": "c-1"}`)

func pinnedVars(t *testing.T, s domain.Session) map[string]string {
	t.Helper()
	var p domain.SessionParams
	require.NoError(t, json.Unmarshal(s.Params, &p))
	return p.Vars
}

// A session runs what was published: the revision's release and its
// settings snapshot, never the live settings row. A settings put changes
// nothing for new sessions until a revision of it is published; rolling
// latest back to an older revision restores that revision's settings
// with its code. (Contract change: before stage i a session read the live
// settings at creation.)
func TestCreateSession_RunsTheRevisionsSettingsNotTheLiveRow(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings()) // put, then revise: r2 = (v1, settings v1)

	first, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", first.Session.Release, "the revision's release")
	assert.Equal(t, 2, first.Session.Revision)
	assert.Equal(t, "Be brief.", pinnedVars(t, first.Session)["FRONT_PROMPT"])

	// A put alone: new sessions keep the published snapshot.
	s := careSettings()
	s.Vars["FRONT_PROMPT"] = "Be thorough."
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	second, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, 2, second.Session.Revision)
	assert.Equal(t, "Be brief.", pinnedVars(t, second.Session)["FRONT_PROMPT"], "a settings put is not a publish")

	// Published: new sessions take it.
	e.revise(t, "care")
	third, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, 3, third.Session.Revision)
	assert.Equal(t, "0.1.0-dev.1", third.Session.Release, "the same release")
	assert.Equal(t, "Be thorough.", pinnedVars(t, third.Session)["FRONT_PROMPT"])

	// Rolled back: the older revision's settings come back with it.
	_, err = usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "latest", Revision: 2})
	require.NoError(t, err)
	fourth, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, 2, fourth.Session.Revision)
	assert.Equal(t, "Be brief.", pinnedVars(t, fourth.Session)["FRONT_PROMPT"])

	// A revision published before any settings record runs on the defaults
	// (employees only), whatever was put since.
	_, err = usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "latest", Revision: 1})
	require.NoError(t, err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "r1 has no settings: the app is the operators' only: %v", err)
}

func mustAgent(t *testing.T, e *env, id string) domain.Agent {
	t.Helper()
	a, err := e.coord.GetAgent(context.Background(), id)
	require.NoError(t, err)
	return a
}

// Publishing unchanged sources after a settings put reuses the build and
// the release and mints a revision with the new settings (the next publish
// picks up settings until stage iii publishes revisions on their own);
// publishing again with nothing changed mints nothing.
func TestBuild_PublishPicksUpChangedSettings(t *testing.T) {
	e := newEnv(t)
	first := publishBuild(t, e, service, manifestJSON, "js-1", "")
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "0.1.0-dev.1", Revision: 1, Label: "latest"}, first)

	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	second := publishBuild(t, e, service, manifestJSON, "js-1", "")
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "0.1.0-dev.1", Revision: 2, Label: "latest", Reused: true}, second)
	rev, err := e.cat.GetRevision(context.Background(), "care", 2)
	require.NoError(t, err)
	assert.Equal(t, 1, rev.SettingsVersion)
	assert.Equal(t, "Be brief.", rev.Settings.Vars["FRONT_PROMPT"])
	assert.Equal(t, "svc-1", rev.CreatedBy)
	assert.True(t, rev.CreatedAt.Equal(T0.Add(time.Minute)))

	third := publishBuild(t, e, service, manifestJSON, "js-1", "")
	assert.Equal(t, second, third, "nothing changed: nothing minted")

	// New code with the same settings: a new release and a new revision.
	fourth := publishBuild(t, e, service, manifestJSON, "js-2", "")
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "0.1.0-dev.2", Revision: 3, Label: "latest"}, fourth)
	rel, err := e.cat.GetRelease(context.Background(), "care", "0.1.0-dev.2")
	require.NoError(t, err)
	assert.Equal(t, domain.BundleHash(json.RawMessage(manifestJSON), []byte("js-2")), rel.Digest)
	assert.Equal(t, "svc-1", rel.CreatedBy)
	builds, err := e.cat.ListBuilds(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, builds, 2, "one build per digest")
}

// PublishRevision: operators only; the release latest runs by default;
// requirements are recorded as warnings and never block; the same release
// with the same settings is latest's own revision again.
func TestPublishRevision(t *testing.T) {
	e := newEnv(t)
	pub := usecase.PublishRevision{Coord: e.cat, Clock: e.clock}

	_, err := pub.Do(as(service), usecase.PublishRevisionCmd{App: "care"})
	assert.True(t, domain.HasCode(err, "not_found.app"), "nothing published yet: %v", err)
	_, err = pub.Do(as(service), usecase.PublishRevisionCmd{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = pub.Do(as(service), usecase.PublishRevisionCmd{App: "care", Label: "r2"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a revision's name is no label: %v", err)

	e.publishManifest(t, manifestV2JSON)
	res, err := pub.Do(as(service), usecase.PublishRevisionCmd{App: "care"})
	require.NoError(t, err)
	assert.True(t, res.Reused, "no settings changed since the publish: latest's own revision")
	assert.Equal(t, 1, res.Revision.Number)

	s := careSettings()
	delete(s.Vars, "FRONT_PROMPT")
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	res, err = pub.Do(as(employee), usecase.PublishRevisionCmd{App: "care", Label: "canary", Note: "no front prompt"})
	require.NoError(t, err)
	assert.False(t, res.Reused)
	assert.Equal(t, 2, res.Revision.Number)
	assert.Equal(t, "no front prompt", res.Revision.Note, "the publisher's note is recorded")
	assert.Equal(t, "0.1.0-dev.1", res.Revision.ReleaseVersion)
	assert.Equal(t, "emp-1", res.Revision.CreatedBy)
	assert.Equal(t, catalog.Label{App: "care", Label: "canary", Revision: 2, UpdatedAt: T0, By: "emp-1"}, res.Label)
	var fields []string
	for _, d := range res.Revision.Requirements {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "var.FRONT_PROMPT", "a missing var is recorded, not refused")
	p, err := e.cat.GetLabel(context.Background(), "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 1, p.Revision, "only the named label moves")

	_, err = pub.Do(as(service), usecase.PublishRevisionCmd{App: "care", Release: "9.0.0"})
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
}

// Labels name revisions, and revision numbers part from release numbers
// once a revision only changes settings: what reads "latest" as code (the
// manifest and source routes, the settings validation, the app listing)
// follows the revision to its release.
func TestLatestFollowsTheRevisionToItsRelease(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON) // v1 r1
	e.putCare(t, careSettings())         // r2 over v1
	e.clock.Advance(time.Minute)
	e.publishManifest(t, manifestV2JSON+"\n") // v2 r3
	ctx := context.Background()
	require.NoError(t, e.cat.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0}))

	m, err := usecase.GetBundleManifest{Coord: e.cat}.Do(as(employee), usecase.GetBundleManifestQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", m.Version, "latest's revision r2 runs v1")

	apps, err := usecase.ListApps{Coord: e.coord, Catalog: e.cat}.Do(as(employee))
	require.NoError(t, err)
	require.Len(t, apps, 1)
	assert.Equal(t, "0.1.0-dev.1", apps[0].LatestVersion)
	require.Len(t, apps[0].Versions, 2)
	assert.Equal(t, []string{"latest"}, apps[0].Versions[0].Labels, "the label shows on the release its revision runs")
	assert.Empty(t, apps[0].Versions[1].Labels)
}
