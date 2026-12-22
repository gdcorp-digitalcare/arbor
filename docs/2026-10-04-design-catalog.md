# The catalog and the store interfaces: step 5 of the refactor

**Design · built · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The Gateway in the kernel's store counts is a
> root's stream (`StreamBacklog`), and the configuration's `gateway` container and the
> default settings' gateways are gone. The design that removed it is
> `docs/2026-11-06-design-exposure.md`: the session declaration (`bundle({ session: { roles,
> partition, exposed } })`) says how an app's sessions are made and which roots the
> outside reaches, each root's `.participants` is its gate, and the ingress carries the
> protocol and the outbound target. `docs/model.md` is the system as it is; the text
> below is the record as built.

> **Draft, 2026-10-05.** The last step of reshaping the code to
> `docs/core-model.md`. Steps 1 to 4 are built (the kernel, resource modules, the
> agent as an implementation, access). This step draws the line between
> definition and execution in the code, and cuts the kernel's store into the
> interfaces the model names. Sections marked **Decide** need the owner's call.

## 1. Where we are

The kernel's store interface, `CoordinationStore`, has 65 methods today, down
from 73. Notes and artifacts left with their modules. What remains falls on the
lines the model draws:

| Side | Methods | What |
|---|---|---|
| Kernel | 35 | sessions 7, actors 6, participants 3, inbox 2, bindings and the Gateway 4, claims 6, steps 3, ledger reads 4 |
| Catalog | 24 | builds, releases and revisions 9, legacy bundles 3, pointers 3, settings 2, prompts 7 |
| Directory | 6 | identities and invites |

Three things are still wrong:

- **Consumers take the whole interface.** A use case that needs two methods holds
  all 65.
- **The engine reads the catalog while it runs.** The handler runtime loads a
  bundle's code by app and version through the kernel's store.
- **`domain` still holds things that are not the model:** a provider wire codec,
  the settings form's schema tree, a store implementation, an environment
  lookup, vendor URLs.

## 2. The design

**Ten interfaces.** Eight for the kernel, named for the model's constructs, and
one each for the catalog and the directory:

| Interface | Holds |
|---|---|
| `Sessions` | create, get, find, fork, terminate, partitions, caps |
| `Actors` | get, list, open a root instance, terminate or kill a subtree, sweep |
| `Participants` | join, leave, identify |
| `Inbox` | insert a message, peek what is due |
| `Bindings` | list bindings, the Gateway's backlog and delivery mark, the outbox read |
| `Claims` | claim, renew, release, and the work and evict notices |
| `Steps` | commit a step, load steps, append a kernel fact |
| `Ledger` | the session-wide read, the actor's own reader, steps since, kernel facts |
| `Catalog` | builds, releases, revisions, labels, ingresses, settings, prompts, spend |
| `Directory` | identities and invites |

One struct per technology still implements the kernel's eight. A union type
exists only at the composition root. Every consumer declares the one or two it
needs. The contract suite splits the same way, so a rule has one home.

**The catalog is a plane beside the kernel, with a store of its own.** It moves
to its own package with its own tables and the same pattern modules use: an
interface, three implementations, a contract suite, the node's database handle.
The kernel's store loses those 24 methods.

**The pinned definition is the kernel's only view of an app.** A session is
created from it and carries it:

- which app, release and revision, and the partition with its mode;
- the tree: root definitions, their kinds, instance rules, bindings to make;
- per definition: wake policy, lifetime, caps, what it may address;
- the roles and their grants, the modules used and their accepted declarations;
- a reference to the code: the build's digest.

The handler runtime resolves a behavior from that digest. A build is immutable
and content-addressed, so the runtime caches it; the lookup is the runtime's,
not the kernel's. Nothing in the kernel asks "what is the latest release".

**What goes.** The legacy bundle rows and the `BundleVersion` field; the v1
`audiences` and `grants` fallback for an app with no settings; the price sheet
and fleet tunables kept in the ephemeral store as if they were rebuildable (they
are configuration and move to the catalog).

**`domain` keeps the model.** Entities, rules and the ten interfaces. The
provider wire codec moves to the model packages, the settings form tree and the
requirement checks to the catalog, the environment lookup to the root, vendor
URLs to the model gateway.

## 3. Parts

| Part | What |
|---|---|
| 5a | The ten interfaces; every consumer narrowed; the contract suite split by interface. Mechanical, no behavior change. |
| 5b | The catalog package and its store; the pinned definition made whole; the handler runtime resolving code by digest; legacy bundle rows and the v1 fallback removed. |
| 5c | The directory to the edge's side: its own interface, used only by authentication and the operator routes. |
| 5d | `domain` reduced to the model: the moves listed above. |
| 5e | Deleting a session: a kernel operation that removes a closed session's rows and calls each module's `SessionDeleted`. Nothing deletes a session today. |

