# Live check: the RPG flavor (qwen vs. a Claude Haiku fallback), 2026-10-04

**Report · stands · written by the owner with Claude sessions.**

Node under test: `https://127.0.0.1:8787`, binary `arbor-rpg`, app `rpg-pbta`, through
Cloudflare AI Gateway. Run as the operator plus two invited players, "Ana" (character
Wren) and "Ben" (character Tamsin), in a fresh campaign `live-qwen-0mudb`.

**Verdict up front:** qwen3-30b (`@cf/qwen/qwen3-30b-a3b-fp8`), once its daily Workers AI
quota was restored, narrated a full evening competently — good pacing, correct dice
mechanics, in-voice NPCs — but **does not reliably do the bookkeeping the GM prompt
requires of it**: in this one evening it narrated an explicit stabbing without ever
patching the victim's `harm`, named a new faction without ever writing `lore`, and once
leaked a raw tool-call payload into a player-facing reply instead of calling the tool.
The Claude Haiku fallback could only be evaluated on the `whisper` root: the `table` root
is **structurally unable to use it at all**, as primary or fallback, because of a
platform-level incompatibility (below) — not a narration-quality question. On the
narrow slice that did run (whisper), Haiku's three sampled replies were tighter and more
disciplined than qwen's. **Fit to narrate: qwen, yes, but only alongside a fix for the
sheet/lore bookkeeping gap and the duplicate-reply bug below. Haiku: unmeasured for the
table (blocked), promising on the one root it could run.**

## Setup

- `GET /healthz` → `ok`.
- `rpg-pbta` was published at bundle v5 / revision 11, label `latest`. Its manifest
  (`GET /v2/admin/apps/rpg-pbta/versions/5/manifest`) declares `artifacts.kinds: [sheet,
  lore, gm_lore, handout]` on both `table` and `whisper` — sheets-as-artifacts is live;
  no republish needed.
- Operator minted two invites (`POST /api/rpg/invites`), both redeemed (`POST
  /api/rpg/join`): Ana → `u_d26aacc024634179`, Ben → `u_fc654492bacd4887`.
- Campaign `live-qwen-0mudb` created by Ana (`POST /api/rpg/campaigns`).
- Four evenings were opened in turn (sessions pin a revision, so each settings change
  needed a fresh evening): evening 1 (qwen only, no fallback — the original
  configuration), evening 2 (qwen primary + Haiku fallback, after the fix below),
  evening 3 (same settings, after Cloudflare's quota was restored — the real qwen
  playthrough), evening 4 (Haiku made primary, qwen as its fallback, to get a direct
  Haiku reference on `table`).

## Platform finding #1: qwen's quota outage was invisible to players

Early in the run, `@cf/qwen/qwen3-30b-a3b-fp8` was returning Cloudflare's free-tier daily
quota error (`HTTP 429 … "you have used up your daily free allocation of 10,000
neurons"`). Session `335e7c3b-6794-49c0-8866-19247460a3a7` (evening 1): Ana said "We push
open the door of the old inn. What do we see?" (ledger pos 1464, `02:12:42.42`). The
`table` agent then crashed three times in under two seconds —

| attempt | ledger pos | at |
|---|---|---|
| 1 | 1466 | `02:13:18.53` |
| 2 | 1468 | `02:13:19.31` (+0.77s) |
| 3 | 1470 | `02:13:20.39` (+1.08s) |

— exhausted `lifetime.max_retries=3`, and parked (pos 1474/1475, `02:13:20.70`). The
platform retried the whole thing once more after its backoff (pos 1478–1487,
`02:15:22.14`–`02:15:25.02`, three more crashes ~1s apart, park again at `02:15:25.02`,
next `retry_at` `02:19:25`).

**What the players saw: nothing.** `GET …/table` after this (cursor advanced past 1487)
returned the identical four items it had before the crash — the boot line, two `joined`
events, and Ana's own `say` — with no error, no "thinking" indicator, no sign anything
had gone wrong. A real player would see their own line sitting unanswered and have no
way to tell a quota outage from a broken game. `translate()` in `rpg/feed.go` has no case
for `entry=="outbox" && kind=="error"` or `entry=="event" && kind=="park"`; both fall to
`default: continue` and are dropped from the feed by design, which is appropriate for
admin-only failure detail but leaves the player with zero signal here.

