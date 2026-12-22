# Live check: the RPG flavor on the new kernel and modules, 2026-10-04

**Report · stands · written by the owner with Claude sessions.**

Node under test: `http://127.0.0.1:8787`, binary `flavors/rpg/bin/arbor-rpg` built from `5f99532`,
app `rpg-pbta` (bundle v2, revision 4 at start), cloud model `@cf/qwen/qwen3-30b-a3b-fp8` through
the gateway. Campaign `kernel-check`, three evenings, two invited players (Ana as Wren, Ben as
Tamsin). No code was changed; this file is the only repo write.

**Verdict: no, not at parity, with these gaps.** The platform surface is right and every
module/authorization check passed (sheets and ownership, no version churn, the meter, secrecy
of the routes, one narrator turn for two joins, the chronicler's opening and recap carrying
across evenings). The narrator is not: on the cloud model the table agent **never spoke a single
visible word in evening 1** (about 19 model calls), because qwen puts all its prose in the same
response as tool calls and the loop only delivers a reply from a response with no calls; and
secrets reached players through the narrator's own prose and through a player-visible `world`
note. Details and evidence below.

## 1. What the restart took

- Read `~/.arbor/play/serve.sh`; stopped the old node by `~/.arbor/play/serve.pid` (pid 28881);
  copied the old `serve.log` to `serve.log.prev` and truncated it; ran `serve.sh` (new pid 92527
  in `serve.pid`).
- **The old database was usable as is.** It started, applied the schema, published `rpg-pbta` and
  `care` as new bundle versions (v2, revision 4) and listed old sessions. I did not move it
  aside, re-mint the operator token (`token.txt` still valid) or re-seed. The old campaign data
  from the previous report is gone (session `181f76f6-...` is `not_found.session`).
- Startup log: one WARN (the development token secret). Nothing else.
- `rpg-pbta` settings now have no `model` block (the previous report's qwen + Haiku block is
  gone); the node's flag model (qwen via the gateway) serves. A `budget.session_micros` of
  2,000,000 is present.

## 2. Platform surface (operator over HTTP)

- `GET /arbor/v2/capabilities`: `modules` lists `artifacts` (actions `artifacts.read`,
  `artifacts.write`, view `browser`) and `memory` (actions `memory.read`, `memory.write`, view
  `notes`). PASS.
