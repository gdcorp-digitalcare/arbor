# The field report of 2026-10-28

**Report · stands · written by the owner with Claude sessions.**

> **Brief, 2026-10-28.** Follows `docs/2026-10-25-design-agent-cli.md` (built through A6). The owner
> took the `arbor` binary to a second machine and built a support-handoff app on a local
> node for two days: a customer talks to a bot through one gateway, a helper joins the
> same session in a second role with a private assistant of their own, and the assistant
> steers the bot through a peer edge. Eighteen findings came back, the app's own left
> out. Each is restated here against the code, with its cause where the code gives one,
> and the program that closes them. Owner decisions recorded here: absent cache rates on
> a price sheet are billed at the input rate; a development node's console lets one
> person act as several participants; a peer edge may join instanced roots, in both
> directions, and the many-to-one shape (every assistant instance to the one bot) comes
> first.

## 1. The findings, against the code

Numbered as the owner's log numbers them. "Confirmed" means the cause was read in the
code; "repro" means the cause is a guess until a test shows it.

1. **A foreign server on the dev port is reported as `internal`.** Confirmed.
   `cli/http.go` turns any response whose body is not the error envelope into
   `internal: HTTP <status>: <body>`, and `arbor dev watch` adopts whatever answers 200
   on `/healthz` as the project's node (`cli/dev.go`, `healthy`). A proxy on 8787 got
   the project's requests.
2. **`arbor stats --by model` reports $0 while the session meter is priced.** Repro. The
   model rows are metric-backed: they sum the model gateway's `arbor.llm.cost_micros`
   counter from the node's in-memory telemetry store (`usecase/app_stats.go`,
   `countModel`), while the session's meter is priced on the session row. Two candidate
   causes: the gateway's counter is priced by a pricer that does not see a sheet put at
   runtime, or a restart emptied the metric store. `sessions.opened: 0` in the same row
   is a second question for the same test.
3. **A stray release blocked new revisions.** Confirmed for the release: the console
   editor's Release button posts `release: true` with no scope
   (`web/src/features/editor/EditorPage.tsx`), so the package landed under the default
   scope as the loopback identity. Why `dev watch --once` then answered ok with the old
   revision needs a repro; a dev build reuses the newest prerelease's revision when the
   digest is unchanged (`usecase/build_version.go`, `releaseVersion`), which is one
   candidate. Independently: a warning when `package.json`'s version is already released
   as a plain version is cheap and right.
4. **Two refusals for one version bump.** Confirmed. `conflict.version_taken` is decided
   before the contract check that produces `conflict.contract_changed`
   (`usecase/build_version.go`), so the first refusal cannot name the version the second
   will demand.
5. **A price sheet refuses a model with no cache rates.** Confirmed and by design until
   now: `domain.ModelPrice` requires `input`, `output`, `cache_read` and `cache_write`,
   "0 when it is free", so a forgotten cache price never bills cached tokens at nothing.
   Decision, §2.
6. **`arbor admin price get` is `not_found` on a fresh node.** Confirmed: with no live
   sheet put, the route answers `not_found.price_sheet` though the built-in sheet prices
   every call.
7. **An unknown subcommand prints the parent's help and exits 0.** Confirmed:
   `arbor admin price list` and `arbor admin nosuch` both exit 0. The group commands
   declare no arguments rule.
8. **No command joins an existing session.** Confirmed: `POST /v1/apps/{app}/sessions/{id}/participants`
   (join), `DELETE …/participants/{pid}` (leave) and `POST …/participants/{pid}/identify`
   exist (`httpapi/server.go`); the CLI has none, and `arbor session --help` says the
   role "is the gateway's to decide", which is true of an open and false of a join.
9. **A root woke on the join of a role it does not admit.** Repro. A join is announced to
   the roots through their binding to the session's facts (`usecase/participants.go`),
   and a root that does not admit the role should not hold such a binding. Unverified.
10. **One person cannot be two participants in the console.** Confirmed as reported: on a
    development node every browser request is the loopback identity, a subject holds one
    seat per session, and the only way to switch is the header's token dialog, titled
    "Operator token". The caller model already lets an operator on a development node
    delegate and be judged as that person (`domain.Caller.Reaches`). Decision, §2.
