# K-30, step 0: the figures before the side table

**Report · written by `backend` 2026-11-17.** This is step 0 of `docs/2026-11-17-plan-k30-open-turns.md`. It
records the "before" side, which steps 2 to 4 repeat as the "after". Everything was measured on a development
machine (an M5 Pro, embedded Postgres 17.5), not on a runner. The measurements ran one at a time, each after a
check that no other Go test binary was running. Each section says what was run, what was read and what was
inferred.

## The poll (`TestMeasureProbesBPoll`, `MEASURE_ACTORS=2000,20000`)

**The setup.** The seed is sessions of a root and four children, every turn finished, every message consumed.
The figures are the median of 50 calls after 12 that were not timed. Postgres runs on one held connection.

**Load.** The load average at the start was 8.82 (another session's tests had just ended, and the check waited
for them); at the end it was 4.91.

| Store | Actors | Statistics | Poll, nothing due | Poll, 5 due | Lifetime sweep |
|---|---|---|---|---|---|
| memory | 2,000 | | 9.3 ms | 9.2 ms | 0.28 ms |
| memory | 20,000 | | 949 ms | 956 ms | 4.4 ms |
| SQLite | 2,000 | | 62.7 ms | 63.5 ms | 0.85 ms |
| SQLite | 20,000 | | 649 ms | 643 ms | 10.5 ms |
| Postgres | 2,000 | none | 4.6 ms | 6.2 ms | 0.49 ms |
| Postgres | 2,000 | analyzed | | 6.2 ms | 0.79 ms |
| Postgres | 20,000 | none | 45.6 ms | 48.0 ms | 5.5 ms |
| Postgres | 20,000 | analyzed | | 46.6 ms | 6.9 ms |

**What this means for a node (arithmetic on the medians, one poll a second, not a measurement):**

- A SQLite node with 20,000 live actors holds its store's one lock for about 65% of every second for the poll
  alone.
- The memory store spends about 95% of every second in the poll.
- A Postgres node spends 4.6% of a second at 20,000 actors.

## The selection on a copy (`TestMeasureProbesCSideSelection`, Postgres only)

This test does not use the store as built. The side table was installed on a copy of `commit_step` by the
test; it is the design to build, not the build itself. In every state, both selections chose the same ids in
the same order. The load average was 5.42 at the start and 5.13 at the end.

| Actors | Statistics | As built | With the side table | Rows read, as built | Rows read, side table |
|---|---|---|---|---|---|
| 2,000 | none | 5.1 ms | 0.47 ms | message 5; agent 2,000 | message 5; agent 2,000; side table 8 |
| 2,000 | analyzed | 6.2 ms | 0.094 ms | message 5; agent 2,000 | message 5; side table 4; agent 9 |
| 20,000 | none | 46.5 ms | 0.70 ms | message 5 (index entries 19,996, bitmap); agent 20,000 | message 5 (index entries 19,996, bitmap); side table 8; agent 9 |
| 20,000 | analyzed | 45.7 ms | 0.11 ms | message 5; agent 20,000 | message 5; side table 4; agent 9 |

**Read from the plans:**

- At 2,000 actors with no statistics, the copy still walks every actor by key, as the plan said it might. Step
  2's plan test is for exactly that state.
- At 20,000 actors with no statistics, both statements read 19,996 entries of `message_inbox_idx` for 5 rows
  through a bitmap scan.

**Inferred, not shown.** Every seeded message is consumed, so those entries are not pending messages. They are
most likely dead entries left in the partial index by the consumed messages: autovacuum is off in the probe,
and a bitmap scan does not mark dead entries. That cost is the same on both sides. On a node with autovacuum
on it would be smaller, but it is not measured here. Step 2 measures the due half with and without a
`VACUUM`.

## A commit's cost (`TestMeasureProbesCMark`, `MEASURE_VARIANTS=built`)

These are the store as built: the commit medians, in microseconds, of three runs. The load average ran from
4.11 to 8.12 across the runs and is printed beside each in the log.

| Store | Actors | One reply | Three steps (whole turn) | Three sends | Burst of 100 |
|---|---|---|---|---|---|
| Postgres | 2,000 | 1,852 / 1,487 / 1,503 | 4,240 / 3,594 / 3,701 | 1,673 / 1,513 / 1,589 | 5,435 / 5,019 / 5,100 |
| Postgres | 20,000 | 1,459 / 1,521 / 1,567 | 3,692 / 3,727 / 3,750 | 1,595 / 1,592 / 1,628 | 5,096 / 5,127 / 5,705 |
| SQLite | 2,000 | 1,171 / 601 / 605 | 1,823 / 1,307 / 1,336 | 916 / 750 / 739 | 8,427 / 7,381 / 6,551 |
| SQLite | 20,000 | 652 / 645 / 851 | 1,346 / 1,351 / 1,749 | 840 / 757 / 899 | 7,867 / 7,235 / 8,490 |

