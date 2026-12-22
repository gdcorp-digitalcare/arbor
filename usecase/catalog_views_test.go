package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const viewManifest = `{"app":"care","roots":["front"],"agents":{"front":{"instructions":"hi"}},
  "vars":{"TONE":{"type":"string","default":"warm"}},"imports":["arbor:http"],"uses":{"memory":{}}}`

// putEnv writes the app's environment document.
func putEnv(t *testing.T, cat catalog.Store, doc string) {
	t.Helper()
	cur, err := cat.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsEnvironment)
	v := 0
	if err == nil {
		v = cur.Version
	}
	_, err = cat.PutAppSettingsDoc(context.Background(), catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: json.RawMessage(doc), Version: v})
	require.NoError(t, err)
}

func viewNode(nodes []catalog.ConfigNode, key string) *catalog.ConfigNode {
	for i := range nodes {
		if nodes[i].Key == key {
			return &nodes[i]
		}
		if n := viewNode(nodes[i].Fields, key); n != nil {
			return n
		}
	}
	return nil
}

// A revision's configuration view: the tree over its pinned settings, and
// the keys that differ from the revision before it.
func TestConfigurationView_RevisionTreeAndDiff(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	putEnv(t, cat, `{"var":{"TONE":"terse","A":"1"},"model":{"fast":{"model":"m","api_key":"sk-live"}}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("a"))
	putEnv(t, cat, `{"var":{"TONE":"warm","B":"2"},"model":{"fast":{"model":"m","api_key":"sk-other"}}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("b"))
	view := usecase.NewReadConfigurationView(cat)

	got, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care", Revision: 2})
	require.NoError(t, err)
	require.NotNil(t, got.Revision)
	assert.Equal(t, 2, *got.Revision)
	assert.Equal(t, "2.0.0", got.Release)
	require.NotNil(t, got.Previous)
	assert.Equal(t, 1, *got.Previous)
	tone := viewNode(got.Fields, "var.TONE")
	require.NotNil(t, tone)
	assert.JSONEq(t, `"warm"`, string(tone.Default))
	assert.JSONEq(t, `"warm"`, string(tone.Override))
	key := viewNode(got.Fields, "model.fast.api_key")
	require.NotNil(t, key)
	assert.JSONEq(t, `null`, string(key.Override), "a literal model key is never shown (domain.RedactSettings clears it)")
	assert.Equal(t, []catalog.ConfigChange{
		{Key: "model.fast.api_key", Change: catalog.ChangeChanged, From: domain.Redacted, To: domain.Redacted},
		{Key: "var.A", Change: catalog.ChangeRemoved, From: "1", To: nil},
		{Key: "var.B", Change: catalog.ChangeAdded, From: nil, To: "2"},
		{Key: "var.TONE", Change: catalog.ChangeChanged, From: "terse", To: "warm"},
	}, got.Diff, "a changed credential is a change, shown redacted")

	first, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care", Revision: 1})
	require.NoError(t, err)
	assert.Nil(t, first.Previous)
	assert.NotEmpty(t, first.Diff, "the first revision's keys are all added")
	for _, c := range first.Diff {
		assert.Equal(t, catalog.ChangeAdded, c.Change, c.Key)
	}

	latest, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 2, *latest.Revision, "no revision named: the latest label's")

	_, err = view.Do(ctx, usecase.ConfigurationQuery{App: "care", Revision: 9})
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
	_, err = view.Do(ctx, usecase.ConfigurationQuery{App: "care", Revision: 1, Draft: true})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// The draft's configuration view: the live configuration's tree with
// pending beside effective on what the draft changes, and the draft's diff
// against the live configuration.
func TestConfigurationView_Draft(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	putEnv(t, cat, `{"var":{"TONE":"terse"}}`)
	rev := catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("a"))
	view := usecase.NewReadConfigurationView(cat)
	_, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care", Draft: true})
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)

	live, err := cat.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	_, err = cat.PutDraft(ctx, catalog.Draft{App: "care", BaseSettings: live.Version, BaseRevision: rev.Number,
		Settings: domain.AppSettings{App: "care", Vars: map[string]string{"TONE": "warm", "NEW": "x"}}, Note: "n"})
	require.NoError(t, err)

	got, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care", Draft: true})
	require.NoError(t, err)
	assert.Nil(t, got.Revision)
	require.NotNil(t, got.Draft)
	assert.Equal(t, usecase.DraftHead{Version: 1, BaseRevision: 1, Note: "n"}, *got.Draft)
	assert.Equal(t, "1.0.0", got.Release, "the base revision's release")
	tone := viewNode(got.Fields, "var.TONE")
	require.NotNil(t, tone)
	assert.True(t, tone.Changed)
	assert.JSONEq(t, `"terse"`, string(tone.Effective))
	assert.JSONEq(t, `"warm"`, string(tone.Pending))
	assert.Equal(t, []catalog.ConfigChange{
		{Key: "var.NEW", Change: catalog.ChangeAdded, From: nil, To: "x"},
		{Key: "var.TONE", Change: catalog.ChangeChanged, From: "terse", To: "warm"},
	}, got.Diff)
}