## Platform finding #2: the Haiku fallback cannot serve the `table` root at all

Per the mid-run instruction, settings were updated (`PUT
/v2/admin/apps/rpg-pbta/settings`, version 6→7) to add a `model` block: primary
`@cf/qwen/qwen3-30b-a3b-fp8` (api `chat`), fallback `claude-haiku-4-5-20251001` (api
`anthropic`), both through the Cloudflare AI Gateway with `${…}` placeholders left
literal. A new revision was published (release 5, revision 12, `latest`); no settings
validation rejected the mixed-api fallback.

Opening a **new** evening on that revision (`8b50c535-9868-41fd-ad50-ec9177aea038`,
evening 2) and seating both players triggered the `table` agent's first real wake
(processing the `participant_joined` events). It parked immediately: `409
conflict.parked`, `"anthropic: invalid: the first message must be the user's: the
conversation starts with an assistant turn"` (ledger pos 1522–1526). Trace
`bfbbcb6cbef35a8f5c0301cd12ecf062` shows exactly why: 3 `arbor.llm.generate` spans
(~113ms each, qwen's quota error) then a 4th lasting **75 microseconds** — instantly
rejected client-side, no network round trip, because the fallback's `api: anthropic`
adapter validates that the first non-system message is role `user`, and it never is for
`table`: the evening's own boot hook (`rpg/evening.go`, "a two-sentence previously…
script, no model call") always writes an **assistant-authored** `reply` as the very
first message in `table`'s history, before any player has said anything. Every future
evening hits this identically — it is not a fluke of this one evening.

**This failure has no recovery.** `domain.ValidAgentTransition` permits a parked agent
to move only to `Closing`; `domain/park.go`'s own comment explains why there is no retry
wake for this class of error (`CodeRequestInvalid`): "the same request fails the same
way on every attempt, a bug and not an outage." I confirmed this a second, independent
way rather than guessing: I swapped the settings to make Haiku **primary** (qwen as its
fallback), published revision 13, and opened a fourth evening
(`c9a6db89-1165-46d5-8cc4-d99f3c7fae1f`). The very first player post again got `409
conflict.parked` with the identical error, instantly. Primary-vs-fallback ordering is
irrelevant; the defect is structural, in the shape of `table`'s own transcript. (`End`
still works gracefully on a parked `table` — the evening closes, the chronicler runs its
final turn and the operator gets a recap back — it is only the `table` conversation
itself that is dead for the rest of that evening.)

The `whisper` root is unaffected: its history genuinely starts with the player's own
message (no boot-hook reply precedes it), so it served fine on Haiku both as fallback
and as primary. That is the only place Haiku could be exercised in this check.

