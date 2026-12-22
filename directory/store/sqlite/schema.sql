-- The directory's own tables, beside the kernel's in the node's SQLite file.
-- Idempotent: applied by New on every open. Times are unix nanoseconds,
-- UTC; 0 is the zero time.

-- A managed identity (model.md §4, tier 2): created pending by an invite,
-- filled by its redeem, which bumps generation (the tokens' gen claim).
-- attributes is a JSON object, NULL when empty.
CREATE TABLE IF NOT EXISTS directory_identity (
    subject TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', audience TEXT NOT NULL, attributes TEXT,
    created_by TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0, revoked_at INTEGER,
    invited_at INTEGER NOT NULL DEFAULT 0, redeemed_at INTEGER, generation INTEGER NOT NULL DEFAULT 0,
    invite_expires_at INTEGER
);

-- An invite: a one-time code, kept as its hash (directory.HashInviteCode),
-- bound to an identity's subject; at most one unredeemed per subject.
CREATE TABLE IF NOT EXISTS directory_invite (
    code_hash TEXT PRIMARY KEY, subject TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', audience TEXT NOT NULL, attributes TEXT,
    created_by TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL, redeemed_at INTEGER
);
CREATE INDEX IF NOT EXISTS directory_invite_subject_idx ON directory_invite (subject);
