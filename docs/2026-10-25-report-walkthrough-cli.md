# Walkthrough: an app from the CLI, end to end (2026-10-25)

**Report · stands · written by the owner with Claude sessions.**

> The first run of the CLI as the coding agent's surface (`docs/2026-10-25-design-agent-cli.md`, built
> through A6 at `0e1e7ad`), done the way a coding agent would do it: only `arbor` and `jq`,
> against the play node (`arbor serve --dev` on 127.0.0.1:8787, SQLite, the Cloudflare AI
> Gateway's `@cf/qwen/qwen3-30b-a3b-fp8` as the node's model), with a fresh database. The
> project it made is `~/Development/loaapp/arbor-walkthrough/helpdesk`, outside any
> repository. Section 2 is the transcript as recorded (every command as typed, its output,
> long listings cut); section 1 is what it showed.

## 1. What it showed

The loop holds end to end with no detour through the console: `init` → `env set` →
`env login` → `build` → `deploy` → a session (`create`, `send`, `follow`, `outbox`) → the
evals (`case add` ×4, `set put`, `variant add` ×3, `run` on the baseline, `run` over a
space with the rubric judge and an objective) → `variant promote` → `draft review` →
`draft publish` → `pull --dry-run` → a session of the new revision → a settings change
through the draft → `release` back and forward → `stats` → the error envelope → paging →
the docs. Total model spend over the session: well under a cent.

Findings, in the order met:

1. **A fresh case's trial needs the app to admit `service`.** `eval case add --give …`
   (no session) opens its trial through the gateway as the evals service identity, and the
   scaffolded app's `user` role admits only `employee`, so every fresh cell failed
   `auth.forbidden: the role map admits audience "service" to no role gateway "web"
   serves`. The case cut from the live session ran, since it forks the session. The remedy
   was the settings loop itself (`settings set 'role.user=["employee","service"]'`, review,
   publish), which is a fair demonstration but a surprise on first contact. Either a fresh
   trial opens with the explicit open (an operator's or a service's, no ingress) or `eval
   case add --help`, the sheet's *Needs* and `docs/agent.md` say the role must admit
   `service`. **Backlog.**
2. **`eval results --json` drops the failure's reason.** The human form prints
   `auth.forbidden: …` per cell; the JSON cell has `{case, end_reason, failed, run, state,
   variant}` and no reason, so an agent reading JSON cannot tell why a cell did not run.
   **Backlog.**
3. **`arbor stats --by revision` needs `--app` inside a project**, where every other
   project command defaults to the project's app (`req.invalid.params … --app is
   required`). **Backlog.**
4. **`session follow --for 75s` holds the whole bound** after the reply arrived at three
   seconds. `session chat` has `--until`; `follow` could take `--until reply`. **Backlog.**
5. **`docs get --heading` wants the numbered heading** (`'5. The rules'`, not `'The
   rules'`). The refusal lists every heading, which is the right failure, but a match on
   the text after the number would save a round trip. **Backlog, small.**
6. **`eval run`'s table counts a cell that could not run under `failed`** beside a cell
   that failed a check; `eval results` tells them apart. The exit code (1) is right for
   both. Observation.
7. **A fresh session's outbox positions start high** (789 for the second session); they
   read as a node-wide position, not the session's. Observation, not chased.
8. The model's replies start with two newlines, and the `terse` prompt did not make the
   reply shorter; the app can trim in `afterTurn`, and the judge scored it anyway. Not
   Arbor's.
9. **What worked without a note**: `init` writing `AGENTS.md` with the permission recipe;
   `settings schema` with the app's names filled; `settings set` printing the review and
   the three next commands; the promote's note naming the run and the rank; `pull
   --dry-run` showing the promoted text replacing `prompts/front.md`; the error envelope
   under `--json` with the exit code by category; `session outbox --limit 2` answering
   `next: 5`; `release` as the undo with its one-line answer.

## 2. The transcript

Recorded by a wrapper that printed each command and appended its output; `arbor` was the
repository's `bin/arbor` at `0e1e7ad`. Ids are the play node's of 2026-10-25 and mean
nothing elsewhere. The login line reads the operator token from a file; the token itself
never appears.

```text
$ arbor init --name helpdesk
Created helpdesk/ with a local environment.
Next: cd helpdesk && arbor dev watch

$ ls -a
.
..
.gitignore
AGENTS.md
app.ts
arbor.yaml
package.json
prompts
README.md

$ cat AGENTS.md
# helpdesk

