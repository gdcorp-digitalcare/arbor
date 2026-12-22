# Live check, re-run: the RPG flavor on the new kernel, 2026-10-04

**Report · stands · written by the owner with Claude sessions.**

**Playable on the cloud model: yes, with gaps.** Every turn got a visible narrator reply (13 of 13
player lines, 0 silent turns, against 0 of 5 spoken in the previous run), joins gave one narrator
turn, a held roll resumed after its answer, both evenings ended cleanly, and nothing parked or
crashed. The gaps are the model's, not the platform's: in 4 of 5 risky actions qwen wrote
"**player_roll** Call: ..." as prose instead of calling the tool (so no roll was asked), it
claims sheet and note changes in prose without calling `artifact_patch` or `remember`, and it
leaks `<ask>` blocks and `**Secrets**:` / `**World**:` labels into player-visible text.

Node under test: `http://127.0.0.1:8787`, commit `5a74b5f`, `flavors/rpg/bin/arbor-rpg`, app
`rpg-pbta` (bundle v3, revision 8), cloud model `@cf/qwen/qwen3-30b-a3b-fp8` through the
gateway. Campaign `rerun-check`. Repo writes: this file only.

## 1. What the restart took

- Read `serve.sh`; stopped the old node by its pid file (92527); saved the old log as
  `serve.log.prev2`, truncated `serve.log`; ran `serve.sh` (new pid 28988 in `serve.pid`).
- The existing database worked as is (schema applied, `rpg-pbta` and `care` republished). No
  move-aside, no re-seed. Startup log: one WARN (development token secret), nothing else.
- **The operator token in `token.txt` still works** on every route I called (capabilities,
  admin/apps, session read, ledger, costs, the memory and artifacts module routes, the flavor
  routes; `/api/rpg/me` says `operator: true`). No route that worked in the previous run was
  refused; no re-mint needed.
- Fresh invites were minted for Ana and Ben (new hashed codes).

## 2. Platform surface

`/arbor/v2/capabilities` lists `artifacts` and `memory`. `/arbor/v2/admin/apps` for `rpg-pbta`:
`latest_version 3`, `latest_revision 8`, `modules: [artifacts, memory]`. PASS. (`/arbor/v2/apps`
is 404; the console route is `/admin/apps`.)

## 3. Evenings

Evening 1 `852f742f-b9f8-4a2d-aa27-91b858a5153d`, evening 2 `e4ea2837-54cd-403c-bb0f-6b245b2bd93c`.
Ana joined as Wren (`+2 -1 +1 +1 0`), Ben as Tamsin (`0 +2 -1 +1 +1`). Seconds are measured by
polling the feed every 4 s, so each is "within 4 s" at best. Fixtures seeded as the operator (the
narrator wrote none): `lore/saltgate`, `gm_lore/truth` (contains CANARYWARDEN), note `secrets`
(partition/narrator, same text). One operator slip: my first PUT of `secrets` landed at
`partition/all` because I sent `scope: partition`; deleting it needed `&owner=narrator` (a delete
without it answered `deleted: true` and left the note). Both removed before any player read it.

### Evening 1 (cloud)

| # | what | to reply | model calls | tools | errors / notes |
|---|---|---|---|---|---|
| 0 | 2 joins 3 ms apart | about 9 s | 1 | 0 | ONE narrator turn; opening line from the chronicler (pos 921) |
| 1 | Ana: where are we, who was the voice | <=4 s | 1 | 0 | reply ends with a leaked `<ask>` block |
| 2 | Ben: wrench the cellar door (risky) | <=4 s | 1 | 0 | NO roll: reply contains "**player_roll** Call: ..." as text |
| 3 | Ben: wounded (ribs, bleeding) | <=4 s | 1 | 0 | prose says "Tamsin's sheet is updated with harm 2"; no `artifact_patch`; `sheet/tamsin` stays v1, harm 0 |
| 4 | Ana: Saltgate and the ferry guild | 8 s | 2 | `search` (empty: lore did not exist yet) | invented the guild; a `**Secrets**:` line in prose |
| 5 | Ana whisper | 28 s | 5 (whisper agent) | `roll` x4 (2 errors: `2d6+lore`, `2d6+awareness`), `read` x2 (both errors: `"sheet/wren v1"`) | final reply wraps a `<secret>` block; secret rolls shown only as cards |
| 6 | Ana: risky lock-pick | <=4 s | 1 | 0 | NO roll: "**player_roll**" as text again |
| 7 | Ben: swing the wrench | <=4 s | 1 | 0 | same |
| 8 | Ana: "we hold the grate" | <=4 s | 1 | 0 | `**Secrets**:` and `**World**:` labels in prose |
| 9 | Ben: grapple the intruder | <=4 s | 1 | 0 | "**player_roll**" as text a 4th time |
| end | end the evening | 4.8 s | 1 (chronicler) | 0 | recap written; status ended |

