# K-63: the retries still refused though the first attempt landed (plan, for after the store freeze)

**Plan · not built · for the coordinator to rule on when the freeze lifts · written 2026-11-18, read against `main` at
`00f1c6ed`.** `docs/tasks.md` K-63 lists six rows of retries that are refused, or answered wrongly, though the first
attempt landed. Three are built (the answer after the settle, the join, the archived open). This plan covers the four
that are not, plus the paragraph "one rule for every keyed route". Nothing here is built and no code was touched.
Each fact says whether it was read in the code, taken from the row's own measurements, or inferred.

## What the rows share (read in the code)

A keyed post's message id is derived, never stored beside the key: `KeyedMessageID` (`usecase/keyed.go:72`) hashes the
caller of record, the actor and the key. The store's insert is idempotent on that id within the session:

- memory: `InsertMessage` (`store/memory/coordination.go:1390`) scans for the id first (line 1405) and answers the
  stored seq, before it checks that the actor is closed (line 1410).
- SQLite: `InsertMessage` (`store/sqlite/coordination.go:692`), the same order (the id at line 707, the closed check
  after it).
- Postgres: `insert_message` (`store/postgres/sql/002_procs.sql:2165`), the same order, under the session row's lock
  (the id at line 2185, the closed check after it). The id has an index, `message_id_idx (session_id, message_id)`
  (`store/postgres/sql/001_schema.sql:228`).

So at the store a repeat is answered before any closed check. The refusals below are all the use case's, made in
`PostMessage.Do` (`usecase/post_message.go:55`) before it reaches the insert at line 296. They come in this order: the
session is archived (line 81) or not running (line 83), the actor is closing or closed (line 108), the actor is parked
and not resumable (line 128), the session's budget is spent (line 147), the actor's inbox control refuses the role
(line 160).

The repeat is told apart today by reading the session's ledger head before the insert (`SessionSnapshotOf`, line 277)
and comparing the insert's seq with it (`seq <= head`, line 317). `repeated` (line 330) then reads the stored message
back from the ledger (`LedgerSince`, line 331) and compares its kind and payload.

**There is no read of a message by its id.** `LedgerEntry` (`domain/coordination.go:280`) carries a seq and no message
id, and `Ledger` has `LedgerSince`, `LedgerEvents`, `SessionSnapshot` and the actor ledgers
(`domain/coordination.go:673`). This is why rows 2 and 3 are not a use-case change alone: the use case cannot ask "is
the message under this id already stored?" before its checks. It can only insert and see.

## Row 1: a draft's publish, retried

