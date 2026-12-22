# `arbor:http`: recorded outbound HTTP from actor code

**Design · built · written by the owner with Claude sessions.**

> **Draft, 2026-10-10.** A design study, read-only against the code, for the
> most-wanted gap in `docs/scenarios/README.md`: every integration is a tool
> in an actor, and the sandbox has no `fetch` by design. Sections marked
> **Decide** need the owner's call; §9 is the reviewer's cut for a first
> version. Where this document and the code disagree, the code wins.

## 0. What the code already settles

- **Host modules.** Go exports resolved by `require` while the bundle loads.
  `script/modules.go:30-61` defines `HostModule` and `ModuleHost` (`VM`,
  `Handles`, `Async`, `Cost`, `Session`, `Manifest`); `NewModules` (`:87`)
  holds only crypto and prompt; `link` refuses a module the session did not pin
  at load (`SessionParams.Imports`, `script/vm.go`). Since 2026-10-10 the session
  pins every module its bundle imports: the import is the grant, and an
  environment's `capabilities` refusal refuses the session instead
  (`docs/2026-10-10-design-application.md` §5 "Built").
- **A recorded call** is `ctx.call` (`sdk/src/actorRuntime.ts:211-238`): it
  calls `effect('replay')` (`script/actor.go:290`), which checks the meter
  (`MeterView.Allows`, `domain/meter.go:428`) or returns the next recorded
  result, then `host.call('record')` (`script/actor.go:321`), which commits
  `{"role":"call","name","result"}` with `Checkpoint(Step{Recorded, Meter},
  CheckpointOpts{Call:true})`, under every commit policy
  (`domain/behavior.go:103-115`). On resume, `newActorTurn` and `resumeOf`
  (`script/actor.go:71-115`) rebuild the queue from `domain.UnfinishedTurn`.
- **Inside a tool handler there is no recorded call**: `replay` refuses when
  `e.a.scope != nil` (`actor.go:299`). The tool call is itself the record; its
  handle (`domain.ToolCall` / `StepCall`, `domain/toolcall.go:24-80, 351`)
  commits events and cost with the checkpoint that journals the result. The
  loop sets `out.meter = domain.ToolMeter(cost)` (`loop/calls.go:403`); a tool
  cannot add counters of its own today.
- **Model exchanges.** `domain.Exchange` (`domain/exchange.go`) is model-shaped
  (Purpose, Served, Policy, Usage, Streamed), stored as a session artifact
  (`model/exchange/exchange.go:35`), read by `usecase/get_exchange.go`
  (requires `ReadsLedger`), served at `GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}`.
- **Forks.** Tool modes (recorded, live, stubbed) are `domain/forkmode.go:17-28`,
  applied only by the loop (`loop/fork.go`); a fork reads the origin's
  artifacts through the fork chain (`loop/fork.go:257-300`).
- **Secrets.** `secrets.ResolveRef` handles `secret:<ref>` and `${NAME}`
  (`secrets/secrets.go:38`); only `model` may import `secrets`
  (`internal/boundaries/boundaries_test.go:68-69`). `script/*` may import only
  `domain`, `telemetry`, `script`, `jsonschema`, `textindex` (`:64`), so the
  resolver is injected as a closure.
- **Telemetry.** `arbor.http.<route>` is the inbound edge's span name, so the
  outbound span needs another layer name. Propagation installs TraceContext
  and Baggage (`telemetry/telemetry.go:137`); meter counters become metrics
  automatically (`telemetry/metrics.go:271`, `Metered`).

## 1. The TypeScript surface

```ts
import { endpoint, request, isHttpError } from 'arbor:http';

const billing = endpoint('billing');            // sync; throws if the bundle declares no endpoint "billing"
const res = await billing.get('/invoices/42', { query: { expand: 'lines' } });
if (!res.ok) ctx.log('warn', 'billing said no', { status: res.status });
const inv = res.json as Invoice;

await billing.post('/refunds', { json: { invoice: 42 }, timeout: '5s' });
await request({ endpoint: 'news', method: 'GET', url: 'https://www.nytimes.com/2026/10/10/x.html' }); // absolute URL: must match the endpoint's hosts
```

Declarations, generated into `arbor.d.ts` by a `HostModule` entry in
`script/tsgen/tsgen.go:45`:

```ts
declare module "arbor:http" {
  export type Method = 'GET'|'HEAD'|'POST'|'PUT'|'PATCH'|'DELETE'|'OPTIONS';
  export interface HttpInit {
    query?: Record<string, string | number | boolean | (string|number|boolean)[]>;
    headers?: Record<string, string>;        // Host, Content-Length, Connection, Transfer-Encoding, Cookie and the endpoint's credential header are refused
    json?: Json; body?: string | Uint8Array; // one of; at most limits.request_bytes
    timeout?: Duration;                      // default endpoint/node (10s), at most the node max (60s)
    maxBytes?: number;                       // lower the response cap
  }
  export interface HttpRequest extends HttpInit { endpoint: string; method?: Method; path?: string; url?: string }
  export interface HttpResponse {             // plain JSON: returnable from a tool or ctx.call
    ok: boolean; status: number; headers: Record<string, string>;   // lower-cased; Set-Cookie and credential-looking headers redacted
    contentType: string; bytes: number;
    text?: string;                            // textual bodies (UTF-8)
    json?: Json;                              // parsed when the content type is JSON
    bodyRef?: string;                         // non-text bodies, or text above the inline limit: an artifact of this session
    exchange: string;                         // the exchange record's ref (the console opens it)
    replayed: boolean;                        // served from the record (resume, fork); nothing was sent
  }
  export interface HttpError extends Error { code: string; reason: string; retryable: boolean }
  export interface Endpoint {
    get(path: string, init?: HttpInit): Promise<HttpResponse>; head(...): ...; delete(...): ...;
    post(path: string, init?: HttpInit): Promise<HttpResponse>; put(...): ...; patch(...): ...;
  }
  export function endpoint(name: string): Endpoint;
  export function request(req: HttpRequest): Promise<HttpResponse>;
  export function isHttpError(e: unknown): e is HttpError;
}
```

**In a receive or an agent hook** (`scope == nil`) each call is a recorded
call of its own; no `ctx.call` wrapper. The module checks the meter, sends,
writes the body and exchange artifacts, commits one checkpoint whose
recorded entry is the call (`CheckpointOpts{Call:true}`), and returns that
record to JS. Live and replay return identical values. Two calls under
`Promise.all` each get an occurrence number on the VM goroutine at call
time, so matching is deterministic whichever checkpoint commits first.

**Inside a tool handler** (`a.scope != nil`) the tool call is the record, as
for a Go tool:

```ts
.tool({ name: 'lookup_invoice', description: 'Look up an invoice.', params: {...},
  handler: async (args, ctx) => {
    const r = await endpoint('billing').get(`/invoices/${args['id']}`);
    return r.ok ? r.json : { error: `billing answered ${r.status}` };
  } })
```

The exchange is recorded as an event `http.exchange` (summary plus artifact
refs) on the call's handle (`sc.call.RecordEvent`, `script/effects.go:236-252`)
and commits with the tool's result; counters go on the call through a new
`StepCall.Count` (§5). If the node crashes mid-handler the handler runs
again, exactly as a Go tool does today (§8 Q1); an `Idempotency-Key` makes
that safe for unsafe methods.

**Errors.** A non-2xx status is not an error: `ok` is false and the caller
decides. These reject with an `HttpError` (a GoError with `code`, `reason`
and `retryable` as properties):

| Code | When | Retryable | Recorded |
|---|---|---|---|
| `req.invalid.http` (details carry `field`) | bad method, path escapes the endpoint, refused header, body over the limit, both `json` and `body` | no | no (nothing went out) |
| `not_found.http_endpoint` | the endpoint is not declared or pinned | no | no |
| `auth.forbidden.http_host` | URL host not in the endpoint's hosts; resolved IP is loopback, private, link-local or metadata and not allowed; cross-origin redirect | no | no |
| `conflict.cap_refused` | from `MeterView.Allows` | no | no |
| `unavailable.http_credential` | a secret ref did not resolve on this node | yes | no |
| `unavailable.http_timeout` | deadline exceeded | yes | yes |
| `unavailable.http_connect` | DNS, TLS, reset, refused | yes | yes |
| `conflict.http_response_too_large` | over `maxBytes` | no | yes |
| `conflict.fork_unrecorded`, `conflict.fork_destructive` | fork modes (§3) | no | no |

Transport failures are recorded so a resumed handler takes the same branch
it took the first time. `conflict.turn_final` from the checkpoint follows
the bridge's `cut` path (`script/bridge.go:79-93`).

**Timeouts.** A host op runs under the step's ctx, not under `HookTimeout`
(`docs/scripting.md:1320-1323`), so the module applies its own deadline: the
call's, else the endpoint's, else the node's default of 10s, capped at the
node max of 60s. It calls `Activation.MarkActive` at the start and end of
the call and every `StallTimeout/2` while it waits, so the stall watchdog
does not kill a slow but healthy call.

