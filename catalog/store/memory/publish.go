package memory

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Publishing under the store's one lock: the operation decides on what it
// reads, checks each internal write's stage (the stage hook, the done
// context, FailNext and FailWhen as "<op>/<stage>") before it, and applies
// nothing until every stage has passed, so a failed one leaves nothing.

// OnStage calls fn(op, stage) before each internal write of PublishBuild
// and ReviseRelease (catalogtest.Staged); nil clears it. fn is called under
// the store's lock, so it must not call the store.
func (s *Store) OnStage(fn func(op, stage string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStage = fn
}

// stage checks the failure modes for an internal write; the caller holds
// the lock.
func (s *Store) stage(ctx context.Context, op, stage string) error {
	if s.onStage != nil {
		s.onStage(op, stage)
	}
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("catalog store unavailable: the caller's context is done", err)
	}
	name := op + "/" + stage
	for i, f := range s.faults {
		if f.op == name {
			s.faults = append(s.faults[:i:i], s.faults[i+1:]...)
			return f.err
		}
	}
	if s.when != nil {
		if err := s.when(name); err != nil {
			return err
		}
	}
	return nil
}

// labeled is the labels of app consulted for label, each with its
// revision; a label naming a missing revision or release is left out.
func (s *Store) labeled(app, label string) []catalog.Labeled {
	var out []catalog.Labeled
	for _, l := range catalog.ConsultedLabels(label) {
		p, ok := s.labels[app+"/"+l]
		if !ok {
			continue
		}
		rev, ok := s.revisions[app][p.Revision]
		if !ok {
			continue
		}
		if _, ok := s.releases[app][rev.ReleaseVersion]; !ok {
			continue
		}
		out = append(out, catalog.Labeled{Label: l, Revision: rev})
	}
	return out
}

// settingsVersion is the app's effective settings version: the sum of its
// documents' (0: none).
func (s *Store) settingsVersion(app string) int {
	n := 0
	for _, d := range s.settings[app] {
		n += d.Version
	}
	return n
}

func nextRevision(m map[int]catalog.Revision) int {
	n := 1
	for v := range m {
		n = max(n, v+1)
	}
	return n
}

// revise decides the revision and the label on top of release (minted
// or not), checking their stages; it applies nothing.
func (s *Store) revise(ctx context.Context, op string, out *catalog.Published, labeled []catalog.Labeled, settings domain.AppSettings,
	reqs []domain.Detail, label string, at catalog.Revision) error {
	app := out.Release.App
	if n, ok := catalog.ReusedRevision(labeled, out.Release.Version, settings.Version); ok {
		out.Revision = copyRevision(s.revisions[app][n])
	} else {
		if err := s.stage(ctx, op, catalog.StageRevision); err != nil {
			return err
		}
		at.App, at.Number, at.ReleaseVersion = app, nextRevision(s.revisions[app]), out.Release.Version
		at.SettingsVersion, at.Settings, at.Requirements = settings.Version, cloneSettings(settings), reqs
		out.Revision, out.RevisionCreated = copyRevision(at), true
	}
	if label != "" {
		if err := s.stage(ctx, op, catalog.StageLabel); err != nil {
			return err
		}
		out.Label, out.Moved = catalog.Label{App: app, Label: label, Revision: out.Revision.Number, UpdatedAt: at.CreatedAt, By: at.CreatedBy}, true
	}
	return nil
}

// apply writes what an operation decided.
func (s *Store) apply(out catalog.Published, build *catalog.Build) {
	if build != nil {
		s.builds[buildKey(build.App, build.Digest)] = copyBuild(*build)
	}
	app := out.Revision.App
	if out.ReleaseCreated {
		if s.releases[app] == nil {
			s.releases[app] = map[string]catalog.Release{}
		}
		s.releases[app][out.Release.Version] = out.Release
	}
	if out.RevisionCreated {
		if s.revisions[app] == nil {
			s.revisions[app] = map[int]catalog.Revision{}
		}
		s.revisions[app][out.Revision.Number] = copyRevision(out.Revision)
		s.bringLatest(app, out.Revision.CreatedBy, out.Revision.CreatedAt)
	}
	if out.Moved {
		s.labels[app+"/"+out.Label.Label] = out.Label
	}
}

