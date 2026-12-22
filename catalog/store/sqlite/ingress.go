package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- ingresses ----------------------------------------------------------------

const ingressCols = "app, name, target, kind, outbound, public, note, updated_by, updated_at"

func scanIngress(r scanner) (catalog.Ingress, error) {
	var in catalog.Ingress
	var target, outbound string
	var public int
	var at int64
	if err := r.Scan(&in.App, &in.Name, &target, &in.Kind, &outbound, &public, &in.Note, &in.UpdatedBy, &at); err != nil {
		return in, err
	}
	if err := json.Unmarshal([]byte(target), &in.Target); err != nil {
		return in, fmt.Errorf("decode ingress target: %w", err)
	}
	if outbound != "" && outbound != "null" {
		var t domain.OutboundTarget
		if err := json.Unmarshal([]byte(outbound), &t); err != nil {
			return in, fmt.Errorf("decode ingress outbound: %w", err)
		}
		in.Outbound = &t
	}
	in.Public, in.UpdatedAt = public != 0, fromNS(at)
	return in, nil
}

// getIngress is the stored ingress; nil when there is none.
func getIngress(ctx context.Context, tx *sql.Tx, app, name string) (*catalog.Ingress, error) {
	in, err := scanIngress(tx.QueryRowContext(ctx, `SELECT `+ingressCols+` FROM catalog_ingress WHERE app = ? AND name = ?`, app, name))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// appIngresses is app's stored ingresses by name.
func appIngresses(ctx context.Context, tx *sql.Tx, app string) (map[string]catalog.Ingress, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+ingressCols+` FROM catalog_ingress WHERE app = ?`, app)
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

func moveJSON(in *catalog.Ingress) any {
	if in == nil {
		return nil
	}
	return mustJSON(in)
}

// writeIngress applies one ingress write in tx and appends its log row,
// its seq one past the ingress's last.
func writeIngress(ctx context.Context, tx *sql.Tx, w catalog.IngressWrite) error {
	m := w.Move
	if a := w.After; a != nil {
		public := 0
		if a.Public {
			public = 1
		}
		outbound := ""
		if a.Outbound != nil {
			outbound = mustJSON(a.Outbound)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_ingress (`+ingressCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (app, name) DO UPDATE SET target = excluded.target, kind = excluded.kind, outbound = excluded.outbound, public = excluded.public,
			note = excluded.note, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			a.App, a.Name, mustJSON(a.Target), a.Kind, outbound, public, a.Note, a.UpdatedBy, ns(a.UpdatedAt)); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_ingress WHERE app = ? AND name = ?`, m.App, m.Name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_ingress_log (app, name, seq, before, after, moved_by, moved_at)
		SELECT ?, ?, coalesce(max(seq), 0) + 1, ?, ?, ?, ? FROM catalog_ingress_log WHERE app = ? AND name = ?`,
		m.App, m.Name, moveJSON(m.Before), moveJSON(m.After), m.By, ns(m.At), m.App, m.Name)
	return err
}

// bringLatest writes app's latest ingress in tx when it has none: the rule
// of a minted revision (catalog.Ingresses).
func bringLatest(ctx context.Context, tx *sql.Tx, app, by string, at time.Time) error {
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
	return s.inTx(ctx, "put ingress", func(tx *sql.Tx) error {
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
	var out catalog.Ingress
	err := s.inTx(ctx, "get ingress", func(tx *sql.Tx) error {
		in, err := getIngress(ctx, tx, app, name)
		if err != nil {
			return err
		}
		if in == nil {
			return catalog.IngressNotFound(app, name)
		}
		out = *in
		return nil
	})
	return out, err
}

func (s *Store) ListIngresses(ctx context.Context, app string) ([]catalog.Ingress, error) {
	out := []catalog.Ingress{}
	err := s.inTx(ctx, "list ingresses", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+ingressCols+` FROM catalog_ingress WHERE (? = '' OR app = ?) ORDER BY app, name`, app, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			in, err := scanIngress(rows)
			if err != nil {
				return err
			}
			out = append(out, in)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) DeleteIngress(ctx context.Context, app, name, by string, at time.Time) (bool, error) {
	at = catalog.Micro(at)
	var deleted bool
	err := s.inTx(ctx, "delete ingress", func(tx *sql.Tx) error {
		if err := catalog.CheckIngressDelete(app, name); err != nil {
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

func (s *Store) IngressLog(ctx context.Context, app, name string) ([]catalog.IngressMove, error) {
	out := []catalog.IngressMove{}
	err := s.inTx(ctx, "ingress log", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT app, name, seq, before, after, moved_by, moved_at FROM catalog_ingress_log
			WHERE app = ? AND name = ? ORDER BY seq`, app, name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m catalog.IngressMove
			var before, after sql.NullString
			var at int64
			if err := rows.Scan(&m.App, &m.Name, &m.Seq, &before, &after, &m.By, &at); err != nil {
				return err
			}
			m.At = fromNS(at)
			for _, x := range []struct {
				raw sql.NullString
				to  **catalog.Ingress
			}{{before, &m.Before}, {after, &m.After}} {
				if !x.raw.Valid {
					continue
				}
				var in catalog.Ingress
				if err := json.Unmarshal([]byte(x.raw.String), &in); err != nil {
					return fmt.Errorf("decode ingress log: %w", err)
				}
				*x.to = &in
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

var _ catalog.Ingresses = (*Store)(nil)
