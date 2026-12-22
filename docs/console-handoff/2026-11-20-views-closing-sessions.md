# 2026-11-20: a session stuck in `closing` counts on the environment's views, however old (`views/home`, `views/apps`, the hub's needs list)

For `ui`. The day's figures behind `views/home`, `views/apps` and the app's Overview read the sessions running now and those created or
closed since the day before. A session in `closing` that opened earlier than that was missed, so its need showed on `view/sessions`
(`counts.needs_me`, its needs listed) but not on the app's row or the hub's list. A `closing` session is live (it has not ended), so
it is now read like a running one.

**Changed (no new field, no new route)**
- `needs_me_sessions` on `views/home` apps, `needs_me.sessions` on `views/apps`, `needs_me` and `needs_me_total` on `views/home` and the
  app's Overview now include the needs of `closing` sessions of any age; the environment's views and `view/sessions` agree.
- A `closing` session's steps, spend and turns of the day also count, as a running session's do.

**Not changed.** A session stuck in `closing` for more than a day is not shown as such by itself (the quality plan's Q3).
