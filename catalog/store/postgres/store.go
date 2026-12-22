// Package postgres is the catalog's Store on Postgres: its own tables
// (catalog_*) beside the kernel's in the node's database, on the node's
// pool. It keeps no procedures: a release's or revision's number is
// assigned in one transaction under an advisory lock on the app, so two
// concurrent creates never share one, and a publish (PublishBuild,
// ReviseRelease) is one transaction under the app's publish lock, taken
// before the release and revision locks.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Advisory lock keys (the first half of pg_advisory_xact_lock's pair).
const (
	migrateLock  = "arbor.catalog.migrate"
	releaseLock  = "arbor.catalog.release"
	revisionLock = "arbor.catalog.revision"
	settingsLock = "arbor.catalog.settings"
	promptLock   = "arbor.catalog.prompt"
	publishLock  = "arbor.catalog.publish"
	ingressLock  = "arbor.catalog.ingress"
)

// Store is the Postgres catalog. Safe for concurrent use.
type Store struct {
	pool    *pgxpool.Pool
	onStage atomic.Pointer[func(op, stage string)]
}

var _ catalog.Store = (*Store)(nil)

// New applies the catalog's schema (idempotent; concurrent calls serialize
// on an advisory lock) and returns the store.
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

// fail maps a driver error by storeerr's rule. Unavailable (retryable) only
// when the store could not be reached or the call could not be carried: a
// done context, a closed pool, a connection refused or dropped, a server
// going away (SQLSTATE class 08, 57P01 to 57P03, 53300). The server's own
// answer is mapped by its SQLSTATE: 40P01 and 40001
// are conflict.store_retry (retryable; nothing was applied), any other code
// is internal. Everything else, a Scan or argument bug among it, is
// internal and never retried. A domain error passes through.
func fail(ctx context.Context, op string, err error) error {
	if domain.As(err) != nil {
		return err
	}
	class, pe := pgerr.Classify(ctx, err)
	switch class {
	case storeerr.Unavailable:
		return domain.Unavailable("catalog postgres: "+op, err)
	case storeerr.Driver:
		switch pe.Code {
		case "40P01", "40001": // deadlock_detected, serialization_failure
			return &domain.Error{Code: domain.CodeStoreRetry, Reason: "catalog postgres: " + op + ": " + pe.Message,
				Retryable: true, Cause: err}
		}
	}
	return domain.Internal("catalog postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("catalog postgres: "+op+": the caller's context is done", err)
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

// lock takes a transaction-scoped advisory lock on (kind, key).
func lock(ctx context.Context, tx pgx.Tx, kind, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`, kind, key)
	return err
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func jsonArg(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func rawOf(b []byte) json.RawMessage {
	if b == nil {
		return nil
	}
	return json.RawMessage(b)
}

// sourceArg is the jsonb for the source column: NULL when there is no
// source, so a read hands back nil rather than an empty struct.
func sourceArg(src *catalog.Source) (any, error) {
	if src == nil {
		return nil, nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, domain.Internal("catalog postgres: encode build source", err)
	}
	return string(raw), nil
}

func sourceOf(raw []byte) (*catalog.Source, error) {
	if raw == nil {
		return nil, nil
	}
	var src catalog.Source
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil, domain.Internal("catalog postgres: decode build source", err)
	}
	return &src, nil
}

// collect reads every row with scan; an empty result is an empty slice.
func collect[T any](ctx context.Context, s *Store, op, sql string, scan func(pgx.Row) (T, error), args ...any) ([]T, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (T, error) { return scan(r) })
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

// ---- builds -----------------------------------------------------------------

const buildCols = "app, digest, manifest, artifact, source, source_map, contract, created_at, created_by"

func scanBuild(r pgx.Row) (catalog.Build, error) {
	var b catalog.Build
	var manifest, source []byte
	if err := r.Scan(&b.App, &b.Digest, &manifest, &b.Artifact, &source, &b.SourceMap, &b.Contract, &b.CreatedAt, &b.CreatedBy); err != nil {
		return catalog.Build{}, err
	}
	b.Manifest = rawOf(manifest)
	b.CreatedAt = b.CreatedAt.UTC()
	var err error
	b.Source, err = sourceOf(source)
	return b, err
}

// PutBuild inserts the build or returns the stored one, in one statement
// (the update on a conflict changes nothing; xmax = 0 tells an insert from
// it).
func (s *Store) PutBuild(ctx context.Context, b catalog.Build) (catalog.Build, bool, error) {
	b = catalog.MicroBuild(b)
	if err := done(ctx, "put build"); err != nil {
		return catalog.Build{}, false, err
	}
	out, created, err := putBuild(ctx, s.pool, b)
	if err != nil {
		return catalog.Build{}, false, fail(ctx, "put build", err)
	}
	return out, created, nil
}

// querier is the pool or a transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func putBuild(ctx context.Context, q querier, b catalog.Build) (catalog.Build, bool, error) {
	source, err := sourceArg(b.Source)
	if err != nil {
		return catalog.Build{}, false, err
	}
	var out catalog.Build
	var created bool
	var manifest, src []byte
	err = q.QueryRow(ctx, `INSERT INTO catalog_build AS x (app, digest, manifest, artifact, source, source_map, contract, created_at, created_by)
		VALUES ($1, $2, $3::jsonb, $4, $5::jsonb, $6, $7, $8, $9)
		ON CONFLICT (app, digest) DO UPDATE
			SET digest = x.digest
		RETURNING x.app, x.digest, x.manifest, x.artifact, x.source, x.source_map, x.contract, x.created_at, x.created_by, (x.xmax = 0)`,
		b.App, b.Digest, jsonArg(b.Manifest), b.Artifact, source, b.SourceMap, b.Contract, b.CreatedAt, b.CreatedBy).
		Scan(&out.App, &out.Digest, &manifest, &out.Artifact, &src, &out.SourceMap, &out.Contract, &out.CreatedAt, &out.CreatedBy, &created)
	if err != nil {
		return catalog.Build{}, false, fail(ctx, "put build", err)
	}
	out.Manifest = rawOf(manifest)
	out.CreatedAt = out.CreatedAt.UTC()
	if out.Source, err = sourceOf(src); err != nil {
		return catalog.Build{}, false, err
	}
	return out, created, nil
}

func (s *Store) GetBuild(ctx context.Context, app, digest string) (catalog.Build, error) {
	if err := done(ctx, "get build"); err != nil {
		return catalog.Build{}, err
	}
	b, err := scanBuild(s.pool.QueryRow(ctx, `SELECT `+buildCols+` FROM catalog_build WHERE app = $1 AND digest = $2`, app, digest))
	if isNoRows(err) {
		return catalog.Build{}, domain.NotFound("build", app+"/"+digest)
	}
	if err != nil {
		return catalog.Build{}, fail(ctx, "get build", err)
	}
	return b, nil
}

func (s *Store) ListBuilds(ctx context.Context, app string) ([]catalog.Build, error) {
	return collect(ctx, s, "list builds", `SELECT app, digest, manifest, NULL::bytea, NULL::jsonb, NULL::bytea, contract, created_at, created_by
		FROM catalog_build WHERE ($1 = '' OR app = $1) ORDER BY app, created_at, digest`, scanBuild, app)
}

// ---- releases ---------------------------------------------------------------

const releaseCols = "app, version, digest, created_at, created_by, note, package_name, package_ref, package_integrity, package_size"

func scanRelease(r pgx.Row) (catalog.Release, error) {
	var x catalog.Release
	if err := r.Scan(&x.App, &x.Version, &x.Digest, &x.CreatedAt, &x.CreatedBy, &x.Note,
		&x.Package.Name, &x.Package.Ref, &x.Package.Integrity, &x.Package.Size); err != nil {
		return catalog.Release{}, err
	}
	x.CreatedAt = x.CreatedAt.UTC()
	return x, nil
}

func (s *Store) CreateRelease(ctx context.Context, r catalog.Release) (catalog.Release, error) {
	r = catalog.MicroRelease(r)
	if err := catalog.CheckVersion(r.Version); err != nil {
		return catalog.Release{}, err
	}
	err := s.inTx(ctx, "create release", func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_build WHERE app = $1 AND digest = $2)`, r.App, r.Digest).Scan(&ok); err != nil {
			return err
		}
		if !ok {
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

// insertRelease stores r under its version, under the app's release lock:
// conflict.version_taken when the app has it.
func insertRelease(ctx context.Context, tx pgx.Tx, r catalog.Release) (catalog.Release, error) {
	if err := lock(ctx, tx, releaseLock, r.App); err != nil {
		return catalog.Release{}, err
	}
	cur, err := scanRelease(tx.QueryRow(ctx, `SELECT `+releaseCols+` FROM catalog_release WHERE app = $1 AND version = $2`, r.App, r.Version))
	switch {
	case err == nil:
		return catalog.Release{}, catalog.VersionTaken(r.App, r.Version, cur.Digest, r.Digest)
	case !isNoRows(err):
		return catalog.Release{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO catalog_release (`+releaseCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, r.App, r.Version, r.Digest, r.CreatedAt, r.CreatedBy, r.Note,
		r.Package.Name, r.Package.Ref, r.Package.Integrity, r.Package.Size)
	return r, err
}

func (s *Store) GetRelease(ctx context.Context, app string, version string) (catalog.Release, error) {
	if err := done(ctx, "get release"); err != nil {
		return catalog.Release{}, err
	}
	r, err := scanRelease(s.pool.QueryRow(ctx, `SELECT `+releaseCols+` FROM catalog_release WHERE app = $1 AND version = $2`, app, version))
	if isNoRows(err) {
		return catalog.Release{}, domain.NotFound("release", app+"/"+version)
	}
	if err != nil {
		return catalog.Release{}, fail(ctx, "get release", err)
	}
	return r, nil
}

func (s *Store) ListReleases(ctx context.Context, app string) ([]catalog.Release, error) {
	out, err := collect(ctx, s, "list releases", `SELECT `+releaseCols+` FROM catalog_release WHERE ($1 = '' OR app = $1) ORDER BY app, version`, scanRelease, app)
	catalog.SortReleases(out)
	return out, err
}

// ---- revisions --------------------------------------------------------------

const revisionCols = "app, number, release_version, settings_version, settings, requirements, note, created_at, created_by, publish_key"

func scanRevision(r pgx.Row) (catalog.Revision, error) {
	var x catalog.Revision
	var settings, reqs []byte
	if err := r.Scan(&x.App, &x.Number, &x.ReleaseVersion, &x.SettingsVersion, &settings, &reqs, &x.Note, &x.CreatedAt, &x.CreatedBy, &x.PublishKey); err != nil {
		return catalog.Revision{}, err
	}
	if err := json.Unmarshal(settings, &x.Settings); err != nil {
		return catalog.Revision{}, domain.Internal("catalog postgres: decode revision settings", err)
	}
	if len(reqs) > 0 && string(reqs) != "[]" && string(reqs) != "null" {
		if err := json.Unmarshal(reqs, &x.Requirements); err != nil {
			return catalog.Revision{}, domain.Internal("catalog postgres: decode revision requirements", err)
		}
	}
	x.CreatedAt = x.CreatedAt.UTC()
	x.Settings.UpdatedAt = x.Settings.UpdatedAt.UTC()
	return x, nil
}

func (s *Store) CreateRevision(ctx context.Context, r catalog.Revision) (catalog.Revision, error) {
	r = catalog.MicroRevision(r)
	var out catalog.Revision
	err := s.inTx(ctx, "create revision", func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_release WHERE app = $1 AND version = $2)`, r.App, r.ReleaseVersion).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("release", r.App+"/"+r.ReleaseVersion)
		}
		var err error
		out, err = insertRevision(ctx, tx, r)
		return err
	})
	if err != nil {
		return catalog.Revision{}, err
	}
	return out, nil
}

// insertRevision stores r as the app's next revision, numbered under the
// app's revision lock, and reads it back; the app's first brings its
// latest ingress (catalog.Ingresses).
func insertRevision(ctx context.Context, tx pgx.Tx, r catalog.Revision) (catalog.Revision, error) {
	settings, err := json.Marshal(r.Settings)
	if err != nil {
		return catalog.Revision{}, domain.Internal("catalog postgres: encode revision settings", err)
	}
	reqs := r.Requirements
	if reqs == nil {
		reqs = []domain.Detail{}
	}
	rawReqs, err := json.Marshal(reqs)
	if err != nil {
		return catalog.Revision{}, domain.Internal("catalog postgres: encode revision requirements", err)
	}
	if err := lock(ctx, tx, revisionLock, r.App); err != nil {
		return catalog.Revision{}, err
	}
	out, err := scanRevision(tx.QueryRow(ctx, `INSERT INTO catalog_revision AS x (`+revisionCols+`)
		SELECT $1, coalesce(max(number), 0) + 1, $2, $3, $4::jsonb, $5::jsonb, $6, $7, $8, $9 FROM catalog_revision WHERE app = $1
		RETURNING `+revisionCols, r.App, r.ReleaseVersion, r.SettingsVersion, string(settings), string(rawReqs), r.Note, r.CreatedAt, r.CreatedBy, r.PublishKey))
	if err != nil {
		return catalog.Revision{}, err
	}
	if err := bringLatest(ctx, tx, r.App, r.CreatedBy, r.CreatedAt); err != nil {
		return catalog.Revision{}, err
	}
	return out, nil
}

func (s *Store) GetRevision(ctx context.Context, app string, number int) (catalog.Revision, error) {
	if err := done(ctx, "get revision"); err != nil {
		return catalog.Revision{}, err
	}
	r, err := scanRevision(s.pool.QueryRow(ctx, `SELECT `+revisionCols+` FROM catalog_revision WHERE app = $1 AND number = $2`, app, number))
	if isNoRows(err) {
		return catalog.Revision{}, domain.NotFound("revision", fmt.Sprintf("%s/%s", app, catalog.RevisionName(number)))
	}
	if err != nil {
		return catalog.Revision{}, fail(ctx, "get revision", err)
	}
	return r, nil
}

func (s *Store) ListRevisions(ctx context.Context, app string) ([]catalog.Revision, error) {
	return collect(ctx, s, "list revisions", `SELECT `+revisionCols+` FROM catalog_revision WHERE ($1 = '' OR app = $1) ORDER BY app, number`, scanRevision, app)
}

// ---- app settings -----------------------------------------------------------

// PutAppSettingsDoc stores one document; the app's settings lock
// serializes puts, so a version is never taken twice.
func (s *Store) PutAppSettingsDoc(ctx context.Context, in catalog.SettingsDoc) (catalog.SettingsDoc, error) {
	in = catalog.MicroDoc(in)
	doc, err := catalog.NormalizeSettingsDoc(in.Doc)
	if err != nil {
		return catalog.SettingsDoc{}, err
	}
	var out catalog.SettingsDoc
	err = s.inTx(ctx, "put app settings", func(tx pgx.Tx) error {
		if err := lock(ctx, tx, settingsLock, in.App); err != nil {
			return err
		}
		current := 0
		err := tx.QueryRow(ctx, `SELECT version FROM catalog_settings WHERE app = $1 AND kind = $2`, in.App, string(in.Kind)).Scan(&current)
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
func putSettingsDoc(ctx context.Context, tx pgx.Tx, d catalog.SettingsDoc) error {
	_, err := tx.Exec(ctx, `INSERT INTO catalog_settings (app, kind, doc, version, updated_at, updated_by) VALUES ($1, $2, $3::jsonb, $4, $5, $6)
		ON CONFLICT (app, kind) DO UPDATE SET doc = EXCLUDED.doc, version = EXCLUDED.version, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		d.App, string(d.Kind), string(d.Doc), d.Version, d.UpdatedAt, d.UpdatedBy)
	return err
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

const settingsDocCols = "app, kind, doc, version, updated_at, updated_by"

func scanSettingsDoc(r pgx.Row) (catalog.SettingsDoc, error) {
	var d catalog.SettingsDoc
	var kind string
	var doc []byte
	var at time.Time
	if err := r.Scan(&d.App, &kind, &doc, &d.Version, &at, &d.UpdatedBy); err != nil {
		return catalog.SettingsDoc{}, err
	}
	d.Kind, d.Doc = catalog.SettingsKind(kind), json.RawMessage(doc)
	if !at.IsZero() {
		d.UpdatedAt = at.UTC()
	}
	return d, nil
}

// settingsDocs is every settings document of app.
func settingsDocs(ctx context.Context, q queryer, app string) ([]catalog.SettingsDoc, error) {
	rows, err := q.Query(ctx, `SELECT `+settingsDocCols+` FROM catalog_settings WHERE app = $1`, app)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (catalog.SettingsDoc, error) { return scanSettingsDoc(r) })
}

func (s *Store) GetAppSettingsDoc(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	if err := done(ctx, "get app settings"); err != nil {
		return catalog.SettingsDoc{}, err
	}
	d, err := scanSettingsDoc(s.pool.QueryRow(ctx, `SELECT `+settingsDocCols+` FROM catalog_settings WHERE app = $1 AND kind = $2`, app, string(kind)))
	if isNoRows(err) {
		return catalog.SettingsDoc{}, domain.NotFound("app_settings", app+"/"+string(kind))
	}
	if err != nil {
		return catalog.SettingsDoc{}, fail(ctx, "get app settings", err)
	}
	return d, nil
}

func (s *Store) GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error) {
	if err := done(ctx, "get app settings"); err != nil {
		return domain.AppSettings{}, err
	}
	docs, err := settingsDocs(ctx, s.pool, app)
	if err != nil {
		return domain.AppSettings{}, fail(ctx, "get app settings", err)
	}
	return catalog.EffectiveSettings(app, docs)
}

// ---- prompts ----------------------------------------------------------------

const promptCols = "app, id, version, text, written_by, created_at"

func scanPrompt(row pgx.Row) (catalog.Prompt, error) {
	var p catalog.Prompt
	if err := row.Scan(&p.App, &p.ID, &p.Version, &p.Text, &p.By, &p.CreatedAt); err != nil {
		return catalog.Prompt{}, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	return p, nil
}

// PutPrompt stores the next version of (app, id), or returns the latest
// when its text is the same, under a lock on (app, id) so versions never
// collide.
func (s *Store) PutPrompt(ctx context.Context, p catalog.Prompt) (catalog.Prompt, bool, error) {
	p = catalog.MicroPrompt(p)
	var out catalog.Prompt
	var reused bool
	err := s.inTx(ctx, "put prompt", func(tx pgx.Tx) error {
		if err := lock(ctx, tx, promptLock, p.App+"/"+p.ID); err != nil {
			return err
		}
		latest, err := scanPrompt(tx.QueryRow(ctx, `SELECT `+promptCols+` FROM catalog_prompt WHERE app = $1 AND id = $2 ORDER BY version DESC LIMIT 1`, p.App, p.ID))
		switch {
		case isNoRows(err):
		case err != nil:
			return err
		case latest.Text == p.Text:
			out, reused = latest, true
			return nil
		}
		out, err = scanPrompt(tx.QueryRow(ctx, `INSERT INTO catalog_prompt (`+promptCols+`) VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+promptCols,
			p.App, p.ID, latest.Version+1, p.Text, p.By, p.CreatedAt))
		return err
	})
	if err != nil {
		return catalog.Prompt{}, false, err
	}
	return out, reused, nil
}

func (s *Store) GetPrompt(ctx context.Context, app, id string, version int) (catalog.Prompt, error) {
	return s.getPrompt(ctx, app, id, version, fmt.Sprintf("v%d", version))
}

// getPrompt reads one version; ref names it in the not-found error.
func (s *Store) getPrompt(ctx context.Context, app, id string, version int, ref string) (catalog.Prompt, error) {
	if err := done(ctx, "get prompt"); err != nil {
		return catalog.Prompt{}, err
	}
	p, err := scanPrompt(s.pool.QueryRow(ctx, `SELECT `+promptCols+` FROM catalog_prompt WHERE app = $1 AND id = $2 AND version = $3`, app, id, version))
	if isNoRows(err) {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, ref)
	}
	if err != nil {
		return catalog.Prompt{}, fail(ctx, "get prompt", err)
	}
	return p, nil
}

func (s *Store) ListPrompts(ctx context.Context, app string) ([]catalog.PromptSummary, error) {
	// Each prompt's newest version by DISTINCT ON and its tags aggregated once:
	// every row of the app read once whatever the plan, where a subquery for
	// each version's newest scanned the table once a version on a plan kept
	// from a young database (docs/tasks.md K-23).
	return collect(ctx, s, "list prompts", `SELECT p.id, p.version, p.created_at, coalesce(t.tags, '{}'::jsonb)
		FROM (SELECT DISTINCT ON (q.id) q.id, q.version, q.created_at FROM catalog_prompt q
		       WHERE q.app = $1 ORDER BY q.id, q.version DESC) p
		LEFT JOIN (SELECT g.id, jsonb_object_agg(g.tag, g.version) AS tags FROM catalog_prompt_tag g
		            WHERE g.app = $1 GROUP BY g.id) t ON t.id = p.id
		ORDER BY p.id`, func(r pgx.Row) (catalog.PromptSummary, error) {
		var sum catalog.PromptSummary
		var tags []byte
		if err := r.Scan(&sum.ID, &sum.Latest, &sum.UpdatedAt, &tags); err != nil {
			return sum, err
		}
		sum.UpdatedAt = sum.UpdatedAt.UTC()
		sum.Tags = map[string]int{}
		if err := json.Unmarshal(tags, &sum.Tags); err != nil {
			return sum, domain.Internal("catalog postgres: decode prompt tags", err)
		}
		sum.Tags[domain.PromptTagLatest] = sum.Latest
		return sum, nil
	}, app)
}

func (s *Store) ListPromptVersions(ctx context.Context, app, id string) ([]catalog.Prompt, error) {
	out, err := collect(ctx, s, "list prompt versions", `SELECT `+promptCols+` FROM catalog_prompt WHERE app = $1 AND id = $2 ORDER BY version DESC`, scanPrompt, app, id)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, catalog.PromptNotFound(app, id, "")
	}
	return out, nil
}

