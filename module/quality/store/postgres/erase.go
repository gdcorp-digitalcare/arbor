package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/module/quality"
)

// ListCasesOfOrigin implements quality.Store.
func (s *Store) ListCasesOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Case, error) {
	if originApp == "" || partition == "" {
		return []quality.Case{}, done(ctx, "list cases of origin")
	}
	return many[quality.Case](ctx, s, "list cases of origin", `SELECT doc FROM quality_case WHERE origin_app = $1 AND origin_partition = $2 AND prefix <> '' ORDER BY created_at, app, id`, originApp, partition)
}

// ListProbeRunsOfSession implements quality.Store.
func (s *Store) ListProbeRunsOfSession(ctx context.Context, app, session string) ([]quality.Run, error) {
	if session == "" {
		return []quality.Run{}, done(ctx, "list probe runs of session")
	}
	return many[quality.Run](ctx, s, "list probe runs of session", `SELECT doc FROM quality_run WHERE app = $1 AND probe_session <> '' AND probe_session = $2 ORDER BY created_at DESC, id DESC`, app, session)
}

// ListProbeRunsOfOrigin implements quality.Store.
func (s *Store) ListProbeRunsOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Run, error) {
	if originApp == "" || partition == "" {
		return []quality.Run{}, done(ctx, "list probe runs of origin")
	}
	return many[quality.Run](ctx, s, "list probe runs of origin", `SELECT doc FROM quality_run WHERE probe_origin_app = $1 AND probe_origin_partition <> '' AND probe_origin_partition = $2 ORDER BY created_at DESC, id DESC`, originApp, partition)
}

// DeleteReplays implements quality.Store.
func (s *Store) DeleteReplays(ctx context.Context, run, caseID string) error {
	return s.exec(ctx, "delete replays", nil, `DELETE FROM quality_replay WHERE run = $1 AND case_id = $2`, run, caseID)
}

// ListGradesOfPartition implements quality.Store.
func (s *Store) ListGradesOfPartition(ctx context.Context, app, partition string, sessions []string) ([]quality.Grade, error) {
	out := []quality.Grade{}
	seen := map[string]bool{}
	add := func(gs []quality.Grade) {
		for _, g := range gs {
			if k := g.Key() + "|" + g.Eval; !seen[k] {
				seen[k] = true
				out = append(out, g)
			}
		}
	}
	if err := done(ctx, "list grades of partition"); err != nil {
		return nil, err
	}
	if partition != "" {
		gs, err := many[quality.Grade](ctx, s, "list grades of partition", `SELECT doc FROM quality_grade WHERE app = $1 AND partition = $2`, app, partition)
		if err != nil {
			return nil, err
		}
		add(gs)
	}
	for _, session := range sessions {
		if session == "" {
			continue
		}
		gs, err := many[quality.Grade](ctx, s, "list grades of partition", `SELECT doc FROM quality_grade WHERE app = $1 AND session = $2 AND run <> ''`, app, session)
		if err != nil {
			return nil, err
		}
		add(gs)
	}
	return out, nil
}

// DeletePartitionRows implements quality.Store.
func (s *Store) DeletePartitionRows(ctx context.Context, app, partition string, sessions []string) error {
	if partition == "" && len(sessions) == 0 {
		return done(ctx, "delete partition rows")
	}
	return s.inTx(ctx, "delete partition rows", func(tx pgx.Tx) error {
		if partition != "" {
			for _, table := range []string{"quality_grade", "quality_match", "quality_follow"} {
				if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE app = $1 AND partition = $2`, app, partition); err != nil {
					return err
				}
			}
		}
		for _, session := range sessions {
			if session == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM quality_grade WHERE app = $1 AND session = $2 AND run <> ''`, app, session); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListCasesOfSession implements quality.Store.
func (s *Store) ListCasesOfSession(ctx context.Context, app, session string) ([]quality.Case, error) {
	if session == "" {
		return []quality.Case{}, done(ctx, "list cases of session")
	}
	return many[quality.Case](ctx, s, "list cases of session", `SELECT doc FROM quality_case WHERE app = $1 AND origin_session = $2 ORDER BY created_at, id`, app, session)
}

// DeleteSessionRows implements quality.Store.
func (s *Store) DeleteSessionRows(ctx context.Context, app, session string) error {
	if session == "" {
		return done(ctx, "delete session rows")
	}
	return s.inTx(ctx, "delete session rows", func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM quality_grade WHERE app = $1 AND session = $2 AND run = ''`,
			`DELETE FROM quality_match WHERE app = $1 AND session = $2`,
			`DELETE FROM quality_follow WHERE app = $1 AND session = $2`,
		} {
			if _, err := tx.Exec(ctx, q, app, session); err != nil {
				return err
			}
		}
		return nil
	})
}