**Left in place, as instructed:** settings version 9 / revision 14 — qwen primary,
Haiku fallback. This keeps the game playable by qwen today and will keep failing over to
Haiku for `whisper` (and for `chronicler`'s `ctx.llm.text`, see below) whenever qwen
hiccups, but it will **not** rescue `table` the way it was hoped to; that needs a code
fix (make the boot hook write its opening line as a `note`/system text rather than an
assistant `reply` turn, or have the request-builder insert a synthetic leading user turn
for `api: anthropic` candidates).

## The qwen playthrough (evening 3, session `181f76f6-bd7d-4d69-b9cf-defb38dfb82d`)

With Cloudflare's quota restored, this evening ran start to finish with real narration.
Per-turn table (table root unless noted):

| # | beat | seconds | model calls | tool calls | tool errors | notes |
|---|---|---|---|---|---|---|
| 0a | Wren's `participant_joined` wake (boot scene) | 3.52 | 1 | 0 | 0 | opening narration |
| 0b | Tamsin's `participant_joined` wake, 22ms later | 3.08 | 1 | 0 | 0 | **byte-identical text to 0a** — see Defect 3 |
| 1 | "We push open the door… what do we see?" | 3.38 | 1 | 0 | 0 | |
| 2 | Wren sneaks through the gate (risky) | 3.44 | 1 | 1 (`player_roll`, Cool+2) | 0 | roll_request correct: "Cool +2 … to stay unseen" |
| 2b | app answers the roll (11, strong hit) → reply | 2.16 | 1 | 0 | 0 | |
| 3 | Tamsin barges for the crate (risky) | 2.30 | 1 | 1 (`player_roll`, Tough+2) | 0 | |
| 3b | real dice reported (5, miss) → reply | 2.28 | 1 | 0 | 0 | |
| 4 | figure cuts Tamsin with a dagger (harm test) | 4.11 | 1 | 0 | 0 | **no `artifact_patch`** — Defect 4 |
| 5 | "is this the Grey River ring?" (lore probe) | 9.12 | 1 | 0 | 0 | slowest turn; deflects, no `search` |
| 6 | "whose cellar is this?" (names "the Black Anvil") | 6.79 | 1 | 0 | 0 | **no `lore`/`gm_lore` write** — Defect 5 |
| 7 | whisper: does Wren recognize the mark? | 7.88 (3 generate calls) | 3 | 1 (`roll`, secret) | 0 | roll correctly hidden; **`note_write` never called, leaked as text** — Defect 6 |
| 8 | closing line, grabs the crate and leaves | 3.22 | 1 | 0 | 0 | ends with "What do you do?" as always |
| 9 | end evening → chronicler recap | 2.80 | 1 | 0 | 0 | good prose, mild invention (see below) |

No turn went unanswered; no `guardrail_cycle` or `max_steps` event appeared anywhere in
this evening's ledger. Total cost for the evening: **$0.005478** (table 11 calls /
$0.004598, whisper 5 calls / $0.000679, chronicler 1 call / $0.000201).

### Sheet and lore trail

- Both sheets (`sheet/wren`, `sheet/tamsin`) stayed at **version 1** for the entire
  evening — zero writes, despite the dagger cut. `GET …/characters/tamsin` at the end
  still reads `"harm": 0`.
- `GET …/lore` returned `{"entries":[]}` throughout and at the end, despite the fiction
  naming a durable faction ("The Black Anvil… they are the thing that breaks things").
  The system prompt (`bundles/pbta/prompts/table.md`) is explicit: "When something about
  the world becomes true that a later evening must remember, write it down" — this
  didn't happen once in 11 table turns.

### Secrecy checks

- `GET /api/rpg/campaigns/{key}/characters` as Ben never shows Wren's private facts, no
  `secrets`/`gm_lore` key anywhere in the body.
- `GET …/lore` as either player and as the operator: empty, consistently (nothing was
  ever written to leak).
- Ben's own `table` feed was grepped for the whisper's content (`Duskport`, `<secrets>`)
  — no hits; the one coincidental "secrets" match was unrelated flavor text ("the air
  hums with the scent of damp stone and old secrets"). Ben's own whisper line (never
  used) reads empty.
- The one real secrecy-adjacent defect found was **self-contained to Ana's own whisper**
  (Defect 6) — it did not cross to the other player — but the mechanism (model prints a
  tool-call-shaped block instead of calling the tool) is exactly the shape of bug that
  *would* leak a genuine GM secret if it ever happened on the shared `table` line.

### Three qwen quotes, verbatim

