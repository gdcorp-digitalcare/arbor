# CLAUDE.md's account of the coding module, checked against main (2026-11-14)

**Report · stands · written by the owner with Claude sessions.**

Read at origin/main `d02418735f71845dc4c851ac8e4e01c218042e17` (Merge pull request #185 from loaapp/state-print).
Line numbers are CLAUDE.md's at that commit.

This is a list of the sentences in `CLAUDE.md` that describe the coding module and its use of the
workspace module (`github.com/loaapp/workspace`), each checked against the code on main. `CLAUDE.md`
is the owner's instructions file and this change did not edit it; each entry gives the correction in
a form whoever the owner tells can apply mechanically. The import lists in `internal/boundaries`
(`workspaceImports`, `internal/boundaries/workspace_test.go:25`) are right, and so, for the most part,
is the prose now: the protocol's packages, the remote workspaces' rows, `arbor workspace-server`, the
providers, `coding_process` and `engine/store/*` that an earlier reading found in the file were taken
out of `CLAUDE.md` by f1e6d87c (pull request #80, "coding: the HTTP workspace protocol is retired; a
workspace is local") and c17eb62a (pull request #84, "coding: one engine a workspace; the module keeps
its own rows (workspace v0.3.0)"). What is left is one stale sentence and one overlap. To use this
document: apply §1's correction, decide §2 if the owner wants it, and treat §3 as the scope of the
check.

## 1. Stale claims

### 1.1 The approval rules' parse is not `module/coding`'s `approve.go`

1. **As it stands** (lines 93 and 94, the second `module/coding/` entry):
   "ws_push once a session and a ws_shell the approval rules hold (approve.go: a bash parse,
   mvdan.cc/sh/v3/syntax, the destructive set and coding.approve) ask a person first)".
2. **What main has.** `module/coding` has no `approve.go`, only `approve_test.go`. The bash parse
   (`mvdan.cc/sh/v3/syntax`) and the destructive set are the engine's,
   `github.com/loaapp/workspace@v0.7.0/engine/approve.go:46`; Arbor's `go.mod:113` holds
   `mvdan.cc/sh/v3` only as `// indirect`, and no non-test Arbor file imports it. What stays in Arbor
   is who asked: `module/coding/host/approve.go` (the comment at its line 10: "The engine judges every
   command it runs ... Who approved a command is the embedder's to say"), and the patterns,
   `coding.approve` (`module/coding/config.go:382`, `module/coding/policy.go:48`).
3. **What removed it.** bd15313a "coding: the workspace engine is a package of its own, the module one
   caller of it" (2026-11-12, pull request #50) moved `module/coding/approve.go` to
   `module/coding/engine/approve.go`; 5675e368 "coding: the workspace engine is Loa's workspace module,
   imported at v0.1.0" (pull request #71) deleted that file from Arbor.
4. **Correction.** Replace "(approve.go: a bash parse, mvdan.cc/sh/v3/syntax, the destructive set and
   coding.approve)" with "(the engine's: a bash parse, the destructive set and coding.approve; who
   asked, module/coding/host)".

## 2. Overlap, not stale

The Layout block has two `module/coding/` entries: line 35 ("the coding module
(docs/2026-11-09-design-coding-tools.md): a workspace is an actor over a git worktree", through line 68) and line
87 ("the coding module (docs/2026-11-09-design-coding-tools.md, W1 and W2): a workspace is a clone of a repository
worked on by", through line 112). The second was added by 1da15a03 (2026-11-10, "docs: the coding
toolset's W2 in the brief's §9, ..."), the first by 91e7d55e the same day (the W3 layout); each has
been kept up to date since, and apart from §1.1 both are true. They repeat each other on the store
(`coding_workspace, coding_approval, coding_wait; store/memory|sqlite|postgres, storetest`, lines 55
and 109), `module/coding/host` and the wiring (`coding_module.go`). Folding them into one is an edit of
the owner's text, not a mechanical correction, so it is listed here and not proposed: the second
entry alone carries the SDK's `sdk/src/workspace.ts`, the methods' list, `coding.Answerer`, the git,
sandbox and proxy details and `browser.go`; the first alone carries the engine's API and what the
module keeps around it.

## 3. Not stale, checked

Each of these was read against main at the commit above.

- Line 3: `docs/2026-11-09-design-coding-tools.md` exists; "its HTTP workspace protocol and the providers W3 built
  were retired 2026-11-12: Arbor has local workspaces only" is true: `docs/workspace-protocol.md` is
  gone, and `git grep` finds no `WorkspaceProvider`, `workspace-protocol` or `workspace-server` in any
  non-document file.
- Lines 35 to 68: the engine's API as named exists in `github.com/loaapp/workspace@v0.7.0`
  (`engine.New`, `engine/engine.go`; `PeekRunning` and `Watch`, `engine/process.go`; `EventsAfter`,
  `engine/events.go`; `Standing` and `Checkpoint`, `engine/workspace.go`; `Close` and `Register`,
  `engine/engine.go`; `Output` and `Call.Approved`, `engine/command.go`; `gitws`'s `Place`, `PlaceAt`
  and `Remove`, `engine/gitws/place.go:108,192,309`; `engine/state` with `files`, `memory`,
  `statetest`); `live.go` and `open.go` are in `module/coding`; `IsSecretRef: domain.IsSecretRef` is
  handed in `engine.Config` (`module/coding/module.go:245`); `conflict.coding_fleet` is
  `module/coding/open.go:29`; `Guide` is `module/coding/host/host.go:704`.
- Lines 55 and 109: the module's one store has exactly the tables `coding_workspace`,
  `coding_approval`, `coding_wait` (the `CREATE TABLE`s of `module/coding/store/sqlite` and
  `store/postgres`), with `store/{memory,postgres,sqlite}` and `storetest`; no store package imports
  the workspace module.
- Lines 97 to 105: `--coding-home`, `--coding-roots` and `--coding-sandbox` are `cli/commands.go:205`
  to `208`; the helper's argument is `sandbox-helper` (`engine/sandbox/helper.go:33`, served first by
  `cli/root.go:85`); `coding.Answerer` is `module/coding/methods.go:261`; `Module.Run` is
  `module/coding/module.go:332`; `browser.go` and its `playwright-mcp` are there.
- Lines 111 and 112, and the import rules (line 344): `module/coding` imports `engine`, `engine/fault`,
  `engine/files`, `engine/gitws`, `engine/proxy`, `engine/sandbox` and `engine/state/files`;
  `module/coding/host` the engine and `engine/fault`; the address guard by `auth/oidc`,
  `module/outbound`, `script/httpmod` and the root; all as `workspaceImports` lists them. The list's
  other entries (the root's `engine/gitws`, `engine/proxy`, `engine/sandbox`; `cli`'s
  `engine/sandbox`) are not named in the prose, which claims only that the list decides.
- Line 391: `engine/fault` crossing into Arbor through the `Envelope…` methods.
- The pin: `go.mod:24` is `github.com/loaapp/workspace v0.7.0` (set by 40af3eb3, "coding: the
  workspace module at v0.7.0; loopback is plain under bubblewrap"). `CLAUDE.md` names no version, so
  nothing in it moves with the pin.
- The `cli/` entry no longer mentions `arbor workspace-server`, and no such command exists
  (`git grep workspace-server` outside `docs/` is empty; `cli/session_workspace.go:74` is
  `arbor session workspace`).