func (s *Store) TagPrompt(ctx context.Context, t catalog.PromptTag) error {
	return s.inTx(ctx, "tag prompt", func(tx pgx.Tx) error {
		if t.Tag == domain.PromptTagLatest {
			return catalog.ErrPromptTagReserved(t.Tag)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO catalog_prompt_tag (app, id, tag, version)
			SELECT app, id, $3, version FROM catalog_prompt WHERE app = $1 AND id = $2 AND version = $4
			ON CONFLICT (app, id, tag) DO UPDATE SET version = EXCLUDED.version`, t.App, t.ID, t.Tag, t.Version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return catalog.PromptNotFound(t.App, t.ID, fmt.Sprintf("v%d", t.Version))
		}
		return nil
	})
}

func (s *Store) UntagPrompt(ctx context.Context, app, id, tag string) (bool, error) {
	if err := done(ctx, "untag prompt"); err != nil {
		return false, err
	}
	if tag == domain.PromptTagLatest {
		return false, catalog.ErrPromptTagReserved(tag)
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM catalog_prompt_tag WHERE app = $1 AND id = $2 AND tag = $3`, app, id, tag)
	if err != nil {
		return false, fail(ctx, "untag prompt", err)
	}
	return res.RowsAffected() > 0, nil
}

func (s *Store) ResolvePrompt(ctx context.Context, app, id, ref string) (catalog.Prompt, error) {
	if err := done(ctx, "resolve prompt"); err != nil {
		return catalog.Prompt{}, err
	}
	var latest *int
	var tagged *int
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT max(version) FROM catalog_prompt WHERE app = $1 AND id = $2),
			(SELECT version FROM catalog_prompt_tag WHERE app = $1 AND id = $2 AND tag = $3)`, app, id, ref).Scan(&latest, &tagged); err != nil {
		return catalog.Prompt{}, fail(ctx, "resolve prompt", err)
	}
	if latest == nil {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, ref)
	}
	version := *latest
	if n, ok := domain.PromptRefVersion(ref); ok {
		version = n
	} else if ref != "" && ref != domain.PromptTagLatest {
		if tagged == nil {
			return catalog.Prompt{}, catalog.PromptTagNotFound(app, id, ref)
		}
		version = *tagged
	}
	return s.getPrompt(ctx, app, id, version, ref)
}

// ---- config -----------------------------------------------------------------

func (s *Store) PutPriceSheet(ctx context.Context, p catalog.PriceSheet) error {
	p = catalog.MicroPriceSheet(p)
	if err := done(ctx, "put price sheet"); err != nil {
		return err
	}
	sheet := p.Sheet
	if sheet == nil {
		sheet = []byte{}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO catalog_price_sheet (id, sheet, updated_at, set_by) VALUES (1, $1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET sheet = EXCLUDED.sheet, updated_at = EXCLUDED.updated_at, set_by = EXCLUDED.set_by`,
		sheet, p.UpdatedAt, p.By)
	if err != nil {
		return fail(ctx, "put price sheet", err)
	}
	return nil
}

