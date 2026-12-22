// Package sqlite is the catalog's Store on SQLite: its own tables
// (catalog_*) beside the kernel's in the node's file, on the node's handle.
// Every call is one transaction.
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
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite catalog. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct {
	db      *sql.DB
	onStage atomic.Pointer[func(op, stage string)]
}

var _ catalog.Store = (*Store)(nil)

// New applies the catalog's schema (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	s := &Store{db: db}
	err := s.inTx(context.Background(), "schema", func(tx *sql.Tx) error {
		_, err := tx.Exec(schema)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// fail maps a driver error by storeerr's rule: unavailable (retryable) only
// when the store could not be reached or the call could not be carried (a
// closed database, a done context, an I/O error underneath); SQLite's own
// answer (a result code) and anything else, a Scan or argument bug among
// them, is internal and never retried.
func fail(ctx context.Context, op string, err error) error {
	class, _ := sqliteerr.Classify(ctx, err)
	if class == storeerr.Unavailable {
		return domain.Unavailable("catalog sqlite: "+op, err)
	}
	return domain.Internal("catalog sqlite: "+op, err)
}

// inTx runs fn in one transaction, committing when it returns nil. A domain
// error from fn rolls back and is returned as is.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("catalog sqlite: "+op+": the caller's context is done", err)
	}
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

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func ns(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Truncate(time.Microsecond).UnixNano()
}

func fromNS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func jsonText(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("catalog sqlite: marshal %T: %v", v, err)) // plain data only
	}
	return string(b)
}

// sourceText is the JSON for the source column: NULL when the build has no
// source, so a read hands back nil rather than an empty struct.
func sourceText(src *catalog.Source) any {
	if src == nil {
		return nil
	}
	return mustJSON(src)
}

func sourceOf(s sql.NullString) (*catalog.Source, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	var src catalog.Source
	if err := json.Unmarshal([]byte(s.String), &src); err != nil {
		return nil, fmt.Errorf("decode build source: %w", err)
	}
	return &src, nil
}

type scanner interface{ Scan(...any) error }

// ---- builds -----------------------------------------------------------------

const buildCols = "app, digest, coalesce(manifest, ''), artifact, source, source_map, contract, created_at, created_by"

func scanBuild(r scanner) (catalog.Build, error) {
	var b catalog.Build
	var manifest string
	var source sql.NullString
	var created int64
	if err := r.Scan(&b.App, &b.Digest, &manifest, &b.Artifact, &source, &b.SourceMap, &b.Contract, &created, &b.CreatedBy); err != nil {
		return catalog.Build{}, err
	}
	if manifest != "" {
		b.Manifest = json.RawMessage(manifest)
	}
	b.CreatedAt = fromNS(created)
	var err error
	b.Source, err = sourceOf(source)
	return b, err
}

func getBuild(ctx context.Context, tx *sql.Tx, app, digest string) (catalog.Build, bool, error) {
	b, err := scanBuild(tx.QueryRowContext(ctx, `SELECT `+buildCols+` FROM catalog_build WHERE app = ? AND digest = ?`, app, digest))
	if isNoRows(err) {
		return catalog.Build{}, false, nil
	}
	return b, err == nil, err
}

func (s *Store) PutBuild(ctx context.Context, b catalog.Build) (catalog.Build, bool, error) {
	b = catalog.MicroBuild(b)
	var out catalog.Build
	var created bool
	err := s.inTx(ctx, "put build", func(tx *sql.Tx) error {
		cur, ok, err := getBuild(ctx, tx, b.App, b.Digest)
		if err != nil {
			return err
		}
		if ok {
			out = cur
			return nil
		}
		if err := insertBuild(ctx, tx, b); err != nil {
			return err
		}
		created = true
		out, _, err = getBuild(ctx, tx, b.App, b.Digest)
		return err
	})
	return out, created, err
}

