# 2026-11-16: view/activity's forward read can answer a count and no rows (`?after=<pos>&count=true`, console ask S19; `usecase/session_activity_count.go`)

`GET /v1/apps/{app}/sessions/{id}/view/activity?after=<pos>[&state=<newer.state>][&limit=][&actor=]&count=true` is the
forward read of 2026-11-14 (S17) counted: the same read, made at that moment, and instead of its activities their
counts and the cursor it returns. It is for the "N new acts" indicator while a page holds its place.

**The body** carries `as_of`, `count` and `newer`, and no `activities`, `head`, `people`, `actors` or `total`:

```json
{ "as_of": "2026-10-04T12:00:13Z",
  "count": { "acts": 7, "activities": 2, "mechanical": 0 },
  "newer": { "after": 62, "state": "89ccba3d8a0d5dd5b7101349" } }
```

(a served body: `testdata/views/view.activity.count.operator.json`). `newer` is exactly the forward read's (`after`,
`state`, `more`), so a page sends it back unchanged on the read it follows with.

**What is counted** is what the forward read's `activities` hold:
- `activities` is how many activities the read sends, including an earlier one it sends again (a resent activity counts as
  one; the read's own rule says which). It is the length of the read's `activities`.
- `acts` is the acts of those activities whose `pos` is past `after` (an act already at or before `after` in a resent or
  partly new activity is not counted), bookkeeping acts excluded.
- `mechanical` is the acts the view marks `mechanical` counted the same way, apart: they are never inside `acts`.
- The cut is the forward read's: `limit` (default 50, at most 500) bounds the activities it sends and `newer.more` is true
  when more are past the cut, so with `more` the counts are of what the read up to `newer.after` holds, not of everything
  newer. Send `limit=500` to count as much as one read holds. `actor=` filters as it does on the read.

The count equals the read: a test makes the forward read and the count at every position, with limits 0, 1 and 2, on a
session with and without grades, and compares them.

**Refusals** (`req.invalid.params`, 400): `count=true` without `after`, field `count`; a `count` that is not `true` or `false`,
field `count`. `count=false` is the read itself, rows and all. The other parameters' refusals stand (`after` not a
non-negative integer, `after` with `before_activity`, `state` without `after`, which is named before `count`). Access is the
view's own (a ledger reader's); the route is the same route.

**What it costs: the forward read's cost, not less.** The count is made by running the forward read and counting its
result (`SessionViews.ActivityCount` calls `Activity`), so every cost of the read is paid: the session read, the kept book
(a still head serves it as it is; a moved head assembles it, incrementally or whole, as the 2026-11-14 entries say), the
grades overlay when the session has grades, the cut and the resent rule. What it saves is the body: no activities are
serialized, so the response is a few dozen bytes. On a session with grades the read is not a whole read of the book on every
call: the grades are placed over copies of the activities they touch, cached on the book by the grades' digest (`withGrades`),
and only a placement that cannot be made falls back to the reference's walk over the whole ledger (counted in `served.cause`,
`grades`, `grades_no_judge`, `grades_not_placed`); the count's body does not carry `served`, so that path is not visible on it.
The 2026-11-14 entry's rule stands for the count: at a still head it costs what it returns, at a moved head it costs the
assembly, and a read inside the reassembly floor returns an unmoved `newer` and counts nothing. No timing was measured for
this entry; it is reasoned from the code, where the two share every call. Read it no more often than the forward read.

**The command line** is unchanged: `arbor session activity --after` takes the page-before cursor (`next.before_activity`),
not a ledger position, so it has no forward read and no `--count`.
