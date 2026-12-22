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

// ListApps is the registry as an operator reads it: every app with a bundle,
// its versions and the labels on each, the latest manifest's forest and
// declarations, the settings layer when there is one, and how many sessions
// are running.
func TestListAppsDescribesEveryApp(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// care: two v2 versions, latest at 2, a canary at 1, settings on top.
	// (identical content now reuses a version, §12, so the second publish
	// carries a trailing byte to be a genuinely different build.)
	e.publishManifest(t, manifestV2JSON)
	e.clock.Advance(time.Minute)
	e.publishManifest(t, manifestV2JSON+"\n")
	require.NoError(t, e.cat.PutLabel(ctx, catalog.Label{App: "care", Label: "canary", Revision: 1, UpdatedAt: T0}))
	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)

	// sales: one bundle, no settings (catalog.DefaultSettings: employees
	// only), a helper that spawns "one", two sessions of which one is being
	// terminated.
	sales := strings.Replace(manifestJSON, `"app": "care"`, `"app": "sales"`, 1)
	sales = strings.Replace(sales, `"audiences": ["anonymous", "customer"],`, ``, 1)
	sales = strings.Replace(sales, `"helper": {
      "modules": {}
    }`, `"helper": {"modules": {"subagents": {"templates": [{"template": "one"}, {"template": "two"}]}}}`, 1)
	e.publishManifest(t, sales)
	first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "sales", Params: json.RawMessage(`{}`)})
	require.NoError(t, err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "sales", Params: json.RawMessage(`{}`)})
	require.NoError(t, err)
	_, err = call0(as(employee), e.terminate.Coord, first.Session.ID, e.terminate.Do)
	require.NoError(t, err)

	apps, err := usecase.ListApps{Coord: e.coord, Catalog: e.cat}.Do(as(employee))
	require.NoError(t, err)
	require.Len(t, apps, 2)
	assert.Equal(t, "care", apps[0].App, "sorted by app")
	assert.Equal(t, "sales", apps[1].App)

	care := apps[0]
	assert.Equal(t, "0.1.0-dev.2", care.LatestVersion)
	assert.Equal(t, 2, care.LatestRevision, "latest points at r2, which runs v2")
	require.Len(t, care.Versions, 2)
	assert.Equal(t, "0.1.0-dev.1", care.Versions[0].Version)
	assert.Equal(t, []string{"canary"}, care.Versions[0].Labels)
	assert.True(t, care.Versions[0].CreatedAt.Equal(T0))
	assert.Equal(t, "0.1.0-dev.2", care.Versions[1].Version)
	assert.Equal(t, []string{"latest"}, care.Versions[1].Labels)
	assert.NotEmpty(t, care.Versions[1].Hash)
	assert.True(t, care.Versions[1].CreatedAt.Equal(T0.Add(time.Minute)))
	assert.Equal(t, 1, care.SettingsVersion)
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}}, care.Roles, "the role map comes from the settings")
	assert.Equal(t, []string{"one", "two"}, care.Roots)
	require.Len(t, care.Agents, 3)
	assert.Equal(t, "helper", care.Agents[0].Name, "agents sorted by name")
	assert.Empty(t, care.Agents[0].Modules)
	assert.Equal(t, "one", care.Agents[1].Name)
	assert.Equal(t, "var:FRONT_PROMPT", care.Agents[1].Instructions, "the manifest's spelling, not the resolved prompt")
	assert.Equal(t, "two", care.Agents[2].Name)
	assert.Equal(t, []string{"lifetime", "wiretap"}, care.Agents[2].Modules)
	assert.Equal(t, "string", care.Inputs["customer_id"].Type)
	assert.True(t, care.Inputs["customer_id"].Required)
	assert.Equal(t, []string{"web", "sms", "voice"}, care.Labels["channel"].Enum)
	assert.Equal(t, []string{"FRONT_PROMPT", "TONE"}, care.Vars)
	assert.Equal(t, []domain.ExposedRoot{{Root: "one"}}, care.Exposed, "the session declaration's exposed roots")
	assert.Equal(t, 0, care.SessionsRunning)

	s := apps[1]
	assert.Equal(t, "0.1.0-dev.1", s.LatestVersion)
	require.Len(t, s.Versions, 1)
	assert.Equal(t, []string{"latest"}, s.Versions[0].Labels)
	assert.Equal(t, 0, s.SettingsVersion, "no settings record")
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, s.Roles, "without settings the app runs on the catalog's defaults")
	assert.Equal(t, []domain.ExposedRoot{{Root: "one"}}, s.Exposed, "the bundle's exposed roots, as declared")
	assert.Empty(t, s.Vars)
	var helper usecase.AppAgent
	for _, a := range s.Agents {
		if a.Name == "helper" {
			helper = a
		}
	}
	assert.Equal(t, []string{"one", "two"}, helper.Templates, "templates from the subagents module")
	assert.Equal(t, 1, s.SessionsRunning, "the terminated session is closing, not running")

	// An empty registry is an empty list, not nil.
	apps, err = usecase.ListApps{Coord: newEnv(t).coord, Catalog: newEnv(t).cat}.Do(ctx)
	require.NoError(t, err)
	assert.NotNil(t, apps)
	assert.Empty(t, apps)
}

