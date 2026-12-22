# 2026-11-16: an external id is the opener's (K-65; `docs/model.md` §2.1 "The external id")

What an open's `external_id` means changed, and so did where it is served.

Served shapes that changed:
- `external_id` is now **omitted** (it was always `omitempty`; the web types already take it optional) for anyone who
  is not the session's opener, not an operator and not a service holding `sessions:read_all`, on every body of the session that carried it:
  - `GET /v1/apps/{app}/sessions/{id}` (`session.external_id`);
  - `GET /v1/apps/{app}/sessions/{id}/view/overview` (`head.external_id`), and the session's other views that carry the head;
  - `GET /v1/sessions?mine=true` (each `sessions[].external_id`: a participant who joined later reads the row without it);
  - the ledger read and its stream's `session` frame (`session.external_id`, readers of the ledger who did not open it).
  The operator's admin views (`view/sessions`, `view/overview`, `view/spend`, the needs-me rows) still carry it: they are the
  operator's. Nothing else changed in shape. The console should show a session by its id, or by its labels, when the
  field is absent, and must not assume a participant sees the name the opener gave.
- `POST /v1/apps/{app}/ingress/{ingress}/sessions` (the open) and the partition post: where an open with an
  `external_id` used to answer 200 with an existing session whoever asked, it answers 200 with it only to the opener
  (and to an operator or a service holding `sessions:read_all`, with no `token`); anyone else gets **409 `conflict.duplicate`** (detail field `external_id`, code
  `duplicate`) with no session id, roots, token, participants or instances in the body.

New refusals on the open (`req.invalid.params`, field `external_id`):
- an anonymous caller's own `external_id` under 32 characters: detail code `too_short` (an identified caller keeps any id);
- an `external_id` starting `key:`, `a2a:` or `schedule:`: detail code `reserved` (the node derives its own under them).
  The console's open forms, if any, should mint a random id of 32 or more characters for an anonymous caller.
