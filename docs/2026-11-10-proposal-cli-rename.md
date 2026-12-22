# The command tree follows the model: the rename

**Proposal · accepted, built 2026-11-10 · written by the owner with Claude sessions.**

2026-11-10. Proposed by the CLI session, validated against the code by the backend session
and approved by the owner the same day; §6 holds what the review changed. This is the
brief the rename is built from. No route, field, error code or stored shape changes.

## 1. Why

No friction between the CLI and the model: a command's group is the model's noun, the
groups nest as the nouns nest, and the verbs are one small set used the same way
everywhere. Before this change:

1. `arbor release` was a verb that made no release. It moved a label or an ingress
   (`arbor deploy` is what releases), and was also the group of a release's reads.
2. A label was moved by two commands through one route (`arbor release --label`, `arbor
   admin label set`).
3. `deploy --bundle <version>` named a release.
4. A session's commands were in three places: `session`, `admin session`, and loose under
   `admin` (`sessions`, `forest`, `watch`, `terminate`, `unpark`); `admin terminate` was
   the participant's, `session inbox` and `session outbound` the operator's.
5. One act had several spellings: `rm`, `delete`, `remove-case`; `get`, `show`; `put`,
   `set`, `add`, `new`, `create`.
6. A list was sometimes a plural leaf and sometimes a group's `list`.

## 2. The rules

**R1. A group is a noun of the model, singular**: `release`, `revision`, `label`,
`ingress`, `session`, `draft`, `schedule`, `connection`, `provider`, `recipe`, `secret`,
`identity`, `tunable`. Mass nouns stay: `settings`, `docs`, `metrics`, `stats`, `quality`.
One exception: a plural leaf lists what a model verb makes (`quality benchmark runs` beside
`run`, `quality eval grades` beside `grade`), since `run list` would read as running
something named list.

**R2. Five verbs for records, by what the route does.**

