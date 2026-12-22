# `arbor soak`

A soak drives scripted conversations through a running node's API and
reports what happened. It replaces the shell scripts that found about twenty
real bugs in the first two days of live runs: crashed and parked turns,
runaway tool loops, cache-defeating prompt churn, budget surprises. It is a
client command like `arbor seed`: it talks to `--server` with `--token` and
opens no store.

```sh
arbor --server https://127.0.0.1:8787 --token "$TOKEN" soak --app seed-memory
arbor ... soak --app care --root front --params '{"customer_id":"C-1001"}' --sessions 3 --live
arbor ... soak --app care --turns my_turns.txt --stop-micros 200000 --out /tmp/soak1 --live
```

| flag | default | meaning |
|---|---|---|
| `--app` | (required) | the app to open sessions on |
| `--root` | the first exposed | the root the sessions talk to, by its name, opened through the ingress `latest` (`POST /v1/apps/{app}/ingress/latest/sessions`); one the app exposes |
| `--turns` | built-in | one user message per line; blank lines and `#` lines are skipped. The built-in list is a 47-turn customer-care conversation (memory, multi-question research that spawns children, a label, a long paste, recall questions late in the run) suited to `care` and the `seed-*` apps |
| `--sessions` | 1 | sessions driven at once, each through every turn |
| `--max-turns` | 0 (all) | send at most this many turns per session |
| `--stop-micros` | 800000 | stop a session once its `spent_micros` passes this (0 = never) |
| `--budget-micros` | 0 (the app's) | the session budget asked for at create |
| `--params` | none | session params, a JSON object |
| `--out` | `./soak-out/<UTC timestamp>/` | where snapshots and the report go |
| `--live` | off | allow a node whose model is a real provider |
| `--turn-timeout` | 2m | how long one turn may take to reply |
| `--poll` | 500ms | ledger poll interval while waiting |

The token needs `sessions:create`, `sessions:write`, `admin:read` and
`sessions:read_all` (an operator's: the ledger and the session's notes).

## Spending real money must be explicit

Without `--live` the soak refuses (`req.live_required`, exit 2) when it can
tell the model is a paid provider. No route reports a node's own model flags,
so it checks what a client can see:

1. the server: a node that is not on loopback is never assumed free;
2. the app's settings (`GET /v1/admin/apps/{app}/settings`): a model config
   that names a network API (`responses`, `chat`, `anthropic`) on a base URL
   that is not loopback;
3. the first session's pinned params (`GET /v1/apps/{app}/sessions/{id}`): every agent's
   resolved model config with the node's flags merged in. The session is
   created for this check and terminated before any message when it fails.

A local model (Ollama on `localhost`) and any non-network API (the
`scripted` test provider, the echo behavior) pass.

## Live provider checks (`make live`), and when a live run is owed

Two defects of 2026-11-23 were invisible to every unit and contract suite, and only a live run showed them:
- a reply the output limit cut while the model thought ended a turn silently (pull request 696);
- `reasoning: none` was refused on claude-sonnet-5-5 (pull request 698).

So a live check is owed in two places:
- **Before the merge word on any pull request that touches `model/` or `loop/`:** `make live`
  (`scripts/live/provider.sh`). It runs the provider's live checks against the real Anthropic API through the
  gateway:
  - reasoning none on every current model, as the provider shapes it (`TestLiveReasoningNoneIsAnsweredOnEveryModel`);
  - a length cut's re-ask (`TestLiveALengthCutsReAskIsAnswered`, which makes its own cut);
  - the prompt cache written then read (`TestLiveThePromptCacheIsWrittenThenRead`).

  It costs a few cents a run (about $0.02 on 2026-11-23, by the price sheet) and takes about 20 seconds. The pull
  request names the run's result and its cost.
- **After a batch of loop or provider changes, not per pull request:** the full market-day soak, on a throwaway
  node of its own, with its cost reported beside the last run's.

**Mechanics:**
- **Local only.** CI has no key and gets none.
- **Where the credentials come from:** the gateway comes from `ARBOR_LIVE_ANTHROPIC_*`, else from the repository's
  `.env` (from a worktree, the main checkout's), read into the script's process and never printed.
- **Each call prints its cost** (`LIVE cost … micros`), and the script sums them.
- **Spend:** both are under the owner's pre-approval of Anthropic test runs. Report the cost after.
- **A new model release:** run `make live` with the model added to `ARBOR_LIVE_ANTHROPIC_MODELS`. The provider's
  table of how each model turns thinking off (`model/anthropic/family.go`, `thinkingOffBetweenTools`) comes from
  that check's answers.
- **What it doesn't check live:** thinking sent back before a tool call. Neither claude-sonnet-5-5 nor
  claude-opus-5-5 thought before its calls in eight live tries, so a live check would pass without the case
  arising. The unit tests hold it (`TestThinkingBeforeACallWithNoTextIsSent`, `TestThinkingRoundTrip`).

## How it waits for a reply

Each turn posts the message to the session's entry agent
(`POST .../agents/{entry}/messages`, which answers the message's `seq`, its
ledger position) and polls `GET /v1/apps/{app}/sessions/{id}/ledger?after=<seq>` until
the entry agent's next `outbox`/`reply` row appears. A `park` event for the
entry agent ends the wait (the session stops), as does `--turn-timeout` (two
unanswered turns in a row stop the session). Latency is post to reply as the
client sees it. After each turn the soak reads `GET /v1/apps/{app}/sessions/{id}/costs`
and stops the session once `spent_micros` passes `--stop-micros`. Ctrl-C
stops sending; the snapshots and the report are still written.

Polling the ledger rather than tailing the agent's SSE (as `arbor session
chat` does) keeps the driver simple and sees the same rows the report is
computed from, events included.

## What lands in `--out`

```
report.md              the full report
report.json            the same, machine-readable
<session>/session.json GET /v1/apps/{app}/sessions/{id}
<session>/ledger.json  the whole ledger, every page merged
<session>/costs.json   GET /v1/apps/{app}/sessions/{id}/costs
<session>/memory.json  GET /v1/apps/{app}/m/memory/notes?session={id} (empty when the app uses no memory module)
<session>/turns.json   the driver's own record: text, seq, latency, outcome, reply, spend after
<session>/exchanges/   every model exchange of the entry agent, by ref
```

Every `api_key` value is redacted before anything is written (session params
pin each agent's resolved model config, key included).

## The report

Per session:

- turns, replies, total spend (and budget), reply latency p50 and max, why
  the session stopped early if it did;
- a per-turn table: outcome, latency, cost, spend after, model calls (all
  agents, and the entry agent's), tool calls, steps. A turn owns every ledger
  row from its user message up to the next one, across every agent, so a
  spawned child's calls count toward the turn that spawned it;
- ledger event counts by kind (`turn_crashed`, `park`, `guardrail_*`,
  `approval_*`, `memory_write`, `note_write`, `budget_*`, `spawn`,
  `context_compacted`, ...) and message counts by kind;
- the entry agent's exchanges: request bytes, items bytes, and **prefix
  stability**: how many leading bytes of `request.items` the call shares with
  the previous call of the same purpose, over the previous call's size. An
  append-only history scores just under 1; a rewrite (compaction, a reordered
  history) scores low and counts as a break (< 0.9). The instructions are
  compared too. The largest exchange is named.

**Findings** are flagged automatically:

| kind | when |
|---|---|
| `turn_crashed`, `park`, `cap_reached`, `budget_denied`, `guardrail_halt`, `guardrail_cycle`, `max_steps`, `model_failure`, `stalled` | any such ledger event |
| `no_reply`, `parked` | a turn went unanswered |
| `slow_reply` | a reply took more than 60s |
| `many_llm_calls` | a turn made more than 10 model calls |
| `cost_outlier` | a turn cost more than 3× the median turn (with at least three costed turns) |
| `instructions_changed` | the entry agent's instructions changed between consecutive calls of the same purpose, so every cached prefix is lost |

The summary on stdout repeats the headline numbers and the findings.

## Load

`arbor soak --load` measures a node instead of analyzing a conversation:
many sessions at once, each through a fixed number of turns, reported as
throughput and latency. It uses the soak's flags and guard (a node off
loopback or an app on a real model needs `--live`), snapshots no session,
and adds its own:

```sh
arbor --server http://127.0.0.1:9100 --token "$TOKEN" soak --load --app load-desk \
  --sessions 50 --max-turns 20 --followers 10 --turns turns.txt --out /tmp/load1 \
  --servers http://127.0.0.1:9101 --label "two nodes, 50 sessions" --note "store: Postgres 17 on this machine"
```

| flag | default | meaning |
|---|---|---|
| `--load` | off | the load mode |
| `--sessions` | 1 | sessions opened at once and driven in parallel |
| `--max-turns` | 0 (the turns file's length) | turns per session; the turns are cycled |
| `--followers` | 0 | passive SSE tails on the sessions' roots, one per session in order (wrapping), attached before the drive |
| `--servers` | none | more nodes (base URLs, the same token): session *i* is opened on node *i* mod the count |
| `--label` | none | the run's name in the report |
| `--note` | none | a line of the method (what ran where, what was mocked); repeatable |

The token needs `sessions:create`, `sessions:write`, `sessions:read_all`
and `admin:read` (the metrics route).

**How it runs.** It reads every node's `GET /v1/admin/metrics`, opens every
session at once through the ingress `latest`, and reads the metrics again
once the nodes' turn and step counters stop moving (the sessions' boot
turns). Each session's driver then opens its own SSE tail of the root (`GET
/v1/apps/{app}/sessions/{id}/agents/{entry}/events`) and the followers theirs; then
every driver posts its turns one after another, each after the last one's
reply frame (a `reply` whose stream position is past the post's ledger
position) or `--turn-timeout`. When every driver is done it reads the
metrics until the nodes' turn counters reach the replies it saw, then reads
the followed sessions' ledgers to match each frame to its row.

**What it reports** (`--out/load.md`, `load.json`, a summary on stdout),
each number with its source:

- from the driver's clock: sessions opened and opens per second, the
  open's round trip; posts per second and the post's round trip; replies,
  timeouts and the turn latency (the post sent to its reply frame
  received), p50, p95, p99 and max, exact;
- from the nodes' metrics, the difference of two readings summed over
  nodes, per phase (the open with its boot turns, the drive): turns by exit
  (`arbor.runtime.turns`) and per second, steps (`arbor.meter.steps`) and
  per second, commits and per second, the step's latency (each committed
  step from the turn's previous commit to its own,
  `arbor.runtime.step.duration_seconds`) and the commit's (the store's call,
  `arbor.runtime.commit.duration_seconds`), p50, p95 and p99 interpolated
  inside the buckets the phase added, so good to a bucket; the mean turn
  and model call;
- from the followers: frames received, matched to their ledger rows, and
  the delivery lag (the receive minus the row's time, which is the instant
  its commit began; across machines it includes their clocks' skew).

`make load` runs the measurements this way against nodes booted in the
test's process (`tests/load`, build tag `load`): one node on SQLite, one on
embedded Postgres with miniredis, two nodes on one embedded Postgres; the
day's reports land in `docs/load/<date>.md` and `.json` (docs/model.md §2.4
has the numbers).
