# The SDK's type rules and what backs them at publish

**Report · stands · written by the owner with Claude sessions.**

2026-11-14. A survey of every rule the SDK's types enforce on a bundle (code a developer could write that is a type
error by design), and of what refuses the same thing when the type check does not run. A node runs the type check only
when it finds a `tsc` (`script/build/build.go`, `findTSC`; without one the check is skipped, `docs/tasks.md`'s P1 row on
it), and a bundle need not come from `bundle()` at all: the build reads whatever its default export's `manifest()`
returns, and the node calls its `activate()`. So the question for each rule is what holds without the types and
without the SDK's own code.

How it was made: every `@ts-expect-error` in `sdk/test` (fourteen, in `uses`, `connections`, `needconnection` and
`manifest` tests) as the index of intended refusals; a grep of `sdk/src` for `never`, conditional types, `unique
symbol` and string-literal unions on inputs; `bundle.ts`, `agent.ts`, `actor.ts`, `relay.ts`, `a2a.ts`,
`workspace.ts` and `modules/resources.ts` read through, and the modules' `Declare` methods. Then the claims about a
forged bundle were tested on a node (`forged_bundle_test.go`, the `TestForgedBundle…` tests).

## Three groups

Most type rules are repeated twice behind the types: by a `throw` in the SDK's builder, which fires when the node
evaluates the manifest at the build, and by `domain.ParseManifest` or a module's `Declare` at the publish. The
first can be skipped by a bundle that does not use the builder; the second cannot.

**No backstop at publish: 2, both harmless** (the two enums were drift and are fixed: the SDK's `api` and `reasoning` unions equal `domain.BuiltinModelAPIs` and `domain.ModelReasoningEfforts`, held by `TestTheSDKsModelUnionsAreTheNodesLists`). The type is stricter than the node.

| Rule | Where the type says it | What the node does |
|---|---|---|
| `uses.quality: null` | `sdk/src/bundle.ts` (`quality?: never`) | accepted, `module/quality/module.go` (`Declare` takes null) |
| `uses.schedules: null` | `sdk/src/bundle.ts` (`schedules?: never`) | accepted, `module/schedules/module.go` |

The two `null` cases declare nothing: a null declaration of a module that takes none is the same as no declaration.

**Backed at publish for a literal, at run time for the rest (2 calls).** A name of a connection the bundle does not declare, passed to `ctx.needConnection` or
`ctx.connections.status` (`sdk/src/connections.ts`, `DeclaredConnection`), and the same for `ConnectionName<B>`. It
is code inside a receive, so the manifest cannot see it; the build's lint rule `connections/undeclared`
(`script/build/lint_modules.go`, error, manifest stage) refuses a string literal name at the publish
(`req.invalid.params`, "lint failed", detail field `lint`), and `TestAnUndeclaredConnectionNamedByLiteralIsRefusedAtThePublish`
covers it with both calls. A name built at run time passes the publish. At the call the node refuses it
(`script/connections.go`, `connectionOp`): `not_found.connection`, not retryable, reason "the bundle declares no
connection "github" (uses.connections)"; the script sees a `ConnectionError` with `code`, `reason` and `retryable`.
`TestNeedConnection` (`script/httpmod/connections_test.go`) covers `needConnection`, and `TestAnUndeclaredConnectionNamedByLiteralIsRefusedAtThePublish` (root,
`forged_bundle_test.go`) drives both calls with a name built at run time.

**Backed at publish: about 22.** By a module or the node: `uses.quality`, `uses.schedules` and `uses.outbound` with a
declaration, `uses.coding` and `uses.console` with any key (each module's `Declare`, `usecase/modules.go` for
outbound); model `structured` and the reasoning values past the node's list (`domain/modelconfig.go`). By `domain`
and the SDK's throws both: `app` and `roots`; the session and its exposed entries; `partition.mode` and `from`; a
schedule's `kind` and `root`; HTTP `methods`; `http.auth.connection` naming a declared connection; a connection's
`as` and `provider`; `.principal()` and exactly one principal role; tools `loading`; a label's `type`; artifacts
`search` (`module/artifacts/declare.go`). By the SDK's throws alone, about the bundle's own code: an actor with no
receive, the tools' JS shapes, an a2a task's `onReply`, the removed `context()` options and `.notes()`.

## What a forged bundle can and cannot do

A bundle whose default export did not come from `bundle()` (a hand-written object, or a real bundle wrapped so its
`manifest()` says something else) is accepted by the build, and the allow-list walk (`script/allow.go`,
`checkAllowList`) finds no agents on it. It can skip the SDK's throws about its own code: an actor with no receive, the
tools' JS shapes, an a2a task's `onReply`. What that costs is bounded, and the bound has a ceiling: a behavior that
fails every time with no code (a plain throw) is run `lifetime.maxRetries` times back to back with no backoff, each
run a `turn_crashed` row, then the actor parks (`max_retries`), consuming the message and telling the outside with an
`error` outbox entry; its door is then shut (`conflict.parked`) until an operator unparks it, which starts the count
over. The default bound is 3; a manifest's own lifetime module, and the settings' `app.lifetime` and
`actor.<name>.lifetime`, may set 0 to 10, `domain.MaxRetriesCeiling` (decided 2026-11-14), and a higher count is
refused where each is checked (`domain/modules.go`, `LifetimeConfig.details`: `req.invalid.params`, code `range`, on
`agents.<name>.modules.lifetime.maxRetries`, `app.lifetime.maxRetries` or `actor.<name>.lifetime.maxRetries`; at the
build the manifest's refusal is one `manifest` diagnostic, "invalid manifest: maxRetries is how many times a crashed
turn is run again before the actor parks: 0 (the default, 3) to 10"). When both give a count, the settings win: a
lifetime the settings set for an actor is pinned on the session and replaces the bundle's lifetime module whole
(`domain.AppSettings.LifetimeFor`, `SessionParams.StampLifetime`), so a settings lifetime with no `maxRetries` takes
the default, 3, not the bundle's. An actor spends no model call, an agent one per run, and the session's budget
bounds that before the retries do (decided 2026-11-14): once the pool is spent, a crash that would be retried is not;
the turn ends in a final step with an `error` outbox entry `{code: budget_exhausted, reason, crash}` and a
`budget_denied` entry `{lever: retry}`, and the actor is not parked. An agent crashing after each model call, at the
ceiling of 10 and with a pool of 2.5 calls, makes three calls under either `on_exhausted`: under `refuse` the third
crosses the pool and its tool call and the next model call are refused (`budget.denied`), the turn ending `cap_refused`,
and the door then refuses the next message (`conflict.budget_exhausted`); under `finish`, where the pool is only a
notify threshold, the first two crashes are retried and the third, past the pool, ends the turn as the budget's (before
the rule: ten calls, 1000 of the pool's 250 micro-dollars, and a `max_retries` park). One turn's own spend under
`finish` is still not bounded by the pool: an open question, the owner's.

An actor with no receive is refused at its activation with its own code, `req.invalid.no_receive`
(`domain.NoReceive`, detail field `agents.<name>.receive`, code `required`; `script/vm.go`, beside the activation's
kind check, the receive read under the guard). A crash whose error is a `req.invalid` domain error that is not
retryable parks at once (reason `invalid`, decided 2026-11-14), with those that already did (`conflict.parked`,
`internal.request_invalid`, a typed reply past its retries): the no-receive actor parks at its first message after
one run, as does a receive that lets a host call's refusal through (`req.invalid.module`); a plain throw keeps its
retries, and so does a retryable error. The park and its `error` entry carry the crash, `crash: {code?, reason}` (the
reason one line of at most 300 bytes), and so does a `max_retries` park, read back from the last `turn_crashed` marker,
which records the same `crash` when it is written. The publish cannot refuse an actor with no receive, and no manifest field is added
for it: the manifest's wire shape says an actor is an actor (`kind`) but not whether its activation carries a receive,
which is the bundle's code, and a field would have to come from the SDK; the build never activates a definition (an
activation needs the host object of a session's actor; the allow-list walk reads only the SDK's own `agents` map, which
a forged bundle does not carry).

It cannot reach a host module it did not import: the `require` it evaluates with resolves only the
session's pinned imports, at each call, even when the bundle smuggles it out of its evaluation
(`script/modules.go`). It cannot hide an import from the capability check: the build replaces a manifest's own list
of imports with what esbuild saw (`script/build/imports.go`), and the session's open refuses one the environment
refuses (`catalog.CheckCapabilities`, `auth.forbidden.capability`). It cannot call a resource module its manifest
does not declare (`req.invalid.module`, the root's `moduleHost.Call` against the session's pinned uses), use a
connection it does not declare, or have a tool source run a tool its manifest's selectors do not name (`loop/loop.go`,
`buildTools`).