## 4. Decide

1. **Deleting versus archiving a closed session.** 5e can delete outright, or
   move a closed session's ledger to cold storage first and delete after. I
   recommend deletion now, behind an operator action and a retention setting,
   with archiving as a later module of the catalog's kind: it is a policy, not a
   kernel rule.
2. **Whether the catalog's store may live in another database than the
   kernel's.** The design allows it and nothing requires it. I recommend one
   database until there is a reason, and no code that assumes they are the same
   transaction.

## 5. Status

**5a (built 2026-10-04).** The ten interfaces are in `domain/coordination.go`
(`Directory` in `domain/managed.go`): `Sessions` 7 methods (create, get, fork,
find, partitions, caps, terminate), `Actors` 6 (list, get, ensure a root
instance, terminate and kill a subtree, sweep), `Participants` 3, `Inbox` 2,
`Bindings` 4 (list, the Gateway's backlog and delivery mark, the outbox
read), `Claims` 6 (claim one, claim due, renew, release, the work and evict
watches), `Steps` 3 (commit, append events, load steps), `Ledger` 4 (ledger
since, ledger events, steps since, the actor's own ledger), `Catalog` 24
(builds, releases, revisions 9; legacy bundles 3; pointers 3; settings 2;
prompts 7, the embedded `Prompts`), `Directory` 6 (what was `Identities`).
`CoordinationStore` is their union, named in a field or parameter only by
the root package, the stores, `domain/coordtest` and `arbortest`
(`internal/boundaries` `TestCoordinationStoreOnlyAtTheRoot`).

Every consumer takes the interfaces it uses: a use case's `Coord` is the
named interface, or an inline composition of the ones it reads; the runtime
takes `runtime.Store` (all of the kernel but `Participants`); the edge's
`Deps.Coord` only builds its default `Tail`, `Callers` and `ReadOutbox`. The
loop, the script host, `auth` and the artifacts module already held
method-level interfaces of their own and keep them.

The contract suite is split by interface: `coordtest.Group[S]` (the
interface's name and its scenarios), one per interface (`SessionsGroup()` …
`DirectoryGroup()`), run by `coordtest.Run` on a store as
`<Interface>/<Scenario>`. The catalog's and the directory's groups run on a
bare `domain.Catalog` and `domain.Directory`; a kernel group runs on its
interface plus what its scenarios set up and observe with (a session is
created, an actor claimed, a step committed, the effect read), which for
`Sessions` and `Bindings` is the whole kernel. The memory store's tests run
every group on a value holding only its group's type, which proves it.
Scenarios per interface: Sessions 13, Actors 10, Participants 5, Inbox 3,
Bindings 18, Claims 12, Steps 34, Ledger 11, Catalog 14, Directory 3 (123,
as before).

Deviations and findings: `domain.Identities` is renamed `Directory`; three
use cases held a `Coord` they never read (`GetExchange`, `ReadLogs`,
`ListParticipants`) and lost it; no method fit nowhere, but four sit where
they are least wrong (`PutBundle`, which only fixtures call and 5b removes;
`SetCaps` in `Sessions`, though it also sets an actor's caps;
`TerminateSession` in `Sessions`, though it is a cascade over actors;
`AppendEvents` in `Steps`, though it is a fact written outside any step). The loop reaches `GetSession` and `ActorLedger` by type
assertions on its `Agents` and `Steps` (unchanged here; its declared
interfaces understate what it reads).

**5b and 5c (built 2026-10-04).** The catalog and the directory are planes
beside the kernel, each with a store of its own; `domain.CoordinationStore`
is the union of the kernel's eight interfaces only, 35 methods.

*The catalog* (`catalog/`): the record types (`Build`, `Release`,
`Revision`, `Label`, `Source`, `PriceSheet`), `DefaultSettings`, and
`catalog.Store` = `Builds` 3, `Releases` 3, `Revisions` 3, `Labels` (was
`Pointers` 3 until docs/2026-10-05-design-rollout.md §4),
`Settings` 2 (3 since 2026-10-10: three documents per app, `PutAppSettingsDoc`,
`GetAppSettingsDoc` and the merged `GetAppSettings`, `docs/2026-10-10-design-application.md` §5),
`Prompts` 7, `Config` 5 (the price sheet and the tunables,
which left the ephemeral store). Stores: `catalog/store/memory` (models a
done context, `Unavailable`, `FailNext(op)`, `FailWhen(func(op) error)`),
`catalog/store/sqlite` and `catalog/store/postgres` on the node's handle
(`DB()`, `Pool()`), tables `catalog_build`, `_release`, `_revision`,
`_label` (was `_pointer`), `_settings`, `_prompt`, `_prompt_tag`, `_price_sheet`,
`_tunable`, embedded idempotent migrations (Postgres under an advisory
lock; no procedures: revision numbering in Go transactions under per-app
advisory locks). A release is not numbered: since 2026-10-10 it is a semver
version the publisher carries (`1.2.0`, `0.1.0-dev.17`), stored as given
(`catalog_release.version` and `catalog_revision.release_version` are text),
refused when it is not semver and, under a version the app has, with
`conflict.version_taken`; the build use case checks the version and contract
rules before (docs/model.md §5.1 "Release versions",
docs/2026-10-10-design-application.md §4), and `catalog_build.contract` keeps each
build's contract hash. The suite is `catalog/catalogtest` (19 scenarios per store, 3 fault
scenarios on memory, the tunables suite through `catalog.Tunables`, and
`Publish` for fixtures). `catalog.CodeOf` is the engine's view of it;
`catalog.Tunables` the node's tunables. The root places the stores beside
the kernel's (`planes.go`: `CatalogStore`, `DirectoryStore`; `WithCatalog`,
`WithDirectory`). The record types and the settings tree stay in `domain`
where the pinned definition and the rules use them (`AppSettings`, prompt
records, `PromptSource`): moving them is 5d.