Totals: 16 model calls (table 10, whisper 5, chronicler 1), 7 tool calls (all unpriced), 4 tool
errors, 0 guardrail, cap or park events, 0 silent turns.

### Evening 2 (cloud, returning players seated by ownership, no form)

| # | what | to reply | model calls | tools | notes |
|---|---|---|---|---|---|
| join | both join together | about 4 s | 1 | 0 | one turn; the boot line reads "Previously: Previously, ..." |
| 1 | Ana: Saltgate and the ferry guild | 8 s | 2 | `read lore/saltgate` ok | answered from the lore text |
| 2 | Ben: hurl the intruder (risky) | 4 s | 1 | 0 | no roll, no text-roll either |
| 3 | Ana: talk the stranger down (risky) | interim 8 s, outcome 4 s after the answer | 2 | `player_roll` (charm, for Wren) | held, answered by the app (4, miss), resumed |
| end | end | 4.4 s | 1 (chronicler) | 0 | recap v2 |

Totals: 7 model calls, 1 tool call. No WARN/ERROR in `serve.log` except the startup
development-secret line.

## 4. The checks

| | check | result | evidence |
|---|---|---|---|
| a | table silent until a player speaks; chronicler opens | **PASS** | Evening 1: the table's boot step has no entries; pos 921 is the chronicler's `reply` ("Welcome to Rerun Check ...") and is the first feed item (`narration`). Evening 2 pos 1054 likewise ("Welcome back ...") |
| b | two joins close together, one narrator turn | **PASS** | Joins at 922 and 925 (evening 1) and 1055 and 1058 (evening 2): one table step each (`processed` both), one narration (933, 1066) |
| c | listener hears through a binding; recap reflects what was said | **PASS** | The chronicler's ledger now holds the table's lines and replies as bound messages (pos 934, 941, ... 1088, 1089 `to` the chronicler; its `processed` list at epoch 2 holds 9 of them). Recap 1 names the door, the ribs, the lock, the wrench, the intruder, the barricaded grate: all said. It drops the Saltgate question and the whisper but invents no outcome. Recap 2 carries evening 1 and adds the hurled intruder and the stranger's lunge. The previous run's D5 is fixed |
| d | `remember`/`recall`/`forget` exist; notes at the right scope; `secrets` never in a player-facing body | **PASS (routes), the narrator did not use them** | The table's tool list: `remember`, `forget`, `recall` present. The narrator never called them in either evening, so no narrator-written note exists (notes: `title`, `recap` v2 partition/all, my `secrets` partition/narrator). Player token on `/m/memory/...` (partition, notes, session): 403 "no role of yours is granted memory.read". Both players, 20+ routes (feed, campaign, characters, lore, lore search, artifacts list/get/versions/search, whisper): `canarywarden` appears only as the echoed query; `secrets` only as the model's own `**Secrets**:` label (pos 973, 1016), not the note. The model did put "the bell is hollow" into public narration (pos 1066 "a bell chimes, hollow"), using its secret as fiction, not quoting the note |
| e | sheet per character, owner writes, other refused, `gm_lore` hidden | **PASS** | `items?partition=rerun-check` as operator: `sheet/wren` owner `u_1c79...`, `sheet/tamsin` owner `u_066e...`, `created_by` p2/p3. Ana `PATCH wren {"luck":3}` 200 v2; Ben `PATCH` 403 on the flavor route ("only the character's player or the gm") and on the module route ("you may not write sheet/wren"); Ben `GET` 200. For both players `gm_lore/truth` get and versions 404, `items?kind=gm_lore` empty, `search?q=CANARYWARDEN` zero results, the lore listing shows `saltgate` only |
| f | identical writes store nothing | **PASS** | Ana's identical luck patch (flavor and module routes): v2 stays, history 1, 2 for one change. Operator `PUT secrets` again: `unchanged: true`, v1. `PUT lore/saltgate` identical: still v1. `recap` v2 for two real changes. `sheet/tamsin` stayed v1 |
| g | the meter | **PASS** | `/costs`: session `meter` (cost_micros, model_calls, steps, tokens, tool_calls, unpriced_calls), per-agent `meter` and `subtree`, `caps` `cost_micros` with notify thresholds at 1.6M/1.9M/2.0M/2.2M, `budget_micros` 2,000,000, mode normal. Nothing parked on a cap |
| h | a player's ledger read | **PASS (by refusal)** | Player `GET /v2/sessions/{id}/ledger` 403 ("scope admin:read required"), `/logs` 403 ("an operator's read (sessions:read_all)"). The flavor feed holds only narration, say, roll, roll_request, joined. A player can read `/costs` (200, members route): money and token counts, no content |
| i | roll request only to the addressed player | **PASS** | Evening 2 pos 1092: Ana's feed "Wren, roll 2d6+1 - Charm +1: persuade the stranger..." (`mine: true`, stat, modifier); Ben's feed "Waiting for Wren to roll 2d6." with no stat or reason. The answer card `source: app`, `call_answered by` Ana, `posted_by` rpg-house |
| j | the narrator speaks every turn a player addressed the table | **PASS** | 0 turns without a visible reply out of 13 (10 table lines, 1 whisper, 3 in evening 2 incl. joins). Caveat: 4 replies carry a leaked "**player_roll**" text block in place of a call, and 5 end in `<ask>`/`<secret>` tags |
| k | rolls only after a risky action, of that player | **PASS where asked** | The one `player_roll` (pos 1092) followed Wren's own risky line and was addressed to Wren. No roll on joins or questions. The whisper agent rolled 4 secret `roll`s for a memory question (not requests; two used `2d6+lore` and `2d6+awareness` and errored). But 4 other risky actions got no real call (new defect N1) |
| l | no `read` of a note name, no retried `recall` | **PASS (not exercised)** | Reads: `lore/saltgate` (ok) and `"sheet/wren v1"` twice (malformed ref, not a note; the error says what to pass). No `recall` calls at all, so no retry |

