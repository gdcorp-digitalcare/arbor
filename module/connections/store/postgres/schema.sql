-- The connections module's own tables, beside the kernel's in the node's
-- database. Idempotent: applied by New on every open. No token is kept here:
-- tokens are the secret plane's.

-- An authorize flow in progress, for ten minutes: id is the state's digest
-- (never the state), verifier the PKCE verifier sealed by the node's cipher.
CREATE TABLE IF NOT EXISTS connections_state (
    id           TEXT        PRIMARY KEY,
    app          TEXT        NOT NULL,
    holder       TEXT        NOT NULL,
    holder_key   TEXT        NOT NULL DEFAULT '',
    name         TEXT        NOT NULL,
    provider     TEXT        NOT NULL DEFAULT '',
    session      TEXT        COLLATE "C" NOT NULL DEFAULT '',
    scopes       JSONB       NOT NULL DEFAULT '[]',
    verifier     JSONB       NOT NULL DEFAULT '{}',
    redirect_uri TEXT        NOT NULL DEFAULT '',
    return_to    TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS connections_state_expiry ON connections_state (expires_at);
CREATE INDEX IF NOT EXISTS connections_state_session ON connections_state (session);

-- A holder's connection beside its token record. A zero time is NULL.
CREATE TABLE IF NOT EXISTS connections_status (
    app         TEXT        NOT NULL,
    holder      TEXT        NOT NULL,
    holder_key  TEXT        NOT NULL DEFAULT '',
    name        TEXT        NOT NULL,
    provider    TEXT        NOT NULL DEFAULT '',
    scopes      JSONB       NOT NULL DEFAULT '[]',
    obtained_at TIMESTAMPTZ,
    expires_at  TIMESTAMPTZ,
    expired     BOOLEAN     NOT NULL DEFAULT false,
    refreshable BOOLEAN     NOT NULL DEFAULT false,
    owner       TEXT        NOT NULL DEFAULT '',
    lease_until TIMESTAMPTZ,
    updated_at  TIMESTAMPTZ,
    PRIMARY KEY (app, holder, holder_key, name)
);

-- A tool call held for a holder's authorization of a connection: the
-- callback that connects the holder answers it. Kept until the hold's own
-- timeout, then swept.
CREATE TABLE IF NOT EXISTS connections_wait (
    session    TEXT        COLLATE "C" NOT NULL,
    agent      TEXT        COLLATE "C" NOT NULL,
    call_id    TEXT        NOT NULL,
    app        TEXT        NOT NULL,
    holder     TEXT        NOT NULL,
    holder_key TEXT        NOT NULL DEFAULT '',
    name       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (session, agent, call_id)
);

CREATE INDEX IF NOT EXISTS connections_wait_holder ON connections_wait (app, holder, holder_key, name);
CREATE INDEX IF NOT EXISTS connections_wait_expiry ON connections_wait (expires_at);
