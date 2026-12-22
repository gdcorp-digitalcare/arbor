-- The secret plane's table, beside the kernel's in the node's SQLite file
-- (docs/configuration-model.md §7). Idempotent: applied by New on every
-- open. Times are unix nanoseconds, UTC; 0 is the zero time.

-- A record: a secret a reference names, or a scope's key wrapped by its
-- parent's (kind), at its scope (the path, and its kind and key: a
-- partition's key or a participant's subject; app is '' for the
-- environment's). ciphertext is the value sealed by the node's cipher,
-- never the value; prev_* a rotation's previous value until prev_until.
CREATE TABLE IF NOT EXISTS secret_record (
    scope TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL,
    app TEXT NOT NULL DEFAULT '', scope_kind TEXT NOT NULL, scope_key TEXT NOT NULL DEFAULT '',
    key_id TEXT NOT NULL, key_version INTEGER NOT NULL DEFAULT 0, ciphertext BLOB NOT NULL, version INTEGER NOT NULL,
    prev_key_id TEXT, prev_key_version INTEGER, prev_ciphertext BLOB, prev_version INTEGER, prev_until INTEGER,
    created_at INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL DEFAULT '',
    rotated_at INTEGER NOT NULL DEFAULT 0, rotated_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (scope, kind, name)
);
CREATE INDEX IF NOT EXISTS secret_record_app_idx ON secret_record (app, kind, scope, name);
