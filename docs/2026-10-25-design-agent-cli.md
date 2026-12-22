# The CLI as the agent's surface, and the drafter's retirement

**Design · built 2026-10-25 · written by the owner with Claude sessions.**

> **Brief, 2026-10-25.** Follows `docs/2026-10-23-design-overlay.md` (built through O5) and revises
> `docs/2026-10-07-design-drafter.md` (2026-10-07). The owner's finding after living with the console
> through the ingress and overlay programs: the console is for reviewing, and changes to an
> app should come from a coding agent working in the app's repository, not from forms, guided
> flows or an agent Arbor runs itself. Owner decisions recorded here: the drafter is removed
> and no default agent replaces it; the meta layer stays (an app may watch and mutate Arbor
> apps, Arbor just ships no such app); the surface for an external agent is the CLI, not MCP;
> `arbor docs` stays and gains the agent's page; the draft stays as the place changes are
> staged and reviewed; Arbor does not gate publishing, since approval already lives in the
> coding agent's permission system and a published revision is one label move from undone.

## 1. The finding

The drafter brief's first finding still holds: the configuration is a short JSON document and
the form that edited it was fifteen sections around four things that matter. The overlay
program made the document flat keys, and the console a list of them. What changed is who
edits. An app's configuration and its code are designed together, and only one party can see
both: the coding agent sitting in the app's repository, which writes the bundle, reads the
docs and can stage the configuration to match. The drafter sees the node and not the repo.
It also costs a model Arbor pays for, and its prompts quote `docs/model.md` verbatim and break
whenever the docs move (O5 hit exactly that, 2026-10-25).

Three things follow.

- **The console reviews.** It shows the sheet, the configuration, the draft's changes by key,
  the revisions, the sessions and the evals. It keeps the one-key edit the overlay program
  built (a person fixing a model name should not need a coding agent), and it grows no more
  editors, modals or guided flows. New write surfaces are commands.
- **The CLI is the agent's surface.** A coding agent has a shell. It discovers a CLI through
  `--help` on demand and pays nothing for the commands it does not use, where an MCP server
  loads every tool's schema into its context on every turn. A CLI composes with `jq`, runs
  in CI and is tested the way the rest of Arbor is. MCP earns its place only for an agent
  with no shell, and nothing here is one: an Arbor app that wants to drive Arbor has
  `arbor:node` and the console module. Not built, with the reason recorded (§8).
- **Approval is the coding agent's, by command shape.** Every coding agent's permission
  system matches on the command's prefix (Claude Code: `Bash(arbor settings set:*)`). A
  person says "stage freely, ask before publishing" as an allow rule on one command and an
  ask rule on another. That holds only if a write with a different blast radius is always
  its own command and never a flag on a safe one: a rule that allows `settings set` must not
  let the agent publish by adding `--publish`. The flags that escalate go (§4).

## 2. What goes

- **The drafter bundle** `apps/drafter` (`app.ts`, its seven prompts, `arbor.yaml`), its
  publish at boot (`cli/drafter.go`'s `bootConfig`, `--no-drafter` on `serve`, `node` and
  `dev watch`), `scenario_drafter_test.go`'s drafter rows and `scenario_creator_test.go`
  (the creator forest, `docs/2026-10-07-design-drafter.md` §7). The app-bump rule in `CLAUDE.md`
  shrinks to `apps/evals` (an `sdk/src` change bumps it alone).
- **The console's authoring pages**: creating an app (`web/src/features/apps/create/*`,
  `routes.create`, the "New app" entry: `arbor init` is how an app starts) and the drafter
  pane on the Configuration tab (`web/src/features/apps/drafter/*`). The session views that
  render a creation (`timeline.ts`, `ChatPane`, `TilesView`, `useSessionLive` where they
  name it) lose that branch.
- `docs/2026-10-07-design-drafter.md` gains a dated note at its head: §4.2, §4.3 and §7 retired by this
  brief; §2 (the sheet), §3 (JSON mode) and §4.1 (the console module) stand.

## 3. What stays

