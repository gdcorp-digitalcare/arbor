package catalogtest

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Publishing (catalog.Publishing): a publish is one operation, all or
// nothing, its reuse decided on rows it reads itself, so a retry never
// mints a duplicate and two racing publishes never both mint.

// Staged is a store whose publishing operations call a hook before each
// internal write (catalog.StageBuild …), so the suite can cancel the call's
// context there and see the operation leave nothing. Every store
// implements it.
type Staged interface {
	// OnStage calls fn(op, stage) before each internal write of a
	// publishing operation; nil clears it.
	OnStage(fn func(op, stage string))
}

// appRows is everything the catalog holds of app's builds, releases,
// revisions, labels and ingresses, as one comparable text.
func appRows(t *testing.T, s catalog.Store, app string) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	builds, err := s.ListBuilds(ctx, app)
	require.NoError(t, err)
	for _, x := range builds {
		fmt.Fprintf(&b, "build %s\n", x.Digest)
	}
	rels, err := s.ListReleases(ctx, app)
	require.NoError(t, err)
	for _, x := range rels {
		fmt.Fprintf(&b, "release %s %s %q\n", x.Version, x.Digest, x.Note)
	}
	revs, err := s.ListRevisions(ctx, app)
	require.NoError(t, err)
	for _, x := range revs {
		fmt.Fprintf(&b, "revision r%d %s s%d\n", x.Number, x.ReleaseVersion, x.SettingsVersion)
	}
	labels, err := s.ListLabels(ctx, app)
	require.NoError(t, err)
	for _, x := range labels {
		fmt.Fprintf(&b, "label %s r%d\n", x.Label, x.Revision)
	}
	b.WriteString(ingressRows(t, s, app))
	return b.String()
}

func appBuild(app, digest string) catalog.Build {
	b := careBuild(digest)
	b.App = app
	return b
}

// publishOf is a publish of build digest of app as release version to
// label with the given settings version (no record: 0).
func publishOf(app, digest, version string, settings domain.AppSettings, label string) catalog.BuildPublish {
	if settings.App == "" {
		settings.App = app
	}
	return catalog.BuildPublish{Build: appBuild(app, digest), Version: version, Note: "n-" + digest, Settings: settings,
		Requirements: []domain.Detail{{Field: "vars.X", Code: "missing", Message: "x"}}, Label: label}
}

func reviseOf(app string, release string, settings domain.AppSettings, label string) catalog.Revise {
	if settings.App == "" {
		settings.App = app
	}
	return catalog.Revise{App: app, Release: release, Settings: settings, Label: label, CreatedAt: T0, CreatedBy: "op-1"}
}

