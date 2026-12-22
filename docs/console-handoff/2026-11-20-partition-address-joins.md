# 2026-11-20: the partition address joins a caller the root's gate admits (`joined` on the partition post's answer; `usecase.PostToPartition`, K-42.1)

For `ui`. `POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages` used to refuse a caller who had no seat in
the partition's running session ("no post grant on this session"). It now seats them first when the root's open rule admits them:
the role the role map gives the caller at that root, judged at the running session's pinned revision and settings, the same seat a
self-join makes (the `participant_joined` event is written in the same write). Then the message is posted as the seated caller.
`POST /v1/sessions/{id}/messages` is unchanged: it joins nobody.

**Added**
- `joined` (object, omitted when absent) on the partition post's answer: the participant this post seated, in the shape the join
  route answers: `{id, role, subject, audience, name?, joined_at, left_at?}`. It is present only on a post that reached a running
  session and seated the caller; a caller already seated, a service, and a post that opened the session carry none (an open's
  `participants` lists the creator, as before).

**Unchanged refusals.** A caller the open rule admits to no role, a role joined by invitation, an anonymous caller and a role at its
max are refused exactly as before (`auth.forbidden`, or `auth.unauthenticated` for an anonymous caller where the app admits none):
no new code, and nobody is seated by a refusal.

**Races.** The same person posting twice at once is seated once (the other post goes through, with no `joined`). A session that
closes during the join sends the post to the partition's next session (answered `opened: true`), its successor, or
`conflict.partition_closed` under `once`.

**Console.** A seat can now appear on a session without an invitation or a join call: the participants list and the
`participant_joined` event are the places a person sees it; nothing else of the views changes.
