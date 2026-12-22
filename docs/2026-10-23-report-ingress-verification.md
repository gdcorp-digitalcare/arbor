# Ingress: the verification pass (2026-10-23)

**Report · stands · written by the owner with Claude sessions.**

> Task V0 of `docs/2026-10-23-design-ingress.md` §9: before anything of the ingress is built, each
> assumption of its §4 is held by a test against the code as it is (main at `b4bcbbe`).
> No production code changed. A test that is green stays as the regression in the
> package's normal test files; a red test is a finding, written against the intended
> behavior in today's vocabulary (gateways in settings, `catalog.Route` of kind
> follow/fixed/split, labels), never weakened, and kept under the build tag
> `ingress_red` so the gate does not run it. I2 turns each red test green in a commit
> naming its assumption and moves it out from under the tag; when a package's red file
> is empty I2 deletes it. Three findings past §4 (the brief's candidates: the
> successor's re-draw, the schedule's gateway, the instanced root's entry) are rows
> A15 to A17. Every green test was checked once with its fixture violated (it failed),
> and every red one fails on its assertion, not on its setup.

## The fixture

`usecase/ingress_fixture_test.go` builds the owner's question as four revisions of one
app, `duo`:

| Revision | Release | Roots | Gateways |
|---|---|---|---|
| r1 | v1 | a | none (DefaultSettings) |
| r2 | v1 | a | a |
| r3 | v2 | a, b | a (the release added root b; the configuration did not yet) |
| r4 (latest) | v2 | a, b | a, b |

So r2 and r3 do not define gateway `b`, and r4 alone does, as §3.4's table has it. The
manifest's entry is `a`. A partitioned variant puts it under partition `room`, mode
`one`, taken from the input. The gateways carry no grants of their own.

## The totals

| | count |
|---|---|
| assumptions | 17 (A1–A14 of §4; A15–A17 found here) |
| green already (an existing test held the whole row) | 0 (three existing tests hold parts: `TestAppStatsByGatewayAndApp` for A7, `TestOpenSuccessor_OpensInThePartitionAndLinks` for A8, `TestCreateSession_ExplicitRevision` for A11) |
| green with a new test | 5 rows: A13 and A14 whole; A7, A8 and A11 in part |
| **red findings** | **13 rows**: A1, A2, A3, A4, A5, A6, A9, A10, A11 (its gateway half), A12, A15, A16, A17 |
| no mechanism (recorded, no test) | 3 parts: A7's ingress and stats by ingress, A8's ingress half, A10's private ingress itself |
| new tests | 19: 5 green (`usecase/ingress_test.go`), 14 red (13 in `usecase/ingress_red_test.go`, 1 in `ingress_red_test.go`) |

Against the brief's "Today" column: every "fails" was confirmed, and A13 and A14 hold.
The column understates three rows. **A9** fails at every firing, not only at publish. **A10**
also fails where the column does not look: a gateway's audiences are never asked of the
caller who opens through it. **A11**'s gateway is read from latest's configuration
instead of the named revision's, so the explicit path reaches the A1 fallback too. One
row, **A3**, holds when a gateway grants its own creator post and tail (the usecase
fixture `careSettings` does), so it fails only when the gateway carries no creator grant.
That is the default the brief means.

## The red findings

### A1. A session is opened on a revision lacking its gateway

- **Test**: `TestASessionIsNeverOpenedOnARevisionLackingItsGateway`, `usecase/ingress_red_test.go`.
- **What happens**: gateway `b`'s route is fixed on r3. A customer opening through `b`
  gets a session on r3 whose entry is root `a`, stamped `arbor.gateway=b`.
- **Cause**: `usecase/create_session.go:1302` finds `b` in latest's configuration, the
  route picks r3, and `prepare` falls back to the entry root's gateway when the pinned
  revision lacks `b` (`create_session.go:320`). The label is the requested name, not the
  gateway used (`create_session.go:515`).
- **The brief says**: §3.3 step 3, "the gateway is read from the chosen revision's
  configuration (`not_found.gateway` naming the revision when it is not there)"; §8
  deletes the fallback.
- **Closed by**: I2 (`resolveIngress`, the fallback deleted).

### A2. A partition post through gateway `g` goes to the entry root

- **Test**: `TestAPartitionPostReachesTheGatewaysRootOrIsRefused`, `usecase/ingress_red_test.go`
  (two subtests).
- **What happens**: (1) a session opened through `a` on r4 runs in room `den`, and a post
  to `den` through `b` is delivered to root `a`. (2) A session on r3 (no `b`) runs in
  `attic`, and a post through `b` is delivered to root `a` with 202, where
  `conflict.partition_gateway` was expected.
- **Cause**: `usecase/post_partition.go:93` hands `postTo` the running session, and
  `postTo` posts to `s.EntryAgent` (`post_partition.go:130`, `:137`). The post's gateway
  is not read again after `prepare`.
- **The brief says**: §3.5, "the running session's pinned revision must define the named
  gateway, else the post is refused, `conflict.partition_gateway` … When it does define
  it, the post is delivered to that gateway's root in the running session".
- **The existing test**: `usecase/partition_mode_test.go:128` asserts "the post goes to
  the entry". It was left unedited, as the brief asked. Its fixture has one root, whose
  gateway is the entry's, so it agrees with A2 there. Its wording is what I2 should
  change, to "the gateway's root".
- **Closed by**: I2 (`PostToPartition`).

### A3. The creator's post and tail are on the manifest's entry, not the gateway's root

- **Test**: `TestTheCreatorHoldsPostAndTailOnTheGatewaysRoot`, `usecase/ingress_red_test.go`.
- **What happens**: a customer opens through `b` on r4, and the session's entry is root
  `b`. Judged on the session's grants, the creator reaches neither post nor tail on root
  `b`.
- **Cause**: the default creator grant (`creatorEntry`) targets `entryRoot(m)`, the
  manifest's entry `a` (`usecase/create_session.go:873`).
- **The brief says**: §3.6, "The creator's post and tail grant (`creatorEntry`) targets
  the gateway's root, not the manifest's entry."
- **Closed by**: I2.

### A4. Two gateways on one root share one surface, the last one's

- **Test**: `TestTwoGatewaysOnOneRootEachKeepTheirSurface`, `usecase/ingress_red_test.go`.
- **What happens**: r5 adds gateway `sms` on root `a` (path `/sms`, employees only)
  beside `a` (path `/a`). A session opened through `a` stamps root `a`'s http module with
  `/sms`.
- **Cause**: the exposure map is keyed by the gateway's agent, and the last gateway wins
  (`usecase/create_session.go:878`).
- **The brief says**: §3.6, "A session's exposure is keyed by gateway id, not by root
  agent, so two gateways on one root each keep their surface".
- **Closed by**: I2.

### A5. A publish lets a route aim at a revision that lacks its gateway

- **Test**: `TestAPublishRefusesARouteToARevisionLackingItsGateway`, `usecase/ingress_red_test.go`
  (two subtests). In today's vocabulary, the route stands for the ingress.
- **What happens**: a draft over r4 stages `b`'s route fixed on r3, and the review has no
  block. With `b` following label `stable` (on r4), a draft that moves `stable` to r3
  also has no block.
- **Cause**: `routeBlocks` checks the gateway against the draft's own configuration
  (`usecase/draft_checks.go:60`), never against the revision the route targets. A label
  move is checked only for its revision's existence (`usecase/draft.go`, the labels loop
  in `ReviewDraft.Do` from `:185`).
