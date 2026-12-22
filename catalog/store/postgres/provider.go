package postgres

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- providers --------------------------------------------------------------

func (s *Store) PutProvider(ctx context.Context, p catalog.Provider) error {
	p = catalog.MicroProvider(p)
	if err := done(ctx, "put provider"); err != nil {
		return err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return domain.Internal("encode provider", err)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO catalog_provider (name, body) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET body = EXCLUDED.body`, p.Name, body)
	if err != nil {
		return fail(ctx, "put provider", err)
	}
	return nil
}

func (s *Store) GetProvider(ctx context.Context, name string) (catalog.Provider, error) {
	if err := done(ctx, "get provider"); err != nil {
		return catalog.Provider{}, err
	}
	var body []byte
	err := s.pool.QueryRow(ctx, `SELECT body FROM catalog_provider WHERE name = $1`, name).Scan(&body)
	if isNoRows(err) {
		return catalog.Provider{}, catalog.ProviderNotFound(name)
	}
	if err != nil {
		return catalog.Provider{}, fail(ctx, "get provider", err)
	}
	var p catalog.Provider
	if err := json.Unmarshal(body, &p); err != nil {
		return catalog.Provider{}, domain.Internal("decode provider", err)
	}
	return p, nil
}

func (s *Store) ListProviders(ctx context.Context) ([]catalog.Provider, error) {
	out, err := collect(ctx, s, "list providers", `SELECT body FROM catalog_provider ORDER BY name`, func(r pgx.Row) (catalog.Provider, error) {
		var body []byte
		var p catalog.Provider
		if err := r.Scan(&body); err != nil {
			return p, err
		}
		return p, json.Unmarshal(body, &p)
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []catalog.Provider{}
	}
	return out, nil
}

func (s *Store) DeleteProvider(ctx context.Context, name string) (bool, error) {
	if err := done(ctx, "delete provider"); err != nil {
		return false, err
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM catalog_provider WHERE name = $1`, name)
	if err != nil {
		return false, fail(ctx, "delete provider", err)
	}
	return res.RowsAffected() > 0, nil
}
