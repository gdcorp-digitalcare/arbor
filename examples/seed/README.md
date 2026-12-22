# Seed apps

Twenty-five small apps built by incremental feature enhancement: each one is the
previous app plus exactly one capability, so read them in order as a
tutorial. They are `01-echo` (one plain actor: a function over its state and
a batch of messages, echoing what it is sent), `02-hooks` (the actor's state,
a model call recorded with `ctx.call`, and a var with a default), `03-labels`
(the first agent, an actor whose function is the model loop, with hooks around
it and a searchable session label), `04-memory` (the memory module
declared with `uses: { memory: {} }`: remember, fold and recall), `05-notes` (declared session and app notes), `06-team` (researcher
children), `07-watcher` (an actor that wiretaps the front agent), `08-guarded` (a tool
that needs approval, and a guardrail in its settings.yaml), `09-supervisor` (the supervisor, and a
crash for it to diagnose; model roles `fast` and `smart`), `10-prompts`
(instructions shipped as prompts, and a store prompt overriding one from
settings), `11-participants` (a customer and an invited staff member in
one conversation, the model told who said what; it builds on a one-agent chat,
not on `10-prompts`) and `12-instances` (a shared table root plus a `whisper` root
made one row per player on demand, addressed by name; it builds on
`11-participants`) and `13-campaign` (the same table played over several
evenings: the campaign is the sessions' partition, the world a note across
it, the narrators' secrets a note among a group of definitions; it builds
on `12-instances`) and `14-skills` (a storyteller that loads `combat` or
`travel` rules, each a prompt plus a tool, only when the story needs them,
and searches a shipped rule book with `search`; it builds on a one-agent
chat, not on the whole chain) and `15-held-calls` (tool calls that wait: a refund
that asks for approval over $100, a client tool the customer answers, and
external work a service completes; it builds on `11-participants`) and
`16-artifacts` (character sheets and handouts as named, versioned
documents: a structured sheet a player owns and the narrator patches and
pins, handouts it searches; it builds on `13-campaign`) and `17-router` (a
plain actor at the exposed root that asks an outside service for the
conversation's cohort once, through `arbor:http`, keeps the answer in its
state and a label, and forwards every message to that cohort's agent over a
peer edge; it builds on `01-echo`, and its stand-in service, `stub.py`,
sits beside it) and `18-run` (an order desk answered two ways: a clerk that
calls three read-only script tools one by one, and an analyst with the run
tool, whose one program pages through the orders, sums them and returns the
three names the answer needs; it builds on a one-agent chat) and
`19-typed-reply` (a support desk whose agent replies with one JSON object
under a declared schema, checked and asked again when it does not match,
which a hook routes to a plain actor's queue by its category, and which
closes the desk to the customer when a person must take the ticket over
until an employee reopens it; it builds on a one-agent chat, `11-participants`
and `17-router`) and `20-relay` (a lobby relay that re-emits each message to
the audience its kind declares, a text for everyone, a note for the staff, a
whisper for one; a coach agent that reads it all and writes notes for the
staff into it; and a breakout relay a desk spawns for a customer and an
employee and closes, keeping its summary; it builds on `11-participants`
and `17-router`) and `21-a2a` (a trip concierge an Agent2Agent client talks
to: a context agent and a task actor wired by the `a2a()` builder, the task
asking one question and completing with an itinerary stored as an
artifact, rejecting what it does not book and honouring a cancel; no model;
it builds on `12-instances` and `16-artifacts`) and `22-coding` (an agent
that, told a test fails, spawns a workspace on the environment's repository
alias, finds the function with `ws_grep`, reads it, edits it, commits on the
workspace's own branch and pushes the branch once a person approves; its
README makes the bare remote the settings name; it builds on a one-agent
chat and `06-team`) and `23-connections` (a team desk where each person's
own assistant, a worker instanced per participant and acting for that
person, reads their own Jira through Atlassian's remote MCP server once they
connect their account from the held call's link; the desk routes to it, and
a check-in schedule wakes the desk to ask each present person's assistant
with no message from them; its README says what the environment needs, and
docs/live/connections-atlassian-2026-11-10.md is the live run; it builds on
`12-instances` and `17-router`) and `24-debounce` (an actor that answers once
the customer has paused for ten seconds, each message withdrawing the wake the
last one set and setting a fresh one with `ctx.withdraw`, and a ticker whose
recurring tick stops when its pending tick is withdrawn; no model; it builds
on `01-echo`) and `25-a2a-coder` (an A2A coding agent: the task root is a foreman, a
state machine in code, that spawns a worker on a small model with a workspace and a
reviewer on another model with no tools, runs the review loop for a limited number of
rounds, keeps the diff as an artifact, and has the worker push the branch only after the
reviewer approves, the push waiting for a person's approval; settings map the two model
roles and cap what one task may spend; `scripts/a2a-task.sh` sends it a task; it builds on
`21-a2a`, `22-coding` and `19-typed-reply`). Each directory has `app.ts`, `settings.yaml` (app
`seed-<name>`, no model block and no role mapping, so the node's `--model`
applies, but 25's, which maps its two model roles) and a
`README.md` saying what to type and where to look. `arbor seed` publishes them
all to a node (store prompts — for 10, the override demo — build from
sources as `latest`, settings);
`--only 06-team` seeds one, `--reset` first terminates the app's running
sessions.
