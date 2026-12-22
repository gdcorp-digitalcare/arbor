// Package postgres is the memory module's Store on Postgres: its own tables
// (memory_note, memory_note_revision, memory_call) beside the kernel's in the node's database, on
// the node's pool. Every write is one transaction that first claims its
// call (a concurrent repeat of the call waits on the claim, then returns
// the first one's result), then writes the note with one upsert that
// versions it (and appends a session note's revision), then records the
// result.
package postgres

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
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
const migrateLock = "arbor.module.memory.migrate"

// Store is the Postgres memory store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ mem.Store = (*Store)(nil)

// New applies the module's schema to the pool's database (idempotent) and
// returns the store.
func New(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	s := &Store{pool: pool}
	err := s.inTx(ctx, "migrate", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, migrateLock); err != nil {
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
func fail(ctx context.Context, op string, err error) error {
	if class, _ := pgerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("memory postgres: "+op, err)
	}
	return domain.Internal("memory postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("memory postgres: "+op, err)
	}
	return nil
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

// claim records the call as taken (with no result yet) and reports true,
// or, when the call was already applied, reports false and its result. A
// concurrent claim of the same call waits for the first transaction and
// then finds its result.
func claim(ctx context.Context, tx pgx.Tx, c mem.Call) (bool, mem.Result, error) {
	if c.ID == "" {
		return true, mem.Result{}, nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO memory_call (app, session_id, written_by, call_id, result, digest, at) VALUES ($1, $2, $3, $4, '', $5, $6)
		ON CONFLICT (app, session_id, written_by, call_id) DO NOTHING`, c.App, c.Session, c.By, c.ID, c.Digest, c.At.UTC())
	if err != nil {
		return false, mem.Result{}, err
	}
	if tag.RowsAffected() == 1 {
		return true, mem.Result{}, nil
	}
	var res, digest string
	if err := tx.QueryRow(ctx, `SELECT result, digest FROM memory_call WHERE app = $1 AND session_id = $2 AND written_by = $3 AND call_id = $4`,
		c.App, c.Session, c.By, c.ID).Scan(&res, &digest); err != nil {
		return false, mem.Result{}, err
	}
	r := mem.ParseResult(res)
	r.Digest = digest
	return false, r, nil
}

func record(ctx context.Context, tx pgx.Tx, c mem.Call, r mem.Result) error {
	if c.ID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE memory_call SET result = $5 WHERE app = $1 AND session_id = $2 AND written_by = $3 AND call_id = $4`,
		c.App, c.Session, c.By, c.ID, mem.ResultJSON(r))
	return err
}

const refWhere = `app = $1 AND partition_id = $2 AND session_id = $3 AND among = $4 AND owner = $5 AND note_key = $6`

func refArgs(r mem.Ref) []any {
	return []any{r.App, r.Partition, r.Session, string(r.Among), r.Owner, r.Key}
}

// Put implements mem.Store.
func (s *Store) Put(ctx context.Context, w mem.Write) (mem.Result, error) {
	var out mem.Result
	err := s.inTx(ctx, "put", func(tx pgx.Tx) error {
		fresh, r, err := claim(ctx, tx, w.Call)
		if err != nil || !fresh {
			out = r
			return err
		}
		// the same text and description store nothing (the row lock
		// orders concurrent writers of one note)
		var cur struct {
			desc, body string
			v          int64
		}
		switch err := tx.QueryRow(ctx, `SELECT description, body, version FROM memory_note WHERE `+refWhere+` FOR UPDATE`, refArgs(w.Ref)...).Scan(&cur.desc, &cur.body, &cur.v); {
		case err == nil && cur.desc == w.Description && cur.body == w.Text:
			out = mem.Unchanged(w.Ref, cur.v)
			out.Digest = w.Call.Digest
			return record(ctx, tx, w.Call, out)
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		var v int64
		err = tx.QueryRow(ctx, `INSERT INTO memory_note (app, partition_id, session_id, among, owner, note_key, description, body, written_by, call_id, version, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 1, $11)
			ON CONFLICT (app, partition_id, session_id, among, owner, note_key) DO UPDATE SET
			  description = EXCLUDED.description, body = EXCLUDED.body, written_by = EXCLUDED.written_by,
			  call_id = EXCLUDED.call_id, version = memory_note.version + 1, updated_at = EXCLUDED.updated_at
			RETURNING version`,
			append(refArgs(w.Ref), w.Description, w.Text, w.Call.By, w.Call.ID, w.Call.At.UTC())...).Scan(&v)
		if err != nil {
			return err
		}
		if err := appendRevision(ctx, tx, w.Ref, false, w.Description, w.Text, w.Call.By, w.Call.ID, v, w.Call.At); err != nil {
			return err
		}
		out = mem.Written(w.Ref, v)
		out.Digest = w.Call.Digest
		return record(ctx, tx, w.Call, out)
	})
	if err != nil {
		return mem.Result{}, err
	}
	return out, nil
}

// Delete implements mem.Store.
func (s *Store) Delete(ctx context.Context, ref mem.Ref, call mem.Call) (mem.Result, error) {
	var out mem.Result
	err := s.inTx(ctx, "delete", func(tx pgx.Tx) error {
		fresh, r, err := claim(ctx, tx, call)
		if err != nil || !fresh {
			out = r
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM memory_note WHERE `+refWhere, refArgs(ref)...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if err := appendRevision(ctx, tx, ref, true, "", "", call.By, call.ID, 0, call.At); err != nil {
				return err
			}
		}
		out = mem.Deleted(ref, tag.RowsAffected() > 0)
		out.Digest = call.Digest
		return record(ctx, tx, call, out)
	})
	if err != nil {
		return mem.Result{}, err
	}
	return out, nil
}

// appendRevision appends a session note's revision (a partition's or the
// app's note keeps none): the next seq of its ref. The note's row lock (the
// upsert's or the delete's) orders concurrent writers of one note.
func appendRevision(ctx context.Context, tx pgx.Tx, ref mem.Ref, deleted bool, desc, body, by, callID string, version int64, at time.Time) error {
	if ref.Session == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO memory_note_revision (`+revCols+`)
		SELECT $1, $2, $3, $4, $5, COALESCE(MAX(seq), 0) + 1, $6, $7, $8, $9, $10, $11, $12
		  FROM memory_note_revision WHERE app = $1 AND session_id = $2 AND among = $3 AND owner = $4 AND note_key = $5`,
		ref.App, ref.Session, string(ref.Among), ref.Owner, ref.Key, deleted, desc, body, by, callID, version, at.UTC())
	return err
}

const revCols = `app, session_id, among, owner, note_key, seq, deleted, description, body, written_by, call_id, version, updated_at`

const noteCols = `app, partition_id, session_id, among, owner, note_key, description, body, written_by, call_id, version, updated_at`

func scanNote(row pgx.Row) (mem.Note, error) {
	var (
		n     mem.Note
		among string
		at    time.Time
	)
	if err := row.Scan(&n.App, &n.Partition, &n.Session, &among, &n.Owner, &n.Key, &n.Description, &n.Text, &n.By, &n.CallID, &n.Version, &at); err != nil {
		return mem.Note{}, err
	}
	n.Among = mem.Among(among)
	n.UpdatedAt = at.UTC()
	return n, nil
}

// Get implements mem.Store.
func (s *Store) Get(ctx context.Context, ref mem.Ref) (mem.Note, bool, error) {
	if err := done(ctx, "get"); err != nil {
		return mem.Note{}, false, err
	}
	n, err := scanNote(s.pool.QueryRow(ctx, `SELECT `+noteCols+` FROM memory_note WHERE `+refWhere, refArgs(ref)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return mem.Note{}, false, nil
	}
	if err != nil {
		return mem.Note{}, false, fail(ctx, "get", err)
	}
	return n, true, nil
}

// List implements mem.Store.
func (s *Store) List(ctx context.Context, f mem.Filter) ([]mem.Note, error) {
	if err := done(ctx, "list"); err != nil {
		return nil, err
	}
	out := []mem.Note{}
	if len(f.Sessions) == 0 && len(f.Partitions) == 0 && !f.AllPartitions && !f.AppWide {
		return out, nil
	}
	sessions, partitions := f.Sessions, f.Partitions
	if sessions == nil {
		sessions = []string{}
	}
	if partitions == nil {
		partitions = []string{}
	}
	rows, err := s.pool.Query(ctx, `SELECT `+noteCols+` FROM memory_note
		WHERE app = $1
		  AND ((session_id <> '' AND session_id = ANY($2::text[]))
		    OR (session_id = '' AND partition_id <> '' AND ($6::boolean OR partition_id = ANY($3::text[])))
		    OR (session_id = '' AND partition_id = '' AND $4::boolean))
		  AND ($5 = '' OR note_key = $5)`,
		f.App, sessions, partitions, f.AppWide, f.Key, f.AllPartitions)
	if err != nil {
		return nil, fail(ctx, "list", err)
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, fail(ctx, "list", err)
		}
		if f.Admits(n) {
			out = append(out, n)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "list", err)
	}
	mem.Sort(out)
	return out, nil
}

// DeleteSession implements mem.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) error {
	if err := done(ctx, "delete session"); err != nil {
		return err
	}
	if session == "" {
		return nil
	}
	return s.inTx(ctx, "delete session", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM memory_note WHERE app = $1 AND session_id = $2`, app, session); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM memory_note_revision WHERE app = $1 AND session_id = $2`, app, session); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM memory_call WHERE app = $1 AND session_id = $2`, app, session)
		return err
	})
}

// DeletePartition implements mem.Store.
func (s *Store) DeletePartition(ctx context.Context, app, partition string) error {
	if err := done(ctx, "delete partition"); err != nil {
		return err
	}
	if partition == "" {
		return nil
	}
	return s.inTx(ctx, "delete partition", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM memory_note WHERE app = $1 AND partition_id = $2 AND session_id = ''`, app, partition)
		return err
	})
}

// CopySession implements mem.Store.
// Two set-based inserts in one transaction, the owner renamed through the
// map (passed as two parallel arrays), each skipping a note whose history
// the target already has: first the notes, each its last revision up to
// asOf unless that is its delete; then the revisions up to asOf.
func (s *Store) CopySession(ctx context.Context, app, from, to string, owners map[string]string, asOf time.Time) error {
	if err := done(ctx, "copy session"); err != nil {
		return err
	}
	if from == "" || to == "" || from == to {
		return nil
	}
	olds, news := make([]string, 0, len(owners)), make([]string, 0, len(owners))
	for o, n := range owners {
		olds, news = append(olds, o), append(news, n)
	}
	// The notes the target already has are read once (MATERIALIZED), so the
	// check is never a scan of the revisions once a revision copied, the plan
	// a connection kept from a young database (docs/tasks.md K-23).
	const upTo = `WITH have AS MATERIALIZED (
		    SELECT DISTINCT x.among, x.owner, x.note_key FROM memory_note_revision x WHERE x.app = $1 AND x.session_id = $3)
		SELECT r.*, COALESCE(m.new_owner, r.owner) AS to_owner
		  FROM memory_note_revision r
		  LEFT JOIN unnest($4::text[], $5::text[]) AS m(old_owner, new_owner) ON m.old_owner = r.owner
		 WHERE r.app = $1 AND r.session_id = $2 AND ($6::timestamptz IS NULL OR r.updated_at <= $6)
		   AND NOT EXISTS (SELECT 1 FROM have h
		                    WHERE h.among = r.among AND h.owner = COALESCE(m.new_owner, r.owner) AND h.note_key = r.note_key)`
	return s.inTx(ctx, "copy session", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO memory_note (`+noteCols+`)
			SELECT l.app, '', $3, l.among, l.to_owner, l.note_key, l.description, l.body, l.written_by, l.call_id, l.version, l.updated_at
			  FROM (SELECT DISTINCT ON (u.among, u.owner, u.note_key) u.* FROM (`+upTo+`) u
			         ORDER BY u.among, u.owner, u.note_key, u.seq DESC) l
			 WHERE NOT l.deleted
			ON CONFLICT (app, partition_id, session_id, among, owner, note_key) DO NOTHING`,
			app, from, to, olds, news, cutoff(asOf)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO memory_note_revision (`+revCols+`)
			SELECT u.app, $3, u.among, u.to_owner, u.note_key, u.seq, u.deleted, u.description, u.body, u.written_by, u.call_id, u.version, u.updated_at
			  FROM (`+upTo+`) u
			ON CONFLICT (app, session_id, among, owner, note_key, seq) DO NOTHING`,
			app, from, to, olds, news, cutoff(asOf))
		return err
	})
}

// cutoff is a fork's as-of time as a query argument: nil (no cutoff) when
// zero.
func cutoff(asOf time.Time) *time.Time {
	if asOf.IsZero() {
		return nil
	}
	t := asOf.UTC().Truncate(time.Microsecond)
	return &t
}