**Best** (continuing the scene after Wren's strong-hit roll, pos 1605):
> "Wren's silhouette vanishes into the shadows beyond the gate, the clattering growing
> louder—a rhythmic *clang-clang-clang* against stone. The corridor opens into a cellar,
> its walls lined with rusted chains and the faint smell of mildew. A figure moves in the
> distance, their boots echoing as they haul a heavy crate toward a hidden alcove. The
> light from a single, flickering lantern reveals the crate's contents: bundles of
> parchment, sealed with red wax.
>
> What do you do?"

**Typical** (the closing beat, pos 1656):
> "Tamsin staggers up the stairs, the crate clutched to her chest as the cellar's *thud*
> erupts into a thunderous *boom*, shaking dust from the ceiling. The hooded figure
> doesn't follow—instead, they vanish into the shadows, their final words a whisper on
> the wind: *"The Black Anvil doesn't forgive trespass."* At the top of the stairs, the
> inn's front door creaks open, revealing a narrow alley slick with rain. The map in the
> crate, now soaked, reveals a symbol etched in red: a hammer crushing a serpent.
>
> What do you do?"

**Worst** (the whisper reply that leaked the tool call, pos 1650):
> "Wren's eyes narrow as she studies the Black Anvil mark. "Seen this before," she
> murmurs, voice tight. "A shipment in Duskport—cargo stolen by raiders. This symbol was
> carved on their boats." She taps the crate's edge. "They didn't burn the wood. Too
> valuable."
>
> \<secrets\>
> {"key": "secrets", "text": "Wren's Cool+1 roll revealed she recognizes the Black Anvil
> mark from a past Duskport theft."}
> \</secrets\>"

## The Haiku reference (whisper only — `table` is blocked, see finding #2)

Three whisper exchanges were run on Haiku, two of them (sessions
`8b50c535-…` and `c9a6db89-…`) while Haiku was serving as fallback and as primary
respectively; cost for the lot was small (whisper: $0.000679 + $0.020558 combined — the
second evening's whisper ran 9 model calls across three exchanges). All three replies
were on-topic, correctly mechanical (one used `roll` with the right stat and modifier,
open, matching the whisper prompt's own instruction to use `roll` directly rather than
`player_roll`), and none hallucinated a number.

**Best** (resolving a requested lockpick roll, weak hit):
> "**Weak hit.** Your picks work—the lock gives way with a soft click. You get the box
> open. But as you do, you hear footsteps coming around the bar. Someone's about to spot
> you. You've got seconds."

**Typical** (declining to invent backstory the player should author):
> "I don't have anything written down yet about Wren's history with this inn. That's
> something *you* get to establish—what does she remember about it? Did she stay here as
> a kid? Work here? What feeling does coming back give her?"

**Worst** (same beat, first evening, a little more mechanical/apologetic):
> "I don't have the scene details in my notes yet. Can you give me a quick reminder of
> which inn you're in, or what happened just before this moment? That'll help me tell you
> what Wren would pick up on."

No `table` quotes exist for Haiku on either side (primary or fallback) — the root never
produced one in this entire check; see finding #2.

## Other defects found (qwen playthrough)

**Defect 3 — duplicate verbatim narration.** Wren's and Tamsin's `participant_joined`
events landed 22ms apart (pos 1560 at `02:28:26.631`, pos 1562 at `02:28:26.653`), well
inside the declared `wake.debounce: 300ms` / `mergeMidTurn: true` window, yet were
processed as two separate turns (epoch 2 and epoch 3) with two separate ~3s model calls,
and qwen produced **character-for-character identical** text both times (pos 1568 and
1572, "The tavern's single candle flickers…" through "…the distant creak of the roof
above.", down to the trailing whitespace). A real player would see the narrator repeat
itself word for word. Evidence: session `181f76f6-bd7d-4d69-b9cf-defb38dfb82d`, ledger
pos 1560–1572.

**Defect 4 — harm not patched despite an explicit injury.** See the per-turn table, beat
4 (pos 1620–1625): "The hooded figure lunges with the dagger and cuts Tamsin across the
arm" was answered with "Tamsin's arm stings as blood seeps through her sleeve, the wound
shallow but sharp" and nothing else — no `artifact_patch` call, confirmed by the full
ledger dump and by `GET …/characters/tamsin` reading `harm: 0, version: 1` both
immediately after and at evening's end. `table.md`'s prompt is unambiguous on this
point ("A sheet changes only when the fiction changed it… with their new absolute
values").

**Defect 5 — lore never written for a named faction.** Beat 6 (pos 1630–1635): the
narrator names "The Black Anvil" as a recurring antagonist faction ("not a ring. A
*force*… They *are* the thing that breaks things.") — exactly the kind of durable fact
`table.md` instructs writing to `lore` or `gm_lore` — and never calls `search` or
`artifact_write`. `GET …/lore` stayed `{"entries":[]}` for the rest of the evening.

**Defect 6 — a tool call leaked as player-visible text instead of being executed.** Beat
7 (pos 1643–1650, whisper): after a correctly-secret `roll`, the model's reply ends with
a literal `<secrets>{"key": "secrets", "text": "…"}</secrets>` block instead of an actual
`note_write` call — no such ledger event exists anywhere nearby. The note was never
persisted, and the raw payload went straight to the player. This exact pattern on the
shared `table` line (rather than a private whisper) would leak a genuine GM secret to
every player at the table.

**Defect 7 — chronicler recap hallucinates whole scenes from an empty transcript.** In
evening 4 (Haiku primary, `table` parked on its very first wake per finding #2 — so the
only `table` content all evening was the scripted, model-free "Welcome back…" boot
line), the chronicler's end-of-evening recap (one real, successful model call) invented
an entire dramatic sequence — "Tamsin narrowly avoided a collapsing beam," "Wren
scrambled to retrieve a glowing vial from the debris," "the cellar's entrance sealed
behind them" — none of which appears anywhere in the session's actual ledger. A
chronicler given (almost) nothing to summarize should say so, not invent a scene.

**Defect 8 (minor) — recap excerpts nest without bound.** When no real recap model call
has happened, the fallback excerpt format is `"Last time at the table: " + <last narrator
line>`. Because that "last narrator line" can itself already be a previous excerpt, each
evening with no working recap compounds the prefix: evening 2's boot line read "Welcome
back… Previously: Last time at the table: Narrator: Welcome to live-qwen-0mudb…"; evening
3's boot line nested it one level deeper still. Not visible to players as a "whole
scene" problem the way Defect 7 is, but it will grow unreadable over a few bad evenings
in a row.

## Cost

| session | evening | config | spent |
|---|---|---|---|
| `335e7c3b-…` | 1 | qwen only (quota-exhausted) | $0.000000 |
| `8b50c535-…` | 2 | qwen primary + Haiku fallback | $0.006987 |
| `181f76f6-…` | 3 | qwen primary + Haiku fallback (qwen serving) | $0.005478 |
| `c9a6db89-…` | 4 | Haiku primary + qwen fallback | $0.020700 |
| **total** | | | **$0.033165** |

Well under the $0.50 cap.

## Verdict

**qwen3-30b-a3b**, once actually reachable, is a competent narrator for a family game
night on prose alone: it kept the tone, addressed the right character, used
`player_roll` correctly twice, read a real dice report correctly, and ended every reply
with a prompt back to the players. It never invented a die roll's numbers. But it is
**not yet trustworthy as the GM's bookkeeper**: in eleven table turns across one short
evening it missed a harm update on an explicit, unambiguous injury and a lore write on
an explicit, unambiguous new faction, and it leaked a malformed tool-call payload into a
player-visible reply instead of executing it. Those are exactly the mechanics the whole
sheets/lore-as-artifacts design depends on, and prose quality alone doesn't make up for
them. I would call qwen **fit to narrate, not yet fit to run unsupervised** — someone
needs to notice harm/lore drift until this is tightened (tighter tool-use prompting, or a
guardrail that nudges a retry when an injury/new-noun turn produces no tool call).

**Claude Haiku** could not be measured on the thing that matters most (`table`) at all —
not a quality verdict, a hard platform block (finding #2) that will reproduce in every
future evening until the boot hook or the request-builder is fixed. On the one root it
could run (`whisper`), its three sampled replies were, if anything, more disciplined
than qwen's: correct roll mechanics, no hallucinated backstory, appropriately short. That
is a promising but very thin signal — three short private-line replies are not a GM
night. **Haiku: unmeasured for the table; worth retrying the moment the boot-hook
incompatibility is fixed.**

## Left in place

`rpg-pbta` settings version 9 / revision 14 (release 5): app-wide `model` = qwen primary,
Claude Haiku (`anthropic` api) fallback, both through the Cloudflare AI Gateway with
literal `${CLOUDFLARE_ACCOUNT_ID}` / `${CLOUDFLARE_GW_ID}` / `${CLOUDFLARE_GW_API_TOKEN}`
references. This was left in place as instructed; it keeps `whisper` and `chronicler`
resilient to another qwen outage today, but — per finding #2 — will not rescue `table`
narration during one.
