# Overlays: the verification pass (2026-10-24)

**Report · stands · written by the owner with Claude sessions.**

> Task V0 of `docs/2026-10-23-design-overlay.md` §9. Before any of the overlay program is built,
> each assumption in its §4 is checked by a test against the code as it is (main at
> `d92b9fe`). No production code changed. A green test stays as the regression in its
> package's normal test files. A red test is a finding. It is written against the
> intended behavior in today's vocabulary (`domain.AppSettings` nested,
> `domain.Overlay{Prompts, Tools, Models}`, `PinOverlay`, the prompt store's versions and
> tags, `module/evals/promote.go`, `catalog.Draft`, `arbortest`), never weakened, and kept
> under the build tag `overlay_red` so the gate does not run it. O2 (and O1 or O3 where a
> row is theirs) turns each red test green in a commit naming its assumption, and moves it
> out from under the tag. When a package's `overlay_red_test.go` is empty, that task
> deletes it. Two findings past §4 are rows B11 and B12. Every green test was run once
> with its fixture violated, and it failed. Every red test fails on its assertion, not on
> its setup.

## The fixture

Most rows run on the `variants` app the evals tests already use (`overlay_until_test.go`,
`evals_run_test.go`): one root, `front`, whose instructions are `fromPrompt('style')` (a
file declaration, shipped as "Be warm."), and one bundle tool, `lookup`. Its
configuration puts service and employees in the role `user` and exposes the gateway
`front` (`overlayBaseSettings`). The root package's tests build on two fixtures. The
first is `overlayNode`, a node whose model answers "noted" and records every request.
The second is `evalsNode`, the evals fixture: a live session with one message, a case
captured from it, variants and runs through the module's routes, and promote as an
operator holding `settings:write`. The usecase rows use the care fixture
(`manifestV2JSON`, `careSettings`). `actorManifest` is that fixture with its wiretap
`two` declared `kind: actor`. The CLI row reads `catalog.SettingsSchema()`, the CLI's
`settingsPath`/`setPath`, `catalog.DiffConfiguration` and
`web/src/features/apps/configuration/jsonLocate.ts`.

## The totals

