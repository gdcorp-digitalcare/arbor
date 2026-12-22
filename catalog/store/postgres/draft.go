package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Drafts (catalog.Drafts) and PublishDraft. A put and a publish run under
// the app's publish lock, so they are ordered against each other and
// against the other publishes; the publish also takes the app's settings
// lock (after the publish lock, the one order every caller takes them in)
// before it reads the settings record it may write. It reads the draft,
// the settings record and the revisions, decides
// (catalog.PlanDraftPublish), and writes, in one transaction.

const draftCols = "app, version, base_settings, base_revision, settings, release, labels, ingresses, note, updated_by, updated_at, staged"

func scanDraft(r pgx.Row) (catalog.Draft, error) {
	var d catalog.Draft
	var settings, labels, ingresses, staged []byte
	if err := r.Scan(&d.App, &d.Version, &d.BaseSettings, &d.BaseRevision, &settings, &d.Release, &labels, &ingresses, &d.Note, &d.UpdatedBy, &d.UpdatedAt, &staged); err != nil {
		return catalog.Draft{}, err
	}
	if err := json.Unmarshal(staged, &d.Staged); err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: decode draft staged", err)
	}
	if err := json.Unmarshal(settings, &d.Settings); err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: decode draft settings", err)
	}
	if err := json.Unmarshal(labels, &d.Labels); err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: decode draft labels", err)
	}
	if err := json.Unmarshal(ingresses, &d.Ingresses); err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: decode draft ingresses", err)
	}
	d.UpdatedAt = d.UpdatedAt.UTC()
	d.Settings.UpdatedAt = d.Settings.UpdatedAt.UTC()
	return d, nil
}

// getDraft is the app's draft; ok false when it has none.
func getDraft(ctx context.Context, q querier, app string) (catalog.Draft, bool, error) {
	d, err := scanDraft(q.QueryRow(ctx, `SELECT `+draftCols+` FROM catalog_draft WHERE app = $1`, app))
	if isNoRows(err) {
		return catalog.Draft{}, false, nil
	}
	return d, err == nil, err
}

