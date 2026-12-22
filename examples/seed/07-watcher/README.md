# 07 watcher

Adds an observer to the team app. `watcher` is a second root that boots with
every session. It is an `actor()`, not an agent, so it never calls a model: its
`receive` is pure script. `.wiretap(front, { descendants: true, ... })` delivers a
copy of what the front agent and its researchers send as messages (each with a
`via` naming the wiretap), and its wake policy batches them: it wakes on ten taps
or every ten seconds, whichever comes first, and adds the count to `seen` in its
state.

Chat as before: ask a question or two, then several at once so researchers
are spawned. Nothing changes in the conversation; the watcher only listens.

In the Forest tab the session now has two roots, `front` and `watcher`. The
Ledger shows the watcher's activations: each one consumes a batch of taps and
makes no model call, and its state carries the running count (its Exchange drawer is empty). The Logs tab has a
`watched` line per batch with the batch size and the running total. The
Topology tab draws the wiretap as an edge from `front` to `watcher`.
