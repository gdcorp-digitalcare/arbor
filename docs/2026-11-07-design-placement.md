# Placement: the partition as the tenant and the unit of scale

**Design · built 2026-11-07 · written by the owner with Claude sessions.**

Written 2026-11-07 with the owner, after the question "could the partition serve as
the means of partitioning the database, and the session id for sharding?". The answer
is yes, and the two questions people ask of a runtime before they adopt it, "how do you
keep my tenants apart" and "what happens when one database is not enough", have one
answer in Arbor: the partition. This document records the strategy, what the kernel's
store abstraction must guarantee so that a sharded or a per-tenant store can be written
later as one more implementation, and the test that proves the abstraction honest
before any such store exists. Nothing here is built; §5 says what to do now and what
waits. Where this document and the code disagree, the code wins.

## 1. What is already true

- **The partition is already a tenancy boundary.** A bundle declares how a session's
  partition is chosen (`session.partition: {by, mode, from}`); the value is pinned on
  the session row; a token's `partition` claim binds its holder to one partition and
  `Identity.StandsIn` is the one rule that refuses the rest; the memory module scopes
  notes to a partition; schedules fire into one; admission under `one` and `once` is
  judged per partition; the successor links two sessions of one partition.
- **Session ids are the node's.** `CreateSession` mints them (`IDs.NewID()`); a caller
  never supplies one. The caller chooses the partition value, never the id.
- **A step's commit is one session's.** The commit touches the inbox, the step, the
  ledger, the outbox and the actor rows of one session, and a message names its
  session. Three operations cross sessions, and each stays inside one partition:
  admission, the successor link, partition memory.
- **The pump is correct without a notice.** It polls on an interval; a work notice is
  a hint, and the memory store models lost notices (`DropWorkNotices`). A notice that
  cannot cross databases costs latency, not correctness.
- **Of the kernel store's 42 methods, the ones that name no session in their
  arguments are the per-store loops**: `Sweep`, `ClaimDue`, `WatchWork`,
  `WatchEvict`, `ListPartitions` (per app). Everything else can be routed by what it
  is handed, once every id the kernel mints carries the placement (the build found
  twelve methods keyed by an actor's, a binding's or a lifecycle call's id alone; §7).

## 2. The strategy

**One key places everything, and one function chooses it.** A session's placement
key comes from the placer, a pure function of stored facts: `Place(app, partition) →
placement`, with the session itself as the spreading key where the app declares no
partition. The placer is the deployment's, chosen at boot (`arbor.WithPlacer`; the
default hashes the app and the partition; a deployment may place by app, so every app
is a tenant, or by a table of its own) and fixed from then on, because its answer is
written into every row and into the session id. It reads the app and the partition
only, never the session (which does not exist when the key is chosen, and whose id is
minted from it) and never the caller's identity (a schedule's firing and a customer's
post into the same partition must land in the same place, and the firing runs as the
service; caller facts enter through the partition, `partition.from: identity`, and
nowhere else). Every row the kernel and the modules write for a session carries the
key, so the compound key of a row is `(placement, session, …)`: the placer's answer for
routing, the session for everything inside a handle. A partition's sessions therefore sit together, which is what keeps admission, the
successor and partition memory inside one database, and a tenant's data in one place
to meter, cap, export and erase.

**Tenancy and scale are the same mechanism at different grain.** The placer answers
"which tenant"; the store's placement table answers "which database" (a key or a range
of keys to a handle; data in the catalog, not code; one handle by default). A store
that routes by the key to one of several handles gives both:

- *a database per customer*: an app, or a partition of an app, placed on its own
  handle;
- *horizontal scale*: the key space split across handles by hash.

Moving a tenant is moving its rows and changing the table, offline, as the clone is;
a hot tenant is a hot handle and a partition cannot be split, which every tenant-keyed
system accepts (the tenant key of Citus, the partition key of DynamoDB).

**The id carries the key.** A session id is minted with its placement key as a prefix,
so a request that names only a session routes with no lookup. The key is a hash, not a
handle, so a placement can change without the id changing.

**The catalog and the directory stay central.** They are planes beside the kernel with
no transaction shared with it (CLAUDE.md), and a fleet reads them whole; they are not
placed. The modules' stores follow the kernel's placement (each row carries the key)
or stay central where their rows are an app's (the evals cases, the schedules' runs).

## 3. What the abstraction must guarantee

These are the conditions a routing store needs, each pinned by a test so that no later
change breaks them unnoticed:

1. **Every method of the kernel's store, the catalog's, the directory's and each
   module's store either names its placement in its arguments (a session id, a
   message, a commit, an app and partition) or is a per-handle loop.** The list of
   loops is written down and pinned (as `internal/boundaries` pins the import rules).
   A new method that is neither does not build.
2. **No kernel operation joins two sessions of different placement keys.** The three
   cross-session operations stay inside a partition; a test asserts that a fork, an
   import and a successor keep their placement key.
