-- The outbound module's own tables, beside the kernel's in the node's
-- database. Idempotent: applied by New on every open.

-- One row per (session, ingress): where its delivery stands. A zero time is
-- NULL. target is the pinned domain.OutboundTarget.
CREATE TABLE IF NOT EXISTS outbound_cursor (
    session_id      TEXT        COLLATE "C" NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED,
    ingress         TEXT        NOT NULL,
    app             TEXT        NOT NULL DEFAULT '',
    agent           TEXT        NOT NULL DEFAULT '',
    actor           TEXT        COLLATE "C" NOT NULL DEFAULT '',
    target          JSONB       NOT NULL DEFAULT '{}',
    position        BIGINT      NOT NULL DEFAULT 0,
    attempts        INTEGER     NOT NULL DEFAULT 0,
    last_error      TEXT        NOT NULL DEFAULT '',
    last_attempt_at TIMESTAMPTZ,
    next_at         TIMESTAMPTZ,
    delivered       BIGINT      NOT NULL DEFAULT 0,
    dead_letters    BIGINT      NOT NULL DEFAULT 0,
    closing         BOOLEAN     NOT NULL DEFAULT FALSE,
    done            BOOLEAN     NOT NULL DEFAULT FALSE,
    owner           TEXT        NOT NULL DEFAULT '',
    lease_until     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ,
    updated_at      TIMESTAMPTZ,
    -- a run-time target (outbound.Cursor.Runtime) and the formatter its body is made by
    runtime         BOOLEAN     NOT NULL DEFAULT FALSE,
    format          TEXT        NOT NULL DEFAULT '',
    PRIMARY KEY (session_id, ingress)
);

-- The log of failed attempts, oldest first by id.
CREATE TABLE IF NOT EXISTS outbound_attempt (
    id         BIGSERIAL PRIMARY KEY,
    session_id TEXT        COLLATE "C" NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED,
    ingress    TEXT        NOT NULL,
    pos        BIGINT      NOT NULL,
    at         TIMESTAMPTZ,
    status     INTEGER     NOT NULL DEFAULT 0,
    error      TEXT        NOT NULL DEFAULT '',
    dead       BOOLEAN     NOT NULL DEFAULT FALSE
);

CREATE INDEX IF NOT EXISTS outbound_attempt_session ON outbound_attempt (session_id, id);
