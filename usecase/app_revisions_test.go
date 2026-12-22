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

const revManifest = `{"app":"care","roots":["front"],"agents":{"front":{}},"session":{"exposed":["front"]}}`

// revisionsFixture: care's r1 (TONE terse), r2 (TONE warm, A added) on a
// new release, an unpublished third release, and a session on r1.
func revisionsFixture(t *testing.T, now time.Time) (catalog.Store, usecase.AppViews) {
	cat := catmem.New()
	putEnv(t, cat, `{"var":{"TONE":"terse"}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(revManifest), []byte("a"))
	putEnv(t, cat, `{"var":{"TONE":"warm","A":"1"}}`)
	catalogtest.Publish(t, cat, "care", json.RawMessage(revManifest), []byte("b"))
	ctx := context.Background()
	digest := domain.BundleHash(json.RawMessage(revManifest), []byte("c"))
	_, _, err := cat.PutBuild(ctx, catalog.Build{App: "care", Digest: digest, Manifest: json.RawMessage(revManifest), Artifact: []byte("c"), CreatedAt: now})
	require.NoError(t, err)
	_, err = cat.CreateRelease(ctx, catalog.Release{App: "care", Version: "3.0.0", Digest: digest, CreatedAt: now, CreatedBy: "ops"})
	require.NoError(t, err)
	act := &sessionsCoord{fakeActivity: &fakeActivity{sessions: []domain.Session{{ID: "s1", Definition: domain.Definition{App: "care", Revision: 1}, Status: domain.SessionRunning, CreatedAt: now}}}}
	return cat, usecase.AppViews{Env: usecase.EnvViews{Catalog: cat, Clock: fixedClock{now},
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 2}}, nil
		}}, Coord: act}
}

// view/revisions: newest first, each with its publish, labels, the
// ingresses serving it, the sessions pinning it, its changes against its
// parent; the unpublished releases; the keys the search suggests.
func TestRevisionsView_TheList(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	_, views := revisionsFixture(t, now)
	v, err := views.Revisions(context.Background(), "care")
	require.NoError(t, err)
	require.Len(t, v.Revisions, 2)
	r2, r1 := v.Revisions[0], v.Revisions[1]
	assert.Equal(t, 2, r2.Number)
	assert.Equal(t, []string{"latest"}, r2.Labels)
	assert.Equal(t, []string{"latest"}, r2.Ingresses)
	assert.Equal(t, usecase.RevisionChanges{Added: 1, Changed: 1, Release: &usecase.RevisionReleaseMove{From: "1.0.0", To: "2.0.0"}}, r2.Changes)
	assert.True(t, r1.Changes.First)
	assert.Equal(t, usecase.RevisionSessions{Pinned: 1, Running: 1}, r1.Sessions)
	assert.Equal(t, []usecase.RevisionsRelease{{Version: "3.0.0", CreatedAt: now, CreatedBy: "ops"}}, v.Unpublished)
	assert.Equal(t, "latest", v.Keys.In)
	assert.Contains(t, v.Keys.Keys, "var.TONE")
	assert.Nil(t, v.Draft)
	_, err = views.Revisions(context.Background(), "nope")
	assert.True(t, domain.HasCode(err, "not_found"))
}
