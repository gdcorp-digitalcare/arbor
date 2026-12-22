package catalogtest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Builds, releases, revisions (model.md §6).

func careBuild(digest string) catalog.Build {
	return catalog.Build{App: "care", Digest: digest, Manifest: raw(`{"app":"care","d":"` + digest + `"}`), Artifact: []byte("js-" + digest),
		Source:    &catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "export default '" + digest + "'"}},
		SourceMap: []byte(`{"version":3}`), Contract: "c-" + digest, CreatedAt: T0, CreatedBy: "dev-1"}
}

// testBuildsDedupe: a build is one row per (app, digest); putting the same
// digest again keeps the first (immutable) and reports it was not created;
// another app may hold the same digest; the stored copy is the store's own;
// the listing omits the bytes.
func testBuildsDedupe(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	b := careBuild("d1")
	got, created, err := s.PutBuild(ctx, b)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "d1", got.Digest)
	b.Source.Files["app.ts"] = "mutated" // the caller's map is theirs

	again := careBuild("d1")
	again.Manifest, again.Artifact, again.CreatedBy = raw(`{"app":"care","other":true}`), []byte("other"), "dev-2"
	again.Source = &catalog.Source{Entry: "x.ts", Files: map[string]string{"x.ts": "1"}}
	got, created, err = s.PutBuild(ctx, again)
	require.NoError(t, err)
	assert.False(t, created, "the same digest is the same build")
	assert.Equal(t, []byte("js-d1"), got.Artifact, "the first build stands")
	assert.Equal(t, "app.ts", got.Source.Entry, "and keeps its own sources")

	stored, err := s.GetBuild(ctx, "care", "d1")
	require.NoError(t, err)
	assert.Equal(t, "dev-1", stored.CreatedBy)
	assert.Equal(t, "c-d1", stored.Contract, "the contract hash travels with the build")
	assert.True(t, stored.CreatedAt.Equal(T0))
	assert.JSONEq(t, `{"app":"care","d":"d1"}`, string(stored.Manifest))
	assert.Equal(t, map[string]string{"app.ts": "export default 'd1'"}, stored.Source.Files)
	assert.Equal(t, `{"version":3}`, string(stored.SourceMap))
	stored.Source.Files["app.ts"] = "reader-mutated" // nor a reader's
	stored.Artifact[0] = 'X'
	stored, err = s.GetBuild(ctx, "care", "d1")
	require.NoError(t, err)
	assert.Equal(t, "export default 'd1'", stored.Source.Files["app.ts"])
	assert.Equal(t, []byte("js-d1"), stored.Artifact)

	other := careBuild("d1")
	other.App = "sales"
	_, created, err = s.PutBuild(ctx, other)
	require.NoError(t, err)
	assert.True(t, created, "digests are per app")

	_, err = s.GetBuild(ctx, "care", "nope")
	assert.True(t, domain.HasCode(err, "not_found.build"), "%v", err)

	_, _, err = s.PutBuild(ctx, careBuild("d2"))
	require.NoError(t, err)
	list, err := s.ListBuilds(ctx, "care")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, b := range list {
		assert.Nil(t, b.Artifact, "the listing carries no artifact")
		assert.Nil(t, b.Source, "nor sources")
		assert.Nil(t, b.SourceMap, "nor a map")
		assert.Equal(t, "c-"+b.Digest, b.Contract, "the listing carries the contract")
	}
	all, err := s.ListBuilds(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 3)
	none, err := s.ListBuilds(ctx, "nope")
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)
}

