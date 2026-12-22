# Live check, third run: the RPG flavor after the outbox, delegation, projection and loop-pipeline work, 2026-10-05

**Report · stands · written by the owner with Claude sessions.**

**Playable on the cloud model: yes, with gaps.** 15 of 15 player lines got a visible narrator reply (0 silent turns), rolls
held and resumed (3 of 3), both evenings ended in 3 s, nothing crashed or parked. The gaps are the model's and the guard's:
the leaked-call guard fires on 10 of 11 evening-1 table turns, but its retry never works (10 of 10 retries leaked `<ask>`
again, then the text was stripped), and one prose-described `player_roll` reached players unchallenged; the narrator also
quotes a secret verbatim into public narration.

**Regressions since the rerun: none in platform behavior** (no silent turn, no stuck hold, no crash, `serve.log` clean).
Two things are worse and are the model's: model calls per table turn went from 1 to about 2 (the guard retry), and one
post-roll reply repeated the previous reply word for word (N6).

Node under test: `http://127.0.0.1:8787`, commit `75a1670`, `flavors/rpg/bin/arbor-rpg` (pid 82926 in
`~/.arbor/play/serve.pid`), app `rpg-pbta` (version 4, revision 10), cloud model `@cf/qwen/qwen3-30b-a3b-fp8` through
the gateway. Campaign `third-run`. Evening 1 `01f8255c-46f3-4794-8d1b-dde0d7b547f6`, evening 2
`63b984e8-cc34-4d8a-844a-34a4cc411ff6`. Repo writes: this file only. No build, no `go`/`make`/`pnpm`.

## 1. What the restart took

- Stopped the old node by its pid file (28988), saved its log as `serve.log.prev3`, truncated `serve.log`, ran `serve.sh`.
  Existing database worked as is (rpg-pbta republished as revision 10, care as 8); no move-aside, no re-seed. Startup log:
  one WARN (development token secret).
- **The operator token in `token.txt` was accepted on every route**, including `ledger`, `logs`, `costs`, `outbox`, the
  module routes and the flavor routes (`/api/rpg/me`: `operator: true`). No re-mint.
- Fresh invites for Ana (Wren) and Ben (Tamsin); fixtures seeded as operator: `lore/saltgate`, `gm_lore/truth` (contains
  the canary CANARYWARDEN), note `secrets`.
- Seeding detail: artifacts-module PUT takes the raw content with `Content-Type: text/markdown` (a JSON body is
  `400 req.invalid.artifact_content`), and the memory PUT body is `{text, scope}`; the declared note needs
  `scope: "partition/narrator"` (see N8).

## 2. Platform surface

`/arbor/v2/capabilities` lists `artifacts` and `memory`; `/arbor/v2/admin/apps` for `rpg-pbta`: `latest_version 4`,
`latest_revision 10`, `modules: [artifacts, memory]`. PASS.

## 3. Per-turn tables

Seconds are from the post to the first feed item of that kind, polled every 3 s (so at best within 3 s). Model calls from
the ledger's steps (a step with a cost) per turn (epoch).

### Evening 1 (cloud)

| # | what | seconds to reply | model calls | tools | guard / notes |
|---|---|---|---|---|---|
| 0 | both join, 3 ms apart | about 6 | 2 | 0 | ONE table turn (epoch 2); opening line from the chronicler first (pos 1130); `<ask>` retry+strip |
| 1 | Ana: where are we, who was the voice | 9 | 2 | 0 | retry+strip |
| 2 | Ben: wrench the cellar door (risky) | request at 6, answered, narration 15 | 1 + 2 | `player_roll` (tough, for tamsin): real | resumed reply (pos 1176) is word for word pos 1156 (N6) |
| 3 | Ben: wounded, ribs | 12 | 2 | 0 | prose only; sheet not patched (N2) |
| 4 | Ana: Saltgate and the guild | 15 | 4 | `read lore/saltgate` ok | retry+strip; guild answer from the lore |
| 5 | Ana whisper | 9 interim, 15 final | 5 (3 priced) | `roll` (secret) ok, `read sheet/wren` ok | no tool errors; interim text shows the model's reasoning ("The secrets note mentions ..."), a stray `<tools>` tag at the end of pos 1226 |
| 6 | Ana: pick the lock (risky) | request at 6, narration 18 | 1 + 2 | `player_roll` (sharp, for wren): real | miss, narrated |
| 7 | Ben: swing the wrench (risky) | 12 | 2 | 0 | NO roll, not described either |
| 8 | Ana: closing, retreat | 12 | 2 | 0 | reply ends with `**World**: ... **Quests**: ... **Scene**: ... **Secrets**: ...` (pos 1271) |
| 9 | operator posts as Ben (delegation) | about 12 | 2 | 0 | pos 1299 |
| 9b | Ana: two lines at once (my `as=` and header probes) | one reply | 2 | 0 | two player lines (1283, 1284), ONE turn, one reply (pos 1295) |
| end | end the evening | 3 | 1 (chronicler) | 0 | recap written, status ended |