func insertBuild(ctx context.Context, tx *sql.Tx, b catalog.Build) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_build (app, digest, manifest, artifact, source, source_map, contract, created_at, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.App, b.Digest, jsonText(b.Manifest), b.Artifact, sourceText(b.Source), b.SourceMap, b.Contract, ns(b.CreatedAt), b.CreatedBy)
	return err
}

func (s *Store) GetBuild(ctx context.Context, app, digest string) (catalog.Build, error) {
	var out catalog.Build
	err := s.inTx(ctx, "get build", func(tx *sql.Tx) error {
		b, ok, err := getBuild(ctx, tx, app, digest)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("build", app+"/"+digest)
		}
		out = b
		return nil
	})
	return out, err
}

func (s *Store) ListBuilds(ctx context.Context, app string) ([]catalog.Build, error) {
	out := []catalog.Build{}
	err := s.inTx(ctx, "list builds", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT app, digest, coalesce(manifest, ''), NULL, NULL, NULL, contract, created_at, created_by FROM catalog_build
			WHERE (? = '' OR app = ?) ORDER BY app, created_at, digest`, app, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, err := scanBuild(rows)
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

// ---- releases ---------------------------------------------------------------

const releaseCols = "app, version, digest, created_at, created_by, note, package_name, package_ref, package_integrity, package_size"

func scanRelease(r scanner) (catalog.Release, error) {
	var x catalog.Release
	var created int64
	if err := r.Scan(&x.App, &x.Version, &x.Digest, &created, &x.CreatedBy, &x.Note,
		&x.Package.Name, &x.Package.Ref, &x.Package.Integrity, &x.Package.Size); err != nil {
		return catalog.Release{}, err
	}
	x.CreatedAt = fromNS(created)
	return x, nil
}

func (s *Store) CreateRelease(ctx context.Context, r catalog.Release) (catalog.Release, error) {
	r = catalog.MicroRelease(r)
	if err := catalog.CheckVersion(r.Version); err != nil {
		return catalog.Release{}, err
	}
	err := s.inTx(ctx, "create release", func(tx *sql.Tx) error {
		if _, ok, err := getBuild(ctx, tx, r.App, r.Digest); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("build", r.App+"/"+r.Digest)
		}
		var err error
		r, err = insertRelease(ctx, tx, r)
		return err
	})
	if err != nil {
		return catalog.Release{}, err
	}
	return r, nil
}

// insertRelease stores r under its version: conflict.version_taken when
// the app has it.
func insertRelease(ctx context.Context, tx *sql.Tx, r catalog.Release) (catalog.Release, error) {
	if cur, ok, err := getRelease(ctx, tx, r.App, r.Version); err != nil {
		return catalog.Release{}, err
	} else if ok {
		return catalog.Release{}, catalog.VersionTaken(r.App, r.Version, cur.Digest, r.Digest)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_release (`+releaseCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.App, r.Version, r.Digest, ns(r.CreatedAt), r.CreatedBy, r.Note, r.Package.Name, r.Package.Ref, r.Package.Integrity, r.Package.Size)
	return r, err
}

func getRelease(ctx context.Context, tx *sql.Tx, app string, version string) (catalog.Release, bool, error) {
	r, err := scanRelease(tx.QueryRowContext(ctx, `SELECT `+releaseCols+` FROM catalog_release WHERE app = ? AND version = ?`, app, version))
	if isNoRows(err) {
		return catalog.Release{}, false, nil
	}
	return r, err == nil, err
}

func (s *Store) GetRelease(ctx context.Context, app string, version string) (catalog.Release, error) {
	var out catalog.Release
	err := s.inTx(ctx, "get release", func(tx *sql.Tx) error {
		r, ok, err := getRelease(ctx, tx, app, version)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("release", app+"/"+version)
		}
		out = r
		return nil
	})
	return out, err
}

