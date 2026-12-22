# A typed stream binding's read: measured, what carries it, how common it is (2026-11-15)

**Report · stands · written by `backend`.**

ST-13's first step. Nothing was built and no product file changed; the one new file besides this report is the measure-tagged test
`tests/load/measure_typedread_test.go` (build tag `measure`, so it is in neither the unit run nor `go test -tags integration ./store/postgres/plans/...`).
Postgres is the embedded 17.5 the other `measure_pg_*` tests start, a fresh database a cell, `ANALYZE` after the seed; the machine is this one
(M5 Pro, 18 cores, go1.27.1), not quiet: the load average was 2.2 to 2.6 at every cell's start (up to 5.1 during section 6's candidate run).
A time is the median of 50 timed `StreamBacklog` calls after 3 that are not timed (min and max in the test's output). Seed (the plan test's
`prevSeed`, written through the store's own commits): 20 other sessions of 20 delivered replies; "mine", an exposed root whose history is
written in commits of 50 sends, each commit's backlog read and each row marked delivered, then a tail of 30 `line` rows not delivered (the plan
test's tail adds, every tenth, a whisper to each of two participants: 36 rows) and then the typed binding `a-typed` (types `line`, source the
root, target its stream, lower id than the stream's own binding) made through `EnsureRootInstance`. Untyped is the same database before that
call (one actor fewer).

## 1. The plain cost

| Delivered rows | Read | Untyped | Typed |
|---|---|---|---|
| 1,200 | pump (limit 500, 36 rows) | 1.3 ms | 139.0 ms |
| 1,200 | heal, cursor in mid-history (100 rows) | 1.9 ms | 3.6 ms |
| 1,200 | heal, cursor 100 rows behind the end | 1.9 ms | 140.4 ms |
| 12,000 | pump | 1.3 ms | 1,392.5 ms |
| 12,000 | heal, cursor in mid-history | 1.9 ms | 3.5 ms |
| 12,000 | heal, cursor 100 rows behind the end | 2.0 ms | 1,395.9 ms |

The plan test's cell took 4 s and 35 to 38 s because it planned six calls three ways under the capture (the capture inflates each statement
severalfold: section 2); one typed read is 0.14 s and 1.4 s. Ten times the rows is ten times the time: 0.116 ms a row walked at both sizes.
A heal whose page holds no row of the typed binding (mid-history) does not grow (3.6 and 3.5 ms against 1.9 ms untyped: a difference that does not move with the history). The pump's read after a commit and a heal over the tail's last rows are the same read.

## 2. Which statement carries it

One capture of each typed read (`auto_explain`, nested statements, analyze and buffers, once, apart from the timing; durations are under the
capture, so read the shares and the counts, not the milliseconds). The pump's read, typed, 12,000 rows, `postgres/12000/0/lines`:

| Statement | Executions | Sum of durations (ms) | Buffers (hit) | Rows of the outbox read |
|---|---|---|---|---|
| a row's binding choice inside the search (`(SELECT b.id FROM binding b ... ORDER BY b.id LIMIT 1) = p_b.id`, with the row's body from `outbox_read`) | 12,000 | 2,235.6 | 180,000 | 12,000 |
| the search's chunks of 64 rows of the actor's outbox (`ORDER BY o.pos DESC LIMIT 64`) | 188 | 24.7 | 12,864 | 12,000 |
| "is the session typed" (`EXISTS ... cardinality(b.types) > 0`) | 4 | 0.0 | 8 | 0 |
| the page statement, nested statements included | 1 | 2,723.5 | 193,549 | 60 |

The per-row choice of binding carries it: 82 percent of the page statement's time under the capture and 180,000 of its 193,549 buffers, 15
buffers a row (a ratio of the two counts), and it grows with the rows walked. The index walk that finds the rows (the chunks) is 1 percent;
the decision "is this session typed" is 4 executions and 8 buffers; the page statement outside the search is 100 rows of work. At 1,200 rows the
shares are the same (1,211 executions of the choice, 238.8 of 292.0 ms; the chunks 0.6 ms). The choice is an SPI statement run once a row
from the plpgsql loop, and `_binding_depth` is evaluated inside it (24,071 and 36,055 executions of its inlined statements at 12,000: a second
and third order of the same per-row cost). It also fetches each row's body (`outbox_read`) because a heard entry's kind lives in its body, though
only a row of kind `heard` needs it (read from the function, not measured).

## 3. The shape the seed made, and the distributions

