-- The catalog's own tables, beside the kernel's in the node's database.
-- Idempotent: applied by New on every start, under an advisory lock so
-- concurrent starts do not race. The catalog keeps no procedures: its
-- numbering is done in Go under transaction-scoped advisory locks.

-- One row per (app, digest), the digest being domain.BundleHash over
-- manifest and artifact; sources and the map are part of the record.
-- contract is the manifest's contract hash (domain.ContractOf).
CREATE TABLE IF NOT EXISTS catalog_build (
    app        text        NOT NULL,
    digest     text        NOT NULL,
    manifest   jsonb,
    artifact   bytea,
    source     jsonb,
    source_map bytea,
    contract   text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    created_by text        NOT NULL DEFAULT '',
    PRIMARY KEY (app, digest)
);

-- A tag on a build: the semver version the publisher carries (1.2.0,
-- 0.1.0-dev.17), never assigned here.
CREATE TABLE IF NOT EXISTS catalog_release (
    app        text        NOT NULL,
    version    text        NOT NULL,
    digest     text        NOT NULL,
    created_at timestamptz NOT NULL,
    created_by text        NOT NULL DEFAULT '',
    note       text        NOT NULL DEFAULT '',
    -- the release's npm package (catalog.PackageRef): '' and 0 for none
    package_name      text   NOT NULL DEFAULT '',
    package_ref       text   NOT NULL DEFAULT '',
    package_integrity text   NOT NULL DEFAULT '',
    package_size      bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (app, version),
    FOREIGN KEY (app, digest) REFERENCES catalog_build (app, digest)
);

-- (release, settings snapshot), r1, r2, … per app. settings is the whole
-- domain.AppSettings as it was; settings_version 0 = the app had none.
-- requirements: what was unsatisfied at publish ([domain.Detail]).
CREATE TABLE IF NOT EXISTS catalog_revision (
    app              text        NOT NULL,
    number           integer     NOT NULL,
    release_version  text        NOT NULL,
    settings_version integer     NOT NULL DEFAULT 0,
    settings         jsonb       NOT NULL,
    requirements     jsonb       NOT NULL DEFAULT '[]'::jsonb,
    note             text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL,
    created_by       text        NOT NULL DEFAULT '',
    publish_key      text        NOT NULL DEFAULT '',
    PRIMARY KEY (app, number),
    FOREIGN KEY (app, release_version) REFERENCES catalog_release (app, version)
);
-- The key of the draft publish that minted a revision: one revision per key per app.
CREATE UNIQUE INDEX IF NOT EXISTS catalog_revision_publish_key ON catalog_revision (app, publish_key) WHERE publish_key <> '';

-- A label (latest, stable, …) on a revision of the app.
CREATE TABLE IF NOT EXISTS catalog_label (
    app        text        NOT NULL,
    label      text        NOT NULL,
    revision   integer     NOT NULL,
    updated_at timestamptz NOT NULL,
    updated_by text        NOT NULL DEFAULT '',
    PRIMARY KEY (app, label)
);

-- The app's settings documents, each with its own version; the effective
-- settings are their merge, defaults, then environment, then overrides
-- (catalog.EffectiveSettings).
CREATE TABLE IF NOT EXISTS catalog_settings (
    app        text        NOT NULL,
    kind       text        NOT NULL,   -- defaults | environment | overrides (catalog.SettingsKind)
    doc        jsonb       NOT NULL,   -- a partial domain.AppSettings
    version    integer     NOT NULL,
    updated_at timestamptz NOT NULL,
    updated_by text        NOT NULL DEFAULT '',
    PRIMARY KEY (app, kind)
);

-- Prompt versions, 1, 2, … per (app, id). Latest is the highest version,
-- never a row of catalog_prompt_tag.
CREATE TABLE IF NOT EXISTS catalog_prompt (
    app        text        NOT NULL,
    id         text        NOT NULL,
    version    integer     NOT NULL,
    text       text        NOT NULL,
    written_by text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    PRIMARY KEY (app, id, version)
);

CREATE TABLE IF NOT EXISTS catalog_prompt_tag (
    app     text    NOT NULL,
    id      text    NOT NULL,
    tag     text    NOT NULL,
    version integer NOT NULL,
    PRIMARY KEY (app, id, tag),
    FOREIGN KEY (app, id, version) REFERENCES catalog_prompt (app, id, version)
);

-- The live price sheet: at most one row.
CREATE TABLE IF NOT EXISTS catalog_price_sheet (
    id         integer     PRIMARY KEY CHECK (id = 1),
    sheet      bytea       NOT NULL,
    updated_at timestamptz NOT NULL,
    set_by     text        NOT NULL DEFAULT ''
);