// Drift: a put of the environment document changes the live configuration
// without minting a revision; the drift view names each key that differs
// from what latest pinned, and whether a publish is pending.
func TestDriftView(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	view := usecase.NewReadDriftView(cat)

	none, err := view.Do(ctx, "care")
	require.NoError(t, err)
	assert.Nil(t, none.Revision, "no latest label")
	assert.False(t, none.PublishPending)
	assert.Empty(t, none.Keys)

	putEnv(t, cat, `{"var":{"TONE":"terse"}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("a"))
	clean, err := view.Do(ctx, "care")
	require.NoError(t, err)
	require.NotNil(t, clean.Revision)
	assert.Equal(t, 1, *clean.Revision)
	assert.Empty(t, clean.Keys)
	assert.False(t, clean.Drifted)
	assert.False(t, clean.PublishPending)

	putEnv(t, cat, `{"var":{"TONE":"warm","NEW":"x"}}`)
	got, err := view.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, []catalog.ConfigChange{
		{Key: "var.NEW", Change: catalog.ChangeAdded, From: nil, To: "x"},
		{Key: "var.TONE", Change: catalog.ChangeChanged, From: "terse", To: "warm"},
	}, got.Keys)
	assert.True(t, got.Drifted)
	assert.True(t, got.PublishPending)
	assert.False(t, got.Draft)
	assert.Equal(t, 1, got.PinnedSettingsVersion)
	assert.Equal(t, 2, got.SettingsVersion)

	live, err := cat.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	_, err = cat.PutDraft(ctx, catalog.Draft{App: "care", BaseSettings: live.Version, BaseRevision: 1, Settings: live})
	require.NoError(t, err)
	got, err = view.Do(ctx, "care")
	require.NoError(t, err)
	assert.True(t, got.Draft)
}

// A release's capabilities against the live configuration, and a
// revision's against what it pinned.
func TestCapabilitiesView(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	putEnv(t, cat, `{"capability":{"arbor:http":false}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("a"))
	putEnv(t, cat, `{"capability":{"arbor:http":true}}`)
	view := usecase.NewReadCapabilitiesView(cat, func() []string { return []string{"arbor:http"} })

	live, err := view.Do(ctx, usecase.CapabilitiesQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", live.Release, "none named: the latest label's")
	assert.Equal(t, usecase.AgainstLive, live.Against)
	assert.Nil(t, live.Revision)
	require.Len(t, live.Capabilities, 2)
	assert.Equal(t, "arbor:http", live.Capabilities[0].Name)
	assert.Equal(t, catalog.CapabilityGranted, live.Capabilities[0].State)
	assert.Equal(t, "arbor:memory", live.Capabilities[1].Name)
	assert.Equal(t, catalog.CapabilityAbsent, live.Capabilities[1].Check, "the node has no memory module")

	pinned, err := view.Do(ctx, usecase.CapabilitiesQuery{App: "care", Revision: 1})
	require.NoError(t, err)
	assert.Equal(t, usecase.AgainstRevision, pinned.Against)
	assert.Equal(t, 1, *pinned.Revision)
	assert.Equal(t, catalog.CapabilityRefused, pinned.Capabilities[0].State, "what r1 pinned")

	_, err = view.Do(ctx, usecase.CapabilitiesQuery{App: "care", Release: "1.0.0", Revision: 1})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = view.Do(ctx, usecase.CapabilitiesQuery{App: "care", Release: "9.0.0"})
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
}

// releaseWithSources stores a build of files and tags it version; with a
// revision, publishes it and moves latest to it.
func releaseWithSources(t *testing.T, cat catalog.Store, version string, files map[string]string, revision bool) {
	t.Helper()
	ctx := context.Background()
	art := []byte(version)
	digest := domain.BundleHash(json.RawMessage(viewManifest), art)
	var src *catalog.Source
	if files != nil {
		src = &catalog.Source{Entry: "app.ts", Files: files}
	}
	_, _, err := cat.PutBuild(ctx, catalog.Build{App: "care", Digest: digest, Manifest: json.RawMessage(viewManifest), Artifact: art, Source: src})
	require.NoError(t, err)
	_, err = cat.CreateRelease(ctx, catalog.Release{App: "care", Version: version, Digest: digest})
	require.NoError(t, err)
	if revision {
		rev, err := cat.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: version, Settings: domain.AppSettings{App: "care"}})
		require.NoError(t, err)
		require.NoError(t, cat.PutLabel(ctx, catalog.Label{App: "care", Label: catalog.LabelLatest, Revision: rev.Number}))
	}
}