func (s *Store) ListReleases(ctx context.Context, app string) ([]catalog.Release, error) {
	out := []catalog.Release{}
	err := s.inTx(ctx, "list releases", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+releaseCols+` FROM catalog_release WHERE (? = '' OR app = ?) ORDER BY app, version`, app, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRelease(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	catalog.SortReleases(out)
	return out, err
}

// ---- revisions --------------------------------------------------------------

const revisionCols = "app, number, release_version, settings_version, settings, requirements, note, created_at, created_by, publish_key"

func scanRevision(r scanner) (catalog.Revision, error) {
	var x catalog.Revision
	var settings, reqs string
	var created int64
	if err := r.Scan(&x.App, &x.Number, &x.ReleaseVersion, &x.SettingsVersion, &settings, &reqs, &x.Note, &created, &x.CreatedBy, &x.PublishKey); err != nil {
		return catalog.Revision{}, err
	}
	if err := json.Unmarshal([]byte(settings), &x.Settings); err != nil {
		return catalog.Revision{}, fmt.Errorf("decode revision settings: %w", err)
	}
	if reqs != "" && reqs != "[]" && reqs != "null" {
		if err := json.Unmarshal([]byte(reqs), &x.Requirements); err != nil {
			return catalog.Revision{}, fmt.Errorf("decode revision requirements: %w", err)
		}
	}
	x.CreatedAt = fromNS(created)
	return x, nil
}

func (s *Store) CreateRevision(ctx context.Context, r catalog.Revision) (catalog.Revision, error) {
	r = catalog.MicroRevision(r)
	var out catalog.Revision
	err := s.inTx(ctx, "create revision", func(tx *sql.Tx) error {
		if _, ok, err := getRelease(ctx, tx, r.App, r.ReleaseVersion); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("release", r.App+"/"+r.ReleaseVersion)
		}
		var err error
		out, err = insertRevision(ctx, tx, r)
		return err
	})
	return out, err
}

// insertRevision stores r as the app's next revision and reads it back;
// the app's first brings its latest ingress (catalog.Ingresses).
func insertRevision(ctx context.Context, tx *sql.Tx, r catalog.Revision) (catalog.Revision, error) {
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(number), 0) + 1 FROM catalog_revision WHERE app = ?`, r.App).Scan(&r.Number); err != nil {
		return catalog.Revision{}, err
	}
	reqs := r.Requirements
	if reqs == nil {
		reqs = []domain.Detail{}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_revision (`+revisionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.App, r.Number, r.ReleaseVersion, r.SettingsVersion, mustJSON(r.Settings), mustJSON(reqs), r.Note, ns(r.CreatedAt), r.CreatedBy, r.PublishKey); err != nil {
		return catalog.Revision{}, err
	}
	if err := bringLatest(ctx, tx, r.App, r.CreatedBy, r.CreatedAt); err != nil {
		return catalog.Revision{}, err
	}
	return getRevision(ctx, tx, r.App, r.Number)
}

func getRevision(ctx context.Context, tx *sql.Tx, app string, number int) (catalog.Revision, error) {
	return scanRevision(tx.QueryRowContext(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = ? AND number = ?`, app, number))
}

func (s *Store) GetRevision(ctx context.Context, app string, number int) (catalog.Revision, error) {
	var out catalog.Revision
	err := s.inTx(ctx, "get revision", func(tx *sql.Tx) error {
		r, err := scanRevision(tx.QueryRowContext(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = ? AND number = ?`, app, number))
		if isNoRows(err) {
			return domain.NotFound("revision", fmt.Sprintf("%s/%s", app, catalog.RevisionName(number)))
		}
		out = r
		return err
	})
	return out, err
}

