// Package sqlite is the quality module's Store on SQLite: its own tables
// (quality_case, quality_benchmark, quality_experiment, quality_run,
// quality_replay, quality_eval, quality_grade) beside the
// kernel's in the node's file, on the node's handle. Each row holds its
// entity whole as JSON beside the columns it is found by; a change of a
// run is one transaction that reads the row, changes it as the memory store
// does and writes it back.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite quality store. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ quality.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("quality sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
// A domain error passes through.
func fail(ctx context.Context, op string, err error) error {
	if domain.As(err) != nil {
		return err
	}
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("quality sqlite: "+op, err)
	}
	return domain.Internal("quality sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("quality sqlite: "+op, err)
	}
	return nil
}

func nanos(t time.Time) int64 { return t.UTC().Truncate(time.Microsecond).UnixNano() }

func enc(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", domain.Internal("quality sqlite: encode", err)
	}
	return string(b), nil
}

func dec[T any](doc string) (T, error) {
	var v T
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return v, domain.Internal("quality sqlite: decode", err)
	}
	return v, nil
}

// inTx runs fn in one transaction, committing when it returns nil.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx *sql.Tx) error) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, op, err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return fail(ctx, op, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, op, err)
	}
	return nil
}

// insert runs an INSERT … ON CONFLICT DO NOTHING; dup is the error when it
// wrote nothing.
func (s *Store) insert(ctx context.Context, op string, dup error, q string, args ...any) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fail(ctx, op, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fail(ctx, op, err)
	} else if n == 0 {
		return dup
	}
	return nil
}

// remove runs a DELETE; missing is the error when it removed nothing.
func (s *Store) remove(ctx context.Context, op string, missing error, q string, args ...any) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fail(ctx, op, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fail(ctx, op, err)
	} else if n == 0 {
		return missing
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
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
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
	rows, err := s.db.QueryContext(ctx, q, args...)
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
	return s.insert(ctx, "create case", quality.Duplicate("case", c.ID),
		`INSERT INTO quality_case (app, id, experiment, benchmark, prefix, origin_session, origin_at, origin_app, origin_partition, created_at, doc) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT DO NOTHING`, c.App, c.ID, c.Experiment, c.Benchmark, c.Origin.Prefix, c.Origin.Session, c.Origin.At, c.Origin.App, c.Origin.Partition, nanos(c.CreatedAt), doc)
}

// GetCase implements quality.Store.
func (s *Store) GetCase(ctx context.Context, app, id string) (quality.Case, error) {
	return one[quality.Case](ctx, s, "get case", quality.CaseNotFound(id), `SELECT doc FROM quality_case WHERE app = ? AND id = ?`, app, id)
}

// ListCases implements quality.Store.
func (s *Store) ListCases(ctx context.Context, app string, f quality.CaseFilter) ([]quality.Case, error) {
	return many[quality.Case](ctx, s, "list cases", `SELECT doc FROM quality_case WHERE app = ? AND (? = '' OR experiment = ?) AND (? = '' OR benchmark = ?)
		ORDER BY created_at, id`, app, f.Experiment, f.Experiment, f.Benchmark, f.Benchmark)
}

