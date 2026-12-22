# The application plane: a project, environments, deploy, the package

**Design · built · written by the owner with Claude sessions.**

> **Draft, 2026-10-10.** The plane above the catalog: what an implementor
> touches when building an app on Arbor without writing Go. It follows the
> three scenarios in `docs/scenarios/` (the README is the view across them)
> and reuses the catalog as it is (`docs/2026-10-04-design-catalog.md`). Sections marked
> **Decide** need the owner's call. Where this document and the code disagree,
> the code wins until the code is changed.

## 1. Where we are

The catalog already holds the right nouns: a `Build` by digest with its
manifest, artifact, sources and source map; a `Release` tagging a build; a
`Revision` pinning a release to a settings snapshot; a `Label` as a movable
name; an `Ingress` beside the revisions that follows a label, fixes a revision or
splits across them, carries the protocol a session is reached through and an optional
outbound target, and opens sessions at the roots the bundle's session declaration
exposes (`catalog/catalog.go`, `ingress.go`, `label.go`; `docs/2026-10-23-design-ingress.md`,
`docs/2026-11-06-design-exposure.md`). `POST
/v1/admin/build` with `publish` does build, release, revision and label in one
operation (`usecase/build.go`), and Arbor never accepts prebuilt code
(sources-only publishing). Settings are one row per app with a version
(`domain/settings.go`), prompts are versioned with movable tags, and a value
that names a credential is a secret ref resolved at use (`secrets/`).

What is missing is everything a builder touches from the outside:

- **No project.** An app is a directory the node is pointed at (`--app`,
  `apps/drafter`), with no file naming the app's version, its environments
  or its defaults as a unit. `settings.yaml` is seeded once and then owned by
  the node.
- **No environment.** "Environment" means the process environment only.
  There is no name for "the test node" or "local prod", no stored token per
  node, no promotion between nodes.
- **No version a human chose.** A release is `vN`, assigned by the node,
  with no lineage, so two live bundle lines cannot be told apart.
- **One settings row.** Defaults that should travel with the bundle,
  values that belong to one environment, and an operator's overrides share
  one document, so a deploy either clobbers overrides or cannot carry
  defaults.
- **No client.** The only browser client is the console (`web/src/infra/
  api.ts`), the SDK is authoring-only (`sdk/src/index.ts` exports nothing
  that opens a session), and there is no per-app package.

## 2. What this plane is

Three statements, from the scenarios.

- **A project is a directory, and the node builds what it is sent.** Git
  holds the code's history; Arbor's versions are what was deployed. The
  console's editor becomes a workspace for a hot fix, not the front door.
- **An environment is a node the project knows by name**, holding its own
  catalog, its own values and its own revision numbers. `local` is the
  watcher's node and is disposable. Every other environment, a hosted test
  node or a long-lived node on the same laptop, is added by name and
  deployed to the same way.
- **The node serves the app's package**, so a UI imports its app by name
  and gets the contract as types. The console is the operator's view and
  nothing else.

## 3. The project directory

```
rpg/
  arbor.yaml        the project: app name, package scope, environments, defaults
  package.json      the bundle's version (semver) and its dev dependencies
  app.ts            the bundle's entry
  prompts/*.md      prompt defaults
  docs/**/*.md      searchable docs
  README.md
  AGENTS.md         for a coding agent: points at docs/agent.md, the permission recipe
  .arbor/           the CLI's own state; gitignored; never a token
```

`arbor init --name rpg` writes these. What travels on a deploy is what
`usecase.CollectBundleSources` already collects (`*.ts`, `README.md`,
`prompts/`, `docs/`) plus `arbor.yaml`'s defaults and `package.json`'s
version. `node_modules` never travels; an app still imports nothing from npm
(`docs/scripting.md`), which the SDK's generated declarations are the
substitute for.

`arbor.yaml`:

```yaml
app: rpg
scope: myarbor          # the package is @myarbor/rpg; default: the node's scope
environments:
  test: { host: https://test.myarbor.com }
  prod: { host: https://myarbor.com }
defaults:               # settings defaults, the bundle's; see §5
  role: { player: [player], dm: [dm] }
  memory: { max_items: 42 }
```

`local` is never listed; it exists once `arbor dev watch` has run. Hosts are
the only thing the file knows about an environment. Tokens live under the
user's home (`~/.arbor/envs/<project>/<env>`), written by `arbor env login`,
and are never in the repository.

**Built (2026-10-11).** `arbor.yaml` is `name` (the app, `bundle({ app })`), `scope`
(default `@arbor`), `environments: [{name, host}]` (a list, not the map sketched
above; a host without a scheme is https) and `defaults`; `package.json` holds the
version. `arbor init --name <app> [--scope] [--dir] [--force]` (`cli/init.go`) writes
`arbor.yaml` (defaults whose role map admits `employee`, the local node's audience,
to the implicit role `user`, which the app's one exposed root admits), `package.json` (`0.1.0`, `private`, no dependency: the
SDK is the node's), an `app.ts` whose plain actor `greeter`, its one exposed root (`session: { exposed: [greeter] }`), replies `hello: <text>`
(built and run on a node by the test), `prompts/.gitkeep`, a `.gitignore` (`.arbor/`,
`.npmrc.*`, `node_modules/`) and a two-line README, into a new directory named after
the app by default (`--dir .` for here); a directory that is not empty is
`conflict.not_empty` unless `--force`. `.arbor/port` is the local node's port. The
project is found upward from the working directory (`cli/project.go`); `arbor.yaml`
edits (`env set`, `pull`) go through its YAML tree, so untouched keys and comments
stay. Tokens are `~/.arbor/envs/<project>/<env>/token`, mode 0600, `$HOME`'s. Left
out: the scenario's `src/` and `test/` scaffold (no test runner yet), a LICENSE.

**Built (2026-10-18).** `arbor.yaml` gains an optional `dev:` block, the local
node's non-secret values (§7): `port`, `ui` (a Vite dev server to proxy the console
to), and `model: {name, api, base_url, timeout}` (`api` one of responses, chat,
anthropic; `timeout` a duration). `loadProject` reads it strictly (`cli/devconfig.go`):
a key named `api_key`, `headers`, `header`, `token` or `secret` anywhere under it is
`req.invalid` with the field `dev.<path>` and the reason "a secret belongs in .env
(ARBOR_MODEL_API_KEY, ARBOR_MODEL_HEADERS), never in arbor.yaml"; any other key the
block does not know, a wrong type, or a value out of range is `req.invalid` too.
`arbor init` writes the block commented out, with a line saying secrets go in
`.env`, and its `.gitignore` lists `.env` beside `.arbor/`.

**Built (2026-10-25, `docs/2026-10-25-design-agent-cli.md` §5).** `arbor init` also writes
`AGENTS.md`, the file a coding agent in the project reads first. It is short and points
at the guidance shipped in the binary (`arbor docs get docs/agent.md`), so a binary
upgrade updates the guidance without touching the repository; it carries only what the
project owns: the app's name, that environments come from `arbor env set` (listed by
`arbor env list`, `--env` on every command) and that tokens live under
`~/.arbor/envs/<app>/<env>/token`, never in the project, and the permission recipe, the
allow and ask lists in Claude Code's `.claude/settings.json` form (`permissionRecipe`,
`cli/init.go`, the same text `docs/agent.md` §6 quotes, a test holding the two equal).
`--force` rewrites it like the other files; `.gitignore` does not ignore it.

