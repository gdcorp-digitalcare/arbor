package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// movingCat is the in-memory catalog where, before the first n publishing
// operations, someone else puts the app's settings: what the use case read
// and checked has moved by the time its operation writes.
type movingCat struct {
	*catmem.Store
	n int
}

func (c *movingCat) move(ctx context.Context, app string) {
	if c.n == 0 {
		return
	}
	c.n--
	s, err := c.GetAppSettings(ctx, app)
	if err != nil {
		s = careSettings()
	}
	s.Version = 0
	if _, err := catalog.PutSettingsAs(ctx, c, catalog.SettingsEnvironment, s); err != nil {
		panic(err)
	}
}

func (c *movingCat) PublishBuild(ctx context.Context, p catalog.BuildPublish) (catalog.Published, error) {
	c.move(ctx, p.Build.App)
	return c.Store.PublishBuild(ctx, p)
}

func (c *movingCat) ReviseRelease(ctx context.Context, r catalog.Revise) (catalog.Published, error) {
	c.move(ctx, r.App)
	return c.Store.ReviseRelease(ctx, r)
}

// A publish whose settings moved between its read and its write is refused
// by the store (conflict.settings_moved) and the use case reads again: the
// revision it publishes snapshots the settings as they are at the write.
func TestPublish_RetriesWhenSettingsMoveUnderIt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cat := &movingCat{Store: e.cat, n: 2}
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: []byte(manifestV2JSON), Bundle: []byte("js-1")}},
		Coord: cat, Clock: e.clock, TempDir: t.TempDir()}
	res, err := b.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	require.NotNil(t, res.Published)
	rev, err := e.cat.GetRevision(ctx, "care", res.Published.Revision)
	require.NoError(t, err)
	assert.Equal(t, 2, rev.SettingsVersion, "the settings as they were at the write")
	revs, err := e.cat.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, revs, 1, "the refused attempts wrote nothing")

	cat.n = 1
	pub, err := usecase.PublishRevision{Coord: cat, Clock: e.clock}.Do(as(employee), usecase.PublishRevisionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 3, pub.Revision.SettingsVersion)
	assert.Equal(t, 2, pub.Revision.Number)

	// settings that never stop moving: the use case gives up with the conflict
	cat.n = 100
	_, err = usecase.PublishRevision{Coord: cat, Clock: e.clock}.Do(as(employee), usecase.PublishRevisionCmd{App: "care"})
	assert.True(t, domain.HasCode(err, catalog.CodeSettingsMoved), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}

// A publish of "the release latest runs" whose latest moved to another
// release between its read and its write is refused (conflict.label_moved)
// and retried on the new latest, never rolling latest back.
func TestPublishRevision_RetriesWhenLatestMoves(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.publishManifest(t, manifestV2JSON) // 0.1.0-dev.1 r1
	_, err := buildOf(e, t, manifestV2JSON, "js-2").Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: oneFile, Release: true, Version: "2.0.0"})
	require.NoError(t, err)
	cat := &latestMover{Store: e.cat}
	pub, err := usecase.PublishRevision{Coord: cat, Clock: e.clock}.Do(as(employee), usecase.PublishRevisionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", pub.Revision.ReleaseVersion, "published on what latest runs at the write")
	assert.Equal(t, 1, cat.moves)
	p, err := e.cat.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, pub.Revision.Number, p.Revision)
}

// latestMover moves latest to a revision of 2.0.0 before the first revise.
type latestMover struct {
	*catmem.Store
	moves int
}

func (c *latestMover) ReviseRelease(ctx context.Context, r catalog.Revise) (catalog.Published, error) {
	if c.moves == 0 {
		c.moves++
		rev, err := c.CreateRevision(ctx, catalog.Revision{App: r.App, ReleaseVersion: "2.0.0", Settings: domain.AppSettings{App: r.App}})
		if err != nil {
			panic(err)
		}
		if err := c.PutLabel(ctx, catalog.Label{App: r.App, Label: "latest", Revision: rev.Number, UpdatedAt: T0}); err != nil {
			panic(err)
		}
	}
	return c.Store.ReviseRelease(ctx, r)
}
