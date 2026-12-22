// Package postgres is the quality module's Store on Postgres: its own tables
// (quality_case, quality_benchmark, quality_experiment, quality_run, quality_replay,
// quality_eval, quality_grade) beside the
// kernel's in the node's database, on the node's pool. Each row holds its
// entity whole as JSON beside the columns it is found by; a change of a run
// is one transaction that reads the row FOR UPDATE, changes it as the
// memory store does and writes it back, so two writers moving one run are
// serialized.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// migrateLock is the advisory lock key the migration holds.
const migrateLock = "arbor.module.quality.migrate"

// Store is the Postgres evals store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ quality.Store = (*Store)(nil)

// New applies the module's schema to the pool's database (idempotent) and
// returns the store.
func New(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	s := &Store{pool: pool}
	err := s.inTx(ctx, "migrate", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, migrateLock); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// fail maps a driver error through the shared classifier (pgerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed pool, a lost connection, a done context), which callers retry;
// Postgres's own answers and every other error are internal.
// A domain error passes through.
func fail(ctx context.Context, op string, err error) error {
	if domain.As(err) != nil {
		return err
	}
	if class, _ := pgerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("quality postgres: "+op, err)
	}
	return domain.Internal("quality postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("quality postgres: "+op, err)
	}
	return nil
}

func nanos(t time.Time) int64 { return t.UTC().Truncate(time.Microsecond).UnixNano() }

func enc(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", domain.Internal("quality postgres: encode", err)
	}
	return string(b), nil
}

func dec[T any](doc string) (T, error) {
	var v T
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return v, domain.Internal("quality postgres: decode", err)
	}
	return v, nil
}

// inTx runs fn in one transaction, committing when it returns nil.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx pgx.Tx) error) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(ctx, op, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return fail(ctx, op, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(ctx, op, err)
	}
	return nil
}

// exec runs a statement; none is the error when it touched no row (nil:
// none is no error).
func (s *Store) exec(ctx context.Context, op string, none error, q string, args ...any) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, q, args...)
	if err != nil {
		return fail(ctx, op, err)
	}
	if none != nil && tag.RowsAffected() == 0 {
		return none
	}
	return nil
}

// one reads one doc; missing is the error when there is none.
func one[T any](ctx context.Context, s *Store, op string, missing error, q string, args ...any) (T, error) {
	var zero T
	if err := done(ctx, op); err != nil {
		return zero, err
	}
	var doc string
	err := s.pool.QueryRow(ctx, q, args...).Scan(&doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return zero, missing
	}
	if err != nil {
		return zero, fail(ctx, op, err)
	}
	return dec[T](doc)
}

// many reads docs.
func many[T any](ctx context.Context, s *Store, op string, q string, args ...any) ([]T, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, fail(ctx, op, err)
		}
		v, err := dec[T](doc)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// ---- cases ----------------------------------------------------------------------------------

// CreateCase implements quality.Store.
func (s *Store) CreateCase(ctx context.Context, c quality.Case) error {
	c = quality.Micro(c)
	c = c.UTC()
	doc, err := enc(c)
	if err != nil {
		return err
	}
	return s.exec(ctx, "create case", quality.Duplicate("case", c.ID),
		`INSERT INTO quality_case (app, id, experiment, benchmark, prefix, origin_session, origin_at, origin_app, origin_partition, created_at, doc) VALUES ($1, $2, $8, $9, $3, $4, $5, $11, $10, $6, $7)
		 ON CONFLICT DO NOTHING`, c.App, c.ID, c.Origin.Prefix, c.Origin.Session, c.Origin.At, nanos(c.CreatedAt), doc, c.Experiment, c.Benchmark, c.Origin.Partition, c.Origin.App)
}

// GetCase implements quality.Store.
func (s *Store) GetCase(ctx context.Context, app, id string) (quality.Case, error) {
	return one[quality.Case](ctx, s, "get case", quality.CaseNotFound(id), `SELECT doc FROM quality_case WHERE app = $1 AND id = $2`, app, id)
}

