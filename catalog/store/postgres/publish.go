package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Publishing in one transaction (catalog.Publishing) under the app's
// publish lock, so two publishes for one app run one after the other and
// the second reads what the first committed: it reads the labels it
// consults, the settings version and the rows it may reuse, decides, and
// writes, all inside it.

// OnStage calls fn(op, stage) before each internal write of PublishBuild
// and ReviseRelease (catalogtest.Staged); nil clears it.
func (s *Store) OnStage(fn func(op, stage string)) {
	if fn == nil {
		s.onStage.Store(nil)
		return
	}
	s.onStage.Store(&fn)
}

// stage runs the stage hook before an internal write; a context it left
// done fails the write, which rolls the transaction back.
func (s *Store) stage(ctx context.Context, op, stage string) error {
	if fn := s.onStage.Load(); fn != nil {
		(*fn)(op, stage)
	}
	return done(ctx, op)
}

// labeled is the labels of app consulted for label, each with its
// revision and the digest its release tags; a label naming a missing
// revision or release is left out.
func labeled(ctx context.Context, tx pgx.Tx, app, label string) ([]catalog.Labeled, error) {
	var out []catalog.Labeled
	for _, l := range catalog.ConsultedLabels(label) {
		var number int
		err := tx.QueryRow(ctx, `SELECT r.number FROM catalog_label p
			JOIN catalog_revision r ON r.app = p.app AND r.number = p.revision
			JOIN catalog_release rel ON rel.app = r.app AND rel.version = r.release_version
			WHERE p.app = $1 AND p.label = $2`, app, l).Scan(&number)
		if isNoRows(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rev, err := scanRevision(tx.QueryRow(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = $1 AND number = $2`, app, number))
		if err != nil {
			return nil, err
		}
		out = append(out, catalog.Labeled{Label: l, Revision: rev})
	}
	return out, nil
}

func settingsVersion(ctx context.Context, tx pgx.Tx, app string) (int, error) {
	v := 0
	err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(version), 0)::integer FROM catalog_settings WHERE app = $1`, app).Scan(&v)
	if err != nil && !isNoRows(err) {
		return 0, err
	}
	return v, nil
}

func getRelease(ctx context.Context, tx pgx.Tx, app string, version string) (catalog.Release, bool, error) {
	r, err := scanRelease(tx.QueryRow(ctx, `SELECT `+releaseCols+` FROM catalog_release WHERE app = $1 AND version = $2`, app, version))
	if isNoRows(err) {
		return catalog.Release{}, false, nil
	}
	return r, err == nil, err
}

// revise decides and writes the revision and the label on top of
// out.Release.
func (s *Store) revise(ctx context.Context, tx pgx.Tx, op string, out *catalog.Published, consulted []catalog.Labeled,
	settings domain.AppSettings, reqs []domain.Detail, label string, at catalog.Revision) error {
	app := out.Release.App
	if n, ok := catalog.ReusedRevision(consulted, out.Release.Version, settings.Version); ok {
		for _, p := range consulted {
			if p.Revision.Number == n {
				out.Revision = p.Revision
				break
			}
		}
	} else {
		if err := s.stage(ctx, op, catalog.StageRevision); err != nil {
			return err
		}
		at.App, at.ReleaseVersion, at.SettingsVersion, at.Settings, at.Requirements = app, out.Release.Version, settings.Version, settings, reqs
		rev, err := insertRevision(ctx, tx, at)
		if err != nil {
			return err
		}
		out.Revision, out.RevisionCreated = rev, true
	}
	if label != "" {
		if err := s.stage(ctx, op, catalog.StageLabel); err != nil {
			return err
		}
		l := catalog.Label{App: app, Label: label, Revision: out.Revision.Number, UpdatedAt: at.CreatedAt, By: at.CreatedBy}
		if err := putLabel(ctx, tx, l); err != nil {
			return err
		}
		out.Label, out.Moved = l, true
	}
	return nil
}

func (s *Store) PublishBuild(ctx context.Context, p catalog.BuildPublish) (catalog.Published, error) {
	p.Settings = catalog.MicroSettings(p.Settings)
	p.Build = catalog.MicroBuild(p.Build)
	if err := catalog.CheckVersion(p.Version); err != nil {
		return catalog.Published{}, err
	}
	const op = "PublishBuild"
	var out catalog.Published
	err := s.inTx(ctx, "publish build", func(tx pgx.Tx) error {
		out = catalog.Published{}
		app, digest := p.Build.App, p.Build.Digest
		if err := lock(ctx, tx, publishLock, app); err != nil {
			return err
		}
		current, err := settingsVersion(ctx, tx, app)
		if err != nil {
			return err
		}
		if err := catalog.CheckSettingsVersion(app, p.Settings.Version, current); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_build WHERE app = $1 AND digest = $2)`, app, digest).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if err := s.stage(ctx, op, catalog.StageBuild); err != nil {
				return err
			}
		}
		b, created, err := putBuild(ctx, tx, p.Build)
		if err != nil {
			return err
		}
		b.Artifact, b.Source, b.SourceMap = nil, nil, nil
		out.Build, out.BuildCreated = b, created

		consulted, err := labeled(ctx, tx, app, p.Label)
		if err != nil {
			return err
		}
		cur, ok, err := getRelease(ctx, tx, app, p.Version)
		if err != nil {
			return err
		}
		reused, err := catalog.CheckReleaseVersion(cur, ok, digest)
		if err != nil {
			return err
		}
		if reused {
			out.Release = cur
		} else {
			if err := s.stage(ctx, op, catalog.StageRelease); err != nil {
				return err
			}
			rel, err := insertRelease(ctx, tx, catalog.Release{App: app, Version: p.Version, Digest: digest, CreatedAt: p.Build.CreatedAt, CreatedBy: p.Build.CreatedBy, Note: p.Note, Package: p.Package})
			if err != nil {
				return err
			}
			rel.CreatedAt = rel.CreatedAt.UTC()
			out.Release, out.ReleaseCreated = rel, true
		}
		return s.revise(ctx, tx, op, &out, consulted, p.Settings, p.Requirements, p.Label,
			catalog.Revision{CreatedAt: p.Build.CreatedAt, CreatedBy: p.Build.CreatedBy})
	})
	if err != nil {
		return catalog.Published{}, err
	}
	return out, nil
}

func (s *Store) ReviseRelease(ctx context.Context, r catalog.Revise) (catalog.Published, error) {
	r.Settings = catalog.MicroSettings(r.Settings)
	r.CreatedAt = catalog.Micro(r.CreatedAt)
	const op = "ReviseRelease"
	var out catalog.Published
	err := s.inTx(ctx, "revise release", func(tx pgx.Tx) error {
		out = catalog.Published{}
		if err := lock(ctx, tx, publishLock, r.App); err != nil {
			return err
		}
		rel, ok, err := getRelease(ctx, tx, r.App, r.Release)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("release", r.App+"/"+r.Release)
		}
		latest, err := labeled(ctx, tx, r.App, "")
		if err != nil {
			return err
		}
		runs := ""
		for _, p := range latest {
			runs = p.Revision.ReleaseVersion
		}
		if err := catalog.CheckLatestRuns(r.App, r.LatestRuns, runs); err != nil {
			return err
		}
		current, err := settingsVersion(ctx, tx, r.App)
		if err != nil {
			return err
		}
		if err := catalog.CheckSettingsVersion(r.App, r.Settings.Version, current); err != nil {
			return err
		}
		consulted, err := labeled(ctx, tx, r.App, r.Label)
		if err != nil {
			return err
		}
		out.Release = rel
		return s.revise(ctx, tx, op, &out, consulted, r.Settings, r.Requirements, r.Label,
			catalog.Revision{CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, Note: r.Note})
	})
	if err != nil {
		return catalog.Published{}, err
	}
	return out, nil
}
