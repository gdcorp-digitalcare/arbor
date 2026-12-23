//go:build integration

package postgres_test

// youngPlanRed is the young-plan survey's red cells
// (TestTheYoungPlansOfEveryProcedureUsedGrown): "state | function |
// statement" to its verdict, "red: " and the connections it is red on
// (held: the one that planned young, which keeps its plan; fresh: a new
// connection in the grown database with the young statistics; analyzed
// grown: a new connection after an ANALYZE of the grown database), then
// the reason the procedures' setting (SET enable_seqscan = off,
// 002_procs.sql) leaves it red, one of redReasons, and for a cell the
// per-push survey asserts, perPushMark and its verdict there. It is the
// extent of the family "a plan made young and kept" in code that the
// setting does not reach (docs/read-write.md §4.6, docs/tasks.md); a cell
// that changes either way fails the survey, and this list changes with the
// reason, never alone.
//
// On 2026-11-16 (K-5, an actor's own close ends its subtree) _subtree's
// recursive step became a lateral probe of agent_parent_idx for each actor
// of the walk (it was a hash join over a bitmap of every row with a parent):
// six cells went green and left this list, "no statistics" and "analyzed
// young" of each statement SELECT * FROM _subtree(...) of _terminate_by
// (p_target), _terminate_subtree (p_root) and kill_subtree (p_root). The
// per-push survey runs the first two; kill_subtree's probes belong to the
// whole grid (ARBOR_PLAN_SURVEY=full) alone.
//
// A cell's verdict per push can differ from the whole grid's, since the
// held connection runs fewer probes: the claim's resume steps (a Go
// statement whose cell the ledger reads share) is red on the held
// connection alone there, and commit_step's ordering of its sends is red
// there and green on the whole grid, whose other probes (the rest's: a
// fork, an import, a kill) change which plan the held connection keeps
// (found by running the subset with each other path added, 2026-11-13;
// not traced further). Its verdict on the whole grid is then "green".
//
// On 2026-11-13, before the setting, it held 249 cells; with it, 69 on
// the whole grid and 14 per push; on 2026-11-14, with commit_step's reads
// of the messages a step names made a lookup an element
// (TestACommitReadsTheMessagesItNamesAndNoMore), 68 on the whole grid: its
// check of what it consumes ("analyzed young | commit_step | SELECT
// u.seq::text || ': ' || …", red held, a hash join over the whole of
// message_pkey) went green.
//
// On 2026-11-16 (K-19, docs/tasks.md) six cells went green and were
// removed, 67 to 61 on the whole grid and 14 to 12 per push, with no other
// cell changing: _check_bindings' duplicate check, which probes binding by
// its key once per element (a scalar subquery, never a hashed subplan over
// the table; both states, red held, fresh and analyzed grown, and a
// per-push cell), and the two reads of the terminates an actor heard,
// which message_terminate_idx (to_agent, seq, where kind is terminate)
// serves: _maybe_close_session's reason and fork_session's v_term (both
// states, red held, fresh and analyzed grown). The statements' keys changed
// with their text (_check_bindings' opens "SELECT t.id FROM (SELECT e ->>
// 'id' AS id FROM …"); the cells are green, so no key of them is listed.
//
// On 2026-11-16 (K-25's remainder, docs/tasks.md) LedgerSince's and the actor
// ledger's reads became procedures (ledger_since_rows, ledger_since_steps,
// actor_ledger_page: the setting reaches them), 61 cells to 63 on the whole
// grid, 12 per push with none changed. Out: the store's statements
// "SELECT l.idx, l.entry, …" (the actor's ledger) and "SELECT v.pos, v.entry,
// …" (LedgerSince's rows), analyzed young, red held. The cell of "SELECT
// t.agent_id, t.epoch, …", which the snapshot's steps statement (a Go
// statement, stepsQuery) and LedgerSince's step rows shared by their first 90
// characters, is the snapshot's alone now: analyzed young "red: held, fresh,
// analyzed grown" to "red: held", no statistics "red: fresh, analyzed grown"
// to "red: fresh". In, each a read of a whole index the planner chose by cost
// with scans off (an index serves each): ledger_since_rows analyzed young,
// red held (outbox_event_pkey, 8,127 rows); actor_ledger_page analyzed young,
// red held (ledger_event_pkey, 2,430); ledger_since_steps analyzed young, red
// held, fresh and analyzed grown, and with no statistics red fresh and
// analyzed grown (turn_step_pos_idx, 8,222 rows, 83% of the table: the
// position bound cannot seek it in a generic plan).
//
// Later the same day (the coordinator's changes on K-25's pull request): a
// cell is one statement, named by its function, the first 90 characters of
// its text and "#" and six hex digits of the hash of the whole text
// (statementKey, youngplan_probe_test.go); until then the key was the 90
// characters alone, and four cells stood for nine statements: the ledger's
// events with and without a kinds filter (both red held, analyzed young);
// GetSession and FindSessions' read of the session table (GetSession red held
// and fresh in both states, FindSessions red held, analyzed young); the actor
// ledger's two branches (both red held, analyzed young); and fork_session's
// three sums of the meter (one red in both states, held, fresh and analyzed
// grown, the others green). The snapshot's steps statement became the
// procedure session_steps and the claim's resume_steps plpgsql with the
// setting: the cell "SELECT t.agent_id, …" of the store's statements, shared
// by the snapshot's two forms, the ledger's step rows and the claim's resume
// (and red held, analyzed young, per push), is gone (both states), and
// session_steps is in, red by cost (turn_step_pos_idx walked whole, 9,866
// rows, to find one session's 244). 66 red cells on the whole grid, 11 per
// push.
//
// On 2026-11-17 (K-30, docs/tasks.md) claim_due_agents stopped reading every
// agent: its candidates are the agents with a due message and the agents in
// agent_open_turn, an array read first, and agent is read by its key for
// those ids alone. Its two cells went green and left this list (both states,
// red held, fresh and analyzed grown, by no index serving the walk of every
// agent, and per push): 60 red cells to 58 on the whole grid, 7 to 5 per
// push (counted from this list and the survey run on the grid).
//
// On 2026-11-17 (K-23, docs/2026-11-17-plan-k23-young-plans.md) the node's
// pool and the tests' pools opened in pgx's cache_describe exec mode
// (postgres.ParsePoolConfig: each Go statement is sent unnamed with its
// parameters and planned for its values, so a connection keeps no generic
// plan of it), and three procedures took SET plan_cache_mode =
// force_custom_plan in 002_procs.sql beside the setting: _remove_rows,
// outside_since and session_steps (off a turn's path: an archive, a purge,
// the snapshot). Seventeen cells went green and left this list, 58 red cells
// to 41 on the whole grid and 5 to 5 per push, counted from this list and
// the survey run on the grid (the per-push subset ran as it was). The Go
// statements, eight cells, "analyzed young" of v_residency, v_bindings, the
// two event reads ("SELECT e.pos, e.agent_id, …" #1daf9f and #24a7e6), the
// session read #ebe274, v_conversation_flow and the message read #ffcf9f,
// and "no statistics" of the session read #09ecaa: all red on the held
// connection alone, a plan kept. The procedures, nine cells: _remove_rows
// (analyzed young: its deletes of ledger_blob, ledger_origin, outbox_event
// and turn_step and its read of the refs; no statistics: the ledger_blob
// delete), outside_since and session_steps (both states), each red on the
// held connection alone but session_steps (analyzed young: held and analyzed
// grown; no statistics: all three). actor_ledger_page's two cells (analyzed
// young, red held) stay: the attribute cleared them, but with no statistics
// a custom plan of its page read the whole ledger for a page of ten
// (TestAPageOfALongActorLedgerReadsThePageNotTheLedger, forward from the
// start: 2,000 rows of actor_ledger and 800,000 rows removed by join
// filters, 189 ms, the young statistics' four rows believed), so the
// attribute is not on it. One cell kept red and changed its verdict: the
// partition count, "analyzed young", "red: held" to "red: held, fresh"
// (#8239e5, a Go statement): a fresh connection now plans it for its values
// on the young statistics and takes a sequential scan of session (404 rows
// of 404); the cure for that kind is K-24's. No cell that was green turned
// red.
// On 2026-11-18 (K-70, K-71, docs/tasks.md) five cells went green and left this
// list. No procedure took the function attribute (SET plan_cache_mode on the
// whole function: refused, K-23's report); each statement is run by plpgsql
// EXECUTE of a constant text with every value through USING, so it is planned
// for its values on each call. fork_session: the agents' map #3259ff (analyzed
// young, red held) and the positions' bool_or #5f808c (analyzed young and no
// statistics, red held and analyzed grown: the plan for its values reads the
// indexes). _maybe_close_session: the outbox's EXISTS #2eb06b and the lifecycle
// call's insert #05ddd9 (analyzed young, red held). Their statements' texts
// changed, so the cells are keyed anew and green. The binding read #bcf287
// stays static and as it was. actor_ledger_page is unchanged and its two cells
// stay red (K-72): by EXECUTE the page back from the head (#62d987) went green,
// but every turn reads three such pages and the planning cost +1.4 ms a turn
// (0.46 ms a call), past the commit band; the forward page (#940949) by EXECUTE
// read the whole actor ledger for a page of ten with no statistics
// (TestAPageOfALongActorLedgerReadsThePageNotTheLedger), and neither rewrite
// tried held. No cell that was green turned red.
// On 2026-11-18 (K-73, the coordinator's ruling) the survey's probes reach the
// Sessions view's statements: FindSessions by state, by text and by needs-me,
// TallySessions' counts with a step, its facets, its oldest match and its
// counts by revision, and SessionSnapshot over a page of 50 sessions. Nine
// cells are red and listed, all Go statements on session, red on the held
// and the fresh connection with young statistics, green once the grown
// database is analyzed: analyzed young #12ff4e (the snapshot's session read
// over the page), #9d1901, #a2abe6, #b3bde3 (the three filtered pages), #9a7eb8
// (the tally's live pass with a step), #c118d6 and #9836a0 (the oldest
// creation, the facets' and the tally's), #f886a1 (the counts by revision), and
// no statistics #12ff4e. Each is planned for its values on the young
// statistics (cache_describe) and reads a 404-row table whole; the cure for
// that kind is K-24's. A single-id snapshot's session read seeks session_pkey
// in every statistics state at 10,000 and 100,000 rows, custom and generic
// (measured 2026-11-18 for PR 448). No cell that was green turned red.
// On 2026-11-19 (K-76, K-72, docs/tasks.md) actor_ledger_page's two cells went green and left this list,
// 45 red cells on the whole grid to 43: the page is read first, a MATERIALIZED expression of the actor's own
// rows by its key (the backward page from the head and from a bound, and the forward page), with the joins over
// those rows and the outbox's join a lateral probe (OFFSET 0), and no bitmap scan. The statements' texts
// changed, so the cells are keyed anew and green on a held connection, a fresh one and the grown database
// analyzed, with no statistics and with young ones. TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState
// holds each page shape on every state at 1,000 and 10,000 rows (30,000 on the whole grid). No cell that
// was green turned red.
// On 2026-11-20 (K-60 item 6, the store branch) the snapshot's session read
// over a page, analyzed young #12ff4e, went green and left this list, 43 red
// cells on the whole grid to 42: a commit with no labels no longer updates the
// session's row a second time, so the seed leaves one dead version of it a
// commit fewer (inferred as the cause: the statement's text is unchanged), and
// with young statistics the read is an index scan of session_pkey, 4 rows read
// where it read the table's 404. The same statement with no statistics stays
// red, as listed. No cell that was green turned red.
// On 2026-11-20 (K-32 (a), the store branch) _stream_backlog_general's page
// gained the skip list's filter (p_skip, StreamQuery.Skip): its text changed,
// so its two cells are keyed anew, #fd6e1c to #a774bd, in the same states
// and red as before (analyzed young: fresh, analyzed grown; no statistics:
// held, fresh, analyzed grown). No plan changed; no cell that was green
// turned red.
// On 2026-11-22 (K-83, the store branch) a ledger page reads each source's
// first rows by an index that begins with the session (ledger_since_rows
// over message_session_idx, message_session_processed_idx,
// outbox_session_pos_idx and ledger_event_session_idx; ledger_since_steps
// over turn_step_session_pos_idx), and a step and an outbox row carry their
// agent's session, 41 red cells on the whole grid to 40. Compared cell for
// cell with their old keys: fork_session's two inserts (session_id named),
// #379b00 to #eeefa7 and #27f680 to #d917c1, both states, the same verdict
// (red held, fresh, analyzed grown; no index serves an insert's check).
// ledger_since_rows analyzed young, #69105b to #bab33c, red held as before,
// a different plan: the held connection's young plan walks message_pkey
// filtering the session (4,101 rows read for 78: 4,023 removed, 41.6%),
// where the old one read the whole of outbox_event_pkey (8,127); the fresh
// and analyzed grown connections, green before, are green. ledger_since_steps
// #845b9b to #0a2789: analyzed young from red held, fresh and analyzed grown
// to red held alone (the held plan still walks turn_step_pos_idx, 8,222
// rows; a plan made now seeks the session's index), and no statistics from
// red fresh and analyzed grown to green, so that cell left this list. No
// cell that was green turned red.
// On 2026-12-15 (PR 871, the activity note's re-key) fork_session's step copy
// rewrites the copied notes' arbor.activity note (_fork_rekey_activity_note
// in its select list), so the statement's text and its key changed, #d917c1
// to #2932cc, in analyzed young and no statistics. Its read of turn_step did
// not change: the same plans, cell for cell (a bitmap of turn_step or
// turn_step_pos_idx, 9,866 read for 244 in every cell, integration run
// 49458160309 against 49423690228), and the same verdict (red held, fresh,
// analyzed grown).
// On 2026-12-15 (the session step, the store branch; 76c45332 and 2e218c8b)
// fork_session copies by seeks of the origin's own session: the copies of
// actor_ledger, turn_step and outbox_event, the session's sum and the
// copies' ledger heads name the origin's session (turn_step_session_pos_idx,
// outbox_session_pos_idx, agent_session_idx and actor_ledger's key by
// actor), where they had read each whole table (docs/bugs.md, the row "A
// fork copies by whole-table reads"; TestAForkCopiesBySeeksOfItsOwnSessionsRows
// holds it). Five statements, each in both states, left this list, 41 red
// cells on the whole grid to 31: the
// actor_ledger copy (#545417; 630 rows read for the origin's 630: a bitmap
// scan of its actors' keys, 105 each over 6 actors), the outbox copy
// (#eeefa7; 120 for 120), the turn_step copy (#d917c1; 244 for 244), the
// session's sum (#337e60; 244 for 244, by the session's index, and 120 by
// the actor's key) and the copies' ledger_head update (#cbbbe4; 6 rows, one
// probe of each copy's own ledger by its key). Their statements' texts
// changed, so none of the old keys is compared with a new one: each new
// statement is green on every connection, held, fresh and analyzed grown.
// Three keys moved with no change of verdict, only of text: _stream_backlog_general
// #a774bd to #a97e4c (its page tests NOT o.uncarried: red as before in
// both states, with the same verdicts), ledger_since_rows #bab33c to #b5e8fc (the same
// statement with an uncarried column: red held as before) and ledger_since_steps #0a2789 to #a5593d (the same statement
// with a session_step column: red held as before). No cell that was green
// turned red.
// On 2026-12-21 (F-8, a fork shows an actor's projection as of its point) the step
// rows carry the projection the step returned (turn_step.projection), so
// ledger_since_steps selects one more column and its key moved, #a5593d to
// #b83162, in analyzed young: the same statement, the same plan (the held
// connection's young plan walks turn_step_pos_idx), the same verdict (red held),
// integration run 50812429039 against 50805429938. No cell moved either way.
// On 2026-12-22 (731(c), an outbox row with no body reads as none on every store)
// ledger_since_rows no longer coalesces an outbox row's payload to '{}', so its text
// and its key moved, #b5e8fc to #f04da8, in analyzed young: the same statement
// otherwise, the same plan (the held connection's young plan walks message_pkey:
// Index Scan, cost 0.14..8.44, rows 3), the same verdict (red held), integration
// run 51004907513 against 50985744037. No cell moved either way.
// The two met on the store branch (the merge of 871 into the session step):
// fork_session's step copy carries both the note re-key and the session
// step, under a key of its own, green as the session step's seek makes it.
// On 2026-12-16 (F-6, the store branch) the session's select list gained
// origin_app and origin_partition, so five Go statements on session were
// keyed anew by their text with no change of verdict, the same probes red
// on the same connections: FindSessions' newest 50 #09ecaa to #482572,
// waiting now #9d1901 to #5a4302, a text #a2abe6 to #fad5e5, needing a
// human #b3bde3 to #2acfb2 (each analyzed young, red held and fresh), and
// the snapshot's session read #12ff4e to #21475d (no statistics, red held
// and fresh; the survey's watched cell, watchedCell). No other cell
// changed, and no cell that was green turned red.
var youngPlanRed = map[string]string{
	"analyzed young | (the store's statement) | SELECT agent_id, depth FROM v_session_forest WHERE session_id = $1 #d3df9f":                                                "red: held, fresh, analyzed grown; " + redGo,
	"analyzed young | (the store's statement) | SELECT agent_id, due_count FROM v_due_work #58c5d0":                                                                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me #482572":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me #5a4302":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me #fad5e5":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me #2acfb2":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT idx, chip, outcome, needs, count(*)::bigint, min(created_at) FROM (SELECT floor(ext #9a7eb8":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT min(s.created_at) FROM session s WHERE s.app = $1 AND s.kind = $2 #c118d6":                                          "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT min(s.created_at) FROM session s WHERE s.app = $1 AND s.status <> 'archived' AND s. #9836a0":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT s.partition, count(*)::int, (count(*) FILTER (WHERE s.status = 'running'))::int, gr #8239e5":                        "red: held, fresh; " + redGo,
	"analyzed young | (the store's statement) | SELECT s.revision, s.status, count(*)::bigint FROM session s WHERE s.app = $1 AND s.status #f886a1":                        "red: held, fresh; " + redGo,
	"analyzed young | _remove_rows | SELECT 1 FROM ONLY \"public\".\"message\" x WHERE $1 OPERATOR(pg_catalog.=) \"to_agent\" FOR KEY #cfe359":                             "red: held, fresh, analyzed grown; " + redNoIndex,
	"analyzed young | _stream_backlog_general | WITH page AS MATERIALIZED ( SELECT g.bound, g.id AS bid, a.session_id AS sid, g.target_str #a97e4c":                        "red: fresh, analyzed grown; " + redNoIndex,
	"analyzed young | _stream_backlog_undelivered | SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id AS sid, p.pa #710a3c":                    "red: held, fresh, analyzed grown; " + redByCost,
	"analyzed young | _stream_backlog_undelivered | WITH page AS MATERIALIZED ( SELECT u.n, u.bid, u.sid, u.tstream, u.rpos, u.rkind, u.rpaylo #f2959a":                    "red: held; " + redByCost,
	"analyzed young | commit_step | SELECT coalesce(array_agg(x ORDER BY (x ->> 'o')::bigint), '{}') FROM (SELECT x FROM jsonb #023946":                                    "green; " + redByCost + "; " + perPushMark + ": red: held",
	"analyzed young | fork_session | SELECT x.id FROM binding x WHERE x.id IN (SELECT value FROM jsonb_each_text(v_bids)) LIMIT #bcf287":                                   "red: fresh, analyzed grown; " + redByCost,
	"analyzed young | ledger_since_rows | SELECT v.pos, v.entry, v.kind, v.from_agent, v.to_agent, v.seq, CASE WHEN v.entry = 'outbo #f04da8":                              "red: held; " + redByCost,
	"analyzed young | ledger_since_steps | SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.met #b83162":                             "red: held; " + redByCost,
	"analyzed young | sweep | SELECT 1 FROM session s WHERE s.id IN (SELECT x.session_id FROM agent x WHERE x.status IN  #1d1ff4":                                          "red: held, fresh, analyzed grown; " + redNoIndex + "; " + perPushMark + ": red: held, fresh, analyzed grown",
	"analyzed young | sweep | SELECT x.id, CASE WHEN x.max_lifetime_at <= p_now THEN 'max_lifetime' ELSE 'idle' END FROM #9904f0":                                          "red: held, fresh, analyzed grown; " + redNoIndex + "; " + perPushMark + ": red: held, fresh, analyzed grown",
	"analyzed young, VACUUM at round 2 | _stream_backlog_undelivered | SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id AS sid, p.pa #710a3c": "red: held, fresh, analyzed grown; " + redByCost,
	"no statistics | (the store's statement) | SELECT agent_id, depth FROM v_session_forest WHERE session_id = $1 #d3df9f":                                                 "red: held, fresh, analyzed grown; " + redGo,
	"no statistics | _remove_rows | SELECT 1 FROM ONLY \"public\".\"message\" x WHERE $1 OPERATOR(pg_catalog.=) \"to_agent\" FOR KEY #cfe359":                              "red: held, fresh, analyzed grown; " + redNoIndex,
	"no statistics | _stream_backlog_general | WITH page AS MATERIALIZED ( SELECT g.bound, g.id AS bid, a.session_id AS sid, g.target_str #a97e4c":                         "red: held, fresh, analyzed grown; " + redNoIndex,
	"no statistics | _stream_backlog_undelivered | SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id AS sid, p.pa #710a3c":                     "red: held, fresh, analyzed grown; " + redByCost,
	"no statistics | fork_session | SELECT x.id FROM binding x WHERE x.id IN (SELECT value FROM jsonb_each_text(v_bids)) LIMIT #bcf287":                                    "red: analyzed grown; " + redByCost,
	"no statistics | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me #21475d":                         "red: held, fresh; " + redGo,
	"no statistics | sweep | SELECT 1 FROM session s WHERE s.id IN (SELECT x.session_id FROM agent x WHERE x.status IN  #1d1ff4":                                           "red: held, fresh, analyzed grown; " + redNoIndex + "; " + perPushMark + ": red: held, fresh, analyzed grown",
	"no statistics | sweep | SELECT x.id, CASE WHEN x.max_lifetime_at <= p_now THEN 'max_lifetime' ELSE 'idle' END FROM #9904f0":                                           "red: held, fresh, analyzed grown; " + redNoIndex + "; " + perPushMark + ": red: held, fresh, analyzed grown",
	"no statistics, VACUUM at round 2 | _stream_backlog_undelivered | SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id AS sid, p.pa #710a3c":  "red: held, fresh, analyzed grown; " + redByCost,
}

// The reasons a cell stays red with the procedures' setting.
const (
	// redGo: a statement the store sends from Go (or a SQL function it
	// calls from Go, or a SQL function inlined into one), prepared by pgx
	// and kept per connection; no procedure's setting reaches it
	// (docs/tasks.md, the P2 row for plain statements).
	redGo = "a Go statement"
	// redNoIndex: no index serves the read, so a plan reads a share of
	// the table in proportion to it at any size and with any statistics:
	// a sequential scan the setting only penalizes, or a walk of a whole
	// index it takes instead (docs/tasks.md, the rows for these cells).
	redNoIndex = "no index serves it"
	// redByCost: an index that serves the read exists, and the planner,
	// with sequential scans off, chose by cost a read of a whole index or
	// of a large share of one (a hash join over it, a bitmap of most of a
	// table, the wrong index), from the young statistics or with none.
	redByCost = "a choice by cost with scans off"
	// perPushMark: a cell the per-push survey (the probes of perPushPaths)
	// asserts, followed by ": " and its verdict there.
	perPushMark = "per push"
)

// redReasons are the reasons a cell of youngPlanRed may give.
var redReasons = []string{redGo, redNoIndex, redByCost}