// The releases view: each release with the revisions pinning it, and
// unpublished when none does.
func TestReleasesView(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	releaseWithSources(t, cat, "1.0.0", nil, true)
	releaseWithSources(t, cat, "1.1.0", nil, false)
	got, err := usecase.NewReadReleasesView(cat, nil).Do(ctx, "care")
	require.NoError(t, err)
	require.Len(t, got.Releases, 2)
	assert.Equal(t, "1.1.0", got.Releases[0].Version, "highest first")
	assert.True(t, got.Releases[0].Unpublished)
	assert.Equal(t, []int{}, got.Releases[0].Revisions)
	assert.False(t, got.Releases[1].Unpublished)
	assert.Equal(t, []int{1}, got.Releases[1].Revisions)
	assert.Equal(t, []string{"latest"}, got.Releases[1].Labels)
}

// The release tree view: a release's sources by directory.
func TestReleaseTreeView(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	releaseWithSources(t, cat, "1.0.0", map[string]string{"app.ts": "abc", "prompts/a.md": "hi"}, true)
	releaseWithSources(t, cat, "1.1.0", nil, false)
	view := usecase.NewReadReleaseTreeView(cat)
	got, err := view.Do(ctx, "care", "")
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", got.Release, "none named: the latest label's")
	assert.Equal(t, "app.ts", got.Entry)
	assert.Equal(t, 2, got.Files)
	assert.Equal(t, 5, got.Size)
	require.Len(t, got.Tree, 2)
	assert.Equal(t, "prompts", got.Tree[0].Name)
	_, err = view.Do(ctx, "care", "1.1.0")
	assert.True(t, domain.HasCode(err, "not_found.source"), "%v", err)
}

