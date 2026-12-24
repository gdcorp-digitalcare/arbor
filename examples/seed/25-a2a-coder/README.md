# 25 a2a-coder

An Agent2Agent coding agent: an A2A client sends a task, a repository alias and an
instruction, and gets back a reviewed change on a branch. It builds on `21-a2a` (the
composition of a context root and a task root), `22-coding` (a workspace over a clone of a
repository) and `19-typed-reply` (a reply that is a value the code reads).

## Who does what

- The **foreman** is the task root: a plain actor with the task behavior (`.a2aTask()`). It is
  a state machine in code, so the number of rounds, the limit and the order of the push are
  not a model's judgement. It spawns the other two, reads their typed replies, keeps the diff
  as an artifact and moves the task's state through `ctx.task`.
- The **worker** is an agent on the model role `fast` (a small model on the local Ollama)
  with the workspace's `ws_` tools on a clone of its own. The foreman cannot reach that
  workspace. The worker changes the code, calls `ws_diff` and replies with
  `{ summary, files, diff }`; the foreman keeps the diff.
- The **reviewer** is an agent on the model role `review` (a model on the Anthropic API) with
  no tools at all: it can neither change nor push. It reads the instruction, the worker's
  summary and the diff, and replies `{ approve, findings: [{ file, line?, issue }] }`.

## The task

Send `SendMessage` to the context root with a text part and one data part:

```json
{ "repo": "app", "branch": "feature/fix-add", "instruction": "Fix Add in calc.go: it subtracts", "max_rounds": 3 }
```