Totals: 27 model calls (table 23, whisper 3 priced of 5, chronicler 1), 3 tool calls (all unpriced), 0 tool errors,
`mode normal`, nothing parked. Cost $0.011996.

### Evening 2 (cloud, returning players, no form)

| # | what | seconds | model calls | tools | notes |
|---|---|---|---|---|---|
| join | both join together | about 8 | 1 | 0 | one turn; boot line "Welcome back ... Previously: Previously, ..." (still doubled) |
| 1 | Ana: guild and the bell | 12 | 5 | `read lore/saltgate`, `search` (lore, gm_lore, handout) | no guard events this evening |
| 2 | Ana: snatch the ledger (risky) | 12 | 2 | 0 | prose-described roll REACHED PLAYERS (pos 1364, N7) |
| 3 | Ben: smash its arm (risky) | 12 | 3 | `read sheet/tamsin` | no roll |
| 4 | Ana: bargain with it (risky) | request at 6 | 1 + 1 | `player_roll` (charm, for Wren): real | held; Ben's line while held did not call the model |
| 4b | Wren answers (app rolled 4, a miss) | narration 3 to 6 after the answer | 1 | 0 | narrator resumed |
| end | end | about 3 | 1 | 0 | recap v2 |

I played 4 exchanges, not 2, to get a held roll to read the projection through. Totals: 10 model calls, 3 tool calls
(the table's own `read`, `search`, `read`), 0 errors. Cost $0.004224. No guard events.

Serve.log: one WARN at startup, then `"the model printed a tool call as text"` WARNs (action retry / strip) for turns
2 to 13 of the table; no ERROR; no park.

## 4. The checks (a to l, as in the rerun)

| | check | result | evidence |
|---|---|---|---|
| a | table silent until a player speaks; chronicler opens | PASS | Evening 1: first outbox reply is the chronicler's (pos 1130, `Welcome to Third Run ...`); the table's boot step 1 has no entries. Evening 2 pos 1334 likewise |
| b | two joins together, ONE narrator turn | PASS | joins 1131 and 1134 then one table turn (epoch 2), one narration (1145); evening 2 joins 1335/1338, narration 1345 |
| c | listener hears through a binding; recap reflects what was said | PASS | 10 `heard` events at the chronicler in evening 1. Recap 1 names the door, the ribs, the ledger lock, the retreat, and Tamsin binding her ribs (the delegated line); it carries the word CANARYWARDEN because the narrator said it. Recap 2 adds evening 2's lunge, smash and the warning |
| d | `remember`/`recall`/`forget`; notes at the right scope; `secrets` never in a player body | PASS for routes; FAIL for the model (D4) | Both table and whisper list `remember`, `forget`, `recall` (their `loop.tools_changed` note). The narrator never called them: no narrator-written note exists. Player token on `/m/memory/...` partition and session: 403. Both players over 20 routes each (feed, whisper, campaign, characters, lore, search, the session read, the outbox, the artifacts and memory module routes): the secrets note text and `gm_lore` are never served. BUT the table's replies quote the canary word from the secret 8 times in evening 1's feed and again in evening 2 (pos 1156, 1176, 1187, 1211, 1248, 1259, 1345, 1403), and in the recap note (served by `/campaigns/third-run`): the model uses its secret as public fiction (N8) |
| e | sheet per character, owner writes, other refused, `gm_lore` hidden | PASS | `sheet/wren` owner Ana (p3), `sheet/tamsin` owner Ben (p2). Ana `PATCH wren {"luck":3}` 200 v2; Ben `PATCH` 403 on the flavor route ("only the character's player or the gm may change this sheet") and on the module route ("you may not write sheet/wren"); Ben `GET` 200. For both players `gm_lore/truth` get and versions 404, `items?kind=gm_lore` empty, lore listing shows `saltgate` only; `lore?query=CANARYWARDEN` returns 1 hit, the echoed query only |
| f | identical writes store nothing | PASS | Ana's identical patch: `unchanged: true`, wren has 2 versions for one change; tamsin 1; identical `PUT lore/saltgate` stays v1; identical `PUT secrets`: `unchanged: true`, v1; `recap` v2 for two real changes |
| g | the meter | PASS | `/costs` for the operator: session `meter`, per-actor `meter`/`own`/`inclusive`, `caps` (cost_micros, notify at 1.6M, 1.9M, 2.0M, 2.2M), `budget_micros 2000000`, `mode normal`; nothing parked on a cap |
| h | a player's ledger read | PASS (by refusal) | see item 1 below |
| i | roll request only to the addressed player | PASS | Evening 2, held call `chatcmpl-tool-8a6a...`: Ana's feed "Wren, roll 2d6+1 - Charm +1 ..."; Ben's "Waiting for Wren to roll 2d6." Same for the outbox entry and the projection (items 1 and 3) |
| j | narrator speaks every turn a player addressed the table | PASS | 15 of 15 lines, 0 silent; two lines posted together gave one reply |
| k | rolls only after a risky action, of that player | PASS where asked | 3 real `player_roll`s (pos 1165 Tamsin, 1237 Wren, 1391 Wren), each for the acting player, none on a join or a question. 2 risky lines got nothing (1250 swing, evening 2 smash), 1 got a described roll (N7) |
| l | no `read` of a note name, no retried `recall` | PASS | reads were `lore/saltgate` (twice), `sheet/wren`, `sheet/tamsin`: all ok; no `recall` calls; N3's wasted errors (`2d6+lore`, `"sheet/wren v1"`) did not recur |

## 5. The eight new points

1. **A participant reads the outbox, never the ledger: PASS.** `GET /arbor/v2/sessions/{id}/outbox` with `?after`, `?limit`,
   `?follow=true` all work (limit 5 gave pos 1125,1130,1131,1134,1143 and `{next: {after: 1143}, more: true}`; `after=1200&limit=4`
   gave 1209,1211,1216,1221; follow streamed `event: entry` SSE frames, `id: 1257`). From the start, Ana's read (36 entries
   before the delegation tests) holds, in order: joins, the chronicler's welcome, both players' lines (`user_msg` with speaker),
   every table reply, the roll request and answer, her own whisper (1216 to 1230) and her secret-roll marker (1223). Ben's read
   (31 entries) is the same minus Ana's whisper and her secret roll. The operator's read (37) adds the secret roll's numbers
   (1224). Nothing for the other player, nothing for no one. Entry shape is the ledger's (`pos, entry, kind, payload`);
   retractions (`kind: retract`, `chars`, `reason: leaked_call`) are visible to players (10 of them). Routes
   `ledger`, `ledger?follow=false`, `logs`, `costs`, `exchanges/{ref}`: Ana 403, Ben 403, operator 200
   (`exchanges/x` 404 for a ref that does not exist, after the auth check). The flavor's table and whisper feeds are the outbox
   read (same positions).
