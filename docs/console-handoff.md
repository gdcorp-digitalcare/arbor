# The console: what the runtime changed under it

The console (`web/`) is the `ui` session's. Runtime work does not touch `web/` beyond what a
gate forces (a route literal, a type the typecheck fails on). Every runtime change the console
must follow is recorded here, newest first, with the wire shapes it needs and the files that
still read the old ones. The `ui` session reads this file and `web/AGENTS.md`; the backlog
(`docs/tasks.md`) carries one row pointing here and no console rows of its own.

From 2026-11-14 on, an entry is a file of its own under `docs/console-handoff/`, one file per
change, so that two open pull requests no longer meet at the top of one file. A file is named
`<UTC date>-<slug>.md`: the date is `date -u +%F` at the time of writing, the slug three to six
lowercase words joined by hyphens (`2026-11-14-push-refuses-protected-paths.md`). The newest
entry is the last by name. A file starts with `# <date>: <title>`, and says the field or route,
its shape, an example body, what the console must honour, and the fixture that holds it. This
file holds every entry written before that, below, and is no longer added to
(`tests/shipped/handoff_test.go` holds both rules).

How to check a claim here: the route table is `httpapi.Routes()` and `go test ./ui/` fails any
`/v1` literal in `web/src` that it does not list; the served bodies under `testdata/views/` are
bodies a real node sent, rewritten by `ARBOR_WRITE_FIXTURES=1 go test -run WebFixtures .`, each
body's route named in `web_fixtures_test.go`. Where this file and the code disagree, the code
wins.

## 2026-11-14: a push that carries a protected path is refused, naming the paths (temporary; `module/coding/push_guard.go`; `docs/2026-11-09-design-coding-tools.md` §4)

Nothing served changes shape. Every push of a workspace (an agent's `ws_push`, an operator's `POST
/v1/apps/{app}/m/coding/workspaces/{actor}/ops` with `{"kind":"push"}`, a participant's post to an exposed
workspace) whose branch adds, changes or deletes a protected path since its base (the paths the prompt below marks
`(protected)`) is refused: nothing is pushed, and no approval is asked or remembered. Where it shows:
- an agent's `ws_push`: the tool's result is the error, before any person is asked (no approval appears on the needs
  list), at a person's answer and under a remembered approval alike;
- the operator's route: the route answers the error envelope at once (HTTP 403), nothing posted;
- a push that reaches the workspace (a participant's post, or a branch that moved after the route checked): the
  workspace's `coding.result` entry is `{op: "push", ok: false, error}`, the workspace reply's error as it is (the
  SDK types it `{code, reason}`; the module's reply carries `details` in it, which no test yet reads back from the
  entry, and the CLI's `arbor session workspace` reads only code and reason from an entry).

The error is code `auth.forbidden.protected_path` (the engine's own code for a protected path), not retryable; its
reason begins "the push was not sent: the branch changes 1 protected path since the commit the workspace opened at
(1db3dff31bdb): added .github/workflows/x.yml. Such files (...) are the repository owner's to change and push, not an
agent's." and goes on to say what the agent can do (ws_checkout the commit before the change, redo the rest, push
again) and that an operator's push of such a change through Arbor is refused the same way. Each protected path is one
detail, `{"field": "path", "code": "added"|"changed"|"deleted", "message": "<the path>"}`, all of them (the reason
lists at most 20, then "and N more"), so a console can list the paths and their kinds from the details. A push whose
carried paths cannot be read is refused too: `unavailable.push_unjudged` (a transient cause, retryable as it is) or
`conflict.push_unjudged` (no branch, no base, the clone or its git failing; not retryable), the reason naming the
cause. While this check stands the prompt's PROTECTED block never shows. It is temporary: it is removed at the
workspace engine's v0.9.0 bump, whose own push guard replaces it (its code and details may differ; an entry here will
say).

## 2026-11-14: view/ledger and view/activity say which path served the read (`served`, console ask S25; `usecase/session_views_served.go`, `usecase/session_activity_books.go`, `usecase/session_activity_fold.go`)

Both views carry `served: {by, cause?}` on every read: view/ledger's newest page, `before_step`, `around_step` and
`after`; view/activity's pages and `after`. It sits right after `as_of`. `by` is `fold` (the read was cheap and the
next one at a moved head will be too) or `reference` (the read was a whole assembly of the session, and the next one
will most likely be one as well); `cause` is there only with `reference`, and is one of the causes the node counts
under `books.reference` (the entry below):

- `oversized`: the session is too large for the fast path.
- `grades`: the Activity view of a session that has grades. Its view/ledger may still say `fold`: each view reports
  its own read.
- `filtered`: this caller may not read the whole ledger (no route lets one reach these views today).
- `open_write`, `older_head`, `broken`: rare, transient or a defect; a session that keeps saying one is worth a report.

What a reader may do with it, and no more: while `by` is `fold`, read forward on every frame; otherwise keep to at
most one forward read a second (and the poll for a long session). It is a hint about the cost of the next read, not a
contract about the node: a reader that ignores it is still correct, and a session may move from one to the other (a
session that grows past the budget becomes `reference`/`oversized`; one whose first grade lands, `reference`/`grades`
on its Activity view). A read the floor serves from the book in hand says what built that book. It replaces the
console's own thresholds: no step or row counts. The earlier advice to keep to one forward read a second for every
session, to poll past some 75,000 rows or 3,000 steps (`LONG_SESSION_STEPS`), and to treat a session with grades as a
whole assembly per read, is withdrawn: read `served`.

E.g. `{"as_of": "2026-11-14T09:00:00Z", "served": {"by": "fold"}, "head": {…}, …}`, or on a long session
`"served": {"by": "reference", "cause": "oversized"}`.

The served bodies `testdata/views/view.ledger.after.operator.json`, `view.ledger.around.operator.json` and
`view.activity.after.operator.json` gain `"served": {"by": "fold"}`; nothing else in them moved. No line under `web/`
changed: the console's wire types (`web/src/design/data/api/journalWire.ts`) can add `served?: { by: 'fold' |
'reference'; cause?: string }` to both views when the follow reads it.

## 2026-11-14: a push's approval says what the push carries (`module/coding/push_prompt.go`; `docs/2026-11-09-design-coding-tools.md` §4)

Nothing served changes shape. The `prompt` of the held call an agent's `ws_push` makes (reason `approval`, on the
needs list and in Chat, as before) is now several short lines in place of the one sentence "push the branch of
workspace <name> to its repository": on the first line the branch, the head commit described (`at <12-hex sha>`) and
the repository; then the base it is compared with ("it sends the branch's commits since …", no number of commits), the paths
it adds, changes and deletes (protected paths first, marked `(protected)`, never cut; at most 20 of each other kind,
then "and N more <kind>"), and last the approval's reach. Show it as preformatted text (keep the line breaks and the
two-space indents); it holds no markdown. There are no structured details beside it: the hold's `params` stays a
client tool's answer schema, so a console that wants the lists parses nothing and shows the text. When the module
cannot list what the push carries, the second line says so and why. No number of commits is stated until the
workspace engine's `PushPlan` gives an exact one. If the branch moved between the ask and the person's approval, the
push is not sent nor remembered: the call's result is the error `conflict.push_moved` (not retryable), reason "the
push was not sent: the branch moved from <sha> to <sha> after the person was asked, so what they approved is not what
would be pushed; call ws_push again so the person is shown what the push carries now"; the agent's next `ws_push` is a
new held call with a new prompt. An example hold:

```json
{"call_id": "c7", "tool": "ws_push", "reason": "approval", "dynamic": true,
 "prompt": "push branch arbor/0b5c9e2a/repo at 7c41d09e2b3a of workspace repo to repository app (https://github.com/acme/app.git)\nit sends the branch's commits since the commit the workspace opened at (1db3dff31bdb)\nPROTECTED, 1 path the workspace's tools refuse to write (check these first):\n  added .github/workflows/x.yml (protected)\nadded, 1 path:\n  new.txt\nchanged, 1 path:\n  calc.go\ndeleted, 1 path:\n  old.txt\nthis approves further pushes of this branch for the session: they are not asked about or shown again"}
```

## 2026-11-14: the node's books count the activity walk's fallbacks by cause (`books.rebuilds`, `books.reference` on `views/nodes`; `usecase/session_activity_books.go`, `usecase/session_activity_fold.go`; `docs/2026-11-13-design-activity-assembler.md` §9, step 4)

`books` on each node's row of `views/nodes` (and on `GET /v1/admin/nodes`) gains two objects of counters since the
node started, beside `restarts`: `rebuilds`, the times a session's activity walk was walked again from the ledger's
first row, by cause (`late`, `inconsistent`); and `reference`, the books the from-scratch walk assembled in place of
the incremental one, by cause (`open_write`, `older_head`, `broken`, `filtered`, `grades`, `oversized`). `grades`
counts every view/activity read of a session with grades (each is a whole assembly until those become an overlay);
`oversized` every assembly of a session too long for the incremental walk's state to fit the books' budget (served
from scratch at the cost it had before the incremental walk; `books.oversized` counts those of them too long to keep
at all); the rest should stay at or near zero, and a growing one is a defect to report. E.g. `"rebuilds": {"late": 0,
"inconsistent": 2}, "reference": {"open_write": 0, "older_head": 0, "broken": 0, "filtered": 0, "grades": 41,
"oversized": 3}`. Shown, if at all, beside
the other counters; no page needs them. No served fixture moved.

## 2026-11-14: `coding.network.connections` is removed (`module/coding/config.go`; `docs/2026-11-10-design-connections.md` §10, N3 decision 14)

The key is gone from the settings schema: `GET /v1/admin/settings/schema` no longer lists
`coding.network.connections` or its `connection` and `scheme` members, so a settings form drops the field. A whole
settings document that still carries it (an environment or overrides put, a replace) is refused at every write as any
section with a member its struct has not: `req.invalid`, one detail on field `coding`, code `format`, reason `coding
does not make the coding section: json: unknown field "connections"`. A draft's flat key under it is refused as any key
the configuration has not: code `unknown` on the key, "the configuration has no key <key>". Why it went is in
`docs/2026-11-10-design-connections.md` §10, N3 decision 14. Nothing else changes shape. (The entry below's bound on a connection
host went with the key.)

## 2026-11-14: the node's books count a fold that restarts (`books.restarts` on `views/nodes`; `usecase/session_activity_books.go`; `docs/2026-11-13-design-activity-assembler.md` §8, decision 10)

`books` on each node's row of `views/nodes` (and its reflection on `GET /v1/admin/nodes`) gains `restarts`: since the
node started, how many times a kept session book's Ledger rows had to be folded again from the first row because the
kept fold could not go on from where it was. A cold book (a first read, an evicted or oversized one) is not counted.
It should be zero in normal running; a figure that grows is a defect to report, not a load to tune. Shown beside the
other counters, e.g. `"books": {"held": 12, "bytes": 48230400, "evictions": 3, "oversized": 0, "budget": 268435456,
"restarts": 0}`. No served fixture moved.

## 2026-11-14: a ledger row links its act by the act's `key`, not its index (console ask S23; `usecase/session_activity.go`, `usecase/session_activity_types.go`; `docs/2026-11-13-design-activity-assembler.md` §4.8)

`view/ledger`'s `rows[].activity` is now `{id, key?}` wherever rows are served (the newest page, `before_step`,
`around_step`, `after`) and so is the step read's `row.activity` (`view/ledger/{step}`). `key` is the `key` the act
carries on `view/activity` (S22) at the same head, so the Ledger row's link can land on the act and keeps landing on
it as the ledger grows; absent where the row links to an activity but no single act (a quiet step), where `act` was
absent. `act`, the act's index, is gone (no alias). The actor view's `ledger.recent` rows carry no link, as before.

Console files to change: `web/src/design/data/api/journalWire.ts` (`activity?: { id: string; act?: number }`) and
`web/src/design/data/ledgerViews.ts` (the same type): `act?: number` becomes `key?: string`.
## 2026-11-14: the coding settings hold the workspace engine's bounds (`module/coding/config.go`)

Nothing served changes shape. The coding settings' check refuses, at every settings write (the draft, an override, a
replace), the strings a workspace's tool descriptions print past the engine's bounds: a repository's URL over 512
characters, an allowed host or a connection host over 260, and a variable's name over 64. Each is a `req.invalid`
detail with code `too_long` on its field, as the check emits it: `coding.repo.<alias>.url`, `coding.network.allow.<i>`
(the host's index in the list), `coding.network.connections.<host>` and `coding.env.<name>`. At the bound is kept. A
form that splats details onto fields needs nothing new. An example envelope:

```json
{"code": "req.invalid.params", "reason": "invalid app settings", "retryable": false, "traceId": "…",
 "details": [{"field": "coding.repo.app.url", "code": "too_long",
              "message": "a repository's URL is at most 512 characters (this one is 513): a workspace's tool descriptions print it"}]}
```

The settings schema's words say the bounds too: `coding.repo.*.url` ends "at most 512 characters",
`coding.network.allow` says "each host at most 260 characters" and `coding.env` "a name is at most 64 characters"
(`coding.network.connections` does not say its bound).

Should the console show a workspace's patch results: a move in a patch is now `R` (with its `from`), no longer `M`, and
a patch that looks applied already is refused `req.invalid.patch_verification` rather than answered `already_applied`. A workspace's `coding.write` or `coding.edit` fact may now carry `repeated: true` (a
change a resumed turn made again, recorded once, from the engine's receipt) and `diff_unavailable: true` in place of
`diff`, `added` and `removed`; a repeated edit's fact has no `replaced`, `tier` or `drifted`, nor a repeated patch's `tiers`.

## 2026-11-14: the activity books are bounded by bytes, and each node says what it holds (`books` on `views/nodes`; `usecase/session_activity_books.go`; `docs/2026-11-13-design-activity-assembler.md` §8, decision 8)

A node keeps the sessions' books (the assembled ledger behind `view/ledger`, `view/activity` and the step drawer) up
to 256 MB, by an estimate made when each book is assembled; this is a constant of the node, not a tunable. When a new
book would pass it, the books read least recently are dropped first. For a page this changes nothing but cost: the
next read of a dropped session pays one assembly from the ledger's start, and its body is the same as before,
`as_of` fresh. A session whose book alone is larger than 256 MB (past some 75,000 ledger rows of the long ledger's
kind since 2026-11-14: a book keeps the walk's state, about 3.5 KB a row, 35 MB measured at 10,000 rows and 347 MB at
100,000; 115,000 at the 2.2 KB a row measured before) is assembled,
served and not kept, so every read of it assembles; the view is right, only slow.

Each node's row on `views/nodes`, and its reflection on `GET /v1/admin/nodes`, now carries `books` (absent on a node
that keeps none): `held`, the sessions' books it holds now; `bytes`, their estimated size; `evictions`, the books it
dropped to stay within the budget since it started; `oversized`, the books too large to keep since it started; and
`budget`, in bytes. For example:

```json
"books": {"held": 12, "bytes": 48230400, "evictions": 3, "oversized": 0, "budget": 268435456}
```

No served fixture moved: `views/nodes` has no fixture (its process figures are not deterministic).

## 2026-11-14: the forward reads' cursor carries the state the view was overlaid with (`newer.state`), and both views take `?at_least=` (`usecase/session_view_state.go`; `docs/2026-11-13-design-activity-assembler.md` §8, decision 9)

`newer` on `view/ledger` and `view/activity` is now `{after, state, more?}` wherever it is served (the newest page, a
forward read, an older ledger page, the page around a step). `state` is a short opaque string, the print of what the
view was overlaid with beside the ledger: the actors' claims and leases, held calls, parks, pending retries, and the
session's grades. Compare it, never parse it.

Send `after` and `state` back together: `?after=<newer.after>&state=<newer.state>`. When the state sent is the one the
read serves, the read is what it was. When it differs, the read also resends what the overlay touches, whatever its
position, and nothing more:

- on `view/activity`, each actor's last activity (now and as it was at `after`), the activity holding each actor's
  newest turn, every activity with a `needs`, every activity holding a call no row has resolved, and, when the grades
  moved, every activity holding a judged act; since 2026-11-14, when a grade the page holds was removed or replaced
  (an eval deleted takes its grades with it; a regrade replaces one), every activity, so an activity that held a
  judged act comes again without it;
- on `view/ledger`, the rows naming a call no row has resolved (their `open`, state `held`, the held mark), the rows
  naming a call held now, the rows with a `park` or `failed` mark, and in `turns` each actor's newest turn.

Apply them as any forward read: activities swapped by `id` and re-sorted by `started_at`, rows replaced by `pos`,
turns by `agent` and `epoch`. A resent item may be unchanged. A read with `after` and no `state` is treated as a
moved state (the page holds no print, so it is sent the overlay's items); `state` without `after` is
`req.invalid.params`, field `state`.

**The earlier rule ("re-read open activities or the newest page on an `agent` frame") is withdrawn: read forward on any
frame and the read says what changed**, by position or by state. A grade, a lapsed lease, a held call answered, a park
or a retry now arrive by the forward read alone.

Under the floor (the 2026-11-14 entry) the cursor may not move: a forward read inside the hold returns nothing and the
held `newer`, `after` and `state` both unchanged; the change made during the hold arrives at the first read after it.
`newer.after` is also never past the head of the session read the view was overlaid with (`head` of that read), so a
row committed between the session read and the ledger read comes again at the next read, with its state.

`?at_least=<seq>` (a non-negative integer, else `req.invalid.params`, field `at_least`), on any read of either view:
after its own write the page sends the `seq` it got back (`{message_id, seq}` from an answer or a post) on its next read
of either view. When the floor holds a book that is behind that position and the session's head has reached it, the
read assembles the book at once instead, so the viewer's own act shows at once on a long session. A position at or
behind what the view already holds changes nothing; a position beyond the session's head is not an error, and is
served the book in hand. It does not let a page defeat the floor: the same position sent again inside the new hold is
served the book in hand.

Still standing: read forward at most once a second, and keep the poll for long sessions, until the incremental
assembler lands: a read at a moved head (or a moved state) still costs a reassembly.

The served bodies `testdata/views/view.ledger.after.operator.json`, `view.activity.after.operator.json` and
`view.ledger.around.operator.json` gain `newer.state` (the forward reads now send the newest page's state). No line
under `web/` changed.

```json
{"newer": {"after": 62, "state": "89ccba3d8a0d5dd5b7101349"}}
```

## 2026-11-14: an activity begun by a refusal at the door sorts where the refusal happened (`usecase/session_activity.go`; `docs/2026-11-13-design-activity-assembler.md` §9)

An idle actor's activity that begins with a refusal at the door (`refused`, no turn of its own yet) used to start at
ledger position 0, so `view/activity` listed it first in the session until the actor woke. It now starts at the
refusal's own ledger row: its start position (the order the activities are served in) is that row's; its
`started_at` was already the refusal's time and is unchanged. No wire field is added or renamed.

A closed activity can change in exactly one way: a late result (a call's result committed after its activity
ended) fills its act, and a forward read (`after=`) resends that activity.

## 2026-11-14: every act carries a `key` that does not move (console ask S22; `usecase/session_activity.go`, `usecase/session_activity_types.go`; `docs/2026-11-13-design-activity-assembler.md` §4.8)

`view/activity`'s `activities[].acts[]` gain `key` (a string, always present): the act's name in every later read of
the session, however its activity's list of acts changes. Unique in the session, made from the ledger alone. Opaque:
compare it, never parse it. Today's forms, for reading a body only: `812` or `812.2` (the ledger row whose walk made
the act and its ordinal among that row's acts), `grade:<grade id>` for a judged act (`grade:<eval>@<version>:<from>-<to>`
for a grade with no id).

What it guarantees: an act present at one read has the same `key` at every later read, and tells the same thing.
Where an act's kind changes, the key follows what it tells:

- a model's text first shown as `said` and later taken by the reply (`said` gone, `replied` appended): the `replied`
  act carries the `said` act's key, since it tells the same words;
- a `called` act that a later write shows held becomes `asked` or `asked_person` in place: same key;
- a door's `refused` act gains its `session_step` when the actor's next step counts it: same key.

The named limits, neither the key's: an act can move to another *activity* under its key (an idle actor's acts,
shown as an activity of their own, are taken by its next activity when it wakes: the same activity id, except when an
epoch passes with no row of the actor's, `docs/2026-11-13-design-activity-assembler.md` §9); and a judged act's key is only as
stable as its grade's id.

What should move to it (read only, nothing changed in `web/`): the links `?activity=<id>&act=<i>` and their writers,
the opened acts `?acts=<id>#<i>,…` (`ActivityTable.tsx:67-72`), the drawer `?peek=act:<id>:<i>` (`Activity.tsx:149-152`),
the row key `rowKey(a.id, i)` (`ActivityTable.tsx:176`, read back at `Activity.tsx:199`), the React key
`${r.k}:${r.a.id}:${i}` (`ActivityTable.tsx:98`) and `activityNewer`'s count of new acts (`Activity.tsx:167-178`: new
keys, not a longer list). An index stays valid only for the read it came from.

Fixtures: `cli/testdata/activity/*.json` carry `key`; no body under `testdata/views/` holds acts today, so none changed.

## 2026-11-14: view/activity reads forward from a ledger position (`?after=`, console ask S17, the Activity half; `usecase/session_activity_forward.go`)

`GET /v1/apps/{app}/sessions/{id}/view/activity?after=<pos>[&limit=][&actor=]` reads the session's Activity view
forward, as the Ledger's `?after=` does (the S17 entry of 2026-11-14 below). `after` is a ledger position, a
non-negative integer (anything else is `req.invalid.params`, field `after`), and it is one cursor or the other: with
`before_activity` too the read is `req.invalid.params`, field `after`. Access is the view's own (a ledger reader's), and
`actor=` filters as it does on a page.

What comes back is the view's own body. `activities` holds every activity that has a row past `after`, whole and as it
now stands, in the view's order (the order the activities began), and nothing else of the page's: an activity with
nothing past `after` is not sent. "A row past `after`" counts the whole write: an activity whose newest row's write ends
past `after` is sent, so a position inside a write reads the write's activities whole. An earlier activity that a row
past `after` changes is sent again too, whole: one whose call's result or answer came in a later turn, one whose step
a later row tells more of, an actor's newest activity when an event row of its own (an unpark, a park, a crash) may
close it, and the activity whose `started` act names a child whose first activity is new. As on the Ledger, a resent
activity may be unchanged; never assume it differs.

Apply it as: replace each activity the page holds by its `id`; append one it does not hold; keep the page in the view's
order, which is the order the activities began: sort by `started_at`, keeping the served order among equal times. An
activity's `started_at` and place can move once (an inline child's acts while its parent was idle, when the parent
wakes: the 2026-11-14 entry below), so re-sort after applying, do not insert once and leave.

Beside `activities`, a forward read carries the rest of the body current and whole, as the Ledger's does: `as_of`,
`head`, `labels`, `people`, `actors` and `total` (the read's totals, every activity's, not the read's few). It carries no
`next`.

`newer: {after, more}` has the Ledger's meaning: where to read from next, always present on a forward read, never
behind the `after` sent. Without a cut it is the session's head as the view was served (under the floor, the held
book's head, never past what the activities cover), or `after` itself when the head is not past it (nothing new:
`activities` is empty). The newest page carries it too (`newer.after` the head as served), so a page can start
following from what it loaded; an older (`before_activity`) page carries none, since its activities' positions are
not a frontier (an activity after the page can end before one on it).

`limit` (default 50, at most 500) counts the activities with a row past `after`; activities sent again for an earlier
row do not count. When more are past `after`, the ones whose writes end first come first, every one ending at the cut
with them (a tie is never split, so a read may hold a few more than `limit`), `newer.after` is the cut's position and
`more` is true. Every activity sent then ends at or before `newer.after`, and every one held back has a row past it,
so the next read sends it: nothing is skipped.

**It costs a whole reassembly per read whenever the session's head has moved, until the incremental assembler lands,
and is bounded by the reassembly floor (a read inside the hold returns nothing and an unmoved `newer`).** At a still
head a read costs what it returns (20 µs at 9,667 rows); at a moved head it costs the assembly (217 ms at 9,667 rows,
the same as the newest page). So the console's interim rules stand: keep the poll for long sessions, and read forward
at most once a second while following.

**The rule: a forward read cannot see a change that has no ledger row.** There are two kinds: (a) a grade's judged
act (the quality module adds it to an activity with no row, and the activity's `pos` does not move); (b) what the view
takes from the actors' current state rather than from the rows (an activity turning `running` on a claim before its
first step, a pending retry, a resumable park, a held call's need). So until the cursor carries that state (planned),
the page re-reads its open activities or the newest page whenever an `agent` frame arrives. A session with grades is
assembled per read (with its judgements) on a forward read as on a page.

An act's index within an activity is not stable across reads (the 2026-11-14 entry below; S22 will serve a key), so
key acts by index within one read only, never across a forward read.

The one id exception (`docs/2026-11-13-design-activity-assembler.md` §9): when an epoch passes with no row of an idle parent's (a
claim lost before its first step), the activity of its inline child's acts moves from `<actor>:<newest + 1>` to
`<actor>:<that turn's epoch>`. A forward read sends the new id and never the old, so the page keeps a ghost of the old
one (the child's act told twice) until it reads the newest page whole
(`TestWalkForwardReadsOfActivityKeepAGhostWhenAnEpochPassesUnseen`).

The served body is `testdata/views/view.activity.after.operator.json`: read from the end of the table's `join` write
(the same position as the Ledger's), the table's activity whose join was answered and the scout's, then `newer`
`{after: 62}`, `total` 8 activities. The newest page's bodies gain `newer`; no other field moved. No line under `web/`
changed. The CLI (`arbor session activity`) is unchanged: its `--after` is already the backward cursor
(`before_activity`), so a forward flag needs a name decided first.

```json
{
  "activities": [
    {"id": "…:5", "pos": 60, "outcome": "replied", "…": "…"},
    {"id": "…:1", "pos": 54, "outcome": "replied", "…": "…"}
  ],
  "newer": {"after": 62},
  "total": {"activities": 8, "mechanical": 2}
}
```

## 2026-11-14: an activity's id no longer reads the actor's current epoch (`usecase/session_activity.go`; `docs/2026-11-13-design-activity-assembler.md` §9)

`view/activity`'s `activities[].id` (and the Ledger rows' `activity.id`, the turns' `activity`) keep their form,
`<actor>:<epoch>`, and now come from the ledger alone, so an id no longer changes when an actor's epoch moves. Two kinds
of activity read the actor's current epoch before, and now read the ledger:

- an activity a park began (its actor parked before any activity of its own): `<actor>:<epoch the park row was written
  at>`, before `<actor>:<current epoch>`. Example: `back-1:1` stays `back-1:1` after the actor is unparked
  and runs at epoch 2; before, the same activity read `back-1:2`, which is also the id of the actor's next activity;
- an idle actor's waiting acts (an inline child's turn of its own, or a refusal at its door, while it was idle):
  `<actor>:<its newest turn epoch in the ledger + 1>`, before `<actor>:<current epoch + 1>`. The two agree while the
  actor is idle at its last turn's epoch; they differed while it was claimed past it (`front-1:3` became `front-1:2`
  for an actor whose last turn was epoch 1 and whose claim at epoch 2 had no step yet). When the actor wakes at that
  epoch the activity keeps the id; its `started_at` moves to the actor's own first step and its place in the order may
  move (`docs/2026-11-13-design-activity-assembler.md` §4.8).

A page or link holding an old id of those two kinds will not find it once this merges (a one-time change, only where
the epochs differed; no fixture's id changed). Every other id is unchanged.

What the console holds an id in (verified in `web/src`, read only):

- links `?activity=<id>&act=<i>` to the Activity page (`design/console/paths.ts:43`, `routes.activity`), written by the
  Ledger rows' `activity` link (`design/pages/session/LedgerRecord.tsx:57`), a turn's (`LedgerTurn.tsx:112`), an act's
  "A link to this act" and a wait's or a child's links (`ActivityTable.tsx:261`, `:288`, `:308`), read at
  `Activity.tsx:214` and `:244`: URL state, so it survives a reload and is shareable; also `?acts=<id>#<i>,…`
  (`ActivityTable.tsx:67-72`) and `?peek=act:<id>:<i>` (`Activity.tsx:149-152`), URL state the same way. Not in
  localStorage or sessionStorage;
- in memory per page visit: `mergeActivityPages`' `seen`, keyed by id on the rule "an id never moves"
  (`design/data/activity.ts:33-37`; an id that changes draws the activity twice), the React key
  `${r.k}:${r.a.id}:${i}` (`ActivityTable.tsx:98`) and the row key `rowKey(a.id, i)` (`ActivityTable.tsx:176`, read
  back at `Activity.tsx:199`);
- the held-events indicator, `activityNewer` (`Activity.tsx:167-178`), which compares shown and live activities by id
  and counts new acts as the growth of an activity's act list.

The ids are now fit for that rule. The act index is not, yet: an activity's acts do not only grow at the end as the
ledger grows. A model's text read as said at one read becomes the reply's at the next (the said act is gone, the
replied act appended at the end: `flushPending`, `reply`); a judged act is inserted among the acts or appended at the
end and later acts come before it (`judge`). So `&act=<i>`, `?acts=<id>#<i>`, `?peek=act:<id>:<i>`, the row key and
`activityNewer`'s count can name or count another act after a read. Nothing changed there; it is an open question in
`docs/2026-11-13-design-activity-assembler.md` §4.8, with a stable key proposed (the act's first row and its ordinal there, a
judged act by its grade's id).

## 2026-11-14: view/ledger and view/activity may lag a long session, and `as_of` says by how much (`usecase/session_activity_books.go`)

Both views are served from the session's book: its whole ledger, its rows and its activities assembled once per head.
The book is assembled again from scratch on every write, and on a long session that is the cost of a read:
78 ms and 114 MB at 10,000 ledger rows, 1.08 s and 1.17 GB at 100,000, for one read at a head that moved. So a slow
book now has a floor: when its assembly took 10 ms or more, it is not assembled again for max(1 s, 10 times that
assembly), capped at 10 s (`BookFloor.Max`; a clock that stepped or a machine that slept under an assembly measures it
long, and no measurement holds a book longer), so a view is never older than 10 s because of the floor; a read of either view inside that interval is served the book in hand as it was: the same rows,
activities and turns, with the `as_of`, `head` and `steps` of the session read it was assembled from. `as_of` is
then older than the request; it says truly how old the view is. A book whose assembly took under 10 ms (a session of
a few thousand rows or less) is assembled on every new head as before, and every view of it is current. The figures
are constants of the node (`usecase.DefaultBookFloor`), not tunables; a node built by `arbortest` runs with the
floor off (its clock is moved by the test, not by work), and a test opts in with `arbor.WithBookFloor`.

What never lags: the step drawer (`GET /v1/apps/{app}/sessions/{id}/view/ledger/{step}`) is always assembled at the
head, so the drawer of a step just made is there at once; and a book whose session's status moved (a close, an
archive) is assembled at once. Readers at a moving head assemble once: while one assembles, a reader with a book in
hand is served it, and only a reader with none waits.

**After the viewer's own act, the view can be up to ten seconds old.** On a long session, straight after the person
on the page acts (an answer given, a message said), view/ledger and view/activity can still be served the book from
before that act, for up to 10 s; `as_of` says so. So after its own write the page shows its own act as pending, from
the response that write got, and does not wait for the view to carry it. The step drawer never lags.

A forward read (`?after=`) inside the interval returns no rows and a `newer.after` that does not move past the book's
head: read forward again on the next poll or frame, from `newer.after`. Since the forward read now takes its rows from
the book, at a still head it costs what it returns (32 µs at 10,000 rows, 0.3 ms at 100,000, against 23 ms and
225 ms before); at a moved head it costs the assembly.

Until the incremental assembler is built (the P1 row of `docs/tasks.md`), keep the poll for sessions past a few
thousand ledger rows, and read forward at most once a second while following.

## 2026-11-14: view/ledger serves the page that holds a step (`?around_step=`, console ask S16; `usecase/session_ledger.go`)

`GET /v1/apps/{app}/sessions/{id}/view/ledger?around_step=N[&limit=]` is the page of `limit` steps (default 200) that
holds session step N, N near its middle: an ordinary page, cut as a `before_step` page is cut, with no read of its own
beyond the one every page makes. Near the start the page is full from step 1; near the end it is the newest page.
Its edges are whole writes, as every page's are (the ask said whole turns: a turn's steps may fall on two pages, and
`turns[]` carries every turn on the page whole, as on any page).

Both cursors are present where there is something to read: `next.before_step` for the steps before it, as on any page
(absent when the page holds step 1), and `newer: {after, more}` for the steps after it, `after` the end of the page's
last write and `more: true` when steps lie past it. Read on from `newer.after` with `?after=` (the S17 entry below);
that forward read also sends again, whole, any row on this page that a later row resolves (a held call answered past
the page reads `held` here, as on any page, and `done` once read forward). `newer.more` is now set on every older
(`before_step`) page too, which always has steps past it; the newest page has none.

N counts the steps the caller reads, as `before_step` does: the session's steps for a ledger reader who reads it whole,
the steps their read filter reaches for one who does not. N below 1 or past that count is `404 not_found.step`
(the step read's code), so a step a caller may not see is not found, never a hint that it exists. A non-integer or a
negative N is `req.invalid.params`, field `around_step`, and so is `around_step` with `before_step` or `after`.

The served body is `testdata/views/view.ledger.around.operator.json` (`around_step=10&limit=4`: steps 9 to 12,
`next.before_step` 9, `newer` `{after: 30, more: true}`). No line under `web/` changed.

## 2026-11-14: view/ledger reads forward from a ledger position (`?after=`, console ask S17, the Ledger half; `usecase/session_ledger_forward.go`)

`GET /v1/apps/{app}/sessions/{id}/view/ledger?after=<pos>[&limit=]` reads the session's Ledger view forward, so a
page already served stays current without reading it again. `after` is a ledger position, a non-negative integer
(anything else is `req.invalid.params`, field `after`), and it is one cursor or the other: with `before_step` too the
read is `req.invalid.params`, field `after`. Access is the view's own: a ledger reader's, and a caller whose read
filter reaches only some actors gets those rows. The body is the view's own shape, rows in its order (oldest first),
and holds three things:

- every step whose write reaches past `after` (a write is never split: a position inside a write reads it whole);
- every earlier row one of those rows resolves or answers, sent again whole with its fields as they now stand
  (a held call whose result or answer came, a hold answered, a park or failure whose actor took a turn since);
  any other earlier row is as it was served and is not sent;
- `turns[]` for every turn those rows are steps of, whole and current (a running turn's summary as it stands).

The resend rule, exactly as built: an earlier row is sent again when a new entry names one of its calls (a step's
call or result item, an event's or an outbox entry's `call_id`, a held call's note, an answer or timeout message);
and an earlier row with a `held`, `park` or `failed` mark is sent again whenever its actor has any new entry. The
second rule is wider than strictly needed: it may send again a row that did not change, and never misses one that
did. So the page replaces rows by position and must not assume a resent row differs from the one it holds.

Apply it as: append a row whose `pos` the page does not hold; replace a row whose `pos` it holds (a resent row has
the same `pos` and `session_step`); replace each `turns[]` entry by its turn (`agent` and `epoch`). `actors` and
`grades` are as on a page, their steps where this read holds them.

`newer: {after, more}` is always present on a forward read. `newer.after` is where to read from next: the end of the
last write returned when `limit` held writes back, then `more: true`; otherwise the session's head as read, or the
request's own `after` when the head is not past it (nothing new: `rows` and `turns` are empty and `newer.after` is the
`after` sent). `limit` counts steps as on a page (default 200, at most 1000); the oldest `limit` steps come first.
The ordinary pages carry `newer` too: on the newest page `newer.after` is the head as read, so a page can start
following from it; on an older (`before_step`) page it is the end of the page's last write, and reading forward from
it gives the steps after the page; a page that holds nothing older (`before_step=1`) has none.

The cursor is a position in the ledger follow's number space (`GET /v1/apps/{app}/sessions/{id}/ledger?follow=true`,
whose `ledger` frames carry their position as the frame id; an `agent` frame carries none): on a `ledger` or `agent`
frame, read forward from the last `newer.after` the view served, never from a frame's id (a frame says that something
was written; only the view says what it has served, and on a long session the view may lag the frames: the floor's
entry above). Nothing appears below a position
already read: within one session positions become visible in order on every store (`docs/read-write.md` §2, §3.2,
§4.4), held by the invariant `FollowerMissesNothing` of the stores' concurrent stress run
(`domain/coordtest/stress/follow.go`, `TestStressConcurrent` on memory, SQLite and Postgres, two nodes and three
clients).

