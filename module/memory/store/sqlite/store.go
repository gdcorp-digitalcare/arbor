// Package sqlite is the memory module's Store on SQLite: its own tables
// (memory_note, memory_note_revision, memory_call) beside the kernel's in the node's file, on the
// node's handle. Every write is one transaction: the call is checked, the
// note written, the call recorded.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite memory store. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ mem.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("memory sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("memory sqlite: "+op, err)
	}
	return domain.Internal("memory sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("memory sqlite: "+op, err)
	}
	return nil
}

func micros(t time.Time) int64 { return t.UTC().UnixMicro() }

func fromMicros(us int64) time.Time { return time.UnixMicro(us).UTC() }

// inTx runs fn in one transaction, committing when it returns nil.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, op, err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		if domain.As(err) != nil {
			return err
		}
		return fail(ctx, op, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, op, err)
	}
	return nil
}

// recorded is the result a call already applied recorded, if it was.
func recorded(ctx context.Context, tx *sql.Tx, c mem.Call) (mem.Result, bool, error) {
	if c.ID == "" {
		return mem.Result{}, false, nil
	}
	var res, digest string
	err := tx.QueryRowContext(ctx, `SELECT result, digest FROM memory_call WHERE app = ? AND session_id = ? AND written_by = ? AND call_id = ?`,
		c.App, c.Session, c.By, c.ID).Scan(&res, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return mem.Result{}, false, nil
	}
	if err != nil {
		return mem.Result{}, false, err
	}
	r := mem.ParseResult(res)
	r.Digest = digest
	return r, true, nil
}

func record(ctx context.Context, tx *sql.Tx, c mem.Call, r mem.Result) error {
	if c.ID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_call (app, session_id, written_by, call_id, result, digest, at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.App, c.Session, c.By, c.ID, mem.ResultJSON(r), c.Digest, micros(c.At))
	return err
}

const refWhere = `app = ? AND partition_id = ? AND session_id = ? AND among = ? AND owner = ? AND note_key = ?`

func refArgs(r mem.Ref) []any {
	return []any{r.App, r.Partition, r.Session, string(r.Among), r.Owner, r.Key}
}

