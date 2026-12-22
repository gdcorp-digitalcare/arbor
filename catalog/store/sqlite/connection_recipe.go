package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- connection recipes -----------------------------------------------------

func (s *Store) PutConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) error {
	r = catalog.MicroRecipe(r)
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put connection recipe", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_connection_recipe (name, body) VALUES (?, ?)
			ON CONFLICT (name) DO UPDATE SET body = excluded.body`, r.Name, string(body))
		return err
	})
}

func (s *Store) AddConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) (bool, error) {
	r = catalog.MicroRecipe(r)
	body, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	var added bool
	err = s.inTx(ctx, "add connection recipe", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO catalog_connection_recipe (name, body) VALUES (?, ?)
			ON CONFLICT (name) DO NOTHING`, r.Name, string(body))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		added = n > 0
		return err
	})
	return added, err
}

func (s *Store) GetConnectionRecipe(ctx context.Context, name string) (catalog.ConnectionRecipe, error) {
	var out catalog.ConnectionRecipe
	err := s.inTx(ctx, "get connection recipe", func(tx *sql.Tx) error {
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM catalog_connection_recipe WHERE name = ?`, name).Scan(&body)
		if isNoRows(err) {
			return domain.RecipeNotFound(name)
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), &out)
	})
	return out, err
}

func (s *Store) ListConnectionRecipes(ctx context.Context) ([]catalog.ConnectionRecipe, error) {
	out := []catalog.ConnectionRecipe{}
	err := s.inTx(ctx, "list connection recipes", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT body FROM catalog_connection_recipe ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				return err
			}
			var r catalog.ConnectionRecipe
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) DeleteConnectionRecipe(ctx context.Context, name string) (bool, error) {
	var deleted bool
	err := s.inTx(ctx, "delete connection recipe", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM catalog_connection_recipe WHERE name = ?`, name)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		deleted = n > 0
		return err
	})
	return deleted, err
}