// ListCases implements quality.Store.
func (s *Store) ListCases(ctx context.Context, app string, f quality.CaseFilter) ([]quality.Case, error) {
	return many[quality.Case](ctx, s, "list cases", `SELECT doc FROM quality_case WHERE app = $1 AND ($2 = '' OR experiment = $2) AND ($3 = '' OR benchmark = $3)
		ORDER BY created_at, id COLLATE "C"`, app, f.Experiment, f.Benchmark)
}

// SetCaseMarks implements quality.Store.
func (s *Store) SetCaseMarks(ctx context.Context, app, id string, k quality.CaseMarks) (quality.Case, error) {
	var out quality.Case
	err := s.inTx(ctx, "set case marks", func(tx pgx.Tx) error {
		var doc string
		err := tx.QueryRow(ctx, `SELECT doc FROM quality_case WHERE app = $1 AND id = $2 FOR UPDATE`, app, id).Scan(&doc)
		if errors.Is(err, pgx.ErrNoRows) {
			return quality.CaseNotFound(id)
		}
		if err != nil {
			return err
		}
		c, err := dec[quality.Case](doc)
		if err != nil {
			return err
		}
		c = k.Apply(c)
		out = c.UTC()
		if doc, err = enc(out); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE quality_case SET doc = $3 WHERE app = $1 AND id = $2`, app, id, doc)
		return err
	})
	return out, err
}

// DeleteCase implements quality.Store.
func (s *Store) DeleteCase(ctx context.Context, app, id string) error {
	return s.exec(ctx, "delete case", quality.CaseNotFound(id), `DELETE FROM quality_case WHERE app = $1 AND id = $2`, app, id)
}

// CasesWithPrefix implements quality.Store.
func (s *Store) CasesWithPrefix(ctx context.Context, app, digest string) ([]string, error) {
	if err := done(ctx, "cases with prefix"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM quality_case WHERE app = $1 AND prefix = $2 ORDER BY created_at, id COLLATE "C"`, app, digest)
	if err != nil {
		return nil, fail(ctx, "cases with prefix", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fail(ctx, "cases with prefix", err)
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// CaseAt implements quality.Store.
func (s *Store) CaseAt(ctx context.Context, app, session string, at int64) (quality.Case, bool, error) {
	cs, err := many[quality.Case](ctx, s, "case at", `SELECT doc FROM quality_case WHERE app = $1 AND origin_session = $2 AND origin_at = $3 AND prefix <> ''
		ORDER BY created_at, id COLLATE "C" LIMIT 1`, app, session, at)
	if err != nil || len(cs) == 0 {
		return quality.Case{}, false, err
	}
	return cs[0], true, nil
}

// ---- benchmarks -----------------------------------------------------------------------------

// PutBenchmark implements quality.Store.
func (s *Store) PutBenchmark(ctx context.Context, b quality.Benchmark) error {
	b = quality.Micro(b)
	b = b.UTC()
	doc, err := enc(b)
	if err != nil {
		return err
	}
	return s.exec(ctx, "put benchmark", nil, `INSERT INTO quality_benchmark (app, name, updated_at, doc) VALUES ($1, $2, $3, $4)
		ON CONFLICT (app, name) DO UPDATE SET updated_at = excluded.updated_at, doc = excluded.doc`, b.App, b.Name, nanos(b.UpdatedAt), doc)
}

// GetBenchmark implements quality.Store.
func (s *Store) GetBenchmark(ctx context.Context, app, name string) (quality.Benchmark, error) {
	return one[quality.Benchmark](ctx, s, "get benchmark", quality.BenchmarkNotFound(name), `SELECT doc FROM quality_benchmark WHERE app = $1 AND name = $2`, app, name)
}

// ListBenchmarks implements quality.Store.
func (s *Store) ListBenchmarks(ctx context.Context, app string) ([]quality.Benchmark, error) {
	return many[quality.Benchmark](ctx, s, "list benchmarks", `SELECT doc FROM quality_benchmark WHERE app = $1 ORDER BY name COLLATE "C"`, app)
}

// DeleteBenchmark implements quality.Store.
func (s *Store) DeleteBenchmark(ctx context.Context, app, name string) error {
	return s.exec(ctx, "delete benchmark", quality.BenchmarkNotFound(name), `DELETE FROM quality_benchmark WHERE app = $1 AND name = $2`, app, name)
}

// ---- experiments ----------------------------------------------------------------------------

// CreateExperiment implements quality.Store.
func (s *Store) CreateExperiment(ctx context.Context, e quality.Experiment) error {
	e = quality.Micro(e)
	e = e.UTC()
	doc, err := enc(e)
	if err != nil {
		return err
	}
	return s.exec(ctx, "create experiment", quality.Duplicate("experiment", e.ID),
		`INSERT INTO quality_experiment (app, id, status, rev, created_at, doc) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		e.App, e.ID, string(e.Status), e.Rev, nanos(e.CreatedAt), doc)
}

// GetExperiment implements quality.Store.
func (s *Store) GetExperiment(ctx context.Context, app, id string) (quality.Experiment, error) {
	return one[quality.Experiment](ctx, s, "get experiment", quality.ExperimentNotFound(id), `SELECT doc FROM quality_experiment WHERE app = $1 AND id = $2`, app, id)
}

// ListExperiments implements quality.Store.
func (s *Store) ListExperiments(ctx context.Context, app string, f quality.ExperimentFilter) ([]quality.Experiment, error) {
	return many[quality.Experiment](ctx, s, "list experiments", `SELECT doc FROM quality_experiment WHERE app = $1 AND ($2 = '' OR status = $2)
		ORDER BY created_at DESC, id COLLATE "C" DESC`, app, string(f.Status))
}

// UpdateExperiment implements quality.Store: the row read FOR UPDATE, so
// of two writers of one rev one waits and finds it moved.
func (s *Store) UpdateExperiment(ctx context.Context, e quality.Experiment) error {
	e = quality.Micro(e)
	e = e.UTC()
	doc, err := enc(e)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "update experiment", func(tx pgx.Tx) error {
		var rev int
		err := tx.QueryRow(ctx, `SELECT rev FROM quality_experiment WHERE app = $1 AND id = $2 FOR UPDATE`, e.App, e.ID).Scan(&rev)
		if errors.Is(err, pgx.ErrNoRows) {
			return quality.ExperimentNotFound(e.ID)
		}
		if err != nil {
			return err
		}
		if rev != e.Rev-1 {
			return quality.ExperimentChanged(e.ID, rev)
		}
		_, err = tx.Exec(ctx, `UPDATE quality_experiment SET status = $3, rev = $4, doc = $5 WHERE app = $1 AND id = $2`, e.App, e.ID, string(e.Status), e.Rev, doc)
		return err
	})
}

// DeleteExperiment implements quality.Store.
func (s *Store) DeleteExperiment(ctx context.Context, app, id string) error {
	return s.exec(ctx, "delete experiment", quality.ExperimentNotFound(id), `DELETE FROM quality_experiment WHERE app = $1 AND id = $2`, app, id)
}

// ---- runs -----------------------------------------------------------------------------------

// CreateRun implements quality.Store.
func (s *Store) CreateRun(ctx context.Context, r quality.Run) error {
	r = quality.Micro(r)
	r = r.UTC()
	probe := r.ProbeOrigin()
	doc, err := enc(r)
	if err != nil {
		return err
	}
	return s.exec(ctx, "create run", quality.Duplicate("run", r.ID),
		`INSERT INTO quality_run (id, app, status, owner_kind, owner_id, probe_session, probe_origin_app, probe_origin_partition, created_at, doc) VALUES ($1, $2, $3, $4, $5, $7, $8, $9, $6, $10) ON CONFLICT DO NOTHING`,
		r.ID, r.App, string(r.Status), r.Owner.Kind, r.Owner.ID, nanos(r.CreatedAt), probe.Session, probe.App, probe.Partition, doc)
}

// GetRun implements quality.Store.
func (s *Store) GetRun(ctx context.Context, app, id string) (quality.Run, error) {
	return one[quality.Run](ctx, s, "get run", quality.RunNotFound(id), `SELECT doc FROM quality_run WHERE app = $1 AND id = $2`, app, id)
}

// ListRuns implements quality.Store.
func (s *Store) ListRuns(ctx context.Context, app string, f quality.RunFilter) ([]quality.Run, error) {
	var limit *int
	if f.Limit > 0 {
		limit = &f.Limit
	}
	return many[quality.Run](ctx, s, "list runs", `SELECT doc FROM quality_run WHERE app = $1 AND ($2 = '' OR status = $2)
		AND ($4 = '' OR owner_kind = $4) AND ($5 = '' OR owner_id = $5)
		ORDER BY created_at DESC, id COLLATE "C" DESC LIMIT $3`, app, string(f.Status), limit, f.Owner.Kind, f.Owner.ID)
}

// UpdateRun implements quality.Store.
func (s *Store) UpdateRun(ctx context.Context, app, id string, u quality.RunUpdate) (quality.Run, error) {
	u = quality.Micro(u)
	var out quality.Run
	err := s.inTx(ctx, "update run", func(tx pgx.Tx) error {
		var doc string
		err := tx.QueryRow(ctx, `SELECT doc FROM quality_run WHERE app = $1 AND id = $2 FOR UPDATE`, app, id).Scan(&doc)
		if errors.Is(err, pgx.ErrNoRows) {
			return quality.RunNotFound(id)
		}
		if err != nil {
			return err
		}
		r, err := dec[quality.Run](doc)
		if err != nil {
			return err
		}
		if r, err = u.Apply(r); err != nil {
			return err
		}
		out = r.UTC()
		if doc, err = enc(out); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE quality_run SET status = $2, doc = $3 WHERE id = $1`, id, string(out.Status), doc)
		return err
	})
	if err != nil {
		return quality.Run{}, err
	}
	return out, nil
}

// DeleteRun implements quality.Store.
func (s *Store) DeleteRun(ctx context.Context, app, id string) error {
	return s.inTx(ctx, "delete run", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM quality_run WHERE app = $1 AND id = $2`, app, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return quality.RunNotFound(id)
		}
		_, err = tx.Exec(ctx, `DELETE FROM quality_replay WHERE run = $1`, id)
		return err
	})
}

// ---- replays --------------------------------------------------------------------------------

// PutReplay implements quality.Store: the run's row read FOR SHARE, so a
// delete of the run waits for the replay, or the replay for the delete.
func (s *Store) PutReplay(ctx context.Context, r quality.Replay) error {
	r = quality.Micro(r)
	r = r.UTC()
	doc, err := enc(r)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put replay", func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `SELECT id FROM quality_run WHERE id = $1 FOR SHARE`, r.Run).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return quality.RunNotFound(r.Run)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO quality_replay (run, case_id, arm, at, doc) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (run, case_id, arm) DO UPDATE SET at = excluded.at, doc = excluded.doc`, r.Run, r.Case, r.Arm, nanos(r.At), doc)
		return err
	})
}

