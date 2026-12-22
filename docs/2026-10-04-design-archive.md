# Archiving closed sessions

**Design · built 2026-10-05 · written by the owner with Claude sessions.**

> **Built 2026-10-05** (§5 steps 1 to 6). The owner's rule: a closed session is
> archived, not deleted. It replaces "plain deletion, no archive" in
> `docs/2026-10-04-design-catalog.md` 5e. `docs/model.md` §2.13 is the system as built. What
> was built differs from the text below in these points:
>
> - **The read at one position** (§3 step 2) is `Ledger.SessionSnapshot`, one
>   snapshot of the session's row, actors, ledger head and whichever parts a read
>   asks for; the reads that took several calls take it too.
> - **The file also holds the session's exchange with the outside** (§2): one
>   `outside` line per row `OutsideSince` returns, after the ledger. The ledger's
>   rows do not say an emit's audience or which stream carried it, so the outbox
>   read of an archived session could not be derived from them. Lines are
>   `{"kind": ..., "<kind>": {...}}` with domain's own field names; version 19 (an entry carries ForkPoint since 2026-10-05; a participant its scopes since 2026-10-07; 4: a release is its semver version; 5: the session pins its partition mode; 6, 2026-10-11: the session row carries its successor's links, `Successor` and `Predecessor`; 7, 2026-10-21: the session row carries its kind, `Kind`, live or trial; 8, 2026-10-21: the header names the origin's definition, `definition: {digest, app, release, revision}`, and each actor's own ledger is a section, `index` lines after the ledger, `domain.ActorIndexRow`; 9, 2026-11-04: a message row and an outbox row carry their `Speaker`; 10, 2026-11-04: an actor row carries `FinalEpoch`, the epoch of its newest final step; 11, 2026-11-06: a binding to a root's stream targets `{"stream": <root>}`, `BindingTarget.Stream`; 12, 2026-11-07: an outside row carries its speaker, `OutsideEntry.Speaker`; 13, 2026-11-07: the session row carries its `Placement` (docs/2026-11-07-design-placement.md), the origin's, kept for the record: an import is placed anew by the importing node's placer; 14 to 16: `archive.Version`'s comment; 17, 2026-11-10: the state documents the steps name, `state` lines, `domain.StateDoc`; 18, 2026-11-10: the session row carries its clock's offset, `ClockOffset`; 19, 2026-11-10: a ledger row may be a withdrawal, `withdrawn` at the withdrawing commit's position naming the message's seq, which the actor's own ledger indexes and an import keeps withdrawn, `domain.EntryWithdrawn`),
>   pinned by `archive/testdata/golden.jsonl`.
> - **The artifacts module's `SessionDeleted` no longer removes the session's
>   blob home.** Its content lives in the session's own home (`artifacts.Home`),
>   and step 6 tells the modules the rows are gone: as it was, that call would
>   have removed the blobs and the archive file just written, against "Blobs are
>   not copied". It removes its version rows; the export carries them, with the
>   refs of the content that stays in the home; the purge removes the home.
> - **Step 6's order**: the modules are told and the ephemeral keys removed first,
>   then an archive file of an earlier attempt that the row does not point to is
>   removed by the same call (not only by the next attempt): a failure there
>   leaves only that garbage, which no read reaches and the next attempt removes.
> - **The export** is `Module.SessionExport(session) (json, error)` on the module
>   interface beside the other lifecycle calls (there is no separate `Lifecycle`
>   type); memory exports `{"notes": [...]}`, artifacts `{"versions": [...]}`.
> - **A stale archive is read again** by the same call, three attempts in all,
>   before `conflict.archive_stale` reaches the caller.
> - **The file is built in memory, then written**: the format's writer and reader
>   stream over `io.Writer`/`io.Reader`, but `ArtifactStore.Put` takes bytes, and
>   the download serves them. `ArtifactStore` gained `Delete(session, ref)` for
>   the stale file.
> - **A successor's owed open outlives an archive** (2026-10-11, docs/model.md §2.1 "The
>   successor"): `session_deleted` removes the modules' owed rows, not the kernel's
>   `session_successor`; an archived predecessor is still linked by its successor's
>   create, a purged one is given up by the opener.
> - **The inverse is built** (2026-10-21, `docs/model.md` §2.13 "Import"): an
  archive file imports as a new session on any node (`Sessions.ImportSession`,
  `usecase.ImportSession`, `POST /v1/apps/{app}/sessions/import`, `arbor session
  import`), the rows a fork at the archive's head would copy, with fresh ids and no
  origin; the header's definition is what it runs (or a revision named, checked as a
  fork's), the `index` section what gives its actors their own ledgers, and each
  module's export comes back through `module.SessionImporter`. The download serves any
  session's file, cut at `?head=` (a case's prefix), not only an archived one's.
