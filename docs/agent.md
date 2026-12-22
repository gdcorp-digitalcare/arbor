# Working on an Arbor app: the coding agent's page

> Shipped in the `arbor` binary (`arbor docs get docs/agent.md`), so it describes the CLI
> installed. `arbor init` writes a short `AGENTS.md` into a new project that points here.
> A coding agent in the app's repository makes the changes; the console is where a person
> reviews them (`docs/2026-10-25-design-agent-cli.md`). Each usage line below is the command's own
> (`arbor <cmd> --help`, its `[flags]` left off), with its `--json` form in the comment
> beside it; when one disagrees with this page, the help wins.

## 1. Environments

An environment is a node the project knows by name: `{name, host}` in `arbor.yaml`, plus a
token under `~/.arbor/envs/<project>/<env>/token` (mode 0600), never in the project. `local`
is always there: the project's dev node (`arbor dev watch`), which needs no token. Its host is a
port (`ARBOR_DEV_PORT`, `.arbor/port`, `dev.port`, else 8787), and a node `dev watch` started names its
project in `X-Arbor-Project` on every response: a project command on `local` probes `/healthz` once
and refuses a node of another project (`conflict.other_project`: point `ARBOR_DEV_PORT` or `dev.port`
at this project's node, or run `arbor dev watch` here). A node that names none (`serve`, `node`) and a
`--server` given on the command line are not checked.

```
arbor env list [--json]                          # [{name, host, token}], token: stored or not
arbor env set --name <env> --host <url>          # --json: the result
arbor env login --env <env> (--code <invite> | --token-stdin)    # --json: who the token is
```

- **Name the environment on every command, right after the command's words**:
  `arbor draft publish --env play`. The default is `local`, for a person at the keyboard;
  a permission rule sees only an `--env` that is written out.
- A missing or refused token is `auth.*` (exit 3). Ask the person to log in; never look for
  a token, and never write one into the project.

## 2. The loop

### Configuration

An app's configuration is one document of flat keys (`actor.front.model.model`,
`prompt.style`, `tool.lookup.description`, `var.GREETING`, `app.budget.session_micros`).
Changes are staged into the app's **draft** and published as one revision.

1. Read the app before changing one you have not seen (its actors, tools, prompts, roles,
   what it needs and what its configuration sets):
   ```
   arbor release sheet [<version>] [--draft] --env <env> [--json]   # --json: the sheet document
   ```