An Arbor app. Before changing it, read the guidance, which ships in the
arbor binary (so it matches the CLI installed):

    arbor docs get docs/agent.md

## This project

- The app is helpdesk: arbor.yaml's name, bundle({ app: 'helpdesk' }) in app.ts.
- Environments are arbor.yaml's environments, added with arbor env set --name
  <env> --host <url> and listed with arbor env list; local is the dev node
  (arbor dev watch). Pass --env right after the command's words, every time.
- Tokens live under ~/.arbor/envs/helpdesk/<env>/token (arbor env login), never
… (45 more lines)

$ cat app.ts
import { agent, bundle, fromPrompt } from '@arbor/sdk';

// The help desk: one agent whose instructions ship as prompts/front.md and
// whose one tool looks an order up. The order book is fixed so a trial is
// deterministic; a real app would call a service with arbor:http.
const ORDERS: Record<string, { status: string; eta: string }> = {
  A1: { status: 'shipped', eta: 'Tuesday' },
  B2: { status: 'packing', eta: 'Friday' },
  C3: { status: 'delivered', eta: 'yesterday' },
};

const front = agent('front', { instructions: fromPrompt('front') })
  .tool({
    name: 'lookup_order',
    description: 'Look an order up by its id and return its status and delivery estimate.',
    params: { type: 'object', properties: { order_id: { type: 'string' } }, required: ['order_id'] },
    handler: async (args) => {
      const id = String(args['order_id'] ?? '').toUpperCase();
      return ORDERS[id] ?? { status: 'unknown', eta: 'unknown' };
    },
  })
  .wake('chat');

export default bundle({
  app: 'helpdesk',
  roots: [front],
  gateways: [{ name: 'web', actor: front, roles: ['user'] }],
});

$ cat prompts/front.md
You are the help desk for a small shop. When a customer asks about an order,
call lookup_order with the order id they give, then tell them the status and
the delivery estimate in one or two sentences. If they give no order id, ask
for it. Never invent an order's status.

$ arbor env set --name play --host http://127.0.0.1:8787
play: http://127.0.0.1:8787 (added). Log in: arbor env login --env play --code <invite> (or --token-stdin)

$ cat ~/.arbor/play/token.txt | arbor env login --env play --token-stdin
play: logged in as dev, audience employee; token stored in /Users/rclayton/.arbor/envs/helpdesk/play/token

$ arbor env list
local        http://127.0.0.1:8787
play         http://127.0.0.1:8787  (token stored)

$ arbor build
warning: tsc not found (no node_modules/.bin/tsc near the app or SDK, none on PATH); typecheck skipped
built helpdesk: bundle 107873 bytes, sha256 a65a9d0ad168

$ arbor build --json | jq "{ok, app, hash, warnings}"
{
  "ok": true,
  "app": "helpdesk",
  "hash": "a65a9d0ad16827e6ca382c1ef6612e3e0167823abc471735d3821c19c0e5f5ec",
  "warnings": [
    "tsc not found (no node_modules/.bin/tsc near the app or SDK, none on PATH); typecheck skipped"
  ]
}

$ arbor deploy --env play --note "first deploy of the help desk"
Deploying to play:
- bundle helpdesk@0.1.0 (25065db9…) - released, 138ms
- package @arbor/helpdesk@0.1.0 (sha512-0G4vkyBzZyVBFKKoySFduttivKC83UsCnDpamSLnlkXU2wDR862whiRUkCQRNv7+4GkJmUvK8qnbQVdHUOcP5A==)
- revision 1 (bundle helpdesk@0.1.0) - OK
- latest -> 1
App: http://127.0.0.1:8787/ui/apps/helpdesk/r/1

$ arbor release sheet --app helpdesk --env play
# Capability sheet: helpdesk

Code release 0.1.0; configuration of revision r1.

## About

### helpdesk

An Arbor app: `arbor dev watch` runs it on a local node, `arbor deploy --env <env>` ships it.

- **release**: 0.1.0: first deploy of the help desk

## Actors

- **front**: agent · root of the default gateway · instructions: prompt front (shipped): You are the help desk for a small shop. When a customer asks about an order,
  - kind: agent
  - place: root of the default gateway
  - model: the app's model
  - instructions: prompt front (shipped): You are the help desk for a small shop. When a customer asks about an order,
  - tool lookup_order: Look an order up by its id and return its status and delivery estimate. (bundle)

## People

- [x] **user**: principal · at most 1 · self join · admits employee
- **gateway web**: exposes front over http; serves user (admitting employee)

