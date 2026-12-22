-- The coding module's own tables, beside the kernel's in the node's
-- database. Idempotent: applied by New on every open. A zero time is NULL.
-- A column that holds a kernel id (an actor's, a session's) carries its
-- key's collation, COLLATE "C": Postgres uses no index for a comparison of
-- two columns whose collations differ, and "C" is byte order, the order the
-- memory and SQLite stores give (store/integtest.CheckIDCollations).

-- One row per workspace actor: where its tree lives on the node and which
-- node holds it, what it is a tree of, the branch and the commits, where its
-- engine's state is, and the policy it opened under. A workspace's processes
-- are its engine's state, not rows here.
CREATE TABLE IF NOT EXISTS coding_workspace (
    actor     TEXT        COLLATE "C" NOT NULL PRIMARY KEY,
    session   TEXT        COLLATE "C" NOT NULL,
    app       TEXT        NOT NULL DEFAULT '',
    partition TEXT        COLLATE "C" NOT NULL DEFAULT '',
    name      TEXT        NOT NULL DEFAULT '',
    alias     TEXT        NOT NULL DEFAULT '',
    local     TEXT        NOT NULL DEFAULT '',
    remote    TEXT        NOT NULL DEFAULT '',
    mirror    TEXT        NOT NULL DEFAULT '',
    clone     TEXT        NOT NULL DEFAULT '',
    state_dir TEXT        NOT NULL DEFAULT '',
    node      TEXT        NOT NULL DEFAULT '',
    branch    TEXT        NOT NULL DEFAULT '',
    base      TEXT        NOT NULL DEFAULT '',
    head      TEXT        NOT NULL DEFAULT '',
    state     TEXT        NOT NULL,
    origin    TEXT        NOT NULL DEFAULT '',
    policy    TEXT        NOT NULL DEFAULT '',
    left_out  TEXT        NOT NULL DEFAULT '',
    opened_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    -- where a remote workspace's host is (coding.HostPlacement); a local
    -- workspace has host_state '' and the rest empty. host_next_at is the
    -- epoch for none, so the sweep's range read uses its index.
    host_backend      TEXT        NOT NULL DEFAULT '',
    host_id           TEXT        NOT NULL DEFAULT '',
    host_endpoint     TEXT        NOT NULL DEFAULT '',
    host_state        TEXT        NOT NULL DEFAULT '',
    host_generation   INTEGER     NOT NULL DEFAULT 0,
    host_version      INTEGER     NOT NULL DEFAULT 0,
    host_reason       TEXT        NOT NULL DEFAULT '',
    host_deadline     TIMESTAMPTZ,
    host_next_at      TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    host_created_at   TIMESTAMPTZ,
    host_active_at    TIMESTAMPTZ,
    host_state_at     TIMESTAMPTZ,
    host_token_sha256 TEXT        NOT NULL DEFAULT '',
    host_ready_shown  BOOLEAN     NOT NULL DEFAULT FALSE,
    host_attend_node  TEXT        NOT NULL DEFAULT '',
    host_attend_until TIMESTAMPTZ,
    host_saved_at     TIMESTAMPTZ,
    host_save_failures INTEGER     NOT NULL DEFAULT 0,
    host_save_cause   TEXT        NOT NULL DEFAULT '',
    host_ends_by      TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS coding_workspace_session ON coding_workspace (session, opened_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_closed ON coding_workspace (state, closed_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_node ON coding_workspace (node, state, opened_at, actor);
-- the sweep's read of the hosts due (Store.Hosts); partial, since nearly every
-- row is a local workspace
CREATE INDEX IF NOT EXISTS coding_workspace_host ON coding_workspace (host_state, host_next_at, actor) WHERE host_state <> '';

-- A person's approval of an agent's command (its whole invocation) or of a
-- workspace's push, remembered for the session (docs/2026-11-09-design-coding-tools.md
-- §3); removed with the session.
CREATE TABLE IF NOT EXISTS coding_approval (
    session     TEXT        COLLATE "C" NOT NULL,
    key         TEXT        NOT NULL,
    by          TEXT        NOT NULL DEFAULT '',
    approved_at TIMESTAMPTZ,
    PRIMARY KEY (session, key)
);

-- The environment this database is: one row, made by the first node to start
-- (a second node's proposal is ignored), read by every node. Hosts are labelled
-- with its id and the orphan sweep takes only hosts that carry it.
CREATE TABLE IF NOT EXISTS coding_environment (
    one        BOOLEAN     PRIMARY KEY DEFAULT TRUE CHECK (one),
    id         TEXT        COLLATE "C" NOT NULL,
    created_at TIMESTAMPTZ
);

-- One row per agent's call waiting on a process (module/coding/host): the
-- workspace actor and the process, the condition, the call the answer goes
-- to, its deadline. n is the order the waits were added in.
CREATE TABLE IF NOT EXISTS coding_wait (
    n        BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    id       TEXT        NOT NULL UNIQUE,
    actor    TEXT        COLLATE "C" NOT NULL,
    session  TEXT        COLLATE "C" NOT NULL,
    process  TEXT        NOT NULL,
    cond     TEXT        NOT NULL,
    pattern  TEXT        NOT NULL DEFAULT '',
    agent    TEXT        COLLATE "C" NOT NULL DEFAULT '',
    call_id  TEXT        NOT NULL DEFAULT '',
    deadline TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS coding_wait_actor ON coding_wait (actor, n);
CREATE INDEX IF NOT EXISTS coding_wait_session ON coding_wait (session);
CREATE INDEX IF NOT EXISTS coding_wait_deadline ON coding_wait (deadline, n);

-- Which host generation each changing call of a workspace was first sent to, and which node holds
-- it now until lease_until (coding.CallStore): written before the call is sent and read when it is
-- sent again, so that a call that may have run on a host that was replaced is never run twice and a
-- call two nodes are handed is sent by one.
CREATE TABLE IF NOT EXISTS coding_call (
    actor       TEXT        COLLATE "C" NOT NULL,
    call_id     TEXT        NOT NULL,
    session     TEXT        COLLATE "C" NOT NULL,
    generation  INTEGER     NOT NULL,
    holder      TEXT        NOT NULL,
    lease_until TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    attempts    INTEGER     NOT NULL DEFAULT 1,
    outcome     TEXT        NOT NULL DEFAULT '',
    at          TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (actor, call_id)
);

CREATE INDEX IF NOT EXISTS coding_call_session ON coding_call (session);
CREATE INDEX IF NOT EXISTS coding_call_at ON coding_call (at);

-- The destroys a backend would not do (coding.OwedStore): kept until done, whatever becomes of the
-- workspace's row, for a backend that cannot list its hosts to find them again.
CREATE TABLE IF NOT EXISTS coding_owed_destroy (
    backend       TEXT        NOT NULL,
    handle        TEXT        NOT NULL,
    actor         TEXT        COLLATE "C" NOT NULL,
    session       TEXT        COLLATE "C" NOT NULL,
    generation    INTEGER     NOT NULL,
    first_failure TIMESTAMPTZ NOT NULL,
    next_attempt  TIMESTAMPTZ NOT NULL,
    ends_by       TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    attempts      INTEGER     NOT NULL DEFAULT 0,
    cause         TEXT        NOT NULL DEFAULT '',
    PRIMARY KEY (backend, handle)
);

CREATE INDEX IF NOT EXISTS coding_owed_destroy_next ON coding_owed_destroy (next_attempt);