- **Retention**: `archive_after` absent archives after 14 days (`"never"` archives nothing on its own; an
>   operator can always); `purge_after` counts from the archive's time; `""` reads
>   as zero for every duration setting.

## 1. The rule

A session has three ends, in order:

| State | What exists | Who moves it there |
|---|---|---|
| Closed | Everything, in the kernel's tables | Its last actor closing |
| Archived | The session row, and one archive file in the blob store | Retention, or an operator |
| Purged | Nothing | An operator, or retention when the app sets a purge age |

Archiving is the default end. Purging is always explicit: an operator asks for
it, or the app's settings name an age for it.

## 2. What an archive is

One file per session: gzip-compressed JSON Lines, written to the session's own
home in the blob store (`ArtifactStore`), next to the blobs the session already
has there. Its lines, in order:

1. A header: the format version, the origin's definition by reference (its build
   digest, app, release and revision), the session row (its pinned definition, labels,
   participants, meter, outcome), and the ledger position the archive was read at.
2. Every actor row as it ended: state, projection, meter, caps, tree position.
3. Every binding.
4. The whole ledger in position order: messages, steps with their recorded
   entries and notes, outbox entries, facts. These are the rows `ReadLedger`
   returns, in the same shape, so one decoder serves both. Then each actor's own
   ledger (which rows its steps wrote, at which index), which those rows do not
   say and an import needs.
5. One line per module the app used: what that module kept for the session
   (session-scoped notes, named artifacts' records), as the module exports it.
6. Each state document its steps name (`state` lines, `domain.StateDoc`: the hash and
   the document, once each, in the order the steps first name them; format 17,
   2026-11-10). A step keeps its state by its hash (`arbor.state`), the document in the
   session's home; the archive carries the documents so that an import, on any node,
   restores them into its own home and a prefix (`Archive.Prefix`) keeps those its kept
   steps name. An import refuses a document that is not the one of its hash
   (`req.invalid.archive`).

Blobs are not copied (but for the state documents, above). They already live in the blob store under the session, and
stay there until the session is purged. Where the blob store is S3, moving old
objects to a colder class is the bucket's lifecycle rule, not Arbor's.

**Finding the archive files: the query conventions** (2026-11-09, with `store/s3`). A
job outside the node (a nightly export, an audit) finds every archive without asking
the node, by the blob store's layout, which is the same on a directory and in a bucket:

- Every session's blobs live under one key prefix, `<prefix>/<session id>/`
  (`--artifacts s3://bucket/<prefix>`; under `--artifact-dir`, the directory). A
  module's homes that are not a session (`artifacts~<app>~p~<partition>`,
  `artifacts~<app>~app`, `quality~<app>~prefixes`) contain a `~`, which no session id
  does, so a listing by delimiter `/` that skips the names with `~` is the sessions.
- Each blob is two objects: `<ref>` (the bytes; on S3 its `Content-Type` is the blob's
  mime) and `<ref>.json` (the sidecar, `domain.Artifact` as JSON: `{Ref, SessionID,
  Mime, Bytes, Description, CreatedBy, CreatedAt}`). A ref is `art_` and the SHA-256 of
  the bytes, hex.
- An archive file is the blob whose `Mime` is `application/vnd.arbor.archive+gzip`
  (`domain.ArchiveMime`), written by `arbor`; once the archive committed it is the one
  the session row points to (`archive.ref` on `GET /v1/apps/{app}/sessions/{id}`). Another under the
  same prefix is an earlier attempt's, removed by the next attempt: a job that wants the
  committed file reads the row, or takes the newest sidecar's.
