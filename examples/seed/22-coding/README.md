# 22 coding

An agent that fixes a failing test in a repository (docs/2026-11-09-design-coding-tools.md).
It builds on a one-agent chat and `06-team` (a child the agent spawns).

- A coding app wants a model that holds tool calls through a long turn, such as a
  frontier model through the gateway: the node's default open-weights model may return
  empty completions after its tool calls (the loop asks again twice, then the turn ends
  with no reply).
- The `fixer` lists the SDK's `workspace` among its subagents
  (`.subagents(workspace)`) and the bundle declares `uses: { coding: {} }`.
  That gives its model one typed tool per operation: `ws_read`, `ws_write`,
  `ws_edit`, `ws_list`, `ws_glob`, `ws_grep`, `ws_shell`, `ws_process`,
  `ws_status`, `ws_diff`, `ws_log`, `ws_commit`, `ws_checkout`, `ws_push`,
  and, where the environment turns `coding.browser` on and the node has a
  browser runtime, `ws_browser_navigate`, `ws_browser_snapshot` and the rest.
- It spawns a workspace (template `workspace`, task `app`, the alias of
  `coding.repo.app`, name `repo`): an actor whose state is the repository's.
  The workspace clones the alias's mirror into a work tree of its own on the
  branch `arbor/<session>/repo`.
- Each tool call is a message to the workspace, which performs the operation
  through the coding module, records it on its own ledger (`coding.read`,
  `coding.edit` with the hashes and the diff, `coding.commit`,
  `coding.push`) and answers the call. A file may be edited only once the
  workspace has shown it (read before write).
- `ws_push` asks a person first: approve the call (`arbor session call list`,
  `arbor session call answer`) and the branch lands on the remote. A shell command
  in the destructive set (`git push`, `rm -rf` outside the build directories,
  ...) asks the same way; an approval holds for the session.
- New in W3: it looks at `calc.go` with `ws_outline` before reading it, and makes the fix
  and its comment in one multi-edit (`ws_edit` with `edits`: each replacement found in the
  file as read, applied or reported).
- The `extender` changes code with `ws_patch`, Codex's grammar: an agent on a GPT model
  gets it in place of `ws_edit` and `ws_write`; `settings.yaml` turns it on for the
  extender whatever its model (`actor.extender.coding.tool.patch.enabled`). Ask it
  `add Sub, with a test`: it outlines the repository, adds `Sub` after `Add` and a test file
  in one patch (one `coding.edit` per file), and commits.
- Asked to start the app, it runs a dev server in the background (`ws_shell`
  with `background: true`, here `python3 -m http.server`), waits until it
  listens (`ws_process` wait until listening answers the port), opens
  `http://localhost:<port>` in the workspace's browser and reads the page
  (`ws_browser_snapshot`). Every command runs under the OS sandbox the node
  has (`coding.sandbox: auto`: Seatbelt on macOS, bubblewrap on Linux); the
  network, the browser's too, goes only through the workspace's proxy, which
  admits the dev server's own port.

Make the repository the settings name, a bare remote with a failing test:

```sh
mkdir -p /tmp/arbor-seed-22 && cd /tmp/arbor-seed-22
git init -q --bare -b main app.git && git clone -q app.git work && cd work
printf 'package calc\n\n// Add sums two numbers.\nfunc Add(a, b int) int { return a - b }\n' > calc.go
printf 'package calc\n\nimport "testing"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal("Add(2, 3) != 5")\n\t}\n}\n' > calc_test.go
printf 'module calc\n\ngo 1.22\n' > go.mod
printf '<!doctype html><title>Calc</title><h1>Calc: 2 + 3 = 5</h1>\n' > index.html
git add -A && git commit -qm seed && git push -q origin HEAD:main
```

Then, on a node with a `--coding-home` (`arbor dev` has one under its data
directory), and for the browser a `--coding-browser`: install playwright-mcp
and Chromium once (`npm install @playwright/mcp` in a directory of your
choice, then `npx playwright install chromium`) and give the node
`--coding-browser "node <dir>/node_modules/@playwright/mcp/cli.js"`:

```sh
arbor seed --only 22-coding
arbor session open --app seed-coding
arbor chat --session <id> "TestAdd fails: Add(2, 3) gives -1"
arbor session workspace list <id>
arbor session workspace log <id> repo
arbor session call list --session <id>        # the push waits for you
git -C /tmp/arbor-seed-22/app.git branch  # after the approval: arbor/<session>/repo
arbor chat --session <id> "start the app and tell me what its page shows"
arbor session workspace processes <id> repo   # p1, the dev server, and its port
arbor chat --session <id> --agent <the extender root's id> "add Sub, with a test"
```