- **The brief says**: §5's publish blocks, "an exposed gateway that no target revision
  defines … a label move that leaves any ingress following that label exposing a gateway
  its new revision lacks".
- **Closed by**: I2 (`draft_checks.go`) over I1's `Ingress`. The test is restated over
  the ingress when I1 deletes `catalog.Route`.

### A6. A split draws over every revision, not only those defining the gateway

- **Test**: `TestASplitDrawsOnlyAmongTheRevisionsDefiningTheGateway`, `usecase/ingress_red_test.go`.
- **What happens**: `a` and `b` are both split r3 at 90 and r4 at 10. Through `b`, draws
  0 to 89 give r3, which lacks `b`, and A1's fallback then hands the session to root `a`.
  Through `a`, the whole split applies, as intended.
- **Cause**: the draw is made over the whole split (`usecase/create_session.go:1358`,
  `catalog.Route.Pick`). There is no eligibility rule.
- **The brief says**: §3.4, the draw is made "among the revisions of the split that
  define the named gateway, the weights renormalized over them".
- **Closed by**: I1 (`Ingress.Pick(draw, eligible)`) and I2.

### A9. A schedule is armed onto a gateway no revision defines

- **Test**: `TestAScheduleCannotBeArmedOntoAnUndefinedGateway`, `usecase/ingress_red_test.go`.
- **What happens**: `tock` declares schedule `tick` through gateway `nope`, and its
  configuration defines only `front` and arms `tick`. The settings put and the revision
  are accepted and `tick` is armed. Its firing fails with `not_found.gateway: gateway
  "tock/nope" not found`, the test's log.