func (s *Store) ListRevisions(ctx context.Context, app string) ([]catalog.Revision, error) {
	out := []catalog.Revision{}
	err := s.inTx(ctx, "list revisions", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE (? = '' OR app = ?) ORDER BY app, number`, app, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRevision(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// ---- app settings -----------------------------------------------------------

func (s *Store) PutAppSettingsDoc(ctx context.Context, in catalog.SettingsDoc) (catalog.SettingsDoc, error) {
	in = catalog.MicroDoc(in)
	doc, err := catalog.NormalizeSettingsDoc(in.Doc)
	if err != nil {
		return catalog.SettingsDoc{}, err
	}
	var out catalog.SettingsDoc
	err = s.inTx(ctx, "put app settings", func(tx *sql.Tx) error {
		current := 0
		err := tx.QueryRowContext(ctx, `SELECT version FROM catalog_settings WHERE app = ? AND kind = ?`, in.App, string(in.Kind)).Scan(&current)
		if err != nil && !isNoRows(err) {
			return err
		}
		if in.Version != 0 && in.Version != current {
			return domain.Conflict(domain.CodeStaleVersion,
				fmt.Sprintf("the %s settings of %q are at version %d, not %d", in.Kind, in.App, current, in.Version)).WithRetryable(false)
		}
		out = in
		out.Doc, out.Version = doc, current+1
		return putSettingsDoc(ctx, tx, out)
	})
	if err != nil {
		return catalog.SettingsDoc{}, err
	}
	return out, nil
}

// putSettingsDoc upserts d as stored.
func putSettingsDoc(ctx context.Context, tx *sql.Tx, d catalog.SettingsDoc) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_settings (app, kind, doc, version, updated_at, updated_by) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (app, kind) DO UPDATE SET doc = excluded.doc, version = excluded.version, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		d.App, string(d.Kind), string(d.Doc), d.Version, ns(d.UpdatedAt), d.UpdatedBy)
	return err
}

// settingsDocs is every settings document of app.
func settingsDocs(ctx context.Context, tx *sql.Tx, app string) ([]catalog.SettingsDoc, error) {
	rows, err := tx.QueryContext(ctx, `SELECT app, kind, doc, version, updated_at, updated_by FROM catalog_settings WHERE app = ?`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.SettingsDoc
	for rows.Next() {
		d, err := scanSettingsDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanSettingsDoc(r scanner) (catalog.SettingsDoc, error) {
	var d catalog.SettingsDoc
	var kind, doc string
	var at int64
	if err := r.Scan(&d.App, &kind, &doc, &d.Version, &at, &d.UpdatedBy); err != nil {
		return catalog.SettingsDoc{}, err
	}
	d.Kind, d.Doc, d.UpdatedAt = catalog.SettingsKind(kind), json.RawMessage(doc), fromNS(at)
	return d, nil
}

func (s *Store) GetAppSettingsDoc(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	var out catalog.SettingsDoc
	err := s.inTx(ctx, "get app settings", func(tx *sql.Tx) error {
		d, err := scanSettingsDoc(tx.QueryRowContext(ctx, `SELECT app, kind, doc, version, updated_at, updated_by FROM catalog_settings WHERE app = ? AND kind = ?`, app, string(kind)))
		if isNoRows(err) {
			return domain.NotFound("app_settings", app+"/"+string(kind))
		}
		out = d
		return err
	})
	return out, err
}

func (s *Store) GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error) {
	var out domain.AppSettings
	err := s.inTx(ctx, "get app settings", func(tx *sql.Tx) error {
		docs, err := settingsDocs(ctx, tx, app)
		if err != nil {
			return err
		}
		out, err = catalog.EffectiveSettings(app, docs)
		return err
	})
	return out, err
}

// ---- prompts ----------------------------------------------------------------

const promptCols = `app, id, version, text, written_by, created_at`

func scanPrompt(row scanner) (catalog.Prompt, error) {
	var p catalog.Prompt
	var at int64
	if err := row.Scan(&p.App, &p.ID, &p.Version, &p.Text, &p.By, &at); err != nil {
		return catalog.Prompt{}, err
	}
	p.CreatedAt = fromNS(at)
	return p, nil
}

func (s *Store) PutPrompt(ctx context.Context, p catalog.Prompt) (catalog.Prompt, bool, error) {
	p = catalog.MicroPrompt(p)
	var out catalog.Prompt
	var reused bool
	err := s.inTx(ctx, "put prompt", func(tx *sql.Tx) error {
		latest, err := scanPrompt(tx.QueryRowContext(ctx, `SELECT `+promptCols+` FROM catalog_prompt WHERE app = ? AND id = ? ORDER BY version DESC LIMIT 1`, p.App, p.ID))
		switch {
		case isNoRows(err):
		case err != nil:
			return err
		case latest.Text == p.Text:
			out, reused = latest, true
			return nil
		}
		p.Version = latest.Version + 1
		p.CreatedAt = p.CreatedAt.UTC()
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_prompt (`+promptCols+`) VALUES (?, ?, ?, ?, ?, ?)`, p.App, p.ID, p.Version, p.Text, p.By, ns(p.CreatedAt)); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, reused, err
}