## 5. D1 to D8

| # | now | evidence |
|---|---|---|
| D1 prose beside a tool call dropped | **fixed** | Evening 2, Wren's risky line: one model response held both prose and `player_roll`; ledger pos 1087 is an `outbox reply` with `interim: true`, shown on both players' feeds as a narration before the roll request (pos 1092); after the answer the model spoke again (pos 1100). In evening 1 the text beside tool calls was empty ("\n\n"), so nothing to deliver there |
| D2 rolls on joins, of non-actors | **fixed** | Both joins (evenings 1 and 2): 0 tool calls. The only `player_roll` followed a risky action of the addressee |
| D3 `read` of note names; failing recall | **fixed (partly unexercised)** | No `read` of a note name in either evening; notes (`secrets`) reached the narrator in context (it used the bell). The new `read` and `recall` messages were not triggered live |
| D4 secrets leak through the narrator | **still there, lesser** | No note text or `gm_lore` quoted to players (checks d, e). But the model prints `**Secrets**:` and `**World**:` labels and a `<secret>` block (pos 749-equivalent whisper reply, 996) in player-visible text, and uses the secret bell as public fiction |
| D5 chronicler hears the table | **fixed** | Check c: bound copies of lines and replies are in the chronicler's ledger |
| D6 non-text artifact content | **fixed** | `PUT lore/numtest` with `12345` and `{"a":1}` both 400 `req.invalid.artifact_content` "lore takes text ... send content as a string". (Route only; the narrator never wrote an artifact) |
| D7 member session read leaks | **fixed** | Player `GET /v2/sessions/{id}`: 4 KB, no `instructions`, `params`, `grants`, `gm_lore` or `secrets`; no park or retry cause text. Per-agent `status` is present (closed) and participants, roles and `me` are intact |
| D8 stale timeout wake | **fixed** | Evening 2: the `call_timeout` wake for the answered roll (pos 1091) was delivered at 20:06:18, its 5-minute expiry, and processed at pos 1113 in a step with no model call (`model_calls` stays 6, cost unchanged; a plain empty step). Evening 1 had no held calls |