// testBuildSource: the files a build was compiled from travel with it when
// the publisher had them (Entry and Files round-trip), stay nil when it did
// not (never an empty struct), are left out of the listing like the
// artifact, and the stored copy is the store's own: the caller mutating its
// map after the put changes nothing.
func testBuildSource(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	files := map[string]string{"app.ts": "export default 1", "lib/util.ts": "export const x = 2"}
	src := &catalog.Source{Entry: "app.ts", Files: files}
	_, _, err := s.PutBuild(ctx, catalog.Build{App: "care", Digest: "h1", Manifest: raw(`{"app":"care"}`), Artifact: []byte("js"), CreatedAt: T0, Source: src})
	require.NoError(t, err)
	_, _, err = s.PutBuild(ctx, catalog.Build{App: "care", Digest: "h2", Manifest: raw(`{"app":"care"}`), Artifact: []byte("js2"), CreatedAt: T0})
	require.NoError(t, err)

	files["app.ts"] = "mutated"
	files["extra.ts"] = "added"
	src.Entry = "other.ts"

	got, err := s.GetBuild(ctx, "care", "h1")
	require.NoError(t, err)
	require.NotNil(t, got.Source, "a build put with source gets it back")
	assert.Equal(t, "app.ts", got.Source.Entry)
	assert.Equal(t, map[string]string{"app.ts": "export default 1", "lib/util.ts": "export const x = 2"}, got.Source.Files)

	got, err = s.GetBuild(ctx, "care", "h2")
	require.NoError(t, err)
	assert.Nil(t, got.Source, "a build put without source gets nil, not an empty struct")

	list, err := s.ListBuilds(ctx, "care")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, b := range list {
		assert.Nil(t, b.Source, "the listing carries no source")
		assert.Nil(t, b.Artifact, "the listing carries no artifact bytes")
	}
}

// testBuildSourceMap: a build's source map round-trips byte for byte
// through GetBuild, stays nil when the build was put without one, is the
// store's own copy, and is left out of the listing like the artifact.
func testBuildSourceMap(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	sm := []byte(`{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA"}`)
	_, _, err := s.PutBuild(ctx, catalog.Build{App: "care", Digest: "h1", Manifest: raw(`{"app":"care"}`), Artifact: []byte("js"), CreatedAt: T0, SourceMap: sm})
	require.NoError(t, err)
	_, _, err = s.PutBuild(ctx, catalog.Build{App: "care", Digest: "h2", Manifest: raw(`{"app":"care"}`), Artifact: []byte("js2"), CreatedAt: T0})
	require.NoError(t, err)
	sm[0] = 'X'

	got, err := s.GetBuild(ctx, "care", "h1")
	require.NoError(t, err)
	assert.Equal(t, `{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA"}`, string(got.SourceMap))

	got, err = s.GetBuild(ctx, "care", "h2")
	require.NoError(t, err)
	assert.Nil(t, got.SourceMap, "a build put without a source map gets nil")

	list, err := s.ListBuilds(ctx, "care")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, b := range list {
		assert.Nil(t, b.SourceMap, "the listing carries no source map")
	}
}

// testListBuilds: the build listing is ordered by app, then created_at,
// then digest, carries the manifest and the metadata, filters by app, and
// answers an unknown app (or an empty catalog) with an empty list.
func testListBuilds(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	got, err := s.ListBuilds(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, got, "an empty catalog lists nothing")

	for _, b := range []catalog.Build{
		{App: "care", Digest: "b", Manifest: raw(`{"app":"care","v":2}`), Artifact: []byte("js2"), CreatedAt: T0.Add(time.Minute), CreatedBy: "dev-2"},
		{App: "sales", Digest: "s", Manifest: raw(`{"app":"sales"}`), Artifact: []byte("js"), CreatedAt: T0},
		{App: "care", Digest: "z", Manifest: raw(`{"app":"care","v":1}`), Artifact: []byte("js1"), CreatedAt: T0},
		{App: "care", Digest: "a", Manifest: raw(`{"app":"care","v":3}`), Artifact: []byte("js3"), CreatedAt: T0.Add(time.Minute)},
	} {
		_, _, err := s.PutBuild(ctx, b)
		require.NoError(t, err)
	}
	got, err = s.ListBuilds(ctx, "")
	require.NoError(t, err)
	require.Len(t, got, 4)
	var keys []string
	for _, b := range got {
		keys = append(keys, b.App+"/"+b.Digest)
	}
	assert.Equal(t, []string{"care/z", "care/a", "care/b", "sales/s"}, keys, "ordered by app, then created_at, then digest")
	assert.JSONEq(t, `{"app":"care","v":2}`, string(got[2].Manifest))
	assert.True(t, got[2].CreatedAt.Equal(T0.Add(time.Minute)), "created_at travels: %v", got[2].CreatedAt)
	assert.Equal(t, "dev-2", got[2].CreatedBy)

	got, err = s.ListBuilds(ctx, "sales")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s", got[0].Digest)
}