// GetReplay implements quality.Store.
func (s *Store) GetReplay(ctx context.Context, run, caseID, arm string) (quality.Replay, error) {
	return one[quality.Replay](ctx, s, "get replay", quality.ReplayNotFound(run, caseID, arm),
		`SELECT doc FROM quality_replay WHERE run = $1 AND case_id = $2 AND arm = $3`, run, caseID, arm)
}

// ListReplays implements quality.Store.
func (s *Store) ListReplays(ctx context.Context, run string) ([]quality.Replay, error) {
	return many[quality.Replay](ctx, s, "list replays", `SELECT doc FROM quality_replay WHERE run = $1 ORDER BY case_id COLLATE "C", arm COLLATE "C"`, run)
}

// ---- evals ----------------------------------------------------------------------------------

// PutEval implements quality.Store.
func (s *Store) PutEval(ctx context.Context, e quality.Eval) error {
	e = quality.Micro(e)
	e = e.UTC()
	doc, err := enc(e)
	if err != nil {
		return err
	}
	return s.exec(ctx, "put eval", quality.Duplicate("eval", fmt.Sprintf("%s version %d", e.Name, e.Version)),
		`INSERT INTO quality_eval (app, name, version, created_at, doc) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		e.App, e.Name, e.Version, nanos(e.CreatedAt), doc)
}

// GetEval implements quality.Store.
func (s *Store) GetEval(ctx context.Context, app, name string, version int) (quality.Eval, error) {
	return one[quality.Eval](ctx, s, "get eval", quality.EvalNotFound(name, version),
		`SELECT doc FROM quality_eval WHERE app = $1 AND name = $2 AND ($3 = 0 OR version = $3) ORDER BY version DESC LIMIT 1`, app, name, version)
}

// ListEvals implements quality.Store.
func (s *Store) ListEvals(ctx context.Context, app string) ([]quality.Eval, error) {
	return many[quality.Eval](ctx, s, "list evals", `SELECT DISTINCT ON (name COLLATE "C") doc FROM quality_eval
		WHERE app = $1 ORDER BY name COLLATE "C", version DESC`, app)
}

// DeleteEval implements quality.Store.
func (s *Store) DeleteEval(ctx context.Context, app, name string) error {
	return s.inTx(ctx, "delete eval", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM quality_eval WHERE app = $1 AND name = $2`, app, name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return quality.EvalNotFound(name, 0)
		}
		_, err = tx.Exec(ctx, `DELETE FROM quality_grade WHERE app = $1 AND eval = $2`, app, name)
		return err
	})
}