// The release diff view: the file diff against the release before it by
// semver (or the one named, or nothing), beside the declaration diff.
func TestReleaseDiffView(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	releaseWithSources(t, cat, "1.0.0", map[string]string{"app.ts": "a\n", "old.md": "x\n"}, false)
	releaseWithSources(t, cat, "1.2.0", map[string]string{"app.ts": "b\n", "new.ts": "y\n"}, true)
	releaseWithSources(t, cat, "1.1.0", nil, false)
	view := usecase.NewReadReleaseDiffView(cat)

	got, err := view.Do(ctx, usecase.ReleaseDiffQuery{App: "care", Release: "1.2.0"})
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", got.From, "the release before by semver, not by creation")
	assert.False(t, got.FromSources)
	assert.True(t, got.ToSources)
	require.Len(t, got.Files, 2, "1.1.0 kept no sources: every file is added")

	v1 := "1.0.0"
	got, err = view.Do(ctx, usecase.ReleaseDiffQuery{App: "care", From: &v1})
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", got.To, "none named: the latest label's")
	assert.Equal(t, []catalog.FileChange{
		{Path: "app.ts", Change: catalog.ChangeChanged, Diff: "--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-a\n+b\n"},
		{Path: "new.ts", Change: catalog.ChangeAdded, Diff: "--- /dev/null\n+++ b/new.ts\n@@ -0,0 +1 @@\n+y\n"},
		{Path: "old.md", Change: catalog.ChangeRemoved, Diff: "--- a/old.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n"},
	}, got.Files)
	assert.True(t, got.Declarations.Empty(), "the same manifest")
	assert.False(t, got.Empty)

	nothing := ""
	got, err = view.Do(ctx, usecase.ReleaseDiffQuery{App: "care", Release: "1.0.0", From: &nothing})
	require.NoError(t, err)
	assert.Equal(t, "", got.From)
	assert.Len(t, got.Files, 2)
	assert.False(t, got.Declarations.Empty(), "against nothing, every declaration is added")

	got, err = view.Do(ctx, usecase.ReleaseDiffQuery{App: "care", Release: "1.0.0"})
	require.NoError(t, err)
	assert.Equal(t, "", got.From, "the lowest release has none before it")
}

// view/configuration names the document a key's effective value comes
// from (an override over the environment over the defaults) while the
// documents are what the revision pinned, and on the draft; and stamps
// the read's time.
func TestConfigurationView_TheKeysOrigin(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	putEnv(t, cat, `{"var":{"TONE":"terse","A":"1"}}`)
	_, err := cat.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"var":{"A":"2"}}`)})
	require.NoError(t, err)
	catalogtest.Publish(t, cat, "care", json.RawMessage(viewManifest), []byte("a"))
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	view := usecase.NewCatalogViews(cat, nil).WithClock(fixedClock{now}).Configuration
	v, err := view.Do(ctx, usecase.ConfigurationQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, now, v.AsOf)
	assert.Equal(t, catalog.SettingsEnvironment, viewNode(v.Fields, "var.TONE").Origin)
	assert.Equal(t, catalog.SettingsOverrides, viewNode(v.Fields, "var.A").Origin, "an override replaces it")

	putEnv(t, cat, `{"var":{"TONE":"warm","A":"1"}}`)
	v, err = view.Do(ctx, usecase.ConfigurationQuery{App: "care"})
	require.NoError(t, err)
	assert.Empty(t, viewNode(v.Fields, "var.TONE").Origin, "the documents moved past what the revision pinned")
}

// The capabilities view carries the release's declared connections, each
// with how its recipe stands in the environment.
func TestCapabilitiesViewShowsTheDeclaredConnections(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	manifest := `{"app":"care","roots":["front"],"session":{"exposed":["front"]},"agents":{"front":{}},
		"uses":{"connections":{"jira":{"provider":"atlassian","scopes":["read:jira-work"]},"gh":{"provider":"github","as":"app"}}}}`
	catalogtest.Publish(t, cat, "care", json.RawMessage(manifest), []byte("a"))
	require.NoError(t, cat.PutConnectionRecipe(ctx, catalog.ConnectionRecipe{Name: "atlassian", Kind: domain.RecipeOAuth2,
		AuthorizeURL: "https://a/authorize", TokenURL: "https://a/token", ClientID: "c"}))
	view := usecase.NewReadCapabilitiesView(cat, func() []string { return []string{"arbor:connections"} })
	got, err := view.Do(ctx, usecase.CapabilitiesQuery{App: "care"})
	require.NoError(t, err)
	require.Len(t, got.Connections, 2)
	assert.Equal(t, "gh", got.Connections[0].Name)
	assert.Equal(t, catalog.RecipeAbsent, got.Connections[0].Recipe)
	assert.Equal(t, "jira", got.Connections[1].Name)
	assert.Equal(t, catalog.RecipePresent, got.Connections[1].Recipe)
	require.Len(t, got.Capabilities, 1)
	assert.Equal(t, "arbor:connections", got.Capabilities[0].Name, "the module is a capability as any")
}