| | count |
|---|---|
| assumptions | 12 (B1–B10 of §4; B11 and B12 found here) |
| green already (an existing test held the whole row) | 0 (existing tests hold parts: `TestCreateSession_PinsPromptsBySource` for B10's "new sessions only", `TestDraft_StageReviewPublish` for B8's one-change review, `TestAVariantIsPromotedEndToEnd` for B3's prompt) |
| green with a new test | 6 rows: B8, B9 and B10 whole; B1, B3 and B7 in part |
| **red findings** | **8 rows**: B1, B2, B3 (tools), B4, B5, B7 (the overlay's spelling), B11, B12 |
| no mechanism (recorded, no test) | B6 whole; 2 parts: B4's run-level resolution record, and B2's inline prompt text as a configuration value |
| new tests | 15: 7 green (3 in `overlay_verification_test.go`, 3 in `usecase/overlay_verification_test.go`, 1 in `cli/overlay_verification_test.go`), 8 red (6 in `overlay_red_test.go`, 1 in `usecase/overlay_red_test.go`, 1 in `cli/overlay_red_test.go`) |

Measured against the brief's "Today" column, the column holds for B2, B4, B6, B8, B9 and
B10. It is off in four places. **B1**'s two paths run the same request. They differ in the
pin's record, not in what the agent is asked. **B5** is worse than the question mark: an
`agents.<actor>.model` on a plain actor gets no block and no warning at the settings put,
at the draft's review or at the publish. **B7** has one spelling across the configuration's
schema, its CLI and its console, not three. The odd one out is the overlay. Its spelling of
the same knob, `models.front.model`, is also a configuration key with a different meaning.
**B3** holds for the prompt and the model, as the column says, but only while the variant's
base is the newest revision and its tag is never moved again (B11, B12).

## The red findings

### B1. An overlaid pin keeps the record of a value it does not hold

- **Test**: `TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically`, `overlay_red_test.go`.
- **What happens**: the store has `style` v1 "Be warm, from the store." (tag `stable`) and
  v2 "Be terse." (tag `terse`). The configuration path is a revision with
  `prompts.style = store:style@terse`. It pins `{version 2, source store, override
  store:style@terse, "Be terse."}`, which is true. The overlay path is a trial on the
  revision with `prompts.style = store:style@stable`, overlaid with "Be terse.". It pins
  `{version 1, source store, override store:style@stable, "Be terse.", overlaid}`. That
  pin names store version 1 and the override `stable`, and neither of them chose its text.
- **Cause**: `domain.PinOverlay` writes the overlay's text into the pin the configuration's
  path made and keeps that pin's `Version`, `Source` and `Override`
  (`domain/overlay.go:161`). The overlay is a second door that patches the first door's
  record. It is not resolved through the same path (`usecase/create_session.go:418` then
  `:426`).
- **The brief says**: §3.3, "The session pins what it resolved (`PinnedPrompt` shrinks to
  `{text, from}` where `from` is the pointer as written and the version it resolved
  to)", and §3.7, "one resolution path, not two".
- **The green half**: `TestAPromptOrAModelGivenAsConfigurationOrAsOverlayRunsTheSameRequest`
  (`overlay_verification_test.go`). The same text and temperature, given either way, pin
  the same text and model config. The first model request carries the same instructions,
  model and temperature.
- **Closed by**: O2 (one resolution path; `PinnedPrompt{Text, From, Version}` from O1).

### B2. A tool overlay cannot be promoted; a prompt overlay is translated

- **Test**: `TestEveryKeyAVariantMayPatchPromotesWithoutTranslation`, `overlay_red_test.go`
  (two subtests).
- **What happens**: (1) promoting a variant that overlays `lookup`'s description returns
  409 `conflict.evals_promote_tools`. (2) Promoting a variant that overlays `style`'s text
  writes the store. A new version of `style` appears with the tag `evals-<variant>`.
- **Cause**: (1) `module/evals/promote.go:80-82` refuses any tool overlay, and the root's
  host refuses it again (`evals_promote.go:34-36`). (2) The host puts the text as a store
  version, tags it (`evals_promote.go:79-84`) and writes
  `prompts.<id> = store:<id>@evals-<variant>` (`:90`).
- **The brief says**: §3.2, "Promote is `merge(draft, variant.overlay)`: the variant's keys
  staged into the draft verbatim … No translation, no tag, no refusal by kind."
- **No mechanism**: the configuration cannot hold a prompt's text inline today.
  `ParsePromptOverride` (`domain/prompt.go:291`) takes only `store:` or `service:`
  references, so a verbatim merge has nowhere to put the text. O1 adds `prompt.{id}:
  {text}` (§3.3).
- **Closed by**: O1 (the key space, `tool.{name}.*`, `prompt.{id}: {text}`) and O2
  (promote as a merge).

### B3 (the tool half). A promoted revision cannot carry the tool definition its trial ran

- **Test**: `TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsTrialRan`, `overlay_red_test.go`.
- **What happens**: a variant overlaying `style` and `lookup`'s description runs one kept
  trial, whose `ToolDefs["lookup"]` is the overlay's. Its promote returns 409
  `conflict.evals_promote_tools`, so no revision exists for a new session to pin.
- **Cause**: B2's (1). The configuration has no key for a tool's text
  (`domain.AppSettings`, `domain/settings.go:24`), so `CreateSession` never writes
  `SessionParams.ToolDefs` except from an overlay (`domain/overlay.go:186-193`).
- **The brief says**: B3, "A promoted variant's revision pins the same text, model and tool
  definitions its winning trials ran with"; §3.1 `tool.{name}.description`.
- **The green half**: `TestAPromotedVariantsRevisionPinsThePromptAndModelItsTrialRan`
  (`overlay_verification_test.go`). The prompt's text and the model config the trial ran
  are what a session of the promoted revision pins. B11 and B12 show the conditions it
  rests on.
- **Closed by**: O1 (`tool.*` in the document) and O2 (the pin writes `ToolDefs` from the
  document).

### B4. A run's cells resolve a pointer each at their own creation

- **Test**: `TestARunsCellsResolveEachPointerToOneVersionForTheWholeRun`, `overlay_red_test.go`.
- **What happens**: the base revision points `style` at `store:style@stable` (v1). A run
  of two variants on that base, with `parallel: 1` and the trials kept, runs one cell
  after the other over a captured case. While the first cell asks the model, `stable`
  moves to v2. The first cell pins v1 and the second pins v2.
- **Cause**: each trial is an import onto the variant's base revision, which re-pins
  through `CreateSession.PinFork` (`usecase/import_session.go:189` →
  `usecase/fork_revision.go:72` → `pinPrompts`) when the cell starts
  (`module/evals/run.go:887`, `startTrial`). A fresh-open case resolves the same way,
  through `CreateSession.Do`. A fork or import with no base keeps the origin's pins and
  so resolves nothing.
- **The brief says**: §3.3, "An evals run resolves every pointer once, when it starts, and
  pins that resolution for all its cells … the run's summary records the resolutions."
- **No mechanism**: `Run` has no `Resolutions` (`module/evals/types.go`), and no summary or
  result records a pin. That record is O2's to add. The test asserts only the
  consequence.
- **Closed by**: O2 (`Run.Resolutions`, resolved at start, handed to every trial).

### B5. An agent's key on a plain actor is accepted everywhere but the overlay

- **Test**: `TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish`, `usecase/overlay_red_test.go`.
- **What happens**: care's `two` is `kind: actor`. A settings put with `agents.two.model`
  succeeds. A draft staging it has no block and no warning in its review, and its publish
  succeeds. The same key as an overlay is refused `not_an_agent`
  (`TestAnAgentsModelKeyOnAnAgentIsAccepted` holds this, along with the fixture:
  `agents.one.model` on an agent is accepted).
- **Cause**: `ValidateSettings` checks only that the name is a key of `Manifest.Agents`,
  which holds actors too (`domain/settings.go:532-536`). It never calls `IsActor()`. The
  review's revision check warns only for a name it does not know
  (`catalog/revision_check.go:127-131`). Only `Overlay.Check` refuses it
  (`domain/overlay.go:100-101`).
- **The brief says**: §3.4, "A key of the wrong kind (`actor.ledger.model` where `ledger` is
  an actor that is not an agent) … is a block, `req.invalid.settings` with the key."
