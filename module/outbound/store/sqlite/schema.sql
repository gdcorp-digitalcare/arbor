-- The outbound module's own tables, beside the kernel's in the node's SQLite
-- file. Idempotent: applied by New on every open.

-- One row per (session, ingress): where its delivery stands. Times are unix
-- nanoseconds, UTC; 0 is the zero time. target is the pinned
-- domain.OutboundTarget as JSON.
CREATE TABLE IF NOT EXISTS outbound_cursor (
    session_id      TEXT    NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN instr(session_id, '.') BETWEEN 2 AND 65 AND substr(session_id, 1, 1) GLOB '[a-z0-9]' AND NOT substr(session_id, 1, instr(session_id, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(session_id, 1, instr(session_id, '.') - 1) ELSE '' END) STORED,
    ingress         TEXT    NOT NULL,
    app             TEXT    NOT NULL DEFAULT '',
    agent           TEXT    NOT NULL DEFAULT '',
    actor           TEXT    NOT NULL DEFAULT '',
    target          TEXT    NOT NULL DEFAULT '{}',
    position        INTEGER NOT NULL DEFAULT 0,
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT    NOT NULL DEFAULT '',
    last_attempt_at INTEGER NOT NULL DEFAULT 0,
    next_at         INTEGER NOT NULL DEFAULT 0,
    delivered       INTEGER NOT NULL DEFAULT 0,
    dead_letters    INTEGER NOT NULL DEFAULT 0,
    closing         INTEGER NOT NULL DEFAULT 0,
    done            INTEGER NOT NULL DEFAULT 0,
    owner           TEXT    NOT NULL DEFAULT '',
    lease_until     INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL DEFAULT 0,
    -- a run-time target (outbound.Cursor.Runtime) and the formatter its body is made by
    runtime         INTEGER NOT NULL DEFAULT 0,
    format          TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (session_id, ingress)
);

-- The log of failed attempts, oldest first by id.
CREATE TABLE IF NOT EXISTS outbound_attempt (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT    NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN instr(session_id, '.') BETWEEN 2 AND 65 AND substr(session_id, 1, 1) GLOB '[a-z0-9]' AND NOT substr(session_id, 1, instr(session_id, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(session_id, 1, instr(session_id, '.') - 1) ELSE '' END) STORED,
    ingress    TEXT    NOT NULL,
    pos        INTEGER NOT NULL,
    at         INTEGER NOT NULL DEFAULT 0,
    status     INTEGER NOT NULL DEFAULT 0,
    error      TEXT    NOT NULL DEFAULT '',
    dead       INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS outbound_attempt_session ON outbound_attempt (session_id, id);