3. **The commit procedure's arguments carry the key**, so a shard-local procedure
   (Citus) or a routed call (the application router) needs no lookup.
   Every id the kernel mints for a session (the session's, its actors', its
   bindings') carries the placement, so every method's arguments do.
4. **Lifecycle-call rows are placed with their session**, and their id is routable
   (the key in the id, or the session beside the id in the call).
5. **The per-handle loops are correct when run once per handle**: the sweep, the
   due-claim scan and the watches hold no cross-handle state; a node runs one of each
   per handle it serves.
6. **Reads that span placements are scatter and merge at the use case**, never a
   join: the session listing, stats by app, the partition listing, the admin session get.
7. **A handle that cannot be reached answers every call `unavailable` and retryable**,
   its watches included, on the memory, SQLite and Postgres stores alike (`coordtest`
   RunDown, run on `store/routed` too, which passes a handle's error through), so a
   router's caller retries an outage of one handle and never reads it as a bug.

## 4. The honesty test

A routing store over two memory stores, `store/routed` (or a decorator in the root as
the chaos store is), keyed by the placement key, run against the whole contract suite
(`coordtest`, the modules' `storetest`s) and the runtime's fault tests. It needs no
infrastructure, runs in the unit suite, and is the only proof that the abstraction
supports a second implementation. It is also the first implementation: a production
router over N Postgres stores is the same code with handles that are pools. This is
how the repository keeps every abstraction honest (CLAUDE.md "Contract tests"), and it
is what the owner asked for: "at least one implementation for test purposes, to ensure
that the abstraction is honest".

## 5. What to do now, and what waits

Now, as one small program after the second defect pass (`docs/2026-11-07-plan-defects.md`)
and before Agent2Agent, because it is nearly free before launch and a migration after:

- **S1. The placer and the placement key on every row.** `domain.Placer` (the
  function above; `arbor.WithPlacer`, the default `domain.PlaceByApp`, a function,
  never a variable); `Session.Placement` and the id's prefix (§6); a `placement` column on every kernel table and every module table that
  holds a session's rows, derived from the session id by the store (a generated
  column) in every store's `CREATE`. No read uses it yet.
- **S2. The pins of §3.** The routable-or-loop test over every store interface with
  the written list of loops; the placement test over fork, import and successor; the
  procedure's arguments.
- **S3. The honesty test of §4**: `store/routed`, a `domain.CoordinationStore` over
  a map of placements to stores and a default, routing every call by the placement
  its arguments carry (a session's, an actor's or a binding's id prefix; a message's
  or a commit's session; a lifecycle call's session beside its row id), the
  per-handle loops fanned out and merged (`Sweep`, `ClaimDue`, `WatchWork`,
  `WatchEvict`, `ListPartitions`); run under `coordtest` over two memory stores with
  the suite's sessions placed on both (the suite mints its session ids through a
  placer so that a partition's sessions share a handle and apps spread), and under
  the runtime's fault tests. Found gaps are rows in `docs/tasks.md`.

Later, when a customer or a load test asks: the placement table in the catalog and the
Postgres router (or Citus with the tables distributed by `placement`, the notice on
the ephemeral store, the partition lock a row lock); the scatter reads; moving a
tenant. Beside it, the partition's other tenancy rows already in the backlog become one
story: caps wider than a session (per partition), erase by partition
(`DeletePartition`), stats by partition, the operator reads narrowed to the claim.

Not now: a load test must come before any router is built (`docs/tasks.md`,
Deployment), because one primary at the commit procedure's ceiling (about 10,000
commits a second) is a very large fleet of agents that commit a few steps a minute
between model calls, and the first pressure is more likely a customer who wants their
own database than a primary that is full.

## 6. Decided (2026-11-07, with the owner) and open

- **The name is placement**: the key, the column, the placer.
- **The default placer places by app** (`domain.PlaceByApp`): the placement is the
  app's name, so every app is a tenant from the start and the key is readable. A
  hashing placer that spreads an app's partitions is a later option; it is a function.
- **The default placement is the local database**: one handle, no table. The routed
  store and the placement table come with the first customer or the load test.
- **Every id the kernel mints for a session carries its placement as a prefix**:
  `<placement>.<uuid>` for the session, its actors and its bindings
  (`domain.PlacedID(placement, raw)`, `domain.PlacementOf(id)`; a placement matches
  `^[a-z0-9][a-z0-9_-]{0,63}$`, so the first dot splits it; an id with no dot is
  placed on the default). Because every kernel row names its session, every row's
  placement derives from an id it holds: the stores fill the `placement` column
  themselves (a generated column in Postgres and SQLite, nothing in memory), and no
  procedure argument and no domain struct changes for it. §3.3 is met by the ids.
- **An import is re-placed** on the importing node: its sessions get ids of the
  node's placer (the import already rewrites ids it must), and the archive keeps the
  origin's placement in the session row for the record (format 13).
- **The module stores**: the memory, artifacts and outbound rows that belong to a
  session carry the column the same way; the schedules' and the evals' rows are an
  app's and stay central (§2). Routing the module stores is a row of its own after
  S3; S3 routes the kernel's store.

Open: the hashing placer's exact function when it is wanted; the placement table's
shape in the catalog; whether the router's per-handle loops run in one node or one
node per handle.

## 7. Built (2026-11-07)

S1 to S4 built the same day by one Opus agent (about 950k tokens, three gates, each
the whole integration suite under race), reviewed and merged by the main session.

- **S1**: `domain.Placer`, `domain.PlaceByApp` (folds an app name into the pattern),
  `domain.PlacedID`, `domain.PlacementOf`, `domain.PlacedIDs` (an `IDGen` minting at a
  session's placement); `Session.Placement` derived from the id, never written; a
  session placed before its id is minted (`arbor.WithPlacer`; the root and `arbortest`
  wire `PlaceByApp`); a fork keeps its origin's placement, a successor its
  predecessor's (`domain.PlacedWith` refuses a fork's or a successor's id placed
  apart, `req.invalid.params`), an import is re-placed; a generated `placement`
  column on every kernel table that names a session or an actor and on the memory,
  artifacts and outbound modules' tables; archive format 13.
- **S2**: `internal/boundaries` `TestEveryStoreMethodIsRoutedLoopedOrLocated`
  classifies every method of the kernel's, the catalog's, the directory's and each
  module's store as routed, loop or central, fails on one in no class and on a stale
  name; coordtest pins the session row's, the actors', the bindings', the commit's
  rows' and the lifecycle calls' placement (`ActorsAndBindingsCarryTheirSessionsPlacement`,
  `MisplacedActorsAndBindingsAreRefused`); `usecase/placement_test.go` pins create,
  fork, successor and import; SQLite and Postgres pin that every row naming a session
  carries it and that the SQL expression equals `PlacementOf`. §3.5 and §3.6 are
  statements on that test, not tests yet.
- **S3**: `store/routed`, a `domain.CoordinationStore` over a default and a map of
  placements to stores, importing only `domain`, holding no state of its own: every
  call routed by the placement of the id it is handed, the loops fanned out and merged
  (`Sweep` summed, `ClaimDue` rotating and splitting its limit, the watches merged,
  the partition, session and owed-call listings merged). Under the whole `coordtest`
  suite over two memory stores (14 scenarios on both handles, 157 on one, 17 on the
  default; a test asserts no session on the wrong handle) and under the claim, commit,
  poll and sweep runtime fault tests; the whole runtime package also passed with the
  router under every harness.
- **S4**, what the honesty test found and the fix: twelve methods were keyed by an
  actor's id, a binding's id or a lifecycle call's row id alone (`GetAgent`, `PeekDue`,
  `TerminateSubtree`, `KillSubtree`, `ClaimAgent`, `RenewLeases`, `ReleaseLease`,
  `CommitStep`, `LoadSteps`, `MarkDelivered`, `DeferLifecycleCall`, `AckLifecycleCall`),
  and the first router had to learn which handle held each actor and binding: a lookup
  table in disguise. So actor and binding ids are minted placed too (the roots at
  creation, an instance, a spawned child and a subscription in the script host and the
  loop, a fork's and an import's new ids; a derived binding id is led by its agent,
  `<root>:stream`, `<child>:spawn`), every store refuses an actor or a binding placed
  apart from its session (`domain.PlacedIn`), the lifecycle-call methods take their
  session beside the row id, and the router's learned maps are gone.

**The partition's erasing mark (2026-11-21, the store branch).** `Sessions.MarkPartitionErasing(app,
partition, until)` is a partition's call, not a session's, and the router holds no placer, so it is a
loop: `store/routed` sends it to every handle (the one the partition's opens reach refuses them; a handle
that holds a mark for a partition it has no sessions of costs one row). `CreateSession` reads it by its key
in the write that stores the session (§3's atomicity), so an erase that marked a partition and listed
it finds every session that will ever exist there until the mark ends.

Found and left as rows in `docs/tasks.md`: ledger positions, the owed-call order and
`ClaimDue`'s priority hold within a handle only; `ledger_origin` (keyed by a fork's
position) and `ledger_blob` (content-addressed, shared) carry no placement; a memory
note or an artifact scoped to an app or a partition gets placement "" until the module
stores are routed (the placer would have to reach the module store); external-id
uniqueness per app holds while one app is one placement (`PlaceByApp`; a hashing
placer would need it per placement); a fork onto another app's definition keeps the
origin's placement; the session views show no `placement` yet; the module stores are
not routed; the operator listing's cursor must be keyset with a stable tiebreaker
before a router merges pages.