// Put implements mem.Store.
func (s *Store) Put(ctx context.Context, w mem.Write) (mem.Result, error) {
	if err := done(ctx, "put"); err != nil {
		return mem.Result{}, err
	}
	var out mem.Result
	err := s.inTx(ctx, "put", func(tx *sql.Tx) error {
		if r, ok, err := recorded(ctx, tx, w.Call); err != nil || ok {
			out = r
			return err
		}
		// the same text and description store nothing
		var cur struct {
			desc, body string
			v          int64
		}
		switch err := tx.QueryRowContext(ctx, `SELECT description, body, version FROM memory_note WHERE `+refWhere, refArgs(w.Ref)...).Scan(&cur.desc, &cur.body, &cur.v); {
		case err == nil && cur.desc == w.Description && cur.body == w.Text:
			out = mem.Unchanged(w.Ref, cur.v)
			out.Digest = w.Call.Digest
			return record(ctx, tx, w.Call, out)
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var v int64
		err := tx.QueryRowContext(ctx, `INSERT INTO memory_note (app, partition_id, session_id, among, owner, note_key, description, body, written_by, call_id, version, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
			ON CONFLICT (app, partition_id, session_id, among, owner, note_key) DO UPDATE SET
			  description = excluded.description, body = excluded.body, written_by = excluded.written_by,
			  call_id = excluded.call_id, version = memory_note.version + 1, updated_at = excluded.updated_at
			RETURNING version`,
			append(refArgs(w.Ref), w.Description, w.Text, w.Call.By, w.Call.ID, micros(w.Call.At))...).Scan(&v)
		if err != nil {
			return err
		}
		if err := appendRevision(ctx, tx, w.Ref, false, w.Description, w.Text, w.Call.By, w.Call.ID, v, micros(w.Call.At)); err != nil {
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
	if err := done(ctx, "delete"); err != nil {
		return mem.Result{}, err
	}
	var out mem.Result
	err := s.inTx(ctx, "delete", func(tx *sql.Tx) error {
		if r, ok, err := recorded(ctx, tx, call); err != nil || ok {
			out = r
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM memory_note WHERE `+refWhere, refArgs(ref)...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			if err := appendRevision(ctx, tx, ref, true, "", "", call.By, call.ID, 0, micros(call.At)); err != nil {
				return err
			}
		}
		out = mem.Deleted(ref, n > 0)
		out.Digest = call.Digest
		return record(ctx, tx, call, out)
	})
	if err != nil {
		return mem.Result{}, err
	}
	return out, nil
}

// appendRevision appends a session note's revision (a partition's or the
// app's note keeps none): the next seq of its ref.
func appendRevision(ctx context.Context, tx *sql.Tx, ref mem.Ref, deleted bool, desc, body, by, callID string, version, at int64) error {
	if ref.Session == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_note_revision (`+revCols+`)
		SELECT ?, ?, ?, ?, ?, COALESCE(MAX(seq), 0) + 1, ?, ?, ?, ?, ?, ?, ?
		  FROM memory_note_revision WHERE app = ? AND session_id = ? AND among = ? AND owner = ? AND note_key = ?`,
		ref.App, ref.Session, string(ref.Among), ref.Owner, ref.Key, deleted, desc, body, by, callID, version, at,
		ref.App, ref.Session, string(ref.Among), ref.Owner, ref.Key)
	return err
}

const revCols = `app, session_id, among, owner, note_key, seq, deleted, description, body, written_by, call_id, version, updated_at`

const noteCols = `app, partition_id, session_id, among, owner, note_key, description, body, written_by, call_id, version, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanNote(row scanner) (mem.Note, error) {
	var (
		n     mem.Note
		among string
		at    int64
	)
	if err := row.Scan(&n.App, &n.Partition, &n.Session, &among, &n.Owner, &n.Key, &n.Description, &n.Text, &n.By, &n.CallID, &n.Version, &at); err != nil {
		return mem.Note{}, err
	}
	n.Among = mem.Among(among)
	n.UpdatedAt = fromMicros(at)
	return n, nil
}

// Get implements mem.Store.
func (s *Store) Get(ctx context.Context, ref mem.Ref) (mem.Note, bool, error) {
	if err := done(ctx, "get"); err != nil {
		return mem.Note{}, false, err
	}
	n, err := scanNote(s.db.QueryRowContext(ctx, `SELECT `+noteCols+` FROM memory_note WHERE `+refWhere, refArgs(ref)...))
	if errors.Is(err, sql.ErrNoRows) {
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
	var (
		places []string
		args   = []any{f.App}
	)
	if len(f.Sessions) > 0 {
		places = append(places, `(session_id <> '' AND session_id IN (`+marks(len(f.Sessions))+`))`)
		for _, x := range f.Sessions {
			args = append(args, x)
		}
	}
	if f.AllPartitions {
		places = append(places, `(session_id = '' AND partition_id <> '')`)
	} else if len(f.Partitions) > 0 {
		places = append(places, `(session_id = '' AND partition_id <> '' AND partition_id IN (`+marks(len(f.Partitions))+`))`)
		for _, x := range f.Partitions {
			args = append(args, x)
		}
	}
	if f.AppWide {
		places = append(places, `(session_id = '' AND partition_id = '')`)
	}
	if len(places) == 0 {
		return out, nil
	}
	q := `SELECT ` + noteCols + ` FROM memory_note WHERE app = ? AND (` + strings.Join(places, " OR ") + `)`
	if f.Key != "" {
		q += ` AND note_key = ?`
		args = append(args, f.Key)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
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

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

// DeleteSession implements mem.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) error {
	if err := done(ctx, "delete session"); err != nil {
		return err
	}
	if session == "" {
		return nil
	}
	return s.inTx(ctx, "delete session", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_note WHERE app = ? AND session_id = ?`, app, session); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_note_revision WHERE app = ? AND session_id = ?`, app, session); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM memory_call WHERE app = ? AND session_id = ?`, app, session)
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
	return s.inTx(ctx, "delete partition", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM memory_note WHERE app = ? AND partition_id = ? AND session_id = ''`, app, partition)
		return err
	})
}

// CopySession implements mem.Store.
// The origin's revisions up to asOf are read in Go, grouped by note and
// renamed, then each note's are inserted (and its last one, unless a
// delete, as the note) when the target has no history of it, all in one
// transaction.
func (s *Store) CopySession(ctx context.Context, app, from, to string, owners map[string]string, asOf time.Time) error {
	if err := done(ctx, "copy session"); err != nil {
		return err
	}
	if from == "" || to == "" || from == to {
		return nil
	}
	return s.inTx(ctx, "copy session", func(tx *sql.Tx) error {
		cut := int64(0) // 0: every revision
		if !asOf.IsZero() {
			cut = micros(asOf)
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+revCols+` FROM memory_note_revision
			WHERE app = ? AND session_id = ? AND (? = 0 OR updated_at <= ?) ORDER BY among, owner, note_key, seq`, app, from, cut, cut)
		if err != nil {
			return err
		}
		type rev struct {
			ref     mem.Ref
			seq     int64
			deleted bool
			n       mem.Note
		}
		var revs []rev
		for rows.Next() {
			var (
				r     rev
				among string
				at    int64
			)
			if err := rows.Scan(&r.n.App, &r.n.Session, &among, &r.n.Owner, &r.n.Key, &r.seq, &r.deleted, &r.n.Description, &r.n.Text, &r.n.By, &r.n.CallID, &r.n.Version, &at); err != nil {
				_ = rows.Close()
				return err
			}
			r.n.Among = mem.Among(among)
			r.n.UpdatedAt = fromMicros(at)
			r.n.Session = to
			if o, ok := owners[r.n.Owner]; ok {
				r.n.Owner = o
			}
			r.ref = r.n.Ref()
			revs = append(revs, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for i := 0; i < len(revs); {
			j := i
			for j < len(revs) && revs[j].ref == revs[i].ref {
				j++
			}
			one := revs[i:j]
			i = j
			var had int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_note_revision WHERE app = ? AND session_id = ? AND among = ? AND owner = ? AND note_key = ?`,
				one[0].ref.App, to, string(one[0].ref.Among), one[0].ref.Owner, one[0].ref.Key).Scan(&had); err != nil {
				return err
			}
			if had > 0 {
				continue // copied already, or written since
			}
			for _, r := range one {
				if _, err := tx.ExecContext(ctx, `INSERT INTO memory_note_revision (`+revCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					r.n.App, to, string(r.n.Among), r.n.Owner, r.n.Key, r.seq, r.deleted, r.n.Description, r.n.Text, r.n.By, r.n.CallID, r.n.Version, micros(r.n.UpdatedAt)); err != nil {
					return err
				}
			}
			last := one[len(one)-1]
			if last.deleted {
				continue
			}
			n := last.n
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_note (`+noteCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (app, partition_id, session_id, among, owner, note_key) DO NOTHING`,
				append(refArgs(n.Ref()), n.Description, n.Text, n.By, n.CallID, n.Version, micros(n.UpdatedAt))...); err != nil {
				return err
			}
		}
		return nil
	})
}
