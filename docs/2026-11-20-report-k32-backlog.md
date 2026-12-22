# K-32: what a backlog read costs, broken down (2026-11-20)

**Report · measurement only · written for `backend` by a measuring subagent.** No store, procedure or runtime code changed.

I measured the sweeper's backlog read of 500 rows on SQLite (time on and off the CPU, warm and cold, where it goes) and on
Postgres (the page, the binding match, the `prev` chain), and recomputed the recovery of a 50,000-row backlog, because K-32
asks for the SQLite read's time off the CPU to be broken down before a cure is proposed.

Where: branch `k32-measure`, cut at `d0b6f1b4`. M5 Pro, 18 cores, 64 GB, macOS, go1.27.1. Load average 1.8 to 3.6 at the
runs, 6 during the last two (the sections say which rows that touched). The tests are in
`tests/load/measure_k32_breakdown_test.go` (tag `measure`, assert nothing about the values):

```
MEASURE_K32_DIR=<dir> go test -tags measure -run '^TestMeasureK32Breakdown$' -count=1 -v -timeout 25m ./tests/load/
MEASURE_K32_DIR=<dir> go test -tags measure -run '^TestMeasureK32Ladder$' -count=1 -v -timeout 25m ./tests/load/
MEASURE_K32_DIR=<dir> go test -tags measure -run '^TestMeasureK32Postgres$' -count=1 -v -timeout 35m ./tests/load/
go test -tags measure -run '^TestMeasureSweepDrain$' -count=1 -v -timeout 25m ./tests/load/        # the harness's, unchanged
```

`GOMAXPROCS=1 ` before the first two gives the one-processor tables. Each cell is the harness's: 50 sessions, the history of
1,000 or 9,000 ledger positions, then 5,000 or 50,000 deliverable replies older than the repump age written 50 a commit
over the roots (`seedBacklog`), the read `StreamQuery{OlderThan: now - RepumpAge, Limit: 500}` as the sweeper makes it.

## 1. What the row says that the measurements do not bear out

- **"About 8 ms of CPU a read, the rest off the CPU."** Not reproduced. With one processor (`GOMAXPROCS=1`) the process's
  user plus system time equals the wall time of the read to within 0.03 ms, in every cell: there is no time off the CPU.
  With the node's default (18 processors) the process uses 4.2 to 4.8 ms more CPU than the read takes in wall time, so
  "off the CPU" comes out negative. The read is CPU-bound, and nearly all of it is the 500 `prev` statements (section 3).
- **"The read costs 36 to 56 ms on SQLite."** Today it is 26.7 to 27.2 ms (default processors) and 22.7 to 23.7 ms (one
  processor). The 2026-11-17 re-run in the row (25.4 to 29.2 ms) agrees; the harness's own read cell gave 27.8 and 28.5 ms
  today (`TestMeasureSweeperBacklogShape`, 9,000 positions, 5,000 and 50,000 rows).
- **"The sweeper takes one batch of 500 a tick, so recovery takes about 100 ticks, some 17 minutes."** It does not any
  more: K-33's drain reads batch after batch within half the tick (`runtime/sweepdrain.go`). Section 5.
- **"A read cannot be cheaper than the per-row `prev` search."** On SQLite the age bound alone forces that search. The same
  read without the bound returns the identical 500 entries, `Prev` included, in 2.3 to 3.2 ms (section 3).

## 2. RAN: the SQLite read, warm and cold