## 4. Versions

**The version comes from `package.json` and the node never assigns one.**
`Release.Version` becomes the semver string the deploy carried; the
monotonic `vN` goes (no backwards compatibility: the catalog's release
column is recreated as text, sessions pin the release string). Rules the
node enforces at publish:

- The same sources under a version already released reuse the release
  (`ReusedRelease` as today, by digest).
- A different digest under a released version is refused,
  `conflict.version_taken`, with the released digest named. No force.
- A **contract change** is a change in the contract hash: the manifest's
  roots, participant roles, peer edges, inputs, the partition input, artifact
  kinds and their schemas, client tools and client events, and the settings
  schema. A deploy whose contract hash differs from the latest release's
  must raise the major (or, below 1.0, the minor); otherwise it is refused
  with the declaration diff (`catalog.DiffDeclarations` extended to the
  contract). The hash is stored on the build and shipped in the package.
- On `local`, `arbor dev watch` publishes prereleases, `0.1.0-dev.17`,
  counting up per build, so the watcher never collides with a version the
  repository will deploy for real.

**Revisions stay monotonic per environment.** They already are, because
each node has its own catalog; nothing to build. **Labels are the
registry's dist-tags** (§7): `latest` and anything the operator names.
`release` is the verb that moves one.

URLs name the thing: `?revision=12` or `?label=latest`, never `?v=`.

**Built (2026-10-10).** `catalog.Release.Version` (and the revision's, the
session's and the agent's state release) is a semver string; the columns are
text, recreated. The store never picks a version and refuses one taken
(`conflict.version_taken`, naming both digests). `BuildCmd.Version`, else
`package.json`'s; `BuildCmd.Dev` for `<base>-dev.N`. The rules run in
`usecase.Build` for Release and Publish alike; the contract rule compares the
build's hash to the highest non-dev release of the version's line
(`conflict.contract_changed`, with the lowest accepted version and
`catalog.DiffDeclarations` as JSON, extended with peers, partition, kinds,
client tools, client events and http; `ContractChanged()`).
`domain.ContractOf(manifest).Hash()` is stored on the build
(`catalog_build.contract`) and on the build's wire shape. Client tools reach
the contract through a new manifest field, `agents.<name>.client_tools`
(name, description, params), which the SDK writes; client events are read
from each definition's `clientEvents` module, not from `uses`. `arbor run`,
`--app`, the drafter (now with `apps/drafter/package.json`, `0.1.0`), seed,
the console's release and `arbortest` publish dev builds unless the sources
carry a package.json version. Left out: `arbor dev watch` (the dev builds
exist, the watcher does not), shipping the hash in a package (no package
yet), `X-Arbor-Contract`/`contract_drift`, and a version on the operator's
`POST …/revisions` (it names a release that exists).

## 5. Settings: three kinds, one home each

| Kind | Home | Set by | Travels |
|---|---|---|---|
| Defaults | `arbor.yaml` `defaults` | the builder | with every deploy, to every environment |
| Environment values | the node | the node's `--settings`, `arbor settings replace --kind environment` | never; never in the repo |
| Overrides | the node | the operator: a published draft (the console, or `arbor settings set key=value …` then `arbor draft publish`), or `arbor settings override key=value …` | survive deploys; `arbor pull` turns them into defaults, environment-only fields aside |

The effective settings of a revision are the three merged in that order
(RFC 7386 merge, `jsonmerge`), snapshotted at publish exactly as today.
`domain.AppSettings` keeps its shape; the catalog stores three documents
per app (`defaults`, `environment`, `overrides`) instead of one, and
`PutAppSettings` names which it writes. The settings schema marks each
field with where it may live: a credential, a provider, a model's
configuration and a host name are environment-only, and a deploy that
carries one in `defaults` is refused.