- **The meta layer.** The console module (`module/console`, `uses: { console: {} }`) is an
  app that watches and mutates other Arbor apps from inside Arbor, under the identity it
  runs as, staging and never publishing. The drafter was its only tenant. The module stays
  with its tests on a test bundle; Arbor ships no app on it. Its name and its overlap with
  `arbor:node` (which exposes nearly the same calls: drafts, prompts, revisions, labels, the
  sheet) are an open item (§8), not this brief's.
- **The sheet** (`release sheet`, `GET …/sheet`, `usecase/sheet_*`), **the configuration
  reference** (`usecase/reference.go`, the console's reference page) and **`arbor docs`**.
  They are what an agent reads before it asks for anything, the drafter brief's "knowing
  what to ask for", and §5 puts the agent's page among them.
- **The draft.** A whole proposed document, patched by key, reviewed by key, published by a
  person or by an agent the person has allowed. It is the one write path for every agent:
  the evals promote stages into it, `settings set` stages into it, `arbor:node` and the
  console module stage into it.
- **The evals app** (`apps/evals`: the judges and the simulated user). It is the evals
  module's machinery, not an authoring agent; E7's tuner, never built, is now the external
  agent proposing variants over `arbor eval` (§8).
- **The console's one-key edit** and the JSON view, as built by O4. The key list stays the
  Configuration tab's default (owner, 2026-10-25).

## 4. Command shape

The rule: **a write with a different blast radius is a different command.** Staging,
publishing, writing a live document and deleting are never spellings of one command. A flag
narrows (`--dry-run`, `--no-publish`, `--limit`); it never widens. The environment is passed
as `--env` on every command the agent runs, so the rule can see it (`Bash(arbor draft
publish --env play:*)`); the `local` default stays for a person at the keyboard.

Applied to today's tree:

- `arbor settings set … --publish` goes. `settings set` stages and prints the review.
  Publishing is `arbor draft publish`.
- `arbor settings set … --override` goes. Writing the overrides document outside the draft
  becomes `arbor settings override <key>=<value> … [--null <key>] --env <env>`, its own
  leaf with its own help (an override is `arbor pull`'s business; a concurrent change is
  `conflict.stale_version`). Its old `--publish` form (a revision of the newest release)
  goes with it: publish a revision with `arbor draft publish`.
- `arbor admin draft get|review|publish|discard <app>` becomes `arbor draft
  get|review|publish|discard --env <env>` in the project group beside `settings`, the app
  the project's. The draft is an app's, not the node's; the operator's spelling goes under
  the no-alias rule (`CLAUDE.md`, "No backwards compatibility"), and the console's and the
  docs' hints follow. Where a command needs the app outside a project, `--app` as the eval
  commands take it.
- `arbor deploy --no-publish`, `arbor pull --dry-run`, `arbor dev reset --force` and `arbor
  release` already fit (narrowing flags; the destructive command its own leaf).
- The undo is one command the agent's page names: `arbor label set latest --revision
  <n>`. A person who allows `draft publish` in a lower environment knows the agent can back
  it out.

The permission recipe this produces, in Claude Code's form, is the agent page's (§5); the
generic statement is three lines: allow reads and staging, ask on `draft publish`, `label set`,
`deploy` and `settings override`, deny nothing.

## 5. The agent's page

`docs/agent.md`, shipped in the binary like every doc (`arbor docs get docs/agent.md`),
named from `arbor --help`'s first line after the usage, and the source of the `AGENTS.md`
that `arbor init` writes into a new project. The project file is short and points at the
shipped page, so a binary upgrade updates the guidance without touching the repo; it carries
only what a project owns: the app's name, its environments, and the permission recipe.

The page says, in this order, with every command spelled out and a `--json` form beside it:

1. **What an environment is** and how the agent names one (`--env`, `arbor env list`, where
   the token lives and that it is never in the project).
2. **The loop**: `arbor pull` to read the environment into the project; `arbor settings
   schema` to learn the keys (§7); `arbor settings get <key>` to read; `arbor settings set
   key=value` to stage; `arbor draft review` to see the changes by key and what blocks;
   `arbor draft publish` when allowed, else stop and say the draft is ready; `arbor label set latest --revision <n>`
   to undo. Code changes: edit the bundle, `arbor build` to check, `arbor deploy --env`.
3. **Watching**: `arbor session follow --session <id>` and `arbor admin session watch`, which block;
   `arbor eval run`, which blocks and exits 1 on a failed cell; `arbor stats`.
4. **Output and errors**: `--json` prints the route's body unchanged; an error is the
   envelope (`{code, reason, details, retryable, traceId}`) on stderr as JSON under
   `--json`, prose otherwise; the exit code follows the code's category (`req.*` 2, `auth.*` 3,
   `not_found.*` 4, `conflict.*` 5, `unavailable.*` 6, `limit.*` 7, anything else 1, a cancelled command 130,
   as `cli/root.go` maps them today; the page quotes the table from the code). Lists page with `--limit` and `--after`
   and say when there is more. Shape the rest with `jq`, one example per list.
5. **The rules**: stage, never write a live document unless asked; always pass `--env`;
   never `settings override` or `label set` without being told; read the sheet before
   changing an app you have not seen; a draft left pending is the normal end of a task.
6. **The permission recipe**, ready to paste:

   ```
   allow  Bash(arbor settings get:*)  Bash(arbor settings set:*)  Bash(arbor settings schema:*)
          Bash(arbor draft review:*)  Bash(arbor draft get:*)  Bash(arbor pull:*)  Bash(arbor build:*)
          Bash(arbor session:*)  Bash(arbor eval:*)  Bash(arbor stats:*)  Bash(arbor docs:*)
   ask    Bash(arbor draft publish:*)  Bash(arbor draft discard:*)  Bash(arbor label set:*)
          Bash(arbor ingress set:*)  Bash(arbor deploy:*)  Bash(arbor settings override:*)  Bash(arbor dev reset:*)
   ```

   with the note that a lower environment may move `draft publish` and `deploy` to allow,
   and that `arbor init` writes the same two lists into the project's `AGENTS.md`.

## 6. The output audit

What "AI friendly" is for a command, enforced by a test that walks `cli.NewRoot()`
(`cli/agent_surface_test.go`): every leaf command outside the node's own (`serve`, `node`,
`run`, `dev watch`, `soak`, `seed`, `admin migrate`) has `--json`; every list command names
`--limit` and `--after` where its route pages; every command's long help carries an example
of its JSON output or an example `jq` line; no command reads stdin except where its help says
so (`run --task-file -`, `env login --token-stdin`); no command prompts.

Today's gaps, from a walk of the tree (2026-10-25):

- **No `--json`**: `settings get|replace`, `admin bootstrap`, `admin draft *` (becoming
  `draft *`), `admin session get`, `ingress *`, `label *`, `admin price *`, `admin
  provider *`, `release list`, `revision get`, `admin session archive|purge`,
  `session list`, `session terminate`, `admin token`, `admin session unpark`, `admin session watch`, `build`,
  `docs list|get`, `env token`, `eval set put`, `schedule pause|resume`, `session
  archive|outbox`, `stats`, `trace *`. Each prints the route's body as the route answers it;
  a command with no route body (`build`) prints its own view.
- **Errors** are prose on stderr (`error: …` with the details indented). Under `--json` the
  envelope is printed as JSON on stderr, one object, so an agent reads the code without
  parsing prose; the prose stays otherwise. Exit codes already follow the category.
- **Paging** is per command (`session list --limit`, `session outbox --after`, `session
  follow --after`; the ledger's `?after=&limit=`). Every list whose route pages takes
  `--limit` and `--after`, and the JSON carries the position to continue from under one
  name, `next`; the human form says "N more" rather than ending quietly.
- **Terminals**: colour appears only in `dev watch`'s lines. It is off when stdout is not a
  terminal or `NO_COLOR` is set. No pager anywhere, and none is added.
- **Help**: `arbor --help` names `arbor docs get docs/agent.md`; each list command's help
  ends with a `jq` line, such as `arbor session list --env play --json | jq '.sessions[] |
  {id, status}'`; each command whose JSON body is not obvious shows a trimmed example.

Not added, with the reason: **`--schema` on every command** (an output schema per command is
generated from the view types or it rots; an example in the help serves an LLM better, and
if a generator falls out of the view types later, add the flag then); **field selection**
(`jq` does it, the bodies are small, and the help says so).

## 7. `arbor settings schema`

The one schema an agent composes against is the key list. `arbor settings schema [<prefix>]
--env <env> [--json]` prints the configuration's keys from `catalog.SettingsSchema` (the tree
the console's reference page and the JSON editor's hover text read, `usecase/reference.go`):
one line per key or key pattern (`actor.<name>.model.model`, `prompt.<id>`,
`tool.<name>.description`), its type, its default when the bundle sets one, and its
description; a prefix narrows it. With `--env` it reads the app's release so the patterns are
filled with the app's own actors, prompts and tools; without an app it prints the patterns.
`--json` prints the schema tree as `GET /v1/admin/settings/schema` (`settings.schema`) answers it.

