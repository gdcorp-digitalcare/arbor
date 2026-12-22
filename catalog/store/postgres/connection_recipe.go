package postgres

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- connection recipes -----------------------------------------------------

func (s *Store) PutConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) error {
	r = catalog.MicroRecipe(r)
	if err := done(ctx, "put connection recipe"); err != nil {
		return err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return domain.Internal("encode connection recipe", err)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO catalog_connection_recipe (name, body) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET body = EXCLUDED.body`, r.Name, body)
	if err != nil {
		return fail(ctx, "put connection recipe", err)
	}
	return nil
}

func (s *Store) AddConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) (bool, error) {
	r = catalog.MicroRecipe(r)
	if err := done(ctx, "add connection recipe"); err != nil {
		return false, err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return false, domain.Internal("encode connection recipe", err)
	}
	res, err := s.pool.Exec(ctx, `INSERT INTO catalog_connection_recipe (name, body) VALUES ($1, $2)
		ON CONFLICT (name) DO NOTHING`, r.Name, body)
	if err != nil {
		return false, fail(ctx, "add connection recipe", err)
	}
	return res.RowsAffected() > 0, nil
}

func (s *Store) GetConnectionRecipe(ctx context.Context, name string) (catalog.ConnectionRecipe, error) {
	if err := done(ctx, "get connection recipe"); err != nil {
		return catalog.ConnectionRecipe{}, err
	}
	var body []byte
	err := s.pool.QueryRow(ctx, `SELECT body FROM catalog_connection_recipe WHERE name = $1`, name).Scan(&body)
	if isNoRows(err) {
		return catalog.ConnectionRecipe{}, domain.RecipeNotFound(name)
	}
	if err != nil {
		return catalog.ConnectionRecipe{}, fail(ctx, "get connection recipe", err)
	}
	var r catalog.ConnectionRecipe
	if err := json.Unmarshal(body, &r); err != nil {
		return catalog.ConnectionRecipe{}, domain.Internal("decode connection recipe", err)
	}
	return r, nil
}

func (s *Store) ListConnectionRecipes(ctx context.Context) ([]catalog.ConnectionRecipe, error) {
	out, err := collect(ctx, s, "list connection recipes", `SELECT body FROM catalog_connection_recipe ORDER BY name`, func(row pgx.Row) (catalog.ConnectionRecipe, error) {
		var body []byte
		var r catalog.ConnectionRecipe
		if err := row.Scan(&body); err != nil {
			return r, err
		}
		return r, json.Unmarshal(body, &r)
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []catalog.ConnectionRecipe{}
	}
	return out, nil
}

func (s *Store) DeleteConnectionRecipe(ctx context.Context, name string) (bool, error) {
	if err := done(ctx, "delete connection recipe"); err != nil {
		return false, err
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM catalog_connection_recipe WHERE name = $1`, name)
	if err != nil {
		return false, fail(ctx, "delete connection recipe", err)
	}
	return res.RowsAffected() > 0, nil
}