Method. `StreamBacklog` called through the store, one read at a time. Around each read: `syscall.Getrusage(RUSAGE_SELF)` (user
and system, the whole process, so any thread counts), the wall clock, `MemStats.PauseTotalNs` and `runtime/metrics`
`/gc/pauses:seconds` (pause count) and `/cpu/classes/gc/total:cpu-seconds` (the collector's CPU), read outside the timed
window. Off the CPU is wall minus user minus system. Each figure is the mean of 20 reads; the table gives the median of three
such runs. Only this test ran in the process (`-run` named it, nothing parallel, 4 goroutines before every run, logged); a
`runtime.GC()` ran before each run. Other sessions' work on the machine I could not exclude (load above); at
`GOMAXPROCS=1`, where CPU time equals wall time, the read itself ran undisturbed.

- *Warm*: the connection's SQLite page cache filled by three reads before.
- *Cold*: the database closed and opened again before each read (a new connection: an empty SQLite page cache and no
  prepared statement). I cannot drop the operating system's file cache, so the file stays in it: this is cold for SQLite,
  not for the disk. The second and third reads after the open are in the logs (`final-g18.txt`; same as the first within
  0.2 ms).

The node's default, 18 processors (`final-g18.txt`; the cold column is the first read after the open):

| History / deliverable | Warm wall | User | System | Off the CPU | GC pause | GC CPU | Go heap allocated | Cold wall | No age bound (warm) |
|---|---|---|---|---|---|---|---|---|---|
| 1,000 / 5,000 | 27.12 ms | 28.91 | 2.41 | -4.20 | 0.01 ms | 0.50 ms | 1.5 MiB | 27.35 ms | 2.29 ms |
| 1,000 / 50,000 | 27.16 ms | 28.66 | 2.80 | -4.30 | 0.01 ms | 0.55 ms | 1.5 MiB | 27.20 ms | 2.78 ms |
| 9,000 / 5,000 | 26.70 ms | 28.65 | 2.68 | -4.63 | 0.01 ms | 0.60 ms | 1.7 MiB | 26.75 ms | 2.65 ms |
| 9,000 / 50,000 | 26.96 ms | 28.57 | 2.96 | -4.58 | 0.01 ms | 0.64 ms | 1.7 MiB | 26.86 ms | 3.16 ms |

One processor (`final-g1.txt`; the 9,000 / 50,000 row from `v2-g1.txt`, because the cold rows of that cell in the final run
were disturbed by another process, off the CPU 2.6 to 5.2 ms, load 6, and are not used):

| History / deliverable | Warm wall | User | System | Off the CPU | GC CPU | Cold wall | No age bound (warm) |
|---|---|---|---|---|---|---|---|
| 1,000 / 5,000 | 22.69 ms | 22.61 | 0.07 | 0.00 | 0.31 ms | 22.87 ms | 2.21 ms |
| 1,000 / 50,000 | 23.26 ms | 22.85 | 0.41 | 0.00 | 0.26 ms | 23.48 ms | 2.74 ms |
| 9,000 / 5,000 | 23.21 ms | 23.13 | 0.08 | 0.00 | 0.32 ms | 23.40 ms | 2.55 ms |
| 9,000 / 50,000 | 23.16 ms | 22.75 | 0.41 | 0.00 | 0.31 ms | 23.36 ms | 3.12 ms (final run; warm in it 23.68 ms) |

Read from them. The read costs the same behind 5,000 or 50,000 rows and behind 1,000 or 9,000 positions of history (26.7 to
27.2 ms), as the row found. Warm and cold are within 0.2 ms of each other: the SQLite page cache does not matter to it. The
garbage collector is 2 percent of the read (0.5 to 0.64 ms of CPU, about 0.5 pauses a read, 0.01 ms of stop-the-world a
read); the read allocates 1.5 to 1.7 MiB. The store's own counter (`Contention().Methods`, `StreamBacklog` work) agrees with
the wall clock (27.2 ms, 1,000 / 5,000 cell).

"No age bound" is `StreamQuery{Limit: 500}`: in these databases every undelivered row is older than the repump age, so it
returns the same entries (`reflect.DeepEqual` of the two results, `Prev` included, true in all four cells).

## 3. RAN: where the time goes (the parts alone, the ladder)

The CPU profile does not place the time reliably on this machine (below), so the breakdown is by difference, in statements
run alone in a transaction on the read's own rows, `GOMAXPROCS=1` (`v2-g1.txt`, `ladder-g1.txt`; 9,000 / 50,000; other cells
within 0.5 ms in `final-g1.txt`). The read makes 1 page statement and 500 `prev` statements (counted by running the replica:
500 statements for the 500 rows; the 500 rows come from 10 actors).

