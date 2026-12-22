# 2026-11-15: The need lists are the newest fifty

The three views that list every need of many sessions now list at most 50 of them (`usecase.NeedsListed`), newest
first, with the total beside the list. No number was asked for by the console in `docs/console-asks.md` or
`docs/console-handoff/`, so 50 is the node's (the app sessions list's own default page is 50 too).

- **What is listed:** `view/overview` (the app's) `needs_me[]`, `views/home` `needs_me[]` and `views/apps`
  `items.sessions[]` (the app-named read): the needs of the sessions not ended (held calls, failed actors, parks).
- **The order:** newest first, by when the need began (a held call's `requested_at`, else a park's `at`; a need with
  neither sorts last, in the order read). It was oldest first before, so a list under the cap reads in the reverse
  order from before.
- **The total:** every need of those sessions before the cut, in a field beside each list: `needs_me_total` on
  `view/overview` and on `views/home` (all apps), `items.sessions_total` on `views/apps`. These three fields are
  new; none of the lists had one. The list is cut when the total is greater than the list's length. The counts
  (`needs_me`, `needs_me_sessions`, `needs_me.held`, the rows' counts) are unchanged and still count every need,
  answered or not.
- **`state`** (see `2026-11-15-held-need-says-answered.md`) is read for the listed needs only: at most two store reads
  per listed held agent, so at most 100 added calls whatever the number of sessions. The earlier entry's cost table
  for these three views is superseded by this cap.
- Not capped: `view/sessions` is paged (`limit` 0 to 500, default 50), each row's needs are all of that session's;
  the session's own views list the needs of one session.
