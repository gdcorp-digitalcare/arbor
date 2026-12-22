# 2026-11-14: `lifetime.maxRetries` has a ceiling of 10; `req.invalid.no_receive`; a crash's park says what crashed; a crash past the budget ends the turn (`domain/modules.go`, `domain/park.go`, `script/vm.go`, `runtime/turn.go`; `docs/sdk-type-rules-survey.md`)

**The ceiling.** `lifetime.maxRetries` is 0 (the default, 3) to 10 (`domain.MaxRetriesCeiling`), in a bundle's
lifetime module and in the settings (`app.lifetime.maxRetries`, `actor.<name>.lifetime.maxRetries`) alike. A settings
write above it is refused, 400, the usual envelope with the detail on the key's field (show it on the form's field):

```json
{"code": "req.invalid.params", "reason": "invalid app settings",
 "details": [{"field": "actor.front.lifetime.maxRetries", "code": "range",
              "message": "maxRetries is how many times a crashed turn is run again before the actor parks: 0 (the default, 3) to 10"}],
 "retryable": false, "traceId": "…"}
```

A bundle above it does not build: one diagnostic with code `manifest`, message `invalid manifest: maxRetries is how
many times a crashed turn is run again before the actor parks: 0 (the default, 3) to 10` (the build's diagnostics drop
the field; the domain error's is `agents.<name>.modules.lifetime.maxRetries`). The settings schema's description of the
key says the range and that a settings lifetime replaces the bundle's whole.

**A new code, `req.invalid.no_receive`**: an actor whose activation has no receive function (a hand-written bundle; the
SDK refuses it at the build). It is the code of the activation's error, detail field `agents.<name>.receive`, code
`required`, reason `actor "probe" has no receive(): its activation has nothing to run (build it with actor().receive
from @arbor/sdk)`.

**A new park reason, `invalid`**: a crash whose error is a `req.invalid` error that is not retryable (no receive, a
module the bundle does not declare: `req.invalid.module`) parks at once, after one run, with no `turn_crashed` row. Show
it beside `request_invalid` and `invalid_reply`: the bundle must change; an unpark runs it once more and parks again.

**A crash's park carries the crash.** The `park` event and its `error` outbox entry gain `crash: {code?, reason}` on a
park that ends a crash (`invalid`, `request_invalid`, `invalid_reply`, `parked_resume`, `crash` under `onCrash: park`,
`max_retries`): `code` the error's code when it had one (absent for a plain throw), `reason` one line of at most 300
bytes, never a stack. For `max_retries` it is the last crash's: each `turn_crashed` row now carries the same `crash` beside its `error`
(its `reason` stays how the turn ended):

```json
{"epoch": 2, "step": 1, "reason": "crash", "error": "receive: Error: plain failure, no code", "recorded": "crash", "policy": "retry",
 "crash": {"reason": "receive: Error: plain failure, no code"}, "batch": [4]}
```

A crash past the budget writes no `turn_crashed` row. `domain.Park` gains `Crash`. Show the crash's reason as the park's "what went wrong", the `error`
string ("crashed 3 times; no retries left …") as the mechanics:

```json
{"error": "req.invalid.no_receive: actor \"probe\" has no receive(): its activation has nothing to run (build it with actor().receive from @arbor/sdk)",
 "reason": "invalid", "step": 1,
 "crash": {"code": "req.invalid.no_receive", "reason": "actor \"probe\" has no receive(): its activation has nothing to run (build it with actor().receive from @arbor/sdk)"}}
```

```json
{"error": "crashed 3 times; no retries left (lifetime.max_retries = 3)", "reason": "max_retries", "step": 1,
 "crash": {"reason": "receive: Error: plain failure, no code"}}
```

**A crash past the budget.** Once the session's pool is spent (mode `exhausted`), a crash that would be retried is not,
under `on_exhausted` `finish` and `refuse` alike: the turn ends in a final step, the actor is **not parked** (status
`running`), and nothing is due. Its rows: an `error` outbox entry and a `budget_denied` event with the new lever
`retry`:

```json
{"code": "budget_exhausted", "reason": "this session has spent its budget", "crash": {"reason": "receive: loop: tool boom panicked: boom: a tool that fails with no code"}}
```

```json
{"event": "budget.denied", "lever": "retry", "mode": "exhausted", "crash": {"reason": "…"}}
```

Show it as the budget's end of the turn, with the crash as its detail, not as a park. Under `refuse` the door then
refuses the next message (`conflict.budget_exhausted`); under `finish` the next message is taken.