// testPublishAllOrNothing: a publish cancelled before each of its internal
// writes leaves nothing it would have written (no build row either, unless
// it existed); one under a done context writes nothing; the retry then
// makes exactly one of each.
func testPublishAllOrNothing(t *testing.T, s catalog.Store) {
	st, ok := s.(Staged)
	require.True(t, ok, "the store has a stage hook")
	stages := []string{catalog.StageBuild, catalog.StageRelease, catalog.StageRevision, catalog.StageLabel}
	for i, stage := range stages {
		app := fmt.Sprintf("app%d", i)
		ctx, cancel := context.WithCancel(context.Background())
		var seen []string
		st.OnStage(func(op, at string) {
			seen = append(seen, op+"/"+at)
			if at == stage {
				cancel()
			}
		})
		_, err := s.PublishBuild(ctx, publishOf(app, "d1", "1.0.0", domain.AppSettings{}, "latest"))
		st.OnStage(nil)
		cancel()
		require.Error(t, err, stage)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", stage, err)
		assert.Equal(t, stages[:i+1], stageNames(seen), "the stages run in order up to the failed one")
		assert.Empty(t, appRows(t, s, app), "cancelled at %s: nothing written", stage)

		got, err := s.PublishBuild(context.Background(), publishOf(app, "d1", "1.0.0", domain.AppSettings{}, "latest"))
		require.NoError(t, err)
		assert.True(t, got.BuildCreated && got.ReleaseCreated && got.RevisionCreated && got.Moved, "the retry makes each once")
		assert.Equal(t, "build d1\nrelease 1.0.0 d1 \"n-d1\"\nrevision r1 1.0.0 s0\nlabel latest r1\ningress latest label:latest kind=http outbound=false public=true log=1\n", appRows(t, s, app))
	}

	// the build existed: it stays, unchanged, and nothing else is written
	_, _, err := s.PutBuild(context.Background(), appBuild("kept", "d1"))
	require.NoError(t, err)
	before := appRows(t, s, "kept")
	ctx, cancel := context.WithCancel(context.Background())
	st.OnStage(func(_, at string) {
		if at == catalog.StageLabel {
			cancel()
		}
	})
	_, err = s.PublishBuild(ctx, publishOf("kept", "d1", "1.0.0", domain.AppSettings{}, "latest"))
	st.OnStage(nil)
	cancel()
	require.Error(t, err)
	assert.Equal(t, before, appRows(t, s, "kept"))

	// a revise cancelled at each of its writes leaves nothing either
	for i, stage := range []string{catalog.StageRevision, catalog.StageLabel} {
		ctx, cancel := context.WithCancel(context.Background())
		st.OnStage(func(_, at string) {
			if at == stage {
				cancel()
			}
		})
		rel, err := s.CreateRelease(context.Background(), catalog.Release{App: "kept", Version: fmt.Sprintf("2.%d.0", i), Digest: "d1", CreatedAt: T0})
		require.NoError(t, err)
		before := appRows(t, s, "kept")
		_, err = s.ReviseRelease(ctx, reviseOf("kept", rel.Version, domain.AppSettings{}, "latest"))
		st.OnStage(nil)
		cancel()
		require.Error(t, err, stage)
		assert.Equal(t, before, appRows(t, s, "kept"), "revise cancelled at %s: nothing written", stage)
	}

	// a done context: refused before anything
	dead, kill := context.WithCancel(context.Background())
	kill()
	_, err = s.PublishBuild(dead, publishOf("dead", "d1", "1.0.0", domain.AppSettings{}, "latest"))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.ReviseRelease(dead, reviseOf("kept", "2.0.0", domain.AppSettings{}, "latest"))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Empty(t, appRows(t, s, "dead"))
}

func stageNames(seen []string) []string {
	out := make([]string, 0, len(seen))
	for _, s := range seen {
		out = append(out, s[strings.IndexByte(s, '/')+1:])
	}
	return out
}

