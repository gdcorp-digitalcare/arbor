# Reading while writing

The assertions this document is the detail of: [READ-1 to READ-6](quality-report.md#5-reading-while-writing-on-a-single-node) in `docs/quality-report.md`.

This is what a reader of a session costs the node's writers, and what a follower of a session's stream is given,
written down for a single node, with the SQLite store first because it is the store the owner runs. It is task Q1
of the quality plan, done the way `docs/wake-path.md` was: the promise stated, the code's behaviour derived with file
and line, every window listed with its bound, whether it is by design and which test covers it. It was derived from
the code on 2026-11-12 at commit `add169ca`. Where it and the code disagree, the code wins. Line numbers are for
that commit. It changes no behaviour; the defects it found are in the table of windows (§6), not fixed. Since then the
first of Q1's fixes is built (2026-11-13, §10): a tail heals itself from the durable outbox, which closes W9, W10 and W11;
the sections that describe the tail say so where they changed. W8 is closed too (2026-11-13): a ledger read has one
cursor, a position, and its steps are the steps of the rows it read; the sections that describe the ledger follow say
so where they changed.

## 1. The settings the bounds are written in

| Symbol | Setting | Default | Where |
|---|---|---|---|
| LP | a follower's poll (`Deps.LedgerPoll`; per request `?poll=`, 50 ms to 5 s) | 250 ms | `httpapi/server.go:315`, `:564-566`; `httpapi/ledger.go:185-186` |
| PI | the SSE keep-alive | 15 s | `httpapi/server.go:314` |
| RA | `Config.RepumpAge`: how old an unpumped outbox row is before the sweeper pumps it | 2 × lease TTL = 60 s | `runtime/node.go:43-49`, `:354-356` |
| SI | `Config.SweepInterval` | 10 × poll interval = 10 s | `runtime/node.go:40-42`, `:351-353` |
| ML | `Config.OutboxMaxLen` (a root's stream; deltas `DeltaMaxLen`) | 1000 entries | `runtime/node.go:118` |
| TTL | `Config.StreamTTL`, refreshed on every append | 1 h | `runtime/node.go:118` |
| PB | `pumpBatch`, one backlog read | 500 rows | `runtime/pump.go:24` |
| BT | SQLite `busy_timeout` | 5 s | `store/sqlite/sqlite.go:87` |
| PS | the Postgres pool (`postgres.NewPool`, no size set; the URL's `pool_max_conns` sets it): the larger of 4 and the CPUs | max(4, NumCPU) | `external.go:20`, `store/postgres/poolconfig.go`; pgx v5.11.0 `pgxpool/pool.go:19`, `:384-385` |
| RT | the Redis client (`goredis.NewClient` with only an address): read and write timeouts 5 s, pool wait 6 s, 3 retries with a 10 ms to 1 s backoff | as stated | `external.go:34`; go-redis v9.22.0 `options.go:486-563` |
| RB | a blocking Redis stream read's slice | 250 ms | `store/redis/ephemeral.go:38` |

The single-node profile runs the memory ephemeral store unless `--ephemeral redis:<addr>` is given
(`cli/root.go:206`, `cli/commands.go:244-245`, `app.go:1108-1118`), so on the owner's node a root's stream lives in
the node's process and is empty after a restart.

## 2. The promise

There is no written promise for this part of the kernel. Proposed:

> A reader never holds up a step's commit for longer than one bounded read, and a reader at the tip of a session
> costs a commit the same whatever the session's length. A follower of a session's outbox, its ledger or a root's
> tail is given every entry it may read exactly once and in position order, across any number of reconnects from
> the cursor it was last given; an outbox or ledger entry within one poll interval of its commit, a tail entry
> within one pump of its commit; and when the node can no longer give it an entry it says so with a gap frame
> rather than skip it. Every single read is one consistent snapshot, a commit in it whole or not at all; a view
> made of several reads may show parts of different moments, and says so.

Which clauses the code keeps today:

| Clause | Kept? | Why (the rows below) |
|---|---|---|
| a reader holds up a commit by at most one bounded read | No, on SQLite. A read holds the store's one mutex and its one connection for its whole length, and that length grows with the session (and, for reads from position 0, with the whole database). Nothing bounds it. A resource module's transaction on the same handle holds every kernel call. On Postgres a read costs a commit only a pool connection. | §3.1, §5, W1, W2, W3 |
| a reader at the tip costs the same whatever the session's length | No, on SQLite: the ledger read's message query and the head read every message of the session. The ledger read's separate step read is gone since 2026-11-13: a page's steps are taken from its rows (§4.6) | §4.2, W3 |
| every entry exactly once, in order, across reconnects: outbox and ledger rows | Yes. Positions become visible in order (one mutex on SQLite; one session's writes serialised on Postgres), a reconnect reads strictly after its cursor | §4.4 |
| the same for a ledger follower's steps | Yes, since 2026-11-13: a ledger read has one cursor, a position, and a page's steps are the steps of its rows; since 2026-11-21 a step is the `step` field of its row, with no `step` frame, so it is sent once with its own row whatever its commit time | W8 (closed) |
| the same for a root's tail | Yes for a tail opened with a cursor, since 2026-11-13: what its stream does not hold past the cursor (trimmed while connected, expired while away, lost with a restart) is healed from the durable outbox (§4.4). A tail opened with no cursor is from now and what the stream holds, by design | W9, W10, W11 (closed) |
| within one poll interval (outbox, ledger) | Yes, plus the read's own length, which on SQLite waits behind every writer and reader queued on the mutex | W5 |
| within one pump (tail) | Only when the pump succeeds. A failed pump waits for the sweeper: up to RA + SI. A row written outside a turn would wait the same, and no use case writes one today (W7) | W6, W7 |
| a gap frame instead of a skip | Yes: nothing durable is skipped; the gap frame is left for rows the store can no longer supply (a session archived or purged while followed, §4.4) | W9, W10, W11 (closed) |
| one read is one snapshot | Yes on every store | §4.2, §3 |
| a view of several reads says so | No: the session views compose several reads and say nothing; one visible result is a step numbered off by the steps committed between two of its reads | W13 |

## 3. The connection and locking model of each store

### 3.1 SQLite

`Open` (`store/sqlite/sqlite.go:55-101`) opens one `database/sql` handle with `SetMaxOpenConns(1)` and
`SetMaxIdleConns(1)` (`:92-94`). The DSN sets `busy_timeout(5000)`, `journal_mode(WAL)`, `synchronous(NORMAL)` and
`_txlock=immediate` (`:87`), so every transaction begins `BEGIN IMMEDIATE` and takes the file's write lock at once,
reads included. Above the handle is a Go `sync.Mutex`, `Store.mu` (`:38`, "one writer; reads are serialized too,
which the local profile can afford"). Every method of the store that touches the database, read or write, runs through `run` (the watches do not, and `Open` releases stale leases directly) (`:378-410`): it
takes `mu` (no context: a caller whose context ends while it waits still waits), checks the context once, begins the
transaction on the one connection, runs the method's statements, commits, fans the notices out to the watchers
(non-blocking sends under `watchMu`, `:618-640`) and only then releases `mu` (the deferred unlock). The package
comment gives the reason: one process per file, the memory store's logic over rows, "the simplicity is worth more
than clever SQL" (`:1-11`).

So reads and writes share one connection, and they would serialise even with more connections, because the mutex
is taken first. Go's mutex hands off in arrival order once a waiter has waited 1 ms (its starvation mode), so a
commit is not starved forever, but it waits for every call queued ahead of it, each for its own length.

The planes and the modules share the same handle without the mutex: the catalog, the directory, the secret plane
and the memory, artifacts, coding, connections, outbound, quality and schedules modules all open their stores on
`(*sqlite.Store).DB()` (`planes.go:41`, `:53`, `:66`; `artifacts_module.go:49`; `coding_module.go:480`, `:494`,
`:507`; `connections_module.go:113`; `memory_module.go:47`; `outbound_module.go:86`; `quality_module.go:75`;
`schedules_module.go:70`). The handle's comment states the rule that keeps this safe: "a module never holds a
transaction open while it waits on anything else" (`sqlite.go:123-127`). While a module's transaction or an
unclosed row set holds the connection, a kernel call that holds `mu` waits in `database/sql` for the connection
(the wait honours its context), and every other kernel call waits on `mu` behind it.

The `BEGIN IMMEDIATE` lock matters to another process on the same file: `arbor admin` beside a running node
(`OpenBeside`, `:76-79`) waits up to BT for it and then fails busy. In the node's own process there is only one
connection, so the file lock adds nothing to the mutex.

What a read costs a commit on SQLite: the read's whole length, measured below (§4.2), plus the length of every call
queued ahead of the commit.

### 3.2 Postgres

One `pgxpool.Pool` of PS connections (`external.go:16`), shared by the kernel, the catalog, the directory, the
secret plane and the modules (`(*postgres.CoordinationStore).Pool()`, `store/postgres/coordination.go:108`). The work
and evict listeners each hold a connection of their own outside the pool (`coordination.go:915-948`). A commit is
one statement, the `commit_step` procedure (`coordination.go:584-596`), retried by `retry`; it reads nothing outside
that statement. Every procedure that allocates a position for a session's row takes that session's row first, so
one session's writes serialise and its positions commit in allocation order (`sql/002_procs.sql:24-30`). Verified
procedure by procedure on 2026-11-14: each of `commit_step`, `insert_message`, `append_events`, `join_participant`,
`leave_participant`, `identify_participant`, `advance_clock`, `ensure_root_instance`, `terminate_subtree`,
`terminate_session`, `kill_subtree` and `fork_session` holds the session's row (`FOR NO KEY UPDATE`, or `FOR UPDATE`)
before its first `nextval` or its first insert whose position defaults to one (`message.seq`, `ledger_event.pos`);
`sweep` takes the rows of every session it may write in, in id order, and each again before it writes there. The
helpers that allocate (`_insert_message`, `_bounce`, `_transition`, `_deliver`, `_maybe_close_session`,
`_terminate_by`, `_terminate_subtree`, `_insert_binding`) are called only from those, or from `create_session`.
`create_session` and `import_session` (whose positions are drawn beforehand in `store/postgres/import.go`) take no
lock: nobody can read the session until they commit. The order holds within one session only: the positions are one
sequence for the store, and two sessions' commits interleave in it. `LedgerSince` and `SessionSnapshot` run in a read-only repeatable-read
transaction (`coordination.go:1397-1407`, `:1562-1568`); `LedgerEvents`, `StreamBacklog` and
`OutsideSince` are single statements on the pool. Reads take no row locks, so a read costs a commit nothing but a
pool connection while it runs; when PS connections are busy, a commit waits in the pool's acquire, bounded only by
its context. A long repeatable-read transaction also holds back vacuum, which this document does not follow.

An instant reaches Postgres at the microsecond on every path (2026-11-16). A time reaches a procedure by two
roads: as a parameter, which pgx cuts down to the microsecond, and inside a JSON row, whose text Postgres rounds to
the microsecond. A clock with nanoseconds (Linux's) made the same instant two different ones, one microsecond
apart when its sub-microsecond part was above half a microsecond (600 ns and 999 ns failed; 500 ns did not,
Postgres rounding the half to even), so a message due at the call's now was not due at it: `insert_message` raised no
work notice and a claim or a peek at that instant did not hand the message. The store now cuts every instant it puts in a
JSON row to the microsecond, as pgx does a parameter (`usec`, `tsp`, `tsq` and `usecs` in `store/postgres/coordination.go`, `usec` in
`import.go`; `TestEveryTimeInTheJSONIsAtTheMicrosecond` fills every time of the types a row is built from and of the
import's rows, so a field added later is checked without a line), and a time read back is at the microsecond
(it was rounded before). The procedures are untouched; their comparisons of a stored time with a call's now meet at
one resolution. The contract's `Inbox/…DueNow…` cases hold every store to it. Cutting down has one consequence, on
Postgres only: a message due later within the same microsecond as the call's now (by less than a microsecond) is
handed at that now, less than a microsecond early; a message due a microsecond or more later is not
(`Inbox/AMessageDueAfterNowIsNotDueAndRaisesNoNotice` pins that). The archive's record goes the same way (`archiveRecord`).

### 3.3 Memory

One `sync.Mutex` over everything (`store/memory/coordination.go:17-22`); every method is one critical section. Its
`ledgerSince` walks every message and every outbox row of the whole store, every session's (`:2577-2600`), so its
cost grows with the store, not the session. It is the store of the unit tests and of `arbortest`, where the
harness's repeated reads met it (§7, item 1).

### 3.4 The ephemeral stores

Memory (`store/memory/ephemeral.go`): one mutex; `AppendStream` refuses an explicit id not greater than the
stream's last (`:183-187`), trims to MaxLen (`:202-204`), sets the expiry (`:205`) and signals the blocked readers
(`:206-212`); an expired stream is dropped at its next touch and a new one starts with no last id (`:158-168`).
Redis (`store/redis/ephemeral.go`): `XADD` with an exact `MAXLEN` and then `PEXPIRE`, two round trips (`:57-91`);
a blocking read in slices of RB that re-checks its context (`:113-160`). Both answer a cursor below the stream's
first entry with what remains after it, silently.

## 4. The paths

### 4.1 A step's commit on SQLite

`turnRun.commit` (`runtime/turn.go:1391-1473`):

1. `commitCtx` (`:1130-1139`): the step's context, or for a shutdown a detached one bounded by 5 s.
2. `keepState` (`:1400-1409`, `:1500-`): the state document put into the blob store before the commit, outside any
   store lock.
3. `began := Clock.Now()` (`:1423`), read before the store call, so it includes no wait. It becomes the step's
   `committed_at`.
4. `CommitStep` (`store/sqlite/coordination.go:919`) through `run`: `mu`, then `BEGIN IMMEDIATE` on the one
   connection; the checks (the agent row, this epoch's steps, an end's expansion over the session's agents, the
   spawns, the bindings, the address rule, each consumed message, each withdrawal: `:927-1073`); the writes (for
   each consumed message a position from `ledger_pos` (`UPDATE … RETURNING`, `sqlite.go:437-447`), the message
   marked, an `actor_ledger` row; the meter; the step row with `committed_at = began`, `:1206-1208`; the sends,
   spawns, outbox rows (`:1282`), the binder's deliveries, a close and its outcome (`:1512`, `:1519-1540`); the
   `write_end` row, `sqlite.go:452-465`); `COMMIT`; the notices. `mu` and the file's write lock are held from the
   first statement to the end of the fan-out.
5. The metrics: `Committed(began → end)` (`turn.go:1438-1440`), so the commit histogram holds the mutex wait and the
   work together.
6. `act.stamp()` (`:1461`), then the pump when the step sent outside or closed the actor (`streamBound`,
   `:1466-1468`, `:1567-1577`), then `sessionMayHaveClosed` (`:1469-1471`). The turn's next step, or its end, waits
   for both.

How long step 4 holds the store is measured on its own in §4.6, from the store's counters: for a small step
(one entry recorded, its state, one reply to the outside) about 0.7 to 0.95 ms of work, beside a wait for `mu` that
is a few hundred nanoseconds when nothing else holds it. `docs/load/2026-11-09.md` gives the commit histogram with
the wait included: on SQLite p50 4 ms and p99 23 ms at 10 sessions, p50 140 ms and p99 489 ms at 200 sessions,
against p99 under 30 ms on Postgres at 200.

### 4.2 The reads, and what each holds

Every read below is one SQLite `run`, so it holds `mu` and the connection for its whole length. The holds in the
last column were measured on 2026-11-12 with a throwaway test (deleted; method in §4.6): a file database in a
temporary directory, sessions seeded by `coordtest.SeedConversations` (each turn of its two actors writes nine
positions), each read called 20 times and averaged by the wall clock. They are throwaway figures, this laptop's, to
show the shape, not a bound. The tip ledger read is measured again in §4.6 by the store's own counters, as a
follower's poll over HTTP makes it, and holds longer there: about 2 ms at 1,005 positions and 6.7 to 8.6 ms at
9,006 (against the 3.6 ms below).

| Read | What it reads | Plan (SQLite `EXPLAIN QUERY PLAN`) | Measured hold, own session 20 / 200 / 1000 turns (183 / 1803 / 9003 positions), no others; then 20 and 1000 turns beside 200 other sessions |
|---|---|---|---|
| `LedgerSince` from 0, limit 200 (`coordination.go:1950-2004`) | every message, outbox row, event and step past the position, sorted and cut to the limit in Go (`:1997-2000`) | messages by `message_session_idx (session_id)`, every message of the session (the `seq > ? OR processed_pos > ?` is not indexed); outbox and steps by position over every session's rows past it | 0.37 / 2.4 / 12.4 ms; 0.72 / 13.9 ms |
| `LedgerSince` at the tip, limit 200 | the same past the head | as above: still every message of the session | 0.11 / 0.28 / 1.05 ms; 0.13 / 1.09 ms |
| `SessionSnapshot` as `ReadLedger` asks it at the tip (`read_ledger.go:77-78`, `parks.go:45-48`): session, agents, head, ledger, steps, every park event, every unprocessed wake (`coordination.go:2061-2129`) | the above, plus `head` (`:2131-2140`: every message of the session again) and `stepsSince` (`:2030-2055`; gone since 2026-11-13: the page's steps are taken from its step rows, §4.6) | `stepsSince`: `SCAN t`, every step row in the database, then a temporary B-tree for its order | 0.29 / 0.90 / 3.6 ms; 0.31 / 3.8 ms (throwaway; a follower's poll measured at about 2 ms at 1,005 positions and 6.7 to 8.6 ms at 9,006, §4.6) |
| `SessionSnapshot` as `ReadOutbox` asks it at the tip (`read_outbox.go:87`) | session, agents, head, `outsideSince` past the position (`binding.go:466-546`) | outbox by position; posts by the session index | 0.14 / 0.32 / 1.1 ms; 0.15 / 1.2 ms |
| `SessionSnapshot` with no part (the tail's `ByID`, each judged tail frame, `arbortest`'s mark) | session, agents, head | head: every message of the session | 0.09 / 0.27 / 1.1 ms; 0.10 / 1.1 ms |
| `SessionSnapshot` whole, as the archive asks it (`archive_session.go:127`, `:455`) | the whole ledger, the whole exchange with the outside, the bindings | as the rows above, from position 0 | 0.60 / 3.4 / 16.4 ms; 2.2 / 19.5 ms |
| `StreamBacklog` for one session, limit 500 (`binding.go:355-427`) | every unpumped outbox row not for no one, then the session's stream bindings, matched in Go; the limit counts matches only (`:420-422`) | `SCAN o`: every outbox row of the database (since 2026-11-13 a seek per actor a stream carries of `outbox_unpumped_agent_pos_idx`, flat in the session's length, §4.6) | 0.08 / 0.33 / 1.5 ms; 1.3 / 2.9 ms |
| `MarkDelivered` (`binding.go:430-445`) | one binding, one outbox row, one binding update | by keys | not measured |
| `ActorLedger` (`actorledger.go:69`) | one actor's rows by index | a seek (`actorledger_bench_test.go`) | not measured here |

Who calls them, and how often:

| Caller | Store calls | Cadence | Ref |
|---|---|---|---|
| the ledger read and its follow (`ReadLedger.Do`) | one `SessionSnapshot` as above | once, then every LP per follower, at once while pages are full | `usecase/read_ledger.go:58-86`; `httpapi/ledger.go:193-279` |
| the outbox read and its follow (`ReadOutbox.Do`) | one `SessionSnapshot` (outside) | once, then every LP per follower, at once while pages are full | `usecase/read_outbox.go:71-98`; `httpapi/outbox.go:100-157` |
| a root's or an agent's tail | one bare snapshot at the open (`Tail.ByID`), one per entry not for everyone or a `call_waiting` for a caller who is not privileged (`outboxFrame`), and the ephemeral store's blocking reads | per open; per such entry | `usecase/tail.go:52-71`, `:140-160` |
| `GetSession` | a snapshot (the stuck reads), then for a closed session `LedgerSince` for its outcome (from head − 16, no limit), then for a fork `LedgerSince` pages of 1000 | per request | `usecase/get_session.go:20-60`, `:79-125` |
| the session views (`SessionViews.read`) | `GetSession`, the costs read, then `ReadLedger` of the last 500 rows | per request | `usecase/session_views.go:427-470` |
| the step page, the activity view, the step view | `ReadLedger` in pages of 1000 from position 0 to the end, each page its own snapshot; on SQLite each page re-reads everything past its position, so a session of N rows costs about N²/1000 row reads in all, each page a separate hold | per request | `usecase/session_ledger.go:468-525`, `session_activity.go:110-126`, `session_step.go:428-457` |
| the app's sessions view, the activity read | a snapshot with up to 10,000 steps per session listed | per request | `usecase/read_view.go:555`, `usecase/activity.go:72` |
| the spend record | a snapshot with every step | per session it records | `spend_record.go:171` |
| the archive, and an archive file of a running session (an operator's download, a quality case's capture) | the whole snapshot, then `ActorLedger` per actor, then for the archive `ArchiveSession` | per archive or download | `usecase/archive_session.go:125-170`, `:176-195`, `:455-466` |
| the quality module's monitors | `GetSession` and `LedgerSince` per followed live session | per monitor read | `quality_module.go:131-138` |
| the outbound module | `StreamBacklog` of a session with no limit; `OutsideSince` in pages of 500 when a cursor fell behind its stream | per check | `outbound_module.go:98`, `:118-140` |
| the supervisor loop | `LedgerSince` in pages of 1000 | per supervisor read | `loop/supervisor.go:312` |
| the pump and the sweeper | `StreamBacklog`, `MarkDelivered` per entry | after every stream-bound commit; every SI | `runtime/pump.go:30-37`, `:107-144` |
| `arbortest`'s waits | a bare snapshot every 10 ms per wait, and a full `ReadLedger` when the mark moved or every 25th read | while a test waits | `arbortest/watch.go:13-19`, `:55-58`, `:84-93` |

Nothing interrupts a SQLite read once it holds `mu`: `run` checks the caller's context only before it begins
(`sqlite.go:384-386`), and the statements are issued without a context (`t.Query(…)`, for example
`rows.go:370`). Whether `database/sql` ends such a transaction early when the context given to `BeginTx` ends was
not determined (§9, question 2).

### 4.3 The stream pump

The pump runs in the turn, in `commit`, after the store call returned (`runtime/turn.go:1466-1468`), on the step's
context (`:869`; the unpark's commit is detached, `:1977`). `pump` (`runtime/pump.go:30-37`) reads the session's
backlog (`StreamBacklog`, at most PB rows) from the coordination store, and `deliver` (`:44-87`) appends each entry
to the root's stream in the ephemeral store under the id `{pos}-0` (`:60-61`) and then marks it delivered in the
coordination store (`:67`), one transaction each. The first failure on a binding stops that binding for this pump
(`:62-66`, `:67-71`), so a later entry never overtakes an earlier one; an id conflict counts as delivered (`:62`).
Nothing in the pump has its own deadline. Each entry carries the stream field `prev`
(2026-11-13): the position of the stream's previous row, delivered or not, whoever either is addressed to, `0` for the
stream's first. The store computes it when it reads the backlog (`domain.StreamEntry.Prev`, from the store's own rows) and
`domain.StreamFields` writes it, so `deliver` writes it with no change of its own; a tail compares it with its cursor to find
a hole in what it read (§4.4).

What the turn waits for, in order: one backlog read and, per entry, one append and one mark. On SQLite each of those
store calls queues on `mu` like any other (§3.1). On the memory ephemeral store an append is a map write under a
mutex. On Redis an append is two round trips, each bounded by RT; one failing append per binding per pump. A pump
slower than the stall timeout (2 min) would let the watchdog abort the turn, since the last stamp is before it
(`turn.go:1461`); this was read, not tested. A failed or slow pump never undoes the commit: the step is in the
ledger, and the row stays unpumped.

The live stream (token deltas, tools' progress) is written from inside the turn too: each fragment is one
`AppendStream` in the model's streaming path, best effort, a failure logged and dropped (`turn.go:2060-2096`).

A row left unpumped is pumped by the sweeper once it is older than RA (`pump.go:128`), at its next tick (SI), and a tick drains the backlog within its budget (§4.6, *The sweeper's pass*). The
sweeper runs the store's sweep, the owed lifecycle calls and the retention first (`:114-126`), so a long retention
pass (archives and purges, §4.5) delays the repump.

Postgres serialises one session's writes, and SQLite all of them, so two pumps of one session never see a later
row without an earlier one, and the conflict rule cannot drop an entry between them. Every stream has one binding,
the exposed root's `StreamBinding` (`domain/binding.go:361-368`; a subscription binds only its own actor,
`:386-387`), so the per-binding stop is a per-stream stop.

### 4.4 The follows and their cursors

| Follow | Reads | Cursor | What a reconnect is given | Ref |
|---|---|---|---|---|
| outbox, `GET …/outbox?follow=true` | `ReadOutbox` every LP (at once while a page is full); deltas of the exposed actors from the moment each is watched | `after`: the frame's `id` is the entry's position; the node's `Next` counts hidden entries too | every entry the caller may read strictly after `after`, from the durable store, in position order; no deltas from before | `httpapi/outbox.go:47-157`; `usecase/read_outbox.go:102-131` |
| ledger, `GET …/ledger?follow=true` | `ReadLedger` every LP; `session` and `agent` frames when they change (an agent: status, phase, epoch, lease holder, turn count, task status, retry or park appearing, held calls, `receiving`: it flips at a claim, a release or the clock passing a lease's expiry, so at the poll that notices); deltas from the open | `after` (a position), its one cursor: the `id` of the last `ledger` frame; a request that names `after_step` is refused (`req.invalid.params`, field `after_step`) | ledger rows strictly after `after`, rows alone (a step is the `step` field of its `step` row, with its `pos`; no `step` frame); the session and every agent again | `httpapi/ledger.go` (`readLedger`, `followLedger`); `usecase/read_ledger.go` (`ledgerPage`); `domain/snapshot.go` (`StepsOfRows`) |
| a root's or an agent's tail, `GET …/events` | the root's stream and its live stream in the ephemeral store, blocking; the stream's rows in the coordination store when it heals | `cursor`: a stream id `{pos}-0` | with a cursor: every durable entry strictly after it, once, in order: what the stream does not hold (a cursor below its first entry, a stream empty or gone) healed from the store first, then the stream's; with none: from now, and what the stream holds | `httpapi/sse.go` (`streamAgent`); `usecase/tail.go` (`Read`, `healPage`) |

The clients: `@arbor/client`'s `follow` reconnects with the last `id` it saw as `after` (outbox) or `cursor`
(tail), and sends `Last-Event-ID` beside it (`client/src/follow.ts:146-152`); the node reads only the query, so the
header changes nothing. The CLI's reader keeps the last id and reopens with it, `after` for the outbox and the ledger
(`cli/http.go`, `streamCursor`).

What the node guarantees them:

- Outbox and ledger rows: no gap and no duplicate. A row's position is allocated inside its transaction. On SQLite
  transactions run one at a time, so a read never sees a position without every lower one; on Postgres the same
  holds within a session (§3.2); on memory one mutex. The cursor is strict. The entries a caller may not see are
  read again after a reconnect from the last visible one and stay hidden.
- Ledger steps: no gap and no repeat, since a follow sends rows alone (2026-11-21). There is no `step` frame: a step
  is the `step` field of its `step` row's `ledger` frame, at the row's position (`TurnStep.Pos`). The rule, in a
  client's words: a `ledger` frame's `id` is the cursor, and a step is read from its row, so a connection cut anywhere
  resumes from the last `ledger` id it read and is sent every row after it, every step once. The follow once sent each
  step twice, in its row and in a `step` frame just before the row's `ledger` frame, so that a cut between the two
  repeated a step and a reader dropped it by `pos`; the frame carried nothing the row did not, and it is gone
  (`TestALedgerFollowSendsNoStepFrameAndEachStepOnceAsItsRow`,
  `TestALedgerFollowCutAfterAnyFrameAndResumedHoldsEveryStepOnce`, which cuts after each frame of a page in turn). A
  page's steps are the steps of the rows it read, those with positions in (after, the page's last position], taken
  from the rows themselves in the same snapshot (`domain.SnapshotQuery.StepsOfRows`): a step is sent exactly when its
  row is, whatever its commit time (W8, closed 2026-11-13). This rests on a ledger reader
  being given every row of the session: no caller's filter hides a row from the ledger read
  (`TestEveryLedgerReaderIsSentEveryStepOnce` pins it for each kind of ledger reader).
- The tail, as built on 2026-11-13: a tail is a cache of the durable outbox, not its source of truth. A tail opened
  with a cursor is sent every durable entry after its cursor, exactly once and in order, however long it was away and
  whatever happened to the stream; only deltas, which were never durable, may be skipped. The node keeps it so itself:
  - At the open (one `StreamInfo`, as before): when the stream is empty or gone, or the cursor is below its first
    entry, the tail heals: it reads the stream's rows after the cursor from the store (`StreamBacklog` with `Session`,
    `Stream`, `After` and `Delivered`: delivered or not), a page of `TailHealPage` (100) rows at a time, up to the
    stream's first entry (or, for an empty stream, up to what the store holds), and then reads the stream.
  - Connected: each entry read from the stream carries `prev` (§4.3). A `prev` past the cursor is a hole (a trim past a
    slow reader); the rows after the cursor and before the entry are healed from the store, then the entry is sent.
    A `prev` at or below the cursor proves nothing was missed and costs nothing. An entry with no `prev` is "not
    known": the store is asked for the rows between, never taken for "no hole". The period's look of 2026-11-12
    (`tail_behind`) is gone.
  - A healed row is made the frame the stream would have given (the fields the pump writes, `domain.StreamFields`) and
    judged as a stream entry is: an entry addressed to someone else is hidden while still moving the cursor.
  - Exactly once at the seam: a heal reads rows strictly after the cursor and strictly before the entry in hand, the
    cursor moves to each row as it is read, and the stream is read strictly after the cursor, so a row both healed
    and on the stream is sent once, and a row the pump appends later at or below the cursor is never read.
  - Paged and bounded: the store is held for one page, never a whole catch-up (on SQLite each page takes the store's
    lock once); each page's frames go to the writer before the next page is read, so the keep-alive and a client's
    going are seen between pages.
  - The gap frame is the last resort: it is sent when the store cannot supply a row an entry's `prev` names, which
    happens only when the session's rows left the kernel's tables while it was followed (archived or purged; a tail
    on an archived session is refused at its open). The client's handling of it is unchanged.
  - A tail opened with no cursor never heals: it means from now and what the stream happens to hold, even when the
    stream is empty or gone; a client that wants history reads the outbox. `arbor run`'s follower and `arbortest`,
    the other readers of `Tail.Read` beside the A2A stream, read the stream alone, as before.
  - An Agent2Agent stream (`SendStreamingMessage`, `SubscribeToTask`; `httpapi/a2a_stream.go`) heals the same way,
    at its open and while connected, and emits the same `tail_healed` and `tail_gap` events. Its cursor is never
    the client's (the protocol gives it none): it starts at the session's ledger head as the edge read the task,
    before the post, so it is sent every durable event of the task after that read, once and in order, and none at
    or below it (its history, or a row whose pump failed and that the sweeper repumps later, which a start at the
    stream's end once sent as new). The task it sends first is the task as of the same read. A gap frame is no A2A
    event: the stream goes on until the task actor's end closes it. It is not listed among the followers (§8).
  - An Agent2Agent push config, a run-time target of the outbound module (`httpapi/a2a_push.go`), starts at the
    same position: the session's ledger head in the task's read. The module reads its stream after that position,
    and its catch-up from the outbox (when the stream starts past the cursor) reads after it too, so the receiver
    is pushed none of the task's history; a start at the stream's end, 0 on an empty or gone cache, once pushed it
    all. An ingress's declared target opens at 0 with its session and keeps its cursor in the module's store, so a
    flushed cache sends it what it had not delivered and nothing again.
- Deltas: never replayed, by design (`httpapi/outbox.go:20-23`, `sse.go:28-32`).

When an entry appears: an outbox or ledger row at the follower's next poll after the commit, at most LP plus that
read's own length; a tail entry when the pump appends it, at once for a blocked reader (memory: the append signals
it, `ephemeral.go:206-212`; Redis: the blocking read returns on an append), and after RA + SI when the pump failed.

A slow follower costs a writer nothing: every follow reads into memory and closes its read before it writes a frame
(`outbox.go:108-115`, `ledger.go:203-239`, the tail's reader goroutine in `sse.go`). A tail's slow reader only
falls behind its stream, and is healed when it reads again (W9, closed).

### 4.5 Archive and purge beside live work

An archive runs from the sweeper's retention pass or an operator's call. `ArchiveSession.attempt`
(`usecase/archive_session.go:125-170`) reads the closed session whole in one snapshot, each actor's own ledger in
one call each, writes the file to the blob store, and then `ArchiveSession` (`store/sqlite/coordination.go:1783-1820`)
checks the head has not moved and removes the rows (`removeRows`, `:1823-1863`), retried up to 3 times when the head
moved (`archive_session.go:74`). A purge is `DeleteSession` (`:1757-1781`), one transaction removing the same rows.
On SQLite each of these holds `mu` for a length that grows with the session (the whole snapshot measured above:
16 to 20 ms at 9003 positions); the read of an archive file of a running session (`:455-466`) does the same to a
session that is still writing. A follower of a session that is archived meanwhile reads on from the archive file
(`snapshotOf`, `:365-381`); one that is purged is answered not found and its client stops (`client/test/follow.test.ts`,
"a session purged while followed ends the follow").

### 4.6 How the measurements were made

**The measured table.** A commit's wait on the store's mutex beside ledger followers of one session, read from the
store's own counters (`(*sqlite.Store).Contention`, §8) with the wall clock, on 2026-11-12 on the owner's M5 Pro
(64 GB, Go 1.27.1, macOS), with nothing else running on the store. Reproduce it with:

```
go test -tags measure -run '^TestMeasureCommitWaitBesideLedgerFollowers$' -count=1 -v -timeout 30m ./tests/load/
```

(`tests/load/measure_test.go`, build tag `measure`, so no suite runs it; it asserts nothing about the values.) Each
run seeds a fresh SQLite file with one session of two actors through the store's own calls
(`coordtest.SeedConversations`: real `ClaimAgent` and `CommitStep` calls, nine positions a turn; then each actor takes
what is still due, so the node finds no work), to 1,005 or 9,006 ledger positions. It reopens the file with the wall
clock (`arbortest.OpenSQLite`), boots a node on it (`arbortest.New`, its clock standing at the seed's origin so its
sweep closes nothing), opens 0, 1 or 4 ledger follows over HTTP as an operator (`GET …/ledger?follow=true`, the
default poll of 250 ms, each read by a client that reads everything it is sent), and waits until every follow's
cursor (the registry's, §8) is at the head. Then it makes 200 commits of the root, one every 10 ms (a claim, then a
one-step turn: an entry recorded, its state, one reply to the outside; two positions each), and reads the growth of
`CommitStep`'s count, its summed wait for the mutex and its summed work; the largest wait is the store's maximum
since it was opened, which only these commits reached (the node commits nothing). Each cell is run three times: the
table gives the median of the runs' mean wait and work, the largest wait of any run, and the median of the follows'
reads' mean work (`SessionSnapshot` during the commits, one per poll).

| Ledger positions | Followers | Commit: mean wait on the mutex (median of 3) | Commit: largest wait (of 3) | Commit: mean work (median of 3) | A follower's read at the tip: mean work (median of 3) |
|---|---|---|---|---|---|
| 1,000 (1,005) | 0 | 105 ns | 417 ns | 950 µs | none |
| 1,000 (1,005) | 1 | 104 ns | 425 µs | 892 µs | 2.39 ms |
| 1,000 (1,005) | 4 | 113 ns | 3.02 ms | 870 µs | 1.92 ms |
| 9,000 (9,006) | 0 | 107 ns | 709 ns | 920 µs | none |
| 9,000 (9,006) | 1 | 106 ns | 417 ns | 932 µs | 8.64 ms |
| 9,000 (9,006) | 4 | 58.0 µs | 14.2 ms | 690 µs | 6.66 ms |

The trend: a commit that lands while a follower's poll holds the store waits for the rest of that read (and of any
queued ahead of it), and the read grows with the session (about 2 ms at 1,000 positions, 7 to 9 ms at 9,000), so the
largest wait grows with the session's length (3.0 ms at 1,000 positions and 14.2 ms at 9,000 with four followers,
under a microsecond with none) while more followers make a meeting likelier (with one follower at 9,000 positions no
commit of the three runs met a read). The mean stays small because at the default poll the follows hold the store a
few percent of the time and most commits find it free, so a run's mean depends on whether a commit met a read at all
(at 9,000 positions with four followers two runs did, means of 100 µs and 58 µs, and one did not, 95 ns).

**The backlog read, with rows to deliver and with none** (2026-11-13, the same machine, Go 1.27.1, macOS). One
`StreamBacklog` of one session as the pump asks it after every commit that wrote for the outside
(`StreamQuery{Session, Limit: 500}`, `runtime/pump.go`). On SQLite it is read 300 times on a fresh file per cell, its
mean work from the store's counters, the median of three runs; Postgres is below the table. Reproduce it with:

```
go test -tags measure -run '^TestMeasureBacklogReadWithRows$' -count=1 -v -timeout 30m ./tests/load/
```

(`tests/load/measure_test.go`; it asserts nothing about the values.) The session's root is exposed, so it has a stream
binding, and the rows are seeded through the store's own calls in seven shapes (the seventh, *burst*, below the table): *none*, a reply every turn and all of
them delivered (the read that finds nothing); *one*, the same with the last reply just written and not delivered (its
`prev` the turn before's reply); *far*, the stream's previous row at the session's start with only messages, events and
steps between; *among*, *far* with an outbox row for no one in every turn between (the longest backward search for a
`prev`); *first*, the stream's first row with nothing before it (the search down to position zero); and *unbound*, a
root that is not exposed, whose reply every turn is a row no stream carries and that is never delivered (§9 question 4:
the shape `coordtest.SeedConversations` writes). Before is the code of `40db5469`, after that of `a873b10a` (two partial
indexes by actor and position, `outbox_agent_pos_idx` and `outbox_unpumped_agent_pos_idx`, and a session's read made a
seek per actor a stream can carry).

| Store | Ledger positions | When | none | one | far | among | first | unbound | burst |
|---|---|---|---|---|---|---|---|---|---|
| SQLite | 1,000 (1,005 to 1,149) | before the index | 82 µs | 328 µs | 198 µs | 222 µs | 196 µs | 321 µs | 656 µs |
| SQLite | 1,000 | after | 106 µs | 301 µs | 181 µs | 185 µs | 175 µs | 29 µs | 629 µs |
| SQLite | 9,000 (9,006 to 9,150) | before the index | 184 µs | 429 µs | 198 µs | 397 µs | 197 µs | 1.97 ms | 763 µs |
| SQLite | 9,000 | after | 106 µs | 302 µs | 182 µs | 176 µs | 176 µs | 30 µs | 632 µs |
| Postgres | 1,000 | main (no `prev`) | 60 µs | 191 µs | 185 µs | 189 µs | 183 µs | 154 µs | 1.61 ms |
| Postgres | 1,000 | a search a row (`56011199`) | 78 µs | 10.4 ms | 617 µs | 579 µs | 458 µs | 139 µs | 2.34 s |
| Postgres | 1,000 | one pass a page (`5cf7b803`) | 88 µs | 617 µs | 564 µs | 586 µs | 419 µs | 178 µs | 2.59 ms |
| Postgres | 9,000 | main (no `prev`) | 54 µs | 188 µs | 186 µs | 262 µs | 183 µs | 797 µs | 1.67 ms |
| Postgres | 9,000 | a search a row (`56011199`) | 113 µs | 691 µs | 594 µs | 704 µs | 427 µs | 839 µs | 14.7 s |
| Postgres | 9,000 | one pass a page (`5cf7b803`) | 139 µs | 638 µs | 553 µs | 686 µs | 418 µs | 810 µs | 2.38 ms |

Before the indexes every shape's read walked the outbox's key past its position, every session's rows, so the read that
finds nothing and the search for a far `prev` grew with the outbox (and the unbound rows were decoded and matched again
by every read); after them every cell is the same at 9,000 positions as at 1,000, and only the read that finds nothing
in a small session costs a little more (82 to 106 µs, the per-actor setup). The read that finds nothing, the pump's own
read after every commit, is flattened: 184 µs to 106 µs at 9,000 positions here, and from 1.97 ms to 30 µs in the
unbound shape, where every reply waits forever in the backlog, the shape of the throwaway measurement made in this change's review of
the same read (0.32 ms at 1,000 positions and 2.17 ms at 9,000 on main).
Every session's read, the sweeper's, walked the outbox's key until the sweeper's index below; on SQLite it now reads the
partial index of undelivered rows, on Postgres it still walks the outbox (below).

*burst* is one commit that wrote 120 lines and, every tenth, a whisper to each of two participants (144 rows, none
delivered), after a reply every turn, all delivered: the shape of `tests/scenarios`' `OutboxRebuild`. The Postgres rows
are an embedded Postgres 17 through the store's own calls, timed by the wall clock around each call (the Postgres store
keeps no counters), the median of three runs of 100 reads after 20 that are not timed (a plpgsql statement is planned on
its first calls on a connection, then kept, as on a node's long-lived pool); the row of `56011199` is one run of 10 reads
after 10, since a burst's read took seconds there. Reproduce them with
`go test -tags measure -run '^TestMeasureBacklogReadOnPostgres$' -count=1 -v -timeout 60m ./tests/load/`
(`MEASURE_PG_PROC=main` reads with main's procedure, copied into the test). On Postgres the first `prev` (`56011199`)
called a search for each row it returned, and each search ran the binding test on every earlier row of the actor before
it sorted them: a burst of N rows cost N such searches, 2.3 s at 1,000 positions and 14.7 s at 9,000, which made
`OutboxRebuild` take 7.4 s instead of main's 1.1 s and time out on a loaded runner. Computed in one pass a page
(`b4a7934c`, `7fae6b30`, `5cf7b803`: the page's rows, the stream's other rows in the page's range, one search for the
row before the page, `lag` over them) a burst's read is 2.4 to 2.6 ms, about 1 ms more than main's read without `prev`,
the same at 9,000 positions as at 1,000, and `OutboxRebuild` takes 1.1 s. A read that returns rows still pays about
0.4 ms more than main's, the one search for the row before the page (a plpgsql call over the stream's actors); the read
that finds nothing is within 90 µs of main's.

**The sweeper's backlog read** (2026-11-13, the same machine, Go 1.27.1, macOS; the code before the sweeper's index,
below). The read the node makes every sweep
tick, every session's outbox rows not yet delivered and older than the repump age
(`StreamQuery{OlderThan: now - RepumpAge, Limit: 500}`, `runtime/pump.go`, `Sweep`; the age is the default one
minute). Each database holds 50 sessions of a root and a peer exchanging notes, nine positions a turn, the root
replying to the outside every turn, written through the store's own calls (`CreateSession`, `ClaimAgent`,
`CommitStep`, `MarkDelivered`), to about 1,000 or about 9,000 ledger positions in the whole database (two turns a
session, or twenty), in six shapes: *clean*, every reply delivered; *few*, clean with the last reply of 5 sessions not
delivered, older than the age; *unbound-10* and *unbound-50*, 5 or 25 of the 50 roots not exposed, so their replies
(10% or 50% of the outbox's rows) are rows no stream binding carries, never delivered, the other rows delivered; *old*,
47 sessions closed 30 days before the read (each root's outcome row delivered as well) and 3 live sessions written in
the last seconds, their last reply not delivered and younger than the age; *old-unbound*, *old* with 5 of the closed
roots not exposed (10% of the rows). Times are the median of three runs of the mean of 300 reads (SQLite, its work from
the store's counters) or 100 reads (Postgres, the wall clock around the store's call), after 20 reads not timed, on one
seeded database per cell; the Postgres database is `ANALYZE`d after the seed, the SQLite one is not (the store never
runs it). Reproduce it with:

```
go test -tags measure -run '^TestMeasureSweeperBacklogRead$' -count=1 -v -timeout 30m ./tests/load/
go test -tags measure -run '^TestMeasureSweeperBacklogReadOnPostgres$' -count=1 -v -timeout 60m ./tests/load/
```

(`tests/load/measure_sweep_test.go`; it asserts nothing about the values.) *Rows touched* on SQLite is two counts: the
rows the access path visits, counted with a `count(*)` over the predicate of the path the plan names (for a walk of the
outbox's key from position 0, every outbox row), not read off a counter; and the rows the statement hands the store's
loop, counted by running the store's statement (copied into the test, its export being the store package's own tests')
in the store's chunked loop. Each row handed to the loop is decoded and run through the binding match once
(`streamMatcher.of`), so that count is also the binding matches. On Postgres the figures are from `auto_explain`
(`ANALYZE`, `BUFFERS`, nested statements) of the procedure's own query on a connection that had made 20 reads before,
so its kept plan: the rows the outbox's scan passed and the rows its filter removed, the buffers of the whole query, the
probes of the session's stream bindings (the lateral's loops, one per row that passed the filter), and the function
calls of one read (`track_functions`, `pg_stat_get_xact_function_calls`).

| Store | Ledger positions (head) | Shape | Outbox rows | Returned | Mean (median of 3) | Rows touched | Binding matches | Buffers hit |
|---|---|---|---|---|---|---|---|---|
| SQLite | 1,000 (1,100) | clean | 100 | 0 | 63 µs | 100 visited, 0 handed | 0 | |
| SQLite | 1,000 (1,100) | few | 100 | 5 | 602 µs | 100 visited, 5 handed | 5 | |
| SQLite | 1,000 (1,100) | unbound-10 | 100 | 0 | 266 µs | 100 visited, 10 handed | 10 | |
| SQLite | 1,000 (1,100) | unbound-50 | 100 | 0 | 1.06 ms | 100 visited, 50 handed | 50 | |
| SQLite | 1,000 (1,073) | old | 97 | 0 | 62 µs | 97 visited, 0 handed | 0 | |
| SQLite | 1,000 (1,073) | old-unbound | 97 | 0 | 264 µs | 97 visited, 10 handed | 10 | |
| SQLite | 9,000 (9,200) | clean | 1,000 | 0 | 125 µs | 1,000 visited, 0 handed | 0 | |
| SQLite | 9,000 (9,200) | few | 1,000 | 5 | 839 µs | 1,000 visited, 5 handed | 5 | |
| SQLite | 9,000 (9,200) | unbound-10 | 1,000 | 0 | 443 µs | 1,000 visited, 100 handed | 100 | |
| SQLite | 9,000 (9,200) | unbound-50 | 1,000 | 0 | 1.68 ms | 1,000 visited, 500 handed | 500 | |
| SQLite | 9,000 (9,173) | old | 997 | 0 | 125 µs | 997 visited, 0 handed | 0 | |
| SQLite | 9,000 (9,173) | old-unbound | 997 | 0 | 427 µs | 997 visited, 100 handed | 100 | |
| Postgres | 1,000 (1,100) | clean | 100 | 0 | 86 µs | 0 passed, 100 removed | 0 probes | 3 |
| Postgres | 1,000 (1,100) | few | 100 | 5 | 1.71 ms | 5 passed, 95 removed | 5 probes; `_stream_prev` 5, `_binding_depth` 30, `_binding_types` 5 | 180 |
| Postgres | 1,000 (1,100) | unbound-10 | 100 | 0 | 141 µs | 10 passed, 90 removed | 10 probes, none found | 68 |
| Postgres | 1,000 (1,100) | unbound-50 | 100 | 0 | 262 µs | 50 passed, 50 removed | 50 probes, none found | 308 |
| Postgres | 1,000 (1,073) | old | 97 | 0 | 85 µs | 0 passed, 97 removed | 0 probes | 3 |
| Postgres | 1,000 (1,073) | old-unbound | 97 | 0 | 139 µs | 10 passed, 87 removed | 10 probes, none found | 68 |
| Postgres | 9,000 (9,200) | clean | 1,000 | 0 | 139 µs | 0 passed, 1,000 removed | 0 probes | 27 |
| Postgres | 9,000 (9,200) | few | 1,000 | 5 | 1.72 ms | 5 passed, 995 removed | 5 probes; `_stream_prev` 5, `_binding_depth` 25, `_binding_types` 5 | 217 |
| Postgres | 9,000 (9,200) | unbound-10 | 1,000 | 0 | 313 µs | 100 passed, 900 removed | 100 probes, none found | 732 |
| Postgres | 9,000 (9,200) | unbound-50 | 1,000 | 0 | 1.28 ms | 500 passed, 500 removed | 500 probes, none found | 2,532 |
| Postgres | 9,000 (9,173) | old | 997 | 0 | 137 µs | 0 passed, 997 removed | 0 probes | 27 |
| Postgres | 9,000 (9,173) | old-unbound | 997 | 0 | 314 µs | 100 passed, 897 removed | 100 probes, none found | 732 |

The plans. On SQLite, in every cell, the statement walks the outbox's key from position 0 (`SEARCH o USING INTEGER
PRIMARY KEY (rowid>?)`), each row then joined to its blob, agent and session by their keys; after an `ANALYZE`, which
the store never runs, the planner instead scans the partial index of undelivered rows in the shapes with few of them
(`SCAN o USING INDEX outbox_unpumped_agent_pos_idx` and a sort, `USE TEMP B-TREE FOR ORDER BY`: *clean*, *few*,
*old*) and keeps the walk of the key in the unbound shapes. On Postgres the kept plan is the generic one (its
arguments `$1` to `$6`): a `Seq Scan on outbox_event` at 1,000 positions and an `Index Scan using outbox_event_pkey`
with `Index Cond: (pos > $3)` at 9,000, both with the undelivered, not-for-no-one and age tests as a filter, so the
rows removed by the filter are the delivered ones; `outbox_unpumped_idx` is not used in any cell. Each row that passes
is joined to its agent by a nested loop over the materialized agent rows (24,100 rows removed by that join's filter
for 500 rows at 9,000 positions in *unbound-50*), to its blob and session, and then probes its session's stream
bindings (`binding_session_idx`); for an unbound row that probe finds no binding, so the binding functions are never
called and the row is dropped. In *few* the 5 returned rows are in 5 sessions, so 5 streams: `_stream_prev` runs once
for each.

A count from a real run. The load test's own plumbing (`measure` in `tests/load/plumbing_test.go`: the nodes booted in
process, the load app published, `arbor soak --load` against them), at 50 sessions of 20 turns and at 200 of 20, the
model at once, on SQLite and on embedded Postgres, with the outbox counted on the run's own database before it is torn
down (`TestMeasureLoadRunOutbox`, `go test -tags measure -run '^TestMeasureLoadRunOutbox$' -count=1 -v -timeout 30m
./tests/load/`, `MEASURE_LOAD_SESSIONS` for the size): 1,000 and 4,000 outbox rows, none for no one, none not
delivered, so none that no stream binding carries, on both stores, and the sweeper's read finds nothing. The load app's
one actor is its exposed root, so a row no stream carries cannot occur in it; the runs take 2 to 23 s.

What the figures show. The sweeper's read on both stores walks the whole outbox, every session's rows, delivered or
not: SQLite visits every row (100 at 1,000 positions, 1,000 at 9,000), Postgres removes every delivered row by a
filter, and neither uses an index of undelivered rows in these databases. The walk itself is the cost of the read that
finds nothing: on SQLite 63 µs at 1,000 positions and 125 µs at 9,000, on Postgres 86 and 139 µs, the same whether the
sessions are live or closed long ago (*old* costs what *clean* costs; the age test does not shorten the walk). Unbound
rows cost on top of the walk in proportion to how many there are and how many sessions they sit in: on SQLite each is
handed to the loop and matched, and the four unbound cells fit about 40 µs for each session with unbound rows plus about
1 µs a row (a fit to the times, not a counter; *unbound-50*: 1.06 ms at 1,000 positions, 1.68 ms at 9,000); on Postgres
each passes the filter and pays its joins and a probe of the bindings, about 2 to 3.5 µs and 5 to 6 buffers a row
(*unbound-50*: 262 µs and 1.28 ms). A handful of deliverable rows (*few*) costs most per row: 5 rows add about 0.5 to 0.7 ms on SQLite
and about 1.6 ms on Postgres, where each returned row also has its `prev` found (on Postgres one `_stream_prev` per
stream, five here; how the time divides inside the read is not measured).
The rows the read touches grow with the outbox in every shape; the rows it matches and drops grow with the unbound rows
alone.

**The sweeper's index** (2026-11-13, the same machine). What the read must return decides which index can serve it.
`domain.StreamQuery`'s doc says "The result is in position order; a caller pages by asking again after the last
position" (`domain/binding.go`), and `Bindings.StreamBacklog`'s "in position order" (`domain/coordination.go`); the
contract suite asserts the order across two sessions with no session named (`testStreamBacklog`,
`domain/coordtest/bindings.go`: `all[1].Pos < all[2].Pos`, the second row s1's and the third s2's), and the memory store
sorts every row by position and stops at the limit (`store/memory/coordination.go`). So a read with no session returns,
in global position order, the lowest positions first: a page that took rows per actor or per stream would let a later
read "after the last position" skip the rows it left out. The sweeper itself needs less (`(*Node).deliver` appends in
the order given and stops a stream at its first failure, so a stream's own rows must keep their order;
`domain.BacklogOf` only counts and dates them), but the contract is the global order and the limit's lowest positions,
and nothing here changes it. The existing partial index `outbox_unpumped_agent_pos_idx (agent_id, pos) WHERE pumped_at
IS NULL AND for_whom <> '@none'` holds exactly the rows the read wants but not in position order across actors, so (i)
reads every row it holds and sorts them; (ii) is a new partial index `(pos)` over the same rows. Measured as the
statement alone on the store's handle in the store's loop (`TestMeasureSweeperIndexCandidates`, `go test -tags
measure -run '^TestMeasureSweeperIndexCandidates$' -count=1 -v -timeout 30m ./tests/load/`, `MEASURE_CAND_POSITIONS`
for the sizes; the median of three runs of the mean of 100 loops after 20), with no `ANALYZE`:

| Ledger positions (head) | Shape | Undelivered rows | main's statement | (i), in chunks of 500 | (i), one statement | (ii), main's statement | (ii), named |
|---|---|---|---|---|---|---|---|
| 1,000 (1,100) | clean | 0 | 50 µs | 32 µs | 16 µs | 42 µs | 30 µs |
| 1,000 (1,100) | few | 5 | 59 µs | 41 µs | 25 µs | 54 µs | 38 µs |
| 1,000 (1,073) | old | 3 | 51 µs | 33 µs | 17 µs | 43 µs | 30 µs |
| 1,000 (1,100) | unbound-50 | 50 | 122 µs | 117 µs | 97 µs | 123 µs | 99 µs |
| 9,000 (9,200) | clean | 0 | 122 µs | 32 µs | 16 µs | 43 µs | 30 µs |
| 9,000 (9,200) | few | 5 | 131 µs | 42 µs | 25 µs | 53 µs | 38 µs |
| 9,000 (9,173) | old | 3 | 122 µs | 33 µs | 17 µs | 44 µs | 31 µs |
| 9,000 (9,200) | unbound-50 | 500 | 753 µs | 924 µs | 752 µs | 793 µs | 687 µs |
| 90,000 (90,200) | clean | 0 | 846 µs | 32 µs | 16 µs | 43 µs | 30 µs |
| 90,000 (90,200) | few | 5 | 861 µs | 43 µs | 26 µs | 54 µs | 39 µs |
| 90,000 (90,173) | old | 3 | 856 µs | 33 µs | 17 µs | 45 µs | 32 µs |
| 90,000 (90,200) | unbound-50 | 5,000 | 7.12 ms | 26.1 ms | 7.48 ms | 7.55 ms | 6.55 ms |

The plans, no `ANALYZE`: main's statement `SEARCH o USING INTEGER PRIMARY KEY (rowid>?)`; (i), the index named (`INDEXED
BY`, which needs the table, so `outbox_read` is written out over `outbox_event` with its blob, agent and session
joins), `SCAN e USING INDEX outbox_unpumped_agent_pos_idx` and `USE TEMP B-TREE FOR ORDER BY`; (ii) `SEARCH o USING
INDEX outbox_unpumped_pos_idx (pos>?)`, which the planner picks for main's statement unnamed. Both read no delivered row.
(i) in chunks of 500, as the store's loop read, reads and sorts the whole index again for each chunk, a cost by the
square of the rows no stream carries (26 ms at 5,000 of them, more than the walk); read as one statement with no limit,
the caller taking rows until the limit is met (the sort reads every row whatever the limit, so nothing is lost), it is
linear (7.5 ms against (ii)'s 6.6 ms at 5,000) and the cheapest in clean, few and old (16 to 26 µs against 30 to 39 µs).
(i) as one statement was built first, on these figures: it met the plan test, it was the cheapest here, and it added
no index. The coordinator then decided for (ii) (2026-11-13), on the outage shape below: with thousands of rows
undelivered and deliverable, (i) reads and sorts the whole backlog, bodies included, on every tick under the store's
mutex (the statement 132 to 290 ms at 50,000 rows, the store's read 197 to 254 ms and 73 MiB, against 1.4 to 3 ms for
(ii)'s statement), where (ii) seeks the first 500 by position and stops. So the sweeper's read seeks a second partial
index over the same rows, `outbox_unpumped_pos_idx (pos)`, named in the statement, with its limit, in chunks as the
loop read before; `outbox_unpumped_agent_pos_idx` stays for the pump's read of one session, which seeks an actor's rows
by `(agent_id, pos)` (with (ii) alone it would read every session's undelivered rows to find one session's). Both
indexes say why they are two, beside their `CREATE` and in the plan test, so they are not merged for tidiness. The
second index costs a reply's commit about 8% on SQLite (the write table below; accepted). On both stores the rows not yet delivered
have two partial indexes on purpose, a design and not a duplicate: one by actor, for the pump's read of one session
(`outbox_unpumped_agent_pos_idx (agent_id, pos)` on both, Postgres's since the fix of the pump's read below), and one
by position, for the sweeper's read of every session (`outbox_unpumped_pos_idx (pos)` on both).

Two guards keep the sweeper's statement the general one's. On SQLite it reads the view `outbox_read` through the
view's own definition with the index named (`outboxReadSelect` and `outboxReadJoins` in `store/sqlite/sqlite.go`, from
which the schema builds the view, its text byte for byte as before), and
`TestTheSweepersStatementReadsWhatTheViewReads` (`store/sqlite/backlog_view_internal_test.go`) compares it with the same
statement over the view, every column, on a fork's copied rows (made undelivered for the test, since a fork copies its
origin's rows as delivered), a shared blob, two exposed roots, an unbound root, rows for no one, delivered and young
rows, limits paged on. On Postgres the two statements are two functions `stream_backlog` calls,
`_stream_backlog_undelivered` (the sweeper's: the backlog test a literal, the always-true test of a session left out)
and `_stream_backlog_general` (every other read), and `TestTheSweepersStatementReturnsWhatTheGeneralOneDoes`
(`store/postgres/plans/sweep_plan_test.go`) calls both with the same arguments, every column and `prev` compared, on several
sessions and streams (two exposed roots, an exposed child, an unbound root), rows for no one, delivered and young rows,
with and without a stream and an age bound, paged on under limits that cut a stream; the kept plans are those the plan
test asserts.

The read through the store with (i) as it was built for a while (`TestMeasureSweeperBacklogRead`, as above), before (the
code before the index) and after; the read as built, (ii), is in the table after this one:

| Ledger positions (head) | Shape | before | after | Rows touched after (visited of the outbox; handed to the loop) |
|---|---|---|---|---|
| 1,000 (1,100) | clean | 63 µs | 21 µs | 0 of 100; 0 |
| 1,000 (1,100) | few | 602 µs | 558 µs | 5 of 100; 5 |
| 1,000 (1,100) | unbound-10 | 266 µs | 224 µs | 10 of 100; 10 |
| 1,000 (1,100) | unbound-50 | 1.06 ms | 1.02 ms | 50 of 100; 50 |
| 1,000 (1,073) | old | 62 µs | 19 µs | 3 of 97; 0 |
| 1,000 (1,073) | old-unbound | 264 µs | 226 µs | 13 of 97; 10 |
| 9,000 (9,200) | clean | 125 µs | 20 µs | 0 of 1,000; 0 |
| 9,000 (9,200) | few | 839 µs | 710 µs | 5 of 1,000; 5 |
| 9,000 (9,200) | unbound-10 | 443 µs | 363 µs | 100 of 1,000; 100 |
| 9,000 (9,200) | unbound-50 | 1.68 ms | 1.65 ms | 500 of 1,000; 500 |
| 9,000 (9,173) | old | 125 µs | 21 µs | 3 of 997; 0 |
| 9,000 (9,173) | old-unbound | 427 µs | 364 µs | 103 of 997; 100 |

The rows visited are the rows the index holds (a `count(*)` over its predicate): the read no longer grows with the
outbox, only with the rows not yet delivered, which are the young rows of the live sessions and the unbound rows.

The read as built, (ii), against main, each run back to back on the same machine under the same load (the machine
was busier than for the tables above, so both columns are slower than there; `TestMeasureSweeperBacklogRead` on main's
code and on this one), and on Postgres the same (`TestMeasureSweeperBacklogReadOnPostgres`):

| Store | Ledger positions (head) | Shape | main | as built | Rows touched: main / as built |
|---|---|---|---|---|---|
| SQLite | 1,000 (1,100) | clean | 105 µs | 67 µs | 100 / 0 visited |
| SQLite | 1,000 (1,100) | few | 1.10 ms | 1.06 ms | 100 / 5 visited |
| SQLite | 1,000 (1,073) | old | 107 µs | 69 µs | 97 / 3 visited |
| SQLite | 1,000 (1,100) | unbound-50 | 1.99 ms | 1.89 ms | 100 / 50 visited |
| SQLite | 9,000 (9,200) | clean | 237 µs | 67 µs | 1,000 / 0 visited |
| SQLite | 9,000 (9,200) | few | 1.57 ms | 1.32 ms | 1,000 / 5 visited |
| SQLite | 9,000 (9,173) | old | 242 µs | 66 µs | 997 / 3 visited |
| SQLite | 9,000 (9,200) | unbound-50 | 3.33 ms | 3.00 ms | 1,000 / 500 visited |
| Postgres | 1,000 (1,100) | clean | 117 µs | 111 µs | 100 / 0 removed by filter; buffers 3 / 1 |
| Postgres | 1,000 (1,100) | few | 2.69 ms | 2.73 ms | 95 / 95 removed (the small outbox read whole); buffers 180 / 187 |
| Postgres | 1,000 (1,073) | old | 115 µs | 116 µs | 97 / 97 removed; buffers 3 / 3 |
| Postgres | 1,000 (1,100) | unbound-50 | 403 µs | 395 µs | 50 / 50 removed; buffers 308 / 308 |
| Postgres | 9,000 (9,200) | clean | 167 µs | 110 µs | 1,000 / 0 removed; buffers 27 / 1 |
| Postgres | 9,000 (9,200) | few | 2.73 ms | 2.83 ms | 995 / 0 removed; buffers 217 / 198 |
| Postgres | 9,000 (9,173) | old | 173 µs | 109 µs | 997 / 3 removed (the young rows); buffers 27 / 3 |
| Postgres | 9,000 (9,200) | unbound-50 | 2.00 ms | 1.26 ms | 500 / 0 removed; buffers 2,532 / 3,530 |

The plans as built: SQLite `SEARCH e USING INDEX outbox_unpumped_pos_idx (pos>?)`, no sort, with no `ANALYZE`;
Postgres, in the plan a connection keeps at 9,000 positions, `Index Scan using outbox_unpumped_pos_idx on
outbox_event o` with no delivered row removed (at 1,000 positions the planner still reads the small outbox whole). They
are asserted by `TestTheSweepersReadSeeksOnlyTheUndeliveredRows` in `store/sqlite/backlog_plan_test.go` (100 sessions
of delivered replies, a session whose replies no stream carries, three with rows to deliver; no `ANALYZE`; the index
by position named, no walk of the outbox's key, no sort; and the read's rows, with a limit and paged after it, equal to
the read with neither) and in `store/postgres/plans/sweep_plan_test.go` (120 sessions of delivered replies and one with five
rows to deliver; autovacuum off on the outbox; run with no statistics and again after `ANALYZE`; on a connection's
first call and in the plan it keeps: the page's read of the outbox by an index of the rows not yet delivered, no row
removed by its filter, and in the kept plan `outbox_unpumped_pos_idx` and no step scanning the outbox; and the sweeper's
rows, `prev` included, equal to each session's read merged by position). Both were red on main's code (SQLite: the
key's walk; Postgres: in the kept plan a `Seq Scan` with no statistics and `outbox_event_pkey` after `ANALYZE`, 968
delivered rows removed by the filter either way) and are green here. A first call after `ANALYZE`, planned for its
arguments on that small outbox, reads the page by `outbox_unpumped_idx` and scans the outbox in its `prev` step
(`others`); the kept plan does neither.

**SQLite's prev shortcut (2026-11-15).** `streamPrev` answered a backlog read's row (no `Delivered`) with the previous
row of the same binding in the read, on the rule that every delivered row of a binding lies at or below its position.
A binding made with history has position 0 and takes over rows other bindings delivered, so a read could show two
undelivered rows with a delivered row between them and name the first as the second's `prev`: a prev that skipped a row
the stream really had (Postgres and memory served the true one; a follower comparing `prev` with the last row it holds
would have judged a gap where there was none and read again). The rule now: with
`Delivered` (and no age bound) the read's previous row is the answer, as before; without it, one statement a binding and
read (`cleanBelow`, `noDeliveredBetweenSQL`: per carried actor an `EXISTS` of a delivered row with an audience in a window of
positions, a seek of `outbox_agent_pos_idx (agent_id=? AND pos>? AND pos<?)` that stops at the first delivered row) says
whether any delivered row lies between the read's previous row and this row. The windows are contiguous and 2,048 positions
wide past the row asked about (`prevCheckWindow`), the first starting at the binding's first previous row in the read, each
at the end of the one before, so a row is covered when its position is at or below the verified end (the read's rows ascend,
so every previous row asked about is above the first) and a page of 500 rows asks for one or two statements; a first form of
the check had no upper bound, and with a backlog of undelivered rows every page of a pump behind walked all that remained of
it (12,000 rows: 2.70 ms for the first page, 1.18 ms for the last, a drain of 45.4 ms). A window that holds a delivered row
makes the binding dirty for the rest of the read (the row may lie above the one asked about; the check does not tell): every
later row seeks. If none, the shortcut stands (the pump's read after a commit: the backlog is every row above the last
delivered), else the backward seek between the read's previous row and this row runs for each row (`streamPrevQuery`,
`outbox_agent_pos_idx (agent_id=? AND pos>? AND pos<?)`, bounded). Measured on SQLite
(`TestMeasureStreamPrevCost`, `TestMeasureStreamPrevHistoryCell` and `TestMeasureStreamPrevBacklogDrain`, `-tags measure`, load 2.1
to 3.0, median of 50 reads, statements counted by a wrapping driver; time ms / statements), the pump's read after one commit,
with the shortcut (main) / always seeking / the check as built: one reply at 20 delivered rows 0.218 / 4, 0.213 / 4, 0.209 / 4; three sends
0.234 / 4, 0.339 / 6, 0.252 / 5; a burst of 100 0.415 / 4, 5.518 / 103, 0.445 / 5; at 12,000 delivered rows 0.240 / 4,
0.240 / 4, 0.241 / 4; 0.243 / 4, 0.351 / 6, 0.267 / 5; 0.410 / 4, 5.426 / 103, 0.448 / 5. The cell where the check has
history to read (a reply stuck undelivered at the bottom, the rows above it delivered, a binding made with history over
them, five new replies; the read returns six rows): with the shortcut, which is wrong here, 0.361 / 6 at 1,200 delivered
rows and 0.359 / 6 at 12,000; with a check of two `count(*)`s a carried actor, 0.689 / 11 and 1.350 / 11 (it read the
actor's history, so it grew with it); with the windowed `EXISTS`, 0.589 / 11 and 0.587 / 11, flat: the five seeks that now run
(a statement each) are what it costs over main. The backlog drain (one actor with N rows not yet delivered, drained by the
pump's own reads, `Limit: 500`, each page marked delivered; first page / last page / median page ms, statements of the first
page, the whole drain's reads): N = 1,200, main 0.837 / 0.538 / 0.837, 4, 2.35 ms; the unbounded check 1.068 / 0.675 / 1.068,
5, 2.82 ms; the windowed check 1.002 / 0.591 / 1.002, 5, 2.64 ms; N = 12,000, main 1.219 / 1.048 / 1.079, 4, 26.5 ms; unbounded 2.703 / 1.182 /
1.953, 5, 45.4 ms (a page's cost grew with what remained); windowed 1.331 / 1.315 / 1.366, 5, 33.6 ms (flat per page, the drain
linear in the pages; its 0.25 ms a page over main is the check's statements). Rows read by the `EXISTS` are not counted by the
driver; from the plan, one index entry (and its table row, for `pumped_at`) per row of the carried actors in the window.
The statements' plans are asserted by `TestThePrevsStatementsSeekTheirIndexes`. The prev itself is held to a definition written once in Go
(`domain/coordtest/streamprev.go`, from the session's own rows) on every store, where it runs: two hand-written cases of the contract
suite, cheap on every store and every push, `StreamPrevOfABackloggedRowNamesTheDeliveredRowBeforeIt` (two streams delivered to
different points, then a binding made with history over both: the row after a delivered row is served that row as its prev; red on
SQLite with the shortcut) and `StreamPrevOfAnUndeliveredBacklogPagedByTheLimitIsTheDefinitions` (a backlog read page after page, the rows
spread over more than a window of positions and one delivered row far in: red with the check always clean); and the generated case
`StreamPrevIsTheDefinitionsOnGeneratedSessions` (seed 1 and a trimmed matrix of reads in the contract suite on memory and Postgres, whose
integration run also runs the six seeds and the whole matrix; on SQLite the contract suite skips it by name, `coordtest.RunSkipping`,
because it costs seconds there under the race detector, and SQLite's integration run runs all six seeds with the trimmed matrix, every one of
which was red with the shortcut, and, in full mode, `scripts/plan-survey.sh`, the whole matrix, about 13 s without the detector).

On Postgres the options, before the coordinator chose (b), measured on the test's own
database (`TestMeasurePostgresSweeperIndexOptions`, `go test -tags measure -run
'^TestMeasurePostgresSweeperIndexOptions$' -count=1 -v -timeout 60m ./tests/load/`): main; (a) `stream_backlog` with the
sweeper's case as a statement of its own whose test of a row not yet delivered is a literal (`o.pumped_at IS NULL` for
`(p_delivered OR o.pumped_at IS NULL)`, main's procedure otherwise, taken from `pg_get_functiondef`), so that the plan
a connection keeps, which is generic, may use a partial index, over the existing `outbox_unpumped_idx (created_at)
WHERE pumped_at IS NULL`; (b) the same statement over `outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND
for_whom <> '@none'` in its place. Each returns what main's read returns (checked). The median of three runs of the mean
of 100 reads after 20, and the kept plan (`auto_explain`):

| Ledger positions (head) | Shape | main | (a) | (b) | Access path: main / (a) / (b) | Rows removed by filter: main / (a) / (b) | Buffers hit: main / (a) / (b) |
|---|---|---|---|---|---|---|---|
| 1,000 (1,100) | clean | 91 µs | 84 µs | 66 µs | Seq Scan / `outbox_unpumped_idx` / `outbox_unpumped_pos_idx` | 100 / 0 / 0 | 3 / 1 / 2 |
| 1,000 (1,100) | few | 1.72 ms | 1.75 ms | 1.75 ms | Seq Scan, all three | 95 / 95 / 95 | 180 / 187 / 187 |
| 1,000 (1,073) | old | 90 µs | 67 µs | 62 µs | Seq Scan, all three | 97 / 97 / 97 | 3 / 3 / 3 |
| 1,000 (1,100) | unbound-50 | 275 µs | 272 µs | 275 µs | Seq Scan, all three | 50 / 50 / 50 | 308 / 308 / 308 |
| 9,000 (9,200) | clean | 141 µs | 59 µs | 59 µs | `outbox_event_pkey` / `outbox_unpumped_idx` / `outbox_unpumped_pos_idx` | 1,000 / 0 / 0 | 27 / 1 / 2 |
| 9,000 (9,200) | few | 1.73 ms | 1.70 ms | 1.71 ms | `outbox_event_pkey` / `outbox_unpumped_idx` / `outbox_unpumped_pos_idx` | 995 / 0 / 0 | 217 / 198 / 198 |
| 9,000 (9,173) | old | 137 µs | 59 µs | 58 µs | `outbox_event_pkey` / `outbox_unpumped_idx` / `outbox_unpumped_pos_idx` | 997 / 3 / 3 | 27 / 3 / 3 |
| 9,000 (9,200) | unbound-50 | 1.27 ms | 875 µs | 844 µs | `outbox_event_pkey` / `outbox_event_pkey` / `outbox_unpumped_pos_idx` | 500 / 500 / 0 | 2,532 / 3,531 / 3,529 |

At 1,000 positions the outbox is small enough that the planner reads it whole in every option; at 9,000 both (a) and
(b) read only rows not yet delivered (the 3 removed in *old* are the live sessions' young rows, the age test being a
filter in both), except (a) in *unbound-50*, where half the outbox is undelivered and the planner walks the key.
`outbox_unpumped_idx` holds rows for no one as well (never delivered, so held for good), which (b)'s predicate leaves
out. Without the statement of its own neither index is used by the kept plan, since `(p_delivered OR o.pumped_at IS
NULL)` does not prove a partial index's predicate.

The write side on Postgres (`TestMeasurePostgresOutboxWrites`, `go test -tags measure -run
'^TestMeasurePostgresOutboxWrites$' -count=1 -v -timeout 60m ./tests/load/`): the sweeper's *clean* shape at 9,000
positions, then 200 commits of one reply and 20 of a burst (120 lines and, every tenth, a whisper to each of two
participants: 144 rows, the shape of `OutboxRebuild`) by one exposed root, each after a claim and timed alone by the
wall clock, every row of each marked delivered after it (`MarkDelivered`, each call timed); the median of three runs'
means, a fresh database a run with the index set made on it:

| Index of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| main: `outbox_unpumped_idx (created_at) WHERE pumped_at IS NULL` | 828 µs | 117 µs | 4.58 ms | 81 µs |
| none | 806 µs | 109 µs | 4.53 ms | 74 µs |
| (b): `outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'` | 813 µs | 116 µs | 4.49 ms | 78 µs |

An index of undelivered rows costs a mark about 5 to 8 µs and a commit about 20 µs or less (within the runs' spread
for one reply and a burst); (b) costs what main's index costs, so swapping one for the other changes no write. As
built, (b) sits beside `outbox_unpumped_idx` (below); the final state's write table is after the backlog shape.

**The backlog shape** (2026-11-13, the same machine): the one the sweeper exists for. The stream store was down for a
while, so many rows are undelivered and deliverable (stream-bound replies older than the repump age, none marked), far
more than the read's limit. Each cell is the *clean* shape's delivered history at about 1,000 or 9,000 positions, then
the outage's rows through the store's own calls, 50 replies a commit round-robin over the exposed roots, each body
distinct (about 200 bytes): 5,000 or 50,000 deliverable rows; or the mixed cell, the *unbound-50* shape's history
with 5,000 deliverable rows on its 25 exposed roots and 5,000 rows no stream carries on its 25 others, the two written
commit by commit in turn. The read returns 500 rows in every cell. On SQLite (`TestMeasureSweeperBacklogShape`, `go test
-tags measure -run '^TestMeasureSweeperBacklogShape$' -count=1 -v -timeout 60m ./tests/load/`; the
median of three runs of the mean of 20 reads after 3): the store's read as committed, (i), through `StreamBacklog`; and
the statement alone on the store's handle, in the store's loop with the binding match stood in for by the set of roots
a stream carries, stopping at 500 of their rows: main's statement (chunks of 500), (i) (one statement, no limit) and
(ii) (`(pos) WHERE pumped_at IS NULL AND for_whom <> '@none'`, named, chunks of 500, the index made on the test's
database). Rows visited are a `count(*)` over each access path's predicate up to the last row the read needs (for main
every outbox row, for (ii) every undelivered row, for (i) every undelivered row of the database), not a counter; the Go
heap's bytes allocated per read are from `runtime.MemStats`. A second run of the test, the same hour, was 1.3 to 1.7
times slower in every row (the store's read as committed 296 to 412 ms at 50,000 rows, (ii) 2.0 to 3.0 ms), the
ratios between the reads and the allocations unchanged; the table is the first run.

| History (head) | Deliverable + unbound | Read | Mean | Rows visited | Go heap allocated per read |
|---|---|---|---|---|---|
| 1,000 (6,250) | 5,000 + 0 | the store's read, (i) as committed | 41.4 ms | 5,000 | 8.1 MiB |
| 1,000 (6,250) | 5,000 + 0 | main's statement | 1.16 ms | 600 | 220 KiB |
| 1,000 (6,250) | 5,000 + 0 | (i), the statement | 9.16 ms | 5,000 | 220 KiB |
| 1,000 (6,250) | 5,000 + 0 | (ii), the statement | 1.04 ms | 500 | 220 KiB |
| 1,000 (52,150) | 50,000 + 0 | the store's read, (i) as committed | 254 ms | 50,000 | 73.3 MiB |
| 1,000 (52,150) | 50,000 + 0 | main's statement | 1.91 ms | 600 | 220 KiB |
| 1,000 (52,150) | 50,000 + 0 | (i), the statement | 180 ms | 50,000 | 221 KiB |
| 1,000 (52,150) | 50,000 + 0 | (ii), the statement | 1.78 ms | 500 | 220 KiB |
| 1,000 (11,350) | 5,000 + 5,000 | the store's read, (i) as committed | 64.6 ms | 10,050 | 16.5 MiB |
| 1,000 (11,350) | 5,000 + 5,000 | main's statement | 3.06 ms | 1,050 | 431 KiB |
| 1,000 (11,350) | 5,000 + 5,000 | (i), the statement | 26.4 ms | 10,050 | 430 KiB |
| 1,000 (11,350) | 5,000 + 5,000 | (ii), the statement | 2.76 ms | 1,000 | 431 KiB |
| 9,000 (14,350) | 5,000 + 0 | the store's read, (i) as committed | 41.7 ms | 5,000 | 8.2 MiB |
| 9,000 (14,350) | 5,000 + 0 | main's statement | 1.23 ms | 1,500 | 220 KiB |
| 9,000 (14,350) | 5,000 + 0 | (i), the statement | 8.54 ms | 5,000 | 220 KiB |
| 9,000 (14,350) | 5,000 + 0 | (ii), the statement | 1.08 ms | 500 | 220 KiB |
| 9,000 (60,250) | 50,000 + 0 | the store's read, (i) as committed | 197 ms | 50,000 | 73.4 MiB |
| 9,000 (60,250) | 50,000 + 0 | main's statement | 1.54 ms | 1,500 | 220 KiB |
| 9,000 (60,250) | 50,000 + 0 | (i), the statement | 132 ms | 50,000 | 221 KiB |
| 9,000 (60,250) | 50,000 + 0 | (ii), the statement | 1.36 ms | 500 | 220 KiB |
| 9,000 (19,450) | 5,000 + 5,000 | the store's read, (i) as committed | 52.2 ms | 10,500 | 16.9 MiB |
| 9,000 (19,450) | 5,000 + 5,000 | main's statement | 3.09 ms | 1,950 | 548 KiB |
| 9,000 (19,450) | 5,000 + 5,000 | (i), the statement | 21.4 ms | 10,500 | 546 KiB |
| 9,000 (19,450) | 5,000 + 5,000 | (ii), the statement | 2.92 ms | 1,450 | 548 KiB |

The plans are those above: main `SEARCH o USING INTEGER PRIMARY KEY (rowid>?)`, (i) `SCAN e USING INDEX
outbox_unpumped_agent_pos_idx` and `USE TEMP B-TREE FOR ORDER BY`, (ii) `SEARCH o USING INDEX outbox_unpumped_pos_idx
(pos>?)`. What (i)'s sorter holds, from its bytecode (`EXPLAIN`): every column the statement returns is read before
the `SorterInsert`, the body among them (`Column` of the `ledger_blob` cursor into the record `MakeRecord` builds), so
the sorter holds every undelivered row whole, its body included, not only a key; the rows come out of it with
`SorterData` and `Column` on a pseudo-cursor. SQLite's sorter keeps its records in memory up to a bound set by the
page cache's size and writes them to a temporary file past it, so at 50,000 rows of about 300 bytes (some 15 MB of
records) one read sorts through a temporary file; the C heap's own figure could not be read (modernc's allocator
counts only the bytes it maps, under its `memory.counters` tag, and a run with it read 0 bytes of growth across every
read, since it keeps freed regions for reuse; this build of SQLite has its memory statistics off,
`SQLITE_DEFAULT_MEMSTATUS=0`), so the sorter's memory and its temporary file are
not measured. What is measured is the Go side: the store's read as committed reads every row the statement returns
into memory before its loop takes the first 500 (`streamRows`), so one read allocates 73 MiB at 50,000 undelivered
rows and takes 197 to 254 ms, where the statement alone, stopping at its 500th row, allocates 221 KiB and takes 132 to
180 ms (the sort of every row).

On Postgres (`TestMeasureSweeperBacklogShapeOnPostgres`, `go test -tags measure -run
'^TestMeasureSweeperBacklogShapeOnPostgres$' -count=1 -v -timeout 60m ./tests/load/`; main, (a) and (b) as above; the
median of three runs of the mean of 20 reads after 10; the kept plan by `auto_explain`):

| History (head) | Deliverable + unbound | main | (a) | (b) | Access path: main / (a) / (b) | Rows passed / removed by filter: main / (a) / (b) | Buffers hit: main / (a) / (b) |
|---|---|---|---|---|---|---|---|
| 1,000 (6,250) | 5,000 + 0 | 23.7 ms | 24.0 ms | 24.1 ms | `outbox_event_pkey` / `outbox_event_pkey` / `outbox_unpumped_pos_idx` | 500 / 100, 500 / 100, 500 / 0 | 8,328 / 8,328 / 8,326 |
| 1,000 (52,150) | 50,000 + 0 | 16.7 ms | 16.9 ms | 16.7 ms | the same | 500 / 100, 500 / 100, 500 / 0 | 7,370 / 7,370 / 7,368 |
| 1,000 (11,350) | 5,000 + 5,000 | 18.7 ms | 18.5 ms | 18.2 ms | the same | 1,000 / 50, 1,000 / 50, 1,000 / 0 | 12,887 / 12,887 / 12,887 |
| 9,000 (14,350) | 5,000 + 0 | 25.3 ms | 25.4 ms | 25.8 ms | the same | 500 / 1,000, 500 / 1,000, 500 / 0 | 7,574 / 7,574 / 7,549 |
| 9,000 (60,250) | 50,000 + 0 | 30.4 ms | 32.8 ms | 33.8 ms | the same | 500 / 1,000, 500 / 1,000, 500 / 0 | 7,633 / 7,633 / 7,608 |
| 9,000 (19,450) | 5,000 + 5,000 | 36.7 ms | 35.8 ms | 35.5 ms | the same | 1,450 / 500, 1,450 / 500, 1,450 / 0 | 17,147 / 17,147 / 17,145 |

All three walk in position order and stop at the limit; (a) keeps main's walk of the key here (a backlog this large
makes `outbox_unpumped_idx`, by creation time, the dearer path to the planner), and (b) walks its own index. The scan of
the outbox is under a millisecond of each plan; most of a read is the page's match of each row to a stream binding
(the lateral over `binding`, one loop a row: about 41 ms of the page's 68 ms under `auto_explain` at 50,000 rows), and
the rest the `prev` chain, so the three options cost the same.

The write side of (ii) on SQLite (`TestMeasureSQLiteOutboxWrites`, `go test -tags measure -run
'^TestMeasureSQLiteOutboxWrites$' -count=1 -v -timeout 60m ./tests/load/`; as the Postgres write table, each call's
work from the store's counters, the index made on the test's database; the median of three runs, whose spread was
wide, one run of (ii) 30 to 40% above the others):

| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| the store's (`outbox_unpumped_agent_pos_idx`) | 652 µs | 114 µs | 9.21 ms | 92 µs |
| the store's and (ii)'s `outbox_unpumped_pos_idx` | 705 µs | 134 µs | 9.78 ms | 106 µs |

What the backlog cells show. With many deliverable rows the sweeper's read needs only the first 500 by position. Main's
statement and (ii) stop there: main after walking the delivered history below them (600 to 1,950 rows), (ii) after the
undelivered rows alone (500 to 1,450), each 1 to 3 ms whatever the backlog's size. (i) reads and sorts every
undelivered row before it can return the first, its sorter holding their bodies, so its cost follows the whole backlog
(9 ms at 5,000 rows, 132 to 180 ms at 50,000), and the store's read as committed also decodes all of them into Go
memory (8 MiB at 5,000, 73 MiB at 50,000, 197 to 254 ms a read). On Postgres the three options cost the same in these
cells, 17 to 37 ms, set by the per-row binding match and the `prev` chain rather than by the access path; (b) removes
no delivered row and (a) and main remove the history's. A second partial index on SQLite costs a commit of one reply
about 50 µs and a mark about 15 to 20 µs in these runs.

The outage cells as built, against main, each run back to back on the same machine under the same load
(`TestMeasureSweeperBacklogShape` on main's code and on this one; the statements' rows are the statements alone, as in
the table above; the store's read is `StreamBacklog`, which on main's code is main's statement with the match, the
`prev` and the decoding of each row, and as built (ii)'s):

| History (head) | Deliverable + unbound | Store's read: main / as built | Rows visited: main / as built | Go heap a read: main / as built | (ii)'s statement alone | (i)'s statement alone |
|---|---|---|---|---|---|---|
| 1,000 (6,250) | 5,000 + 0 | 36.3 / 46.7 ms | 600 / 500 | 1.5 / 1.5 MiB | 1.67 ms | 13.9 ms |
| 1,000 (52,150) | 50,000 + 0 | 37.6 / 49.0 ms | 600 / 500 | 1.5 / 1.5 MiB | 2.70 ms | 258 ms |
| 1,000 (11,350) | 5,000 + 5,000 | 40.2 / 51.1 ms | 1,050 / 1,000 | 2.3 / 2.3 MiB | 4.18 ms | 39.0 ms |
| 9,000 (14,350) | 5,000 + 0 | 37.2 / 48.3 ms | 1,500 / 500 | 1.7 / 1.7 MiB | 1.76 ms | 14.4 ms |
| 9,000 (60,250) | 50,000 + 0 | 38.4 / 53.6 ms | 1,500 / 500 | 1.7 / 1.7 MiB | 2.75 ms | 271 ms |
| 9,000 (19,450) | 5,000 + 5,000 | 56.0 / 53.2 ms | 1,950 / 1,450 | 2.8 / 2.8 MiB | 5.62 ms | 40.3 ms |

A correction to the figures above: the statement that finds the 500 rows costs 1.4 to 6 ms, but the store's read that
returns them costs 36 to 56 ms on SQLite, main's and (ii)'s alike, since most of it is per row returned: each row's
binding match, its `prev` (one backward search per stream in the page, then the previous row the page itself holds) and
its decoding. A CPU profile of the read as built at 50,000 rows (`-cpuprofile`, `pprof -focus StreamBacklog`) gave
about 8 ms of CPU a read, 60% of it in `streamPrev`'s statements and most of that in SQLite's page reads
(`_readDbPage`); the rest of the 48 to 54 ms is off the CPU and not broken down. The gain of (ii) on SQLite is in the
statement, the read that finds nothing (67 µs against 237 µs at 9,000 positions, the same at 1,000) and the avoided
(i); a batch of 500 rows costs about what it cost on main. The differences between the two columns of the store's
read are within what the machine's load moved between runs (the two runs of the same code in this section differ by
up to 1.7 times).

On Postgres as built (`TestMeasureSweeperBacklogShapeOnPostgres` on this code: "as built" is the schema and procedure
of this change, `outbox_unpumped_pos_idx` beside `outbox_unpumped_idx`; main, (a) and (b) made from it on the test's
database; the same run):

| History (head) | Deliverable + unbound | as built | main | (a) | (b) | Rows passed / removed by filter: as built, main | Buffers hit: as built, main |
|---|---|---|---|---|---|---|---|
| 1,000 (6,250) | 5,000 + 0 | 38.9 ms | 40.2 ms | 40.5 ms | 40.0 ms | 500 / 0, 500 / 100 | 8,326, 8,328 |
| 1,000 (52,150) | 50,000 + 0 | 27.4 ms | 27.7 ms | 27.5 ms | 26.9 ms | 500 / 0, 500 / 100 | 7,368, 7,370 |
| 1,000 (11,350) | 5,000 + 5,000 | 30.3 ms | 31.0 ms | 31.0 ms | 30.4 ms | 1,000 / 0, 1,000 / 50 | 12,887, 12,887 |
| 9,000 (14,350) | 5,000 + 0 | 40.1 ms | 40.3 ms | 40.5 ms | 39.6 ms | 500 / 0, 500 / 1,000 | 7,551, 7,574 |
| 9,000 (60,250) | 50,000 + 0 | 25.8 ms | 25.8 ms | 27.2 ms | 27.9 ms | 500 / 0, 500 / 1,000 | 7,608, 7,633 |
| 9,000 (19,450) | 5,000 + 5,000 | 40.6 ms | 40.4 ms | 40.1 ms | 38.7 ms | 1,450 / 0, 1,450 / 500 | 17,152, 17,152 |

As built the read seeks `outbox_unpumped_pos_idx` and removes no delivered row, where main removes the history's; its
time is main's, the read being the per-row match and the `prev` chain.

The write side as built. SQLite (`TestMeasureSQLiteOutboxWrites`, this code, main's state made by dropping the index on
the test's database; the store's counters; the median of three runs):

| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| main's: `outbox_unpumped_agent_pos_idx` alone | 721 µs | 115 µs | 10.6 ms | 96 µs |
| as built: and `outbox_unpumped_pos_idx` | 709 µs | 129 µs | 10.3 ms | 110 µs |

This run, on a busier machine, put a reply's commit within its spread and a mark 12 to 15% dearer; the run before it
(the table above, 652 against 705 µs) put a reply's commit 8% dearer and a mark 17%. Postgres
(`TestMeasurePostgresOutboxWrites`, this code, the index sets made on the test's database; wall clock; the median of
three runs):

| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| main: `outbox_unpumped_idx` alone | 1.19 ms | 153 µs | 6.46 ms | 107 µs |
| none | 1.18 ms | 146 µs | 6.33 ms | 96 µs |
| (b) alone: `outbox_unpumped_pos_idx` | 1.25 ms | 157 µs | 6.54 ms | 103 µs |
| as built: both | 1.21 ms | 152 µs | 6.68 ms | 109 µs |

On Postgres a second index of undelivered rows is within the runs' spread.

Which reads use `outbox_unpumped_idx` (condition 3 of the coordinator's brief). By search: the only statements in
`store/postgres` that test `pumped_at` or `created_at` on the outbox are `stream_backlog`'s page (`sql/002_procs.sql`)
and `mark_delivered`'s update by position; no module's Postgres store reads the outbox; outbound's `Pending`, the
session's streams, a tail's heal and the waits all read through `stream_backlog`; the reflection's backlog is counted
from the sweeper's own rows (`domain.BacklogOf`). By plan (`TestMeasurePostgresOutboxIndexUse`, `go test -tags measure
-run '^TestMeasurePostgresOutboxIndexUse$' -count=1 -v -timeout 30m ./tests/load/`: `auto_explain` for every connection
of the database, nested statements included, into the server's log; the sweeper's *old-unbound* shape at 9,000
positions and 120 other sessions whose replies no stream carries, `ANALYZE`d; each read made eight times): after the
`ANALYZE` no read uses it (the pump's read, the sweeper's, a session's whole backlog, a heal, a wait's probe,
`OutsideSince`, `LedgerSince`, `SessionSnapshot`, `Sweep`, `MarkDelivered`, `ArchiveSession`, `DeleteSession`). Before
it, while the database was being seeded and had no statistics, the pump's read of one session (`stream_backlog` with a
session and a limit, on its first calls on a connection, whose plans are made for their arguments) did: `Index Scan
using outbox_unpumped_idx on outbox_event o`, with `Filter: ((for_whom <> '@none'::text) AND (pos > '0'::bigint))` and
no index condition, the index read whole as a list of the rows not yet delivered, 899 times over the seed. So a read
does use it, and it was not removed then.

The coordinator's rule for removing it once (b) is built: only if the pump's read of one session, on a database with
no statistics, takes a plan at least as good without it, no delivered row read and no `Seq Scan` of the outbox
(`TestMeasurePostgresPumpReadWithoutTheOldIndex`, `go test -tags measure -run
'^TestMeasurePostgresPumpReadWithoutTheOldIndex$' -count=1 -v -timeout 60m ./tests/load/`: the *few* shape at 9,000
positions, autovacuum off, never analyzed, with the index and with it dropped on a second database seeded the same
way; `stream_backlog('w-s0', '', 0, false, NULL, 500)`; a connection's first call, a fresh connection each, and the
plan a connection keeps, through the store; the median of three runs of 50):

| `outbox_unpumped_idx` | Call | Mean | The page's read of the outbox | Rows removed by filter |
|---|---|---|---|---|
| kept | the first call | 8.11 ms | `Index Scan using outbox_unpumped_pos_idx on outbox_event o` | 0 |
| kept | the kept plan | 1.35 ms | `Seq Scan on outbox_event o` | 995 |
| dropped | the first call | 9.03 ms | `Index Scan using outbox_unpumped_pos_idx on outbox_event o` | 0 |
| dropped | the kept plan | 1.57 ms | `Seq Scan on outbox_event o` | 995 |

(The first call's time includes the connection's planning of the procedure.) Without statistics the old index is used
by neither plan: the two plans are the same with and without it. But the plan the pump's read keeps is a `Seq Scan` of
the outbox that removes every delivered row of the database, with the index or without, and after `ANALYZE` it is a
walk of `outbox_event_pkey` that removes them all too (968 of 973 in the plan test's seed): its test
`(p_delivered OR o.pumped_at IS NULL)` and `(p_session = '' OR a.session_id = p_session)` prove no partial index's
predicate and seek no session in the generic plan, as the sweeper's did. The rule's plan (no delivered row read, no
`Seq Scan`) is met by neither, so `outbox_unpumped_idx` stays in the schema, (b) is built beside it, and the decision is
the coordinator's. The pump's read of one session on Postgres reading every outbox row of the database in its kept plan
is a finding of its own (docs/tasks.md), fixed below.

**The pump's read of one session on Postgres** (2026-11-13, the same machine, Go 1.27.1, macOS; embedded Postgres 17).
`stream_backlog(session, '', 0, false, NULL, 500)`, the read after every commit that wrote for the outside, ran
`_stream_backlog_general` after pull request 128, and the plan a connection keeps for it is generic: its tests
`(p_delivered OR o.pumped_at IS NULL)` and `(p_session = '' OR a.session_id = p_session)` prove no partial index's
predicate and seek no session, so it read every outbox row of the database (a `Seq Scan` with no statistics, a walk of
`outbox_event_pkey` after `ANALYZE`, every delivered row removed by the filter), on every commit of every node.
`TestBacklogReadComputesPrevOncePerPage` (pull request 100) did not see it: it counts `_stream_prev`'s calls and
`EXPLAIN`s two look-alike statements written out with literals, which are planned for their values; it never read the
plan of the page's own scan inside the procedure, nor the generic plan a connection keeps.

*Where the plan tests are* (2026-11-15): `store/postgres/plans` ran 660.6 s on a runner against the package-time guard's 600 s warning, so the stream reads' tests (the heal's, a stream's prev, the pump's page, the backlog read's prev) moved to `store/postgres/plans/streams`, each package with its own embedded Postgres and the shared helpers in `store/plantest`; no test changed and none left the per-push run.

*Reading a kept plan.* `procedurePlans` (`store/plantest/keptplan.go`, integration tag) calls a procedure on one
fresh connection with `auto_explain` logging every nested statement (`ANALYZE`, `BUFFERS`) and returns the plans of
the first call (planned for its arguments), of the eleventh (the plan the connection keeps) and of a first call with
`plan_cache_mode = force_generic_plan` (the plan a connection keeps whenever the planner's comparison of costs picks the
generic one, which on another database it may); `withAndWithoutStatistics` runs a check with no statistics on the
outbox (autovacuum off on it, never analyzed, asserted) and again after `ANALYZE`. The sweeper's plan test uses it with
its assertions unchanged. Every procedure of `002_procs.sql` with a "this or all" argument, read with it on 120 other
sessions' 2,400 delivered rows (`TestKeptPlansOfTheThisOrAllProcedures`, which records and asserts only that each
statement ran; the rows it read are the figures here), the kept plan's read of the main table, no statistics / after
`ANALYZE`. The rows marked *before* are the survey on the schema before the id columns had their keys' collation
(below); *after*, on it:

| Procedure | "This or all" arguments | Looked at by | The kept plan's read of its main table (rows out of the scan; removed by its filter) |
|---|---|---|---|
| `stream_backlog` | `p_session`, `p_stream`, `p_delivered`, `p_older_than`, `p_limit` | a dispatcher | each case is one of the next four |
| `_stream_backlog_undelivered` (the sweeper's read) | `p_stream`, `p_older_than`, `p_limit` | `TestTheSweepersReadSeeksOnlyTheUndeliveredRows`, `TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize` | seeks `outbox_unpumped_pos_idx`, none removed; since 2026-11-13 a loop over it in chunks (*The sweeper's read, a loop*, below) |
| `_stream_backlog_session` (the pump's read, new) | `p_stream`, `p_older_than`, `p_limit` | `TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows` | seeks `outbox_unpumped_agent_pos_idx` by each actor, none removed |
| `_stream_backlog_stream` (a tail's heal, new 2026-11-13) | `p_stream`, `p_older_than`, `p_limit` | `TestTheHealsReadSeeksOnlyTheStreamsActorsRows` | seeks `outbox_pos_idx` by each actor the named stream can carry, the cursor a row comparison: 23 rows from 0 and 1 from the stream's last row, none removed, the first call, the kept and the generic plan, both ways (a bitmap scan of the index with no statistics) |
| `_stream_backlog_general` (every session, delivered rows too: no caller) | all five | `TestKeptPlansOfTheThisOrAllProcedures` | *as the heal's read, before the heal's statement*: *before*: scans every outbox row of the database past the cursor, 2,466 from 0 and 2,424 from the stream's last row (a `Seq Scan` with no statistics, `outbox_event_pkey` (pos > cursor) after `ANALYZE`); the session is a hash join, so none is "removed by filter". *After*: with no statistics the first call, the kept and the generic plan seek `outbox_pos_idx` by each of the session's actors (23 rows from 0, 1 from the last row, none removed); after `ANALYZE` the first call seeks, but the kept and the generic plan still walk `outbox_event_pkey` from the cursor, 2,466 and 2,424 rows: the heal's statement's cause; *now, every session's rows from a cursor, limit 100*: a bitmap scan of `outbox_pos_idx` by every actor of the database with no statistics (20 × 123), `outbox_event_pkey` from the cursor after `ANALYZE` (100 rows) |
| `_deliver` | `p_only` (NULL: every actor-target binding) | `TestTheOutboxReadsOfASessionsActorsSeekByActor` (since the collation change; before, the survey) | the bindings by `binding_session_idx` (a `Seq Scan` of the 123-row table after `ANALYZE`, the planner's choice by cost); for a session with an actor-target binding the outbox: *before*, a `Seq Scan` of every row, 2,466 removed to find none, with no statistics, and `outbox_event_pkey` from `p_after` after `ANALYZE` (the rows written since); *after*, the kept and the generic plan seek `outbox_pos_idx` by each of the session's actors both ways (0 rows × 2 actors, none removed; the first call after `ANALYZE`, planned for its arguments, reads the key from `p_after`, 0 rows) |
| `outside_since` | `p_limit` | `TestTheOutboxReadsOfASessionsActorsSeekByActor` (since the collation change) | *before*: scans every outbox row past `p_after`, 2,466 (a `Seq Scan` / `outbox_event_pkey`); *after*: the first call, the kept and the generic plan seek `outbox_pos_idx` by each of the session's actors both ways, 23 rows, none removed |
| `claim_due_agents` | `p_limit` | the same survey | scans: every agent of the database, 122 (a `Seq Scan` both ways, before and after; no index serves its test of a live agent) |
| `owed_lifecycle_calls` (a SQL function, inlined in the store's prepared statement) | `p_session` (empty: every session), `p_limit` | the same | a `Seq Scan` of `lifecycle_call` (empty here); its generic test of the session cannot seek `lifecycle_call_session_idx` |
| `set_caps` | `p_agent` (empty: the session) | the same | seeks: two statements by IF, each by key (`session_pkey`; a `Seq Scan` of 122 sessions after `ANALYZE` is the planner's choice by cost, and the same generic plan seeks the key with sequential scans off) |
| `_may_address` | `p_from` (empty or NULL: the outside) | read, not planned apart | two lookups by key, short-circuited |

`_stream_prev` takes no such argument but runs in the pump's read; its search written plainly kept a walk of
`outbox_event_pkey` backward from the page with the actor as a filter (2,457 rows out of the key, 2,436 removed by the
filter to find 20, with no statistics), and it is fixed with the pump's read (below). Arguments that are values a row is
built from, not bounds of a read (`_fork_rekey`, `_transition`'s `p_pos`, `fork_session`'s `p_as_of`, `commit_step`'s
`p_status` and `p_labels`, `_binding_depth`'s NULL source), are not on the list. The modules', the catalog's, the
directory's and the secret plane's Postgres stores define no SQL functions; their statements are Go with
placeholders, and are left. Three of the scans (the heal, `_deliver`'s outbox read, `outside_since`) shared one cause
besides the generic plan: `agent.id` was `COLLATE "C"` and `outbox_event.agent_id` the database's default, and a
comparison of two columns of different collations is made in the non-default one ("C"), which no index of
`outbox_event` by `agent_id` (in the default) can serve, so a join from a session's actors to their outbox rows could
not seek `outbox_pos_idx` (plain `o.agent_id = a.id` gave a hash join over a `Seq Scan` of the outbox; with `a.id
COLLATE "default"` the same generic plan sought `outbox_pos_idx`). Fixed on 2026-11-13 for every id column of every
schema: *Every id column has its key's collation*, below. The rows are in docs/tasks.md.

*The change.* `stream_backlog`'s case of a session named and not delivered (the pump's read, the outbound module's
`Pending`, a session's streams, arbortest's watch: every caller of that case names no stream) runs a statement of its
own, `_stream_backlog_session`: the general statement but for its page, which is driven from the session's actors a
stream binding can carry (`agent_session_idx`), each actor's rows sought in a lateral by `o.agent_id = a.id` (written
`a.id COLLATE "default"` until the id columns had their keys' collation, below), `o.pumped_at IS NULL` and
`o.for_whom <> '@none'` written as literals and `pos > p_after`, in position
order, at most the limit, the page the lowest limit of them in position order, so the page is the general statement's.
A stream named stays a filter: it tests the binding a row matched, which no index holds. What the read returns, its
order and its `prev` are unchanged; `TestThePumpsStatementReturnsWhatTheGeneralOneDoes` holds the two equal for the same
arguments, row for row and every column, `prev` included, whole and paged under limits that cut a stream and fall
between actors, on the comparison database of the sweeper's guard (with a second root no stream carries added to one
session); it fails when a predicate of the copy changes (the stream's test removed; `pos > p_after` made `>=`). The
contract suite passes untouched on every store. `_stream_prev`'s search now writes its bounds as row comparisons,
`(o.agent_id, o.pos) < (actor, before)` and `> (actor, best)`, which only `outbox_pos_idx (agent_id, pos)` can serve, so
its kept plan seeks the actor's rows (written plainly a range of positions looks narrower to a generic plan than one
actor's rows, and it walked the key through every session's rows written since the stream's previous row).
`TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows` (`store/postgres/plans/pump_plan_test.go`: the session's 20 delivered
replies, then 120 sessions' 2,400 delivered rows and 36 undelivered ones, then the session's 5 new rows; both ways; the
first call, the kept plan and the generic plan) asserts the page's read is `outbox_unpumped_agent_pos_idx`, nothing
removed by its filter, no more rows than the session's own, and in the kept and generic plans no `Seq Scan` of the
outbox and the key only for a bounded range (the `others` step's `pos BETWEEN lo AND hi`), and that the prev search
walks no key and removes no other actor's row. Red on main (the kept plan 2,461 rows out, 2,420 removed; the prev
search 2,436 removed) and green here.

*The index, by figures.* What the pump's statement seeks, three candidates: (i) the existing `outbox_pos_idx
(agent_id, pos)`, not partial, the test of a row not yet delivered a filter (made by writing it as the general one's);
(ii) a new `outbox_unpumped_agent_pos_idx ON outbox_event (agent_id, pos) WHERE pumped_at IS NULL AND for_whom <>
'@none'`, SQLite's; (iii) 128's `outbox_unpumped_pos_idx (pos)`, the sweeper's statement with the session tested as a
literal. And main, the general statement. Each made on the test's database from the functions the schema built, its
rows checked equal to the read as built (`TestMeasurePostgresPumpIndexCandidates`, `go test -tags measure -run
'^TestMeasurePostgresPumpIndexCandidates$' -count=1 -v -timeout 180m ./tests/load/`; `tests/load/measure_pg_pump_test.go`):
one session, an exposed root and a peer, nine positions a turn, every reply delivered, to 1,000 or 9,000 of its
positions; then other sessions' rows (100 sessions, 50 replies a commit, marked delivered in one statement for the
seed's speed); then the session's last commit in its shape (*none*, *one*, *burst* of 144). The outage cells: 5,000 or
50,000 rows not delivered and deliverable across the other sessions, the session's shape *one*; or within the session
itself (500 returned). `ANALYZE` after the seed. `StreamBacklog` through the store, the median of three runs of the mean
of 100 reads after 20; the kept plan's page read of the outbox (`auto_explain`), as rows out of the scan / rows removed
by its filter (*pkey* `outbox_event_pkey`, *pos_idx* `outbox_pos_idx`, *(ii)*, *(iii)*, *old* `outbox_unpumped_idx`,
*Bitmap* a bitmap scan of a partial index):

| Shape | Session positions | Other sessions' rows (delivered + not) | Shape (returned) | main | (i) | (ii) | (iii) |
|---|---|---|---|---|---|---|---|
| quiet | 1,000 | 1,000 | none (0) | 405 µs; pkey 0/1,111 | 694 µs; pkey 0/1,111 | 132 µs; old 0/0 | 100 µs; old 0/0 |
| quiet | 1,000 | 1,000 | one (1) | 1.22 ms; pkey 1/1,111 | 1.63 ms; pkey 0/1,112 | 1.07 ms; old 0/0 | 931 µs; old 1/0 |
| quiet | 1,000 | 1,000 | burst (144) | 5.32 ms; pkey 144/1,112 | 7.45 ms; pkey 144/1,184 | 6.73 ms; Bitmap 144/0 | 5.09 ms; (iii) 144/0 |
| quiet | 1,000 | 9,000 | none (0) | 3.17 ms; pkey 0/9,111 | 128 µs; pos_idx 0/56 | 107 µs; (iii) 0/0 | 91 µs; (iii) 0/0 |
| quiet | 1,000 | 9,000 | one (1) | 4.01 ms; pkey 1/9,111 | 1.10 ms; pos_idx 0/56 | 1.09 ms; (ii) 0/0 | 963 µs; (iii) 1/0 |
| quiet | 1,000 | 9,000 | burst (144) | 8.39 ms; pkey 144/9,112 | 6.80 ms; pos_idx 144/56 | 6.78 ms; (ii) 144/0 | 5.20 ms; (iii) 144/0 |
| quiet | 1,000 | 90,000 | none (0) | 1.14 ms; (iii) 0/0 | 306 µs; pos_idx 0/111 | 291 µs; (iii) 0/0 | 176 µs; (iii) 0/0 |
| quiet | 1,000 | 90,000 | one (1) | 1.95 ms; old 1/0 | 1.13 ms; pos_idx 1/111 | 1.12 ms; old 0/0 | 974 µs; old 1/0 |
| quiet | 1,000 | 90,000 | burst (144) | 12.6 ms; old 144/0 | 4.84 ms; pos_idx 144/112 | 6.30 ms; (ii) 144/0 | 4.74 ms; old 288/0 |
| quiet | 9,000 | 1,000 | none (0) | 470 µs; pkey 0/2,000 | 836 µs; pkey 0/2,000 | 119 µs; old 0/0 | 86 µs; old 0/0 |
| quiet | 9,000 | 1,000 | one (1) | 1.29 ms; pkey 1/2,000 | 1.79 ms; pkey 0/2,000 | 1.08 ms; old 0/0 | 942 µs; old 1/0 |
| quiet | 9,000 | 1,000 | burst (144) | 5.40 ms; pkey 144/2,001 | 7.62 ms; pkey 144/2,073 | 6.66 ms; Bitmap 144/0 | 5.07 ms; (iii) 144/0 |
| quiet | 9,000 | 9,000 | none (0) | 3.29 ms; pkey 0/10,000 | 186 µs; pos_idx 0/500 | 108 µs; (iii) 0/0 | 95 µs; (iii) 0/0 |
| quiet | 9,000 | 9,000 | one (1) | 4.46 ms; pkey 1/10,000 | 1.41 ms; pos_idx 0/500 | 1.34 ms; (ii) 0/0 | 1.15 ms; (iii) 1/0 |
| quiet | 9,000 | 9,000 | burst (144) | 6.41 ms; pkey 144/10,001 | 7.41 ms; pos_idx 144/500 | 7.11 ms; (ii) 144/0 | 5.62 ms; (iii) 144/0 |
| quiet | 9,000 | 90,000 | none (0) | 1.16 ms; (iii) 0/0 | 370 µs; pos_idx 0/1,000 | 282 µs; (iii) 0/0 | 171 µs; (iii) 0/0 |
| quiet | 9,000 | 90,000 | one (1) | 3.33 ms; (iii) 1/0 | 2.12 ms; pos_idx 1/1,000 | 2.66 ms; (iii) 0/0 | 1.96 ms; (iii) 1/0 |
| quiet | 9,000 | 90,000 | burst (144) | 18.9 ms; old 144/0 | 7.58 ms; pos_idx 144/1,001 | 10.2 ms; (ii) 144/0 | 7.86 ms; old 288/0 |
| outage, others | 1,000 | 1,000 + 5,000 | one (1) | 3.07 ms; pkey 5,001/1,111 | 1.71 ms; pos_idx 0/56 | 1.69 ms; (ii) 0/0 | 2.56 ms; (iii) 5,001/0 |
| outage, others | 1,000 | 1,000 + 50,000 | one (1) | 19.6 ms; pkey 50,001/1,111 | 1.85 ms; pos_idx 1/111 | 1.79 ms; (ii) 1/0 | 17.4 ms; (iii) 50,001/0 |
| outage, own (5,000) | 1,000 | 1,000 | rows (500) | 35.3 ms; pkey 500/1,111 | 34.5 ms; pkey 500/1,111 | 34.2 ms; (iii) 500/0 | 35.1 ms; (iii) 500/0 |
| outage, own (50,000) | 1,000 | 1,000 | rows (500) | 26.9 ms; pkey 500/1,111 | 24.0 ms; pkey 500/1,111 | 23.6 ms; (iii) 500/0 | 23.7 ms; (iii) 500/0 |

At 90,000 rows main's kept plan is no longer the generic one: the planner, comparing, keeps planning for the arguments
(`old` and `(iii)` there). And the plan a connection keeps while the database is quiet, met by an outage before an
`ANALYZE` replans it (`TestMeasurePostgresPumpPlanKeptIntoAnOutage`: each candidate's statement as a function of its
own name, called 20 times on a connection of its own on the 1,000-position session beside 9,000 delivered rows,
`ANALYZE`d, the session's one reply undelivered; then 50,000 rows not delivered written to other sessions, autovacuum
off on the outbox; then 100 calls through each warm connection):

| Candidate | The statement through its warm connection (mean) | The page's read of the outbox | Rows out / removed | Buffers |
|---|---|---|---|---|
| main | 16.3 ms | `outbox_event_pkey` | 50,001 / 9,111 | 13,489 |
| (i) | 1.47 ms | `outbox_pos_idx` | 0 (× 2 actors) / 56 | 87 |
| (ii) | 1.40 ms | `outbox_unpumped_agent_pos_idx` | 0 (× 2 actors) / 0 | 86 |
| (iii) | 514 ms | `outbox_unpumped_pos_idx` | 50,001 / 0 | 551,254 |

The choice is (ii). (iii) is the cheapest by 10 to 30% in the quiet cells, where every partial index holds a handful of
rows, but in the outage of other sessions it reads the whole backlog to find the session's row (5,001 and 50,001 rows,
17.4 ms at 50,000), and kept from a quiet database into an outage it costs 514 ms a read on every commit; the brief rules
it out on that. (i) reads every delivered row of the session's actors past `after` (0 for the pump, so the whole
session: 56 rows at 1,000 positions, 500 at 9,000, removed by its filter), a cost that grows with the session; it is
within the runs' spread of (ii) at these sizes and its buffers are a little above (ii)'s, and it adds no index. (ii)
removes no row in any cell, does not grow with the session or the database, and costs 1.7 to 1.8 ms in the outage of
other sessions against main's 3.1 and 19.6 ms. Its order and result are main's, so no STOP was needed. Main, the defect,
removes every delivered row of the database (1,111 to 10,001) wherever the generic plan is kept. In the outage within
the session all four read 500 rows and cost the same (24 to 35 ms), the per-row binding match and `prev` chain of the
backlog-shape table above. One more fact from these plans: in the quiet cells the planner does not always take (ii)
for the pump's statement; with a handful of undelivered rows in the database it reads them by `outbox_unpumped_idx` or
`outbox_unpumped_pos_idx` with the actor as a filter (`old 0/0`, `(iii) 0/0` in column (ii)), all of the database's
undelivered rows per actor, which is cheap while they are few and is replanned by the next `ANALYZE`; in every outage
cell, and kept into one, it took (ii).

On both stores the rows not yet delivered now have two partial indexes on purpose: by actor for the pump's read of one
session (`outbox_unpumped_agent_pos_idx`), and by position for the sweeper's read of every session
(`outbox_unpumped_pos_idx`).

*`outbox_unpumped_idx (created_at) WHERE pumped_at IS NULL`.* By search, after the change: no statement names it; the
statements that prove its predicate are the sweeper's and the pump's (both write `o.pumped_at IS NULL`). By the helper
(the pump's read with and without a limit and with an age, the sweeper's with and without an age and limit, a heal, a
session's stream with and without delivered rows, `outside_since`, `mark_delivered`; both ways, first, kept and generic
plans): the sweeper's statement's first call reads it, with no statistics (`Bitmap Index Scan on outbox_unpumped_idx`,
`Index Cond: (created_at < …)`, 42 rows) and after `ANALYZE` (`Index Scan using outbox_unpumped_idx`, 41 rows; also for
`stream_backlog('', '', 0, false, NULL, 0)`, the every-session read with no bound that arbortest's dump and the contract
suite make); and in the measured quiet databases above the pump's kept plan reads it (`old` in column (ii)). So reads
still use it, and it is not removed: the brief's rule stops there, and the decision is the coordinator's.

*The heal's read*, not changed there (it is now a statement of its own: *A tail's heal on Postgres*, below): `StreamBacklog{Session, Stream: root, After: cursor, Delivered: true, Limit: 100}`
(`usecase/tail.go`, `healPage`) runs `_stream_backlog_general`. On the 1,000-position session with other sessions'
delivered rows written after its history (`TestMeasurePostgresHealRead`, `go test -tags measure -run
'^TestMeasurePostgresHealRead$' -count=1 -v -timeout 60m ./tests/load/`; no statistics, autovacuum off on the tables the
read reads, asserted, then `ANALYZE`; the median of three runs of the mean of 100 reads after 20; the kept plan):

| Other sessions' rows | Statistics | Cursor | Returned | `StreamBacklog` | The page's read of the outbox | Rows out of the scan | Buffers |
|---|---|---|---|---|---|---|---|
| 1,000 | none | from the start | 100 | 5.31 ms | `Seq Scan` | 1,111 (× 2) | 1,835 |
| 1,000 | none | one row behind | 1 | 1.63 ms | `Seq Scan` | 1,001 (× 2), 110 removed | 156 |
| 1,000 | analyzed | from the start | 100 | 5.31 ms | `outbox_event_pkey` | 1,111 | 2,774 |
| 1,000 | analyzed | one row behind | 1 | 1.85 ms | `outbox_event_pkey` | 1,001 | 1,096 |
| 9,000 | none | from the start | 100 | 4.11 ms | `outbox_event_pkey` | 100 | 1,651 |
| 9,000 | none | one row behind | 1 | 6.19 ms | `outbox_event_pkey` | 9,001 | 12,332 |
| 9,000 | analyzed | from the start | 100 | 4.41 ms | `outbox_event_pkey` | 100 | 1,846 |
| 9,000 | analyzed | one row behind | 1 | 6.65 ms | `outbox_event_pkey` | 9,001 | 12,329 |
| 90,000 | none | from the start | 100 | 14.1 ms | `outbox_event_pkey` | 100 | 4,816 |
| 90,000 | none | one row behind | 1 | 65.4 ms | `outbox_event_pkey` | 90,001 | 128,899 |
| 90,000 | analyzed | from the start | 100 | 13.9 ms | `outbox_event_pkey` | 100 | 5,200 |
| 90,000 | analyzed | one row behind | 1 | 63.1 ms | `outbox_event_pkey` | 90,001 | 128,887 |

The heal walks the outbox's key from its cursor through every session's rows until it has a page of its stream's: a
tail that fell off one row behind, while 90,000 rows of other sessions were written, reads all of them (63 to 65 ms);
from the start it stops at its page only because the session's history is the oldest here. The session's actors are a
hash join, so no row is counted as removed by a filter. The P1 row of docs/tasks.md.

*A commit's whole cost* (`TestMeasurePostgresCommitCost`, `go test -tags measure -run
'^TestMeasurePostgresCommitCost$' -count=1 -v -timeout 60m ./tests/load/`, `MEASURE_PG_PROC=main` for main's
`stream_backlog` and `_stream_prev`, copied into the test, and main's indexes): a claim, then the `CommitStep` of one
reply, the pump's read, the append of its row to the root's stream on the in-memory ephemeral store and its
`MarkDelivered`, each timed by the wall clock, 200 turns after 20, on the 1,000-position session beside other
sessions' delivered rows, `ANALYZE`d; the median of three runs, a fresh database a run. The two were run back to back
(main, then as built), and the pair again:

| Pair | Procedure | Other sessions' rows | CommitStep | The pump's read | AppendStream | MarkDelivered | The turn's whole |
|---|---|---|---|---|---|---|---|
| 1 | main | 1,000 | 1.13 ms | 1.25 ms | 1.8 µs | 156 µs | 2.54 ms |
| 1 | as built | 1,000 | 1.18 ms | 1.15 ms | 2.0 µs | 161 µs | 2.49 ms |
| 1 | main | 9,000 | 1.91 ms | 4.03 ms | 2.1 µs | 169 µs | 6.11 ms |
| 1 | as built | 9,000 | 1.95 ms | 1.19 ms | 2.1 µs | 163 µs | 3.30 ms |
| 1 | main | 90,000 | 1.99 ms | 2.16 ms | 2.2 µs | 186 µs | 4.34 ms |
| 1 | as built | 90,000 | 2.18 ms | 1.53 ms | 4.1 µs | 199 µs | 3.92 ms |
| 2 | main | 1,000 | 2.23 ms | 2.16 ms | 8.1 µs | 308 µs | 4.71 ms |
| 2 | as built | 1,000 | 1.80 ms | 1.65 ms | 5.5 µs | 258 µs | 3.70 ms |
| 2 | main | 9,000 | 3.43 ms | 5.89 ms | 7.8 µs | 324 µs | 9.66 ms |
| 2 | as built | 9,000 | 3.58 ms | 2.04 ms | 7.7 µs | 304 µs | 5.94 ms |
| 2 | main | 90,000 | 3.14 ms | 3.33 ms | 7.0 µs | 350 µs | 6.83 ms |
| 2 | as built | 90,000 | 3.24 ms | 2.30 ms | 7.3 µs | 353 µs | 5.91 ms |

The second pair ran on a busier machine (every column of it 1.5 to 3 times the first's, the runners sharing it). Within
a pair the pump's read is what moved: at 9,000 other sessions' rows main's kept plan walks the outbox's key (4.0 and
5.9 ms) and the read as built does not (1.2 and 2.0 ms), so a turn's reply costs 3.3 ms instead of 6.1 (5.9 instead of
9.7); at 90,000 the planner keeps planning main's read for its arguments, which seeks, and the gap is 0.6 to 1 ms;
at 1,000 the two are within
0.1 to 0.5 ms. The commit, the append and the mark are the same in each pair. An earlier unpaired run of each,
an hour apart, gave main 2.63 / 6.53 / 4.50 ms and as built 4.44 / 5.17 / 4.42 ms for the whole turn, the machine's load
differing between them by more than the change.

The write side of the new index (`TestMeasurePostgresPumpIndexWrites`, `go test -tags measure -run
'^TestMeasurePostgresPumpIndexWrites$' -count=1 -v -timeout 60m ./tests/load/`; as 128's write table: the sweeper's
*clean* shape at 9,000 positions, 200 one-reply commits and 20 bursts of 144, every row marked; the median of three
runs):

| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| main: `outbox_unpumped_idx` and `outbox_unpumped_pos_idx` | 1.41 ms | 167 µs | 6.94 ms | 114 µs |
| as built: and `outbox_unpumped_agent_pos_idx` | 1.29 ms | 155 µs | 6.89 ms | 111 µs |

A third index of undelivered rows is within the runs' spread here.

**Every id column has its key's collation** (2026-11-13, the same machine, Go 1.27.1, macOS; embedded Postgres 17,
whose databases' default collation is the locale the server was initialized with, `en_US.UTF-8` here). The kernel's
keys are compared byte by byte (`COLLATE "C"`: `session.id`, `agent.id`, `binding.id`, `ledger_blob.sha` and the
placement derived from a session's id), as Go and SQLite compare strings. Many columns that refer to them had the
database's default, among them `outbox_event.agent_id`, `agent.session_id` and `message.to_agent`, though
`turn_step.agent_id` was "C". A comparison of two columns of different collations is made in the non-default one, so
an index of the default-collated column cannot serve a join of the two: the cause of the heal's, `_deliver`'s and
`outside_since`'s scans above, and of the two `COLLATE "default"` casts the pump's statement and `_stream_prev` wrote.
The rule now: a column that refers to a key has that key's collation, folded into each `CREATE TABLE` (schemas are
created fresh; no `ALTER`).

*The sweep.* Every column of every Postgres schema that holds an id joined to or compared with a key (the kernel's
`001_schema.sql`, the catalog's, the directory's, the secret plane's, each module's `store/postgres/schema.sql`;
there is no `module/coding/remotestore` and no telemetry schema on Postgres). *FK* marks a pair a foreign key
declares. "C" and default are the collations; *own* is a column that is itself a key, or whose values no column keys.

| Column | Before | Refers to | Its key's | After |
|---|---|---|---|---|
| `session.id`, `agent.id`, `binding.id`, `ledger_blob.sha` | "C" | own: the keys | | "C" |
| `session.placement` and every kernel table's `placement` | "C" | own: the placement, derived from the session's id (each table's from its session's or actor's id) | "C" | "C" |
| `session.successor`, `session.predecessor` | "C" | `session.id` | "C" | "C" |
| `session.entry_agent` | default | `agent.id` | "C" | "C" |
| `agent.session_id` (FK) | default | `session.id` | "C" | "C" |
| `agent.parent_id` (FK) | default | `agent.id` | "C" | "C" |
| `message.session_id` (FK) | default | `session.id` | "C" | "C" |
| `message.to_agent` (FK) | default | `agent.id` | "C" | "C" |
| `message.from_agent` | default | `agent.id` | "C" | "C" |
| `ledger_event.session_id` (FK) | default | `session.id` | "C" | "C" |
| `ledger_event.agent_id` ('' for the session's own) | default | `agent.id` | "C" | "C" |
| `turn_step.agent_id` (FK) | "C" | `agent.id` | "C" | "C" |
| `turn_step.entries_ref`, `outbox_event.payload_ref` | "C" | `ledger_blob.sha` | "C" | "C" |
| `outbox_event.agent_id` (FK) | default | `agent.id` | "C" | "C" |
| `binding.session_id` (FK) | default | `session.id` | "C" | "C" |
| `binding.source_actor`, `binding.target_actor`, `binding.target_stream` (the stream's root) | default | `agent.id` | "C" | "C" |
| `write_end.session_id`, `lifecycle_call.session_id` | "C" | `session.id` | "C" | "C" |
| `actor_ledger.agent_id` | default | `agent.id` | "C" | "C" |
| `lifecycle_call.from_session` | default | `session.id` | "C" | "C" |
| `session.external_id`, `message.message_id` | default | own: the caller's key of a session; a message's id within its session | | default |
| `agent.principal_participant` | default | own: a participant's id, held in `session.participants` (jsonb), which no column keys | | default |
| `session.app`, `lifecycle_call.app`, every `app` of the catalog, the secret plane and the modules but one | default | `catalog_build.app` | default | default |
| `quality_match.app` | "C" | `catalog_build.app` | default | "C", **left** (see the order below) |
| `session.build` | default | `catalog_build.digest` | default | default |
| `session.release_version` | default | `catalog_release.version` | default | default |
| the catalog's foreign keys (`catalog_release`, `catalog_revision`, `catalog_prompt_tag`) | default | the catalog's keys | default | default |
| `catalog_app_spend_session.session`, `catalog_app_spend_hour.session` | default | `session.id` | "C" | "C" |
| `catalog_prompt.id`, `catalog_build.digest`, `catalog_release.package_ref` | default | own | | default |
| `directory_invite.subject` (FK) | default | `directory_identity.subject` | default | default |
| `secret_record.key_id`, `secret_record.prev_key_id` | default | own: a wrapping key's record name | | default |
| `artifacts_version.session_id`, `memory_note.session_id`, `memory_note_revision.session_id`, `memory_call.session_id` | default | `session.id` | "C" | "C" |
| the modules' `placement` columns (artifacts, memory, outbound) | default | `session.placement` | "C" | "C" |
| `memory_note.partition_id` | default | `session.partition` | default | default |
| `connections_state.session`, `connections_wait.session` | default | `session.id` | "C" | "C" |
| `connections_wait.agent` | default | `agent.id` | "C" | "C" |
| `schedules_run.last_session`, `schedules_firing.session` | default | `session.id` | "C" | "C" |
| `outbound_cursor.session_id`, `outbound_attempt.session_id` | default | `session.id` | "C" | "C" |
| `outbound_cursor.actor` | default | `agent.id` | "C" | "C" |
| `outbound_cursor.agent` | default | own: the exposed root's definition name | | default |
| `quality_case.origin_session`, `quality_grade.session`, `quality_match.session` | default | `session.id` | "C" | "C" |
| `quality_follow.session` | "C" | `session.id` | "C" | "C" |
| `quality_match.monitor` | default | `quality_monitor.id` | "C" | "C" |
| `quality_counts.monitor` | "C" | `quality_monitor.id` | "C" | "C" |
| `quality_case.experiment`, `quality_case.benchmark`, `quality_replay.case_id`, `quality_replay.run`, `quality_grade.run`, `quality_grade.eval`, `quality_match.eval` | default | the quality module's keys | default | default |
| the `call_id` columns (artifacts, memory, connections, coding), `connections_state.id`, `quality_run.owner_id` | default | own | | default |
| `coding_workspace.actor`, `coding_wait.actor`, `coding_wait.agent` | default | `agent.id` | "C" | "C" (the cli session's change, after this one) |
| `coding_workspace.session`, `coding_approval.session`, `coding_wait.session` | default | `session.id` | "C" | "C" (the same) |

The six coding columns were exempt in the list until the cli session gave them their keys' collation in a change of
its own (2026-11-13), which removed the exemptions with it. The module's store has no join on them; three of its reads
order by `actor` as a tie-break (`List`, `Closed`, `Held`), now in byte order as the memory and SQLite stores give.

Not on the list: `agent.path`, the materialized path of ids, compared only with other paths by prefix
(`agent_path_idx`, `text_pattern_ops`); `memory_note.owner` and `written_by` and `artifacts_version.owner`, each an
actor's id, a definition, a group or a participant's subject by kind, so no single key; `agent.lease_holder` and the
modules' `owner` lease columns, a node's id, which no column keys. The left rows are the report's STOPs.

*The test that holds it.* `integtest.CheckIDCollations` (`store/integtest/collation.go`) reads the catalog after the
schemas are created: `pg_attribute` joined to `pg_collation` for every column, `pg_constraint` (`contype = 'f'`,
`conkey` paired with `confkey`) for the foreign keys. It fails (1) every column a foreign key pairs with a key column of
another collation, derived; (2) every entry of the hand list (`integtest.IDColumns`, `store/integtest/idcolumns.go`:
the references no foreign key declares, each with the key it refers to as `table.column`, or no key and why) whose
column or key is missing or whose collation differs from its key's; an entry may be *exempt* (a known difference left to
another change), logged and failed only once the difference is gone; (3) every collatable column whose name looks like
an id, `^(id|sha|digest|placement|session|agent|actor|app|subject)$` or ending `_id`, `_ref`, `_session`, `_agent`,
`_actor` or `_participant`, that is in no entry and no foreign key, with a message telling its author to add it with its
key. `TestEveryIDColumnHasItsKeysCollation` (`store/postgres/collation_test.go`) runs it on the kernel's schema;
`TestEveryIDColumnOfEverySchemaHasItsKeysCollation` (root package, `collation_integration_test.go`) creates every
schema on one database through each store's `New` and runs it with every entry required. Red on main: the kernel's
test named 15 columns (`agent.parent_id`, `agent.session_id`, `binding.session_id`, `ledger_event.session_id`,
`message.session_id`, `message.to_agent` and `outbox_event.agent_id` by their foreign keys; `session.entry_agent`,
`message.from_agent`, `ledger_event.agent_id`, `binding.source_actor`, `binding.target_actor`,
`binding.target_stream`, `actor_ledger.agent_id` and `lifecycle_call.from_session` by the list), and the root's
39: those 15 and 24 of the catalog and the modules. Green here, the seven left rows logged as exempt.

*The order.* A column that changes from the default collation to "C" sorts by its bytes. The ids the system writes
are `<placement>.<uuid>` or a bare UUID (`domain.PlacedID`; a placement is `[a-z0-9][a-z0-9_-]{0,63}`, a UUID lowercase
hex in the 8-4-4-4-12 form), a binding's `<root>:stream` or `<actor>:spawn`, and in tests names like `w-s0` and
`other-0-root`: lowercase letters, digits, `-`, `_`, `.` and `:`. A locale such as glibc's `en_US.UTF-8` ignores
punctuation at its first level, so byte order and the default collation's order differ for such ids where the
punctuation falls at different places (two placements of different lengths, `a-c` against `ab`); between two UUIDs of
the same form the hyphens fall alike and the hex digits order the same in both. Every query that orders, compares
with `<` or `>`, takes `min`, `max` or `DISTINCT ON`, or builds an ordered or unique index on a changed column:

- `_deliver`'s `ORDER BY t.to_agent` (the order of the commit's work notices, one per target): not a contract (no
  reader depends on the order of `pg_notify` within a transaction, and no test asserts it); now byte order, which is
  the order every other read of the kernel gives actors (`ORDER BY pa.id`, `a.id COLLATE "C"`).
- `v_bindings`' `ORDER BY b.session_id, b.id` (a view for an operator at `psql`; no Go reader): not a contract.
- `_stream_prev`'s `(o.agent_id, o.pos) < (actor, before)` and `> (actor, best)`: beside `o.agent_id = actor`, so
  they bound the positions alone; the result is the same.
- `claim_due_agents`' and `_deliver`'s `GROUP BY m.to_agent`: a grouping, no order; `claim_due_agents` orders by
  `a.id COLLATE "C"` already.
- The indexes on changed columns (`agent_session_idx`, `agent_open_instance_idx` (unique), `agent_parent_idx`, the
  message indexes, `ledger_event_session_idx`, `ledger_event_kind_idx`, `outbox_pos_idx`,
  `outbox_unpumped_agent_pos_idx`, `binding_session_idx`, `actor_ledger_pkey`, and the modules' keys and indexes
  holding a session or an actor): every read uses them with an equality on the changed column, so what they order is
  the columns after it; a unique index's equality is byte equality under both collations (both deterministic).
- The catalog's `ReadSpendHours` (`ORDER BY hour, session`) and the outbound module's cursor listing (`ORDER BY
  session_id, ingress`): their order is the store's contract, and the memory and SQLite stores give it by bytes (Go's
  `<`, SQLite's `BINARY`). On a database whose default collation is not "C" the Postgres order could differ from theirs
  for ids as above; it is now theirs. The contract suites pass unchanged.
- The kernel's Go reads order by `id` (already "C"), positions, sequence numbers and `partition` (unchanged); the
  modules' other orders are by columns not changed or written `COLLATE "C"` already (the quality module's `id
  COLLATE "C"`, `mkey`, `quality_follow`'s `session`); `outbound`'s `COUNT(DISTINCT session_id)` counts.
- `quality_match.app` is the one column whose key is default while it is "C": making it default would change
  `ClaimDue`'s `ORDER BY due_at, app, mkey` from the memory and SQLite stores' byte order for app names with a `-`, so
  it is left "C" and exempt in the list, for the coordinator.

No contract's order changes. (On this machine the difference does not even show: macOS's `en_US.UTF-8` orders
`a-c` before `ab` as bytes do, which `CheckIDCollations` logs; on Linux's glibc it does not.)

*The survey, before and after.* `TestKeptPlansOfTheThisOrAllProcedures` on main and here (the table above): the heal
seeks with no statistics and still walks the key in its kept plan after `ANALYZE`; `_deliver`'s outbox read and
`outside_since` seek `outbox_pos_idx` both ways, now asserted by `TestTheOutboxReadsOfASessionsActorsSeekByActor`
(`store/postgres/plans/outbox_actor_plan_test.go`; red on the schema before, 22 failures each way); `claim_due_agents` and
`owed_lifecycle_calls` are unchanged (a `Seq Scan` of `agent` and of `lifecycle_call`), left as recorded figures. Of
`outbox_unpumped_idx`, no plan of the survey reads it, before or after; in the plan tests here its one reader is the
sweeper's statement's first call after `ANALYZE` (`sweep_plan_test.go`).

*The others step, a regression the survey's table did not show, and its fix.* Making `outbox_event.agent_id`
comparable to `agent.id` changed which index a neighbouring condition used. The backlog read's `others` step (the
stream's rows in a page's range the page does not hold, in all three statements: `_stream_backlog_general`,
`_stream_backlog_session`, `_stream_backlog_undelivered`) joined `p.agent_id = pa.id AND p.pos BETWEEN x.lo AND
x.hi`. Before, the actor's equality could use no index, and the plan read the range by position
(`outbox_event_pkey`, `(pos >= x.lo) AND (pos <= x.hi)`: 5 rows in the pump plan test). With the collations equal, the
kept and the generic plan sought `outbox_pos_idx` by the actor alone (`Index Cond: (agent_id = pa.id)`) and tested the
range as a join filter: every row the actor ever wrote, on every commit (25 rows in the pump plan test, 22 of a heal's
23 dropped by the filter). Written as row comparisons, `(p.agent_id, p.pos) >= (pa.id, x.lo) AND (p.agent_id, p.pos)
<= (pa.id, x.hi)` as `_stream_prev`'s are, the plan was the same: the range stayed a join filter, because the
planner joins the bounds and the actors first and does not parameterize the outbox's read by both. What gives the
plan is a lateral the planner cannot flatten into the join: `CROSS JOIN LATERAL (SELECT … FROM outbox_read r WHERE
r.agent_id = pa.id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none' ORDER BY r.pos) p`, its `ORDER BY`
keeping it a subquery, so its read is parameterized by the actor and the bounds: `Index Cond: ((agent_id = pa.id) AND
(pos >= x.lo) AND (pos <= x.hi))`, 5 rows for the pump, 23 and 1 for a heal from 0 and one row behind, 3 × 13 for the
sweeper. `TestTheOthersStepReadsTheActorsRowsInThePagesRange` (`store/postgres/plans/others_plan_test.go`: the pump's read,
a heal from 0, a heal one row behind and the sweeper's read; the kept and the generic plan; no statistics and after
`ANALYZE`) asserts that every outbox node of the step has the range in its index condition and that no filter tests the
range: red before the fix, 32 failures; green after. The three statements' comparison tests pass unchanged, and what the
reads return and its order are unchanged. The pump's read by the session's length (`TestMeasurePostgresPumpReadBySessionLength`,
`tests/load/measure_pg_actorledger_test.go`: one reply undelivered, 1,000 other sessions' delivered rows,
`ANALYZE`d; through the store, the median of three runs of the mean of 100 reads after 20; the rows the kept plan's
`others` step reads):

| Session positions | Old schema (`a9d7e9d5`) | Before the fix (the collation alone) | After the fix |
|---|---|---|---|
| 1,000 | 718 µs; `outbox_event_pkey`, 1 row | 711 µs; `outbox_pos_idx` by the actor alone, 112 rows | 711 µs; `outbox_pos_idx` by the actor and the range, 1 row |
| 9,000 | 709 µs; `outbox_event_pkey`, 1 row | 766 µs; `outbox_pos_idx` by the actor alone, 1,001 rows | 718 µs; `outbox_pos_idx` by the actor and the range, 1 row |
| 90,000 | 721 µs; `outbox_event_pkey`, 1 row | 1.34 ms; `outbox_pos_idx` by the actor alone, 10,001 rows | 716 µs; `outbox_event_pkey` by the range, 1 row (the planner's choice there) |

(An earlier pair of the first two columns, on a busier machine: 0.71 / 0.72 / 0.93 ms and 0.88 / 0.88 / 2.08 ms.) The
three columns were run one after the other. Before the fix the step's read grew with the session (a row per row the
root ever wrote); after it, one row whatever the session's length, as on the old schema.

The lesson, written also beside the kept-plan helper (`store/plantest/keptplan.go`): making a comparison indexable
can change which index a neighbouring condition uses, so a change of a collation or of an index is followed by the
whole survey and every plan test, not only by the statements it was made for.

*The figures*, main (the schema before, `a9d7e9d5`) and here back to back, each pair one after the other on the
same machine; the median of three runs; the tests are the ones named above, the last two new
(`tests/load/measure_pg_collation_test.go`):

```
go test -tags measure -run '^TestMeasurePostgresPumpIndexWrites$' -count=1 -v -timeout 60m ./tests/load/
go test -tags measure -run '^TestMeasurePostgresCommitCost$' -count=1 -v -timeout 60m ./tests/load/
go test -tags measure -run '^TestMeasurePostgresHealRead$' -count=1 -v -timeout 60m ./tests/load/
go test -tags measure -run '^TestMeasurePostgresActorOutboxReads$' -count=1 -v -timeout 60m ./tests/load/
go test -tags measure -run '^TestMeasurePostgresClaimDueAgents$' -count=1 -v -timeout 60m ./tests/load/
```

The write side, since every index comparison on a changed column is now by bytes (the *clean* shape at 9,000
positions, the as-built indexes; two pairs):

| Pair | Schema | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|---|
| 1 | main | 1.21 ms | 155 µs | 6.74 ms | 110 µs |
| 1 | here | 1.33 ms | 158 µs | 6.44 ms | 111 µs |
| 2 | main | 1.22 ms | 156 µs | 6.81 ms | 112 µs |
| 2 | here | 1.21 ms | 153 µs | 6.39 ms | 110 µs |

Within the runs' spread (the one-reply commit's 0.1 ms in the first pair is not in the second). A commit's whole cost
(a reply's claim excluded: `CommitStep`, the pump's read, the append, `MarkDelivered`; `ANALYZE`d):

| Schema | Other sessions' rows | CommitStep | The pump's read | AppendStream | MarkDelivered | The turn's whole |
|---|---|---|---|---|---|---|
| main | 1,000 | 1.20 ms | 1.16 ms | 2.1 µs | 157 µs | 2.52 ms |
| here | 1,000 | 1.12 ms | 1.14 ms | 1.6 µs | 154 µs | 2.41 ms |
| main | 9,000 | 2.00 ms | 1.21 ms | 2.3 µs | 168 µs | 3.38 ms |
| here | 9,000 | 1.92 ms | 1.19 ms | 1.9 µs | 163 µs | 3.28 ms |
| main | 90,000 | 1.94 ms | 1.38 ms | 2.0 µs | 176 µs | 3.50 ms |
| here | 90,000 | 1.93 ms | 1.38 ms | 1.8 µs | 173 µs | 3.48 ms |

The same within 0.1 ms: the pump's read already sought by actor (its cast), and this session has no actor-target
binding. The heal's read (`StreamBacklog`, as `TestMeasurePostgresHealRead` above; the kept plan's page read of the
outbox, rows out / removed):

| Other sessions' rows | Statistics | Cursor | main | here |
|---|---|---|---|---|
| 1,000 | none | from the start | 5.18 ms; `Seq Scan` 1,111 × 2 / 0 | 3.48 ms; `outbox_pos_idx` 56 × 2 / 0 |
| 1,000 | none | one row behind | 1.51 ms; `Seq Scan` 1,001 × 2 / 110 | 883 µs; `outbox_pos_idx` 0 × 2 / 0 |
| 1,000 | analyzed | from the start | 5.42 ms; pkey 1,111 / 0 | 3.77 ms; pkey 1,111 / 0 |
| 1,000 | analyzed | one row behind | 1.58 ms; pkey 1,001 / 0 | 1.28 ms; pkey 1,001 / 0 |
| 9,000 | none | from the start | 4.16 ms; pkey 100 / 0 | 3.27 ms; `outbox_pos_idx` 56 × 2 / 0 |
| 9,000 | none | one row behind | 5.89 ms; pkey 9,001 / 0 | 886 µs; `outbox_pos_idx` 0 × 2 / 0 |
| 9,000 | analyzed | from the start | 4.08 ms; pkey 100 / 0 | 3.30 ms; pkey 100 / 0 |
| 9,000 | analyzed | one row behind | 5.24 ms; pkey 9,001 / 0 | 5.01 ms; pkey 9,001 / 0 |
| 90,000 | none | from the start | 12.6 ms; pkey 100 / 0 | 2.86 ms; `outbox_pos_idx` 56 × 2 / 0 |
| 90,000 | none | one row behind | 49.5 ms; pkey 90,001 / 0 | 1.00 ms; `outbox_pos_idx` 0 × 2 / 0 |
| 90,000 | analyzed | from the start | 9.89 ms; pkey 100 / 0 | 2.68 ms; pkey 100 / 0 |
| 90,000 | analyzed | one row behind | 48.5 ms; pkey 90,001 / 0 | 41.5 ms; pkey 90,001 / 0 |

With no statistics the heal is cured (1.0 ms one row behind at 90,000 against 49.5 ms); after `ANALYZE` the kept plan
still walks the key from the cursor, 41.5 ms one row behind at 90,000: the statement of its own is still needed (built since: *A tail's heal on Postgres*, below).
`outside_since` through the store (`OutsideSince`, no limit) and `_deliver` (a claim and the `CommitStep` of one reply
an actor-target binding carries to a listener, in a second session beside the 1,000-position one):

| Other sessions' rows | Statistics | Read | main | here |
|---|---|---|---|---|
| 1,000 | none | `OutsideSince` from the start (111 rows) | 2.27 ms; `Seq Scan` 1,112 | 2.19 ms; `outbox_pos_idx` 56 × 2 |
| 1,000 | none | `OutsideSince` one row behind (1) | 408 µs; `Seq Scan` 1,002, 110 removed | 308 µs; `outbox_pos_idx` 0 × 2 |
| 1,000 | none | the commit (`_deliver`) | 2.18 ms; `Seq Scan`, 1,432 removed | 2.11 ms; `outbox_pos_idx` 0 × 2 |
| 1,000 | analyzed | `OutsideSince` from the start | 2.44 ms; pkey 1,432 | 2.46 ms; pkey 1,432 |
| 1,000 | analyzed | `OutsideSince` one row behind | 629 µs; pkey 1,322 | 626 µs; pkey 1,322 |
| 1,000 | analyzed | the commit | 2.33 ms; pkey from `p_after`, 0 | 2.33 ms; pkey from `p_after`, 0 |
| 9,000 | none | `OutsideSince` from the start | 3.28 ms; Bitmap 9,112 | 2.15 ms; `outbox_pos_idx` 56 × 2 |
| 9,000 | none | `OutsideSince` one row behind | 1.37 ms; Bitmap 9,002 | 316 µs; `outbox_pos_idx` 0 × 2 |
| 9,000 | none | the commit | 2.80 ms; `Seq Scan`, 9,432 removed | 2.24 ms; `outbox_pos_idx` 0 × 2 |
| 9,000 | analyzed | `OutsideSince` from the start | 5.47 ms; pkey 9,432 | 2.04 ms; `outbox_pos_idx` 56 × 2 |
| 9,000 | analyzed | `OutsideSince` one row behind | 3.72 ms; pkey 9,322 | 303 µs; `outbox_pos_idx` 0 × 2 |
| 9,000 | analyzed | the commit | 3.42 ms; pkey from `p_after`, 0 | 3.23 ms; pkey from `p_after`, 0 |
| 90,000 | none | `OutsideSince` from the start | 14.2 ms; Bitmap 90,112 | 2.15 ms; `outbox_pos_idx` 56 × 2 |
| 90,000 | none | `OutsideSince` one row behind | 12.1 ms; Bitmap 90,002 | 334 µs; `outbox_pos_idx` 0 × 2 |
| 90,000 | none | the commit | 5.68 ms; `Seq Scan`, 90,432 removed | 2.32 ms; `outbox_pos_idx` 0 × 2 |
| 90,000 | analyzed | `OutsideSince` from the start | 36.9 ms; pkey 90,432 | 2.26 ms; `outbox_pos_idx` 56 × 2 |
| 90,000 | analyzed | `OutsideSince` one row behind | 34.7 ms; pkey 90,322 | 317 µs; `outbox_pos_idx` 0 × 2 |
| 90,000 | analyzed | the commit | 3.18 ms; pkey from `p_after`, 0 | 3.27 ms; pkey from `p_after`, 0 |

(*Bitmap* is a bitmap scan of `outbox_event_pkey` from `p_after`, every row past it; at 1,000 rows after `ANALYZE` the
planner reads the small outbox by its key here as on main, its choice by cost. The commit's plan is that of one
`_deliver` call made with its arguments on a fresh connection, after `ANALYZE` the key from `p_after`, which reads the
rows written since; the plan a node's connection keeps is `TestTheOutboxReadsOfASessionsActorsSeekByActor`'s.)
`outside_since` no longer grows with the database: 0.3 ms one row behind and 2.2 ms from the start whatever the
other sessions' rows, against 12 to 37 ms at 90,000. A commit through `_deliver` costs the same 2.1 to 2.3 ms with
no statistics where main's grew to 5.7 ms at 90,000.

`claim_due_agents` (`ClaimDue` through the store, the poll tick's limit of 256, agents 100 a session, every one
running, idle and unleased, nothing due, so none is claimed; the kept plan a `Seq Scan` of `agent` both ways, every
row read):

| Agents | No statistics | After `ANALYZE` |
|---|---|---|
| 1,000 | 1.76 ms | 2.15 ms |
| 10,000 | 15.6 ms | 19.3 ms |
| 100,000 | 152 ms | 186 ms |

About 1.5 to 1.9 µs an agent. It runs on every poll tick of every node with a free slot (`runtime/dispatcher.go`,
`poll`; `PollInterval` 1 s by default, `runtime/node.go`), so it is about 0.2% of a second at 1,000 live agents, 2%
at 10,000 and 15 to 19% at 100,000, per node, each tick holding a transaction for that long.

**A tail's heal on Postgres** (2026-11-13, the same machine, Go 1.27.1, macOS; embedded Postgres 17). The heal's
read, `StreamBacklog{Session, Stream: root, After: cursor, Delivered: true, Limit: 100}` (`usecase/tail.go`,
`healPage`: the edge's SSE tail and the Agent2Agent stream, which heals through the same use case), ran
`_stream_backlog_general`, whose kept plan after `ANALYZE` walked `outbox_event_pkey` from the cursor through every
session's rows written since. It is the one product reader with `Delivered`, and it always names a stream; the only
other readers with `Delivered` are tests (the contract suite's stream reads, `usecase/tail_heal_test.go` on the memory
store with no stream, `httpapi/tail_events_test.go`, the measure tests), and none reads every session with
`Delivered`.

*The change.* `stream_backlog`'s case of a session named with `Delivered` runs a statement of its own,
`_stream_backlog_stream`: the page is driven from the session's actors that a stream binding of the named stream can
carry (any stream binding of the session when no stream is named, a case no Postgres caller reads but that the guard
holds), chosen in a subquery kept from being pulled up (`OFFSET 0`), so the test of the bindings is made before any row
is read (written in the outer query, the plan made it a semi join after the lateral, which read the rows of every actor
of the session, those of its other streams too: `rows=40 loops=3` where the stream's one actor holds 40). Each actor's
rows after the cursor are sought in a lateral by `outbox_pos_idx (agent_id, pos)` in position order, at most the
limit, the page the lowest limit of them. The cursor is written as a row comparison, `(o.agent_id, o.pos) > (actor,
p_after)`, as `_stream_prev`'s bounds are: written plainly, `o.pos > p_after`, the plan for a session holding most of
the outbox (90,000 of its positions beside 1,000 other sessions' rows, `ANALYZE`d) walked `outbox_event_pkey` from the
cursor with the actor a filter, 1,000 rows of other sessions removed for a heal one row behind. The stream's test of the
row's matched binding stays a filter on the rows of the actors it can carry (a row is on the named stream only when the
lowest binding that matches it is that stream's, so an actor no binding of the stream can carry has none of its rows).
`others` and `prev` are the general statement's. The chain carries the page's rows whole and the read is the chain's
page rows: the page's limit is a parameter, the page was estimated at about one row, and the join of the chain back to
the page was planned as a nested loop over the chain for each page row (101 × 100), about 0.3 ms a page of 100 rows
against main where main's plan sought (1.85 against 2.19 ms at 9,000 positions and 90,000 other rows). The
statements of the pump and the sweeper, and the general one, keep that join; the pump's burst cells in the index table
above (`(ii)` 6.7 ms against main's 5.3 ms at 144 rows) may be the same cost, not measured apart. What the read returns,
its order and `prev` are unchanged; the contract suite passes untouched on every store; no index was added.

*For a session of several streams* the plan reads only the actors the named stream can carry: in the plan test's
session of two streams (an exposed root with an exposed child on its stream, and a second exposed root on its own), a
heal of the second root's stream reads one actor (`loops=1`), of the first root's two (the root and its child), never
the other stream's actor.

*The plan test.* `TestTheHealsReadSeeksOnlyTheStreamsActorsRows` (`store/postgres/plans/streams/heal_plan_test.go`, integration
tag), with `procedurePlans` on the real procedure, first call, kept and generic plan, with no statistics and after
`ANALYZE`, on two databases: 65 sessions' 1,300 delivered rows, then the session of two streams (40 rows an actor, every
row but the last turn's delivered), then 65 sessions' 1,300 rows more; and a session holding most of the outbox (3,000
rows) with 20 sessions' 400 rows after it. Heals from 0, one row behind, from the middle with a limit that cuts the
page, and of the stream an exposed child writes to. It asserts no `Seq Scan` of the outbox, `outbox_event_pkey` only for
a bounded range (the `others` step's), no row removed by any filter of a read of the outbox, no node reading more rows
than the session holds, the page step on `outbox_pos_idx` reading no more rows than the actors its stream carries, the
`others` step's range its index condition and never a filter, and the prev search walking no key and removing no row.
Red on main, 54 failures: on the first database 9 with no statistics (the page read every actor's rows, `rows=40
loops=3`) and 36 after `ANALYZE` (the walk of the key from the cursor), on the long session 9 after `ANALYZE`; and on
the statement here with its cursor written plainly, 17 on the long session after `ANALYZE`. Green here.

*The guard.* `TestTheHealsStatementReturnsWhatTheGeneralOneDoes` (`store/postgres/plans/pump_plan_test.go`, beside the
pump's and the sweeper's) holds `_stream_backlog_stream` to `_stream_backlog_general` for the same arguments with
`Delivered`, row for row and every column, `prev` included, whole and paged under limits of 1, 2, 3, 5 and 7, on the
comparison database with a session added whose root's rows go to two streams by their kind (a binding of its `line`
rows to the other root's stream, its id below the root's own), each stream, a stream of another session, no stream,
with and without an age bound. It is red when a predicate of the copy changes: the cursor `>` made `>=`; the stream's
test of the matched binding removed (red only on the added session: on the comparison database alone no actor is
carried by two streams); the actors' test without its no-stream case; the actors narrowed to the stream's root alone
(`_binding_depth(c, x) = 0`); the chain's page rows not selected.

*What still reaches `_stream_backlog_general`*: `stream_backlog` with no session and `Delivered` (every session's rows,
delivered or not). No product reader, no contract scenario and no test helper reads it; only the comparison tests call
the function by name. It stays, for the coordinator (the rows of docs/tasks.md).

*The figures.* `TestMeasurePostgresHealStatement` (`tests/load/measure_pg_heal_test.go`, `go test -tags measure -run
'^TestMeasurePostgresHealStatement$' -count=1 -v -timeout 180m ./tests/load/`): the pump's measure database (one
session of an exposed root and a peer, nine positions a turn, every reply delivered; here 18 positions more than the
cell's, so the root's stream holds more than 1,000 rows at 9,000) with other sessions' delivered rows written after
it, autovacuum off on the tables the read reads; with no statistics (asserted), then after `ANALYZE`. Main (the
dispatcher without the heal's case, so a heal runs `_stream_backlog_general`) and as built, back to back on the same
database, cell by cell. `StreamBacklog` through the store, the median of three runs of the mean of 100 reads after 20;
the kept plan's rows read from the outbox by every node of the page's statement and the prev search's, rows removed by
their filters (0 in every cell, both candidates), and the page statement's buffers:

| Session positions | Other sessions' rows | Statistics | Cursor (rows) | main | here |
|---|---|---|---|---|---|
| 1,000 | 1,000 | none | one row behind (1) | 566 µs; 11; 77 | 662 µs; 12; 82 |
| 1,000 | 1,000 | none | 100 rows behind (100) | 2.26 ms; 210; 1,668 | 2.09 ms; 210; 1,672 |
| 1,000 | 1,000 | none | from the start (100) | 2.25 ms; 212; 1,772 | 2.06 ms; 213; 1,776 |
| 1,000 | 1,000 | analyzed | one row behind | 817 µs; 1,012; 1,107 | 716 µs; 12; 86 |
| 1,000 | 1,000 | analyzed | 100 rows behind | 2.98 ms; 1,210; 2,598 | 2.54 ms; 210; 1,181 |
| 1,000 | 1,000 | analyzed | from the start | 2.90 ms; 1,213; 2,705 | 2.41 ms; 200; 1,171 |
| 1,000 | 9,000 | none | one row behind | 585 µs; 113; 83 | 683 µs; 114; 87 |
| 1,000 | 9,000 | none | 100 rows behind | 2.29 ms; 213; 1,869 | 2.05 ms; 213; 1,476 |
| 1,000 | 9,000 | none | from the start | 2.28 ms; 212; 1,986 | 1.90 ms; 200; 1,463 |
| 1,000 | 9,000 | analyzed | one row behind | 3.34 ms; 9,012; 12,339 | 763 µs; 12; 91 |
| 1,000 | 9,000 | analyzed | 100 rows behind | 2.93 ms; 210; 1,768 | 2.71 ms; 210; 1,384 |
| 1,000 | 9,000 | analyzed | from the start | 2.75 ms; 200; 1,758 | 2.40 ms; 200; 1,374 |
| 1,000 | 90,000 | none | one row behind | 624 µs; 113; 91 | 679 µs; 114; 90 |
| 1,000 | 90,000 | none | 100 rows behind | 2.03 ms; 213; 1,283 | 1.91 ms; 213; 1,083 |
| 1,000 | 90,000 | none | from the start | 2.09 ms; 212; 1,374 | 1.80 ms; 200; 1,070 |
| 1,000 | 90,000 | analyzed | one row behind | 27.6 ms; 90,012; 125,147 | 725 µs; 12; 94 |
| 1,000 | 90,000 | analyzed | 100 rows behind | 1.87 ms; 210; 1,474 | 1.93 ms; 210; 1,090 |
| 1,000 | 90,000 | analyzed | from the start | 1.74 ms; 200; 1,464 | 1.77 ms; 200; 1,080 |
| 9,000 | 1,000 | none | one row behind | 575 µs; 11; 77 | 693 µs; 12; 86 |
| 9,000 | 1,000 | none | 100 rows behind | 2.30 ms; 210; 1,666 | 2.13 ms; 210; 1,675 |
| 9,000 | 1,000 | none | from the start | 11.4 ms; 1,102; 9,801 | 11.3 ms; 1,102; 9,805 |
| 9,000 | 1,000 | analyzed | one row behind | 866 µs; 1,012; 1,105 | 746 µs; 12; 90 |
| 9,000 | 1,000 | analyzed | 100 rows behind | 2.76 ms; 210; 1,565 | 2.53 ms; 210; 1,184 |
| 9,000 | 1,000 | analyzed | from the start | 2.63 ms; 200; 1,560 | 2.39 ms; 200; 1,175 |
| 9,000 | 9,000 | none | one row behind | 708 µs; 1,002; 107 | 814 µs; 1,003; 115 |
| 9,000 | 9,000 | none | 100 rows behind | 2.44 ms; 1,102; 1,891 | 2.19 ms; 1,102; 1,503 |
| 9,000 | 9,000 | none | from the start | 11.7 ms; 1,102; 10,904 | 1.93 ms; 200; 1,467 |
| 9,000 | 9,000 | analyzed | one row behind | 3.35 ms; 10,003; 12,365 | 881 µs; 1,003; 122 |
| 9,000 | 9,000 | analyzed | 100 rows behind | 2.91 ms; 1,102; 1,791 | 2.69 ms; 1,102; 1,411 |
| 9,000 | 9,000 | analyzed | from the start | 2.70 ms; 200; 1,762 | 2.46 ms; 200; 1,378 |
| 9,000 | 90,000 | none | one row behind | 744 µs; 1,002; 115 | 831 µs; 1,003; 118 |
| 9,000 | 90,000 | none | 100 rows behind | 2.18 ms; 1,102; 1,305 | 2.05 ms; 1,102; 1,110 |
| 9,000 | 90,000 | none | from the start | 11.6 ms; 1,102; 8,514 | 1.77 ms; 200; 1,074 |
| 9,000 | 90,000 | analyzed | one row behind | 27.9 ms; 90,012; 125,552 | 755 µs; 12; 106 |
| 9,000 | 90,000 | analyzed | 100 rows behind | 1.89 ms; 210; 1,481 | 1.96 ms; 210; 1,101 |
| 9,000 | 90,000 | analyzed | from the start | 1.75 ms; 200; 1,476 | 1.81 ms; 200; 1,092 |
| 90,000 | 1,000 | none | one row behind | 1.96 ms; 10,002; 355 | 2.18 ms; 10,003; 405 |
| 90,000 | 1,000 | none | 100 rows behind | 3.83 ms; 10,102; 2,142 | 3.85 ms; 10,102; 1,795 |
| 90,000 | 1,000 | none | from the start | 109 ms; 10,102; 101,197 | 2.21 ms; 200; 1,512 |
| 90,000 | 1,000 | analyzed | one row behind | 869 µs; 1,012; 1,145 | 914 µs; 12; 136 |
| 90,000 | 1,000 | analyzed | 100 rows behind | 2.27 ms; 210; 1,469 | 2.17 ms; 210; 1,132 |
| 90,000 | 1,000 | analyzed | from the start | 2.25 ms; 200; 1,507 | 1.99 ms; 200; 1,121 |
| 90,000 | 9,000 | none | one row behind | 1.88 ms; 10,002; 355 | 2.12 ms; 10,003; 405 |
| 90,000 | 9,000 | none | 100 rows behind | 3.66 ms; 10,102; 2,142 | 3.55 ms; 10,102; 1,795 |
| 90,000 | 9,000 | none | from the start | 109 ms; 10,102; 101,197 | 2.16 ms; 200; 1,512 |
| 90,000 | 9,000 | analyzed | one row behind | 3.31 ms; 9,012; 12,820 | 900 µs; 12; 136 |
| 90,000 | 9,000 | analyzed | 100 rows behind | 2.55 ms; 210; 1,778 | 2.85 ms; 210; 1,431 |
| 90,000 | 9,000 | analyzed | from the start | 2.53 ms; 200; 1,814 | 2.65 ms; 200; 1,419 |
| 90,000 | 90,000 | none | one row behind | 1.89 ms; 10,002; 364 | 2.20 ms; 10,003; 411 |
| 90,000 | 90,000 | none | 100 rows behind | 3.37 ms; 10,102; 1,564 | 3.47 ms; 10,102; 1,405 |
| 90,000 | 90,000 | none | from the start | 110 ms; 10,102; 80,815 | 2.01 ms; 200; 1,122 |
| 90,000 | 90,000 | analyzed | one row behind | 28.8 ms; 90,012; 125,564 | 894 µs; 12; 150 |
| 90,000 | 90,000 | analyzed | 100 rows behind | 1.96 ms; 210; 1,496 | 2.15 ms; 210; 1,148 |
| 90,000 | 90,000 | analyzed | from the start | 1.99 ms; 200; 1,533 | 2.00 ms; 200; 1,136 |

(Each cell: the read through the store; the outbox rows read; the page statement's shared buffers hit.) One row
behind after `ANALYZE`, main reads every row written after the cursor, 9,000 to 90,000 rows of other sessions (3.3 to
28.8 ms); as built, 12 rows (0.7 to 0.9 ms) whatever the other sessions' rows. From the start with no statistics main
read every row of the root (10,102 rows, 109 ms at 90,000 positions, a bitmap scan and a sort); as built 200 rows,
about 2 ms. Elsewhere the two read the same rows, as built with fewer buffers, and their times differ by -0.5 to
+0.3 ms; the cells where as built is slower are: one row behind with no statistics, 0.06 to 0.3 ms (the actors'
subquery and the binding test made before the read), and three cells after `ANALYZE` where main's plan already
sought, 0.03 to 0.3 ms (90,000 positions beside 9,000 rows, 100 rows behind: 2.85 against 2.55 ms). These slower
cells read the same rows as main's and are kept in the table as measured; they were seen and accepted on 2026-11-13,
against the walk of every other session's rows that the statement removes and a plan that no longer depends on
whether the table has statistics. With no
statistics both read 1,000 to 10,000 rows one row behind at 9,000 and 90,000 positions: the prev search's
(`_stream_prev`) chunk of 64 rows read by a bitmap scan of `outbox_pos_idx`, which cannot stop at the chunk, so it reads
every earlier row of the actor; it is the pump's prev search too, unchanged here, and goes with the first `ANALYZE`.

A tail's heal end to end: `usecase.Tail.Read` as an operator, from a cursor 1,000 rows behind the root's last row on
an empty stream (the open's heal, `TailCursor.HealFrom`), ten pages of 100 and the short one that ends it, through the
store, the median of three runs of the mean of ten heals after two (the session at 1,000 positions holds too few rows):

| Session positions | Other sessions' rows | Statistics | main | here |
|---|---|---|---|---|
| 9,000 | 1,000 | none | 73.1 ms | 68.5 ms |
| 9,000 | 1,000 | analyzed | 28.5 ms | 26.2 ms |
| 9,000 | 9,000 | none | 72.7 ms | 22.5 ms |
| 9,000 | 9,000 | analyzed | 32.8 ms | 28.0 ms |
| 9,000 | 90,000 | none | 69.7 ms | 21.0 ms |
| 9,000 | 90,000 | analyzed | 48.0 ms | 20.8 ms |
| 90,000 | 1,000 | none | 90.9 ms | 36.4 ms |
| 90,000 | 1,000 | analyzed | 23.3 ms | 22.7 ms |
| 90,000 | 9,000 | none | 88.7 ms | 36.1 ms |
| 90,000 | 9,000 | analyzed | 28.4 ms | 29.5 ms |
| 90,000 | 90,000 | none | 84.4 ms | 36.0 ms |
| 90,000 | 90,000 | analyzed | 49.1 ms | 22.9 ms |

A heal of 1,000 rows is about 2 to 3.5 ms a page as built, against main's 2 to 8 ms; at 90,000 positions beside 9,000
rows after `ANALYZE` as built is 1.1 ms slower over eleven pages (4%), the cell above where main's plan already sought.

*The survey, before and after* (`TestKeptPlansOfTheThisOrAllProcedures`, the whole of it, on main and here): only the
heal's rows changed. Main's kept and generic plans after `ANALYZE` read `outbox_event_pkey` from the cursor, 2,466 rows
from 0 and 2,424 from the stream's last row; here they seek `outbox_pos_idx` by the actor, 23 and 1 rows, none
removed, both ways (with no statistics a bitmap scan of the same index, as main's). Every other row of the survey
(`_stream_prev`, `_deliver`, `outside_since`, `claim_due_agents`, `owed_lifecycle_calls`, `set_caps`) is the same,
row for row. The survey gains a row for the general statement's remaining case (every session from a cursor, limit
100): a bitmap scan of `outbox_pos_idx` by each of the database's 123 actors with no statistics, `outbox_event_pkey` from
the cursor after `ANALYZE` (100 rows); no caller reads it. `outbox_unpumped_idx` (dropped on 2026-11-13, *The sweeper's read, a loop*, below): in the survey and every plan test of
`store/postgres` (the heal's included) its one reader was then the sweeper's statement's first call after `ANALYZE`
(`Index Scan using outbox_unpumped_idx`, `TestTheSweepersReadSeeksOnlyTheUndeliveredRows`); no first call, kept or
generic plan of any other test reads it, with no statistics or after; the pump's quiet kept plans of the index table
above were not measured again.

**The sweeper's kept plan and the agent table's size** (2026-11-13, the same machine, embedded Postgres 17; from CI
run 43516399289, where `TestTheSweepersReadSeeksOnlyTheUndeliveredRows` failed). The sweeper's kept plan depends on
the `agent` table's physical size when the connection plans, by about two cost units. With `agent` at 8 pages, as the
test's seed leaves it, the kept plan is a nested loop that walks `outbox_unpumped_pos_idx` in position order and stops
at the limit (42.7). With `agent` at 6 pages, which a vacuum of it partway through its growth leaves (later updates
reuse the freed space), a sequential scan of `agent` and a hash join, every undelivered row read through
`outbox_unpumped_agent_pos_idx` (no statistics) or `outbox_unpumped_idx` (after `ANALYZE`) and a Sort for `ORDER BY
o.pos` costs less (about 40.2), and that is the plan kept. The variable was shown by setting it in a copy of the
test's seed, plans and `pg_class` read at the moment of planning: a `VACUUM agent` at session 91 of the seed (alone, or
with `session`, with or without `ANALYZE`) reproduces CI's plans cost for cost (`outbox_unpumped_agent_pos_idx (cost=0.14..8.18
rows=1 width=176)`, `outbox_unpumped_idx (cost=0.13..12.25 rows=1 width=102)`); real autovacuum at
`autovacuum_naptime = 1s`, nothing else changed, flipped 3 runs of 3 (the test itself under the same setting, on a
later main whose seed takes about 4 s, failed 1 run of 13, with `agent` vacuumed by autovacuum two to three times in
each); `ANALYZE agent` and `ANALYZE session` alone
mid-seed, a vacuum of `session` alone, and a vacuum of both after the seed (no truncation) did not flip it. The outbox
was not involved: its autovacuum was off and its `reltuples` -1 at planning in every variant. On CI the estimates
(rows=91 for `agent` and `session`) fit a vacuum and analyze at about 91 of the 121 sessions, which the test's check
of statistics, made on `outbox_event` alone, did not see (inferred, not observed there). Through `StreamBacklog` on
a held connection with the plan kept from the quiet shape, then an outage written (100 new sessions, 50,000
delivered rows, identical bodies, autovacuum off everywhere):

| Undelivered | Statistics when kept | Asserted plan: per call, rows read | Flipped plan: per call, rows read |
|---|---|---|---|
| 5,005 | none | 50 ms, 500 | 172 ms, 5,005 |
| 5,005 | analyzed | 60 ms, 500 | 171 ms, 5,005 |
| 50,005 | none | 49 ms, 500 | 1.28 s, 50,005 |
| 50,005 | analyzed | 59 ms, 500 | 1.30 s, 50,005 |

No variant read a delivered row; the flipped plans read and sort every undelivered row. A fresh connection planning in
the outage chose `outbox_unpumped_pos_idx` (26 to 27 ms), and a `VACUUM` or `ANALYZE` of a table the statement reads
replans a held connection. With distinct bodies (each reply its own `ledger_blob` row, 5,005 undelivered, 49,752
blobs) a plan kept after an `ANALYZE` that saw 7 blobs joins `ledger_blob` by a `Seq Scan` per row: 4.42 s a call on
the asserted plan and 26.7 s on the flipped one (51 and 169 ms with no statistics); every earlier figure of this
section was measured with bodies sharing one blob. The plan tests of `store/postgres` now hold autovacuum off on every
table of the schema from before the first row (`newPlanPool`, `store/plantest/planstate.go`), and every helper
that makes a plan asserts at that moment that autovacuum is off on every table and that the statistics are none on
any table or the test's own `ANALYZE` on every table (`assertPlanSteady`, `neverAnalyzed`). That steadies the tests;
it did not cure the statement, whose plan a node's autovacuum could still flip; the loop below does (`docs/tasks.md`, the two P1 rows of
2026-11-13 on the sweeper's kept plan and on `ledger_blob`). Both are members of one class, *A plan made young and kept* (below).

**The sweeper's read, a loop** (2026-11-13, the same machine, embedded Postgres 17). The sweeper's page is no longer
one statement's plan. `_stream_backlog_undelivered` loops: it asks `_stream_backlog_undelivered_chunk` for the rows
not yet delivered after its cursor, at most what the page still lacks (500 at most, 500 at a time with no limit),
and matches each chunk in a statement over the chunk alone (its agent, its session and its blob joined, the payload
as `outbox_read` makes it, the binding as the general statement chooses it, the stream named if any); it stops when
the page is full or a chunk comes back short, and the rest (bounds, others, chain) is the general statement's over
the page it made, passed as arrays. With no limit (`p_limit` 0) it reads the whole backlog into those arrays, held
in memory for the call; the sweeper always asks for 500, and the one caller of every session's backlog with no limit
is the test harness's failure dump (`arbortest/waitdump.go`). The bounds of each statement:

- the chunk (`SELECT o.* FROM outbox_event o WHERE o.pumped_at IS NULL AND o.for_whom <> '@none' AND o.pos > $1
  AND (age) ORDER BY o.pos LIMIT $3`, sorting off for the function, `SET enable_sort = off`): its plan in every
  cell of the probe is an Index Scan of `outbox_unpumped_pos_idx` with `Index Cond: (pos > $1)` under a Limit. That
  it has only this plan is argued, not proven: sorting off removes every plan that sorts; the one other plan that
  keeps position order is a walk of `outbox_event_pkey`, which reads the delivered rows too and has never been seen
  the cheaper. The probe below is the guard, run whenever the statement, an index of the outbox or a table the read
  joins changes. The index rows the loop reads are the page's and those its
  matching or its age dropped before the page's last row, never the backlog behind it.
- the statement over a chunk reads no outbox row (a Function Scan of the chunk); its joins of `agent`, `session` and
  `ledger_blob` are the planner's choice by cost, over at most 500 rows and never the outbox (in the kept plans, hash joins over a
  sequential scan of each, once a chunk), and it sorts at most a chunk's rows.
- the last statement reads the page from its arrays (a Function Scan); its others step and the prev search are the
  general statement's and are asserted as before (`TestTheOthersStepReadsTheActorsRowsInThePagesRange`, the pump's
  test). The function runs its statements' generic plans from the first call (`SET plan_cache_mode =
  force_generic_plan`): a plan made for its arguments sees the arrays' lengths, the plan cache never settled on the
  generic one, and the last statement was planned again on every call (1.0 ms a quiet read against 0.64 for the old
  statement, 0.69 to 0.71 with the generic plans).

The probe (`TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize`, `store/postgres/plans/sweep_plan_test.go`):
`backlogSeed`'s database with the test's own `VACUUM` after session 91 of 121 of each table the read reads
(`agent`, `binding`, `ledger_blob`, `outbox_event`, `session`, derived from the plans and asserted to be all of
them), one at a time and all together, and with none; with no statistics and after `ANALYZE`; first call, kept and
generic plan; a page of 500 and of 2. With `plan_cache_mode` forced generic on the function (it holds for the
chunk's statement and the functions the loop calls too) the three columns are one plan: the plans' text, without
what one execution measures, was equal across them in every cell, and the test asserts it; a copy of the function
without the setting, run on the same grid in a schema of the test's own, keeps position order as well, but there the
three columns differ in every cell (its first calls are plans made for their arguments, and the plan cache never
settles on the last statement's generic plan), and its generic plans are the function's. It asserts of every plan: the page's rows come off `outbox_unpumped_pos_idx`
by an index scan; no other read of the outbox in the page step but a probe of `outbox_event_pkey` by one position;
no Sort above a read of the outbox; no Seq Scan of the outbox; the index rows the page step reads (rows and rows
removed, times loops) no more than the index holds after the cursor up to the page's last row when the page is full,
or after the cursor when it is not. The plan helpers allow that `VACUUM` by name (`vacuumAt`, the table's comment),
and still refuse any other vacuum by hand and every automatic run. On the old statement it failed 33 cells of 84:
every cell after a `VACUUM` of `agent` (no statistics: `outbox_unpumped_agent_pos_idx` and a Sort, CI's plan cost for
cost; analyzed: `outbox_unpumped_idx` and a Sort), of `outbox_event` with no statistics (a Bitmap Heap Scan and a
Sort), of every table (a Sort, and 5 rows read for a page of 2), and every first call after `ANALYZE` (the
`outbox_unpumped_idx` and Sort the old test allowed). On the loop it passes every cell. The pump's and the heal's
reads were probed the same way with their own assertions and held, with no change to their statements
(`TestThePumpsReadKeepsItsPlanWhateverTheTablesSize`, `TestTheHealsReadKeepsItsPlanWhateverTheTablesSize`): the
pump's page step is `outbox_unpumped_agent_pos_idx` by each actor in every variant, 5 rows for the 5 the session
holds, with the merge's Sort over them; the heal's is a Bitmap Heap Scan of `outbox_pos_idx` with no statistics (all
of an actor's rows after the cursor and a Sort: 19 read for a page of 7) and an Index Scan of it after `ANALYZE` (7),
the same in every variant as with no `VACUUM`.

The copy test (`TestTheSweepersStatementReturnsWhatTheGeneralOneDoes`) and a second one several chunks deep
(`...AcrossChunks`, `chunkDB`: about 2,000 rows not yet delivered, a run of 700 rows no stream carries across the
first chunk's end, two streams, young rows, delivered rows and rows for no one between) hold the loop to
`_stream_backlog_general` for every stream, age, cursor and limit (none, 1 to 1,500, and pages). Each failed on a
mutation of the loop and passed restored: the stream's test left out (both tests red), one chunk only (both red), a
chunk of 500 whatever the page lacks (both red); a cursor not moved past a dropped row loops for ever (the test hung,
stopped by hand). That last mutation now fails at once: the loop raises `internal.store` when a chunk returned rows
and its cursor did not move to the chunk's last row (*the sweeper's read did not move its cursor past position 8
(the chunk's last position 511)*, both copy tests red in 2 s), and every test that calls the read does so under a
hang guard of its own (60 s, `readHangGuard`), which with the raise also taken out failed the copy test at 60.2 s
with a context deadline instead of hanging.

Through `StreamBacklog` as the sweeper calls it (`StreamQuery{OlderThan, Limit: 500}`), on one held connection whose
plan was kept from the quiet shape (12 sweeps), then an outage written (100 new sessions, 50,000 delivered rows, then
the rows not yet delivered); `TestMeasurePostgresSweeperLoop`, `tests/load/measure_pg_sweep_loop_test.go`, *before*
origin/main's statement created by the test in a schema of its own, *after* the store's. *Distinct*: every reply its
own `ledger_blob` row, in the quiet shape and the outage; *same*: one body throughout (the investigation's shape, the
figures above); *few blobs kept*: one body in the quiet shape and distinct in the outage (the 4.42 s shape). Each
time is the mean of 20 calls, or one call over 0.5 s; the machine was busy with other jobs (load 7 to 10), so the
quiet column moves by about 0.2 ms between cells; rows are the page step's reads of the outbox index; every
statement's rows were checked equal to the store's.

| Undelivered | Bodies | Statistics when kept | `VACUUM agent` mid-seed | Quiet: before / after | Outage: before / after | Rows read: before / after | Sort above the outbox: before / after |
|---|---|---|---|---|---|---|---|
| 5,005 | distinct | none | no | 0.93 / 1.01 ms | 24.5 / 24.3 ms | 500 / 500 | none / none |
| 5,005 | distinct | none | yes | 0.76 / 0.87 ms | 79.0 / 26.5 ms | 5,005 / 500 | top-N of 5,005 / none |
| 5,005 | distinct | analyzed | no | 1.19 / 1.33 ms | 60.5 / 65.8 ms | 500 / 500 | none / none |
| 5,005 | distinct | analyzed | yes | 1.30 / 1.45 ms | 84.1 / 28.2 ms | 5,005 / 500 | top-N / none |
| 5,005 | same | none | no | 0.68 / 0.74 ms | 20.7 / 13.1 ms | 500 / 500 | none / none |
| 5,005 | same | none | yes | 0.76 / 0.73 ms | 72.7 / 18.8 ms | 5,005 / 500 | top-N / none |
| 5,005 | same | analyzed | no | 0.72 / 0.77 ms | 25.2 / 17.0 ms | 500 / 500 | none / none |
| 5,005 | same | analyzed | yes | 0.80 / 0.74 ms | 71.8 / 18.2 ms | 5,005 / 500 | top-N / none |
| 5,005 | few blobs kept | none | no | 0.65 / 0.73 ms | 20.7 / 20.7 ms | 500 / 500 | none / none |
| 5,005 | few blobs kept | none | yes | 1.05 / 2.05 ms | 74.8 / 24.5 ms | 5,005 / 500 | top-N / none |
| 5,005 | few blobs kept | analyzed | no | 0.68 / 0.74 ms | 1.38 s / 689 ms | 500 / 500 | none / none |
| 5,005 | few blobs kept | analyzed | yes | 0.76 / 0.74 ms | 9.47 s / 822 ms | 5,005 / 500 | top-N / none |
| 50,005 | distinct | none | no | 0.67 / 0.78 ms | 21.4 / 36.8 ms | 500 / 500 | none / none |
| 50,005 | distinct | none | yes | 0.73 / 0.77 ms | 622 / 42.5 ms | 50,005 / 500 | top-N of 50,005 / none |
| 50,005 | distinct | analyzed | no | 0.70 / 0.82 ms | 28.1 / 38.7 ms | 500 / 500 | none / none |
| 50,005 | distinct | analyzed | yes | 0.81 / 0.85 ms | 581 / 43.6 ms | 50,005 / 500 | top-N / none |
| 50,005 | same | none | no | 0.68 / 0.82 ms | 22.1 / 15.2 ms | 500 / 500 | none / none |
| 50,005 | same | none | yes | 0.76 / 0.71 ms | 533 / 17.2 ms | 50,005 / 500 | top-N / none |
| 50,005 | same | analyzed | no | 0.86 / 0.80 ms | 26.1 / 19.1 ms | 500 / 500 | none / none |
| 50,005 | same | analyzed | yes | 0.93 / 1.06 ms | 547 / 17.7 ms | 50,005 / 500 | top-N / none |
| 50,005 | few blobs kept | none | no | 0.65 / 0.73 ms | 23.9 / 34.4 ms | 500 / 500 | none / none |
| 50,005 | few blobs kept | none | yes | 0.90 / 0.97 ms | 597 / 40.3 ms | 50,005 / 500 | top-N / none |
| 50,005 | few blobs kept | analyzed | no | 0.78 / 0.94 ms | 1.79 s / 932 ms | 500 / 500 | none / none |
| 50,005 | few blobs kept | analyzed | yes | 0.79 / 0.75 ms | 4 min 38 s / 1.10 s | 50,005 / 500 | top-N / none |

The flipped plan is gone: after a mid-seed `VACUUM` of `agent` the loop reads 500 rows and sorts none, 17 to 44 ms at
50,000 rows against 0.53 to 0.62 s (and 4 min 38 s in the few-blobs shape). Two shapes got slower, as measured, and
are accepted against a read that can no longer sort the backlog: the outage with distinct bodies and no flip, 21 to
28 ms before against 37 to 39 ms after at 50,005 rows (the chunk's statement scans `ledger_blob` once by a hash join,
56,000 to 101,000 rows), and the quiet read, by 50 to 70 µs (8 to 11%: 0.69 to 0.71 ms against 0.63 to 0.64 on an
idle connection, measured apart on one quiet database; the loop's extra statements), which the busy table above
shows as 0.0 to 0.15 ms in most cells. In the few-blobs shape the
old read's body join was a sequential scan of `ledger_blob` per row (24.9 million rows at 5,005; 3.75 billion
flipped at 50,005); the loop's page step reads `ledger_blob` once a chunk (55,007 and 100,007 rows), and the read
still takes 0.69 to 1.10 s: the rest is in the last statement, whose others step reads `outbox_read` with the
blob joined by a scan per row as before (inferred from the page step's figures, not read off that statement's plan).
That is the `ledger_blob` row's work (`docs/tasks.md`), not cured here: a plan made young and kept (*A plan made young
and kept*, below).

The chunk's cap, at 100, 250 and 500 (as built) on the same databases (the outage, after): with one body the three
are within a millisecond (13 to 20 ms); with distinct bodies 100 costs 121 to 148 ms and 250 61 to 83 ms against 24
to 66 ms for 500, since each chunk's statement scans `ledger_blob` once; 500 is the sweeper's limit, so a page of
rows the matching keeps is one chunk. The quiet read is the same at all three.

SQLite's sweeper read at the same shapes, unchanged (it reads in chunks of its limit; `TestMeasureSQLiteSweeperLoop`):
quiet 0.47 to 0.84 ms; the outage 59 ms (distinct) and 54 ms (same) at 5,000 rows, 119 and 124 ms at 50,000.

The outbox's writes with and without `outbox_unpumped_idx`, dropped by this change since no plan reads it
(`TestMeasurePostgresOutboxWrites`, median of 3 runs, 9,000 positions; *both* is the schema before, *(b) alone* the
schema now; a second run on the same busy machine came out about twice as slow everywhere and is not used):

| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |
|---|---|---|---|---|
| both (before) | 959 µs | 118 µs | 4.65 ms | 85.6 µs |
| `outbox_unpumped_pos_idx` alone (now) | 964 µs | 119 µs | 4.60 ms | 80.1 µs |
| `outbox_unpumped_idx` alone | 955 µs | 123 µs | 4.60 ms | 81.9 µs |
| none | 921 µs | 127 µs | 4.57 ms | 78.8 µs |

The differences are within the runs' noise.

**A plan made young and kept** (2026-11-13, the same machine, embedded Postgres 17.5). The class: a statement's plan,
made on a connection while the tables it reads are a page each and analyzed so, is sequential scans, and that
connection keeps it while the tables grow by orders of magnitude, until an `ANALYZE` or a `VACUUM` of a table it reads
(by autovacuum or by hand) invalidates it, or the pool closes the connection. It holds for every plan a connection
caches: a plpgsql function's statements and expressions, a foreign key's check (the trigger's own saved plan), and
every statement pgx sends (`QueryExecModeCacheStatement`, a cache of 512 prepared statements per connection: the
server plans them as it plans plpgsql's, custom plans for the first five executions, then a generic one it may keep).
A plan made with no statistics at all is not the same case: the planner then sizes a never-analyzed table at ten pages
at least, and its plans mostly seek. Three members were found one at a time before the class was named: *The sweeper's
kept plan and the agent table's size* (above), the `others` step that *The sweeper's read, a loop* left reading
`outbox_read` with the blob joined by a scan per row, and `ledger_blob` with distinct bodies (the next paragraph); each is
this. A fourth, 2026-11-14 (§4.6, *A, the backlog table, measured*): a plain join on a small table
walked the whole outbox's key with no statistics (a Merge Join over `outbox_event_pkey`, 101,205 rows read to return 5);
a `LATERAL` with `LIMIT 1` is what bounded it.

*The blob join* (`TestMeasurePostgresBlobJoin`, `tests/load/measure_pg_blobjoin_test.go`): the pump's session, every
reply its own blob, a held connection that planned in the young database with no statistics, after an `ANALYZE` there
(3 blobs), or after an `ANALYZE` at 1,000 blobs; then the session grown to 100, 1,000 or 9,000 positions and the database
to 1,000, 10,000 or 100,000 blobs, the statistics left as they were. With no statistics or the `ANALYZE` at 1,000 blobs
every read is the same as on a fresh connection (the pump's 0.68 to 1.02 ms, a turn 2.2 to 3.8 ms, the heal 0.7 to
2.9 ms; every body probed by `ledger_blob_pkey`). With the young `ANALYZE` at 100,000 blobs: the pump's read 0.40 to
0.46 s (fresh connection 0.9 ms; the outbox read by a sequential scan per agent of the database in `others`, the blob
table once), a turn 0.39 to 0.44 s, a heal 100 rows behind 2.5 to 3 minutes (`ledger_blob` by a sequential scan per
outbox row: 5.0 billion rows), the actor ledger's page 4 minutes, `OutsideSince` 8.4 ms, the follower's read one turn
behind 34 ms. A `VACUUM` of `outbox_event` from another connection brought the held connection's pump read from 460 ms
to 0.73 ms. The sweeper's loop in its few-blobs-kept shape spends its 0.68 to 0.74 s in the last statement's `others`
step (`ledger_blob` by a scan per row, 24.9 million rows over 500 loops); the chunk's matching statement is 28 to 45 ms.
SQLite joins every body by its key and no figure there depends on bodies being shared.

*The blob lookup, K-25* (2026-11-15, the same machine, embedded Postgres 17; `store/postgres/plans/blob_plan_test.go`,
`blob_readers_plan_test.go`, `tests/load/measure_k25_red_sequence_test.go`, `measure_k25_reads_test.go`). The sequence
that reaches the scan: a connection plans over a quiet database whose replies share one body (an `ANALYZE` that saw one
blob) and sweeps twelve times; an outage of 1,000 (or 24,400) delivered and 600 undelivered replies, each its own blob,
is written on other connections; the same connection sweeps again. The page step is already by key. The `others` step
reads `outbox_read`, and its plan, kept from a table of one page, was a nested loop whose inner side was an *Index Scan of
`ledger_blob_pkey` with no index condition*: with sequential scans off the planner could not take a `Seq Scan`, but a
walk of the whole index is an index scan too, and over a table it believes holds one or two rows it is cheaper than a
parameterized probe; the reference `b.sha = o.payload_ref` was a join filter, tested against every blob, once for each
outbox row (390,000 rows read for 500 returned at 1,602 blobs, 6,375,000 at 25,002; with no statistics, or with distinct
bodies from the start, the plan is a probe by key). The cure is in the two views: the blob is read by
`LEFT JOIN LATERAL (SELECT lb.body FROM ledger_blob lb WHERE lb.sha = <ref> LIMIT 1) b ON true`, which the planner
neither flattens nor reorders, so the lookup is a parameterized index scan whatever the table's size when planned. Call
12 on this machine, on a bare connection: before 43.6 ms (1,602 blobs) and 579 ms (25,002), after 13.5 and 14.0 ms (the
healthy cells 12.7 to 13.3 ms before, 13.4 to 13.9 after). The ordinary reads with healthy plans (median of 50, load
average 3 to 4, 120 sessions of 8 replies, a session of 600, an outage of 700 undelivered; kept and a fresh connection's
first call, no statistics and analyzed) are unchanged within noise: the sweeper's 500 rows 12.1 to 12.7 ms before, 12.1 to
12.2 after; the pump's read of one session 3.1 before and after; `LedgerSince` of 500 rows 2.8 to 3.1 before, 3.0 to 3.1
after; the actor ledger's page of 500 10.5 to 12.3 before, 10.6 to 12.6 after. Readers cured, by plan capture on
`TestEveryReaderOfTheLedgersBlobsReadsThemByKeyWhateverTheBodies`: the sweeper's read, the pump's read, a tail's heal, the
session's whole backlog and `load_steps` (each a scan per row in the kept plan after an `ANALYZE`); `outside_since`,
`_deliver`, `_maybe_close_session`, `_keep_outcome` and `resume_steps` were not reached by the sequences tried. *Not cured by that change:* the two readers the store sent from Go, `LedgerSince` and the actor's ledger, which the procedures' setting does not reach: the same kept plan was a `Seq Scan` of `ledger_blob` for each row, before and after (four cells, run with `ARBOR_K25_GO_READERS=1`). Cured the next day, below. SQLite has the plain join (`store/sqlite/sqlite.go`) but never runs `ANALYZE` and keeps no cost-based plan across a table's growth
(not re-captured here; `measure_sqlite_blobjoin_test.go` captures its plan); the memory store reads its blobs from a map by key.

*The two reads from Go, K-25's remainder* (2026-11-16, the same machine, embedded Postgres 17; load average 2.5 to 3.8 before, 3.6 to 4.2 after, so the figures are this machine's and the loads differ by about one;
`store/postgres/plans/blob_readers_plan_test.go`, `tests/load/measure_k25_pages_test.go`, `measure_k25_go_red_test.go`). `LedgerSince` and
the actor's ledger are procedures now, with the setting like every reader: `ledger_since_rows` and `ledger_since_steps`
(`LedgerSince`'s two reads, still in the one repeatable-read transaction it opens and merged by position in Go, so its rows and
steps are one moment: `TestLedgerSinceIsOneSnapshot`, and the contract case `SessionSnapshotIsOneRead` on the three stores) and
`actor_ledger_page` (forward, backward, with or without a bound, with or without a limit). Nothing changes on SQLite or the memory store. The first
cure tried, a lookup function for the blob alone, made the blob's red test green and left `LedgerSince` of 500 rows at 277 to 284
ms (372 to 421 before): the remainder was never only the blob. `LedgerSince`'s statement also read `outbox_event` by a
`Seq Scan` once a row (25,088 rows removed for each of 498 rows at 25,000 blobs), and a red test that watches one relation
passes over the second. So the red test (`TestTheLedgerReadsReadNoTableOnceForEachRowTheyReturn`) reads every relation of every
statement's plan: no node inside a loop is a sequential scan or reads more than 8 rows a loop, and no relation is read over the statement past
4 times the rows returned and 50, or, where it reads more, past its own rows once over and 4 times the rows returned by key. Red on `main` (a
`Seq Scan` of `ledger_blob`, `outbox_event`, `agent`, `message` and others a row), red under the first cure (`Seq Scan on outbox_event
o`, 1,689 rows a loop for 100 loops, 170,589 rows read for 102 returned), green now. What the cured plan still does, which the
test allows as a choice by cost with scans off and not a read a row (the survey's three new red cells): `ledger_since_rows`
reads `outbox_event` once over by a bitmap scan (1,689 rows for 102 returned in the test's database; 8,127 by
`outbox_event_pkey` in the survey's), `ledger_since_steps` walks `turn_step_pos_idx` from the position given in its kept and its generic
plan (8,222 rows, 83% of the table, in the survey's), and `actor_ledger_page` reads `ledger_event_pkey` whole on the survey's held connection (2,430 rows). A
fourth reader had the same disease and is dealt with below (the snapshot's own read of a session's steps, which the survey's
shared cell had hidden).

The red sequence, call 12 on a bare connection that kept its plan (one run each; `MEASURE_DELIVERED` 1,000 and 24,400, 1,607 and 25,007
blobs):

| Read, 500 rows | Blobs | Statistics | Before | After |
|---|---|---|---|---|
| `LedgerSince` | 1,607 | none | 0.69 ms | 0.74 ms |
| `LedgerSince` | 1,607 | analyzed | 6.07 ms (`ledger_blob` 53,300 rows read) | 0.85 ms (100 by key) |
| actor's ledger | 1,607 | none | 0.72 ms | 0.75 ms |
| actor's ledger | 1,607 | analyzed | 1.80 ms (53,301 read) | 0.48 ms (101 by key) |
| `LedgerSince` | 25,007 | none | 2.47 ms | 2.32 ms |
| `LedgerSince` | 25,007 | analyzed | 361 ms (3,363,990 read) | 4.40 ms (498 by key) |
| actor's ledger | 25,007 | none | 3.12 ms | 3.05 ms |
| actor's ledger | 25,007 | analyzed | 77.2 ms (3,242,071 read) | 2.02 ms (490 by key) |

The ordinary reads, in the database of the table above (120 sessions of 8 replies, a session of 700, an outage of 700 undelivered; every body its own blob;
median of 50 calls, three runs each, the median of the three, then its range when it
is wider than 0.1 ms; before → after, in ms; "kept" is the connection that made 12 calls first, "fresh" a new connection's first call; the read
of a page of n rows from the start of the session, or of the actor's ledger from its index 1 forward or from its head backward; "tail" the last n rows of `LedgerSince`):

| Read | Kept, no statistics | Fresh, no statistics | Kept, analyzed | Fresh, analyzed |
|---|---|---|---|---|
| `LedgerSince`, 1 row | 0.49 → 0.51 | 4.27 → 4.23 | 0.47 → 0.46 | 4.51 → 4.31 |
| `LedgerSince`, 10 rows | 0.57 → 0.58 | 5.18 → 5.13 | 0.54 → 0.52 | 4.57 → 5.17 |
| `LedgerSince`, 500 rows | 2.80 → 2.85 | 9.05 → 8.98 | 2.91 → 2.81 | 7.24 → 7.39 |
| `LedgerSince`, tail of 1 | 0.34 → 0.35 | 4.08 → 3.94 | 0.32 → 0.31 | 4.03 → 3.97 |
| `LedgerSince`, tail of 10 | 0.37 → 0.38 | 4.22 → 4.09 | 0.34 → 0.34 | 4.10 → 4.01 |
| Actor's ledger forward, 1 row | 0.47 → 0.46 | 3.31 → 3.25 | 0.31 → 0.30 | 3.32 → 3.09 |
| Actor's ledger forward, 10 rows | 0.67 → 0.64 | 30.1 → 30.1 | 0.48 → 0.48 | 3.55 → 3.22 |
| Actor's ledger forward, 500 rows | 12.5 (12.1 to 12.7) → 10.9 (10.8 to 11.0) | 30.3 → 30.7 | 10.9 (10.7 to 11.1) → 10.8 | 14.2 → 14.1 |
| Actor's ledger backward, 1 row | 0.46 → 0.47 | 3.40 → 3.29 | 0.31 → 0.30 | 3.30 → 3.12 |
| Actor's ledger backward, 10 rows | 0.63 → 0.66 | 29.4 → 3.47 | 0.50 → 0.48 | 3.49 → 3.15 |
| Actor's ledger backward, 500 rows | 10.5 → 10.8 | 29.9 → 30.6 | 10.7 → 10.6 | 14.0 → 14.1 |

Everything is within the runs' spread of each other, with two exceptions: the first call of `LedgerSince` of 10 rows on a fresh connection after an `ANALYZE` costs 0.6 ms more
(4.57 → 5.17, the three runs agreeing: 4.54 to 4.60 before, 5.15 to 5.20 after), and the actor's ledger's 10-row backward read on a
fresh connection with no statistics went from 29.4 to 3.5 ms (its forward twin stays at 30 ms: the first call's plan is a choice
the planner makes by the statistics' absence, not one the change meant; a first call of these reads with no statistics costs about 30 ms). A tail reads small pages most: the 1- and 10-row figures
on a kept connection are within 0.02 ms of the Go statements'.

*K-25's remainder, the second part* (2026-11-16, the coordinator's changes on the pull request; this machine, load average 2.7 to
4.5, before and after measured one after the other so the loads differ). **The backward bound.** `actor_ledger_page` first
said `(p_from <= 0 OR l.idx <= p_from)` for its backward read. In a plan made for its values the argument is a constant and the
bound an index condition; in the plan a connection keeps and the generic one it is a filter, and the read walks the actor's index
from its head down to the bound: paging back from index 20 of a ledger of 2,000 entries read 1,990 rows of `actor_ledger`
for a page of 10 (`Filter: (($3 <= 0) OR (idx <= $3))`, `Rows Removed by Filter: 1980`, in the kept and the generic plan, with and without
statistics; the Go statement sent `l.idx <= $3` alone). `TestAPageOfALongActorLedgerReadsThePageNotTheLedger` (one actor of 2,000
entries, a page of 10 back from index 20, back from the head, forward from index 1,980 and from the start, in the three plans,
with and without statistics) was red as written on the kept and generic plans of the first case and green on the others.
Written `l.idx <= CASE WHEN p_from > 0 THEN p_from ELSE 9223372036854775807 END` the bound is an index condition on every plan
(`Index Cond: ((agent_id = ($1)::text) AND (idx <= CASE WHEN ($3 > 0) THEN $3 ELSE '9223372036854775807'::bigint END))`, 10 rows
read), but the read from the head, on a first call with no statistics, read the whole ledger (30 to 60 ms for 2,000 entries: the Go
statement's figure before K-25, against 3.5 ms for the OR form), so the procedure has a statement for each of its shapes
(backward from a bound, backward from the head, forward), the first two with a plain `l.idx <= p_from` or no bound; every plan of every
case then reads 10 rows of `actor_ledger` for the page of 10, except two that remain and were there before K-25: a first call with no
statistics reads the whole ledger forward from the start (2,000 rows, the planner believing the table a few rows), and a first call forward
from a high index reads its 21 rows' range. The forward bound is an index condition on the generic plan (`Index Cond: ((agent_id =
($1)::text) AND (idx >= $3))`), and the parameterised limit (`LIMIT CASE WHEN p_limit > 0 THEN p_limit END`) does not change
the generic plan's choice: its `Limit` returns the 10 rows with its index scan stopping at 10. What the test also shows, and
the survey's per-page costs hide: the rows an entry points at are read whatever the page, before K-25 as well: every step of the actor
with its blob (400 steps, 402 blobs) and every message it consumed (400) for any page of the ledger of 2,000, a `Materialize` under the nested
loop, so a console paging through a long ledger costs the ledger's length each page: not cured here, not measured past this size.
**`ledger_since_rows` and `ledger_since_steps` on a long session** (3,603 rows, 800 steps; a page of 10 past a position 30 from the end;
`TestLedgerSinceReadsOfALongSessionAtALatePosition`): `ledger_since_steps` reads 6 rows of `turn_step` for a page of 6 on all three
plans after an `ANALYZE` (the position bound is the index condition of a walk of `turn_step_pos_idx` from the cursor, bounded by the page), and,
with no statistics, 800 on all three (every step of the session's actors, then the filter); `ledger_since_rows` reads 19 rows of
`message` for 10 on the first call after an `ANALYZE` and 815 `message` and 798 `write_end` rows on its kept and generic plans, with and without
statistics, which is the session's length and not the page (a finding, not compared with the Go statement's, whose text it is). **The fourth reader.**
The snapshot's read of a session's steps (`stepsQuery`, a Go statement) is the procedure `session_steps` now, called in `SessionSnapshot`'s
own repeatable-read transaction (the contract case `SessionSnapshotIsOneRead` holds that one read, on the three stores; the statement
changed no shape of it), and `resume_steps`, which the claim reads the turn it resumes with and which was a SQL function
inlined into a Go statement, is plpgsql with the setting. The red test (renamed `TestTheLedgerReadsReadNoTableOnceForEachRowTheyReturn`: it forbids a
read once a row and allows a read once a table, which is the survey's business) has the snapshot's steps of a session of 63 steps with a blob each: red before
(`Seq Scan on ledger_blob`, 63 loops, 103,698 rows read for 63 returned, on the kept plan after an `ANALYZE`), green after. The claim's resume
is not in it: it reads the blobs by key, but reads every step of the actor whatever it returns (234 rows of `turn_step` read for a call that returned none, in the red
sequence's database), on a first call as well, a finding left alone. Every other Go statement that reads `turn_step_read` or `outbox_read` is
gone: the two views are read, in `store/postgres`, by `ledger_since_rows`, `ledger_since_steps`, `actor_ledger_page`, `session_steps`, `resume_steps`,
`load_steps` and the backlog procedures, and by no statement sent from Go. **The survey's key.** A cell was named by its function and the first
90 characters of its statement, and four cells stood for nine statements: the ledger's events with and without a kinds filter (both red held, analyzed young),
`GetSession` and the session list's read of the session table (`GetSession` red held and fresh, the list red held, analyzed young), the actor ledger's two branches
(both red held, analyzed young) and `fork_session`'s three sums of the meter (one red in both states, the others green); and the cell of the snapshot's steps,
the ledger's step rows and the claim's resume was one of them. The key now ends with `#` and six hex digits of the hash of the whole text (`statementKey`):
66 red cells on the whole grid (was 63) and 11 per push (was 12: the claim's resume cell is green); the cells of the old shared keys are split, `session_steps`
is new (red by cost with scans off: `turn_step_pos_idx` walked whole, 9,866 rows, to find a session's 244).

*K-76* (2026-11-19, customer impact). `actor_ledger_page` reads the page first: a `MATERIALIZED` expression over `actor_ledger`
by its key (the bound, the order, the limit), then the joins over those rows. Before, the planner's belief about the actor's
rows (none, or statistics that pre-dated it) made a nested loop over materialized joins rescanned for every row returned: 84 ms
a page of 200 on a kept plan and 6.3 to 11.2 s on a fresh connection at 30,000 ledger rows. Now 0.9 to 1.0 ms and 3.7 to 5.5 ms
(`docs/tasks.md` K-76 has the table). The function takes `enable_bitmapscan = off` (with no statistics the page itself was a
bitmap scan of the whole actor, sorted) and the outbox's join is a lateral probe with `OFFSET 0`. `TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState`
holds each page shape on each state of the statistics (`scripts/plan-survey.sh 60m ledger` for 10,000 and 30,000 rows).

Medians of 50, three runs, in ms; "before" the three changes of this part, "after" with them; kept connection, then a fresh connection's first call; a ledger of 2,000
entries (the long actor) and a session of 600 steps. No statistics, then analyzed. Backward from index 20, 10 rows: 0.81 → 0.70, 4.28 → 4.13; 0.80 → 0.71, 3.87 → 3.69 (the wide
bound walks 1,990 rows of an index in 0.1 ms at this size; the cost is the ledger's length). Backward from the head: 0.72 → 0.71, 3.92 → 3.71; 0.72 → 0.72, 4.14 → 3.59.
Forward from index 1,980: 0.72 → 0.70, 4.23 → 4.08; 0.73 → 0.72, 3.28 → 3.10. The snapshot's steps (600): 1.64 → 1.65, 4.97 → 4.61; 1.63 → 1.61, 4.78 → 4.56. The claim's
`resume_steps` (400 steps): 0.09 → 0.09, 2.06 → 1.79; 0.08 → 0.09, 2.05 → 1.74. The 1-, 10- and 500-row pages of the table above, re-measured with the three-statement
`actor_ledger_page`, are within 0.5 ms of it everywhere (the two longest, a first call with no statistics forward from the start, 29.6 → 29.1 ms for 10 rows and
30.8 → 30.1 for 500, are the same plan as before).

*The survey* (`TestTheYoungPlansOfEveryProcedureUsedGrown`, `store/postgres/youngplan_survey_test.go`, integration tag;
about 4 minutes). Every procedure of `002_procs.sql` that reads a table and the store's Go statements, reached as the
store reaches them (`probes()`, 45 probes; a write runs in a transaction rolled back after it, so the database keeps
its size; the connection's plans survive the rollback), planned on a held connection in a young database (three
sessions, every table a page) with no statistics or after an `ANALYZE` there, 11 calls each; then the database grown
through the store's own calls on other connections to 404 sessions, 2,022 agents, 8,127 outbox rows, 9,868 messages,
17,993 bodies, 31,907 actor-ledger rows (every body distinct, autovacuum off, no `ANALYZE`), and each probe run once
more with `auto_explain`. A statement is red when one loop of one of its reads takes a tenth of a table or more, or it
runs a sequential scan of a table of 200 rows or more. Each cell is read on three connections: the held one, a fresh
one in the grown database with the young statistics, and a fresh one after an `ANALYZE` of the grown database. 249 red
cells, the list `youngPlanRed` (`store/postgres/youngplan_red_test.go`), which the test asserts: 186 red on the held
connection alone (the class proper: 180 after the young `ANALYZE`, 6 with no statistics), 16 red on a fresh connection
with the young statistics too, 47 red after the grown `ANALYZE` as well (no index serves them: a read of every agent,
`claim_due_agents`, `sweep`'s walk, the duplicate checks over `jsonb_array_elements`, the fork's copies, the foreign
key check of `message.to_agent` a delete makes, `_maybe_close_session`'s terminate reason; they are not this class,
but listed). By path, red cells (kept young):

| Path | Red | Kept young | Young statistics | No index serves it |
|---|---|---|---|---|
| A commit's path (claim, commit, renew and release, a post, the pump's mark, the due batch) | 63 | 55 | 2 | 6 |
| The pump, the heal, the sweeper, `outside_since` | 17 | 10 | 1 | 6 |
| The claims and the poll | 15 | 8 | 1 | 6 |
| The ledger reads the console uses | 15 | 12 | 3 | 0 |
| Operator views | 6 | 3 | 1 | 2 |
| The rest (fork, import, archive, delete, kill, terminate, participants, clock, events, caps, instances, create) | 133 | 98 | 8 | 27 |

After the young `ANALYZE` nearly every statement a commit runs is a sequential scan in the plan the connection keeps,
key lookups included: `claim_agent`'s `SELECT … FROM agent x WHERE x.id = p_agent FOR NO KEY UPDATE`, `commit_step`'s
session row, its updates of the agent and the session, the turn's last step, `release_lease`, `renew_leases`,
`insert_message`'s checks, `due_messages`, `mark_delivered`'s two updates, and the foreign-key checks of
`message.session_id`, `ledger_event.session_id`, `binding.session_id` and `message.to_agent` (a `Seq Scan` of `session` or
`agent` that stops at its row). The pump's page step reads the outbox by a `Seq Scan` once per actor, the heal's reads
`ledger_blob` whole, `_stream_prev`'s four statements scan `binding`, `agent` and the outbox. The probes' times at this
size (held / fresh / after the grown `ANALYZE`, ms; never asserted; load 9 to 20): a whole turn 17.2 / 6.3 / 8.8, the
pump's read 7.5 / 2.9 / 0.8, a heal 100 rows behind 8.9 / 5.9 / 2.8, the follower's read one turn behind 21.4 / 1.3 / 1.1,
`LedgerSince` from 0 258 / 4.2 / 4.7, the actor ledger's page 52 / 1.0 / 1.3, a fork 2,418 / 35 / 35. With no
statistics the held column is the fresh column but for 6 cells. Two more states read the pump's, the heals' and the
sweeper's reads with the plans made again after the test's own `VACUUM` of every table they read at a tenth of the
growth: 2 and 2 cells, neither held alone (the sweeper's chunk match joins `ledger_blob` by a hash over its scan,
by cost; with no statistics its last statement scans `agent`). The VACUUM-mid-seed probes of those three reads stay
as they were; the survey adds the young-to-grown axis to every procedure.

A pitfall the survey met: a connection's first temporary table creates its temporary schema, a change of
`pg_namespace`, and that invalidates every plan the connection holds (`PlanCacheSysCallback`). `fork_session` makes one;
in a transaction rolled back, the schema goes too, and each fork replanned the whole connection, so the survey's held
column was planned grown (81 red cells); the survey's connection now keeps its temporary schema from the start. On a
node a connection's first fork resets its plans once. And a temporary schema made by any connection, in a database
where its slot had none, is a new row of `pg_namespace` that every connection of the database hears: a first run of the
cures' measure, whose connections were made one after another between warm-ups, had every earlier connection's young
plans replanned grown by the next one's connect (the measure now makes them all first).

Any statement that opens a connection inside the held window moves the held column for the same reason, since the temporary
schema's invalidation reaches every backend. Five cells were seen to move (analyzed young, held): `_stream_backlog_general`,
`_stream_backlog_undelivered`, `fork_session`, `ledger_since_rows` and `ledger_since_steps`.

*Plain statements.* Every module's and plane's Postgres store sends statements from Go (none defines a SQL
function): 235 call sites (catalog 62, directory 16, secrets 12, artifacts 17, coding 20, connections 21, memory 22,
outbound 19, quality 32, schedules 14), the kernel's own Go statements 42 more (`coordination.go`, `actorledger.go`,
`lifecycle.go`, `import.go`); there is no `module/coding/remotestore` and no telemetry store on Postgres. The node's pools
are `pgxpool.New(ctx, url)` (`external.go`, `openPostgres`), and every store is handed that pool (`Pool()`): pgx's
defaults, `QueryExecModeCacheStatement`, 512 statements cached per connection, `MaxConns` max(4, CPUs) (18 here),
`MaxConnLifetime` 1 h with no jitter, `MaxConnIdleTime` 30 min, `HealthCheckPeriod` 1 min (`pgxpool/pool.go`,
`conn.go`, v5.11.0; the URL may set `pool_max_conn_lifetime` and the rest). One statement shown
(`TestMeasureAPreparedStatementKeptYoung`, `module/memory/store/postgres/keptplan_measure_test.go`, tags integration and measure): the memory module's `Get` (its primary key, six parameters) on a
connection that ran it 11 times while `memory_note` held 3 rows after an `ANALYZE`, a plan the server kept generic (`Seq Scan
on memory_note`, `Filter: ((app = $1) AND ...)`); then the table grown to 100,003 rows through another connection, the
statistics left (reltuples 3, relpages 1): the same connection's `Get` is that `Seq Scan`, 100,002 rows removed by its
filter (7.2 ms under `auto_explain`); a fresh connection's eleventh `Get`, in the same statistics state, is an `Index
Scan using memory_note_session` (74 µs).
The kernel's own Go statements in the survey are red kept young in the same way (the ledger read, the actor ledger,
`LedgerEvents`, `GetAgent`, the snapshot's wakes; `FindSessions` with the young statistics). So every plain statement of every store
is in the class wherever its table can be one page when a connection first runs it five times.

*The exposure on a node* (`TestMeasurePostgresYoungPlanExposure`, `tests/load/measure_pg_youngplan_test.go`, measure
tag, 12 minutes of wall time a run). A node booted in process on an empty embedded Postgres, autovacuum at its defaults
(asserted: on, naptime 1 min, 3 workers, analyze after 50 rows and 10% changed), its pool pgx's defaults; the load
test's driver: one session of 120 turns, then waves of 10 sessions of 20 turns for 4 minutes and of 50 for 8, the
scripted model at 200 ms (1,860 to 2,000 sessions, about 39,000 outbox rows by the end). Every 10 s, on every idle
connection of the node's pool: the pump's read of the first session (its last reply made undelivered again) and its
heal 100 rows behind, timed, then explained. Every table was first autoanalyzed at 120 s (the outbox at 4,156 rows), then about every 60 s; in 12 minutes no
connection of the 18 kept a plan with a sequential scan of the outbox, `ledger_blob` or `agent` for either read, but
one connection once at 58 s, before any statistics (a `Seq Scan` of `agent`, 71 rows, the heal 9.25 ms). The worst
pump's read on any connection was 22.1 ms and the worst heal 55.6 ms, at load averages of 10 to 15. Two variants:
with a repeatable-read transaction held open from the first row to the end, autoanalyze ran as often (first at 120 s,
10 times), plans were made again after it, and sequential scans were seen on every connection only before it (39 to
119 s); the worst pump's read 12.7 ms and heal 28.2 ms; what the old snapshot cost was the vacuums' cleanup (`agent`
32,635 pages for 1,663 live rows at the end, against 446 pages for 1,911 without it). With three decoy tables of
2,000,000 dead rows each, their vacuums slowed by their own `autovacuum_vacuum_cost_delay` (100 ms) so that autovacuum's
three workers were held there, the outbox was last analyzed at 186 s at 5,925 rows and never again in the remaining 9
minutes, while it grew to 39,272 (6.6 times): the plans made at 5,925 rows stayed index scans (the worst pump's read
10.3 ms, heal 11.1 ms). So on such a node the plan made young lives until the first autoanalyze, about two minutes,
and a read in that window cost at most 15 ms here (the pump's read 3.45 ms and the heal 15.0 ms in the first 120 s; 28.2
ms with the snapshot held; the tables a few thousand rows); what makes it costly is a young
plan meeting a database grown tens of thousands of times, which takes autovacuum off, a database grown fast before its
first analyze, or a plan made from a page and used grown. With autovacuum off by an operator, the window is the
connection's life: an hour (`MaxConnLifetime`), or 30 minutes idle.

*The second window* (`TestMeasureYoungPlanSecondWindow`, `store/postgres/youngplan_measure_test.go`, tags integration
and measure): a held connection's plans of the pump's read and the heal made after an `ANALYZE` at N outbox rows and used
at 10 N and 100 N, the statistics left. Analyzed at 124, 1,021 and 10,013 rows, read at 10 and 100
times as many (up to 1,000,014): the held connection's plans and a fresh one's at the same moment were the same plans in
every cell, the pump's read 0.82 to 1.78 ms, a heal one row behind 0.82 to 2.08 ms, 100 rows behind 2.42 to 6.33 ms;
the one sequential scan, in every cell analyzed at 124 rows, of `binding` (227 rows, then 2,422), made by both
connections from those statistics. So at these sizes the harm needs a plan made while the outbox was a page (the
survey's young state, 7 rows; the blob join's, 2), not one made after an analyze at a hundred rows or more; and
autoanalyze's own threshold (50 rows and 10%) keeps a healthy node's kept plan within about a tenth of its table's
size. A second bad window needs autovacuum held off (the busy run above: a plan made at 5,925 rows used at 39,272, still
index scans).

*Candidates for the cure, measured on copies* (`TestMeasureYoungPlanCures`, the same file; none is built). The candidates, each on connections of its own in one database:
(a) a copy of each entry function (`stream_backlog`, `commit_step`, `claim_agent`, `due_messages`, `mark_delivered`,
`release_lease`) in a schema of the test's own with `SET enable_seqscan = off`, reached by the connection's search path
(the setting holds for the call, so for every function and foreign-key check it runs); (b) the same with `SET
plan_cache_mode = force_custom_plan`; (c1) `SET enable_seqscan = off` on the connection, as a pool's `AfterConnect`
would set it; (c2) `SET plan_cache_mode = force_custom_plan` on the connection. Shapes: young to grown (the survey's young
database after its `ANALYZE`, 11 calls, then 1,000 sessions of the seeder: outbox 20,127, `ledger_blob` 44,393, agent
5,022; read with the young statistics); quiet (that size, analyzed, 20 calls, then the median of 50); an outage of other
sessions (the quiet connections kept, then 50,011 rows not yet delivered across 500 other sessions, no `ANALYZE`). The
median ms of each read (load 6 to 9):

| Read | Shape | As built | (a) functions, seqscan off | (b) functions, custom plans | (c1) pool, seqscan off | (c2) pool, custom plans |
|---|---|---|---|---|---|---|
| The pump's read | young to grown | 15.6 (`Seq Scan` of the outbox, 20,127 × 6) | 1.34 | 2.01 | 1.03 | 2.05 |
| The pump's read | quiet | 0.78 | 0.77 | 1.38 | 0.77 | 1.47 |
| The pump's read | outage | 0.93 | 0.87 | 1.66 | 0.99 | 1.56 |
| A heal 100 rows behind | young to grown | 14.1 (`ledger_blob` and the outbox read whole) | 3.38 | 4.11 | 3.35 | 4.05 |
| A heal 100 rows behind | quiet | 2.32 | 2.34 | 4.24 (`Seq Scan` of `agent`, by cost) | 2.30 | 4.54 (the same) |
| A heal 100 rows behind | outage | 2.61 | 2.87 | 5.19 (the same) | 2.91 | 5.13 (the same) |
| The actor ledger, 50 back (a Go statement) | young to grown | 146 (`ledger_blob` whole) | not reached | not reached | 1.54 | 12.0 (the turn's steps probed 50 times, 6,000 rows) |
| The actor ledger | quiet | 0.79 | not reached | not reached | 0.79 | 1.34 |
| The actor ledger | outage | 0.91 | not reached | not reached | 1.03 | 1.50 |
| A commit of one reply (claim, commit, pump's read, mark) | young to grown | 49.8 | 6.67 (the claim's resume steps, a Go statement, still a `Seq Scan` of `turn_step`, 24,266) | 10.5 (the same) | 3.97 | 8.90 |
| A commit of one reply | quiet | 3.11 | 3.10 | 5.45 | 3.57 | 5.85 |
| A commit of one reply | outage | 4.15 | 4.03 | 6.41 | 3.85 | 6.55 |

The index the pump's page step reads the outbox by: as built `outbox_pos_idx` in the quiet and outage shapes (the
planner's choice by cost at this size, every row of each actor read, 20 removed of the subject's 120 a loop: not the
`outbox_unpumped_agent_pos_idx` the plan test asserts on its own seed); (a) and (c1) `outbox_unpumped_agent_pos_idx` young
to grown and `outbox_pos_idx` quiet and in the outage; (b) and (c2) `outbox_pos_idx` but in the outage
(`outbox_unpumped_agent_pos_idx`). None read every session's backlog (candidate (iii)'s plan) in the outage. So: every
candidate takes the young-to-grown reads from 14 to 146 ms to 1 to 12 ms. A function's setting (a, b) does not reach
the store's Go statements (the actor ledger, the claim's resume steps, every plane's and module's statement); the pool's
(c1, c2) reaches all of them, the planes' and modules' too. Custom plans (b, c2) cost their planning on every call: 0.6
to 0.7 ms on the pump's read, about 2 ms on the heal and 2.3 to 2.7 ms on a commit in the quiet shape, and they are chosen
by the statistics of the moment (the heal's quiet custom plan scans `agent`, 5,006 rows, where the kept plan seeks);
`_stream_backlog_undelivered`'s own `force_generic_plan` would need reconciling with them. Sequential scans off (a, c1)
cost nothing measurable here and leave every choice among indexes to cost; a statement that has no index path still
runs a `Seq Scan` (the setting penalizes, it does not forbid: `claim_due_agents`' scan of `agent`, the survey's 47
structural cells), and set on the connection it holds for every statement of every store, a plane's listing that ought
to read its small table whole among them (not seen in these reads; not surveyed). What remains a choice by cost under
(a) and (c1): which index (the pump's page by `outbox_pos_idx` or `outbox_unpumped_agent_pos_idx`), join orders, and the
hash joins over whole-index scans (not seen).

*The cure, decided and built* (2026-11-13). The coordinator chose (a), for certainty at no standing cost: on a node
kept by autovacuum the harm is the first two minutes and reads of 15 ms at worst, so a cure that costs every call
something was not worth it; not the pool-wide setting (c1), which holds for every statement of every store, the planes'
and modules' small tables among them, invisibly in the SQL; not custom plans (b, c2), which cost their planning on
every call (0.6 to 2.7 ms in the quiet shape) and pick by the statistics of the moment. Built: every plpgsql procedure
of `002_procs.sql` that reads or writes a table carries `SET enable_seqscan = off` in its header (49 functions; the
file's conventions say why), and `TestEveryProcedureThatReadsATableRunsWithSequentialScansOff`
(`store/postgres/procsettings_test.go`) holds the rule from `pg_proc.proconfig`, naming its exemptions: the 12 SQL
functions that read a table (PostgreSQL 17 plans a SQL function's statements again in each transaction that runs it,
or inlines it into its caller's plan, so it keeps no plan of its own, and a `SET` would forbid the inlining; the
survey shows each one's held cell equal to its fresh one) and the three plpgsql functions that read none
(`_fork_rekey`, `stream_backlog`, a dispatcher, and `_agent_row`). `_stream_backlog_undelivered_chunk` keeps its
`enable_sort = off` and `_stream_backlog_undelivered` its `plan_cache_mode = force_generic_plan` beside the new setting:
settings in a header are independent, each holding for the call. The real procedures against the same procedures
without the setting (copies of every function of the schema in a schema of the test's own, the `SET` line removed,
run on two connections of their own to show the spread; `TestMeasureTheCureOnTheRealProcedures`,
`store/postgres/youngplan_measure_test.go`, measure tag; the cures' shapes, the three connections' calls
interleaved, median of 50; load 6.9 to 9.1):

| Read | Shape | As built (1) | The cure | As built (2) |
|---|---|---|---|---|
| The pump's read | young to grown | 15.9 | 1.08 | 15.8 |
| A heal 100 rows behind | young to grown | 14.4 | 3.08 | 14.6 |
| A commit of one reply | young to grown | 52.6 | 5.81 (the claim's resume steps, a Go statement, still a `Seq Scan` of `turn_step`) | 51.7 |
| A post (`insert_message`) | young to grown | 3.52 | 0.50 | 3.21 |
| `claim_due_agents` | young to grown | 18.7 | 14.1 | 18.9 |
| The pump's read | quiet | 1.08 | 1.01 | 0.96 |
| A heal 100 rows behind | quiet | 2.79 | 2.71 | 2.76 |
| A commit of one reply | quiet | 4.08 | 3.93 | 3.94 |
| A post | quiet | 0.44 | 0.40 | 0.37 |
| `claim_due_agents` | quiet | 10.6 | 9.80 (a walk of `agent_pkey`, 5,006 rows, where as built scans `agent`) | 10.1 |
| The pump's read | outage | 1.08 | 1.01 | 0.98 |
| A heal 100 rows behind | outage | 2.81 | 2.75 | 2.76 |
| A commit of one reply | outage | 4.12 | 4.00 | 3.92 |
| A post | outage | 0.44 | 0.40 | 0.37 |
| `claim_due_agents` | outage | 10.7 | 9.84 | 10.2 |

No quiet or outage figure of the cure is outside the two as-built columns' spread, so the push and pop of the setting
on every call (and on the nested calls of each read) cost nothing measurable here. What the setting reaches
(`TestMeasureTheSettingsReach`, `store/postgres/youngplan_reach_measure_test.go`, measure tag): a function without
it called from one with it runs under it (`current_setting('enable_seqscan')` read in a plain SQL function: `off` called
from a function with the setting, `on` called from Go); a foreign key's check is the trigger's saved plan, one per
constraint and connection, made by whichever statement fires it first and kept for every later one: with its first
firings from `append_events` (with the setting) the check of `ledger_event.session_id` is `Index Scan using
session_pkey` young and grown, for `append_events` and for an insert sent from Go alike; with its first firings from
that insert sent from Go it is a `Seq Scan on session` young and grown, for both. On a node every statement that writes
a referencing column is a procedure's (no kernel Go statement inserts or updates one), so the checks are made under
the setting; the survey's foreign-key cells went green but `message.to_agent`'s on a delete, which no index serves.

The list after (`youngPlanRed`): 249 cells to 69, by path (a cell counted once, on the first path that reaches it):

| Path | Before | After | Go statements | No index serves it | A choice by cost with scans off |
|---|---|---|---|---|---|
| A commit's path | 63 | 7 | 2 | 0 | 5 |
| The pump, the heal, the sweeper, `outside_since` | 17 | 8 | 0 | 2 | 6 |
| The claims and the poll | 15 | 8 | 0 | 6 | 2 |
| The ledger reads the console uses | 15 | 9 | 9 | 0 | 0 |
| Operator views | 6 | 6 | 6 | 0 | 0 |
| The rest | 133 | 31 | 0 | 16 | 15 |

What (a) does not reach: the kernel's Go statements (17 cells: the claim's resume steps, which share their cell with
the ledger's step rows and the snapshot's, the actor ledger, `ledgerSince`, `LedgerEvents`, `GetAgent`, `FindSessions`
and `GetSession`, `ListPartitions`, the snapshot's wakes, and the operator views `v_due_work`, `v_residency`,
`v_bindings`, `v_conversation_flow`, `v_session_forest`, and `session_head` called from Go; `resume_steps` and
`owed_lifecycle_calls` are SQL functions inlined into the store's Go statements), and every plane's and module's
statement: docs/tasks.md has the P2 row. The statements no index serves stay red at any size (38 cells red after an
`ANALYZE` of the grown database, from 47: the duplicate checks over `jsonb_array_elements` of `create_session`,
`import_session` and `fork_session`'s agents and `commit_step`'s check of its sends' addressees now seek, so they were
choices by cost, not a missing index; one new cell, `_remove_rows`' delete of `ledger_origin` kept young as a walk of
`outbox_pos_idx`); docs/tasks.md has a row for each group.

Statements that still choose badly with sequential scans off, the young plan kept (the held connection after the
young `ANALYZE`, read grown; the fresh and grown connections seek): `commit_step`'s check of what it consumes (`SELECT
u.seq::text || ': ' || …`, an `Index Scan using message_pkey` of all 9,868 rows where a fresh connection probes one);
the `_subtree` inlined into `_terminate_by`, `_terminate_subtree` and `kill_subtree` (a `Bitmap Heap Scan on agent` of
1,619 rows, 80 %; also with no statistics, on a fresh connection too); `outside_since` (a walk of `outbox_event_pkey`,
8,127 rows); the sweeper's page (`agent_session_idx` walked, 2,022 rows); `_maybe_close_session`'s outbox test and its
`INSERT INTO lifecycle_call` (`outbox_pos_idx` and `outbox_event_pkey` walked, 8,127 rows); `_remove_rows`' deletes of
the outbox, `turn_step`, `ledger_blob`, `ledger_origin` and its list of refs (whole-index walks of 8,128 to 9,866 rows);
`fork_session`'s `jsonb_object_agg(a.id, …)` (`ledger_event` by a bitmap of all 2,430 rows). With no indexes to choose
from but whole ones the planner, told a scan costs more, walks an index in full: the penalty moves the read, it does not
bound it. And by cost on every connection: `_check_bindings`' duplicate check (a hashed subplan over a bitmap of every
binding), the sweeper's chunk match (a hash join over `agent_pkey` walked whole), `claim_due_agents` (`agent_pkey`
walked whole, where as built scans `agent`: the same rows), the fork's `x.id IN (SELECT value FROM
jsonb_each_text(v_bids))` (`binding_pkey` walked) and its `UPDATE agent a SET ledger_head` (`agent_pkey` walked). None is remade here. One cell is red only on the per-push subset:
`commit_step`'s ordering of its sends (`SELECT coalesce(array_agg(x ORDER BY …`, held, a walk of `agent_pkey`, 2,023
rows), green on the whole grid, whose other probes (the rest's) change the plan the held connection keeps; found by
running the subset with each other path added, not traced further.

*Two reads of a commit's path, cured (K-19, 2026-11-16; figures are this machine's, load average 3 to 6 with other sessions running; `TestMeasureProbesBCommit`, `TestMeasureK19IndexWrites`, medians of 50).*
Both were red after an `ANALYZE` of the grown database too. `_check_bindings`' duplicate check read the whole `binding` table
(a hashed subplan over a bitmap heap scan of every row, 20,674 to 21,076 rows per statement at 10,000 bindings, 2,474 to 2,876 at 1,000, in the first call's plan, the kept one and the generic one, with no statistics and analyzed), twice in a
commit that spawns, 1.6 to 2.2 ms a statement at 10,000; it now probes `binding_pkey` once per element (a scalar subquery per
element, which no plan makes a hash: an `Index Only Scan` of 0 rows, 0.004 to 0.007 ms a statement at 1,000 and 10,000, in all
three plans and both states), and the commit that spawns an actor with a binding went from 1.8 and 4.1 ms (none) at 1,000 and
10,000 bindings to 0.92 ms at both (analyzed 1.96 and 4.31 to 0.92 and 0.94). The check still runs twice in a spawning
commit and has to: the first call (the spawn's bindings) comes before the subscription's own checks (a behavior binds only
itself, then a source it holds), the second (spawn and subscription together) after them, so one call after them would name
the subscription's refusal where the spawn's bindings' were named first, and one before them the reverse; each is now cheap.
`_maybe_close_session`'s terminate reason (`SELECT m.payload ->> 'reason' FROM message m WHERE m.to_agent = v_entry AND m.kind
= 'terminate' ORDER BY m.seq LIMIT 1`) walked `message_pkey` over every older message (1,176 to 1,310 rows at 1,000 messages,
10,176 to 10,310 at 10,000, 0.10 to 0.16 and 0.87 to 1.09 ms); no existing index serves it (`message_inbox_idx` holds the
unprocessed, `message_processed_pos_idx` those consumed with a position, and a message a close drained has neither;
`message_session_idx` would read the session's messages up to the first terminate, not the actor's terminates), so `message_terminate_idx (to_agent, seq) WHERE
kind = 'terminate'` serves it: 1 row, 0.002 ms in every plan and state; the close commit at 10,000 messages went from 2.48
(none) and 2.08 (analyzed) ms to 1.69 and 1.37 ms, and at 1,000 stayed at 1.4. The same index serves `fork_session`'s test of
whether an actor heard a terminate (`v_term := EXISTS (…)`). What it costs a write, alternated with the index dropped, three
rounds each: `InsertMessage` of a terminate 0.258 against 0.263 ms (1,050 messages) and 0.263 against 0.260 (10,002), of a
user message (not in the index) 0.256 against 0.257 and 0.256 against 0.260; `TerminateSubtree` of a root and two children
0.617 against 0.644 and 1.186 against 1.231; the `CommitStep` of a child that consumes its terminate and closes 1.687 against
1.680 and 1.700 against 1.710; the entry root's closing commit 1.635 against 1.810 (noisy: 1.55 to 2.41 without, 1.35 to 1.89
with) at 1,050 and 3.107 against 2.247 at 10,002: the write paths' differences are inside the rounds' own spread. It can
not bloat as the outbox's partial indexes did: a message's kind never changes, so no row leaves the predicate, and a row
is touched only by the update that consumes it (as every index of `message` is). It held 2,232 terminate rows in 114,688 bytes
and 4,464 in 204,800 (`message_pkey`: 221,184 and 483,328) after the writes' own sessions, autovacuum off. Its growth
over time was not measured, only these sizes: it is worth measuring on a store where terminates are a large share of the messages
(many short sessions, each ended by a terminate), since an entry leaves only when its session's rows are deleted. The survey's
cells for these (`youngPlanRed`: `_check_bindings`' two, `_maybe_close_session`'s reason two, `fork_session`'s `v_term` two)
are green and removed: 67 to 61 on the whole grid, 14 to 12 per push. `TestTheDuplicateCheckOfBindingsProbesTheTableByKey` and
`TestTheReasonASessionEndedIsReadFromTheEntryRootsTerminatesAlone` (`store/postgres/plans/commitreads_plan_test.go`) hold
them. SQLite's two are bounded (`SEARCH binding USING COVERING INDEX sqlite_autoindex_binding_1`, `SEARCH message USING INDEX
message_to_idx (to_agent=?)` and a sort of the entry root's messages); the close commit there measured 0.92, 1.23 and 3.85 ms
at 1,000, 10,000 and 100,000 messages, which the plans of these two do not explain (not traced). The memory store's close
loops over every agent, every outbox row and every message of the store (`maybeCloseSession`, `recordOutcome`, `outcomeOf`),
0.145, 1.74 and 21.9 ms at 1,000, 10,000 and 100,000 messages; a lookup by actor would need a structure it does not keep
and the other loops stay, so it is left, a row.

*The pump's page and its plan test* (`TestMeasureThePumpsPageIndex`, the reach file; load 9.1 to 9.6). The page step
reads the outbox by `outbox_pos_idx` in the cures' quiet and outage shapes while `pump_plan_test.go` asserts
`outbox_unpumped_agent_pos_idx`. Each index forced by dropping the other (and making it again after), the plan kept
(11 calls first), the page step's node timed by `auto_explain`, the read's median of 50:

| Shape | Plan | The page by | Rows the page step read | Its time (ms) | The read (ms) |
|---|---|---|---|---|---|
| 1,000 sessions, the subject's root 120 replies | as chosen | `outbox_pos_idx` | 120 (20 removed a loop, 6 loops) | 0.030 | 1.10 |
| the same | the other forced | `outbox_unpumped_agent_pos_idx` | 1 | 0.006 | 1.75 |
| 1,000 sessions, the subject's root 1,200 replies | as chosen | `outbox_pos_idx` | 1,200 (200 removed a loop) | 0.120 | 0.88 |
| the same | the other forced | `outbox_unpumped_agent_pos_idx` | 1 | 0.006 | 0.92 |
| `pumpSeed` (one actor, 20 delivered and 5 not; 120 others of 20) | as chosen | `outbox_unpumped_agent_pos_idx` | 5 | 0.002 | 0.81 |
| the same | `outbox_unpumped_agent_pos_idx` dropped | `outbox_unpumped_pos_idx` | 41 (36 removed) | 0.014 | 0.81 |

(The forced runs' whole read also loses `outbox_pos_idx` for the prev search and the others step, so only the page
step's figures compare.) A wrong plan: it reads the subject's whole history to find its few rows, every row of it on
every pump read, and the read grows with the session (120 rows at 120 replies, 1,200 at 1,200), where the partial index
reads the backlog alone. The cause shown (corrected 2026-11-14, from the pump's page's own probe; an earlier reading
here gave it as the generic plan sizing an actor's rows by the outbox's average, which was inferred, not shown) is the
partial index's size: every outbox row passes through `outbox_unpumped_agent_pos_idx` (written not yet delivered, then
marked), which held 145 pages for 15 live rows in the long shape, against `outbox_pos_idx`'s 176 pages for 21,206;
`VACUUM` does not shrink it; after `REINDEX` it is 2 pages and the same kept and generic plans read it (`pumpSeed`, whose
rows are written turn by turn, each read by the pump's read and marked before the next, leaves it 2 pages for 41 live
rows: which of the two a node's index looks like depends on its traffic, not measured). The choice is by
cost and moves with that bloat, and no form of the statement removes it without a change of the schema (the two
indexes have the same key columns, so every condition one takes the other takes too, and the planner's settings act on
plan types, never on an index): a table of the backlog alone is to be measured before it is built (`docs/tasks.md`, the
P1 row). On this SQL-written seed (rows inserted by SQL and marked by one bulk `UPDATE`, which no store path does; its
state is a seed's, not a node's) it is held as a recorded red by `TestThePumpsPageOnAnSQLWrittenSeedReadsAsRecorded`
(`store/postgres/plans/streams/pump_page_test.go`, `pumpPageRed`): the page step reads the subject's 1,200 delivered rows by
`outbox_pos_idx` on the kept and the generic plan after `ANALYZE`, and the backlog alone on the first calls and with no
statistics; a change either way fails it. The same red from a node's own writes: the next paragraph. The plan test is right for its shape (one
actor of 25 rows among actors of 20, where the planner takes the partial index), and its assertion is not weaker than
it reads: the page's rows removed by its filter must be none, which this plan fails. The cost at these sizes is a
tenth of a millisecond; not remade here.

*The pump's page from a node's own writes* (2026-11-14, the same machine, embedded Postgres 17.5, load 9 to 24; the
branch `backlog-table`). The red above was first shown on the SQL-written seed; then doubted, from a store-written seed
whose cells read the page with a backlog of one reply (the backlog's size decides it: on that very seed, read after
`ANALYZE` with a backlog of 1 reply the page reads 1 row by `outbox_unpumped_agent_pos_idx`, with a backlog of 5 lines
written in one commit it reads the subject's 1,201 delivered rows by `outbox_pos_idx` on the first, kept and generic
plans; `TestMeasurePostgresPumpPageFirstReportSeed`); then reached by sequences of store calls, every row written and
marked through the store's own procedures (`TestMeasurePostgresPumpPageSequences`, `tests/load`, measure tag):

| Sequence (1,000 other sessions of 20 rounds; the subject's backlog 5 lines) | Delivered | `outbox_unpumped_agent_pos_idx` pages / live rows | After `ANALYZE`: first, kept, generic |
|---|---|---|---|
| an outage (nothing delivered), then the sweeper's path (`StreamBacklog` of 500, `MarkDelivered` of each) | 1,200 | 145 / 5 | red, red, red (1,200 rows dropped) |
| the same | 12,000 | 217 / 5 | red, red, red (12,000) |
| a slow follower (the subject's marks held back, given every 100 turns; the others marked 1,000 at a time by `mark_delivered`) | 1,200 | 133 / 5 | red, red, red |
| the same | 12,000 | 135 / 5 | backlog alone, red, red |
| a fork and an import of a delivered history | 1,200 / 12,000 | 136 / 15, 137 / 15 | as the origin: kept and generic red at 1,200, the backlog alone at 12,000 |

A fork and an import write nothing into the partial indexes for rows already delivered (their sizes the same before
the fork, after it and after the import): their copies inherit the red of where the history sits. With no statistics
every cell reads the backlog alone. The outage is held as a recorded red by
`TestThePumpsPageAfterAnOutageReadsAsRecorded` (`store/postgres/plans/streams/pump_page_outage_test.go`, `outageSeed`,
`ARBOR_PLAN_SURVEY=full`, about 17 s): the backlog alone with no statistics, and after `ANALYZE` the subject's delivered
history by `outbox_pos_idx` on the first call, the kept plan and the generic plan (1,200 rows dropped at 1,200, 12,000 at
12,000).

What heals it and what does not (`TestMeasurePostgresPumpPageRedHeals`, `…Upkeep`, `…RedUnderAutovacuum`). Ordinary
traffic does not: after the outage, 5,000 turns of the subject's and the other sessions' replies delivered the pump's
way leave the index at 160 pages for 5 rows and the page red; 55 more turns of the subject on the pump's seed, the same.
Autovacuum at its defaults makes it red rather than heals it: with no statistics after the outage the page reads the
backlog alone; autovacuum's first run on `outbox_event` (vacuum and analyze, 100 s after the seed) leaves the index at
144 pages and the page red on every plan, and it stayed red through the 900 s waited, no further run due (the dead rows
under the threshold). A node stays in it until something rebuilds the index. Measured, each upkeep on its own outage seed
(1,200 and 12,000 delivered over 20 rounds; 1,200 over 100 rounds, about 100,000 rows through the index), six goroutines
committing and reading the pump's way beside it:

| Upkeep | Heals? (fresh connection: first, kept, generic; a connection holding its red kept plan: its next call) | Time | WAL |
|---|---|---|---|
| `ANALYZE outbox_event` | no, in every size | 23 to 66 ms | 36 to 387 KB |
| `VACUUM outbox_event` | not reliably: healed at 12,000 / 20 rounds; at 1,200 not at all; at 100,000 rows the first call only (the index's `relpages` unchanged: 145, 589) | 10 to 60 ms | 0.13 to 2.0 MB |
| `VACUUM` then `ANALYZE` | not reliably (at 12,000 and 100,000 the first call only) | 32 to 80 ms | 0.57 to 2.4 MB |
| `VACUUM (INDEX_CLEANUP ON)` | no at 1,200 and 12,000 (at 100,000 rows that seed was not red before it) | 11 to 30 ms | 0.47 to 1.9 MB |
| `REINDEX INDEX CONCURRENTLY` of both partial indexes | yes, every size, every plan, and the held connection's next call (the rebuild invalidates the plans a connection keeps) | 11 to 42 ms | 43 to 162 KB |

The slowest commit beside every upkeep was 9.4 to 30 ms (the load's: the same with `ANALYZE` alone), so none blocked the
traffic past the machine's own noise. `REINDEX CONCURRENTLY` alone is enough: both indexes 2 blocks after it. What the red
costs a reply, the store's read median of 50 in the red state and on the same database after the `REINDEX` (load 16 to
24, so the times are rough; the buffers are not): 1.55 against 1.39 ms and 455 against 314 buffers at 1,200; 2.96 against
1.32 ms and 616 against 182 buffers at 12,000; 1.46 against 1.11 ms at 1,200 after 100,000 rows. The prev search reads
the subject's history as well in these cells (a Bitmap Heap Scan of 1,200 and 12,000 rows, as built and on A alike: it is
B's to remove).

*A, the backlog table, measured* (2026-11-14, the branch `backlog-table`; the candidate `store/plantest/backlogcand.go`,
its tests `TestTheBacklogCandidatesKeepTheContract`, `…UnderStress`, `TestTheCandidatesSweeperKeepsPositionOrderWhateverTheTablesSize`,
`TestTheCandidatesStatementsReturnWhatTheGeneralOneDoes`, the measures `TestMeasurePostgresBacklogTable`,
`…BacklogWriteInterleaved`, `…BacklogBloat`, `…BacklogAutovacuum`, `…PumpPageRedOnA`). A table of the rows not yet
delivered (`outbox_backlog (agent_id, pos)` and an index on `pos`), written by every writer of such a row and deleted by
the mark, the pump's page and the sweeper's chunk reading it and fetching each row by its key. The write is within the
as-built spread only when the table replaces both partial indexes (interleaved, a burst of 100: 4.05 ms against 3.88 and
4.00; the commit and its marks below as built); kept beside them it is not (4.35 ms, 14% more WAL). Replacing both, an
outbox row costs 5 index entries instead of 8 and its mark becomes a HOT update; WAL is 7% lower on a burst. The bound
needed the fetch as a `LATERAL … LIMIT 1`: written as a join, the sweeper's chunk with no statistics merged with a walk
of the whole outbox's key. With it, in every cell where as built is red (the outage and the slow follower, 1,200 and
12,000, never analyzed and analyzed, first, kept and generic) the page reads 5 outbox rows by the key and 5 backlog rows,
and the sweeper's read too. The decision is open again: its motive, the page's red, is reached by a node's writes;
against it, a table every commit, fork, import and archive must keep consistent, and the upkeep above
(`REINDEX CONCURRENTLY` of the partial indexes after the sweeper drains a backlog) cures the same state in milliseconds.

*B, a row's prev written with the row, built* (2026-11-15, the branch `prev-with-row`; the candidate's measures and tests of 2026-11-14
were B's, `backlogcand.go` no longer has it). `outbox_event.prev_pos` is the position of the actor's previous row with an
audience (`for_whom <> '@none'`; 0 for none) and `agent.out_pos` its last, both Postgres's alone (no domain type, archive field
or view carries them; the archive stays at format 20), written by the commit that writes the row: `commit_step` (the commit's own
rows first by a window, else the actor's `out_pos`; another actor's outbox, the supervisor's `@outside:<actor>`, read from its row, safe
since commits of one session serialize on the session's row, taken before any position is drawn), the close's outcome row,
`fork_session` and `import_session` (`prev_pos` by a window over the copied or imported rows, each actor's in position order, and `out_pos` by one row of each new actor's outbox, its last row of any kind, the row before (actor, the greatest position) in `outbox_pos_idx`'s order kept when it is the actor's: `out_pos` is that row's position when it has an audience, else that row's `prev_pos` (every row carries the actor's last row with an audience before it, `@none` rows too), 0 when the row is not the actor's. The seek's first filtered form, `... AND o.for_whom <> '@none' ORDER BY ... LIMIT 1`, was right but unbounded in cost: for an actor with no row, or whose last rows have no audience, it went on into lower actor ids, other sessions' rows, until any row with an audience (`TestAForksAndAnImportsOutPosReadsOneRowPerActor`: 1,002 rows removed by the filter for a fork of three actors among 1,000 other rows with no audience, 2,004 to 2,049 for an import, and with a few more rows a Bitmap Heap Scan of every row below the actor); the one-row form reads 3 rows for the 3 actors, none removed, in the first, kept and generic plans. Before that, a first form, an `UPDATE agent ... FROM (SELECT max(o.pos) ... JOIN agent ... GROUP BY ...)`, was two red cells of the young-plan survey (planned young it read the outbox without seeking the session's actors), and a second, an `UPDATE` from the rows of a `WITH ins AS (INSERT ... RETURNING ...)`, renamed the fork's own red cell and made import's red; the seek form adds none. The survey ends green with one cell of the list gone, `analyzed young` of the store's statement that reads an actor's row (`SELECT id, session_id, parent_id, path, ...`, was `red: held`), a consequence of the agent table's new column and of the updates the fork and import make to it, not a plan someone fixed). `_stream_prev` (called
once a stream and page) reads a stream's row before the page when no stream binding of the session names types: for each actor the
binding carries (those whose lowest-id binding it is), the `prev_pos` of the actor's first row at or after the page's edge, one
row of `outbox_pos_idx` (written with the actor as an equality the planner walked `outbox_event_pkey` for, with a filter on the actor,
to the end of the table for an actor with none; now an ordered row comparison in a subquery, then the test of the actor), else
its `out_pos`; the greatest. A typed stream binding (a row's stream then depends on its kind) keeps the search
(`_stream_prev_search`, the old procedure). Its cost and bound
(`docs/2026-11-15-report-typed-stream-read.md`): the search walks the actor's earlier rows until the first the binding carries, the per-row
choice of binding costing about 0.116 ms a row walked on Postgres; the worst measured is 1,393 ms a pump read at 12,000 delivered rows
(139 ms at 1,200) when no earlier row is carried, against 1.2 ms when every row is, 2.3 ms at one in ten and 115 ms at one in a thousand
(untyped: 1.3 ms); linear in the rows walked. Nothing shipped makes one (the store's stream bindings for exposed roots are untyped; every
typed binding in the product targets an actor), and `TestNothingMakesATypedStreamBindingUnannounced` (`internal/boundaries`) holds that.
The first step for whoever ships a creator: the search run as one statement per chunk (the report measured 244 ms where the search took
1,386 ms at 12,000 rows, still linear), with its kept and generic plans checked, before it ships. The prev is the definition's on all three stores (the contract case, six seeds on
Postgres), the invariant of the two columns is held after every contract case and before every `StreamBacklog` of the stress runs
(`store/postgres/prev_invariant_test.go`), and the plans (`TestThePrevOfAnUntypedStreamIsReadOffTheRowNotSearchedFor`, at 1,200 and,
in full mode, 12,000 delivered rows, untyped and typed, never analyzed and analyzed, first, kept and generic): no search for an
untyped binding, one keyed row read for the one actor; the search as bounded as before for a typed one. Measured 2026-11-15 (this machine, not quiet: load 2.6 to 3.9
at the starts of the runs; the load test's seed; three runs as built and three after, back to back, each a median of 50 commits;
commit ms, the median of the three medians as built / after, with each side's spread, and the difference): quiet one reply 0.733
(0.012) / 0.751 (0.023), +0.018; three sends 0.775 (0.015) / 0.797 (0.008), +0.022; burst of 100 2.621 (0.022) / 2.726 (0.076),
+0.105; long 1,200 0.731 (0.009) / 0.746 (0.006), +0.015; 0.768 (0.038) / 0.788 (0.031), +0.020; 2.493 (0.040) / 2.599 (0.026),
+0.106; long 12,000 0.739 (0.016) / 0.753 (0.016), +0.014; 0.783 (0.027) / 0.795 (0.019), +0.012; 2.529 (0.073) / 2.640 (0.095),
+0.111; outage 1.239 (0.028) / 1.249 (0.018), +0.010; 1.273 (0.008) / 1.304 (0.039), +0.031; 3.140 (0.059) / 3.310 (0.128),
+0.170. So an ordinary commit costs +0.010 to +0.031 ms, inside the +0.02 to +0.04 the measurement on copies promised, and a burst
of 100 +0.105 to +0.111 but in the outage shape, where it is +0.170 (its three runs +0.149, +0.101, +0.191), over the +0.14
promised: accepted by the coordinator as measured (1.7 microseconds a row, on a burst of 100 during an outage, and inside the
after side's own spread); the mark and the pump's read as
before (the read 0.03 to 0.06 ms less, its page's prev read one row where it read 10, and 1 row where the burst on long 1,200 read 6,700 by a
bitmap scan of `outbox_event`); a heal's read the same within noise. The page's red after an outage is not prev's cure:
`TestThePumpsPageAfterAnOutageReadsAsRecorded` is still red-as-recorded and is the test that changes when the upkeep (above) is built.
The tests that run only in full mode: the 12,000 rows above and that one are run by `scripts/plan-survey.sh`, so by `ci.yml`'s
survey step and the nightly (with SQLite's generated prev case on every seed and read). The backlog table's candidate (measured, not
built: `TestTheCandidatesComputePrevOncePerPage`, `TestTheCandidatesStatementsReturnWhatTheGeneralOneDoes`,
`TestTheCandidatesSweeperKeepsPositionOrderWhateverTheTablesSize`, `TestTheBacklogCandidatesKeepTheContract`,
`TestTheBacklogCandidatesUnderStress`) is run by hand, with `ARBOR_PLAN_SURVEY=full`, before and after a change to the pump's page
or to what a commit writes of the outbox: about two minutes here, and not worth a store pull request's survey step every time.

*What the full mode costs a store pull request* (one sample, on an m8g.2xlarge runner, pull request 272). The survey step took 1,305 s
before the pump's page's tests were added, and 30.8 minutes (1,846 s) on pull request 272's first run, with a cell that has since been
cut (it took 243 s there). The per-test figures from that run: the probe 1,061 s, the survey's grid 278 s, the prev plan test 414 s with
the cut cell (about 171 s without it), the outage's recorded red 59 s, SQLite's whole matrix 31 s. On that pull request's final run,
without the cell: the step 25 minutes 51 s (1,551 s), the probe 1,053 s, the grid 250 s, the prev plan test 155 s, the outage's
red 59 s, SQLite's matrix 31 s; the whole `integration` job 38 minutes 41 s of its 55. A full-mode test added next is weighed
against these: a store pull request pays it on every push, on a runner about four times slower than here.

*A commit's reads of the messages it names* (2026-11-14, the same machine, embedded Postgres 17.5; the coordinator's
ruling: remade so the choice is not there). `commit_step` reads `message` by what the step names in four places: the
check of what it consumes, the update that consumes, the check of what it withdraws and the update that withdraws. On
main each was a join of `unnest(p_consumed)` (or `p_withdraw`, estimated 10 elements) with `message`, the join's method
the planner's choice by cost. The probe (`TestACommitReadsTheMessagesItNamesAndNoMore`,
`store/postgres/consumable_plan_test.go`): databases written through the store's own calls (sessions opened, messages
posted and consumed by commits, so `message` and its indexes hold consumed rows and dead entries), autovacuum off; eight
cases (never analyzed, planned at a page and at 4 pages of `message`; analyzed at a page and at 4 pages, planned there and
grown with those statistics; both planned after the test's own `VACUUM` of `message` at 500 rows; analyzed at each size,
with and without that `VACUUM`); sizes a page (or 4), 1,000, 10,000 and 100,000 rows (per push the sizes up to 10,000,
every size main's red showed at; 100,000 too with `ARBOR_PLAN_SURVEY=full`, the survey's switch, which
`scripts/plan-survey.sh` sets for the nightly and a pull request under `store/postgres/`, the test failing there if a case
did not read it; each size a subtest named by it, and the run's first line names the sizes it ran; no two cases share a
database, since every pair that differs after its growth differs by an `ANALYZE` the next size would inherit); a subject root whose 50 due messages
and 50 timers are the newest rows, a commit consuming and withdrawing 1, 3 or 50 of them (rolled back); read as run on
the connection that planned young, on a second with generic plans forced, and on fresh ones (first call, kept plan,
generic plan). Asserted of each statement: every read of `message` is by the key that serves it, no read takes more rows
than the step names, and the plans' shapes are one on every connection.

What main read (its procedure, and a copy of its four parts in a schema of the test's own,
`store/postgres/consumable_copy_test.go`): the check of what it consumes, on the connection that planned after an
`ANALYZE` at 4 pages, a hash join over `message_pkey` walked whole, 100,130 rows at 100,000 for 1, 3 or 50 named (110 at 4
pages, 1,150 at 1,000, 10,105 at 10,000); a fresh first call for 50 at 1,000, a custom plan, 1,124. Planned at one page it
probed by key in every cell: the red needs a plan made at about four pages, and the survey's red cell was one (its kept
plan made at the sixth call after its warm-up's rolled-back writes had grown `message` to 4 pages, 92 rows estimated
from 23 in one analyzed page), not one made at a page as first reported. The other three read in proportion to the actor
or the session in most cells, fresh connections included: the update that consumes the actor's inbox by
`message_inbox_idx` (101 rows for 1 consumed, the 50 due and the 50 timers), the check of what it withdraws the session's
messages by `message_id_idx` with the session alone as its index condition (305 for 1 named), the update that withdraws
the actor's inbox (100 to 355).

Built. The two checks look each element up by itself, `LATERAL (SELECT … FROM message m WHERE m.seq = u.seq OFFSET 0)`
(for an id, `WHERE m.session_id = ag.session_id AND m.message_id = u.id`), their tests outside the lookup. A subquery that
refers to the outer row can be joined only by a nested loop; `OFFSET 0` keeps it from being pulled up into a plain join
(where the hash and merge joins come back) and keeps the outer tests out of it (inside, `to_agent = p_agent AND
processed_at IS NULL` would offer `message_inbox_idx`, and `from_agent = p_agent` `message_from_idx`, all it ever sent).
Inside, the one test is the key: for a seq the other ways in are a walk of `message_session_idx` by its second column or
the heap, costed at the whole relation against one row (argued from the cost model; never seen); for an id,
`message_id_idx` by both columns against `message_session_idx` by the session alone, with no order asked of the lookup (a
per-id lookup with an ordered `array_agg`, a candidate, took `message_session_idx` for its order). A lookup by
`message_id_idx`, not unique, is an index scan or a bitmap of the same entries by cost; both read the id's rows and no
more, and the probe counts both as the read by that key. The two updates are keyed by their arrays: the distinct seqs in
the order named (for a withdrawal, the lookup's rows), a position each taken before the update, one `UPDATE message m
SET … WHERE m.seq = ANY (…)` with no other test, its row count asserted, each block run only when the step names
something for it. `seq` is the table's key (`seq bigint PRIMARY KEY
DEFAULT nextval('ledger_pos')`; a fork and an import take new seqs from the same sequence), so the update reaches no
other session's row; held by `WithdrawAndConsumeTouchOnlyTheirSession` (`domain/coordtest/refusal.go`, every store: a
second session with timers of the same ids and a post, its rows untouched; red with the withdrawal's update keyed by
the ids alone). Every index of `message` and whether it serves `seq = ANY (…)`: `message_pkey (seq)` does, as its
index condition; `message_session_idx (session_id, seq)` only as a walk of the whole index by its second column;
`message_id_idx (session_id, message_id)` and `message_inbox_idx (to_agent, deliver_at) WHERE processed_at IS NULL`
not (no column, and the predicate not implied); `message_processed_pos_idx … WHERE processed_pos > 0`, `message_from_idx
… WHERE from_agent IS NOT NULL`, `message_delivery_idx … WHERE via IS NOT NULL` not (their predicates not implied). The
tests the update no longer makes (the agent's, due, not yet consumed) the check made in the same transaction, and no
writer can change those rows between: the writers of a message row's `to_agent`, `deliver_at` or `processed_at`, and
of its existence, are `_insert_message`, `_bounce`, `_deliver`, `fork_session`, `import_session` and `commit_step`'s
sends (inserts of new rows, new seqs), `_transition` (the drain at a close: it updates the agent's row first, which this
commit holds `FOR NO KEY UPDATE` from its start), `advance_clock` (it takes the session's row `FOR NO KEY UPDATE`, which
this commit holds), `_remove_rows` (from `delete_session` and `archive_session`, which take the session's row `FOR
UPDATE`), and `commit_step` itself (the agent's row); no Go statement of any store writes `message`. Two direct forms of
the withdrawal's lookup were tried and refused: keyed by `(session_id, message_id = ANY)` with its tests as quals, the
planner read the actor's inbox by `message_inbox_idx` (97 rows for 3 named); with the tests in a `CASE`, the session's
messages by `message_session_idx` on the connection planned young.

On every cell of the grid the four read no more rows than the step names (`TestACommitReadsTheMessagesItNamesAndNoMore`, every case, size and count, on all five connections: 1, 3 or 50 rows
for 1, 3 or 50 named by the check of what it consumes and of what it withdraws, as many by the update that withdraws and
the update that consumes, by `message_pkey` or `message_id_idx`; 5 min a run, load 12 to 56). A refusal names the first message
in the order the step names them (`ORDER BY u.ord`), and for a withdrawal the first id named and of its messages the
lowest seq, as memory and SQLite name it (`docs/model.md` §2.2 and the step's contract); held by
`StepRefusalNamesTheFirstNamed` and `WithdrawRefusalNamesTheFirstNamed` on every store. On main the name was the plan's:
with nested loops off (a hash or merge join, a young plan's) the check named the lowest seq, and the withdraw check named
the second id named on a fresh connection (the contract case red on main, 1 failure; the consume case green there,
whose fresh plans in the suite are nested loops).

The measure on the final form (`TestMeasureACommitsConsumption`, `store/postgres/consumable_measure_test.go`, measure
tag): main's procedure twice (two copies, for the spread) beside the store's, through `CommitStep` as a node calls it
(the claim and the release not timed), the messages and timers posted just before each commit, median of 50,
interleaved; two runs, load 12 to 21 and 7 to 14 (ms, main (1) / built / main (2)):

| Shape | Consumed or withdrawn | Run 1 | Run 2 |
|---|---|---|---|
| young to grown (analyzed at 4 pages, read at 100,000) | consume 1 | 13.59 / 1.38 / 13.56 | 14.53 / 1.46 / 14.49 |
| young to grown | consume 3 | 13.84 / 1.52 / 13.74 | 13.62 / 1.37 / 13.75 |
| young to grown | consume 50 | 14.98 / 2.16 / 14.87 | 18.84 / 2.61 / 18.71 |
| young to grown | withdraw 1 | 1.43 / 1.07 / 1.48 | 2.96 / 2.37 / 2.86 |
| young to grown | withdraw 5 | 1.34 / 1.03 / 1.33 | 3.07 / 2.56 / 3.32 |
| quiet (100,000 analyzed) | consume 1 | 1.31 / 1.26 / 1.28 | 1.32 / 1.29 / 1.35 |
| quiet | consume 3 | 1.40 / 1.29 / 1.32 | 1.21 / 1.16 / 1.18 |
| quiet | consume 50 | 1.81 / 1.74 / 1.75 | 1.69 / 1.60 / 1.62 |
| quiet | withdraw 1 | 1.11 / 1.04 / 1.12 | 0.96 / 0.91 / 0.96 |
| quiet | withdraw 5 | 1.22 / 1.15 / 1.21 | 1.13 / 1.10 / 1.13 |
| outage (about 52,000 rows not yet delivered) | consume 1 | 1.11 / 1.05 / 1.11 | 0.97 / 0.92 / 0.94 |
| outage | consume 3 | 1.20 / 1.11 / 1.16 | 1.11 / 1.03 / 1.10 |
| outage | consume 50 | 1.77 / 1.69 / 1.71 | 1.54 / 1.46 / 1.51 |
| outage | withdraw 1 | 1.06 / 1.03 / 1.05 | 0.96 / 0.91 / 0.95 |
| outage | withdraw 5 | 1.23 / 1.18 / 1.21 | 1.05 / 0.99 / 1.00 |

Rows of `message` the check read in the young-to-grown shape: main 100,190 to 108,462, built 1, 3 or 50. Every quiet and
outage figure of the final form is at or under main's lower copy. Two forms before it were slower: a loop of updates,
one statement a message (0.4 ms, 14 %, slower at 50 consumed), and the array-keyed updates run on every commit (above
main's spread by 0.05 to 0.09 ms at 1 consumed, quiet: the withdrawal's four statements ran with nothing to withdraw);
each block now runs only when the step names something for it.

*A connection's temporary schema.* One procedure makes a temporary table: `fork_session` (`CREATE TEMP TABLE IF NOT
EXISTS _fork_pos … ON COMMIT DROP`), on every fork that passes its checks; the store's Go statements make none. So a
connection's first fork that commits creates its temporary schema (its plans made again once, after it), and later
forks only create and drop the table.

*The survey's two modes* (`TestTheYoungPlansOfEveryProcedureUsedGrown`). By default, as on every push, it runs the
probes of a commit's path and of the claims and the poll (8 of 44) in the two states that have them, and asserts the 14
cells `youngPlanRed` gives a verdict per push for (a cell's verdict there can differ from the whole grid's: the claim's
resume steps are red on the held connection alone, and the one cell above red only there); with
`ARBOR_PLAN_SURVEY=full` it runs every probe in every state and asserts the whole list. Three runs of each:
the per-push subset 35.7, 34.6 and 38.2 s, the whole grid 76.6, 119.4 and 94.5 s (load averages 4.6 to 8.1, and
during the second and third whole runs 12 to 44, another job's). Growth dominates both: each state grows its database
in 15 to 19 s, so the subset's two states are about 31 to 38 s of growth and seconds of probes. What would make it
less, not built: growing the two states' databases at once (each its own database and its own single writer, so each
is the same page for page as now), or growing one database once and copying its rows into each state's young database
by `COPY` (faster, but the pages would differ from the store-written growth, so the cells would have to be read
again). The environment variable is read in the test (`surveyMode`, `store/postgres/youngplan_survey_test.go`).

*Which earlier figures of this section used one shared body.* Every Postgres figure from the pump's measure database
(`newPumpDB`) was measured with distinct replies; every figure from `seedSweepDB` and `seedStreamSession` with one shared
body and an almost empty `ledger_blob`: *The backlog read, with rows and with none*; *The sweeper's backlog read*; *The
sweeper's index* (candidates, (i) and (ii), Postgres options (a) and (b)); the write tables (`TestMeasurePostgresOutboxWrites`,
`TestMeasureSQLiteOutboxWrites`, `TestMeasurePostgresPumpIndexWrites`); *The backlog shape* (history shared, the outage's rows
distinct); *Which reads use `outbox_unpumped_idx`*; *The pump's read without the old index*; *The sweeper's kept plan and
the agent table's size* (shared but its one distinct cell); *A ledger page's steps* and *The measured table* (replies
shared, steps' entries distinct). *The sweeper's read, a loop* labels each row. None of the distinct ones was measured
on a plan kept young and used grown but `TestMeasurePostgresPumpPlanKeptIntoAnOutage` (kept at about 9,100 blobs) and the
sweeper loop's few-blobs-kept rows.

**A ledger page's steps, before and after W8** (2026-11-13, the same machine, Go 1.27.1, macOS). Before W8 a ledger
read's snapshot read its steps apart from its rows: the steps committed after the follower's time cursor, sorted by
time, at most the page's size, every step of the session read to find them. Since W8 a page's steps are the steps of
its rows, taken from the `step` rows the ledger read already reads (each carries its step:
`domain.SnapshotQuery.StepsOfRows`), with no statement of their own. One session is filled to 1,000 or 9,000 positions
through the store's own calls (`coordtest.SeedConversations`) and read as `ReadLedger` reads a page of 200, from the
start and at the tip, on SQLite and on an embedded Postgres 17. *main* is main's step statement, copied into the test
as main had it, run on the store's own database handle with a follower's arguments (from the start, no time: a page of
200 steps; at the tip, the last step's time: none); *now, the page's steps* is `StepsOfRows` over the page's rows, in
process; *now, the ledger read whole* is the snapshot as `ReadLedger` asks it, through the store, for scale. Each cell
is the median of three runs of the mean of 200 reads after 20 not timed, by the wall clock around each read. Reproduce
it with:

```
go test -tags measure -run '^TestMeasureLedgerStepRead$' -count=1 -v -timeout 30m ./tests/load/
```

(`tests/load/measure_steps_test.go`; it asserts nothing about the values.)

| Store | Ledger positions | Cursor | main: the step read (rows) | now: the page's steps (steps) | now: the ledger read whole |
|---|---|---|---|---|---|
| SQLite | 1,000 (1,002) | from the start | 433 µs (200) | 4.9 µs (44) | 1.65 ms |
| SQLite | 1,000 (1,002) | at the tip | 96 µs (0) | 82 ns (0) | 378 µs |
| SQLite | 9,000 (9,003) | from the start | 2.20 ms (200) | 4.9 µs (44) | 13.7 ms |
| SQLite | 9,000 (9,003) | at the tip | 539 µs (0) | 84 ns (0) | 2.16 ms |
| Postgres | 1,000 (1,002) | from the start | 420 µs (200) | 2.8 µs (44) | 2.05 ms |
| Postgres | 1,000 (1,002) | at the tip | 54 µs (0) | 85 ns (0) | 460 µs |
| Postgres | 9,000 (9,003) | from the start | 1.25 ms (200) | 4.6 µs (44) | 4.09 ms |
| Postgres | 9,000 (9,003) | at the tip | 127 µs (0) | 87 ns (0) | 1.01 ms |

Main's step read grew with the session at the tip as from the start (on SQLite 96 µs at 1,000 positions and 539 µs at
9,000 for a read that found nothing; on Postgres 54 and 127 µs), since it read every step of the session to sort them
by time; it also returned up to a page of steps the page's rows did not reach (200 where the page's rows held 44),
which the use case then cut. That read is gone: the page's steps cost a copy of what the rows already hold, and the
ledger read whole is what is left of a follower's poll (its messages and its head, W3).

The plans of the step reads by position, in `TestStepReadsSeekAnIndex` (`store/sqlite/steps_plan_test.go`, and under
`integration` `store/postgres/steps_plan_test.go`), with 200 other sessions written before and after the one read and
`ANALYZE` run; no read scans `turn_step`:

- the ledger read's own `step` rows, which a page's steps now come from: a seek of each of the session's actors by the
  key (SQLite `sqlite_autoindex_turn_step_1 (agent_id=?)`, Postgres `turn_step_pkey`), then a sort by position; on
  SQLite the planner reads the value of the cursor (`stat4`) and, with a cursor past almost every position, walks
  `turn_step_pos_idx (pos>?)` instead, which is cheap there;
- the snapshot's read of every step of a session, and of the window of time the activity figures and the sessions
  view read (`SnapshotQuery.StepsCommittedSince`), when no ledger page is read with them: the same seek by the
  actors' keys and a sort, the shape main's read by time had.

No read of the steps takes a range of positions: a ledger page's steps are those of its rows, and every other read
of them is the session's whole or a window of time.

**The throwaway test.** The holds of §4.2 and the three checks below came from a throwaway test in `store/sqlite`
(written, run with `go test ./store/sqlite/ -run TestQ1 -v`, and deleted before this document's first commit), none
of them sleeping:

1. It held a `SessionSnapshot` inside the store's `BetweenSnapshotReads` hook on a channel, started a `CommitStep`
   in another goroutine, and polled the goroutines' stacks (with a 10 s hang guard) until the commit's goroutine was
   parked in `sync.(*Mutex).Lock` under `sqlite.(*Store).CommitStep`; the commit had not returned; it returned once
   the hook was released.
2. It began a transaction on `DB()`, as a module does, started a `CommitStep`, and saw its goroutine parked in
   `database/sql.(*DB).conn` under `CommitStep` until the transaction rolled back.
3. It ran `EXPLAIN QUERY PLAN` on the reads' statements after `ANALYZE`, and timed each read as in §4.2.

**An unmaintained database says so** (2026-11-13, `store/postgres/maintenance.go`, `store_maintenance.go`). A plan
a Postgres connection makes while a table is a page or two is kept, as the table grows, until an `ANALYZE` or a
`VACUUM` of it changes its statistics; on a maintained database autovacuum does that within a couple of minutes. With
autovacuum off, or on a table never analyzed, the plan lasts as long as the connection, up to an hour, and a read that
took a millisecond takes hundreds of them or minutes. A node cannot maintain its database, but it says when nobody
does. A node on Postgres reads, in one statement (`(*postgres.CoordinationStore).Maintenance`): the server's
`autovacuum` and `track_counts`; of the ordinary tables of the schema its connections resolve (`current_schema()`,
where the migrations made them: the kernel's, the planes', the modules'), those with `autovacuum_enabled` false by
storage parameter, and those of more than one block on disk (`pg_relation_size`) and neither `last_analyze` nor
`last_autoanalyze` (`pg_stat_user_tables`). The boot never reads it: a node starts with the state unknown and nothing
raised, and a node service reads it once the node runs and again whenever its answer is five minutes old by the
node's clock, on the node's timers, one read at a time with a ten-second bound, so a warning appears when that first
read returns; a read that fails keeps the last answer, and the reflection and `/healthz` read what the root kept, never the store.
Two live warnings come of it, each since the read that first raised it and gone with the first read that does not
find it: `store_autovacuum_off` when the server's autovacuum or its statistics are off, or when tables have autovacuum
disabled by storage parameter (named, five and then a count; one warning when both hold), and
`store_never_analyzed` for tables grown past a page and never analyzed that were in the list on two reads in a row.
The two reads are for a new database: its tables grow in its first minutes before autovacuum's first analyze reaches
them, and one read would warn about what is about to be fixed. What a role can read was tried on Postgres 17
(`TestMaintenance_ARoleWithNoRights`): a role that owns nothing and holds only what `PUBLIC` holds reads the
settings, every table's storage parameters and size on disk, and every table's analyze times, since Postgres hides none of
`pg_stat_user_tables`' values by owner; a role with `USAGE` on no schema of its search path resolves none, and then
the tables are not answered. That an unprivileged role reads the same on a managed Postgres service (RDS, Cloud SQL
and the like) is inferred from their running the same code, not tested; the first managed database a node runs on
will show it. A server collecting no statistics records no analyze, so its never-analyzed list is not
answered either. What is not answered raises nothing and is logged once a run, with its reason, never read as off
or as never analyzed. The size is read from the disk and not from `pg_class.relpages`, which only `VACUUM`, `ANALYZE`
and `CREATE INDEX` set: a table only ever inserted into shows no pages there, and it is the very table this warning is
for. `pg_relation_size` opens each table under `ACCESS SHARE`, so the read waits behind a transaction holding one
under `ACCESS EXCLUSIVE` (an `ALTER TABLE`, a `TRUNCATE`; never behind a writer); the read is the background
service's, so such a wait only ever delays that read, never a boot, a reflection or `/healthz`, and the ten-second
bound ends it as a failed read, which keeps the last answer (`TestMaintenance_TheSizeReadBesideLocks`). An operator who sees either warning turns autovacuum on (or resets the
tables' `autovacuum_enabled`: `ALTER TABLE … RESET (autovacuum_enabled)`), or runs `ANALYZE` on a schedule, and
checks that autovacuum reaches the node's database.

**The sweeper's pass** (2026-11-15; `runtime/sweepdrain.go`, `drainBacklog`). A sweep no longer reads one batch of 500 a tick:
after the store's sweep, the lifecycle calls and the retention, which run once and first, it reads the backlog older than RA
and delivers it, and when the read comes back full it reads again after the last position of the batch (`StreamQuery.After`)
and delivers again, within the same pass. A pass ends at the first of a short batch (the backlog is drained), the node's
context done (checked between batches), four batches in a row that delivered nothing (`sweepStallBatches`: the stream store
is down, or the rows read belong to streams that already failed in the pass; against a store that is down a pass makes four
reads and no more, and nothing is lost), a failed read, or its budget, half the sweep interval (5 s at the default) measured
on the node's clock from the start of the drain and checked between batches, so a pass ends at most one batch after it. A
binding that failed stays stopped for the rest of the pass, so a later batch never lets a row overtake the one that failed
(its append would be refused as an id the stream passed and the failed row counted delivered). What a pass could not deliver
is left for the next tick, which starts from the oldest again; a dead stream's rows ahead of the others' by more than four
batches (2,000) still keep the others waiting until it recovers, which only a read that skips a stream could cure, and that
is a store change. Nothing of the node waits on the pass but the sweeper's own next tick: the pump after a commit, the poller
and the renewals are other goroutines, and the pass holds no lock between two store calls, so a commit waits behind one
store call; no yield is added since there is nothing held to give back. Two nodes sweeping one backlog each read their own
pages and the second's appends of rows the first delivered are refused and marked (no entry twice); the wasted reads are
bounded by the same cursor and budget. The reflection's backlog account is the pass's first read (capped at 500), and the
sweep event, written when the pass ends, counts every row the pass read. Measured end to end on 2026-11-15 on this machine
(load average about 2.6 to 2.9; 50,000 rows over 50 sessions through a node's own `Sweep`, `TestMeasureSweepDrain`, tag
`measure`): SQLite with the in-memory stream store, 100 passes and 6.17 s of work before, 2 passes and 6.09 s after (the
first pass 5.06 s, ended by its budget); Postgres with miniredis as the stream store (not a real Redis or Valkey server:
none was available), 100 passes and 7.42 s of work before, 2 passes and 7.35 s after (longest 5.07 s). The recovery's wall
time before is 100 passes at the 10 s interval, about 1,000 s, by arithmetic and not measured; after, the work itself plus
one interval.

**The lifetime sweep** (2026-11-16, this machine, load average 3.1 to 3.8 for the SQLite and memory runs and 3.1 to 8.9 for the Postgres
after run, embedded Postgres 17; `tests/load/measure_sweep_split_test.go`, the probes' seed: a database written as a node writes it).
`Sweep` (every 10 s on every node) was one read of every live actor with one test of two conditions, past its lifetime or idle past its
limit; the `OR` kept the planner from using `agent_live_lifetime_idx`. It is now two reads, the actors past their lifetime and the actors
idle past their limit and not past their lifetime (an actor due by both is the first's, closed for its lifetime), walked in one order,
oldest first by creation and id, as before. Postgres: the lifetime half reads the actors it returns by that index, none when none is due;
the idle half has no indexed expiry (nothing indexes the last turn and the idle limit) and reads every live actor and no closed one, so
the statement's reads are the live actors', as before (`TestTheLifetimeSweepReadsTheActorsPastTheirLifetimeByTheIndex`). SQLite: two
scans of `agent`, each handing the loop only its due ids (the old read decoded every column of every live actor and read each again).
Memory was already one pass over its map and is unchanged. Median of 50 calls after 12, nothing due and 5 due (a mix of lifetime and
idle; the closed actors of the 62 calls, 310, stay in the table); before and after:

| Store | Live actors | Nothing due, before | after | 5 due, before | after |
|---|---|---|---|---|---|
| SQLite | 1,000 | 39.3 ms | 0.46 ms | 40.5 ms | 1.34 ms |
| SQLite | 10,000 | 397 ms | 3.9 ms | 398 ms | 5.2 ms |
| Memory | 1,000 | 0.128 ms | 0.131 ms | 0.92 ms | 0.95 ms |
| Memory | 10,000 | 1.76 ms | 1.74 ms | 10.6 ms | 10.7 ms |
| Postgres, no statistics | 1,000 / 10,000 / 100,000 | 0.33 / 2.28 / 26.9 ms | 0.31 / 2.11 / 23.9 ms | 1.39 / 6.04 / 68.1 ms | 1.38 / 6.08 / 65.3 ms |
| Postgres, analyzed | 1,000 / 10,000 / 100,000 | 0.37 / 2.39 / 28.6 ms | 0.41 / 2.28 / 32.1 ms | 1.15 / 3.29 / 31.3 ms | 1.16 / 3.23 / 34.1 ms |

What the split bought: on SQLite a hundredfold at both sizes, under the store's one lock (still in proportion to the live actors: 0.46 to
3.9 ms from 1,000 to 10,000). On Postgres nothing that a call's time shows: the old statement's lifetime half already cost nothing beside
the idle half's read of every live actor, which stays (2.1 to 2.4 ms at 10,000 live actors and 24 to 32 ms at 100,000 with nothing due; the heap reads
of the plan at 100,000 are 100,000 before and after); the figures differ by less than the runs' noise (the Postgres after
run's load average rose to 8.9 at 100,000). Making the idle half flat needs an index on its expiry, which is not part of this change.
**The idle half's index: decided against for now (the coordinator, 2026-11-16), so it is not measured again.** What the idle half costs
is the figures above: on Postgres 2.1 to 2.4 ms at 10,000 live actors and 24 to 32 ms at 100,000, once every 10 s a node; on SQLite 3.9 ms
at 10,000. An indexed expiry would need a stored expiry (the last turn plus the idle limit) that every commit of the actor keeps: a
column, an index and a write on the commit's path, none of it measured. The side table of actors with an unfinished turn (K-30, the store
window's item 1) is about the same population, and decides whether the sweep reads from it instead.
The 100,000-actor database took 9 min 33 s (before) and 10 min 14 s (after) to seed.

## 5. Interactions

R is the row's hold of the SQLite store (§4.2). On SQLite every writer below takes `mu`, so a reader delays each
of them by its R plus whatever is queued ahead; on Postgres by nothing but a pool connection (§3.2); on memory by
its hold of the one mutex. "Inconsistent" asks whether the writer can make the reader see a state no single moment
had.

| Reader | R on SQLite | Step's commit | Session open | Close (a terminate, or the last actor's close in a commit) | Archive | Purge |
|---|---|---|---|---|---|---|
| ledger read at the tip | grows with the session's messages and the database's steps: 0.3 ms at 183 positions, 3.6 ms at 9003 (throwaway; a follower's poll measured at about 2 ms at 1,005 positions and 6.7 to 8.6 ms at 9,006, §4.6) | delays ≤ R; consistent (one snapshot) | delays ≤ R; consistent | delays ≤ R; consistent | delays ≤ R; once archived the read is the archive file's | delays ≤ R; then not found |
| ledger read from position 0 (a page of 200) | 0.4 ms to 13.9 ms (§4.2), the whole tail past the position read | ≤ R; consistent | ≤ R | ≤ R | ≤ R | ≤ R |
| a whole-ledger view (step page, activity, step view) | one page's R per hold, N/1000 holds | ≤ one page's R per hold; pages are separate snapshots, each consistent; the whole is a prefix as of its last page | as left | as left | ≤ R per page; pages after the archive read the file | ≤ R; then not found |
| the session views (overview, topology) | `GetSession` + costs + a 500-row tail | ≤ the largest of its reads per hold; inconsistent: three reads, a step committed between them shifts the steps' numbers (W13) | as left | as left | as left | as left |
| outbox read at the tip | 0.1 to 1.2 ms | ≤ R; consistent | ≤ R | ≤ R | ≤ R; then the file | ≤ R; then not found |
| a bare snapshot (tail open, each judged tail frame, `arbortest`) | 0.1 to 1.1 ms | ≤ R per call; consistent | ≤ R | ≤ R | ≤ R | ≤ R |
| an outbox or ledger follow, opened | its first read's R | ≤ R | ≤ R | ≤ R | ≤ R | ≤ R |
| an outbox or ledger follow, resumed | its first read from the cursor; a cursor far behind reads everything past it | ≤ R; no gap and no duplicate of rows; no gap and no duplicate of steps, each the `step` of its row (W8, closed; no `step` frame since 2026-11-21) | ≤ R | ≤ R | ≤ R; the file | not found |
| a follow polling at the tip | one tip read every LP per follower | ≤ R every LP per follower: with F followers about F × R / LP of the store's time | as left | as left | as left | as left |
| a slow follower | nothing held while it writes | nothing | nothing | nothing | nothing | nothing; a tail behind its stream by more than ML is healed from the store when it reads again (W9, closed) |
| a tail's reads | the ephemeral store, the bare snapshots above, and when it heals one `StreamBacklog` of at most 100 rows a page | those snapshots and a heal's pages, each ≤ one page's R | nothing | nothing | the tail refuses an archived session at its open; a connected one whose heal finds the rows gone is sent the gap frame | the tail ends at its next refusal |
| the pump and the sweeper's backlog read | `StreamBacklog`: a session's read seeks its actors' rows not yet delivered on both stores (on Postgres since pull request 136, a statement of its own, `_stream_backlog_session`, seeking `outbox_unpumped_agent_pos_idx` in its kept plan too); the sweeper's seeks the rows not yet delivered by position on both stores, at most 500 (§4.6); then a mark per entry | ≤ R plus one mark per entry; consistent | ≤ R | ≤ R | ≤ R | ≤ R |
| an archive, or an archive file of a running session | the whole snapshot, 0.6 to 19.5 ms, then one read per actor, then the row removal | delays each commit queued behind it by ≤ R; consistent (the head check, retried) | ≤ R | ≤ R | serialised | serialised; a purge after the read makes the archive delete its file (`archive_session.go:158-167`) |
| a module's transaction on `DB()` | as long as the module keeps it open | delays every kernel call, unbounded while it is open (W2) | as left | as left | as left | as left |

The open, the close, the archive and the purge as writers: `CreateSession` (`coordination.go:19`) and
`TerminateSession` (`:1719-1752`) are small and grow with the roots and the subtree they touch; an archive's
removal and a purge grow with the session. On SQLite each holds `mu` like a reader, so each is also a "reader" to
every commit queued behind it. Not measured.

## 6. The table of windows

Every cell that is unbounded, longer than a few milliseconds by construction, or can lose, duplicate or reorder an
entry for a follower.

| # | Cell | Bound | By design? | Test |
|---|---|---|---|---|
| W1 | SQLite: a step's commit waits behind any read, and behind every call queued ahead of it, for their whole length; a read cannot be interrupted once it holds `mu` | No setting bounds it. One read is R, which grows with the session (and from position 0 with the database): 13.9 ms for a ledger page from 0 and 19.5 ms for a whole snapshot at 9003 positions here. The load report's commit p99 of 489 ms at 200 sessions holds such waits. | Yes for the serialisation: `sqlite.go:38` ("reads are serialized too, which the local profile can afford"), `:1-11`. No bound is stated. | `coordtest` `SessionSnapshotIsOneRead` (`domain/coordtest/sessionsnapshot.go:140-200`) shows a commit started inside a snapshot lands after it, as an isolation check; nothing measures the wait. Confirmed by the throwaway test (§4.6). |
| W2 | SQLite: a module's transaction or open row set on the shared handle holds the one connection; a kernel call waits for it while holding `mu`, so every kernel call waits | Unbounded while the module holds it | The rule is stated (`sqlite.go:123-127`: "a module never holds a transaction open while it waits on anything else"); nothing enforces it; per call it is not measured (the planes and the modules are not timed), but the handle's pool statistics on the reflection's `store_wait` show the waits: in `arbortest`'s dump test on SQLite, 15 pool waits and about 51 ms from the catalog sharing the connection with the kernel during one short session (2026-11-12, this machine) | No test. Confirmed by the throwaway test (§4.6). |
| W3 | SQLite: a read at the tip still reads every message of its session (the ledger read's `seq > ? OR processed_pos > ?` and the head's `max`), and `ReadLedger` scanned every step row of the database (`stepsSince`: `SCAN t`; that read is gone since 2026-11-13, a page's steps being taken from its rows, §4.6); the backlog read scanned every outbox row of the database (`SCAN o`): a session's backlog read seeks its rows since 2026-11-13, and since the sweeper's index the sweeper's read of every session seeks only the rows not yet delivered, in position order, on both stores (`outbox_unpumped_pos_idx`, §4.6); on Postgres the pump's read of one session seeks its actors' undelivered rows since pull request 136, and a tail's heal its stream's actors' rows since pull request 142, in the plans a connection keeps (§4.6). A follower's poll costs more as the session and the node grow. | Proportional: 3.6 ms per ledger poll at 9003 positions here (throwaway); measured by the store's counters at 6.7 to 8.6 ms per poll at 9,006 positions and about 2 ms at 1,005, and a commit that met one waited up to 14.2 ms with four followers (§4.6), every LP per follower | No. The limits are applied in Go after the rows are read (`coordination.go:1997-2000`, `binding.go:420-422`, `:541-543`); `outbox_event` has no index by agent | No test |
| W4 | SQLite: a whole-ledger view reads its session in pages of 1000, each page re-reading everything past its position | about N²/1000 rows for N rows, each page one hold | No | No test |
| W5 | An outbox or ledger follower is given a committed row at its next poll | LP (250 ms; 50 ms to 5 s per request) plus the read's length, which on SQLite queues on `mu` (W1) | Yes: the follows poll (`outbox.go:122-156`, `ledger.go:247-278`) | `TestReadOutboxFollows` (`httpapi/outbox_test.go:101`), `TestReadLedgerFollows` (`httpapi/ledger_test.go:195`), `TestFollowLedgerPagesAndWaitsAtTheTip` (`usecase/follow_ledger_test.go:20`) |
| W6 | The pump fails (backlog read, append, mark) or the turn's context ends during it: the entry reaches the tail only by the sweeper | RA + SI (70 s at the defaults) plus the sweep's own work, which runs retention first (`pump.go:114-128`) | Yes: `pump.go:15-29` ("any failure leaves the rest for the sweeper"), `node.go:40-49` | `TestAPumpWhoseBacklogReadFails`, `TestAPumpWhoseMarkFails` (`runtime/store_fault_test.go:746`, `:773`), `TestEphemeralDownATurnCompletesAndCommits` (`runtime/ephemeral_fault_test.go:22`), `TestSweeperRepumpsUnpumpedOutbox` (`runtime/node_test.go:846`) |
| W7 | Latent (2026-11-13): no use case reaches it. An outbox row written by a store call outside a step's commit has no pump after it, since only a turn's commit pumps (`runtime/turn.go`). Every such insert on the three stores was listed: (1) the session's outcome row, written unpumped when a store call itself closes the session's last live actor (`recordOutcome` on memory and SQLite, `_maybe_close_session` on Postgres), reached from `TerminateSession` and `KillSubtree`; (2) the copies a fork and an import write, always marked pumped at the copy (`domain.PlanFork`, `fork_session`, `import_session`), so they need none. Nothing else inserts one (the sweep, `TerminateSubtree`, `AdvanceClock`, the claims, parks and leases, create, archive, delete). `TerminateSession` does not close a session in its own call: it moves every live actor, a parked one included, to closing, and the session closes in the commit of its last actor's close turn, which pumps; it could close one only if every actor row were already closed under a running session, which a close does not leave. `KillSubtree` does write the unpumped outcome, and no use case calls it (the dev node's chaos decorator and the routed store pass it through). A use case that reaches it must pump the session afterwards (said at its declaration, `domain/coordination.go`, and in `docs/tasks.md`) | RA + SI, were it reached | Yes, here and at `KillSubtree`'s declaration | `coordtest` `TerminateNeverClosesInItsOwnCall` (every store: a terminate of a session whose actors are all parked leaves it closing and writes no outcome row; the outcome is the closing commit's) |
| W8 | Closed 2026-11-13. Was: a ledger follower's `step` frames were paged by `committed_at`, strictly after the last step sent. `committed_at` is `began`, read before the store call (`turn.go:1423`), so a commit that waited on SQLite's `mu` could land after a later-begun one with an earlier time, and steps of equal time were split by the page's cut: such a step was never sent as a `step` frame (its `ledger` row still was), and the CLI's reconnect resumed from the same time. Now: a ledger read has one cursor, a position; a page's steps are the steps of its rows, those with positions in (after, the page's last position], taken from the rows in the same snapshot (`domain.SnapshotQuery.StepsOfRows`); the snapshot's read of every step, or of a window of time, is in position order on every store; `after_step` is refused at the edge and gone from the cursor, the registry and the CLI; a `step` frame carries its `pos` | Nothing lost | Yes: one cursor, a position | coordtest `StepsAreReadByPosition` (`domain/coordtest/stepsbyposition.go`: memory, SQLite, routed, Postgres) and `TestTheModelReadsStepsByPosition` (the stress model); `TestFollowLedgerSendsEveryStepOnce`, `TestEveryLedgerReaderIsSentEveryStepOnce`, `TestAnArchivedLedgerPagesEveryStepOnce` (`usecase/steps_by_position_test.go`); `TestALedgerFollowLosesNoStepConnectedOrAcrossAReconnect`, `TestALedgerFollowSendsNoStepFrameAndEachStepOnceAsItsRow`, `TestALedgerReadRefusesAfterStep` (`httpapi/ledger_steps_test.go`); `TestALedgerFollowResumesAfterItsLastRow` (`cli/stream_test.go`); the plans, `TestStepReadsSeekAnIndex` (`store/sqlite`, `store/postgres`) |
| W9 | Closed 2026-11-13. Was: a tail follower that falls more than ML entries behind its stream while connected (a slow client: its reader blocks on the frame channel) is given what remains past its cursor; the trimmed entries are skipped with no gap frame, since the gap is checked only at the open. Now: the next entry's `prev` is past the cursor, and the rows between are healed from the store (§4.4) | Nothing lost | Yes: the tail heals (§10, decision 1) | `TestATrimPastAConnectedSlowReaderIsHealed` (`httpapi/tail_events_test.go`); `W9ATrimPastAConnectedReader` in `TestTailHealOrderings_Memory` and, under `integration`, `TestTailHealOrderings_Redis` (`usecase/tail_heal_test.go`, `tail_heal_integration_test.go`) |
| W10 | Closed 2026-11-13. Was: a tail follower away longer than TTL finds its stream expired at the reconnect, empty, and the entries between its cursor and the expiry are not given. Now: an empty stream at an open with a cursor heals from the store up to what it holds, then the stream's | Nothing lost | Yes (§10, decision 1) | `TestAReconnectAfterTheStreamExpiredIsHealed` (`httpapi`); `W10AnExpiryWhileAway` on memory and Redis (`usecase`) |
| W11 | Closed 2026-11-13. Was: the memory ephemeral store (the single-node default) loses every stream with the node's process; the rows stay marked delivered, so nothing re-pumps them, and a follower that reconnects to the empty stream is not given what it had not read. Now: the reconnect with a cursor heals from the store, then reads the stream; a single node still keeps no stream across a restart, and has no need to (§10, decision 2) | Nothing lost | Yes (§10) | `TestAReconnectAfterARestartIsHealed` (`httpapi`); `W11ARestartOfASingleNode` on memory and Redis (`usecase`) |
| W12 | A reconnect of any follow loses the deltas and tools' progress streamed while it was away | Lost, by design | Yes: `outbox.go:20-23`, `sse.go:28-32`, `outbox.go:177` | `TestEphemeralBlipLosesOneDeltaOnly` (`runtime/ephemeral_fault_test.go:67`) for a lost append; the reconnect: no test |
| W13 | The session views number the tail's steps from the session's step meter read by `GetSession` (`session_views.go:433`, `:463`) and the tail read later by `ReadLedger` (`:453-458`): a step committed between them shifts every number by one per such step | until the next read | No | No test |
| W14 | A turn waits for its pump: one backlog read, and per entry one append and one mark, each a store call that queues on SQLite's `mu`; on Redis each append bounded by RT; and per token, one live-stream append | No setting bounds the pump; a pump past the stall timeout lets the watchdog abort the turn (read, not tested) | Yes: `pump.go:15-20` (the node appends after the commit); `turn.go:2089-2096` (deltas best effort) | `TestEphemeralDownATurnCompletesAndCommits` (a store that refuses at once); a slow store: no test |
| W15 | An archive, a purge or an archive file of a running session holds SQLite's `mu` for the whole session's read and removal, from the sweeper's retention pass or an operator | grows with the session (19.5 ms for the read alone at 9003 positions here) | Not stated | `TestTheSweeperAppliesRetention` (`purge_session_test.go:156`) for the behaviour; the hold: no test |

## 7. The three known items

**1. "The SQLite store uses one connection, so a reader of a session's ledger can hold up a step's commit." True, and
wider.** The store has one connection (`sqlite.go:92-94`), but the reason a read holds up a commit is the Go mutex
taken before the connection by every call (`:378-380`): with more connections reads would still serialise with
commits. Any read holds up any commit, not only a ledger read of the same session, and for the read's whole length,
which grows with the session (§4.2). It is wider in a second way: the planes' and the modules' stores share the one
connection without the mutex, so a module's transaction holds every kernel call (W2). As for the stall that showed
it: `arbortest` runs on the memory store by default, which also has one mutex and whose `ledgerSince` walks the
whole store (§3.3), so the same starvation is possible there; the harness now reads a cheap mark every 10 ms and the
full ledger only when it moved or every 25th read (`arbortest/watch.go:13-19`, `:84-93`).

**2. "The pump that feeds a followed stream runs inside the turn's path, so a slow or blocked stream write can delay
the turn." True, narrower about what it delays, wider about what it waits on.** It runs in `commit` after the store
call returned (`turn.go:1466-1468`), so it never delays the commit itself, and never undoes it; it delays the turn's
next step and its end. It waits on more than the stream write: the backlog read and one delivery mark per entry are
coordination store calls, which on SQLite queue on the same mutex as every reader (W14). A failed write stops the
stream's binding at once and leaves it to the sweeper; a slow one has no deadline of its own, only the turn's
context and the Redis client's timeouts. On the single-node default the stream is in memory and its write costs
microseconds; the per-token live stream writes are in the turn's path too (`turn.go:2090-2096`).

**3. "A client's follow that is cut and reconnects: whether it resumes without a gap or a duplicate." It depends on
the follow.** The outbox follow and the ledger follow resume from their position with no gap and no duplicate of
rows (§4.4): positions become visible in order and the cursor is strict. Since 2026-11-13 the ledger follow's `step`
frames do too: a page's steps are the steps of its rows (W8, closed). A root's tail resumes in order and never twice, and since 2026-11-13 loses nothing durable: what was
trimmed while it was connected (W9), expired while it was away (W10) or, on the memory ephemeral store, lost with a
restart (W11) is healed from the durable outbox (§4.4). Deltas are never replayed, by design (W12).
`Last-Event-ID`, which the client sends, is ignored by the node; the query cursor it sends beside it is what counts.

## 8. What a failure dump cannot show today

What exists: the commit histogram (`arbor.runtime.commit.duration_seconds`, `telemetry/facets.go:287-291`), which
holds the mutex wait and the work as one number (`turn.go:1423-1440`); the step span, which encloses the commit and
the pump; the `arbor.kernel.deliver` span around a pump (`pump.go:49`); the `pump` node event, with the count of
entries appended per stream, on success only (`pump.go:75-85`, `domain/fleet.go:289`); the `sweep` event with the
count repumped (`pump.go:133-138`); warnings in the log for a failed append or mark; `arbortest`'s dump (the clock,
the actors, the residents and their phases, the notices, the node events: `arbortest/waitdump.go:31-43`).

What is missing to diagnose a commit held up by a reader:

- The time a store call waited for SQLite's `mu` and for the connection, apart from its work, for a commit and for
  every read. Built (2026-11-12): `run` reads the node's clock (`sqlite.WithClock`) before `mu`, after it, after
  `BeginTx` and before the release, and keeps per method the count, the three sums and the three maxima
  (`store/sqlite/contention.go`, `(*Store).Contention`); a call whose wait for `mu` reaches the tunable
  `runtime.store_wait` (250 ms) is a `store_wait` node event naming the holder.
- Who holds `mu` now, since when, and the method; how many calls wait on it. Built: `Contention`'s holder and
  waiters, read under a lock of their own, never `mu`; the node's reflection carries them as `store_wait`.
- The handle's pool statistics (`database/sql` `DB.Stats`: wait count, wait duration, in use), which nothing reads.
  Built: `Contention` carries them, the reflection the wait count and duration. The planes' and the modules' calls
  on the handle are seen there only, not per call.
- Per store method, a count and a duration of calls (the reads have no metric; only the commit has one). Built, as
  counters fed at the reflect tick: `arbor.store.calls`, `arbor.store.call.duration_seconds` and
  `arbor.store.call.wait_seconds` (by `store.method`, the waits by `store.phase`); no distribution per call.
- The followers open now: their kind (outbox, ledger, tail), session, cursor and poll, and their store reads per
  second. Built (2026-11-12): the edge's registry (`httpapi/follows.go`, `domain.Follow`) holds each follow open on
  the node, from the start of its stream to its handler's return: its kind, session, actor (a tail's; an outbox
  follow's `?agent=`), its cursor as of the frames it last sent, its poll, when it
  opened and how many reads it has made (reads over its age are its reads per second; a tail's reads are of the
  ephemeral store, apart from the bare snapshots of §4.2). Counts and cursors only, never who follows. The
  reflection counts them by kind (`followers`); the per-stream read below lists a session's.
- A span per store call, or at least per read a follow makes (an SSE request is one span for its whole life). Still
  missing, and left out on purpose.

What is missing to diagnose a follower that missed an entry:

- A count of unpumped rows and the age of the oldest, per node and per session (the pump's backlog), and an event
  when a pump fails on a binding (today a log line only). Built (2026-11-12): the sweeper's own backlog read
  (`pump.go`, `Sweep`; no store call added) is kept on the reflection as `backlog`: its rows, the oldest's creation,
  per session the same (the oldest first, at most 8, the rest counted), when it was read and whether the read was
  full. What it counts is that read's: rows older than RA, at most PB, read before the repump delivers them; a row
  younger than RA (its turn's pump may still be running) is not counted, nor anything past the first PB. It is the
  coordination store's backlog, every session's, not only this node's. A failed append or delivery mark on a binding
  is a `pump_failed` node event (`session.id`, `agent.id` the stream's actor, `position`, `stage` `append` or
  `mark`, the error's `code`), like ones in a row (one stream, one stage) coalesced; a sweep's own event ends a run,
  so in practice each failing pump writes its own. Still missing: a failed backlog read (`StreamBacklog` itself) is
  still a log line only.
- Per stream: its first and last ids, its length and its expiry, beside the session's highest stream-bound
  position, so a stream behind its ledger is visible. Built: `GET /v1/admin/sessions/{id}/streams`
  (`usecase.ReadSessionStreams`, operators with `admin:read`): per stream binding the stream's length, first, last
  (`StreamInfo`) and expiry (`domain.EphemeralStore.StreamExpiry`, a read of its own that only this read makes, so a
  tail's open costs and fails as it did; its failure alone leaves the expiry absent), the binding's position, the position delivered, its backlog,
  the ledger's highest position for it and `behind`; then the session's follows on this node.
- An event when a tail sends a gap frame, and when a connected tail's cursor falls below its stream's first id (W9),
  which today nothing detects. Built (2026-11-12) as `tail_gap` at the open and `tail_behind`, a look on a period;
  replaced on 2026-11-13 by the heal (§4.4), which finds every hole exactly, from each entry's `prev`, at no cost:
  `tail_healed` (`session.id`, `agent.id`, `cursor` where the heal began, `count` the rows read from the store, sent or
  hidden from the caller, `cause`: `behind` the cursor below the stream's first at the open, `empty` the stream empty
  or gone at the open, `hole` a `prev` past the cursor while connected), one per heal, and `tail_gap` (`cursor` where
  the tail stopped, `stream_first` the entry the stream holds after the hole) only when the store could not supply.
  `tail_behind` and its period (`tailBehindEvery`) are gone.
- An event when a stream is found expired or absent at a tail's open with a non-zero cursor (W10, W11). Built
  (2026-11-12) as `tail_empty`; since 2026-11-13 it is `tail_healed` with `cause` `empty`, and `tail_empty` is gone.
- For a ledger follow, the step cursor it holds, so a step committed with an earlier time is visible as missed (W8).
  Built as far as the cursor on 2026-11-12, and gone with W8's fix on 2026-11-13: a ledger follow has one cursor,
  its position, and the registry shows it alone (`after_step` is no longer kept); a step cannot be missed while its
  row is sent.
- `arbortest`'s dump does not print the backlog or the streams, although `WaitAtRest` reads the backlog
  (`arbortest/watch.go:142`). Built: `== backlog of <node>` (the store's backlog now, every session's, no age
  bound: the rows, the oldest's age against the clock, per session) and `== streams of <session>` (the per-stream
  read: each stream's first, last, length and expiry, the binding's position, the position delivered, the backlog,
  the ledger's highest position and `behind`, and the follows open on the session) after the actors.

## 9. What could not be determined by reading

1. How long a commit holds SQLite's `mu` on its own, apart from waiting: the commit histogram does not separate
   them, and the throwaway test measured reads only. Answered since for one shape of step (§4.6): about 0.7 to
   0.95 ms of work; a larger step (many sends, an end's expansion) is not measured.
2. Does `database/sql` end a SQLite read early when the context given to `BeginTx` ends while the read's statements,
   issued without a context, are running? If it rolls back between statements, a read whose HTTP client left stops
   at its next statement; if not, it runs to its end under `mu`.
3. Answered 2026-11-13. How often W7 is reached: never through today's use cases. `TerminateSession` moves every
   live actor to closing, a parked one included, so the session closes in an actor's close turn, whose commit pumps;
   `KillSubtree`, which does close a session in its own call, has no use case (W7's row has the enumeration).
4. Are there outbox rows that are not for no one and match no stream binding (an internal root's send to the
   outside, rows of a binding removed)? `StreamBacklog` reads every such row again on every pump and every sweep,
   forever, since nothing marks it. Measured 2026-11-13 (§4.6): a session's read no longer reads them on SQLite (it
   seeks only the actors a stream can carry; nor on Postgres since pull request 136, where the session's read seeks its actors' undelivered rows in its kept plan too), and the sweeper's read meets each of them every tick in proportion to their
   number (on SQLite about 40 µs a session that holds them plus about 1 µs a row; 1.65 to 3.0 ms for 500 at 9,000
   positions; the same with the sweeper's index by position, which holds them as the per-actor one does), since an
   index of undelivered rows keeps them for good. Not addressed: a load test run has none
   (§4.6), and the cheap cut, the sweeper remembering a position below which it found nothing, is not safe in a
   fleet (docs/tasks.md has the row).
5. Postgres: the plans of `stream_backlog`, `outside_since` and `v_conversation_flow`, and whether `mark_delivered`'s
   update of the binding row (`sql/002_procs.sql:831-840`) ever waits on a `commit_step` of the same session.
6. Whether the per-session serialisation on Postgres (`sql/002_procs.sql:24-30`) holds for every procedure that
   allocates a position, as the outbox and ledger follows' "no gap" depends on it there.
7. The worst case of one Redis `XADD` and `PEXPIRE` under the client's defaults (RT): which errors go-redis retries
   on a timeout, and so how long one append can take before the pump gives up on its binding.
8. Whether the watchdog's stall timeout is the effective bound on a pump that never returns (the last stamp is
   before it, `turn.go:1461`), and what the turn's exit is then.
9. The cost of the reads on Postgres beside commits under load: the load report measures follower lag on the tail
   only (`docs/load/2026-11-09.md`, "followers"), not the cost of outbox or ledger follows to the commits.

## 10. The order of Q1's fixes

The coordinator's (`tsar`) ordering, 2026-11-12, after the measured table of §4.6. On this machine a commit's wait
behind readers is real and small: a median of 58 µs with four followers at 9,006 positions, a worst case of 14 ms.
A follower's own read at the tip is 7 to 9 ms and grows with the session. So, of Q1's fixes, what a follower loses
comes first, the cost of a read at the tip second, and taking reads off the store's mutex third. This is the
coordinator's ordering of the work.

Revised by the coordinator on 2026-11-13, after the table of the backlog read in §4.6. The second item is done for
the pump's read: one backlog read after a commit no longer grows with the session on SQLite (106 µs at 1,000 and at
9,000 positions where it was 82 and 184 µs; and a root no stream carries, whose replies every backlog read re-read,
30 µs where it was 1.97 ms at 9,000). What is left of the second item is a follower's own read at the tip, measured
at 7 to 9 ms at 9,000 positions, which is next after the two neighbours (W7, a row written outside a turn that gets
no pump; W8, the ledger follow's `step` frames, closed on 2026-11-13). Taking reads off the store's mutex stays third.

The two questions that were the owner's are decided (2026-11-13). His reasoning: a tail is a cache, not a source of
truth, so it need not be preserved or kept consistent; and a client is not talking to the stream store, it is
talking to Arbor in front of it, so when the tail does not hold what a cursor asks for, Arbor loads it.

1. **A tail heals itself from the durable outbox, on the server.** When a tail's cursor is behind what its stream
   still holds, or the stream is empty or gone (a restart of a single node, a trim, an expiry), the node reads the
   entries after the cursor from the outbox, sends them in order, and then goes on from the stream. The client sees
   no hole and needs no change; the gap frame becomes the last resort for a case the node truly cannot supply. The
   promise: a client following a tail receives every durable entry after its cursor, exactly once and in order,
   however long it was away and whatever happened to the node; only deltas, which were never durable, may be
   skipped.
2. **A single node does not keep its streams across a restart.** With (1) it has no need to.

Decision 1 is built (2026-11-13), the first of Q1's fixes: the store's read of a stream's rows after a position
(`domain.StreamQuery`'s `Stream`, `After` and `Delivered`, on memory, SQLite and Postgres, with the coordtest case
`StreamRowsAfterAPositionAndTheirPrev`), the `prev` every stream entry carries (§4.3), and the heal in the tail's open
and loop (§4.4), with the events of §8; W9, W10 and W11 are closed (§6). Decision 2 needed nothing: a single node
already keeps no stream across a restart, and the heal makes that harmless. An Agent2Agent stream heals as a tail
does (2026-11-13), from the session's head as its task was read (§4.4), and an Agent2Agent push config starts at
the same head (2026-11-13), so a restart or an expiry before its registration no longer has its receiver pushed the
task's history (§4.4).

### Where this stands and what is next (2026-11-13)

Done and merged: the tail heals from the durable outbox; the Agent2Agent stream and its push config start at the
task's read; the ledger read has one cursor; the sweeper's read seeks the rows not yet delivered on both stores; on
Postgres the pump's read and a tail's heal each have a statement of their own, and every id column has its key's
collation.

Next, in this order, each its own pull request, with a plan sent to the coordinator first and auto-merge off while
it is read:

1. `claim_due_agents` scans every agent on each poll tick (P1): 16 to 19 ms at 10,000 agents, 152 to 186 ms at
   100,000.
2. The sweeper drains while its batch is full (built 2026-11-15, *The sweeper's pass*, §4.6): a budget of time per pass
   and no yield added; measured with miniredis as the stream store, a real server not yet.
3. A follower's read at the tip.
4. The cost per row of a backlog read on both stores, with the `prev` search's chunk that reads an actor's whole
   history on a database with no statistics.

Then the reads off the store's mutex, and this part's explorer.

The rules this work settled:

- A change to a store's read or write is measured and plan-tested on every store that has its own implementation, in
  the quiet shape and in the outage shape (thousands of rows not yet delivered), and every integration suite is run
  before the pull request is opened.
- On Postgres a plan is asserted on the real procedure through the kept-plan helper (`procedurePlans`,
  `store/plantest/keptplan.go`): on a connection's first call, its kept plan and the generic plan, with no
  statistics and after `ANALYZE`; never on a look-alike statement written with literals.
- A change that makes a comparison indexable (a collation, an index) is followed by the whole survey
  (`TestKeptPlansOfTheThisOrAllProcedures`, `store/postgres/plans/keptplan_survey_test.go`), not only by the statements it
  was meant for.
- A read's cost is reported through the store's method, not through the statement alone.
- A copy of a statement is held equal to its reference by a test that has been shown to fail when the copy is changed.
- Seeds for a store measurement use distinct message bodies; a measurement made with one shared blob measures a case
  real traffic never produces.
- A plan test holds autovacuum off on every table it seeds and asserts the statistics state of every table the
  statement reads at the moment the plan is made.
- A read's plan is probed planned young and used grown: the plan a connection keeps from a database whose tables were
  a page each, read once they have grown with their statistics left (`TestTheYoungPlansOfEveryProcedureUsedGrown`,
  `store/postgres/youngplan_survey_test.go`); its red cells are a checked-in list, so a change either way is seen.
- A kernel procedure that reads or writes a table carries `SET enable_seqscan = off` in its header (2026-11-13), so the
  plans a connection keeps of it seek wherever an index serves the statement, whatever the tables' sizes when it
  planned; a SQL-language function and a function that reads no table are named exemptions with their reasons
  (`TestEveryProcedureThatReadsATableRunsWithSequentialScansOff`, `store/postgres/procsettings_test.go`, from
  `pg_proc.proconfig`), and the survey holds what the setting does not reach.
- A plan test's seed builds the real state of the indexes it asserts (2026-11-14): rows written as a node writes them,
  through the store's own calls or in the same steps (an outbox row written not yet delivered and then marked, a message
  posted and then consumed by a commit), so a partial index carries the entries and the pages a node's churn leaves; a
  seed that writes rows in their final state passed for the wrong reason (the pump's page, §4.6). A statement whose plan
  is asserted reads the newest rows, as a node's does.
- A plan finding is stated with the sequence of store calls that reaches it, and a "not reachable" with the sequences
  tried (2026-11-14). The pump's page was first shown on a seed no store path writes, then called unreachable from a
  seed that read its plan too late, and was then reached by an outage marked by the sweeper's path (§4.6).
- A statement that reads a table by what a step names reads it one element at a time where the choice of a join would
  read the table whole (a `LATERAL … OFFSET 0` lookup by the key, the outer tests kept out of it), or by the key alone
  over an array (`= ANY`) with no other test an index could take; its plan test bounds the rows read by the elements
  named (`TestACommitReadsTheMessagesItNamesAndNoMore`).

Where things are: the figures, the plans and the kept-plan table in §4.6 of this document; the open rows in
`docs/tasks.md`; the measurement tests in `tests/load`, under the `measure` build tag.
