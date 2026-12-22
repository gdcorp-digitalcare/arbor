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
    closed_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS coding_workspace_session ON coding_workspace (session, opened_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_closed ON coding_workspace (state, closed_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_node ON coding_workspace (node, state, opened_at, actor);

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