| Verb | Means | The route |
|---|---|---|
| `list` | read many | `GET` a collection |
| `get` | read one | `GET` one |
| `set` | write a record you name: creates it, or changes what the flags give and keeps the rest | `PUT` |
| `add` | make a record the node names, inside its owner | `POST` |
| `rm` | remove one | `DELETE` (or the draft's null) |

A `set` from flags is a merge: it reads the record, changes the fields its flags give and
writes it back, so a flag left out never clears a field. Each such `set` has a test that
proves it. A `set` whose argument is a file (`admin price set <sheet.yaml>`) or a single
value (`admin secret set`, `admin tunable set`, `label set`) has nothing to merge.

**R3. A verb the model names stays**: `deploy`, `pull`; `publish`, `discard`, `review` (a
draft); `open`, `send`, `follow`, `chat`, `join`, `leave`, `identify`, `fork`, `replay`,
`compare`, `import`, `terminate`, `archive`, `purge`, `unpark`, `watch` (a session);
`answer` (a call); `status`, `log`, `diff`, `checkout`, `push`, `processes`, `kill` (a
workspace's methods); `erase` (a partition); `invite`, `revoke`, `reissue` (an identity);
`authorize`, `revoke` (a connection); `rotate` (a secret); `pause`, `resume` (a schedule, a
monitor); `unset` (a tunable: the key stays, the fleet's value goes); `refresh`,
`register`; `replace` (a settings document, whole); and the quality module's own (`run`,
`cancel`, `conclude`, `keep`, `grade`, `mark`, `hold`, `holdout`, `skip`, `drop`,
`restore`, `formalize`, `report`).

**R4. Who you are picks the top of the path, not the noun.** `arbor <noun> …` is the
builder's and the participant's; `arbor admin <noun> …` is an act only an operator does on
that noun, or a record of the environment that no app owns. A catalog noun both read
(`release`, `revision`, `label`, `ingress`) has one group at the top: inside a project its
app is the project's on `--env`; outside one it takes `--app` (with `--server` and
`--token`), and `--app` wins inside a project too. Without either it is `req.invalid`,
field `app`. `settings get` and `settings replace` take `--app` the same way.

**R5. No aliases.** Every rename lands everywhere in one change.

## 3. Every command that moves

### The catalog

| Before | After |
|---|---|
| `arbor release --label <l> --revision <n>` | `arbor label set <label> --revision <n>` |
| `arbor admin label set --app <a> --label <l> --revision <n>` | `arbor label set <label> --revision <n> [--app <a>]` |
| `arbor admin label list --app <a>` | `arbor label list [--app <a>]` |
| `arbor admin label rm --app <a> --label <l> --revision <n>` | `arbor label rm <label> --revision <n> [--app <a>]` |
| `arbor release --ingress <name> (--revision \| --label \| --split) [--kind] [--outbound] [--public\|--private] [--note]` | `arbor ingress set <name> …` (the same flags) |
| `arbor admin ingress list\|get\|log --app <a>` | `arbor ingress list\|get\|log [--app <a>]` |
| `arbor admin ingress rm --app <a> <name>` | `arbor ingress rm <name> [--app <a>]` |
| `arbor admin releases <app>` | `arbor release list [--app <a>]` |
| `arbor release capabilities\|tree\|diff <version>` | unchanged (`release` is now only the noun; it has no flags of its own) |
| `arbor admin sheet <app> [--release <v>] [--draft]` | `arbor release sheet [<version>] [--draft] [--app <a>]` |
| `arbor admin revision show <app> <n>` | `arbor revision get <n> [--app <a>]` |
| `arbor deploy --bundle <version> --from <env>` | `arbor deploy --release <version> --from <env>` |

`label set` has no default label: the label is its argument (`arbor label set latest
--revision 31` is a rollback).

### Sessions

| Before | After |
|---|---|
| `arbor session create` | `arbor session open` |
| `arbor session show` | `arbor session get` |
| `arbor admin sessions` | `arbor session list` |
| `arbor admin terminate --session <id>` | `arbor session terminate --session <id>` |
| `arbor admin forest --session <id>` | `arbor admin session get --session <id>` |
| `arbor admin watch --session <id>` | `arbor admin session watch --session <id>` |
| `arbor admin unpark --session <id> --agent <id>` | `arbor admin session unpark --session <id> --agent <id>` |
| `arbor session inbox` | `arbor admin session inbox` |
| `arbor session outbound` | `arbor admin session outbound` |
| `arbor session workspaces <session>` | `arbor session workspace list <session>` |
| `arbor session workspace <session> <name> status\|log\|diff\|checkout\|push\|processes\|kill …` | `arbor session workspace status\|log\|diff\|checkout\|push\|processes\|kill <session> <name> …` (the operation is the command) |
| `arbor session calls` | `arbor session call list` |
| `arbor session answer` | `arbor session call answer` |
| `arbor session artifacts put <file>` | `arbor session artifact add <file>` |

Unchanged: `session send|follow|chat|outbox|join|leave|identify|fork|replay|compare|import|
archive`, `session root open`, `admin session terminate|archive|purge`, `admin session
clock advance`.

### Quality

| Before | After |
|---|---|
| `quality eval put <name>` | `quality eval set <name>` (a merge) |
| `quality benchmark add <name>` | `quality benchmark set <name>` (a merge) |
| `quality monitor add <id>`, `quality monitor set <id>` | `quality monitor set <id>` (one command, a merge; creates it when absent) |
| `quality monitor on\|off <id>` | `quality monitor resume\|pause <id>` |
| `quality experiment new` | `quality experiment add` |
| `quality probe new` | `quality probe add` |
| `quality experiment show <id>` (the view) | `quality experiment report <id>` (`get` stays the record) |
| `quality benchmark add-case\|remove-case\|cases\|mark` | `quality benchmark case add\|rm\|list\|mark` |
| `quality experiment cases`, `quality experiment hold` | `quality experiment case list`, `quality experiment case hold` |

Unchanged: everything else under `quality`, the plural leaves `runs` and `grades` among
them.

### The environment's records and the rest

| Before | After |
|---|---|
| `admin provider put` | `admin provider set` |
| `admin recipe put\|delete` | `admin recipe set\|rm` |
| `admin secret put\|delete` | `admin secret set\|rm` |
| `admin workspace-provider put\|delete` | `admin workspace-provider set\|rm` |
| `admin price put <sheet.yaml>` | `admin price set <sheet.yaml>` |
| `admin tunables list\|set\|unset` | `admin tunable list\|set\|unset` |
| `admin identities list\|invite\|revoke\|reissue` | `admin identity list\|invite\|revoke\|reissue` |
| `admin app get <app> [--kind]` | `arbor settings get --kind <kind> [--app <a>]` |
| `admin app put <file> [--kind overrides\|environment]` | `arbor settings replace <file> [--kind overrides\|environment] [--app <a>]` |
| `schedules list\|pause\|resume` | `schedule list\|pause\|resume` |
| `connections list\|authorize\|revoke` | `connection list\|authorize\|revoke` |
| `env add` | `env set` |
| `docs show <path>` | `docs get <path>` |

Unchanged: `metrics list|series` (series is the metrics component's own word), `trace
agent|id|session`, `stats`, `settings get|set|override|schema|tree|drift`, `draft
get|review|publish|discard`, `dev watch|reset|token|clone`, `env list|login|token`, `npm
setup`, `init`, `build`, `pull`, `run`, `serve`, `node`, `workspace-server`, `soak`,
`seed`, `admin migrate|bootstrap|token|clone`, `admin partition erase`, `admin provider
list|get|rm|refresh`, `admin recipe list|get|register`, `admin secret list|rotate`,
`admin price get`, `admin workspace-provider list|get`.

`settings replace` is its own command because a whole document written live has a
different blast radius from `settings set` (which stages keys into the draft) and from
`settings override` (which merges keys into the overrides).

## 4. What follows the rename in the same change

- `cli/`: every moved command's `Use`, help, examples and the other commands' help that
  names it; `cli/agent_surface_test.go`'s lists; `agentAllow` and `agentAsk` in
  `cli/init.go` and the same recipe in `docs/agent.md` (a test keeps them equal); the tests
  that run a command by name.
- Every document, seed, script and README that quotes a moved command.
- `docs/console-handoff.md`: one section at the top with the tables of §3, for the console
  session. `web/` quotes commands in about nineteen files and is not touched here.
- `sdk/src` and `apps/quality` quote no command and are not touched.

## 5. What it leaves

- `arbor session activity <id>` (`docs/2026-11-10-design-activity.md`) is the backend session's to add
  after this merges; it fits the rules as written.

## 6. What the review changed

Singular groups everywhere (`schedule`, `connection`, `admin identity`, `admin tunable`);
`session open` now; `session call list|answer`; the sheet under `release`; `monitor add`
folded into `set`, and `on|off` into `resume|pause`; `experiment report` for the view;
`runs` and `grades` stay plural leaves (R1's exception); `metrics series` stays; `admin app
put` becomes `settings replace`; every flag-driven `set` reads before it writes (R2).
