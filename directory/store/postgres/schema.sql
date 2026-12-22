-- The directory's own tables, beside the kernel's in the node's database.
-- Idempotent: applied by New on every start, under an advisory lock so
-- concurrent starts do not race. No procedures: the store's transactions
-- are in Go (directory.PlanInvite, PlanRedeem, PlanRevoke are the rules).

-- A managed identity (docs/model.md §4, tier 2): created pending by an
-- invite, filled by its redeem, which bumps generation (the tokens' gen
-- claim) so a reissue's redeem retires the tokens before it. revoked_at
-- set: no token of it verifies.
CREATE TABLE IF NOT EXISTS directory_identity (
    subject     text        PRIMARY KEY,
    name        text        NOT NULL DEFAULT '',
    audience    text        NOT NULL,
    attributes  jsonb,
    created_by  text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL,
    revoked_at  timestamptz,
    invited_at  timestamptz NOT NULL,
    redeemed_at timestamptz,
    generation  integer     NOT NULL DEFAULT 0,
    -- when the open invite lapses (directory.ManagedIdentity.InviteExpiresAt)
    invite_expires_at timestamptz
);

-- An invite: a one-time code, kept as its hash (directory.HashInviteCode),
-- bound to an identity's subject; at most one unredeemed invite per
-- subject (PutInvite and RevokeIdentity delete the others).
CREATE TABLE IF NOT EXISTS directory_invite (
    code_hash   text        PRIMARY KEY,
    subject     text        NOT NULL REFERENCES directory_identity (subject),
    name        text        NOT NULL DEFAULT '',
    audience    text        NOT NULL,
    attributes  jsonb,
    created_by  text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL,
    redeemed_at timestamptz
);
CREATE INDEX IF NOT EXISTS directory_invite_subject_idx ON directory_invite (subject);