- Which sessions archived since a time is the session listing's
  (`GET /v1/sessions?status=archived`, an operator's), not the bucket's: the bucket has no index
  by time beyond the sidecars' `created_at`, which a job may scan. The file is
  self-describing (its header names the session, the definition and the head), so a
  copy taken out of the bucket needs nothing else to be read or imported.

Secrets are never in an archive for the same reason they are never in the
ledger. An archive holds what the ledger held, so it is as sensitive as the
ledger: the same payload encryption applies when that lands.

## 3. How a session is archived

In this order, so that a failure at any point leaves something a second call
finishes:

1. The session must be closed (`conflict.session_open` otherwise).
2. Read the session whole, at one ledger position (its head).
3. Ask each module the app used for its export (`Lifecycle.Export`).
4. Write the archive file to the blob store. The write is content-addressed, so
   writing the same archive twice is one file.
5. Remove the session's ephemeral keys, and any archive file in the session's
   home but this one (an earlier attempt's). A failure stops here with the session
   still closed, so the next call (the retention sweep lists closed sessions) does
   it all again (2026-11-08, the review's §5.1: these ran after the archive stood,
   where a failure was never retried).
6. The kernel archives the session in one transaction
   (`Sessions.ArchiveSession(id, record)`): it checks the session is closed and
   its ledger head is still the position the archive was read at, removes every
   row the session owns except the session row, and marks the row `archived`
   with the archive's ref, size and time. If a late write moved the head (a fact
   appended after the read), it refuses with `conflict.archive_stale` and the
   caller starts again from step 2.
7. Each module is told the session's rows are gone (`Lifecycle.Deleted`, as
   today; a failure stays owed for the node's sweep), and the keys are removed once
   more, best effort, for a delivery in flight that re-created a stream.

A crash between 4 and 5 leaves an archive file that no row points to. The next
attempt writes the same file again (or a newer one) and removes any archive file
in the session's home that the row does not point to.

## 4. What reads and writes see

| Operation | On an archived session |
|---|---|
| Find sessions | Listed, with status `archived`. The session row keeps its labels, so every filter still works. A listing shows running, closing and closed sessions unless it asks for archived ones. |
| Get session, costs, a root by name | The row with its archive record, and the actors as they ended (with their per-actor costs), read from the archive file |
| List participants, read a blob or a model exchange | As before: the row and the blobs stay |
| List waiting calls | Empty (no actor of an archived session is live) |
| Tail an actor (live stream) | Refused: `conflict.session_archived` |
| Read the ledger (operator) | Served from the archive file, same result shape and paging |
| Read the outbox (participant) | Served from the archive file, with the same audience rule |
| Download | `GET /v1/admin/sessions/{id}/archive` streams the file |
| Post a message, open a root, fork | Refused: `conflict.session_archived` |
| Purge | `DELETE /v1/admin/sessions/{id}` removes the row and the session's blob home, archive file included. It works on a closed session too (purge without archiving). |
| Archive now | `POST /v1/admin/sessions/{id}/archive`, `arbor admin session archive` |

Restoring an archive into a running session is an import (built 2026-10-21): a new
session, with fresh ids, of the rows a fork at the archive's head would copy, its
origin the file, not a session on the node.

Retention settings change to match (no compatibility with the old name):

```json
{ "retention": { "archive_after": "24h", "purge_after": "" } }
```

`archive_after` is how long a closed session stays in the kernel's tables: absent, 14 days (`domain.DefaultArchiveAfter`); `"never"`, for good; a bare `0` is refused.
`purge_after` is how long an archived session is kept; empty, absent or `"never"` keeps it forever.

## 5. Build order

1. Kernel: the `archived` status, `Sessions.ArchiveSession`, the refusals, on
   all three stores, with contract scenarios and the stress model.
2. The archive format: writer and reader over the rows `ReadLedger` returns,
   with a round-trip property test.
3. `Lifecycle.Export` on the module interface; memory and artifacts implement it.
4. Use cases: `ArchiveSession`, `PurgeSession` (today's `DeleteSession`),
   `ApplyRetention` with the two ages, the ledger and outbox reads on an
   archived session.
5. The edge and CLI: the routes above, the console's session list filter and an
   "archived" badge.
6. A fault sweep over the archive use case, and an end-to-end scenario on all
   three stores: close, archive, list, read the ledger back, purge.

## 6. Decisions for the owner

- **The session row stays as the index.** The alternative is a separate archive
  index with its own store. Keeping the row means listing and filtering archived
  sessions needs nothing new, and a session id never changes meaning.
- **Blobs stay in place.** Copying them into the archive would double storage
  for no gain where the blob store is already S3.
- **Reads are served from the archive in the same shape.** The console works on
  an archived session unchanged. The cost is decoding the whole file for one
  read, which is acceptable for an operator's read and can be indexed later.
