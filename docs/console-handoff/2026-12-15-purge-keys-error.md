# 2026-12-15: a purge says when per-actor keys stay (`keys_error`, `keys_kept`)

Two new optional fields, each absent when empty. Nothing is renamed or removed.

A session archived by an older Arbor has a stored file this node cannot read whole (`conflict.archive_outdated`).
Purging it works: the actors' ids are read from the file, and their ephemeral keys (outbox and delta streams, context
cache, scratch hash) are removed with the session. The purge goes on without removing those keys, and now says so,
in three cases: the file's actors cannot be read even so, the archive file is gone from the blob store, or the node
reads no archives (no blob store or no archive codec). The text names which.

| Route | Field | Type | Set when |
|---|---|---|---|
| `DELETE /v1/admin/sessions/{id}` (`arbor admin session purge`) | `keys_error` | string | the session was purged but its per-actor ephemeral keys were not removed; the text names the session and says which keys stay. Absent otherwise (the usual answer is unchanged: `session_id`, `purged`, `blobs`, `keys`, `traces_erased`, `traces_error?`) |
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` | `keys_kept` | array of session ids | one or more of the partition's purged sessions had `keys_error`; each id is such a session. Absent when none (beside the existing `traces_kept`) |

What the console must honour:
- `keys_error` is a warning on a purge that succeeded (`purged: true`), not a failure, and unlike `traces_error` a
  second purge does not fix it (there is no session left to read its actors from). Show the text as it is; do not
  offer "purge again" for it.
- `keys_kept` is the same warning for an erase by partition: list the session ids, with no retry action.
- Both are rare (an archive of an older format whose actor lines are unreadable, a lost archive file, a node that
  reads no archives). A console that ignores them loses
  nothing it showed before.