- **Cause**: the declaration's gateway is only pattern-checked
  (`domain/schedule.go:212`). Arming (`domain.SchedulesOf`, `domain/schedule.go:139`)
  never looks at the gateways. The firing goes through `prepare`
  (`usecase/schedules.go:154`) to `create_session.go:1302`.
- **The brief says**: §3.7, "The publish checks that the ingress exists and exposes a
  gateway at least one target revision defines, so a schedule cannot be armed onto
  nothing."
- **Closed by**: I2 (`domain/schedule.go`, `draft_checks.go`, the schedule's
  `ingress`).

### A10. An unprivileged caller chooses a revision; a gateway's audiences are not asked

Two tests, `usecase/ingress_red_test.go`:

- **`TestAnUnprivilegedCallerCannotChooseARevision`.** Gateway `a` is fixed on r4 with a
  canary admitting `r2`. A customer sending `x-arbor-revision: r2` gets a session on r2.
  The cause is the canary's admission (`usecase/create_session.go:1343`; the header is
  read at the edge, `httpapi/handlers.go:439`). §3.2 says a private ingress "replaces
  the canary header and its allow list", and only a privileged caller opens a private
  one. Closed by I2 and I3 (the header deleted).
- **`TestAGatewayAdmitsWhomItsAudiencesAdmit`.** r5 adds gateway `staff` on root `b`,
  admitting employees only, while the app admits customers. A customer opens through
  `staff`. The cause is that the open asks only the app's audiences
  (`usecase/create_session.go:288`). The gateway's `Audiences` become the root's http
  exposure (`create_session.go:878`) and are never asked of the caller who opens through
  it. The brief's §1 and §3.1 say a gateway defines "the audiences it admits", and A10
  says "a public one admits whom its gateway admits". `docs/model.md` §5.3 calls the
  app's `audiences` "who may open a session" and says nothing of the gateway's at the
  open. **This row is the owner's to decide**: either the open checks the gateway's
  audiences (I2), or A10's second clause is reworded to "whom the app and the gateway's
  roles admit" and this test is restated. **Closed by R1** (`d069321`): the owner decided
  on 2026-10-23 that audiences leave the gateway and the app (`docs/2026-10-23-design-ingress.md`
  §3.1 as amended): the bundle declares the gateways and the roles each serves, the
  configuration maps roles to identities, and the open asks the role map
  (`AppSettings.OpenThrough`). The test is restated in those words as
  `TestAGatewayAdmitsWhomItsRolesAdmit` and lives in `usecase/ingress_test.go`.
- **No mechanism**: the private ingress itself (`Ingress.Public`, `auth.forbidden` with
  detail `ingress`) does not exist. I1 and I2 add a test for it.

### A11 (the gateway half). An explicit open needs no gateway, and reads it from latest

- **Test**: `TestAnExplicitOpenNamesAGatewayOfItsRevision`, `usecase/ingress_red_test.go`
  (two subtests).
- **What happens**: an employee opening r3 with no gateway gets a session stamped `a`.
  An employee opening r3 through `b` (r3 has no `b`) gets a session on root `a`, stamped
  `b`.
- **Cause**: the gateway is optional and defaulted (`usecase/create_session.go:1307`). A
  named one is looked up in latest's configuration, not the named revision's
  (`create_session.go:1302`), and then A1's fallback applies (`:320`).
