-- The secret plane's table, beside the kernel's in the node's database
-- (docs/configuration-model.md §7). Idempotent: applied by New on every
-- start, under an advisory lock so concurrent starts do not race.

-- A record: a secret a reference names, or a scope's key wrapped by its
-- parent's (kind), at its scope (the path, and its kind and key: a
-- partition's key or a participant's subject; app is '' for the
-- environment's). ciphertext is the value sealed by the node's cipher,
-- never the value; prev_* a rotation's previous value until prev_until.
-- Every write and delete is told on the channel arbor_secret.
CREATE TABLE IF NOT EXISTS secret_record (
    scope            text        NOT NULL,
    kind             text        NOT NULL,
    name             text        NOT NULL,
    app              text        NOT NULL DEFAULT '',
    scope_kind       text        NOT NULL,
    scope_key        text        NOT NULL DEFAULT '',
    key_id           text        NOT NULL,
    key_version      integer     NOT NULL DEFAULT 0,
    ciphertext       bytea       NOT NULL,
    version          integer     NOT NULL,
    prev_key_id      text,
    prev_key_version integer,
    prev_ciphertext  bytea,
    prev_version     integer,
    prev_until       timestamptz,
    created_at       timestamptz,
    created_by       text        NOT NULL DEFAULT '',
    rotated_at       timestamptz,
    rotated_by       text        NOT NULL DEFAULT '',
    PRIMARY KEY (scope, kind, name)
);
CREATE INDEX IF NOT EXISTS secret_record_app_idx ON secret_record (app, kind, scope, name);