**What is wrong.** `POST /v1/admin/apps/{app}/draft/publish` (`httpapi/draft.go:230`) takes only `{note}`. It reads no
`Idempotency-Key`, and `arbor draft publish` (`cli/draft.go`) sends none (`withKey` is used by `cli/chat.go:166` and
`cli/session.go:129,413` only). The first publish deletes the draft in the same transaction that mints the revision
(Postgres `PublishDraft`, `catalog/store/postgres/draft.go:140`, ends with `DELETE FROM catalog_draft`). A retry whose
first reply was lost reaches `ReviewDraft.Do` (`usecase/draft.go:505`), whose `GetDraft` answers `not_found.draft`
(`catalog/draft.go:207`). A retry that races the first is told `conflict.draft_stale` instead (the "other finds its
draft gone" case of `testPublishDraftConcurrent`, `catalog/catalogtest/draft.go:375`).

**Who sees it.** A builder or a coding agent running `arbor draft publish`, not an end customer (inferred: the route is
operator-only, `operators(domain.ScopeSettingsWrite)`, `httpapi/server.go:901`). The harm is a revision that exists
while its publisher is told there was nothing to publish.

**The cure.** A catalog-plane change, on the three catalog stores; not a kernel store change.

- `catalog.PublishDraftCmd` (`catalog/draft.go:187`) gains `Key string`, and `catalog.Revision` (`catalog/catalog.go:103`)
  gains `PublishKey string`, the key of the publish that minted it ("" none). `catalog_revision` gains the column in its
  `CREATE TABLE` on `catalog/store/postgres/schema.sql:43`, the SQLite schema and the memory store, with a unique index
  on `(app, publish_key) WHERE publish_key <> ''`. No `ALTER`, no migration (CLAUDE.md, "No backwards compatibility").
- The store writes the key in the transaction that mints the revision (`insertRevision` in each `PublishDraft`), so a
  key is recorded exactly when its revision is.
- The use case reads no new store method: `ReviewDraft.Do` already lists the revisions (`ListRevisions`,
  `usecase/draft.go:517`). `PublishDraft.Do` (`usecase/draft.go:727`), given a key, looks for a revision of the app
  whose `PublishKey` is the key, before the review and again when the publish answers `not_found.draft` or
  `conflict.draft_stale` (the second look is what closes the race with the first attempt). A revision found answers as
  the publish did (201, the same view: `DraftPublishedView`). It is a repeat when `CreatedBy` is the same subject and a
  given `note` equals the revision's note; otherwise `domain.ErrIdempotencyKey()`, as a post's.
- The edge reads the header (`idempotencyKey`, `httpapi/handlers.go:1039`); `arbor draft publish` sends one by
  `withKey` and prints it, as `session` does; `nodemod`'s `PublishDraft` (`node_module.go:287`) passes none. The
  permission recipe in `cli/init.go` and `docs/agent.md` are unchanged (the command is the same).

**No store change?** No. A cure with no field would match the newest revision by creator, note and time and answer it.
That would answer another publish as the first one, which is worse than the refusal, so it is not proposed.

**A gap the cure leaves, for the coordinator.** A draft that changes neither the configuration nor the release mints no
revision (`PlanDraftPublish`, `catalog/draft.go:307`; `plan.Mint`): it moves labels and ingresses and returns the newest
revision. There is no revision to carry its key, so its retry stays `not_found.draft`. See question 1.

**Tests.**

- `catalogtest`, on every catalog store: a publish with a key records it on the revision; a second `PublishDraft` of
  the same key finds the revision by `ListRevisions`; the key is unique per app; two concurrent publishes of one key
  mint one revision (an extension of `testPublishDraftConcurrent`).
- `usecase`: a repeat answers the revision (the same number, no second revision, no second settings version); a repeat
  by another subject, or with another note, is `conflict.idempotency_key`; the racing retry (draft gone,
  `conflict.draft_stale`) finds the key.
- `httpapi` and `cli`: the header is read and checked; the command prints its key (as `cli/session_key_test.go`).

**Size: M.** Three stores, a field, a use-case branch, the edge and the command.

## Row 2: a keyed post after the first one's session closed

**What is wrong.** The first post landed. The session then closed (or went closing with a successor). The retry is
refused `conflict.session_closing` (`usecase/post_message.go:83`, with the `successor` detail when there is one), though
its message is stored. At the store the repeat would have been answered (the id check comes first, see above).

**Who sees it.** Any client of a keyed post whose reply was lost and whose session closed before the retry: a customer's
client (inferred: the CLI and the edge both send keys; K-62).

**The cure.** The use case answers a repeat before the closed check. That needs the read the code does not have (see "What
the rows share"): a store change. Two shapes:

- (a) a new read on `Inbox`: `MessageByID(ctx, sessionID, id) (Message, bool, error)` (one key probe on
  `message_id_idx`; the row keeps its kind, payload and speaker after a turn consumed it, since the existing repeat
  already finds it on the ledger "whether a turn consumed it or not", `usecase/post_message.go:324`). The keyed post then
  does: derive the id, read it, and when found compare kind and payload (as `repeated` does) and answer `Repeated`, with
  no checks; when not found, run the checks and insert as today.
- (b) no new read, only row 4's `stored`: the checks still come before the insert, so a closed session still refuses. It
  does not cure this row.

So row 2 needs (a). It is a store change on memory, SQLite and Postgres (a function or a query) and `store/routed`
(`routed.go:333` shows the pattern, `r.on(sessionID)`).

**Limit (read).** A session that is archived is refused `conflict.session_archived` (line 81) and its rows have left the
kernel's tables for the archive file, so the read finds nothing there. This row is for closed, as the row says;
archived stays refused (inferred: finding a message in an archive file is a different cost, and K-63's archived-open row
read the archive's index, not its messages).

**No store change?** The use case could scan the actor's own ledger as `answerSettled` does
(`usecase/post_message.go:406`, newest first, bounded by `settledScan`, 1,000 entries), but a ledger entry has no
message id, so it would match a retry by kind, payload and speaker. Two different keyed posts with the same text
would be taken for each other. Not proposed.

**Tests.**

- `coordtest`, the `Inbox` group, on every store: `MessageByID` finds a stored message by id, in its own session only;
  not found when absent; found after a turn consumed it; a done context is `unavailable` (the faults group).
- `usecase`, in the style of `usecase/post_message_key_test.go`: post under a key, close the session, post again:
  `Repeated`, the first message's id and seq; a different body is `conflict.idempotency_key`; a new key on the closed
  session is still `conflict.session_closing`.

## Row 3: a keyed post the first attempt's checks admitted and the retry's refuse

**What is wrong, per refusal (read).**

- `conflict.budget_exhausted` (line 147): the first post landed, and the session's budget was spent (by the turn it
  woke, say) before the retry.
- `conflict.inbox_refused` (line 160): an inbox control was set after the first landed. Worse than a refusal: the door
  records the refusal before it refuses (`InboxRefusalMessage` inserted, a `refused_at_door` event appended, lines
  162 to 174), so a repeat of an admitted post leaves a refusal record on the actor's ledger.
- `conflict.parked` (line 128): the first post's turn crashed and parked the actor, for good. Also worse than a refusal
  when the park is resumable: `leaveUnpark` (line 254) lands an unpark message ahead of the post, then the insert finds
  the stored message and stores nothing. The repeat wakes a parked actor and stores no message to wake it for.

**Who sees it.** The client of a keyed post, as in row 2. The inbox and parked cases also write to the actor's ledger
for a post that stores nothing (read above).

**The cure.** The same read as row 2: the keyed post reads the stored message by id first and answers it before every
check. Rows 2 and 3 are one change in `PostMessage.Do`: move the lookup to the top, before the session's status. Row 3
needs nothing more than row 2's `MessageByID`.

**No store change?** No, for the reason in row 2.

**Tests.** The row 2 cases, repeated for each refusal: the session's budget spent between the post and its retry; an inbox
control set between; the actor parked between (once not resumable, once resumable: no unpark message and no refusal
record is written for the repeat; assert the ledger's rows before and after). A new key is still refused in each.

**Size, rows 2 and 3 together: M.** One store read on four implementations (three stores and routed), one reordering
of `Do`, the tests above. Sizing each alone would pay the store change twice.

## Row 4: the store's `InsertMessage` answers whether it stored

**What is wrong (read, and the row's measurements).** `Inbox.InsertMessage` returns `(int64, error)`
(`domain/coordination.go:586`). The keyed post reads the ledger head first, in a repeatable-read transaction on
Postgres, to tell a repeat from a first insert, and reads the stored message back from the ledger to compare it.

The row measured it (`tests/load/measure_keyed_post_test.go`, tag `measure`, 30 posts a mean, median of 3 runs, store
calls only):

| store | rows | unkeyed | keyed |
|---|---|---|---|
| SQLite | 200 | 139 us | 294 us |
| SQLite | 20,000 | 129 us | 248 us |
| Postgres | 200 | 245 us | 549 us |
| Postgres | 20,000 | 248 us | 551 us |

Two store calls unkeyed, three keyed; the snapshot costs about 0.12 to 0.30 ms and did not grow with the ledger. It grows
with pending messages (`session_head`): `SessionSnapshot` alone on Postgres
(`tests/load/measure_snapshot_head_test.go`, median of 30 calls) took 0.47 ms on a session of about 200 ledger rows and
1.50 ms on one of 20 actors with 1,000 pending messages each, a ratio of 3.2.

**"The race is the ordinary case"** (the row's paragraph, confirmed by the code): a client's retry after a timeout races
a first attempt that may still be in flight. The store's insert is idempotent on the id, so exactly one message is
stored whichever wins. The use case's account of which attempt was the repeat is not exact:

- the retry reads head `h`; the first attempt then inserts at `h+1`; the retry's insert answers `h+1`, which is past `h`,
  so the retry answers as a first insert: unmarked (`Repeated` false), and with no comparison of its body.
- so a different body can be answered as the first's when it should be `conflict.idempotency_key`, in that window.

**Who sees it.** A client that retries under load; the stored data is right, the answer is not (the row).

**The cure.** A store change on every store: `InsertMessage` returns what it did.

```
InsertMessage(ctx, m Message, now time.Time) (seq int64, stored bool, err error)
```

`stored` is true when this call inserted the row, false when the id was already held (the stored message's seq is
returned, nothing notified, as today). It is one statement's answer, so there is no head read and no race:

- memory (`store/memory/coordination.go:1405`) and SQLite (`store/sqlite/coordination.go:707`): the existing "found by id"
  branch returns `false`, the insert path `true`.
- Postgres: `insert_message` (`002_procs.sql:2165`) returns `TABLE (seq bigint, stored boolean)`; the early `RETURN v_seq`
  (line 2187) is `stored = false`, the end `true`. `CREATE OR REPLACE` cannot change a function's return type
  (Postgres's rule, not read in this repository), and no `.sql` file here uses `DROP FUNCTION`. Under "No backwards
  compatibility" an old database is deleted, so the file changes in place; say so in the pull request.
- `store/routed/routed.go:333` passes it through.

In the use case: `PostMessage.Do` drops the snapshot (lines 275 to 282) and the `seq <= head` test; `stored == false`
is a repeat, then compared (the stored message read once, only on a repeat). The `answering` branch
(`usecase/post_message.go:300`) can take `stored` too: an answer the insert stored needs no `storedAnswer` read to be
told from another's.

**What it changes beyond the keyed post.** The other callers take the new return and ignore it: `unpark.go:80`,
`set_inbox.go:114`, `replay_session.go:286`, and the inbox refusal's insert (`post_message.go:162`). That is 5
non-test call sites. The count of call sites in the repository is 252 (`grep "InsertMessage("`), of which 83 are in test
files and 158 in `domain/coordtest`; the edit is mechanical (`seq, _, err`).

**Does it make rows 2 and 3 simpler?** Not by itself, and the coordinator should not count on it. The insert comes after
the checks, so its answer cannot stop a check from refusing a repeat. Row 4 and the read of rows 2 and 3 are two
changes to the same area:

- with row 4 alone, the race is exact and the head read is gone; rows 2 and 3 still refuse.
- with `MessageByID` alone (rows 2 and 3), the keyed post reads the message first and needs no head: the non-racing
  repeat is exact and one read replaces the snapshot. The race (a retry that reads "not found" while the first attempt
  is still inserting) still ends in the insert, which needs `stored` to answer exactly.

Both are wanted. Together the keyed post is: one read by id (found: compare and answer), else the checks, one insert
whose `stored` is exact. I did not measure the read by id: it is a key probe on an existing index (inferred cheaper than
the snapshot, which reads the head and the actors), and it should be measured on each store before it is built, as for
every store change (memory, "Store changes: every store, measured").

**Tests.**

- `coordtest`, `Inbox` group: extend `testInsertIsIdempotentOnTheMessageID` (`domain/coordtest/suite.go:620`): the first
  insert is `stored`, the repeat is not and answers the same seq; another session's same id is stored.
- The race, `coordtest` and the use case: many goroutines insert one id; exactly one `stored`; every seq equal. At the use
  case, concurrent keyed posts of one key: one unmarked, the rest `Repeated`; concurrent posts of one key with two
  bodies: the loser of the body is `conflict.idempotency_key` every run, under `-race`. It must not sleep
  (`TestTestsNeverSleep`): the two-body race is driven by a store hook that holds the first insert, as the faults
  decorators do, not by timing.
- Postgres: the plan test and the probes that name `insert_message` (`store/postgres/export_test.go:93`,
  `youngplan_probe_test.go:322`, `youngplan_measure_test.go:553`) run again, and the keyed post's measurement is
  re-run against the table above.
- `TestKeyedStoreGate` (`tests/scenarios/scenario_keyed_store_gate_test.go`) states that the keyed post rests on the
  store's idempotent insert; it gains `stored`.

**Size: M, a store change on every store** (the row's own size). Mechanical in the callers, real in Postgres.

## Row 5: one rule for every keyed route

**What is wrong (read).** A post under a key refuses a different body: `conflict.idempotency_key`
(`usecase/post_message.go:339`). The artifacts and memory routes replay a key regardless of content.

- **Artifacts.** `routeWrite` (`module/artifacts/routes.go:232`) passes the header as `Write.CallID`. `Module.Write`
  (`module/artifacts/ops.go:340`) answers a call id it has written, "before any other check", with the stored version
  and `Replayed`, whatever the new body, content or `if_version` says. The version row keeps what is needed to compare:
  `Ref`, `Bytes`, `Mime`, `Patch`, `Deleted` (`module/artifacts/types.go:104`).
- **Memory.** `routeWrite` and the delete route (`module/memory/routes.go:145,163`) pass the key as the call id. The
  store records `(app, session, by, call_id) -> result` and answers the first result on a repeat
  (`module/memory/store/sqlite/store.go:89,105`; the memory store's `calls` map, line 85; Postgres's `memory_call`).
  The record holds the result and the time only, not the request. A repeat under the same key against another note key
  answers the first note's result.

A second thing read in the artifacts path: a write that changes nothing stores no version and so records no call id
(`Written{Unchanged: true}`, `module/artifacts/ops.go:510`), so its retry, arriving after another writer changed the
artifact, is a new write. This is the same kind of hole, not a content comparison; named so it is a choice.

**Who sees it.** An app's service or a participant using the module routes with a key: a second, different write under
a reused key is told it succeeded and stores nothing (a silent loss rather than a refusal).

**The cure, two shapes by module.**

- **Artifacts: a module change, no store change.** At `ops.go:340`, when a version is found by call id, compare it with
  the request: the instance is the same by construction (the call id is looked up on one instance), so compare `Deleted`
  with `wr.Delete`; for a patch, `compactJSON(wr.Patch)` with `v.Patch`; for a whole write, the mime and the content
  (bytes length from the row first, the blob read only when the lengths agree). A difference is
  `domain.ErrIdempotencyKey()`. `if_version` is still ignored on a replay. Whether the rule applies to the agent tool's
  replay (a retried step, same arguments by construction, inferred) as well as to the route is a choice: applying it to
  both costs a blob read per replayed tool call.
- **Memory: a store change on its own store.** The recorded call has no request to compare. `module/memory.Call`
  (`module/memory/store.go:97`) gains `Digest string` (a hash of the operation, the ref, the description and the text,
  computed by `Module.Write` and `Module.Delete`), `memory_call` gains a `digest` column in its `CREATE TABLE`
  (SQLite, Postgres) and the memory store keeps it beside the result; a recorded call with another digest returns
  `domain.ErrIdempotencyKey()` instead of the result. The module store's contract suite (`module/memory/storetest`) gains
  the case on all three stores.
  - A weaker shape needing no store change: compare the request with the note row (`Note.CallID`, `Text`,
    `Description` are on the row). It only works while the note is unchanged since: once another call overwrote it, the
    key's request cannot be told, and a delete leaves no row. Inferred; not recommended.

**Tests.** Artifacts: a route write repeated with another content, another patch, another mime, and a delete after a
write, each `conflict.idempotency_key`; the same body is still `Replayed` (the existing `testCallID`,
`module/artifacts/storetest/suite.go:294`, stays as it is: the store's own idempotency does not change). Memory:
`module/memory/storetest` on every store: same digest answers the result, another is refused; a repeat against another
note key is refused; `module/memory/idempotency_key_test.go` extended with the route case.

**Size: S for artifacts (module only), M for memory (its store on three stores plus the column).**

## Order

1. **Row 4 and the read of rows 2 and 3 as one change to the kernel's inbox** (`InsertMessage`'s `stored`, `MessageByID`):
   one store change, one measurement, one set of plan tests; then rows 2 and 3 in the use case as one pull request after
   it. M for the store change, M for the use case. Doing the use-case rows before the store is not possible (no read),
   and doing row 4 alone leaves rows 2 and 3 open.
2. **Row 5, artifacts** is independent and needs no store change: S, in any order, and the one row that could go first
   if the freeze allows module code.
3. **Row 5, memory** is a change to the memory module's own store: M, independent of the others, can go with row 4's
   freeze lift or after.
4. **Row 1** is a catalog-plane change: M, independent of the kernel's inbox, can go in parallel (a separate pull
   request, a separate suite).

Each is its own pull request, as K-30's steps were.

## Questions for the coordinator (one decision each)

1. **A publish that mints nothing and its key (row 1).** The key lives on a revision; a draft that moves labels or
   ingresses only mints none, so its retry stays `not_found.draft`. Options: accept it (rare, and the labels and
   ingresses it wrote are idempotent to repeat by hand), or add a small `catalog_publish_key` table written for every
   keyed publish. Recommend: accept it, and say so in the row. The table adds a retention question the column does not
   have.
2. **A new store read or a changed insert for rows 2 and 3.** The cure needs `Inbox.MessageByID`; CLAUDE.md says a
   feature does not get a method on `CoordinationStore`, and this is a generic read of the inbox by its key, not a
   feature's. It takes `CoordinationStore` from 43 methods to 44, and CLAUDE.md's count line is the owner's to change
   (as it was for `TallySessions`). Recommend: add it to `Inbox`, with the contract cases above. The alternative (leave rows 2 and 3 as
   refusals) is an honest choice if the count of such retries is small; I have no count.
3. **`InsertMessage`'s signature (row 4).** Change it to `(seq, stored, err)` (252 call sites, mechanical), or add a
   second method and keep the first. Recommend: change it, as "no legacy aliases" says; a second method would keep both
   forever.
4. **Does the freeze cover the catalog plane and the modules' own stores?** Row 1 is a catalog store change, and rows 5
   (memory) a module store change; artifacts is in neither. If the freeze is the kernel's only, rows 1 and 5 can start
   now. Your call; I read the freeze as every store.
5. **Artifacts: compare on the agent tool's replay too (row 5)?** Recommend: the route only, since a retried step's
   arguments are the same by construction (inferred), and the blob read per replay is then not paid.
6. **A hidden side effect of a repeat (row 3).** The inbox refusal's record and event, and the unpark, are written
   before the insert finds the stored message. The row-2-and-3 change removes it for keyed posts; an unkeyed post
   retried is a new message by definition. Confirm that a keyed repeat writing nothing is the rule, so the tests above
   assert the ledger is unchanged.
7. **Archived sessions (row 2).** A keyed repeat to an archived session stays `conflict.session_archived`. Confirm, or
   ask for a read of the archive file (a different cost, not planned here).

## The coordinator's rulings (2026-11-19)

1. Accepted: a publish that mints no revision keeps no key, and its retry stays `not_found.draft`.
2. and 3. Decided when the store freeze ends, with a preference. If `InsertMessage` returning `(seq, stored)` (a
   repeat answers the stored row's seq, with stored false) can answer rows 2 and 3 too, there is no 44th method. That
   needs the order of the closed and archived refusals checked against the key lookup. `Inbox.MessageByID` only if it
   cannot, and then with the owner's yes for CLAUDE.md's count.
4. The freeze covers every store: the kernel's, the catalog's, the directory's, the secret plane's and every module's.
   Rows 1 to 4 and row 5's memory half wait for it to end.
5. The artifacts comparison is the route's only; the agent tool's replay is unchanged. Built 2026-11-19 (module code
   only): a retried call id whose request differs from the stored version is refused `conflict.idempotency_key`.
   The request's delete flag, mime, patch (compacted) and whole content are compared with the version's, the content
   by reading the stored blob, since a version keeps no digest. `module/artifacts/idempotency_key_test.go` holds it.
6. As recommended: a keyed repeat writes nothing (no refusal record, no unpark); its tests, when built, assert the ledger is
   unchanged.
7. As recommended: a keyed repeat to an archived session stays `conflict.session_archived`.