**How the stop condition will be checked.** The plan stops a step if its commit cost falls outside the `prev`
band (+0.010 to +0.031 ms on an ordinary commit, +0.105 to +0.170 ms on a burst). The spread between runs
here is larger than that band (one reply on Postgres at 2,000: 1,487 to 1,852 µs). So the band is checked the
way the window's probes checked it: the store as built and the side table interleaved in one run, three runs a
side, and their difference compared run by run. Two separate days are never compared.

## K-67's pause (the load test, `two-nodes-valkey`, 200 sessions × 300 turns, the model at once)

**The setup.** Two nodes share one embedded Postgres and one Valkey server: Valkey 7.2.15, built from source
in the session's scratchpad and run by the harness. Idle actors were seeded with `LOAD_EXTRA_ACTORS` on top of
the sessions' own 200. The times, in ms, are from the poll's call to `Lock` to its `Unlock`, over the drive.

| Actors in the database | Run | Drain p50 / p99 | Held p50 / p99 | Pause p50 / p99 | Turns a second | Commit p50 (node) | Load average start → end |
|---|---|---|---|---|---|---|---|
| 2,200 | 1 | 155.9 / 423.4 | 153.4 / 472.4 | 319.3 / 757.8 | 95 | 112.4 ms | 4.44 → 48.39 |
| 2,200 | 2 | 115.0 / 295.0 | 102.0 / 296.4 | 220.8 / 523.2 | 140 | 74.4 ms | 8.00 → 34.61 |
| 20,200 | 1 | 85.4 / 397.0 | 465.5 / 864.8 | 571.9 / 1,106.4 | 128 | 55.5 ms | 6.63 → 33.44 |

**What was run and read.**

- Before the first run, the harness waited out another session's test binary, and its log says so.
- Whether anything else ran during that first run is not known. The second 2,000 run started on a quiet
  machine (8.00, no Go test running) and drove the load to 34.6 by itself.
- So this load is the run's own: 200 sessions with the model at once saturate this machine. The pause is set
  by load and by the database's size together, as K-67 found.
- The two 2,000 runs differ by about a third, so one run a size is not precise.

**Against K-67's table.** K-67's table (2026-11-16) is not directly comparable. It ran on the two-node
configuration on miniredis (removed since, PR 382), at a load average of 20 to 38, and it gave a held part of
19.8 / 78.0 ms at 2,000 and 73.1 / 206.3 ms at 20,000. Here, on Valkey, the held part's median is 102 to 153
ms at 2,200 and 465 ms at 20,200. Why it is larger on Valkey is not shown, and no profile was taken.

**What it means (arithmetic on the medians).**

- At 20,200 actors, a node's poll stops every turn start on that node for about 570 ms of each one-second
  interval.
- About 465 ms of that is the held part, which contains `ClaimDue`. `ClaimDue` takes 46 ms on an idle store
  at 20,000 actors, so under this load it costs about ten times as much. That ratio is inferred: the held
  part is `ClaimDue` plus the poll's decisions, and the two were not timed apart.

**Next for K-67.** Its first question still stands: why the held part grew after K-56. On this configuration it
has to be answered with a profile of the held part before the "after" run, so that the "after" is read against
a cause.

## How the rows were run

```
# load average beside each run in the scratchpad log; one at a time
MEASURE_ACTORS=2000,20000 go test -tags measure -run '^TestMeasureProbesBPoll$' -count=1 -v -timeout 120m ./tests/load/
MEASURE_ACTORS=2000,20000 MEASURE_VARIANTS=built go test -tags measure -run '^TestMeasureProbesCMark$' -count=1 -v -timeout 120m ./tests/load/
MEASURE_ACTORS=2000,20000 go test -tags measure -run '^TestMeasureProbesCSideSelection$' -count=1 -v -timeout 60m ./tests/load/
ARBOR_VALKEY_SERVER=<valkey-server 7.2.15> LOAD_CONFIGS=two-nodes-valkey LOAD_SESSIONS=200 LOAD_TURNS=300 \
  LOAD_LATENCIES=0 LOAD_RUNS=1 LOAD_EXTRA_ACTORS=2000|20000 LOAD_OUT=<dir> \
  go test -tags load,measure -run '^TestLoad$' -count=1 -v -timeout 120m ./tests/load/
```
