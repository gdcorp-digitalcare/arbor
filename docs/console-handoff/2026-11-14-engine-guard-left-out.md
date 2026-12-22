# 2026-11-14: the workspace engine's guard of protected paths replaces Arbor's push refusal; what a checkpoint left out is on status and close (`module/coding`, `docs/coding-tools-design.md` §4)

The bump to the workspace engine v0.9.0 removed Arbor's temporary refusal of a push carrying a protected path (the entry of 2026-11-14 in `docs/console-handoff.md`, "a push that carries a protected path is refused", is superseded by this one: its details shape, its two `*.push_unjudged` codes and its prompt wording no longer hold; that file is frozen and keeps it) and put the engine's guard in its place.

**The refusal.** Commit (a whole-tree `ws_commit`), `ws_checkout` of a dirty tree and `ws_push` that would carry a
protected path are refused `auth.forbidden.protected_path`, not retryable. Its details are one `{code: "protected_path",
message: "added"|"changed"|"deleted", value: "<path>"}` for each path (at most 20), `{code: "protected_total", value: "<n>"}`
(how many in all) and `{code: "refused", value: "commit"|"checkout"|"push"}`. This replaces the old shape
`{field: "path", code: <change>, message: <path>}`; a console that read it changes to the new one. A nested repository at a
whole-tree commit is the same code with a `repository` detail naming its directory (it was `internal.git`). Two codes are new
at a commit: `conflict.git_unreadable` and `conflict.git_index_locked`, passed through with their `next`.

**Where it shows.** An agent's `ws_push` is refused at the ask, before a person is asked (no approval appears), with the
engine's error. A push under a remembered approval, the operator's route (`POST .../workspaces/{actor}/ops` with
`{"kind":"push"}`) and a participant's post are NOT refused at the door any more: the route answers 202 and posts, and the
refusal is the workspace's `coding.result` entry `{op: "push", ok: false, error}`, carrying the details above. `arbor session
workspace push` follows that entry and returns its code and reason as the error (the path is in the reason; the details do
not cross the CLI).
`conflict.push_unjudged` and `unavailable.push_unjudged` are gone: a plan or a push the engine cannot make is the engine's
own error (`unavailable.git_push` for a remote it cannot read).

**The approval's prompt** is the engine's push plan, read from the remote when the approval is asked: after the first line,
"it sends 3 commits since the remote's branch (<head>)", or "it sends 2 commits: the remote has no such branch; the nearest
commit it has is <commit>", or "it sends no commit: the remote's branch is at <head> already"; the count is the engine's
and includes a merge's sides. The PROTECTED block and the "could not be listed" line no longer exist (a push the engine
would refuse is refused at the ask). `conflict.push_moved` is unchanged in shape and now compares the plan's head.

**What a checkpoint left out.** The reply of `coding.checkpoint` (result and fact) carries `left_out` (path and change, an
empty list for none), `left_out_total` and `only_left_out` (the engine's). The workspace's row keeps the last checkpoint's
(`left_out`, the names as `"<path> (<change>)"`, at most 20, the total whole). `coding.close`'s reply and fact carry
`left_out`, `left_out_total` and `only_left_out` when anything was left out; `status`'s result carries the same three and a
sentence in its text. A tree dirty only by left-out paths gets no second checkpoint.

For the store: `coding_workspace` has a new column `left_out` (a JSON text; the stores create it, nothing migrates) and
`coding.Store` a method `SetLeftOut`; the placement table classes it routed.