11. **A pending join starves under a narrow `wake.on`.** Confirmed: `WakeConfig.On`
    queues every unlisted kind (`runtime/policy.go`), and only the join's own timeout
    always wakes (`domain.AlwaysWakes`). A held call's answer bypasses `On`
    (model.md §7.3c); a joined child's report does not. A ten-second child cost the
    parent its whole join timeout.
12. **An empty `--variant` is blamed on the baseline.** Confirmed: `cli/eval.go` checks
    the list is non-empty, not that each id is.
13. **The check JSON is documented nowhere.** Confirmed: `eval case add --help` says "a
    check, a JSON object"; `docs/2026-10-21-design-eval.md` names checks in a table only.
14. **Checks score the entry root; unknown fields pass `case add`.** Half confirmed. A
    check has an `actor` field (a forest place, a name or a definition; the entry root
    is only the default: `module/evals/check/evaluate.go`, `Side.actor`), which finding
    13 hid. The bug: `case add` stores checks raw and only `eval run` parses them
    (`module/evals/routes.go`, `run.go`), so `agent` or `place` is accepted at add and
    fails every cell at run.
15. **A trial never comes to rest.** Confirmed: `usecase.AtRest` counts every unconsumed
    message to a live actor, including kinds its `wake.on` will never act on; the feed
    waits for rest before it posts, so the cell hangs, and nothing bounds a cell.
16. **Hung runs cannot be cancelled from the CLI.** Confirmed: `POST …/runs/{id}/cancel`
    exists (`module/evals/routes.go`); the CLI has no command for it. An operator cannot
    terminate a trial because `Reaches` gives an operator read and the session's grants
    only, and a trial is opened by the evals service identity: by design, kept.
17. The app's own findings; not Arbor's.
18. **An instanced root cannot have a peer edge.** Confirmed: `peerDetails`
    (`domain/manifest_peers.go`) and the SDK's `peerEdges` refuse an instanced end,
    because an edge is an address grant written onto the sender's row at the open, and
    an instance has no row then (model.md §2.1, §2.1 "Roots and instances"). Listed in
    `docs/tasks.md` under peer-edge follow-ups as the keyed shape; the shape the app
    needs is simpler. Decision and design, §2 and §3.

## 2. Decisions (owner, 2026-10-28)

- **5. Cache rates.** `cache_read` and `cache_write` become optional; absent, each is
  billed at the `input` rate, and the effective sheet the node serves carries the rate
  it assumed, so nothing is priced at a number nobody wrote. `input` and `output` stay
  required.
- **10. Acting as several participants.** On a development node only, the session page
  says who you are and offers "speak as": the participants present, and "join as
  <role>", which mints a participant token on the node and keeps it per browser tab.
  A tile layout shows one tile per participant, each with its own identity and its own
  view, so a handoff reads as a room. Nothing of this exists off a `--dev` node.
- **18. Peer edges and instanced roots.** An edge may join any two roots. The many-to-one
  shape (every instance of the assistant to the one bot) is built first and the
  one-to-many and many-to-many shapes with it, since one mechanism covers all three (§3).
  Broadcast is not a kernel primitive and does not become one: a group is not an
  addressee (`domain/step.go`), a sender sends to each member, and the SDK gives it the
  members.
- **The UI overall** (the activity view's steps, the console's altitude): the owner's,
  deliberately; not in this program beyond decision 10.

## 3. Peer edges by definition

Today an edge `{from, to}` is an address grant of `to`'s row id on `from`'s row, written
at the open (`manifest.PeerGrants`, `usecase/create_session.go`), and `domain.Holds`
answers a send by that id. Rows an instanced root will have do not exist at the open, so
the grant cannot name them.

**A definition address.** A new address form, `domain.RootAddress(def)` (`root:<def>`,
`Address.RootDefinition()`), stands for every row of that root definition in the
session: the singleton's, or each open instance's. `Holds(from, to)` is true when `from`
holds `RootAddress(d)` and `to` is a root row of definition `d` (`ParentID == ""`,
`Name == d`, any `InstanceKey`). It is never handed on by a send (`CheckSendShape`'s
rule on what a grant may carry stays as it is).