- **The brief says**: §3.3, the explicit open "requires a privileged caller and both
  fields (a gateway named in the body is read from that revision)".
- **The privileged half is green**: `TestOnlyAnOperatorOrAServiceOpensOnAnExplicitRevision`.
- **Closed by**: I2 (the use case) and I3 (the route requires both fields).

### A12. The simulated user's trial is stamped `rubric`, with the rubric root as its entry

- **Test**: `TestASimulatedUsersTrialIsOpenedThroughTheUserGateway`, `ingress_red_test.go`
  (root package; an evals run end to end with `keep`, the user's trial read from its
  archive).
- **What happens**: the user's trial of `arbor-evals` carries `arbor.gateway=rubric`, and
  its `EntryAgent` is the rubric root.
- **Cause**: the run opens it through `evalsHost.Open` (`module/evals/simulate.go:122`,
  `evals_module.go:277`), which names no gateway. `CreateSession` then takes the gateway
  of the bundle's entry root (`create_session.go:1307`; `apps/evals/app.ts`: entry
  `rubric`). The run still posts to the `user` root by name, which is why the
  conversation works.
- **The brief says**: §3.8, "the simulated user's `user`", with `TrialSpec.Gateway` (§6).
- **Closed by**: I2 (`module/evals/host.go`, `evals_module.go`, `simulate.go`).

### A15. A session opened through an instanced root's gateway has the manifest's entry as its entry

- **Test**: `TestASessionOpenedThroughAnInstancedRootsGatewayHasThatRootAsItsEntry`,
  `usecase/ingress_red_test.go`.
- **What happens**: in rpg, `huddle` is an instanced root (one per role) and r2 adds a
  gateway on it. A session opened through `huddle` has the table as its `EntryAgent`, so
  a partition post or the evals' `Post` would reach the table.
- **Cause**: the entry becomes the gateway's agent only when that agent has a row at
  creation (`usecase/create_session.go:500-505`). An instanced root has none, so the
  entry falls back to `entryRoot(m)`.