The deploy's requirements check (`catalog.RequirementsOf`,
`CheckRevision`) is what tells the builder what the environment still
needs: an unmapped model role becomes blocking at deploy time, printed as
the scenario shows ("Set it once for this environment: `arbor settings set
model.smart.model=<model> --env test`, then `arbor draft publish --env test`"). A deploy that cannot publish a revision
still stores the build and the release, so the fix is the settings
command, not a second upload.

`arbor pull --env prod` reads the environment's overrides and the prompt
versions its tags point at, writes them into `arbor.yaml` and `prompts/`,
and prints the diff. It never pulls an environment value and never a secret.
The next deploy carries them as defaults, and the deploy clears any
override whose value now equals the default it was pulled into.

**Capabilities are code, and an environment may refuse one.** What a
bundle `uses` and which host modules it imports are the bundle's
declaration; the environment does not grant them one by one
(`settings.imports` today goes). Two things stop a deploy, both named by
the requirements check before anything runs: a capability the target node
does not have (a module not compiled in: absence, blocking like a missing
environment value), and a capability the environment forbids (an
environment setting `capability.<module>` that narrows the node's default of
everything: `arbor:http` refused outright in a locked-down node, or allowed
only to an allowlist of hosts). The deploy prints the capability and which
of the two it is.

**Built (2026-10-10).** The catalog keeps three documents per app
(`catalog.SettingsDoc{App, Kind, Doc, Version, UpdatedAt, UpdatedBy}`,
`PutAppSettingsDoc`/`GetAppSettingsDoc`; `catalog_settings` recreated keyed by app and
kind) and `GetAppSettings` is their RFC 7386 merge, defaults then environment then
overrides, its version the sum of theirs. `BuildCmd.Defaults` (the build route's
`defaults`) is written on release or publish before the revision, unless the stored one
says the same; `CollectBundleSources` reads `arbor.yaml`'s `defaults` (the drafter's
settings moved there) and no longer a `settings.yaml`. `--settings`, seed and `arbortest`
write the environment; `PUT …/settings/environment` and `…/settings/overrides` (the
console's draft publishes its configuration as the overrides patch over the two below)
replace `PUT …/settings`; `GET …/settings/{kind}` reads one; `arbor settings replace
--kind`. The schema's `Home` marks the environment-only fields, refused in defaults
(`environment_only`). `settings.imports` is gone with `HostModuleNeedsGrant`:
`capability.<module>` keyed by import specifier (`capability.arbor:memory`, `capability.arbor:http`; `false`, `{"hosts": [...]}`), `catalog.CapabilityRequirement` against the
node's modules (`Capabilities func() []string` on the use cases, the root's host and
resource module names), `CheckRevision` blocking and session creation refusing
(`unavailable.capability`, `auth.forbidden.capability`). The bare-ref prompt override
is gone. Left out: `arbor settings set`/`arbor pull` and clearing an override equal to
the default it was pulled into; a `--kind defaults` put outside a deploy (the use case
takes it, no route does); host wildcards in `hosts`; an environment written before the
first deploy still needs an audience somewhere (the effective settings are validated
whole).

**The configuration's keys and the draft (2026-10-25, `docs/2026-10-23-design-overlay.md` §3.1,
§3.5).** The merged document is addressed by flat keys, the dotted path to a leaf
(`actor.front.model.model`, `prompt.style`, `tool.lookup.description`, `var.GREETING`,
`model.smart.model`, `app.budget.session_micros`, `role.customer`), the same spelling in
`arbor.yaml`'s defaults, the console, the CLI and an evals overlay. The rule for how the
three documents meet the draft: the draft is the whole proposed document (the three
merged, plus the operator's edits); its publish writes what it changes against the
defaults and the environment as the overrides document (`SettingsPatch`) and mints one
revision. So a key staged into the draft, whichever document held it before, is an
override once published, and `arbor pull` carries it into `arbor.yaml` unless it is
environment-only (a credential, a provider, a model's configuration, a host), which stays
on the node. The defaults stay the deploy's; the environment document is the node's own
(`--settings`, `arbor settings replace --kind environment`, `schedule pause`/`resume`).
`PATCH /v1/admin/apps/{app}/draft {overlay, note?}` stages keys (an object of flat keys,
`null` removing one) into the draft, creating it over the live configuration and the
newest revision when the app has none (201) or merging into the pending one (200), and
answers the draft as `GET …/draft` does; `PUT …/draft` still stages it whole.

## 6. Environments and the commands

An environment is `{name, host}` in `arbor.yaml` plus a token under the
user's home. Every command that talks to a node takes `--env`; without it,
`local`.

| Command | What it does | On the node |
|---|---|---|
| `arbor init --name rpg` | writes the project directory | nothing |
| `arbor env set --name test --host …` | adds the entry | nothing |
| `arbor env login --env test` | redeems an invite code or stores a pasted token under the home directory | `POST /v1/auth/redeem` |
| `arbor dev watch` | starts the local node if it is not running, builds on every change, publishes a prerelease under `latest`, prints the app and package URLs | the local node only |
| `arbor dev reset --yes` | deletes the local node's database and blobs | |
| `arbor dev clone --from <env> --yes` | replaces the local node's data with a copy of the environment's data directory on this machine (`data-dir:` on its `arbor.yaml` entry) | none: files only |
| `arbor deploy --env test` | uploads the sources, `arbor.yaml` defaults and the version; the node builds, releases, publishes a revision when the requirements pass, moves `latest` unless `--no-label` or `--label canary` | `POST /v1/admin/build` with `version`, `defaults` |
| `arbor deploy --env prod --release 0.2.0` | promotion by reference: fetches the released sources of 0.2.0 from the environment that has them (`GET …/releases/{version}/source`), uploads them to prod, and refuses if prod's build digest differs from the origin's (the toolchain is pinned, §9) | the same route |
| `arbor label set latest --revision 31 --env prod` | moves a label (the label is the argument; there is no default) | `PUT …/revisions/{r}/labels/{l}` |
| `arbor ingress set prod --split r13=10,stable=90 --env prod [--kind http] [--outbound <json>] [--private\|--public] [--note]` (or `--revision 12`, `--label stable`) | moves an ingress (creates it when the app has none of the name) as a one-change draft it publishes (`docs/2026-10-23-design-ingress.md` §6) | `PUT …/draft` with `ingresses`, `POST …/draft/publish` |
| `arbor settings set key=value … [--null key] --env test [--note]` | stages the keys into the app's draft (with the newest release when the draft would run an older one) and prints its review; it publishes nothing | `PATCH …/draft`, `GET …/draft/review` |
| `arbor settings override key=value … [--null key] --env test` | writes the overrides document directly, outside the draft; publishes nothing | `PUT …/settings/overrides` |
| `arbor settings schema [prefix] --env test [--app a]` | the configuration's keys, one line each (key or pattern, type, default, description), the actor, prompt and tool patterns filled with the app's names | `GET /v1/admin/settings/schema`, `GET …/sheet`, `GET …/settings/defaults` |
| `arbor draft get\|review\|publish\|discard --env test [--app a]` | the app's draft: print it, review it by key, publish it as one revision (`--note`), or drop it | `GET`/`DELETE …/draft`, `GET …/draft/review`, `POST …/draft/publish` |
| `arbor settings get [key] [--kind defaults\|environment\|overrides\|effective]` | the effective document (or one), or one key's value | `GET …/settings[/{kind}]` |
| `arbor eval variant add <name> [--revision N\|--label l] [--overlay file] [--prompt id=file] [--set key=value]…` | a variant: a base and an overlay of flat keys under `actor.`, `prompt.`, `tool.`, `var.` | `POST …/m/evals/variants` |
| `arbor eval run <set\|case> --variant v… [--space key,…]` | a run; `--space` the keys the tuner may patch | `POST …/m/evals/runs` |
| `arbor eval probe --session s --at n [--set key=value]…` | a probe under an overlay of flat keys | `POST …/m/evals/probe` |
| `arbor eval variant promote <id> [--from latest\|tested] [--run r] [--note]` | the variant's overlay staged into the draft; prints the draft's base, the tested base's diff (`key: tested → latest`), `base_moved` on stderr | `POST …/m/evals/variants/{id}/promote` |
| `arbor pull --env prod` | §5 | reads |
| `arbor npm setup --app rpg` | writes `.npmrc` for `local` and `.npmrc.<env>` for each environment, pointing at that node's registry | nothing |
| `arbor session open --app rpg [--ingress prod] [--root table]` / `session send --partition … --root …` | the client SDK from the shell, for people and agents: an open goes through an ingress (default `latest`) at an exposed root (default the first), and a partition post names its root (required: the path always names it) | `POST …/apps/{app}/ingress/{ingress}/sessions`, `…/ingress/{ingress}/partitions/{key}/roots/{root}/messages` |
| `arbor ingress list\|get\|log --app rpg` | an app's ingresses, each with its kind, outbound target and effective split per exposed root, and an ingress's log | `GET …/apps/{app}/ingress[/{name}[/log]]` |
| `arbor ingress rm <ingress> --app rpg --yes [--note]` | removes an ingress as a one-change draft it publishes (never `latest`; refused while a draft is pending) | `PUT …/apps/{app}/draft` (the ingress `null`), `POST …/draft/publish` |
| `arbor stats --by ingress` | the app's stats by the ingress its sessions came through, beside `revision`, `actor` and `model` | `GET …/apps/{app}/stats?by=ingress` |
| `arbor schedule list --env prod` / `schedule pause morning` / `schedule resume morning` | an app's schedules (`docs/2026-10-04-design-resource.md` §6): spec, partition, armed or paused, next and last run; pause and resume write `schedule.<name>.paused` in the environment document (built 2026-10-11) | `GET …/apps/{app}/schedules`, `POST …/schedules/{name}/pause`, `/resume` |
| `arbor docs search <q>` | the docs shipped in the binary | nothing |

The CLI is used by an agent as much as by a person (arborclaw's developer
chair): every command is non-interactive, takes `--json`, and exits by error
category (`cli/root.go` already maps the categories). Since 2026-10-25 it is the
coding agent's whole surface (`docs/2026-10-25-design-agent-cli.md`): the agent's page,
`docs/agent.md`, is shipped in the binary and gives the loop, the output contract and
the permission recipe, and a write with a different blast radius is always a different
command, never a flag on a safe one, so the agent's permission rules tell staging from
publishing by prefix (allow `arbor settings set`, ask `arbor draft publish`).

Today's commands stay where they make sense: `serve` and `node` run a
node, `admin` is the operator's shell, `run` runs an app to completion
in-process. `admin publish` and `admin release` are replaced by `deploy`
and `release`; `seed` becomes a project per example.

**Built (2026-10-11).** Every command in the table, in `cli/` (`init.go`, `env.go`,
`dev.go`, `deploy.go`, `release.go`, `settings.go`, `pull.go`, `npm.go`,
`session.go`, `docs.go`), grouped in `arbor --help` as project, node and operator
commands; each has a `Long` an agent can act on, `--json` where it prints a result,
and exits by error category. The project's commands resolve a node from `--env`
(default `local`, `http://127.0.0.1:<port>`) and the stored token; `--server` and
`--token` given on the command line override. What differs from the table:

- `env login --env <env> (--code <invite> | --token-stdin)` checks the token with
  `GET /v1/me` before storing it (a refused token is not stored); `env list`, and
  `env token --env` (prints the stored token, for `export
  ARBOR_NPM_TOKEN=$(arbor env token --env test)`).
- `deploy` posts the build with `release: true`, then publishes the revision through
  `POST …/revisions` (the strict check), not `publish: true` (whose check records
  and never blocks): so a release the environment cannot satisfy yet is released
  and its revision refused (`req.invalid.settings`, exit 2) with one line per
  missing value, ``Set it once for this environment: `arbor settings set
  var.GREETING=<value> --env test`, then `arbor draft publish --env test` ``. `--no-label`, `--no-publish`, `--note`;
  `conflict.version_taken` and `conflict.contract_changed` (the version to use and
  the declaration diff, a line per change) and `environment_only` are explained.
  Promotion, `--release <version> --from <env>`, reads the release's sources and the
  origin's current defaults document, builds once on the target without releasing,
  refuses `conflict.digest_differs` (both digests) when the digest is not the
  origin's, then releases (and publishes) under that version.
- `label set <label> --revision <n> --env` moves a label; `ingress set <name> --env`
  with one of `--revision` (fixed), `--label` (follow) and `--split rN=w,label=w`
  moves an ingress instead (built 2026-10-24, `cli/ingress.go`): it stages a draft of
  that one ingress on the live configuration and the newest revision and publishes
  it, so the publish blocks of `docs/2026-10-23-design-ingress.md` §5 decide (a target naming a
  revision or a label that does not exist, `latest` off its label, off `http` or given an
  outbound target); what the flags leave out keeps the ingress's value (a new one: kind
  `http`, no outbound target, public), `--kind`, `--outbound` (a JSON target whose
  credential is a reference), `--public`, `--private` and `--note` set the rest. It refuses while the app has a draft of its
  own pending (`conflict.draft_pending`: publish or discard it first), and discards
  the draft it staged when the publish is refused. `ingress list|get|log`
  reads; `ingress rm <ingress> --yes [--app <app>]` removes one the same way (a
  one-change draft with the ingress `null`, published; its own command, not a flag of
  `ingress set`, since a removal is a write with a different blast radius).