// SetCaseMarks implements quality.Store.
func (s *Store) SetCaseMarks(ctx context.Context, app, id string, k quality.CaseMarks) (quality.Case, error) {
	var out quality.Case
	err := s.inTx(ctx, "set case marks", func(tx *sql.Tx) error {
		var doc string
		err := tx.QueryRowContext(ctx, `SELECT doc FROM quality_case WHERE app = ? AND id = ?`, app, id).Scan(&doc)
		if errors.Is(err, sql.ErrNoRows) {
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
		_, err = tx.ExecContext(ctx, `UPDATE quality_case SET doc = ? WHERE app = ? AND id = ?`, doc, app, id)
		return err
	})
	return out, err
}

// DeleteCase implements quality.Store.
func (s *Store) DeleteCase(ctx context.Context, app, id string) error {
	return s.remove(ctx, "delete case", quality.CaseNotFound(id), `DELETE FROM quality_case WHERE app = ? AND id = ?`, app, id)
}

// CasesWithPrefix implements quality.Store.
func (s *Store) CasesWithPrefix(ctx context.Context, app, digest string) ([]string, error) {
	cs, err := many[quality.Case](ctx, s, "cases with prefix", `SELECT doc FROM quality_case WHERE app = ? AND prefix = ? ORDER BY created_at, id`, app, digest)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out, nil
}

// CaseAt implements quality.Store.
func (s *Store) CaseAt(ctx context.Context, app, session string, at int64) (quality.Case, bool, error) {
	cs, err := many[quality.Case](ctx, s, "case at", `SELECT doc FROM quality_case WHERE app = ? AND origin_session = ? AND origin_at = ? AND prefix <> ''
		ORDER BY created_at, id LIMIT 1`, app, session, at)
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
	if err := done(ctx, "put benchmark"); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO quality_benchmark (app, name, updated_at, doc) VALUES (?, ?, ?, ?)
		ON CONFLICT (app, name) DO UPDATE SET updated_at = excluded.updated_at, doc = excluded.doc`, b.App, b.Name, nanos(b.UpdatedAt), doc)
	if err != nil {
		return fail(ctx, "put benchmark", err)
	}
	return nil
}

// GetBenchmark implements quality.Store.
func (s *Store) GetBenchmark(ctx context.Context, app, name string) (quality.Benchmark, error) {
	return one[quality.Benchmark](ctx, s, "get benchmark", quality.BenchmarkNotFound(name), `SELECT doc FROM quality_benchmark WHERE app = ? AND name = ?`, app, name)
}

// ListBenchmarks implements quality.Store.
func (s *Store) ListBenchmarks(ctx context.Context, app string) ([]quality.Benchmark, error) {
	return many[quality.Benchmark](ctx, s, "list benchmarks", `SELECT doc FROM quality_benchmark WHERE app = ? ORDER BY name`, app)
}

// DeleteBenchmark implements quality.Store.
func (s *Store) DeleteBenchmark(ctx context.Context, app, name string) error {
	return s.remove(ctx, "delete benchmark", quality.BenchmarkNotFound(name), `DELETE FROM quality_benchmark WHERE app = ? AND name = ?`, app, name)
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
	return s.insert(ctx, "create experiment", quality.Duplicate("experiment", e.ID),
		`INSERT INTO quality_experiment (app, id, status, rev, created_at, doc) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		e.App, e.ID, string(e.Status), e.Rev, nanos(e.CreatedAt), doc)
}

// GetExperiment implements quality.Store.
func (s *Store) GetExperiment(ctx context.Context, app, id string) (quality.Experiment, error) {
	return one[quality.Experiment](ctx, s, "get experiment", quality.ExperimentNotFound(id), `SELECT doc FROM quality_experiment WHERE app = ? AND id = ?`, app, id)
}

// ListExperiments implements quality.Store.
func (s *Store) ListExperiments(ctx context.Context, app string, f quality.ExperimentFilter) ([]quality.Experiment, error) {
	return many[quality.Experiment](ctx, s, "list experiments", `SELECT doc FROM quality_experiment WHERE app = ? AND (? = '' OR status = ?)
		ORDER BY created_at DESC, id DESC`, app, string(f.Status), string(f.Status))
}

// UpdateExperiment implements quality.Store.
func (s *Store) UpdateExperiment(ctx context.Context, e quality.Experiment) error {
	e = quality.Micro(e)
	e = e.UTC()
	doc, err := enc(e)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "update experiment", func(tx *sql.Tx) error {
		var rev int
		err := tx.QueryRowContext(ctx, `SELECT rev FROM quality_experiment WHERE app = ? AND id = ?`, e.App, e.ID).Scan(&rev)
		if errors.Is(err, sql.ErrNoRows) {
			return quality.ExperimentNotFound(e.ID)
		}
		if err != nil {
			return err
		}
		if rev != e.Rev-1 {
			return quality.ExperimentChanged(e.ID, rev)
		}
		_, err = tx.ExecContext(ctx, `UPDATE quality_experiment SET status = ?, rev = ?, doc = ? WHERE app = ? AND id = ?`, string(e.Status), e.Rev, doc, e.App, e.ID)
		return err
	})
}