- **The brief says**: §3.6, `EntryAgent` "is set from the gateway in every open,
  instanced roots included (the instance's row id once it exists; until then the
  definition's name, as the instance plan does today)". §10 leaves an instanced root's
  own ingress rules out, which does not cover the entry.
- **Closed by**: I2. The test asserts only that the entry is not the table, because the
  value it should hold before an instance exists is I2's to choose within §3.6.

### A16. A successor's re-resolution lands on a revision lacking its gateway

- **Test**: `TestASuccessorNeverContinuesOnARevisionLackingItsGateway`, `usecase/ingress_red_test.go`.
- **What happens**: a session opened through `b` on r4 ends naming a successor after `b`'s
  route is fixed on r3. The successor runs r3, talks to root `a`, and is stamped `b`.
- **Cause**: the successor re-resolves through the predecessor's gateway
  (`usecase/successor.go:127`) and gets A1's fallback (`create_session.go:320`).
- **The brief says**: §3.7, an ingress "no longer exposing the gateway is a refusal no
  retry changes: the successor is given up", and by A1 never a revision without it.
- **Closed by**: I2.

### A17. A schedule fired through gateway `g` into a running session reaches the entry root

- **Test**: `TestAScheduleFiredThroughAGatewayReachesThatGatewaysRoot`, `usecase/ingress_red_test.go`.
- **What happens**: a session opened through `a` runs in room `den`, and a schedule
  declared through `b` fires into `den`. Its message is posted to root `a`.
- **Cause**: A2's cause, seen from the schedules' side: `FireSchedule` goes through
  `PostToPartition.reach` (`usecase/schedules.go:154`), and the message is posted to
  `EntryAgent` (`post_partition.go:130`).
- **The brief says**: §3.5's delivery rule, which §3.7 inherits.
- **Closed by**: I2, with A2.

## Every row

| # | Assumption | Test | File | State |
|---|---|---|---|---|
| A1 | never opened on a revision lacking its gateway | `TestASessionIsNeverOpenedOnARevisionLackingItsGateway` | `usecase/ingress_test.go` | closed (I2, below) |
| A2 | a partition post reaches `g`'s root or is refused | `TestAPartitionPostReachesTheGatewaysRootOrIsRefused` | `usecase/ingress_test.go` | closed (I2, below) |
| A3 | the creator holds post and tail on `g`'s root | `TestTheCreatorHoldsPostAndTailOnTheGatewaysRoot` | `usecase/ingress_test.go` | closed (I2, below) |
| A4 | two gateways on one root keep their surfaces | `TestTwoGatewaysOnOneRootEachKeepTheirSurface` | `usecase/ingress_test.go` | closed (I2, below) |
| A5 | a publish refuses an ingress (route) onto a revision lacking its gateway, and such a label move | `TestAPublishRefusesAnIngressOntoARevisionLackingItsGateway` | `usecase/ingress_test.go` | closed (I2, below) |
| A6 | a split draws only among revisions defining the gateway | `TestASplitDrawsOnlyAmongTheRevisionsDefiningTheGateway` | `usecase/ingress_test.go` | closed (I2, below) |
| A7 | a session carries its gateway; stats by gateway | `TestASessionCarriesTheGatewayThatOpenedItAndStatsGroupByIt` | `usecase/ingress_test.go` | green |
| A7 | … and its ingress; stats by ingress | `TestASessionCarriesTheIngressThatOpenedItAndStatsGroupByIt` | `usecase/ingress_test.go` | green (I2, below) |
| A7 | … and a turn's telemetry carries the ingress, so the stats by ingress count turns and steps | `TestTurnTelemetryCarriesTheIngressAndTheGateway`, `TestAppStatsByIngressCountsTurnsAndSteps` | `runtime/telemetry_test.go`, `usecase/app_stats_test.go` | green (I5, below) |
| A8 | a successor reopens through its predecessor's gateway; given up when it is gone | `TestASuccessorReopensThroughItsPredecessorsGateway` | `usecase/ingress_test.go` | green |
| A8 | … and its ingress; given up when the ingress is gone or private | `TestASuccessorReopensThroughItsPredecessorsIngress` | `usecase/ingress_test.go` | green (I2, below) |
| A9 | a schedule cannot be armed onto an undefined gateway | `TestAScheduleCannotBeArmedOntoAnUndefinedGateway` | `usecase/ingress_test.go` | closed (I2, below) |
| A9 | … nor through an ingress that does not exist or reaches no revision defining its gateway | `TestAScheduleIsNotArmedThroughAnIngressThatCannotReachIt` | `usecase/ingress_test.go` | green (I2, below) |
| A10 | an unprivileged caller cannot choose a revision (the canary header) | `TestAnUnprivilegedCallerCannotChooseARevision` | `usecase/ingress_test.go` | closed (I2, below) |
| A10 | a public entrance admits whom the role map puts in a role its gateway serves | `TestAGatewayAdmitsWhomItsRolesAdmit` | `usecase/ingress_test.go` | green (closed by R1, below) |
| A10 | a private ingress refuses an unprivileged caller | `TestAPrivateIngressRefusesAnUnprivilegedCaller` | `usecase/create_session_ingress_test.go` | green (I2, below) |
| A11 | only an operator or a service opens on an explicit revision | `TestOnlyAnOperatorOrAServiceOpensOnAnExplicitRevision` | `usecase/ingress_test.go` | green |
| A11 | … and must name a gateway of that revision | `TestAnExplicitOpenNamesAGatewayOfItsRevision` | `usecase/ingress_test.go` | closed (I2, below) |
| A12 | the simulated user's trial comes through `user`, entry `user` | `TestASimulatedUsersTrialIsOpenedThroughTheUserGateway` | `ingress_test.go` | closed (I2, below) |
| A13 | `Gateway.ID()` is unique and is the id label, route, spend and outbound carry | `TestAGatewaysIDIsUniqueAndIsTheIDEverythingCarries` | `usecase/ingress_test.go` | green |
| A14 | nothing routes on `Gateway.Path` | `TestNothingRoutesOnAGatewaysPath` | `usecase/ingress_test.go` | green |
| A15 | an instanced root's gateway gives the session that root as its entry | `TestASessionOpenedThroughAnInstancedRootsGatewayHasThatRootAsItsEntry` | `usecase/ingress_test.go` | closed (I2, below) |
| A16 | a successor never continues on a revision lacking its gateway | `TestASuccessorNeverContinuesOnARevisionLackingItsGateway` | `usecase/ingress_test.go` | closed (I2, below) |
| A17 | a schedule through `g` into a running session reaches `g`'s root | `TestAScheduleFiredThroughAGatewayReachesThatGatewaysRoot` | `usecase/ingress_test.go` | closed (I2, below) |

A13's spend row is held through the label. The spend recorder copies the session's
`arbor.gateway` (`spend_record.go:111`), and the test holds the label. No new test drives
a session to its spend row.

## Noticed, not tested

These were seen while reading and are not findings with tests. I2 should look at them.

- `GetPartition`'s access rule takes the partition source from latest's entry-root
  gateway (`usecase/post_partition.go:221`), not from any gateway the caller could have
  come through. A caller whose partition comes from its identity through a gateway other
  than the entry's is admitted only once they are a participant of a session there.
- A judge's trial of `arbor-evals` is opened the same way as A12's (`module/evals/judge.go`,
  `h.Open` with no gateway), so a `preference` judge's trial is presumably stamped `rubric`
  too. §3.8 names `rubric` or `preference`. It is the same cause, and I2 closes it with
  A12.

## How to run the red tests

```
go test -tags ingress_red ./...
```

They fail, on their assertions. The gate (`make test`) does not build the tagged files
`usecase/ingress_red_test.go` and `ingress_red_test.go`. The fixture
(`usecase/ingress_fixture_test.go`) and the green tests (`usecase/ingress_test.go`) are
untagged and run in the gate.

## Closed

| Assumption | Test | Commit |
|---|---|---|
| A10, its gateway clause (as amended 2026-10-23: a public entrance admits a caller the app's role map puts in a role its gateway serves, who takes that role) | `TestAGatewayAdmitsWhomItsRolesAdmit` (`usecase/ingress_test.go`; restated from `TestAGatewayAdmitsWhomItsAudiencesAdmit`) | `d069321` (R1) |
| A1 | `TestASessionIsNeverOpenedOnARevisionLackingItsGateway` (`usecase/ingress_test.go`) | `464b333` (I2) |
| A2 | `TestAPartitionPostReachesTheGatewaysRootOrIsRefused` (`usecase/ingress_test.go`) | `a9e7e33` (I2) |
| A3 | `TestTheCreatorHoldsPostAndTailOnTheGatewaysRoot` (`usecase/ingress_test.go`) | `967a6e5` (I2) |
| A4 | `TestTwoGatewaysOnOneRootEachKeepTheirSurface` (`usecase/ingress_test.go`) | `1bcf7eb` (I2) |
| A5 | `TestAPublishRefusesAnIngressOntoARevisionLackingItsGateway` (`usecase/ingress_test.go`) | `497ec36` (I2) |
| A6 | `TestASplitDrawsOnlyAmongTheRevisionsDefiningTheGateway` (`usecase/ingress_test.go`) | `e0a2220` (I2) |
| A9 | `TestAScheduleCannotBeArmedOntoAnUndefinedGateway` (`usecase/ingress_test.go`) | `2a1b62b` (I2) |
| A10 | `TestAnUnprivilegedCallerCannotChooseARevision` (`usecase/ingress_test.go`) | `9652aaa` (I2) |
| A11 | `TestAnExplicitOpenNamesAGatewayOfItsRevision` (`usecase/ingress_test.go`) | `71fda81` (I2) |
| A15 | `TestASessionOpenedThroughAnInstancedRootsGatewayHasThatRootAsItsEntry` (`usecase/ingress_test.go`) | `f3bc6a1` (I2) |
| A16 | `TestASuccessorNeverContinuesOnARevisionLackingItsGateway` (`usecase/ingress_test.go`) | `92508f9` (I2) |
| A17 | `TestAScheduleFiredThroughAGatewayReachesThatGatewaysRoot` (`usecase/ingress_test.go`) | `8f9ea9b` (I2) |
| A12 | `TestASimulatedUsersTrialIsOpenedThroughTheUserGateway` (`ingress_test.go`) | `37ca016` (I2) |
| A7, its ingress half (the stamp; stats by ingress, the spend row's ingress) | `TestASessionCarriesTheIngressThatOpenedItAndStatsGroupByIt` (`usecase/ingress_test.go`; new) | `699aadb` (I2) |
| A8, its ingress half (through the predecessor's ingress; given up when it is gone or private; the explicit open continues on its revision) | `TestASuccessorReopensThroughItsPredecessorsIngress` (`usecase/ingress_test.go`; new) | `699aadb` (I2) |
| A9, its ingress half (the publish refuses a schedule whose ingress does not exist or reaches no revision defining its gateway) | `TestAScheduleIsNotArmedThroughAnIngressThatCannotReachIt` (`usecase/ingress_test.go`; new) | `699aadb` (I2) |
| A10, the private ingress (`auth.forbidden`, detail `ingress`) | `TestAPrivateIngressRefusesAnUnprivilegedCaller` (`usecase/create_session_ingress_test.go`; new) | `699aadb` (I2) |
| A7, its metric half (the `session.ingress` facet on a turn's spans, log lines and series; the stats by ingress count turns, steps and errors) | `TestTurnTelemetryCarriesTheIngressAndTheGateway` (`runtime/telemetry_test.go`), `TestAppStatsByIngressCountsTurnsAndSteps` (`usecase/app_stats_test.go`; new) | `c3098c5` (I5) |
| A1, A2, A6, A7, A8, A10 and A11 end to end over HTTP (the two-root story: roots `support` and `customer`, gateways `a` and `b`, r3 with `a` only and r4 with both, `prod` split r3 90 / r4 10) | `scnIngressTwoRoots` (`scenario_ingress_test.go`, run on memory, SQLite and Postgres; it replaces the rollout scenario and `arbortest/routes_test.go`) | `c61b661` (I5) |

I2's notes on the closing. The red tests that named a route (A1, A2's second
half, A5, A6, A10's canary, A16) were restated over the ingress in `699aadb`,
the same scenario at the new address, before each was moved; A5 is now
`TestAPublishRefusesAnIngressOntoARevisionLackingItsGateway`. A2's first half
posts as a service: the creator, who came through `a`, holds post on `a`'s
root only and is refused through `b` (the `Caller.Reaches` rule of §3.5,
asserted beside it). A15's entry before an instance exists is `""`: the
definition's name would be no agent id, and Postgres's outcome-on-close
writes an `outbox_event` row for the entry, whose `agent_id` references
`agent (id)`. An explicit open of a revision whose bundle declares no gateway
names none. Both red files are deleted.

## After the build (2026-10-24)

Every row of §4 and the three found past it hold on main, each by the test the table
names; the end-to-end scenario holds them together over the API. What was built differs
from the brief's §3 in five places, each a choice within it rather than a change of the
model. I2's: a session opened through an instanced root's gateway has `EntryAgent` `""`
until an instance exists, not the definition's name (§3.6 allowed either; a name is no
agent id, and Postgres's outcome on close writes an `outbox_event` row whose `agent_id`
references `agent (id)`), and the explicit open requires its gateway only when the
revision's bundle declares gateways (one that declares none has none to name). I1's:
`catalog.Ingress.Pick` takes the label map beside the draw and the eligible revisions
(`Pick(draw, labels, eligible)`), so the catalog resolves a label share without a store
read, and `latest` keeps its target (only `public` and `note` may change; anything else
is `conflict.ingress_system`), where the brief said only that it is never deleted. R1's:
the role map has no form in the console until I4; it is edited as the configuration's
`roles` document. One gap the brief named closed here rather than in I2: no metric
carried an ingress, so the stats by ingress counted spend only, until I5's
`session.ingress` facet. After the program the owner decided the path always names the
gateway (I6, `docs/2026-10-23-design-ingress.md` §11): I3's gateway-less routes are gone (their
paths are the API's 404 envelope, `TestCreateSessionAddressWire` and
`TestPostToPartitionRoute`), the use cases refuse an ingress open or a partition post
naming no gateway (`TestCreateSession_AnIngressOpenNamesItsGateway`,
`TestPostToPartition_APostNamesItsGateway`), and a schedule's declaration requires its
gateway, with no first-declared fallback (`TestScheduleDecl_Validated`,
`schedules/no-gateway`).
