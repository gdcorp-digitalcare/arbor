package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Drafts (catalog.Drafts) and PublishDraft, each one transaction on the
// node's one connection: the publish reads the draft, the settings record
// and the revisions, decides (catalog.PlanDraftPublish), and writes, all
// inside it.

const draftCols = "app, version, base_settings, base_revision, settings, release, labels, ingresses, note, updated_by, updated_at, staged"

func scanDraft(r scanner) (catalog.Draft, error) {
	var d catalog.Draft
	var settings, labels, ingresses, staged string
	var at int64
	if err := r.Scan(&d.App, &d.Version, &d.BaseSettings, &d.BaseRevision, &settings, &d.Release, &labels, &ingresses, &d.Note, &d.UpdatedBy, &at, &staged); err != nil {
		return catalog.Draft{}, err
	}
	if err := json.Unmarshal([]byte(staged), &d.Staged); err != nil {
		return catalog.Draft{}, fmt.Errorf("decode draft staged: %w", err)
	}
	if err := json.Unmarshal([]byte(settings), &d.Settings); err != nil {
		return catalog.Draft{}, fmt.Errorf("decode draft settings: %w", err)
	}
	if err := json.Unmarshal([]byte(labels), &d.Labels); err != nil {
		return catalog.Draft{}, fmt.Errorf("decode draft labels: %w", err)
	}
	if err := json.Unmarshal([]byte(ingresses), &d.Ingresses); err != nil {
		return catalog.Draft{}, fmt.Errorf("decode draft ingresses: %w", err)
	}
	d.UpdatedAt = fromNS(at)
	return d, nil
}

// getDraft is the app's draft; ok false when it has none.
func getDraft(ctx context.Context, tx *sql.Tx, app string) (catalog.Draft, bool, error) {
	d, err := scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM catalog_draft WHERE app = ?`, app))
	if isNoRows(err) {
		return catalog.Draft{}, false, nil
	}
	return d, err == nil, err
}

// newestRevision is the app's newest revision; ok false when it has none.
func newestRevision(ctx context.Context, tx *sql.Tx, app string) (catalog.Revision, bool, error) {
	r, err := scanRevision(tx.QueryRowContext(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = ? ORDER BY number DESC LIMIT 1`, app))
	if isNoRows(err) {
		return catalog.Revision{}, false, nil
	}
	return r, err == nil, err
}

func (s *Store) GetDraft(ctx context.Context, app string) (catalog.Draft, error) {
	var out catalog.Draft
	err := s.inTx(ctx, "get draft", func(tx *sql.Tx) error {
		d, ok, err := getDraft(ctx, tx, app)
		if err != nil {
			return err
		}
		if !ok {
			return catalog.DraftNotFound(app)
		}
		out = d
		return nil
	})
	return out, err
}

func (s *Store) PutDraft(ctx context.Context, d catalog.Draft) (catalog.Draft, error) {
	d = catalog.MicroDraft(d)
	var out catalog.Draft
	err := s.inTx(ctx, "put draft", func(tx *sql.Tx) error {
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
		prev, _, err := getDraft(ctx, tx, d.App)
		if err != nil {
			return err
		}
		d.Version = prev.Version + 1
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_draft (`+draftCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (app) DO UPDATE SET version = excluded.version, base_settings = excluded.base_settings,
			base_revision = excluded.base_revision, settings = excluded.settings, release = excluded.release,
			labels = excluded.labels, ingresses = excluded.ingresses, note = excluded.note,
			updated_by = excluded.updated_by, updated_at = excluded.updated_at, staged = excluded.staged`,
			d.App, d.Version, d.BaseSettings, d.BaseRevision, mustJSON(d.Settings), d.Release, mustJSON(d.Labels),
			mustJSON(d.Ingresses), d.Note, d.UpdatedBy, ns(d.UpdatedAt), mustJSON(d.Staged)); err != nil {
			return err
		}
		out, _, err = getDraft(ctx, tx, d.App)
		return err
	})
	return out, err
}

func (s *Store) DeleteDraft(ctx context.Context, app string) (bool, error) {
	var gone bool
	err := s.inTx(ctx, "delete draft", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM catalog_draft WHERE app = ?`, app)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		gone = n > 0
		return err
	})
	return gone, err
}

func (s *Store) PublishDraft(ctx context.Context, cmd catalog.PublishDraftCmd) (catalog.Revision, error) {
	cmd.CreatedAt = catalog.Micro(cmd.CreatedAt)
	const op = "PublishDraft"
	var out catalog.Revision
	err := s.inTx(ctx, "publish draft", func(tx *sql.Tx) error {
		app := cmd.Draft.App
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
				var held int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM catalog_revision WHERE app = ? AND publish_key = ?`, app, cmd.Key).Scan(&held); err != nil {
					return err
				}
				if held > 0 {
					return domain.ErrIdempotencyKey()
				}
			}
			out, err = insertRevision(ctx, tx, catalog.Revision{App: app, ReleaseVersion: cmd.Release, SettingsVersion: plan.Settings.Version,
				Settings: plan.Settings, Requirements: cmd.Requirements, Note: cmd.Note, CreatedAt: cmd.CreatedAt, CreatedBy: cmd.CreatedBy, PublishKey: cmd.Key})
			if err != nil {
				return err
			}
			if out.Number != plan.Number {
				return domain.Internal(fmt.Sprintf("catalog sqlite: publish draft minted %s, planned %s", catalog.RevisionName(out.Number), catalog.RevisionName(plan.Number)), nil)
			}
		} else if out, err = getRevision(ctx, tx, app, plan.Number); err != nil {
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
				if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_label WHERE app = ? AND label = ?`, app, label); err != nil {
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
		_, err = tx.ExecContext(ctx, `DELETE FROM catalog_draft WHERE app = ?`, app)
		return err
	})
	if err != nil {
		return catalog.Revision{}, err
	}
	return out, nil
}

// readForPublish is what a draft publish decides on, read in its
// transaction.
func readForPublish(ctx context.Context, tx *sql.Tx, app string, release string) (catalog.PublishRead, error) {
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
	numbers := map[int]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT number FROM catalog_revision WHERE app = ?`, app)
	if err != nil {
		return read, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return read, err
		}
		numbers[n] = true
	}
	read.RevisionExists = func(n int) bool { return numbers[n] }
	return read, rows.Err()
}