The cost: the view reads through the node's activity books. A cached book at the session's head reads nothing; one at
an older head reads only the rows past it (`AfterPos` the book's head, never 0); a cold book (a restart, an evicted
session) pays one whole read from position 0 and is kept. A caller whose read filter is not whole is not served from
the books and reads the ledger from 0 on every request, as on a page. A forward read takes its rows from the book,
which built them over the whole ledger when it was assembled (so a resent row's `open` and `result_*` are right however
far its resolving row is), and finds the rows to send again through the book's index. The tests: `TestAForwardReadOfTheLedgerReadsPastTheBooksHead` and
`TestAForwardReadOnAColdBookReadsOnceFromTheStart` (`usecase/session_activity_books_test.go`).

The console reads forward at most once a second while it follows, not on every frame: what a read costs is the
book's assembly when the head moved (the floor's entry above).

The served body is `testdata/views/view.ledger.after.operator.json`: read from the end of the table's `join` write,
the join's row is sent again (`state: "done"`, `result_step`), then the scout's turn and the table's answer, with
`newer`. No line under `web/` changed.

```json
{
  "rows": [
    {"session_step": 18, "pos": 49, "kind": "called", "calls": [{"tool": "join", "state": "done", "result_step": 19}], "…": "…"},
    {"session_step": 19, "pos": 50, "kind": "sent", "…": "…"}
  ],
  "turns": [{"agent": "…", "epoch": 5, "outcome": "handed", "…": "…"}],
  "newer": {"after": 62}
}
```

## 2026-11-14: Activity's activities and acts carry `pos` (console ask S18; `usecase/session_activity.go`, `usecase/session_activity_types.go`)

