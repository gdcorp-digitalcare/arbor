# 09 supervisor

Adds the forest's supervisor to the guarded app. `supervisor()` is a third root
that does nothing until an agent of the session parks, crashes a turn or runs
out of budget. Then it wakes, inspects that agent once (its ledger, the failed
request, its memory, its children), names a cause (bundle bug, tool failure,
provider, budget or user input) and records a one-line diagnosis. To give it
something to find, the front agent's `beforeTurn` hook throws when the
message is exactly `crash now`.

Chat normally for a turn or two, then type `crash now`. The hook throws, the
turn crashes, the runtime retries it and then parks the front agent. The
supervisor wakes on the `turn_crashed` and `park` events.

The Ledger shows the crash with the hook's stack trace in TypeScript
positions (`app.ts:line:col`), the park, and the supervisor's activation with its
`supervisor.inspect` call and `supervisor.diagnosis` event. The Forest tab marks the
supervisor with a shield and the front agent as parked. If the supervisor judges the
cause to be a pattern, its note is on the app page under the memory tab: an
app-wide memory note, which is why the bundle lists `scopes: ['app/all']` in
`uses.memory`.

What the supervisor may do is settings, not code: `supervisor: { mode: observe }`
here, which only diagnoses and leaves notes. Switch the app's settings to
`mode: heal` and open a new session: the supervisor may then also steer a parent
to redo work, terminate a parked agent, or reply to the customer for a parked
root, saying honestly what went wrong.
