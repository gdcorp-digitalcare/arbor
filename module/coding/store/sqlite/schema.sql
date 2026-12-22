-- The coding module's own tables, beside the kernel's in the node's SQLite
-- file. Idempotent: applied by New on every open. Times are unix
-- nanoseconds, UTC; 0 is the zero time.

-- One row per workspace actor: where its tree lives on the node and which
-- node holds it, what it is a tree of, the branch and the commits, where its
-- engine's state is, and the policy it opened under. A workspace's processes
-- are its engine's state, not rows here.
CREATE TABLE IF NOT EXISTS coding_workspace (
    actor     TEXT    NOT NULL PRIMARY KEY,
    session   TEXT    NOT NULL,
    app       TEXT    NOT NULL DEFAULT '',
    partition TEXT    NOT NULL DEFAULT '',
    name      TEXT    NOT NULL DEFAULT '',
    alias     TEXT    NOT NULL DEFAULT '',
    local     TEXT    NOT NULL DEFAULT '',
    remote    TEXT    NOT NULL DEFAULT '',
    mirror    TEXT    NOT NULL DEFAULT '',
    clone     TEXT    NOT NULL DEFAULT '',
    state_dir TEXT    NOT NULL DEFAULT '',
    node      TEXT    NOT NULL DEFAULT '',
    branch    TEXT    NOT NULL DEFAULT '',
    base      TEXT    NOT NULL DEFAULT '',
    head      TEXT    NOT NULL DEFAULT '',
    state     TEXT    NOT NULL,
    origin    TEXT    NOT NULL DEFAULT '',
    policy    TEXT    NOT NULL DEFAULT '',
    left_out  TEXT    NOT NULL DEFAULT '',
    opened_at INTEGER NOT NULL DEFAULT 0,
    closed_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS coding_workspace_session ON coding_workspace (session, opened_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_closed ON coding_workspace (state, closed_at, actor);
CREATE INDEX IF NOT EXISTS coding_workspace_node ON coding_workspace (node, state, opened_at, actor);

-- A person's approval of an agent's command (its whole invocation) or of a
-- workspace's push, remembered for the session (docs/2026-11-09-design-coding-tools.md
-- §3); removed with the session.
CREATE TABLE IF NOT EXISTS coding_approval (
    session     TEXT    NOT NULL,
    key         TEXT    NOT NULL,
    by          TEXT    NOT NULL DEFAULT '',
    approved_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session, key)
);

-- One row per agent's call waiting on a process (module/coding/host): the
-- workspace actor and the process, the condition, the call the answer goes
-- to, its deadline. n is the order the waits were added in.
CREATE TABLE IF NOT EXISTS coding_wait (
    n        INTEGER PRIMARY KEY AUTOINCREMENT,
    id       TEXT    NOT NULL UNIQUE,
    actor    TEXT    NOT NULL,
    session  TEXT    NOT NULL,
    process  TEXT    NOT NULL,
    cond     TEXT    NOT NULL,
    pattern  TEXT    NOT NULL DEFAULT '',
    agent    TEXT    NOT NULL DEFAULT '',
    call_id  TEXT    NOT NULL DEFAULT '',
    deadline INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS coding_wait_actor ON coding_wait (actor, n);
CREATE INDEX IF NOT EXISTS coding_wait_session ON coding_wait (session);
CREATE INDEX IF NOT EXISTS coding_wait_deadline ON coding_wait (deadline, n);