// The listing names the partition input (listed as required: declaring it
// the partition makes it so), so a UI can show a Partitions tab and ask for
// the value (model.md §2). (Groups are the memory module's declaration now,
// listed with the modules.)
func TestListApps_Partition(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, `{"app": "rpg", "roots": ["table"], "session": {"partition": {"by": "campaign"}, "exposed": ["table"]},
  "inputs": {"campaign": "string"},
  "agents": {"table": {"modules": {}}}}`)
	res, err := usecase.ListApps{Coord: e.coord, Catalog: e.cat}.Do(as(employee))
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, "campaign", res[0].Partition)
	assert.Equal(t, domain.PartitionMany, res[0].PartitionMode, "the default mode")
	assert.True(t, res[0].Inputs["campaign"].Required)
}

// An app saved in the editor and not yet released (a build, no release) is
// listed, described from its newest build, with no versions and no latest:
// its page opens on the Code tab, where Release… is.
func TestListApps_ASavedUnreleasedAppIsListed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.publishManifest(t, manifestV2JSON) // care, released
	manifest := strings.Replace(manifestV2JSON, `"app": "care"`, `"app": "test"`, 1)
	require.NotEqual(t, manifestV2JSON, manifest)
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte("bundle-js")}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
	res, err := b.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}}) // a save: no publish
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	releases, err := e.cat.ListReleases(ctx, "test")
	require.NoError(t, err)
	require.Empty(t, releases, "a save tags no release")

	apps, err := usecase.ListApps{Coord: e.coord, Catalog: e.cat}.Do(as(employee))
	require.NoError(t, err)
	names := []string{}
	for _, a := range apps {
		names = append(names, a.App)
	}
	assert.Equal(t, []string{"care", "test"}, names, "sorted by name, the unreleased app among them")
	saved := apps[1]
	assert.Zero(t, saved.LatestVersion)
	assert.Zero(t, saved.LatestRevision)
	assert.Empty(t, saved.Versions)
	assert.NotEmpty(t, saved.Roots, "described from its newest build")
}

// A root of the app's A2A composition is of kind a2a: the composition is
// the edge's to read (ListApps.A2ARoots, the root's a2a.Agents), so the
// listing names it whatever the definition's own kind.
func TestListApps_AnA2ARootIsOfKindA2A(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, `{"app": "desk", "roots": ["front", "task", "back"], "session": {"exposed": ["front", "task", "back"]},
  "agents": {"front": {"modules": {}}, "task": {"modules": {}}, "back": {"modules": {}}}}`)
	var seen []string
	res, err := usecase.ListApps{Coord: e.coord, Catalog: e.cat, A2ARoots: func(m domain.Manifest) []string {
		seen = append(seen, m.App)
		return []string{"front", "task"}
	}}.Do(as(employee))
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, []string{"desk"}, seen, "read over the app's manifest")
	kinds := map[string]string{}
	for _, a := range res[0].Agents {
		kinds[a.Name] = a.Kind
	}
	assert.Equal(t, map[string]string{"front": "a2a", "task": "a2a", "back": domain.DefinitionAgent}, kinds)
}
