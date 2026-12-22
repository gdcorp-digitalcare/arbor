-- The artifacts module's own table, beside the kernel's in the node's SQLite
-- file. Idempotent: applied by New on every open.

-- One row per version of an instance (app, scope, kind, name); the latest is
-- the highest version, tombstones included. created_at is unix nanoseconds,
-- UTC. patch is the merge patch that made the version ('' when none).
CREATE TABLE IF NOT EXISTS artifacts_version (
    app        TEXT    NOT NULL DEFAULT '',
    scope      TEXT    NOT NULL DEFAULT '',
    kind       TEXT    NOT NULL DEFAULT '',
    name       TEXT    NOT NULL DEFAULT '',
    version    INTEGER NOT NULL,
    ref        TEXT    NOT NULL DEFAULT '',
    bytes      INTEGER NOT NULL DEFAULT 0,
    mime       TEXT    NOT NULL DEFAULT '',
    owner      TEXT    NOT NULL DEFAULT '',
    created_by TEXT    NOT NULL DEFAULT '',
    posted_by  TEXT    NOT NULL DEFAULT '',
    by_subject TEXT    NOT NULL DEFAULT '',
    by_role    TEXT    NOT NULL DEFAULT '',
    session_id TEXT    NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from the session its scope names ("session:<id>" and below; '' for the app's and a partition's)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN scope LIKE 'session:%' THEN CASE WHEN instr(substr(scope, 9), '.') BETWEEN 2 AND 65 AND substr(substr(scope, 9), 1, 1) GLOB '[a-z0-9]' AND NOT substr(substr(scope, 9), 1, instr(substr(scope, 9), '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(substr(scope, 9), 1, instr(substr(scope, 9), '.') - 1) ELSE '' END ELSE '' END) STORED,
    patch      TEXT    NOT NULL DEFAULT '',
    call_id    TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    deleted    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, scope, kind, name, version)
);

-- A call id writes an instance once.
CREATE UNIQUE INDEX IF NOT EXISTS artifacts_version_call
    ON artifacts_version (app, scope, kind, name, call_id) WHERE call_id <> '';

CREATE INDEX IF NOT EXISTS artifacts_version_scope ON artifacts_version (app, scope);