// testPublishReuse is the reuse table: an unchanged publish mints nothing;
// changed settings with unchanged code is a new revision of the same
// release; a new version mints a release (of a new build, or of one
// already released under another version); another build under a released
// version is conflict.version_taken naming both digests and writes
// nothing; a retry to another label converges on what the first made; no
// label moves nothing; a settings version that moved since the read is
// refused and writes nothing.
func testPublishReuse(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	none := domain.AppSettings{}

	first, err := s.PublishBuild(ctx, publishOf("care", "A", "1.0.0", none, "latest"))
	require.NoError(t, err)
	assert.Equal(t, catalog.Published{Build: first.Build, BuildCreated: true, Release: first.Release, ReleaseCreated: true,
		Revision: first.Revision, RevisionCreated: true, Label: catalog.Label{App: "care", Label: "latest", Revision: 1, UpdatedAt: T0, By: first.Revision.CreatedBy}, Moved: true}, first)
	assert.NotEmpty(t, first.Label.By, "a publish's move is its publisher's")
	assert.Equal(t, "A", first.Build.Digest)
	assert.Equal(t, "1.0.0", first.Release.Version, "the version given")
	assert.Equal(t, "n-A", first.Release.Note)
	assert.Equal(t, "dev-1", first.Release.CreatedBy)
	assert.Equal(t, 1, first.Revision.Number)
	assert.Equal(t, 0, first.Revision.SettingsVersion)
	assert.Equal(t, "care", first.Revision.Settings.App)
	assert.Equal(t, []domain.Detail{{Field: "vars.X", Code: "missing", Message: "x"}}, first.Revision.Requirements)
	stored, err := s.GetBuild(ctx, "care", "A")
	require.NoError(t, err)
	assert.Equal(t, []byte("js-A"), stored.Artifact, "the build row is the build as given")
	require.NotNil(t, stored.Source)

	again, err := s.PublishBuild(ctx, publishOf("care", "A", "1.0.0", none, "latest"))
	require.NoError(t, err)
	assert.False(t, again.BuildCreated || again.ReleaseCreated || again.RevisionCreated, "unchanged: nothing minted")
	assert.Equal(t, "1.0.0", again.Release.Version)
	assert.Equal(t, 1, again.Revision.Number)
	assert.True(t, again.Moved)

	// another build under a released version: refused, nothing written
	before := appRows(t, s, "care")
	_, err = s.PublishBuild(ctx, publishOf("care", "B", "1.0.0", none, "latest"))
	assert.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Contains(t, de.Details, domain.Detail{Field: "version", Code: "taken", Message: "the version is released", Value: "1.0.0"})
	assert.Contains(t, de.Details, domain.Detail{Field: "released_digest", Message: "the build released under it", Value: "A"})
	assert.Contains(t, de.Details, domain.Detail{Field: "digest", Message: "the build given", Value: "B"})
	assert.Equal(t, before, appRows(t, s, "care"), "refused: not even the build row")

	s1, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"X": "1"}, UpdatedAt: T0})
	require.NoError(t, err)
	_, err = s.PublishBuild(ctx, publishOf("care", "A", "1.0.0", none, "latest"))
	assert.True(t, domain.HasCode(err, catalog.CodeSettingsMoved), "validated against no settings, there are some now: %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Equal(t, "build A\nrelease 1.0.0 A \"n-A\"\nrevision r1 1.0.0 s0\nlabel latest r1\ningress latest label:latest kind=http outbound=false public=true log=1\n", appRows(t, s, "care"), "refused: nothing written")

	changed, err := s.PublishBuild(ctx, publishOf("care", "A", "1.0.0", s1, "latest"))
	require.NoError(t, err)
	assert.False(t, changed.ReleaseCreated, "same code: the same release")
	assert.True(t, changed.RevisionCreated, "changed settings: a new revision")
	assert.Equal(t, 2, changed.Revision.Number)
	assert.Equal(t, "1.0.0", changed.Revision.ReleaseVersion)
	assert.Equal(t, s1.Version, changed.Revision.SettingsVersion)
	assert.Equal(t, "1", changed.Revision.Settings.Vars["X"], "the snapshot")

	b, err := s.PublishBuild(ctx, publishOf("care", "B", "1.1.0", s1, "latest"))
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", b.Release.Version)
	assert.Equal(t, 3, b.Revision.Number)
	a, err := s.PublishBuild(ctx, publishOf("care", "A", "1.2.0", s1, "latest"))
	require.NoError(t, err)
	assert.False(t, a.BuildCreated, "the build is the same row")
	assert.True(t, a.ReleaseCreated, "A under a new version: a third release")
	assert.Equal(t, "1.2.0", a.Release.Version)
	assert.Equal(t, 4, a.Revision.Number)

	// to another label: latest runs this pair, so it is reused and canary moves to it
	canary, err := s.PublishBuild(ctx, publishOf("care", "A", "1.2.0", s1, "canary"))
	require.NoError(t, err)
	assert.False(t, canary.ReleaseCreated || canary.RevisionCreated)
	assert.Equal(t, catalog.Label{App: "care", Label: "canary", Revision: 4, UpdatedAt: T0, By: "dev-1"}, canary.Label)
	// 1.1.0 to canary: its release exists; no consulted label runs (1.1.0, s1), so a revision is minted; the retry reuses what canary runs
	cb, err := s.PublishBuild(ctx, publishOf("care", "B", "1.1.0", s1, "canary"))
	require.NoError(t, err)
	assert.False(t, cb.ReleaseCreated, "the version is released with this build")
	assert.True(t, cb.RevisionCreated)
	retry, err := s.PublishBuild(ctx, publishOf("care", "B", "1.1.0", s1, "canary"))
	require.NoError(t, err)
	assert.False(t, retry.ReleaseCreated || retry.RevisionCreated, "the retry converges on canary's")
	assert.Equal(t, cb.Revision.Number, retry.Revision.Number)

	// no label: nothing moves, and only latest is consulted
	before = appRows(t, s, "care")
	quiet, err := s.PublishBuild(ctx, publishOf("care", "A", "1.2.0", s1, ""))
	require.NoError(t, err)
	assert.False(t, quiet.Moved)
	assert.Equal(t, catalog.Label{}, quiet.Label)
	assert.False(t, quiet.ReleaseCreated || quiet.RevisionCreated, "latest runs this pair")
	assert.Equal(t, before, appRows(t, s, "care"))

	// the moved label's UpdatedAt is the publish's time (the build's)
	later := publishOf("care", "A", "1.2.0", s1, "latest")
	later.Build.CreatedAt = T0.Add(time.Hour)
	got, err := s.PublishBuild(ctx, later)
	require.NoError(t, err)
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, got.Label, l)
	assert.Equal(t, T0.Add(time.Hour), l.UpdatedAt)
}