## 8. Not in this brief

- **MCP.** Declined for the reason in §1. Revisit only for an agent with no shell.
- **A shipped meta app.** The owner may write one later (an external service that watches
  and mutates Arbor apps over the API, or a bundle on the console module). Nothing in Arbor
  needs to change for either; this brief only stops shipping one.
- **The console module's name and its overlap with `arbor:node`.** Two in-process surfaces
  for the same calls is one too many. Fold them once the drafter is gone and the module's
  only tenant is a test; a later brief.
- **E7's tuner.** The external agent is the tuner: it reads `eval results`, proposes
  variants with `eval variant add --set`, runs them with `eval run --space`, and promotes
  with `eval variant promote`. The in-house tuner agent is retired from `docs/2026-10-21-design-eval.md`
  §9 by a dated note, not built.
- **Tag and label moves without a draft.** A prompt tag move and a label move are live
  changes with no draft in front of them. Under a versioned system with `release` as the
  undo this is acceptable; the agent page tells the agent to ask first.
- **Field selection and `--schema`** (§6).

## 9. Tasks

| Task | Owns | Delivers |
|---|---|---|
| **A1** The drafter removed | `apps/drafter`, `apps/embed.go`, `apps.go`, `cli/drafter.go` (the evals app's flag stays), `console_module.go` where it names the drafter, `scenario_drafter_test.go` (its boot rows move to the evals app), `scenario_creator_test.go`, `web/src/features/apps/create/*`, `web/src/features/apps/drafter/*`, `routes.create`, the session views' creation branch, fixtures and `web_fixtures_test.go`'s hash, `CLAUDE.md`'s `apps/` lines and app-bump rule, `docs/2026-10-07-design-drafter.md`'s head note | A node boots without the drafter and with the evals app; no `drafter` or `creator` name in Go, `web/src`, `cli` or `apps` outside `docs/`; the console has no "New app" and no drafter pane |
| **A2** Command shape | `cli/settings.go`, `cli/draft.go` (the draft commands), `cli/commands.go`, the console's and docs' hints that name `admin draft`, `docs/2026-10-10-design-application.md` §6 | §4 as written: `settings set` without `--publish` and `--override`; `settings override`; `draft get\|review\|publish\|discard` in the project group; the deploy hint; `cli/*_test.go` following |
| **A3** `settings schema` | `cli/settings.go`, `usecase/reference.go` if it needs a flat view | §7 |
| **A4** The output audit | every `cli/*.go` in §6's list, `cli/root.go` (JSON errors, `NO_COLOR`), `cli/agent_surface_test.go` | §6 green under its test; `arbor --help` names the page |
| **A5** The agent's page | `docs/agent.md` (the `go:embed` glob in `docs.go` picks it up), `cli/init.go` (`init` writes `AGENTS.md`), `cli/root.go` (`--help`'s line) | §5, written against the CLI as A2 to A4 leave it; `arbor init`'s test reads the file back |
| **A6** Docs | `docs/model.md` §6 (the commands) and where it names the drafter, `docs/2026-10-10-design-application.md` §3 (what `init` writes) and §6, `docs/2026-10-21-design-eval.md` §9 (E7's note), `docs/history.md` ("The agent's surface (2026-10-25)"), `docs/tasks.md`, `CLAUDE.md` line 3 and the layout's `cli/` and `apps/` lines, this file's §9 marked built | Every doc says what the code does |

**Built (2026-10-25), every row.** A1 `5a37e9f` (the drafter removed from the node) and
`c51e8d3` (the console's authoring pages); A2 and A3 `a46e9d4` and `ea2646d` (command
shape, `settings schema`, their docs); A4 `5bdf136` and `4492bc2` (the output audit); A5
`e4b2a84` and `19efc8b` (`docs/agent.md`, `AGENTS.md` from `init`; `arbor --help`
already named the page, A4); A6 `2ed7825` (the docs). Decisions taken while building are in §10.

Waves: A1, A2 and A3 in parallel (no file overlap: A1 owns `apps/` and `web/`, A2 and A3
split `cli/settings.go` by function, with A3 adding a file of its own, `cli/settings_schema.go`);
then A4 (it touches every command, so after A2's renames); then A5 (the page is written against
the finished CLI); A6 last, with the gate. Each task ends in the full gate
(`make lint && make test && (cd web && pnpm install --frozen-lockfile && pnpm typecheck &&
pnpm exec vitest run) && go test ./ui/ && make test-integration && make build`).

Estimated cost, from the overlay program's rates: A1 ~400k Opus (the console's pages are most
of it), A2 ~250k, A3 ~120k, A4 ~500k (breadth, not depth), A5 ~150k, A6 ~200k; about 1.6M in
all.

