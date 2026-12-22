# 12 instances

A tabletop session with one shared room and a private line per player
(model.md §2.1 "The forest: sessions, actors, instances, partitions"). The bundle declares two roots: `table`
(`singleton`, the default: one row, made with the session, that the DM and
every player see) and `whisper` (`.instance('participant')`: one row per
player, made on demand the first time they address it, named
`whisper[<participant id>]`). It builds on `11-participants`, not on
`10-prompts`.

Settings admit anyone at the front door to either role; `dm` is checked
first (the principal role), so whoever opens the session runs the table,
and anyone else who follows self-joins as a `player`
(the role map, as in seed 11).

1. Open a session (the UI's New session, or `POST
   /v1/apps/seed-instances/ingress/latest/sessions`). The caller becomes `p1`, role `dm`
   — the settings admit them to the principal role directly, so no
   fallback is needed. Say something at the table:

   ```
   POST /v1/apps/{app}/sessions/{id}/roots/table/messages
   {"payload": {"text": "Welcome, adventurers. The door creaks open."}}
   ```

   A singleton is addressed by name too (the one row; the answer's
   `agent_id` names it), or by its id as before.

2. Join as two separate players — two different tokens (two browsers, or
   two Tiles-view chat tiles pointed at this session), each self-joining
   with no `subject`:

   ```
   POST /v1/apps/{app}/sessions/{id}/participants
   {"role": "player"}
   ```

   The first becomes `p2`, the second `p3` — both `participant_joined` in
   the ledger, both now able to post at the table and privately.

3. Each player opens their own whisper by addressing the root by
   **name**, not by agent id:

   ```
   POST /v1/apps/{app}/sessions/{id}/roots/whisper/messages
   {"payload": {"text": "Psst — is there treasure in here?"}}
   ```

   `p2`'s first message creates `whisper[p2]`; `p3`'s creates
   `whisper[p3]` — two more rows in the session's forest, each with its
   key, each idling out under `whisper`'s own lifetime like any root. The
   ledger carries an `instance_opened` event on each (`{agent_id,
   definition: "whisper", key}`). A second message from either player
   finds their own row again; neither can address the other's (the key
   resolves only to the caller's own participant id — `p2` can never
   reach `whisper[p3]`).

4. Post at the table as each player (`/roots/table/messages`, as in
   step 1, speaking as `p2` then `p3`). Open the table agent's
   Exchange drawer: both read `[player ...] ...`, prefixed with who said
   them, same as seed 11's front with two roles. `whisper[p2]` and
   `whisper[p3]` stay two separate conversations — nothing one player
   whispers reaches the other's line, or the table.

5. `uses: { memory: {} }` gives every agent `remember`, `recall` and
   `forget` over its working memory (session/actor), and that is per
   instance: each player's whisper keeps its own, and a player's line
   never reads another's. (The old `.context({ inherit: 'role' })`, which
   let a fresh instance recall what another instance of its role had
   remembered, is gone with the move of memory to the memory module.)

6. `GET /v1/apps/{app}/sessions/{id}` as a player lists the instances it may see:
   `session.instances.whisper` holds its own row only, and
   `session.me.instances.whisper` is the key it reaches (`p2`). An
   operator (`sessions:read_all`) sees both.