// testRevise: a revision of a release with the settings current now
// (reused when latest already runs that pair), the label moved; a
// missing release, a settings version or a latest that moved since the
// read are refused and write nothing.
func testRevise(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	none := domain.AppSettings{}
	_, err := s.ReviseRelease(ctx, reviseOf("care", "1.0.0", none, "latest"))
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)

	_, err = s.PublishBuild(ctx, publishOf("care", "A", "1.0.0", none, "latest"))
	require.NoError(t, err)
	same, err := s.ReviseRelease(ctx, reviseOf("care", "1.0.0", none, "latest"))
	require.NoError(t, err)
	assert.False(t, same.RevisionCreated, "latest already runs (1.0.0, none)")
	assert.Equal(t, 1, same.Revision.Number)
	assert.Equal(t, "1.0.0", same.Release.Version)
	assert.Equal(t, "A", same.Release.Digest)

	s1, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"X": "1"}, UpdatedAt: T0})
	require.NoError(t, err)
	before := appRows(t, s, "care")
	_, err = s.ReviseRelease(ctx, reviseOf("care", "1.0.0", none, "latest"))
	assert.True(t, domain.HasCode(err, catalog.CodeSettingsMoved), "%v", err)
	assert.Equal(t, before, appRows(t, s, "care"))

	noted := reviseOf("care", "1.0.0", s1, "")
	noted.Note = "tuned the greeting"
	quiet, err := s.ReviseRelease(ctx, noted)
	require.NoError(t, err)
	assert.True(t, quiet.RevisionCreated)
	assert.False(t, quiet.Moved, "no label: none moved")
	assert.Equal(t, 2, quiet.Revision.Number)
	assert.Equal(t, "op-1", quiet.Revision.CreatedBy)
	assert.Equal(t, "tuned the greeting", quiet.Revision.Note, "the publisher's note is the minted revision's")
	stored, err := s.GetRevision(ctx, "care", 2)
	require.NoError(t, err)
	assert.Equal(t, "tuned the greeting", stored.Note)
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 1, l.Revision)

	_, err = s.PublishBuild(ctx, publishOf("care", "B", "1.1.0", s1, "latest")) // latest now runs 1.1.0
	require.NoError(t, err)
	stale := reviseOf("care", "1.0.0", s1, "latest")
	stale.LatestRuns = "1.0.0"
	before = appRows(t, s, "care")
	_, err = s.ReviseRelease(ctx, stale)
	assert.True(t, domain.HasCode(err, catalog.CodeLabelMoved), "the caller resolved 1.0.0 from latest, which moved: %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Equal(t, before, appRows(t, s, "care"))

	stale.Release, stale.LatestRuns, stale.CreatedAt = "1.1.0", "1.1.0", T0.Add(time.Minute)
	moved, err := s.ReviseRelease(ctx, stale)
	require.NoError(t, err)
	assert.False(t, moved.RevisionCreated, "latest runs (1.1.0, s1)")
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 3, UpdatedAt: T0.Add(time.Minute), By: "op-1"}, moved.Label, "the reviser moved it")
}