// PutGrade implements quality.Store: the version's row read FOR SHARE, so a
// delete of the eval waits for the grade, or the grade for the delete.
func (s *Store) PutGrade(ctx context.Context, g quality.Grade) error {
	g = quality.Micro(g)
	g = g.UTC()
	doc, err := enc(g)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put grade", func(tx pgx.Tx) error {
		var v int
		err := tx.QueryRow(ctx, `SELECT version FROM quality_eval WHERE app = $1 AND name = $2 AND version = $3 FOR SHARE`, g.App, g.Eval, g.Version).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return quality.EvalNotFound(g.Eval, g.Version)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO quality_grade (app, eval, version, session, run, gkey, matched_at, doc, partition) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (app, eval, gkey) DO UPDATE SET partition = excluded.partition, run = excluded.run, matched_at = excluded.matched_at, doc = excluded.doc`,
			g.App, g.Eval, g.Version, g.Session, g.Run, g.Key(), nanos(g.MatchedAt), doc, g.Partition)
		return err
	})
}

// ListGrades implements quality.Store.
func (s *Store) ListGrades(ctx context.Context, app, eval string, f quality.GradeFilter) ([]quality.Grade, error) {
	f = f.AtMicro()
	q := `SELECT doc FROM quality_grade WHERE app = $1 AND eval = $2`
	args := []any{app, eval}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Version > 0 {
		q += ` AND version = ` + arg(f.Version)
	}
	if f.Session != "" {
		q += ` AND session = ` + arg(f.Session)
	}
	if f.Run != "" {
		q += ` AND run = ` + arg(f.Run)
	}
	if f.Live {
		q += ` AND run = ''`
	}
	if !f.Since.IsZero() {
		q += ` AND matched_at >= ` + arg(nanos(f.Since))
	}
	if !f.Until.IsZero() {
		q += ` AND matched_at < ` + arg(nanos(f.Until))
	}
	if f.After != nil {
		at := arg(nanos(f.After.MatchedAt))
		q += ` AND (matched_at < ` + at + ` OR matched_at = ` + at + ` AND gkey < ` + arg(f.After.Key) + `)`
	}
	q += ` ORDER BY matched_at DESC, gkey DESC`
	if f.Limit > 0 {
		q += ` LIMIT ` + arg(f.Limit)
	}
	return many[quality.Grade](ctx, s, "list grades", q, args...)
}