// getPrompt reads one version; ref names it in the not-found error.
func getPrompt(ctx context.Context, tx *sql.Tx, app, id string, version int, ref string) (catalog.Prompt, error) {
	p, err := scanPrompt(tx.QueryRowContext(ctx, `SELECT `+promptCols+` FROM catalog_prompt WHERE app = ? AND id = ? AND version = ?`, app, id, version))
	if isNoRows(err) {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, ref)
	}
	return p, err
}

func (s *Store) GetPrompt(ctx context.Context, app, id string, version int) (catalog.Prompt, error) {
	var out catalog.Prompt
	err := s.inTx(ctx, "get prompt", func(tx *sql.Tx) error {
		var err error
		out, err = getPrompt(ctx, tx, app, id, version, fmt.Sprintf("v%d", version))
		return err
	})
	return out, err
}

// listPromptsQuery is each of an app's prompts at its newest version: one
// row a prompt by max() over the app's rows read once (SQLite gives a bare
// column the values of the row max() chose), never a subquery for each
// version's newest (docs/tasks.md K-23).
const listPromptsQuery = `SELECT p.id, max(p.version), p.created_at FROM catalog_prompt p
	WHERE p.app = ? GROUP BY p.id ORDER BY p.id`

func (s *Store) ListPrompts(ctx context.Context, app string) ([]catalog.PromptSummary, error) {
	out := []catalog.PromptSummary{}
	err := s.inTx(ctx, "list prompts", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, listPromptsQuery, app)
		if err != nil {
			return err
		}
		index := map[string]int{}
		for rows.Next() {
			var sum catalog.PromptSummary
			var at int64
			if err := rows.Scan(&sum.ID, &sum.Latest, &at); err != nil {
				rows.Close()
				return err
			}
			sum.UpdatedAt = fromNS(at)
			sum.Tags = map[string]int{domain.PromptTagLatest: sum.Latest}
			index[sum.ID] = len(out)
			out = append(out, sum)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		tags, err := tx.QueryContext(ctx, `SELECT id, tag, version FROM catalog_prompt_tag WHERE app = ?`, app)
		if err != nil {
			return err
		}
		defer tags.Close()
		for tags.Next() {
			var id, tag string
			var v int
			if err := tags.Scan(&id, &tag, &v); err != nil {
				return err
			}
			if i, ok := index[id]; ok {
				out[i].Tags[tag] = v
			}
		}
		return tags.Err()
	})
	return out, err
}

func (s *Store) ListPromptVersions(ctx context.Context, app, id string) ([]catalog.Prompt, error) {
	var out []catalog.Prompt
	err := s.inTx(ctx, "list prompt versions", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+promptCols+` FROM catalog_prompt WHERE app = ? AND id = ? ORDER BY version DESC`, app, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPrompt(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out) == 0 {
			return catalog.PromptNotFound(app, id, "")
		}
		return nil
	})
	return out, err
}

