# Arbor

[![CI](https://github.com/loaapp/arbor/actions/workflows/ci.yml/badge.svg)](https://github.com/loaapp/arbor/actions/workflows/ci.yml)

Go runtime hosting conversational agents as durable, message-driven units.
It belongs to the Orleans, Temporal, and Durable Functions family, not the
Erlang one: an agent is a row, nothing runs between turns, and every message
is in one ledger. It fits work whose latency is dominated by model calls.
The agreed model is in `docs/model.md` (start with §0); working principles in `CLAUDE.md`.

## Status

Version 0.3.0 is the first public release and it is usable: you can run an app on a node of
your own and talk to it (`docs/getting-started.md` takes you from nothing to an agent
answering in your terminal). It is not 1.0. Until the first production release a newer build
may refuse a database an older build made (`conflict.schema_outdated`): delete the database, or
on Postgres run `arbor admin migrate`. The release notes are in `docs/releases/v0.3.0.md`.

## Install

```sh
brew tap loaapp/tap
brew install arbor
arbor --version
```

The tap builds for macOS on Apple silicon and for Linux on x86-64 and ARM64. Each release
also carries the binaries as gzipped tars and a `checksums.txt` (see "Releases" below).
To build from source instead, clone the repository, then `make build` (it needs Go, Node and
pnpm and builds the console, the client and the binary into `bin/arbor`) and `pnpm -C sdk
install` (TypeScript for the type check). `docs/getting-started.md`, "Installing from the
source", has the steps.

## Run locally

```sh
make build
./bin/arbor serve --app examples/care-ts --settings examples/care.settings.yaml
                                               # local profile (SQLite under ~/.arbor): builds the app
                                               # from its sources, publishes it as "latest" when it
                                               # changed, puts the app's settings, serves :8080
# the cluster profile, on Postgres and Redis:
brew services start postgresql@17 redis
./bin/arbor admin migrate                      # applies embedded sql/ to $ARBOR_POSTGRES_URL
./bin/arbor node --app examples/care-ts --settings examples/care.settings.yaml
```

Arbor accepts app **sources** only: a node compiles every version itself
(`--app <dir>` at boot, repeatable or `ARBOR_APPS=a,b`; `arbor deploy` from a
project against a running node; the editor in the UI) and stores the
sources and a source map with it, so a hook's error reads in `app.ts` lines.
`arbor build <dir>` checks an app locally and never publishes
(`docs/scripting.md` "Build and publish").

An app lives in a project directory (`docs/2026-10-10-design-application.md` §3, §6,
§7): `arbor init --name hello` writes one that runs, `arbor dev watch` runs
it on a local node of the project's own and republishes it on every change,
`arbor env set --name test --host https://test.example` and `arbor env login
--env test --code <invite>` name a node, `arbor deploy --env test` ships it
there, and `arbor session open|send|follow` talks to it from the shell.
`arbor docs search <words>` searches these documents, shipped in the binary.

A bundle declares the forest and which of its roots the outside reaches; settings
(`examples/care.settings.yaml`) say who holds each participant role (the role map,
which with each exposed root's gate decides who may open a session) and supply the
bundle's vars. Change settings any time without a release:

```sh
OPERATOR=$(./bin/arbor admin token --audience employee --scope admin:read --scope settings:write \
  --scope sessions:create --scope sessions:read --scope sessions:write)
./bin/arbor settings replace examples/care.settings.yaml --token $OPERATOR
./bin/arbor settings get --app care --token $OPERATOR
```

There is no split in notional role between an app creator and a bundle
creator (`docs/model.md` §6 "Roles"): `bundles:publish` (building with
`publish: true`, moving a label) and `settings:write` (an app's
settings, fleet config, app notes) are the same coarse role seen from two
angles, and a token can hold either, both, or `admin:write`, their union
(plus `admin:read`) for one caller who needs everything:

```sh
DEVELOPER=$(./bin/arbor admin token --audience employee --scope admin:read --scope bundles:publish \
  --scope sessions:create --scope sessions:read --scope sessions:write)
echo "$DEVELOPER" | ./bin/arbor env login --env test --token-stdin   # in a project (arbor init) with a test environment
./bin/arbor deploy --env test                                          # bundles:publish; 403 on a settings put
```

In another shell (every `session`/`admin` command takes flags, not positional
arguments — `--session`, `--agent`, `--text`, `--app`, ...; outside a
project, `--server` names the node):

```sh
SID=$(./bin/arbor session open --server http://localhost:8080 --app care --root front)
                                                # anonymous: the session id on stdout, roots and token on stderr
export ARBOR_TOKEN=<token>                      # from that output
./bin/arbor session chat --server http://localhost:8080 --token $ARBOR_TOKEN --session $SID --text "hello"
                                                 # posts the message and tails the reply live, in one
                                                 # command: deltas as they stream, then the reply.
                                                 # --agent defaults to the session's entry root; omit
                                                 # --text to open a REPL (read a line, send, tail, repeat)
./bin/arbor admin session get --session $SID --token $ARBOR_TOKEN
./bin/arbor session terminate --session $SID --yes --token $ARBOR_TOKEN

SVC=$(./bin/arbor admin token --audience service)
./bin/arbor trace session $SID --token $SVC   # spans + logs by facet
```

`--input k=v` on `session open` is validated as the app's declared inputs once
settings are put (`usecase/validate.go`'s `validateInputs`, called from
`usecase/create_session.go`): `examples/care-ts` declares `customer_id`
(`inputs: { customer_id: 'string' }`), so `./bin/arbor session open --app
care --root front --input customer_id=c-123` is the shape that passes — flat keys, no
`"inputs"` wrapper, checked against the pinned version's declared inputs;
omitting `--input` (as above) passes too, since the input is not required.

Arbor runs in two profiles from the one binary (`docs/model.md` §16). The
**local** profile needs no Postgres or Redis: `arbor serve --data-dir ~/.arbor`
keeps sessions, agents, the ledger, bundles and settings in SQLite (`arbor.db`)
and artifacts beside it, and a killed process resumes its turns from the
journal on the next start. `arbor run` (below) is the same profile for one
task. The **cluster** profile is `arbor node` × N on Postgres and Redis. Store
selection is `--store memory | sqlite[:path] | postgres://…` and `--ephemeral
memory | redis:<addr>`; `--in-memory` is the memory pair, for tests.

## TLS

The node serves HTTPS whenever it has a certificate: `--tls-cert`/`--tls-key`, or
mkcert's files dropped into `certs/` (gitignored): `mkcert -cert-file certs/localhost.pem
-key-file certs/localhost-key.pem localhost 127.0.0.1 ::1`, plus `cp "$(mkcert -CAROOT)/rootCA.pem" certs/`
so the CLI trusts it too. Plain HTTP is allowed on loopback only; a node listening on
other interfaces without a certificate refuses to start unless told `--insecure-http`.
HTTP/2 is negotiated under TLS, so one connection carries every live view a page opens.

## The UI

The session page has a **Chat** tab: talk to an exposed agent from the browser and watch the reply stream in, with spawns, reports and denials as quiet lines between the bubbles; the sessions page creates sessions. No CLI needed to drive a conversation.

Arbor's API lives at the root, `/v1/…`; the operator UI is at `/ui/`, the
health probe at `/healthz`, and `/` redirects to the UI (`docs/model.md` §6
"URL layout").

Every node serves the operator UI at `/ui/` beside the API: the sessions list,
a session's forest with each agent's status, phase, epoch, residency and
spend, the ledger as it happens (messages, steps, streamed text), a step
inspector, the cost tree, and this node's traces for the session. It reads
only the `/v1` routes. This node's metrics (process, runtime, model calls,
tokens, spend and latency, tool calls by outcome; dimensioned by node, app and
definition, never by session) are at `GET /v1/admin/metrics` and go to the
OTLP collector with the traces and logs when `--otlp` is set. The operator
pages read them as views, `GET /v1/admin/views/{process|runtime|llm|tools|sessions}?window=5m|15m|1h|24h&by=…&scope=node|fleet`:
rows for tables and series for sparklines, for this node or summed across
the fleet (`GET /v1/admin/views` lists them). On the local profile (`arbor serve`) open
http://127.0.0.1:8080/ui/ with nothing to configure; elsewhere paste an
operator token once.

The UI is a React app in `web/` (Vite, TypeScript, Mantine). `make web`
installs the pnpm workspace and builds it into `ui/dist`, which `ui/ui.go`
embeds, so `make build` (which runs `web` first) yields one binary carrying
the UI. A binary built with `go build` alone still answers `/ui/` with a page
saying how to build it. For development, run the loop in two terminals:

```
cd my-app && arbor dev watch     # the project's node on its port (dev.port, default 8787)
make web-dev                     # in this repo: Vite on 5173, serving /ui/ with hot reload
```

with `dev: { ui: http://localhost:5173 }` in the project's `arbor.yaml` (or
`arbor dev watch --ui-dev http://localhost:5173`, or `ARBOR_UI_DEV` in its
`.env`): the node proxies `/ui/` to Vite, so the hot-reloading console lives on
the node's own origin, and `dev watch` prints `Console: <host>/ui/ (proxied to
…)`. `arbor serve --ui-dev …` does the same for a node outside a project. Vite
alone serves the app on http://localhost:5173/ui/ and proxies `/v1` to a
running node (`ARBOR_API`, default `http://127.0.0.1:8787`). Inside the project
every `arbor` command, the operator's included, talks to that node unless
`--env` or `--server` says otherwise. See `web/README.md`.

## Run an app to completion

`arbor run` is the single-node deployment in one command: it builds a
TypeScript app's sources in-process through the same build use case a node
runs (no node.js needed), which stores the version in an in-process store,
creates a session, posts your task to the entry root, streams what the agent
says, and exits by the result. Nothing else needs to be running.

```sh
./bin/arbor run examples/care-ts --settings examples/care.settings.yaml --task "renew example.com"
./bin/arbor run examples/care-ts/app.ts --settings examples/care.settings.yaml --task - < task.txt --json
```

`--until reply` (the default) exits 0 once the entry root answers the task;
`--until closed` waits for the session to close and exits by its outcome
(succeeded 0, failed 1, cancelled 2); `--timeout` exits 124. `--input k=v`
sets `params.inputs`, `--as customer|employee|service` picks the caller's
audience, and the model flags are the same as `arbor node`'s.

## Tools

Bundles select tools by name or prefix (`.tools('filesystem.*')`); the node
resolves them against its tool sources. Platform tools and the bundle's own
handlers are always there; MCP servers come from a tools file
(`--tools examples/tools.yaml`): each server's tools are offered as
`<server>.<tool>`, its annotations decide what a crash mid-call does on
resume, and one session per server is shared across turns.

Every tool call is a cost record beside the model's. A tool that knows what
its call cost says so (an MCP server through `_meta.cost_micros`, a bundle
handler through `ctx.cost(micros)`); one that does not is priced by name from
the sheet's `tools:` entries (`arbor admin price set sheet.yaml`, no deploy);
the rest are recorded unpriced, never as zero.

Every model call is also recorded as made: the request sent and the response
that came back (with any fallbacks and retractions) are stored as an artifact
of the session, its ref on the call's cost record (`steps[].cost.calls[].exchange`),
and read with `GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}`; `--exchanges off` turns it
off; `arbor.WithExchangeSink` adds sinks in code. Langfuse is reached through the OTLP exporter (below).

## Costs and budgets

Spend is settled at every step commit and rolled into the agent and the
session; `GET /v1/apps/{app}/sessions/{id}/costs` (and the UI's Costs tab) shows each
agent's own and inclusive spend, split model and tool, all re-derivable from
the step rows. A session may carry a **pool** (`budget_micros` on create, or
`settings.budget.session_micros`) and each child a **cap** (a subagent
template's `capMicros`); the store clamps a child's cap to its parent's
headroom at the spawn, so no agent can hand out more than it has. As the pool
fills, modes drive the platform's levers before they touch the conversation:
`conserve` (80%) shrinks new children and compacts sooner, `wrap_up` (95%)
denies spawns and tells the model to prefer concluding (a directive, never a
number), `exhausted` also skips maintenance. A turn already talking to a
person always finishes.

## Memory and compaction

The model sees a window of recent items, and nothing that leaves it is lost.
A tool result over 4 KB is stored once as an artifact and journaled as a
placeholder; `remember(key, text)` (opt in with `.context({ remember: true })`)
keeps a fact. Both are rows of the agent's **working memory**, an index
shown to the model with a `recall(key)` tool that brings an entry back for the
current activation only. When the journal outgrows the window, the oldest
items are folded into one summary on a cheap model (`.context({ maintenance:
'small-model' })`): the summary carries the epochs it covers, the covered
transcript as a recallable artifact, and the recall table as of then, so
compaction is deferred retrieval, not deletion.

## Models

Every model call goes through the gateway (`docs/model.md` §17): providers
on their official SDKs, a circuit breaker per endpoint, fallback candidates,
and cost on every attempt. The node's model flags are the base layer every
agent runs on unless app settings or the bundle say otherwise:

| Server | Flags |
|---|---|
| Ollama (default) | `--model qwen3.8:27b --model-base-url http://localhost:11434/v1 --model-api responses` |
| llama.cpp / Bonsai / mlx_lm | `--model <name> --model-base-url http://localhost:11435/v1 --model-api chat` |
| Anthropic | `--model claude-sonnet-5 --model-base-url https://api.anthropic.com --model-api anthropic --model-api-key $KEY` |

Complete settings files for Ollama, llama.cpp, the Cloudflare AI Gateway and a
corporate gateway are under `examples/settings/`; each is the per-environment
layer over `examples/care-ts` (endpoints, keys, fallbacks, budgets), never
the bundle's business.

A model config's `api_key` or a header value may name a reference instead
of holding the secret: `${LLM_GATEWAY_API_KEY}` (the node's own environment) or
`secret:<ref>` (through the node's secret resolver, `arbor.WithSecretResolver` in code;
env-backed, `secrets.Env`, by default). Settings are put, stored and
shown back with the reference as written — never the secret — and it is
resolved only where the gateway builds that endpoint's client. `GET
/v1/admin/apps/{app}/settings` shows a reference verbatim and a literal the
operator typed as `[redacted]`; putting `[redacted]` back (an editor's
round trip of what it was shown) keeps the value already stored there.

Every agent has `get_time`; the demo tools `echo` and `wait` (used by the failover demo) are offered only with `--demo-tools` / `ARBOR_DEMO_TOOLS=1`, never to a real agent by default.

An agent with instructions and no hooks runs every turn through the loop;
`arbor node --behavior echo` is a test double that answers each message with
itself.

The demos read the same settings from `OPENAI_MODEL`, `OPENAI_BASE_URL`, and
`OPENAI_API_STYLE`. Bonsai-8B (1-bit, ~140 tok/s on an M-series Mac) runs the
whole failover demo in under a minute:

```sh
OPENAI_MODEL=bonsai OPENAI_BASE_URL=http://localhost:11435/v1 OPENAI_API_STYLE=chat ./scripts/demo-failover.sh
```

## Fleet config

A node's internal knobs (idle residency, max residents, stall and turn
timeouts, the loop's call bounds, the event window, the exchange record) are
listed at `GET /v1/admin/config` with each node's effective value and a drift
flag, and set fleet-wide with `PUT /v1/admin/config/{key}` `{"value": "3m"}`
(`DELETE` hands a key back to each node's flags). Live knobs apply within one
reflect interval (2 s); boot-only ones (poll interval, lease TTL, reflect
interval) show as drift until the nodes restart. `--tunables static` makes
the settings read-only (every node runs its flags). Each node's version
(build, commit, and the ECS/Kubernetes image and task when deployed there)
is on `GET /v1/admin/nodes`; `make build` stamps it, `arbor --version`
prints it.

## Releases

A `v*` tag publishes a GitHub release (`.github/workflows/release.yml`): the
binary for macOS arm64, Linux arm64 and Linux amd64, each a gzipped tar, and
`checksums.txt` (SHA-256); the Homebrew tap (`loaapp/tap`) is updated from the same release. Tags only; nothing is published from a branch.
The tagged commit must have passed CI: a tag pushed while CI is still running
is released when CI passes, and a tag on a commit CI failed or never ran on is
not released. A tag with a hyphen (`v0.3.0-rc1`) is marked a prerelease.
`gh workflow run release.yml -f tag=v0.3.0` releases an existing tag by hand,
under the same rule.

```sh
git tag v0.3.0 && git push origin v0.3.0        # publish
gh release download v0.3.0 -R loaapp/arbor -p '*darwin-arm64*'
tar -xzf arbor-v0.3.0-darwin-arm64.tar.gz && ./arbor --version
```

`make release` builds the same archives into `dist/` locally. A binary
fetched through a browser is quarantined by macOS
(`xattr -d com.apple.quarantine arbor`); one fetched with `gh` is not.

## Observability

- **Metrics**: one typed set of OTEL instruments (`telemetry.Metrics`) for the
  process, the runtime, model calls and tools, exported over OTLP and kept
  in memory for a day; every series is dimensioned by node, app and agent
  definition only, never by session or agent id. The admin views
  (`/v1/admin/views/...`) project them into tables and sparklines per node
  or across the fleet; per-session rollups come from the ledger's cost
  records (the `sessions` view).

Every model call is kept as an exchange (what was sent, what came back, usage,
cost, latency); the artifact store is its record of truth, journaled under
the call's session, and further sinks (`arbor.WithExchangeSink`) only ever get a
copy. `--exchanges off` turns every sink off.

Langfuse is reached through OTLP (its ingestion API, and the sink that posted to
it, are retired). Every model call's span carries the
call under the OpenTelemetry GenAI semantic conventions (`gen_ai.*`), plus
Langfuse's `langfuse.*` attributes, so Langfuse (or any other OTel backend)
shows one generation per call in the session's trace. Point the exporter at
Langfuse's OTel endpoint:

```sh
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic%20$(printf 'pk-lf-...:sk-lf-...' | base64)"
export OTEL_LOGS_EXPORTER=none OTEL_METRICS_EXPORTER=none   # Langfuse takes traces only
arbor serve --otlp https://cloud.langfuse.com/api/public/otel   # us.cloud.langfuse.com for US
```

`--otlp` takes `host:port` (a plain-HTTP collector) or a base URL; each
signal goes to `<url>/v1/<signal>`. The exporters read the standard
`OTEL_EXPORTER_OTLP_*` environment (headers, timeout, compression).
`--exchanges-otel` (env `ARBOR_EXCHANGES_OTEL`) sets how much a call span
carries: `metadata` (the default: model, parameters, usage, cost, finish,
error, no prompt text), `content` (adds the instructions and the input and
output messages, each capped at 32 KB), or `off`.

## Demos

Each script needs Postgres, Redis, and a model server, creates its own session,
and narrates through `arbor admin session watch` so you can follow along live.

```sh
./scripts/demo-failover.sh   # kill the node mid-tool-call; the other node finishes from the journal
./scripts/demo-whisperer.sh  # an observer writes a blackboard note; the front agent changes tone
./scripts/demo-fanout.sh     # three researchers spawned in one step, one join, one summary
./scripts/demo-vars.sh       # change a prompt in settings; new sessions pick it up, old ones don't
```
Set `DEMO_PORT_A`/`DEMO_PORT_B` to run beside another node; `DEMO_RESET=1` wipes the database first.

## Tests

```sh
make test                  # unit: in-memory stores, use cases, runtime, edge, end-to-end
make test-integration      # + Postgres (embedded) and Redis (miniredis) contract suites
```

## Layout

See `CLAUDE.md`. The root package is the composition root: `arbor.New(ctx,
cfg, arbor.WithStores(...), arbor.WithPricer(...), arbor.WithToolSource(...),
arbor.WithAuthenticator(...))` builds the same node the binary runs, with a test's
fakes in the seams (`arbortest` boots one); an application is a service
above a node, reaching it through the API and `@arbor/client`. Every domain abstraction (`CoordinationStore`, `EphemeralStore`,
`ArtifactStore`) has a contract suite under `domain/*test` and an
in-memory implementation under `store/memory`; Postgres, Redis, and the
local filesystem implement the same suites.

## License

MIT. Copyright (c) 2026 Richard Clayton. See [`LICENSE.md`](LICENSE.md).

## Author

Created by Richard Clayton.