The plan test's seed: the root's whole history is `reply` rows, which the stream's own (untyped) binding carries; the typed binding names `line`,
a kind the history never contains; the first row it carries is the tail's. So the search for its prev starts at the tail and walks the actor's
rows down to the bottom without finding one: the worst case for a given history, the binding's kinds as rare as they can be (none in the
history), and the binding made after the rows. The whispers in the tail go to the stream's own binding, whose search stops at the first
`reply` row below: no cost (the 36-row tail and the 30-line tail read the same, 1,392.5 and 1,402.2 ms). Measured at 12,000 delivered rows, the tail 30 `line` rows
(the typed binding's), the history's rows `line` when their index divides by the period:

| Share of the history that the typed binding carries | Rows the search walks to the first carried row | Typed pump | Typed heal near the end | Untyped pump |
|---|---|---|---|---|
| every row (period 1) | 1 | 1.2 ms | 2.1 ms | 1.2 ms |
| one in ten | 10 | 2.3 ms | 4.5 ms | 1.2 ms |
| one in a thousand (nearest carried row 1,000 back) | 1,000 | 115.2 ms | 117.2 ms | 1.2 ms |
| none (the seed's shape, to the bottom) | 12,000 | 1,402.2 ms | 1,404.8 ms | 1.2 ms |

(The walked rows are the executions of the choice in the capture: 1, 10, 1,000, 12,000.) So the cost is the distance in the actor's rows to the
nearest earlier row of a carried kind, times 0.116 ms; a binding that names a common kind costs a few milliseconds and the seed's is the
bound, not a typical case. The one shape that reaches the bound without a long history of its own kind: a binding for a rare kind (a once-a-session
event) on an actor that otherwise writes a great deal.

## 4. What makes a typed stream binding

None that ships. Stream bindings are made in one place: the store, for an exposed root, `domain.StreamBinding(root)` (`store/memory`,
`store/sqlite`, `store/postgres` at the session's creation and the root instance's), with no types: "every type (the stream filters by For)".
Every binding a use case or the script host makes targets an actor: the wiretap's (`usecase/create_session.go` `wiretapBinding`), the
session facts (`definitionBindings`), a child's spawn binding (`domain.SpawnBinding`), and a behavior's `ctx.subscribe` (`script/actor.go`,
its target is the actor itself, `CheckSubscribe` refuses another). The SDK has no option that names a stream target (`sdk/src/actor.ts`
`subscribe(source, types?)` is the actor-target one); `apps/`, `examples/`, the relay and A2A compositions, the outbound module, the console's
follow, `client/`, `httpapi` (no route makes a binding) and `usecase` (read, fork, import) make none. `Binding.Validate` and the stores accept a
`Target.Stream` with types, so one reaches a node only through the store's own calls (`CreateSession` or `EnsureRootInstance` handed one), a fork
or an import of a session that already had one, or an archive file written by such a session. Its users are tests: `domain/coordtest`
(`streamprevhand.go`, the generated stream-prev case), `archive/archive_test.go`, the plan test. A real session of the owner's apps has none.

## 5. SQLite and memory (the seed's shape, tail with whispers, medians of 50)

| Delivered rows | Store | Read | Untyped | Typed |
|---|---|---|---|---|
| 1,200 | SQLite | pump | 0.3 ms | 3.3 ms |
| 12,000 | SQLite | pump | 0.3 ms | 32.3 ms |
| 12,000 | SQLite | heal, mid-history / near the end | 0.4 / 0.4 ms | 0.4 / 32.4 ms |
| 1,200 | memory | pump | 0.2 ms | 0.3 ms |
| 12,000 | memory | pump | 2.2 ms | 3.1 ms |
| 12,000 | memory | heal, mid-history / near the end | 1.1 / 2.2 ms | 1.6 / 3.1 ms |

SQLite grows typed (ten times the rows, ten times the time; 2.7 µs a row, 40 times cheaper than Postgres's) and not untyped. Memory grows
typed and untyped alike: it passes over every outbox row of the store on every read (`StreamBacklog` in `store/memory/coordination.go`),
which is its own cost and not the binding's.

## 6. Sized proposal (nothing built)

(a) **A prev per (actor, kind) written with the row.** An `outbox_event.prev_kind_pos` and a per-(actor, kind) last position on the agent's side,
written by `commit_step`, `fork_session` and `import_session` as `prev_pos` and `out_pos` are. By analogy with the untyped prev (measured at
+0.010 to +0.031 ms for an ordinary commit and +0.1 to +0.17 ms for a burst of 100, `docs/read-write.md` §4.6; an analogy, not measured for this
column) it would cost a commit about that much plus an upsert per distinct kind a step writes. It cures the walk only where a binding's rows are
a function of the kind: a heard entry's rule depends on the body's type (`heard:<kind>`), and two typed bindings choose the lowest id by kind
and depth, so the prev of a binding is a max over its carried kinds, found by an index seek per kind and actor. Fork and import have to rebuild it by window (as for `prev_pos`); the
archive is unchanged (Postgres's own, as the two columns are). L: a schema, three procedures, the contract case's generated seeds and the plans
and survey. It cures a case nothing ships.
(b) **An index on (agent_id, kind, pos).** It would let the search seek the nearest row of each carried kind, but not the choice of binding
(lowest id, depth, heard), which is per row and was the cost; every commit pays one more index on the outbox, not measured here. M, and it
does not cure the shape without (a)'s logic.
(c) **Say the cost and its bound** in `docs/read-write.md` §4.6 and `docs/model.md`'s Prev row: a typed stream binding's read costs
about 0.116 ms a row walked on Postgres (0.14 s at 1,200 and 1.4 s at 12,000 for a binding with no earlier row of its kind) and nothing
ships one. S.
(d) **Refuse a typed stream binding.** The model allows it today (`Binding.Validate`, the stores, the contract suites take one; `domain.StreamBinding`'s comment
says the stream filters by For, not by type, which is the one shipped use), so a refusal is a contract change on all three stores and
`coordtest` (the typed stream cases go), and a decision for the owner. M.
(e) **Measured, not built: the search as one statement a chunk** (the per-row choice inside the walk's statement, not a statement a row:
`typedSearchOneStatement` in the test, run by redefining `_stream_prev_search` on the test's database). The rows it returns are the built read's
(compared, every read of three cells). The typed pump at 12,000, as built and then the candidate: 1,386.4 and 243.7 ms (none carried, the seed's shape);
116.5 and 21.8 ms (one in a thousand); 2.3 and 1.6 ms (one in ten). The heal near the end the same (1,398.5 and 244.5; 118.9 and 23.9; 4.5 and 3.9
ms). A factor of about 5.7 and still linear (about 20 µs a row); its plan under a connection's kept and generic plans was not checked, and the
function's comment explains why the original loop was written as it is (`docs/read-write.md` §4.6). S to M.

**Recommend (c), with (e) as the fix if a typed stream binding is ever shipped.** The figure that decides: nothing in the product makes one
(section 4), and the worst case measured is 1.4 s a read at 12,000 delivered rows of the actor, linear, found only by a test that builds
the binding by hand. Then ST-13 is a documentation row, P3, and the plan test's typed cell can stay at 1,200 rows with the reason written
down. What would change it: a shipped creator of a typed stream binding (a stream that shows a subset of an actor's kinds), above all one on a rare kind;
then (e) first (S to M, 5.7 times) and (a) only if the walk's length, not its constant, is the cost.

## Commands, and what was not measured

```
go test -tags measure -run '^TestMeasureTypedRead$/^postgres$/^(1200|12000)$/^(1|10|1000)$|^TestMeasureTypedRead$/^postgres$/^1200$/^0$/^lines\+whispers$' -count=1 -v -timeout 9m ./tests/load/
go test -tags measure -run '^TestMeasureTypedRead$/^postgres$/^12000$/^0$/^lines\+whispers$' ...    (and .../^lines$, then ^sqlite$, ^memory$)
go test -tags measure -run '^TestMeasureTypedReadSearchOneStatement$' -count=1 -v -timeout 9m ./tests/load/
```

`MEASURE_DUMP=1` prints every distinct captured statement. Not measured: the commit cost of (a) and (b) (an analogy only); the kept and generic plans
of (e); the typed read at 90,000 rows or with other sessions' rows between (the untyped read's §4.6 tables hold those); a typed binding with
several actors (a tree) or heard types; the first-call plan after a restart; the runner (the m8g's 35 to 38 s was under the capture, not
repeated); the Postgres read's cost to the node's pool or the pump's interval (a typed binding's 1.4 s read would hold one connection that long
a commit; not measured as such). SQLite and memory only for the seed's shape. SQLite's and memory's seeds were made through the same calls; the
SQLite typed binding was made with `EnsureRootInstance` as on Postgres.
