-- The connections module's own tables, beside the kernel's in the node's
-- SQLite file. Idempotent: applied by New on every open. No token is kept
-- here: tokens are the secret plane's.

-- An authorize flow in progress, for ten minutes: id is the state's digest
-- (never the state), verifier the PKCE verifier sealed by the node's cipher
-- (an envelope as JSON). Times are unix nanoseconds, UTC.
CREATE TABLE IF NOT EXISTS connections_state (
    id           TEXT    PRIMARY KEY,
    app          TEXT    NOT NULL,
    holder       TEXT    NOT NULL,
    holder_key   TEXT    NOT NULL DEFAULT '',
    name         TEXT    NOT NULL,
    provider     TEXT    NOT NULL DEFAULT '',
    session      TEXT    NOT NULL DEFAULT '',
    scopes       TEXT    NOT NULL DEFAULT '[]',
    verifier     TEXT    NOT NULL DEFAULT '{}',
    redirect_uri TEXT    NOT NULL DEFAULT '',
    return_to    TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL DEFAULT 0,
    expires_at   INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS connections_state_expiry ON connections_state (expires_at);
CREATE INDEX IF NOT EXISTS connections_state_session ON connections_state (session);

-- A holder's connection beside its token record: the scopes granted, when
-- it was obtained and expires, whether a refresh failed, and the lease of
-- the node refreshing it.
CREATE TABLE IF NOT EXISTS connections_status (
    app         TEXT    NOT NULL,
    holder      TEXT    NOT NULL,
    holder_key  TEXT    NOT NULL DEFAULT '',
    name        TEXT    NOT NULL,
    provider    TEXT    NOT NULL DEFAULT '',
    scopes      TEXT    NOT NULL DEFAULT '[]',
    obtained_at INTEGER NOT NULL DEFAULT 0,
    expires_at  INTEGER NOT NULL DEFAULT 0,
    expired     INTEGER NOT NULL DEFAULT 0,
    refreshable INTEGER NOT NULL DEFAULT 0,
    owner       TEXT    NOT NULL DEFAULT '',
    lease_until INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app, holder, holder_key, name)
);

-- A tool call held for a holder's authorization of a connection: the
-- callback that connects the holder answers it. Kept until the hold's own
-- timeout, then swept.
CREATE TABLE IF NOT EXISTS connections_wait (
    session    TEXT    NOT NULL,
    agent      TEXT    NOT NULL,
    call_id    TEXT    NOT NULL,
    app        TEXT    NOT NULL,
    holder     TEXT    NOT NULL,
    holder_key TEXT    NOT NULL DEFAULT '',
    name       TEXT    NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session, agent, call_id)
);

CREATE INDEX IF NOT EXISTS connections_wait_holder ON connections_wait (app, holder, holder_key, name);
CREATE INDEX IF NOT EXISTS connections_wait_expiry ON connections_wait (expires_at);