// newestRevision is the app's newest revision; ok false when it has none.
func newestRevision(ctx context.Context, tx pgx.Tx, app string) (catalog.Revision, bool, error) {
	r, err := scanRevision(tx.QueryRow(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = $1 ORDER BY number DESC LIMIT 1`, app))
	if isNoRows(err) {
		return catalog.Revision{}, false, nil
	}
	return r, err == nil, err
}

func (s *Store) GetDraft(ctx context.Context, app string) (catalog.Draft, error) {
	if err := done(ctx, "get draft"); err != nil {
		return catalog.Draft{}, err
	}
	d, ok, err := getDraft(ctx, s.pool, app)
	if err != nil {
		return catalog.Draft{}, fail(ctx, "get draft", err)
	}
	if !ok {
		return catalog.Draft{}, catalog.DraftNotFound(app)
	}
	return d, nil
}

func (s *Store) PutDraft(ctx context.Context, d catalog.Draft) (catalog.Draft, error) {
	d = catalog.MicroDraft(d)
	settings, err := json.Marshal(d.Settings)
	if err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: encode draft settings", err)
	}
	labels, err := json.Marshal(d.Labels)
	if err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: encode draft labels", err)
	}
	ingresses, err := json.Marshal(d.Ingresses)
	if err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: encode draft ingresses", err)
	}
	staged, err := json.Marshal(d.Staged)
	if err != nil {
		return catalog.Draft{}, domain.Internal("catalog postgres: encode draft staged", err)
	}
	var out catalog.Draft
	err = s.inTx(ctx, "put draft", func(tx pgx.Tx) error {
		if err := lock(ctx, tx, publishLock, d.App); err != nil {
			return err
		}
		current, err := settingsVersion(ctx, tx, d.App)
		if err != nil {
			return err
		}
		newest, _, err := newestRevision(ctx, tx, d.App)
		if err != nil {
			return err
		}
		if err := catalog.CheckDraftBase(d, current, newest.Number); err != nil {
			return err
		}
		out, err = scanDraft(tx.QueryRow(ctx, `INSERT INTO catalog_draft (`+draftCols+`)
			VALUES ($1, 1, $2, $3, $4::jsonb, $5, $6::jsonb, $7::jsonb, $8, $9, $10, $11::jsonb)
			ON CONFLICT (app) DO UPDATE SET version = catalog_draft.version + 1, base_settings = EXCLUDED.base_settings,
			base_revision = EXCLUDED.base_revision, settings = EXCLUDED.settings, release = EXCLUDED.release,
			labels = EXCLUDED.labels, ingresses = EXCLUDED.ingresses, note = EXCLUDED.note,
			updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at, staged = EXCLUDED.staged
			RETURNING `+draftCols,
			d.App, d.BaseSettings, d.BaseRevision, string(settings), d.Release, string(labels), string(ingresses),
			d.Note, d.UpdatedBy, d.UpdatedAt, string(staged)))
		return err
	})
	if err != nil {
		return catalog.Draft{}, err
	}
	return out, nil
}

func (s *Store) DeleteDraft(ctx context.Context, app string) (bool, error) {
	if err := done(ctx, "delete draft"); err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM catalog_draft WHERE app = $1`, app)
	if err != nil {
		return false, fail(ctx, "delete draft", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) PublishDraft(ctx context.Context, cmd catalog.PublishDraftCmd) (catalog.Revision, error) {
	cmd.CreatedAt = catalog.Micro(cmd.CreatedAt)
	const op = "PublishDraft"
	var out catalog.Revision
	err := s.inTx(ctx, "publish draft", func(tx pgx.Tx) error {
		out = catalog.Revision{}
		app := cmd.Draft.App
		if err := lock(ctx, tx, publishLock, app); err != nil {
			return err
		}
		if err := lock(ctx, tx, settingsLock, app); err != nil {
			return err
		}
		read, err := readForPublish(ctx, tx, app, cmd.Release)
		if err != nil {
			return err
		}
		plan, err := catalog.PlanDraftPublish(cmd, read)
		if err != nil {
			return err
		}
		if plan.WriteSettings {
			if err := s.stage(ctx, op, catalog.StageSettings); err != nil {
				return err
			}
			if err := putSettingsDoc(ctx, tx, plan.Overrides); err != nil {
				return err
			}
		}
		if plan.Mint {
			if err := s.stage(ctx, op, catalog.StageRevision); err != nil {
				return err
			}
			if cmd.Key != "" {
				var held bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_revision WHERE app = $1 AND publish_key = $2)`, app, cmd.Key).Scan(&held); err != nil {
					return err
				}
				if held {
					return domain.ErrIdempotencyKey()
				}
			}
			out, err = insertRevision(ctx, tx, catalog.Revision{App: app, ReleaseVersion: cmd.Release, SettingsVersion: plan.Settings.Version,
				Settings: plan.Settings, Requirements: cmd.Requirements, Note: cmd.Note, CreatedAt: cmd.CreatedAt, CreatedBy: cmd.CreatedBy, PublishKey: cmd.Key})
			if err != nil {
				return err
			}
			if out.Number != plan.Number {
				return domain.Internal(fmt.Sprintf("catalog postgres: publish draft minted %s, planned %s", catalog.RevisionName(out.Number), catalog.RevisionName(plan.Number)), nil)
			}
		} else if out, err = scanRevision(tx.QueryRow(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = $1 AND number = $2`, app, plan.Number)); err != nil {
			return err
		}
		if len(plan.Moves)+len(plan.Removes) > 0 {
			if err := s.stage(ctx, op, catalog.StageLabel); err != nil {
				return err
			}
			for _, l := range plan.Moves {
				if err := putLabel(ctx, tx, l); err != nil {
					return err
				}
			}
			for _, label := range plan.Removes {
				if _, err := tx.Exec(ctx, `DELETE FROM catalog_label WHERE app = $1 AND label = $2`, app, label); err != nil {
					return err
				}
			}
		}
		if len(plan.Ingresses) > 0 {
			if err := s.stage(ctx, op, catalog.StageIngress); err != nil {
				return err
			}
			for _, w := range plan.Ingresses {
				if err := writeIngress(ctx, tx, w); err != nil {
					return err
				}
			}
		}
		if err := s.stage(ctx, op, catalog.StageDraft); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM catalog_draft WHERE app = $1`, app)
		return err
	})
	if err != nil {
		return catalog.Revision{}, err
	}
	return out, nil
}

// readForPublish is what a draft publish decides on, read in its
// transaction.
func readForPublish(ctx context.Context, tx pgx.Tx, app string, release string) (catalog.PublishRead, error) {
	var read catalog.PublishRead
	d, ok, err := getDraft(ctx, tx, app)
	if err != nil {
		return read, err
	}
	if ok {
		read.Stored = &d
	}
	docs, err := settingsDocs(ctx, tx, app)
	if err != nil {
		return read, err
	}
	if read, err = catalog.ReadSettingsForPublish(read, app, docs); err != nil {
		return read, err
	}
	newest, ok, err := newestRevision(ctx, tx, app)
	if err != nil {
		return read, err
	}
	if ok {
		read.Newest = &newest
	}
	if _, read.HasRelease, err = getRelease(ctx, tx, app, release); err != nil {
		return read, err
	}
	if read.Ingresses, err = appIngresses(ctx, tx, app); err != nil {
		return read, err
	}
	rows, err := tx.Query(ctx, `SELECT number FROM catalog_revision WHERE app = $1`, app)
	if err != nil {
		return read, err
	}
	numbers, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return read, err
	}
	exists := make(map[int]bool, len(numbers))
	for _, n := range numbers {
		exists[n] = true
	}
	read.RevisionExists = func(n int) bool { return exists[n] }
	return read, nil
}