- `settings set <key>=<value> … [--null <key>]` (rebuilt 2026-10-25,
  `docs/2026-10-23-design-overlay.md` §6: the value JSON when it parses, else a string; `key=` or
  `--null key` removes the key) stages the keys into the draft (`PATCH …/draft`); when
  the draft would run a release older than the app's highest, it stages that release
  too (`PUT …/draft`), so the follow-up to a deploy whose revision waited for a value
  publishes the release the deploy released. It prints the review (each change as
  `key: from → to`, the release move, blocks, warnings; `--note` is the draft's note)
  and publishes nothing. Before any release it refuses (`not_found.release`: deploy
  first). Since 2026-10-25 (`docs/2026-10-25-design-agent-cli.md` §4: a write with a different
  blast radius is a different command) `--publish` and `--override` are gone:
  `settings override <key>=<value> … [--null <key>] --env` writes the overrides
  document directly with the version read (`conflict.stale_version` on a concurrent
  change; any object a removal leaves empty goes), outside the draft, and publishes
  nothing (`arbor draft publish` publishes a revision); the draft's own commands, `arbor
  draft get|review|publish|discard --env [--app]` in the project group (`admin draft`
  is gone), print, review, publish or drop what `set` staged, each with `--json` the
  route's body. `settings schema [<prefix>] --env [--app] [--json]` lists the keys
  (`GET /v1/admin/settings/schema`), the actor, prompt and tool patterns filled from
  the app's sheet. `settings get [key] [--kind defaults|environment|overrides|effective]`
  prints the document, or one key's value or subtree (`not_found.setting` when it is
  absent).
- `pull --env [--dry-run]` merges the overrides into `arbor.yaml`'s defaults (RFC
  7386 on the YAML tree) without the environment-only fields
  (`catalog.CheckDefaultsDoc`'s) or a redacted value, writes each `store:` prompt
  override's tagged text to `prompts/<id>.md`, and prints a line diff per file and
  what it did not pull.
- `npm setup [--app]` writes `.npmrc` (local: the registry, no token line, the local
  node trusting this machine) and `.npmrc.<env>` with
  `_authToken=${ARBOR_NPM_TOKEN}`; the token is never written. The local
  authenticator now holds `packages:read` (`auth.AllScopes` is
  `domain.CoarseScopes()`), which it lacked, so npm pulls from the dev node.
- `session open [--app] [--input k=v] [--label] [--external-id] [--ingress]
  [--root]` opens through the ingress (default `latest`) in the path, at the root
  `--root` names (default the first the app exposes); `--revision N [--root r]` is
  the explicit open instead (an operator's or a service's, `POST …/apps/{app}/sessions`,
  no ingress). It prints the session id alone on stdout (roots and an anonymous token
  on stderr); `send --session <id> [--root] <text>`, `send --partition <key> --root
  <name> [--ingress]` (the partition address through the ingress path, naming its
  root), `follow --session [--root]
  [--after] [--for]`, `outbox`, `calls`, `answer --call (--result | --error |
  --approve | --deny)`, `chat`. `arbor client` is gone (its `fork` is `admin session
  fork`), as are `admin publish` and `admin release`; `build` and `stats` moved out
  of `admin` to the top.
- `docs search <query> [--json]`, `docs get <path> [--heading]`, `docs list`: the
  repository's `docs/*.md` and `docs/scenarios/*.md` embedded (the `docs`
  package, `docs/embed.go`, handed to the CLI by `cmd/arbor` with `arbor.WithDocs`), searched with `textindex` by section, printing `path:line heading` and
  a snippet.

**Built (2026-10-18).** `--env` is a root flag (default `local`), so every command
reads one value. The operator's commands (`admin …`, `trace`, `stats`, `soak`,
`seed`, `watch`, and `admin`'s `label`, `ingress`; `admin draft` was one until it
became the project's `draft`, 2026-10-25) resolve their node the way
a project command does (`cfg.operatorClient`, `cli/project.go`): `--server` (or
`ARBOR_SERVER`) when given, with `--token`; otherwise, inside a project, `--env`
(local: the project's port, no token; a named environment: its host and its stored
token); outside a project, `http://localhost:8080`, and a connection refused there
says it was the default and how to name a node. `--server`'s help describes this
instead of printing a literal default.

**Built (2026-10-25, the output audit: `docs/2026-10-25-design-agent-cli.md` §6).** Every leaf
but the node's own (`serve`, `node`, `run`, `dev watch`, `soak`, `seed`, `admin
migrate`) takes `--json`, which prints the route's body as the route answers it; a
command with no route body prints a small object its help names (`build`, `docs list`,
`docs get`, `env token`, `admin token`, `admin bootstrap`, `admin price get`,
`label rm`, `admin provider rm`, `session archive`), and `admin session watch` and `session
follow` print one JSON object per frame as it arrives. A command whose output already
was the route's JSON (`settings get|replace`, `ingress`, `label list|set`, `price set`,
`provider`, `revision get`, `session archive|purge`, `terminate`, `unpark`, `stats`)
keeps printing it, and takes `--json` too; `release list` now prints a line per
release, the route's body under `--json`. A failure under `--json` is the error envelope as one JSON object on
stderr, `{code, reason, details, retryable, trace_id}`, prose otherwise; the exit code
is the category's either way. A list whose route pages takes `--limit` and `--after`
(`session outbox`: with `--limit` one page, and `more entries (--after <pos>)` on
stderr when more is left; under `--json`, `{entries, next}`, `next` absent at the
end); `session list` keeps `--limit` alone (its route has no position) and says when
the listing is full. Colour (`admin session watch`'s lines) only on a terminal without
`NO_COLOR` (`colorOn`, `cli/output.go`); no pager, and no prompt but a destructive
command's one question on a terminal without `--yes` (`cli/confirm.go`: off a terminal
or under `--json` it refuses, `req.invalid.params` on the field `yes`; `session chat`'s
REPL marker only when stdin is a terminal). Every leaf's help ends with an `arbor …`
example, every list's with a `| jq` line; `arbor --help` names `arbor docs get
docs/agent.md`. `cli/agent_surface_test.go` walks the tree and holds the exceptions as
lists.

**Built (2026-10-25, the agent's page: `docs/2026-10-25-design-agent-cli.md` §5).** `docs/agent.md`
ships in the binary with the other docs (`arbor docs get docs/agent.md`, named on
`arbor --help`): what an environment is; the loop (`release sheet`, `pull`, `settings
schema`, `settings get`, `settings set`, `draft review`, `draft publish` only when
allowed, `build`, `deploy`, `label set` as the undo); watching (`session follow`, `admin
session watch`, `eval run`, `stats`); the output contract and the exit-code table `exitCode`
maps; the rules (stage, `--env` on every command, never `settings override` or `label set`
untold, a pending draft the normal end of a task); and the permission recipe. Each usage
line on it is the command's own help's. The recipe allows reads and staging (`settings
get|schema|set`, `draft get|review`, `pull`, `build`, `session`, `eval`, `stats`, `docs`,
`env list`, `release`, `label list`, `ingress list|get|log`, `admin session watch`) and asks before `draft
publish|discard`, `label set|rm`, `ingress set|rm`, `deploy`, `settings override|replace` and `dev reset`; `arbor init`
writes the same recipe into the project's `AGENTS.md` (§3).

Left out: `session open --as` (the app's role map decides the role at the root's
gate, `domain.AppSettings.OpenRole`), `--resume` and `--wait-next-from` from the scenario
(a session is named by `--session`; `follow --for` waits), and `seed` as a project
per example (`docs/tasks.md`).

## 7. The local node

`arbor dev watch` runs what `arbor serve` runs today, a single node on
SQLite with the local authenticator and an in-memory ephemeral store, with
three differences: its data lives under `~/.arbor/projects/<name>/`, it
listens on a port the project remembers (default 8787), and it is the
project's npm registry. Its revisions are disposable; `arbor dev reset --yes`
wipes it. The console is there for whoever wants it, at `/ui/`.

A node that runs an app for real on the same laptop (arborclaw's "local
prod") is not this node: it is `arbor serve` under a launch agent with its
own data directory, added to the project as an environment by name.

**Built (2026-10-11).** `arbor dev watch [--once] [--port <n>] [--json]` (`cli/dev.go`)
asks `/healthz` on the project's port; when nothing answers it starts the node in its
own process as `serve` would (`--store sqlite` under `~/.arbor/projects/<name>/`,
`--ephemeral memory`, `--auth local,jwt`, `--tls off` on `127.0.0.1:<port>`, the
evals app unless `--no-evals-app` (and, until 2026-10-25, the drafter), the model flags) and builds through the
in-process `Build` use case; when a node answers, through `POST /v1/admin/build`.
Either way it is a dev prerelease published under `latest` (`<version>-dev.N`; the
same sources reuse the newest), printed as the build, the revision, `App:
<host>/ui/apps/<app>`, `Package: <name>@<version>` and `Registry: <host>/npm/`, with a
warning when `.npmrc` lacks `<scope>:registry=<host>/npm/`. It then polls the
project's collected files and `arbor.yaml` every 500ms and rebuilds on a change
(diagnostics on stderr when one fails). `--once` builds once and exits; Ctrl-C
stops a node this process started. `arbor dev reset --yes [--force]` deletes
`~/.arbor/projects/<name>/`, refusing (`conflict.node_running`) while a node answers
the port. `arbor dev clone --from <env> --yes [--force]` copies an environment's
single-node data directory into it (`arbor admin clone`'s copy: the database by SQLite's
backup, the blobs as files), replacing what it had; the environment names its
directory with the optional `data-dir:` key on its `arbor.yaml` entry, and one that
names none is refused (`req.invalid`): a clone across nodes over the API is not built.
It refuses while the local node answers the port or holds its lock. Left out: the scenario's `Testing:` step (no test runner), a file watcher
(polling; no dependency).

**Built (2026-10-18): the dev loop.** `arbor.yaml`'s `dev:` block (§3) feeds `dev
watch`'s flags. The precedence, highest first: the flag on the command line, the
`ARBOR_*` variable (`.env` fills it), the `dev:` block, the built-in default, for
`--port` (`ARBOR_DEV_PORT`, `dev.port`), `--ui-dev` (`ARBOR_UI_DEV`, `dev.ui`),
`--model` (`ARBOR_MODEL`, `dev.model.name`), `--model-api` (`ARBOR_MODEL_API`,
`dev.model.api`), `--model-base-url` (`ARBOR_MODEL_BASE_URL`, `dev.model.base_url`)
and `--model-idle-timeout` (`ARBOR_MODEL_IDLE_TIMEOUT`, new, `dev.model.idle_timeout`). Cobra fixes a
flag's default when it registers it, so the block is applied in `RunE` to the flags
the command line left alone (`applyDevBlock`, one resolver, `resolveDev`). `dev
watch` picks its own port by that precedence (`--port`, `ARBOR_DEV_PORT`, `dev.port`,
8787) and never reads `.arbor/port`; it writes `.arbor/port` on every start, the
path where a node already answers included, when the file is missing or names
another port. Every other command, and `env list`'s local host, follows the same
order with the running node's record in it: `ARBOR_DEV_PORT` (this shell's intent),
else `.arbor/port` (a record, which can be stale), else `dev.port`, else 8787
(`project.localPort`; `--server` overrides all of them). Until 2026-11-21 the
variable steered `dev watch` alone, and a shell that set it sent the other
commands to whatever node answered on the record's port or 8787.
`arbor dev reset` deletes `.arbor/port` with the data directory, so a stale port
cannot outlive the node. `dev watch --ui-dev <url>` (the same flag `serve` and `node`
register, one helper) proxies the console of the node it starts to a Vite dev server
and prints `Console: <host>/ui/ (proxied to <url>)`; a node that already answers the
port serves its own console. `.env` is loaded from the working directory and then
from the project root when that is a directory above (the process environment, then
the first file to set a variable, wins), still before cobra builds the flags
(`cli/dotenv.go`). A project command, or an operator command inside a project, whose
target is `local` and that nothing answers fails `unavailable.local_node` (exit 6):
"nothing answers http://127.0.0.1:<port>: start the project's node with arbor dev
watch (dev.port in arbor.yaml or --port changes the port)" (`client.requestError`,
`cli/http.go`).

## 8. The package and the registry

**One package per app per node**, `@arbor/<app>` by default; a project may
name another scope in `arbor.yaml`. The node serves `@arbor/client` from
the same registry, so nothing in the scope ever comes from the public
registry: the whole scope resolves to the node or not at all, which is what
keeps a stale `.npmrc` from pulling a stranger's package of the same name
(the `@arbor` organization exists on the public registry, owned by someone
else, with nothing published). Arbor's own public packages, if any, live
under `@loaapp`. `arbor dev watch` warns when the project's `.npmrc` lacks
the mapping. Its version is the bundle's. It contains:

- `package.json`: name, version, `peerDependencies: { "@arbor/client": … }`.
- `index.d.ts` and `index.js`: the generated client, typed by the contract
  (§9).
- `contract.json`: the bound contract, with its hash.

The tarball is built at publish, deterministically (fixed mtimes, sorted
entries), and stored beside the build in the node's `ArtifactStore` under a
home of the catalog's; the build row records its digest. A release that is
reused (same digest) reuses the tarball.

The registry is read-only and speaks the subset npm needs, under the base
path:

| Route | Returns |
|---|---|
| `GET /npm/@arbor%2Fapp` | the packument: every released version, `dist-tags` from the labels (a label names a revision; its tag is the revision's release version), each version's `dist.tarball` and integrity |
| `GET /npm/@arbor/app/-/app-<version>.tgz` | the tarball |
| `GET /npm/-/ping` | 200 |

`.npmrc` carries `@arbor:registry=<host>/npm/` and an
`_authToken` that is an Arbor token holding `packages:read`, a new coarse
scope every audience gets by default except `anonymous`. Known wart: a
lockfile's `resolved` URLs differ per environment, so the lockfile should
be generated against `local` and the CI pipeline should use the matching
`.npmrc.<env>` (the scenario's `arbor npm setup` output says so).

The registry lives at `/npm/` on the node, as the scenario prints it.

**Built (2026-10-10).** `tsgen.Package` (`script/tsgen/package.go`) renders an app's
package from the release's manifest, its contract (`domain.ContractOf`), the version,
the name and the client's range: `package.json` (`type: module`, `main`/`types`/
`exports`, `files`, `peerDependencies: {"@arbor/client": "^<the client's version>"}`,
`arbor: {app, contract}`), `index.d.ts` (`Roles`, `Roots`, `Exposed`, `Inputs` from the inputs'
specs, `Kinds` from the kinds' schemas through `TypeString`, `unknown` without one,
`ClientTools` `{params, result: unknown}`, `ClientEvents`, and
`export const <appIdent>: {connect(opts): AppClient}` whose `sessions.open({root?, inputs, …})`
(`root` typed as the app's `Exposed`, the roots its session declaration exposes; default
the first) answers an `AppSession` with `tools.on`, `events.emit`, `send` and `follow` typed by the
contract, plus `artifacts.list/get/write` typed by kind; `contract: {app, version,
hash}`), `index.js` (`connect` from `@arbor/client` with `contract: hash`, `sessions.open`
for the app), `contract.json` (the contract with `hash`, `app`, `version`) and a README.
`tsgen.Tarball` packs it byte-identically (sorted ustar entries under `package/`, 0644,
uid/gid 0, zero mtimes, a gzip with no name or mtime). Tests: goldens
(`script/tsgen/testdata/package`, `-update`), determinism, and a sample typechecked with
the workspace's `tsc` beside the built client, where a client tool's params of the wrong
type, an unknown tool, root or event, a missing required input and an input outside its
enum fail to compile (`package_types_test.go`).

`catalog.Release.Package` (`PackageRef{Name, Ref, Integrity, Size}`; columns on
`catalog_release`, `catalogtest` "Releases/Package") is written by `usecase.Build` at
release (Release and Publish, dev prereleases included) through a `Packager` (the root's
`tsgenPackager`) into the kernel's `ArtifactStore` under `catalog.PackageHome(app)`
(`catalog~<app>~packages`); a reused release writes nothing and keeps its package. The
name is `<scope>/<app>`: `BuildCmd.Scope`, from `arbor.yaml`'s `scope:` (checked as an npm
scope), default `@arbor`; an app whose name is no npm name, or would be `@arbor/client`,
gets no package. The build's and the release's wire shapes carry
`package: {name, integrity, size}` (absent when none).

The registry (`httpapi/registry.go`, `usecase.Registry`): `GET /npm/-/ping`, the
packument at `/npm/{pkg}` (the escaped `@arbor%2Fapp`, one segment to the mux) and
`/npm/{scope}/{name}`, the tarball at `/npm/{scope}/{name}/-/{file}`
(`application/octet-stream`, `ETag` the integrity), each `anyone(packages:read)`.
`domain.ScopePackagesRead` is held by every audience by default but `anonymous`
(`auth.SessionScopes` is anonymous's row and the most it may be configured to hold;
`auth.UserScopes` adds `packages:read`). The packument's versions are each tarball's
`package.json` with `dist: {tarball, integrity, shasum}` (the tarball URL from the
request's scheme and host, `X-Forwarded-Proto`/`-Host` honored as the invite URLs do),
`time` from the releases, `dist-tags` from the labels; an unknown package is
`not_found.package`. `@arbor/client` (now `0.1.0`, not private) is embedded by `client.go`
(`make client`; `make web` chains it), packed once at boot and served with
`dist-tags.latest`; unbuilt, `unavailable.client_not_built` naming `make client`.
`package_registry_test.go` runs `npm view`, `npm pack` and `npm install` (and `node`
importing the installed package) against an `arbortest` node.

Left out: `arbor npm setup` and `arbor dev watch`'s `.npmrc` warning (the CLI, §6);
the packument has no `_rev`, `readme` or `maintainers` (npm needs none); a registry
token is any Arbor token holding `packages:read`, with no token kind of its own;
client events carry no payload schema in the manifest, so `ClientEvents` payloads are
`Record<string, unknown>` and a tool's result is `unknown`; the frames' artifact kinds
are not typed (a frame names no kind; the package types `artifacts.get/write` by kind
instead); `open` takes no role (the role map and the root's gate decide it, §9); an explicitly configured
audience row (`--audience-scopes`) holds exactly what it names, so `packages:read` must
be named there to pull.

## 9. The client SDK and the generated package

Two SDKs, one bridge. `@arbor/sdk` stays the authoring SDK (the sandbox's
`actor`, `agent`, `bundle`). `@arbor/client` is new: a browser and server
package over the participant routes, with no Arbor nouns beyond session,
participant, message, call, artifact.

```ts
import { connect } from '@arbor/client';
const arbor = connect({ url: 'https://myarbor.com', token });
const session = await arbor.sessions.open('rpg', { root: 'table', inputs: {...} });
for await (const frame of session.follow()) { ... }     // entries, deltas, call_waiting, tool_progress, outcome
await session.send('I open the door');
await session.answer(callId, { result: { total: 14 } });
const sheet = await arbor.artifacts.get('rpg', ref);
```

What a follow and an answer may rely on is stated in `docs/quality-report.md`:
[READ-1](quality-report.md#read-1-the-durable-record-is-followed-without-loss),
[READ-2](quality-report.md#read-2-a-tail-heals-itself),
[READ-5](quality-report.md#read-5-a-live-entry-appears-promptly),
[CALL-5](quality-report.md#call-5-listed-to-exactly-those-who-may-answer) and
[CALL-7](quality-report.md#call-7-an-answer-that-settles-nothing-is-refused).

It wraps what the console already uses (`web/src/infra/api.ts`): fetch
with a bearer token, SSE read through fetch because `EventSource` cannot
carry a header, the error envelope as a typed error. The console moves onto
it, which is the proof that it is complete.

The generated package binds the client to one app's contract:

```ts
import { rpg } from '@myarbor/rpg';
const game = rpg.connect({ url, token });
const session = await game.sessions.open({ root: 'table' });   // one of the app's Exposed roots
session.tools.roll(async ({ sides }) => ({ total: d(sides) }));   // a client tool, typed
session.events.checkOut();                                         // a client event, typed
session.on('artifact', (a) => { if (a.kind === 'sheet') ... });    // kinds, typed
```

What the generator reads is the manifest the build already produces
(`domain/manifest.go`: roots, the exposed roots, participant roles, peer edges, inputs, the
partition input, `uses.artifacts.kinds` with schemas, each agent's client
tools and client events, the settings schema) plus the sheet. The contract
hash is a constant in the package; the client sends it on open
(`X-Arbor-Contract`), and the node answers with a `contract_drift` warning
in the response when the revision that served the session differs. The
sheet is the same set rendered for people. `script/tsgen` already generates
the authoring declarations served at `GET /v1/admin/sdk/types`; the
per-app generator sits beside it.

**One API at the root.** Arbor's API lives at `/v1/…`, with no `/arbor`
prefix: the participant routes and the operator routes are one route table
separated by scope, not by mount. The console is at `/ui/`, the registry at
`/npm/`, the health probe at `/healthz`, and `/` redirects to the console.
The `/arbor` prefix existed to leave the root to an app's own Go binary, and
extension for one app is no longer the programming model: the layer above is an
integration over Arbor, never a build of it. The version is `v1` because
nothing is released; `v2` was the rewrite's own count. The rename is one
change across `httpapi`, the console, the CLI and the docs (no legacy
aliases).

**Built (2026-10-10).** `httpapi/paths.go`: `APIPrefix` `/v1`,
`ConsolePrefix` `/ui/`, `RegistryPrefix` `/npm/` (held: the API's 404 until
the registry exists), `HealthPath` `/healthz`; `BasePath` is gone, the route
table writes the full `/v1/…` paths and `Routes()` reports them as they are.
The node's listener (`newMux`) mounts the console, the API at `/v1/`, `/npm/`
and `/healthz`; exactly `/` redirects to `/ui/` and every other path is the
API's 404 envelope (`mux.go`; the mounts an app's Go binary once added were
retired on 2026-10-18). The console's `API_BASE` is empty
and Vite's base is `/ui/`; the CLI, the soak, the tests and
the docs write `/v1/…`. Nothing answers at `/arbor/…` or `/v2/…`.

**The toolchain is pinned.** A build records the SDK and esbuild versions
it ran with; promotion by reference refuses when the target node's
toolchain differs, which is what makes the digest comparable across nodes.

**Built (2026-10-10): the client.** `@arbor/client` is a workspace package at
`client/` (ESM, no runtime dependencies, `fetch`, `ReadableStream` and
`AbortController` from the platform; `tsc` builds `dist/` with declarations,
version `0.0.0`, private until the registry serves it). `connect({url, token,
fetch?, contract?})` is one caller at one node: `sessions.open(app, {root,
inputs, labels, externalId, ingress, budgetMicros, steps})` (`root` default the first
exposed) posts the open (through the ingress path, below) with
`X-Arbor-Contract` when a contract was given, and the handle carries `warnings`,
the creator's participant (`me`) and an anonymous creator's session token (which
the handle then sends as); `sessions.get(app, id)` is a handle without a request (a session's routes are under its app). A
session `describe`s itself as the caller reads it (status, roots, entry,
instances, participants, `me`; no release, revision or actor fields), `send`s a
`user_msg` to the session's entry root (`entry`, the root it was opened at) or a root by name (`/roots/{name}/messages`),
`follow`s the outbox (`?follow=true`) or one root's tail as typed frames
(`message`, `posted`, `fact`, `call_waiting`, `outcome`, `delta`,
`tool_progress`, `gap`, `tool_error`), reconnecting a stream that ends from its
last id (the `after`/`cursor` the edge reads, with `Last-Event-ID` beside it;
bounded exponential backoff, an injectable sleep): neither stream has an end of
its own, so any end, clean or dropped, is a cut (`docs/uplink-protocol.md` §3.4),
and the follow ends only on the caller's abort, a refusal, or its attempts in a
row with nothing delivered; it reads one `outbox` page and
the `calls` waiting on the caller, `answer`s a call at the actor holding it,
answers client tools registered with `tools.on` while it follows (a handler's
throw is the call's error; a 409 means another answered), `events.emit`s a
`client_event` whose `subtype` is the event's name, lists, joins, leaves and
identifies `participants`, puts and gets its `artifacts`, and `close`s. The
client adds `me`, `redeem`, `capabilities`, `modules` (an app's module routes by
method) and `artifacts` (the artifacts module's items, versions, writes with
`If-Match` and `Idempotency-Key`, patches, deletes and search). Every failure is
an `ArborError` (the envelope; `http.<status>` for a body that is not one;
`client.network`). The node's half of drift: an open (through the ingress path, or
the explicit `POST /v1/apps/{app}/sessions`) and a partition post that opens
compare `X-Arbor-Contract` with `catalog.Build.Contract` of the build the
session runs (a session an `external_id` names already, the build it pinned) and
answers `warnings: [{code: contract_drift, reason, details: [{field: contract,
value: <served>}]}]` beside the session, never a refusal. Tests: vitest over a
fake fetch; `client_routes_test.go` (every `/v1` literal in `client/src` is a
route with no operator class, and no `/v1/admin/`); `client_e2e_test.go` (the
package built with the workspace's `tsc`, run in `node` against an `arbortest`
node: open, send, follow to a plain actor's reply, a client tool answered while
following). Left out: the generated per-app package and the registry that
serves it and the client (the next step); the console's move onto the client
(after it); `open`'s `as` (the creator's role is the role map's and the root's gate's
to decide, `domain.AppSettings.CreatorRole`, and the create route takes no role, so
the generated package will need one); CORS on the API, which a browser app on another origin
needs (today it must be served from the node's origin or go through its own
backend).

**Built (2026-10-11): the console on the client.** The console reaches every
participant route through `@arbor/client` and keeps `web/src/infra/api.ts` for
the operator's: `/v1/admin/…`, the session listing, and the journal (the ledger
and its follow, logs, costs, exchanges, which the client never reads).
`web/src/infra/client.ts` is the one `connect` (same origin, `url: ''`, the
operator's token read on every request; `clientAs(token)` for a seat's or an
anonymous caller, `sessionAs(id, token?)` for a handle); `@arbor/client` is a
workspace dependency read from `client/src` (a Vite alias and a `tsconfig`
path, so neither dev nor the tests build `client/dist`). What moved: opening a
session (the sessions list, an app's New session and its modal, the drafter,
the creator, a tile's anonymous customer), the participant's conversation
(`conversation.ts`: the outbox paged with `outbox()` and followed with
`follow()`, its frames read into the console's own entries; the tiles), the
chat's sends (to a root by name or an actor by id), answering a waiting call,
joining, leaving and inviting participants, the session read (the composer's
`me`, roots and instances, the roles, the creator's projection), terminating as
a participant (`close()`; the operator's purge stays on the admin route), who am
I, redeeming an invite, the node's capabilities, and every resource module's
route (the artifacts browser through `arbor.artifacts`, the memory notes and a
module's list views through `arbor.modules`). A failure from either door is
asked the same questions (`web/src/infra/errors.ts`: `isAuthError`,
`isNotFound`, `errorCode`). `ui/ui_test.go` fails a `/v1` literal in `web/src`
that names a route whose access class is not an operator's (class operators,
or a participant route whose one action is `ledger.read`), naming the file and
the route; a vitest rule (`web/src/infra/client.rules.test.ts`) fails an import
of `infra/api` from the participant files it lists and a second `connect`.
What the client gained, each found by the move: `connect({url: ''})` tested as
the page's own origin; `describe()` reads `roles`, `actors` (the actors the
caller may see: definition, name, instance key, status, modules, projection)
and `me.instances`; `send(text, {to})` and `events.emit(…, {to})` address an
actor by id beside a root by name; `session.root(name)` is the caller's row of a
root (none while it has no instance); `answer(id, a, {from})` answers at a
holder the caller already knows (the operator sees it in the journal) without
listing the calls, so a call addressed to someone else is the node's
`auth.forbidden`, as before, rather than the client's `client.unknown_call`;
`follow({pollMs})`; `call_waiting` and `outcome` frames carry `at`; and
`capabilities().modules` is typed as the node lists it (objects with actions and
views, not names). Left: the operator's session page keeps its live state on the
ledger follow (the journal: steps, tool calls, agents), with the chat's actions
on the client; no console view registers a client tool or emits a client event
(a waiting client call is answered by hand); the participant's session read
carries no spend, so the creator's budget notice reads the session's costs (the
journal's) where it read the session row's meter.

**Built (2026-10-24, to a root 2026-11-06): the ingress on the wire**
(`docs/2026-10-23-design-ingress.md` §3.3, §6; `docs/2026-11-06-design-exposure.md` D3 to D5). A participant
opens a session through the ingress the path names, at an exposed root the body may
name: `POST /v1/apps/{app}/ingress/{ingress}/sessions {root?, …}` (no root is the first
the app exposes); a post to a partition names the ingress, the key and the root:
`POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`
(`sessions:create`; the use case decides the rest: a private ingress, the role map at
the root's gate, the draw among the revisions that expose the root). The root is a
definition name and a partition post always names one (the client and the CLI refuse a
post naming none before any request, and the use case refuses it, `req.invalid.params`,
field `root`); an internal root is refused to anyone outside Arbor's own machinery
(`auth.forbidden`, detail `root`). The body is the open's (`params`, `labels`,
`external_id`, `budget_micros`, `steps`, `root`, the trial's fields) and the message's;
a body naming `ingress` or `revision` is `req.invalid.params` with that field. The
answer carries `ingress`, what the session came through. `POST /v1/apps/{app}/sessions`
is the explicit open: an operator's or a service's (class operators; anyone else holding
`sessions:create` is `auth.forbidden` with detail `revision`, told the ingress path),
`{revision, root?, …}` with the revision required and no ingress; the evals' trials and
`arbortest.OpenAt` use it. The partition read stays at `GET
/v1/apps/{app}/partitions/{key}` and carries the running session's `running_revision`
and the `roots` it exposes. An operator reads `GET /v1/admin/apps/{app}/ingress` (latest
first), `…/ingress/{name}` and `…/ingress/{name}/log` (`admin:read`;
`httpapi.IngressesView`, `IngressView`, `IngressLogView`): each ingress is the catalog's
record (its target, `kind`, `outbound`, `public`, note) plus `effective: {root:
[{revision, weight}]}`, the split a session at that root is drawn from (the target's
revisions that expose it, weights renormalized to 100, `usecase.ReadIngresses`), so the
console does not recompute it. Writes go through the draft, whose body and view carry
`ingresses` (`{name: ingress | null}`); the console module's `stage` tool takes
`patch.ingresses` the same way. `GET …/stats?by=ingress` groups by the ingress a session
came through. `@arbor/client`: `OpenOptions` takes `ingress` (default `latest`) and
`root` (default the first exposed), `PartitionSendOptions` `ingress` and `root`
(required), the handle and `SessionView` carry `ingress` (the read from the session's
`arbor.ingress` label) and `entry`, `PartitionState` carries `runningRevision` and
`roots`, and `revision` is not an option (the explicit open is not a participant's). The
client still names only participant routes.

## 10. What changes in the code

| Where | Change |
|---|---|
| `usecase/build.go` | `BuildCmd` gains `Version`, `Defaults`, `Toolchain`; the version rules of §4; the contract hash on `Build` |
| `catalog` | `Release.Version` is a semver string; `Build.Contract`, `Build.Package` (the tarball's ref); settings as three documents; `packages:read` in the scope table; the packument and tarball reads |
| `domain` | `ContractOf(manifest)` and its hash; `AppSettings` merge order; the settings schema's "where it may live" marks |
| `httpapi` | the API at `/v1`, the console at `/ui/`, the registry at `/npm/`, `/arbor` gone; `X-Arbor-Contract` and `contract_drift` |
| `script/tsgen` | the per-app generator and the tarball writer |
| `sdk/client` | `@arbor/client`, a second package in the repo with its own tests; the console imports it |
| `cli` | `init`, `env`, `dev`, `deploy`, `release`, `settings`, `pull`, `npm`, `session`, `docs`; `admin publish`/`release` removed; `seed` reshaped |
| `web` | onto `@arbor/client` |

In that order: the version and contract rules first (small, kernel-free,
and the catalog's tests cover them), then the three settings documents,
then the registry and the generator, then `@arbor/client`, then the CLI,
whose commands are thin over routes that by then exist.

## 11. Left out, and decisions

- Decided (2026-10-10): the scope is `@arbor`, the client is served from
  the node under it, a project may name another scope (§8); an environment
  may refuse a capability, by absence or by policy (§5); the API is at `/v1`
  with no `/arbor` prefix, the console at `/ui/`, the registry at `/npm/`
  (§9).
- A multi-node environment (Postgres and Redis behind one host) is one
  environment; nothing here distinguishes it.
- `arbor pull` of prompts assumes the tag the override names; a prompt
  edited in the console without a tag is pulled as `latest`.
- The generated package types client tools and events only when the bundle
  declares their schemas; an untyped tool is `unknown` in the package, which
  is the incentive to declare.
- Secrets never travel: a deploy that finds a literal credential in
  `defaults` is refused, the same check `GetAppSettings` redacts by.
