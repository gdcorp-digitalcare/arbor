# `arbor:node`: Arbor's own API from actor code

**Design · built · written by the owner with Claude sessions.**

Three apps want the node's API from inside an actor (docs/scenarios/arborclaw.md
"From the operator's chair", "From the user's chair"; docs/scenarios/README.md
pattern 8): a health monitor reading stats and sessions, an assistant tuning its own
overrides and prompts, and a steward that watches another app's sessions and stages
drafts for it. Two hand-rolled clients would each need a token and the node's
address; one module calls the use cases in process, since they are protocol-agnostic
by design. An app never reaches its own node over HTTP (`arbor:http` refuses the
node's own address).

## 1. The grant

`arbor:node` is the one host module whose import is not its grant: acting on the node
with no bound would make any app an administrator. The environment document states
the policy (the `capabilities` setting is environment-only):

```json
{ "capabilities": { "arbor:node": { "scopes": ["admin:read"], "apps": ["self"] } } }
```

- `scopes`: coarse scopes (`domain.CoarseScopes`), validated. The module holds these
  and no others; each call needs its route's scope, read as the edge reads it
  (`domain.Identity.Holds`: `admin:write` implies `admin:read`, `settings:write`,
  `bundles:publish`; `sessions:read_all` implies `sessions:read`).
- `apps`: `self` (the importing app), `*` (every app) or app names; `[]` is none.
- `scopes` and `apps` on another module, or `hosts` beside them, are shape errors.

`catalog`'s requirements check reports `arbor:node` `refused` with "needs an
environment policy: capabilities.arbor:node with scopes and apps" when the bundle
imports it and the environment names no policy (or `true`, or no scopes); `absent`
when the node lacks it. Refused blocks a revision publish and session creation
(`auth.forbidden.capability`). A session pins the policy (`SessionParams.Node`), so the
module never reads the catalog for it.

The module acts as `domain.NodeIdentity`: subject `app:<app>`, audience `service`, the
policy's scopes. A session call resolves its caller through `usecase.Callers` and asks
it the route's action, as the edge does. Before anything runs, and without a record:

| Refusal | Code |
|---|---|
| a scope the policy lacks | `auth.forbidden` |
| an app the policy does not reach (a session's app read first) | `auth.forbidden.capability` |
| `stats({by: 'app'})` without `*` | `auth.forbidden.capability` |
| a structural change of the importing app (`labels.set`, `drafts.stage`, `drafts.publish`, `drafts.discard`) | `auth.forbidden.capability` |
| a `capabilities` key in a settings patch, or a draft whose capabilities differ from the app's | `auth.forbidden.capability` |

The last two carry the scenario's rule: an app may tune itself (settings, prompts, a
revision of its current release), only another app may change its structure, and an
app's policy is its operator's. `apps.list` lists only the apps the policy reaches.

## 2. The surface

```ts
import { node, isNodeError } from 'arbor:node';
node.stats({ app?, by?, window? }); node.sessions.find({ app?, status?, label?, partition?, limit? })
node.sessions.get(id) / costs(id) / ledger(id, { after?, limit? }) / terminate(id)
node.settings.get(app?, kind?); node.settings.put(app, patch, { kind?, publish?, note? })
node.prompts.list / get / put / tag; node.revisions.publish(app, { note?, release? }) / list
node.releases.list; node.labels.set / list; node.drafts.get / stage / review / publish / discard
node.apps.list(); node.nodes.list(); node.sheet(app)
```

Each answer is the route's own body: `httpapi` exports each route's view
(`StatsView`, `SessionsView`, `LedgerView`, ...), the handlers write them, and the
root's `appNode` (`node_module.go`) builds the same over `arbor.App`'s use cases.
`nodemod` takes the `nodemod.Node` interface, so its tests hand it a fake;
`arbor.WithNodeAPI` wraps it (a test's counter, an audit).

`settings.put` reads the document (redacted), merges the patch (RFC 7386), puts it on
the version read (a redacted credential keeps what is stored), then publishes a
revision of the release latest runs, strict, with the note (`PublishRevisionCmd.Note`,
new) unless `publish: false`. It runs under `settings:write`, as a draft's publish
does; `revisions.publish` alone needs `bundles:publish`, as its route.

## 3. Recorded, replayed, bounded

Every call is a recorded host call through `script.HostCalls`, exactly as
`arbor:http`'s: in a receive or a hook a step entry

```json
{"role": "host", "module": "arbor:node", "key": "sessions.find <sha256>", "n": 1,
 "method": "sessions.find", "app": "monitor", "args": {...}, "ms": 3,
 "result": {...} | "resultRef": "<artifact>" | "error": {"code", "reason", "retryable"}}
```

committed at once as a checkpoint; in a tool handler a `node.exchange` event on the
call's handle. The key is the method and the SHA-256 of the arguments in canonical
JSON. A resumed turn gets the recorded answer (or error) back without calling the use
case, reads and writes alike; a tool handler's calls re-run with the handler, the
at-least-once edge a non-idempotent HTTP call has. An answer over 16 KiB is an
artifact of the session. A settings patch and a draft's settings are recorded as the
API shows a document: literal credentials redacted, references kept. Counters
`node_calls` and `node_calls.<method>` (a refuse threshold refuses the call first), the
span `arbor.node.call` (`node.method`, `node.app`, the session facets), at most 8 calls
in flight per activation.

## 4. Left out

- Steward trials against recorded sessions: item 7 (the operator's loop).
- Outbound: apps on one node talk through the front door (a participant with a service
  token, or artifacts); no outbound target here.
- Routes, providers, fleet configuration, identities, archives and purges: no chair
  asked for them.
- A lint rule naming an import with no policy in the target environment (the
  requirements check says it at publish).
- The console's ledger line for a node entry (it shows the host entry raw).

## Built (2026-10-11)

As above: `domain` (`CapabilityPolicy.Scopes`/`Apps`, `NodePolicy`, `NodeIdentity`,
`SessionParams.Node`, `Identity.Holds`), `catalog` (the refusal, the schema),
`usecase` (the pin, the sheet's sentence, the publish note), `httpapi` (the views),
`nodemod/`, `node_module.go`, tsgen's typings, the tests in `nodemod/` and
`node_runtime_test.go`.