The tests: `TestForgedBundleReachesNoHostModuleItDidNotPin`, `TestForgedBundleCannotHideAnImportFromTheCapabilityCheck`,
`TestForgedBundleReachesNoToolItsManifestDoesNotSelect`, `TestForgedBundleNoReceiveParksAtOnceWithItsCode`,
`TestForgedBundleCodedInvalidThrowParksAtOnce`, `TestForgedBundlePlainThrowParksAfterMaxRetries` and
`TestForgedBundleRetryBoundStopsAtTheCeiling`; the budget's bound is `TestACrashingAgentStopsAtItsBudgetBeforeItsRetries`,
`TestACrashingAgentStopsAtItsBudgetUnderFinish` and `TestATurnThatFinishesPastItsPoolIsUnchanged`
(`crashing_agent_budget_test.go`); the ceiling in `domain` `TestAMaxRetriesAboveTheCeilingIsRefused`; the code at the
activation `TestAnActorWithNoReceiveIsRefusedWithItsCode` (`script/actor_test.go`); the crash policy in `runtime`
`TestAnInvalidErrorParksOnTheFirstCrash`, `TestARetryableInvalidErrorIsRetried`, `TestAMaxRetriesParkCarriesTheLastCrash`.

## What is owed and what is untested

Decided 2026-11-14: `lifetime.maxRetries` has a ceiling of 10, in the bundle and the settings alike. In `docs/tasks.md`: a
backoff between the retries of a crashed turn (P2), a settings lifetime replacing the bundle's whole (P2), and the
forged bundle's MCP path and `arbor:node` policy (P3).

Untested here: an MCP server the environment offers (the MCP source is asked by the same selectors as the Go tool
source the test uses, but no test configures one against a forged bundle); `arbor:node`'s policy with a forged
import (the pinned-import gate is tested, the policy's narrowing is not); the per-builder method chains of
`modules/host.ts` and `modules/subagents.ts`, read through their throws and the allow-list only.
