# 2026-11-22: a posted entry carries `message_id`; `GET …/messages/{mid}` is the post's own read

Two additions to what the node serves, nothing removed (the console need not change; it must not name the new route, which is a participant's: `@arbor/client`'s `session.message(id)`).

- Every `posted` entry of the outbox read and its follow (`GET /v1/apps/{app}/sessions/{id}/outbox`, the `entry` frames, the archive's outside rows) carries `message_id`, the id the post's 202 answered with (`OutsideEntry.MessageID`; absent on `emitted` and `fact` entries). `@arbor/client`'s `OutboxEntry` and the `posted` frame carry it as `messageId`.
- `GET /v1/apps/{app}/sessions/{id}/messages/{mid}[?agent=<id>]` (`messages.get`: `participant sessions:read session.post`) answers `{message_id, seq, agent_id, kind, at, consumed_pos?, withdrawn?}`. `consumed_pos` is the position of the step that consumed the message, absent until a turn has. Only the message's sender or an operator reads it (`auth.forbidden` otherwise); another session's id, or an actor other than `?agent=`, is `not_found.message`.

The reply to a post is the entry root's first final reply past `consumed_pos`, not the first reply after the post: a turn already running when the post landed ends after it. The CLI's `follow --until reply`, `chat` and `run` end by that rule. A page that waits on a reply to a message it sent (the Chat page) should read it the same way.

Fixtures: `testdata/views/outbox.ana.json`, `outbox.bo.json` and `outbox.operator.json` gained `message_id` on their three posted entries (rewritten with `ARBOR_WRITE_FIXTURES=1`); the console's mappers ignore the extra field.
