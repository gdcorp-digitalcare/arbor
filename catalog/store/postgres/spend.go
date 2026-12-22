package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/catalog"
)

func (s *Store) RecordSpend(ctx context.Context, r catalog.SpendRecord) (bool, error) {
	r = catalog.MicroSpend(r)
	recorded := false
	err := s.inTx(ctx, "record spend", func(tx pgx.Tx) error {
		day := catalog.SpendDay(r.Opened)
		tag, err := tx.Exec(ctx, `INSERT INTO catalog_app_spend_session (session, app, revision, ingress, day) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (session) DO NOTHING`, r.Session, r.App, r.Revision, r.Ingress, day)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		recorded = true
		add := func(day string, sessions int, model, tool int64) error {
			_, err := tx.Exec(ctx, `INSERT INTO catalog_app_spend (app, revision, ingress, day, sessions, model_micros, tool_micros, total_micros)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (app, revision, ingress, day) DO UPDATE SET sessions = catalog_app_spend.sessions + EXCLUDED.sessions,
				model_micros = catalog_app_spend.model_micros + EXCLUDED.model_micros,
				tool_micros = catalog_app_spend.tool_micros + EXCLUDED.tool_micros,
				total_micros = catalog_app_spend.total_micros + EXCLUDED.total_micros`,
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
			if _, err := tx.Exec(ctx, `INSERT INTO catalog_app_spend_hour (session, app, revision, ingress, hour, at, model_micros, tool_micros, tokens_in, tokens_out, calls)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, r.Session, r.App, r.Revision, r.Ingress, h.Hour.UTC(), h.At.UTC(), h.ModelMicros, h.ToolMicros, h.TokensIn, h.TokensOut, h.Calls); err != nil {
				return err
			}
		}
		return nil
	})
	return recorded && err == nil, err
}

func (s *Store) SpendRecorded(ctx context.Context, sessions []string) (map[string]bool, error) {
	if err := done(ctx, "spend recorded"); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	rows, err := s.pool.Query(ctx, `SELECT session FROM catalog_app_spend_session WHERE session = ANY($1)`, sessions)
	if err != nil {
		return nil, fail(ctx, "spend recorded", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fail(ctx, "spend recorded", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "spend recorded", err)
	}
	return out, nil
}

func (s *Store) ReadSpend(ctx context.Context, app string, since time.Time) ([]catalog.SpendRow, error) {
	if err := done(ctx, "read spend"); err != nil {
		return nil, err
	}
	from := ""
	if !since.IsZero() {
		from = catalog.SpendDay(since)
	}
	rows, err := s.pool.Query(ctx, `SELECT app, revision, ingress, day, sessions, model_micros, tool_micros, total_micros
		FROM catalog_app_spend WHERE ($1::text = '' OR app = $1) AND day >= $2 ORDER BY app, revision, ingress, day`, app, from)
	if err != nil {
		return nil, fail(ctx, "read spend", err)
	}
	defer rows.Close()
	out := []catalog.SpendRow{}
	for rows.Next() {
		var r catalog.SpendRow
		if err := rows.Scan(&r.App, &r.Revision, &r.Ingress, &r.Day, &r.Sessions, &r.ModelMicros, &r.ToolMicros, &r.TotalMicros); err != nil {
			return nil, fail(ctx, "read spend", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "read spend", err)
	}
	return out, nil
}

func (s *Store) ReadSpendHours(ctx context.Context, app string, since time.Time) ([]catalog.SpendHourRow, error) {
	if err := done(ctx, "read spend hours"); err != nil {
		return nil, err
	}
	from := time.Unix(0, 0).UTC()
	if !since.IsZero() {
		from = since.UTC().Truncate(time.Hour)
	}
	rows, err := s.pool.Query(ctx, `SELECT session, app, revision, ingress, hour, at, model_micros, tool_micros, tokens_in, tokens_out, calls
		FROM catalog_app_spend_hour WHERE ($1::text = '' OR app = $1) AND hour >= $2 ORDER BY hour, session`, app, from)
	if err != nil {
		return nil, fail(ctx, "read spend hours", err)
	}
	defer rows.Close()
	out := []catalog.SpendHourRow{}
	for rows.Next() {
		var r catalog.SpendHourRow
		if err := rows.Scan(&r.Session, &r.App, &r.Revision, &r.Ingress, &r.Hour, &r.At, &r.ModelMicros, &r.ToolMicros, &r.TokensIn, &r.TokensOut, &r.Calls); err != nil {
			return nil, fail(ctx, "read spend hours", err)
		}
		r.Hour, r.At = r.Hour.UTC(), r.At.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "read spend hours", err)
	}
	return out, nil
}