- **Closed by**: O1 (§3.4's checks in `ValidateSettings`).

### B7 (the overlay half). The overlay spells a knob differently, and its spelling means something else in the configuration

- **Test**: `TestAnOverlaySpellsAKnobAsTheConfigurationDoes`, `cli/overlay_red_test.go`.
- **What happens**: front's model is `agents.front.model.model` in the configuration. In an
  overlay, which is what `arbor eval variant add --overlay`, `arbor eval probe --overlay`
  and the console's probe send, it is `models.front.model`. Set through
  `arbor settings set`, `models.front.model` is the model of the **role** `front`
  (`AppSettings.Models`), not of the agent.
- **Cause**: `domain.Overlay` is a record of its own, keyed `prompts`, `tools`, `models` by
  agent (`domain/overlay.go:21-25`). It is not a patch of `domain.AppSettings`, whose
  `models` is by role and `agents` by name (`domain/settings.go:56-57`).
- **The brief says**: §3.2, "An overlay is a patch of the same document"; B7, "one
  spelling".
- **The green half**: `TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole`
  (`cli/overlay_verification_test.go`). The schema (`agents.*.model.model`), the path
  `arbor settings set` writes, and the draft review's change path, which the console shows
  as its row and its editor's marker (`jsonLocate.ts` names a field by its dotted JSON
  path), all agree.
- **Closed by**: O1 (the overlay as a key map of the document) and O3 (the CLI's
  `--set key=value`).

### B11. A promoted revision follows a movable tag, and two variants can share it