// testPublishConcurrentSameBuild: publishes of one build under one version
// for one app, racing, mint one release and one revision, and all land on
// it.
func testPublishConcurrentSameBuild(t *testing.T, s catalog.Store) {
	const n = 8
	var wg sync.WaitGroup
	got := make([]catalog.Published, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = s.PublishBuild(context.Background(), publishOf("care", "A", "1.0.0", domain.AppSettings{}, "latest"))
		}()
	}
	wg.Wait()
	minted := 0
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, 1, got[i].Revision.Number)
		assert.Equal(t, "1.0.0", got[i].Release.Version)
		if got[i].RevisionCreated {
			minted++
		}
	}
	assert.Equal(t, 1, minted, "one of them minted")
	assert.Equal(t, "build A\nrelease 1.0.0 A \"n-A\"\nrevision r1 1.0.0 s0\nlabel latest r1\ningress latest label:latest kind=http outbound=false public=true log=1\n", appRows(t, s, "care"))

	// revises racing likewise mint one
	s1, err := catalog.PutSettingsAs(context.Background(), s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", UpdatedAt: T0})
	require.NoError(t, err)
	revs := make([]catalog.Published, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			revs[i], errs[i] = s.ReviseRelease(context.Background(), reviseOf("care", "1.0.0", s1, "latest"))
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, 2, revs[i].Revision.Number)
	}
	all, err := s.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

// testPublishConcurrentDifferentBuilds: publishes of two builds under two
// versions for one app, racing, mint two releases and two revisions, and
// latest ends on the later revision; two builds racing for one version: one
// is released, the other is conflict.version_taken.
func testPublishConcurrentDifferentBuilds(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	got := make([]catalog.Published, 2)
	for i, d := range []string{"A", "B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = s.PublishBuild(ctx, publishOf("care", d, "1."+strconv.Itoa(i)+".0", domain.AppSettings{}, "latest"))
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	rels, err := s.ListReleases(ctx, "care")
	require.NoError(t, err)
	require.Len(t, rels, 2)
	assert.Equal(t, []string{"1.0.0", "1.1.0"}, []string{rels[0].Version, rels[1].Version})
	assert.Equal(t, []string{"A", "B"}, []string{rels[0].Digest, rels[1].Digest}, "one release each")
	revs, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, revs, 2)
	assert.NotEqual(t, revs[0].ReleaseVersion, revs[1].ReleaseVersion, "a revision of each")
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 2, l.Revision, "latest ends on the later")

	for i, d := range []string{"C", "D"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = s.PublishBuild(ctx, publishOf("care", d, "2.0.0", domain.AppSettings{}, "latest"))
		}()
	}
	wg.Wait()
	won, taken := 0, 0
	for i := range 2 {
		switch {
		case errs[i] == nil:
			won++
		case domain.HasCode(errs[i], catalog.CodeVersionTaken):
			taken++
		default:
			t.Fatalf("unexpected: %v", errs[i])
		}
	}
	assert.Equal(t, 1, won, "one build is released as 2.0.0")
	assert.Equal(t, 1, taken, "the other finds the version taken")
	rel, err := s.GetRelease(ctx, "care", "2.0.0")
	require.NoError(t, err)
	assert.Contains(t, []string{"C", "D"}, rel.Digest)
}