func (s *Store) GetPriceSheet(ctx context.Context) (catalog.PriceSheet, error) {
	if err := done(ctx, "get price sheet"); err != nil {
		return catalog.PriceSheet{}, err
	}
	var out catalog.PriceSheet
	err := s.pool.QueryRow(ctx, `SELECT sheet, updated_at, set_by FROM catalog_price_sheet WHERE id = 1`).Scan(&out.Sheet, &out.UpdatedAt, &out.By)
	if isNoRows(err) {
		return catalog.PriceSheet{}, domain.NotFound("price_sheet", "live")
	}
	if err != nil {
		return catalog.PriceSheet{}, fail(ctx, "get price sheet", err)
	}
	out.UpdatedAt = out.UpdatedAt.UTC()
	return out, nil
}

func (s *Store) ListTunables(ctx context.Context) (map[string]domain.TunableValue, error) {
	type row struct {
		key string
		v   domain.TunableValue
	}
	rows, err := collect(ctx, s, "list tunables", `SELECT key, value, updated_at, set_by FROM catalog_tunable`, func(r pgx.Row) (row, error) {
		var x row
		err := r.Scan(&x.key, &x.v.Value, &x.v.UpdatedAt, &x.v.By)
		x.v.UpdatedAt = x.v.UpdatedAt.UTC()
		return x, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.TunableValue, len(rows))
	for _, x := range rows {
		out[x.key] = x.v
	}
	return out, nil
}

func (s *Store) PutTunable(ctx context.Context, key string, v domain.TunableValue) error {
	v = catalog.MicroTunable(v)
	if err := done(ctx, "put tunable"); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO catalog_tunable (key, value, updated_at, set_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, set_by = EXCLUDED.set_by`,
		key, v.Value, v.UpdatedAt, v.By)
	if err != nil {
		return fail(ctx, "put tunable", err)
	}
	return nil
}

func (s *Store) DeleteTunable(ctx context.Context, key string) error {
	if err := done(ctx, "delete tunable"); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM catalog_tunable WHERE key = $1`, key); err != nil {
		return fail(ctx, "delete tunable", err)
	}
	return nil
}