- **Test**: `TestAPromotedVariantsRevisionKeepsRunningItsText`, `overlay_red_test.go`.
- **What happens**: two variants overlaying `style` ("Be brief.", then "Be thorough.") are
  promoted one after the other as rA and rB. A session opened on rA afterwards runs "Be
  thorough.".
- **Cause**: rA's configuration points `style` at the tag `evals-<variant>`, and
  `PromoteTag` cuts the tag to 32 characters (`module/evals/promote.go:45-60`). Two
  variant ids that share their first 26 characters therefore share a tag. arbortest's
  deterministic ids (`00000000-0000-4000-8000-00000000000N`) always do. The second
  promote re-tags the prompt to its own version (`evals_promote.go:84`), and rA follows.
  On a real node the ids are random (`clock.go:23`, `uuid.NewString`), so a collision is
  unlikely. The root cause still holds there: a promoted revision runs whatever that tag
  names, so any later `TagPrompt` of `evals-<variant>` changes what rA runs.
- **The brief says**: B3, the promoted revision pins what the trial ran; §3.2, "no
  translation, no tag".
- **Closed by**: O2 (promote merges the text verbatim; no tag is minted).

### B12. Promote stages the live configuration, not the variant's base

- **Test**: `TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay`, `overlay_red_test.go`.
- **What happens**: front's temperature is 0.5 in r_base and 0.9 in the newest revision. A
  variant based on r_base overlays `style`. Its trial runs temperature 0.5. A session of
  the promoted revision runs 0.9.
- **Cause**: the host's `Promote` copies the app's live configuration
  (`evals_promote.go:77-78`) and stages it, with the overlay applied, onto the newest
  revision (`:105`). It keeps only the base's release.
- **The brief says**: B3, "A promoted variant's revision pins the same text, model and tool
  definitions its winning trials ran with". **The brief is not consistent here**. §3.2
  ("Promote is `merge(draft, variant.overlay)` … A pending draft is merged into") and §5
  ("merge the variant's overlay into the draft (creating one when none)") describe
  today's behavior: the overlay goes over whatever the draft or the newest revision says,
  not over the variant's base. **This row is the owner's to decide**. Option one: promote
  merges into the draft and B3 is reworded to "when the variant's base is the draft's
  base". Then the review flags any key in which the draft's base differs from the
  variant's base, and this test is restated. Option two: promote applies the overlay to
  the base revision's document and stages that, and this test stands as written.
- **Decided** (owner, 2026-10-24, `docs/2026-10-23-design-overlay.md` §3.2 and §11): option one with a
  warning, plus a choice. Promote's default merges over the draft's base (the newest
  revision) and answers with the key-by-key diff of the tested base against it (warning
  `base_moved`); `from: tested` stages the tested base's document plus the overlay, its
  reverts shown in the review. B3 now reads: the overlay's keys pin as the trial ran them,
  every other key is the draft's, and the diff is shown before the publish. This test is
  restated by O2 in two: the default form warns with the temperature in `base_diff`, and
  `from: tested` pins 0.5 as written here.
- **Closed by**: O2.

## Every row