## 10. Decisions taken while writing (dated)

- 2026-10-25: `admin draft` becomes `draft` in the project group rather than keeping both
  spellings (the no-alias rule) or leaving it under `admin` (a coding agent operating a
  project should not need the operator's group for the one command its permission rule most
  often names). Owner to confirm or overturn before A2 starts.
- 2026-10-25: `settings override` is a separate leaf rather than a mode of `settings set`, by
  §4's rule; its publish-a-revision form is dropped rather than moved, since `arbor draft publish`
  already publishes a revision.
- 2026-10-25: the agent's page is a shipped doc plus a short `AGENTS.md` from `init`, rather
  than a full `AGENTS.md` written into the project, so the guidance updates with the binary.
- 2026-10-25 (A4): a command whose output already was the route's body as JSON keeps
  printing it and takes `--json` as well (its tests read that output; a prose form for
  each was not asked for). The error envelope under `--json` uses the wire's own
  `trace_id` (`httpapi.Envelope`), not §6's `traceId`, so one shape is parsed everywhere.
- 2026-10-25 (A4): `--limit` with `--after` only where the route has a position:
  `session outbox`. `session list` keeps `--limit` alone (`GET /v1/sessions` has no
  cursor; adding one is a kernel store change, not an output audit) and says when the
  listing is full; `docs search`'s `--limit` is a ranking's top N; `session follow`'s
  `--after` is a stream's start. `session outbox`'s human form stays one JSON entry per
  line, so its "more entries (--after <pos>)" goes to stderr; its `--json` is
  `{entries, next}` with `next` the number `--after` takes. `eval runs|results --json`
  keep printing the items array they printed before.
- 2026-10-25 (A4): "no command reads stdin except where its help says so" is the rule
  the test holds: beyond `run --task-file -` and `env login --token-stdin`, the `-` file
  of `session fork|replay|import` and `eval probe|variant add` and `session chat`'s REPL
  read stdin, each named in its help (`stdinReaders` in `cli/agent_surface_test.go`).
- 2026-10-25 (A5): the recipe is shipped in Claude Code's `.claude/settings.json` form
  (`{"permissions": {"allow": […], "ask": […]}}`, ready to paste) rather than §5's
  two-line sketch, generated once in `cli/init.go` (`permissionRecipe`) and held equal to
  the page's by a test. Its allow list adds the reads the page tells the agent to run:
  `env list`, `release sheet`, `release list`, `label list` (to find the revision
  an undo names) and `admin session watch`. A lower environment's allowance is written as an
  allow rule naming it plus the ask rule narrowed to the others, not "move `draft
  publish` to allow", since in Claude Code an ask rule wins over an allow rule that
  also matches.
- 2026-10-25 (A5): the page gives the error envelope as the code prints it,
  `trace_id` (A4's decision), not §5's `traceId`; its exit-code table is `exitCode`'s
  and a test holds the two equal.
