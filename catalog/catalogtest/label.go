package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Labels (docs/2026-10-05-design-rollout.md §2, §4.2): a movable name on a revision.

// testLabels: a label that was never set is not_found.label; putting one
// again moves it, with its UpdatedAt and its mover (By) as given; labels
// are per app.
func testLabels(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetLabel(ctx, "care", "latest")
	assert.True(t, domain.HasCode(err, "not_found.label"), "%v", err)
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 1, UpdatedAt: T0}))
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0.Add(time.Minute), By: "ana"}), "labels move")
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0.Add(time.Minute), By: "ana"}, l)
	ls, err := s.ListLabels(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, []catalog.Label{l}, ls, "the listing reads the mover too")
	_, err = s.GetLabel(ctx, "sales", "latest")
	assert.True(t, domain.HasCode(err, "not_found.label"), "labels are per app: %v", err)
}

// testDeleteLabel: deleting removes the one label and reports whether it
// was set; the app's other labels and another app's same label stay.
func testDeleteLabel(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "stable", Revision: 1, UpdatedAt: T0}))
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0}))
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "sales", Label: "stable", Revision: 1, UpdatedAt: T0}))

	deleted, err := s.DeleteLabel(ctx, "care", "stable")
	require.NoError(t, err)
	assert.True(t, deleted)
	_, err = s.GetLabel(ctx, "care", "stable")
	assert.True(t, domain.HasCode(err, "not_found.label"), "%v", err)
	deleted, err = s.DeleteLabel(ctx, "care", "stable")
	require.NoError(t, err)
	assert.False(t, deleted, "a label not set is no error")

	_, err = s.GetLabel(ctx, "care", "latest")
	assert.NoError(t, err, "the app's other labels stay")
	_, err = s.GetLabel(ctx, "sales", "stable")
	assert.NoError(t, err, "another app's label of the same name stays")
}

// testListLabels: labels list by app then label, filter by app, and an
// app with none is an empty list.
func testListLabels(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	ls, err := s.ListLabels(ctx, "care")
	require.NoError(t, err)
	assert.NotNil(t, ls)
	assert.Empty(t, ls)

	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0}))
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "canary", Revision: 1, UpdatedAt: T0.Add(time.Second)}))
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "sales", Label: "latest", Revision: 1, UpdatedAt: T0}))
	ls, err = s.ListLabels(ctx, "")
	require.NoError(t, err)
	require.Len(t, ls, 3)
	assert.Equal(t, catalog.Label{App: "care", Label: "canary", Revision: 1, UpdatedAt: T0.Add(time.Second)}, ls[0], "ordered by app, then label")
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0}, ls[1])
	assert.Equal(t, "sales", ls[2].App)
	ls, err = s.ListLabels(ctx, "sales")
	require.NoError(t, err)
	require.Len(t, ls, 1)
	assert.Equal(t, "latest", ls[0].Label)
}

// testLabelsOverRevisions: a label names a revision; the revision names
// its release; the release names its build. Moving a label back restores
// the older revision's settings with its code.
func testLabelsOverRevisions(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	for _, d := range []string{"d1", "d2"} {
		_, _, err := s.PutBuild(ctx, careBuild(d))
		require.NoError(t, err)
	}
	v1, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)
	v2, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "2.0.0", Digest: "d2", CreatedAt: T0})
	require.NoError(t, err)
	r1, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: v1.Version, SettingsVersion: 1,
		Settings: domain.AppSettings{App: "care", Version: 1, Vars: map[string]string{"K": "old"}}, CreatedAt: T0})
	require.NoError(t, err)
	r2, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: v1.Version, SettingsVersion: 2,
		Settings: domain.AppSettings{App: "care", Version: 2, Vars: map[string]string{"K": "new"}}, CreatedAt: T0})
	require.NoError(t, err)
	r3, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: v2.Version, SettingsVersion: 2,
		Settings: domain.AppSettings{App: "care", Version: 2, Vars: map[string]string{"K": "new"}}, CreatedAt: T0})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3}, []int{r1.Number, r2.Number, r3.Number}, "revision numbers part from release numbers")

	resolve := func() (catalog.Revision, catalog.Build) {
		t.Helper()
		l, err := s.GetLabel(ctx, "care", "latest")
		require.NoError(t, err)
		rev, err := s.GetRevision(ctx, "care", l.Revision)
		require.NoError(t, err)
		rel, err := s.GetRelease(ctx, "care", rev.ReleaseVersion)
		require.NoError(t, err)
		b, err := s.GetBuild(ctx, "care", rel.Digest)
		require.NoError(t, err)
		return rev, b
	}

	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: r3.Number, UpdatedAt: T0}))
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 3, UpdatedAt: T0}, l)
	rev, b := resolve()
	assert.Equal(t, "2.0.0", rev.ReleaseVersion)
	assert.Equal(t, "d2", b.Digest)
	assert.Equal(t, []byte("js-d2"), b.Artifact)

	// roll back: code and settings together
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: r1.Number, UpdatedAt: T0}))
	rev, b = resolve()
	assert.Equal(t, "old", rev.Settings.Vars["K"])
	assert.Equal(t, "d1", b.Digest)
}