// testReleaseVersions: a release is stored under the version the caller
// gives, never one the store picks; a release needs its build; a version
// the app has is conflict.version_taken whatever the digest, naming both;
// versions are per app; a release never changes; listing is by app, then
// version by semver precedence (1.10.0 after 1.2.0, a prerelease before
// its release).
func testReleaseVersions(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	assert.True(t, domain.HasCode(err, "not_found.build"), "a release tags an existing build: %v", err)

	for _, d := range []string{"d1", "d2"} {
		_, _, err := s.PutBuild(ctx, careBuild(d))
		require.NoError(t, err)
	}
	r1, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.2.0", Digest: "d1", CreatedAt: T0, CreatedBy: "dev-1", Note: "first"})
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", r1.Version, "the version given")
	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.10.0", Digest: "d2", CreatedAt: T0.Add(time.Minute), CreatedBy: "dev-1"})
	require.NoError(t, err)
	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "0.1.0-dev.2", Digest: "d1", CreatedAt: T0.Add(2 * time.Minute)})
	require.NoError(t, err, "the same build may be released under another version")
	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "0.1.0", Digest: "d2", CreatedAt: T0.Add(3 * time.Minute)})
	require.NoError(t, err)

	for _, bad := range []string{"", "1", "v1.0.0", "1.0"} {
		_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: bad, Digest: "d2", CreatedAt: T0})
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "the store stores a semver version, never picks one: %q: %v", bad, err)
		_, err = s.PublishBuild(ctx, publishOf("care", "d2", bad, domain.AppSettings{}, "latest"))
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "nor publishes under another: %q: %v", bad, err)
	}

	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.2.0", Digest: "d2", CreatedAt: T0})
	assert.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Contains(t, de.Details, domain.Detail{Field: "released_digest", Message: "the build released under it", Value: "d1"})
	assert.Contains(t, de.Details, domain.Detail{Field: "digest", Message: "the build given", Value: "d2"})
	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.2.0", Digest: "d1", CreatedAt: T0})
	assert.True(t, domain.HasCode(err, catalog.CodeVersionTaken), "a release never changes, not even to itself: %v", err)

	other := careBuild("d1")
	other.App = "sales"
	_, _, err = s.PutBuild(ctx, other)
	require.NoError(t, err)
	s1, err := s.CreateRelease(ctx, catalog.Release{App: "sales", Version: "1.2.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", s1.Version, "versions are per app")
	_, err = s.CreateRelease(ctx, catalog.Release{App: "sales", Version: "2.0.0", Digest: "d2", CreatedAt: T0})
	assert.True(t, domain.HasCode(err, "not_found.build"), "another app's build is not this app's: %v", err)

	got, err := s.GetRelease(ctx, "care", "1.2.0")
	require.NoError(t, err)
	assert.Equal(t, catalog.Release{App: "care", Version: "1.2.0", Digest: "d1", CreatedAt: T0, CreatedBy: "dev-1", Note: "first"}, normRelease(got))
	_, err = s.GetRelease(ctx, "care", "9.0.0")
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)

	list, err := s.ListReleases(ctx, "care")
	require.NoError(t, err)
	var versions []string
	for _, r := range list {
		versions = append(versions, r.Version)
	}
	assert.Equal(t, []string{"0.1.0-dev.2", "0.1.0", "1.2.0", "1.10.0"}, versions, "semver order")
	all, err := s.ListReleases(ctx, "")
	require.NoError(t, err)
	require.Len(t, all, 5)
	assert.Equal(t, "care", all[0].App)
	assert.Equal(t, "sales", all[4].App, "ordered by app, then version")
	none, err := s.ListReleases(ctx, "nope")
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)
}