2. Bring what the environment tuned into the project (`arbor.yaml`'s defaults and
   `prompts/`; a key whose scopes leave out `app` stays on the node: `arbor settings schema`
   shows each key's scopes and whether it is live):
   ```
   arbor pull --env <env> [--dry-run]               # --json: the result
   ```
3. Learn the keys: one line per key or pattern, its type, default and description, the
   patterns filled with the app's own actors, prompts and tools:
   ```
   arbor settings schema [<prefix>] --env <env> [--app <app>] [--json]   # --json: {fields}, the whole tree
   ```
4. Read the configuration, or one key (staged changes are not in it):
   ```
   arbor settings get [<key>] --env <env> [--kind defaults|environment|overrides|effective]   # --json: the node's answer
   ```
   Or read it key by key as a revision runs it, each key's default, override, effective
   value and home, with the keys changed since the revision before (`--draft`: the draft's
   changes beside what is live), and what the live configuration changed since `latest`
   was published (an environment put mints no revision):
   ```
   arbor settings tree --env <env> [--revision <n> | --draft] [--app <app>] [--json]   # {fields, diff}
   arbor settings drift --env <env> [--app <app>] [--json]                             # .keys[] | {key, from, to}
   ```
5. Stage keys. The value is JSON when it parses as JSON, else a string; `key=` or
   `--null key` removes the key. It publishes nothing and prints the draft's review:
   ```
   arbor settings set <key>=<value> ... [--null <key>] --env <env> [--note <text>]   # --json: {env, draft, review}
   ```
6. Review the draft: each change by key (`key: from → to`), the release it moves to, what
   blocks the publish and what it warns:
   ```
   arbor draft review --env <env> [--app <app>] [--json]   # .changes[] | {path, from, to}
   arbor draft get --env <env> [--app <app>] [--json]      # {base_revision, release, note, …}
   ```
7. Publish **only when allowed**; otherwise stop and say the draft is ready. A moved base is
   `conflict.draft_stale` (review again); a block is `req.invalid.draft`, each one named:
   ```
   arbor draft publish --env <env> [--app <app>] [--note <text>] [--json]   # {revision}
   arbor draft discard --env <env> --yes [--app <app>] [--json]             # {app, discarded}
   ```

`arbor settings override <key>=<value> ... [--null <key>] --env <env>` writes the live
overrides document outside the draft, unreviewed. Do not run it unless told to.

### Code

Edit the bundle (`app.ts`, `prompts/*.md`, `docs/`), check it, ship it:

```
arbor build [app-dir]        # --json: {ok, app, hash, bytes, out, warnings, diagnostics}
arbor deploy --env <env> [--label <l> | --no-label] [--note <text>] | deploy --env <env> --release <version> --from <env>   # --json: the result
```

- `arbor build --json | jq '.diagnostics[] | select(.severity == "error")'`. A build
  publishes nothing.
- `deploy` sends the sources (the node builds them), releases `package.json`'s version,
  publishes a revision and moves `latest`; `--no-publish` stops at the release. New code
  needs a new version: the same version with other sources is `conflict.version_taken`, a
  contract change within a version's line `conflict.contract_changed`; either names the
  version to use (the detail `version` with code `next`), so one refusal is enough. A value the environment still lacks exits 2 and prints the
  `arbor settings set … --env <env>` and `arbor draft publish --env <env>` that finish it.

Before designing an actor that calls tools with outside effects, holds calls (an approval, a
client tool, external work) or is followed by a client, read the quality report
(`arbor docs get docs/quality-report.md`; [`docs/quality-report.md`](quality-report.md)). It
states what the runtime asserts under crashes and concurrency, one numbered assertion at a
time: what you may rely on, the TypeScript you write for it (`ctx.idempotencyKey`, a tool's
`annotations` and `interrupted`, `needsApproval`, `session.follow`), what you see when it
fails, and how far it is checked. Design to its "What you may rely on" lines, and around the
cases it calls Bounded or Not kept.

### Undo

A publish is one label move from undone, `arbor label set latest --revision <n> --env
<env>` with the revision `latest` named before:

```
arbor label set <label> --revision <n> --env <env>             # --json: the node's answer
arbor release list --env <env> [--json]                        # .releases[] | {version, revisions, labels}
arbor release diff [<version>] --env <env> [--from <v>] [--json]   # .files[] | {path, change, diff}
arbor release tree [<version>] --env <env> [--json]                # the sources, by directory
arbor release capabilities [<version>] --env <env> [--revision <n>] [--json]   # .capabilities[] | {name, state, check}; .connections[] | {name, provider, recipe}
arbor label list --env <env> [--json]                    # .labels[] | {label, revision}
```

Never run `label set`, `label rm`, `ingress set` or `ingress rm` unless told to. `release`
only reads (`list`, `sheet`, `diff`, `tree`, `capabilities`), so the recipe below lets it run.
A prompt tag move, a label move and an ingress move are live changes with no draft in front
of them: ask first.

## 3. Watching

These block until they end; give them a bound:

```
arbor session follow --session <id> [--root <name>] [--after <pos>] [--for 30s] [--until reply]   # --json: a frame a line
arbor admin session watch --session <id> [--for 30s] [--until-closed] [--json]            # --json: a frame a line
arbor quality experiment run <experiment> [--candidate cN]... [--app a] [--parallel n] [--repeat n] [--keep] [--fail-fast] [--cell-timeout 5m] [--space key,...] [--poll 1s] [--json]
arbor quality benchmark run <name> [rN]... [--app a] [--parallel n] [--repeat n] [--keep] [--poll 1s] [--json]
```

- A frame is `{event, id, data}`: `arbor session follow --session s-1 --for 30s --json | jq
  -c 'select(.event == "entry") | .data'`. `--until reply` ends the follow at the entry
  root's first final reply past the step that consumed your last post (`GET …/messages/{id}`,
  `consumed_pos`: never a reply of a turn already running when the post landed), so `arbor session send --session s-1 "hi"`
  then `arbor session follow --session s-1 --until reply --for 2m` returns with the reply.
  A follow that is cut (the node restarting, an edge in between) opens the stream again from the
  last position it printed; nothing is printed twice. It ends on its own only after eight
  opens in a row brought nothing, with an error.