// DeleteExperiment implements quality.Store.
func (s *Store) DeleteExperiment(ctx context.Context, app, id string) error {
	return s.remove(ctx, "delete experiment", quality.ExperimentNotFound(id), `DELETE FROM quality_experiment WHERE app = ? AND id = ?`, app, id)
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
	return s.insert(ctx, "create run", quality.Duplicate("run", r.ID),
		`INSERT INTO quality_run (id, app, status, owner_kind, owner_id, probe_session, probe_origin_app, probe_origin_partition, created_at, doc) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		r.ID, r.App, string(r.Status), r.Owner.Kind, r.Owner.ID, probe.Session, probe.App, probe.Partition, nanos(r.CreatedAt), doc)
}

// GetRun implements quality.Store.
func (s *Store) GetRun(ctx context.Context, app, id string) (quality.Run, error) {
	return one[quality.Run](ctx, s, "get run", quality.RunNotFound(id), `SELECT doc FROM quality_run WHERE app = ? AND id = ?`, app, id)
}

// ListRuns implements quality.Store.
func (s *Store) ListRuns(ctx context.Context, app string, f quality.RunFilter) ([]quality.Run, error) {
	limit := -1
	if f.Limit > 0 {
		limit = f.Limit
	}
	return many[quality.Run](ctx, s, "list runs", `SELECT doc FROM quality_run WHERE app = ? AND (? = '' OR status = ?)
		AND (? = '' OR owner_kind = ?) AND (? = '' OR owner_id = ?)
		ORDER BY created_at DESC, id DESC LIMIT ?`, app, string(f.Status), string(f.Status), f.Owner.Kind, f.Owner.Kind, f.Owner.ID, f.Owner.ID, limit)
}

// UpdateRun implements quality.Store.
func (s *Store) UpdateRun(ctx context.Context, app, id string, u quality.RunUpdate) (quality.Run, error) {
	u = quality.Micro(u)
	var out quality.Run
	err := s.inTx(ctx, "update run", func(tx *sql.Tx) error {
		var doc string
		err := tx.QueryRowContext(ctx, `SELECT doc FROM quality_run WHERE app = ? AND id = ?`, app, id).Scan(&doc)
		if errors.Is(err, sql.ErrNoRows) {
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
		_, err = tx.ExecContext(ctx, `UPDATE quality_run SET status = ?, doc = ? WHERE id = ?`, string(out.Status), doc, id)
		return err
	})
	if err != nil {
		return quality.Run{}, err
	}
	return out, nil
}

// DeleteRun implements quality.Store.
func (s *Store) DeleteRun(ctx context.Context, app, id string) error {
	return s.inTx(ctx, "delete run", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM quality_run WHERE app = ? AND id = ?`, app, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return quality.RunNotFound(id)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM quality_replay WHERE run = ?`, id)
		return err
	})
}

// ---- replays --------------------------------------------------------------------------------

// PutReplay implements quality.Store.
func (s *Store) PutReplay(ctx context.Context, r quality.Replay) error {
	r = quality.Micro(r)
	r = r.UTC()
	doc, err := enc(r)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put replay", func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM quality_run WHERE id = ?`, r.Run).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return quality.RunNotFound(r.Run)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO quality_replay (run, case_id, arm, at, doc) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (run, case_id, arm) DO UPDATE SET at = excluded.at, doc = excluded.doc`, r.Run, r.Case, r.Arm, nanos(r.At), doc)
		return err
	})
}

// GetReplay implements quality.Store.
func (s *Store) GetReplay(ctx context.Context, run, caseID, arm string) (quality.Replay, error) {
	return one[quality.Replay](ctx, s, "get replay", quality.ReplayNotFound(run, caseID, arm),
		`SELECT doc FROM quality_replay WHERE run = ? AND case_id = ? AND arm = ?`, run, caseID, arm)
}

// ListReplays implements quality.Store.
func (s *Store) ListReplays(ctx context.Context, run string) ([]quality.Replay, error) {
	return many[quality.Replay](ctx, s, "list replays", `SELECT doc FROM quality_replay WHERE run = ? ORDER BY case_id, arm`, run)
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
	return s.insert(ctx, "put eval", quality.Duplicate("eval", fmt.Sprintf("%s version %d", e.Name, e.Version)),
		`INSERT INTO quality_eval (app, name, version, created_at, doc) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		e.App, e.Name, e.Version, nanos(e.CreatedAt), doc)
}