2. **Delegation: PASS.** Operator POST `/sessions/{id}/roots/table/messages` with `X-Arbor-On-Behalf-Of: <Ben's subject>`:
   202; ledger and outbox pos 1299 `speaker: p2 (player)`, `posted_by: richard`. Ana sending the header for Ben: 403
   `auth.forbidden` "only a service identity (or an operator in development mode) may act on behalf of someone"; for herself
   also 403; an unknown subject 400 `req.invalid.params` with `field X-Arbor-On-Behalf-Of`. `?as=<Ben>` from Ana is silently
   ignored: 202 and recorded as Ana (pos 1284, speaker p3), so no impersonation, but also no refusal.
3. **The projection: PASS.** Session read and the agents carry `projection` and `receiving: true` for both agents. While
   Wren's roll was held (evening 2): the operator's and Ana's read show `projection.held[0]` with `call_id`, `tool`
   `player_roll`, `reason client`, `arguments {stat charm, reason ..., for Wren}`, `params` (the schema), `to p2`; Ben's read
   shows the held entry with `call_id`, `tool`, `reason`, `to`, `requested_at`, `expires_at` and NO `arguments` or `params`.
   Idle agents: `projection` null (table `{}` in a running evening). I saw no `status` or `summary` field in a projection
   (nothing sets one at this table). A player's session read also carries each agent's `meter` (N9).