-- The fleet's tunables by key, as put.
CREATE TABLE IF NOT EXISTS catalog_tunable (
    key        text        PRIMARY KEY,
    value      text        NOT NULL,
    updated_at timestamptz NOT NULL,
    set_by     text        NOT NULL DEFAULT ''
);

-- The fleet's model providers by name (docs/2026-10-08-design-providers.md §1): the
-- record is its JSON body (catalog.Provider).
CREATE TABLE IF NOT EXISTS catalog_provider (
    name text  PRIMARY KEY,
    body jsonb NOT NULL
);

-- The environment's connection recipes by name (docs/2026-11-10-design-connections.md
-- §3): the record is its JSON body (domain.ConnectionRecipe).
CREATE TABLE IF NOT EXISTS catalog_connection_recipe (
    name text  PRIMARY KEY,
    body jsonb NOT NULL
);

-- What ended sessions cost, by app, revision, ingress and day (a day's
-- sessions are those opened on it, its money what was spent on it):
-- survives a session's archive and purge.
-- catalog_app_spend_session is the once-per-session marker.
CREATE TABLE IF NOT EXISTS catalog_app_spend (
    app          text    NOT NULL,
    revision     integer NOT NULL,
    ingress      text    NOT NULL,
    day          text    NOT NULL,
    sessions     integer NOT NULL,
    model_micros bigint  NOT NULL,
    tool_micros  bigint  NOT NULL,
    total_micros bigint  NOT NULL,
    PRIMARY KEY (app, revision, ingress, day)
);
CREATE TABLE IF NOT EXISTS catalog_app_spend_session (
    session  text    COLLATE "C" PRIMARY KEY,
    app      text    NOT NULL,
    revision integer NOT NULL,
    ingress  text    NOT NULL,
    day      text    NOT NULL
);
-- catalog_app_spend_hour is each recorded session's money by the UTC hour
-- it was spent in (at: the hour's first commit): what a spend page counts
-- for a session whose steps are gone (archived, purged).
CREATE TABLE IF NOT EXISTS catalog_app_spend_hour (
    session      text        COLLATE "C" NOT NULL,
    app          text        NOT NULL,
    revision     integer     NOT NULL,
    ingress      text        NOT NULL,
    hour         timestamptz NOT NULL,
    at           timestamptz NOT NULL,
    model_micros bigint      NOT NULL,
    tool_micros  bigint      NOT NULL,
    tokens_in    bigint      NOT NULL,
    tokens_out   bigint      NOT NULL,
    calls        bigint      NOT NULL,
    PRIMARY KEY (session, hour)
);
CREATE INDEX IF NOT EXISTS catalog_app_spend_hour_by_hour ON catalog_app_spend_hour (app, hour);

-- An app's ingress (docs/2026-10-23-design-ingress.md §3.2): target is the
-- catalog.IngressTarget, kind its protocol (http), outbound the
-- domain.OutboundTarget it pushes to (null for none).
CREATE TABLE IF NOT EXISTS catalog_ingress (
    app        text        NOT NULL,
    name       text        NOT NULL,
    target     jsonb       NOT NULL,
    kind       text        NOT NULL DEFAULT 'http',
    outbound   jsonb,
    public     boolean     NOT NULL DEFAULT false,
    note       text        NOT NULL DEFAULT '',
    updated_by text        NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (app, name)
);

-- An ingress's log: one row per write that changed it, seq from 1 per
-- (app, name); before and after the catalog.Ingress, NULL when absent (a
-- creation, a deletion). It outlives the ingress.
CREATE TABLE IF NOT EXISTS catalog_ingress_log (
    app      text        NOT NULL,
    name     text        NOT NULL,
    seq      integer     NOT NULL,
    before   jsonb,
    after    jsonb,
    moved_by text        NOT NULL DEFAULT '',
    moved_at timestamptz NOT NULL,
    PRIMARY KEY (app, name, seq)
);

-- An app's draft (docs/2026-10-05-design-rollout.md §3): one row per app. settings is
-- the proposed domain.AppSettings, labels {label: revision} (-1 removes),
-- ingresses {name: ingress or null to delete}, staged {key: {by, at}}
-- (who staged each key, catalog.Draft.Staged); version counts the row's
-- puts.
CREATE TABLE IF NOT EXISTS catalog_draft (
    app           text        PRIMARY KEY,
    version       integer     NOT NULL,
    base_settings integer     NOT NULL DEFAULT 0,
    base_revision integer     NOT NULL DEFAULT 0,
    settings      jsonb       NOT NULL,
    release       text        NOT NULL DEFAULT '',
    labels        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    ingresses     jsonb       NOT NULL DEFAULT '{}'::jsonb,
    note          text        NOT NULL DEFAULT '',
    updated_by    text        NOT NULL DEFAULT '',
    updated_at    timestamptz NOT NULL,
    staged        jsonb       NOT NULL DEFAULT 'null'::jsonb
);
