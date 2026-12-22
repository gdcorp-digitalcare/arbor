# 2026-11-16: the edit's check failing is a conflict, `conflict.check_failed` (`module/coding`, the workspace engine v0.10.6)

The bump to the workspace engine v0.10.6 moved a code from one category to another, with no alias kept: a coding workspace's edit
gate (`coding.check.<language>`) and an edit's own check that fails now answer `conflict.check_failed`, no longer
`req.invalid.check_failed`. Nothing else about the refusal changed: the edit is put back, the reason carries the check's output.

**What a caller sees.** The code's category is `conflict`, so the edge's HTTP status is 409 (it was 400) and the CLI's exit code
is 5 (it was 2) wherever the refusal is the error of a request. Inside a session the refusal is a reply the agent reads (a
`ws_edit` or `ws_write` result's `error`), and a console reads it in the ledger's call result and in the activity's act the same
way, with the new code. A console that matched `req.invalid.check_failed`, or showed the refusal as the caller's bad input, changes
to `conflict.check_failed` and shows it as a refusal by what the workspace holds (a check that did not pass).

**The detail.** Both failures carry `{code: "check_applied", value: "no"|"put_back"}`: `no` when the gate refused the change before
it landed, `put_back` when the change's own check failed and the change was put back.

**One code more, at a commit.** `conflict.git_not_staged`, not retryable: a `ws_commit` with `paths` where git left files under them
unstaged is refused, the index restored (it used to answer "nothing to commit"). Its details are one
`{code: "not_staged_path", value: "<file>"}` for each file (at most 20) and `{code: "refused", value: "commit"}`. The agent is told
to call `ws_commit` again naming each file, or without `paths`.