`GET /v1/apps/{app}/sessions/{id}/view/activity` now carries `pos` on every activity (`activities[].pos`) and every act
(`activities[].acts[].pos`), always present, a number (`int64`, the type of the Ledger view's rows' `pos`). An act's `pos`
is the ledger position of the newest row it is told from: its newest step row, or its own event row when that is newer (a
crash's `turn_crashed`, a park, a refusal at the door). A judgement whose window holds no step of its activity's actor
carries its grade's window end (`grade.to_pos`), the one act with no row of its own. An activity's `pos` is the position
of its newest row, the newest of its acts' and its steps', so an open activity's `pos` moves as it grows and a closed
one's does not. It is the same number space as the Ledger view's rows' `pos` and the ledger follow's `ledger` frame ids:
a page can line an act up with the follow's cursor. It is computed from the rows the view already reads; nothing new is
read. The forward reads of the view (S17, `?after=<pos>`) that will take it are not built yet. `arbor session activity
--json` carries the field; its text is unchanged.

The asks name the session views' routes under `/v1/admin/…`; no such form exists. Every session view is
`/v1/apps/{app}/sessions/{id}/view/…` (overview, topology, ledger, activity, chat, diagnostics, quality).

## 2026-11-14: the commands for the fleet's tunables and the node's identities, as they exist (console asks C1, C2, C4)

Nothing was added or renamed: the asks of `docs/console-asks.md` name `arbor admin config` and `arbor admin identities`,
and neither ever shipped under those names; the commands are `admin tunable` and `admin identity` (the rename of
2026-11-10, built the same day, with the C1 to C4 entry below). A page that names a command quotes these lines:

- List the tunables: `arbor admin tunable list [--json]`
- Set one: `arbor admin tunable set <key> <value> [--json]`
- Unset one: `arbor admin tunable unset <key> [--json]`
- List the identities: `arbor admin identity list [--json]`
- Invite one: `arbor admin identity invite --audience <audience> [--name <name>] [--attr name=value] [--ttl 10m|24h|7d] [--json]`
- Revoke one: `arbor admin identity revoke <subject> --yes [--json]`
- Reissue one: `arbor admin identity reissue <subject> --yes [--ttl 10m] [--json]`

`arbor env login --help` names `arbor admin identity`, and `arbor ingress set --help` names both kinds, `http` and `a2a`
(`catalog.IngressKinds`); `docs/model.md` and `docs/scripting.md` no longer call `http` the one built. None of these is in
the coding agent's permission recipe: they are an operator's.

## 2026-11-13: a case row carries its number and its grades (`number`, `grades`, console ask Q1; `module/quality/view.go`, `module/quality/view_run.go`)

Every case row (`quality.CaseRow`) now carries `number` and `grades`. The rows are on three routes:

- `GET /v1/admin/apps/{app}/view/quality/experiments/{id}/cases`: `items[].number`, `items[].grades`
- `GET /v1/admin/apps/{app}/view/quality/benchmarks/{name}`: `cases[].number`, `cases[].grades`
- `GET /v1/admin/apps/{app}/view/quality/runs/{run}/{case}/{arm}`: `case.number`, `case.grades`

`number` is the case's place among its owner's cases (the experiment's or the benchmark's), counted from 1, oldest
first. It is the same number a replay's `replay.case_number` names on `view/quality/sessions/{id}`: one function
computes both (`caseNumbers`). Deleting a case moves the numbers of the cases after it. It is always present. It is 0
in two places only: on a cell page whose case is gone, and on a probe's cell, since a probe's case belongs to no owner
(the replay's `case_number` is absent there too).

`grades` is the original's grades, the ones the case kept when it was cut (`Case.Grades`). It is always present, and
`[]` for a case with none (a fresh start, or a cut that no eval had graded). Each grade:

- `eval` and `version`: the eval and the version that graded it.
- `value`: the grade, 0 to 1, or `null` when the grade could not be made (as `value` is on every other grade on the wire).
- `passed`: `value` at or above the eval's threshold as it is now, that is, its latest version's threshold
  (`ListEvals`), not the threshold of the version the grade was made under. A grade made under version 1 is judged
  against version 3's threshold once version 3 exists. The session's grades read the threshold the same way.
  `passed` is absent when `value` is `null`, or when the app no longer has the eval.

```json
{
  "id": "00000000-0000-4000-8000-000000000024",
  "number": 1,
  "name": "the flagstone",
  "created_at": "2026-10-04T12:00:15Z",
  "created_by": "ops",
  "session": "fixtures.00000000-0000-4000-8000-000000000001",
  "at": 35,
  "slice": {"from": 36, "to": 42, "fork": 35, "actors": ["fixtures.00000000-0000-4000-8000-000000000006"]},
  "source": {"case": "00000000-0000-4000-8000-000000000021"},
  "feed": "recorded",
  "grades": [{"eval": "looks", "version": 1, "value": 1, "passed": true}]
}
```

The grade's figure is served as `value`, as on every other grade on the wire (`GradeBrief`, `GradeRow`, `CellGrade`,
`SessionGrade`), not as the `scalar` the ask named. The console reads `value` (its mapper already turns `value` into
its own `scalar`), and Q1 closes with that name.

A change in `web/` forced by the gate: `web/src/infra/quality.ts`, so that the shipped mirror test
(`tests/shipped/quality_console_test.go` `TestConsoleQualityTypesMirrorTheModule`, which now pairs `QualityCaseGrade`
with `quality.CaseGrade`) passes. `QualityCaseRow` gains two lines, `number: number;` and `grades: QualityCaseGrade[];`,
and the new `export interface QualityCaseGrade { eval: string; version: number; value: number | null; passed?: boolean; }`
follows it, with a one-line comment. Nothing else in `web/` changed, and `pnpm -C web typecheck` passes.

What the console must honour: treat a missing `passed` as "no verdict", never as a fail. Show a row's number as the case's name in the experiment's Cases
section, the same number a replay's page gives it.

New served bodies under `testdata/views/`. A checks-only eval, `looks` (the whisperer's reply says "heard"), grades the
fixtures session on demand. A benchmark, `hall`, gets a case cut at that grade's slice and a fresh case beside it. An
experiment holds a copy of the first case. All of it is read after every other body, so none of those moved:

- `view.quality.benchmark.operator.json`: `cases[0]` is number 1 with one passing grade, and `cases[1]` is number 2
  with `grades: []`
- `view.quality.experiment.cases.operator.json`: `items[0]` is number 1 within the experiment, with the copied grade
- `ids.json` gains `experiment`

In those two bodies the `prefix` field is zeroed (64 zeros) by the test, and every other field is exactly as served.
The SHA-256 of a case's prefix file changes from run to run, because the archive cut from the same session is not
byte-identical twice, and the fixtures are checked byte for byte.

## 2026-11-13: `views/attention` lists tunable drift and unpriced calls (`kind: tunable_drift`, `kind: unpriced`, console asks E2 and E1; `usecase/attention_kinds.go`)

`GET /v1/admin/views/attention` `items[]` has two new kinds beside webhook, schedule, provider, node and store. They
carry what the console needs to link to the place the thing is fixed, the way the other kinds do (by the record's
keys, not a route): a drift item names its tunable's key (the Settings › Tunables row), an unpriced item its
provider records and models (the Settings › Prices rows) and its window (Spend). Neither names an app unless one app
alone is concerned, so neither shows in `views/apps` `items.outside[]` but an unpriced item of one app.

**`tunable_drift`**: one item per drifting key, as the provider, node and store kinds are one per circuit, code and
store. Drift is what `views/settings` `tunables.rows[].drift` says (one function, `configKey`): a fresh node running
something other than the fleet's value, or with nothing set, the fresh nodes disagreeing. `key` is the tunable;
`value`, `set: true` and `by` are the fleet's put when there is one (absent when the key is left to the nodes);
`nodes` the fresh nodes whose value differs (with nothing set, every node reporting the key); `values` every fresh
node's effective value. `since` is the put's time when set, else when the newest of the reporting nodes started. The
view reads the fleet's values once (`Tunables.All`) and the nodes once, as before.

```json
{"kind": "tunable_drift", "since": "2026-10-04T12:00:15Z", "key": "runtime.lease_ttl", "value": "45s", "set": true,
 "by": "ops", "nodes": ["node-arbortest"], "values": {"node-arbortest": "30s"}}
```

**`unpriced`**: the model calls nothing priced, counted from the metric `arbor.llm.unpriced` through the metrics
component over the last six hours (`UnpricedWindow`, the fleet's metrics' retention), never from the ledger. `since`
is the window's start (now minus six hours), `count` the calls, `last_at` the end of the last five-minute step that
counted one, `models[]` the calls by `provider` (the provider record, `model.provider`) and `model` (as served),
most first; `app` only when one app alone made them.

```json
{"kind": "unpriced", "since": "2026-11-09T06:00:00Z", "last_at": "2026-11-09T11:35:00Z", "count": 5, "app": "care",
 "models": [{"provider": "local", "model": "qwen", "count": 5}]}
```

What the console must honour:

- The unpriced figure is what the nodes counted in the metrics' window, and it may differ from Spend's `unpriced`,
  which is the ledger's over Spend's own window. Say "in the last six hours" (from `since`), and link to Spend and to
  Settings › Prices for the models.
- When the metrics component is unavailable or fails (the fleet's metrics live on Redis, which may be down), the item
  is absent and the rest of the view is served. An absent `unpriced` item does not mean zero; a zero count never
  makes an item either.
- The unpriced count includes the calls of replay and quality sessions: it is the nodes' counter, which counts every
  call a node served.
- When the fleet's tunables cannot be read, the drift items are absent and the rest of the view is served. An absent
  `tunable_drift` item then does not mean no drift.
- A drift item on a boot-only key stays until its nodes restart; say so beside it, as Settings › Tunables does.
- `views/apps` makes the same two reads (the tunables and the metrics), since it calls the same listing for its
  `items.outside[]`.

Fixtures: new `views.attention.drift.operator.json`, the environment's attention after a put of the boot-only
`runtime.lease_ttl` (the node runs its boot value), read last so no other body moved. No fixture carries an
`unpriced` item: the fixtures' pricer prices every call, and pricing one model's calls otherwise would move the spend
figures of every body above; the use case test `TestEnvAttention_Unpriced` covers counted, zero and unavailable.

## 2026-11-13: an app's row counts the sessions that need someone (`needs_me_sessions`, `needs_me.sessions`, console ask E3), and a needs-me item and a costliest session carry the session's labels (`labels`, console ask A1; `usecase/activity.go`, `usecase/env_views.go`, `usecase/env_apps.go`, `usecase/app_spend.go`)

**Behaviour change: a session in `closing` has not ended, so its needs now show on `views/home`, `views/apps` and the
app's `view/overview`, where before only running sessions' needs did; the counts now agree with `view/sessions`.** Both
the lists (`needs_me[]`, `items.sessions[]`) and the counts (`needs_me`, the tally's kinds) include them.

Two numbers now sit on an app's row, and they count different things:

- `needs_me` (`views/home` `apps[].needs_me`) and the kinds of `views/apps` `apps[].needs_me` (`held`, `failed`,
  `parked`) count **items**: a session with two held calls counts two. `webhook` and `schedule` count attention
  items outside any session.
- `needs_me_sessions` (`views/home` `apps[].needs_me_sessions`) and `sessions` (`views/apps`
  `apps[].needs_me.sessions`) count **sessions** with at least one need. This is the number
  `GET /v1/admin/apps/{app}/view/sessions` `counts.needs_me` gives, with one definition behind both
  (`sessionNeeds` in `usecase/activity.go`; a test proves the three agree). Both are integers, always present, 0 when
  nothing waits.

```json
views/home  apps[]:          {"name": "till", "live": 1, "needs_me": 2, "needs_me_sessions": 1, ...}
views/apps  apps[].needs_me: {"held": 2, "failed": 0, "parked": 0, "webhook": 0, "schedule": 0, "sessions": 1}
```

A needs-me item (`SessionNeedIn`) carries `labels`, and so does a costliest session on the app's spend
(`AppSpendTop`). The shape and the filtering are the session list's row's (`view/sessions` `rows[].labels`, one
function, `labelsOf`): every label of the session, `arbor.ingress` among them, sorted by key, an empty list when the
session has none.

- `GET /v1/admin/views/home`: `needs_me[].labels`
- `GET /v1/admin/apps/{app}/view/overview`: `needs_me[].labels`
- `GET /v1/admin/views/apps?app=`: `apps[].items.sessions[].labels`
- `GET /v1/admin/apps/{app}/view/spend`: `top[].labels`. A session whose rows are gone (archived or purged, its spend
  read from the spend record) carries its ingress alone, `[{"key": "arbor.ingress", ...}]`, since the record keeps no
  other label.

```json
"labels": [{"key": "arbor.ingress", "value": "latest"}, {"key": "name", "value": "the coffee"}]
```

What the console must honour: the "N need you" figure on an app's row, which links to the app's sessions filtered by
needs, should read `needs_me_sessions` (`views/home`) or `needs_me.sessions` (`views/apps`), so the figure and the
list it opens agree; keep the item counts for a breakdown by kind. Where a needs-me item or a costliest session names
its session, show its `name` label when it has one, as the session list does, and the id otherwise.

Fixtures: the till's session (the `till` app now declares a `name` label) opens with `name: "the coffee"`, so every
body that names it changed: `view.overview.interrupted.operator.json` and `view.actor.interrupted.operator.json` (the
session's `labels`), `view.app.overview.interrupted.operator.json` (`needs_me[0].labels`, the sheet's `label name`
line, the sessions' rows' labels), `views.apps.interrupted.operator.json` (`apps[0].needs_me.sessions: 1`,
`apps[0].items.sessions[0].labels`), `views.home.interrupted.operator.json` (`apps[].needs_me_sessions`,
`needs_me[0].labels`). New: `view.app.spend.interrupted.operator.json`, the till's `view/spend` with `top[0].labels`.
No fixture has a session with two needs, so in the bodies `needs_me_sessions` equals `needs_me`; the use case test
`TestNeedsMeSessions_TheAppsRowCountsSessionsAsTheListDoes` has the case where they differ.

Not built in this change: console asks E1 (`views/attention` `kind: unpriced`) and E2 (`kind: tunable_drift`); they
are the entry above.

## 2026-11-13: an interrupted call says so on every needs list (`interrupted`, console ask S21; `usecase/activity.go`, `usecase/session_views.go`), and `views/nodes` carries each node's `backlog` and `followers` (`usecase/env_nodes.go`)

A held need (`kind: "held"`) now carries `interrupted: true` when its call was in flight when its node restarted and its
tool's setting is `ask` (`domain.HeldCall.Interrupted`, the field `call_waiting`, the `approval_requested` event and the
calls listing already had). It is a bool, omitted when false, as on the held call. Every list built from a session's
needs carries it, since they share one builder (`needsOf`):

- `GET /v1/apps/{app}/sessions/{id}/view/overview`: `needs_me[].interrupted`
- `GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}`: `needs[].interrupted`
- `GET /v1/admin/apps/{app}/view/overview`: `needs_me[].interrupted`
- `GET /v1/admin/apps/{app}/view/sessions`: `rows[].needs_me[].interrupted`
- `GET /v1/admin/views/home`: `needs_me[].interrupted`
- `GET /v1/admin/views/apps?app=`: `apps[].items.sessions[].interrupted`

The environment's attention items (`views/attention`, `views/apps` `items.outside[]`) are things outside a session
(a webhook, a schedule, a provider's circuit, a node, a store) and never a held call, so they carry nothing new. The
counts (`views/apps` `apps[].needs_me.held`, `views/home` `apps[].needs_me`, a session row's `waiting`) count an
interrupted call as a held one, as before.

```json
{
  "kind": "held",
  "agent": "till.00000000-0000-4000-8000-000000000016",
  "actor": "till",
  "call_id": "call-9-1",
  "tool": "charge",
  "reason": "approval",
  "arguments": {"amount": 12},
  "prompt": "charge was in flight when the node restarted, and whether it took effect is unknown. Run it again? Answer approved to run it again, denied to leave it, or give its result if it already completed.",
  "interrupted": true,
  "requested_at": "2026-10-04T12:00:15Z",
  "expires_at": "2026-10-04T13:00:15Z",
  "may_answer": true,
  "session_step": 4,
  "routes": {"answer": "call.answer"}
}
```

`GET /v1/admin/views/nodes` carries, per node, `nodes[].backlog?` and `nodes[].followers?`, copied from the node's
reflection (`domain.NodeBacklog` and `domain.NodeFollowers`, the shapes `GET /v1/admin/nodes` already serves; see the
2026-11-12 entry on `backlog` and `followers`). Each is absent where the reflection has none: no `backlog` until a sweep
found rows, and again once one finds none; no `followers` on a node whose edge keeps no account. No new read: the view
already reads the reflections.

```json
"backlog": {"swept_at": "2026-11-13T10:00:00Z", "rows": 3, "oldest_at": "2026-11-13T09:59:00Z",
  "sessions": [{"session_id": "s1", "rows": 3, "oldest_at": "2026-11-13T09:59:00Z"}], "sessions_left_out": 0},
"followers": {"outbox": 2, "ledger": 0, "tail": 1}
```

What the console must honour: a held need with `interrupted: true` is the runtime asking whether to run a call again,
not the tool asking for an approval. Wherever a need is listed (the session's Needs me, the actor page, the app's and the
environment's lists) ask the interrupted question with its three answers, as the Chat's held line already does from
`call_waiting`: run it again (`{approved: true}`), leave it (`{approved: false}`), or it already completed
(`{result}`, `null` when the result is not known). Never show Approve and Deny for it. The Nodes page can read `backlog`
and `followers` from `views/nodes` and drop its second request.

New served bodies under `testdata/views/` (a second app, `till`, whose `charge` tool says `interrupted: 'ask'`; the
step that would journal the call's result fails to commit, as a node dying mid-call, and the resume holds it; the
first app's bodies are read before it and did not move):

- `view.overview.interrupted.operator.json`: the session Overview, `needs_me[0].interrupted: true`
- `view.actor.interrupted.operator.json`: the actor page, `needs[0].interrupted: true`
- `view.app.overview.interrupted.operator.json`: the app's Overview, `needs_me[0].interrupted: true`
- `views.apps.interrupted.operator.json`: `views/apps?app=till`, `apps[0].items.sessions[0].interrupted: true`
- `views.home.interrupted.operator.json`: the environment's home, `needs_me[0].interrupted: true`
- `streams.operator.json`: `GET /v1/admin/sessions/{id}/streams` for the till's session, which carries `backlog` per
  stream (`{"rows": 0}`) and `followers` (`[]`); empty, since the harness cannot hold a backlog or an open follow at
  the moment of the read the same way on every run
- `ids.json` gains `till_app`, `till_session` and `till`

No fixture carries `views/nodes` or the node events (`GET /v1/admin/nodes/{id}/events`): a node's body there holds its
process figures (CPU, heap, goroutines) and events whose coalesced counts follow the scheduler, so it would differ on
every run, and the fixtures are checked byte for byte.

## 2026-11-13: `view/sessions` counts its sessions by when they opened (`opened`, console ask A7; `usecase/app_sessions_opened.go`)

`GET /v1/admin/apps/{app}/view/sessions` carries `opened`, the matched sessions counted by the time each was opened (its
`created_at`), for the strip above the list. It covers exactly the sessions `counts` covers: every filter but `state`,
and never the paging (`limit`, `after`), every matched session is in exactly one bucket or in `older`, so the buckets' totals plus `older` equal the total of `counts`, and with `older` 0 each state's buckets sum to `counts[state]`. It is absent
on a read of one session by `id`.

```json
"opened": {
  "from": "2026-11-12T10:00:00Z", "to": "2026-11-13T10:17:30Z", "step_seconds": 1800,
  "buckets": [
    {"at": "2026-11-12T10:00:00Z", "counts": {"running": 0, "idle": 2, "waiting": 0, "parked": 0, "closed": 5, "archived": 0}},
    {"at": "2026-11-12T10:30:00Z", "counts": {"running": 0, "idle": 0, "waiting": 1, "parked": 0, "closed": 0, "archived": 0}}
  ],
  "older": 0,
  "complete_from": "2026-11-10T08:14:00Z"
}
```

- `step_seconds` is the bucket width in seconds (an integer). `from` is the start of the first bucket, `to` the view's `as_of`; buckets are aligned to
  the step in UTC, every one is present (zeros included), and the last (the one holding `as_of`) is partial. `counts`
  has the chips' six states, as the top-level `counts` does (no `needs_me`).
- The named windows (`opened_within`) have fixed steps: `24h` 30m, 48 or 49 buckets; `7d` 4h, 42 or 43; `30d` 24h, 30
  or 31.
- With no `opened_within` the strip starts at the oldest match, never more than 90 days back
  (`usecase.AppSessionsOpenedSpan`), with the smallest step of 1m, 5m, 15m, 30m, 1h, 2h, 4h, 6h, 12h, 24h, 48h that
  makes at most 48 buckets (49 with the partial one). Matches opened before `from` (only past the 90-day cap, or
  before a named window's first bucket) are counted in `older` and in no bucket; `older` is always present. With no
  match and no window: `from` = `to` = `as_of`, `buckets` is `[]`.
- The ask (A7) named nine states (`succeeded`, `failed`, `cancelled` among them); the view's states are the six chips
  its `counts` already has (`running`, `idle`, `waiting`, `parked`, `closed`, `archived`), and `opened` uses the same
  six. A closed session's outcome is the `outcome` filter's, which `opened` follows like any other filter.
- An archived session is counted in the bucket it was opened in, under `archived`; a purged one contributes nothing.

What the console must honour: when `complete_from` is present the view scanned only its newest sessions (`truncated` is
true), and buckets before it are incomplete. Draw them as incomplete, never as a low bar. `complete_from` is absent when
the view is not truncated. The strip charts the whole match, not the rows the list has read.

## 2026-11-13: a repository's credential is refused with `coding.sandbox: none`

Nothing served changes shape. What the console may show:

- **The settings' check** refuses `coding.sandbox: none` together with a repository's `auth`, at
  every settings write (the draft, an override, a replace): `req.invalid` details with code
  `unconfined` on both fields, `coding.repo.<alias>.auth` and `coding.sandbox`, each with a
  message that says why and what to change. A form that splats details onto fields needs
  nothing new.
- **A workspace's refusal** `auth.forbidden.coding_unconfined`, on its open and its push, in a
  workspace's reply like any other refusal.
- The node warning `coding_sandbox_none` has new words (it now says the pair is refused).

## A ledger read has one cursor: `after_step` gone and refused, `step.pos` added (2026-11-13, `httpapi/ledger.go`, `httpapi/views.go`, `httpapi/follows.go`, `usecase/read_ledger.go`, `domain/snapshot.go`, `domain/follow.go`)

The ledger read and its follow (`GET /v1/apps/{app}/sessions/{id}/ledger`, `ledger.read`) have
one cursor, `after`, a position. A page's steps are the steps of its rows: those whose positions
are in (`after`, the page's last position], each the step of its own `step` row, so a step is
sent once and with its row, whatever its commit time (`docs/read-write.md` W8, which lost such a
step for good while steps were paged by commit time). A client keeps the `id` of the last
`ledger` frame (or `next.after`) and asks again with it alone. `web/src` reads none of the
removed fields; nothing there needs to change. `httpapi/views.go` here is the body of the `ledger.read` route (`LedgerView`), not the console's `view/ledger`, which did not change: it still pages by `before_step`, and its rows carried `pos` already.

The order of a follow's frames changed with it. A step's `step` frame is now sent just before
the `ledger` frame of its own row; before, a page's `step` frames came after all its `ledger`
frames. The rule for a reader: a `ledger` frame's `id` is the cursor; every `step` frame at or
below that position was sent before it; after a reconnect one step may be sent a second time
(the one whose row had not come when the connection dropped), and a reader drops it by `pos`.
That is what `pos` on the frame is for. A reader that takes a step from its own row (a `step`
row's `step`) needs neither the frame nor the rule.

| Where | Old | New |
|---|---|---|
| the read's body, `next` | `{"after": 62, "after_step": "2026-10-04T12:00:13Z"}` | `{"after": 62}` |
| the request | `?after=62&after_step=2026-10-04T12:00:13Z` | `?after=62`; a request that names `after_step` at all is refused: 400 `req.invalid.params`, `details: [{"field": "after_step", "code": "unknown", …}]`, its reason saying the ledger read has one cursor, `after` |
| a step, in `steps[]`, in a `step` frame and in a `step` row's `step` | `{"agent_id": …, "epoch": 2, "step": 1, "entries": …}` | the same with `"pos": 8`, the position of the step's own `step` row; a reader drops a `step` frame repeated after a reconnect by it |
| a follow's frame order within a page | every `ledger` frame, then every `step` frame | each `step` frame just before the `ledger` frame of its own row |
| `GET /v1/admin/sessions/{id}/streams`, `followers[]` | a ledger follow's `"after_step": "2026-11-12T09:01:59Z"` beside its `cursor` | gone: `cursor` alone |

The served body `testdata/views/ledger.operator.json` is rewritten with the new shapes.

## A tail heals itself from the durable outbox: `tail_healed`, `tail_gap` now rare, `tail_behind` and `tail_empty` gone (2026-11-13, `usecase/tail.go`, `httpapi/sse.go`, `domain/binding.go`, `domain/fleet.go`)

A tail opened with a `?cursor=` (`roots.tail`, `events.tail`) is now sent every durable entry
after its cursor, exactly once and in order, whatever happened to its stream: what the stream
does not hold past the cursor (trimmed past a slow reader, expired while the client was away,
lost with a single node's restart) the node reads from the durable outbox and sends first
(`docs/read-write.md` §4.4, §10). No change a client must make: the frames are the ones the
stream would have sent, byte for byte, and `@arbor/client`'s follow is unchanged. A tail opened
with no cursor is exactly as before (from now, and what the stream holds). The `gap` frame is
now rare: it is sent only when the store cannot supply the rows a stream entry names as before
it, which happens when the session's rows left the kernel's tables while it was followed
(archived or purged); its shape is unchanged, `{"first": "<stream id>"}`.

Each entry of a root's stream carries a new stream field, `prev`: the position of the stream's
previous row (`"0"` for its first). It is not part of any frame; the operator's streams read
(`sessions.streams`) is unchanged.

The tails' node events, in the main window (`GET /v1/admin/nodes/{id}/events`), never naming
who follows:

| Old | New |
|---|---|
| `tail_gap` (a tail opened below its stream's first entry; the gap frame sent) | `tail_healed` with `cause` `behind`, the entries sent from the store instead |
| `tail_behind` (a connected tail found behind at a look) | `tail_healed` with `cause` `hole`: every hole is found, exactly, and healed |
| `tail_empty` (a tail opened with a cursor on an empty or expired stream) | `tail_healed` with `cause` `empty` |
| (none) | `tail_gap`: the store could not supply; the gap frame was sent |

- `tail_healed`: `session.id`, `agent.id`, `cursor` (where the heal began), `count` (the rows
  read from the store, sent or hidden from the caller: a heal of an up-to-date cursor on an
  expired stream has `count` `"0"`), `cause` (`behind`, `empty` or `hole`). One per heal.
- `tail_gap`: `session.id`, `agent.id`, `cursor` (where the tail stopped), `stream_first` (the
  entry the stream holds after the rows that could not be supplied).

```json
{"kind": "tail_healed", "at": "2026-11-13T09:02:00Z", "session.id": "care.0b6f…", "agent.id": "care.0b6f…-front",
 "cursor": "2-0", "count": "2", "cause": "hole"}
{"kind": "tail_gap", "at": "2026-11-13T09:05:00Z", "session.id": "care.0b6f…", "agent.id": "care.0b6f…-front",
 "cursor": "6-0", "stream_first": "9-0"}
```

`tail_behind` and `tail_empty` are not written any more; a console that names them reads
nothing under those kinds. The section below describes them as they were built on 2026-11-12.

## A call in flight at a crash follows its tool's setting (2026-11-13, `loop/resume.go`)

A tool call that was in flight when its node died now follows its tool's `interrupted` setting
(`replay`, `unknown`, `ask`, `park`; `docs/model.md` §3.1 "Resume"). The defaults need nobody:
a read-only or idempotent tool replays, anything else reads "outcome unknown" and the turn goes
on. What the console must follow:

- **An approval can be an interrupted call.** A held call of reason `approval` may carry
  `interrupted: true`: on `call_waiting`'s payload, on the `approval_requested` ledger event, on
  the agent's `held` list and in `GET /v1/apps/{app}/sessions/{id}/calls` (`heldJSON.interrupted`).
  Its `prompt` says why it waits ("`<tool>` was in flight when the node restarted, and whether it
  took effect is unknown. Run it again? …"). Show it as the approval it is, with that reason, not
  as the tool asking. It takes the same answers as any approval (`{approved, note?}`) and a third:
  `{result}` without `approved` says the call had already completed (`null` when its result is not
  known); its decision event is `call_answered` and `call_settled.settled` is `answered`. Denied or
  timed out, the model reads "outcome unknown". The client package's `WaitingCall` has
  `interrupted?: boolean`.
- **`parked_resume` is rare.** A park of reason `parked_resume` now happens only for a tool whose
  author chose `interrupted: park`; a destructive tool no longer parks by default. Its park error
  reads "tool call `<id>` (`<tool>`)[, …] was in flight when the node restarted, and its tool says
  park: an operator looks, then unparks the actor". After the operator unparks, the next turn
  hands the model "outcome unknown" for that call and goes on: it does not park again.
- **The unknown result is longer.** It still begins "outcome unknown: the runtime restarted while
  this call was in flight", then names the tool and its arguments (cut at 200 bytes), says it may
  or may not have taken effect and to check before calling it again, and ends with a note when a
  person declined, nobody answered, or an operator unparked. A reader that matches it should match
  the beginning.
- **Tool annotations carry `interrupted`.** The manifest's `agents.<a>.tool_annotations.<tool>`
  may hold `interrupted` (a string) beside the booleans, a client tool's included.

## A follower that missed an entry: the reflection's `backlog` and `followers`, `pump_failed` and the tails' events, a session's streams (2026-11-12, `runtime/pump.go`, `httpapi/sse.go`, `httpapi/follows.go`, `usecase/read_session_streams.go`, `domain/fleet.go`, `domain/follow.go`)

The node now says why a follower of a session's stream may have missed an entry
(`docs/read-write.md` §4.3, §4.4, §8). Nothing a follower is sent changes: no frame is added,
removed or reordered.

The reflection (`GET /v1/admin/nodes`) gains two optional fields. `backlog`, absent until a
sweep finds rows and again once one finds none: the outbox rows a stream binding has yet to
append to its stream, as the node's last sweep read them (rows older than the repump age, 60 s
by default, at most 500: `capped` when the read was full), read before the sweep re-pumped
them: when (`swept_at`) and with what bound (`older_than`), the rows, the oldest's creation,
and per session its rows and its oldest, the oldest first, at most 8, the rest counted in
`sessions_left_out`. The backlog is the coordination store's, every session's: on a fleet every
node shows the same rows. `followers`: how many follows the node's edge has open now, by kind.
Session ids and counts only, never a participant or a payload.

```json
{"backlog": {"swept_at": "2026-11-12T09:01:10Z", "older_than": "2026-11-12T09:00:10Z", "rows": 3, "oldest_at": "2026-11-12T08:58:41Z",
             "sessions": [{"session_id": "care.0b6f…", "rows": 2, "oldest_at": "2026-11-12T08:58:41Z"},
                          {"session_id": "care.71aa…", "rows": 1, "oldest_at": "2026-11-12T08:59:02Z"}], "sessions_left_out": 0},
 "followers": {"outbox": 2, "ledger": 1, "tail": 3}}
```

Four node event kinds are new, in the main window (`GET /v1/admin/nodes/{id}/events`):

- `pump_failed`: an append of an outbox row to its stream, or the mark that it was delivered,
  failed on a stream binding; the binding's rows wait for the sweeper. Fields `session.id`,
  `agent.id` (the stream's actor), `position` (the row's), `stage` (`append` or `mark`) and
  `code` (the error's code, never its text). Like ones in a row (one stream, one stage) are one
  event with `count`, `first` and `last`, the fields the first's.
- `tail_gap`: a tail opened with a cursor below its stream's first entry and was sent the gap
  frame: `session.id`, `agent.id`, `cursor`, `stream_first`.
- `tail_behind`: a connected tail's cursor was found behind at a look, below its stream's first
  entry (the stream was trimmed past a slow reader): the entries between are not sent to it.
  Same fields. A tail looks at most once every 5 s, before a read, and reports once each time it
  is found behind; a trim between looks is not seen. The event is true whenever it fires, and
  its absence proves nothing: never show silence as "never behind". Catching every one belongs
  with the decision about what a follower is told, which is the owner's.
- `tail_empty`: a tail opened with a cursor on a stream that holds nothing (absent, or
  expired): `session.id`, `agent.id`, `cursor`.

The tails' events never carry who follows (no subject, participant or audience).

```json
{"kind": "pump_failed", "at": "2026-11-12T09:01:10Z", "session.id": "care.0b6f…", "agent.id": "care.0b6f…-front",
 "position": "41", "stage": "append", "code": "unavailable", "count": "1", "first": "2026-11-12T09:01:10Z", "last": "2026-11-12T09:01:10Z"}
{"kind": "tail_behind", "at": "2026-11-12T09:02:00Z", "session.id": "care.0b6f…", "agent.id": "care.0b6f…-front",
 "cursor": "2-0", "stream_first": "5-0"}
```

A route is new, an operator's (`admin:read`), beside the session's `outbound` read:
`GET /v1/admin/sessions/{id}/streams` (`sessions.streams`), each stream binding's stream beside
its ledger, and the follows of the session open on this node. Per stream: the stream's actor
and binding; the stream as the ephemeral store holds it (`length`, `first` and `last` stream
ids, absent when it holds nothing, `expires_at`, absent with no TTL and when its read failed:
not known); `position`, the binding's
as kept (the highest row appended, or where the binding started); `delivered`, the highest
position appended (`position` when the row there is one of the stream's, else 0); `backlog`,
its rows not yet appended (`rows`, `oldest_at`, `highest`); `ledger_highest`, the highest
position it carries; and `behind`, the stream's last entry below `ledger_highest` (rows not yet
pumped, or a stream that lost what it was given: expired, or the memory ephemeral store's
restart). Per follow: `kind` (`outbox`, `ledger`, `tail`), `actor_id` (a tail's actor, an outbox
follow's `?agent=`), `cursor` as of the frames it last sent (a position, or a tail's stream id
`{pos}-0`; a ledger follow's position is its one cursor, and `after_step` is gone since
2026-11-13, see the newest section above), `poll_ms`,
`opened_at` and `reads`. 503 `unavailable.streams` on a node without the read.

```json
{"session": "care.0b6f…", "at": "2026-11-12T09:02:00Z",
 "streams": [{"actor_id": "care.0b6f…-front", "binding": "care.0b6f…-front:stream",
              "stream": {"length": 12, "first": "3-0", "last": "38-0", "expires_at": "2026-11-12T10:01:58Z"},
              "position": 38, "delivered": 38, "backlog": {"rows": 1, "oldest_at": "2026-11-12T09:01:59Z", "highest": 41},
              "ledger_highest": 41, "behind": true}],
 "followers": [{"kind": "tail", "session_id": "care.0b6f…", "actor_id": "care.0b6f…-front", "cursor": "38-0",
                "opened_at": "2026-11-12T08:55:00Z", "reads": 14},
               {"kind": "ledger", "session_id": "care.0b6f…", "cursor": "40",
                "poll_ms": 250, "opened_at": "2026-11-12T08:57:12Z", "reads": 1120}]}
```

## A SQLite store's queue: the reflection's `store_wait`, the `store_wait` event, `runtime.store_wait` (2026-11-12, `store/sqlite/contention.go`, `store_wait.go`, `runtime/nodeevents.go`, `domain/fleet.go`)

A node on a SQLite coordination store now says how long the store's calls wait for its one
lock and its one connection (`docs/read-write.md` §3.1, §8). Nothing else served changes, and
a node on Postgres or memory says nothing new.

The reflection (`GET /v1/admin/nodes`) gains `store_wait`, absent on a node whose store is not
SQLite: the call holding the store's lock now (`holder`, absent when it is free: the domain
method's name, since when, and `held_ms`, how long it had held when the reflection was read, as
the store measured it by its own clock; show `held_ms`, never the reflection's `seen` less
`since`, since the store's clock need not be the node's), how many calls wait for it now (`waiters`), the methods that
waited longest in all since the store opened (`methods`, at most 8, ordered by the wait for
the lock and the connection together: the count, and for each of the two waits and the work
the sum and the largest one call had), and the pool's waits for the one connection
(`pool_waits`, `pool_wait_ms`), which take in the catalog's and the modules' calls on the
shared handle too. Every duration is in milliseconds by the node's clock.

```json
{"store_wait": {"holder": {"method": "SessionSnapshot", "since": "2026-11-12T09:00:01.2Z", "held_ms": 412.5}, "waiters": 2,
 "methods": [{"method": "CommitStep", "calls": 412, "mutex_wait_ms": 1830.5, "connection_wait_ms": 0, "work_ms": 640.2,
              "max_mutex_wait_ms": 310.4, "max_connection_wait_ms": 0, "max_work_ms": 22.1}],
 "pool_waits": 15, "pool_wait_ms": 51.0}}
```

A node event kind is new, in the main window: `store_wait`, a store call that waited for the
lock at least the node's threshold. Its fields: `method` (the call that waited), `waited` (how
long, as Go prints a duration: `312ms`), `holder` (the call holding the lock when it began to
wait) and `held` (how long that one had held it by then); `holder` and `held` are absent when
the lock was free then. Like ones in a row (one method behind one holder) are one event with
`count`, `first` and `last`, as `notice` and `wake_residents` are, the fields the run's first
call's. The event's `at` is when its call (a run's last) began to wait; the node reads the waits
at its reflect tick, so it arrives up to one interval (2 s) later.

```json
{"kind": "store_wait", "at": "2026-11-12T09:00:01.9Z", "method": "CommitStep", "waited": "312ms",
 "holder": "SessionSnapshot", "held": "40ms", "count": "3", "first": "2026-11-12T09:00:01.3Z", "last": "2026-11-12T09:00:01.9Z"}
```

A tunable is new (`GET /v1/admin/config`): `runtime.store_wait`, a duration, default `250ms`,
live (the node hands it to the store at every reflect tick).

## A process no longer carries `output_ref` (2026-11-12, the workspace engine at v0.3.0)

The workspace engine is now one workspace's and keeps a process's whole output in its own
state, so a process as it is served lost one field: `output_ref` is gone from each entry of
`processes` in `GET /v1/apps/{app}/m/coding/workspaces?session=` (`items[].processes[]`)
and from the workspace actor's projection (`processes`, written from the `coding.process`
facts and the replies' state). An ended process's whole output is read with the process
operation's `output` action (`ws_process {action: "output", id}`, an operator's
`POST …/workspaces/{actor}/ops` with `{kind: "process", action: "output", id}`), not with
`read path="artifact:<ref>"`; a wait on an ended process answers `output_bytes` (the size
kept) in its place. The listing's `processes` are as before for an open or a closed
workspace (a closed one's read from what its engine's state keeps); a pruned workspace lists
none, its state having gone with its tree. Every other field of a workspace and of a process is unchanged
(`id`, `command`, `state`, `exit`, `ports`, `started_at`, `ended_at`, `reason`, `watches`),
and so are a foreground command's `output_ref` and a diff's `diff_ref`. Nothing in `web/src`
reads `output_ref` today.

## The workspace providers are gone (2026-11-12, the workspace protocol retired)

Arbor's HTTP workspace protocol is retired, and with it every remote workspace: a workspace
is always local, its clone on the node. Removed, with no replacement and no alias:

- the routes `GET /v1/admin/workspace-providers`, `GET /v1/admin/workspace-providers/{name}`,
  `PUT /v1/admin/workspace-providers/{name}` and `DELETE /v1/admin/workspace-providers/{name}`
  (route names `workspace_providers.list|get|put|delete`);
- the setting `coding.workspace.provider` (gone from the settings form's tree and
  `settings/schema.json`; `coding.workspace.local` stays);
- the commands `arbor admin workspace-provider list|get|set|rm`, `arbor workspace-server` and
  `arbor workspace-server conformance`.

No console page should offer a workspace provider, its kinds (`docker`, `cloudflare`) or a
remote workspace's provider name. A workspace's row and its card are unchanged otherwise. The
first remote workspace will be a Workspace daemon of `loaapp/workspace` reached over
`workspace/1`; this file will say so when it lands.

## The node event `lease_lost` says why (2026-11-12, `runtime/leases.go`, `domain/fleet.go`)

A node now gives up a resident it can no longer prove it holds, at least LeaseTTL/12 (2.5 s at
the defaults) before its lease's end by its own clock, usually a renewal interval (10 s) before
(`docs/wake-path.md` W20). The node event `lease_lost`
(`GET /v1/admin/nodes/{id}/events`) gains `cause`: `not_kept` (a renewal answered and did not
keep the lease: another node took it) or `lapsed` (the node gave the resident up at the
margin, renewals having failed). A `lapsed` one also carries `judged`, the renewal tick's clock
reading the node judged by (the event's `at` is the cancel, which follows the renewal call), and
`lease_end`, the lease's end by the node's clock. Its other fields are as before (`agent.id`,
`session.id`, `turn.epoch`). Nothing else served changes: the resident reads `phase: lost` until its host
unregisters it, as for any lost lease.

```json
{"kind": "lease_lost", "at": "2026-11-12T09:00:20Z", "agent.id": "a4", "session.id": "s1", "turn.epoch": "2",
 "cause": "lapsed", "judged": "2026-11-12T09:00:20Z", "lease_end": "2026-11-12T09:00:30Z"}
```

## The wake path on the node: a resident's `phase`, `notice` and `wake_residents` (2026-11-12, `runtime/phase.go`, `runtime/nodeevents.go`, `domain/fleet.go`, `activity.go`)

The node now says where each actor it holds is on the wake path (`docs/wake-path.md`).
Nothing is removed and `state` is unchanged (`turn` | `idle` | `held`, by the same rule).

The reflection (`GET /v1/admin/nodes`) gains, on each of `residents[]`, `phase` (always
present) and `until` (the end of its hold by the node's clock, only while it holds), and on
the node `lingering` and `releasing` (agent ids, sorted, omitted when empty):

| `phase` | `docs/wake-path.md` | what the resident is doing |
|---|---|---|
| `waiting_for_previous_host` | W | re-hosted; the previous host of the actor here has not returned |
| `in_turn` | T | a turn is running (or its claim is about to run it) |
| `asking` | A | between turns, asking its wake policy and computing its hold |
| `idle_hold` | I | holding its lease idle, until `until` or a wake |
| `held_by_policy` | Hd | claimed and held because the wake policy declined, until `until` |
| `leaving` | O | giving its lease up, still in the table (also a turn that did not end final, on its way out) |
| `lost` | Lo | the lease is no longer this node's; shown over any other phase |
| node's `lingering` | G | a notice lingers toward a claim; no resident yet |
| node's `releasing` | X | out of the table, its lease not yet given back |

```json
{"agent_id": "a4", "session_id": "s1", "definition_urn": "care:one:2", "epoch": 1,
 "state": "idle", "phase": "idle_hold", "until": "2026-09-13T12:03:00Z"}
{"lingering": ["a2"], "releasing": ["a3"]}
```

Two node event kinds are new. `notice`, a work notice that reached the node, with `outcome`
(`resident`, `linger_started`, `linger_joined`, `deferred_full`) and, for `resident`, `state`
(the resident's phase, in the words above), lives in a window of its own: `GET
/v1/admin/nodes/{id}/events?window=notices` (`window=events`, the default, is today's; an
unknown window is `req.invalid.params`, field `window`; `after`, `next` and `follow` are per
window). `wake_residents` (the node had its residents re-read their inboxes: `cause`
`watch_lost`, `watch_restored` or `asked`; `residents`) is in the events' window. Like events
of either kind in a row are one, with `count`, `first` and `last` (RFC 3339 with
nanoseconds); its `at` is the last's. `web/src/design/data/envViews.ts`'s closed union of
kinds has neither.

```json
{"kind": "notice", "at": "2026-11-12T09:00:03Z", "agent.id": "a1", "session.id": "s1",
 "outcome": "resident", "state": "in_turn", "count": "3",
 "first": "2026-11-12T09:00:01Z", "last": "2026-11-12T09:00:03Z"}
{"kind": "wake_residents", "at": "2026-11-12T09:00:05Z", "cause": "watch_lost",
 "residents": "2", "count": "4", "first": "2026-11-12T09:00:02Z", "last": "2026-11-12T09:00:05Z"}
```

## Two node event kinds: `watch_lost` and `watch_restored` (2026-11-12, `runtime/watch.go`, `domain/fleet.go`)

A node whose watch on the store ends under it (on Postgres, the LISTEN connection dropped)
now reopens it, and says so in its event window (`GET /v1/admin/nodes/{id}/events`): one
`watch_lost` when it ends and one `watch_restored` when it is back, each with `watch`
(`work` or `evict`); `watch_restored` also has `attempts`, the reopens it took. Nothing
else moved. `web/src/design/data/envViews.ts` lists the node event kinds as a closed union
(`kind: 'poll' | … | 'ranger'`) that does not have the two.

```json
{"kind": "watch_lost", "at": "2026-11-12T09:00:00Z", "watch": "work"}
{"kind": "watch_restored", "at": "2026-11-12T09:00:01Z", "watch": "work", "attempts": "1"}
```

## An answer to a parked actor's call says the actor must be unparked first (2026-11-12, `usecase/post_message.go`)

An answer (`POST …/agents/{agent}/calls/{call_id}`, or the `call_answer` client event) to a
call held by an actor parked for a fault is still refused with `conflict.parked` (409), and now
says why the answer waits. Its details gain `{field: "call_id", code: "actor_parked", message:
"the call's actor is parked; it is unparked before the call can be answered", value: <call id>}`,
the one to branch on. For an operator (a ledger reader) the reason is `agent is parked:
<reason>: <error>; unpark it before this call can be answered`, after the detail it already
carried (`{field: "reason", code: <park reason>, message: <error>}`). For a participant the
reason is `agent is unavailable; the call can be answered once it is available again`, the
`actor_parked` detail its only one; the park's reason and error stay hidden. A post that
answers no call the actor holds keeps the old reasons (`agent is unavailable`, or `agent is
parked: <reason>: <error>`) and details. The waiting-calls listing is unchanged: a parked
actor's calls stay listed, since a park passes. An actor parked by a limit or the model being
out of reach takes the answer as before (an unpark lands ahead of it).

## The waiting calls list every call the caller may answer (2026-11-12, `usecase/list_calls.go`, `app.go`)

This answers the console's ask S14. `GET /v1/apps/{app}/sessions/{id}/calls` now lists a held
call to a caller exactly when the node accepts that caller's answer to it (the `call_answer`
client event, `POST …/agents/{agent}/calls/{call_id}`). Before, the listing first required a
post grant on the actor, which an operator who is not a participant of the session does not
hold, so such an operator was listed nothing, although the node takes its answer to any held
call on any actor. Such an operator is now listed every held call of the session's live
actors, the internal ones included: approvals (whoever they are addressed to), client calls
and external work. The row shape is unchanged (`{agent_id, call}`); there are only more rows.

One caller is listed less. An application's backend calling through the API as a service
(the `service` audience) was listed the held calls of an internal actor (one that is not
exposed), but the node refuses its post there, its answer included. Those rows are no longer
listed to it; a service still lists every call of an exposed actor, and Arbor's own
machinery acting in process still lists everything.

So `@arbor/client`'s `session.answer(callId)`, which finds the call's actor through this
listing, now works for an operator who is not a participant. A participant's listing does
not change.

## The fleet's key: `issuer.client_kid` and `fleet_key_unavailable` (2026-11-11, `token_source.go`, `domain/fleet.go`)

A node started with `--identity-client <subject>` beside `--identity-issuer` has a token source
signing as the fleet's principal with the fleet's key (`docs/2026-11-11-design-identity.md` §9.2, §9.3).
Nothing moved; two things are new on the node's reflection (`GET /v1/admin/nodes`) and one on
`/healthz`'s operator view.

The reflection's `issuer` gains an optional `client_kid`, the kid of the fleet's active key as
this node last read it (at boot, and at each token it fetches): absent on a node with no token
source or before the key is read. After an operator makes another key active (`arbor admin
fleet-key set <kid> --active`, run on the machine), a node shows the new kid at its next token
fetch, so two nodes may briefly show different kids.

```json
{"issuer": {"url": "https://id.example.test/t/2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c",
            "keys_fetched_at": "2026-11-11T09:00:00Z",
            "client_kid": "0vUYwtn_H-JkUEJgdDTu2mrOrnWaYG4v-QQyHNDlyUM"}}
```

A new live warning code, `fleet_key_unavailable`, on the reflection's `warnings` and
`/healthz`'s, while the node's token source has no key: its reason names the class (secrets
stored in clear: the node has no root key, raised from boot; or the store unavailable, since
the failed attempt), and it is gone once the key is there.

```json
{"warnings": [{"code": "fleet_key_unavailable", "since": "2026-11-11T09:00:00Z",
               "reason": "the fleet's key is not kept (secrets stored in clear): the node has no root key (--master-key-ref), so its token source (--identity-client) does not start"}]}
```

The fleet-key commands have no route: the console shows the kid and the warning, never the
keys.

## The outside issuer: a sign-in page, the `enterprise` tier, `me.issuer` (2026-11-11, `identity_issuer.go`, `httpapi/identities.go`, `httpapi/me.go`)

A node started with `--identity-issuer <file>` trusts one outside OIDC issuer, whose access
tokens make participants (`docs/2026-11-11-design-identity.md` §4). What the console reads of it:

`GET /v1/capabilities` (public) gains two optional keys in `auth`, and the chain and tiers name
the issuer:

```json
{"auth": {"chain": ["oidc", "jwt"], "tiers": ["enterprise"], "audiences": ["employee", "service"],
          "issuer": "https://id.example.test/t/2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c",
          "sign_in": {"url": "https://id.example.test/t/2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c/login"}}}
```

- `auth.sign_in` answers the console's ask I1 (`docs/console-asks.md`). Present, it is a page a
  person can open to sign in at the deployment's issuer: the console may send the browser
  there (with whatever way back it chooses; the node adds none). Absent, this deployment offers
  no sign-in page, and the console keeps its present words for a refused view on a node that is
  not a development node. The node never redirects to it.
- `auth.issuer` is the issuer's URL, present only on a node that trusts one.
- `oidc` in `auth.chain` is the outside issuer's link; `enterprise` in `auth.tiers` is the tier
  it produces, beside `none`, `local` and `custom`.

`GET /v1/me` for an outside identity gains `issuer` (the URL) and `apps` (the apps its token
names); both are absent for the node's own callers. `name` and `attributes` are already there:

```json
{"subject": "user:95c9b1d2-3e4f-4a5b-8c6d-7e8f9a0b1c2d", "audience": "member",
 "scopes": ["sessions:create", "sessions:read", "sessions:write"], "name": "Ada Lovelace",
 "attributes": {"groups": ["support-leads"]},
 "issuer": "https://id.example.test/t/2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c", "apps": ["helpdesk"]}
```

The node's reflection (`GET /v1/admin/nodes`, each node) gains `issuer` on a node that trusts
one: `{"url": "…", "keys_fetched_at": "2026-11-11T12:00:00Z", "last_failure": "discovery: unreachable",
"last_failure_at": "2026-11-11T12:05:00Z"}` (`keys_fetched_at` absent until a fetch succeeds;
`last_failure`, a bounded class word, and `last_failure_at` only while the last fetch failed;
never a key, a URL, a query, a token or a body). The node's first fetch starts at boot and
does not block it. The warning code `identity_issuer_unreachable` is live, on the reflection's
`warnings` and `/healthz`'s operator view: present from a failed attempt until the next
success, with its own `since` (the failed attempt's time, not the run's start), and absent
while the first fetch is pending, so a healthy node never shows it:
`{"code": "identity_issuer_unreachable", "reason": "… (discovery: unreachable) …", "since": "2026-11-11T12:05:00Z"}`.
Node warnings in general may now be live this way: a live one can appear and disappear
between two reads with no restart. `@arbor/client`'s
`Me` gains `issuer?: string` and `apps?: string[]`, and `Capabilities.auth` gains
`issuer?: string` and `sign_in?: { url: string }`; all optional, so nothing typed in `web/`
breaks.

## `me` gains a name; two refusals by the outside identity (2026-11-11)

`GET /v1/me` gains a top-level `name`, the caller's display name, present when the identity has
one and absent otherwise:

```json
{"subject": "dev-ana", "audience": "customer", "scopes": ["sessions:create", "sessions:read", "sessions:write"],
 "name": "Ana", "attributes": {}, "dev": true}
```

This answers the console's ask I3 (`docs/console-asks.md`): a development token minted with a name
(`POST /v1/dev/tokens {audience, name}`) now carries it, so acting as that participant the chip can
show `me.name` (`Ana`) where it shows the subject (`dev-ana`) today. The ask named
`me.identity.name`; the answer is `me.name` instead, since `identity` stays a managed identity's
directory row. A managed identity has both: `me.name` is its row's name, and `me.identity.name`
is unchanged. A token minted without a name, and the node's operator tokens, have no `name` key.
`@arbor/client`'s `Me` gains `name?: string`. A participant row takes the identity's name at an
open and at a self-join whose request names none, so the participants list
(`GET /v1/apps/{app}/sessions/{id}/participants`) shows it there too; a name the join gives wins.

Two refusals a console may now meet, both `auth.forbidden` (403). Neither is reachable with the
node's own tokens (an identity from an outside issuer makes them: `--identity-issuer`, the
section above), so they need no new affordance, only to read as a refusal and not as a missing record:

- **The app claim**: a token for another app, at any route whose path names `{app}`
  (`/v1/apps/{app}/…`, `/v1/admin/apps/{app}/…`). It is asked before the session is read, so it
  says nothing of whether the session exists.

  ```json
  {"code": "auth.forbidden", "reason": "this token is for app demo, and this is app \"other\"",
   "details": [{"field": "aud", "code": "app_claim", "message": "the token's audience claim: the apps it is for", "value": "demo"}],
   "retryable": false, "trace_id": "…"}
  ```

  `value` is the token's apps, comma separated.
- **An outside identity at an operator route**: every route of class `operators` (`/v1/admin/…`,
  `POST /v1/dev/tokens`, `GET /v1/sessions` without `?mine=true`, the fork, the import, …),
  whatever the identity's scopes. On an admin route under an app the app claim is asked first.

  ```json
  {"code": "auth.forbidden", "reason": "an identity from an outside issuer opens no operator route",
   "details": [{"field": "issuer", "code": "outside_identity", "message": "the caller's identity is from an outside issuer", "value": "https://id.example.test/t/1"}],
   "retryable": false, "trace_id": "…"}
  ```

  `value` is the issuer's URL. `GET /v1/sessions?mine=true` stays open to such a caller, narrowed
  to its token's apps.

## A parked actor says when the model's budget is spent or its endpoint rate limits (2026-11-11, `runtime/turn.go`, `usecase/session_views.go`, `usecase/activity.go`, `usecase/session_activity.go`, `usecase/session_chat.go`, `httpapi/handlers.go`)

A model endpoint's limit now parks an actor with a code and plain words (`docs/model.md` §2.9
"A limit at the edge"). New park reasons: `budget_spent` (no retry wake; the next message
brings it back) and `rate_limited` (a wake after the endpoint's wait, or paused past ten). What
each read carries, all additive:

- The park and outbox `error` events: `code` (`limit.budget` | `limit.rate`), `message` (the
  plain words to show the person, e.g. "This app's model budget is spent: <the provider's
  message>. An operator can raise it, or it resets at 2026-12-01T00:00:00Z."), `details` (the
  provider's `[{field, value}]`: `limit` = `app_budget` | `tenant_budget` | `balance`,
  `resets_at`). A spent-retries park's `message` was there already.
- `view/overview` and the topology: `needs` is `failed` for a budget or paused rate park, as
  for spent retries (a message brings it back); the actor has a new `park` block `{reason,
  code?, message?, details?}` on any parked actor; `retry` is absent for a budget park (none
  was staged or spent). A pending rate-limit wake reads `retry {attempt: <n of the run>, of:
  10, code: "limit.rate", reason: "rate_limited", due_at}`: count it against `of`, not
  `lifetime.retry_wakes`. Needs me items (`SessionNeed`) gain `code`, `message`, `details`.
- `GET /v1/sessions/{id}`'s `parked` gains `code`, `message`, `details`; its `retry` gains
  `code` for a rate-limit wake.
- The Activity view: a budget park's activity is `failed`; its parked act's `failure` is
  `{code: "limit.budget", reason: <the message>, details}` (the act's lead reads "Parked" with
  it); a crash park's failure is unchanged (`code` the park's reason, `reason` its error).
- `view/chat`: an outbox `error` item is now `what: "failed"` with `text` = the message and
  `detail {code: <code, else the park's reason>, reason: <the message>}`, so it shows in the
  root's conversation.

What to show: for `limit.budget`, the message as written and no retry control (an operator
raises the budget, then unparks; the unpark also releases the node's hold); for `limit.rate`
with a wake, a wait with its due time; paused, the message and "send a message to try again".

## The old console's leftovers are gone; the served bodies moved (2026-11-11)

`web/src/features/session/fork/checkShapes.json` and
`web/src/features/apps/configuration/jsonLocate.ts` (read by no console code, only by two Go
tests that proved an agreement with nothing) are deleted with the tests' parts that read them,
and `web/src/features/` is gone. The JSON that was under `web/src/test/fixtures/` is now under
`testdata/views/` (the same bodies, byte for byte; `web_fixtures_test.go` writes them and checks
their drift). Nothing under `web/` reads them today. A mapper test of the console can read them
as its Activity mapper test globs `cli/testdata/activity/*.json`: a path relative to the repo
root (`../testdata/views/*.json` from `web/`). `web/src/test/setup.ts` stays.

## `GET /v1/me` gains the caller's attributes as lists (2026-11-11, `httpapi/me.go`, `domain/admit.go`)

An identity's attribute now carries several values (`domain.Identity.Attributes` is
`map[string][]string`; `docs/2026-11-11-design-identity.md` §5, ID2). `GET /v1/me` gains a top-level
`attributes`: the caller's own attributes, each a list, the values an app's roles admit on.
It is always present, `{}` when the caller has none. `identity` is unchanged: a managed
identity's directory row, its `attributes` the stored strings. So a managed identity has
both, the row's strings and the lists made from them (split on spaces and commas):

```json
{
  "subject": "u_3f2a9c1b7d4e4f60",
  "audience": "customer",
  "scopes": ["sessions:read", "sessions:write"],
  "attributes": {"groups": ["rpg-dm", "players"], "tier": ["gold"]},
  "identity": {"name": "Dana", "attributes": {"groups": "rpg-dm, players", "tier": "gold"}}
}
```

A caller with no directory row (a token from the node's issuer, an operator) has
`"attributes": {}` and no `identity`. A caller from the outside issuer, once it is built
(ID3 to ID5), has `attributes` (`{"groups": [...]}`) and no `identity`. Show a caller's
groups from `attributes`, never by splitting `identity.attributes`; the identities list
(`GET /v1/admin/identities`) and the invite keep their stored strings as before.

A role map's admit value may now hold a space or a comma (`{attrs: {groups: Domain
Users}}`); it is refused only empty, over 256 bytes or holding a control character
(`format` on `role.<role>[i].attrs.<key>`). A settings form that refused a space or a comma
in an admit's value stops refusing it.

`@arbor/client`'s `Me` gains `attributes: Record<string, string[]>`, required. One file of
`web/src` builds a `Me` and would fail the typecheck without the field, so this change made
the one edit CI forces there: `web/src/design/console/identity.ts` (`MOCK_ME`, line 17) gained
`attributes: {}`, and so did the two values typed `Me` that the development mode added since
(`mockMeOf` in the same file; the two `devModeOf` literals in
`web/src/design/console/__tests__/ActAs.test.tsx`), with the console session's agreement.
Nothing else under `web/` was touched.

## A session's routes are under its app (2026-11-11)

The rule: a session is a child of its app, and its routes say so. Every route that names one
session is `/v1/apps/{app}/sessions/{id}/…` (`httpapi.SessionRoutes`), the session read and the
participant's terminate (`GET|DELETE /v1/apps/{app}/sessions/{id}`) among them. The operator's
listing across apps stays `GET /v1/sessions` (it gains `?id=`, the one session of that id whatever
its status, still an operator's route), and the operator's routes on a session stay under
`/v1/admin/sessions/{id}/…` (purge, terminate, clock, archive, outbound, compare). The access
declarations did not change.

| route | was | is |
|---|---|---|
| `sessions.get` | `GET /v1/sessions/{id}` | `GET /v1/apps/{app}/sessions/{id}` |
| `sessions.terminate` | `DELETE /v1/sessions/{id}` | `DELETE /v1/apps/{app}/sessions/{id}` |
| `costs.read` | `GET /v1/sessions/{id}/costs` | `GET /v1/apps/{app}/sessions/{id}/costs` |
| `view.session.overview` | `GET /v1/sessions/{id}/view/overview` | `GET /v1/apps/{app}/sessions/{id}/view/overview` |
| `view.session.topology` | `GET /v1/sessions/{id}/view/topology` | `GET /v1/apps/{app}/sessions/{id}/view/topology` |
| `view.session.actor` | `GET /v1/sessions/{id}/view/topology/actors/{name}` | `GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}` |
| `view.session.ledger` | `GET /v1/sessions/{id}/view/ledger` | `GET /v1/apps/{app}/sessions/{id}/view/ledger` |
| `view.session.step` | `GET /v1/sessions/{id}/view/ledger/{step}` | `GET /v1/apps/{app}/sessions/{id}/view/ledger/{step}` |
| `view.session.activity` | `GET /v1/sessions/{id}/view/activity` | `GET /v1/apps/{app}/sessions/{id}/view/activity` |
| `view.session.chat` | `GET /v1/sessions/{id}/view/chat` | `GET /v1/apps/{app}/sessions/{id}/view/chat` |
| `view.session.diagnostics` | `GET /v1/sessions/{id}/view/diagnostics` | `GET /v1/apps/{app}/sessions/{id}/view/diagnostics` |
| `view.session.trace` | `GET /v1/sessions/{id}/view/diagnostics/turns/{trace_id}` | `GET /v1/apps/{app}/sessions/{id}/view/diagnostics/turns/{trace_id}` |
| `view.session.quality` | `GET /v1/sessions/{id}/view/quality` | `GET /v1/apps/{app}/sessions/{id}/view/quality` |
| `ledger.read` | `GET /v1/sessions/{id}/ledger` | `GET /v1/apps/{app}/sessions/{id}/ledger` |
| `logs.read` | `GET /v1/sessions/{id}/logs` | `GET /v1/apps/{app}/sessions/{id}/logs` |
| `outbox.read` | `GET /v1/sessions/{id}/outbox` | `GET /v1/apps/{app}/sessions/{id}/outbox` |
| `session.fork` | `POST /v1/sessions/{id}/fork` | `POST /v1/apps/{app}/sessions/{id}/fork` |
| `session.replay_next` | `POST /v1/sessions/{id}/replay/next` | `POST /v1/apps/{app}/sessions/{id}/replay/next` |
| `participants.list` | `GET /v1/sessions/{id}/participants` | `GET /v1/apps/{app}/sessions/{id}/participants` |
| `participants.join` | `POST /v1/sessions/{id}/participants` | `POST /v1/apps/{app}/sessions/{id}/participants` |
| `participants.leave` | `DELETE /v1/sessions/{id}/participants/{pid}` | `DELETE /v1/apps/{app}/sessions/{id}/participants/{pid}` |
| `participants.identify` | `POST /v1/sessions/{id}/participants/{pid}/identify` | `POST /v1/apps/{app}/sessions/{id}/participants/{pid}/identify` |
| `messages.post` | `POST /v1/sessions/{id}/agents/{agent}/messages` | `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/messages` |
| `agent.unpark` | `POST /v1/sessions/{id}/agents/{agent}/unpark` | `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/unpark` |
| `agent.inbox` | `POST /v1/sessions/{id}/agents/{agent}/inbox` | `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/inbox` |
| `caps.set` | `PUT /v1/sessions/{id}/caps` | `PUT /v1/apps/{app}/sessions/{id}/caps` |
| `roots.get` | `GET /v1/sessions/{id}/roots/{name}` | `GET /v1/apps/{app}/sessions/{id}/roots/{name}` |
| `roots.post` | `POST /v1/sessions/{id}/roots/{name}/messages` | `POST /v1/apps/{app}/sessions/{id}/roots/{name}/messages` |
| `roots.tail` | `GET /v1/sessions/{id}/roots/{name}/events` | `GET /v1/apps/{app}/sessions/{id}/roots/{name}/events` |
| `call.answer` | `POST /v1/sessions/{id}/agents/{agent}/calls/{call_id}` | `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}` |
| `calls.list` | `GET /v1/sessions/{id}/calls` | `GET /v1/apps/{app}/sessions/{id}/calls` |
| `artifacts.put` | `POST /v1/sessions/{id}/artifacts` | `POST /v1/apps/{app}/sessions/{id}/artifacts` |
| `artifacts.get` | `GET /v1/sessions/{id}/artifacts/{ref}` | `GET /v1/apps/{app}/sessions/{id}/artifacts/{ref}` |
| `exchange.get` | `GET /v1/sessions/{id}/exchanges/{ref}` | `GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}` |
| `exchange.http.get` | `GET /v1/sessions/{id}/http-exchanges/{ref}` | `GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}` |
| `events.tail` | `GET /v1/sessions/{id}/agents/{agent}/events` | `GET /v1/apps/{app}/sessions/{id}/agents/{agent}/events` |

What answers at an old path: nothing. `/v1/sessions/{id}…` is no route, so it is the API's 404
envelope, `not_found.route`. A session named under an app it is not of answers exactly as one
that does not exist: `not_found.session` (404), its reason the same, never 403 and never a hint
that it exists elsewhere, decided once where the caller is resolved (`usecase.Callers.SessionIn`,
before the partition claim), so every session route answers it alike
(`httpapi/session_routes_test.go` walks the table).

The client: a `Session` carries its app (`session.app`, now required); `sessions.open(app)` and
`partitions.send(app, …)` set it from the answer, and `sessions.get(app, id, { token? })` takes it
(it was `get(id, opts)`). Every session call writes the nested path; `connections()` and
`connect()` no longer read the session first to learn its app.

The CLI: a command on a session finds the app in one order: `--app` when given; else the
project's app; else, with an operator's credentials, the app `GET /v1/sessions?id=` names; else
it is refused (`req.invalid`, field `app`, the catalog nouns' words). With the app from the
project or the lookup, a `not_found.session` says there is no such session in that app and that
a session of another app needs `--app`.

What the console must change, on this branch (`go test ./ui/` and the console's own tests fail
until it does): `web/src/infra/client.ts` line 38 (`sessionAs` calls `arbor.sessions.get(id, …)`:
it takes the app first now), and every file below that names an old path, in code or a comment
(path and line):

- `web/src/design/data/api/__tests__/ledger.test.ts`: 167
- `web/src/design/data/api/activity.ts`: 2, 154
- `web/src/design/data/api/actor.ts`: 2
- `web/src/design/data/api/chat.ts`: 2, 110
- `web/src/design/data/api/diagnostics.ts`: 2, 133, 137
- `web/src/design/data/api/journalWire.ts`: 277
- `web/src/design/data/api/ledger.ts`: 2, 356, 363, 381, 416
- `web/src/design/data/api/quality.ts`: 847, 963
- `web/src/design/data/api/qualityWire.ts`: 309
- `web/src/design/data/api/session.ts`: 2
- `web/src/design/data/api/topology.ts`: 2
- `web/src/design/data/api/wire.ts`: 236, 250
- `web/src/design/data/chatViews.ts`: 20
- `web/src/design/data/diagnosticsViews.ts`: 134
- `web/src/design/data/ledger.ts`: 9
- `web/src/design/data/ledgerViews.ts`: 396, 497, 545
- `web/src/design/data/quality.ts`: 8
- `web/src/design/data/topologyViews.ts`: 134
- `web/src/design/data/views.ts`: 293, 294, 295, 296
- `web/src/design/pages/session/__tests__/Diagnostics.test.tsx`: 174
- `web/src/design/pages/session/__tests__/Quality.test.tsx`: 77
- `web/src/design/pages/session/Actor.tsx`: 152, 156
- `web/src/design/pages/session/LedgerExchange.tsx`: 13
- `web/src/design/pages/session/LedgerStep.tsx`: 397
- `web/src/design/pages/session/Overview.tsx`: 417, 462, 623
- `web/src/design/pages/session/SessionHead.tsx`: 207


## The node's mode where `me` refuses: `capabilities.dev` (2026-11-11, the console's ask I2)

Served already, with no change on the wire. `GET /v1/capabilities` is public and reads a token
leniently (a token the node no longer takes is read as none), and on a development node
(`--dev`) its `capabilities` map carries `dev: {scope: "sessions:write", enabled: true}`
(`capabilities.go`, `domain.CapabilityDev`); on any other node the key is absent. It is the
same fact as `me.dev`, and it answers where `GET /v1/me` refuses: a held token of a wiped node,
or a deployment whose `--audience-scopes` takes `sessions:read` from anonymous. So the console
reads the mode as `caps.capabilities.dev?.enabled === true` (`@arbor/client`'s
`capabilities()`), and no top-level `dev` is added beside it: one fact, one spelling.
`TestCapabilitiesFollowTheConfig` (`users_test.go`) holds it, a stale token included. By the
asks file's own rule, I2 is the console's to-do, not an ask.

I1 (a sign-in address on `capabilities.auth`) and I3 (a name on `me` for a minted token) are
built with the identity work (`docs/2026-11-11-design-identity.md`, ID5 and ID3): the address comes from
the node's issuer configuration and the name from `Identity.Name`, neither of which exists yet.

## The error model gains the `limit` category (2026-11-11, `domain/errors.go`, `httpapi/errors.go`)

`limit.budget` (HTTP 402, never retryable) and `limit.rate` (429, retryable) are new codes; any
other `limit.*` is 429; the CLI exits 7. `web/src` keeps no category-to-status table that was
found, so nothing is required; where the console shows an error by its code or status, add a
line for `limit.budget` (the budget is spent: say so, no retry button) and `limit.rate` (try
again later). `@arbor/client` already reads both from the envelope.

## A follow's stream that ends is a cut (2026-11-11, `client/src/follow.ts`)

No stream a console would follow has an end of its own: the outbox follow, a root's tail, the
ledger's follow, the logs' follow and a node's events carry no terminal event, and the node
ends one only when a read fails or it shuts down (the ledger's `session` frame carries
`closed` and `archived`, and the stream stays open after it). An edge or a proxy may end a cut
stream cleanly, with no error (`docs/uplink-protocol.md` §3.4). So the rule for every follow:
any end, clean or with an error, is a cut; reconnect from the cursor (the last id delivered)
with a backoff; start the backoff over only once a stream delivered something (a stream that
answers 200 and ends at once is backed off like a failure, never in a tight loop); stop only
when the operator leaves the page, on a refusal (401, 403, 404: the session purged, the grant
lost), or after a bound of attempts with nothing delivered. A session that closed is shown
from the frames (the ledger's `session` frame, the session row), never inferred from the
stream ending. Nothing on the wire changed.

`@arbor/client` does this now. `session.follow()` reconnects on any end of its stream, with
`after=` (the outbox) or `cursor=` (a root's tail) set to the last delivered position and
`Last-Event-ID` beside it, so nothing is lost or repeated. The wait doubles from
`connect({ reconnect: { minDelayMs } })` (250 ms) to `maxDelayMs` (8 s), and starts over when a
stream delivers an event or the node's `: ping` keep-alive. The iterator ends only when its
`signal` aborts or the loop breaks off (also during a backoff's wait); it throws on a failure
that is not retryable (the envelope's error: `auth.*`, `not_found.session`), or after
`reconnect.attempts` (8) ends in a row with nothing delivered, `client.network` "the stream
ended", `retryable: true`. `connect({ sleep })` replaces the backoff's timer (the client's
tests pass one that records the wait and returns).

The console follows nothing today: the old console's follows (`conversation.ts`,
`useConversationLive.ts`, `useSessionLive.tsx`, `useSessionLogs.ts`, `useNodeEvents.ts` and
the shared reader in `web/src/infra/api.ts`) were deleted with it (main `53ab572e`), and the
new one re-reads its views on a timer. When it follows again (live chat and logs), it uses
`session.follow()`, takes "ended" from the session row and never from the stream ending, and
gives `clientAs` (`web/src/infra/client.ts`) a `sleep` for its tests (the console session,
2026-11-11).


## Destructive commands take `--yes` (2026-11-11, `cli/confirm.go`)

Every CLI command whose effect no other command undoes now runs only with `--yes`. Without it,
on a terminal and without `--json`, it asks one `[y/N]` question on stderr; anywhere else (a pipe,
a script, an agent, `--json`) it refuses at once, before any request: `req.invalid.params`, a
detail on the field `yes`, exit 2. Nothing on the wire changed. Where the console quotes one of
these commands as text to copy (a hint, an empty state, a "run this" line), the quote gains
`--yes`, after the arguments; no other flag moved and there is no alias without it:

| Command | Quoted as |
|---|---|
| `arbor admin identity revoke <subject>` | `arbor admin identity revoke <subject> --yes` |
| `arbor admin identity reissue <subject>` | `arbor admin identity reissue <subject> --yes` |
| `arbor admin partition erase <app> <partition>` | `… erase <app> <partition> --yes` |
| `arbor admin provider rm <name>` | `arbor admin provider rm <name> --yes` |
| `arbor admin recipe rm <name>` | `arbor admin recipe rm <name> --yes` |
| `arbor admin secret rm <scope>/<name>` | `arbor admin secret rm <scope>/<name> --yes` |
| `arbor admin session purge --session <id>` | `arbor admin session purge --session <id> --yes` |
| `arbor admin session terminate --session <id>` | `arbor admin session terminate --session <id> --yes` |
| `arbor admin workspace-provider rm <name>` | `arbor admin workspace-provider rm <name> --yes` |
| `arbor connection revoke <name>` | `arbor connection revoke <name> --yes` |
| `arbor dev clone --from <env>` | `arbor dev clone --from <env> --yes` |
| `arbor dev reset` | `arbor dev reset --yes` |
| `arbor draft discard --env <env>` | `arbor draft discard --env <env> --yes` |
| `arbor ingress rm <ingress>` | `arbor ingress rm <ingress> --yes` |
| `arbor label rm <label> --revision <n>` | `arbor label rm <label> --revision <n> --yes` |
| `arbor quality benchmark case rm <name> <case>...` | `… case rm <name> <case>... --yes` |
| `arbor quality benchmark rm <name>` | `arbor quality benchmark rm <name> --yes` |
| `arbor quality case rm <id>` | `arbor quality case rm <id> --yes` |
| `arbor quality eval rm <name>` | `arbor quality eval rm <name> --yes` |
| `arbor quality experiment rm <id>` | `arbor quality experiment rm <id> --yes` |
| `arbor quality monitor rm <id>` | `arbor quality monitor rm <id> --yes` |
| `arbor quality probe rm <id>` | `arbor quality probe rm <id> --yes` |
| `arbor session terminate --session <id>` | `arbor session terminate --session <id> --yes` |
| `arbor session workspace kill <session> <name> <id>` | `… kill <session> <name> <id> --yes` |

Not destructive, and unchanged: `archive` (an archived session is still read, and imports back),
`admin tunable unset`, `settings replace|override`, `pause`, a run's `cancel`, `candidate drop`
(it has `restore`), `session leave`, `label set`. The `--force` flags (`init`, `admin clone`,
`dev clone`, `dev reset`, `admin session archive|purge`) keep their meaning, overriding a safety
refusal; `purge --force` needs `--yes` as well.

## The Activity view, AV (2026-11-11, `docs/2026-11-10-design-activity.md` §8)

**The route.** `GET /v1/apps/{app}/sessions/{id}/view/activity[?before_activity=&limit=&actor=]`
(`view.session.activity`, the access of `view/ledger`): the session as activities (an actor's busy
period, idle to idle) made of acts, sentences the node writes. Paged by activities, newest last,
`next: {before_activity}`; an activity's `id` (`<actor id>:<epoch>`) never moves. The whole shape is
in `docs/2026-11-08-design-console-views.md` "Session Activity"; the words are `usecase/session_activity_words.go`,
and `arbor session activity` prints the same parts, so the page and the terminal never disagree.

**The shape in one breath.** `people`, `actors` (`kind` agent|actor|workspace|relay, `inline` for a
workspace, told under the acts that asked it and with no activities of its own), `activities[]`
with `causes`, `turns[]` (§7's turn unit), `acts[]`, `quiet[]` (runs of turns that told nothing),
`needs?`, `failure?`, `outcome`. An act is `{kind, lead, rest, steps: [{from, to}], ...typed
fields}`: `lead` and `rest` are clauses `{act, verb, parts, tone?, mechanical?}` in the console's
`Part` runs (`{k, v, id?}`), the verb the console's word (Read, Asked the model, Ran, Asked /
Waiting on, Sent, Started, Replied, Updated its state, Remembered, Bound, Failed, Parked, Was
refused). Note `steps` is a **list of runs**, not one span (a message heard while a call was held
sits between the call's request and its answer). `mechanical` on an act or a clause is "show
mechanics"; a heard act with `cause: true` is one of the activity's causes. An asked act of a
workspace carries `served: {actor, steps, from_step, to_step, failed?}` and `output` (its first three
lines) with `output_more`; a started act names the child's `activity`; a `judged` act carries the
eval, its version, the score, its threshold and `passed`.

**The row's link.** `view/ledger` `rows[].activity?: {id, act?}` and the step read's `row.activity`:
the activity that holds the step and the index of the act that tells it (`act` absent for a quiet
step); a workspace's rows name the asker's activity and the asked act they are folded under.

**The Session asks** (`docs/console-asks.md`, "Session"):

| Ask | Served | Where |
|---|---|---|
| S5 | yes | `rows[].calls[]`: a call whose result a later step recorded reads `done` (or the note's `answered`) with `result_step`; the step read's `calls[].state` likewise |
| S13 | yes | `rows[].consumed[].answers` (a client event's held call; a child's report, the join it answered); `rows[].woke.serves: {call_id, step}` on a workspace's serving turn; `consumed[].speaker.name` (the participant's name, when it gave one). A consumed message's `speaker` is now filled from its message row (it was absent on real nodes) |
| S2 | yes | `rows[].acted_for: [subject]` (always a list) and the step read's `row.acted_for` |
| S3 | yes | the step read's `names: {<agent id>: <name>}` |
| S4 | yes | `roster: [{id, name, kind, parent_id?, instanced}]` on the step read and `view/topology/actors/{name}`, tree order |
| S11 | yes | `view/ledger` `turns: [{agent, actor, activity?, epoch, woke?, outcome, steps, first_step, last_step, started_at, ended_at?, cost_micros}]` for the page's turns, whole wherever they fall |
| S1 | yes | `participants[]` (the overview's shape) on `view/topology` and `view/topology/actors/{name}` |
| S6 | yes | `view/diagnostics` `exchanges[]`: `status` ok\|error, `code?` (an HTTP status or the failure's code), `latency_ms?` (an HTTP call's as recorded; a model call's from its exchange when kept), `method`, `endpoint`, `path` (http), `provider` (model) |

**What `LedgerStory.ts` can now delete.** The whole storytelling: `contextOf` (the calls, `servedBy`,
`answeredBy`), `answerOf`, `heldCallIdOf`, the inference of which consumed message is the answer
and which of the server's turns served a hold, the turn grouping and its "continued" blocks, and
`sentenceOf`'s vocabulary: the Activity page draws `lead` and `rest` as they come and links each
act to the Ledger by its `steps`; the Ledger page links a row to Activity by `row.activity`. What
stays on the console is drawing (icons per `clause.act`, tone, the mechanics filter).

No `web/` file was edited in this wave.

**Since the merge** (2026-11-11, AF, field by field):

- `activities[].follows?: {activity, step}` (new). A timer of the actor's own no longer holds an
  activity open: an actor that re-arms a timer is an activity per firing, not one for ever. The
  activity a timer began has a `timer` cause and `follows` the activity and session step that set
  it; draw it as a link back. `acts[].timers?: [at]` (new) on the act whose step set a timer, and its
  clause "Set a timer for 15:04:05" is no longer `mechanical`.
- `activities[].outcome` `replied` now also covers an activity that replied and is still open only
  because a child owes a report or another actor serves a call it holds (it was `waiting`); such an
  activity carries `activities[].expecting?: [{actor, name}]` (new) and no `ended_at`. `waiting` is
  for an activity that has not replied; `waiting_on_person` is unchanged.
- `activities[].causes[].schedule?` (new): a `schedule` cause's schedule by name. The ledger holds
  it as a new event row, `schedule_fired {schedule, tick, seq}`, outside any step, after the
  firing's post; `view/ledger` shows it as any event row.
- `acts[].batch?: [Cause]`, `acts[].batch_more?` (new) on a `crashed` act: the messages its turn was
  claimed with, as causes. An activity that crashed before any step consumed has its `causes` from
  them (it had none). The `turn_crashed` row's payload gains `batch: [seq]` and `batch_more`.
- The framework's lifecycle in words, with typed fields: a heard `child_event` reads "Heard repo
  closed" with `acts[].event` and `acts[].spent_micros` (new); the child's own side is a "Told front
  it closed" clause; a heard stop carries `acts[].end_reason` (new) and its reason in words; the
  session's outcome at a close is `acts[].outcome?: {status, end_reason?, summary?}` (new) and an
  "Ended" clause, no longer "Posted `outcome`" with its JSON; a checkup wake reads "Looked in on",
  a retry wake "Woke to retry its turn" (`event` checkup|retry). A cause of these kinds carries
  words in `preview`, not JSON. A stop posted in an actor's name from outside is a `service` cause
  (it read as `timer`). A stop an actor sends itself keeps its activity open until its close.
- `activities[].mechanical?` (new): an activity that is only bookkeeping. Hide it behind "show
  mechanics" as the CLI does; it is still served.
- The Activity survey's asks (`docs/console-asks.md` "Session: the Activity view, surveyed",
  V1 to V9; V10 is the main session's):

  | Ask | Served | Where |
  |---|---|---|
  | V5 | yes (defect fixed) | an inline child's turn of its own (a workspace's late close) is an act of its parent's activity in progress, else of the parent's next one, else of a bookkeeping activity with the id the parent's next turn would have; its verb is `Saw`; no act has an empty verb |
  | V2 | yes | `acts[].steps` holds every step that recorded something of the act (its call, its result, its answer, its end; a join also the step its last report landed in), never empty but on `judged`; a step shared by several acts is in each. The row's link names the one that owns it: `rows[].activity.act` is the index of the first act that claimed the step; draw the others as also touching that row |
  | V1 | yes | every model call is a `said` act ("Asked the model"): `model`, `provider`, `tokens_in`, `tokens_cached?`, `tokens_out`, `cost_micros`, `duration_ms?` (the step before to the response's step, absent on a turn's first step), `text?`, `calls: [tool]`, `refs.exchange`; "Asked the model → called ws_read, ws_list" when it wrote no text. Every act carries its own `cost_micros`; an activity's `cost_micros` is their sum |
  | V3 | yes | `people[].subject` (new) and `name` where known; a person in a sentence is a part `{k: "person", v, id: <participant id>}` |
  | V4 | yes | `waited`'s lead names the children as `actor` parts |
  | V6 | yes | `acts[].workspace?: {repo, branch?, base?, head?}` on a workspace's `started` act; lead "Opened the workspace repo on `app` at `<branch>`"; no task |
  | V7 | yes | `set_status` ("Set its status", mechanical at every depth), `remember`, `recall` (": not found"), `forget`, `send`, `close`, `end_session` told by what they did; their JSON result a mechanical "Was told" clause; the step's own clause for the same thing not repeated |
  | V8 | yes | a heard stop: `end_reason` and `limit` ("Was stopped: idle for `15m00s`", "…reached its lifetime of …"); "by front" when an actor sent it |
  | V9 | yes | `activities[].tokens_in`, `tokens_out`, `model_calls`, `tool_calls`, `duration_ms?` |

  The note the survey left (a `remember` then a `recall` of the same key answering `found:
  false`) was the loop: the two were in one model response, whose calls run together, and the
  recall raced the write. A response's recalls now run after its remember and forget calls.
- No shape change: `view/ledger`'s and the step read's `activity` links are now served from the
  activities kept once per session and ledger head, so a long session's Ledger page no longer
  assembles the whole ledger on every request.

**The second survey, V11 to V18** (2026-11-11, A2; `docs/console-asks.md` "Session: the Activity
view, surveyed"; `docs/2026-11-10-design-activity.md` §8):

| Ask | Served | Where |
|---|---|---|
| V11 | yes (defect fixed) | an act's `steps` are runs of consecutive **session** steps, all its actor's: fixer's asked act is `[{5,6},{12,12}]`, the workspace's steps only in `served`. A run never spans another actor's step; the fixture property asserts it on every body |
| V16 | yes (defect fixed) | a `judged` act sits in the activity holding the last step of its window's actor in the window, its `steps` the window's steps of that actor, its `turn` that step's, `at` when the grade was made, placed beside the step it judged last. On `seed-held-calls` the matcher (`actor_ran` front, once) fires on front's boot turn: that grade's window *is* the boot, so the act was right to sit in activity 1; what was wrong was the missing steps, turn and words. `window: {actor, turns, from_step, to_step, whole?}` and the lead says it: "Judged by `asks-before-refund` v1 over its first turn (step 1): `0.00` against `0.70`, failed". A grade of the whole session (no actor) goes on the activity holding its window's last step, "over the whole session (steps 1 to 9)". A judged act is not bookkeeping: an activity holding one is never `mechanical` |
| V14 | yes | `grade: {id, source: {kind, run?, run_kind?, probe?, monitor?}, from_pos, to_pos, at?}` and `refs.grade` (the id). The id is the quality module's grade key (session, version, window start, source); `view/quality/sessions/{id}` now serves `grades[].id`, so the page finds the grade there; `GET …/m/quality/grades?eval=&version=&session=` reads it too |
| V15 | yes | an approval is the call's own act, `asked_person` with `type: approval`: "Waiting on a person to approve refund(…): “reason”" while held (no "Running" act beside it), then "Asked a person to approve refund(…) → “result”" with "Approved by ops after 3m12s" (Denied, Timed out) as its rest. The separate approval act is gone; `tool_calls` counts the call once |
| V18 | yes | `needs.prompt` always: the app's reason (`prompt_by: app`), else the node's words for the declared hold ("refund needs a person's approval before it runs", `prompt_by: node`). `needs.to` always: the addressee the hold recorded, the loop's default applied (the operators where the app declares participants), else `{anyone: true}` (anyone who may post to it). Why `seed-guarded` had neither: `needsApproval: true` gives no reason, and that app declares no participants, so the loop's default addressee is none. The waiting act names them too: "Waiting on an operator to approve …" |
| V17 | yes | a copy is typed, `copy: {kind: heard|outbox|relay, type, from?, from_kind}`, and told in words: "Copied a message from a user to watcher: “…”" (an agent's heard entry), "Copied its `reply` to watcher" (its own outbox entry to a listener), "Copied `text` from ana to coach" (a relay's re-emission); the receiver "Read front's copy of a message from a user: “…”". A copy read is bookkeeping: an activity that only read copies is `mechanical` |
| V12 | yes | `quiet[].lead`: "Took 3 turns that changed nothing" (`state_only`: "… that changed its state alone"); served `mechanical` at first, a slip: never mechanical since AP below |
| V13 | yes | `total: {activities, mechanical}` on the view, the read's count in all (the actor filter's with `actor`) |

Three more, found reading live sessions:

- **An operator's inbox control in words.** A heard `inbox` reads "An operator set front to refuse
  customers: “handed to a person”" (cleared: "… to accept everyone again"), `inbox: {refuse,
  reason?, message?}`; the actor's own change (`ctx.refuse`) a clause "Set its inbox to refuse
  customers: “resolved”" (mechanical beside an operator's write). The door's record of a refusal
  (`inbox_refused`) reads "Counted a message the door refused", mechanical. Every framework message
  kind now has words (a test reads domain's kinds and fails on one without); a cause of such a kind
  carries words, not JSON (a participant's joining read as JSON in `causes[].preview`).
- **A post refused at the door.** The edge refuses it; its only row was the record above, at most
  one pending per actor and naming no one. The door now appends a ledger event per refusal,
  `refused_at_door {participant?, role, reason?, message?, at}` (never the refused text). The view
  tells it as a `refused` act of `type: inbox` with `role` and `reason`: "Refused a message from
  ana at the door: “resolved”", on the actor's activity in progress or the next (the one counting
  the record), whose step it names; an activity of a refusal and its count is `mechanical`.
- **The final reply told once.** A model call whose text is the reply reads "Asked the model →
  replied" and carries no `text`; the `replied` act carries it.

Every field that changed (2026-11-11, A2):

- `acts[].steps`: runs of consecutive session steps (V11); on a judged act the window's steps.
- `acts[].window?`, `acts[].grade?`, `refs.grade?` (new, judged); a judged act's `turn`,
  `session_step` and `at` (the grade's time) are set; it may sit mid-activity.
- `acts[].copy?` (new); a copy's `preview` is the copied text.
- `acts[].inbox?`, `acts[].role?`, `acts[].reason?` (new).
- `asked_person` with `type: approval` now carries the call's `result_preview`, `error`,
  `duration_ms`, `refs.call_id`, `args_preview`; no `called` act follows it.
- `needs.prompt` always set, `needs.prompt_by` (new), `needs.to` always set, its type now `{role?,
  participant?, operators?, anyone?}` (`anyone` new).
- `quiet[].lead` (new). `total` (new) on the view.
- A `said` act whose text is the final reply: no `text`, lead "→ replied".
- `view/ledger` `grades[].id`, `source`, `at` (new); `view/quality/sessions/{id}` `grades[].id`
  (new). A ledger event row `refused_at_door` (new kind).
- The fixtures' bodies: `judged`, `approval-reason`, `wiretap`, `inbox` (new); a workspace's
  commits read as one fixed hash (they were the run's). The console's
  `web/src/design/data/__tests__/activityServed.test.ts` passes on every body as regenerated; no
  `web/` file was edited.

**The third survey's five, AP** (2026-11-11; the words in `usecase/session_activity_words.go`):

1. **A rest clause reads as one sentence.** A timed-out approval's rest was "Timed out nobody
   answered after 1h00m"; it is "Timed out: nobody answered after 1h00m" (its first part is now
   the text ": nobody answered"). An answer whose answerer the ledger does not name no longer
   doubles a space ("Approved after 0ms"). The other rests built from two phrases ("Gave up after
   …: … never reported", "Failed on attempt 2: …", "Ended `succeeded`: …, “…”") were right.
2. **The article follows the sound.** One helper, `usecase.Article`, writes the article before a
   role (and any variable word): "Waiting on an `approver` to approve …" (it was "a `approver`"),
   a participant named by their role ("an approver", a `person` part's `v`), a refusal at the door
   from a role with no participant ("Refused a message from an `employee` at the door"; the role
   is now a `code` part), and the CLI's "an approver may answer" on a need.
3. **A role is named, never made plural.** "An operator set front to refuse the role `customer`:
   “…”" (it was "refuse customers"; more than one: "the roles `customer`, `staff`"), the actor's
   own "Set its inbox to refuse the role `customer`: “…”", and the door's count "Counted a message
   the door refused from the role `customer`" (it was "from one of its customers"). The role is a
   `code` part after the text " to refuse the role " (" from the role "); a cause's `preview` of
   these kinds reads "set it to refuse the role customer: …".
4. **`quiet[].lead` is not mechanical.** A quiet run is the one line that stands in for its
   turns' bookkeeping and is always shown, as `arbor session activity` prints it without
   `--mechanics`: its lead no longer carries `mechanical` (it was `true`). Draw it whatever "show
   mechanics" says. The fixture property asserts it on every body with a quiet run (`crash-retry`,
   `parked`).
5. **A denied approval and a timed-out one, served.** Two new bodies under `cli/testdata/activity`
   with their plain and `--mechanics` goldens: `approval-denied` (an operator, `ops`, denies with
   the note "refunds over $100 go to billing": "Asked a person to approve refund → failed: “denied
   by the operator: refunds over $100 go to billing”", rest "Denied by ops after 0ms", `warn`; the
   note reaches the act as the call's `error`, the refusal the model was handed) and
   `approval-timed-out` (nobody answers, the clock reaches the hour: rest "Timed out: nobody
   answered after 1h00m", `warn`, `waited_ms` 3600000). Each carries `total`, steps on every act,
   `answer`, `waited_ms` and no `needs` (an answered approval needs no one; `approval-waiting` and
   `approval-reason` carry a need's `prompt` and `to`).

Bodies regenerated: `inbox` (item 3), `crash-retry` and `parked` (item 4); their goldens
`inbox.txt` and `inbox.mechanics.txt` changed (the CLI already printed quiet runs, so the
`crash-retry` and `parked` goldens did not). New: `approval-denied` and `approval-timed-out`
(`.json`, `.txt`, `.mechanics.txt`). `activityServed.test.ts` passes on every body; no `web/` file
was edited.

**The console's question: an actor set to refuse customers read a customer's message, and no
"Refused … at the door" act appeared.** That is expected. An operator's inbox control is a message
the actor's next step applies (`inbox`, taken at the step's start), and the door refuses only from
the actor's committed state, so a customer's post that arrived before that step committed was
admitted and is consumed by the same step that applied the control (or merged into the turn
already running), read like any message; and a session recorded before `refused_at_door` existed
(added 2026-11-11) has no such event to tell, so its refusals show only as the door's count.

## The command tree follows the model (2026-11-10): every command that moved

The CLI's commands were renamed to follow the model's nouns, with five record verbs (list, get, set, add, rm); `docs/2026-11-10-proposal-cli-rename.md` holds the rules and the reasons. No route and no field moved, and no alias is kept, so every command the console hands over as text must use the new name. `web/src` quotes commands in about nineteen files; they are the console session's to follow, and this section is the table to follow them by.

**The catalog**

| Before | After |
|---|---|
| `arbor release --label <l> --revision <n>` | `arbor label set <label> --revision <n>` |
| `arbor admin label set --app <a> --label <l> --revision <n>` | `arbor label set <label> --revision <n> [--app <a>]` |
| `arbor admin label list --app <a>` | `arbor label list [--app <a>]` |
| `arbor admin label rm --app <a> --label <l> --revision <n>` | `arbor label rm <label> --revision <n> [--app <a>]` |
| `arbor release --ingress <name> (--revision \| --label \| --split) [--kind] [--outbound] [--public\|--private] [--note]` | `arbor ingress set <name> …` (the same flags) |
| `arbor admin ingress list\|get\|log --app <a>` | `arbor ingress list\|get\|log [--app <a>]` |
| `arbor admin ingress rm --app <a> <name>` | `arbor ingress rm <name> [--app <a>]` |
| `arbor admin releases <app>` | `arbor release list [--app <a>]` |
| `arbor release capabilities\|tree\|diff <version>` | unchanged (`release` is now only the noun; it has no flags of its own) |
| `arbor admin sheet <app> [--release <v>] [--draft]` | `arbor release sheet [<version>] [--draft] [--app <a>]` |
| `arbor admin revision show <app> <n>` | `arbor revision get <n> [--app <a>]` |
| `arbor deploy --bundle <version> --from <env>` | `arbor deploy --release <version> --from <env>` |

`label set` has no default label: the label is its argument (`arbor label set latest
--revision 31` is a rollback).

**Sessions**

| Before | After |
|---|---|
| `arbor session create` | `arbor session open` |
| `arbor session show` | `arbor session get` |
| `arbor admin sessions` | `arbor session list` |
| `arbor admin terminate --session <id>` | `arbor session terminate --session <id>` |
| `arbor admin forest --session <id>` | `arbor admin session get --session <id>` |
| `arbor admin watch --session <id>` | `arbor admin session watch --session <id>` |
| `arbor admin unpark --session <id> --agent <id>` | `arbor admin session unpark --session <id> --agent <id>` |
| `arbor session inbox` | `arbor admin session inbox` |
| `arbor session outbound` | `arbor admin session outbound` |
| `arbor session workspaces <session>` | `arbor session workspace list <session>` |
| `arbor session workspace <session> <name> status\|log\|diff\|checkout\|push\|processes\|kill …` | `arbor session workspace status\|log\|diff\|checkout\|push\|processes\|kill <session> <name> …` (the operation is the command) |
| `arbor session calls` | `arbor session call list` |
| `arbor session answer` | `arbor session call answer` |
| `arbor session artifacts put <file>` | `arbor session artifact add <file>` |

Unchanged: `session send|follow|chat|outbox|join|leave|identify|fork|replay|compare|import|
archive`, `session root open`, `admin session terminate|archive|purge`, `admin session
clock advance`.

**Quality**

| Before | After |
|---|---|
| `quality eval put <name>` | `quality eval set <name>` (a merge) |
| `quality benchmark add <name>` | `quality benchmark set <name>` (a merge) |
| `quality monitor add <id>`, `quality monitor set <id>` | `quality monitor set <id>` (one command, a merge; creates it when absent) |
| `quality monitor on\|off <id>` | `quality monitor resume\|pause <id>` |
| `quality experiment new` | `quality experiment add` |
| `quality probe new` | `quality probe add` |
| `quality experiment show <id>` (the view) | `quality experiment report <id>` (`get` stays the record) |
| `quality benchmark add-case\|remove-case\|cases\|mark` | `quality benchmark case add\|rm\|list\|mark` |
| `quality experiment cases`, `quality experiment hold` | `quality experiment case list`, `quality experiment case hold` |

Unchanged: everything else under `quality`, the plural leaves `runs` and `grades` among
them.

**The environment's records and the rest**

| Before | After |
|---|---|
| `admin provider put` | `admin provider set` |
| `admin recipe put\|delete` | `admin recipe set\|rm` |
| `admin secret put\|delete` | `admin secret set\|rm` |
| `admin workspace-provider put\|delete` | `admin workspace-provider set\|rm` |
| `admin price put <sheet.yaml>` | `admin price set <sheet.yaml>` |
| `admin tunables list\|set\|unset` | `admin tunable list\|set\|unset` |
| `admin identities list\|invite\|revoke\|reissue` | `admin identity list\|invite\|revoke\|reissue` |
| `admin app get <app> [--kind]` | `arbor settings get --kind <kind> [--app <a>]` |
| `admin app put <file> [--kind overrides\|environment]` | `arbor settings replace <file> [--kind overrides\|environment] [--app <a>]` |
| `schedules list\|pause\|resume` | `schedule list\|pause\|resume` |
| `connections list\|authorize\|revoke` | `connection list\|authorize\|revoke` |
| `env add` | `env set` |
| `docs show <path>` | `docs get <path>` |

Unchanged: `metrics list|series` (series is the metrics component's own word), `trace
agent|id|session`, `stats`, `settings get|set|override|schema|tree|drift`, `draft
get|review|publish|discard`, `dev watch|reset|token|clone`, `env list|login|token`, `npm
setup`, `init`, `build`, `pull`, `run`, `serve`, `node`, `workspace-server`, `soak`,
`seed`, `admin migrate|bootstrap|token|clone`, `admin partition erase`, `admin provider
list|get|rm|refresh`, `admin recipe list|get|register`, `admin secret list|rotate`,
`admin price get`, `admin workspace-provider list|get`.

## A step withdraws its pending messages (2026-11-10, WD)

What the console reads that changed (no console work was done; `web/` holds only the fixture
the gate regenerated):

- **The session ledger** (`GET /v1/apps/{app}/sessions/{id}/ledger`, `LedgerView`): a new entry kind,
  `withdrawn`, at the withdrawing commit's position, after that step's `step` row and before
  its sends. Its `seq` is the withdrawn message's (its `message` row stays where it was, at its
  own position), `kind`, `from_agent` and `to_agent` are the message's (the actor itself, both),
  `payload` the message's, `at` when it was withdrawn, `epoch` the withdrawing claim's. A
  `processed` row and a `withdrawn` row never name the same seq: the first is a consumption,
  the second a message nobody received. Draw it as the timer taken back (the marble's message
  ends without a delivery), never as a consumption.
- **An actor's own ledger** (the index, `ActorLedger`): a fourth entry kind, `withdrawn`
  (`domain.ActorWithdrawn`), ordered received, recorded, withdrawn, sent within one step.
- **The ledger view** (`view/ledger`, `LedgerRow`): `withdrawn: [{kind, seq, pos, from_step?,
  preview?}]` on the step that withdrew (always present, `[]` when it withdrew none);
  `from_step` the session step that sent the message when the page holds it. A step's drawer
  shows it beside `sent`.
- **An actor's inbox** (the actor read's `inbox`): a withdrawn message is not waiting.
- **The state an agent shows**: the held record's calls carry `wake` (their timeout's message
  id) and the join `wake` (its deadline's); an actor's and an agent's state may carry
  `arbor.timers`, the ids of the timers it set itself through `ctx.send` and `ctx.wake` that
  are pending. None of these needs drawing.
- **The empty steps are gone**: an answered call's timeout, an answered approval's, a met
  join's deadline no longer come due, so the "stale timer" turns the console might have
  collapsed never appear (the activity's `quiet` kinds lose `stale_timer`).
## CLI asks of 2026-11-10, C1 to C4

The four CLI rows of the console's asks (`docs/console-asks.md`, "CLI"), all built. No route
and no field moved: each command calls routes that were already served, so there is nothing
for a mapper to follow. What the console can now do is hand these commands over where a page
could only name a route.

| Ask | Command to hand over | What it calls and prints | Differs from the ask, and why |
|---|---|---|---|
| C1 | `arbor admin tunable list [--json]`, `arbor admin tunable set <key> <value> [--json]`, `arbor admin tunable unset <key> [--json]` | `GET /v1/admin/config`, `PUT /v1/admin/config/{key}` with `{"value"}`, `DELETE /v1/admin/config/{key}`. `--json` is the route's body (the list's `{writable, keys}`; a write's key row). Without it, a line per key: `runtime.stall_timeout  3m0s  (set by ops)`, or the default with `(default)`, then `a node reads it at boot` on a key that is not live and `nodes: <id>=<value>` for each node running something else | **`admin tunable`, not `admin config`** (the owner's call, 2026-11-10): the model calls an app's keys its configuration and the fleet's knobs tunables, and the command says which it is; the routes keep their path. The node's refusals come through with their codes: `not_found.tunable`, `req.invalid` (field `value`), `conflict.read_only` on a node booted `--tunables static` |
| C2 | `arbor admin identity list [--json]`, `arbor admin identity invite --audience <audience> [--name <name>] [--attr name=value]... [--ttl 10m\|24h\|7d] [--json]`, `arbor admin identity revoke <subject> [--json]`, `arbor admin identity reissue <subject> [--ttl …] [--json]` | `GET /v1/admin/identities`, `POST /v1/admin/identities/invites`, `POST …/{subject}/revoke`, `POST …/{subject}/reissue`; `--json` is each route's body. Without it: the list is `<subject>  <audience>  pending\|active\|revoked  <name>` (pending while `invite_expires_at` is present, so a reissued identity reads pending, not revoked); an invite or a reissue prints who it is for, when it lapses, the join URL and the code; a revoke prints `revoked <subject>` | `invite` needs `--audience` (the route refuses an invite without one). A node whose `--auth` chain has no `users` answers `unavailable.users`. `arbor env login --help` already named this command; it now exists |
| C3 | `arbor ingress rm <ingress> [--app <app>] [--note <text>] [--json]` | The draft, as `arbor ingress set` writes one: `PUT /v1/admin/apps/{app}/draft` whose `ingresses` hold the name as `null`, then `POST …/draft/publish`. Prints `removed ingress <name> of <app>`; `--json` prints `{"app", "ingress", "removed": true}` (the routes answer no body of the removal) | **Its own command, not `arbor ingress set <name> --remove`**, and `rm` as every other removal of a record is spelled. A removal is a write with a different blast radius from a move, and the CLI's rule is that such a write is a command, never a flag (`docs/2026-10-25-design-agent-cli.md`); it also sits beside `ingress list\|get\|log`, takes `--app`, and so runs outside a project directory (inside one, `--env` picks the node). Refused: `conflict.draft_pending` while the app has a draft (it never publishes somebody's staged changes), `not_found.ingress` for a name the app has none of, `req.invalid` for `latest` |
| C4 | `arbor ingress set --help` | Help text only: `--kind` reads `http (the default for a new ingress) or a2a`, the long help says a2a is for an app that declares an A2A composition and that any other app is refused, the usage line reads `[--kind http\|a2a]`. `arbor ingress list --help` says `http or a2a` too | As asked. A test holds the help to `catalog.IngressKinds()`, so a third kind fails it until the help names it |

**Contract changes:** none. **Edits under `web/`:** none.

## Asks of 2026-11-10, K1

The console's asks (`docs/console-asks.md` on its branch, as of ee908191) that the owner
handed over first, answered in the order he gave them. Every field is additive and optional
unless its row says otherwise.

| Ask | Route | Field and exact shape | Differs from the ask, and why |
|---|---|---|---|
| S7 | `view/ledger` (and the step read's `row`) | `consumed[].preview?`, `sent[].preview?` (a message's `text`, else a string's own text, else the payload as compact JSON); `calls[].args_preview?`, `calls[].result_preview?` (the result when this page holds it: on the row, or on a later row of the same actor), `calls[].error?` (instead of `result_preview` when the result is a failure, `{"error": …}` and nothing else), `calls[].duration_ms?`; `model?: {provider?, model, text_preview?, tool_calls: [name], tokens_in, tokens_out}` on a step with a model call. Every preview at most 160 characters (`usecase.PreviewMax`), whitespace folded, cut at a character and ending `…` when cut | A spawn's `sent[]` row has no preview: its payload is the child's id, the row's `to_agent`. `provider` is the provider record the step read names, else the API that served it. `tokens_in` is the prompt with its cache reads and writes, `tokens_out` the completion. `duration_ms` is new on the call's result item (`domain.ItemMeta.DurationMS`, the loop's clock, retries and their waits included): absent on a call recorded before, an answer in a handler's place, or a call that took no time on that clock. A preview is cut from exactly what the step read shows the same caller: one payload function (`usecase.shownPayload`, which the step read now uses too: an outbox row through `Caller.OutboxPayload`), the same arguments and results; a row whose actor the caller's read filter does not reach whole carries none (the journal is a ledger reader's, so today that is every row or the refusal). Secrets: a resolved credential never reaches the ledger (arbor:http scrubs it from what it records and returns), so no preview carries one; `TestALedgerPreviewNeverCarriesASecret` proves it on a server that echoes the credential. |
| S9 | `view/ledger` (and the step read's `row`) | `rows[].results: [{call_id, tool, preview?, error?, duration_ms?}]`: the step's own `function_call_result` items, whichever row made the call; `preview`, `error` and `duration_ms` as S7's call fields. An empty list, never null | As asked. S5 (a call answered later reads `held`) is not in this wave; with `results` the page finds the answering row without inferring it |
| S10 | `view/ledger` (and the step read's `row`) | `rows[].woke?: {kind: message\|answer\|timer\|boot\|stop, call_id?, tool?, from_agent?}` on a turn's first step (the kernel's step 1 of an epoch), read off the messages it consumed: `boot`, a `terminate` (`stop`), a held call's answer (`answer`: the `client_event` `call_answer` or approval, its `call_id`, and `tool` when the page holds the call's row), a `wake` (`timer`; a held call's timeout with its `call_id`), else the first message (`message`, `from_agent` its sender, absent for the outside). Absent on every later step and on a first step that consumed nothing. `rows[].marks[].served_by?` on a held mark: the actor the hold names as its correlation when it is one of the session's (a `ws_` call's workspace) | A child's report that answers a join reads `message` with the child as `from_agent`: no row names the join's call. `served_by` is the hold's correlation only, never inferred from the step's sends, so a hold that names no actor (a client tool, an approval, an external job's reference) has none |
| S12 | `view/ledger`, `view/chat` | `?before_step=&limit=`: `limit` counts steps (default 200, at most 1000), `before_step` the session step the page ends before (absent or 0: the newest); `next: {before_step}`, the page's first step, absent on the page that holds step 1 (which carries the session's opening). A page is whole writes: from the write after the one holding the step before its first to the write holding its last (the newest page to the head), so a message from outside sits with the step that consumed it. **Removed, no alias:** the `before` query parameter and `next.before`; a request's `before` is ignored. The console's mapper is the console session's to follow: `web/src/design/data/api/journalWire.ts` (`LedgerNextWire.before`) and `ledger.ts` (`cursorOf`, `ledgerPath`) still send and read `before` | The page reads the session's ledger from its start, counting steps (as the step read does): a node's positions are one sequence across its sessions, so no window of positions says how many steps it holds. A page of `limit=1000` on a long session costs a read per thousand rows before it; the step read already paid that |
| S8 | `view/ledger` (and the step read's `row`; the step read's `notes[]` carry the note whole) | `rows[].summary?`: the step's `arbor.summary` note's text (`domain.NoteSummary`, body `{text}`, at most 120 characters, cut), written by the behavior through `ctx.summary(text)` (an actor's receive, an agent's hooks and tools; `docs/scripting.md`), one a step: the commit keeps the last written (`domain.OneSummary`, beside the state's, the bindings' and the labels' notes); no field on `domain.Step`. `rows[].notes` lists `arbor.summary` among the types. The shipped behaviors write theirs: the workspace from its facts (`ran go test ./...: exit 1`, `edited slug/slug.go (+3 −1)`, `patched 2 files (+4 −2)`, `pushed arbor/s1/repo to app`, `committed abcdef0: fix the slug`, `<op> refused: <code>`; the coding module's diff facts gained `added` and `removed`, counted on the whole diff), the relay (`relayed <kind> to everyone \| nobody \| role <r>, participant <p>`), the A2A task at each move (`task working → completed`) | The agent loop writes none of its own this wave: the row's `model.text_preview` (S7) says what the model said. A tool's summary lands on the checkpoint that journals its result, a hook's on the step its effects commit with. Under the read filter as S7's previews |
| A3 | the app's `view/overview`, `views/apps` | `head.summary?` and `apps[].summary?`: the bundle's declared `summary` (new, optional: `bundle({ summary })`, `domain.Manifest.Summary`, one line of plain text of at most 160 characters; the SDK and the publish refuse more or a line break), else the About's first sentence with its Markdown stripped (`usecase.AppSummaryOf`: no heading, quote or list mark, emphasis or code marks; a link or an image its text), cut at 160 characters. **Removed, no alias:** `views/apps` `apps[].sheet_line` (`web/src/design/data/api/envWire.ts` and `env.ts` read it: the console's to move to `summary`) | The overview's `sheet.line` (the About's first line, the sheet's own) stays: it is the sheet's, not the app's summary |
| A4 | the app's `view/overview` | `sheet.actors: [{name, kind, place, description?}]`, the capability sheet's actors in its order (roots first): `description` the definition's declared `describe` (its `summary`, else its `description`'s first sentence), absent where none is declared. The sheet itself (`GET …/sheet`, its Markdown) gains the same `description` cell on each actor's row | The ask names `actors[]` on "the overview's sheet", which carried only `line` and `markdown`: the rows are new on it, with the kind and place the sheet already wrote |
| A5 | the app's `view/deployments` | `ingresses[].entrances.roots[].roles: [{role, admits: [admit]}]` (the shape of the page's `roles[]`): per exposed root, the roles its gate takes (its `participants`, else the principal role) in the manifest of the revision the ingress resolves to now, each with whom that revision's role map admits (its settings, else the defaults it ran on); an empty list where that revision has no such root | The roots sit under `entrances` (where the view already listed them), not on the ingress. A split resolves to its heaviest route's revision (the first of equal weights); the roots listed stay the latest release's, as before |
| A6, E4 | the app's `view/deployments`, `views/settings`, `GET /v1/admin/recipes` | one value, the node's `--public-url` (`ARBOR_PUBLIC_URL`, `Config.PublicURL`) without its trailing slash: `view/deployments` `origin?`, `views/settings` `source.public_url?`, the recipes listing's `callback_url?` (the origin and `/v1/connections/callback`, what a provider registers). Each absent when the flag is unset (the edge then uses the request's own scheme and host) | As asked |

**Not built:** nothing of the nine. The other asks (S1 to S6, S11, E1 to E3, E5, A1, A2, Q1 to
Q3, C1 to C4) were not in this hand-over.

**Contract changes** (no alias kept, per the rule): `view/ledger` and `view/chat` page by steps
(`before` and `next.before` gone); `views/apps` `apps[].sheet_line` gone (its `summary` instead);
`view/deployments` `entrances.roots[]` gained `roles` (additive); a call's result item gained
`arbor.duration_ms` and the coding module's diff facts `added` and `removed` (additive, so a
recorded ledger reads the same); the manifest gained `summary` (optional).

**Edits under `web/`** the gate forced: `web/src/test/fixtures/apps.operator.json` (the build hash the
SDK's change moved, `ARBOR_WRITE_FIXTURES=1`). The console's mappers to follow: the ledger and chat
cursor (`journalWire.ts`, `ledger.ts`) and `sheet_line` (`envWire.ts`, `env.ts`).

## A session's clock (2026-11-10, sc; replaces rt's "A replay's timers")

A session has a clock that can be advanced (`Sessions.AdvanceClock`, `docs/model.md` §2.11
"The session's clock"), and a replay spends its origin's time between inputs on the fork's
clock (§2.12): no fork timer is matched to an origin's any more. What changed for the
console, all optional fields:

- **The replay** (`POST /v1/apps/{app}/sessions/{id}/replay/next`): rt's `timer` and `due` are gone,
  renamed into `advanced_ms` (how far the replay has advanced the fork's clock) and `timers`
  (how many of the fork's messages that made due); `diverged` is gone, with nothing in its
  place (there is no correspondence, so nothing diverges). A replay's page could say "the
  fork's clock advanced 1h, 1 timer fired".
- **A quality cell** (a run's replays, a probe's `replay`, a cell's view): `diverged` is gone
  from the replay and from each of its `repeats[]`; both carry `advanced_ms` and `timers`
  instead (`web/src/infra/quality.ts` has them, forced by
  `TestConsoleQualityTypesMirrorTheModule`; nothing shows them). A cell's page could show them
  beside `end_reason`.
- **A session's read** (`GET /v1/apps/{app}/sessions/{id}`, `session.clock_offset_ms`) and **the session
  overview** (`view/overview`, `head.clock_offset_ms`): how far the session's clock is
  advanced past the node's, absent at zero. The overview's head could show "clock +24h".
- **The route** `POST /v1/admin/sessions/{id}/clock/advance {by: "<duration>"}`
  (operators, `admin:write`; `sessions.clock_advance`) answers `{session_id,
  clock_offset_ms, due}`, refused `conflict.clock_fixed` unless the session is a fork or a
  replay's or the node is `--dev`. A simple verb with a light form (a duration), so a fork's
  or a dev session's page could offer it.
- **The ledger** carries a session-wide `clock_advanced` fact (`{by_ms, offset_ms, due}`) at
  each advance; the timeline could mark it.

## Handoff follow-ups of 2026-11-10, in one list (H1, H2, H3: the three sections below)

The console's two lists of what the views lacked ("Still missing", "Left out") were worked
through in three waves on 2026-11-10, all on main. This is the index by page; each line's
shape is in the section named. Every field is additive and optional unless the section says
otherwise; no route or field was renamed. Read a page's lines, check the shape against the
page, and report any that does not fit: one small pass corrects them.

| Page | What it can now show | Where |
|---|---|---|
| Ledger | per row `changed`, `bound`, `remembered`, `closed`, read off the row; a send's `deliver_at` | H2 row 2, H1 row 1 |
| Step drawer | the state document for any step, the state `before` it, a merge-patch `diff`; its `http` exchanges | H2 row 1, H1 row 11 |
| Chat | an outbox item's audience `for`; a message's `deliver_at` | H1 rows 2, 1 |
| Actor | `ledger.totals` for its whole life, `memory.notes`, the inbox's `due_at` | H1 rows 8, 13, 1 |
| Diagnostics | turns another node ran (a fleet node), `exporter.trace_url` and each turn's `trace_url`, exchanges of `kind: http`, an exchange's `redacted` paths | H3, H1 rows 10, 11 |
| Session quality (the module's own) | `replay` without the session's marks | H1 row 7 |
| App Sessions, the overview's sessions band | `labels` on each row (the `name` label is the session's name, by convention); an archived row's `outcome` | H2 row 6, H1 row 5 |
| App Deployments | `labels[]` with `moved_by` | H1 row 6 |
| App Configuration (the draft and its review) | `staged: {key: {by, at}}` | H2 row 4 |
| Spend (environment and app) | the same totals after a session is archived or purged; no new field | H2 row 3 |
| Apps | `roots[].kind: a2a` | H1 row 9 |
| Nodes | `process.series` (an hour, a minute a point), `process.rss_bytes` on a Mac node, `stores[].address`, `placer` | H3, H2 row 5, H1 row 12 |
| Settings (environment) | `prices.put.by`, `access.invites[].invite_expires_at` | H1 row 6 |
| any chart | `GET /v1/admin/metrics/series` (a series of any stored metric by name, filtered by its dimensions) and `names` on `GET /v1/admin/metrics` | H3 |

**The diff's form.** The step drawer's `diff` is an RFC 7386 merge patch from `before` to the
step's state (absent past 256 KiB on either side, with both documents still given). If the
drawer needs changed paths with old and new values instead, ask: it is a change of that one
field.

**Still not served, each waiting on the owner or a design** (the lists below keep the rest):
the committing node on a step (no store keeps it; a turn's `node` is on diagnostics); the
actor's inbox and outbox counts by kind for its whole life (a count read on the kernel's
store; the totals above landed without one); a side-by-side of two sessions' end states on
`view/compare`; chat attachments (a design of its own: an upload as an artifact, a root
declaring that it accepts them); a series filtered by partition (no metric carries the
dimension yet); a purged session's spend cut by actor, model, tool or partition (the record
keeps app, revision and ingress).

**A node's database is created fresh for these** (no migration): the archive format is 17,
and the catalog and the directory gained columns and a table.

## Handoff follow-ups, H2 (2026-11-10): what a step did, kept at the write

What a step did is now computed when it is written and read off the row, never rebuilt on
a read. The two lists of the earlier passes ("Still missing" of the fix pass, "Left out" of
the third pass) drop what landed here. Every field is additive; nothing was renamed.

| Row | Route | Field and shape |
|---|---|---|
| 1. a step's state, any step | `view/ledger/{step}` | `state: {changed, sha256?, document?, release?, before?: {sha256, document?}, diff?, diff_exact?, diff_omitted?}`. `document` is the state the step left, for any step (kept by its hash, below), `release` only while it is still the actor's; `before` the state the step's note says the actor had (absent for a step that changed nothing); `diff` the RFC 7386 merge patch from `before.document` to `document` (`jsonmerge.Diff`), `diff_exact: false` when a merge patch cannot say the change (a member set to null), omitted with `diff_omitted: too_large` past 256 KiB on either side (`usecase.StateDiffMax`; both documents are still given) or `not_json`. A merge patch is enough for a drawer: it says what keys changed to what; an array is replaced whole. |
| 2. what a step did | `view/ledger` (and the step view's `row`) | `rows[].changed` (bool: its state note's `sha256` differs from its `before`), `rows[].bound: [{binding, address, actor, types?, op: spawn|bind|subscribe}]` (the `arbor.bound` note: `address` an actor id, with `/*` for its descendants, `@root:<def>`, `@forest`, `@session`), `rows[].remembered: [{key, op: remember|forget, scope}]` (the `memory.note` facts of the step's write; never the note's text), `rows[].closed` (bool: the actor's close position, `Agent.ClosedPos`, is in the step's write). Empty lists, never null. The row's one-word `kind` is unchanged. |
| 3. spend after a purge | `views/spend`, `view/spend` (app) | no new field: a session whose steps are gone (archived, purged) counts from the catalog's spend record by the hour it was spent in, so the strip, the rate, the chart and the cuts by app, revision and ingress read the same before and after. Not in the cuts by actor, model, tool or partition, nor in the costliest sessions' per-step spend: the record keeps none of those (an hour keeps its money, tokens and call count). Erase by participant or partition keeps the money: the record holds the session id, app, revision and ingress, never a participant or a partition. |
| 4. who staged each key | `GET …/draft`, `GET …/draft/review`, `arbor draft get`, `arbor draft review` | the draft's `staged: {key: {by, at}}` (a configuration's flat key, `@release`, `@label.<name>`, `@ingress.<name>`; `catalog.StagedKey`); a PATCH stamps the keys it touches (a removal too), a PUT the keys whose value it changes, the rest keep their stamp; a promote from an experiment stamps `quality` (the quality service). The review's `staged` is the same map for the keys it lists as changes (by `catalog.StagedKey` of each change; absent when none has a stamp); the CLI's review prints `(staged by <who>, <when>)` beside a change. A PUT's `staged` is not read. |
| 5. a Mac node's resident set | `views/nodes` | `process.rss_bytes` on a Darwin node now (`/bin/ps -o rss= -p <pid>` once a sample, a 2 s bound; absent when ps fails, never invented). |
| 6. labels on list rows | `view/sessions` (app), `view/overview`'s `sessions.rows[]` | `rows[].labels: [{key, value}]` by key, as the session views carry them; the session's name is its `name` label by convention (`usecase.LabelName`), nothing in the kernel. |

**Where the state is kept.** A step whose state hash differs from the actor's previous one
puts the state's canonical JSON (`domain.StateDocument`, media type
`application/vnd.arbor.state+json`, created by `arbor.state`, so a participant's blob read
never reaches it) into the session's home in the blob store before its commit, under
`art_<sha256>`: the hash the step's `arbor.state` note records names the document. The note
is now `{sha256, before?}`. The archive carries the documents (a `state` section, format 17),
an import restores them into its home, a fork reads its origin's (its own home first, then
the origin's, as far as 16 origins; an origin purged since takes its documents with it), a
purge removes them with the home. A put that fails is logged and the step commits with its
hash alone, as an exchange record is lost and never the turn (the blob store down never
fails a turn: `TestArtifactWritesFailingTheTurnCompletes`); the next state change of that
actor keeps the lost one as its `before`.

**Not built:** `view/compare` of two sessions' actors' end states (the session compare,
`CompareSessions`, already judges the state slot by hash; a side-by-side of the two
documents is a read of two `StateDocs` and a diff, left for the console to ask for).

**Stored shapes that changed** (no migration, per the rule): archive format 17;
`catalog_app_spend_hour` (new); `catalog_app_spend`'s day is now the day the money was spent
(a day's `sessions` stay those opened on it); `catalog_draft.staged`; the `arbor.state`
note's body.

**Edits under `web/`** the gate forced: the fixtures (`ARBOR_WRITE_FIXTURES=1`: the state
note's `before`, the two `memory.note` events of the table's fourth turn, the positions they
moved) and `web/src/features/session/LedgerPane.fixtures.test.ts`, whose list of the
table's fourth turn's rows gains the two `event:memory.note` rows.

## Handoff follow-ups, H1 (2026-11-10): the reads the console lacked that needed no kernel decision

The "Still missing" and "Left out" lists of the third pass (below) were read against the
code first; what was already served is dropped from them, what landed here is listed
below, and what did not stays there with its reason. Every field is additive; nothing
was renamed. Nothing under `web/` was touched.

| Row | Route | Field and shape |
|---|---|---|
| 1. a message's due time | `view/ledger`, `view/ledger/{step}`, `view/chat`, `view/topology/actors/{name}` | `rows[].sent[].deliver_at?` (RFC 3339; the step view's `sent[]` too), a message item's `deliver_at?`, the inbox's `messages[].due_at?`: set when the message is due later than it was sent (a timer, a scheduled send), absent otherwise. From `domain.LedgerEntry.DeliverAt`, which every store now reads on a message row (archive format 15; an import keeps it). |
| 2. a send's audience | `view/chat` | an outbox item's `for?`: `participant:<id>`, `role:<name>` or `@none`; absent for every participant. From `LedgerEntry.For` (`OutboxEvent.For` as stored; archive format 16). |
| 3. the step drawer's node | none | not built: no store keeps the committing node on a step row (`StepCommit.Node` is the spawn notices' hint and is not written); `view/diagnostics` `turns[].node` names the node that ran a turn on this node. |
| 4. a span's error words | already served | `view/diagnostics` `turns[].error` and `turns/{trace_id}` `spans[].error` (`telemetry.Span.StatusMessage`), since the fix pass. |
| 5. an archived session's outcome | `view/sessions` (app), the session read | `rows[].outcome` on an archived row, from the session row's archive record (`SessionArchive.Outcome`, written at the archive). |
| 6. authors and expiries | `views/settings`, `view/deployments`, the label routes | `prices.put.by`; `access.invites[].invite_expires_at` (and the identity routes' `invite_expires_at`: `directory.ManagedIdentity.InviteExpiresAt`, set by an invite, cleared by its redeem or a revoke); `view/deployments` `labels: [{label, revision, moved_at, moved_by?}]`; the label routes' and a publish's `label.updated_by` (`catalog.Label.By`: the mover, a publish's move its publisher's). |
| 7. a replay's case and run | the module's `view/quality/sessions/{id}` | `replay: {run, run_number, owner, case, case_number, arm, repeat?}` now also without the session's marks, read from the module's own cells (a repeat's session too). |
| 8. the actor's whole-life counts | `view/topology/actors/{name}` | `ledger.totals: {entries, steps}`: every row the actor's steps wrote (its own ledger's head, `Agent.LedgerHead`) and its steps (its meter's). The inbox's and outbox's per-kind counts stay the tail's (below). |
| 9. an `a2a` root kind | `views/apps` (and every reading of the app's agents) | `roots[].kind: a2a` for the context root and the task root of the manifest's A2A composition (`a2a.Agents`, handed to `usecase.ListApps` as `A2ARoots`). |
| 10. the exporter's trace link | `view/diagnostics` | `exporter?: {trace_url}` (the template, `{trace_id}` where the id goes) and `turns[].trace_url?` (filled), from the node flag `--trace-url-template` (env `ARBOR_TRACE_URL_TEMPLATE`, `Config.TraceURLTemplate`; an http(s) URL holding `{trace_id}`, else the node refuses to boot). No exporter name: the node's config names none. |
| 11. HTTP exchanges on a step | `view/ledger/{step}`, `view/diagnostics`, `GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}` | the step view's `http: [{ref?, endpoint, method, path, latency_ms, status?, error?: {code, reason, retryable}, intercepted?, in: step|tool, pos?}]` (a receive's host entries, a tool's `http.exchange` events of the write); `view/diagnostics` `exchanges[]` of `kind: http` (`ref`, `at`, `agent`, `actor`, `epoch`, `session_step`); the exchange read (already the request, response and `latency_ms` as recorded) gains `redacted: [path]` (`request.url`, `request.headers.<name>`, `request.body`, the response's likewise), derived on read. |
| 12. nodes | `views/nodes` | `stores[].address?` and each node's `stores[].address?` (host and database, the file, the bucket or the directory; never a user or a password; only for stores the node opened itself), `nodes[].placer` (`by_app`, or `custom` for a Go main's `WithPlacer`), `placements[].placer` and `placements[].store?: {backend, address?}` (the kernel store of the freshest node holding it). |
| 13. an actor's memory notes | `view/topology/actors/{name}` | `memory?: {notes: [{key, scope, owner?, description?, text, by?, version, updated_at}]}`, a ledger reader's, absent when the app uses no memory: the notes the actor sees under the memory module's visibility rule, `scope` `<across>/<among>`. |

**Stored shapes that changed** (no migration, per the rule): archive format 16;
`catalog_label.updated_by`; `directory_identity.invite_expires_at`; the archive record's
`outcome` inside `session.archive`.

## Handoff follow-ups, H3 (2026-11-10): the trace read and the metrics component (`docs/2026-11-10-design-telemetry-read.md`)

No edit in `web/`. Every field is additive. What the console must follow:

- **A diagnostics view reads any node's turns.** `view/diagnostics` (its `turns[]`, `logs[]`)
  and `view/diagnostics/turns/{trace_id}`, the session's logs (`GET /v1/apps/{app}/sessions/{id}/logs`)
  and `GET /v1/admin/traces` read the node's trace read: on a fleet node (Redis) the fleet's
  shared store, where a turn another node ran is (written about a second after its spans
  end, kept 24 h by default, `--trace-retention`); `turns[].node` names the node that ran
  it. The page drops any "this node's turns only" wording on such a node. A log line's
  `id` (the cursor) is opaque: a bare number on a memory node, `<ms>-<n>` on a fleet
  node; pass back the one received. A trace with no session (an HTTP request alone) is
  not in the fleet's store.
- **A series of any metric.** `GET /v1/admin/metrics/series?name=&window=&step=&agg=&<dimension>=…`
  (`metrics.series`, `admin:read`): `{as_of, name, kind, unit, agg, step_seconds,
  dimensions, series: [{dimensions, points: [[t, v]]}]}`, `t` the step's end in Unix
  seconds, a step with no sample absent (draw a gap); window and step Go durations
  (default `1h`, a sixtieth of it); `agg` `rate|sum` (counter), `last|mean` (gauge),
  `p50|p95|p99` (histogram), default the first; every other parameter filters a dimension
  by equality (`node.id=…`, `bundle.app=…`); `not_found.metric`, `req.invalid` for a key
  the metric does not carry. On a fleet node every node's samples, six hours at a minute.
- **The stored metrics.** `GET /v1/admin/metrics` keeps `metrics` and gains `names: [{name,
  kind, unit, dimensions}]`: a chart picker's list, and the dimensions a filter may name.
- **The nodes page's series.** `views/nodes` `nodes[].process.series?: {window_seconds,
  step_seconds, cpu, rss_bytes, max_rss_bytes, heap_bytes, goroutines, storage_bytes:
  {database?, blobs?}}`, each a `[[t, v]]` list over the last hour a minute a point (`cpu`
  in cores; a list is empty where the node recorded nothing, `rss_bytes` off Linux);
  absent when the node reads no metrics. The sparklines on the node card read these,
  not `views/process`.

## Connections, N5: the live test's loose ends (2026-11-10, `docs/2026-11-10-design-connections.md` §10 "N5")

No edit in `web/`. What the console must follow:

- **A connection with no scopes warns.** The revision check's warnings gain
  `connections.<name>.scopes` `none` ("connection … declares no scopes: the provider's defaults apply;
  declare what the app needs"); the capabilities view's `connections[].scopes` is `[]` for it, which the
  page shows as "no scopes declared".
- **`refresh` on the status.** `GET /v1/apps/{app}/connections` gains `refresh: true|false` on each
  connection: whether a refresh token is held (the node renews the token within a minute of its
  expiry); false on a connected one means the holder authorizes again after `expires_at`. Never a
  token.
- **What an app declares.** `GET /v1/apps/{app}/connections/declared` (`connections.declared`, anyone
  with `sessions:read`) answers `{app, connections: [{name, provider, as, scopes, role?}]}` from the
  latest release, no holder read: the connect buttons before any session. `@arbor/client` reads it as
  `arbor.declaredConnections(app)`; a session's `connections()` is the holder's status and `connect(name,
  {returnTo})` answers `{url, expiresAt}` (the authorize route), which the console's participant pages
  may use in place of their own calls.
- **The operator's terminate.** `POST /v1/admin/sessions/{id}/terminate` (`sessions.operator_terminate`,
  operators, `admin:write`) ends a session the operator holds no grant on, answering `202`
  `{terminated}` as `DELETE /v1/apps/{app}/sessions/{id}` does; a session not running answers `terminated: 0`.
  The participant's route still refuses an operator the session grants nothing (an operator ends a
  session as a party only where it is granted). The console's Terminate on the operator's session
  page calls the admin route; a participant's view keeps the participant's. CLI: `arbor admin session
  terminate --session` (the operator's); `arbor session terminate --session` stays the participant's
  route, for a token the session grants `session.terminate` (its creator's).
## Coding W3: patch, outline, the multi-edit, workspace providers (2026-11-10, `docs/2026-11-09-design-coding-tools.md` §9 "W3")

One edit in `web/` was forced by the gate: `web/src/test/fixtures/apps.operator.json`, the
fixture app's build hash (the SDK changed; quality app 0.3.12). What the console must follow:

- **The provider on the workspace card.** A workspace row (`GET /v1/apps/{app}/m/coding/workspaces?session=`)
  may be on a provider: show the provider's name (the row's policy and the environment's
  `coding.workspace.provider`; `local` is the node). A remote workspace has no node path
  (no clone, no mirror); its processes are the provider's and show the same.
- **The provider records on the environment's Settings page.** `GET|PUT|DELETE
  /v1/admin/workspace-providers[/{name}]` (`admin:read` to read, `admin:write` to change):
  `{name, kind: docker|cloudflare, endpoint, credential (a reference, shown as written),
  note, updated_at, updated_by}`; a literal credential is refused (400). Beside it the
  `coding.workspace.provider` key names one (or `local`).
- **The ledger view's new facts.** A patch emits one `coding.edit` per file it changed,
  `{path, op: A|M|D, via: "patch", from? (a move's source), before?, after?, diff,
  tiers}`; a multi-edit's `coding.edit` carries `edits: [applied|no_match|ambiguous|overlap]`.
  Render a patch's facts as one change of several files when they share a step.
- **New settings keys**: `coding.tool.patch.enabled` (and `actor.*.coding.tool.patch.enabled`),
  `coding.workspace.provider`; both in the settings form's tree.

## The old console's session page and the outbound route (2026-11-10, found in the live test)

One edit in `web/` by the main session, outside any gate: the old console read `gateways` on
`GET /v1/admin/sessions/{id}/outbound`, a field the API has called `ingresses` since the exposure
design, and its session page crashed on `undefined.some`. Changed in `web/src/infra/adminTypes.ts`
(`SessionOutbound.ingresses`), `web/src/infra/adminQueries.ts` (the refetch guard, now also nil-safe)
and `web/src/features/session/OutboundRow.tsx`, with the test's stubs. The rest of the old console's
`gateways` vocabulary (apps, ingress pages, the editor) is stale the same way and is the new console's
to replace, not patched here.

## Connections, N3: the egress and the hold (2026-11-10, `docs/2026-11-10-design-connections.md` §10 "N3")

One edit in `web/` was forced by the gate: `web/src/test/fixtures/apps.operator.json`, the
fixture app's build hash again (the SDK changed; quality app 0.3.11). What the console must
follow:

- **A connection's hold on the stream.** A tool call waiting for a holder's authorization is a
  `call_waiting` of reason `client`, `prompt: "connect <name>"`, `to` the holder's addressee
  (`{participant}`, `{role}` for a partition's, `{operators: true}` for the app's), and two new
  fields: `connection` (the declared name) and `url` (the authorize link, valid ten minutes).
  A reader who may not answer the call reads it without `url` (as without `arguments`). The
  held call in the actor's state (`arbor.held.calls[]`) carries `connection` and `url` too;
  the ledger's `call_requested` carries `connection`, never the URL.
- **The "connect" button answers nothing itself.** It opens `url` (or, when the ten minutes
  passed, calls `POST /v1/apps/{app}/connections/{name}/authorize` for a fresh one, with the
  hold's `holder` and the session); the node's callback stores the tokens and answers every
  call waiting on that holder's connection itself, as `service:connections` (a `call_settled`
  `answered` follows). The console never posts a `call_answer` for a connection's hold; a
  "decline" may post `{call_id, error: "<why>"}` through the answer route, which fails the call.
- **A timed-out connection hold** reads "timed out: the person did not connect <name> in time".
- **The recipe's registration.** `POST /v1/admin/recipes/{name}/register` `{client_id?}`
  (`admin:write`) → the recipe (`RecipeView`) with `client` filled (an `mcp` recipe discovered
  and registered; `client_id` given: a client registered by hand). A refusal is `503`
  `unavailable.connection_recipe` with what to do in its reason. The environment's page may
  offer "register" beside an `mcp` recipe with no `client`; the first authorize does it anyway.
- **Requirements.** `AppRequirements.http[].connection` names the connection an endpoint's
  auth uses (`needs_credential` false for it).
- **The A2A task's state** may read `auth-required` (its message's parts a text and a `url`,
  `call` with `connection` and `url`).
- **Credentialed records.** An `http.exchange` (event and artifact) and the new `mcp.call`
  event carry `connection`, `holder` and `acted_for` (absent for the app's token).
- **The settings form** gains `coding.network.connections.<host>.connection|scheme` (scheme
  `http` only).

## Connections, N2: recipes, the flow and the store (2026-11-10, `docs/2026-11-10-design-connections.md` §10 "N2")

One edit in `web/` was forced by the gate: `web/src/test/fixtures/apps.operator.json`, the
fixture app's build hash (rewritten with `ARBOR_WRITE_FIXTURES=1`; the SDK changed). What the
console must follow:

- **The environment's recipes.** `GET /v1/admin/recipes` → `{recipes: [{name, kind, authorize_url?,
  token_url?, revoke_url?, client_id?, client_secret?, scopes?, pkce?, token_auth?,
  authorize_params?, url?, client?, shipped?, note?, updated_at?, updated_by?, complete}]}`,
  `GET /v1/admin/recipes/{name}` one (`admin:read`). `client_secret` is a reference
  (`secret:<name>`), shown as written; a recipe holds no secret. `shipped: true` with
  `complete: false` is a template the node loaded that an admin completes with the client
  registered at the provider: `PUT /v1/admin/recipes/{name}` (the record back, read-only fields
  dropped), `DELETE` (204), `admin:write`; a put of a literal secret is `req.invalid`
  (`client_secret` `reference`). The environment's page lists them beside the providers; the
  callback URL to register at a provider is the node's public URL +
  `/v1/connections/callback`.
- **An app's declared connections** are in the requirements (`AppRequirements.connections:
  [{name, provider, scopes, as, role?}]`) and in the capabilities view
  (`GET /v1/admin/apps/{app}/view/capabilities` gains `connections: [{name, provider, scopes,
  as, role?, recipe: present|incomplete|absent, not_offered?}]`). A blocking publish detail is
  `connections.<name>.provider` (`absent`, `incomplete`); a warning
  `connections.<name>.scopes` (`not_offered`). `GET /v1/capabilities` lists the module
  `connections`.
- **A holder's status.** `GET /v1/apps/{app}/connections?holder=&session=` → `{app, holder,
  connections: [{name, provider, holder, connected, scopes, obtained_at?, expires_at?,
  expired}]}`: the declared connections the holder holds. `holder` is `participant` (the
  caller's own, the default), `app` (`admin:read`) or `partition` (with `session`). Never a
  token.
- **The "connect" link's contract.** The console calls `POST
  /v1/apps/{app}/connections/{name}/authorize` `{holder?, session?, return_to}` (`return_to`
  the console's own page, an absolute URL), answered `{url, state, expires_at}`, and opens
  `url` (a new window or the same tab). The provider sends the browser to the node's callback,
  which answers `302` to `return_to` (or `200` "connected" without one); the console then reads
  the status again. An unknown or expired state answers `404` with the envelope
  (`not_found.connection_state`), a provider's refusal `502` (`unavailable.connection_provider`,
  the provider's words). A node with no public URL answers the authorize `503`
  (`unavailable.public_url`, with the reason); an incomplete recipe `503`
  (`unavailable.connection_recipe`). The app's own connection is the same call with `holder:
  app` (`admin:write`).
- **Revoke** is `DELETE /v1/apps/{app}/connections/{name}?holder=&session=` → `{name, holder,
  at_provider}`.
- **A person's erase** (`DELETE /v1/admin/apps/{app}/participants/{subject}/data`) now removes
  their connections' statuses with their records; its answer is unchanged.

## The configuration model's C3: the secret plane (2026-11-10, `docs/configuration-model.md` §7, §10; `docs/model.md` §5.6)

Nothing in `web/` was touched (the gate forced no edit). What the console must follow:

- **The environment's secrets, listed without values.** `GET /v1/admin/secrets` (every
  record), `?scope=<scope>` (one scope's), `&under=1` (and every scope below it) answer
  `{secrets: [{scope, name, version, created_at, created_by?, rotated_at?, rotated_by?,
  previous_version?, previous_until?}]}`; a scope is `env`, `app/<app>`,
  `app/<app>/partition/<key>` or `app/<app>/participant/<subject>`. The environment's
  Settings page lists them (the environment's scope, and an app's under the app); an
  app's page may list `scope=app/<app>&under=1`. No route ever answers a value, so
  there is nothing to reveal or copy.
- **Writing one** is `PUT /v1/admin/secrets/{scope}/{name}` `{value}` (create or
  replace), `POST /v1/admin/secrets/{scope}/{name}/rotate` `{value}` (the previous value
  readable for the node's grace window), `DELETE /v1/admin/secrets/{scope}/{name}` (204;
  404 `not_found.secret`). All five routes are `admin:write`, the listing included. A
  form takes the value in a password field and clears it after the put; the answer is
  the record. A name is `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`.
- **The erase's result.** `POST /v1/admin/apps/{app}/partitions/{key}/erase` answers
  `secrets: {scope, secrets, key_destroyed}` beside `sessions` and `blobs`: how many
  secrets went and whether the partition's key was destroyed (`false` on a node that
  stores in clear). A person's erase is new: `DELETE
  /v1/admin/apps/{app}/participants/{subject}/data` → `{app, subject, secrets: {scope,
  secrets, key_destroyed}}`, `admin:write`.
- **A reference's meaning moved.** `secret:<name>` in a configuration now finds the
  plane's record (participant, partition, app, environment) before the node's
  environment; `secret:env/<name>` pins a scope. The sheet's `missing_env` probes in the
  app's context, so an app's record is not reported missing.
- **Encryption at rest** is the node's: a node with no root key logs that secrets are
  stored in clear at boot; nothing on the wire says which cipher runs.

## Principals: who an actor acts for (2026-11-09, `docs/2026-11-10-design-connections.md` §1, N1)

- **The actor's principal.** The session read's agent (`GET /v1/apps/{app}/sessions/{id}`, the
  ledger's `agent` frames: `agentJSON`) and the session views' actor (`SessionActor`)
  carry `principal`: `{"kind": "app"}` or `{"kind": "participant", "participant": "p1"}`,
  fixed at the actor's creation. The console shows it on the actor (the participant's
  name from the session's participants, never the subject from the row: the row has
  none) and marks a bound actor.
- **A step that acted for someone.** The ledger view's step (`stepJSON`, the `step`
  frames) carries `acted_for: ["<subject>", …]` when its calls acted for a participant,
  read from its entries; the session view's recent steps (`ActorStep`) carry
  `acted_for: []` always. Inside the entries: a tool result's `arbor.acted_for`, a
  recorded call's or a host call's `acted_for`; an `arbor:http` exchange artifact's
  `acted_for`. The console marks the step and shows the person.
- **A bound actor's outbox.** Its replies and emits are for its principal unless they
  name another audience, so an outbox entry's `for` is `participant:<id>` far more
  often; its live text reaches its principal and operators alone.
- **What the gate forced in `web/`:** the fixtures were rewritten
  (`web/src/test/fixtures/apps.operator.json`: the build hash; `session.operator.json`,
  `session.ana.json` and `ledger.operator.json`: `principal` on each agent). No
  source under `web/src` changed.
## The configuration model's C2: the component face (2026-11-10, `docs/configuration-model.md` §6, §10)

Nothing in `web/` was touched (the gate forced no edit). What the console must follow:

1. **The schema's sections.** The settings schema (`GET /v1/admin/settings/schema`), its
   JSON Schema and the reference now compose each module's section beside the kernel's;
   `coding.*` is the first (the coding module's). Its paths are unchanged
   (`coding.repo.*.url`), but in the tree's top-level order it now comes after the
   kernel's fields (after `updated_at`); the JSON Schema's properties are sorted, so they
   did not move. A future module's section appears the same way, with no console change
   needed if the form renders the tree generically.
2. **A new path: `actor.*.coding`** (`actor.*.coding.check`, a map by language): an
   agent's own checks, `scopes` `env|actor`, `home` `environment`. `coding.check` itself
   gains the `actor` level (`scopes` `env|actor`). Any key a module's section tags `actor`
   will have its `actor.*.<section>.<path>` counterpart the same way.
3. **HTTP credentials are references only.** `http.<name>.credential` and every
   `http.<name>.headers.<h>` value must be `secret:<ref>` or a text carrying `${NAME}`;
   a literal is refused at the put (`req.invalid.params`, detail `code`
   `format.secret_ref` on the key). A form for an endpoint should offer a reference field
   for both. The descriptions and examples changed accordingly.
4. **`capability.<module>` `{hosts}`** is no longer `arbor:http`'s alone: it narrows any
   component with a URL (today `arbor:http` and `arbor:coding`, whose
   `coding.repo.<alias>.url` it checks); on another it is refused with code
   `hosts_unsupported` (was `hosts_http_only`; renamed, no alias). The capabilities
   reading (`view/capabilities`) reports a coding repository off the list as `refused`.
5. **Unknown top-level members are refused.** A settings document's member the kernel does
   not name is read as a component's section; one no module declares is refused
   (`unknown_section`, on the member's name), where before it was silently kept. A draft
   patch's unknown key is refused per key (`unknown`, on the key), not as one detail on
   `overlay`.
6. **`home`** stays on the tree and the reference (a view of `scopes`); C2 did not remove
   it, since the console reads it. Read `scopes` for new work.

## The configuration model's C1: scopes on the schema, the session level (2026-11-10, `docs/configuration-model.md` §5, §10)

Nothing in `web/` was touched (the gate forced no edit). What the console must follow:

1. **The settings schema's tree** (`GET /v1/admin/settings/schema`, `catalog.SchemaField`)
   carries on every field `scopes` (a list of `env`, `app`, `actor`, `session`: the levels
   the key may be set at), `live` (true when a session reads the key live instead of
   pinning it: `schedule.*`, `app.retention.*`, `coding.*`) and `secret` (a credential:
   show a reference, never a literal). `home` stays (`environment` where the scopes
   leave out `app`, on the field where that starts) until C2 removes it; read `scopes`
   instead. `coding.repo.*.auth` is now `secret-ref` in the tree's type.
2. **The JSON Schema** (`…/settings/schema.json`) carries `x-arbor-scope` (a list) and
   `x-arbor-live: true` where they change from the field above, beside `x-arbor-home` and
   `x-arbor-secret`; `coding.repo.*.auth` gains `x-arbor-secret`.
3. **The configuration reference** (`GET /v1/admin/reference/configuration`): every field
   gains `scopes` (a list) and `live` (a boolean). Five fields gained descriptions.
4. **The draft's review** (`GET …/draft/review`): a configuration change gains `scopes`
   (a list) and `live` (omitted when false); the review page may show them beside the key.
5. **The session open** (`POST /v1/apps/{app}/ingress/{ingress}/sessions` and the explicit
   `POST /v1/apps/{app}/sessions`): a new optional body field, `settings`, a flat-key
   object (`{"app.caps": [ {counter, scope, thresholds} ]}`), the session level: values for
   keys whose `scopes` include `session` (today `app.caps` alone), for this session only.
   Any other key is `req.invalid.params`, one detail per key: `field`
   `settings.<key>`, `code` `scope` with `value` the key's scopes (`app`, `env|actor`),
   `unknown_key` for a key the configuration lacks, `format.json` for a null. A form that
   opens a session may offer the session keys from the schema (`scopes` contains
   `session`). The CLI flag is `arbor session open --set key=value` (repeatable).
   The session's pinned params carry what was given (`params.settings`).
6. **`PUT /v1/apps/{app}/sessions/{id}/caps`** is unchanged on the wire; it is now described as
   `app.caps`' live write at the session level.

## Console views, the fix pass (2026-11-10)

The console agent's report on the third pass (2026-11-10): eight likely wire bugs and seven
missing fields, each row a test that failed first (`console_fixes_test.go` through a whole
node, beside the use cases' and the module's own), then the fix, one commit a row. Where the
report's claim was false, the test that proves it is named. Nothing in `web/` was touched
(the gate forced no edit).

### The bugs on the wire

1. **A held call's `session_step` on `view/overview`: true.** The loop records a hold's
   request (`call_requested`, `approval_requested`) and its answer (`approval_granted`,
   `approval_denied`, `call_answered`, `call_timed_out`, `approval_timed_out`) as **notes of
   the step** that met it (`loop.<kind>`, `domain.LoopEntries`: none of them is emitted), never
   as ledger event rows, and the client hears the step's `call_waiting` outbox row. The views
   looked for event rows. Now a need's `session_step` is the step whose notes staged the hold;
   the activity marks that step and its `call_waiting` row `held`; `view/ledger`'s marks and
   call states read the notes; `view/chat`'s `held` item is the `call_waiting` row (`tool`
   from its payload).
2. **`next` with `before_step: 0` past the end: true.** `view/ledger`'s `next` is absent when
   no step is before the page (what is before it is the session's opening, which no step row
   shows). `view/chat`'s page that holds the first step takes the opening with it (the boots,
   the first joins and messages, read to position 1) and is the last. No `next` carries
   `before_step: 0`.
3. **No `held` mark on a step with an open held call: true.** A `view/ledger` row whose call
   is held and unanswered carries `{kind: held, detail, open: true, call_id}`, its `detail`
   the hold's request kind (`call_waiting` when the request is past the page). A held mark
   now names its call (`marks[].call_id`); the step that staged the hold and the step whose
   call it is may both carry one, and the actor's page counts a hold once (`ledger.held`).
4. **Crashed turns read `status: ok`: true.** The runtime ends a crashed turn's span without
   an error status (the step span has it) but with `turn.exit`. A turn's `status` is now how it
   ended: its `turn_crashed` row's reason when the tail holds one, else its span's `turn.exit`
   when not `final`, else `error` for a span that ended in error (a park at max_retries), else
   `ok`. The statuses: `ok`, `crash`, `watchdog`, `lease_lost`, `stale`, `shutdown`,
   `stopped`, `error`, `lost`. A turn the ledger says ended without its final step and that no
   span here shows is a row of its own: `lost` when the turn that resumed it wrote the record
   (the node lost it), else the row's reason (another node ran it), with no `trace_id` and no
   `duration_ms` (both now optional on the wire). `counts.failed_turns` counts `crash`,
   `watchdog`, `lease_lost`, `stale`, `error` and `lost`.
5. **`views/spend`'s `models[].provider` is the API kind: true.** It is now the fleet's
   provider record the model config named (absent for a config that says everything
   itself), and `models[].api` the API that served it. A model call's served record carries
   the record (`domain.Served.Record`, json `record`, the gateway's candidate's
   `ModelConfig.Provider`) beside `provider` (the API, as before: pricing and metrics key on
   it). Calls recorded before the pass have no record.
6. **The quality figure on the app's `view/spend`: the figure was right and the reading
   wrong; the field names changed.** The app's total (the strip, the rate, the rows of every
   cut but `quality`) is what its live sessions spent; the quality module spends in sessions of
   its own (an eval's judge in `arbor-quality`'s, a run's arms in replays, which a live listing
   leaves out), so the quality spend is **beside** the total, never in it. `quality:
   {spent_micros, prior_micros, components}` is now `quality: {beside_micros,
   beside_prior_micros, components}`; a share is `beside_micros / (total + beside_micros)`.
   The `cut=quality` rows are the components, beside the total as well.
7. **`view/compare` drops `files: []`: true.** `files` is `[]` when the two revisions run
   one release, `keys` `[]` when nothing differs. Fixed with it: a ledger row's `notes` and an
   actor's `held` (`view/overview`, `view/topology`, the actor's row) are always present.
   `usecase.TestTheViewsListsAreNeverLeftOut` fails the next list field of the third pass's
   views tagged `omitempty`; those left out say why (a grade's `actors`: absent is the whole
   session; `ActorInbox.messages`, `refuses`: the tree's row carries the count only; the actor
   page's `series`, `caps`: a ledger reader's; `recent`: `view/topology`'s; `says.waiting_on`:
   no join; an attention item's `nodes`: its kind's; a tunable's `enum`; an identity's
   `attributes` map). `TestTheViewsSendNoNullForAList` reads every third-pass view on a node
   and fails a null outside a value that is not there.
8. **`view/settings` returns a version-0 document: true.** `document` is left out when the
   app has no environment document (the catalog's `not_found`).

### The missing fields

9. **`env` on the catalog and quality views: added.** `view/configuration`, `view/drift`,
   `view/capabilities` (also inside the app's `view/settings`), `view/releases`,
   `view/release-tree` and `view/release-diff` carry `env` (`CatalogViews.WithEnv`), and every
   quality module view (`view/quality` and its children: the hub, evals, an eval, its cell's
   grades, monitors, a monitor, a session's, an ingress's, experiments, an experiment, its
   candidates and cases, benchmarks, a benchmark, a run, a cell, probes) carries `env` at the
   top of its body (the module's `Deps.Env`, written onto the body). None without a name.
10. **The step read: added, `GET /v1/apps/{app}/sessions/{id}/view/ledger/{step}`** (`view.session.step`,
    participants `ledger.read`, door O), `step` the session step from 1:
    `{as_of, head, labels, steps, row, consumed, sent, calls, model, state, notes, recorded}`.
    `row` is the step's `view/ledger` row; `consumed: [{...the row's consumed, pos, at,
    payload}]` (`from_step` filled from the scan though the sending step is far back);
    `sent: [{...the row's sent, at, payload}]`; `calls: [{tool, call_id, state, open?,
    arguments, result?, result_step?, attempts?}]` (a result a later step of the actor
    recorded, when it is within the 1000 rows after the step's write); `model: [{model,
    provider?, api?, tokens?, cost_micros, priced, exchange?, latency_ms?, purpose?}]`
    (latency and purpose from the call's exchange, when it is kept); `state: {changed,
    sha256?, document?, release?}`; `notes: [{type, body}]`; `recorded`, the step's entries
    raw. Every row is the ledger read's, under the caller's read filter. A step past the
    session's count is `not_found.step`; `0` or a word is `req.invalid`. The view reads the
    ledger from the start, counting steps, so it costs a read per thousand rows before the
    step.
11. **Case and run numbers on the session's `view/quality`: added.** A case kept from the
    session carries `number` (its place in its owner's cases, creation order), and its `runs`
    are `[{id, number}]` (each run's place in its owner's runs; was `[string]`). A replay
    session reads `replay: {run, run_number, owner, case, case_number?, arm, repeat?}` from its
    marks (`quality.run`, `quality.case`, `quality.arm`, `quality.repeat`), which the session
    read hands the module; the module's own `view/quality/sessions/{id}` has no labels to read
    and carries no `replay`. A case or a run deleted moves the numbers after it.
12. **Other actors' names on the actor's page: added.** `names: {id: name}` for every actor
    of the session (each id the page names: its parent, children, edges, senders, the
    ledger's rows), and for a ledger reader `correspondents: {sent_to, heard_from}`, each
    `[{id, name, messages}]` from the tail, most messages first. `Session.actorView` returns
    the body unmapped, as before (its doc comment names the fields).
13. **A turn's error words and latency on `view/diagnostics`: the words added; the duration
    was served.** A turn that did not end `ok` carries `error`: its `turn_crashed` row's error,
    else its span's status message (the telemetry store now keeps a span's status
    description, `telemetry.Span.StatusMessage`). A turn's span carries `error` too on
    `view/diagnostics/turns/{trace_id}`. `duration_ms` was there for every turn this node ran.
14. **Sessions' name, fork step and outcome on the app's `view/sessions` rows: the fork step
    added; the outcome was served; no read gives a name.** A fork's row carries
    `forked_from.step` (the fork point as a step of its origin, as the session read's,
    counted from the fork's own copies; absent on an archived fork). A closed row's `outcome`
    was there (`TestAppSessions_TheListItsCountsAndFacets`). A session has no name: the
    session read carries `external_id` (the row has it), and nothing else names one.
15. **Nodes' `rss_bytes` on `views/nodes`: carried where readable; the peak added.** The
    reflection carries `arbor.process.memory.rss_bytes` where the platform reads the resident
    set now (Linux, `/proc/self/statm`), and the row had `rss_bytes` then. Darwin has no
    current resident set without cgo, so a Mac node never sent it. The node now reflects
    `arbor.process.memory.max_rss_bytes` (getrusage's peak resident set, every Unix) and the
    row carries `process.max_rss_bytes`.

### What changed on the wire, in one list

- `view/overview` `needs_me[].session_step` (now filled); `activity[].mark: held` on the
  staging step and its `call_waiting` row; `actors[].held` always present.
- `view/ledger` `next` absent at the end; `rows[].marks[].call_id`; a held mark on the row
  whose call is held; `rows[].notes` always present.
- `view/chat` `next` absent at the end; the `held` item is the `call_waiting` row.
- `view/diagnostics` `turns[].status` (the statuses above), `turns[].error`,
  `turns[].trace_id` and `duration_ms` optional (a `lost` row); `turns/{trace_id}`
  `spans[].error`.
- `views/spend` `models[].provider` (the record), `models[].api`.
- the app's `view/spend` `quality.beside_micros`, `quality.beside_prior_micros` (were
  `spent_micros`, `prior_micros`).
- `view/compare` `files` and `keys` always present.
- the app's `view/settings` `document` absent when none.
- the catalog views and the quality module's views: `env`.
- new: `view/ledger/{step}`.
- the session's `view/quality`: `quality.cases[].number`, `quality.cases[].runs[]: {id,
  number}`, `quality.replay`.
- the actor's page: `names`, `correspondents`.
- the app's `view/sessions` `rows[].forked_from.step`.
- `views/nodes` `nodes[].process.max_rss_bytes`.
- a model call's item: `arbor.served.record`.

### Still missing, and why

- The step drawer's **node**: no store keeps the committing node on a step row
  (`StepCommit.Node` is the spawn notices' hint and is not written; H1 checked every
  store), and its **`/trace`** (the turn's trace is `view/diagnostics/turns/{trace_id}`;
  the step's turn is its row's `agent` and `epoch`).
- A model call's **provider record** on calls recorded before this pass (they carry the API
  only).

## Console views, third pass: the composed reads the console refused (2026-11-09, `docs/2026-11-08-design-console-views.md` §6.1)

§6.1 asked for one route per page the console could not wire to one read; this is what
landed, in its order. Every view is one use case composing the domain's reads (`usecase/`:
`session_ledger.go`, `session_chat.go`, `session_diagnostics.go`, `session_actor.go`,
`session_quality.go`, `app_sessions.go`, `env_apps.go`, `env_nodes.go`, `spend_views.go`,
`env_settings.go`, `app_deployments.go`, `app_spend.go`, `app_revisions.go`,
`app_compare.go`, `app_settings_view.go`; the quality module's `CellGradesView`) with a thin
handler in `httpapi/console_views.go`. Wire names are snake_case, money `*_micros`, instants
RFC 3339, and every view carries `as_of`. No store gained a query: every field is read from an
existing read; what no read gives is left out and named below, never faked. Nothing in `web/`
was touched (the gate forced no edit).

**Doors.** O is the operator fetch layer (`web/src/infra/api.ts`); C is `@arbor/client`.
The journal's session views (ledger, chat, diagnostics, a turn's trace, quality) are
`participants(sessions:read, ledger.read)`, so the console reads them through O; the actor's
page is `participants(sessions:read, read)` like `view/topology`, so it is C: the client
gains `Session.view('overview' | 'topology')` (the design-kit's method, ported as it is there)
and `Session.actorView(name)`.

| Route | Name | Door | Access |
|---|---|---|---|
| `GET /v1/apps/{app}/sessions/{id}/view/ledger?before=&before_step=&limit=` | `view.session.ledger` | O | participants `ledger.read` |
| `GET /v1/apps/{app}/sessions/{id}/view/chat?before=&before_step=&limit=` | `view.session.chat` | O | participants `ledger.read` |
| `GET /v1/apps/{app}/sessions/{id}/view/diagnostics?after=&limit=` | `view.session.diagnostics` | O | participants `ledger.read` |
| `GET /v1/apps/{app}/sessions/{id}/view/diagnostics/turns/{trace_id}` | `view.session.trace` | O | participants `ledger.read` |
| `GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}` | `view.session.actor` | C (`Session.actorView`) | participants `read` |
| `GET /v1/apps/{app}/sessions/{id}/view/quality` | `view.session.quality` | O | participants `ledger.read` |
| `GET /v1/admin/apps/{app}/view/sessions?…` | `view.app.sessions` | O | operators `admin:read`, narrowed |
| `GET /v1/admin/views/apps[?app=][&tz=]` | `views.apps` | O | operators `admin:read` |
| `GET /v1/admin/views/nodes[?events_limit=]` | `views.nodes` | O | operators `admin:read` |
| `GET /v1/admin/views/spend?window=&tz=` | `views.spend` | O | operators `admin:read` |
| `GET /v1/admin/views/settings` | `views.settings` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/deployments?window=&tz=` | `view.app.deployments` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/spend?window=&cut=&tz=` | `view.app.spend` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/revisions` | `view.revisions` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/compare?a=&b=` | `view.compare` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/settings` | `view.settings` | O | operators `admin:read` |
| `GET /v1/admin/apps/{app}/view/quality/evals/{eval}/grades?revision=&window=&limit=&after=` | the module's `view.module` | O | operators `admin:read` (`quality.read`) |

### 1. The session's journal views

- **`view/ledger`**: `{as_of, head, labels, steps: {count}, actors, rows, grades, next?}`.
  - `actors`, tree order: `{id, name, kind, instanced, parent_id?, created_at, closed_at?,
    spawned_step?, closed_step?}`; the steps only when the page holds them.
  - `rows`, one a step, oldest first within the page: `{session_step, pos, at, agent, actor,
    epoch, step, final, kind, consumed: [{kind, seq, from_agent?, speaker?, from_step?}], calls:
    [{tool, call_id, state, open?}], sent: [{kind, pos, to_agent?, outbox?, spawn?, via?}],
    marks: [{kind, detail, open?}], notes?: [type], cost_micros, fork_point, fork_at?}`. `kind`
    is one of failed, parked, refused, held, spawned, replied, sent, called, consumed; a call's
    `state` done, held, approved, denied, answered, failed; a mark's `kind` held, failed, park,
    cap, refusal, spawn, `detail` the event's kind, `open` while it still waits on a human;
    `fork_at` is the position `POST …/fork` takes.
  - `grades`: `{eval, version, actors?, from_pos, to_pos, from_step?, to_step?, value,
    threshold}` from the quality module.
  - Paging: a page is a window of ledger positions cut at a write's end, so a step keeps what it
    consumed and sent; `next: {before, before_step}`, where `before_step` is the session's step
    count before `before`.
- **`view/chat`**: `{as_of, head, labels, steps, dev: {on}, you: {subject, audience}, roles:
  [{name, admits, join, max?}], roots: [{name, agent, kind, instanced, refuses, post}], actors:
  [{id, name, kind, instanced, root}], participants (the overview's), conversations: [{root,
  agent, items}], streams: [{actor, inbox, outbox}], next?: {before, before_step}}`. An item is
  `{id, pos, at, what, kind, session_step?, from_agent?, to_agent?, speaker?, text?, payload?,
  tool?, detail?: {code, reason}}`, `what` said, reply, message, call, held, refused (a
  door's `inbox_refused` row), failed, joined, left.
- **`view/diagnostics`**: `{as_of, head, labels, steps, actors, counts: {turns, failed_turns,
  p95_ms, logs, warnings, errors, exchanges}, turns: [{trace_id, agent, actor, epoch,
  started_at, duration_ms, session_steps, cost_micros, status, node, spans}], logs: [{id, at,
  level, agent?, actor?, msg, epoch?, step?, session_step?, source?, trace_id?, attrs}],
  exchanges: [{ref, kind, at, agent, actor, epoch, session_step, model?, tokens?, cost_micros}],
  deliveries: [{ingress, target, agent, position, delivered, attempts, dead_letters, last_at?,
  last_error?}], next?: {after}}`; `next.after` is the log reader's cursor, present whenever a
  line came. `deliveries` are an operator's (the outbound read's floor): a participant granted
  `ledger.read` reads the rest without them.
- **`view/diagnostics/turns/{trace_id}`**: `{trace_id, spans: [{span_id, parent_id?, name,
  subject?, start_ms, duration_ms, status, session_step?, attributes}]}`; a trace that is not
  the session's is `not_found.trace`.
- **`view/quality`** (on a session): `{as_of, head, labels, steps, quality}`; `quality` is the
  module's `view/quality/sessions/{id}` body, whose grades now carry `threshold` and
  `readable_n` and which gains `evals` (the app's evals by name, *Grade now*'s choice).

### 2. The actor's page

**`view/topology/actors/{name}`** (`name` the actor's id or display name): `{as_of, head,
labels, steps?, spend?, actor, definition_urn, spawned: {step?, at}, turns: {count, failed},
needs, series?, caps?, inbox?, outbox?, bindings, claim?, lifetime, state?, ledger?}`. `actor`
is the topology's row; `spend` the session's with its money cap line only; `caps` the actor's
own cap lines; `inbox: {waiting, messages: [{seq, kind, from_agent?, speaker?, at}], refuses,
refused?}`; `outbox: {by_kind, since?}`; `bindings: {parent?: {id, hears}, children, peers,
subscriptions}`; `claim: {holder, epoch, expires_at?, live}`; `lifetime: {max, idle?,
on_crash, max_retries, retry_wakes, max_lifetime_at?}`; `state: {document, release?, step?}`;
`ledger: {cost_micros, steps, held, failed, recent}` (the newest twenty as `view/ledger` rows).
The parts marked `?` past `steps` are a ledger reader's. The topology's row
(`usecase.SessionActor`) gains `inbox: {waiting}` for a ledger reader.

### 3. The app's sessions

**`view/sessions`** with `state` (comma-separated derived states), `needs_me`, `replays`,
`ingress`, `revision`, `partition`, `outcome`, `opened_within` (24h, 7d, 30d), `text`, `id`,
`limit` (50, at most 500), `after` (the last row's id): `{as_of, head: {env?, name, state,
live?: {ingress, revision, release}, retention: {archive_after_days?, purge_after_days?},
since?}, counts: {running, idle, waiting, parked, closed, archived, needs_me}, facets:
{ingresses, revisions, partitions}, placements, total, rows, next?: {after}, truncated?}`. A row
is `{id, external_id?, state, status, kind, forked_from?, outcome?, needs_me, participants:
{count, newest}, partition?, ingress?, root?, revision, release, placement, spent_micros,
budget_micros?, steps, created_at, last_activity_at?, closed_at?, archived_at?}`. A bound
caller reads its partition's sessions only.

### 4. The environment's Apps and Nodes

- **`views/apps`**: `{as_of, head: {name?, version, health}, apps}`; per app `{name, state,
  sheet_line?, live?: {ingress, revision, release, published_at, published_by?}, last_deploy?:
  {ingress, revision?, at, by?}, ingresses: [{name, kind, public, revision?}], roots: [{name,
  kind, instanced}], sessions: {live, opened_today}, steps_per_second, spent_today_micros,
  turns_today: {turns, failed}, needs_me: {held, failed, parked, webhook, schedule}, items?:
  {sessions, outside}}`; `items` with `?app=`.
- **`views/nodes`**: `{as_of, head, nodes, stores, placements, events}`; per node `{id, state,
  version, hostname, started_at, seen, residents: {turn, idle, held}, claims, sessions,
  placements, process: {cpu, rss_bytes?, heap_bytes, goroutines}, storage, stores, warnings,
  circuits, steps_per_second, leases_lost_1h}`; `cpu` is a share of one core over the
  reflection's five-minute window; `stores: [{kind, backend, reachable, since, bytes?}]` once
  each from the freshest node; `placements: [{name, sessions, apps, nodes}]` from the
  residents; `events: [{id, at, node, kind, fields}]` merged newest first.

### 5. The rest

- **`views/spend`**: `{env?, as_of, window, strip: [{window, spent_micros, prior_micros}] (all
  five), rate: {per_hour_micros, month_to_date_micros, month_projected_micros,
  last_month_micros}, unpriced, chart: {start, bucket_ms, series: [{key, label, buckets,
  prior}]}, apps: [{name, spent_micros, prior_micros}], models: [{provider?, model,
  spent_micros, prior_micros}], truncated?}`. Store-backed from the committed steps of the
  sessions active over the span (each step's cost at its commit time); `1m` is thirty days.
- **`views/settings`**: `{as_of, head, source: {files, booted_at?, changed?: {at, by?, what}},
  providers: [ProviderView + circuits], circuits: [{key, model, state, since, nodes}], prices:
  {version, put?, built_in, rows: [{provider, model, price?, from}]}, access:
  {operator_audiences, audiences: [{audience, scopes, operator, from}], issuer: {built_in,
  chain, tiers}, identities, invites}, tunables: {writable, rows}, reference: {modules,
  features, http_allow, schema_keys}}`; `from` on a price is sheet, built-in, provider or
  unpriced, on an audience default, flag or reserved; `what` is `provider:<name>`,
  `price_sheet` or `tunable:<key>`.
- **`view/deployments`**: `{as_of, head: {env?, name, state, live?, revisions}, window,
  ingresses, roles: [{role, admits}]}`; per ingress `{name, note?, kind, public, system,
  target: {kind, routes: [{via?, revision?, release?, weight?}]}, entrances: {all, roots},
  outbound?: {kind, host?, dead_letters, since?, last_error?}, traffic: {open, opened_today,
  steps_per_second}, created?, moved?: {at, by?, from?, to?}, log, pending?: {to?, removed?,
  staged_by?, staged_at}, schedules: [{name, spec?, root?, overlap, paused, armed, next_at?,
  last?, failing}]}`.
- **`view/spend`** (an app's), `cut` one of actor (default), model, revision, ingress,
  partition, quality: `{as_of, head: {env?, name}, window, cut, strip, rate, unit: {median_micros,
  p95_micros, per_turn_micros, sessions, turns} (each {value, prior}), quality: {spent_micros,
  prior_micros, components}, cap_hits: {lines: [{kind, counter, actor?, limit, sessions}],
  sessions}, limits: {revision?, budget?, steps?, caps, actors}, split: {model_micros,
  tool_micros}, unpriced, chart, rows: [{key, label, spent_micros, prior_micros, tokens_in,
  tokens_out, calls}], tools: [{name, calls, spent_micros}], top: [{id, external_id?, revision,
  actors, steps, spent_micros, capped, live, per_step_micros}], truncated?}`.
- **`view/revisions`**: `{env?, as_of, app, draft?, unpublished: [{version, created_at,
  created_by?}], revisions, keys: {in, keys}, truncated?}`; a revision `{number, release,
  published_at, published_by?, note?, labels, ingresses, sessions: {pinned, running}, changes:
  {added, changed, removed, release?: {from, to}, first?}, warnings}`; the draft `{base_revision,
  base_moved, release?, next, staged_by?, staged_at, note?, changes, warnings, blocks,
  ingress_moves: [{ingress, from?, to?}]}`.
- **`view/compare`**: `{env?, as_of, app, a: {revision, release}, b, keys: [{key, change, from,
  to}], files?: [{path, change, plus, minus, diff}]}`, credentials redacted.
- **`view/settings`** (an app's): `{env?, as_of, app, state, live?, latest?: {revision,
  published_at, published_by?}, document: {version, updated_at, updated_by?}, keys: [{key,
  value, pinned?, default?, origin, set_by?, since}], capabilities? (the `view/capabilities`
  body), schedules}`; `origin` environment or override.
- **`view/quality/evals/{eval}/grades`** (the evals matrix's cell): `{as_of, eval, version,
  revision, window, threshold, readable_n, cell: {mean, n}, items, next?}`; an item is the eval
  page's grade row with `checks: {passed, failed}` and `partial?`.

### 6. The gaps in the served views

- **The environment's name**: a node option, `arbor.WithEnvironmentName(name)`; `views/home`'s,
  `views/apps`', `views/nodes`' and `views/settings`' head carry it as `name`, every other view
  as `env` (the session head, the app heads, `views/attention`, `views/spend`, revisions,
  compare, the app's settings). The node flag is `--env-name <name>` (env `ARBOR_ENV_NAME`,
  `arbor.Config.EnvName`; the option on Deps wins when both are set), added at the merge.
- **`view/overview`**: a held call's `session_step` (the step whose write requested it, when the
  tail holds it).
- **`views/home`**: `needs_me[].may_answer`, judged against each session as the session's view
  judges it (also on the app overview's needs and `views/apps`' items).
- **The app's `view/overview`**: `sheet: {release?, revision?, line, markdown}`, the capability
  sheet of what latest runs.
- **The catalog views** carry `as_of`; `view/configuration`'s nodes carry `origin` (defaults,
  environment, overrides) on the draft and on a revision while the documents are still what it
  pinned; `view/releases`' `check` is `{blocking, warnings}` (`usecase.CheckCounts` had no json
  tags). `httpapi.TestEveryViewFieldIsTagged` fails the next view field without one.

### Where a name differs from §6.1's proposal, and why

| Proposal | Served | Why |
|---|---|---|
| `view/ledger?before=<session_step>` | `?before=<pos>&before_step=<n>`, `next: {before, before_step}` | a session step names no position: only a count of the steps before it would, which no store answers; the cursor carries the count |
| `rows[].call?` (one) | `calls: []` | a step may record several calls |
| `actors[].spawned_step`, `closed_step` | also `created_at`, `closed_at`; the steps only when the page holds them | a step is numbered only on the page it is read on |
| `roots[].post: "messages.post"` | `"roots.post"` | a post to a root by name is `roots.post`; `messages.post` addresses an actor id |
| `dev: {on, act_as}` | `dev: {on}` | dev tokens are minted, never listed |
| chat `participants[].root` | absent | a participant row names no root |
| diagnostics `counts.errors` | `failed_turns` for the turns; `errors`, `warnings` for the log lines | two different counts under one name |
| `deliveries[].target`, `host` | `ingress`, `target` (the URL as pinned) | the outbound read keys a delivery by its ingress |
| sessions `participants: {count, recent}` | `{count, newest}` | the three who joined last: who was active last needs every row's ledger |
| sessions `row.forked_from: {session, at, step}` | `{session, at, as_of?}` (`domain.ForkOrigin`) | the fork step needs a ledger count per row |
| nodes `state` up, stale, lost | up, stale | telling lost needs the agents' lease holders against the node's residents |
| deployments `entrances.roots[].root`, `roles` | `name`; no roles per root | an ingress does not narrow the roots; the role map is the app's (`roles`) |
| deployments `outbound.target` | `kind` (and `host`, `last_error`) | the target is the ingress's |
| app spend `cap_hits.lines[{key, counter, action, at, count}]` | `{kind, counter, actor?, limit, sessions}` | the lines the window's sessions reached (cap lines read against their meters); the `cap_reached` entries with their times are outbox rows a snapshot does not read |
| app spend `limits.{budget, steps, caps}` flattened with `key` | the settings' own shapes (`BudgetConfig`, `StepsConfig`, `[]Cap`, `actors: {definition: caps}`) | the console names the key from the shape |
| settings `providers[].breaker {state, since}` | `providers[].circuits` and a top-level `circuits` | the breaker's keys are an endpoint hash and a model, so a provider's circuits are told by model id |
| settings `reference.modules[].kind, operator` | `{name, kind: resource}` | `domain.ModuleInfo` lists the resource modules, without host modules or an operator flag |
| session quality's fields at the top | under `quality` | the module's body as it is, beside the head |

### Left out, and why (each a read that does not exist yet)

- `view/ledger/{step}` and `/trace` (§5's drawer reads): not in §6.1's proposals this pass
  (`view/ledger/{step}` served by the fix pass, 2026-11-10).
- `?follow=true` on `view/ledger` and `view/chat`: the ledger read's follow serves the tail.
- Ledger rows' kinds bound, remembered, closed (the row's one word): the rows carry
  `bound`, `remembered`, `changed` and `closed` since H2; `kind` keeps its words.
- Chat `attachments` (no attachment shape in the domain), `active` (the console judges it
  from `last_active_at`).
- Diagnostics: spans of turns another node ran (each node's telemetry store keeps its own; no
  fleet-wide span read exists).
- The actor's claim's `since` (not kept). Its inbox's and outbox's counts by kind are the
  tail's (500 rows): a count of an actor's own ledger by kind is no read any store has, and
  a cheap one would be a new `Ledger` method (the 43rd of `domain.CoordinationStore`, on
  every store, the router, the stress model and the fault harnesses), left for a decision
  of the owner's; its whole-life entries and steps are `ledger.totals` since H1.
- Nodes: process `series` (a reflection holds the latest numbers); a placement's own store
  where a Go main routes placements to several (`store/routed`): a node reports its kernel
  store, not the router's table.
- Deployments: observed shares per route (no telemetry read of the ingress and revision facets
  is wired).
- Revisions: a revision's file count against its parent.
- The app's settings: a key's type and its setter beyond the document's last put, placement.
**A flake seen once on CI (2026-11-10, run 42731773587, the web job):**
`src/features/apps/configuration/ConfigurationJSON.test.tsx` > "is the live configuration when
there is no draft" timed out in its first `waitFor` on a loaded runner; it passes locally three
times in a row and nothing of that pass touched the page or its routes. The test waits with
`waitFor`'s default timeout on the first render over mocked routes; a loaded runner can miss it.
The next run failed the same way in `RevisionPage.test.tsx` (its `findByRole` at 1.9 s), so the
cause is the runner, not a page: CI's suite takes 92 s where a laptop takes 27 s. One edit under
`web/`, listed here as the rule asks: `web/src/test/setup.ts` sets testing-library's
`asyncUtilTimeout` to 5 s (a bound, not a wait; a passing test returns as soon as its condition
holds). The runtime side changed nothing either page reads.

## The workspace and the coding module (2026-11-09, `docs/2026-11-09-design-coding-tools.md` W1)

A workspace is an actor (the SDK's `workspace`, `docs/model.md` §3.7) over a clone of a
repository; the coding module (§3.4 "Coding") serves it. The console has nothing for it:

- **The workspace actor's card.** Read its projection's `arbor.coding.workspace`:
  `{repo, local?, branch, head, dirty, processes: [], error?, closed?}` (`processes`
  filled since W2, below). Show the repository (an alias, or "local"), the branch, the
  head (short), dirty, and `error` when the open was refused. The manifest flags the
  definition (`agents.<name>.workspace: true`); the agent rows on the session and
  ledger reads carry no flag yet (the definition URN's name is `workspace`, the
  projection key is the reliable mark). The module's route `GET
  /v1/apps/{app}/m/coding/workspaces?session=` (`coding.read`) lists the rows `{actor,
  name, repo, local, branch, base, head, state: open|forked|closed|pruned, origin,
  opened_at, closed_at}`, never a node path.
- **The events on the ledger view.** The workspace's outbox entries, one per operation:
  `coding.open {repo, local, remote, branch, base, head}`, `coding.read {path, hash,
  from, to, lines}`, `coding.write` and `coding.edit {path, before, after, diff,
  diff_truncated?, diff_ref?, bytes?, lines?, created?, replaced?, tier?, drifted?}`
  (render the diff; past 64 KiB `diff_ref` is a blob under the app's coding home),
  `coding.commit {hash, message, branch, paths?}`, `coding.checkout {ref, head, branch,
  checkpoint?, saved?}`, `coding.push {branch, head, repo}`, `coding.checkpoint {hash,
  reason, branch}`, `coding.close {reason, checkpoint?}`, and `coding.result {op, ok,
  result | error}` (the answer to a participant's or an operator's post). The agent's
  side is ordinary held calls: `ws_<op>` with `call_waiting` reason `external` (and
  `approval` first for `ws_push`), then `call_settled`.
- **The operator's verbs.** `POST /v1/apps/{app}/m/coding/workspaces/{actor}/ops?session=`
  (`coding.write`) with `{kind: status|log|diff|checkout|push, ...}` answers 202
  `{message_id, seq}`; the answer is the workspace's next `coding.result`. The CLI:
  `arbor session workspace list <session>`, `arbor session workspace
  status|log [n]|diff [path]|checkout <ref>|push <session> <name>`.
- **Settings.** The configuration's new `coding` section (Access group of the
  reference): `coding.repo.<alias>.{url, ref, auth, push}` (auth a reference only),
  `coding.workspace.local`, `coding.sandbox`, `coding.paths.deny_read`,
  `coding.check.<language>`, `coding.keep`, `coding.checkpoint` and W2's keys. A
  revision of a bundle with `uses.coding` and no repository is blocked (`coding.repo`
  required); `coding.sandbox: none` is a warning (`sandbox_off`) the environment's
  attention view should show.
- **The fixture this change rewrote**: `web/src/test/fixtures/apps.operator.json` (the
  quality app's build hash moved with the SDK; `ARBOR_WRITE_FIXTURES=1`), the only
  edit under `web/`.

## The workspace's shell, processes, sandbox and browser (2026-11-10, `docs/2026-11-09-design-coding-tools.md` W2)

W2 of the coding toolset (§9 "W2" of the brief). The console has nothing for it yet:

- **Processes on the workspace card.** The projection's `arbor.coding.workspace.processes`
  is now filled: `[{id, command, state: running|exited|killed|lost, exit?, ports?,
  started_at, ended_at?, reason?, output_ref?}]`. Show each running one with its ports
  (a dev server: `http://localhost:<port>` opens on the same machine), an ended one with
  its exit and reason. The module's route `GET /v1/apps/{app}/m/coding/workspaces?session=`
  carries the same `processes` on each row. An operator kills one with `POST
  …/workspaces/{actor}/ops?session=` `{kind: "process", action: "kill", id}` (also
  `list`, `output`; never `wait`), as `arbor session workspace
  processes|kill <id> <session> <name>` does.
- **The ledger view's new entries.** `coding.exec {command, cwd, exit, chars, tail,
  sandbox, timed_out?, output_killed?, output_ref?, network_refused?}` (a command: render
  its tail; `output_ref` is the whole output, an artifact under the app's coding home
  `coding~<app>~outputs`), `coding.process {processes: [view]}` (a process's transition:
  started, listening, ended), `coding.browser {tool, url?, screenshot?, mime?}` (a
  browser operation; `screenshot` is an image artifact under the same home: show it
  inline). The workspace's inbox now takes `{kind: "coding.process"}` posts from the
  coding service (the watcher's notice): render them as the service's, not a person's.
  A tool result may carry parts: a `function_call_result` item whose `output` is an
  array `[{type: input_text, text}, {type: input_image, image: {artifact, scope, mime}}]`
  (the screenshot by its handle, read from `scope`'s artifacts).
- **Held calls.** `ws_shell` may wait for approval first (`call_waiting` reason
  `approval`, its prompt names the command and the rule); an approval holds for the
  session. `ws_process` with `wait` is an `external` hold that may last minutes (the
  dev server's start).
- **The node's sandbox and browser.** The node's reflection (`GET /v1/admin/nodes`)
  carries `coding: {sandboxes: [{name, available, reason?}], allowed: [...], auto?,
  browser?}`: show what `auto` resolves to (empty: no sandbox can run, every command is
  refused) and the browser runtime. A node that allows `none` carries the warning
  `coding_sandbox_none`.
- **The environment's attention.** The requirements check warns `coding.trifecta`
  (`trifecta`: the workspace reads untrusted content, holds a credential by reference
  and can reach out; cleared by `coding.trifecta: acknowledged`) beside `sandbox_off`.
  `coding.sandbox` is now `auto|seatbelt|bubblewrap|none` (was `required|none`).
- **The fixture this change rewrote**: `web/src/test/fixtures/apps.operator.json` (the
  quality app's build hash moved with the SDK, 0.3.9; `ARBOR_WRITE_FIXTURES=1`), the
  only edit under `web/`.

## Console views of 2026-11-09: the session's, the environment's, the app's overview (the console agent's handoff, items 1 to 5)

The console agent's handoff of 2026-11-09 asked for five things, in its order; this is
what landed for each, the routes and shapes, and every place a name on `main` won over
the design-kit mocks (`web/src/design/data/{views,appViews,topologyViews,envViews}.ts`).
Every view is one use case composing the reads (`usecase/session_views.go`,
`usecase/env_views.go`, `usecase/app_overview.go`, `usecase/activity.go`) with a thin
handler (`httpapi/console_views.go`); nothing in `web/` reads any of it yet (the gate
rewrote one fixture, `web/src/test/fixtures/costs.operator.json`, for the costs read's two
new fields). Wire names are snake_case as every route's are; instants are RFC 3339;
money is micro-dollars (`*_micros`).

### 1. The session's views and the environment's home

- **`GET /v1/apps/{app}/sessions/{id}/view/overview`** (`view.session.overview`; a session reader,
  as `GET /v1/apps/{app}/sessions/{id}`). Body `{as_of, head, labels, spend?, steps?, needs_me,
  errors?, participants, actors, activity}`. The parts marked `?` are a ledger reader's
  (an operator, a role granted `ledger.read`) and absent for anyone else, as on the reads
  behind them; a participant's view makes no costs or ledger read.
  - `head`: `{id, external_id?, app, release, revision, ingress?, partition?: {name,
    mode}, placement, status, state, kind, created_at, closed_at?, elapsed_ms,
    last_activity_at?, forked_from?: {session, at, step}, outcome?: {status, end_reason,
    summary?, artifacts?}, successor?}`. `state` is one word: `running` (a turn is open),
    `waiting` (a call is held on a human), `idle`, `parked` (a root is parked),
    `closing`, `closed`, `archived`.
  - `labels`: `[{key, value}]` by key.
  - `spend`: `{spent_micros, budget_micros?, series, mode, on_exhausted, cap_lines}`;
    `series` is the spend after each step of the tail, oldest first, ending at
    `spent_micros`; `cap_lines` as on the costs read (item 2).
  - `steps`: `{count, turn?: {agent, actor, epoch, step, session_step, receiving}}`:
    the session's step count (the meter's `steps`) and the newest step's turn.
  - `needs_me`: oldest first, each `{kind, agent, actor, routes, …}`: `held` (`call_id,
    tool, reason, arguments?, params?, prompt?, to?, requested_at, expires_at,
    may_answer`, `routes: {answer: "call.answer"}`), `failed` (a park whose retry wakes
    are spent: `reason, error, step, at, retry_attempt`) and `park` (`reason, error, step,
    at`), both with `routes: {unpark: "agent.unpark", caps: "caps.set"}`.
  - `errors`: `{count, since}`: the tail's `turn_crashed`, `model_failure`,
    `guardrail_block` and `budget_denied` rows, since the tail's oldest row.
  - `participants`: `[{id, subject, audience, role, name?, joined_at, left_at?,
    last_active_at?, you?}]`, present or left; `last_active_at` is their newest message
    in the tail.
  - `actors` (the mini topology): see the topology's actor below, without `recent`.
  - `activity`: the tail's newest 50 rows, newest first: `{pos, at, entry, kind?,
    from_agent?, to_agent?, epoch?, step?, session_step?, cost_micros?, final?, mark?}`;
    `mark` is `held`, `failed`, `park`, `cap` or `refusal` where the row is one.
  The tail is the session ledger's newest 500 rows (`usecase.SessionViewTail`).
- **`GET /v1/apps/{app}/sessions/{id}/view/topology`** (`view.session.topology`; the same access).
  Body `{as_of, head, labels, spend?, steps?, actors, edges, entry?, flows}`.
  - `actors`: every actor, roots first, each child after its parent's earlier children:
    `{id, name, definition, kind (agent | actor | relay), instance_key?, instanced,
    parent_id?, status, receiving, epoch, needs? (held | failed | park), held? (the held
    calls' tools), retry?: {attempt, of, exhausted?, reason?, due_at?}, says?: {status?,
    summary?, phase?, waiting_on?, refused?: {count, role, at}}, spend?: {own_micros,
    inclusive_micros, calls, tokens_in, tokens_out, steps}, last?: {session_step, at},
    recent? (its newest five steps in the tail: {session_step, epoch, step, final, at,
    cost_micros, consumed}), traffic?: {sent, received}, created_at, last_turn_at?}`.
    `says.waiting_on` and `says.refused` are a ledger reader's.
  - `edges`: `[{kind, from, to, via}]`: `peer`, the bundle's edges between root rows
    (`via` `@root:<def>`), and `subscription`, a binding the definition or the behavior
    made (a spawn's is the tree's), `via` its types or `outbox` (a ledger reader's).
  - `entry`: `{agent, ingress?}`: the session's entry root and the ingress it came
    through.
  - `flows`: the tail's messages by direction, `[{from, to, count, per_minute, kinds}]`,
    `from`/`to` `""` the outside, `per_minute` over the tail's span.
- **`GET /v1/admin/views/home[?tz=<IANA zone>]`** (`views.home`; operators, `admin:read`).
  Body `{as_of, head, apps, sessions, needs_me, spend_today, turns_today, steps, nodes,
  recent, new}`. The day begins at midnight in `tz` (none: UTC; a zone that is not one is
  `req.invalid.params`).
  - `head`: `{version, health (healthy | degraded), stores, started_at?}`: the newest
    version a fresh node runs, degraded when a node is stale or a store unreachable, the
    stores as the freshest node probed them (item 3), the oldest fresh node's start.
  - `apps`: `[{name, state, live, needs_me, spent_today_micros, ingress, revision?,
    release?}]` in the catalog's order; `state` is `serving` (the `latest` label names a
    revision) or `unpublished`.
  - `sessions`: `{live, opened_today, truncated?}`.
  - `needs_me`: the session items above across apps, each with `session`,
    `external_id?` and `app`, oldest first.
  - `spend_today`: `{spent_micros, prior_micros, hourly}`: since the day began, the day
    before to the same time, the hours so far (index 0 the day's first).
  - `turns_today`: `{turns, failed}`: final steps, and `turn_crashed` facts.
  - `steps`: `{today, per_second}`: steps committed, and the rate over the last minute.
  - `nodes`: `[{id, state (up | stale), version, sessions, claims, seen, started_at}]`.
  - `recent`: the ten newest changes across apps, `[{app, kind (publish | deploy),
    ingress?, target?, revision?, release?, at, by?}]`.
  - `new`: no app yet.
  The day's figures are store-backed (every node's sessions): the sessions running now
  and those created or closed since the day before began, at most 1000 of them
  (`sessions.truncated` says the bound was met), each read whole once; an archived
  session's steps are in its archive and count nothing.

### 2. The session read's eight fields

On `GET /v1/apps/{app}/sessions/{id}` unless named; each a domain or use case change with its test.

1. `session.outcome: {status, end_reason, summary?, artifacts?}` on a closed or archived
   session's read (`domain.OutcomeOf`: the close's last outbox entry), absent while open.
2. `session.forked_from.step`: the fork point as a step of the origin (the steps the
   origin had committed at `at`, counted from the fork's own copies:
   `domain.ForkStepCount`), beside `{session, at, as_of}`; absent on an archived fork.
3. `agents[].retry.of`: the attempt allowance (`lifetime.retry_wakes`).
4. On a park that spent the retry wakes: `agents[].parked.retry_attempt` and
   `.retry_exhausted`, and `agents[].retry: {attempt, of, exhausted: true, reason,
   error}` (no `due_at`); a pending retry is as before with `of`.
5. `agents[].waiting_on`: the children a pending join waits on, by id (the projection
   carries the join now: `domain.AgentProjection.Join`); a ledger reader's.
6. `agents[].inbox.refused: {count, role, at}`: what the inbox control turned away
   while it stands. The door records a refused post as an `inbox_refused` platform
   message to the actor (the refused words are not kept); the host counts it at the
   start of the actor's next step, with no receive, on its control
   (`domain.InboxState.Refused`), a committed fact of the actor's state. At most one
   record waits per actor (`domain.InboxRefusalID`): refusals while one is pending are
   refused but not counted, so `count` is a floor of the posts refused, one per step
   that took a record, and `role`/`at` are the last counted one's. No `inbox` entry is
   written for a count; accepting everyone ends the control and its tally.
7. `GET /v1/apps/{app}/sessions/{id}/costs` carries `on_exhausted` (`finish`, the default, or
   `refuse`).
8. The costs read carries `cap_lines: [{kind, counter, scope?, limit, used, soft?,
   wrap_up?, thresholds}]` (`domain.CapLinesOf`): every cap of the session and its
   actors read against its counter. `kind` is `money` (the session's cost cap: with a
   pool, `limit` the pool, `soft` the conserve line, `wrap_up` the wrap-up line),
   `steps` (the steps cap: `limit` its stop, `soft` its tell), `counter` (a session cap
   on another counter), `actor` and `subtree` (an actor's caps, `scope` the actor);
   otherwise `limit` is the lowest refuse or stop (none: the highest threshold) and
   `soft` the lowest notify or tell below it.

### 3. `GET /v1/admin/views/attention`

(`views.attention`; operators.) Body `{as_of, items}`, oldest first, each `{kind, app?,
since, count?, last_at?, last_error?, …}` by kind:

- `webhook`: `{ingress, count, sessions, since (the first), last_at, last_error,
  last_status?}`: the outbound module's dead letters to an app's ingress over the last
  seven days, from a new store query, `outbound.Store.DeadLetters(since)` (memory,
  SQLite, Postgres; the contract suite's `DeadLetters` scenario): the dead attempts
  joined to their cursors, grouped by app and ingress.
- `schedule`: `{schedule, count (the streak), since, last_at, last_error}`: a schedule
  whose newest firings failed in a row, counted back through its log
  (`schedules.FailingStreak`, `Module.Failing`).
- `provider`: `{circuit, state (open | half_open | throttled), since, nodes}`: a model
  circuit not closed on a fresh node. The breaker's state-change hook pushes it into the
  node's reflection: `nodes[].circuits: [{key, state, since}]` on `GET /v1/admin/nodes`.
- `node`: `{code, reason, since, nodes}`: a node's warning, its first-seen time on the
  reflection now (`warnings[].since`: when the node's run began raising it).
- `store`: `{store (coordination | ephemeral | artifact), backend, since, count (failed
  probes), last_error, nodes}`: a store a fresh node cannot reach. Every node pings each
  store on its reflect tick, on the injected clock, and its reflection carries
  `stores: [{kind, backend, reachable, since, errors, last_error?, checked_at}]`
  (`since`: when it last became reachable or not).

### 4. `GET /v1/admin/apps/{app}/view/overview[?tz=]`

(`view.app.overview`; operators.) Body `{as_of, head, ingresses, roots, sessions,
needs_me, spend_today, turns_today, steps, deployments, draft?}`.

- `head`: `{name, state, live?: {ingress, revision, release, published_at,
  published_by?}, revisions, releases, since?}`: `live` the revision the `latest` label
  names and its publish; `since` the first revision's publish.
- `ingresses`: `[{name, kind, target, public}]`; `roots`: the roots the `latest` release
  exposes (the Open a session verb's choices).
- `sessions`: `{count, opened_today, rows, truncated?}`, `rows` the first 20 live
  sessions, most recent activity first: `{id, external_id?, state (running | waiting |
  idle | parked), waiting, participants, spent_micros, created_at, last_activity_at?}`.
- `needs_me`, `spend_today`, `turns_today`, `steps`: as the home's, scoped to the app.
- `deployments`: the ten newest ingress moves, `[{app, kind: deploy, ingress, target,
  revision?, at, by?}]`.
- `draft`: `{version, changes, staged_by?, staged_at}`, `changes` the draft review's
  change count; absent with no draft.

### 5. The two corrections

- The steps counter exists: `arbor.meter.steps` counts every committed step (beside
  `arbor.runtime.step.duration_seconds`); `docs/2026-11-08-design-console-views.md` §3 and §6 said it did
  not, and are corrected. `2026-11-07-design-console-pages.md` §3.1 (on `design-kit`) says the same and is
  the console agent's to carry. The home's `steps` are store-backed, not the metric.
- Caps, the budget and the steps cap are revisioned settings keys (`app.caps`,
  `app.budget`, `app.steps`, home `any`), read and staged through a revision's
  configuration tree and the draft, never the app's environment document that the
  Settings page shows; the cards that send caps to the app's Settings should send them to
  Revisions. `docs/2026-11-08-design-console-views.md` §4 says so now.

### Where main's name won over a mock's

| Mock (design-kit) | Main | Where |
|---|---|---|
| camelCase fields (`asOf`, `needsMe`, `lastActivity`, …) | snake_case (`as_of`, `needs_me`, `last_activity_at`) | every view |
| `head.opened`, `head.elapsed` | `created_at`, `elapsed_ms` | head |
| `head.label` | `external_id` (a session has no name of its own; its labels are listed) | head |
| `head.environment` | absent: the node knows no environment name (the CLI's `--env` and the console's own) | head |
| `head.replayOf: {session, step}` | `forked_from: {session, at, step}` | head |
| `outcome.reason` | `outcome.end_reason` | head, session read |
| `SessionState` running · idle · parked · closed · archived | adds `waiting` and `closing` | head.state |
| `spend.spent`, `cap` | `spent_micros`, `budget_micros` | spend |
| `spend.caps[]` `SpendCap {kind, scope, limit, used, soft, wrapUp}` | `cap_lines[]` (`caps` is the raw caps already), `wrap_up`, plus `counter`, `thresholds`; kinds add `counter` | spend, costs read |
| `steps.turn.number` | `epoch` (the kernel's turn), plus `step` and `session_step` | steps |
| needs-me `call`, `args`, `since`, `step` (held) | `tool`, `arguments`, `requested_at` | needs_me |
| needs-me `schema` (the answer's JSON Schema) | `params` (the call's declared params); the answer's result schema is not on a held call | needs_me |
| participant `identity`, `seat`, `joinedAt`, `active` | `subject`, `role`, `joined_at`; no `active` (the console judges it from `last_active_at`) | participants |
| `TopologyNode.tone`, `state` words | `status` and `receiving` (the console words and tones them) | actors |
| `own`, `inclusive`, `calls`, `tokens` | `spend: {own_micros, inclusive_micros, calls, tokens_in, tokens_out, steps}` | actors |
| `firstStep`, `lastStep`, `lastAt` | `created_at`, `last: {session_step, at}` | actors |
| `ActorSays.refused {count, last}` | `refused {count, role, at}` | says, session read's `inbox.refused` |
| `TopologyActor.doing` (a sentence) | structure: `receiving`, `epoch`, `held`, `says.waiting_on` | actors |
| `inbox`, `outbox` (counts) | `traffic {sent, received}` over the tail; the inbox's waiting count is not read | actors |
| `TopologyEdge.via` `outbox` | `outbox` or the binding's types | edges |
| `entry.actor` | `entry.agent` | topology |
| `ActivityItem.head`, `detail` (sentences) | structure (`entry`, `kind`, `mark`, …) | activity |
| `gradedBy`, `memory.notes`, `documents.count` | not served: the quality and memory modules' and the artifacts module's views own them | overview |
| `AppState` serving · paused | serving · unpublished (no ingress pauses on main) | apps, app head |
| `EnvNodeState` up · quiet · lost | up · stale (the fleet listing's verdict) | nodes |
| `AttentionItem.what` (a sentence), `routes.open` (a console path) | the structure each kind carries; the console writes the sentence and the path | attention |
| `sheet` on the app overview | not in the view: `GET /v1/admin/apps/{app}/sheet` (`sheet.get`) | app overview |

Also fixed: five of the six catalog views (`view/drift`, `view/capabilities`,
`view/releases`, `view/release-tree`, `view/release-diff`) were not wired on a real node
and answered `unavailable.views`; they are now.

## The P2 pass (2026-11-09)

**The partition claim on the operator-wide routes (row 1).** A token bound to a partition
is refused (`403 auth.forbidden`, detail `{field: "partition", code: "partition_claim"}`)
on every operator route that names no session and no partition: traces by a trace or an
agent id, metrics, stats, views, the fleet, the catalog and its writes. The session
listing, the partitions' listing and the explicit open narrow to the claim as before;
`GET /v1/admin/traces?session_id=` admits a bound token for a session in its partition.
A token without a claim sees no change, and the console signs in with one, so nothing in
`web/` changes; a console that ever holds a bound token should hide those pages.

**A script tool's sends ride its call's checkpoint (row 2).** No wire shape changes: a
message, a spawn or a close a script tool's handler makes is now committed by the step
that journals the call (a non-final step), as a Go tool's are, not by the turn's final
step. A timeline that groups a turn's rows by step shows them under that step, and a
child spawned by a tool appears mid-turn.

**Every priced call is named on a step's calls (row 3).** A ledger step's `cost.calls`
(`GET /v1/apps/{app}/sessions/{id}/ledger`) now lists, after the items' calls, a record for a model
call a signal cut (`{kind: "llm", name: "<model> (redirected)" | "<model> (interrupted)",
cost: unpriced}`) and for an extension's cost outside a tool call (`{kind: "ext", name,
cost}`: a hook's `ctx.cost`, a host module's report). `kind` gains `ext`. The step's
`notes` carry them as `loop.cost_call`. A cost cell that lists a step's calls should show
`ext` beside `llm` and `tool`.

**`ctx.call(name, fn)` hands `fn` its key (row 4).** SDK only: `fn({ idempotencyKey })`.
No route changes; the console is untouched.

**A listener's binding names its heard kinds (row 5).** A wiretap's binding types carry
`heard:<kind>` for each inbound kind instead of `heard` (`GET` of a session's bindings,
wherever the console shows a binding's types, shows them so). Its deliveries are the heard
entries of those kinds alone.

**`call_settled`, call_waiting's counterpart (row 8).** When a held call is decided the
outbox (read and follow) and the root's SSE tail carry an entry of kind `call_settled`,
`{call_id, tool, reason, agent_id, settled, to?}`, `settled` one of `approved`, `denied`,
`answered`, `timed_out`, for everyone; `@arbor/client` yields it as a `call_settled` frame.
The console's chat pane would show it as a system row today (`ChatPane.tsx` treats any
other kind so); it should instead clear the waiting call it names, and the timeline and
the ledger pane could give it the `call_waiting` glyph's closing mark.

**A spawn's first message has the id `spawn:<child>` (row 9).** The boot (or whatever
first message a spawn sends) of a child is stored with the id `spawn:<child id>` instead
of the id its sender chose; the ledger and the outbox show it so. Nothing in `web/` reads
a message's id for its meaning.

**A force on the archive and the purge (row 10).** `POST /v1/admin/sessions/{id}/archive`
and `DELETE /v1/admin/sessions/{id}` take `?force=true` (a boolean; anything else is
`req.invalid.params`): an outbound target that still owes entries drops them, a row on its
cursor log (`GET /v1/admin/sessions/{id}/outbound` `attempts`, error "dropped: an operator
forced …"), instead of the refusal `409 conflict.outbound_undelivered`. The session page
could offer "Archive anyway" / "Purge anyway" on that refusal, behind a confirm that names
the targets and positions from its details.

**A self-terminate leaves one terminate (row 11).** An actor that ends itself has one
`terminate` message in its ledger (`{"reason":"resolved"}`), not that one and a
`{"reason":"terminated"}` of the kernel's. A timeline counting terminates sees one.

## Erase by partition; CORS (2026-11-09, P1 small features F5, F1)

`POST /v1/admin/apps/{app}/partitions/{key}/erase` (`admin:write`) erases a partition
whole: every session of it purged, then the modules' partition state (its notes, its
artifact instances). It answers `{app, partition, sessions: [ids], blobs}`; a session of
the partition that has not ended refuses it with `409 conflict.partition_running`, one
detail per running session (`{field: "sessions", code: <status>, value: <id>}`), and
nothing is removed. The partitions page (`GET /v1/admin/apps/{app}/partitions`) could
offer Erase on a row whose running session count is zero, behind a confirm that names
what goes, listing the running sessions from the refusal otherwise. Nothing in `web/`
calls it yet. CORS changes nothing for the console, which is served from the node's own
origin and is always allowed.

## A node's warnings; identities:write (2026-11-09, P1 small features F2)

A node's reflection carries `warnings` (`[{code, reason}]`, omitted when none) on every
row of `GET /v1/admin/nodes`, and `GET /healthz` with an `admin:read` credential answers
`{"status": "ok", "warnings": [...]}` (the plain probe still answers `ok`). The one code
today is `dev_secret`: the node runs managed identities (`--auth users`) on the
development token secret, so anyone can forge a token. The fleet page could show a
warning badge on such a node, and the identities page a banner when the node it talks to
carries it. The invite, revoke and reissue routes are declared `identities:write` now
(`admin:write` implies it), so a control the console gates on `admin:write` for them
should gate on `identities:write` held or implied. Nothing in `web/` reads the field
yet.

## A step's and a commit's latency; a histogram's buckets (2026-11-08, load test R2)

Two runtime histograms: `arbor.runtime.step.duration_seconds` (each committed step, from
the turn's previous commit or its Receive to its own commit) and
`arbor.runtime.commit.duration_seconds` (the store's call), with the node's dims. `GET
/v1/admin/metrics` now carries a histogram's `bounds` and `buckets` (its count in each
bucket since the node started, one more than the bounds) beside `value` (its sum) and
`count`. The steps counter the hub wants (`docs/2026-11-08-design-console-views.md` §6 lists it as a gap)
already exists: `arbor.meter.steps`, one per committed step. Nothing in `web/` reads the
new fields yet; the runtime view could show step and commit p50/p99 beside turns per
second.

## A candidate's promote begun (2026-11-08, review R1 §3.2)

A candidate carries `promoting` (`QualityPromotion`: `{at, by?, from}`) while a promote
of it is begun and not yet recorded: written before the draft is staged, cleared when
the experiment records the conclusion. It is the server's retry state (a promote whose
record failed after its draft was staged finishes on the retry), so it shows only
between a failed attempt and its retry. The gate forced the type, and only the type:
`promoting?: QualityPromotion` on `QualityCandidate` and `QualityCandidateView` in
`web/src/infra/quality.ts` (the mirror test, `TestConsoleQualityTypesMirrorTheModule`).
Nothing renders it yet; a candidate's card may say "promote in progress" with its
`from`, and the conclude button resends the same promote.

## A run cell's transcripts outlive its replays (2026-11-08)

A replay's row (`replay.transcript`) and a case cut from a session (`case.transcript`)
keep the transcript a judge reads (`match.Transcript`: the session's steps one a line,
the window between `=== The part to judge begins` and `=== The part to judge ends`): the
replay's from its point to its end, rendered when it is graded (a repeated cell's first
repeat's); the case's original as it stood when the case was cut (its slice, else
everything past its point). Each is at most 64 KiB (`quality.MaxKeptTranscript`): past
that the head is cut at a line, the first line and a line saying how many bytes were cut
kept before the end. The cell view (`view/quality/runs/{run}/{case}/{arm}`) gives each
transcript a `text` (the row's) and `gone: true` once its session is purged, when its
`steps` are empty; `first_divergence` stands on the row's compare; `diff` is empty unless
both sessions stand. The console shows `text` (monospace, the marks as the window's
edges) when `gone`, and may offer it beside the steps otherwise. Types:
`QualityTranscript.text?`, `.gone?`, `QualityReplay.transcript?`, `QualityCase.transcript?`
in `web/src/infra/quality.ts` (added; nothing reads them yet).

## Quality, second design (wave 3): monitors, finding matches, the live views (2026-11-08, `docs/2026-11-08-design-eval-v2.md` §10)

This wave serves the rest of `docs/2026-11-08-design-console-views.md` §4.1 and §5's `view/quality` on a
session; the console's pages for them are unbuilt. `web/src/infra/quality.ts` changed only
where `quality_console_test.go` holds it to the module (the grade source's `monitor` kind
and field, the case source's `hit` with a new `QualityHitRef`, the eval's `threshold` and
`readable_n`); the new shapes below are not in it yet.

**What each view of the spec is now served by.** After `/v1/admin/apps/{app}/view/quality`
(operators, `admin:read` and `quality.read`; the same under `/v1/apps/{app}/m/quality/view…`):

| Spec (`2026-11-08-design-console-views.md`) | Route | Shape |
|---|---|---|
| §4.1 `view/quality` (the hub) | `GET /v1/admin/apps/{app}/view/quality[?window=24h\|72h\|7d\|14d\|1m]` (a new edge route: `view/{module}` alone serves the module's route `view`) | `{window: {name, since, until, prior_since}, events: [{component: eval\|monitor\|experiment\|benchmark\|probe, id, kind, text, at}], counts: {evals: {count, failing}, monitors: {on, graded_week, clipped_week}, experiments: {open, awaiting_run, ready}, benchmarks: {revision, good, acceptable, poor, running, not_run}, probes: {recent}}, spend: [{component: monitors\|experiment_runs\|holdout_runs\|benchmark_runs\|probes\|on_demand, micros, prior_micros}]}`; the kinds `below_threshold`, `clipped`, `due_growing`, `off_with_dependents`, `run_done`, `holdout_done`, `run_failed`, `benchmark_red`, `probe_done`; newest first |
| §4.1 `view/quality/evals` | `…/evals[?window=]` | `{window, revisions: [{revision, ingresses}], rows: [{eval, version, threshold, readable_n, monitors, experiment_open, cells: [{revision, grade: {mean, n}, cost_micros, tier: failing\|not_run\|passing}]}], unmonitored: [eval]}`; the revisions are the ones the app's ingresses target now (a label resolved, a split's every side), newest first |
| §4.1 `view/quality/evals/{eval}` | `…/evals/{eval}[?window=&limit=&after=]` | `{eval (the eval whole: matcher, checks, judge, rule, threshold, readable_n), window, bucket, revisions, trend: [{revision, bucket, grade, cost_micros, measures?: {name: {mean, n}}}], versions: [{version, at, by?, changed: [field], in_window, matcher, threshold}], week: {micros, prior_micros}, monitors: [{id, on, sample, trigger}], experiments: [{id, question, status, decides, gathers}], benchmarks: [name], recent: {items: [{session, revision?, ingress?, version, slice, value, measures?, cost_micros, source, matched_at, key}], next?}}` |
| §4.1 `view/quality/monitors` | `…/monitors[?limit=&after=]` | `{items: [{monitor, week: {matched, clipped, sampled_out, due, graded, spend_micros}, due_now}], next?, unmonitored: [eval]}`: `matched`, `clipped`, `sampled_out`, `due` are the counters; `graded` and `spend_micros` the monitor's grades |
| §4.1 `view/quality/monitors/{id}` | `…/monitors/{id}[?days=7\|30&limit=&after=]` | `{monitor, days: [{day, matched, clipped, sampled_out, due, graded, spend_micros}], evals: [{eval, grade: {mean, n}, cost_micros}], due: [match], recent: {items: [grade row, its key prefixed with the eval], next?}}` |
| §5 `view/quality` on a session | `…/sessions/{id}` | `{session, grades: [{eval, version, slice, value, measures?, reason?, error?, monitor?, source, cost_micros, matched_at}], not_graded: [match] (sampled out, clipped), due: [match], probes: [probe row], cases: [{case, name, slice?, experiment?, benchmark?, runs}]}`; the grade-now route stays `POST /m/quality/grades` |
| the ingress's page, grades by revision | `…/ingresses/{name}[?window=]` | `{ingress, window, targets: [revision], evals: [{eval, threshold, readable_n, revisions: [{revision, target, grade, cost_micros, prior, prior_cost_micros}]}]}` |
| §4.1 `…/experiments/{id}/cases`, the new matches | the same route | `matches: [{session, from}]` is now filled: the gather's hits read now, neither kept nor skipped (nothing recorded; `gather_last_run` moves only with `gather/run`) |

A **match** on the wire: `{app, monitor, eval, version, session, revision?, ingress?,
slice, matched_at, trigger: {kind, duration?}, status: due\|graded\|sampled_out\|clipped\|failed\|dropped,
due_at? (none: at close), reason?, decided_at?, value?, cost_micros, error?, attempts?}`;
the reasons are `on match`, `after 24h since the match at …`, `quiet since …`, `at close`,
with `; the session closed at …` when a close pulled one forward.

**The verbs** the pages carry, and the CLI beside each (`--json` on every leaf):

| Route (`/v1/apps/{app}/m/quality`) | CLI |
|---|---|
| `GET /monitors` (paged), `GET /monitors/{id}` | `arbor quality monitor list`, `get <id>` |
| `PUT /monitors/{id} {name?, note?, on?, filter?: {ingress?, revision?, partition?, labels?}, sample?: {rate?, ceiling?}, evals, trigger: {kind, duration?}}` | `monitor set <id> --evals a,b --trigger on_match\|after:24h\|quiet:2h\|at_close [--sample R] [--ceiling N] [--ingress i] [--revision n] [--partition p] [--label k=v] [--off]`; one field: `monitor set <id> --ceiling N` (and `--sample`, `--trigger`, `--evals`, the filter's flags, `--name`, `--note`) |
| `DELETE /monitors/{id}` | `monitor rm <id>` |
| `POST /monitors/{id}/on`, `/off` | `monitor resume <id>`, `pause <id>` |
| `GET /monitors/{id}/due`, `/graded` (paged) | `monitor due <id>`, `graded <id>` |
| `POST /evals/{eval}/matches {window?: {since?, until?}, revision?, ingress?, partition?, labels?, open?, limit?, after?}` → `{items: [{eval, version, session, revision, ingress, open, slice, matched_at, preview}], next?}` | `eval matches <eval> [--since t] [--until t] [--revision n] [--ingress i] [--partition p] [--label k=v] [--open\|--closed]` |
| `POST /experiments/{id}/gather/run` → `{items: [hit], next?, last_run}` | `experiment gather run <id>` (the setter is `experiment gather set <id> --eval …`, was `experiment gather <id>`) |
| `POST /experiments/{id}/gather/skip {session, from}` → the experiment | `experiment skip <id> <session/from>` |
| `POST /cases {experiment \| benchmark, hit: {eval?, session, from, to?}, name?}` (keep a hit) | `case keep --from <session> --slice from:to [--eval e] --into experiment:<id>\|benchmark:<name>`; a case kept into another owner: `case keep <id> --into …` (`--experiment` and `--benchmark` are gone from it); a case from a session at a position: `case add --session s --at n --into …` |

**Behaviour the pages read.** A grade a monitor took has `source: {kind: "monitor",
monitor}`. A grade's `key` (`Grade.Key`, the grade rows' `key`, the cursor of a grade
listing) is `<session>/<version, 10 digits>/<slice.from, 20 digits>/<source>`, the source
`on_demand`, `monitor:<id>`, `run:<id>` or `probe:<id>`: one moment graded by two
sources is two grades (an alerting monitor on the match, a quality monitor a day later,
an on-demand grade beside them), a regrade from the same source replacing its own;
`GET /grades …&by=source` groups a monitor's as `monitor:<id>`. A monitor follows the sessions opened while it is on; an off monitor records
nothing and its due grades are dropped when they come due. The counters are per monitor
per hour, read per day. A monitor's graded count and spend are its grades'. An eval's threshold is 0.7 and its
readable n 10 by default (`PUT /evals/{eval} {threshold?, readable_n?}`, a new version).
A session archives or purges only once its monitors are done with it
(`conflict.quality_undrained`, retryable).

## Quality, second design (wave 2) (2026-11-08, `docs/2026-11-08-design-eval-v2.md` §10)

The evals module is the **quality** module now, and the first design's entities are gone:
every page on `web/src/infra/evals.ts` (the app's Evals tab, a run's page, the cell view,
the promote modal, the probe modal and its request) reads routes that no longer exist.
The new wire shapes are `web/src/infra/quality.ts` (types only, added by this wave, the
one web edit; `quality_console_test.go` holds it field for field to the module's JSON).
The suite never shipped: the standing set is a **benchmark**, and that is the word.

**The nouns.** Eval, grade, case, benchmark, experiment, candidate (`c1`, `c2`, …), run,
replay, probe. Retired: set, suite, variant, trial, result, a run's purpose, a run's
judge (rubric, preference), a case's checks, a cell (a replay is the unit), the verdict
counts per run. The session kind `trial` is `replay`: `SessionKind` is `'live' |
'replay'`, the listing's filter `kind=replay` (and `any`), a fork's and an import's flag
`replay: true` (was `trial`), the labels `quality.run`, `quality.case`, `quality.arm`
(was `evals.variant`), `quality.role`, `quality.repeat`. Files that still say `trial`:
`web/src/infra/types.ts` (`SessionKind`), `web/src/infra/adminTypes.ts`,
`features/sessions/SessionsPage.tsx` (the badge and the kind filter),
`features/session/SessionPage.tsx`, `features/session/fork/forkRequest.ts` and
`ForkModal.tsx` (the fork's `trial` flag), `features/session/compare/ComparePage.test.tsx`.

**The routes**, all under `/v1/apps/{app}/m/quality` (was `/m/evals`), operator routes,
the actions `quality.read`, `quality.write`, `quality.run` (was `evals.*`).

| Before (`/m/evals`) | Now (`/m/quality`) |
|---|---|
| `GET/PUT/DELETE /evals/{eval}`, `GET /evals` | the same |
| `POST /evals/{eval}/grade {session}` | `POST /grades {eval, session}` |
| `GET /evals/{eval}/grades?…&by=revision\|arm` | `GET /grades?eval=&…[&run=][&live=true]&by=revision\|arm\|source` |
| `GET/POST /cases`, `GET/DELETE /cases/{id}`, `PUT` refused | the same, a case naming its owner (`experiment` or `benchmark`); `GET /cases?experiment=\|benchmark=` paged; `POST /cases/{id}/keep {experiment \| benchmark}` copies one into another owner |
| `POST /cases {from: {run, case, variant}}` (a probe's case) | `POST /probes/{id}/keep {experiment \| benchmark, name?}` |
| `GET /sets`, `GET/PUT/DELETE /sets/{name}` | gone: `GET /benchmarks` (paged), `GET/PUT/DELETE /benchmarks/{name}`, `GET /benchmarks/{name}/cases`, `PUT/DELETE /benchmarks/{name}/cases/{case}` (marks; delete) |
| `GET/POST /variants`, `GET/DELETE /variants/{id}` | gone: `GET/POST /experiments`, `GET/DELETE /experiments/{id}`, `GET/POST /experiments/{id}/candidates` (`?all=true`), `POST …/candidates/{c}/drop` and `/restore`, `GET /experiments/{id}/cases`, `PUT /experiments/{id}/cases/{case} {holdout}`, `PUT /experiments/{id}/gather` |
| `POST /variants/{id}/promote` | `POST /experiments/{id}/conclude {promote: cN, from?, note?} \| {abandon: true}` (and `settings:write`), answering `{experiment, draft?, base_diff?, warnings?}` |
| `GET/POST /runs`, `POST /runs/{id}/start` | `POST /experiments/{id}/runs {candidates?, policy?, …}`, `POST /experiments/{id}/holdout`, `POST /benchmarks/{name}/runs {revisions?, policy?}`: each 202 a run, started; `GET /runs?owner=probe\|experiment\|benchmark&id=&status=` (paged), `GET /runs/{run}`, `GET /runs/{run}/replays` |
| `GET /runs/{id}`, `POST /runs/{id}/cancel`, `DELETE /runs/{id}` | under the owner: `…/{owner}/{id}/runs/{run}`, `/replays`, `/cancel`, `DELETE`; a cancelled run is `cancelled` (was `failed` with `error: cancelled`) |
| `GET /runs/{id}/results`, `…/results/{case}/{variant}` | `…/runs/{run}/replays` (`{items: [replay]}`) |
| `POST /probe` | `GET/POST /probes`, `GET/DELETE /probes/{id}`, `POST /probes/{id}/keep`, `POST /probes/{id}/formalize` |
| the module view `runs` | the module view `experiments` (`GET /experiments`) |
| none | the views, read at `/v1/admin/apps/{app}/view/quality/…` (below) |

**The views** (`docs/2026-11-08-design-console-views.md` §4.1) are the console's projections, one call a
page. The console reads them at the app level: **`GET
/v1/admin/apps/{app}/view/quality/{rest}`** (operators, `admin:read`, and the module's
`quality.read`), the edge's one rule for every module (`GET
/v1/admin/apps/{app}/view/{module}/{rest...}` serves the module's own route
`view/{rest}`; a module without it answers `not_found.route`). The same routes answer
under the module's mount, `/v1/apps/{app}/m/quality/view/…`. Each is a composition of
the module's own queries (`module/quality/view.go`, `view_run.go`); handlers and stores
merge nothing. They follow §1 of the document: lists page (`limit`, `after`, `next`),
cost on everything that cost money (`cost_micros`), a mean always with its count
(`{mean, n}`), the natural order, structure not sentences. The paths, after
`/v1/admin/apps/{app}/view/quality`:

- `/experiments[?status=]` (paged): `{items: [row], next?}`, a row `{id, question, base,
  status, conclusion?, created_at, current?: {name, status, keys}, dropped, cases,
  latest?: {run, candidate, better, of, mean_delta}, confirmed?, cost_micros}`: the current
  candidate (the newest not dropped), the dropped count, the case count, the latest done
  tuning run's verdict on the current one (better than the base on `better` of `of`
  deciding evals, the mean delta), whether a holdout ran (`confirmed`), what every run
  cost.
- `/experiments/{id}`: `{experiment, latest?: grid, holdout: [grid], runs: [{run,
  holdout?, status, created_at, created_by?, cost_micros, evals, differs?}],
  rulers_differ?, lineage: [{eval, run, candidate, best: {mean, n}, base?: {mean, n}}],
  candidates: [candidate + keys + best_delta?], new_matches}`; a grid is `{run, at?,
  evals, grid: [{eval, arm, grade: {mean, n}, delta?, measures?, fired?, unfired}], arms:
  [{arm, candidate?, cost_micros, objective?, rank?}]}`. `holdout` (the console's
  confirmation) is empty until the holdout ran; `differs` flags a run graded by other
  eval versions than the latest run; `unfired` is "didn't fire": the cases whose
  original the eval matched and whose replay under the arm it did not; `new_matches` is
  wave 3's (0).
- `/experiments/{id}/candidates` (paged): `{items: [{…candidate, keys, runs, best_delta?}],
  next?}`; restore is `POST …/experiments/{id}/candidates/{c}/restore`.
- `/experiments/{id}/cases` (paged): `{items: [{id, name, created_at, created_by?,
  session?, at?, prefix?, slice?, source?: {probe? | case? | grade?}, holdout?,
  regression?, feed}], next?, matches: [], gather_last_run?}`; the matches are wave 3's
  (empty until then), keep and skip with them.
- `/benchmarks[?revisions=N]` (10 by default, at most 50): the heat map, `{revisions:
  [{revision, serving?}] (the newest first), serving, rows: [{benchmark, note?,
  every_revision?, bands: {good, acceptable}, cells: [{revision, state: not_run | running
  | done, run?, score?: {mean, n}, band?: good | acceptable | poor}]}], newest: {revision,
  good, acceptable, poor, running, not_run}}`; the newest revision's profile counts its
  cells, the serving revision (the latest label's) is marked.
- `/benchmarks/{name}`: `{benchmark: {…, note?, bands}, cases: [case row], tally:
  {tuning, holdout, regression}, history: [{run, revision, at, status, score: {mean, n} |
  null, band?, evals: [{eval, grade: {mean, n}, cost_micros}], cost_micros}], runs: [{id,
  owner, label?, holdout?, arms, status, created_at, created_by?, cells, done,
  cost_micros}]}`: the history a point per revision a run measured, newest first, each
  the newest run that scored it (read the serving revision's point for the comparison);
  the runs newest first.
- `/runs/{run}`: `{head: {id, owner: {kind, id}, label?, holdout?, status, created_at,
  created_by?, started_at?, started_by?, done_at?, progress: {cells, done, failed},
  evals?, cost_micros, error?}, cases, arms: [{name, revision, candidate?, overlay?}],
  cells: [{case, arm, state, failed?, grades: [{eval, value, from, error?}], unfired:
  [eval], until?, end_reason?, cost_micros}], footer: {owner, arms: [{arm, candidate?,
  revision, baseline?, score?: {mean, n}, band?, cost_micros, objective?, rank?,
  below_floor?}], ranked?, bands?}}`: the grid in the owner's case order × the arms (the
  baseline first); the footer ranks an experiment's arms and bands a benchmark's.
- `/runs/{run}/{case}/{arm}`: the cell, `{head, case: case row, arm, baseline, replay,
  transcripts: {arm, baseline, original} (each `{session, point, steps: [{actor, step,
  pos, consumed, recorded, sent, state?, summary?, intercepted?, cost_micros}], text?,
  gone?}`; `steps` are read from the session while it stands, `text` is what the row
  kept: the replay's (`replay.transcript`) or the case's (`case.transcript`), the window
  as a judge read it at grading time (`match.Transcript`, the part graded between its
  marks), at most 64 KiB with its head cut past that; `gone: true` once the session is
  purged (a replay is purged unless its run kept it; `session` is then "" for a replay),
  when `steps` is empty and `text` is all there is; null only when neither is there),
  first_divergence? (from the row's compare, so it stands after the purge; the `diff`
  needs both sessions and is empty once either is gone),
  compare?, grades: [{eval, version, value, from, to, measures?, checks: [{expected, slot,
  status, seen, step?, pos?}], judge?: {agent, app, scores?, reason?, cost_micros,
  error?, skipped?}, error?, cost_micros}], diff: [{index, arm?, baseline?, differ:
  [consumed | recorded | sent | state | missing]}]}`. `expected` is the check's own
  words, `seen` what it found.
- `/probes` (paged, newest first): `{items: [{id, created_at, created_by?, session, at,
  revision, keys, overlay?, base?, status, cost_micros, kept: [{case, experiment? |
  benchmark?}]}], next?}`.
- Not yet (wave 3): `view/quality` (the events hub), `view/quality/evals*`,
  `view/quality/monitors*`.

**The shapes** (field for field: `web/src/infra/quality.ts`).

- *A grade* gains `run?` and **`source`**: `{kind: "on_demand"}` (the grade route),
  `{kind: "run", run, run_kind: "experiment" | "holdout" | "benchmark"}`, or `{kind:
  "probe", probe}`. The aggregate gains `by=source` (`source: "on_demand" | "run:<kind>" |
  "probe"`). A judge's session is a replay of `arbor-quality` labelled `quality.role:
  judge`, `quality.eval`, `quality.version`, `quality.graded`.
- *A case*: `{id, app, name, experiment?, benchmark?, holdout?, regression?, origin,
  slice?, grades?, intercepts?, scenario?, seed?, feed, until, source?: {probe? | case? |
  grade?}, created_at, created_by?}`; no `checks`, no `rubric`.
- *A benchmark*: `{app, name, note?, every_revision?, bands: {good, acceptable},
  updated_at, updated_by?}`.
- *An experiment*: `{id, app, question, base, candidates: [candidate], gather?: {eval,
  window?, revision?, ingress?, labels?, open?, limit?, last_run?}, holdout: {share?,
  seed?}, skipped?: [{session, from}], evals?, objective?: {evals: [{eval,
  weight, floor?}], cost_weight?}, status: proposed | testing | concluded, conclusion?:
  {outcome: promoted | abandoned, candidate?, note?, at, by?}, rev, created_at,
  created_by?, updated_at}`; a candidate `{name, overlay, note?, status: proposed | run |
  dropped | promoted, created_at, created_by?, runs?, dropped_at?, promoted?: {at, by?,
  from}}`. A write that lost a race is `conflict.quality_experiment_changed` (retry).
- *A run*: `{id, app, label?, owner: {kind, id}, holdout?, cases, arms: [{name, revision,
  candidate?, overlay?}], policy, space?, objective?, evals?, resolutions?, status:
  planned | running | done | failed | cancelled, summary?, error?, created_at, …, probe?:
  {case}}`. Arms: an experiment's `base` and its candidates' names; a benchmark's
  `r<revision>`; a probe's `probe` (and `base` first, when asked).
- *A replay*: `{run, case, arm, session?, point?, grades?, compare?, meter?, until?,
  end_reason?, at, state?, fed?, failed?, simulated?, repeat?, repeats?, cost_spread?}`.
- *A summary*: `{cells, done, arms: [{arm, candidate?, revision, baseline?, cells, done,
  failed, cost_micros, cost_spread?, judge_micros?, user_micros?, steps, score?, graded?,
  evals: [{eval, version?, count, mean, ungraded?, cost_micros, measures?, fired?, unfired}],
  objective?, rank?, below_floor?}], replays: [{case, arm, grades: [{eval, value, from,
  error?}], compare?, until?, end_reason?, failed?}], ranked?, evals?, resolutions?}`.
- *A probe's answer*: `{probe: run, replay?, base?}`; formalize answers `{experiment,
  case}`.

**What the console asked for** (the asks of 2026-11-08, items 6 to 17), as built: the
experiment's one-call summary (`view/quality/experiments/{id}`); the holdout verb (`POST
…/experiments/{id}/holdout`, `arbor quality experiment holdout`); candidate restore and,
per candidate, its `runs` and (in the summary) its `best_delta`; the gather's `last_run`
and the experiment's `skipped`; the experiments list row (`view/quality/experiments`); a case's
`holdout` (the experiment holds back its share on keep; one flipped by `PUT`), and a
benchmark's case's `regression`; the benchmark's bands, score, heat map and history; a
probe graded by every eval that fires, formalized with its change as `c1`; `unfired` per
eval × arm; one run row for every owner.

**The CLI**, area → entity → verb, every leaf `--json`: `arbor quality eval set | list |
get | rm | grade | grades`; `benchmark set | list | get | rm | case add|rm|list|mark | run <name> [rN]... | runs | cancel | history | heatmap`; `case list |
get | rm | keep`; `experiment add | list | get | rm | candidate add | drop | restore | list
| case list|hold | gather | run | holdout | runs | cancel | report | conclude`; `probe add |
list | get | rm | keep | formalize`. A console recipe names these.

**Web edits this wave made**: `web/src/infra/quality.ts`, new, types only. Nothing else
in `web/` changed.
## Catalog views for the console (2026-11-08)

New operator routes (`admin:read`), nothing the console reads today changed. They are
projections of the catalog, not entities: each lives under
`/v1/admin/apps/{app}/view/…`, beside the REST collections (`/releases`, `/revisions`,
`/settings`, `/draft`), which stay as they are. Each is one use case
(`usecase/catalog_views.go`) composing the catalog's reads; a node without them answers
`unavailable.views`. Values are JSON as the configuration holds them; credentials come
back redacted as every settings read redacts them (a literal model `api_key` is absent, a
literal endpoint credential or header is `"[redacted]"`, a reference verbatim). The CLI
leaf beside each prints the same body under `--json`.

- **`GET view/configuration[?revision=N | ?draft=true]`** (`arbor settings tree
  [--revision N | --draft]`): the configuration tree. No query reads the revision the
  `latest` label names; both together are `req.invalid.params`. Body: `{app, revision,
  release, settings_version, draft?, previous, fields, diff}`. `fields` is the settings
  schema (the tree `GET /v1/admin/settings/schema` answers) instantiated over the
  configuration: each node `{key, path, type?, home, default?, override?, effective?,
  pending?, changed?, fields?}`. `key` is the concrete flat key
  (`actor.front.model.model`), `path` the schema path it fills (`actor.*.model.model`),
  `home` `any` or `environment` (inherited from the field above, as the schema says it
  holds for everything under a field). An object, or a map entry whose values are
  objects, carries `fields` and no values; a map with no entries carries `fields: []`. A
  leaf carries `default` (the bundle's: a var's default, a declared prompt's pointer
  `store:<id>@<ref>` or `file:prompts/<id>.md`, a declared endpoint's `url` and
  `timeout`; else the schema's `default`, a number when it reads as one), `override`
  (what the revision's pinned settings set) and `effective` (override, else default),
  each `null` when unset. A map's entries are the names the bundle declares (actors,
  model roles, prompts, vars, schedules, endpoints, roles, and for `capability` every
  module it imports or uses) and every name a document holds. `diff` is `[{key, change:
  added | removed | changed, from, to}]` against `previous` (the revision before; `null`
  for the first, whose keys are all `added`). With `?draft=true`: `revision` is `null`,
  `draft` is `{version, base_revision, release, note}`, `release` the release the draft
  would publish (its own, else its base revision's), `override` and `effective` are the
  live configuration's, and each key the draft changes carries `changed: true` and
  `pending` (its value in the draft; `null` when the draft removes it); `diff` is the
  draft against the live configuration. No draft is `not_found.draft`.
- **`GET view/drift`** (`arbor settings drift`): `{app, revision, pinned_settings_version,
  settings_version, keys, drifted, draft, publish_pending}`. `keys` is every flat key the
  live configuration (defaults, environment and overrides merged: a put of the
  environment document or of the overrides changes it without minting a revision) differs
  on from the settings the `latest` revision pinned, `[{key, change, from: pinned, to:
  live}]`; `revision` is that revision (`null` with no `latest`: every live key is
  `added`). `drifted` is `keys` non-empty, `draft` a draft is staged, `publish_pending`
  either (a publish would change what `latest` runs).
- **`GET view/capabilities[?release=V | ?revision=N]`** (`arbor release capabilities
  [<version>] [--revision N]`): `{app, release, revision, against, settings_version,
  capabilities}`. A release (`latest` or none: the latest label's) is read against the
  live configuration (`against: "live"`, `revision: null`); a revision's release against
  the settings it pinned (`against: "revision"`). `capabilities` is
  `[{name, kind?, declared, state, policy, check?, detail?}]`, by name: every module the
  release imports (`kind: host`) or uses (`kind: resource`, named `arbor:<module>`) and
  every module the settings' `capability.*` name (`declared: false`, no `kind`). `state`
  is the policy's word: `granted` (set and not false: `true`, a hosts or an `arbor:node`
  policy), `refused` (false) or `unset` (allowed by default, but `arbor:node`); `policy`
  is the setting as written (`null` when unset). A declared module's `check` is how a
  revision would stand, `ok`, `absent` (the node lacks it) or `refused` (the policy, an
  `arbor:node` without one, an endpoint off the allowed hosts), with `detail` saying why.
- **`GET view/releases`**: `{app, releases: [{version, digest, note, created_at,
  created_by, revisions, labels, unpublished, check}]}`, highest version first.
  `revisions` is the revisions pinning the release (ascending), `labels` the labels on
  them, `unpublished` true when `revisions` is empty, `check` `{blocking, warnings}` (how
  a revision of it would stand on the live configuration; `null` past the newest 20).
  `arbor release list` reads the collection, which carries the same `revisions`.
- **`GET view/release-tree[?release=V]`** (`arbor release tree [<version>]`): `{app,
  release, digest, entry, files, size, tree}`; `tree` is `[{name, path, kind, size,
  children?}]` nested by directory, directories first then files, each by name; `kind` is
  `dir`, `ts` (`.ts`, `.tsx`, `.mts`, `.cts`), `md`, `yaml` (`.yaml`, `.yml`) or `other`;
  a directory's `size` is its files' bytes. A release built without its sources is
  `not_found.source`. `GET /releases/{version}/source` stays the files themselves.
- **`GET view/release-diff[?release=V][&from=W]`** (`arbor release diff [<version>]
  [--from W]`): `{app, from, to, from_sources, to_sources, files, declarations, empty}`.
  `from` absent is the release before `to` by version (not by creation), `from=` empty
  is nothing (every file and declaration added); `from` in the body is `""` when there is
  nothing before. `files` is `[{path, change: added | removed | changed, diff}]` by path,
  unchanged files left out, `diff` a unified diff (`--- a/<path>`, `+++ b/<path>`,
  `/dev/null` for an added or removed file, three lines of context). `declarations` is
  the declaration diff `GET /releases/{version}/diff` answers (`vars`, `inputs`, `roles`,
  `imports`, …, each `{added, removed, changed}`). `from_sources` and `to_sources` say
  whether each release kept its sources (one without them diffs as no files). `empty`:
  no file and no declaration changed. `GET /releases/{version}/diff` and `/manifest` stay
  as they are.
- **The benchmark profile per revision** is the quality module's heat map, read from
  `GET /v1/apps/{app}/m/quality/benchmarks/heatmap` (the evals second design's wave 2,
  another builder's); no catalog view carries it.

`arbor release` is a group of reads (`list`, `sheet`, `capabilities`, `tree` and `diff`);
moving a label or an ingress is `arbor label set` and `arbor ingress set`.

## Evals, second design (wave 1) (2026-11-08, `docs/2026-11-08-design-eval-v2.md` §10)

Superseded for its paths by wave 2 above (the module is `quality`, the grade routes are
`/grades`, a judge's session is a `replay` labelled `quality.*`); its shapes stand.

New module routes beside the run's, under `/v1/apps/{app}/m/evals` (operator routes,
the module's actions); nothing the console reads today changed. The eval's page and the
live matrix of `docs/2026-11-08-design-eval-v2.md` §7 read these.

- **`GET /evals`** answers `{items: [eval]}`, the latest version of each eval by name.
  **`GET /evals/{eval}[?version=n]`** one eval. An eval is
  `{app, name, version, note?, matcher, checks?, judge?: {agent?, rubric?, score?}, rule,
  created_at, created_by?}`; `matcher` is `{when, once?, window?: {extend: subtree |
  steps | close, steps?}, context?: {turns?, actor?}}`, `when` one of `{actor_ran:
  {definition}}`, `{tool_called: {name}}`, `{message_arrived: {kind, root}}`,
  `{cap_fired: {}}`, `{session_closed: {}}`, `{label_set: {key, value}}`, `{and: [...]}`
  (a later operand may be `{not: {...}}`), `{or: [...]}`. A judge with no `agent` is
  the shipped grader; `score` (default `score`) names the score that is the grade.
  The eval's page leads with the matcher in plain words; render it from this tree.
- **`PUT /evals/{eval}`** `{note?, matcher, checks?, judge?, rule?}` answers 200 with
  the version written, or the latest unchanged when nothing changed (its `version`
  says which). A malformed matcher is `req.invalid.matcher`, each detail's `field`
  under `matcher.` (`matcher.when.and[1].tool_called.name`), so a form can splat it;
  checks are `req.invalid.check` as on a case. **`DELETE /evals/{eval}`** 204, every
  version and its grades.
- **`POST /evals/{eval}/grade`** `{session}` grades one session now (`evals.run`):
  `{items: [grade]}`. It may take a while when the eval has a judge (a judge call per
  moment); it answers when done.
- **`GET /evals/{eval}/grades`** `?version, session, since, until (RFC 3339), limit
  (≤ 500, default 500), after (a page's next); by=revision | arm, bucket=<duration>`
  answers `{items: [grade], next?, aggregate: [...]}`, newest first by when the moment
  ended. The aggregate is over every grade the filter holds, not the page:
  `{revision | arm, bucket? (the window's start), count, mean, ungraded?, cost_micros,
  measures?: {<name>: {count, mean}}}`, sorted by revision or arm then window. The
  matrix cell is `count` and `mean` for a revision; the trend line is `bucket=24h`.
- **A grade** is `{app, eval, version, session, slice: {from, to, fork, actors?,
  partial?}, checks?: [verdict], judge?: {agent, app, session?, scores?, reason?,
  cost_micros, error?, skipped?}, value (0..1, or null when the judge could not
  answer; error says why), measures?, cost_micros, error?, ingress?, revision?, arm?,
  matched_at, at}`. `slice.from`..`slice.to` are ledger positions (the timeline can
  mark them); `partial` says the window reached past the end of a session still open.
  A verdict is the case's verdict shape. `judge.skipped` says a check failed and the
  judge was not asked.
- **A judge's session** is a trial of the judge's app labelled `evals.role: judge`,
  `evals.eval`, `evals.version`, `evals.graded` (the session it graded); it is purged
  once read.
- **The ledger**: a step that sets labels now carries the note `arbor.labels`
  (`{<key>: <value>}`) beside `arbor.state`; a timeline that lists a step's notes shows
  it.

## The P1 defect pass (2026-11-08, Q1 to Q8)

- **A build diagnostic**, `build/ranger-notes` (severity error, on the entry file): a
  bundle with a ranger whose `uses.memory.scopes` does not list `app/all` is refused at
  build. The editor shows it as any other diagnostic; nothing new to read.
- **The session listing pages** (`GET /v1/sessions`): the body gains `next` (an opaque
  cursor, "" when the page was not full), and `after=<next>` continues past the page's
  last session, newest first. The Sessions page, the People page and an app's sessions
  read one page today; a "more" control would pass `after`. A malformed `after` is
  `req.invalid` with the detail on `after`.
- **A model's context window**: a model config takes `context_window` (tokens; the
  settings key `….model.context_window`, in the settings schema), and a provider's model
  record (`GET|PUT /v1/admin/providers/{name}`, `models[].context_window`) states it. The
  provider form and the model settings could show it.
- **The replay** (`POST /v1/apps/{app}/sessions/{id}/replay/next`): `fed` gains `entry` (`posted` or
  `fact`, a join), and the body may carry `stopped` (why the replay could not match the
  origin's next input; `done` is true) and `due` (when the fork's timer the next input
  waits on is due). An evals cell's `end_reason` may read `replay: <why>`.

## Agent2Agent: the a2a ingress kind, a root by key, describe and the task state (2026-11-07, a2a B1 to B7)

- **The Ingress tab** shows each ingress's `kind` (`http` or `a2a`, already on the
  ingress wire, `GET /v1/admin/apps/{app}/ingress`). An `a2a` ingress is written through
  the draft like any other; its review may now block under `ingresses.<name>.kind`
  (detail code `no_a2a_agents`, "no A2A agents in this app: declare one with the a2a
  builder") when a revision it routes to has no A2A agent. For an `a2a` ingress, link
  each exposed context root's card, `GET /v1/apps/{app}/ingress/{ingress}/roots/{root}/agent-card.json`
  (public); a task root has none (`not_found.root`, detail `not_a2a_agent`).
- **A root instanced by a key**: a manifest root may say `instance: "key"` (one row per
  key chosen at the open, `POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances
  {session, key?}` answering `{session_id, root, key, agent_id, created}`). The session
  read's `instances` lists its rows by key as for the other modes; naming the root
  (`/roots/{name}/messages`) is `req.invalid.instance_key` for it.
- **The actor view**: a definition's `describe` (`{summary, description, tags,
  examples}`, on the manifest's `agents.<name>.describe`) is worth a line under the
  actor's name. An actor's projection may carry a behavior's **shown keys**, namespaced
  top-level keys beside `status`, `summary`, `phase`, `held`, `inbox`: a task actor shows
  `arbor.a2a.task` = `{state, message?, artifacts: [...], cancelRequested?}`, `state` one
  of `submitted`, `working`, `input-required`, `completed`, `failed`, `rejected`,
  `canceled`. Show it as the actor's task state, with its question (`message.parts[].text`)
  and its artifacts (an artifact with `kind` and `ref` is an artifacts-module artifact the
  Artifacts tab has too). Its outbox carries `a2a.status`, `a2a.artifact` and
  `a2a.cancel_refused` entries, and its context root receives `task_event` messages:
  render them as any app kind until the console wants more.
- Nothing the console reads changed shape; the fixtures moved only by the evals app's build hash.

## An actor's and a binding's ids carry their session's placement (2026-11-07, placement S4)

Every actor id and binding id a session has is minted like its session id,
`<placement>.<uuid>` (`domain.PlacedID`, the session's placement), so they hold a dot
too. A root's stream binding is `<root id>:stream` (was `stream:<root id>`) and a spawn
binding `<child id>:spawn` (was `spawn:<child id>`). The console treats these as opaque
ids; the fixtures were regenerated. Nothing else on the wire changed.

## A session id carries its placement (2026-11-07, placement S1)

A session id is `<placement>.<uuid>` (`domain.PlacedID`; by default the placement is
the app's name: `care.00000000-0000-4000-8000-000000000001`), so it holds a dot. The
console treats ids as opaque, which still holds: nothing on the wire changed but the
ids' form (the fixtures were regenerated). Do not parse a session id as a UUID; the
part before the first dot is its placement (`domain.PlacementOf`) and no route takes it
apart. No session view carries `placement` yet.

## A message's speaker is its field (2026-11-07, defect pass P5)

A posted message's payload no longer carries `speaker`: the ledger read's message and
outbox rows carry it as `speaker` beside `payload` (`{participant, role}`), the outbox
read's posted entries likewise (and `@arbor/client`'s `OutboxEntry.speaker` and the
`posted` frame's `speaker`). The gate forced the read sites: `speakerLabel` takes the
entry (`entrySpeaker`, was `payloadSpeaker`), `outboxEntryOf` and `eventOf` carry it, and
the fixtures were rewritten. `posted_by` stays in the payload.

## A refused typed reply is a ledger note (2026-11-07, defect pass P4)

A typed final reply the check refused is a `loop.reply_invalid` note on the step that
journals it (the model call it refused), payload `{agent_id, attempt, problems}`
(`domain.ReplyInvalidPayload`; `problems` the lines the model's retry note names, never
the value). The step view (`steps[].notes`) carries it like any loop note; the console
reads none of it today, and the timeline should show it on that step.

## The gateway's removal (2026-11-07, `docs/2026-11-06-design-exposure.md`)

The gateway construct is gone. What stands in its place:

- **One session declaration per app.** The app read (`GET /v1/admin/apps/{app}`, the
  release and revision reads) carries `exposed`, the roots the outside reaches, in
  order (`domain.ExposedRoot {root, events?}`), and the manifest carries `session:
  {roles, partition: {by, mode, from}, exposed}`. The `gateways` list on the app, the
  release, the revision and the declaration diff no longer exists.
- **An open names a root in the body.** `POST /v1/apps/{app}/ingress/{ingress}/sessions`
  takes `root` (default: the first exposed root); the gateway path segment is gone. A
  post to a partition is `POST
  /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`. Refusals:
  `conflict.ingress_root` (the root is not exposed), `not_found.root`,
  `conflict.partition_root`.
- **The ingress carries the protocol and the outbound target.** `catalog.Ingress` has
  `kind` (`http`, the only kind today) and `outbound` (the webhook target, formerly
  `gateways[].outbound` in the settings); it has no `gateways` list, and the effective
  split (`GET /v1/admin/apps/{app}/ingress/{name}`, `effective`) is per exposed root.
- **Settings.** The `gateway.<name>.*` keys are gone from the schema tree; roles are
  admitted per app (`role.<role>`), and the partition's source is declared once in
  the bundle (`session.partition.from`), not tuned per entrance.
- **Labels and stats.** A session carries `arbor.ingress` only (no `arbor.gateway`);
  `GET /v1/admin/apps/{app}/stats` takes `by=revision|ingress|actor|model` and refuses
  `by=gateway`.
- **The open's answer** lists only the roots the caller may see; an internal root's id
  is not in it, and the session read, the outbox read and the stream hide an internal
  root from a participant.

Console files that still read the removed shapes (they compile and their tests pass
against fixtures the gate rewrote, but they render nothing true): `web/src/infra/adminTypes.ts`
(`AppGateway`, `GatewayDecl`, `defaultRoot`, `SettingsGateway`, `StatsBy`'s `gateway`),
`web/src/infra/adminQueries.ts`, `web/src/ui/kit/pickerSources.ts` and `Picker.tsx`,
`web/src/app/routes.ts`, the topology (`features/topology/*`: the gateway nodes of the
graph), `features/apps/ingress/*` (the per-gateway split), `features/apps/configuration/*`
(`gateway.` keys, `roles.ts`), `features/apps/draft/logic.ts`, `features/apps/revisions/*`
(the declaration diff's gateways section), `features/apps/vocabulary.ts`,
`features/apps/AppsPage.tsx`, `features/apps/NewAppSessionModal.tsx` (preselects a
gateway; should offer the exposed roots), `features/sessions/SessionsPage.tsx`. The
providers pages' "gateway" is the model gateway and stays.

Files the runtime builds touched in `web/` because a gate forced it (rebase onto these):
`features/apps/NewAppSessionModal.tsx` and its test, `features/session/tiles/TilesView.tsx`,
`features/sessions/SessionsPage.tsx`, `features/session/instances.fixtures.test.ts`, and
the fixtures `apps.operator.json`, `ledger.operator.json`, `session.ana.json`,
`session.operator.json`, `sessions.operator.json` (commits `23f38650`, `ec14cc77`).

## The relay (2026-11-06 and 07, `docs/model.md` §3.6)

A relay is a shipped behavior beside the loop: an actor that re-emits each message to
the audience its kind declares or its hook answers. The console has nothing for it:

- the `relay` flag on agent rows and in the actor tree;
- a relay's outbox entries rendered by kind with `from`; the poster's own `posted`
  entry threaded or deduplicated by `message_pos`; an audience that is a list of
  `{role}` and `{participant}` members (one entry per member, none for the poster);
- a composer that picks a kind, with `to` for a whisper; posting to a spawned relay by
  its child id;
- a participant no longer sees others' posts to a relay until the relay re-emits them
  (the outside read), so a view built on "everyone sees every post" is wrong;
- the outbox's `role:<r>` audience.

## The inbox control (2026-11-06, `docs/model.md` §2.2)

An actor refuses or accepts roles at its door (`ctx.refuse`, `ctx.accept`); the fact
is a key of its state projected beside its status, and an operator writes it as a
platform message on a new `admin:write` route. Nothing in the console shows it:

- `inbox` on the agent and session views beside the status (the refused roles, by
  whom, when, the message);
- the `inbox` entry on the timeline;
- `conflict.inbox_refused` in the composer, with the actor's words;
- an operator's refuse and accept controls;
- a plain actor's projection carries the host's `inbox` key as an agent's does.

## The typed final reply (2026-11-06, `docs/model.md` §3.3)

An agent may declare its reply's JSON Schema; what leaves is `{text, value}`.

- the park reason `invalid_reply` has no label (`web/src/ui/status.ts`);
- a revision's and a deploy's declaration diff has a `replies` section the views do
  not show;
- a reply's `value` could be shown as data beside its text;
- the exchange drawer could show the request's schema and a response's `Adjusted` note
  (a schema the provider's structured output does not take goes out prompted). The
  settings form already shows `structured` under a model, from the schema tree.

## The schedules setting's key (settled 2026-11-07, defect pass P9)

The flat key is `schedule.<name>.*` everywhere now (the schema tree, the CLI's help,
the SDK, the docs); the bundle's declaration stays `bundle({ schedules })`. The
settings form prints what the schema says, so nothing changes for the console.

## Older rows, carried from the backlog

- **The tiles' chat gives up after eight reconnect attempts** (`useConversationLive`
  over `@arbor/client`, 250 ms to 8 s), so a node down longer ends it at `error`; the
  session page's follow retries for good.
- **The note editor** may offer a scope the declaration does not allow; the server
  refuses the write (`memory.Within`). Offer only what `uses.memory` allows
  (`web/src/infra/notes.ts`).
- **The artifact browser** shows `by_role`, `session_id` and `patch` in a version's
  history and takes a partition picker.
- **The nav** from `GET /v1/capabilities` joined with `/v1/me`; drop the
  artifact-publish types; show source-map positions in the editor.
- **The ledger pane**: participant facts and `instance_opened` land in a "client" block
  at epoch 0; a plain actor's recorded call has no summary line; the row count includes
  `step` rows; a node entry (`arbor:node`) has no line of its own.
- **`arbor:http`**: the exchange drawer and the inspector's event row for an HTTP call.
- **The actor view**: the flow is over the ledger window the page loaded (the newest
  1000 rows and the follow), not a chosen window; the operator's session list does not
  rank sessions by an actor's spend.
- **The Partitions tab** shows a continuing partition as running nothing until the
  successor opens.
- **The Schedules tab** shows no firing history beyond the last run (the route returns
  the newest ten).
- **The role map's form** (`role.<role>` per app) and the Ingress tab's forms after
  the ingress reshape (`docs/2026-10-23-design-ingress.md` I4 left them).
- **The configuration's key list** (`docs/2026-10-23-design-overlay.md` O4): one flat-key list
  with the overlay's patch over it.
- **Earlier console feedback** (the owner's, October 2026): staged changes applied as
  a revision, an autocomplete kit component, the nine-section settings modal retired,
  git-like revision navigation, the ramp's reporting.
