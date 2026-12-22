-- The artifacts module's own table, beside the kernel's in the node's
-- database. Idempotent: applied by New on every start, under an advisory
-- lock so concurrent starts do not race.

-- One row per version of an instance (app, scope, kind, name); the latest is
-- the highest version, tombstones included. patch is the merge patch that
-- made the version (NULL when none).
CREATE TABLE IF NOT EXISTS artifacts_version (
    app        TEXT        NOT NULL DEFAULT '',
    scope      TEXT        NOT NULL DEFAULT '',
    kind       TEXT        NOT NULL DEFAULT '',
    name       TEXT        NOT NULL DEFAULT '',
    version    INTEGER     NOT NULL,
    ref        TEXT        NOT NULL DEFAULT '',
    bytes      BIGINT      NOT NULL DEFAULT 0,
    mime       TEXT        NOT NULL DEFAULT '',
    owner      TEXT        NOT NULL DEFAULT '',
    created_by TEXT        NOT NULL DEFAULT '',
    posted_by  TEXT        NOT NULL DEFAULT '',
    by_subject TEXT        NOT NULL DEFAULT '',
    by_role    TEXT        NOT NULL DEFAULT '',
    session_id TEXT        COLLATE "C" NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from the session its scope names ("session:<id>" and below; '' for the app's and a partition's)
    placement TEXT COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN scope LIKE 'session:%' THEN CASE WHEN substr(scope, 9) ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(substr(scope, 9), '.', 1) ELSE '' END ELSE '' END) STORED,
    patch      JSONB,
    call_id    TEXT        NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    deleted    BOOLEAN     NOT NULL DEFAULT false,
    PRIMARY KEY (app, scope, kind, name, version)
);

-- A call id writes an instance once: the backstop of the write's own check.
CREATE UNIQUE INDEX IF NOT EXISTS artifacts_version_call
    ON artifacts_version (app, scope, kind, name, call_id) WHERE call_id <> '';

CREATE INDEX IF NOT EXISTS artifacts_version_scope ON artifacts_version (app, scope text_pattern_ops);