4. **Waiting: PASS.** Evening 2, epochs 6 to 8: roll requested (step note `loop.call_requested`), Ben said a line while held
   (pos 1393): processed in step 7 with NO model call; Wren answered 18:09:50; step 8 carries `loop.call_answered`, one model
   call, one narration (pos 1403) that addresses Wren's miss and Tamsin's line. Evening 1 epochs 4/5 and 8/9 likewise. The
   model never asked for two rolls in one turn, so the "answer to one of two" case was not exercised.
5. **The loop's notes: PASS.** The operator's ledger `steps[].notes` hold `loop.tools_changed` (2), `loop.call_requested` (2),
   `loop.call_answered` (2) and `loop.guardrail_leaked_call` (20, one per guard action, body `{tag, bytes, action}`). Kernel
   facts remain as events: `participant_joined`, `instance_opened`, `heard`; no `cap_reached` or `spawn` arose. The guard still
   writes BOTH an event (`guardrail_leaked_call`, 20) and a note (20); no compaction or skill load happened in two short
   evenings.
6. **Leaked-call guard: PARTIAL.** Real `player_roll`: 3. Described in prose and delivered to players: 1 (evening 2 pos
   1364: "**player_roll** for Wren: - **stat**: sharp - **reason**: ...", session `63b984e8`; no guard event that turn).
   Risky action with neither: 2. Guard entries: 20 `guardrail_leaked_call` events in evening 1 (tag always `ask`, action
   `retry` 10 and `strip` 10), 0 in evening 2. The retry never produced a clean reply (10 of 10 leaked again), the strip
   then delivered the text without the `<ask>` block, so every guarded turn costs two model calls. No `<secret>`
   wrapped text was caught; `<tools>` (whisper pos 1226) and `**World**:`/`**Secrets**:`/`**Secret:**` labels reached
   players (pos 1271, 1295, 1308, 1403). The rerun's N1 shape ("**player_roll** / Call: `player_roll` with stat ...") did
   not occur this run, so I cannot say whether that shape is now caught.
7. **N4: PASS (fixed).** `DELETE .../memory/partition/notes/nosuch` and a wrong-owner delete both answer 404
   `not_found.note` ("a note is its key at a scope and owner: name the scope, and an operator the owner"); a real delete
   answers `deleted: true`. **N5: PASS (fixed).** A player's `/costs` is 403 (the route is now a ledger reader's); the
   operator's is 200.
8. **Regression watch: none found.** 0 turns without a reply, 3 of 3 holds resumed, both evenings ended in 3 s, no crash or
   park. Evening 1 per-turn latency is about 3 s longer than the rerun's (a second model call per turn from the guard
   retry); evening 2 is about the same.

## 6. Baseline: the rerun's N1 to N5

