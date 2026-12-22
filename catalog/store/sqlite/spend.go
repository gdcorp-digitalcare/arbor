package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/loaapp/arbor/catalog"
)

func (s *Store) RecordSpend(ctx context.Context, r catalog.SpendRecord) (bool, error) {
	r = catalog.MicroSpend(r)
	recorded := false
	err := s.inTx(ctx, "record spend", func(tx *sql.Tx) error {
		day := catalog.SpendDay(r.Opened)
		res, err := tx.ExecContext(ctx, `INSERT INTO catalog_app_spend_session (session, app, revision, ingress, day) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (session) DO NOTHING`, r.Session, r.App, r.Revision, r.Ingress, day)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		recorded = true
		add := func(day string, sessions int, model, tool int64) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO catalog_app_spend (app, revision, ingress, day, sessions, model_micros, tool_micros, total_micros)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (app, revision, ingress, day) DO UPDATE SET sessions = sessions + excluded.sessions,
				model_micros = model_micros + excluded.model_micros, tool_micros = tool_micros + excluded.tool_micros,
				total_micros = total_micros + excluded.total_micros`,
				r.App, r.Revision, r.Ingress, day, sessions, model, tool, model+tool)
			return err
		}
		if err := add(day, 1, 0, 0); err != nil {
			return err
		}
		for d, v := range r.SpendDays() {
			if err := add(d, 0, v[0], v[1]); err != nil {
				return err
			}
		}
		for _, h := range r.Spent {
			if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_app_spend_hour (session, app, revision, ingress, hour, at, model_micros, tool_micros, tokens_in, tokens_out, calls)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Session, r.App, r.Revision, r.Ingress, ns(h.Hour), ns(h.At), h.ModelMicros, h.ToolMicros, h.TokensIn, h.TokensOut, h.Calls); err != nil {
				return err
			}
		}
		return nil
	})
	return recorded && err == nil, err
}

func (s *Store) SpendRecorded(ctx context.Context, sessions []string) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.inTx(ctx, "spend recorded", func(tx *sql.Tx) error {
		for _, id := range sessions {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM catalog_app_spend_session WHERE session = ?`, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				out[id] = true
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) ReadSpend(ctx context.Context, app string, since time.Time) ([]catalog.SpendRow, error) {
	out := []catalog.SpendRow{}
	err := s.inTx(ctx, "read spend", func(tx *sql.Tx) error {
		from := ""
		if !since.IsZero() {
			from = catalog.SpendDay(since)
		}
		rows, err := tx.QueryContext(ctx, `SELECT app, revision, ingress, day, sessions, model_micros, tool_micros, total_micros
			FROM catalog_app_spend WHERE (? = '' OR app = ?) AND day >= ? ORDER BY app, revision, ingress, day`, app, app, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r catalog.SpendRow
			if err := rows.Scan(&r.App, &r.Revision, &r.Ingress, &r.Day, &r.Sessions, &r.ModelMicros, &r.ToolMicros, &r.TotalMicros); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) ReadSpendHours(ctx context.Context, app string, since time.Time) ([]catalog.SpendHourRow, error) {
	out := []catalog.SpendHourRow{}
	err := s.inTx(ctx, "read spend hours", func(tx *sql.Tx) error {
		from := int64(0)
		if !since.IsZero() {
			from = since.UTC().Truncate(time.Hour).UnixNano()
		}
		rows, err := tx.QueryContext(ctx, `SELECT session, app, revision, ingress, hour, at, model_micros, tool_micros, tokens_in, tokens_out, calls
			FROM catalog_app_spend_hour WHERE (? = '' OR app = ?) AND hour >= ? ORDER BY hour, session`, app, app, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r catalog.SpendHourRow
			var hour, at int64
			if err := rows.Scan(&r.Session, &r.App, &r.Revision, &r.Ingress, &hour, &at, &r.ModelMicros, &r.ToolMicros, &r.TokensIn, &r.TokensOut, &r.Calls); err != nil {
				return err
			}
			r.Hour, r.At = fromNS(hour), fromNS(at)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