| # | Assumption | Test | File | State |
|---|---|---|---|---|
| B1 | a value given as overlay or configuration runs the same request | `TestAPromptOrAModelGivenAsConfigurationOrAsOverlayRunsTheSameRequest` | `overlay_verification_test.go` | green |
| B1 | … and pins identically: no pin records a version or override that did not choose its text | `TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically` | `overlay_verification_test.go` | green (closed by O2, `684b3a5`) |
| B2 | every key a variant may patch promotes without translation | `TestEveryKeyAVariantMayPatchPromotesWithoutTranslation` | `overlay_verification_test.go` | green (closed by O2, `2c0a5ea`) |
| B2 | … a prompt's text as a configuration value (`prompt.{id}: {text}`) | the prompt subtest of `TestEveryKeyAVariantMayPatchPromotesWithoutTranslation`; `TestAVariantIsPromotedEndToEnd` | `overlay_verification_test.go`, `evals_promote_test.go` | green (O1's `{text}`, staged verbatim by O2) |
| B3 | a promoted revision pins the prompt and model its trial ran | `TestAPromotedVariantsRevisionPinsThePromptAndModelItsTrialRan` | `overlay_verification_test.go` | green |
| B3 | … and the tool definitions | `TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsTrialRan` | `overlay_verification_test.go` | green (closed by O2, `61e5a88`) |
| B4 | a run's cells resolve each pointer to one version | `TestARunsCellsResolveEachPointerToOneVersionForTheWholeRun` | `overlay_verification_test.go` | green (closed by O2, `1368e80`) |
| B4 | … and the run records the resolutions | `TestARunResolvesItsPointersOnceAtItsStart` | `module/evals/resolve_test.go` | green (O2, `1368e80`: `Run.Resolutions`, the summary's) |
| B5 | an agent's key on a plain actor is refused at publish | `TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish` | `usecase/overlay_verification_test.go` | green (closed by O1, `1a1cc70`) |
| B5 | (fixture) the same key on an agent is accepted; the overlay refuses the actor | `TestAnAgentsModelKeyOnAnAgentIsAccepted` | `usecase/overlay_verification_test.go` | green |
| B6 | a tool's model-facing name can differ from its declared name, and calls still reach the handler | `TestAToolsModelFacingNameReachesItsHandler`, `TestAToolsModelFacingNameInAnOverlayReachesItsHandler` | `overlay_tool_name_test.go` | green (new, O2, `29cf744`) |
| B7 | a configuration key, its console path and its CLI flag share one spelling | `TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole` | `cli/overlay_verification_test.go` | green |
| B7 | … and the overlay spells it the same way | `TestAnOverlaySpellsAKnobAsTheConfigurationDoes` | `cli/overlay_verification_test.go` | green (closed by O1's key map; moved by O3, `1fd7ae9`) |
| B8 | a draft inherits every key of its base revision unless changed | `TestADraftInheritsEveryKeyOfItsBaseRevisionUnlessChanged` | `usecase/overlay_verification_test.go` | green |
| B9 | the `service` prompt source has no implementation and no caller outside tests | `TestTheServicePromptSourceHasNoImplementationOrCallerOutsideTests` | `overlay_verification_test.go` | green |
| B10 | a tag moved after publish changes new sessions of that revision; the pin records the version | `TestATagMovedAfterPublishChangesNewSessionsAndThePinRecordsTheVersion` | `usecase/overlay_verification_test.go` | green |
| B11 | a promoted revision keeps running its variant's text | `TestAPromotedVariantsRevisionKeepsRunningItsText` | `overlay_verification_test.go` | green (closed by O2, `608c8b4`) |
| B12 | promoted `from: tested`, a revision is its variant's base plus its overlay | `TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay` | `overlay_verification_test.go` | green (closed by O2, `9eac64f`; the test as written, promoting from tested) |
| B12 | promoted from latest (the default), the overlay goes over the draft's base and the answer warns `base_moved` with the tested base's diff | `TestAPromoteFromLatestWarnsWithTheTestedBasesDiff` | `overlay_verification_test.go` | green (restated by O2, `9aefacc`) |

B6 had no mechanism at V0: lookups used the declared name and nothing else. O1 added
`tool.{name}.name` and O2 the mapping back (`loop/modelnames.go`): the model is shown the
tool and calls it by its model-facing name (`domain.LoopTool.ModelName`, set by the script
host from `SessionParams.ToolDefs`), and the loop maps the names at the model's boundary
only, so the ledger records the call under the declared name, the tool's identity
(guardrails, approvals, intercepts and a compare all read it). Two tools shown by one name
are `duplicate_name` (`req.invalid.overlay` in a variant, `req.invalid.settings` at
publish). The brief's example name, `search`, is a platform tool's (reserved), so the tests
rename `lookup` to `find_order`. Their tests are new, not restated from this pass;
`TestAToolTheAgentMayNotLoadIsNotOffered` holds `actor.{name}.tools.{tool}: false`.

B8's green test is over two documents: the environment's, tuned under agents, models,
guardrails, retention, steps and loop, and an override of `TONE`. A draft that changes one
var shows one change and publishes a revision that differs from its base in that value
only. That holds because the draft is the whole document and the publish writes
`SettingsPatch(base, draft)` as the overrides (`catalog/draft.go:249-266`). §3.2 keeps
this shape.

B9's test parses every non-test Go file. It finds no method `Resolve(ctx, app, id, ref)`
answering a `catalog.Prompt`, and the names `PromptSource`, `PromptSources` and
`WithPromptSource` appear only in their declarations (`catalog/prompts.go`,
`usecase/create_session.go`, `options.go`, `app.go`) and in the root's
`usecase.CreateSession{Prompts: deps.PromptSources}`. A stray non-test reference added once
made it fail. The SDK's `fromPromptService`, the lint's messages that name it, and the
apps' prompt docs are TypeScript and Markdown. O3 removes those; this test does not read
them.

## Noticed, not tested

These came up while reading or testing. They are not findings with tests. The task named
for each should look at it.

- **The overlay refuses what the configuration only warns about.** An overlay naming a
  prompt the release does not declare is refused (`unknown_prompt`, `domain/overlay.go:74`),
  while the same key in the configuration is a warning, `unused`
  (`catalog/revision_check.go:105-109`). §3.4 says a key naming nothing in the release "is
  a warning, `unused`", and lists the variant's creation among the places it is checked.
  For a variant over a known base, a refusal may be the better rule. O1 should state which
  rule applies and test it.
- **A model on an actor is probably pinned.** `resolveModels` walks every reachable
  definition, actors included (`usecase/create_session.go:1185-1222`), and merges
  `agents.<name>.model`. B5's accepted key is therefore likely pinned as
  `SessionParams.Models["two"]` on an actor that calls no model. This is harmless, but
  O1's check should make it impossible.
- **A failed promote leaves store writes behind.** It writes store versions and tags before
  it stages the draft, and a refused publish discards the draft but keeps the prompts
  (`evals_promote.go:79-84`, `:111`). **Resolved by O2** (`9aefacc`): a promote writes
  nothing but the draft (no prompt version, no tag) and publishes nothing, so there is no
  failed publish to clean up after; a refused patch leaves the draft as it was.
- **The usage read counts sessions, not revisions.** `PromptUsage` counts running sessions
  by pinned store version (`usecase/prompts.go:156`). §5 says the store's usage read
  "answers which revisions point at a version or a tag, as today". It does not do that
  today: the console derives revision pins from the newest eight revision views
  (`web/src/features/apps/prompts/usePins.ts`). This belongs to O2 or O4.
- **The schema is hand-written, not generated.** `catalog.SettingsSchema()` is written by
  hand, and a reflection test guards it against drift (`catalog/settings_schema_test.go`).
  §3.4 and §5 say "generated from the type as today". O1 should keep either the drift
  test or real generation.
- **The draft's diff already uses keys.** `catalog.DiffConfiguration` names changes by
  dotted JSON path (`agents.front.model.model`, `gateways[0].roles`), which is the shape
  §5's "diff by key" asks for, before the key space is flat.

## How to run the red tests

```
go test -tags overlay_red ./...
```

No red test is left. O3 moved the last, B7's overlay half
(`TestAnOverlaySpellsAKnobAsTheConfigurationDoes`), into `cli/overlay_verification_test.go`
and deleted `cli/overlay_red_test.go`, the last file under the tag; the root's
`overlay_red_test.go` was emptied and deleted by O2 (`9eac64f`), the usecase package's by
O1. The green tests and the
fixtures they share (`overlayNode`, `storePrompt`, `openTrialAt`, `stylePin`,
`promoteFixture`, `promote` in `overlay_verification_test.go`; `actorManifest` in
`usecase/overlay_verification_test.go`; `knobPath` and `leafKeys` in
`cli/overlay_verification_test.go`) run in the gate. Since O2, `promote` publishes the draft
a promote staged, as the operator, and answers the revision it minted as `revision`.

## Closed

| Assumption | Test | Commit |
|---|---|---|
| B5 | an agent's key on a plain actor is refused at publish (`domain.KindDetails` through `ValidateSettings`: `not_an_agent`, `req.invalid.settings`) | `TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish`, moved to `usecase/overlay_verification_test.go` | `1a1cc70` |
| B1 | a value pins identically whichever door it came in by: one resolution path, the revision's document with the overlay over it (`domain.Overlay.Effective`, `CreateSession.plan`) | `TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically`, moved to `overlay_verification_test.go` | `684b3a5` |
| B6 | a tool's model-facing name reaches its handler, the ledger keeping the declared name (`loop/modelnames.go`) | `TestAToolsModelFacingNameReachesItsHandler`, `TestAToolsModelFacingNameInAnOverlayReachesItsHandler` (new), `overlay_tool_name_test.go` | `29cf744` |
| B4 | a run resolves each pointer once at its start and every cell pins it (`Run.Resolutions`, `Host.Resolve`, `TrialSpec.Resolutions`) | `TestARunsCellsResolveEachPointerToOneVersionForTheWholeRun`, moved to `overlay_verification_test.go` | `1368e80` |
| B2 | every key a variant may patch promotes without translation: merged into the draft (`usecase.PatchDraft`), no store write, no tag | `TestEveryKeyAVariantMayPatchPromotesWithoutTranslation`, moved to `overlay_verification_test.go` | `2c0a5ea` |
| B3 | a promoted variant's revision pins the tool definitions its trial ran (`tool.{name}` in the document, pinned as `ToolDefs`) | `TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsTrialRan`, moved to `overlay_verification_test.go` | `61e5a88` |
| B11 | a promoted revision keeps running its text (staged inline, no movable tag) | `TestAPromotedVariantsRevisionKeepsRunningItsText`, moved to `overlay_verification_test.go` | `608c8b4` |
| B12 | `from: tested` stages the tested base plus the overlay; the default (`from: latest`) merges over the draft's base and warns `base_moved` with `base_diff` | `TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay`, moved to `overlay_verification_test.go`; `TestAPromoteFromLatestWarnsWithTheTestedBasesDiff` (restated) | `9eac64f`, `9aefacc` |
| B7 | the overlay spells a knob as the configuration does (`actor.front.model.model`: the overlay is a map of the document's keys, O1), and the CLI's `--set key=value` writes the same key (O3) | `TestAnOverlaySpellsAKnobAsTheConfigurationDoes`, moved to `cli/overlay_verification_test.go` | `1fd7ae9` |

After O1 (`db7e0d8`), two red tests pass under the tag without being moved, since O1's brief
leaves the rest of the red set to O2 and O3: B1's
`TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically` (the pin is `{text, from, version}`
under the declaration's key, and an overlaid prompt pins `from: "text"`, version 0, so no pin
names a version or a pointer that did not choose its text) and B7's
`TestAnOverlaySpellsAKnobAsTheConfigurationDoes` (the overlay is a map of the configuration's
keys: `actor.front.model.model`). Their tasks move them.

O2 (`684b3a5` to `9eac64f`) moved B1 and the rest of the root package's red set (B2, B3,
B4, B11, B12), each in its own commit with its assertions untouched; the fixtures that
changed are the `promote` helper (it publishes the draft a promote staged) and B12's
promote body (`{"from": "tested"}`).

## After the program (2026-10-25)

Every row of §4 and the two found past it (B11, B12) hold on main, each by the test the
"Every row" table names, all green; none is left under the tag. The end-to-end scenario,
`scnOverlayStory` (`scenario_overlay_test.go`, run as `OverlayStory` in
`TestScenariosInMemory`, `TestScenariosOnSQLite` and, under the integration tag,
`TestScenariosOnPostgres`; `58b88e0`, `ad6096c`), holds them together through the routes and
the CLI: the §3.6 story, `r12` published with `arbor settings set` and its
`prompt.support` at `store:support@stable`, two missed transfers harvested by hand into
cases (a `recorded transfer_to_human` check), three one-key variants added with `arbor
eval variant add --set`, a run with `--space` of the three keys that resolves `stable`
once at its start while the tag moves under its first cell (B4: every cell pins v1, the
run's `resolutions` say so, an inline text resolves nothing), the prompt variant ranked
first and promoted from latest with an empty `base_diff`, the draft reviewed (the one key,
verbatim) and published as `r13`, whose session pins the winner's text, model and tool
definition as its trial ran them (B1, B2, B3), a second promote over the moved base
answering `base_moved` with the diff naming `prompt.support` (B12, from latest), a third
from tested whose review reverts the pointer (B12, from tested), and a tag moved
afterwards changing a new session of `r12` but neither `r13` (B11) nor the run's cells
and resolutions (B10, B4).

| # | Holds by | State |
|---|---|---|
| B1 | `TestAPromptOrAModelGivenAsConfigurationOrAsOverlayRunsTheSameRequest`, `TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically`; the scenario | green |
| B2 | `TestEveryKeyAVariantMayPatchPromotesWithoutTranslation`, `TestAVariantIsPromotedEndToEnd`; the scenario | green |
| B3 | `TestAPromotedVariantsRevisionPinsThePromptAndModelItsTrialRan`, `TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsTrialRan`; the scenario (`r13`) | green |
| B4 | `TestARunsCellsResolveEachPointerToOneVersionForTheWholeRun`, `TestARunResolvesItsPointersOnceAtItsStart`; the scenario (the mid-run move) | green |
| B5 | `TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish`, `TestAnAgentsModelKeyOnAnAgentIsAccepted` | green |
| B6 | `TestAToolsModelFacingNameReachesItsHandler`, `TestAToolsModelFacingNameInAnOverlayReachesItsHandler` | green |
| B7 | `TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole`, `TestAnOverlaySpellsAKnobAsTheConfigurationDoes`; the scenario (`settings set` and `--set` write the same keys) | green |
| B8 | `TestADraftInheritsEveryKeyOfItsBaseRevisionUnlessChanged` | green |
| B9 | `TestTheServicePromptSourceHasNoImplementationOrCallerOutsideTests` | green |
| B10 | `TestATagMovedAfterPublishChangesNewSessionsAndThePinRecordsTheVersion`; the scenario (the move after `r13`) | green |
| B11 | `TestAPromotedVariantsRevisionKeepsRunningItsText`; the scenario | green |
| B12 | `TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay`, `TestAPromoteFromLatestWarnsWithTheTestedBasesDiff`; the scenario (both forms) | green |

The console (O4, `dd7ee12` to `803038d`) reads and writes the same keys: the Configuration
tab is one searchable key list staging each edit through `PATCH …/draft` (the JSON editor
its second view), an actor's keys open from Topology, Prompts stage a pointer with "Use in
configuration", the draft review lists changes by key with a prompt change's texts diffed,
the revision view shows each pointer as it resolves now and as it did at publish, the fork
and probe share one key editor over the variant prefixes, and promote offers Apply from
latest, Apply from tested and Cancel with `base_diff` and `base_moved`.

What was built differs from the brief in six places, each a choice within it. O4's: the key
list is the Configuration tab's default and the JSON editor its second view, under the
owner's 2026-10-07 decision that the configuration is a document edited as JSON and mainly by
the drafter (the integrator's call, easy to flip; `ConfigurationTab.tsx`'s header says so).
O1's: the
schema stays the hand-written tree with its reflection drift test ("Noticed, not
tested"), each field's `path` now its flat key; the overlay refuses a name the release
does not declare where the configuration warns `unused` (an overlay names its base's
release, which nothing precedes; the first "Noticed" item, decided that way). O2's: the
run's resolutions are keyed `<variant>.prompt.<id>` (`evals.ResolutionKey`), and the
ledger records a call to a renamed tool under its declared name, the model's name mapped
at the boundary only (B6). O3's: `arbor settings set` stages into the draft and
`--override` alone writes the overrides document directly, `--no-publish` gone (2026-10-25: `--override` is `arbor settings override`, `--publish` is `arbor draft publish`). The
scenario found no defect.
