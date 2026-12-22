# 2026-11-14: a type check not made is the warning `typecheck/skipped`; a node says whether it can type-check (`script/build/build.go`, `typecheck.go`, `domain/fleet.go`)

A build that finds no `tsc` used to skip the type check and say nothing on the routes the console reads. It now says
so, and nothing else moved: no field was renamed or removed, and a warning fails nothing.

**The build's result.** `POST /v1/admin/build` (the editor's Save, `arbor deploy`, `arbor dev watch`) and the console
module's `write_sources` / `check_build` answers carry, among their `diagnostics`, one diagnostic of code
`typecheck/skipped` and severity `warning` when the type check was asked for and not made: no tsc was found, or the
app has no `tsconfig.json` and the build no SDK path. `file` is the entry, `line` and `col` are 0 (no position). The
message (its `code: ` prefix, as a lint rule's; the console module's answers strip it) names the places looked in, in words, never a directory of the node (those are the operator's, on the node's `typecheck.looked` below), and what to do; show it as it is. `ok`
stays `true`, the build is stored and a publish goes on: the publish's own checks still ran. Example (as
sent):

```json
{"ok": true, "hash": "…", "diagnostics": [
  {"file": "app.ts", "line": 0, "col": 0, "severity": "warning", "code": "typecheck/skipped",
   "message": "typecheck/skipped: the type check was not made: no tsc was found in node_modules/.bin (or sdk/node_modules/.bin) beside the app or above it, beside the node's SDK, on the node's PATH, or in /opt/homebrew/bin and /usr/local/bin. The publish's own checks still ran. To have it made, install TypeScript where the node finds it (pnpm -C sdk install in a checkout, or npm install -g typescript)"}],
 "published": {"app": "care", "version": "0.1.0-dev.3", "revision": 3, "label": "latest"}}
```

Tell a warning from an error by `severity` alone (`"error"` makes `ok` false; `"warning"` never does), as for the
lint's warnings and `prompts/store-missing`.

**The node.** Each node's reflection (`GET /v1/admin/nodes`) and each row of `GET /v1/admin/views/nodes` carry
`typecheck`, what the node found at boot for its own builds: its own `tsc`, looked for beside the SDK it builds
against (`node_modules/.bin` from the SDK's directory up), then in its `PATH`'s directories and Homebrew's
(`/opt/homebrew/bin`, `/usr/local/bin`). An app built in its own project may find a `tsc` of its own beside it, which
the node cannot know at boot: `available: false` means a build that finds none of its own is published without a
type check (and its result says so), not that every build is.

```json
"typecheck": {"available": true, "tsc": {"path": "/opt/homebrew/bin/tsc", "version": "Version 5.9.3"}}
"typecheck": {"available": false, "looked": ["/…/sdk/node_modules/.bin", "/…/node_modules/.bin", "/usr/bin", "/bin", "/opt/homebrew/bin", "/usr/local/bin"]}
"typecheck": {"available": false, "tsc": {"path": "/usr/local/bin/tsc"}, "reason": "/usr/local/bin/tsc --version: exit status 1: …"}
```

The version is asked in the background after boot: for a moment after a node starts, a found `tsc` shows its `path`
with no `version` and `available: true`. Absent on a node that reflects none.

**The SDK's declarations.** The same reflection and each `views/nodes` row carry `sdk_types`: `true` when the
node's binary embeds the SDK's declarations (`make sdk-types`, what the editor loads from `GET /v1/admin/sdk/types`),
`false` when it serves the host modules' alone; the fact `arbor --version` ends with. Absent on a node that does not
say. Both routes are operators' (`admin:read`).