| Part | Time | How |
|---|---|---|
| The whole read | 23.2 ms | the store's call (`v2-g1.txt`) |
| The page statement (500 rows scanned, in Go) | 1.56 ms | the harness's `sweepStatement` alone, one transaction |
| The 500 `prev` statements, as the store runs them | 21.4 ms | `streamPrevQuery`'s text with the read's arguments, each its own statement in one transaction |
| the same, the statement prepared once | 11.6 ms | one `Prepare`, 500 executions |
| a statement that reads no table (`SELECT 1`) x 500 | 0.61 ms | floor of `database/sql` and the driver |
| 500 transactions that read nothing | 1.44 ms | begin and commit, `_txlock=immediate` |
| Rest (binding match, `last` bookkeeping, begin and commit, building entries) | about 0.2 ms | the read less the page and the searches: **inferred by subtraction** |

So the page is 7 percent of the read, the 500 searches 92 percent, and the binding match and the decoding of the page's
rows (the row's other two parts) are under 1 percent; the profile also shows `MatchBinding` and `rekeyed` at 0.0 to 0.6
percent of the samples.

The ladder takes the 490 searches that have a row of their stream before them in the read (the other 10 are the first
row of an actor and walk back through its history; 10 statements, 0.6 to 0.8 ms in all), each as a statement of fewer
tables, 500 in one transaction (`ladder-g1.txt`, one processor, mean of 20, median of 3):

| Statement | Parsed every time (as the store runs it) | Prepared once |
|---|---|---|
| `SELECT 1` | 0.82 ms | 0.60 ms |
| `outbox_event` alone, the position | 5.31 ms | 3.42 ms |
| `outbox_event` alone, the columns the read uses | 7.61 ms | 4.69 ms |
| the view `outbox_read` (blob, agent and session joined) | 17.00 ms | 9.70 ms |
| the store's statement (the view and `agent` joined again) | 20.11 ms | 11.17 ms |

Read from them (every difference is a measured time; the attribution to the planner's work is **inferred**). A search that
finds nothing costs 7 µs on the bare table's index, 20 µs through the view's three left joins and 23 µs through the store's
statement when prepared, 41 µs parsed every time (the 490 statements' time over 490): the cost of a statement here is parsing and opening the cursors of the
tables it names, not the seek, which is one page. Preparing once halves it (20.1 to 11.2 ms); naming only the tables the
search needs would halve what is left (11.2 to about 4.7 ms). The ladder at the node's default processors is 10 to 20
percent higher in every rung but `SELECT 1` (`ladder-g18.txt`), for the reason in the next paragraph.

At the default processors the process burns about 4.4 ms more CPU than the read's wall time. In the profile at 18
processors 76 percent of the samples are `runtime.wakep` (`pthread_cond_signal`) under `runtime.newproc`: `database/sql`
starts a goroutine for each statement run in a transaction (the transaction's context can be cancelled), and with other
processors parked each start wakes a thread. That costs about 4 ms of wall time (26.7 to 27.2 against 22.7 to 23.7 ms) and CPU, and
disappears at one processor. **Inferred**, not shown by a change to the code: that it is the goroutine start that does it
(the profile and the match of the difference to the count of statements, 500, are the evidence). On Linux this wake is
likely cheaper; not measured.

CPU profiles (`runtime/pprof`, 150 warm reads of the 9,000 / 50,000 cell, the store's read grouped; `groups.py`):

| Group (cumulative share of samples) | One processor | One processor, 64 MiB cache and 256 MiB mmap | 18 processors |
|---|---|---|---|
| the backward searches (`streamPrev`) | 78.6% | 77.8% | 5.6% (frames lost, below) |
| binding match (`MatchBinding`, `streamMatcher.of`) | 0.6% | 1.6% | 0.0% |
| decoding (`rekeyed`, `Rows.Scan`) | 0.0% | 0.6% | 0.0% |
| SQLite `sqlite3_prepare` (parse and plan) | 22.3% | 71.8% | 1.3% |
| SQLite `sqlite3_step` | 77.7% | 46.5% | 10.5% |
| page reads from the file (`readDbPage`, `pread`) | 60.9% | 0.0% | 9.4% |
| `runtime.wakep` | 0.0% | 0.0% | 75.8% |
| `database/sql` `Tx.Commit` | 4.9% | 4.1% | 0.0% |

Do not read this profile as where the time is. Giving SQLite a 64 MiB page cache and a 256 MiB memory map moved 61 percent
of the samples out of `pread` and left the read's wall time where it was (23.2 ms against 23.1 ms, `v2-g1-bigcache.txt`),
the samples moving to `sqlite3_prepare`. The signal that drives the profiler on macOS lands where the thread enters the
kernel; the profile follows syscalls and not the work. I did not establish the cause (**inferred**: darwin's profiling
signal). A profile on Linux, where CI and production run, is what would settle it. "Cold" in the profile (the open inside
the profiled loop): the same groups (`gmp1/h9000-d50000-cold.pprof`).

## 4. RAN: Postgres

Embedded Postgres 17, the store's call `StreamBacklog` as built (`stream_backlog`, the sweeper's case
`_stream_backlog_undelivered`), 9,000 positions of history, 500 rows read, behind 500, 5,000 and 50,000 deliverable rows
(`TestMeasureK32Postgres`, `final-pg.txt`). The call: 10 warmups, then the mean of 20 calls, the median of three runs. The
parts: the procedure's statements run alone, plain, on a connection with the procedure's settings
(`plan_cache_mode = force_generic_plan`, `enable_seqscan = off`), same method. The plans and buffers: `auto_explain`
(ANALYZE, BUFFERS, nested statements) on one call of a fresh connection after 10 calls, as the harness does; **auto_explain
inflates the call** (30.9 to 31.5 ms, against 12.9 plain, because it logs 1,095 nested statements), so its times are read as
shares and the buffers are exact.

| Rows behind | The call, plain | Page alone | Page with the binding match | `_stream_prev`, 10 bindings | Rest (inferred by subtraction) | Buffers hit, the call's |
|---|---|---|---|---|---|---|
| 500 | 12.89 ms | 0.78 ms | 6.06 ms | 2.78 ms | 4.05 ms | 6,302 |
| 5,000 | 12.85 ms | 0.86 ms | 5.80 ms | 2.77 ms | 4.28 ms | 6,323 |
| 50,000 | 9.30 ms | 0.92 ms | 5.86 ms | 2.78 ms | 0.66 ms | 5,373 |

Per row returned, 18 to 26 µs; not per row behind (the 500 and 5,000 cells are 12.9 ms, the 50,000 one 9.3). Read from them:

- The page (the chunk of 500 rows of `outbox_unpumped_pos_idx` joined to agent, session and blob) is 0.8 to 0.9 ms, 6 to
  10 percent of the call.
- The binding match, the lateral over `binding` with `_binding_types` and `_binding_depth` for each row, is 4.9 to 5.3 ms
  (the page with it less the page alone), 10 µs a row, 38 to 53 percent of the call.
- `_stream_prev`, once per stream binding of the page (10 here), is 0.28 ms each, 2.8 ms, 22 to 30 percent. It is once per
  binding, never once per row.
- The rest, the `others` step, the chain, the final join and the transport and decoding in Go, is 0.7 ms at 50,000 rows behind
  and 4.1 to 4.3 ms at 500 and 5,000. The plans say why: the `others` anti join against the page is a **Nested Loop Anti
  Join** (124,750 rows removed by the join filter, 7.3 to 8.3 ms under auto_explain) in the 500 and 5,000 cells and a **Hash
  Anti Join** (1.5 ms) in the 50,000 one; the planner estimates the page (an `unnest`) at 10 rows. The 3.6 ms difference
  of the plain calls matches the difference of the plans; that the plan flip is the whole difference is **inferred**.
- Buffers: the page and match statement hits 2,544, 2,561 and 3,061 buffers, the final `WITH page` statement 3,746, 3,750
  and 2,297 (of which `others` 3,566, 3,570 and 2,107, and the 10 `_stream_prev` calls 180 to 190); the outbox's index reads for the
  page are 17 to 18.

## 5. RAN: the recovery's arithmetic, recomputed

The node's `SweepInterval` is `PollInterval * 10`, 10 s by default (`runtime/node.go:40-42`, `:470-477`); `RepumpAge` is
2 x the lease TTL, 60 s (`:43-49`, `:479-480`). `TestMeasureSweepDrain` (the harness, unchanged): a node's own `Sweep` on
50,000 undelivered rows over 50 sessions, until none is left, its passes counted and its `Sweep` calls' time summed
(`final-drain.txt`; its earlier run in `drain.txt` agrees within 0.4 s):

| Store | Passes | Work (sum of the `Sweep` calls) | Longest pass | Per batch of 500 (100 batches, **inferred** as rows/500) |
|---|---|---|---|---|
| SQLite, in-memory stream store | 2 | 5.62 s (6.01 s in the first run) | 5.01 s | 56 ms |
| Postgres, miniredis | 2 | 7.51 s (7.54 s) | 5.03 s | 75 ms |

Work against wall time:

- **As the code is.** A pass drains batch after batch until the budget, half of `SweepInterval`, 5 s (`runtime/sweepdrain.go:42`,
  `:46`, `:88`); the first pass takes 5.0 s (the budget, and the last batch over it), the second, 10 s later, the rest. Work is
  5.6 s (SQLite) or 7.5 s (Postgres); the wall time from the first sweep to the last row is about 10 s plus the second pass's
  0.6 s or 2.5 s (**inferred** from work less the first pass's 5.0 s), against a node that is idle in the other 4 to 5 s of each
  of the two ticks. A batch of 56 ms (SQLite) or 75 ms (Postgres) is the read (27 ms; 9 to 13 ms) plus 500 appends and 500
  marks; the read is about half of a SQLite batch and about 12 to 17 percent of a Postgres one (the read measured in
  another database than the drain's, a database without history, so this is an estimate; the drain's per-read cost was not
  measured).
- **As the row states it (one batch a tick, the code before K-33).** 100 ticks of 10 s = 1,000 s of wall time, 16.7
  minutes, for 5.6 s (SQLite) or 7.5 s of work: the node would have been working 0.6 to 0.75 percent of the time. This is
  arithmetic on the measured work; the code no longer works that way.

The pass's ceiling is the budget over the batch: 5 s / 56 ms is 89 batches or about 44,500 rows a tick on SQLite, 5 s / 75 ms
is 67 batches or about 33,000 rows on Postgres (both inferred). A backlog under that is drained in one pass.

## 6. READ in the code

- The sweeper's read is `StreamQuery{OlderThan, After, Limit: pumpBatch}` (`runtime/sweepdrain.go:88`, the loop at `:101`; `pumpBatch = 500`,
  `runtime/pump.go:24`), always age-bounded; the pump's read after a commit is `StreamQuery{Session, Limit}` (`pump.go:31`),
  not bounded.
- SQLite, `StreamBacklog` (`store/sqlite/binding.go:363`): rows by position from `outbox_unpumped_pos_idx` through the view's
  definition (`:484-497`; `outboxReadSelect` at `store/sqlite/sqlite.go:188-194`, a join of blob, agent and session), each row
  matched to a binding in Go (`streamMatcher.of`, `:583`; the `take` closure, `:371`) and given its `Prev` by `streamPrev` (`:629`). The
  shortcut that answers a row's `Prev` with the binding's last row in the read, after checking for delivered rows in windows
  (`cleanBelow`, `:911`), is taken only `if ok && q.OlderThan.IsZero()` (`:631`). With an age bound every row falls to the
  backward search: one `streamPrevQuery` statement per carried actor (`:607`), a seek of `outbox_agent_pos_idx` over the
  view and a second join of `agent`, in chunks of `streamPrevChunk = 64` (`:614`), each statement run through
  `database/sql` (a new statement, so parsed every time: `streamRows` `:539`). One connection (`SetMaxOpenConns(1)`,
  `sqlite.go:101`), WAL, `_txlock=immediate` (`:96`), every call in a transaction (`run`, `:464`).
- Postgres: the page is `_stream_backlog_undelivered`'s loop over `_stream_backlog_undelivered_chunk` (`sql/002_procs.sql:1149`,
  `:1199`), each row's binding a lateral over `binding` (`_binding_types`, `_binding_depth`, `:733`, `:711`), the rest the general
  statement's `bounds`, `others` (`:1096` and the copies after it; its `NOT EXISTS (SELECT 1 FROM page q ...)` at `:1110`),
  `chain`, with `_stream_prev` (`:1007`) once per binding.
- The contract: `domain.StreamQuery` (`domain/binding.go:515-531`) promises position order, "a caller pages by asking again
  after the last position"; `Stream` (one stream) is already a field, and is applied after the global walk (SQLite `take`,
  `binding.go:371`; Postgres `CONTINUE WHEN ... p_stream <> v_row.target_stream`, `sql/002_procs.sql:1257`), not as a seek.
- The pass: ends on a short batch, four batches in a row that delivered nothing (`sweepStallBatches`, `sweepdrain.go:29`) or the
  budget; a binding that failed in a pass stays stopped for the rest of it (`deliverBatch`, `pump.go:54`, `:65-79`).

## 7. INFERRED, not measured

- The attribution of the ladder's differences to parsing and to opening cursors (the times are measured; what the planner and
  VDBE do is not read).
- That the goroutine start in `database/sql` causes the 4.5 ms of wake-up cost at 18 processors.
- That the profile's misplacement is darwin's signal delivery.
- The batches of the drain as 100, the per-batch work, the pass ceilings of 44,500 and 33,000 rows, the second pass's wall time.
- That the Postgres plan flip of the `others` anti join is the whole of the 3.6 ms between the cells.
- Everything under "Cure options" about what a cure saves.
- Not measured at all: Redis (the drain used the in-memory stream store and miniredis), Linux, a database file that is not in
  the operating system's cache, a Postgres with `pg_stat_statements`, the per-row append and mark cost on their own (the drain
  gives their sum with the read).