## 2. The grant

Three layers, matching the three kinds of settings
(`docs/2026-10-10-design-application.md` §5).

**The bundle declares endpoints, never secrets.** `bundle({ http })` in
`sdk/src/bundle.ts` becomes `Manifest.HTTP map[string]domain.HTTPEndpointDecl`
beside `Imports` (`domain/manifest.go:48-52`); the import itself is still
recorded by the build into `Manifest.Imports`.

```ts
bundle({ app: 'support', ...,
  http: {
    billing: { url: 'https://billing.ftai.example/api/v2', description: 'Billing',
               auth: { header: 'Authorization', prefix: 'Bearer ' },   // or { query: 'api_key' }, or { connection: 'billing' }; absent = no credential
               methods: ['GET','POST'], idempotency: 'Idempotency-Key', timeout: '10s' },
    weather: { url: 'https://api.weather.gov', methods: ['GET'] },
    news:    { url: 'https://api.nytimes.com/svc', hosts: ['www.nytimes.com'], auth: { query: 'api-key' } },
  } })
```

**A connection's credential** (`docs/2026-11-10-design-connections.md` §5, built 2026-11-10 in N3):
`auth: { connection: 'jira' }`, a connection the bundle declares (`uses.connections`; an
undeclared one refused at publish, `http.<name>.auth.connection unknown_connection`, and by
the SDK first, the name typed against the declared ones), alone (no header, prefix or
query: the token rides as `Authorization: Bearer`). Settings give no credential for it
(the requirements check needs none; `HTTPRequirement.connection` names it). At send the
module asks the credential seam (`Config.Credentials`, `domain.Credentials`) for the
calling actor's holder, in the declaration's order: a live token is the bearer, scrubbed
and redacted everywhere; the entry and the exchange carry `connection`, `holder` and
`acted_for` (the participant's subject, none for the app's or a partition's), never the
token; a 401 expires the connection; no token in a tool handler holds the call
(`HostCalls.Hold`, the loop's client hold with `{connection, url}`), in a receive or a hook
throws `unavailable.connection_needed` with `connection` and `url`; an actor no holder may
serve is refused, `auth.forbidden.connection_principal`. The span carries
`connection.name` and `connection.holder` (`arbor.http.held` on a hold).

`ValidateManifest` checks names (`^[a-z][a-z0-9_]{0,31}$`), that `url` is
`https://`, or `http://` only to a literal loopback in
development, the hosts patterns (exact, or `*.domain`) and the methods.
Lint: `http/import-without-endpoints` (warning) when `arbor:http` is imported
and nothing is declared; `http/unknown-endpoint` (error) on `endpoint('x')`
with a literal name the bundle does not declare.

**App settings hold the environment's values** (JSON, no store schema change). The
import is the grant (since 2026-10-10, `docs/2026-10-10-design-application.md` §5 "Built"; the
`imports` grant this section first proposed is gone): an environment may refuse
`arbor:http` with `capabilities: {"arbor:http": false}` or allow it only to some hosts,
`{"arbor:http": {"hosts": ["billing.ftai.example"]}}`, checked against the endpoints'
effective URLs by the requirements check (`capabilities.arbor:http refused`).

```json
{ "http": {
    "billing": { "url": "${BILLING_URL}", "credential": "secret:ftai/billing-token", "headers": { "X-Tenant": "${TENANT}" }, "timeout": "15s", "price_micros": 50 },
    "news":    { "credential": "${NYT_KEY}" } } }
```

New `AppSettings.HTTP map[string]HTTPEndpointSettings` (`domain/settings.go`,
beside `Imports` at `:41`). `credential` and header values are references only
since C2 of `docs/configuration-model.md` (2026-11-10): `secret:<ref>` or a text
carrying `${NAME}`, a literal refused where a document is written
(`format.secret_ref`); the redaction (`RedactSettings`, `ResolveRedactedSettings`,
`RedactParams`, `domain/redact.go`) still shows a ref verbatim and would show a
literal as `[redacted]`. Session creation pins
`SessionParams.HTTP map[string]HTTPEndpointPin` (decl merged with settings,
refs not values) beside `Imports` (`usecase/create_session.go:578-594`), so a
running session never sees a changed URL. Secrets are resolved only at use,
as `model/providers/providers.go:150-164` does.

**Node flags (the operator's, not the app's):** `--http-allow
<CIDR|host:port>,...` (private networks the node may reach), `--http-max-timeout`,
`--http-max-response-bytes`, `--http-max-request-bytes`; the secret
resolver through `WithSecretResolver` (`options.go:77`).

**Requirements check.** `catalog.RequirementsOf` (`catalog/requirements.go:120-130`)
gains `HTTP []HTTPRequirement{Endpoint, URL, URLSource ("bundle"|"settings"),
NeedsCredential, Credential (ref verbatim or "[redacted]"), Satisfied}`.
`CheckRevision` (`catalog/revision_check.go:48`) adds blocking details
`http.<name>.url required` (no URL anywhere), `http.<name>.credential required`
(the decl has `auth` and settings give no credential), and (since 2026-10-10)
`capabilities.arbor:http absent|refused`; warnings `http.<name> unused` (settings name
an undeclared endpoint) and `http.<name>.url private_host`. `catalog` is pure
(domain only), so the node-environment probe sits in the use case: the root
injects `EnvProbe func(ctx, value string) []string` over `domain.ExpandEnvRefs`
and `os.LookupEnv`; the sheet (`usecase/sheet.go:798-806` pattern) and the
requirements route report `http.<name>.credential missing_env` as a warning,
since another node may have it (§8 Q10). Session creation refuses only on
missing settings (`conflict.app_settings`, detail `http.<name>.credential`),
as for imports.

**Sheet and contract.** `DescribeAgents` is unchanged (imports are
bundle-level); the sheet's imports section shows `import arbor:http` plus one
row per endpoint: URL, where it comes from, credential ref or missing.

## 3. The record

**The step entry** (receive or hook scope) is one recorded entry with a new
role the kernel ignores (`docs/core-model.md`, "What a step records is the
behavior's own"):

```json
{"role":"host","module":"arbor:http","key":"GET https://billing.ftai.example/api/v2/invoices/42?expand=lines b=e3b0c442…","n":1,
 "endpoint":"billing","ms":182,"exchange":"art_…",
 "result":{"ok":true,"status":200,"headers":{"content-type":"application/json"},"contentType":"application/json","bytes":912,
           "json":{...} | "text":"…" | "bodyRef":"art_…"}}
```

`key` is method, canonical URL (credential query params removed) and the
SHA-256 of the request body; `n` is the occurrence of that key in the turn.
`role:"host"` is deliberately not `"call"`: `resumeOf` (`script/actor.go:95`)
keeps building only the strict `ctx.call` queue, and a second collector
builds `map[key][]record` for host entries, so HTTP made inside a `ctx.call`
never desynchronizes the outer call's strict order (on resume the outer call
is replayed and its inner record stays unused). Matching is lenient: same
key, next unused `n`; a call with no record runs live (§8 Q8).

**The exchange artifact** is a new `domain.HTTPExchange`, MIME
`application/vnd.arbor.http-exchange+json`, stored with
`ArtifactStore.Put(sessionID, …)`; `domain.Exchange`'s Served, Policy and
Usage are model-only, so it needs its own shape:

```go
type HTTPExchange struct {
  V int; Ref string; At time.Time; SessionID, AgentID, DefinitionURN string; Epoch int64; Step int
  ToolCallID string               // "" outside a tool handler
  Endpoint, Key string; N int
  Request  HTTPMessage            // method, URL (redacted), headers (redacted), content type, bytes, Body (≤ inline) | BodyRef
  Response *HTTPMessage           // status, headers (Set-Cookie and credential headers redacted), bytes, Body | BodyRef
  Redirects []HTTPHop             // status + Location of each hop followed
  LatencyMS int64
  Error *ExchangeError            // reuse domain.ExchangeError
  Replayed string                 // "" | "resume" | "fork:<origin session>"
}
```

**Redaction**, before anything is recorded or returned: the endpoint's
credential header and query parameter; any header
`domain.LooksLikeCredentialHeader` flags (`domain/redact.go:233`), plus Cookie
and Set-Cookie; every occurrence of a resolved secret value (8 characters or
more) anywhere in URL, headers or bodies, replaced with `domain.Redacted`.
Secrets never reach the ledger, the artifact, the span or the JS heap.

**Sizes.**

| Limit | Default | Behavior |
|---|---|---|
| Request body | 1 MiB | over it: `req.invalid.http` |
| Response body | 5 MiB | node flag; the endpoint or `maxBytes` may lower it; also lowered to `MeterView.Headroom("http_bytes_in")` (`domain/meter.go:443`) when a cap applies; over it: `conflict.http_response_too_large` |
| Inline body | 8 KiB of text or JSON | stored inside the step entry and the exchange |
| Above inline, or binary | | its own artifact (content-addressed, so it dedupes); entry and exchange carry `bodyRef` |
| Event payload | | 8 KiB inline keeps a tool-scope `http.exchange` event under `MaxEventPayloadBytes` (64 KB) |

Artifacts are written before the checkpoint: a crash in between leaves an
orphan artifact (session-scoped, deleted with the session), never a
committed record pointing at nothing.

**Replay.** On a resumed turn the module looks up `(key, next n)` in the
unfinished turn's host records; found, it reads `bodyRef` when needed and
returns `result` with `replayed:true`. The transport is not called, nothing
is counted again, nothing new is committed. A recorded error is rethrown as
the same `HttpError`.

**Forks.** The fork copies ledger rows up to `At`; host records in copied
steps point at the origin's artifacts, read through the fork chain: move
`loop.readArtifact` and `forkedFrom` (`loop/fork.go:257-300`) into
`domain.ReadArtifactThroughForks(ctx, arts, ledger, sessions, sid, params,
ref)` for the loop and the module both. New calls in a fork follow
`ForkOf(params).Mode()`: **recorded** serves an earlier record with the same
key from the actor's copied ledger, else `GET`, `HEAD` and `OPTIONS` run
live and unsafe methods are refused (`conflict.fork_unrecorded`); **live**
runs everything except unsafe methods (`conflict.fork_destructive`) unless
the endpoint decl says `forkSafe: true`; **stubbed** answers from
`stubs["http:<endpoint>"]`. In a tool handler the loop's fork logic decides
first, at tool granularity. (Superseded 2026-10-21 by the session's table of
intercepts, model.md §2.12 "Intercepts": an `http:<host>` row answers a call
with a stub or a fault where it would leave; a fork's new call to a host no
row names runs live; recorded is not built.)

**The console's call view.** The ledger pane renders `role:"host"` entries
as "HTTP GET billing /invoices/42 → 200 · 182 ms"; the inspector shows
`http.exchange` events under their tool call; both open the exchange
through a new route `GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}`
(`usecase.GetHTTPExchange`, same access as the model exchange:
`participants(ScopeSessionsRead, ActionLedgerRead)` and `c.ReadsLedger()`).
The drawer shows method, redacted URL and headers, status, timing,
redirects, the inline body or a link to the body artifact, and "replayed
from …". An endpoint with `price_micros` shows as the ext cost record
`http:<endpoint>` in the costs pane.

## 4. Limits and safety

- **Hosts.** A call names an endpoint. A `path` resolves against the
  endpoint URL and must stay under its origin and path prefix (`..`, a
  scheme or `//` are refused); an absolute `url` must match the endpoint's
  origin or one of its declared `hosts`. Only `https`, except `http` to an
  address the node explicitly allows.
- **Addresses (SSRF).** The host is resolved through an injected resolver.
  Refused by default: loopback, RFC 1918, CGNAT 100.64/10, link-local and
  169.254.169.254, unspecified, multicast, IPv6 ULA and link-local, and
  IPv4-mapped forms of all of these. The transport re-checks the dialed IP
  in `net.Dialer.Control`, which defeats DNS rebinding. The exemption is
  `--http-allow`.
- **The node's own API is not an HTTP target.** An app that reads its
  node's stats and ledgers or writes its overrides does it through
  `arbor:node`, a host module that calls the use cases in-process under a
  grant, on the same recorded-call seam as this module (§6). The use cases
  are protocol-agnostic by design, so the native path is less code than a
  loopback request, and it needs no stored token and no exemption from the
  address guard. The node's own address stays refused here.
- **Redirects.** At most 3; each hop re-checked against the host rules and
  the address guard; a cross-origin redirect outside the endpoint's hosts
  gets `auth.forbidden.http_host`; credential headers and query params are
  never forwarded cross-origin; a 303 becomes a GET; the chain is recorded.
- **Headers.** Callers may not set Host, Content-Length, Connection,
  Transfer-Encoding, Cookie or the credential header. Default `User-Agent`
  is `Arbor/<version>`.
- **Concurrency.** At most 8 in flight per activation (as
  `MaxParallelTools`) plus a node-wide semaphore (default 64); waiting is
  latency, not an error.
- **Caps** use the meter only (never sampled). An app caps the counters of
  §5 with the existing `settings.caps[]` (`counter: "http_calls.billing"`,
  scope session, thresholds refuse or stop); `Allows` runs before every call
  and a refusal means the transport is never called.
- **No automatic retries.** Retry is its own item ("Retry on a tool",
  `docs/tasks.md`). An `Idempotency-Key` is sent on unsafe methods when the
  endpoint declares one, derived from the id scheme `ctx.use` uses
  (`script/resources.go:71-82`): `tool:<callID>/<n>` or
  `turn:<agent>:<first msg>/<key>/<n>`, hashed.

## 5. Telemetry and cost

**Span** `arbor.egress.request`, a child of the step's span or of
`arbor.tool.call` (a new layer name, since `arbor.http.*` is the inbound
edge). Attributes: `Facets.Attributes()` plus new typed constants in
`telemetry/facets.go`: `http.endpoint` (Arbor's own id), `tool.call_id` in
tool scope, the OTel semconv keys `http.request.method`,
`http.response.status_code`, `server.address`, `server.port`, `url.path`
(never the query), `http.request.body.size`, `http.response.body.size`,
`error.type`, and `arbor.http.replayed` (`resume` or `fork`). A replayed
call still gets a span, so a trace shows where the result came from.
Nothing secret is ever an attribute.

**Propagation.** `traceparent` and `tracestate` on every call; baggage only
to `--http-allow` hosts (§8 Q11).

**Counters**, as `domain` constants beside `domain/cost.go`: `http_calls`,
`http_bytes_out`, `http_bytes_in`, and per endpoint `http_calls.<endpoint>`,
`http_bytes_in.<endpoint>`, added to the checkpoint's `Step.Meter`. In tool
scope they go through `StepCall.Count`, a new method on the `domain.StepCall`
interface (`domain/toolcall.go:351`, not a `Step` field);
`loop/calls.go:403` becomes `out.meter = domain.ToolMeter(cost).Plus(call.Counted())`.
Replayed calls add 0. All export as `arbor.meter.*` metrics through `Metered`.

**Cost.** An endpoint's `price_micros` is reported as an ext cost record
`http:<endpoint>` (`ModuleHost.Cost`, `script/vm.go:319`); in tool scope it
is added to the call (`sc.add`, as `toolCost` does at `script/effects.go:223`).
An unpriced call adds no `unpriced_calls`.

**Metric.** `Metrics.HTTPCalled(ctx, dims, endpoint, outcome, statusClass,
took)`: a latency histogram `arbor.http.client.duration` and an outcome
counter, mirroring `ToolCalled` (`telemetry/metrics.go:251`).

## 6. The Go shape

| Where | What | Size |
|---|---|---|
| `domain/httpcall.go` (new) | `HTTPEndpointDecl`, `HTTPEndpointSettings`, `HTTPEndpointPin`, `PinHTTP`; `HTTPExchange`, MIME, `DecodeHTTPExchange`; counter constants; `HTTPKey`; `ValidateHTTPDecls`, `ValidateHTTPSettings` | ~350 |
| `domain/manifest.go`, `settings.go`, `redact.go` | `Manifest.HTTP`, `AppSettings.HTTP`, `SessionParams.HTTP`; validation hooks; redaction | ~90 |
| `domain/toolcall.go` | `StepCall.Count(Meter)`; `ToolCallRecorder` keeps it | ~30 |
| `domain/forkread.go` (new) | `ReadArtifactThroughForks`, moved from `loop/fork.go:257-300` | ~70 |
| `script/modules.go`, `script/records.go` (new), `vm.go`, `actor.go` | the recorded-host-call seam on `ModuleHost` (below), the host-record collector in `resumeOf`, `MarkActive` and fork accessors | ~220 |
| `script/httpmod/` (new) | `module.go` (exports, argument parsing, `HttpError`); `client.go` (`Transport http.RoundTripper`, address guard, redirects, limits, propagation); `record.go` (redact, inline vs artifact, replay); `fork.go`; `config.go` | ~1,000 |
| `loop/calls.go`, `loop/fork.go` | `Counted()` into the outcome meter; the domain read-through | ~25 |
| `catalog/requirements.go`, `revision_check.go`, `settings_schema.go` | `HTTPRequirement`; details; the schema tree | ~200 |
| `usecase/create_session.go`, `sheet.go`, `app_settings.go`, `get_http_exchange.go` (new) | pin; sheet rows; env probe; exchange read | ~180 |
| `httpapi/server.go`, `handlers.go` | the route `exchange.http.get` | ~40 |
| `telemetry/facets.go`, `metrics.go` | keys; `HTTPCalled` | ~60 |
| Root: `http_module.go` (new), `behavior.go:63`, `builder.go:27`, `cli/build.go:52`, `options.go`, `config.go`, CLI flags | build `script.NewModules()`, `Register("arbor:http", httpmod.New(cfg).Build)`, `Modules:` to every loader (including the build's, or lint `imports/unknown-host-module` flags it); `WithHTTPTransport`, `WithHTTPResolver`; a resolver closure over `secrets.ResolveRef` | ~180 |
| `sdk/src/bundle.ts`, `types.ts`; `script/tsgen/tsgen.go` | `bundle({ http })`; `arbor:http` typings | ~150 |
| `web/` | ledger row, exchange drawer, inspector event row | ~250 |
| `docs/scripting.md` (host modules table at `:979-983`, a new "Outbound HTTP" section), `docs/model.md` §6 | docs | ~150 |

About 3,000 lines of production code and 2,200 of tests.

**The `ModuleHost` seam** is generic, so another module can record calls
the same way:

```go
type HostSite struct{ /* captured synchronously: the tool scope (or nil), occurrence counters */ }
Site() HostSite                                                    // on the VM goroutine, before Async
Replay(site HostSite, module, key string) (json.RawMessage, bool)  // the unfinished turn's host records
Allows(counters ...string) error                                   // a.meter().Allows
Headroom(counter string) (int64, bool)
Record(ctx context.Context, site HostSite, module, key string, entry json.RawMessage, m domain.Meter) error
   // tool scope: RecordEvent("<module>.exchange") + StepCall.Count; else Checkpoint(Step{Recorded, Meter}, {Call:true})
Active()                                                           // tc.MarkActive
Fork() (domain.ForkParams, bool)
ReadArtifact(ctx context.Context, ref string) ([]byte, error)       // through forks
Session/Agent/Epoch, Tracer, Metrics
```

**Import rules hold.** `script/httpmod` imports only `domain`, `telemetry`
and `script`; `secrets` stays the model's and the root's; nothing touches
`domain.Step` or `CoordinationStore`; `runtime` is untouched.

## 7. Test plan

No network in unit tests and no sleeping.

- **`script/httpmod` unit tests** with a fake `RoundTripper`, a fake DNS
  resolver, a fake secret resolver, `store/memory`'s ArtifactStore,
  `domain.SeededRandom`, an injected clock, and an injected `withTimeout`
  that cancels immediately. Path confinement, hosts patterns, the method
  list, refused headers; the credential applied and absent from the
  record, the exchange, the JS result and the span (including a secret
  echoed in a response body); inline vs `bodyRef`, binary, the limits, a
  `Headroom`-lowered cap; redirects; the address guard (127.0.0.1, ::1,
  10/8, 169.254.169.254, IPv4-mapped; `--http-allow` passes); meter refusal with
  the transport called 0 times; counters and `price_micros`; telemetry
  with an in-memory span recorder; the error codes and `retryable` values.
- **Sandbox tests in `script`** in the style of `protocol_test.go`: not
  granted fails the load; a granted receive's GET lands in state and one
  `role:"host"` entry with `CheckpointOpts{Call:true}`; `Promise.all` of
  two identical GETs gives `n` 1 and 2; HTTP inside `ctx.call` replays
  correctly on resume; a tool handler's `ToolCallRecorder` receives the
  `http.exchange` event and `Count` carries the counters; `HookTimeout`
  does not cut an in-flight call; `isHttpError` and the codes in JS.
- **The replay test, the key one.** A turn's receive does a GET and then
  fails (or `FailNextCommit` through `arbortest`); a fresh activation
  whose ledger holds the unfinished turn: transport count stays 0; the
  result deep-equals the live one with `replayed:true`; `bodyRef` content
  comes from the ArtifactStore; the meter has no second increment; a
  recorded `unavailable.http_timeout` is rethrown with the same code. The
  same at runtime level as `runtime/http_fault_test.go` with
  `WithHTTPTransport(fake)` and `FailCommitWhen`.
- **Fork tests.** A fork after a recorded call is served from the origin's
  record through the domain read-through (transport 0, `replayed:"fork:…"`);
  recorded mode runs a new GET and refuses a new POST; live mode refuses a
  POST unless `forkSafe`; a stub answers; `loop/fork_test.go:380` stays green.
- **Other packages.** domain validation, pin merge, redaction round-trips,
  `HTTPKey` stability, `DecodeHTTPExchange` refusing another MIME; catalog
  `RequirementsOf` and `CheckRevision` cases (the schema tests pick up the
  tree); usecase pins refs never values, refuses a missing credential with
  `conflict.app_settings`, `GetHTTPExchange` 403 without `ledger.read`, the
  sheet's `missing_env`; httpapi `Access` on the route; `ui_test` on the
  `/v1` literal; tsgen `HostModuleNames`; lint `http/unknown-endpoint`.
- **Contract suite.** No kernel store is touched; `coordtest` unchanged. One
  `catalogtest` round-trip of a settings record with an `http` block so
  SQLite and Postgres prove it survives. Under the `integration` tag, a real
  `httptest.Server` on loopback through the default transport: refused by
  default, allowed with `--http-allow 127.0.0.1/32`.

## 8. Open questions, each with a recommendation

1. **A crash inside a tool handler re-runs its HTTP.** The tool call is the
   unit of record and the loop journals results in call order. Accept in
   v1, send `Idempotency-Key` on unsafe methods, document it.
2. **Exchange route: a sibling or a generalized one?** A sibling
   `GetHTTPExchange`; generalizing `GetExchange` would ripple through the
   web types and the Langfuse sink.
3. **Endpoint declarations in `bundle({ http })` or under `uses`?** `uses`
   is for resource modules; a typed `Manifest.HTTP`, since requirements
   need typed knowledge. Generalize to `Manifest.ImportDecls` if a second
   host module needs declarations.
4. **Fleet-level shared credentials.** App settings now; a "connections"
   record beside `catalog.Provider` later.
5. **The node's own API.** Not through this module; `arbor:node` calls
   the use cases natively (§4).
6. **Per-endpoint counters.** Keep both the global and the `.<endpoint>`
   counters; "at most 100 billing calls per session" is the cap the support
   scenario wants.
7. **Should a non-2xx status throw?** No; match `fetch`.
8. **Strict vs lenient replay matching.** Lenient, plus a `warn` log and an
   audit note on an unmatched record, since an HTTP call's identity is its
   content.
9. **Streaming and large downloads.** None in v1; the 5 MiB cap stands.
10. **Env probe in a fleet.** A warning only (`missing_env`), plus
    `unavailable.http_credential` at call time, retryable on another node.
11. **Baggage outbound.** Always `traceparent` and `tracestate`; baggage
    only to operator-allowed private hosts. A refinement of the
    rule in CLAUDE.md.
12. **Rate limiting beyond caps.** A node-wide in-flight semaphore now; a
    per-endpoint `rate` as middleware later.
13. **Whether the build's loaders should know `arbor:http`.** Yes, through
    one root helper `hostModules(cfg)`, so lint and manifest extraction
    agree with the node.

## 9. The reviewer's cut for a first version

The capstone's first slice (`docs/tasks.md`) needs two GETs with a query
key, recorded and replayed, under a cap. Build in this order and stop
after the third item until a scenario pulls the rest:

1. The surface (§1), the bundle declaration and the settings values (§2),
   the record and replay (§3 without forks), the address guard, hosts and
   headers (§4), the counters and the span (§5). Same-origin redirects
   only; no `price_micros`.
2. The requirements check and the sheet rows (§2), so a deploy says what
   the environment lacks.
3. The ledger row and the exchange route; the drawer can wait.
4. Forks (§3), `price_micros`, the web drawer, the per-endpoint rate:
   each when a chair asks. `arbor:node` is its own item, native, never an
   endpoint of this module.

That is roughly two thirds of §6, and every later item adds without
reshaping what the first three built.

## Built (2026-10-10)

Items 1 to 3 of §9 landed. `bundle({ http })` (`Manifest.HTTP`), `settings.http`
(`AppSettings.HTTP`, redacted on read) and the session's pin (`SessionParams.HTTP`,
references kept); `script/httpmod` with `endpoint`, `request` and `isHttpError`; the
recorded-host-call seam (`script.HostCalls` on `ModuleHost.Calls`: role `"host"` entries,
their own collector on resume, `http.exchange` events and `StepCall.Count` in tool scope);
the address guard, hosts, headers, same-origin redirects, the counters and the span
`arbor.egress.request`; the requirements check, the revision check's details and the
sheet's rows with `missing_env`; `GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}`
(`usecase.GetHTTPExchange`) and the ledger pane's one line. Where the build departs from
this study: a missing URL or credential refuses a session (`req.invalid.settings` through
`catalog.CheckCrashRisk`), not `conflict.app_settings`;
the script reads a textual body whole, the record inlines it only up to 8 KiB and a
replay reads the rest back from its artifact; past three redirects the last response is
the answer; the module marks the turn active at a call's start and end only (the stall
timeout, 2 minutes, outlasts the 60-second maximum). Not built: the lint rules
(`http/import-without-endpoints`, `http/unknown-endpoint`), the `HTTPCalled` latency
metric, `HTTPExchange.Replayed`, and everything of item 4: forks (§3), `price_micros`,
the exchange drawer and the inspector's event row, the per-endpoint rate.