**The edge becomes that grant.** `PeerGrants(def)` returns `RootAddress(to)` for each edge
from `def`, written onto every row of `def`: the singleton's at the open, as today, and an
instance's when the instance is made (`usecase.Roots.instance`, the one place a root row
is created after the open). The id grant goes (no backwards compatibility: the stored
shape changes, the rows are written fresh). `peerDetails` and the SDK's `peerEdges`
refuse a self-edge and a duplicate only.

**Naming the recipient.** A send's `to` is resolved in `script/actor.go` (`rootByName`):

- `support`: the singleton's row, as today;
- `assistant[p2]`: the open instance of `assistant` with key `p2`; none open is
  `conflict.not_addressable` (a send never creates an instance: an instance is made on a
  caller's first address, model.md §2.1, and that rule stays);
- `assistant[*]`: every open instance, and the SDK's `send` becomes one send per
  member, in instance order (the kernel's rule: a group is not an addressee). Zero
  instances is zero sends, not an error. `ctx.instances('assistant')` lists them (id,
  key), for a behavior that wants to choose.

The `send` agent tool takes the same spellings. The shape of what a step commits does
not change.

## 4. Tasks

| | Task | Closes | Owner of |
|---|---|---|---|
| B1 | CLI hygiene: a group command refuses an unknown subcommand (`req.invalid.command`, exit 2, held by `cli/agent_surface_test.go`); `arbor session join\|leave\|identify`; a non-envelope response is `unavailable.not_arbor` and the node's `/healthz` carries `Server: arbor/<version>`, which `dev watch` requires before adopting a node | 1, 7, 8 | `cli/` outside `cli/eval.go`; `httpapi/server.go` (the health route); `docs/agent.md` §3; `docs/model.md` §4 (the routes) |
| B2 | Evals: `AtRest` ignores what an actor's wake policy ignores; a cell has a deadline (`policy.cell_timeout`, `--cell-timeout`, failing the cell `timeout`); `case add` parses checks; the check reference; `--variant ""` refused; `arbor eval runs cancel` | 12, 13, 14, 15, 16 | `module/evals/`, `usecase/replay_session.go`, `cli/eval.go`, `docs/2026-10-21-design-eval.md` |
| B3 | Peer edges by definition (§3) | 18 | `domain/address.go`, `domain/manifest_peers.go`, `domain/step.go`, `usecase/create_session.go`, `usecase/root_instance.go`, `script/actor.go`, `script/effects.go`, `sdk/src/bundle.ts`, `sdk/src/types.ts`, the loop's `send` tool, `docs/model.md` §2.1, `apps/evals/package.json` |
| B4 | A joined child's report wakes its parent whatever `wake.on` says; a test of who a join wakes | 9, 11 | `runtime/`, `loop/subagents.go`, `domain/modules.go`, `usecase/participants.go`, `docs/model.md` §7.3 |
| B5 | Catalog and pricing: `version_taken` names the lowest acceptable version; a release's scope defaults to the app's existing package scope; `dev watch` warns when the version is already released; `price get` answers the built-in sheet; cache rates optional; the stats-by-model repro and fix | 2, 3, 4, 5, 6 | `usecase/build_version.go`, `usecase/store_build.go`, `usecase/price_sheet.go`, `usecase/app_stats.go`, `domain/modelconfig.go`, `cli/dev.go`, `cli/deploy.go`, `docs/2026-10-05-design-rollout.md` |
| B6 | The console on a development node: who you are, "speak as", "join as", tiles | 10 | `web/`, `httpapi/` (a token mint for a participant on a `--dev` node, if the routes lack one) |

B1 to B4 ran in parallel on disjoint files; B5 and B6 after them. **Built 2026-10-28**:
B1 `872ef15`, B2 `e48efa5`, B3 `b1898d5` (with `ff29cdc`, `docs/scripting.md`), B4 `3d3d185`,
B5 `0878c4a`, B6 `d65e015`; the dev node's development mode and the docs leftovers in the
main session's two commits after them. About 1.55M Opus tokens over the six tasks.

## 5. Not in this brief

The UI overall (§2); the keyed edge from a singleton to one instance
(`support` to `assistant[p2]` is `assistant[p2]` under §3 already, so the backlog row
closes with B3); an operator terminating any session (16, kept by design); the app's
own findings (17).

## 6. Decisions taken while building (dated)

- **2026-10-28, B2: `usecase.AtRest` keeps its signature.** Each actor row carries its wake
  policy (`domain.WakeOf(a)`, the config the runtime reads), so the agents `AtRest` already
  takes are how its callers give it the policy; no caller changes. The ledger row does not
  name the binding that delivered a message, so `client_event` and `wiretap` in `on` are
  taken to match whatever they could (erring toward not at rest; the cell deadline bounds
  it). If B4 adds a predicate for what wakes whatever `on` says, `wakesOn` in
  `usecase/replay_session.go` calls it.
- **2026-10-28, B2: the cancel command is `arbor eval cancel <run>`, a sibling of `eval run`.**
  `arbor eval runs` is a leaf that lists (in `cli/agent_surface_test.go`'s list commands);
  giving it a child would make it a group and rename the list. `eval run` / `eval cancel`
  read as a pair.
- **2026-10-28, B2: a cancelled run writes a result for every cell never started**, failed
  `cancelled`, as `letGo` already marked the running ones; the summary still counts only the
  cells scored before the cancel. A fail-fast stop does not (its untouched cells stay
  without a result, as before).
- **2026-10-28, B3.** The definition address is spelled `@root:<def>`, not `root:<def>`:
  every reserved address starts with `@`, and `Address.IsActor` takes anything else for an
  actor id. `Holds` matches the recipient's definition by its URN (`Agent.Template`, as
  `findRootRow` does), not by `Name`, since an instance's name is `<def>[<key>]`.
  `ctx.instances(def)` is a read like `ledger.read` (not a recorded call) and answers only
  an actor holding `@root:<def>` (or `@session`). The loop's `send` tool, which has no
  manifest, resolves names over the definitions the agent holds
  (`domain.ResolveHeldRootName`); the script host over the manifest
  (`domain.ResolveRootName`); both share one resolver.
- **2026-10-28, B4, finding 11: the join's deadline wake is the marker.** The wake
  policy stays blind to the actor's state; it is handed the inbox
  (`WakePolicy.ShouldClaim(agent, cfg, due, inbox, now)`), and the join's deadline wake
  now names its children (`domain.JoinWakePayload.Children`; it named only the join's
  id before, so the brief's "already names the child" was not yet true).
  `domain.JoinedChildren(inbox)` reads the unconsumed join wakes and
  `domain.WakesJoin(m, joined)` lets a `child_report` or `child_event` of one of them
  past `on` and `batch`. A join extended with a new child but the same deadline is now
  re-identified with a new wake (it kept its id before), so the wake names every child;
  a met join's children stay joined until its stale wake comes due, which can wake the
  parent early for one of them, harmlessly (the loop's pass and stale-wake stages
  handle it). Mid-turn merges read the whole inbox instead of the due rows (one read
  either way).
- **2026-10-28, B4, finding 9: it reproduced, and the fix is a binding filter.** A
  root's session-facts binding matched on type only, and a test
  (`TestJoinParticipant_SelfAndInvite`) asserted that every root admitting any role
  heard every role's joins, "a root filters by role in its own code". A session source
  now names roles (`domain.BindingSource.Roles`, matched by `domain.FactRoleMatches`
  on the fact's `role`), set by `definitionBindings` to the roles the root admits. It
  is a stored shape (`source_roles` on SQLite and Postgres, no migration), so the
  change reaches `domain/binding.go`, the three stores, the stress model and one line
  of `usecase/create_session.go` (`definitionBindings`), outside B4's row.
- **2026-10-28, B6: `arbor dev watch`'s node stays off `--dev` by default.** Everything
  of decision 10 is a `--dev` node's, and the node `dev watch` starts runs the local
  authenticator without `--dev` (it takes the flag, `arbor dev watch --dev` or
  `ARBOR_DEV=1`). Turning `--dev` on by default would also open plain forks and operator
  delegation on every project's local node, a wider change than B6's; it is the owner's
  to make. Until then the owner's own setup shows none of B6 unless started with `--dev`.
- **2026-10-28, B6: the mint is `POST /v1/dev/tokens`, an operator's with `admin:write`,
  201 `{token, subject, audience}`, 24 hours.** No subject takes `dev-<name slug>`
  (`domain.DevSubjectOf`, mirrored by the console's `devSubjectOf`); a subject is
  `^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`, so never a session token's `session:<id>`; the
  reserved audiences refused are all three (`anonymous`, `service`, `authenticated`). A node
  built without the use case answers `unavailable.dev_tokens`; the floors matrix lists the
  route beside the fork as one whose use case may refuse 403. The token carries only the
  three session scopes, but the node's audience map still adds its row on verify, so a
  token minted in an operator audience (`employee`) is an operator's too; refusing those
  audiences would refuse the commonest helper role, so it is not refused.
- **2026-10-28, B6: tile identities live in the existing tile store, per session in this
  browser's localStorage, not per tab.** §2 says "keeps it per browser tab"; the tiles
  already hold their own tokens per session (`tilesStore.ts`), and sharing that store is
  what lets the chat's "speak as" offer the identities the tiles view seated and the
  reverse. The chosen speaker is in the query string (`?speak=<tile id>`). Speaking as a
  tile skips the browser's own seat checks in the composer (the node judges that
  participant) and offers no attachments (a file the browser stored as itself).
- **2026-10-28, B5, finding 4: the next version walks the lines already released.**
  `conflict.version_taken` keeps its details and adds `version`/`next` (and the `diff`
  from the taken version's line when the contract changed there). The walk: the line's
  newest release with an unchanged contract gives its next unreleased patch (a
  prerelease gives its own version); a changed contract moves to `NextVersionLine` and
  checks that line the same way when the app released in it, so the named version is
  one the release would take. The store's write-time recheck (a race) still answers the
  plain refusal.
- **2026-10-28, B5, finding 3: "newest release" is the newest by creation with a
  package.** A release with no scope takes the scope of the app's most recently created
  release that has a package (`catalog.Release.CreatedAt`; a tie goes to the higher
  version), so a project's `@acme` releases and a stray `@arbor` one resolve to whichever
  came last. The dev watch warning names the release's revision as `(rN)` only when it
  has one (the console's Release mints none). The repro did not reproduce: with a plain
  `0.1.0` released on the local node (the console's way), changed sources gave
  `0.1.0-dev.2` and a new revision (`cli/dev_release_test.go`). The likely reading of the
  owner's log is semver order: every `0.1.0-dev.N` sorts below the plain `0.1.0`, so
  anything that reads "the newest release" sees the stray one; the warning says so.
- **2026-10-28, B5, finding 2: it did not reproduce; the wire shape stays.** On the
  memory store and on SQLite, a sheet put at runtime prices the gateway's counter and
  the meter alike (they are one `resp.Cost`), and the model row's spend equals the
  meter's model micros from the node's metric store and from its fleet reflection,
  with the window and without. A node restarted on the same database shows the session
  priced and the model rows empty, which is the likely difference. A metric-backed
  row's `sessions` is zero by construction (only the result's `sessions` is counted);
  it is documented in `arbor stats --help` rather than dropped from the row, since the
  console's `StatsRow` type reads it.
- **2026-10-28, B5, findings 5 and 6.** The served sheet is the stored YAML with each
  absent cache rate added at the input rate and the comment `# assumed: the input
  rate` (`price.EffectiveSheet`; an entry it adds to is printed in block style, the
  rest as written; a sheet with nothing to add is served byte for byte). The header
  `X-Arbor-Price-Sheet: live|builtin` says which sheet answered;
  `usecase.GetPriceSheet` takes `Effective` and `BuiltIn` in place of `Validate`. The
  input rate also applies to a settings `price` (`gateway.statedCost`) and to the
  prices typed on a provider's models (`price.SheetOf`), which billed an absent bucket
  at zero before.
- **2026-10-28, main session: `arbor dev watch`'s node runs in development mode.** B6
  left `--dev` off there; the project's own node is never production, and the owner's
  decision (§2) is that acting as several participants is easy in dev. `localNodeConfig`
  (`cli/dev.go`) sets `Dev` whatever the flag says; `arbor serve` still needs `--dev`.