## 8. Cure options

Sizes: S a day or less, M a few days, L a design change with contract suites in every store.

**(d) The age-bounded read takes the `prev` shortcut. Store (SQLite; `store/sqlite/binding.go` only). S to M. Recommended first.**
The sweeper's bound disables the shortcut (`:631`) because a row of the binding between the previous row and this one could
have been left out of the read by the age filter. The shortcut's window check (`cleanBelow`'s statement) already finds delivered
rows there; it would also have to find rows of the actors the binding can carry that are *not* older than the bound, which the
same `outbox_agent_pos_idx` seek over (upTo, to] can test (the age is a column). What the figures predict: the read falls from
23 to 27 ms to the shortcut's 2.2 to 3.2 ms, the read measured with no bound that returns the identical 500 entries, 8.5 to 9
times; a SQLite batch of the drain from 56 ms to about 32 ms, the 50,000-row recovery from 5.6 s of work to about 3.2 s and, if
a pass then reads about 150 batches before the budget, one pass (all **inferred**). Postgres is not touched: it asks for `prev`
once per binding already. To confirm: build it, run the three SQLite figures here and `TestMeasureSweepDrain`, and run the
contract test for a younger row between two rows of a stream (the case the bound exists for; the store's own test of an
undelivered backlog paged by the limit, `StreamPrevOfAnUndeliveredBacklogPagedByTheLimitIsTheDefinitions`, `domain/coordtest/streamprevhand.go`, is where it goes).
A second, independent lever on the same statement (**S**): run the search prepared once per read (11.2 against 20.1 ms) and
name only the tables it needs (4.7 ms), whatever the bound; that helps any read whose search remains; on the sweeper's read it would take 21.4 ms of searches to 11.2 or
about 4.7 ms if (d) were not built, and almost nothing once (d) is.

