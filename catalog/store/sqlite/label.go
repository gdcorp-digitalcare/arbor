package sqlite

import (
	"context"
	"database/sql"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- labels -----------------------------------------------------------------

func (s *Store) PutLabel(ctx context.Context, l catalog.Label) error {
	l = catalog.MicroLabel(l)
	return s.inTx(ctx, "put label", func(tx *sql.Tx) error { return putLabel(ctx, tx, l) })
}

func putLabel(ctx context.Context, tx *sql.Tx, l catalog.Label) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_label (app, label, revision, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (app, label) DO UPDATE SET revision = excluded.revision, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		l.App, l.Label, l.Revision, ns(l.UpdatedAt), l.By)
	return err
}

func (s *Store) DeleteLabel(ctx context.Context, app, label string) (bool, error) {
	var deleted bool
	err := s.inTx(ctx, "delete label", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM catalog_label WHERE app = ? AND label = ?`, app, label)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		deleted = n > 0
		return err
	})
	return deleted, err
}

func scanLabel(r scanner) (catalog.Label, error) {
	var l catalog.Label
	var at int64
	err := r.Scan(&l.App, &l.Label, &l.Revision, &at, &l.By)
	l.UpdatedAt = fromNS(at)
	return l, err
}

func (s *Store) GetLabel(ctx context.Context, app, label string) (catalog.Label, error) {
	var out catalog.Label
	err := s.inTx(ctx, "get label", func(tx *sql.Tx) error {
		l, err := scanLabel(tx.QueryRowContext(ctx, `SELECT app, label, revision, updated_at, updated_by FROM catalog_label WHERE app = ? AND label = ?`, app, label))
		if isNoRows(err) {
			return domain.NotFound("label", app+"/"+label)
		}
		out = l
		return err
	})
	return out, err
}

func (s *Store) ListLabels(ctx context.Context, app string) ([]catalog.Label, error) {
	out := []catalog.Label{}
	err := s.inTx(ctx, "list labels", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT app, label, revision, updated_at, updated_by FROM catalog_label WHERE (? = '' OR app = ?) ORDER BY app, label`, app, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			l, err := scanLabel(rows)
			if err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	return out, err
}
