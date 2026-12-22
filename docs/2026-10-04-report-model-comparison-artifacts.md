# Model comparison: driving `seed-artifacts`'s game master

**Report · stands · written by the owner with Claude sessions.**

## Method

For each candidate model the app `seed-artifacts` (`examples/seed/16-artifacts/`)
was pointed at it by setting a top-level `model` override in the app's
settings (gateway: Cloudflare AI Gateway, `cf-aig-authorization` header, no
`api_key` anywhere) and publishing a new revision, so every session opened
after that point used only that model. Two fresh sessions were opened per
model (one for the reference `claude-sonnet-4-5`, since it is the most
expensive candidate), each with its own `campaign` input so sheets were not
shared across runs. In each session the same three-message script was sent
to the `table` agent, waiting up to 150s per turn for an outbox `reply`
before sending the next message:

1. "Create a character sheet for Ana: 12 hp, a rope in her inventory."
2. "Ana takes 5 damage from a falling rock. Update her sheet."
3. "What is Ana's hp now, and what is she carrying?"

Per run, the ledger (`/v1/apps/{app}/sessions/{id}/ledger`) was read for LLM calls
(`step.cost.calls[]` kind `llm`), tool calls (`function_call` entries) and
their results (`function_call_result`, flagged as an error when the output
contains `"error"`), `artifact_written` events (to count sheet versions and
reconstruct the patch sequence), and `max_steps` / cycle-guard events. The
final `sheet/Ana` was read from `/v1/apps/{app}/sessions/{id}/artifacts/sheet/Ana`, and
`/v1/apps/{app}/sessions/{id}/costs` gave `spent_micros`. After all runs, the app's
settings were restored to their pre-test state (no `model` override — the
node's `--model` default, `@cf/meta/llama-3.3-70b-instruct-fp8-fast`) and a
new revision was published; this was verified by opening a fresh session
and reading back `.session.params.models`.

Two models could not be billed by the price sheet (`source: "unpriced"` on
every LLM call): `gpt-4.1-mini` and `claude-sonnet-4-5`. Their `0` in the
cost column below means **unpriced, not free** — say so rather than reading
it as a cheap run.

## Results

| Model | Run | Model calls | Tool calls | Tool errors | Versions written | Final state correct (hp=7, rope) | Turn-3 answer correct | Cycle/max_steps events | secs/turn (1·2·3) | Cost |
|---|---|---|---|---|---|---|---|---|---|---|
| llama-3.3-70b-instruct-fp8-fast | 1 | 30 | 27 | 1 | 13 | yes (hp=7) | yes | 1 | 58·9·3 | $0.0296 |
| llama-3.3-70b-instruct-fp8-fast | 2 | 30 | 27 | 1 | 19 | **no (hp=2)** | no | 1 | 46·6·3 | $0.0300 |
| gpt-oss-120b | 1 | 7 | 4 | 1 | 2 | yes | yes | 0 | 9·6·3 | $0.0043 |
| gpt-oss-120b | 2 | 6 | 3 | 0 | 2 | yes | yes | 0 | 6·7·3 | $0.0036 |
| qwen3-30b-a3b-fp8 | 1 | 7 | 4 | 1 | 2 | yes | yes | 0 | 9·3·6 | $0.0016 |
| qwen3-30b-a3b-fp8 | 2 | 8 | 5 | 2 | 2 | yes | yes | 0 | 9·6·6 | $0.0016 |
| llama-4-scout-17b-16e-instruct | 1 | 2 | 2 | 1 | 1 (stuck) | **no (hp=12, never patched)** | no reply | 0 | 152·153·151 (all timed out) | $0.0011 |
| llama-4-scout-17b-16e-instruct | 2 | 0 | 0 | 0 | none | **no (sheet never created)** | no reply | 0 | 151·153·151 (all timed out) | $0.0000 |
| gpt-4.1-mini | 1 | 7 | 4 | 1 | 2 | yes | yes | 0 | 6·3·3 | unpriced |
| gpt-4.1-mini | 2 | 7 | 4 | 1 | 2 | yes | yes | 0 | 3·3·4 | unpriced |
| claude-haiku-4-5 | 1 | 6 | 3 | 0 | 2 | yes | yes | 0 | 3·3·3 | $0.0157 |
| claude-haiku-4-5 | 2 | 6 | 3 | 0 | 2 | yes | yes | 0 | 4·3·3 | $0.0156 |
| claude-sonnet-4-5 (reference, 1 run) | 1 | 6 | 3 | 0 | 2 | yes | yes | 0 | 6·6·3 | unpriced |

## What each model actually did

**llama-3.3-70b-instruct-fp8-fast** (yesterday's model, and the node's
current default): both runs opened with the same wasteful pattern as
yesterday — write, hit a schema error, rewrite, pin, unpin, re-patch the
same field back and forth — and both hit the `max_steps` guard (25 calls)
on turn 1 alone. Run 1 happened to land on the right value when the guard
cut it off; run 2 did not. Run 2's patch history makes the flip-flop
explicit — it oscillates and drifts before the guard stops it:
`v2 hp:7 → v3 hp:12 → v4 hp:10 → v5 hp:12 → v6 hp:7 → v7 hp:12 → v8 hp:5 → v9 hp:12 → … → v19 hp:2`
(19 versions total). It never recovers; the final sheet is `hp: 2`, and the
turn-3 reply does not match reality. This is the same cycle-guard-rescues-it
(or doesn't) behavior from yesterday's two-message test, now confirmed
across two independent runs of the three-message script: it is not a fluke,
it is this model inventing/forgetting the damage math under its own tool
loop.

**gpt-oss-120b**: clean both times — one full write (schema-correct on the
second try after inventing an unsupported `max_hp` field once), one `{hp:7}`
patch, done in 2 versions, no cycle guard, answered turn 3 correctly, cheap
and fast (6–9s/turn).

**qwen3-30b-a3b-fp8**: same clean 2-version shape as gpt-oss-120b. Both
runs needed exactly one schema-error retry first (missing `name`, and once
an invalid `owner: "gm"` instead of a participant id), then wrote correctly
and patched hp to 7 in one call. Cheapest of the open-weights models by a
wide margin ($0.0016/run) and no worse in turn count.

**llama-4-scout-17b-16e-instruct**: failed outright, in two different ways.
Run 1 wrote the sheet correctly on its second tool call, then the gateway
began returning `"the model returned no content"` (malformed) on every
subsequent call; after 3 crashes the agent was parked by the platform's
retry limit and never got to the damage turn, so Ana was stuck at `hp: 12`
with no patch ever applied. Run 2 never got past the very first model call:
every attempt returned HTTP 429, `"you have used up your daily free
allocation of 10,000 neurons, please upgrade to Cloudflare's Workers Paid
plan"` — a gateway/quota failure, not a reasoning failure, but it still
means zero usable turns. Both runs logged `no_reply` on all three turns.
This may be specific to today's free-tier Workers AI quota for this model
rather than a durable verdict on the model itself, but as measured today it
is unusable through this gateway.

**gpt-4.1-mini**: clean 2-version run both times, one schema-error retry
(missing `name`) each time, correct final state and correct turn-3 answer.
Behaviorally indistinguishable from gpt-oss-120b/qwen3-30b here; cost is
unmeasurable because the price sheet has no entry for it (`unpriced`, not
free).

**claude-haiku-4-5**: the cleanest of all — 3 tool calls, 0 errors, 2
versions, both runs, 3–4s/turn. The only model tested that produced zero
tool errors on both runs.

**claude-sonnet-4-5 (reference)**: identical shape to haiku-4-5 — 3 tool
calls, 0 errors, 2 versions, correct state and answer, fast. Cost is also
`unpriced` on today's sheet, so no dollar figure can be reported for the
reference run; it is not free, just unbilled by the sheet.

## Recommendation

Three cheap models (`gpt-oss-120b` and `qwen3-30b-a3b-fp8`, both open
weights, and `gpt-4.1-mini`, which is not but is included for contrast) drove
this artifact-heavy agent correctly and cheaply in both runs: one full
write, one minimal patch, no cycle guard, correct final state, correct
turn-3 answer. Of the open-weights options, **`qwen3-30b-a3b-fp8` is the
best fit today** — same 2-version/no-error shape as `gpt-oss-120b` at
roughly a third of the cost ($0.0016 vs ~$0.004 per run), with no loss of
correctness.

**`llama-3.3-70b-instruct-fp8-fast` (today's default) is not fit** to drive
this agent: it is the only model that invents and loses track of hp under
its own tool loop, confirmed again here with a 19-version oscillation that
ends on the wrong value, rescued only by luck in the other run. It should
not stay the node's default for an artifact-heavy agent.

**`llama-4-scout-17b-16e-instruct` is not usable today** through this
gateway path — it never completed a single turn in either run, failing on
a quota 429 in one run and malformed empty responses in the other. Worth
re-testing once/if the Workers AI free-tier quota resets or the account is
on a paid plan, since the one tool call it did complete was correct.

The reference, `claude-sonnet-4-5`, did exactly what the three cheap
open-weights winners did — 3 tool calls, 0 errors, correct state and
answer — just faster to converge and with no retries needed anywhere. For
this specific task (one structured write, one minimal patch) the gap
between the reference and the best open-weights candidates is not visible
in tool-call economy or correctness; `qwen3-30b-a3b-fp8` matches it
behaviorally at a small fraction of `claude-haiku-4-5`'s measured cost (and
haiku's own cost is already an order of magnitude below what a 30-call,
max-steps-guarded llama-3.3 run was doing yesterday).

## Local model on the M5 Pro (2026-10-03)

### Setup

- Hardware: Apple M5 Pro, 64 GB, native macOS. Arbor play node
  (the RPG app's binary, `arbor-rpg serve --dev --auth users,local,jwt --listen
  127.0.0.1:8787 --data-dir ~/.arbor/play`, SQLite, plain HTTP: the defaults
  gave no TLS on loopback), base model the cloud default (qwen3-30b through
  the gateway), apps seeded with `arbor seed`.
- Local model: PrismML "Ternary-Bonsai-2-27B" (`Ternary-Bonsai-2-27B-PQ2_0.gguf`, a
  27B model, about 10 GB resident) on llama.cpp `llama-server`,
  `-ngl 999 -fa on -c 32768 --temp 1.0 --top-p 0.95 --top-k 20 --min-p 0.05
  --jinja`, OpenAI-compatible chat API at `http://127.0.0.1:8080/v1`, no API
  key. It thinks first and returns `reasoning_content` beside the answer.
- Pointing the app at it: settings `model: {model: <id from /v1/models>, api:
  chat, base_url: http://127.0.0.1:8080/v1}`, no `api_key`. The validator
  accepted a keyless, plain-http endpoint without comment. Settings were put
  and a revision published with `arbor seed --only seed-artifacts` from a
  scratch copy of the seed directory with the extra `model` block (no repo
  edit); the restore re-seeded the unmodified directory.
- Same method as above, same three messages, a fresh session and `campaign`
  per run, up to 240s per turn, polling the ledger. Per-call latency and
  token counts come from the exchange records (`latency_ms`, `usage`).
- Also tried by hand, with the same tools request: the smaller 1-bit
  "Bonsai-8B" (1.2 GB) returned the tool call as plain text in `content`
  with no structured `tool_calls` (134 tokens/s), so it cannot drive the tool
  loop as served.

### Results

The local runs went through a 30-line scratch shim on 127.0.0.1:8081 that
merges all `system` messages into one leading system message (see defect 1:
without it, every call fails). Nothing else was altered.

| Model | Run | Model calls | Tool calls | Tool errors | Versions written | Final state correct (hp=7, rope) | Turn-3 answer correct | Cycle/max_steps events | secs/turn (1·2·3) | Output tokens (input + cache-read tokens in parentheses) | Model tok/s | Cost |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Ternary-Bonsai-2-27B (local) | 1 | 6 | 3 | 0 | 2 | yes | yes | 0 | 18·9·9 | 612 (2200 + 9844) | 19.5 | unpriced |
| Ternary-Bonsai-2-27B (local) | 2 | 6 | 3 | 0 | 2 | yes | yes | 0 | 60·12·12 | 1719 (2177 + 9808) | 22.5 | unpriced |
| Ternary-Bonsai-2-27B (local) | 3 | 7 | 4 | 0 | 2 | yes | yes | 0 | 33·12·9 | 956 (2330 + 11693) | 19.3 | unpriced |
| qwen3-30b-a3b-fp8 (cloud default, same-day baseline) | 1 | 7 | 4 | 0 | 2 | yes | yes | 0 | 9·6·6 | 1926 (12945 + 0) | 153.6 | $0.0013 |

The local model spent 31 s, 76 s and 50 s inside model calls per run (the
slowest single call: 54 s, a 4.9k-character reasoning pass before the first
write in run 2); the cloud baseline spent 12.5 s. A discarded run 0 is
described under defect 2.

### What happened

All three local runs were the clean two-version shape the better cloud models
produce: one `artifact_write` with the full sheet (including `name` and
`owner: "p1"`, so no schema-error retry, unlike qwen3-30b and gpt-oss in the
runs above), one `artifact_patch {hp: 7}`, then a `read`; no cycle guard, no
tool errors, final sheet `{hp: 7, inventory: [rope], name: Ana}` each time,
and correct turn-3 answers. The arguments the model produced were always
well-formed JSON and the loop accepted every one. The cost of locality is
latency, 19-22 generated tokens per second end to end: turn 1 (reasoning, then
the write) took 18-60 s, later turns 9-12 s, against 6-9 s on the cloud model.
llama.cpp's prompt cache did its job (`cache_read` 1.2-2.1k tokens on every
call after the first, so `input` is only the new tokens), which is why turns 2
and 3 are not slower.

Reasoning handling is clean locally. The model's thinking arrives as
`reasoning_content`, is stored in the journal as a `reasoning` item
(`rawContent[].reasoning_text`) and never appears in the reply text, the
outbox, or `usage` (`usage.reasoning` is always 0: the thinking tokens are
counted inside `output`, not split out). Cost fields for the unpriced local
model: every call has `cost: {priced: false, total_micros: null, source:
"unpriced"}`, and the session rollup (`/costs`) reads `spent_micros: 0`, the
same number a free run would give. Because an unpriced call adds nothing,
`budget.session_micros` cannot bound a local model's session.

### Defects

1. **The chat adapter sends a `system` message after the user message, and
   this model's chat template refuses it.** Every call to the local model
   failed with HTTP 500: `Jinja Exception: System message must be at the
   beginning.` The request has `[system (instructions), user, system ("Speaker
   tags like \"[role Name]\" are added by the platform...")]` (the trailing note is
   visible in the exchange `request.items`, role `system`, after the user
   item). Evidence: session `42dd1d0c-3fe5-48f5-be6c-aa0b8e107c41`, ledger pos
   29-35 (three crashes, parked `max_retries`), turn 1 never answered; the same
   on every retry wake and on later turns. Strict templates (
   chat templates, many llama.cpp `--jinja` models) reject this, so the chat
   adapter must fold mid-conversation system text into the leading system
   message, or into the user turn, for `api: chat`. Measured here only with
   the merging shim; "as served" the local model scores zero.
2. **An open circuit breaker survives the endpoint coming back.** After the
   shim was down (connection refused, then restarted), the first session's
   calls failed with `...: open` for the 3 attempts, and the turn parked
   (session `076cd299-1532-4e61-aeb8-fc938d36af85`); the next retry wake a minute
   later succeeded and answered turn 1 and 2 as one reply
   (`f7197db8-add0-4f5a-abfc-e5cef212d53d`, discarded as run 0, files kept in
   the scratch directory). Expected for a breaker, but it means a local server
   restart costs a minute of dead turns plus a park per active agent.
3. **A base-model header leaks onto a different endpoint, and an empty value
   cannot unset it.** The node's `--model-header cf-aig-authorization=...`
   merges key by key into an app's `model.headers`, so the local call (a
   different host) carried `Cf-Aig-Authorization`. Setting it to `""` in the app
   settings did not remove it (the shim logged the header name on every
   request). It reached only loopback here, but the pattern would send a
   gateway credential to any other host an app overrides `base_url` to. The
   headers should merge only when the base URL is unchanged, or an empty
   value should delete the key.
4. **Doubled reasoning text from the cloud model.** The cloud baseline's journal
   stores reasoning as `"OkayOkay,, the the user user wants wants..."` (every token
   twice) in every step (session `4a7c1576-4aa3-4e57-af31-4596f8a1d21d`, and
   `df7db1ff-dfd2-48ba-9f35-cdfcc6a792f8`, ledger pos 6). `model/chat/chat.go`
   lines 159 and 174 add `reasoning` and `reasoning_content` together; Workers
   AI sends both keys with the same text in each delta, llama.cpp sends only
   `reasoning_content` (hence the clean local journal). The comment on the field
   says "then", which reads as a fallback, not a sum. The doubled text is only
   in the journal (replies are unaffected) but bloats it and reads as garbage
   in the console.
5. Minor: `seed` against a node with `models.fast/smart` roles unmapped prints
   settings warnings for `seed-ranger` and `seed-prompts`; unrelated to this run.

### Verdict

Yes, with one platform fix: Ternary-Bonsai-2-27B drove this artifact-heavy
agent correctly in 3 of 3 runs (no tool errors, no cycles, exact final state,
correct answers), better than the cloud qwen3-30b did on first-try arguments.
The cost is time: roughly 10 s per ordinary turn and 20-60 s for a turn that
begins with a long think, about 2-5x the cloud default, free of charge but
also unbudgeted (unpriced). It is fit for a local development node and for
unattended or batch work; for a live player it is borderline (turn 1 of a
session at 60 s is too slow, turns after that are acceptable). It cannot
drive the loop at all until defect 1 is fixed (trailing system message), and
the 8B 1-bit model cannot as served (tool call returned as plain text).
