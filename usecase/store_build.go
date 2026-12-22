package usecase

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// built is what the node's own build produced, the only thing storeBuild
// takes: Arbor compiles every version itself from sources (model.md §6) and
// never accepts prebuilt code, so nothing outside Build reaches this.
type built struct {
	manifest  json.RawMessage
	artifact  []byte
	sourceMap []byte
	source    catalog.Source
}

// stored is where a publish landed.
type stored struct {
	release  catalog.Release
	revision catalog.Revision
	// reused: the app had already released this build under the version,
	// so none was minted (a restart rebuilding unchanged sources).
	reused bool
	// buildReused: the build row already existed (by digest).
	buildReused bool
	digest      string
}

// storeBuild stores what the node built (model.md §6 "Builds, releases,
// revisions"): put is every Save's build row, release tags it (the
// editor's Release), and do is the one-shot publish that seed, boot and
// `arbor run` keep — build, release, revision, label.
type storeBuild struct {
	Coord   catalog.Store
	Clock   domain.Clock
	Modules domain.ModuleCatalog // the node's modules, checked at publish (reviseRelease)
	Caps    []string             // the node's capabilities (catalog.RequirementsOf)
	Walk    *domain.SettingsWalk // the configuration's walk (catalog.RequirementsOf)
	Admits  catalog.IngressKindAdmits
}

// put stores the build row by digest (domain.BundleHash of manifest and
// artifact; sources are part of the record, not of the digest). reused: the
// app already had this digest — the Save changed nothing that runs.
func (u storeBuild) put(ctx context.Context, b built) (manifest domain.Manifest, stored catalog.Build, reused bool, err error) {
	manifest, err = domain.ParseManifest(b.manifest)
	if err != nil {
		return domain.Manifest{}, catalog.Build{}, false, err
	}
	app := manifest.App
	digest := domain.BundleHash(b.manifest, b.artifact)
	stored, created, err := u.Coord.PutBuild(ctx, catalog.Build{
		App: app, Digest: digest,
		Manifest:  append(json.RawMessage(nil), b.manifest...),
		Artifact:  append([]byte(nil), b.artifact...),
		Source:    copySource(&b.source),
		SourceMap: copyBytes(b.sourceMap),
		Contract:  domain.ContractOf(manifest).Hash(),
		CreatedAt: u.Clock.Now(), CreatedBy: domain.IdentityFrom(ctx).Subject,
	})
	if err != nil {
		return domain.Manifest{}, catalog.Build{}, false, err
	}
	return manifest, stored, !created, nil
}

// release tags the build digest of app as release version with note
// (Build.releaseVersion decided the version and checked the rules).
// reused: the app already released this digest under it, which is the
// release (releasing an unchanged build twice mints nothing; its note
// stays). The store refuses a version taken since (conflict.version_taken).
func (u storeBuild) release(ctx context.Context, app, digest, version string, reused bool, note string, pkg catalog.PackageRef) (catalog.Release, error) {
	if reused {
		return u.Coord.GetRelease(ctx, app, version)
	}
	return u.Coord.CreateRelease(ctx, catalog.Release{App: app, Version: version, Digest: digest, Note: note,
		CreatedAt: u.Clock.Now(), CreatedBy: domain.IdentityFrom(ctx).Subject, Package: pkg})
}

// do publishes a build the way the one-shot publish does (stage i, kept for
// seed, boot and `arbor run`): the build row, release version tagging it, a
// revision of that release with the app's current settings, and the
// label moved to it, as one operation of the store
// (catalog.Publishing.PublishBuild): all of it lands or none of it does.
//
// The checks run here first, on the settings as read now (the node's
// modules accept the bundle's declarations; what the settings leave
// unsatisfied is recorded, never blocking); the store decides the reuse
// (a restart that publishes unchanged code mints nothing; a changed
// settings record with unchanged code is a new revision of the same
// release) on the rows it reads itself, and refuses when the settings
// moved since this read (catalog.CodeSettingsMoved), when this reads again
// and retries.
func (u storeBuild) do(ctx context.Context, b built, version, label, note string, pkg catalog.PackageRef) (stored, error) {
	manifest, err := domain.ParseManifest(b.manifest)
	if err != nil {
		return stored{}, err
	}
	app, digest := manifest.App, domain.BundleHash(b.manifest, b.artifact)
	build := catalog.Build{
		App: app, Digest: digest,
		Manifest:  append(json.RawMessage(nil), b.manifest...),
		Artifact:  append([]byte(nil), b.artifact...),
		Source:    copySource(&b.source),
		SourceMap: copyBytes(b.sourceMap),
		Contract:  domain.ContractOf(manifest).Hash(),
		CreatedAt: u.Clock.Now(), CreatedBy: domain.IdentityFrom(ctx).Subject,
	}
	for attempt := 1; ; attempt++ {
		settings, reqs, err := revisionTerms(ctx, u.Coord, u.Modules, u.Walk, u.Caps, nil, app, manifest, false)
		if err != nil {
			return stored{}, err
		}
		if err := kindRefusal(ctx, u.Coord, u.Admits, app, label, manifest); err != nil {
			return stored{}, err
		}
		pub, err := u.Coord.PublishBuild(ctx, catalog.BuildPublish{Build: build, Version: version, Note: note, Package: pkg, Settings: settings, Requirements: reqs,
			Label: label})
		if readsMoved(err) && attempt < publishAttempts {
			continue
		}
		if err != nil {
			return stored{}, err
		}
		return stored{release: pub.Release, revision: pub.Revision, reused: !pub.ReleaseCreated, buildReused: !pub.BuildCreated, digest: digest}, nil
	}
}

// copySource returns an independent copy of src (nil stays nil) so the stored
// version never shares a map with the caller.
func copySource(src *catalog.Source) *catalog.Source {
	if src == nil {
		return nil
	}
	out := &catalog.Source{Entry: src.Entry, Files: make(map[string]string, len(src.Files))}
	for p, s := range src.Files {
		out.Files[p] = s
	}
	return out
}

func copyBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}