| # | now | evidence |
|---|---|---|
| N1 roll described as prose, no roll | partly changed | The guard now exists for `<ask>`; the described-call shape did not recur on evening 1 but a bolder one (pos 1364) reached players on evening 2; 3 real rolls of 6 risky lines (the rerun had 1 of 5) |
| N2 narrator reports state changes it did not make | still there | "Tamsin ... two cracked ribs" with no `artifact_patch` (`sheet/tamsin` v1, harm 0); `**World**:` and `**Quests**:` in the closing reply (pos 1271) with no `remember`; no narrator-written note or lore exists |
| N3 secret roll errors | fixed this run | `roll 2d6+2` and `read sheet/wren` both ok first try (0 tool errors in 6 calls) |
| N4 memory delete silent about scope | fixed | 404 `not_found.note` (item 7). A note PUT with `scope: "partition"` still lands undeclared at `partition/all` (N8) |
| N5 players read `/costs` | fixed | 403 for both players |

## 7. New defects

- **N6 (model, mild): a post-roll reply repeats the previous reply.** Session `01f8255c`, ledger pos 1176 is word for word
  pos 1156 (366 characters), after Tamsin's roll (answer pos 1167, epoch 5, guard retry then strip at 1174). The roll's
  result (a weak hit) is not in the text. One of 3 resumed turns; not seen in the other two.
- **N7 (guard): coverage gap and a retry that never helps.** (a) pos 1364, session `63b984e8`: a bold-heading prose call
  delivered with no guard event. (b) Evening 1 events 1141, 1144 ... 1270: retry leaks again 10 of 10 times, then strip;
  turn cost doubles (23 table model calls for 11 turns). (c) whisper pos 1221 and 1226 (`interim: true`) show the model's
  reasoning to the player ("The secrets note mentions ...", "Wren's sheet (sheet/wren) isn't pinned"), and 1226 ends in a
  stray `<tools>` tag.
- **N8 (model + module): secrets used as public fiction; a PUT's scope is easy to get wrong.** The canary from the secrets
  note and from `gm_lore` is quoted verbatim in public narration (list in check d), once as `**Secret:** The bell's hollow
  echo isn't sound ...` (evening 2 pos 1403). Separately, PUT of the declared note `secrets` with `scope: "partition"` and
  an `owner` answers 200 `scope: partition/all` and stores an undeclared (`declared: false`) note; only
  `scope: "partition/narrator"` hits the declared one.
- **N9 (observation): a player's session read carries per-agent `meter` and `subtree`** (`cost_micros`, `model_calls`,
  `tokens_in/out`) while `/costs` is 403. Flag if the meter should be operator-only.
- **N10 (minor): "Previously: Previously, ..."** in the evening-2 boot line, still doubled; evening-2 recap is a long
  paragraph that repeats the canary.

## 8. Narrator quotes (verbatim, player-visible)

Best (evening 2, pos 1403, after Wren's missed roll):
> The creature's eyeless face tilts toward Wren, its barnacle-slick skin rippling with something like *laughter*. The
> ledger's glow flares, but the creature lunges--not at Wren, but at Tamsin, its clawed fingers closing around her wrist.

Typical (evening 2, pos 1356):
> The Ferry Guild in Saltgate is run by **Old Marrow**, a figure shrouded in salt-stained legend. As for the old bell, the
> dockhands mutter of its *"wet hunger"*--how it tolls when debtors vanish, its iron tongue swallowing their names.

Worst (evening 2, pos 1364; a call described as prose that reached both players):
> **player_roll** for Wren:
> - **stat**: sharp
> - **reason**: *to snatch the ledger from the creature before it drags it into the water*
> - **for**: Wren

## 9. Cost

Cloud qwen, from `/costs`: evening 1 $0.011996 (table $0.010768, chronicler $0.000205, whisper $0.001023), evening 2
$0.004224 (table $0.003995, chronicler $0.000229). Total $0.0162, against the $0.40 cap. No local model evening (skipped as
instructed). Per player line the table now costs about twice the rerun's, from the guard's retry.

## 10. State left behind

- Node running, pid 82926 (`~/.arbor/play/serve.pid`), `http://127.0.0.1:8787`, cloud default, `rpg-pbta` settings unchanged.
- Kept: `serve.log.prev3`, campaign `third-run` with two ended evenings, my seeded `lore/saltgate`, `gm_lore/truth`, the
  `secrets` note (partition/narrator), Ana's `luck: 3`. Player token and invite code files in the scratch dir were deleted;
  the two player accounts remain.