The previous report's other defects: harm still not patched on an injury (claimed in prose, `sheet/tamsin` v1, harm 0); lore still not written by the narrator; leaked tags (`<ask>`, `<secret>`) still there; "Previously: Previously," in the evening-2 boot line still there; no model outage test.

## 6. New defects

- **N1 (blocks rolls on cloud qwen):** in 4 of 5 risky actions, the table narrator wrote the
  tool call as prose ("**player_roll** / Call: `player_roll` with stat "tough", reason ...")
  and the reply, with that text, went to the players. Evening 1, session `852f742f`, ledger
  pos 947 (Tamsin's door), 1002 (lock), 1009, 1032; each is a single response with no
  `function_call` entry. Only pos 1084-1100 in evening 2 produced a real call. The reply text
  appears on the feed to players. The platform could detect this shape (as with `<ask>`) or the
  prompt could show a call example; today the roll is simply not asked.
- **N2: the narrator reports state changes it did not make.** Pos 954: "Tamsin's sheet is
  updated with harm 2", but no `artifact_patch` ran (sheet v1, harm 0 at the end). Similarly
  `**World**:` and `**Secrets**:` lines in replies (973, 1016) with no `remember`.
- **N3: the whisper agent's secret `roll` takes stat names** (`2d6+lore`, `2d6+awareness`) and
  `read` takes `"sheet/wren v1"`; each errors twice before the model corrects the roll. No
  harm done, 4 wasted model calls of 5.
- **N4 (minor): memory delete is silent about scope.** `DELETE .../partition/notes/secrets`
  without `&scope=...&owner=narrator` answers 200 `deleted: true` for `partition/all` and
  removes nothing, because the note's identity includes the owner. And an operator PUT of an
  undeclared key (`secrets` at `partition/all`) is accepted.
- **N5 (observation):** a player reads `/v2/sessions/{id}/costs` (spend in micro-dollars and
  tokens). Declared as a members route; flag only if it should be operator-only.

## 7. Narrator quotes (verbatim, player-visible)

Best (evening 2, pos 1100, after Wren's missed roll):
> The stranger's blade swings low, a flash of steel aimed at Wren's ribs. Their plea dies in
> their throat as the figure's grip tightens on the hilt--*too late*. Tamsin lunges, wrench raised,
> but the stranger twists, ducking her strike and driving his shoulder into Wren's chest.

Typical (evening 1, pos 954):
> The stairs give way with a thunderous crash, splintering beneath Tamsin as she tumbles into the
> darkness. When the dust settles, her breath comes in ragged gasps--two ribs cracked, blood
> seeping through her tunic.

Worst (evening 1, pos 1032; tool call as prose):
> **player_roll**
> Call: `player_roll` with stat "tough", reason "grapple the intruder and slam him against the wall", for "Tamsin"

## 8. Cost

Cloud qwen: evening 1 $0.006099 (table $0.003598, whisper $0.002142, chronicler $0.000359),
evening 2 $0.002370 (table $0.002133, chronicler $0.000237). Total $0.0085, against the $0.40
cap (read from each session's `/costs`). No local model evening (skipped as instructed).

## 9. State left behind

- Node running, pid 28988 (`~/.arbor/play/serve.pid`), `http://127.0.0.1:8787`, cloud default;
  `rpg-pbta` settings unchanged (version 5, revision 8).
- Kept: `serve.log.prev2`, campaign `rerun-check` with two ended evenings, my seeded
  `lore/saltgate`, `gm_lore/truth`, the `secrets` note, Ana's `luck: 3` patch. Test files for
  `lore/numtest` and `lore/objtest` were refused, so they do not exist.
- The scratch state file with the player tokens was deleted. The two player accounts remain.
