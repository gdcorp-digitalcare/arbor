package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- ingresses ----------------------------------------------------------------

// An ingress write takes the app's ingress lock (after the publish, the
// settings and the revision locks: the one order every caller takes them
// in), so a log's seq is never taken twice.

const ingressCols = "app, name, target, kind, outbound, public, note, updated_by, updated_at"

func scanIngress(r pgx.Row) (catalog.Ingress, error) {
	var in catalog.Ingress
	var target, outbound []byte
	if err := r.Scan(&in.App, &in.Name, &target, &in.Kind, &outbound, &in.Public, &in.Note, &in.UpdatedBy, &in.UpdatedAt); err != nil {
		return in, err
	}
	if err := json.Unmarshal(target, &in.Target); err != nil {
		return in, domain.Internal("catalog postgres: decode ingress target", err)
	}
	if len(outbound) > 0 && string(outbound) != "null" {
		var t domain.OutboundTarget
		if err := json.Unmarshal(outbound, &t); err != nil {
			return in, domain.Internal("catalog postgres: decode ingress outbound", err)
		}
		in.Outbound = &t
	}
	in.UpdatedAt = in.UpdatedAt.UTC()
	return in, nil
}

// getIngress is the stored ingress; nil when there is none.
func getIngress(ctx context.Context, q querier, app, name string) (*catalog.Ingress, error) {
	in, err := scanIngress(q.QueryRow(ctx, `SELECT `+ingressCols+` FROM catalog_ingress WHERE app = $1 AND name = $2`, app, name))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// appIngresses is app's stored ingresses by name.
func appIngresses(ctx context.Context, tx pgx.Tx, app string) (map[string]catalog.Ingress, error) {
	rows, err := tx.Query(ctx, `SELECT `+ingressCols+` FROM catalog_ingress WHERE app = $1`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]catalog.Ingress{}
	for rows.Next() {
		in, err := scanIngress(rows)
		if err != nil {
			return nil, err
		}
		out[in.Name] = in
	}
	return out, rows.Err()
}

func moveArg(in *catalog.Ingress) (any, error) {
	if in == nil {
		return nil, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, domain.Internal("catalog postgres: encode ingress", err)
	}
	return string(raw), nil
}

// writeIngress applies one ingress write in tx, under the app's ingress
// lock, and appends its log row, its seq one past the ingress's last.
func writeIngress(ctx context.Context, tx pgx.Tx, w catalog.IngressWrite) error {
	m := w.Move
	if err := lock(ctx, tx, ingressLock, m.App); err != nil {
		return err
	}
	if a := w.After; a != nil {
		target, err := json.Marshal(a.Target)
		if err != nil {
			return domain.Internal("catalog postgres: encode ingress target", err)
		}
		var outbound any
		if a.Outbound != nil {
			raw, err := json.Marshal(a.Outbound)
			if err != nil {
				return domain.Internal("catalog postgres: encode ingress outbound", err)
			}
			outbound = string(raw)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO catalog_ingress (`+ingressCols+`) VALUES ($1, $2, $3::jsonb, $4, $5::jsonb, $6, $7, $8, $9)
			ON CONFLICT (app, name) DO UPDATE SET target = EXCLUDED.target, kind = EXCLUDED.kind, outbound = EXCLUDED.outbound, public = EXCLUDED.public,
			note = EXCLUDED.note, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
			a.App, a.Name, string(target), a.Kind, outbound, a.Public, a.Note, a.UpdatedBy, a.UpdatedAt); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `DELETE FROM catalog_ingress WHERE app = $1 AND name = $2`, m.App, m.Name); err != nil {
		return err
	}
	before, err := moveArg(m.Before)
	if err != nil {
		return err
	}
	after, err := moveArg(m.After)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO catalog_ingress_log (app, name, seq, before, after, moved_by, moved_at)
		SELECT $1, $2, coalesce(max(seq), 0) + 1, $3::jsonb, $4::jsonb, $5, $6 FROM catalog_ingress_log WHERE app = $1 AND name = $2`,
		m.App, m.Name, before, after, m.By, m.At)
	return err
}

// bringLatest writes app's latest ingress in tx when it has none: the rule
// of a minted revision (catalog.Ingresses).
func bringLatest(ctx context.Context, tx pgx.Tx, app, by string, at time.Time) error {
	if err := lock(ctx, tx, ingressLock, app); err != nil {
		return err
	}
	cur, err := getIngress(ctx, tx, app, catalog.IngressLatest)
	if err != nil || cur != nil {
		return err
	}
	return writeIngress(ctx, tx, catalog.LatestIngressWrite(app, by, at))
}

func (s *Store) PutIngress(ctx context.Context, in catalog.Ingress) error {
	in = catalog.MicroIngress(in)
	if err := in.Validate(); err != nil {
		return err
	}
	return s.inTx(ctx, "put ingress", func(tx pgx.Tx) error {
		if err := lock(ctx, tx, ingressLock, in.App); err != nil {
			return err
		}
		stored, err := getIngress(ctx, tx, in.App, in.Name)
		if err != nil {
			return err
		}
		if w, ok := catalog.PlanIngressPut(stored, in); ok {
			return writeIngress(ctx, tx, w)
		}
		return nil
	})
}

func (s *Store) GetIngress(ctx context.Context, app, name string) (catalog.Ingress, error) {
	if err := done(ctx, "get ingress"); err != nil {
		return catalog.Ingress{}, err
	}
	in, err := getIngress(ctx, s.pool, app, name)
	if err != nil {
		return catalog.Ingress{}, fail(ctx, "get ingress", err)
	}
	if in == nil {
		return catalog.Ingress{}, catalog.IngressNotFound(app, name)
	}
	return *in, nil
}

func (s *Store) ListIngresses(ctx context.Context, app string) ([]catalog.Ingress, error) {
	return collect(ctx, s, "list ingresses", `SELECT `+ingressCols+` FROM catalog_ingress WHERE ($1 = '' OR app = $1) ORDER BY app, name`, scanIngress, app)
}

func (s *Store) DeleteIngress(ctx context.Context, app, name, by string, at time.Time) (bool, error) {
	at = catalog.Micro(at)
	var deleted bool
	err := s.inTx(ctx, "delete ingress", func(tx pgx.Tx) error {
		if err := catalog.CheckIngressDelete(app, name); err != nil {
			return err
		}
		if err := lock(ctx, tx, ingressLock, app); err != nil {
			return err
		}
		cur, err := getIngress(ctx, tx, app, name)
		if err != nil || cur == nil {
			return err
		}
		deleted = true
		return writeIngress(ctx, tx, catalog.PlanIngressDelete(*cur, by, at))
	})
	return deleted && err == nil, err
}

func scanMove(r pgx.Row) (catalog.IngressMove, error) {
	var m catalog.IngressMove
	var before, after []byte
	if err := r.Scan(&m.App, &m.Name, &m.Seq, &before, &after, &m.By, &m.At); err != nil {
		return m, err
	}
	m.At = m.At.UTC()
	for _, x := range []struct {
		raw []byte
		to  **catalog.Ingress
	}{{before, &m.Before}, {after, &m.After}} {
		if x.raw == nil {
			continue
		}
		var in catalog.Ingress
		if err := json.Unmarshal(x.raw, &in); err != nil {
			return m, domain.Internal("catalog postgres: decode ingress log", err)
		}
		*x.to = &in
	}
	return m, nil
}

func (s *Store) IngressLog(ctx context.Context, app, name string) ([]catalog.IngressMove, error) {
	return collect(ctx, s, "ingress log", `SELECT app, name, seq, before, after, moved_by, moved_at FROM catalog_ingress_log
		WHERE app = $1 AND name = $2 ORDER BY seq`, scanMove, app, name)
}

var _ catalog.Ingresses = (*Store)(nil)