// testReleaseVersionsConcurrent: concurrent creates of one version of one
// app: exactly one succeeds, the rest are conflict.version_taken; creates
// of distinct versions all succeed, and the revisions over them never share
// a number: n creates get 1..n.
func testReleaseVersionsConcurrent(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, _, err := s.PutBuild(ctx, careBuild("d1"))
	require.NoError(t, err)
	_, err = s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: "1.0.0", CreatedAt: T0})
	require.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "9.9.9", Digest: "d1", CreatedAt: T0})
		}(i)
	}
	wg.Wait()
	won := 0
	for i := range n {
		if errs[i] == nil {
			won++
			continue
		}
		assert.True(t, domain.HasCode(errs[i], catalog.CodeVersionTaken), "%v", errs[i])
	}
	assert.Equal(t, 1, won, "one create of a version wins")

	rels := make([]catalog.Release, n)
	revs := make([]catalog.Revision, n)
	errs = make([]error, 2*n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rels[i], errs[i] = s.CreateRelease(ctx, catalog.Release{App: "care", Version: fmt.Sprintf("1.%d.0", i), Digest: "d1", CreatedAt: T0})
			if errs[i] == nil {
				revs[i], errs[n+i] = s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: rels[i].Version,
					Settings: domain.AppSettings{App: "care"}, CreatedAt: T0})
			}
		}(i)
	}
	wg.Wait()
	revSeen := map[int]bool{}
	for i := range n {
		require.NoError(t, errs[i])
		require.NoError(t, errs[n+i])
		revSeen[revs[i].Number] = true
	}
	for v := 1; v <= n; v++ {
		assert.True(t, revSeen[v], "revision r%d assigned once", v)
	}
}

// testRevisions: a revision is (release, settings snapshot), rN per app;
// it needs its release; it keeps the settings it was given whatever the
// app's settings do next; it is the store's own copy; listing is by app then
// number.
func testRevisions(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, _, err := s.PutBuild(ctx, careBuild("d1"))
	require.NoError(t, err)
	rel, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)

	_, err = s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: "2.0.0", CreatedAt: T0})
	assert.True(t, domain.HasCode(err, "not_found.release"), "a revision needs its release: %v", err)

	settings, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars: map[string]string{"TENANT": "acme"}, UpdatedAt: T0})
	require.NoError(t, err)
	reqs := []domain.Detail{domain.FieldDetail("vars.REGION", "required", "REGION is not set")}
	r1, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: rel.Version, SettingsVersion: settings.Version,
		Settings: settings, Requirements: reqs, CreatedAt: T0, CreatedBy: "op-1"})
	require.NoError(t, err)
	assert.Equal(t, 1, r1.Number)
	settings.Vars["TENANT"] = "mutated" // the caller's snapshot is theirs
	reqs[0].Message = "mutated"

	_, err = catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Vars: map[string]string{"TENANT": "globex"}, UpdatedAt: T0.Add(time.Minute)})
	require.NoError(t, err)

	got, err := s.GetRevision(ctx, "care", 1)
	require.NoError(t, err)
	assert.Equal(t, rel.Version, got.ReleaseVersion)
	assert.Equal(t, 1, got.SettingsVersion)
	assert.True(t, got.HasSettings())
	assert.Equal(t, map[string]string{"TENANT": "acme"}, got.Settings.Vars, "a revision keeps its snapshot")
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, got.Settings.Roles)
	require.Len(t, got.Requirements, 1)
	assert.Equal(t, "REGION is not set", got.Requirements[0].Message)
	assert.Equal(t, "vars.REGION", got.Requirements[0].Field)
	assert.Equal(t, "op-1", got.CreatedBy)
	assert.True(t, got.CreatedAt.Equal(T0))
	got.Settings.Vars["TENANT"] = "reader-mutated" // nor a reader's
	again, err := s.GetRevision(ctx, "care", 1)
	require.NoError(t, err)
	assert.Equal(t, "acme", again.Settings.Vars["TENANT"])

	r2, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: rel.Version, Settings: domain.AppSettings{App: "care"}, CreatedAt: T0.Add(time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, 2, r2.Number, "the same release may be revised again")
	got, err = s.GetRevision(ctx, "care", 2)
	require.NoError(t, err)
	assert.False(t, got.HasSettings(), "no settings record: version 0")
	assert.Empty(t, got.Requirements)

	_, err = s.GetRevision(ctx, "care", 3)
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
	list, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []int{1, 2}, []int{list[0].Number, list[1].Number})
	assert.Equal(t, "acme", list[0].Settings.Vars["TENANT"])
	none, err := s.ListRevisions(ctx, "nope")
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)
}