// GetEval implements quality.Store.
func (s *Store) GetEval(ctx context.Context, app, name string, version int) (quality.Eval, error) {
	return one[quality.Eval](ctx, s, "get eval", quality.EvalNotFound(name, version),
		`SELECT doc FROM quality_eval WHERE app = ? AND name = ? AND (? = 0 OR version = ?) ORDER BY version DESC LIMIT 1`, app, name, version, version)
}

// ListEvals implements quality.Store.
func (s *Store) ListEvals(ctx context.Context, app string) ([]quality.Eval, error) {
	return many[quality.Eval](ctx, s, "list evals", `SELECT e.doc FROM quality_eval e
		WHERE e.app = ? AND e.version = (SELECT MAX(version) FROM quality_eval x WHERE x.app = e.app AND x.name = e.name)
		ORDER BY e.name`, app)
}

// DeleteEval implements quality.Store.
func (s *Store) DeleteEval(ctx context.Context, app, name string) error {
	return s.inTx(ctx, "delete eval", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM quality_eval WHERE app = ? AND name = ?`, app, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return quality.EvalNotFound(name, 0)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM quality_grade WHERE app = ? AND eval = ?`, app, name)
		return err
	})
}

// PutGrade implements quality.Store.
func (s *Store) PutGrade(ctx context.Context, g quality.Grade) error {
	g = quality.Micro(g)
	g = g.UTC()
	doc, err := enc(g)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "put grade", func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM quality_eval WHERE app = ? AND name = ? AND version = ?`, g.App, g.Eval, g.Version).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return quality.EvalNotFound(g.Eval, g.Version)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO quality_grade (app, eval, version, session, partition, run, gkey, matched_at, doc) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (app, eval, gkey) DO UPDATE SET partition = excluded.partition, run = excluded.run, matched_at = excluded.matched_at, doc = excluded.doc`,
			g.App, g.Eval, g.Version, g.Session, g.Partition, g.Run, g.Key(), nanos(g.MatchedAt), doc)
		return err
	})
}

// ListGrades implements quality.Store.
func (s *Store) ListGrades(ctx context.Context, app, eval string, f quality.GradeFilter) ([]quality.Grade, error) {
	f = f.AtMicro()
	q := `SELECT doc FROM quality_grade WHERE app = ? AND eval = ?`
	args := []any{app, eval}
	if f.Version > 0 {
		q, args = q+` AND version = ?`, append(args, f.Version)
	}
	if f.Session != "" {
		q, args = q+` AND session = ?`, append(args, f.Session)
	}
	if f.Run != "" {
		q, args = q+` AND run = ?`, append(args, f.Run)
	}
	if f.Live {
		q = q + ` AND run = ''`
	}
	if !f.Since.IsZero() {
		q, args = q+` AND matched_at >= ?`, append(args, nanos(f.Since))
	}
	if !f.Until.IsZero() {
		q, args = q+` AND matched_at < ?`, append(args, nanos(f.Until))
	}
	if f.After != nil {
		at := nanos(f.After.MatchedAt)
		q, args = q+` AND (matched_at < ? OR matched_at = ? AND gkey < ?)`, append(args, at, at, f.After.Key)
	}
	limit := -1
	if f.Limit > 0 {
		limit = f.Limit
	}
	q, args = q+` ORDER BY matched_at DESC, gkey DESC LIMIT ?`, append(args, limit)
	return many[quality.Grade](ctx, s, "list grades", q, args...)
}
