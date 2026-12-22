# 2026-11-16: A write carries an Idempotency-Key, and a repeat lands once (K-62)

A client's post or open whose first attempt applied and whose reply was lost was applied twice when it was retried (a
second message, a second turn, under mode `many` a second session). Every route that posts a message, a client event or
a partition message, and every route that opens a session, now reads the request header `Idempotency-Key`; a write made
again under the same key lands once. The stores are untouched.

## The header

- `Idempotency-Key: <1 to 256 visible ASCII characters>` on `POST …/agents/{agent}/messages`,
  `POST …/roots/{name}/messages`, `POST …/ingress/{ingress}/partitions/{key}/roots/{root}/messages`,
  `POST …/ingress/{ingress}/sessions` and the explicit `POST /v1/apps/{app}/sessions`. The answer route
  `POST …/calls/{call_id}` checks it and ignores it (an answer is one message per hold already). The artifacts and
  memory routes read it with the same check.
- A key that is empty, longer than 256, has a space or a non-ASCII character, or is sent twice is `400 req.invalid.params`
  with a detail whose `field` is `Idempotency-Key`. No header, no key: the request behaves as it did, and a retried post
  that applied is a second message.
- CORS: `Idempotency-Key` is in the allowed request headers.

## What the node answers

- The first write: as before, with nothing added.
- The same write again (same key, kind and payload, same caller): the same status and body as the first attempt, with
  `"repeated": true` added to the body of a post (`message_id` and `seq` are the first attempt's). The body of an open
  has no mark: its status is `200` where the first was `201` (the session `existing`). Nothing is stored, woken or
  counted a second time, whether or not a turn has consumed the first message.
- The same key with another kind or payload: `409 conflict.idempotency_key` (new, not retryable; detail field
  `Idempotency-Key`). Nothing is stored.
- On an anonymous open the key is a bearer secret for ten minutes: a key of fewer than 32 characters is refused
  (`req.invalid.params`, field `Idempotency-Key`), and a repeat after ten minutes is `409 conflict.idempotency_key` with the
  detail code `expired` (no session handed over, none opened). Mint it randomly (a UUID), never reuse it. The client
  does so; with no crypto at all it sends no key and does not repeat.
- A key belongs to its caller: the same key from another person, or from a service acting for the person, or from the
  service alone, is a different write.
- A repeat after the session or the actor closed is refused as a first post would be (`conflict.session_closing`,
  `conflict.agent_closed`). A repeat the first attempt's checks admitted and the retry's refuse (a budget spent since,
  an inbox control set since) is refused too: the P2 row K-63 lists them.

## Sessions a keyed write opens

- A partition post under a key opens its session with an external id derived from the key: `key:` and 32 hex
  characters (`session.external_id` in the listing, the sessions read and the open's answer). One key is one session
  and one message under `many`, `one` and `once`.
- An open (`POST …/sessions`) under a key and with no `external_id` takes the same derivation. With an `external_id` of
  the caller's own, it is theirs and the key keys only the request.
- A caller's own `external_id` that starts with `key:` is `400 req.invalid.params`, field `external_id`, on every route
  that takes one. A list of sessions that shows `external_id` may show `key:…` for sessions the client or the CLI
  opened without one: it is not a name to display.

## The client's changed contract (`@arbor/client` 0.2.0)

| | before (0.1.0) | now (0.2.0) |
|---|---|---|
| a send, a client event, an open, a partition send, an artifact write, patch or delete | no key; a lost reply was thrown as `client.network` with `retryable: true` | one key per call (`idempotencyKey` in the options names it, the name the artifacts' writes already had); the same request is repeated under it, 3 attempts in all, when the outcome is unknown |
| what counts as unknown | | no response (network error, timeout), an abort that is not the caller's own signal, a status 5xx |
| what is thrown at once | | a 4xx (any refusal, `limit.*`), and the caller's own abort |
| the error after the client gave up | `retryable: true`: `while (err.retryable) send(...)` sent a second message | `retryable: false`; `key` is the key; `retry()` repeats the same call under it and returns what the method returns |
| `Posted` | `{messageId, seq, to}` | adds `repeated?: true` |
| `connect` options | | `retry: { attempts, minDelayMs, maxDelayMs }`; the waits are `sleep` |

The console's sends go through the same client, so they are keyed with no change in the console. A page that shows a
send's failure should show it as final (the error is no longer `retryable`) and, where it offers a button, call
`error.retry()` rather than the method again. A page that opens a session without an `externalId` now gets a session
whose `externalId` is `key:…`. Where the console called the node by other means than the client for these writes, it
should send a key of its own (`crypto.randomUUID()` per user action) and keep it while it repeats.

## The CLI

`arbor session open` and `arbor session send` (to a session and to a partition) send a key, one per run, print it on
stderr (`key: …`) and, with `--json`, add `key` to the body; `--key <key>` repeats a run under the key it names. A
failure that leaves it unknown whether the request applied prints how to repeat it.
