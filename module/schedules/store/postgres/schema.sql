-- The schedules module's own tables, beside the kernel's in the node's
-- database. Idempotent: applied by New on every open.

-- One row per (app, schedule): the tick due next, computed from spec, how the
-- latest firing went, and the lease of the node firing a tick. A zero time is
-- NULL.
CREATE TABLE IF NOT EXISTS schedules_run (
    app          TEXT        NOT NULL,
    name         TEXT        NOT NULL,
    spec         TEXT        NOT NULL DEFAULT '',
    next_at      TIMESTAMPTZ,
    attempts     INTEGER     NOT NULL DEFAULT 0,
    retry_at     TIMESTAMPTZ,
    last_tick    TIMESTAMPTZ,
    last_at      TIMESTAMPTZ,
    last_outcome TEXT        NOT NULL DEFAULT '',
    last_session TEXT        COLLATE "C" NOT NULL DEFAULT '',
    last_error   TEXT        NOT NULL DEFAULT '',
    owner        TEXT        NOT NULL DEFAULT '',
    lease_until  TIMESTAMPTZ,
    paused_reason TEXT       NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ,
    updated_at   TIMESTAMPTZ,
    PRIMARY KEY (app, name)
);

-- The firings, oldest first by id; each schedule keeps its newest few.
CREATE TABLE IF NOT EXISTS schedules_firing (
    id      BIGSERIAL PRIMARY KEY,
    app     TEXT        NOT NULL,
    name    TEXT        NOT NULL,
    tick    TIMESTAMPTZ,
    at      TIMESTAMPTZ,
    outcome TEXT        NOT NULL DEFAULT '',
    session TEXT        COLLATE "C" NOT NULL DEFAULT '',
    opened  BOOLEAN     NOT NULL DEFAULT FALSE,
    error   TEXT        NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS schedules_firing_schedule ON schedules_firing (app, name, id);
-- a purged session's id is cleared from the log by it
CREATE INDEX IF NOT EXISTS schedules_firing_session ON schedules_firing (session);
CREATE INDEX IF NOT EXISTS schedules_run_session ON schedules_run (last_session);