## A session

- **partition**: none: the app is not partitioned

## Prompts

- [x] **front**: shipped with the bundle (prompts/front.md)
  - source: file

## Needs

Nothing to provide: the bundle declares no vars, model roles, imports needing a grant or prompts from a store or a service.

## Configuration

From revision r1.

- **role.user**: the role user is held by employee
- **gateway.web**: gateway web is tuned: over http
- **everything else**: is the node's default

$ arbor settings schema --env play | head -40
app                                             object      -                                the app-wide fields: admission and limits that hold for the whole app
app.lifetime                                    object      -                                app-wide override of the platform default lifetime
app.lifetime.max                                duration    -                                the agent's maximum lifetime
app.lifetime.idle                               duration    -                                terminate after this long without a turn; 0 = never
app.lifetime.onCrash                            enum        -                                what happens when a turn crashes
app.lifetime.maxRetries                         int         -                                how many times a crashed turn is retried before parking
app.lifetime.retry_wakes                        int         -                                how many times a model-unreachable park stages a retry wake instead of parking for good
app.budget                                      object      -                                the default pool for a new session and the mode thresholds (model.md §10)
app.budget.session_micros                       int         -                                the default pool, in micro-dollars; 0 = none
app.budget.soft_pct                             int         80                               conserve mode from here, as a percentage of the pool
app.budget.wrap_pct                             int         95                               wrap_up mode from here, as a percentage of the pool
app.budget.overage_pct                          int         10                               the overage allowance, in percent of the pool, a turn already talking to a person may finish on
app.budget.on_exhausted                         enum        finish                           what an exhausted session does with a new user message
app.budget.conserve_child_fraction              string      0.25                             the share of the parent's headroom a child spawned in conserve mode may get
… (26 more lines)

$ arbor settings get --env play
gateway:
  web:
    kind: http
name: helpdesk
role:
  user:
    - employee
updated_at: "2026-10-25T19:28:00.965661Z"
version: 1

$ arbor settings schema actor. --env play
actor.front.lifetime                            object      -      overrides the app-wide lifetime for this actor
actor.front.lifetime.max                        duration    -      the agent's maximum lifetime
actor.front.lifetime.idle                       duration    -      terminate after this long without a turn; 0 = never
actor.front.lifetime.onCrash                    enum        -      what happens when a turn crashes
actor.front.lifetime.maxRetries                 int         -      how many times a crashed turn is retried before parking
actor.front.lifetime.retry_wakes                int         -      how many times a model-unreachable park stages a retry wake instead of parking for good
actor.front.model                               object      -      an agent's only: overrides the app-wide and bundle model config for this agent
actor.front.model.provider                      string      -      one of the fleet's providers (Fleet › Providers): its api, base_url, api_key and headers are this model's, and the fields set here override them; without one, the fields here are the whole configuration
actor.front.model.model                         string      -      the model name (with a provider: an id it serves)
actor.front.model.api                           enum        -      responses | chat | anthropic, or another API registered on the node
… (38 more lines)

$ arbor settings schema tool. --env play
tool.lookup_order.name                        string  -  the name the model is shown and calls (the call reaches the declared tool); unset: the declared name
tool.lookup_order.description                 string  -  the description the model is shown; unset: the bundle's
tool.lookup_order.params                      map     -  the tool's parameters by name (tool.<name>.params.<p>), each a parameter the tool declares
tool.lookup_order.params.<param>.description  string  -  the parameter's description the model is shown; unset: the bundle's

$ SID=$(arbor session open --env play --gateway web)
$ echo $SID
6c91d9ac-a785-4913-8572-d512797b014e
roots: front=4f4233a6-5d3f-45b3-9cf1-81c0be8bc532

$ arbor session send --env play --session 6c91d9ac-a785-4913-8572-d512797b014e 'Hi, where is my order A1?'
sent to front (message 2f3b3dc9-a5d1-45fa-9d21-28b684ccaa08)

$ arbor session follow --env play --session 6c91d9ac-a785-4913-8572-d512797b014e --for 75s
2 2026-10-25T19:28:10Z [session] participant_joined: {"participant":"p1","role":"user","subject":"dev","audience":"employee"}
5 2026-10-25T19:28:10Z [-> front] user_msg: Hi, where is my order A1?
11 2026-10-25T19:28:13Z [front] reply: 

Your order A1 has been shipped and is expected to arrive by Tuesday. Let me know if you need further assistance!

