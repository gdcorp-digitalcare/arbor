package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- labels -----------------------------------------------------------------

const labelCols = "app, label, revision, updated_at, updated_by"

func scanLabel(r pgx.Row) (catalog.Label, error) {
	var l catalog.Label
	err := r.Scan(&l.App, &l.Label, &l.Revision, &l.UpdatedAt, &l.By)
	l.UpdatedAt = l.UpdatedAt.UTC()
	return l, err
}

func (s *Store) PutLabel(ctx context.Context, l catalog.Label) error {
	l = catalog.MicroLabel(l)
	if err := done(ctx, "put label"); err != nil {
		return err
	}
	if err := putLabel(ctx, s.pool, l); err != nil {
		return fail(ctx, "put label", err)
	}
	return nil
}

func putLabel(ctx context.Context, q querier, l catalog.Label) error {
	_, err := q.Exec(ctx, `INSERT INTO catalog_label (app, label, revision, updated_at, updated_by) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (app, label) DO UPDATE SET revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		l.App, l.Label, l.Revision, l.UpdatedAt, l.By)
	return err
}

func (s *Store) DeleteLabel(ctx context.Context, app, label string) (bool, error) {
	if err := done(ctx, "delete label"); err != nil {
		return false, err
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM catalog_label WHERE app = $1 AND label = $2`, app, label)
	if err != nil {
		return false, fail(ctx, "delete label", err)
	}
	return res.RowsAffected() > 0, nil
}

func (s *Store) GetLabel(ctx context.Context, app, label string) (catalog.Label, error) {
	if err := done(ctx, "get label"); err != nil {
		return catalog.Label{}, err
	}
	l, err := scanLabel(s.pool.QueryRow(ctx, `SELECT `+labelCols+` FROM catalog_label WHERE app = $1 AND label = $2`, app, label))
	if isNoRows(err) {
		return catalog.Label{}, domain.NotFound("label", app+"/"+label)
	}
	if err != nil {
		return catalog.Label{}, fail(ctx, "get label", err)
	}
	return l, nil
}

func (s *Store) ListLabels(ctx context.Context, app string) ([]catalog.Label, error) {
	return collect(ctx, s, "list labels", `SELECT `+labelCols+` FROM catalog_label WHERE ($1 = '' OR app = $1) ORDER BY app, label`, scanLabel, app)
}
