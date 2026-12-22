-- The catalog's own tables, beside the kernel's in the node's file.
-- Idempotent: applied by New on every start. Times are unix nanoseconds
-- (0 = the zero time); JSON is text.

-- One row per (app, digest): manifest and source JSON, the artifact and
-- the source map bytes. source NULL = the build has none. contract is the
-- manifest's contract hash (domain.ContractOf).
CREATE TABLE IF NOT EXISTS catalog_build (
    app TEXT NOT NULL, digest TEXT NOT NULL,
    manifest TEXT, artifact BLOB, source TEXT, source_map BLOB, contract TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (app, digest)
);

-- A tag on a build: the semver version the publisher carries (1.2.0,
-- 0.1.0-dev.17), never assigned here.
CREATE TABLE IF NOT EXISTS catalog_release (
    app TEXT NOT NULL, version TEXT NOT NULL, digest TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '',
    package_name TEXT NOT NULL DEFAULT '', package_ref TEXT NOT NULL DEFAULT '',
    package_integrity TEXT NOT NULL DEFAULT '', package_size INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, version)
);

-- (release, settings snapshot), r1, r2, … per app. settings is the whole
-- domain.AppSettings as it was; settings_version 0 = the app had none.
CREATE TABLE IF NOT EXISTS catalog_revision (
    app TEXT NOT NULL, number INTEGER NOT NULL, release_version TEXT NOT NULL,
    settings_version INTEGER NOT NULL DEFAULT 0, settings TEXT NOT NULL, requirements TEXT NOT NULL DEFAULT '[]',
    note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL DEFAULT '',
    publish_key TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (app, number)
);
-- The key of the draft publish that minted a revision: one revision per key per app.
CREATE UNIQUE INDEX IF NOT EXISTS catalog_revision_publish_key ON catalog_revision (app, publish_key) WHERE publish_key <> '';

-- A label (latest, stable, …) on a revision of the app.
CREATE TABLE IF NOT EXISTS catalog_label (
    app TEXT NOT NULL, label TEXT NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0,
    updated_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (app, label)
);

-- The app's settings documents (catalog.SettingsKind: defaults,
-- environment, overrides), each a partial domain.AppSettings as JSON with
-- its own version; the effective settings are their merge.
CREATE TABLE IF NOT EXISTS catalog_settings (
    app TEXT NOT NULL, kind TEXT NOT NULL, doc TEXT NOT NULL, version INTEGER NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT 0, updated_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (app, kind)
);

CREATE TABLE IF NOT EXISTS catalog_prompt (
    app TEXT NOT NULL, id TEXT NOT NULL, version INTEGER NOT NULL, text TEXT NOT NULL,
    written_by TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, id, version)
);

CREATE TABLE IF NOT EXISTS catalog_prompt_tag (
    app TEXT NOT NULL, id TEXT NOT NULL, tag TEXT NOT NULL, version INTEGER NOT NULL,
    PRIMARY KEY (app, id, tag)
);

-- The live price sheet: at most one row.
CREATE TABLE IF NOT EXISTS catalog_price_sheet (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    sheet BLOB NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0, set_by TEXT NOT NULL DEFAULT ''
);

-- The fleet's tunables by key, as put.
CREATE TABLE IF NOT EXISTS catalog_tunable (
    key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0, set_by TEXT NOT NULL DEFAULT ''
);

-- The fleet's model providers by name (docs/2026-10-08-design-providers.md §1): the
-- record is its JSON body (catalog.Provider).
CREATE TABLE IF NOT EXISTS catalog_provider (
    name TEXT PRIMARY KEY, body TEXT NOT NULL
);

-- The environment's connection recipes by name (docs/2026-11-10-design-connections.md
-- §3): the record is its JSON body (domain.ConnectionRecipe).
CREATE TABLE IF NOT EXISTS catalog_connection_recipe (
    name TEXT PRIMARY KEY, body TEXT NOT NULL
);

-- What ended sessions cost, by app, revision, ingress and day (the
-- UTC day the session opened): survives a session's purge.
-- catalog_app_spend_session is the once-per-session marker. A day's
-- sessions are those opened on it, its money what was spent on it.
CREATE TABLE IF NOT EXISTS catalog_app_spend (
    app TEXT NOT NULL, revision INTEGER NOT NULL, ingress TEXT NOT NULL, day TEXT NOT NULL,
    sessions INTEGER NOT NULL, model_micros INTEGER NOT NULL, tool_micros INTEGER NOT NULL, total_micros INTEGER NOT NULL,
    PRIMARY KEY (app, revision, ingress, day)
);
CREATE TABLE IF NOT EXISTS catalog_app_spend_session (
    session TEXT PRIMARY KEY, app TEXT NOT NULL, revision INTEGER NOT NULL, ingress TEXT NOT NULL, day TEXT NOT NULL
);
-- catalog_app_spend_hour is each recorded session's money by the UTC hour
-- it was spent in (hour and at, the hour's first commit, in Unix
-- nanoseconds): what a spend page counts for a session whose steps are
-- gone (archived, purged).
CREATE TABLE IF NOT EXISTS catalog_app_spend_hour (
    session TEXT NOT NULL, app TEXT NOT NULL, revision INTEGER NOT NULL, ingress TEXT NOT NULL,
    hour INTEGER NOT NULL, at INTEGER NOT NULL, model_micros INTEGER NOT NULL, tool_micros INTEGER NOT NULL,
    tokens_in INTEGER NOT NULL, tokens_out INTEGER NOT NULL, calls INTEGER NOT NULL,
    PRIMARY KEY (session, hour)
);
CREATE INDEX IF NOT EXISTS catalog_app_spend_hour_by_hour ON catalog_app_spend_hour (app, hour);

-- An app's ingress (docs/2026-10-23-design-ingress.md §3.2): target is the
-- catalog.IngressTarget and outbound the domain.OutboundTarget it pushes to
-- (empty for none), both JSON; kind its protocol (http); public 0 or 1.
CREATE TABLE IF NOT EXISTS catalog_ingress (
    app TEXT NOT NULL, name TEXT NOT NULL, target TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'http', outbound TEXT NOT NULL DEFAULT '',
    public INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, name)
);

-- An ingress's log: one row per write that changed it, seq from 1 per
-- (app, name); before and after the catalog.Ingress as JSON, NULL when
-- absent (a creation, a deletion). It outlives the ingress.
CREATE TABLE IF NOT EXISTS catalog_ingress_log (
    app TEXT NOT NULL, name TEXT NOT NULL, seq INTEGER NOT NULL,
    before TEXT, after TEXT, moved_by TEXT NOT NULL DEFAULT '', moved_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, name, seq)
);

-- An app's draft (docs/2026-10-05-design-rollout.md §3): one row per app. settings is
-- the proposed domain.AppSettings, labels {label: revision} (-1 removes),
-- ingresses {name: ingress or null to delete}, staged {key: {by, at}}
-- (who staged each key, catalog.Draft.Staged), all JSON; version counts
-- the row's puts.
CREATE TABLE IF NOT EXISTS catalog_draft (
    app TEXT PRIMARY KEY, version INTEGER NOT NULL,
    base_settings INTEGER NOT NULL DEFAULT 0, base_revision INTEGER NOT NULL DEFAULT 0,
    settings TEXT NOT NULL, release TEXT NOT NULL DEFAULT '',
    labels TEXT NOT NULL DEFAULT '{}', ingresses TEXT NOT NULL DEFAULT '{}',
    note TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL DEFAULT 0,
    staged TEXT NOT NULL DEFAULT 'null'
);