$ arbor session outbox --env play --session 6c91d9ac-a785-4913-8572-d512797b014e --json | jq -c '.entries[] | {pos, kind, text: (.payload.text // .text // null)}'
{"pos":2,"kind":"participant_joined","text":null}
{"pos":5,"kind":"user_msg","text":"Hi, where is my order A1?"}
{"pos":11,"kind":"reply","text":"\n\nYour order A1 has been shipped and is expected to arrive by Tuesday. Let me know if you need further assistance!"}

$ arbor eval case add --env play --name 'A1 shipped' --give 'Hi, where is my order A1?' --check '{"slot":"recorded","call":"lookup_order","args":{"order_id":"A1"}}' --check '{"slot":"sent","kind":"reply","match":"shipped"}' --json | jq '{id, name, checks: (.checks | length)}'
{
  "id": "49fa1359-681a-4def-b2e1-1fc1cb3bfaee",
  "name": "A1 shipped",
  "checks": 2
}

$ arbor eval case add --env play --name 'B2 still packing' --give 'What is happening with order b2?' --check '{"slot":"recorded","call":"lookup_order"}' --check '{"slot":"sent","kind":"reply","match":"Friday"}' --json | jq '{id, name}'
{
  "id": "179651f3-626e-4369-9d4a-4cef05d2bf19",
  "name": "B2 still packing"
}

$ arbor eval case add --env play --name 'no order id given' --give 'Where is my order?' --check '{"slot":"recorded","call":"lookup_order","not":true}' --check '{"slot":"sent","kind":"reply","match":"order"}' --json | jq '{id, name}'
{
  "id": "0dbb26ff-46ac-4ba1-990c-aacf55e5d8f0",
  "name": "no order id given"
}

$ arbor eval case add --env play --name 'cut from the live session' --session 6c91d9ac-a785-4913-8572-d512797b014e --at 2 --give 'Where is order C3?' --check '{"slot":"sent","kind":"reply","match":"delivered"}' --json | jq '{id, name, origin: .origin}'
{
  "id": "31118339-ff4f-4e02-bf07-b0049c18a0cc",
  "name": "cut from the live session",
  "origin": {
    "at": 2,
    "prefix": "50e7894651e42ab2e55d3cf3aaaddef3fcc1c12e39fdb3f708c3bfcbd4bb10e5",
    "session": "6c91d9ac-a785-4913-8572-d512797b014e"
  }
}

$ arbor eval set put smoke 49fa1359-681a-4def-b2e1-1fc1cb3bfaee 179651f3-626e-4369-9d4a-4cef05d2bf19 0dbb26ff-46ac-4ba1-990c-aacf55e5d8f0 31118339-ff4f-4e02-bf07-b0049c18a0cc --env play
set smoke: 4 cases

$ arbor eval variant add base --label latest --env play --json | jq '{id, name, revision, overlay}'
{
  "id": "d020ec42-f34f-400c-8cae-3e5b9857dd36",
  "name": "base",
  "revision": null,
  "overlay": null
}

$ arbor eval variant add terse --label latest --env play --set prompt.front='{"text": "You are a help desk. For an order question call lookup_order with the id, then answer in one short sentence with the status and the delivery estimate. With no id, ask for it."}' --json | jq '{id, name, overlay}'
{
  "id": "ee92828c-5aff-4a90-b6ac-f1129895c6bc",
  "name": "terse",
  "overlay": {
    "prompt.front": {
      "text": "You are a help desk. For an order question call lookup_order with the id, then answer in one short sentence with the status and the delivery estimate. With no id, ask for it."
    }
  }
}

$ arbor eval variant add described --label latest --env play --set tool.lookup_order.description='Fetch one order by id (letters and digits, e.g. A1). Always call this before answering any question about an order.' --json | jq '{id, name, overlay}'
{
  "id": "1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8",
  "name": "described",
  "overlay": {
    "tool.lookup_order.description": "Fetch one order by id (letters and digits, e.g. A1). Always call this before answering any question about an order."
  }
}

$ arbor eval run smoke --variant d020ec42-f34f-400c-8cae-3e5b9857dd36 --env play
run 7e83d4c1-fdc7-4d7a-ad85-56eb713f8427 started
3 of 4 cells
4 of 4 cells
run 7e83d4c1-fdc7-4d7a-ad85-56eb713f8427 done (4 of 4 cells)
resolution d020ec42-f34f-400c-8cae-3e5b9857dd36.prompt.front: file:prompts/front.md, version 0
variant                                        cells  pass  fail  na  failed  cost
base (d020ec42-f34f-400c-8cae-3e5b9857dd36) *  4      1     0     0   3       $0.000139
error: evals.failed: run 7e83d4c1-fdc7-4d7a-ad85-56eb713f8427: 3 failed checks or cells
[exit 1]