// normRelease drops what a store may represent differently (time zone).
func normRelease(r catalog.Release) catalog.Release {
	r.CreatedAt = r.CreatedAt.UTC()
	return r
}

// testPublish: the Publish fixture leaves a build, a release (N.0.0, N one
// past the app's count) and the next revision over it with the app's
// current settings, and latest on it.
func testPublish(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	m, a := raw(`{"app":"care"}`), []byte("js")
	rev := Publish(t, s, "care", m, a)
	assert.Equal(t, 1, rev.Number)
	assert.False(t, rev.HasSettings())
	assert.Equal(t, "care", rev.Settings.App)
	rel, err := s.GetRelease(ctx, "care", rev.ReleaseVersion)
	require.NoError(t, err)
	assert.Equal(t, domain.BundleHash(m, a), rel.Digest, "the digest is computed")
	b, err := s.GetBuild(ctx, "care", rel.Digest)
	require.NoError(t, err)
	assert.Equal(t, a, b.Artifact)

	_, err = catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"K": "v"}, UpdatedAt: T0})
	require.NoError(t, err)
	rev = Publish(t, s, "care", raw(`{"app":"care","v":2}`), a)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, "2.0.0", rev.ReleaseVersion)
	assert.Equal(t, 1, rev.SettingsVersion, "the app's current settings")
	assert.Equal(t, "v", rev.Settings.Vars["K"])
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0}, l)
}

// testReleasePackage: a release records its package (the tarball's name,
// ref, integrity and size; docs/2026-10-10-design-application.md §8) as given, by
// CreateRelease and by a minted release of PublishBuild; a reused release
// keeps its own; a release without one reads the zero value.
func testReleasePackage(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	for _, d := range []string{"d1", "d2"} {
		_, _, err := s.PutBuild(ctx, careBuild(d))
		require.NoError(t, err)
	}
	pkg := catalog.PackageRef{Name: "@arbor/care", Ref: "sha256:aa", Integrity: "sha512-AAAA", Size: 1234}
	r, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: "d1", CreatedAt: T0, Package: pkg})
	require.NoError(t, err)
	assert.Equal(t, pkg, r.Package)
	got, err := s.GetRelease(ctx, "care", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, pkg, got.Package, "read back as stored")

	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.1.0", Digest: "d2", CreatedAt: T0})
	require.NoError(t, err)
	bare, err := s.GetRelease(ctx, "care", "1.1.0")
	require.NoError(t, err)
	assert.Equal(t, catalog.PackageRef{}, bare.Package, "a release without a package")

	p := publishOf("pub", "d1", "2.0.0", domain.AppSettings{}, "latest")
	p.Package = catalog.PackageRef{Name: "@acme/pub", Ref: "sha256:bb", Integrity: "sha512-BBBB", Size: 99}
	out, err := s.PublishBuild(ctx, p)
	require.NoError(t, err)
	require.True(t, out.ReleaseCreated)
	assert.Equal(t, p.Package, out.Release.Package, "a minted release carries the publish's package")
	again := publishOf("pub", "d1", "2.0.0", domain.AppSettings{}, "latest")
	again.Package = catalog.PackageRef{Name: "@acme/pub", Ref: "sha256:cc", Integrity: "sha512-CCCC", Size: 1}
	out, err = s.PublishBuild(ctx, again)
	require.NoError(t, err)
	assert.False(t, out.ReleaseCreated)
	assert.Equal(t, p.Package, out.Release.Package, "a reused release keeps its own package")

	list, err := s.ListReleases(ctx, "")
	require.NoError(t, err)
	byVersion := map[string]catalog.PackageRef{}
	for _, r := range list {
		byVersion[r.App+"@"+r.Version] = r.Package
	}
	assert.Equal(t, pkg, byVersion["care@1.0.0"], "the listing carries the package")
	assert.Equal(t, p.Package, byVersion["pub@2.0.0"])
}
