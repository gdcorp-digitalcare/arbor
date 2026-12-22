package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
)

// ---- providers --------------------------------------------------------------

func (s *Store) PutProvider(ctx context.Context, p catalog.Provider) error {
	p = catalog.MicroProvider(p)
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put provider", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_provider (name, body) VALUES (?, ?)
			ON CONFLICT (name) DO UPDATE SET body = excluded.body`, p.Name, string(body))
		return err
	})
}

func (s *Store) GetProvider(ctx context.Context, name string) (catalog.Provider, error) {
	var out catalog.Provider
	err := s.inTx(ctx, "get provider", func(tx *sql.Tx) error {
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM catalog_provider WHERE name = ?`, name).Scan(&body)
		if isNoRows(err) {
			return catalog.ProviderNotFound(name)
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), &out)
	})
	return out, err
}

func (s *Store) ListProviders(ctx context.Context) ([]catalog.Provider, error) {
	out := []catalog.Provider{}
	err := s.inTx(ctx, "list providers", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT body FROM catalog_provider ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				return err
			}
			var p catalog.Provider
			if err := json.Unmarshal([]byte(body), &p); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) DeleteProvider(ctx context.Context, name string) (bool, error) {
	var deleted bool
	err := s.inTx(ctx, "delete provider", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM catalog_provider WHERE name = ?`, name)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		deleted = n > 0
		return err
	})
	return deleted, err
}