> **Note, 2026-10-25** (`docs/2026-10-23-design-overlay.md`, built O1 to O5). The settings
> documents are one key space: `domain.AppSettings` is the configuration whose
> leaves are flat keys (`app.budget.session_micros`, `actor.support.model.model`,
> `prompt.support`, `tool.lookup.description`, `role.customer`), its containers
> singular and keyed by name (`app`, `gateway`, `role`, `model`, `actor`, `prompt`,
> `tool`, `var`, `schedule`, `capability`, `http`), so the three documents, the
> draft, an overlay, the schema (`SettingsSchema`'s paths) and the review
> (`DiffConfiguration`, by key) speak the same names. The draft stays the whole
> proposed document; `PATCH /v1/admin/apps/{app}/draft {overlay, note?}`
> (`usecase.PatchDraft`) merges a patch of keys into it, which `arbor settings set`
> and an evals promote use. A prompt's value is a store or file pointer or inline
> `{text}`, resolved at a session's creation. `PromptSource` and the service source
> are gone; the store's records stay in `catalog/prompts.go`.

*The directory* (`directory/`): everything of the old `domain/managed.go`
but `CoarseScopes` (domain's), `directory.Store` (the six methods) and
`directory.Reader` (`GetIdentity`). It is a top-level package, not under
`auth/`: `auth` may import `domain` and `directory`, and the directory's
stores do not belong in the token code. Stores `directory/store/memory`
(done context, `Unavailable`, `FailNext`), `sqlite`, `postgres`, tables
`directory_identity`, `directory_invite`; suite `directory/directorytest`
(5 scenarios, 3 fault scenarios). Read only by `auth.Users`, the
delegation authenticator's subject lookup (`auth.Subjects.Identities`), the
identity use cases and `arbor admin bootstrap`.

*The secret plane* (`secrets/`, a third plane, built 2026-11-10,
`docs/configuration-model.md` §10 "C3"; `docs/model.md` §5.6): `secrets.Store`
(`Get`, `List`, `Write` as a compare-and-set, `Delete`, `DeleteUnder`) over
`secret_record` on the node's handle, `secrets/store/memory|sqlite|postgres`,
the suite `secrets/storetest` (10 scenarios, 2 fault scenarios; the in-memory
store and Postgres are `secrets.Watcher`s). Read by the plane's use cases, the
node's resolver chain and the envelope cipher's keys; no code assumes a write
of it shares a transaction with a kernel or catalog write.

*An existing database* opens. The kernel's migration drops the legacy
`bundle` view (only a view), renames `session.bundle_version` to
`release_version`, adds `session.build` and `session.manifest`, and drops
the old catalog and directory procedures; it leaves their tables alone.
The catalog's and the directory's stores adopt them when they open:
`build`, `release`, `revision`, `bundle_pointer`, `app_settings`, `prompt`,
`prompt_tag`, `identity`, `invite` are renamed to their `catalog_` or
`directory_` names (when the new name does not exist yet), so catalog data
and identities survive; a clear-code invite table is dropped as before. A
pre-stage-i `bundle` table is left as it is, unread. A session created
before has no build or tree pinned and cannot run its code (not_found.build).

*The pinned definition* is `domain.Definition`, embedded in `Session` (so
`s.App`, `s.Revision`, `s.Params` read as before) and stored on the
session row:

| Field | What |
|---|---|
| `App`, `Release`, `Revision`, `Partition` | the app, its release (a semver version, since 2026-10-10), the revision (rN), the partition; the kernel stamps app, revision and partition |
| `PartitionMode` | the partition's mode the release declares (`many`, `one`, `once`; since 2026-10-11): the store refuses an open the mode does not allow (`domain.PartitionRefusal`) without reading the manifest |
| `Build` | the build's digest: the reference to the code |
| `Manifest` | the tree as the release declares it: roots, kinds, instanced roots and their instance rules, every definition with its modules (wake policy, lifetime, wiretap, subagents, tools), the roles; `domain.ManifestOf` parses it |
| `Params` | `SessionParams`: vars, inputs, the model configuration as resolved per definition, lifetimes, imports, guardrails and tool signatures, budget, ranger, loop, pinned prompts, the roles' admission, the modules used with their accepted declarations and the roles' module grants; new here: the artifact limits, and for instanced roots their exposure and the roots' caps; a fork's mark |

The grants and caps a session holds stay the session row's (`Grants`,
`Caps`, `Agent.Caps`), resolved from the definition at creation and changed
by the kernel after. The bindings a definition makes are made at creation
(`CreateSession`'s bindings) or, for an instance, from the pinned tree.

*Code by digest.* The script host's behavior resolves `Session.Build`
through `domain.CodeSource` (`catalog.CodeOf`), keeps up to 64 loaded
builds per node (compiled programs stay cached by hash), and never asks for
a release. The loop's `Definitions` is `loop.PinnedDefinitions`: a
template's definition from the session's tree, parsed once per build.

*Audit: catalog reads left in the engine.* `runtime/`, `loop/` and
`script/` import nothing of the catalog (`internal/boundaries`); the one
read while a session runs is the script host's code lookup by digest. The
kernel-side use cases (`GetSession`, the participant use cases, `Roots`
and opening an instance, posting, ledger and outbox reads) read the
session's definition and nothing else (`sessionManifest` is
`domain.ManifestOf`; an instance's exposure and caps come from the pinned
params, where `OpenRoot` read the revision before). Catalog reads that
remain, all outside a running session: `CreateSession` (the ingress and labels, revision,
release, build, store prompts); the edge's app-scoped caller for a module
route (`Callers.Apps`: the latest release's declaration); the artifacts
module's app-scoped routes outside a session (the app's current settings'
limits; inside a session it reads the pinned limits); the operator's
catalog routes. The node also reads the catalog's `Config` on its own
clock (the tunables every `ReflectInterval`, the price sheet every 30s):
fleet configuration, nothing about an app. Proof:
`TestTheEngineRunsOnThePinnedDefinitionAndCodeByDigest` (root) runs an
agent's turns, a spawn from a template, the child's turn and its report
with a catalog that refuses every call but `GetBuild` after creation.

*Where a catalog write and a kernel write shared a transaction:* nowhere.
Session creation reads the catalog and then writes the kernel once
(`CreateSession`), so a retry reads again; publishing a revision and
moving a pointer were catalog-only; `PutBundle` wrote catalog rows only.
The one coupling was a read inside a kernel write path: opening a root
instance read the revision's settings; it now reads the pinned params.

*Removed.* From the kernel store: 30 methods (the 24 of `Catalog`, the 6
of `Directory`); their tables from the kernel schemas, nine Postgres
procedures (`put_app_settings`, `create_release`, `create_revision`,
`put_legacy_bundle`, `put_prompt`, `tag_prompt`, `put_invite`,
`redeem_invite`, `revoke_identity`), the legacy bundle view and the
stage-i bundle migration on both stores; `domain.Bundle`, `BundleOf`,
`Session.BundleVersion`, `domain.Catalog`, `domain.Directory`,
`domain.IdentityReader`, `domain.FleetTunables`, `TunablesKey`,
`PriceSheetKey`, `price.KVSource`, `price.PutSheet`; `CreateSession`'s v1
path (`planFromManifest`, `defaultSettings`) and `domain.RoleAdmits`'
fallback to the manifest's audiences. About 2,200 lines left the kernel's
stores, `domain` and `coordtest` (the catalog and directory packages are
about 6,600 lines with their suites). The v1 fallback's tests
(`TestCreateSession_V1FallbackPinsBaseAndDefaults`,
`TestCreateSession_V1PinsPromptsBesideParams`) are deleted; an app with no
settings now runs on `catalog.DefaultSettings` (employees only, no
gateways, no vars; the creator reads and ends the session and talks to the
entry), covered by `TestCreateSession_NoSettingsDefaultsToEmployees` and
`TestCreateSession_NoSettingsAndNoV1Audiences` as before. The
`bundle.version` facet is `bundle.release` (the same value: the release);
`bundle.revision` was already there. The wire keeps `bundle_version` on a
session (the release).

*The ephemeral store* holds nothing authoritative again (its doc comment
says so): the price sheet and the tunables are the catalog's. The one
remaining exception is a bundle's key-value scratch (`ctx.kv`, `KVKey`),
documented as ephemeral.

Deviations: the catalog's record types moved but `AppSettings` and the
prompt types stay in `domain` until 5d; the tunables and the price sheet
have no ephemeral cache in front (a node reads one small table every
`ReflectInterval` and the sheet every 30s, and keeps both in memory
between reads); the routes that name a version answer `not_found.bundle`
for a missing release or build as before; `Callers` and `ListApps` keep
the kernel and the catalog as two fields (`Coord`, `Apps`/`Catalog`), as do
`ListRevisions` and `GetRevision`. The usecase fixtures that relied on the
v1 manifest fields now put those fields as settings before their first
publish (`v1Settings`), and the care fixture names its entry; the test
assertions changed by the removal are listed in the report.

**No backwards compatibility (2026-10-04).** The owner's rule: Arbor is
pre-release, a changed schema or stored shape is created fresh, and an old
database is deleted, not migrated (CLAUDE.md "No backwards compatibility").
What 5b and the earlier parts kept "so an existing database still opens" is
gone; the paragraph *An existing database* above no longer holds.

- *Schemas* (kernel SQLite and Postgres, `catalog/store/*`,
  `directory/store/*`; the module stores had none) create what is absent and
  nothing else. Removed: the SQLite `addedColumns`/`renamedColumns`/
  `droppedColumns` lists and their helpers (every column is in its
  `CREATE`), the `upgrades` (the subscription table drop, the park and
  retry records moved out of agent state), the `session_subject` and
  `actor_ledger` backfills, the drops of `app_note`, `artifact_version` and
  the `bundle` view; `outbox_event` is keyed by `pos` (the `idx` column an
  earlier build keyed by is gone on SQLite, with the dead `UnpumpedOutbox`
  and `MarkPumped`). Postgres `001_schema.sql` is one `CREATE` per table
  (the `bundle_version` rename, every `ADD`/`DROP COLUMN`, the status-check
  swap, the park/retry `UPDATE`s, the outbox key swap, the subscription
  drops, the `actor_ledger` backfill block, the `bundle` view drop), and
  `002_procs.sql` drops no old signature, view or procedure (about 30
  `DROP`s). The catalog's and the directory's adoption of the kernel's old
  tables (renames, constraint renames, the clear-code invite drop) is gone,
  and `catalog_pointer.version` is `revision`. The build-source backfill
  went with them: `PutBuild` of a digest the app has returns it unchanged
  (`PublishedBundle.Backfilled` is gone). About 890 lines of store code
  went (160 written), and 2,200 lines of old-schema test data.
- *Tests deleted* (each proved an old database opens or an old shape is
  read): `TestOpensAFileFromBeforeTheCatalogMoved`,
  `TestMigratesAFileFromBeforePartitions`, `TestBackfillsTheSubjectIndex`,
  `TestBackfillsActorLedgerInLedgerOrder` (store/sqlite),
  `TestMigrate_TheCatalogLeavesTheKernel`,
  `TestMigrate_BackfillsActorLedgerInLedgerOrder` (store/postgres),
  `TestNew_AdoptsOldTables`, `TestNew_KeepsExistingCatalogTable` (catalog,
  both stores), `TestNew_AdoptsKernelTables`, `TestNew_DropsClearInviteCodes`,
  `TestNew_KeepsTheDirectorysWhenBothExist` (directory, both stores),
  `TestNew_ConcurrentAdoption` (directory/postgres),
  `TestOpenUpgradesParkRecordsToTheStatus` (store/sqlite),
  `TestMigrate_UpgradesParkRecordsToTheStatus` (store/postgres),
  `TestALegacyCompactionItemCoversByEpoch` (loop), the catalog contract
  scenario `Backfill`, `TestBuild_PublishBackfillsAReusedVersionLackingSources`,
  the backfill half of `TestBootBuildsAppsFromSources`,
  `TestTheWindowComesFromTheJournalIncludingOldRows` (loop),
  `TestRebuildHistoryLegacyCoversByEpoch` (its two `Kept` assertions stay as
  `TestCompactionKeepsTheNewestKeptItems`), the legacy `kinds` half of the
  wiretap creation test, the legacy log cursor's assertions,
  `TestALegacySeatGetsASheet` (RPG), and the console's legacy `approval` and
  `approval_required` cases; with their testdata (`pre_stage_i`, the
  directory's `kernel_*.sql`).
- *Names* (old → new, every reader moved in the same change): the session's
  `bundle_version` → `release` (create response, session read and listing;
  console, CLI `watch`, `admin session get`, `session list`); the session's
  `spent_micros` and the agent's `spent_micros`/`cap_micros` → read from
  `meter`/`subtree`/`caps` (the console's `sessionSpent`, `spentOf`,
  `allowanceOf`; `budget_micros`, the pinned pool, stays); the agent's
  `approval` → `held` (console, e2e); the audience `member:<pid>` →
  `participant:<pid>` (`domain.ForMember` → `ForParticipant`, the stored
  `for_whom`, the SDK's `Sender {principal: 'participant', participant}`,
  the memory module's writer stamp `participant:<subject>`);
  `not_found.bundle` → `not_found.release` / `not_found.build`,
  `not_found.bundle_source` → `not_found.source`, `not_found.bundle_pointer`
  → `not_found.pointer`; `admin pointer --version` → `--revision` only; the
  route `GET /v1/admin/apps/{app}/versions/{v}/source` → `releases/{v}/source`
  only; `domain.IsApprovalAnswer`/`IsApprovalTimeout` → `IsCallAnswer`/
  `IsCallTimeout`.
- *Old-shape readers removed:* the loop's retired-adapter journal rows
  (`legacyItems`), a compaction without `Kept` covering by epoch, the
  wiretap's `kinds` spelling, the log cursor's `<nanos>-<n>` form, the RPG
  app's pre-sheet `seats` note and its pre-stamp roll `participant`.
- *Kept, though they read like compat:* the manifest's v1 `audiences`
  (the requirements and the declaration diff report it; `grants` and
  `params_schema` were removed in defect pass P10, 2026-11-07), the
  settings' bare-ref prompt override (removed 2026-10-10 with the three
  settings documents) and the SDK's deprecated `prompt()`,
  `fromPromptFile` and the `"prompt:care/x"` passthrough (authoring forms a
  fresh node still accepts, with warnings), `domain.ApprovalOf`/
  `WithApproval` (a view of the current held state, used by tests), the
  costs read's `spent_micros` (a summary beside `meter`, the soak's input),
  `approval_required` as a reserved outbox kind (a bundle still may not
  emit it), the CLI's reader of the echo behavior's `{role, text}` rows
  (now `echoStepParts`; echo writes them), the metrics view's
  `llm.request_model` fallback and the loop's `state.children`/history
  report sources (both still serve current data), and the console's
  "older node" fallbacks for capabilities and pointers.

**5e (built 2026-10-04).** Deleting a closed session; plain deletion, no
archive. *Superseded 2026-10-05 by docs/2026-10-04-design-archive.md:* a closed session is
archived, not deleted (its rows leave for one archive file in its blob home, its
row stays, archived); `DeleteSession` is the purge, of a closed or archived
session; the use case is `usecase.PurgeSession`, the route answers `purged`, the
command is `arbor admin session purge`, and retention is `archive_after` and
`purge_after`. What follows is 5e as it was built.

- *The kernel operation* is `Sessions.DeleteSession(ctx, id) (deleted
  bool, err)`, one transaction per store: the session row (its
  participants are on it; SQLite's `session_subject` index too), its
  actors, their inbox messages (deliveries among them), steps, own ledgers
  (`actor_ledger`) and outbox entries, its kernel facts (`ledger_event`),
  its bindings with their positions, and what a fork recorded of its rows'
  origin positions (`ledger_origin`, by the session's positions). Postgres
  is the procedure `delete_session` (set-based, the session row locked);
  SQLite is one transaction of `DELETE`s; memory one lock. A session that
  is not closed is refused with `conflict.session_open` ("terminate it
  first") and nothing is removed; no such session is `false, nil`, so a
  second call is a no-op. The memory store honours
  `FailNext("DeleteSession")`. A fork and its origin are separate sessions:
  deleting either leaves the other whole (the origin's `fork` fact stays;
  the fork's rows and origin positions stay), and a fork whose origin is
  deleted keeps its `ForkedFrom` as it was, naming a session that now
  reads `not_found`. Contract scenarios (Sessions group): `DeleteSession`
  (every read of the deleted session and its agents answers as for one
  that never existed; another session of the same partition is unchanged;
  the listings and the partition count drop it), `RefusedWhileOpen`
  (running and closing), `Idempotent`, `Cancelled` (unavailable, nothing
  removed), `Forks`, and `FindSessionsClosedBefore` for the new
  `SessionFilter.ClosedBefore`. Each store also has
  `TestDeleteSessionLeavesNoRow` (every kernel table empty after deleting
  a rich session and its fork; memory checks its maps) and memory
  `TestFailNextDeleteSession`.
- *Outside the kernel's store* (`usecase.DeleteSession`): the ephemeral
  store's keys are **removed**, before the kernel delete
  (`domain.SessionKeys`: the event stream and, per agent, outbox and delta
  streams, the context cache and the bundle's scratch), because a scratch
  key and the context cache may carry no TTL and would otherwise outlive
  the session; a failure there stops the delete with nothing gone. Then the
  kernel delete, then the modules, then the blob store
  (`ArtifactStore.DeleteSession`: exchanges, large tool results, uploads,
  and the artifacts module's session home, which is the session id). A
  blob failure is returned after the session is gone; a second call finds
  no session and removes the blobs.
- *Modules*: `moduleHost.Deleted` calls each used module's
  `SessionDeleted` after the kernel delete stood. The session's ledger is
  gone, so a failure is **not** recorded as `module_failed`: it is logged,
  on the call's span (`arbor.module.session_deleted`), and kept in the
  host's retry set for every sweep. That set is the node's memory: a node
  that restarts before the retry succeeds forgets it (the module keeps the
  session's data until an operator removes it); a durable record would need
  somewhere outside the deleted session to put it. End to end:
  `TestDeletingASessionRemovesItsNotesAndArtifacts` (session notes and
  artifacts and their content go; the partition's and the app's, and
  another session's, stay) and `TestDeletingASessionTellsItsModules` (a
  failing module is retried on the sweep).
- *The edge*: `DELETE /v1/admin/sessions/{id}` (`sessions.delete`,
  operators, `admin:write`) answering `{session_id, deleted, blobs,
  keys}`; `arbor admin session delete --session <id>`. **Deviation:** the
  brief named `DELETE /v1/apps/{app}/sessions/{id}`, which is already the
  participant's terminate (`sessions.terminate`, used by the console's
  Terminate, `arbor session terminate`, the seeder and the soak, and
  documented in `docs/model.md`, which this part may not edit); the
  delete is the operator's route beside the other admin routes instead.
- *Retention*: `retention.closed_sessions: <duration>` on the app's live
  settings (absent or 0 keeps; negative refused; a schema entry, covered by
  the reflection test). `usecase.ApplyRetention` deletes, through
  `DeleteSession`, each app's sessions closed before now minus the setting
  (`FindSessions` with `ClosedBefore`, 100 per app per pass); the node's
  sweeper runs it on every sweep (`runtime.Retention`, the root's
  `retentionSweep`). `TestTheSweeperAppliesRetention` drives it on the
  injected clock.
- *The console*: a closed session's header has a tertiary Delete behind the
  kit's `ConfirmButton` (`DeleteSessionButton`, `canDeleteSession`,
  `deleteSessionPath`, with a vitest), going to the session list after.

**5d (built 2026-10-04).** `domain` keeps the model, as far as it can
without a cycle or a behavior change. Non-test `domain`: 78 files, 16,869
lines at the start of step 5's last parts; 73 files, 15,438 lines after
(5e added about 70); tests 59 files, 6,233 lines → 55 files, 5,578 lines
(contract suites excluded throughout).

| What | From | To |
|---|---|---|
| Settings form's schema tree (`SettingsSchema`, `SchemaField`, `Schema*`) | `domain/settings_schema.go` | `catalog/settings_schema.go` |
| Requirement checks (`RequirementsOf`, `CheckCrashRisk`, `CrashRiskDetails`, `RequirementWarnings`, …; `Manifest.AgentsReadingVar` became `catalog.AgentsReadingVar(m, name)`) | `domain/requirements.go` | `catalog/requirements.go` |
| `CheckRevision`, `RevisionCheck` | `domain/revision_check.go` | `catalog/revision_check.go` |
| `DiffDeclarations` and its types | `domain/decl_diff.go` | `catalog/decl_diff.go` |
| Prompt records (`Prompt`, `PromptTag`, `PromptSummary`, `PromptSource`, `ValidatePrompt`, `ValidatePromptTag`, `ErrPromptTagReserved`, `PromptNotFound`, `PromptTagNotFound`, `CodePromptTagNotFound`) | `domain/prompt.go` | `catalog/prompts.go` |
| Environment lookup (`EnvSecrets` → `secrets.Env`, `ResolveSecretRef` → `secrets.ResolveRef`) | `domain/secrets.go` | `secrets/` (imports domain; `model/providers` uses it) |
| Metric samples and their folding into a reflection (`MetricSample`, `EncodeMetricSamples`, `DecodeMetricSamples`, `MergeHistograms`, `MetricWindow(s)`; `MetricSeries`/`MetricPoint` renamed `ViewSeries`/`ViewPoint` beside telemetry's own) | `domain/metrics.go` | `telemetry/samples.go` |
| Exported package variables `Anonymous`, `DefaultWake`, `DefaultLifetime`, `DefaultModelStrategy`, `DefaultReportTypes`, `SessionFactTypes`, `ModelCounters`, `ToolCounters`, `RangerCauses`, `MetricWindows` | variables | functions returning a fresh value |

Rules changed with `internal/boundaries` (and CLAUDE.md): `usecase` may
import `telemetry` (the views read the samples); `secrets` imports only
`domain` and the model packages may import it; new
`TestDomainHoldsNoMutableStateAndReadsNoEnvironment` (no `os`, no exported
package variable in `domain`).

Left, with the reason in the code:

- *The provider wire codec* (`domain/items.go`). domain's own types embed
  `Item` (held calls and their state, `ContextSnapshot`, the `Compactor`,
  `CostsOf`, `Exchange`'s `Served`/`Usage`, `ModelMeter`), and `Item`
  reaches back into domain (`ItemMeta`'s `Cost`, `Compaction`, `Speaker`,
  `StepDigest`; `Check`'s errors). A leaf package cannot hold it and a
  package importing domain cannot be imported by it: a cycle. It leaves with
  the agent's types when they move to the loop.
- *Vendor base URLs* (`modelAPIHomes`). `ModelConfig.Merge` scopes
  inherited credentials to the effective origin, which for a config with no
  base_url is its API's home, and `CreateSession` merges in usecase, which
  cannot reach the gateway. Moving them changes which credentials a merged
  config carries.
- *`AppSettings`*. The kernel reads none of it (it reads the pinned
  definition: `Definition.Params`, the session's grants and caps). It stays
  because the artifacts module reads an app's limits from it outside a
  session (a module imports only domain) and domain's manifest, guardrails,
  imports, model-role, prompt and redaction rules take it.
- The prompt id, tag and reference rules (`ValidPromptID`,
  `ValidPromptTag`, `PromptRefVersion`, `ValidPromptRef`), `PromptTagLatest`,
  `MaxPromptBytes` and `CodePromptNotFound` stay: the manifest's and the
  settings' validation and the pinned prompts use them.

No test assertion changed in 5d; tests moved with what they test
(`requirements_test.go`, `revision_check_test.go`,
`settings_schema_test.go`, `TestValidatePrompt` to `catalog`;
`metrics_test.go` to `telemetry/samples_test.go`) and references were
renamed.

**A publish is one operation (built 2026-10-05).** The one-shot publish
made four catalog writes with no shared transaction (build row, release,
revision, pointer) and "Publish revision" two (revision, pointer); a
failure after the release or the revision was created left an orphan, and
the retry minted a duplicate beside it. `catalog.Store` gained
`Publishing`: `PublishBuild` and `ReviseRelease`, each one transaction on
SQLite and Postgres (under a per-app publish lock, taken before the release
and revision locks) and one lock in memory, deciding the reuse on rows it
reads itself (`catalog.ReusedRelease`, `ReusedRevision` over the labels
`ConsultedLabels` names: the target label, then `latest`). The checks stay
in the use case and run first; the operation re-checks at write time the
settings version they read (`conflict.settings_moved`) and, for a revise
whose release was resolved from `latest`, that `latest` still runs it
(`conflict.label_moved`); the use case reads again and retries. The
single-write methods (`PutBuild`, `CreateRelease`, `CreateRevision`,
`PutLabel`, was `SetPointer`) stay for the editor's stages. The memory store's
`FailNext`/`FailWhen` take an internal write as `"<op>/<stage>"`, and every
store has `OnStage` for the contract suite's all-or-nothing scenario.

**The partition's mode is pinned (built 2026-10-11, `docs/history.md`, the capstone's build order, item 9).** The
manifest declares it beside the partition (`partition_mode`: `many`, the default,
`one`, `once`; validated by `ParseManifest`, `req.invalid.params` on
`partition_mode`), the contract carries it when it is not `many`, the declaration
diff describes it with the partition input, and `CreateSession` pins it on the
definition (`PartitionMode`, a column of the session row beside `partition`) so the
kernel's store applies it at creation without reading the catalog (docs/model.md
§2.1). Left out: a mode changed by a later release does not move the sessions already
running (the opening session's mode decides, the others count whatever theirs); a
partition has no row of its own, so a purge forgets what a `once` partition held.
