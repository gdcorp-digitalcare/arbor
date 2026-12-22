# 13 campaign

Seed 12's table and per-player whispers, played over several evenings
(model.md §2.1 "The forest: sessions, actors, instances, partitions", §3.4 "Resource modules"). Each evening is a session; the
**campaign** is the partition the evenings share. It builds on
`12-instances`.

What is new:

- `bundle({ inputs: { campaign: ... }, session: { partition: { by: 'campaign', from: 'input' } } })`:
  the `campaign` input is the session's partition. It is required, set
  once, and kept by a fork. Taken from the input (the default), only an
  operator or a service may name the campaign, so a player can never open
  an evening of someone else's campaign.
- `uses: { memory: { notes: { world: { across: 'partition' } } } }`: one
  note every agent of every evening of the campaign reads, durable; the
  table writes it with `remember`.
- `uses: { memory: { groups: { narrator: [table, whisper] } } }` and the
  note `secrets: { across: 'partition', among: 'narrator' }`: what the
  narrators keep from the players, across evenings, read and written by the
  table and every whisper instance, never seen by an NPC the table spawns.
  Who writes a declared note is no longer per agent: every agent that sees
  it may write it (the NPC could write `world`), so the instructions keep
  the NPC to reading.

Try it:

1. As an operator, open the first evening of a campaign (the UI's New
   session asks for `campaign`; or):

   ```
   POST /v1/apps/seed-campaign/ingress/latest/sessions
   {"params": {"campaign": "ashfall"}}
   ```

   The answer carries `"partition": "ashfall"`. The same request from an
   anonymous caller or a player is `403 auth.forbidden`.

2. Play a scene at the table (as in seed 12: join as players, post to
   `/roots/table/messages`). When something about the world settles ("the
   river froze"), the table writes the `world` note. A player whispers a
   plan (`/roots/whisper/messages`); their whisper writes `secrets`.

3. Open a second evening with the same campaign. Its table's first request
   already shows both:

   ```
   Notes (partition):
   - world: the river froze
   Notes (partition, narrator):
   - secrets: Ann plans to steal the bell
   ```

   Ask the table to let a player talk to a character: the table spawns an
   `npc`, whose request shows the world note and not the secrets.

4. Open an evening with `"campaign": "redmoor"`: it sees neither note.

5. In the UI, the app's **Partitions** tab lists `ashfall` and `redmoor`
   with their sessions, last activity and durable notes, and lets an
   operator edit a partition's notes; a session's header shows its
   partition, and the Sessions list filters by it. `GET
   /v1/admin/apps/seed-campaign/partitions` and `GET
   /v1/apps/seed-campaign/m/memory/notes?partition=ashfall` are the same reads.