- `quality experiment run` and `quality benchmark run` follow the run to its end and **exit
  1 when a replay could not run** (a grade never fails a run); the table is a row per arm:
  its score (the mean of every grade), each eval's mean and count ("didn't fire on N of M"
  when an eval that matched the cases' originals did not fire on their replays), the cost,
  the rank; each replay that could not run is named below with its reason. `--json` prints
  the run. Tuning an app is this loop: `arbor quality experiment add --question <text>
  [--base n] [--eval e]... [--objective eval=w,...,cost=w] [--case id]... [--set key=value]...`
  (its first candidate), `quality experiment run`, `quality experiment report <experiment>`
  (the latest run's grid of deciding eval × arm with each delta against the base), `quality
  experiment candidate drop <experiment> cN` and `candidate add <experiment> [--overlay
  file|-] [--prompt id=file]... [--set key=value]...` (a tweak is a new candidate), run
  again, `quality experiment holdout <experiment>` (the held-out cases graded once), then
  `arbor quality experiment conclude <experiment> --promote cN [--from latest|tested]
  [--note text]`, which stages into the draft and publishes nothing. A case comes from a
  probe (`arbor quality probe add --session <id> --at <pos> [--set key=value]...`, then
  `probe keep <probe> --experiment <id>` or `probe formalize <probe> --question <text>`) or
  is copied from another owner (`quality case keep <id> --into experiment:<id>`). A replay that
  never comes to rest fails `timeout` after `--cell-timeout` (default 5m); a run that
  hangs: `arbor quality experiment cancel <experiment> <run> [--json]`.

Reading what a session did: `arbor session activity --session <id> [--actor <name>]
[--mechanics] [--limit <n>] [--after <activity>] [--json]` prints it as activities (each actor's busy
period, from the message that woke it to idle) and their acts in plain sentences: the message it
read, what the model said, each tool it ran with its result, what it asked its workspace (the
command and its first output lines), the children it started (their activities nested under),
what it waited on and how that ended, its reply, a failure and whether it was retried; an
activity that a timer of the actor's own began says which activity it continues, and one that
replied while a child still owes a report says whom it still expects. Each model call is a line
of its own (what it wrote, which tools it chose, with its time), and each activity's header gives
its model and tool calls, tokens and cost. It is the
first thing to read after a run that went wrong; `--mechanics` adds the bookkeeping (the acts and
clauses marked mechanical, and the activities that are only bookkeeping, a start with the session
and nothing else, a stop and its close, which are otherwise counted in one line at the end), `--json` the
route's body (`GET /v1/apps/{app}/sessions/{id}/view/activity`) with each act's steps for `view/ledger/{step}`.

An ingress of kind `a2a` requires a bearer token: A2A has no way for an anonymous caller to carry a session between requests, so Arbor does not accept anonymous A2A callers (the door answers 401); use an `http` ingress, with the anonymous audience admitted in the app's settings, for a public, anonymous surface.

Talking to the app: `arbor session open [--app <app>] [--ingress <name>] [--root <name>]`
prints the session's id alone on stdout (`SID=$(arbor session open --env play)`; the
session talks to `--root`, by default the first root the app exposes; `--set key=value`,
repeatable, gives this session alone a value of a key tagged `session`, `app.caps` the
first, and refuses any other key with `req.invalid.params` naming the key and its scopes); `arbor session send
--session <id> <text>`, or to a partition `arbor session send --partition <key> --root
<name> <text>` (both, and `session open`, go under an `Idempotency-Key`: one per run, printed as
`key: …` on stderr and as `key` in the `--json` body; when a run fails with the answer lost, run it again with
`--key <that key>` and the node answers the first attempt, marked `repeated`, instead of storing a second
message or opening a second session); `arbor session outbox --session <id> [--after <pos>] [--limit <n>]
[--json]` (`{entries, next}`). A session's routes are under its app
(`/v1/apps/{app}/sessions/{id}/…`): inside a project a session command uses the project's
app; outside one pass `--app <app>` (an operator's credentials find it by the session's id);
a session of another app answers `not_found.session`. An open's role is the first the root's gate admits that
the role map gives you; a second person takes a seat in a session already open by naming the role:
`arbor session join --session <id> --role <role> [--subject <id>] [--audience <a>]`
prints the participant's id alone on stdout (with `--subject`, an invitation, which needs
`session.grant`); `arbor session leave --session <id> [--participant <pid>]` gives up your
own seat or, with the grant, another's. An operator (`admin:write`) closes an actor to some
roles while the session stays open, or reopens it: `arbor admin session inbox --session <id>
--agent <id> (--refuse <role>[,<role>...]|all [--reason <text>] [--message <text>] |
--accept) [--json]` (the whole list, applied by the actor's next step; docs/model.md §2.2
"The inbox control"); `arbor session get --session <id>` prints who each actor refuses.

Testing what happens later without waiting for it: on a dev node (`arbor dev`), or on a
fork or a replay's session anywhere, `arbor admin session clock advance --session <id> --by
24h [--json]` advances that session's clock, so a follow-up an actor set for itself a day
out, a join's deadline, an approval's or a held call's expiry fires now, the node's clock
unmoved (`{session_id, clock_offset_ms, due}`: due is how many messages became due; the
session's read shows `clock_offset_ms`). A live session on a node not in development mode
refuses it (`conflict.clock_fixed`). Advance to each next timer and let the session rest
between, since an actor takes its messages in arrival order, not due order. The actor's own
idea of now is the node's: code that stored a time and asks how long ago sees the node's
clock, not the session's (docs/model.md §2.11 "The session's clock").

A session's workspaces (an app that uses the coding module, docs/2026-11-09-design-coding-tools.md):
`arbor session workspace list <session> [--json]` lists each one's repository, branch, head,
state and running processes (`p1:5173`, a process and the port it listens on);
`arbor session workspace status <session> <name> | log [n] | diff [path] | checkout <ref> |
push | processes | kill <id> [--json]` posts the operation to the workspace and prints its
answer (`processes` each one's id, state, ports and exit; `kill` ends one and what it
started). Every command a workspace runs is under the OS sandbox its node has (`arbor run`
says which, or why none can run: then every command is refused, `unavailable.sandbox`);
`coding.sandbox`, `coding.network.allow`, `coding.env`, `coding.approve` and
`coding.browser` are environment settings (`arbor settings schema coding`), as are
`coding.tool.patch.enabled` (ws_patch for an agent; on by default for a GPT model). Every
workspace is local: its clone is on the node, and a node that shares a fleet refuses one
(`conflict.coding_fleet`). A node whose `--coding-sandbox` allows `none` holds no
credential: a workspace of a repository with `auth`, or whose `coding.env` holds a secret reference, is refused there at its open and push
(`conflict.coding_node_unconfined`), whatever its own `coding.sandbox`.

Totals over a window (the output is the route's JSON with or without `--json`; grouping by
revision, ingress or actor reads the project's app unless `--app` names another):

```
arbor stats [--app <app>] [--by revision|ingress|actor|model|app] [--window 1h|24h|7d|all]
arbor stats --by app --json | jq '.rows[] | {key, turns, spend: .spend.total_micros}'
```

A stored metric over time (the route's JSON with or without `--json`): `arbor metrics list`
names every metric with its kind, unit and dimensions; `arbor metrics series` reads one, a
point a step (a counter's rate or sum, a gauge's last or mean, a histogram's p50, p95 or
p99), each `--where` an equality filter on one of its dimensions. A node on Redis reads
every node's samples (six hours at a minute), any other node its own:

```
arbor metrics list
arbor metrics series <metric> [--window 1h] [--step 1m] [--agg rate|sum|last|mean|p50|p95|p99] [--where <dimension>=<value>]...
arbor metrics series arbor.llm.latency_seconds --agg p99 --where bundle.app=care --json | jq '.series[].points'
```

A session's traces and their logs (`arbor trace session|agent|id`, and the session's
logs at `GET /v1/apps/{app}/sessions/{id}/logs`) read the fleet's store on a node on Redis, so a turn
another node ran is there too.

### Held calls

A held call is a tool call that waits for an answer before the agent goes on: a client tool
for someone to run, or an approval of a call that needs a person's yes, a workspace's
`ws_push` among them (docs/held-calls.md). It stays held until one answer settles it or its
timeout does.

```
arbor session call list --session <id> [--json]     # .calls[] | {call_id, tool, reason, arguments, state}
arbor session call answer --session <id> --call <call_id> --approve|--deny [--note <text>]
arbor session call answer --session <id> --call <call_id> --result '<json>'|--error <text>
```

`--approve` and `--deny` answer an approval; `--result` and `--error` answer a client tool.
The call's id is the flag `--call`, never a word after the command (that is refused,
`req.invalid.params`, field `call`). A held `ws_push` is answered the same way.

An approval may be addressed to a role (`staff`, say) rather than to the operator. The
command answers as whoever its credentials are, so on a dev node an answer for a person
seated in that role is that person's when it carries their own token: mint it, then give it to
the commands that join and answer. The answer's `by` is then that person's subject, not the
operator's.

```
TOKEN=$(arbor dev token --subject sam --audience employee)
arbor session join --session <id> --role staff --token "$TOKEN"
arbor session call answer --session <id> --call <call_id> --approve --token "$TOKEN"
```

A role joined by invitation (`join: 'invite'`) refuses that self-join. There the operator seats
the person (`arbor session join --session <id> --role staff --subject sam --audience employee`,
with the operator's own credentials), and the answer still carries the person's token, so it
is theirs.

Approve only what the task says you may. An approval the project's instructions say a person
reviews (a push, a refund, a deploy) is that person's to give: list it, say what it would do,
and leave it held. `arbor dev token` is on the permission recipe's ask list for the same reason.

## 4. Output and errors

- **`--json`** on every command but those that run a node prints the route's body
  unchanged on stdout, or the small object the command's help names. Shape it with `jq`;
  there is no field selection.
- **A list that pages** takes `--limit` and `--after`, and its JSON carries `next`, absent
  at the end: `arbor session outbox --session s-1 --limit 50 --json | jq '.next'`. A
  session's positions (`pos`, what `--after` takes) are the node's one ledger sequence:
  they order the session and resume a read, but a fresh session starts high and they skip
  the numbers other sessions took. Pass back a `pos` or `next` you were given; never count.
- **An error** under `--json` is the envelope as one JSON object on stderr:
  `{"code", "reason", "details", "retryable", "trace_id"}`. Match on `code` by prefix;
  a validation detail carries `field`; `retryable` says whether trying again can help.
  Without `--json` it is prose.
- **The exit code** follows the code's category (`exitCode` in `cli/root.go`):

| Category | Exit |
|---|---|
| `req.*` | 2 |
| `auth.*` | 3 |
| `not_found.*` | 4 |
| `conflict.*` | 5 |
| `unavailable.*` | 6 |
| `limit.*` | 7 |
| cancelled (Ctrl-C) | 130 |
| anything else | 1 |

- **A destructive command needs `--yes`**: `rm`, `purge`, `erase`, `discard`, `terminate`,
  `revoke`, `kill`, `reset` and their like (`dev clone`, `admin identity reissue`), whose
  effect no other command undoes. Without `--yes` it refuses at once off a terminal or under
  `--json` (`req.invalid.params`, field `yes`, exit 2), before anything is sent; on a terminal
  it asks once. Pass `--yes` after the arguments, and only once the person has agreed: these
  are in the recipe's ask list.
- Nothing else prompts and nothing pages. Colour appears only on a terminal without `NO_COLOR`.
- The docs: `arbor docs search <query...>`, `arbor docs get <path> [--heading <heading>]
  [--json]`, `arbor docs list [--json]`. A heading matches in any case, with or without its
  section number (`--heading "The rules"` finds `5. The rules`).

## 5. The rules

- **Stage; never write a live document unless asked.** `settings set` and `quality
  experiment conclude --promote` stage. `settings override`, `settings replace`, `deploy`, a tag move, a label move
  and an ingress move are live.
- **Always pass `--env`**, right after the command's words.
- **Never run `settings override`, `label set` or `ingress set` without being told to.**
- **Read the sheet** (`arbor release sheet --env <env>`) and `arbor settings schema` before changing
  an app you have not seen.
- **A draft left pending is the normal end of a task**: say what it changes (`arbor draft
  review --env <env>`) and that it is ready to publish.
- A default every environment shares goes in `arbor.yaml`'s `defaults` and ships with a
  deploy; what lives only on one node (a model's configuration, a provider, a credential,
  a host) is staged in that environment with `settings set`.
- A credential is a reference (`secret:<ref>`, `${NAME}`), never a value in the project.
  The value lives in the environment's secret plane, put by an admin: `printf %s "$TOKEN"
  | arbor admin secret set app/<app>/<name> --env <env>` (stdin, `--from-file` or
  `--from-env`, never an argument), `arbor admin secret list [--scope <scope>] [--under]
  --env <env> [--json]` (never a value), `arbor admin secret rotate` and `rm`. Setting,
  rotating or removing a secret is a live change: ask first. `secret:<name>` finds the
  participant's, the partition's, the app's, then the environment's record, then, only if
  the operator lists it, the node's process variable of that name; `secret:env/<name>` pins
  a scope. The plane is where a credential lives: `${NAME}` (and that last step) reads a
  process variable only when the node lists it (its `--env-refs`, or a local `dev watch`
  node's `.env` names), never `ARBOR_*`, the root key's variable or a cloud credential
  (`AWS_*`, `GOOGLE_*`, `GCP_*`, `AZURE_*`); a write naming another is refused
  (`req.invalid`, code `env_ref`, at the key it was written), and an agent never asks the
  operator to list a variable the plane can hold.
- A connection (`uses.connections` in the bundle: a person's, the app's or a tenant's
  authorization at a provider) needs the environment's recipe: `arbor admin recipe list
  --env <env> [--json]` shows each (`complete: false` is a shipped template with no client
  yet), `arbor admin recipe set <name> --client-id <id> --client-secret secret:<name>
  --env <env>` completes one (the secret put first with `arbor admin secret set`). A publish
  is refused while a declared connection's recipe is absent or incomplete
  (`connections.<name>.provider`); a declaration with no `scopes` warns
  (`connections.<name>.scopes` `none`: the provider's defaults apply, which can be far more
  than the app needs): declare the least it needs. `arbor connection list --env <env> [--as
  app] [--json]` reads a holder's status (never a token; `refresh` says whether the node can
  renew it); `arbor connection authorize <name> --env <env>`
  prints a URL a person opens in a browser: hand it over, never open or follow it yourself.
  Setting or removing a recipe and `arbor connection revoke` are live changes: ask first.
  An `mcp` recipe (an MCP server's URL) registers the node with its authorization server on
  its first authorize, or with `arbor admin recipe register <name> [--client-id <id>]
  --env <env>` (a live change: ask first). In code: `auth: { connection: '<name>' }` on an
  `arbor:http` endpoint, `connection: <name>` on a tools file's MCP server,
  `ctx.needConnection('<name>')` ahead of any call; a call whose holder has not connected
  holds for them with a link (`call_waiting` `{connection, url}`): hand the link to the
  person, never open it yourself. A shared root acting for the app is refused a person's
  connection: give each person their own worker (`.instance('participant')
  .principal('opener')`).

## 6. The permission recipe

Generically: **allow reads and staging; ask before `draft publish`, `draft discard`,
`label set`, `label rm`, `ingress set`, `ingress rm`, `deploy`, `settings override`,
`settings replace`, `session terminate`, `dev reset`, `dev clone`, `connection revoke`,
`session workspace kill`, `dev token` and every `quality … rm`; deny nothing.** Every destructive
command among them also refuses without `--yes`. A write with a
different blast radius is always its own command, never a flag on a safe one, so the
prefixes tell them apart. In Claude Code, in `.claude/settings.json`:

```json
{
  "permissions": {
    "allow": [
      "Bash(arbor settings get:*)",
      "Bash(arbor settings schema:*)",
      "Bash(arbor settings tree:*)",
      "Bash(arbor settings drift:*)",
      "Bash(arbor settings set:*)",
      "Bash(arbor draft get:*)",
      "Bash(arbor draft review:*)",
      "Bash(arbor pull:*)",
      "Bash(arbor build:*)",
      "Bash(arbor session:*)",
      "Bash(arbor quality:*)",
      "Bash(arbor stats:*)",
      "Bash(arbor metrics:*)",
      "Bash(arbor docs:*)",
      "Bash(arbor env list:*)",
      "Bash(arbor release:*)",
      "Bash(arbor revision:*)",
      "Bash(arbor label list:*)",
      "Bash(arbor ingress list:*)",
      "Bash(arbor ingress get:*)",
      "Bash(arbor ingress log:*)",
      "Bash(arbor admin session watch:*)"
    ],
    "ask": [
      "Bash(arbor draft publish:*)",
      "Bash(arbor draft discard:*)",
      "Bash(arbor label set:*)",
      "Bash(arbor label rm:*)",
      "Bash(arbor ingress set:*)",
      "Bash(arbor ingress rm:*)",
      "Bash(arbor deploy:*)",
      "Bash(arbor settings override:*)",
      "Bash(arbor settings replace:*)",
      "Bash(arbor session terminate:*)",
      "Bash(arbor dev reset:*)",
      "Bash(arbor dev clone:*)",
      "Bash(arbor connection revoke:*)",
      "Bash(arbor session workspace kill:*)",
      "Bash(arbor dev token:*)",
      "Bash(arbor quality eval rm:*)",
      "Bash(arbor quality benchmark rm:*)",
      "Bash(arbor quality benchmark case rm:*)",
      "Bash(arbor quality case rm:*)",
      "Bash(arbor quality experiment rm:*)",
      "Bash(arbor quality monitor rm:*)",
      "Bash(arbor quality probe rm:*)"
    ]
  }
}
```

A lower environment may let `draft publish` and `deploy` run without asking: an allow rule
naming it (`Bash(arbor draft publish --env test:*)`) and the ask rule narrowed to the
others (`Bash(arbor draft publish --env prod:*)`), since an ask rule wins over an allow
rule. `arbor init` writes the same recipe into the project's `AGENTS.md`.