func (s *Store) TagPrompt(ctx context.Context, tag catalog.PromptTag) error {
	return s.inTx(ctx, "tag prompt", func(tx *sql.Tx) error {
		if tag.Tag == domain.PromptTagLatest {
			return catalog.ErrPromptTagReserved(tag.Tag)
		}
		if _, err := getPrompt(ctx, tx, tag.App, tag.ID, tag.Version, fmt.Sprintf("v%d", tag.Version)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_prompt_tag (app, id, tag, version) VALUES (?, ?, ?, ?)
			ON CONFLICT (app, id, tag) DO UPDATE SET version = excluded.version`, tag.App, tag.ID, tag.Tag, tag.Version)
		return err
	})
}

func (s *Store) UntagPrompt(ctx context.Context, app, id, tag string) (bool, error) {
	var removed bool
	err := s.inTx(ctx, "untag prompt", func(tx *sql.Tx) error {
		if tag == domain.PromptTagLatest {
			return catalog.ErrPromptTagReserved(tag)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM catalog_prompt_tag WHERE app = ? AND id = ? AND tag = ?`, app, id, tag)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		removed = n > 0
		return err
	})
	return removed, err
}

func (s *Store) ResolvePrompt(ctx context.Context, app, id, ref string) (catalog.Prompt, error) {
	var out catalog.Prompt
	err := s.inTx(ctx, "resolve prompt", func(tx *sql.Tx) error {
		var latest sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT max(version) FROM catalog_prompt WHERE app = ? AND id = ?`, app, id).Scan(&latest); err != nil {
			return err
		}
		if !latest.Valid {
			return catalog.PromptNotFound(app, id, ref)
		}
		version := int(latest.Int64)
		if n, ok := domain.PromptRefVersion(ref); ok {
			version = n
		} else if ref != "" && ref != domain.PromptTagLatest {
			err := tx.QueryRowContext(ctx, `SELECT version FROM catalog_prompt_tag WHERE app = ? AND id = ? AND tag = ?`, app, id, ref).Scan(&version)
			if isNoRows(err) {
				return catalog.PromptTagNotFound(app, id, ref)
			}
			if err != nil {
				return err
			}
		}
		var err error
		out, err = getPrompt(ctx, tx, app, id, version, ref)
		return err
	})
	return out, err
}

// ---- config -----------------------------------------------------------------

func (s *Store) PutPriceSheet(ctx context.Context, p catalog.PriceSheet) error {
	p = catalog.MicroPriceSheet(p)
	return s.inTx(ctx, "put price sheet", func(tx *sql.Tx) error {
		sheet := p.Sheet
		if sheet == nil {
			sheet = []byte{}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_price_sheet (id, sheet, updated_at, set_by) VALUES (1, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET sheet = excluded.sheet, updated_at = excluded.updated_at, set_by = excluded.set_by`,
			sheet, ns(p.UpdatedAt), p.By)
		return err
	})
}

func (s *Store) GetPriceSheet(ctx context.Context) (catalog.PriceSheet, error) {
	var out catalog.PriceSheet
	err := s.inTx(ctx, "get price sheet", func(tx *sql.Tx) error {
		var at int64
		err := tx.QueryRowContext(ctx, `SELECT sheet, updated_at, set_by FROM catalog_price_sheet WHERE id = 1`).Scan(&out.Sheet, &at, &out.By)
		if isNoRows(err) {
			return domain.NotFound("price_sheet", "live")
		}
		out.UpdatedAt = fromNS(at)
		return err
	})
	return out, err
}

func (s *Store) ListTunables(ctx context.Context) (map[string]domain.TunableValue, error) {
	out := map[string]domain.TunableValue{}
	err := s.inTx(ctx, "list tunables", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT key, value, updated_at, set_by FROM catalog_tunable`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var v domain.TunableValue
			var at int64
			if err := rows.Scan(&k, &v.Value, &at, &v.By); err != nil {
				return err
			}
			v.UpdatedAt = fromNS(at)
			out[k] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) PutTunable(ctx context.Context, key string, v domain.TunableValue) error {
	v = catalog.MicroTunable(v)
	return s.inTx(ctx, "put tunable", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_tunable (key, value, updated_at, set_by) VALUES (?, ?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, set_by = excluded.set_by`,
			key, v.Value, ns(v.UpdatedAt), v.By)
		return err
	})
}

func (s *Store) DeleteTunable(ctx context.Context, key string) error {
	return s.inTx(ctx, "delete tunable", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM catalog_tunable WHERE key = ?`, key)
		return err
	})
}
