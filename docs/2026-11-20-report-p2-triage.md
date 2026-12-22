# The open P2 bugs, triaged for clearing (report, 2026-11-20)

Asked by the coordinator: each open P2 row of `docs/bugs.md`, as it stands on `main` at `84af04d2`, with its kind, its
size, whether its fix touches a store, a schema or a procedure, the session it fits and whether it is on the store
branch (`store-fixes`); then grouped. The rows are read whole, from the text on `main` and the store branch's log; no
code was changed and nothing was measured.

The words used:

- **Size.** S is a day or less with its tests, M a few days, L a program or a brief of its own.
- **Store.** A fix that changes a store (the kernel's, a plane's or a module's, the memory store included), a schema or
  a procedure. Under the freeze it waits for after 4 December or the next batch of the store branch. A test that only
  reads a store's plan is not a store change.
- **Session.** `backend` owns stores, the runtime and the loop; `cli` owns use cases, the CLI, the API, the SDK and the
  client; `ui` owns the console.
- **Groups.**
  - (a) An S or M fix outside the stores, startable now under the freeze.
  - (b) A store fix: on the branch already (it closes at the branch's merge) or for its next batch.
  - (c) A design question, or a candidate to accept as it is (or to close, or to move to `docs/roadmap.md`).

Rows without an id are named by their opening words.

## The rows

| # | row | kind | size | store | session | on store-fixes | group | note |
|---|---|---|---|---|---|---|---|---|
| 1 | No metric carries `session.partition` | gap | S | no | backend | no | a | A facet on the runtime's metrics. |
| 2 | K-78, a partition's page on SQLite reads the app's sessions | bug | S | yes, SQLite index | backend | yes, PR 500 | b | Closes at the merge. |
| 3 | K-17, a plan made young and kept | gap | M to L | yes, store statements | backend | no | b | What remains is the six Go statements' cells; the pump's page is K-18, accepted. |
| 4 | K-32, a backlog read of 500 rows costs tens of ms | gap | M to L | yes | backend | yes, PRs 497 and 499 | b | Closes at the merge. Plan question 4 (more than one batch a tick) is runtime, not a store change, and could go to `main` (a) if wanted. |
| 5 | K-34, a followed Ledger page's read past a head | question | S | no, plan tests only | backend | no | a | SQLite EXPLAIN tests of the message and outbox reads. A bad plan found becomes a (b) row. |
| 6 | K-77, a partition post's open takes no per-open steps cap | bug | S | no | cli | no | a | `PostToPartitionCmd.Steps` through the route and the client. |
| 7 | The interrupted setting, left out | gap | M | no | backend, ui | no | a | The unpark's word on the call (loop and use case), the MCP setting in an app's configuration, the console's label (ui). The rerun asked again is "by decision". |
| 8 | A program's wall clock is real time | hygiene | S | no | backend | no | a | The `run` tool's timeout on the injected clock. |
| 9 | Replay and fork, left open | gap | L | in part (`_fork_rekey_json`) | backend | no | c | A built design's left-outs, mostly features: move to the roadmap. |
| 10 | Retry on a tool, left open | gap | S to M | no | backend | no | a | Jitter and keeping a failed attempt's exchange are S. An environment setting for retries is a feature (roadmap). |
| 11 | The Langfuse ingestion sink retires | hygiene | S | no | backend | no | a | Delete the sink. The OTLP path stays. |
| 12 | The outbound wait's one `ReadStreams` is refused on a Redis cluster | gap | S to M | no, module code | backend | no | a | The row says no kernel store change. |
| 13 | `arbor:http`, left open | gap | M to L | no | cli | no | c | Features (forks, price, rate, lint rules, metric): move to the roadmap. The one environment reader is S cleanup. |
| 14 | A module's tool is never answered from the record in a replay | gap | M | no | backend | no | a | A loop change. |
| 15 | The outbound target, left open | gap | L | no | backend | no | c | Features (SQS, Kinesis, Kafka, batching, rates): move to the roadmap. |
| 16 | Schedules, left open | gap | M to L | no | backend | no | c | Features (time zones, jitter, make-up ticks): move to the roadmap. `skipped` recorded for a landed firing is an S bug to split out as a row. |
| 17 | A settings lifetime replaces the bundle's whole | gap | S | no | cli | no | c | Built 2026-11-17. What is left is the accepted limit that a zero can't reset a key. Close, or keep that limit as a P3. |
| 18 | The filesystem workflow, left open | gap | M to L | no | cli | no | c | Features of the application design: move to the roadmap. |
| 19 | What `domain` still holds of others' | hygiene | L | no | backend, cli | no | c | Code shape with no user effect; accept as is through the stability milestone. |
| 20 | `CreateSession` takes its caller from the context | hygiene | S to M | no | cli | no | a | Hand it a `domain.Caller` as the other session use cases are. |
| 21 | Usage beyond one `FindSessions` pass | hygiene | M | yes (an index or a kept count) | backend | no | c | Written "when an app outgrows it". Accept until one does. |
| 22 | The load test's Postgres configurations bound by `ClockBridge` | hygiene | S | no, test harness | backend | no | a | Then a `make load` run, which needs a runner slot. |
| 23 | Spans for the claim and the commit | hygiene | S to M | no | backend | no | a | Runtime spans. |
| 24 | Trace propagation into the stores | hygiene | M | yes (a pgx and a Redis tracer) | backend | no | b | The modules inject now; the Postgres and Redis stores don't. |
| 25 | A reader's wiretap hears a list-audience message once per entry | gap | S | no | backend | no | c | Latent: it can't happen until a non-root relay has readers. |
| 26 | The ranger's `inspect` doesn't show inbox control | gap | S | no | cli | no | a | |
| 27 | The agent's surface: what the program left open | hygiene | L | no | cli | no | c | A later brief (folding the console module into `arbor:node`), an owner's app and E7: move to the roadmap. |
| 28 | The environment's views see only recent sessions | gap | M | no | cli | no | a | `gatherActivity` also lists the sessions stuck in `closing`. |
| 29 | The coding toolset's live run | gap | M | no | cli, backend | no | a | A workspace's open answers the join (cli). An empty completion retried (loop, backend). The CLI model-change friction is the same question as row 33's third part. |
| 30 | The clocks of a fleet's nodes are not compared | gap | M | yes (the store's clock read at renewal) | backend | no | b | |
| 31 | `view/ledger` assembles activities over the whole ledger | gap | M to L | yes | backend | no | b | The owner ruled the source's pagination a store change after the freeze (`docs/roadmap.md`). |
| 32 | The SDK reads the enclosing `ctx.call` from one variable | defect | M | no | cli | no | a | `sdk/src`, with the quality app's version bump. |
| 33 | The Activity view read live, its third part | gap | S | no | cli | no | c | A model override can't reach a published revision's session: that is the pinning rule, and the CLI's answer is a new revision. Close, or a CLI hint. |
| 34 | A workspace's runtime directory outlives it | gap | M | no | cli | no | a | The removal at close and prune. First confirm that the engine (v0.10.6) waits for every process. |
| 35 | Arbor's push doesn't read the repository's configuration | gap | S to M | no | cli | no | a | `ws_push` onto `engine.Config.Remote`. |
| 36 | `ctx.idempotencyKey` typed `string \| null` in a handler | defect | S | no | cli | no | a | `sdk/src`, with the quality app's bump. Batch it with row 32. |
| 37 | An approved rerun of an interrupted call asks twice | defect | S to M | no | backend | no | a | Carry the approval, or say so in `docs/scripting.md`. |
| 38 | K-67, the poll's held section | gap | M | unknown | backend | no | c | The next step is one measurement on a runner (paid slot); no cure is designed. Measured so far, it is a victim of a saturated machine. |
| 39 | K-69, a heal far behind on a long actor | gap | M | yes, procedure | backend | tries only (`k69-actor-loop`, not for merge) | b | The cure still open: the chunk variant without the key-only read. |
| 40 | K-75, the context cache's write grows with the session | gap | M | no | backend | no | c | Measured, and neither design is worth it: accept. The Postgres history walk it found (1.2 to 118 ms an epoch over 1,000 turns) is larger and wants its own row. |
| 41 | K-60, what a turn costs | gap | S each | the built part, yes | backend | items 6 and 7, PRs 488 and 489 | a | Items 6 and 7 close at the merge. Left, outside the stores: a smaller first page of the history read, and a profile of the bundle's activation. |
| 42 | K-59, an idle resident could read its inbox each poll | gap | M | no | backend | no | c | Ruled, and not built in the stability window. `arbor.runtime.wake.late`'s count decides after 3 December. |
| 43 | A test node's timers are the wall's | hygiene | M | no | backend | no | a | The runtime's timer source from the root, set by `arbortest`. |
| 44 | `TestScenariosOnSQLite` timed out in three subtests | hygiene | S | no | devops | no | c | Close once the nightlies since are read green. |
| 45 | `TestLoadOnTheMemoryStores` saw one frame short | hygiene | S | no | devops | no | c | Seen once (9 November). Close if the nightlies haven't shown it again. |
| 46 | K-63, retries refused though the first attempt landed | bug | M | yes | backend | yes, PRs 491, 492, 494, 504 | b | Closes at the merge. |
| 47 | K-66, part two: identifying an anonymous A2A caller | question | M | no | cli | no | c | Part one is built. Part two is a design question: a context-bound token, or none ever. |

## Totals

| group | rows | backend | cli | ui | devops |
|---|---|---|---|---|---|
| (a) S and M outside the stores, startable now | 22 | 13 | 9 | 1 in part (row 7) | 0 |
| (b) store fixes | 8 | 8 | 0 | 0 | 0 |
| — of them, on `store-fixes`, closing at its merge | 3 (K-78, K-32, K-63) | 3 | | | |
| — of them, for the next batch | 5 (K-17, row 24, row 30, row 31, K-69) | 5 | | | |
| (c) design questions or accept as is | 17 | 9 | 6 | 0 | 2 |
| **all** | **47** | **30** | **15** | | **2** |

The per-session counts give each row to its first session. Row 7 has a `ui` part and row 29 a `backend` part.

K-60's items 6 and 7 are on the branch too, but the row stays open on what remains (a).

Of the 17 in (c):

- 6 are left-out lists of built designs that are really features: rows 9, 13, 15, 16, 18 and 27. Moving them to `docs/roadmap.md` clears them from `bugs.md` without building anything. Row 10's setting part is the same kind, but row 10 is counted in (a).
- 5 are candidates to close as built or accepted: row 17, row 33, K-75 (row 40), and the two flakes, rows 44 and 45.
- 4 wait on a decision or a measurement: K-67, K-59, K-66 part two, and row 21.
- 2 are accepted as they are: row 19 (code shape) and row 25 (latent).

What clearing needs:

- **(a)** is about 22 S-to-M fixes, 13 of them `backend`'s. `backend` is on the store branch, so `cli` could take the loop and runtime rows that don't need `backend`'s stores knowledge (rows 8, 10, 11 and 37) if the coordinator moves them.
- **(b)** is 3 rows at the branch's merge and 5 for the next batch.
- **(c)** is the owner's and the coordinator's rulings, and most of it is a move or a close, not a build.

## The P3s, by the same groups

68 open P3 rows, classified the same way but by their opening and their stale-pass line, not read as closely as the P2s:

| group | rows |
|---|---|
| (a) outside the stores, startable now | 38 |
| (b) store fixes | 17 (1 of them, K-24's SQLite half, on `store-fixes` (PR 506), closing at its merge) |
| (c) design questions or accept as is | 13 |

Most of (a) is tests and test gaps: the stress harness K-6 to K-8, the mutation sweep's gaps, the store suites' fixtures, and the explorer's closing parent. The rest is small use-case, CLI and workspace fixes.
