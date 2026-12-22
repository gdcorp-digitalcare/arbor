# 17 router

A plain actor that routes by a recorded decision. `router` is the root the
session declaration exposes: on a conversation's first user message it asks an outside service
which cohort the conversation belongs to, and from then on forwards every
user message to the agent for that cohort, `quick` or `careful`. It builds
on `01-echo` (a plain actor, no model) and `03-labels` (a session label).

What is new:

- `import { endpoint } from 'arbor:http'` and `bundle({ http: { experiments
  } })`: an outbound HTTP endpoint the app declares (docs/scripting.md
  "Outbound HTTP"); the settings' `http.experiments.url` points it at the
  service in this environment. In a receive the call is a recorded call: a
  `host` entry of the step, committed before the next line runs, so a turn
  resumed after a crash gets the recorded answer back and the service is
  not asked twice.
- The decision is the actor's state (`ctx.state.cohort`) and a mutable
  session label (`.labels({ cohort })`, `ctx.setLabel`): any node picks
  the conversation up from the committed step.
- `peers: [{ from: router, to: quick }, { from: router, to: careful }]`:
  peer edges between roots, so `ctx.send(careful, 'user_msg', m.body)`
  forwards the message (docs/model.md §2.1 "Peer edges").
- `ctx.send(ctx.self, 'check_in', {}, { in: '10m' })`: a timer, a message
  to the same actor, delivered later.

Try it. The service is a stand-in, `stub.py` beside this file (Python 3,
nothing to install): it answers `GET /cohort` with cohort `b` and writes
how many calls it got to the file you name.

1. Run the stand-in: `python3 examples/seed/17-router/stub.py
   /tmp/cohort-calls.txt` (it listens on `127.0.0.1:8795`).
2. Start the node with `--http-allow 127.0.0.1:8795`: the node refuses a
   loopback address otherwise, and plain http too. Then `arbor seed --only
   17-router`.
3. Open a session and send "which plan suits me?", then "and the price?".
   Both reach `careful`; `/tmp/cohort-calls.txt` says `1`.
4. Open a second session and send anything: the count is `2`, one call
   per conversation.

Where to look:

- **Ledger**: the router's first step holds the `host` entry ("HTTP GET
  experiments /cohort → 200"); the second message's step has none. The
  `user_msg` rows from the router to `careful`, and the `check_in` row
  waiting ten minutes on.
- **Session page**: the `cohort=b` label.
- **Actors**: the router's state, `{ cohort: "b", routed: 2 }`.
