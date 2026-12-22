# 2026-11-20: a push refused as `conflict.git_config` when the repository's configuration steers it

For `ui`. The workspace engine (v0.11.1) refuses a push, and the plan read before a person is asked about it, when the clone's or the
shared mirror's git configuration sets a key that would steer where git goes (`remote.origin.pushurl`, `url.<x>.insteadOf`, `core.sshCommand`,
`http.*`, `credential.*`, and the like), or when the clone's `remote.origin.url` is no longer its mirror's remote. It does so before any
credential is carried.

**Changed (no new field, no new route)**
- `ws_push`, the workspace's `push` method and the operator's push route answer the error envelope with code `conflict.git_config` (HTTP 409,
  not retryable); the reason names the key. No approval is asked for such a push and nothing is sent.
- The console may show it where it shows a push's refusal (as it does `auth.forbidden.protected_path`): the reason is plain text for a person.

**Not changed.** A push over ssh, with a deploy key, or to a local remote, and a local workspace's push, behave as before.