`repo` is an alias of the environment's `coding.repo` (settings.yaml), never a URL; a
message that names a URL, or no alias, is `rejected` in its first step, before any model
runs. `branch` is optional (the default is the workspace's own, `arbor/<session>/repo`).
`max_rounds` is optional: 3 by default, at most 5.

The loop is in the foreman:

1. The worker works and reports its diff; the foreman gives it to the reviewer.
2. The reviewer approves: go to 4. It finds problems: the findings go back to the worker for
   another round, up to `max_rounds`. Past the last round the task is `failed`, its message
   the last findings, the last diff kept as the `diff` artifact, and nothing is pushed (no branch is written before an approval; on a backend that keeps no host disk the node's saves go to a save ref, `arbor/save/<session>/<name>`, which holds unreviewed work and is not a branch to consume).
3. The worker does not commit before the approval, so each round's diff is the whole change.
4. The foreman tells the worker the review approved. The worker commits and calls `ws_push`.
   That call is an approval the A2A client answers (the task is `input-required` until it
   does); see "The push" below. When it lands the task is `completed`.

A task also fails when the worker or the reviewer ends without a usable reply: a reply that
breaks its typed schema past the retries parks the agent, and the foreman, told by a
`child_event` (parked, crashed or closed), fails the task with a message naming the agent,
keeps the last diff as the `diff` artifact and pushes nothing. The reviewer is told to answer
with the object always, `approve: false` with a finding when it refuses or cannot judge.
The worker has one workspace, `repo`, opened by its boot hook; `actor.worker.guardrails`
in settings.yaml blocks its `spawn` tool, so it cannot open a second one (the live run saw
`repo2`, which took the push approval with it).

A completed task has three artifacts: `diff` (kind `diff` of the artifacts module, media type
`text/x-diff`, a real artifact a participant also reads through the artifacts routes), `summary`
(the worker's text) and `result` (data: `{ branch, commit, rounds, verdict, files }`). The
data names the branch and the commit; it never carries the diff.

## The push

The worker's `ws_push` is a held approval, as in seed 22, and it waits on the worker's **parent**
(`docs/2026-12-19-design-child-holds.md`): `settings.yaml` gives the worker the rule
`{ match: ws_push, action: allow, to: { parent: true } }`, so the call is not held before it
runs (the tool's own prompt, which says what the push carries, is the question) and the
foreman is told in the step that holds it.

- The foreman moves the task to `input-required` with the push as its question: the prompt,
  and a data part with the call's tool and arguments (never the model's prose). The A2A client
  answers with its next `SendMessage` on the same `taskId`: the text `approve` or `reject`
  (a note may follow: `reject: not that branch`), or a data part `{ "approve": true|false, "note": "..." }`.
  A reply that is neither is asked again. The task returns to `working`.
- The foreman reads the push (`relay.hold`: the event on the stream carries no argument) and passes the decision to the worker (`relay.answer` of `arbor:relay`: no grant to
  make, the answerer and the session are the foreman's own). Only a parent answers its child's
  hold this way, and only a hold addressed to it; the client cannot list or answer the worker's
  call directly. The answer says who decided (the client's participant) and who passed it on.
- A refusal reaches the worker as a refused call, and the foreman fails the task naming the
  client's reason; nothing is pushed. A cancel while the question stands refuses the hold,
  then cancels the task.
- An operator still reaches every hold (the floor): `arbor session call list --session <contextId>`
  and `arbor session call answer --session <contextId> --call <call id> --approve` answer it too,
  for an app whose client is not a person.
- Nothing is pushed before the approval.

The app's code is the authority over the push: what the foreman passes to `relay.answer` decides the
worker's call. The seed passes the client's own message (its id as `decision`, so the answer is attributed
to the client's participant, read from the message) and nothing a model wrote; foreman code that built the
decision from a model's output would let a model approve its own push.

Who approves is a person. A reviewer's verdict approving the push by itself would make a model
an authority to push to a repository (a security posture to decide: limit it to new branches,
never a protected one); it would be a foreman policy over the same relay, and is not built.

## Private repositories

The reviewer reads the diff of whatever repository a task names, so a private repository's diff goes to
the reviewer's model provider (the Anthropic API, through the Cloudflare AI gateway in the
settings). The owner has approved that for his private repositories (2026-12-19: "Anthropic has
technically seen every line of code already"). Name a repository only if its diffs may go to that provider.

## Settings

`settings.yaml` holds what is the environment's, and `models.yaml` beside it the two model roles (kept apart
because they name endpoints a node may not have, so that a node can seed the app without them):

- `models.yaml`: `model.fast` and `model.review`, the two roles. The worker is `qwen3.8:27b` on the local
  Ollama (prompted structured output, since a local model may not hold a native one). The
  reviewer is a placeholder: the model id and the endpoint are yours to set, and its key is a
  reference, `secret:anthropic_api_key`, never a value. Put the key in the secret plane:
  `arbor admin secret set env/anthropic_api_key --from-env ANTHROPIC_API_KEY`, or point the reviewer at a gateway
  with a header (`${NAME}` in a header or a base URL is a variable of the node's own environment, which the node
  reads only if it lists it with `--env-refs`). Copy the block into the environment settings you put on the node.
- `actor.foreman.caps`, the spend guard of one task: a cap on `cost_micros` at the scope
  `subtree`, so the worker's and the reviewer's calls under that task's foreman count
  together, a notice at $1.60 and a stop at $2. The foreman reads the notice (a `cap_reached`
  message from the child whose commit reached it) and fails the task, `failed`, nothing
  pushed; the stop at $2 holds whatever commits past it. `app.budget.session_micros` ($20) is
  the whole conversation's pool, a backstop over the tasks. A message cannot raise the cap.
- `coding.repo.app`, the repository alias. Here a bare repository on the node; a real one is
  an https or ssh URL with `auth: secret:<ref>`.

## Try it

Make the repository the settings name, a bare remote with a failing function:

```sh
mkdir -p /tmp/arbor-seed-25 && cd /tmp/arbor-seed-25
git init -q --bare -b main app.git && git clone -q app.git work && cd work
printf 'package calc\n\n// Add sums two numbers.\nfunc Add(a, b int) int { return a - b }\n' > calc.go
printf 'module calc\n\ngo 1.22\n' > go.mod
git add -A && git commit -qm seed && git push -q origin HEAD:main
```

Then, on a node with a `--coding-home` and Ollama running, seed it, give the app an ingress
of kind `a2a`, and send a task with `scripts/a2a-task.sh` (curl and jq; the token is the
environment variable `A2A_TOKEN`, a bearer token of a caller the role map admits to the role
`customer`):

```sh
arbor admin secret set env/anthropic_api_key --from-env ANTHROPIC_API_KEY
arbor seed --only 25-a2a-coder
arbor ingress set coder --label latest --kind a2a --public --app seed-a2a-coder
A2A_TOKEN=... scripts/a2a-task.sh app "Fix Add in calc.go: it subtracts" feature/fix-add
                                                                    # asks you "approve or reject?" when the push waits
git -C /tmp/arbor-seed-25/app.git branch                            # feature/fix-add
```

The script prints the task's state, its status message and its artifact names each time they
change, asks on the terminal when the task is `input-required` (or takes `A2A_DECISION=approve`),
then prints the artifacts when the task ends.

## The tests

`tests/scenarios/seed_a2a_coder_test.go` runs the seed on the memory stores with a scripted
model behind each role and a local bare repository behind the alias: approval in the first
round (the push is the task's question, `input-required`, and the client's reply completes it), a
refused push (failed with the client's reason), a reply that is no decision (asked again), a cancel
while it waits (the hold is refused), the client reaching the push only through the task, findings and
then approval, rejection in every round (failed, nothing pushed), an agent whose replies are prose (the task fails naming it), a worker refused a second workspace, the rounds from the message and their
limit, a bad request, the two roles on different models (the reviewer is offered no tool),
and the spend cap. The scripted models prove the app's mechanics, not what qwen3.8:27b or a
real reviewer does with them; that is the live proof's.
