-- The memory module's own tables, beside the kernel's in the node's SQLite
-- file. Idempotent: applied by New on every open.

-- A note. Its identity is (app, partition_id, session_id, among, owner,
-- note_key); an absent part is ''. updated_at is unix microseconds, UTC.
CREATE TABLE IF NOT EXISTS memory_note (
    app          TEXT    NOT NULL DEFAULT '',
    partition_id TEXT    NOT NULL DEFAULT '',
    session_id   TEXT    NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN instr(session_id, '.') BETWEEN 2 AND 65 AND substr(session_id, 1, 1) GLOB '[a-z0-9]' AND NOT substr(session_id, 1, instr(session_id, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(session_id, 1, instr(session_id, '.') - 1) ELSE '' END) STORED,
    among        TEXT    NOT NULL DEFAULT '',
    owner        TEXT    NOT NULL DEFAULT '',
    note_key     TEXT    NOT NULL DEFAULT '',
    description  TEXT    NOT NULL DEFAULT '',
    body         TEXT    NOT NULL DEFAULT '',
    written_by   TEXT    NOT NULL DEFAULT '',
    call_id      TEXT    NOT NULL DEFAULT '',
    version      INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (app, partition_id, session_id, among, owner, note_key)
);

CREATE INDEX IF NOT EXISTS memory_note_session ON memory_note (app, session_id);

-- A session note's history (memory.Revision): one row per write that
-- stored the note and per delete that removed it (deleted = 1, no text),
-- seq counting from 1 per note; read only by a fork's copy as of its
-- position (CopySession), trimmed with the session (DeleteSession).
-- Partition and app notes keep none.
CREATE TABLE IF NOT EXISTS memory_note_revision (
    app          TEXT    NOT NULL DEFAULT '',
    session_id   TEXT    NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN instr(session_id, '.') BETWEEN 2 AND 65 AND substr(session_id, 1, 1) GLOB '[a-z0-9]' AND NOT substr(session_id, 1, instr(session_id, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(session_id, 1, instr(session_id, '.') - 1) ELSE '' END) STORED,
    among        TEXT    NOT NULL DEFAULT '',
    owner        TEXT    NOT NULL DEFAULT '',
    note_key     TEXT    NOT NULL DEFAULT '',
    seq          INTEGER NOT NULL,
    deleted      INTEGER NOT NULL DEFAULT 0,
    description  TEXT    NOT NULL DEFAULT '',
    body         TEXT    NOT NULL DEFAULT '',
    written_by   TEXT    NOT NULL DEFAULT '',
    call_id      TEXT    NOT NULL DEFAULT '',
    version      INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (app, session_id, among, owner, note_key, seq)
);

-- A call already applied: (app, session_id, written_by, call_id), and the
-- result it recorded (memory.ResultJSON).
CREATE TABLE IF NOT EXISTS memory_call (
    app        TEXT    NOT NULL DEFAULT '',
    session_id TEXT    NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from session_id ('' for a row of no session)
    placement TEXT GENERATED ALWAYS AS (CASE WHEN instr(session_id, '.') BETWEEN 2 AND 65 AND substr(session_id, 1, 1) GLOB '[a-z0-9]' AND NOT substr(session_id, 1, instr(session_id, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr(session_id, 1, instr(session_id, '.') - 1) ELSE '' END) STORED,
    written_by TEXT    NOT NULL DEFAULT '',
    call_id    TEXT    NOT NULL,
    result     TEXT    NOT NULL,
    -- a hash of the request the call made (memory.Call.Digest)
    digest     TEXT    NOT NULL DEFAULT '',
    at         INTEGER NOT NULL,
    PRIMARY KEY (app, session_id, written_by, call_id)
);