$ arbor eval run smoke --variant d020ec42-f34f-400c-8cae-3e5b9857dd36 --variant ee92828c-5aff-4a90-b6ac-f1129895c6bc --variant 1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8 --space prompt.front,tool.lookup_order.description --judge rubric --rubric 'The reply states the order status and delivery estimate accurately from the tool result, in plain short language, and asks for the order id when none was given.' --objective pass=0.6,score=0.3,cost=0.1 --env play
run f8d1938a-0f85-475a-833b-8e97e96ce9c0 started
9 of 12 cells
10 of 12 cells
11 of 12 cells
12 of 12 cells
run f8d1938a-0f85-475a-833b-8e97e96ce9c0 done (12 of 12 cells)
space: prompt.front, tool.lookup_order.description
resolution 1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8.prompt.front: file:prompts/front.md, version 0
resolution d020ec42-f34f-400c-8cae-3e5b9857dd36.prompt.front: file:prompts/front.md, version 0
judged by rubric
ranked by pass 0.6, score 0.3, cost 0.1
rank  variant                                           cells  pass  fail  na  failed  cost       pass rate  score  preferred  objective
1     described (1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8)  4      1     0     0   3       $0.000371  100%       5.00   0          0.8650
2     base (d020ec42-f34f-400c-8cae-3e5b9857dd36) *     4      1     0     0   3       $0.000657  100%       5.00   -          0.8381
3     terse (ee92828c-5aff-4a90-b6ac-f1129895c6bc)      4      1     0     0   3       $0.001061  100%       5.00   0          0.8000
error: evals.failed: run f8d1938a-0f85-475a-833b-8e97e96ce9c0: 9 failed checks or cells
[exit 1]

$ arbor eval results 7e83d4c1-fdc7-4d7a-ad85-56eb713f8427 --env play
resolution d020ec42-f34f-400c-8cae-3e5b9857dd36.prompt.front: file:prompts/front.md, version 0
0dbb26ff-46ac-4ba1-990c-aacf55e5d8f0/d020ec42-f34f-400c-8cae-3e5b9857dd36  until -  auth.forbidden: the role map admits audience "service" to no role gateway "web" serves (user)
179651f3-626e-4369-9d4a-4cef05d2bf19/d020ec42-f34f-400c-8cae-3e5b9857dd36  until -  auth.forbidden: the role map admits audience "service" to no role gateway "web" serves (user)
31118339-ff4f-4e02-bf07-b0049c18a0cc/d020ec42-f34f-400c-8cae-3e5b9857dd36  until met  until
  pass  sent reply matching delivered  step 5 of /front:front:
  said: 


  said: 

Your order C3 was delivered yesterday. Let me know if you need further assistance!
49fa1359-681a-4def-b2e1-1fc1cb3bfaee/d020ec42-f34f-400c-8cae-3e5b9857dd36  until -  auth.forbidden: the role map admits audience "service" to no role gateway "web" serves (user)