func (s *Store) PublishBuild(ctx context.Context, p catalog.BuildPublish) (catalog.Published, error) {
	p.Settings = catalog.MicroSettings(p.Settings)
	p.Build = catalog.MicroBuild(p.Build)
	if err := catalog.CheckVersion(p.Version); err != nil {
		return catalog.Published{}, err
	}
	const op = "PublishBuild"
	if err := s.enter(ctx, op); err != nil {
		return catalog.Published{}, err
	}
	defer s.mu.Unlock()
	app, digest := p.Build.App, p.Build.Digest
	if err := catalog.CheckSettingsVersion(app, p.Settings.Version, s.settingsVersion(app)); err != nil {
		return catalog.Published{}, err
	}
	var out catalog.Published
	var newBuild *catalog.Build
	if cur, ok := s.builds[buildKey(app, digest)]; ok {
		out.Build = cur
	} else {
		if err := s.stage(ctx, op, catalog.StageBuild); err != nil {
			return catalog.Published{}, err
		}
		b := copyBuild(p.Build)
		newBuild, out.Build, out.BuildCreated = &b, b, true
	}
	out.Build.Artifact, out.Build.Source, out.Build.SourceMap = nil, nil, nil

	labeled := s.labeled(app, p.Label)
	cur, ok := s.releases[app][p.Version]
	reused, err := catalog.CheckReleaseVersion(cur, ok, digest)
	if err != nil {
		return catalog.Published{}, err
	}
	if reused {
		out.Release = cur
	} else {
		if err := s.stage(ctx, op, catalog.StageRelease); err != nil {
			return catalog.Published{}, err
		}
		out.Release = catalog.Release{App: app, Version: p.Version, Digest: digest,
			CreatedAt: p.Build.CreatedAt, CreatedBy: p.Build.CreatedBy, Note: p.Note, Package: p.Package}
		out.ReleaseCreated = true
	}
	if err := s.revise(ctx, op, &out, labeled, p.Settings, p.Requirements, p.Label,
		catalog.Revision{CreatedAt: p.Build.CreatedAt, CreatedBy: p.Build.CreatedBy}); err != nil {
		return catalog.Published{}, err
	}
	s.apply(out, newBuild)
	return out, nil
}

func (s *Store) ReviseRelease(ctx context.Context, r catalog.Revise) (catalog.Published, error) {
	r.Settings = catalog.MicroSettings(r.Settings)
	r.CreatedAt = catalog.Micro(r.CreatedAt)
	const op = "ReviseRelease"
	if err := s.enter(ctx, op); err != nil {
		return catalog.Published{}, err
	}
	defer s.mu.Unlock()
	rel, ok := s.releases[r.App][r.Release]
	if !ok {
		return catalog.Published{}, domain.NotFound("release", r.App+"/"+r.Release)
	}
	latest := ""
	for _, p := range s.labeled(r.App, "") {
		latest = p.Revision.ReleaseVersion
	}
	if err := catalog.CheckLatestRuns(r.App, r.LatestRuns, latest); err != nil {
		return catalog.Published{}, err
	}
	if err := catalog.CheckSettingsVersion(r.App, r.Settings.Version, s.settingsVersion(r.App)); err != nil {
		return catalog.Published{}, err
	}
	out := catalog.Published{Release: rel}
	if err := s.revise(ctx, op, &out, s.labeled(r.App, r.Label), r.Settings, r.Requirements, r.Label,
		catalog.Revision{CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, Note: r.Note}); err != nil {
		return catalog.Published{}, err
	}
	s.apply(out, nil)
	return out, nil
}