**(d') On Postgres: the `others` anti join and the binding match. Procedure (`sql/002_procs.sql`). S for the join, M for the match.**
At 500 and 5,000 rows behind the `others` step is a nested loop anti join over 124,750 pairs (the planner thinks the page is 10
rows); the plain call is 3.6 ms slower than at 50,000, where it is a hash anti join. A `LEFT JOIN ... IS NULL`, or `pos <> ALL`
over an array, or `ROWS` on the page's `unnest`, would hold the hash plan; predicted 12.9 to about 9.3 ms in those cells.
The binding match is 10 µs a row, 5 ms of 9 to 13; resolving a stream's binding once for each (session, kind) in the chunk
instead of by a lateral for each row (the "design change" the row's 2026-11-17 note leaves open) could take most of it:
predicted 9.3 to about 5 ms. To confirm: `enable_nestloop = off` inside the procedure for the first, and the page statement
rewritten as a grouped match for the second, each measured with `TestMeasureK32Postgres` and the plan tests in
`store/postgres/plans`.

**(a) A read that skips a dead stream. Domain (`StreamQuery` gains a skip list of binding ids), both SQL stores, the memory store, the
contract suite and the runtime (it already keeps `stopped`, `pump.go:65`). M.**
This is not a saving in the read's cost: the figures give the same 23 to 27 ms and 9 to 13 ms a read whatever the skip.
It removes the starvation the row names: today a dead stream with more than 2,000 undelivered rows ahead of the live streams'
rows by position holds them (four reads in a row that delivered nothing end the pass). The wasted reads are 4 x 27 ms = 108 ms
a tick on SQLite, 4 x 9 to 13 ms on Postgres (arithmetic on the read's cost); with a skip the live rows are read in the same
pass. The skipped rows would still be walked and matched, not searched for `prev`: each costs the page's 3 µs a row on SQLite
(1.56 ms / 500, measured) and the match's 10 µs on Postgres (above), so 50,000 dead rows are 0.15 s or 0.5 s a read unless
the runtime's cursor (`After`) keeps them behind it, which it does within a pass. To confirm: a cell with one dead stream's
50,000 rows ahead of live ones (the drain test's database with one root's stream refusing appends), the time to the first live
delivery before and after.

**(b) A per-stream order in `domain.StreamQuery`. Domain contract (`domain/binding.go:515-523`), `coordtest` and every store, the
runtime. L.** It gives up the global-order promise so the sweeper could read each stream by its own cursor and read streams
in parallel. The figures do not show a reason to: the recovery is bounded by the budget over a batch (44,500 or 33,000
rows a tick), not by the sequence of the reads, and a dead stream does not hold the live ones under (a) at M. Each stream
would add a read (a page statement alone is 0.8 to 0.9 ms on Postgres and 1.0 to 1.6 ms on SQLite, before any match, sections 3
and 4) per stream with rows, 50 streams in these cells. Do not build it unless parallel recovery across nodes or streams is wanted for
another reason; what to measure first is the number of live streams with a backlog in a real outage, which none of these
figures give.

**(c) The runtime half: more than one batch a tick. Runtime. Already built** (K-33's drain, `runtime/sweepdrain.go`, passes=2 for
50,000 rows on both stores). What is left is the budget's share (`sweepBudgetDivisor = 2`): at 56 ms a batch a larger
share would recover sooner, but the node is idle only half the tick by design, and nothing here argues for more. S, if ever.
The figures say a cheaper read (d) is the way to make the same budget carry more rows.

**Recommendation.** Do (d) first, SQLite's age-bounded read taking the `prev` shortcut: it is store-local, changes no contract,
and takes the read from 23 to 27 ms to 2.2 to 3.2 ms (measured on the identical result), which is the whole of the SQLite cost
the row names. Then (a), because the starvation by a dead stream is the one behaviour left that the figures do not touch, and
(d') on Postgres only if a cell shows the read mattering there (9 to 13 ms of a 10 s tick is 0.1 percent of one connection, as
the row says); leave (b) and (c).

## 9. Notes on the runs

- Runs: `v2-g1`, `v2-g1-bigcache`, `v2-g18` (one cell, 9,000 / 50,000, with the prepared, `SELECT 1` and empty-transaction
  rows); `all-gmp18`, `all-gmp1` (the four cells, the first version of the test); `ladder-g1`, `ladder-g18`; `final-g18`,
  `final-g1`, `final-ladder-g18`, `final-ladder-g1`, `final-pg`, `final-drain` (this version of the test); `harness-shape`
  (the harness's own read cells); `drain`. The tables take the final runs unless a row says otherwise; the
  figures differ between runs by up to 0.5 ms (SQLite) and 0.6 ms (Postgres). `final-ladder-g1` has one rung disturbed by
  other work on the machine (the columns-only statement, parsed every time, 15.3 ms with 4.8 ms off the CPU), so the ladder
  above is the earlier clean run.
- Postgres here is an embedded server on the same machine, timed through the store with pgx; client and server share the
  CPUs.
- The profile and the runs files are in the session's scratchpad, not in the repository.