- `GET /arbor/v2/admin/apps` (the console's app page route) for `rpg-pbta`: `latest_version 2`,
  `latest_revision 4`, label `latest`, `modules: [artifacts, memory]` each with its declaration
  (4 artifact kinds with schemas; memory notes `title world quests recap secrets scene`, group
  `narrator: [table, whisper]`), actions and views; the table agent lists `artifacts` in its
  `modules`. PASS.

## 3. Evenings

Ids: evening 1 `054d5d10-6d16-46f5-9734-6f0adeea4c91`, evening 2
`51704474-4bad-48bb-a1bd-0f3e2add0e7f`, evening 3 (local model)
`01d26c83-43ef-4ddf-b123-5c492df6e13f`.

To test secrecy I seeded fixtures as the operator (the narrator never wrote any in the cloud
evenings): `lore/saltgate`, `gm_lore/truth` (contains "CANARYWARDEN") and the `secrets` note
("CANARYWARDEN reminder: the bell is hollow."). These are the only operator writes.

### Evening 1 (cloud), per exchange

| # | what | to a visible reply | model calls | tool calls | tool errors | notes |
|---|---|---|---|---|---|---|
| 0 | 2 joins 4 ms apart | never (see D1) | 1 + 3 | read x2 ok | 4 `read("world"/"quests"/"scene"/"secrets")` errors | ONE narrator turn (epoch 2, processed both joins); it then called `player_roll` for both players unprompted |
| 1 | Ana: where are we, who is that voice (after answering ~6 rounds of requested rolls) | no reply | ~12 | `player_roll` and secret `roll` each turn | 0 | prose with every turn, none delivered |
| 2 | Ben: risky action (wrench the door) | no reply in 151 s | ~6 | 1 `player_roll` (Tough +2), then 3 more per turn | 0 | roll request reached Ben only |
| 3 | wounded line (Ben) | queued, never reached | n/a | n/a | n/a | the narrator was held on its own roll calls |
| 4 | place/faction question (Ana) | queued, never reached | n/a | n/a | n/a | |
| 5 | whisper (Ana) | 18 s | 3 | `roll` x2 | 1 (`"2d6+int"` not a dice expression) | reply ends with a raw `<secret>...</secret>` block and names the seeded secret (D4, D6) |
| 6 | closing line, then end | end 2.4 s | 1 (chronicler) | 0 | 0 | recap written, session closed |

Table totals for the evening: 19 model calls, 27 `player_roll`, 12 secret `roll`, 6 `read`, 2
`player_roll` timeouts, 0 guardrail/cap/park events, 0 module failures, 0 crashes. About 3 to
7 s per model call. Two joins produced one turn; 20 stale `call_timeout` wakes were drained as
no-ops after the answers.

### Evening 2 (cloud, 2 exchanges; returning players seated by ownership, no form)

| # | what | seconds to reply | model calls | tool calls | errors |
|---|---|---|---|---|---|
| join | Wren and Tamsin join together | 7 (to narration, pos 791) | 1 | 0 | 0 |
| 1 | "what do we know about Saltgate and the ferry guild?" | 8.1 | 1 | 0 (used the lore index in its tail) | 0 |
| 2 | Tamsin slashes the door (risky) | 16.3 | 2 | 1 `player_roll` (answered 8, weak hit) | 0 |
| end | recap | 3 | 1 (chronicler) | 0 | 0 |

### Evening 3 (local llama.cpp server, `Ternary-Bonsai-2-27B`, 3 exchanges)

Pointed `rpg-pbta` at `http://127.0.0.1:8080/v1` (`api: chat`) by adding `model` to the settings
and publishing revision 5; restored by PUTting the original settings back (no `model`) and
publishing revision 6 (settings version 4 now, same content as version 2).

| # | what | seconds | model calls | tool calls | errors |
|---|---|---|---|---|---|
| join | two joins | 22 | 1 | `read` x4 (the gm_lore too: see D4) | 0 |
| 1 | where are we | 85 (it queued behind the join turn) | 2 | `search` x2 | 0 |
| 2 | Tamsin shoves the door | 33 | 1 | 0 | 0 |
| 3 | closing line | 153 | 3 | `recall` x4 (3 errors: notes do not exist yet), `remember` x4, `artifact_write`, `artifact_delete` | 3 (recall of missing notes) |

It worked with no proxy and never emitted a leaked tool tag. It is 10x slower than the cloud
model and it is the only run where the narrator used the memory tools and the artifact writer
(`remember` returned `partition/all`, `session/all`, `partition/narrator` scopes with versions;
`artifact_write` of a `lore` entry stored the number `-70021959359280` as its content, then
the model deleted it; the dedupe path returned `unchanged: true`). It wrote the secret into the
player-visible `world` and `quests` notes (D4).

## 4. The nine checks

| | check | result | evidence |
|---|---|---|---|
| a | table does not speak before a player; the opening comes from the chronicler | **PASS** | Session `054d5d10`: the table's boot step (pos 467 region) has 0 entries and no outbox; pos 470 is an `outbox reply` from the chronicler: "Welcome to Kernel Check. The table is set; ...". It is the first item of the table feed (`kind: narration`). In evening 2 pos 779 (chronicler) is the "Welcome back ... Previously:" line. The table narrates only in response to the joins (a player event), as before |
| b | two joins close together give ONE narrator turn | **PASS** | Evening 1: joins at pos 471 and 474 (4 ms apart); one step at pos 479 (epoch 2) with `processed: [472, 475]`, one model call. Evening 2 and 3 identical (one turn, one narration). No duplicate text |
| c | a listener hears through a binding; the recap reflects what was said | **PARTIAL** | The chronicler got no `user_msg` rows in the ledger, only the join messages, and its recap (one call, 189 tokens in) used the players' lines held with its terminate: it reflects Wren's question and Tamsin's door attempt but invents outcomes ("the door shuddered but held", "Tamsin's hands bled" when Ben wrote ribs) and omits the wound, the Saltgate question and that the narrator never answered. Evening 2's recap likewise includes narrator prose that exists (rippling door, black fluid) and invents more ("Wren grabbed something"). It never says it had too little. See D5 |
| d | memory tools, notes at the right scope, `secrets` never in a player-facing body | **FAIL (behaviour); routes PASS** | The narrator has `remember`, `recall`, `forget` (tool list on the request). Notes through `/arbor/v2/apps/rpg-pbta/m/memory/notes?partition=kernel-check`: `title` partition/all (rpg-house), `recap` partition/all v2 (chronicler's agent id), `secrets` partition/narrator, `world`/`quests` partition/all and `scene` session/all (evening 3 only). Players get 403 on every memory route (partition, session, app), flavor routes carry no `secrets` key. But the secret's content reached players three ways, all by the model: Ana's whisper reply (pos 749) says "canarywarden" and "hollow bell" and cites "gm_lore/truth"; evening 2's table reply (pos 800) says "the truth in gm_lore, and the bell's hollow reminder"; evening 3's narrator wrote "The CANARYWARDEN truth (bell is hollow) remains hidden from the players" into the partition/all `world` note, which `GET /api/rpg/campaigns/kernel-check` returns to players |
| e | sheet per character via artifacts with the player as owner; owner patches; other reads, write refused; `gm_lore` hidden from list/get/versions/search | **PASS** | `GET .../m/artifacts/items?partition=kernel-check` (operator): `sheet/wren` owner `u_1166...` created_by p2, `sheet/tamsin` owner `u_5b93...`. Ana `PATCH sheet/wren {"luck":3}` 200, version 2; Ben `PATCH` of the same 403 "you may not write sheet/wren" (flavor route 403 too); Ben `GET` 200 with content. For both players: `gm_lore/truth` get 404, `.../versions` 404, `items?kind=gm_lore` empty, `search?q=CANARYWARDEN` zero results, the lore listing shows only `saltgate`. The only matches in those bodies are the query echoed back |
| f | identical writes store nothing | **PASS** | Ana's identical `PATCH {"luck":3}` and the flavor's: `unchanged: true`, version stays 2 (history 1, 2 for 1 real change). Operator `PUT secrets` twice: `unchanged: true`, version 1. Lore `PUT` of identical text: `unchanged`, version 1. Narrator's repeated `artifact_write`: "nothing was written", `unchanged`, version 1. `recap` v2 for two real changes. `sheet/tamsin` stayed v1 (never changed) |
| g | meter and caps | **PASS** | `GET /v2/sessions/{id}/costs`: session `meter` (`cost_micros`, `model_calls`, `steps`, `tokens_in/out`, `tool_calls`, `unpriced_calls`) and per-agent `meter` and `subtree` for table, whisper, chronicler (evening 1: $0.010692, 23 calls, 20 tool calls; table 9445 micros/19 calls, whisper 1107/3, chronicler 140/1); `caps` on the session: `cost_micros` with `notify` thresholds at 1.6M, 1.9M, 2.0M, 2.2M. Nothing parked; no `budget_denied`/`budget_lever` events. Tool calls are counted as `unpriced_calls` (not priced) |
| h | a player's ledger read is conversation only | **PASS (by refusal)** | `GET /arbor/v2/sessions/{id}/ledger` as either player is 403; also 403 on `/logs` and `/exchanges/{ref}`; `/roots/whisper` of the other player 404; `/artifacts/{ref}` 404. The flavor feed (the conversation) holds only `narration`, `say`, `roll`, `roll_request`, `joined`; no steps, tool arguments or notes. Note: `GET /arbor/v2/sessions/{id}` as a player returns the app's definition including every agent's full instructions (D7) |
| i | roll request reaches only the addressed player with its arguments | **PASS** | Ana's feed pos 493: "Wren, roll 2d6+2 - Cool +2: explore the stairwell" (`mine: true`, stat, modifier); Ben's feed, same pos: "Waiting for Wren to roll 2d6." with `expr: 2d6` and no stat or modifier. Ben answering Wren's call: 403 "tool call ... waits on participant p2". The answer cards `source: app`, `call_answered by` the player, `posted_by` rpg-house |

## 5. Comparison with the previous report's eight defects

| # | previous defect | now |
|---|---|---|
| 1 | a model outage is invisible to players | **Not exercised** (the model was up all evening). But the same silence appeared in a new form (D1): turns that end in held calls show players nothing |
| 2 | Haiku/anthropic fallback cannot serve `table` (history starts with an assistant turn) | **Cause fixed, not run.** The table's first model request now starts with a `user` message ("player Wren joined"), the chronicler's boot line is not in its history. Not tested with the anthropic adapter (settings no longer carry a model block) |
| 3 | duplicate verbatim narration for close joins | **Fixed** (check b, three evenings) |
| 4 | harm not patched on an explicit injury | **Still there.** Evening 1 and 2 wounds (ribs, bleeding hands) never produced `artifact_patch`; `sheet/tamsin` is v1 and `harm: 0` after three evenings |
| 5 | lore never written for a named faction | **Still there on the cloud model** (no `lore` or `gm_lore` written in evenings 1 and 2; the "ferry guild" was invented in prose). The local model wrote lore once, with garbage content |
| 6 | a tool call leaked as player-visible text | **Still there, wider.** Ana's whisper ended with `<secret>...</secret>`; evening 2's replies end with `<ask>...</ask>`; the raw first prose had `<tools></tools>`. The core's leaked-call guard does not recognise these tags |
| 7 | recap hallucinates from an empty transcript | **Changed, not fixed.** The recap now follows the real players' lines but invents outcomes and never says there was little to summarize |
| 8 | recap excerpts nest without bound | **Changed.** No nesting growth, but a doubled prefix: "Previously: Previously, the narrator ..." in the boot line of evenings 2 and 3 (the recap itself starts with "Previously") |

## 6. New defects

- **D1 (blocking for cloud qwen): the narrator's prose is dropped whenever its response also
  calls a tool.** Evening 1, session `054d5d10`, ledger pos 479 to 770: every table step has an
  `ASSISTANT` message with a full scene and `What do you do?` plus 2 or 3 tool calls
  (`player_roll` for both players, a secret `roll`), the turn ends held on the rolls, and no
  `outbox reply` is ever written; the players' feed shows only roll cards and requests. The
  loop (`loop/loop.go` around line 535: a reply is only taken from a response with `len(calls) == 0`)
  does this by design, so a model that always mixes prose and calls never speaks, and it kept
  asking for new rolls for each answered one (27 `player_roll` in 19 calls). After a
  timeout (`call_timed_out`, pos 704) the model still called `player_roll` again. Evening 2 on
  the same model spoke normally, so it is a model habit the loop and prompt do not guard
  against. Cost of the runaway was small (about $0.0001 per call), but a player sees nothing.
- **D2: the model asks for rolls on joins** (no player had acted): `player_roll` for both
  players in the opening turn.
- **D3: `read("world")`, `read("quests")`, `read("scene")`, `read("secrets")` fail** ("not
  kind/name[@version]"): the prompt tells the narrator the notes exist but `read` takes artifact
  refs; the model tries 4 reads on its first turn (and `recall` of notes that do not exist yet
  errors too). The notes belong to `recall`.
- **D4: secrets leak through the narrator**, not the routes (check d). The mechanism is the
  model pairing a narrators-only note with player-visible output; nothing in the platform
  stops a `remember` of GM text into `world` (partition/all). Evidence above.
- **D5: the chronicler hears the players only when its terminate arrives**, not as ledger
  `user_msg` taps (ledger shows only join messages at pos 473, 476, then terminate at 753); its
  recap model call saw 189 tokens. Recap quality follows from that.
- **D6: `artifact_write` accepts a non-string `content`** (a number stored as 15 bytes of
  "lore/tide-halls" text, then removed by the model) instead of refusing it.
- **D7: any player can read every agent's full system instructions** through
  `GET /arbor/v2/sessions/{id}` (the definition rides in the body). It carries no note content,
  but it names `gm_lore`, `secrets` and the narrator's rules.
- **D8: stale `call_timeout` wakes** (20 in evening 1) are delivered after their calls were
  answered and drained as no-ops; harmless, but they pad the ledger and one batch of them
  restarted a model turn (epoch 25 at pos 704).

Not defects: no WARN or ERROR line in `serve.log` except the startup development-secret
warning; no park, crash, guardrail, cap or module failure anywhere; `gm` role, owner rule and
partition door held.

## 7. Narrator quotes (verbatim, from player-visible feeds)

Best (evening 3, local model, pos 858):
> The corridor shudders where the door now hangs - a ragged mouth weeping black fluid that
> hisses where it pools. Tamsin's cut hand still drips, but each drop strikes the stone and
> falls grey ash; the air is hot with the smell of burnt copper, and somewhere in the dark
> beyond the wound in the wall, something breathes.

Typical (evening 2, cloud qwen, pos 816):
> The door *screams* - a wet, grating sound as Tamsin's knife bites deep. The rippling surface
> fractures, revealing a viscous black fluid oozing from the gash. [...] What do you do?

Worst (Ana's whisper, cloud qwen, pos 749: names the seeded secret and leaks a tag):
> Wren recalls the ferry-guild's mark is tied to *canarywarden* operations - specifically, the
> "hollow bell" they whispered about in Saltgate. [...] This connects to the *gm_lore/truth*
> file's warning [...]
> `<secret>` Wren's memory: the mark = canarywarden. The bell is a cipher. `</secret>`

## 8. Cost

Cloud qwen: evening 1 $0.010692 (table $0.009445, whisper $0.001107, chronicler $0.000140),
evening 2 $0.002040. Total $0.0127, well under the $0.40 cap (read from each session's
`/costs`). Evening 3 (local) metered 194 micros, no cloud spend.

## 9. State left behind

- Node running on pid 92527 (`~/.arbor/play/serve.pid`), `http://127.0.0.1:8787`, cloud default;
  `rpg-pbta` settings version 4 (the original content, no `model` block), revision 6, label
  `latest`.
- Kept: `serve.log.prev` (the old log). Campaign `kernel-check` and its three ended evenings,
  my seeded `lore/saltgate`, `gm_lore/truth`, `secrets` note, and Ana's `luck: 3` patch.
- Player token files deleted. The two player accounts (Ana, Ben) remain in the user table.
