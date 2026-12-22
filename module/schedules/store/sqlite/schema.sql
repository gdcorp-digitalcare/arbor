-- The schedules module's own tables, beside the kernel's in the node's SQLite
-- file. Idempotent: applied by New on every open.

-- One row per (app, schedule): the tick due next, computed from spec, how the
-- latest firing went, and the lease of the node firing a tick. Times are unix
-- nanoseconds, UTC; 0 is the zero time.
CREATE TABLE IF NOT EXISTS schedules_run (
    app          TEXT    NOT NULL,
    name         TEXT    NOT NULL,
    spec         TEXT    NOT NULL DEFAULT '',
    next_at      INTEGER NOT NULL DEFAULT 0,
    attempts     INTEGER NOT NULL DEFAULT 0,
    retry_at     INTEGER NOT NULL DEFAULT 0,
    last_tick    INTEGER NOT NULL DEFAULT 0,
    last_at      INTEGER NOT NULL DEFAULT 0,
    last_outcome TEXT    NOT NULL DEFAULT '',
    last_session TEXT    NOT NULL DEFAULT '',
    last_error   TEXT    NOT NULL DEFAULT '',
    owner        TEXT    NOT NULL DEFAULT '',
    lease_until  INTEGER NOT NULL DEFAULT 0,
    paused_reason TEXT   NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, name)
);

-- The firings, oldest first by id; each schedule keeps its newest few.
CREATE TABLE IF NOT EXISTS schedules_firing (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    app     TEXT    NOT NULL,
    name    TEXT    NOT NULL,
    tick    INTEGER NOT NULL DEFAULT 0,
    at      INTEGER NOT NULL DEFAULT 0,
    outcome TEXT    NOT NULL DEFAULT '',
    session TEXT    NOT NULL DEFAULT '',
    opened  INTEGER NOT NULL DEFAULT 0,
    error   TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS schedules_firing_schedule ON schedules_firing (app, name, id);
-- a purged session's id is cleared from the log by it
CREATE INDEX IF NOT EXISTS schedules_firing_session ON schedules_firing (session);
CREATE INDEX IF NOT EXISTS schedules_run_session ON schedules_run (last_session);
