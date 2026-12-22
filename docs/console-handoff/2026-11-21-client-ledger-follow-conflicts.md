# 2026-11-21: `@arbor/client` 0.2.3 follows the ledger and reports refused client-tool answers

For `ui` and any app on the client. No route or wire shape of the node changed.

**Added**
- `session.followLedger({ from?, pollMs?, signal? })`: an async iterable of `LedgerFrame`s over `GET /v1/apps/{app}/sessions/{id}/ledger?follow=true`
  (participant route, `ledger.read`): `session`, `agent`, `ledger` (`{pos, entry}`), `step`, `delta`. Resumes after the last `ledger` row's
  position, with the same backoff and ending rules as `follow()`. A caller without `ledger.read` gets `auth.forbidden` thrown.
  Types `LedgerFrame`, `LedgerEntry`, `LedgerFollowOptions` are exported.

**Changed**
- A client tool's answer the node refuses with `conflict.*` (`conflict.no_pending_call`: answered elsewhere or no longer pending) is now a
  `tool_error` frame in `follow()`, as every other refusal already was; it was dropped silently. The code cannot tell the client's own repeat
  from another party's answer, and the client never sends its own repeat, so no conflict is treated as benign. A caller that counted on the
  quiet should ignore `tool_error` frames whose `error.code` is `conflict.no_pending_call`.

**Not built.** A per-tool approval timeout (a feature); the denial text for a participant's denial (`loop/held.go`).