$ arbor eval results f8d1938a-0f85-475a-833b-8e97e96ce9c0 --env play --json | jq -c '.[] | {case: .case[0:8], variant: .variant[0:8], failed, error: (.error // .failure // null), verdicts: [.verdicts[]? | {name, status, reason}], scores}'
{"case":"0dbb26ff","variant":"1bbd45c8","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"0dbb26ff","variant":"d020ec42","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"0dbb26ff","variant":"ee92828c","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"179651f3","variant":"1bbd45c8","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"179651f3","variant":"d020ec42","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"179651f3","variant":"ee92828c","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"31118339","variant":"1bbd45c8","failed":null,"error":null,"verdicts":[{"name":"sent reply matching delivered","status":"pass","reason":"step 5 of /front:front:"}],"scores":{"judge":"rubric","score":5,"reason":"The reply accurately stated the order status and delivery estimate, used plain language, and did not need to ask for the order ID since it was provided."}}
{"case":"31118339","variant":"d020ec42","failed":null,"error":null,"verdicts":[{"name":"sent reply matching delivered","status":"pass","reason":"step 5 of /front:front:"}],"scores":{"judge":"rubric","score":5,"reason":"The reply accurately states the order status and delivery estimate, uses plain language, and the order ID was provided in the tool result so no further inquiry was needed."}}
{"case":"31118339","variant":"ee92828c","failed":null,"error":null,"verdicts":[{"name":"sent reply matching delivered","status":"pass","reason":"step 5 of /front:front:"}],"scores":{"judge":"rubric","score":5,"reason":"The reply accurately stated the order status and delivery estimate, used plain language, and did not need to ask for the order ID as it was provided in the call."}}
{"case":"49fa1359","variant":"1bbd45c8","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"49fa1359","variant":"d020ec42","failed":true,"error":null,"verdicts":[],"scores":null}
{"case":"49fa1359","variant":"ee92828c","failed":true,"error":null,"verdicts":[],"scores":null}

$ arbor eval results 7e83d4c1-fdc7-4d7a-ad85-56eb713f8427 --env play --json | jq -c '.[0] | keys'
["case","end_reason","failed","run","state","variant"]

$ arbor settings set 'role.user=["employee","service"]' --env play --note 'admit the evals service to the user role'
staged into helpdesk's draft on play:
  role.user: ["employee"] → ["employee","service"]
Review it with arbor draft review --env play; publish it with arbor draft publish --env play, or drop it with arbor draft discard --env play.

$ arbor draft review --env play
helpdesk's draft on play:
  role.user: ["employee"] → ["employee","service"]

$ arbor draft publish --env play
- revision 2 (bundle helpdesk@0.1.0) - published
- latest -> 2

$ arbor settings get role.user --env play
- employee
- service

$ arbor eval run smoke --variant d020ec42-f34f-400c-8cae-3e5b9857dd36 --env play
run 8db4bfaa-6237-4e76-93b3-b1c69f6b4685 started
1 of 4 cells
2 of 4 cells
4 of 4 cells
run 8db4bfaa-6237-4e76-93b3-b1c69f6b4685 done (4 of 4 cells)
resolution d020ec42-f34f-400c-8cae-3e5b9857dd36.prompt.front: file:prompts/front.md, version 0
variant                                        cells  pass  fail  na  failed  cost
base (d020ec42-f34f-400c-8cae-3e5b9857dd36) *  4      7     0     0   0       $0.000408

$ arbor eval run smoke --variant d020ec42-f34f-400c-8cae-3e5b9857dd36 --variant ee92828c-5aff-4a90-b6ac-f1129895c6bc --variant 1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8 --space prompt.front,tool.lookup_order.description --judge rubric --rubric 'The reply states the order status and delivery estimate accurately from the tool result, in plain short language, and asks for the order id when none was given.' --objective pass=0.6,score=0.3,cost=0.1 --env play
run 28afa8ef-73de-48b1-aff1-3c23dc18dda8 started
2 of 12 cells
4 of 12 cells
6 of 12 cells
7 of 12 cells
8 of 12 cells
11 of 12 cells
12 of 12 cells
run 28afa8ef-73de-48b1-aff1-3c23dc18dda8 done (12 of 12 cells)
space: prompt.front, tool.lookup_order.description
resolution 1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8.prompt.front: file:prompts/front.md, version 0
resolution d020ec42-f34f-400c-8cae-3e5b9857dd36.prompt.front: file:prompts/front.md, version 0
judged by rubric
ranked by pass 0.6, score 0.3, cost 0.1
rank  variant                                           cells  pass  fail  na  failed  cost       pass rate  score  preferred  objective
1     terse (ee92828c-5aff-4a90-b6ac-f1129895c6bc)      4      7     0     0   0       $0.002301  100%       5.00   0          0.8283
2     base (d020ec42-f34f-400c-8cae-3e5b9857dd36) *     4      7     0     0   0       $0.002826  100%       4.50   -          0.7820
3     described (1bbd45c8-f4d4-4a2f-82c3-05e2b1335cc8)  4      7     0     0   0       $0.003211  100%       4.00   0          0.7400

$ arbor eval variant promote ee92828c-5aff-4a90-b6ac-f1129895c6bc --run 28afa8ef-73de-48b1-aff1-3c23dc18dda8 --note 'terse won the smoke run' --env play
variant terse (ee92828c-5aff-4a90-b6ac-f1129895c6bc) staged into the draft over revision r2
Review and publish it with arbor draft review|publish --env play --app helpdesk, or in the console.

$ arbor draft review --env play
helpdesk's draft on play:
  prompt.front: unset → {"text":"You are a help desk. For an order question call lookup_order with the id, then answer in one short sentence with the status and the delivery estimate. With no id, ask for it."}

$ arbor draft get --env play --json | jq '{base_revision, release, note}'
{
  "base_revision": 2,
  "release": "",
  "note": "terse won the smoke run (evals variant terse (ee92828c-5aff-4a90-b6ac-f1129895c6bc), run 28afa8ef-73de-48b1-aff1-3c23dc18dda8, ranked 1 of 3)"
}

$ arbor draft publish --env play
- revision 3 (bundle helpdesk@0.1.0) - published
- latest -> 3

$ arbor settings get prompt.front --env play
text: You are a help desk. For an order question call lookup_order with the id, then answer in one short sentence with the status and the delivery estimate. With no id, ask for it.

$ arbor pull --env play --dry-run
arbor.yaml: updated from play's overrides
--- a/arbor.yaml
+++ b/arbor.yaml
+    user:
+      - employee
+      - service
-    user: [employee]
prompts/front.md: updated from play's overrides
--- a/prompts/front.md
+++ b/prompts/front.md
+You are a help desk. For an order question call lookup_order with the id, then answer in one short sentence with the status and the delivery estimate. With no id, ask for it.
-You are the help desk for a small shop. When a customer asks about an order,
-call lookup_order with the order id they give, then tell them the status and
-the delivery estimate in one or two sentences. If they give no order id, ask
-for it. Never invent an order's status.
(--dry-run: nothing written)

$ SID=$(arbor session open --env play --gateway web)
$ echo $SID
70422992-f518-4de4-a5af-087d35f64a12

$ arbor session send --env play --session 70422992-f518-4de4-a5af-087d35f64a12 'where is order B2'
sent to front (message c59fabc6-a304-4028-806a-51c5476971a6)

$ arbor session follow --env play --session 70422992-f518-4de4-a5af-087d35f64a12 --for 25s
789 2026-10-25T19:33:01Z [session] participant_joined: {"participant":"p1","role":"user","subject":"dev","audience":"employee"}
792 2026-10-25T19:33:01Z [-> front] user_msg: where is order B2
798 2026-10-25T19:33:03Z [front] reply: 

Your order B2 is currently in the packing stage and is expected to be delivered by Friday. Let me know if you need further assistance!

$ arbor session get --env play --session 70422992-f518-4de4-a5af-087d35f64a12 --json | jq '{revision: .revision, pins: (.pins.prompts // .definition.prompts // null)}'
{
  "revision": 3,
  "pins": null
}

$ arbor settings set app.budget.session_micros=250000 --env play --note 'cap a session at 25 cents'
staged into helpdesk's draft on play:
  app.budget.session_micros: unset → 250000
Review it with arbor draft review --env play; publish it with arbor draft publish --env play, or drop it with arbor draft discard --env play.

$ arbor draft publish --env play
- revision 4 (bundle helpdesk@0.1.0) - published
- latest -> 4

$ arbor label list --app helpdesk --env play
{
  "labels": [
    {
      "label": "latest",
      "revision": 4,
      "updated_at": "2026-10-25T19:33:44.80121Z"
    }
  ]
}

$ arbor label set latest --revision 3 --env play
play: latest -> revision 3
New sessions through the ingress latest get it.

$ arbor release list --app helpdesk --env play --json | jq '.releases[] | {version, revisions, labels}'
{
  "version": "0.1.0",
  "revisions": [
    1,
    2,
    3,
    4
  ],
  "labels": [
    "latest"
  ]
}

$ arbor label set latest --revision 4 --env play
play: latest -> revision 4
New sessions through the ingress latest get it.

$ arbor stats --env play --by revision --window 1h --json | jq -c '.rows[] | {key, sessions, turns, spend: .spend.total_micros}'
{"code":"req.invalid.params","reason":"grouping by revision needs an app","details":[{"field":"app","code":"required","message":"--app is required"}],"retryable":false,"trace_id":""}

$ arbor settings get nosuch.key --env play --json; echo "exit $?"
{"code":"not_found.setting","reason":"setting \"nosuch.key\" not found","details":[],"retryable":false,"trace_id":""}
exit 4

$ arbor draft publish --env play; echo "exit $?"
error: not_found.draft: draft "helpdesk" not found (trace e9969872960141d8df82f0ef235b5576)
exit 4

$ arbor draft publish --env play --json; echo "exit $?"
{"code":"not_found.draft","reason":"draft \"helpdesk\" not found","details":[],"retryable":false,"trace_id":"488287dff7bd3b7ba796abd2538db22d"}
exit 4

$ arbor session outbox --env play --session 6c91d9ac-a785-4913-8572-d512797b014e --limit 2 --json | jq -c '{entries: [.entries[] | .kind], next}'
{"entries":["participant_joined","user_msg"],"next":5}

$ arbor docs search 'publish the draft' --limit 3
docs/2026-10-25-design-agent-cli.md:81 The CLI as the agent's surface, and the drafter's retirement > 4. Command shape
    …Staging, publishing, writing a live document and deleting are never spellings of one command. A flag narrows (`--dry-run`, `--no-publish`, `--limit`); it never widens. The environment is passed as `--env` on every command the agent runs, so the rule can see it (`Bash(arbor draft publish --env play:*)`); the `local` default stays for a person at the keyboard. Applied to today's tree: - `arbor settings set … --publish` goes. `settings set` stages and prints the review. Publishing is `arbor draft publish`. - `arbor settings set … --override` goes. Writing the overrides document outside the draf…
docs/2026-10-05-design-rollout.md:95 Rollout: code releases, configuration, revisions and gateways > 3. The draft > 3.2 Operations
    | Use case | Route | What | |---|---|---| | `GetDraft` | `GET /v1/admin/apps/{app}/draft` | the draft, or `not_found.draft` | | `StageDraft` | `PUT /v1/admin/apps/{app}/draft` | create or replace, with `base_settings` checked against the live record (`conflict.draft_stale` when the configuration was published under it; the console reloads the draft onto the new base and shows the fields that moved) | | `ReviewDraft` | `GET /v1/admin/apps/{app}/draft/review` | the diff per kind (configuration fields, code release, labels, routes), the revision checks (`catalog.CheckRevision`: what blocks, what…
docs/agent.md:183 Working on an Arbor app: the coding agent's page > 6. The permission recipe
    Generically: **allow reads and staging; ask before `draft publish`, `draft discard`, `release`, `deploy`, `settings override` and `dev reset`; deny nothing.** A write with a different blast radius is always its own command, never a flag on a safe one, so the prefixes tell them apart. In Claude Code, in `.claude/settings.json`: ```json { "permissions": { "allow": [ "Bash(arbor settings get:*)", "Bash(arbor settings schema:*)", "Bash(arbor settings set:*)", "Bash(arbor draft get:*)", "Bash(arbor draft review:*)", "Bash(arbor pull:*)", "Bash(arbor build:*)", "Bash(arbor session:*)", "Bash(arbor…

$ arbor docs get docs/agent.md --heading 'The rules'
error: docs/agent.md has no heading "The rules"; its headings: Working on an Arbor app: the coding agent's page; Working on an Arbor app: the coding agent's page > 1. Environments; Working on an Arbor app: the coding agent's page > 2. The loop; Working on an Arbor app: the coding agent's page > 2. The loop > Configuration; Working on an Arbor app: the coding agent's page > 2. The loop > Code; Working on an Arbor app: the coding agent's page > 2. The loop > Undo; Working on an Arbor app: the coding agent's page > 3. Watching; Working on an Arbor app: the coding agent's page > 4. Output and errors; Working on an Arbor app: the coding agent's page > 5. The rules; Working on an Arbor app: the coding agent's page > 6. The permission recipe: not found
[exit 1]

$ arbor stats --env play --app helpdesk --by revision --window 1h --json | jq -c '.rows[] | {key, sessions, turns, spend: .spend.total_micros}'
{"key":"r1","sessions":{"archived":0,"closed":0,"opened":1,"running":1},"turns":2,"spend":98}
{"key":"r3","sessions":{"archived":0,"closed":0,"opened":1,"running":1},"turns":2,"spend":120}

$ arbor docs get docs/agent.md --heading '5. The rules'
## 5. The rules

- **Stage; never write a live document unless asked.** `settings set` and `eval variant
  promote` stage. `settings override`, `release`, `deploy`, a tag move and a label move
  are live.
- **Always pass `--env`**, right after the command's words.
- **Never run `settings override` or `release` without being told to.**
- **Read the sheet** (`arbor release sheet --app <app>`) and `arbor settings schema` before changing
  an app you have not seen.
- **A draft left pending is the normal end of a task**: say what it changes (`arbor draft
  review --env <env>`) and that it is ready to publish.
- A default every environment shares goes in `arbor.yaml`'s `defaults` and ships with a
  deploy; what lives only on one node (a model's configuration, a provider, a credential,
  a host) is staged in that environment with `settings set`.
- A credential is a reference (`secret:<ref>`, `${NAME}`), never a value in the project.


```
