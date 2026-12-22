# 2026-12-17: paths the owner hides are counted, never named (`left_out_hidden`, `hidden`, `hidden_total`)

A path that `coding.paths.deny_read` hides (the built-in patterns included) is named in no workspace reply, note, fact or log line. A count is said instead. Additive fields, and one removal in a refusal's details. From the workspace module v0.12.0 and v0.13.0 (`module/coding`).

| Where | Change |
|---|---|
| `ws_status` result (`status` method) | gains `hidden` (a count, absent when none); `files` no longer lists hidden paths; `total` counts the listed files only |
| `ws_diff` result | gains `hidden` (a count); the diff of a hidden path is left out and the text ends with a line saying how many |
| checkpoint reply and fact, close reply and fact | gain `left_out_hidden` (count, absent when none); `left_out` holds protected paths' names only; `left_out_total` still counts both |
| the workspace row's left-out fact (`LeftOut`, JSON text) | gains `hidden` (count); `names` are protected paths only |
| status and fork notes | say "N protected or hidden path(s)" and "and N hidden path(s)" |
| a refusal of commit, checkout or push over hidden paths | details carry `hidden_total` (and `hidden_commit` with a commit hash, for a push); the old `hidden_path` detail (the path) is gone |
| `ws_diff` `path`, `ws_commit` `paths` | literal paths, not patterns: a glob in `path` answers "no changes" with a note saying so, a glob in `paths` is refused with the same note appended to the reason |

What the console must honour:
- Show a hidden count as a count ("3 hidden paths"), never look for names in `left_out`, `files` or a refusal's details.
- A client that ignores the new fields loses nothing it showed before, except that hidden files no longer appear in a status file list.
