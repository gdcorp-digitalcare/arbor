# The coding toolset

**Design · built through W3 · written by the owner with Claude sessions.**

Written 2026-11-09 with the owner, from a research pass over the coding agents that do
well (Claude Code, Codex, Gemini CLI, Amp, Cursor, OpenCode, Cline, Aider, OpenHands,
SWE-agent and mini-SWE-agent) and the sandboxing and guardrail record of 2025 and 2026.
The four reports are `docs/research/coding-tools-2026-11-09/`, every fact cited. This
document is the brief: what an agent on Arbor gets when its bundle asks for files and a
shell, where the files live, what keeps the node and the person safe, and what the
build is. Where this document and the code disagree, the code wins.

The HTTP workspace protocol (`workspace-protocol/1`), its providers and everything this
document says W3 built for them were retired on 2026-11-12: Arbor has local workspaces
only, and the first remote workspace will be a Workspace daemon of Loa's workspace project
(`loaapp/workspace`) reached over `workspace/1` (MCP).

The owner's decisions (2026-11-09): local first; the sandbox a hard requirement; a
long-running command a held call; **git is the model** (a workspace is a clone of a
repository, the work is commits on a branch, the deliverable is a pushed branch: a
capability that exists and a pattern not to fight, in place of a side repository the
agent cannot see); **the workspace is an actor** and the tools are messages to it (one
agent may hold several workspaces, each encapsulating its files, its processes and its
git state, with commit and push as messages like any other); priority above content
encryption and replay timers, because a real use case needs it soon; the browser (a
running web app the agent can see) in this program.

## 0. What the research settles

Each of these has its evidence in the research reports; the sections below build on them.

- **Few tools, exact semantics.** A read with offset and limit, a write, an exact-string
  edit that must match once or be told `replace_all`, glob, grep, a shell. Claude Code,
  OpenCode, OpenHands, Cline's SDK and SWE-agent's current default all converged here.
  Codex is the exception (a trained patch grammar, no file tools), and the agents that
  serve GPT models give them that patch tool and everyone else the replace tool.
- **The first error carries the recovery.** After one failed edit the chance an edit
  eventually succeeds falls from 90% to 57% (SWE-agent). A miss returns the closest
  real lines; an edit already present says so; the result shows a window after the
  change; tolerance is tiered (exact, then trailing whitespace, then quote and dash
  variants) and never edit-distance guessing; a syntax check before the write that
  rejects a broken edit lifted SWE-agent three points.
- **Every result is bounded and says how to narrow.** About 2,000 lines or 25k tokens
  per read, 100 matches per search, about 30k characters of shell output head and tail
  with the full stream kept where the agent can read it. Every returned character is
  re-sent every turn.
- **Command allow and deny lists are not a security boundary.** Cursor's were bypassed
  four ways; Gemini CLI ran an exfiltration chained after an approved grep; Codex's
  `git show --output` rewrote git config; Anthropic's docs say so of their own rules.
  The boundary is the OS sandbox around the shell (Seatbelt on macOS, bubblewrap on
  Linux) with the workspace writable, everything else read-only, no network unless
  allowed by domain through a proxy outside the sandbox. Command text decides only
  when to ask a person.
- **The escapes of 2025 and 2026 write a file a trusted tool later runs**: git hooks
  and config, editor task files, the agent's own settings, a repository `.env` that
  redirects the agent's home. Protected paths go well beyond `.git`, and the agent never
  edits its own policy.
- **Path checks were CVEs** when they prefix-matched or followed symlinks. The child's
  environment is an allowlist, never the parent's. Credentials belong at the egress,
  never in the sandbox or the model's context.
- **Nobody indexes.** Grep, glob and an outline; exploration in a read-only subagent
  that returns findings, which Arbor has.
- **Git is the safety net everyone ends up with.** Aider commits every change and
  undoes by commit; Claude Code's own checkpoints miss what the shell changed; the
  Replit incident was an agent that could not roll back and said so wrongly.

## 1. The model

A **coding** resource module (`module/coding`, `docs/2026-10-04-design-resource.md`'s five faces),
declared by a bundle (`uses.coding`), and a **workspace**, a behavior the SDK ships over
the actor (`workspace()`, beside `relay()` and the A2A task), whose receive handles the
operations by calling the module's methods. Nothing in the kernel, the runtime or the
loop changes: the module's methods are recorded host calls of the workspace actor's
steps, and the agent's tools reach the workspace through machinery that exists, a held
call with a staged send (`domain.ToolCall.Pending`, `domain.SendingCall.StageSend`,
`CompletionToken`).

**A workspace is an actor.** An agent whose definition lists the workspace among its
subagents spawns one per repository it works on (`ctx.spawn('workspace', { repo, ref?,
branch? })`), holds its address, and may spawn several. The workspace's state is the
repository's: the clone's path on the node, the remote, the branch, the head, whether
the tree is dirty, the background processes (§2.8), shown in its projection under
`arbor.coding.workspace` the way the A2A task shows its state, so the console and a
ledger reader see it without a seam. Its ledger is the complete record of what was done
to the files: every operation a committed step with its host call and its event. Its
outbox carries the operations' facts for whoever watches (a diff, a command's output
tail, a commit, a push). It ends when its parent terminates it, when its parent closes itself (an actor's own
close ends its subtree in the same commit, docs/model.md §2.8: the workspace is closing at
that commit and makes its final checkpoint in its close turn, as under a terminate), or the
session closes: the module pushes nothing on its own; a dirty tree is committed as a final checkpoint
(§4) so nothing is lost, and the clone is kept for the retention the environment sets.
A workspace exposed by its parent (`expose: true`) takes posts from participants: a
person types `run the tests` or `commit` to it from the console or the CLI as they
would to any exposed child, and reads its stream.

**A tool is a message to the workspace, and the model only ever sees the tool.** The
module gives an agent that may spawn workspaces one typed tool per operation (§2), each
with its JSON schema, its caps and its recovery text; the model composes no message and
never learns the wire shape (the owner, 2026-11-09: a weaker model must not be asked to
compose messages). The message is the implementation. A call's handler stages a send to the named
workspace (the `workspace` argument, defaulting to the agent's one open workspace)
carrying the operation and the call id (no token: a secret in a message would sit in
the ledger), and returns `Pending` correlated with the workspace's actor id. The step commits the held call and the
send together. The workspace's turn performs the operation through the module's method
(a recorded host call, the result on its own ledger), emits the operation's fact on its
outbox, and answers the held call through the module's host as the coding service, which
first checks that the hold names the workspace answering. The agent's loop resumes the
call with the answer as its result. A long-running command is the same
path with a longer wait. The cost is two more commits per operation than a tool run
inside the agent's step; on SQLite a few milliseconds each, and what it buys is the
record, the encapsulation and the sharing above.

**The workspace is a protocol with pluggable providers, chosen by the environment**
(the owner, 2026-11-10; the protocol and its providers were retired 2026-11-12, and every
workspace is local now). `Workspace` is the contract: open, stat, read, write, list, glob,
grep, exec (a process under a policy: writable roots, hidden paths, network through the
proxy or none), the processes (list, output, wait, kill), snapshot and restore (§4),
close, and the policy it was opened with. It is written down as a wire contract
(`docs/workspace-protocol.md`, with the W3 build) so an implementation outside this
repository can satisfy it, and `module/coding/workspacetest` is its conformance suite,
run against every provider as `coordtest` runs against every store, and from the binary
against any server by `arbor workspace-server conformance` (built 2026-11-11). The environment
names the provider, `coding.workspace.provider`:

| provider | where the files and the processes are |
|---|---|
| `local` (this program) | a directory on the node; the file operations and git in Go on that directory; a process under the node's **sandbox strategy**, `coding.sandbox`: `auto` (the strongest the node has: Seatbelt on macOS, bubblewrap on Linux; nothing else unless `none` is allowed), `seatbelt`, `bubblewrap`, or `none` (a plain directory, no isolation; a person writes it for a dev box and the node warns at boot) |
| `cloudflare` (W3) | a Worker in front of Cloudflare's Sandbox SDK that speaks `workspace-protocol/1`: the stack Loa Edge Services sits on, internet off by default, credentials added by an outbound handler; the node holds no files |
| `docker` (W3) | the reference server (`arbor workspace-server`) in a container the operator runs, the same contract over HTTP (`deploy/workspace-relay`) |

The module's operations, the workspace actor, the agent's tools, the record and the
approvals are the same whatever the provider; only where `exec` runs and the files live
differs. A `local` workspace is bound to its node, so a node whose environment uses it
refuses to join a fleet (built in W3 as a refusal at the open, `conflict.coding_fleet`,
on a node that shares the fleet with another live node: §9 "W3"); a fleet uses a remote
provider, named by a workspace provider record (`arbor admin workspace-provider set`).

**Repositories are the environment's.** The bundle never names a remote. The
environment's settings declare aliases, `coding.repo.<alias>.url`, `.ref` (default the
remote's default branch), `.auth` (a `secret:` reference to a token or a deploy key, or
none), `.push` (`branch`: the session's branch only, the default; `none`), and a
workspace's spawn input names an alias; `coding.repo.any: true` lets an input carry a
URL the allowlist of `coding.network.allow` admits. `coding.workspace.local: <path>` is
the dev node's exception: a spawn with `{ local: true }` works in that existing clone on
the node (the owner beside his agent), on a branch of its own, and the node must list
the path under `--coding-roots`.

**The module's store** (`coding.Store`: `coding_workspace`, `coding_approval`,
`coding_wait`; memory, SQLite, Postgres, a contract suite) holds what the actor's state
should not: the tree's location per workspace actor, the node that holds it, the mirror,
the engine's state directory, the policy it opened under, the approvals and the held
waits. The workspace engine (`github.com/loaapp/workspace`, since its v0.3.0 one
workspace's) keeps no row: its state, the processes' pids and ports, their whole output
and the large outputs and diffs it kept, is files in that directory under
`--coding-home`, and the module holds an engine for each workspace in use. Content is in
the tree; a browser's screenshot is in the node's `ArtifactStore` under
`coding.Home(app)`.

**The policy** is the environment's, flat keys as every setting (`docs/2026-10-23-design-overlay.md`):

| key | meaning | default |
|---|---|---|
| `coding.repo.<alias>.*` | the repositories, above | at least one, or `coding.workspace.local` |
| `coding.workspace.provider` | retired 2026-11-12 with the workspace protocol: every workspace is local | |
| `coding.tool.patch.enabled` | `ws_patch` in place of `ws_edit` and `ws_write` (also `actor.<name>.coding.tool.patch.enabled`) | the model's family: on for a GPT, o-series or codex id on OpenAI's `responses` or `chat` API |
| `coding.sandbox` | the `local` provider's strategy: `auto`, `seatbelt`, `bubblewrap`, `none`; `none` is written by a person for a dev box and is a boot warning on the node | `auto` |
| `coding.network.allow` | domains a process may reach through the proxy; the workspace's own listening ports are implied (§5) | none |
| `coding.paths.deny_read` | globs the file operations and the sandbox may not read, added to the built-in list | `.env*`, `*.pem`, `*.key`, `id_*` |
| `coding.env` | the child's environment: name to literal or `secret:` reference, resolved by `secrets`; nothing else is inherited | `PATH`, `HOME`, `LANG`, `TMPDIR` set by the module |
| `coding.shell.timeout`, `coding.shell.max_timeout` | a command's default and ceiling, seconds | 120, 600 |
| `coding.shell.output_chars` | characters returned inline | 30,000 |
| `coding.check.<language>` | a command run on an edited file of that language before the write lands; a non-zero exit rejects the edit | none |
| `coding.approve` | patterns (full invocation, every subcommand) that hold the call for approval, beside the built-in destructive set | built-in |
| `coding.browser` | `on` or `off` (§5) | `off` |
| `coding.keep` | how long a closed workspace's clone is kept | 7 days |

A revision that declares `uses.coding` against an environment with no repository and
no local path is refused by the requirements check (`coding.repo required`); an
environment may refuse the capability (`capability.arbor:coding: false`) as it refuses
`arbor:http`, or narrow it to the repositories on listed hosts
(`capability.arbor:coding: {hosts: [github.com]}`, against `coding.repo.<alias>.url`).
Since C2 of `docs/configuration-model.md` the section is the module's own
(`module/coding.Config`, its Settings face); an agent may have its own checks,
`actor.<name>.coding.check.<language>`, which the workspaces it spawns keep. The operator's ceilings are node flags: `--coding-home` (where mirrors and
clones live), `--coding-roots` (what `local` may name; absent, refused), `--coding-quota`
(bytes per workspace, default 2 GiB), the timeout and output maximums,
`--coding-sandbox` (the strategies the node allows; `none` must be listed for an environment to choose it, and under `none` a command there can write the repository's git configuration, so a repository's auth is refused with it (at the settings' write, at a workspace's open and at its push): it could redirect the push or the mirror's fetch and obtain the token, `auth.forbidden.coding_unconfined`), `--coding-browser` (the browser runtime, §5).

## 2. The operations

Each is a message kind the workspace takes and a tool the agent is given under the
`ws_` prefix with a `workspace` argument. Descriptions are written for the model: what
replaces which shell habit, the caps, the recovery. The artifacts module owns `read`
and `search`, hence the prefix.

### 2.1 `read(path, offset?, limit?)`

The file as numbered lines (`N: text`), from `offset` (1-based, default 1) up to
`limit` lines (default 2,000), at most 50 KiB or 25k tokens per call, a line cut at
2,000 characters with a marker. Past the cap the result ends with a notice naming the
lines shown, the total and the next `offset`. A directory lists its entries. A missing
file answers `not_found.file` with up to three nearest paths. A binary file (a NUL in
the first 8 KiB) and a file over 20 MiB are refused with the shell as the suggested
route. An image file is returned as an image part when the asking agent's model carries
images (`model.Capabilities.Images`), else refused with the reason. The workspace
records the content hash it showed (§2.3) in its own state.

### 2.2 `write(path, content)`

Creates the file with its parents, or overwrites it. An overwrite of a file whose
current content this workspace has not shown is refused with
`conflict.unread_overwrite` and the instruction to read it first; a file that changed
since it was shown answers `conflict.stale_read` the same way. Content with an omission
placeholder (a line that is only `...` or `// rest unchanged`) is refused. The result
names the path, the byte count and the line count.

### 2.3 `edit(path, old_string, new_string, replace_all?)`

The primary write path. `old_string` must occur exactly once, or `replace_all` is set;
identical strings and an empty `old_string` are refused. Matching is tiered and each
tier must still be unique: exact; then with trailing whitespace ignored per line; then
with typographic quotes, dashes and non-breaking spaces normalised. The file's line
endings are kept. Failures teach: no match answers `not_found.edit_match` with the
closest lines of the file (a line vote on where `old_string` would start) and, when
`new_string` is already present, says the edit may already be applied; several matches
answer `conflict.edit_ambiguous` with their line numbers and the two remedies. The
result shows the edited region with four lines of context either side, after any
`coding.check.<language>` command ran; a failing check rejects the edit, keeps the file
as it was and returns the check's output with the region.

The read-before-write rule: a file may be edited or overwritten when this workspace
showed its current content, through `read` or a `shell` command that printed it whole
(`cat`, `sed -n`, `head`, `tail` of one file, no pipe). The shown hashes are the
workspace actor's state, so the rule survives a crash and a resume and needs nothing of
the loop. An edit whose `old_string` still matches uniquely goes through even when the
file drifted, and the result says the file has other changes.

### 2.4 `list(path?, depth?)`

A tree from the clone's root or `path`, `depth` default 2, gitignore-aware, with file
sizes, at most 500 entries and a notice to narrow.

### 2.5 `glob(pattern, path?, limit?)`

Files matching a glob (`**`, `{a,b}`), newest first, at most 100 (`limit` up to 500),
gitignore-aware, a truncation flag with the count.

### 2.6 `grep(pattern, path?, include?, mode?, limit?, offset?)`

Ripgrep semantics, run by the module's own matcher in Go (no dependency on an installed
`rg`; RE2 syntax, said in the description), gitignore-aware. `mode` is `files`
(default: paths with counts), `content` (`path:line: text`, at most 2 KiB per line) or
`count`. At most 100 items per call, paged by `offset`; past the cap the result says
how to narrow. A pattern the engine rejects is an error carrying the engine's reason,
never an empty result. Reading rules apply to what grep reveals: a `deny_read` path
never appears.

### 2.7 `shell(command, cwd?, timeout?, background?)`

One command under `bash -c` (never the person's login shell), inside the workspace's
sandbox (§3), in `cwd` (default the clone's root; outside it refused), with the
environment `coding.env` builds and `PAGER=cat GIT_PAGER=cat LESS=-R
PIP_PROGRESS_BAR=off TQDM_DISABLE=1 NO_COLOR=1 CI=1`. Stateless: a `cd` or an export
in one call means nothing to the next, and the description says so. Interactive
programs are not supported and the description names the flags to use instead.

The result: the exit code, `stdout` and `stderr` merged in order, up to
`coding.shell.output_chars` as a head and a tail with the elided count between, and,
when more was produced, the handle of the full output (kept in the workspace engine's
state by its digest, readable with `read` by that handle, `artifact:<ref>`, until the
workspace's tree is pruned). Output is
capped at 64 MiB; a command that passes it is killed and the result says so. A
timeout kills the process group and the result states it with the output so far.

`background: true` starts the command, answers at once with its process id and the
first second of output, and the process lives on in the sandbox until it exits, the
workspace ends or `process kill`. Its output streams to the artifact store and its
tail to the workspace's outbox. This is how a dev server runs (§5).

### 2.8 `process(action, id?, until?, pattern?, timeout?)`

The workspace's background processes. `list` (id, command, state, port if it is
listening, started at); `output` (the tail of its output, paged); `kill`; and `wait`:
the workspace answers the agent's held call when the condition is met, `until: exit`
(the exit code), `until: listening` (the port the process bound, read from the
sandbox's process table), or `until: output` with `pattern` (the matching line), and
`timeout` (default 120 s, ceiling `max_timeout`) answers it with a timeout result
rather than failing it. The wait costs the workspace nothing between the ask and the
answer: its watcher is the module's node service, which posts the answer to the
workspace when the condition holds, and the workspace's next step answers the call.

A held call is not an authorization device: `approval` is one of its three reasons,
and `external`, the one used here, is for a result that arrives from outside the step.
Because the workspace is an actor, the asynchronous shape exists too at no cost: every
process transition is an entry on the workspace's outbox (`coding.process`), so a plain
actor or a parent's binding hears an exit as a message and wakes a new turn. The tool
keeps the held shape for the model's sake (the owner's rule: the model composes no
message and does not manage its inbox); code may use either.

A foreground command that outruns its `timeout` is not killed when
`coding.shell.on_timeout` is `background` (the default): it becomes a background
process, the answer carries its id and the output so far, and the agent may `wait` on
it. The alternative, `kill`, is for CI environments.

### 2.9 Git: `status`, `diff`, `log`, `commit`, `checkout`, `push`

The clone's own git, run by the module on the node's side of the sandbox (§4).
`status` (the branch, the head, changed files); `diff(ref?, path?)` (the working tree
against the head, or two refs, capped as a read); `log(limit?)`; `commit(message,
paths?)` (stages the paths, or everything, and commits as the session's identity with
hooks disabled; answers the hash); `checkout(ref)` (a commit on the branch, a
checkpoint ref or a tag; a dirty tree is committed as a checkpoint first, the commits the branch moves off kept, and a tree holding a protected path refused, §4);
`push()` (the session's branch to the alias's remote, held for approval unless
`coding.repo.<alias>.push` is `branch` and the person approved it for the session;
answers the remote branch and head). Nothing else of git's remote surface is exposed;
inside the sandbox `git` works on the clone without credentials.

### 2.10 `patch`, `outline` and the multi-edit (W3)

`patch(patch)` with Codex's grammar (`*** Begin Patch` … `*** End Patch`), verified whole
before a byte is written, a `coding.edit` fact per file, offered to the GPT family in place
of `edit` and `write` (`coding.tool.patch.enabled`); `outline(path?)`, a file's or a
directory's definitions with their lines (Go by `go/parser`, TypeScript, JavaScript,
Python and Rust by declaration scanners, the rest by top-level lines; not tree-sitter:
§9 "W3"); `edit` with `edits`, the order-independent multi-edit that applies what matches
and reports `no_match`, `ambiguous` or `overlap` for the rest.

## 3. The guardrails

Layers, each honest about what it is. Command text never grants safety.

**Paths, in the file operations (Go).** Every path is resolved against the clone's
root: `EvalSymlinks` on the parent, a case fold on a case-insensitive volume, a
comparison against the separator-terminated root, never a string prefix; the open is
`O_NOFOLLOW` on the last component and the resolved path is checked again after the
open. Outside the root is `req.invalid.path` with the root named, in every mode. Writes
to the protected list are refused in every mode: `.git` and everything under it, any
`gitdir:` pointer file, `.gitconfig`, `.gitmodules`, `.env*`, `.vscode`, `.idea`,
`.claude`, `.cursor`, `.codex`, `.gemini`, `.mcp.json`, `.arbor` and `arbor.yaml`'s
secrets block, shell rc files, `.npmrc`, `.yarnrc*`, `.pypirc`, `.husky`,
`.pre-commit-config.yaml`, `lefthook.yml`, `.github/workflows`, `.gitlab-ci.yml`;
creating a directory that would hold `HEAD` and `objects` is refused. `deny_read` paths
answer `auth.forbidden` with the rule named, and a read denial denies the write and
the creation of that path too. A hard link whose link count is more than one and
whose other names cannot be shown to be inside the root is treated as outside.

**The sandbox, around every process (OS).** The shell runs only under a sandbox:
Seatbelt on macOS (`sandbox-exec` with a profile the module generates per call: deny
by default, the clone and the module's temp dir writable, `.git` and the protected
list and `deny_read` denied inside it, reads of the system elsewhere, network only to
the proxy's loopback port), bubblewrap on Linux (bind mounts the same way, the network
namespace removed, the proxy reached over a Unix socket, `--new-session`,
`--die-with-parent`, nested user namespaces refused), with `cgroup` limits where the
node has them (memory, pids). Anthropic's `sandbox-runtime` is the reference for both
profiles and is read, not vendored. If the sandbox cannot be set up, the command is
refused (`unavailable.sandbox`, the reason named) and nothing runs: there is no silent
fallback. `coding.sandbox: none` is the only way to run without one; the node logs it
at boot and the console's handoff names it as a warning.

**Network, through a proxy (Go and OS).** The sandbox has no route out. The module
runs one HTTP CONNECT and SOCKS5 proxy per node on loopback, outside the sandbox; a
process reaches it through `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY`. The proxy
admits a host when `coding.network.allow` names it (exact or `*.suffix`), resolves it
and refuses loopback, link-local, multicast and metadata addresses, through the node's
`egress` guard (the workspace module's package); loopback is allowed only to ports the workspace's own background
processes bound (§5). Tools that ignore proxy variables (plain `ssh`, most database
drivers) do not connect, and the description says so. TLS is not terminated; domain
fronting is a known gap.

**Credentials (Go).** A repository's `auth` is used by the module's git on the node's
side (clone, fetch, push), resolved by `secrets` at the moment of the call and handed to git down a pipe when
git asks (never the process's environment), never written into the clone's config,
never inside the sandbox, never in a recorded call. The child's environment is
`coding.env` and the module's fixed variables, built from scratch, never
`os.Environ()`.

**Approvals (Go, through the loop's holds).** Command text decides when to ask, not
what is allowed: `coding.approve` patterns and the built-in destructive set (`rm -rf`
outside the clone's build directories, `git push`, `git reset --hard`, `git clean -f`,
`git checkout -- .`, `chmod -R`, `curl … | sh`, `mkfs`, `DROP`, `TRUNCATE`) hold the
agent's call for approval (`domain.ToolCall.NeedsApproval`) before it is sent to the
workspace; the existing mechanism and the existing console and client surfaces. The
invocation is parsed with a POSIX shell parser; every subcommand of a chain,
substitution, pipe and loop body is checked; a command the parser cannot fully analyse
is held. An approval is remembered for the session only, keyed on the normalised full
invocation, never on a prefix; a person promotes a prefix to `coding.approve_allow`
through the draft; the agent cannot. A `push` is an approval unless the environment
says otherwise. `app.guardrails` rules apply to these tools as to any, and
`per_turn_cap` bounds them. A post from a participant to an exposed workspace is
judged by the same rules, with the participant as the one asked.

**Limits (Go and OS).** Timeouts kill the process group; output is capped and
spilled; reads and writes are capped (§2); at most 8 background processes and 4
concurrent commands per workspace, 64 per node; `--coding-quota` per clone checked on
write and on the watcher's tick; memory and pids through cgroups on Linux where
available, and the result says when a process was killed by the kernel.

**The trifecta, stated.** The module computes, per environment, which legs a coding
actor holds: it reads untrusted content (always, the repository), it holds private
data or credentials (`coding.env` or a repository's `auth` names a secret), it can
reach out (`coding.network.allow` is not empty, or a push is allowed). The
requirements check warns when all three hold, and `coding.trifecta: acknowledged` by a
person clears the warning. Not a control; a fact the person sees.

## 4. Git, the record and recovery

**The clone.** A workspace opens as a clone of its alias: the module keeps one bare
mirror per remote under `--coding-home` (fetched on open, so a second workspace of the
same repository is cheap) and a work tree per workspace, checked out at the alias's
`ref` on the branch `arbor/<session short id>/<workspace name>` (or the spawn's
`branch`). Credentials stay on the node's side (§3). A `local` workspace is an
existing clone the node lists under its roots, on a branch of its own the same way, its
remote whatever the clone has.

**Commits are the agent's.** `commit` is a message like any other, so the agent (or a
person posting to an exposed workspace) decides what a commit is and says why, as a
developer would. The module commits on its own in two cases only, as a **checkpoint**:
before a `checkout` leaves a dirty tree behind, and when the workspace ends dirty. A
checkpoint is a real commit on the branch, authored by the session's identity with a
message naming the step, because the owner's rule is to use git as it is rather than
hide state from it. Every commit's hash is recorded on the step that made it
(`coding.commit` event), as every operation is (`coding.write`, `coding.edit`,
`coding.exec`, `coding.process`: the path or command, the hashes before and after, the
diff capped at 64 KiB with the rest in the artifact store).

**Recovery is git's.** `checkout(ref)` restores the tree to any commit on the branch;
`log` and `diff` show what happened; a person does the same with their own git on the
pushed branch. A replay reads the recorded operations and never re-runs them. A fork
with live tools re-opens the workspace at the commit recorded on the fork's step (the
head at that point, or the last checkpoint before it) on a new branch, so the copy
starts where the original stood; the module makes a checkpoint at the end of any
workspace turn that left the tree dirty when `coding.checkpoint: turn` is set, for
environments that fork often, and otherwise only at the two moments above.

**Delivery is a push.** `push` sends the session's branch to the alias's remote, held
for approval; the answer names the remote branch and head, for a person or a service
above the node to open the pull request. Opening it through a provider's API is the
connections module's, later.

A push refuses a steering configuration in the clone's or the mirror's git config (a `pushurl`, a `url.*.insteadOf`, a
`core.sshCommand`, an `http.*` or `credential.*` key, or a remote URL that is no longer the mirror's own) as
`conflict.git_config`, the key in the reason, before any credential is carried (workspace v0.11.1).

**What the push's approval shows** (built 2026-11-14, `module/coding/push_prompt.go`; reading the engine's plan since the
v0.9.0 bump). The prompt a person reads in the needs list and Chat is the plan the engine computed
(`Engine.PushPlan`, `gitws.PushPlan`), asked for when the approval is asked for: the engine reads the remote's
refs at that moment with the push's credential, compares the branch's head with what the remote has, and says what
it would send; Arbor computes nothing of it. On its first line the branch, the head commit it describes (`push
branch … at 1a2b3c4d5e6f of workspace …`) and the repository (its alias and URL, any credential in the URL left
out); then the commits ("it sends 3 commits since the remote's branch (…)", or for a branch the remote does not
have yet "it sends 2 commits: the remote has no such branch; the nearest commit it has is …"; the count is
git's `rev-list --count`, a merge's sides included; "it sends no commit" when the remote is already at the head);
and the paths between what the remote has and the head, under `added`, `changed` and `deleted`, each kind at most
20 paths (`coding.PushListed`) with the rest counted ("and 37 more added"), a path past 160 characters cut in its
middle, and "and N more paths the plan does not name" where the engine named fewer than it counted (it names at most
500). Its last line is the approval's reach: "this approves further pushes of this branch for the session". That
is true as built: the approval is remembered under the workspace (`push:<actor>`), and a workspace's push always
sends its own one branch (`engine.Config.Branch`), never the one its tree has checked out, so the key is the
branch. A local workspace's plan says its push sends nothing. **A plan the engine would refuse is its refusal at
the ask, and nobody is asked**: a protected path in what would be sent (`auth.forbidden.protected_path`, §4
"The engine's guard"), a remote that cannot be read (`unavailable.git_push`), a row or a tree that is not there, a
branch the remote holds at a commit the clone lacks; the error is the engine's, passed through with its details,
so there is no PROTECTED block and no "could not be listed" line any more. The facts are in the prompt only: a held call carries no structured details
beside it (`domain.HeldCall.Params` is a client tool's answer schema, not a place for
facts). **A later push under a remembered approval is shown to nobody**: what it carries
was not seen by the person who approved the first. Whether that stays is the owner's
decision, pending. **What is approved is what is sent** (2026-11-14). The head the prompt names is kept for
the call that asked, as a row of `coding_approval` keyed `push-ask:<agent>/<call>` whose
`by` holds the head (one row an ask, read only by that call's answer, removed with the
session's rows). When the person approves, the module reads the engine's plan again (the remote now): at
the head shown, the push is sent and the approval remembered (a plan that is now refused is that refusal); moved (the agent's own
`ws_commit` in the same response, the operator's `checkout` through the module's route,
a participant's post to an exposed workspace), the push is not sent, the approval is not
remembered, and the call's result is `conflict.push_moved`, not retryable, naming both
heads and telling the agent to call `ws_push` again; that new call is a new ask, with what
the push carries then, and a person answers each one, so nothing loops without a person.
A denial and a timeout are as before. The check is at the answer: the workspace performs
the push a moment later, from its own turn. While approvals are remembered for the
session, a head that moves AFTER a successful first push is sent without a person, and a
head that moves BEFORE the answer is asked about again. That is deliberate: the first
approval is for something a person saw and that was then pushed. Whether approvals are
remembered at all is the owner's decision, pending.

**The engine's guard of protected paths** (the workspace engine v0.9.0, in place of Arbor's own refusal of a push,
which stood from 2026-11-14 until the bump and is gone). Under bubblewrap the sandbox closes a protected path only
if it exists when a command is prepared, and on Linux with no sandbox a command can create one: in a clone with no
`.github`, `mkdir -p .github/workflows` and a write. The engine never commits or pushes such a path, at any door:
- **commit** (`ws_commit`, a whole-tree commit): refused `auth.forbidden.protected_path`, the index and files
  untouched; with `paths`, only the named ones are judged, so the other file is committed by name;
- **checkout** (`ws_checkout`): a dirty tree holding a protected path is refused the same way, since the
  checkpoint it would make first may not carry it and the move would lose it;
- **checkpoint** (the `checkpoint` method, a close's final checkpoint through a live engine, and the final checkpoint
  through git when no engine is live, the three Arbor reaches): the protected path is left out of the commit, the
  rest is committed, and the tree stays dirty by it. A path the owner hides from reading (`coding.paths.deny_read`,
  the workspace module v0.12.0) is left out the same way, but it is only ever counted, never named: the row's
  `left_out` holds the protected paths' names and its `hidden` count the others, and no reply, note or log line
  carries a hidden path's name: the engine (v0.13.0) counts them (`left_out_hidden`, `hidden_total` in a refusal, `hidden`
  in `status` and `diff`) and names none, and Arbor's filters (`hideLeftOut`, `hideRefusal`) stay as a second line behind it;
  a path given to `ws_diff` or `ws_commit` is literal, so a glob finds nothing and the reply says so (`pathNote`);
- **push** (`ws_push` after its approval, the operator's route and a participant's post, which all post to the
  workspace actor and reach its one push method, `Module.local`): the engine reads the remote now, compares the head's
  tree with the remote's branch (a new branch: the merge base with the remote's tips, else the empty tree), and refuses
  a protected path added, changed or deleted, or a remote it cannot read (`unavailable.git_push`), and sends the commit
  it judged. The judgement is of the tree at the head, so a protected path added in one commit and removed in a later one
  travels in the history (harmless for a workflow: the remote runs the head). A checkpoint and a close never push.
Nothing of Arbor's judges first: its own refusal compared with the workspace's base and could not read the remote, so two
answers to one question would disagree, and it was removed at the bump with its tests. The refusal's details are
`{code: "protected_path", message: "added"|"changed"|"deleted", value: <the path>}` one per path (at most 20 named),
`protected_total` (how many in all) and `refused` (`commit`, `checkout` or `push`); `gitws.ProtectedIn` reads them
back. A nested repository inside the tree is refused at a whole-tree commit the same way, naming its directory
(`repository` detail), where it was `internal.git` when it had no commit. The engine's new codes at a commit are
`conflict.git_unreadable` and `conflict.git_index_locked`; a commit over a file that vanished says it can be made again.
Arbor passes each code, its reason and its `next` through, and matches none of them.

*What a workspace never carries, and what happens to such a change.* The protected names are `.github/workflows`,
`.husky`, `.npmrc`, `.env*`, git's own files, editor and agent settings, shell start-up files and Arbor's `arbor.yaml`
and `.arbor` (the engine's `files.ProtectedNames()`; the module hands its own to `gitws.Options.Protected`).

| | a protected path in the tree |
|---|---|
| a command creates one | allowed on Linux and with no sandbox, and under bubblewrap where none exists when the command is prepared; Seatbelt refuses the write. It stays in the tree until a person removes it; a `.git` made inside the tree is not moved |
| `ws_commit`, whole tree | refused, naming the paths; `paths` names the others |
| checkpoint | left out; the commit has the rest; what was left out is a fact (below) |
| `ws_checkout` | refused while the tree holds one |
| `ws_push` | refused at the ask (the plan), and again by the engine at the push |
| close | the final checkpoint leaves it out; the close's reply and fact say so; the tree is kept for `coding.keep` |
| fork | the fork opens at a head the checkpoint made, which never carried it; the left-out paths stay in the origin's tree and the fork's open reply says so (built 2026-11-21: `left_out`, `left_out_total` and a sentence, kept on the fork's row as the origin's stood at the fork; omitted when the origin left nothing out) |
| prune, purge | the tree is removed with the clone and the change with it; the row keeps the names, and the removal logs one line with the session, the workspace and the names (built 2026-11-21) |

**What a checkpoint left out is a recorded fact** (2026-11-14). The engine's checkpoint answers `left_out` (path and
change, at most 20), `left_out_total` and `only_left_out` (the tree is dirty by those paths alone) in the result of
`coding.checkpoint`, every time, an empty list for none. The module keeps the last checkpoint's on the workspace's row
(`coding_workspace.left_out`, a JSON text; `Workspace.LeftOut`, written by `Store.SetLeftOut` on an open row, replacing
the earlier), says it in the close's reply and in the `coding.close` fact (`left_out`, `left_out_total`,
`only_left_out`, present when anything was left out) and in `status` (the same three fields and a sentence). A turn's
checkpoint does not repeat for left-out paths alone: with `only_left_out` there is nothing more to save.

**The runtime directory at a close** (2026-11-14). The engine's `Close` waits for what it reached (to `CloseBound`, 10 s)
and, answering nil, has removed its own `t/`, `ports/`, `out/` and the root if empty; then the module removes the workspace's
runtime directory whole (Arbor's `actor` file with it) at the workspace's end, trusting that word. On `*engine.Unfinished` the
directory stays for the next start's sweep, whose age guard is unchanged, and one line per unended thing says its kind,
process id and pid (never its command line). A node's stop does not remove it: the workspace comes back at the next start.

A workspace's end keeps the clone for `coding.keep`, then
the module prunes the work tree; the branch on the remote is the person's.

## 5. The browser: seeing the web app

The owner's example: the agent and a person build a web app together, the app runs,
and the agent must see it. Two pieces, both the workspace's.

**The app runs as a background process in the sandbox.** `shell('npm run dev',
background: true)` then `process wait(id, until: listening)` answers the port. The
sandbox allows a process to bind loopback ports; the module reads the sandbox's
process table to learn which, and admits loopback connections to those ports at the
proxy. A person on the same machine opens `http://localhost:<port>` as they would
without Arbor. For a remote workspace the provider's preview URL takes that place
(next program).

**The agent sees it through `browse` operations.** Playwright, through Microsoft's
`playwright-mcp` server (Arbor's MCP source exists: `tools/mcp`), one server per
workspace that turns the browser on, started by the module with the browser launched
under the same sandbox policy: `--proxy-server` to the module's proxy, so the domain
allowlist and the loopback rule govern what the browser can reach; no downloads; a
profile directory under the workspace's temp. The operations are the server's, under
`ws_browser_` and the module's policy: `navigate`, `snapshot` (the accessibility tree
as text: what the model reads by default, cheap and exact), `click`, `type`, `press`,
`select`, `wait`, `console` (the page's console messages), `screenshot` (stored as an
artifact for the person to see in the console, and returned to the agent as an image
part when its model carries images; a tool result today is JSON text, so an
image-bearing result is a small extension of the loop in this program: a result may
carry parts, which the gateway already understands for a user message).
`coding.browser: on` turns it on, and `--coding-browser` names the Node.js runtime and
browser the node may use (absent, the operations answer `unavailable.browser` and the
description says so). The browser's network is the proxy's, so a page that pulls a CDN
needs the domain allowed. The browser's process holds none of the secrets the workspace
exposes to the agent's commands (`coding.env`): its environment is an allow-list, the
variables the engine sets and a policy may not (`PATH`, `HOME`, `TMPDIR`, the proxy's),
the locale and the browser runtime's own (`PLAYWRIGHT_BROWSERS_PATH`), and no
`coding.env` variable at all. Its stderr is the null device, kept nowhere, since a page
may print anything: a start that fails is answered with the failure's kind alone
(`unavailable.browser`, "the workspace's browser did not start (unavailable): exit status
3"), and its one log line carries the workspace, that kind and the error's code, nothing
the process said. Browsers that are not installed are found before the start (the
runtime's `PLAYWRIGHT_BROWSERS_PATH` missing or holding no `chromium*` directory,
`unavailable.browser_missing`) and answered with the operator's next step.

## 6. The SDK, settings, the CLI and the console

- SDK: `workspace` is a shipped definition (`import { workspace } from '@arbor/sdk'`),
  listed in an agent's `.subagents(workspace)`; `ctx.spawn('workspace', { repo: '<alias>'
  | local: true, ref?, branch? }, { name })`; the agent's tools appear when its bundle
  declares `uses.coding` and the agent lists the workspace; `ctx.send(ws, 'commit', {
  message })` works from a plain actor's receive too, the answer arriving as a message.
  The manifest flags a workspace definition (`workspace: true`) as it flags a relay.
- The settings schema gains the `coding.*` keys with descriptions; `arbor settings
  schema` lists them; the requirements check names a missing repository, a path outside
  the roots and the sandbox state; `arbor release capabilities` and `arbor draft review` show them.
- `arbor run <app>` on a project with `uses.coding` sets `coding.workspace.local` to
  the project's own directory and the roots to it, and reports the sandbox it found.
- New verbs: `arbor session workspace list <session>` (each workspace, its branch, head,
  dirty files, processes), `arbor session workspace log <session> <name>|diff|status`,
  `arbor session workspace checkout <session> <name> <ref>` and `push` (the operator's
  posts to the workspace, through the session's post route).
- The console's handoff (`docs/console-handoff.md`): a workspace actor's card (the
  repository, the branch, the head, the dirty count, the processes and their ports),
  diffs and command output on the ledger view from the `coding.*` events, a screenshot
  artifact inline, the sandbox-off warning on the environment's attention view.

## 7. Left out, by choice

- A Cloudflare Worker over the Sandbox SDK (Loa Edge Services', against
  `docs/workspace-protocol.md`), E2B or Daytona, and preview URLs. The protocol, its
  reference server, the docker relay and the client are W3's; a local clone is node-bound,
  so a local workspace is refused on a node of a fleet.
- Credential injection at the proxy (a registry token) and TLS termination: not built
  (a secret is attached to a destination over HTTPS only, §9 "The proxy's credential,
  removed"). Opening a pull request: the same.
- An embeddings index, LLM-assisted edit repair, a model-set approval flag, a todo
  tool, a hidden side repository: not built, for the reasons in §0 and the owner's
  rule on git.
- Windows.

## 8. The build

Three waves, the first two in this program. Each wave ends with the gate green,
the documents of §6 and §9 current, and the owner running it on his use case.

**W1, the workspace actor and the file operations.** The module, its store (three
implementations and the suite), the git side (mirror, clone, branch, `status`, `diff`,
`log`, `commit`, `checkout`, checkpoints, the fork's re-open), the `local` exception,
the path rules of §3, `read`, `write`, `edit` (tiers, hints, the read-before-write
rule, the check gate with an injected runner until W2's exec), `list`, `glob`, `grep`
(the Go matcher), the recording of §4, the `workspace` behavior in the SDK and the
agent's tools as held calls with staged sends, the settings keys, the node flags, the
requirements check, `arbor run`'s local workspace, the CLI verbs for workspaces. A seed
app (22-coding: an agent that clones a small repository from a local bare remote, finds
a failing function with grep, edits it, commits and pushes a branch) and its scenario
on both stores, the replay reading the recorded operations, a fork re-opening at the
recorded head.

**W2, the shell, the sandbox, push approval and the browser.** `shell` and `process`
with the held `wait` and the watcher, the Seatbelt and bubblewrap profiles and the
refusal without one, the proxy and the egress rules, the environment allowlist, the
approvals and the parser, the limits, `push` under approval, the browser through
`playwright-mcp` with the image-bearing tool result, the trifecta statement, the
console handoff. The seed grows a dev server the agent starts and a page it reads.

**W3, after the owner's first weeks** (built 2026-11-10, §9 "W3"). The workspace protocol written down
(`docs/workspace-protocol.md`) and the conformance suite run over HTTP, the `cloudflare`
and `docker` providers, `patch`, `outline`, the multi-edit.

Builders: one Opus agent per wave, each about the A2A build's size (700k to 900k
tokens), reviewed and merged by the main session; the quality app bumps if the SDK
moves; every operation with its unit tests, every fault with its scenario, no test that
waits on the wall clock.

## 9. Decisions and commits

### W1 (built 2026-11-09, branch `ct1`)

Commits: the module's skeleton and store; the git side; the path rules and the file
operations; the workspace behavior, the methods and the agent's tools; the record, the
repeat after a crash and the fork's re-open; settings, checks, flags, `arbor run` and the
CLI's verbs; seed 22; these documents.

Where the brief was silent the build chose, and where it and the code disagreed the code
won:

- **A workspace is a git worktree, not a clone.** The mirror is a bare repository per
  remote, fetched into `refs/remotes/origin/*` (so a fetch never touches a session's
  branch); a workspace is `git worktree add` of it. Every workspace of a remote shares
  one object store, which is what lets a fork re-open at a commit the origin made and
  never pushed (research: "one git worktree or branch per agent"). The local exception
  is the same: a worktree of the person's clone under `--coding-home`, on its own branch
  in that clone; the person's checkout and uncommitted work are never touched.
- **A local workspace's push pushes nothing.** Its branch is in the person's clone
  already; the answer says so and names it. The module's git has none of the person's
  credentials, by design.
- **Commits are the session's and the clock's.** Author and committer `Arbor session
  <short> (<app>)` `<short>@sessions.arbor.invalid`, dated by the injected clock, so the
  same work at the same time is the same hash (and tests are deterministic). The short
  id is the last eight characters of the session id's UUID (its random tail whatever
  the UUID's version).
- **A checkout resets the branch.** `git reset --hard <ref>` on the session's branch
  after the dirty tree's checkpoint; the head it leaves is kept under
  `refs/arbor/saved/<branch>/<head>` when it is not an ancestor of the ref, so nothing
  becomes unreachable.
- **Credentials.** `coding.repo.<alias>.auth` must be a reference (`secret:` or
  `${NAME}`); a literal is refused at validation, so nothing secret is stored and nothing
  needs redaction. A token reaches git down a pipe, written only when git asks, through a
  credential helper that answers for the remote's scheme and host alone, and only an
  `http` or `https` remote (`user:token`, or a bare token as `x-access-token`; never
  the git process's environment, and a host a redirect points to gets none); a PEM key through a
  key file written for the call and removed after.
- **The policy is read live at a workspace's open** and kept on its row for its life, as
  the schedules read theirs; a session does not pin it.
- **The workspace's name comes from its actor row.** `ctx.actor.name` in the SDK is the
  definition's name, so the module reads the actor's own name (its spawn's) from the
  kernel at the open.
- **The model's spawn tool carries a task string**, not structured input, so the
  workspace reads a boot `{ task }` as `<alias>`, `<alias>@<ref>` or `local`; a spawn from
  code gives `{ repo | local, ref?, branch? }`.
- **Facts are outbox entries** the workspace emits for everyone (so a parent's binding or
  the console reads them); the module returns each with its reply and the SDK emits it.
- **A refusal is a reply.** An operation the module refuses (a path outside, an unread
  overwrite, a miss) answers `{ error: {code, reason} }`, which the workspace hands the
  asking call as its error; only the node's own failure (a store down) fails the method
  and retries the step.
- **A repeat after a crash** (the effect landed, the record did not) is answered by the
  call's id (the workspace module's id rule, v0.8.0): every write, edit and patch carries
  the recorded call's id (`CallInfo.CallID`, the same on a resumed turn), and the engine
  keeps on the change's receipt a hash of what it asked (`engine.Asked`: the operation and
  its arguments, `at`, `call`, `asker`, `confirm` and `timeout` left out at the top level,
  `shown` kept). The same id with the same hash is answered from the receipt with nothing
  done twice ("a repeated call"), and the answer carries the change's fact again, made
  from the receipt (v0.8.1): a write's `coding.write`, an edit's `coding.edit`, a patch's
  `coding.edit` per file, each marked `repeated: true` (`diff_unavailable: true` in place
  of the diff where the receipt no longer keeps the content before; an edit's `replaced`,
  `tier` and `drifted` and a patch's `tiers` are not said again). A resumed change is so
  applied once and recorded once: the lost step's fact was never committed, so the
  ledger holds the repeat's alone, and the step's summary words it as any change
  (`wrote calc.go (+1 −1)`; the change was made once, and the repeat is the record's
  recovery, not a second act); the same id with other arguments is another call,
  refused `req.invalid.params` (`files.OtherCall`) with nothing changed, as a reply. The
  SDK's workspace builds a call's arguments from the actor's committed book and the
  message alone, so a resumed turn sends what the first send did (a `shown` present and
  empty would be another call than one left out; it is never the case). Where no receipt
  answers, the tree does, on the hash the workspace showed: a write whose file holds its
  content, an edit whose new string is there and whose old string is gone, a commit whose
  message is the head's past the recorded head. The engine refuses a change of a workspace
  while another is being made, `unavailable.busy`, retryable, at once; the workspace is
  one actor whose steps run one at a time (the agents' `ws_` calls and the operator's
  route are messages to it), so the module does not meet it, and were it to, it is the
  node's failure (`engine.Refusal` hands a retryable `unavailable` back) and the step is
  tried again.
- **No completion token travels** (the coordinator's review, 2026-11-09). The brief's
  §1 has the send carry the call's completion token; it would sit on the workspace's
  inbox and ledger, where any ledger reader could take it and answer the agent's call
  with a forged result. The send carries `{id, agent}` only, the hold's correlation is the
  workspace actor's id, and the module's `answer` answers only when the agent holds an
  external call of that id correlated to the answering workspace (else `auth.forbidden`,
  "this workspace was not asked", nothing posted), as the coding service, which a
  privileged caller may for an external hold with no token (`domain.Caller.MayAnswer`).
- **An operator's operation goes through the module's route**, `POST
  /workspaces/{actor}/ops`, posted by the coding service: an operator holds no post grant
  on a workspace its parent did not expose, and the brief's "the session's post route"
  would refuse it. An exposed workspace takes participants' posts directly.
- **A participant's push is the participant's approval.** The agent's `ws_push` holds for
  approval (`NeedsApproval`); a person who posts `push` to an exposed workspace asked for
  it. W2's approval rules judge posts too.
- **The approval of `ws_push` is the loop's default addressee**: the operators in an app
  that declares roles, else anyone who may post (seed 22's customer).
- **Large diffs** past 64 KiB are stored under `coding.Home(app)` named by content;
  removing them with the app's sessions is W2's, beside the shell's output.
- **The quota** counts the work tree's regular files on each write (no cache).
- **`coding.repo.any`** (a URL in the spawn input) collides with the alias map under one
  key and needs the network allowlist; it is W2's, with `coding.network.allow`.
- **Images** are refused by `read` in W1 (`req.invalid.image`): a tool result is JSON
  text until W2 extends the loop with image parts for the browser.
- **The check gate** has no runner in W1: an edit in a language with
  `coding.check.<language>` set is refused (`unavailable.check`) until W2's shell runs it.
- **The requirements check** refuses a revision and a session of a bundle with
  `uses.coding` and no repository and no local clone (`coding.repo` required), and warns
  of `coding.sandbox: none`; a local path outside `--coding-roots` is refused at the
  workspace's open (the catalog does not know the node's roots).
- **The configuration reference** puts `coding` in its Access group.

Left out of W1, with the reason:

- **A replay reading the agent's recorded operations.** The loop runs a module's tools
  live in every fork (only registry and bundle tools are recordable: `loop/fork.go`,
  `r.tools.external`), so a replay sends the `ws_` calls to the replay's workspace,
  which performs them again on a fresh clone. Answering them from the origin's record
  needs the loop to count a module's tool as recordable (or a module to say so), a change
  below the module the rules forbid in this wave. A fork with live tools (the case the
  brief asks for) re-opens at the recorded head, and a resumed turn reads its recorded
  calls back (the SDK's `ctx.call`).
- The workspace flag on the agent rows of the session and ledger reads (the manifest
  carries it; the projection key marks it).
- `coding_process` (its shape is W2's, with the shell).

### W2 (built 2026-11-10, branch `w2`)

Commits: the sandbox strategies; the child's environment and the proxy; the shell; the
processes, the held wait and the watcher; approvals, the parser, push once a session and
the trifecta; the browser and image-bearing tool results; seed 22's dev server and the
CLI's process verbs; these documents.

Where the brief was silent the build chose, and where it and the code disagreed the code
won:

- **`coding.sandbox` is `auto | seatbelt | bubblewrap | none`** (W1 shipped `required |
  none`; the brief's table is the code now), default `auto`. `--coding-sandbox` lists what
  the node allows (default `seatbelt,bubblewrap`; `none` only when listed, and then the node
  warns, `coding_sandbox_none`). Under `none` nothing keeps a command out of the
  repository's git directory or its mirror's configuration, so a
  repository's `auth` is refused with it (owner, 2026-11-13): the settings' check refuses the
  pair on both keys, and a workspace's open and its push answer
  `auth.forbidden.coding_unconfined`, saying why and what to change (a sandbox, or no
  `auth`). A repository with no credential works under `none` as before. Detection runs at boot (the binary on the PATH, then a probe
  running `true` under a policy) and rides the node's reflection (`domain.NodeCoding`).
  `auto` with nothing available is `unavailable.sandbox` naming each strategy's reason; a
  workspace's open says which strategy its commands get (`sandbox`, or `sandbox_error`).
- **Seatbelt takes its profile in the argv (`sandbox-exec -p`), not `-f`**: a profile file
  under a writable directory could be rewritten by a background process between its write
  and `sandbox-exec`'s read. The profile is deny by default (sandbox-runtime's shape, read,
  not vendored), a fixed list of mach services (directory lookups, logging, notifications,
  trust, the temp helper: nothing that opens an app, reads the pasteboard or sends Apple
  events), reads everywhere but the hidden directories, writes to the clone and the temp,
  the protected list (`files.ProtectedNames`, one list with the write rule) and
  `deny_read` (also unreadable) as regexes under the clone, case-folded on a
  case-insensitive volume.
- **What is hidden.** The node user's home, the coding home (the other workspaces'
  clones and the mirrors) and the short runtime directory (the other workspaces' temps);
  readable inside them: the workspace's mirror (a local workspace: its clone's `.git`, which
  the work tree points into; the person's own clone's configuration is then readable, a
  dev box's trade) and the parent of each PATH entry under them (a toolchain's `bin` links
  into its tree). The directories on the way to what is shown may be stat'ed, never listed:
  a tool that resolves its path walks them (Chromium does, and falls back to the real home
  when it cannot).
- **Loopback on macOS.** A sandboxed process connects only to its endpoint's port and to
  the ports the workspace's background processes had bound when the command started;
  later ones through the proxy, which reads the table live. A command that serves on
  loopback and connects to itself directly (Go's `httptest`, whose client never proxies
  localhost) is refused under Seatbelt: Seatbelt cannot tell whose port a port is. Linux has
  no such gap: each command's network namespace is its own loopback.
- **Bubblewrap**: `--unshare-user --disable-userns` (bubblewrap 0.8 or newer, else the
  strategy is unavailable with the reason), `--unshare-pid` (killing bwrap ends the
  namespace's init and everything in it), ipc, uts, cgroup, net; the system read-only, `/tmp`
  and `/dev/shm` fresh, the hidden directories empty mounts with the readable paths bound
  back, the clone and the temp writable, the existing protected and `deny_read` paths
  covered (read-only binds, `/dev/null`, an empty read-only mount). A mount names a path
  that exists, so a protected path a command creates later is not covered (sandbox-runtime's
  caveat on Linux); the walk that finds them stops at 50,000 entries and skips package
  trees. With a network, the command runs under the helper: this binary as
  `sandbox-helper bridge` (cli.Main serves it first; `arbor.Config.CodingHelper`),
  listening on the proxy's port inside the namespace and forwarding to the endpoint's
  Unix socket, and publishing every port bound inside as `<port>.sock` for the proxy. A
  node built without the helper (the root package's tests) refuses a bubblewrap command
  that needs the network, saying so. A person on the machine cannot open a dev server's
  `localhost:<port>` under bubblewrap (the port is the namespace's); the browser and the
  workspace's other commands reach it through the proxy.
- **The proxy has an endpoint per workspace** (a loopback port and a Unix socket), so it
  knows whose a connection is without a credential in the child's environment. Every
  connection goes through it (`NO_PROXY` empty), loopback too. The guard is the node's
  own (`--http-allow`; the node's address always refused), so a private address is
  refused unless the operator allows it. Refusals come back in the command's result.
- **The environment.** Beside the brief's set: `TERM=dumb`, `GIT_TERMINAL_PROMPT=0`,
  `LANG` (`en_US.UTF-8` on macOS, `C.UTF-8` elsewhere). `coding.env` may not set `PATH`,
  `HOME`, `TMPDIR` or a proxy variable (refused at the put); a reference that does not
  resolve refuses the command naming the variable; a reference's value is redacted from
  the output, the stored output, the fact and a page's text (`[coding.env.NAME]`).
- **The workspace's temp is short**: `/tmp/arbor-cw-<hash of the coding home>/<actor
  key>/t` (HOME and TMPDIR under it; the proxy's socket, the published ports and the
  spill files beside it, outside the sandbox's writes), because a socket's path is at
  most 104 bytes on macOS and a tool makes sockets under TMPDIR. What removes it, and
  when, is "The runtime directory" in §9.
- **The shell's numbers are bytes** (the brief's characters): the head and the tail are
  each half of `output_chars`; the fact carries the last 2 KiB; past 64 MiB
  (`Deps.MaxOutputBytes`) the group is killed. When the command's leader exits, what it
  left in its group is killed (a stray `&`), and the output's reader gets two seconds
  more for a descendant that left the group. `--coding-max-timeout` and
  `--coding-max-output` are the node's ceilings. A command "printed a file whole" when it
  is one of `cat`, `head`, `tail`, `sed -n` over one file with no expansion, pipe or
  redirection and its output is exactly the file's bytes; the tree's status follows every
  command (`dirty`, `head`).
- **The check gate** runs `<command> "$1"` with the candidate's path under the
  workspace's sandbox, its timeout the shell's, killed past it; a node without a sandbox
  answers `unavailable.check` with the sandbox's reason.
- **Processes.** Ids are the workspace's own (`p1`, `p2`); the first output is a
  second's (the node's timer). A wait's call is kept in a row of its own (`coding_wait`,
  `module/coding/host`; the engine holds no call and watches an output wait's pattern on
  the process), not in memory, so a crash answers it: the watcher's start kills a crash's leftover group only
  when its command line still holds the command (a pid may have been reused), marks the
  row `lost` and tells the workspace. The watcher's notice is a post of the coding service
  (`{kind: "coding.process"}`); the workspace's step answers from the module's rows, so a
  forged notice moves nothing. An ended process with waits answers them (`exit`, or the
  condition can no longer hold); a wait past its deadline answers `timed_out`; a wait on a workspace that closes is
  answered at the close from the rows its end left. The quota is
  checked on the watcher's tick (500 ms) for workspaces that run processes; a clone past
  it has its processes killed. Four commands at once per workspace counts foreground
  commands and checks.
- **Every process transition is a `coding.process` fact** of the workspace's step that
  read the notice (a step of its own: the brief's "entry on the workspace's outbox"), so a
  parent's binding hears an exit; the tool keeps the held shape.
- **Approvals** parse with `mvdan.cc/sh/v3/syntax` 3.14.1 (bash). Wrappers (`sudo`,
  `env`, `timeout N`, `nohup`, `nice`, `xargs`, ...) are judged as the command they run;
  `sh -c` and `eval` with a literal are parsed again; a command name or a judged argument
  that expands at run time is held. `rm -r` is free inside `node_modules`, `dist`,
  `build`, `target`, `out`, `.next`, `coverage`, `__pycache__`, `.cache`, `tmp` and kin.
  `coding.approve`'s `*` spans anything, matched against each simple command's words. The
  remembered approval is keyed on the parser's minified print of the whole invocation
  (`coding_approval`, by session); `ws_push`'s approval is remembered for the workspace,
  so a session asks once (its prompt says what the push carries since 2026-11-14, §4). A participant's held command is refused
  (`conflict.confirm_required`) until posted again with `confirm` (`$! cmd`).
  `coding.approve_allow` (a person promoting a prefix through the draft) is not built.
- **`per_turn_cap` counts within a turn**, and a held call's answer starts the next one,
  so the cap bounds one response's calls of a `ws_` tool.
- **The trifecta** is computed from the section's keys: private when `coding.env` holds
  a reference or a repository has `auth`, outward when `coding.network.allow` names a
  host or a repository's push is not `none`; the warning's code is `trifecta`.
- **The browser.** The tools are offered where the node has a runtime and the
  environment's `coding.browser` is `on` (the tool list reads the configuration). The
  server runs `--headless --browser chromium --user-data-dir <temp>/browser/profile
  --output-dir <temp>/browser/out --no-sandbox` (Chromium's own sandbox cannot nest in
  Seatbelt) and `--proxy-server` with `--proxy-bypass <-loopback>` (Chromium bypasses the
  proxy for loopback by default). Not `--isolated`: playwright-mcp refuses it with a
  profile directory. Only each tool's own arguments reach the server, never a file name
  (no download or save lands where the model says); a page's downloads stay in the
  temp. The browser's Seatbelt policy (`Policy.Browser`) adds the system's services but
  the pasteboard, Apple events and the Dock (Chromium needs launchservices and the
  window server), other processes' information, its own Unix sockets, and Chromium's
  directories under the user's Darwin temp and its singleton under `/private/tmp`
  (`Browser.Writable`). The server's stderr goes to the null device (never a
  file; until 2026-11-14 it was `browser.log` under the run directory, its tail in the
  reason when it did not start, see §9 "The browser holds no secret"); a failed server
  starts again on the next call. A screenshot answers its first image.
- **Below the module** (the change the brief admits): a tool result may be `{"parts":
  [...]}` (that key alone, every part `input_text` or `input_image`,
  `domain.ToolResultParts`); its item's output is the parts, an image by its artifact's
  handle (`domain.ImageRef {artifact, scope, mime}`), so the journal, the inbox's answer
  and the ledger hold the handle; each model call hands the model the bytes as a data URL
  read from the artifact store (`loop/images.go`), a handle the store no longer has a text
  part saying so. The responses provider sends the parts as the call output's list,
  anthropic as the `tool_result`'s blocks, chat (no image in a tool message) as a user
  message after the run of tool messages. Every provider carries images
  (`Capabilities.Images`), so a model that cannot see one is the model's to refuse.
- **Tested for real.** The Seatbelt strategy on this Mac; bubblewrap 0.12 in a privileged
  Linux container (the suite's `bubblewrap` cases, the proxy through the helper); the
  browser end to end (`TestCodingTheBrowserForReal`: a dev server in the background, the
  wait until listening, navigate, snapshot, a screenshot handed to the model) under
  Seatbelt here and under bubblewrap with the built binary as the helper in the
  container, where `ARBOR_TEST_CODING_BROWSER` names a playwright-mcp (it skips, saying
  so, elsewhere; CI installs bubblewrap, not playwright-mcp and Chromium). Seed 22's
  scenario runs on memory, SQLite and Postgres with `none` and a stand-in runtime that
  reads the page through the workspace's proxy.

Left out of W2, with the reason:

- **cgroup limits** (memory, pids) on Linux: the strategies have none; the timeout, the
  output ceiling, the process counts and the quota are the limits.
- **A protected path a command creates under bubblewrap** is not covered (a mount names an
  existing path); the file operations refuse it, the module's git runs no hook, and a
  push is approved by a person.
- **The person's own `localhost:<port>` under bubblewrap** (above), and Seatbelt's
  same-command loopback (above).
- **`read` of an image file** still refuses it (`req.invalid.image`): the parts form now
  exists, and the `read` operation could answer one; not wired in this wave.
- **The replay answering the `ws_` calls from the record** (W1's gap) stays.
- **`coding.approve_allow`**, a person's promotion of a prefix, and the cloud and docker
  providers (W3).
- **CI's runners cannot run bubblewrap** (2026-11-10): bwrap is installed and the strategy's
  exact flags pass on a plain Ubuntu host, but on the Hyper-V runners the probe fails at the new
  network namespace's loopback (`RTM_NEWADDR: Operation not permitted`), the mark of a runner
  inside a container or under seccomp. The sandbox tests skip there with the probe's reason, the
  same words a node reports; the real bubblewrap coverage is the owner's Linux VM and a runner
  with user namespaces, and a CI step prints the skip as a warning.
- **At the merge with the secret plane (C3)**: a `coding.env` reference and the browser's
  redaction resolved with the workspace's app and the environment, not its partition, because
  the workspace row carried no partition. Closed in W3: the row carries the session's
  partition, and every secret of the workspace resolves in `{app, partition}`.

### W3 (built 2026-11-10, branch `w3`)

Its workspace protocol, the remote workspace and the providers were retired on 2026-11-12
(the record below is kept as it was written); the partition on the row, `patch`,
`outline`, the multi-edit and the fleet refusal stay.

Commits: the partition on the row; `patch`; `outline`; the multi-edit; the goldens the
first gate found; the workspace protocol, its client, its reference server and its
conformance suite; the providers (the record, `coding.workspace.provider`, the remote
workspace, `arbor workspace-server`, the relay's Dockerfile); seed 22 and these documents.

Where the brief was silent the build chose, and where it and the code disagreed the code
won:

- **The partition is the row's** (`Workspace.Partition`, set at the open from the session;
  a fork's from the fork's session), and every secret the workspace resolves (`coding.env`
  for the child, the browser's redaction, the repository's credential at the clone and the
  push) asks in `{app, partition}`. W2's merge note is closed.
- **`patch` is Codex's grammar, verified whole first.** The parser takes `*** Begin Patch`
  to `*** End Patch` (blank lines around it, a missing final newline and a blank line inside
  a chunk, an empty context line, tolerated; anything else `req.invalid.patch`, `Invalid
  patch hunk on line N: …`). Every hunk is located (exact, then trailing whitespace, then
  trimmed: Codex's `seek_sequence` tiers, the first match at or after where the last chunk
  ended, after the `@@` line when it names one; `*** End of File` tries the end first), every
  path passes the path rules (protected, `deny_read`, outside), every added line the
  placeholder rule, the quota and every check run, before a byte is written; a miss is
  `req.invalid.patch_verification`, `apply_patch verification failed: …`, naming the file,
  the hunk's line, its lines and the closest lines of the file (edit's line vote), and
  saying nothing was changed. Context lines are kept as the file has them (a tier that
  forgave whitespace never rewrites it). A chunk with no old lines appends at the end
  (Codex's rule). `*** Add File` of an existing file and a move onto one are refused,
  `conflict.exists` (use `*** Update File`, or delete the file first); a file named by two
  hunks is `req.invalid.patch`; a file something else wrote since the patch was checked is
  `conflict.stale_read`. A patch applies whole or not at all: its files are written,
  deleted and moved in one change the engine puts back on a failure. The patched file ends
  with a newline, as Codex writes it. The result is Codex's text (`Success. Updated the
  following files:`, `A`/`M`/`D`/`R` lines, `R` a move with its `from`); each file is
  its own `coding.edit` fact (`via: patch`, `op`, the hashes, the diff), so `Reply` gained
  `facts` beside `fact` and the SDK emits them. No read-before-write: the context lines are
  the evidence (Codex enforces none). A repeat after a crash is answered by its call's id
  from the engine's receipt (§4). A patch that only looks applied (every update's new lines
  there and its removed ones gone, every add's file holding its content, every delete's
  gone), sent under an id no receipt holds, is refused `req.invalid.patch_verification`
  with an `applied` detail (`files.LooksApplied`), never answered as applied (the workspace
  module v0.8.0 dropped `already_applied`); a patch of deletes alone is no evidence.
- **`ws_patch` replaces `ws_edit` and `ws_write`** for the agents it is offered to (Cline's
  SDK and OpenCode offer one edit format, never both). The brief's `tool.patch.enabled`
  is `coding.tool.patch.enabled` (with `actor.<name>.coding.tool.patch.enabled`), tagged
  `scope=env|actor`: the kernel's `tool.<name>` is the bundle's own tools' tuning, validated
  against their declared names, so the key lives in the module's section (C2's rule).
  Unset, the default is the model's family: OpenAI's `responses` or `chat` API with a model
  id that is GPT, o-series or codex (`gpt-`, `o3`, `o4-mini`, `codex`, a gateway's
  `openai/gpt-…` too). **How the module learns the model:** a hook the root hands it,
  `Deps.Model(session, definition)`, which reads the session's pinned
  `SessionParams.Models[definition]` (the model config as resolved at creation, its
  provider's API included). The smallest honest seam: nothing below the module moves, and a
  model that changes mid-session cannot happen (the session pins it). The tool list follows
  it wherever the agent's tools are built.
- **`outline` is not tree-sitter.** No tree-sitter module was in this machine's module
  cache and the build may not reach the network, and either binding
  (`smacker/go-tree-sitter` or `tree-sitter/go-tree-sitter`) is cgo, which this pure-Go
  binary (modernc SQLite, `CGO_ENABLED=0` releases) does not carry. Go is parsed exactly by
  `go/parser` (funcs, methods with their receiver, types as struct, interface or type,
  exported consts and vars; a file that does not parse falls back with a note);
  TypeScript, JavaScript, Python and Rust by a declaration scanner per language: strings and
  comments blanked first (a Rust lifetime is not a character literal), nesting followed by
  braces (a class's members are methods, a trait's and an impl's functions are methods,
  nothing inside a function body counts) or by indentation (Python, triple-quoted strings
  skipped); anything else by its top-level `func`, `class`, `def`, `type` lines. A
  directory covers its code files the work tree lists (gitignore-aware, `deny_read` never
  read), at most 500 entries and 2,000 files with the notice to narrow. Tree-sitter can
  replace the scanners behind the same result when a pure-Go binding is acceptable.
- **The multi-edit's outcomes are four**: `applied`, `no_match`, `ambiguous` (with the
  lines), and `overlap` (two edits whose matches share a byte, both refused, each naming
  the other). An edit with an empty old string or one equal to its new string refuses the
  call (a shape error, not a miss). Nothing applying is `not_found.edit_match` with every
  edit's reason; the file is unchanged. The fact carries the whole diff and the statuses.
- **The workspace protocol is the module's operations over HTTP** (`docs/workspace-protocol.md`):
  open with the policy, each operation by name with the arguments the workspace actor
  sends, and the module's reply back as it is (result or refusal, facts, state, held,
  answers). So a provider answers exactly what the node's module would, the actor and the
  record do not change, and the local provider *is* the workspace engine (`local.NewProvider`, `module/coding/remote/local`, over the workspace module's `engine`: the
  engine over a directory of its own, its operations the protocol's, the
  references' values arriving with the requests that need them and kept in memory by app
  and partition, the idempotency cache by workspace, operation and key). The contract in
  Go is `module/coding/workspace.Provider` (`Hello`, `Open`, `Op`, `Notice`, `Delete`); the
  client is `module/coding/remote` (an operation its hello does not list refused before the
  call); the reference server is `module/coding/remote/server`; the conformance suite
  `module/coding/workspacetest` runs against the module in process and against the server
  over HTTP through the client; since 2026-11-11 the same scenarios also run outside a
  test (`workspacetest.Check`, `CheckEndpoint`), against one long-lived server with ids,
  branches and keys from a prefix of the run's, which `arbor workspace-server conformance`
  drives against any endpoint (`docs/workspace-protocol.md` §11). Beside the module's operations the protocol has `stat`,
  `checkpoint` (the snapshot) and `close`; `checkout` is the restore.
- **A held wait on a provider** is the provider's (it keeps the asking call); the node's
  watcher asks the provider's notice for the remote workspaces with a process to wait
  for, and posts the coding.process notice to the workspace, whose step sends `process
  notice` to the provider and answers the calls it returns. Nothing is pushed from a
  provider to a node. Since 2026-11-11 the notice is a held request
  (`GET …/notice?wait=25`, `docs/workspace-protocol.md` §7): one in flight per watched
  workspace, answered by the provider as soon as the mark is due (the local provider's
  wake is a channel per workspace that the mark closes, its wait the module's timer,
  `Deps.After`), asked again on the watcher's next tick after it answers, so a provider
  that does not hold is polled at the tick as before and never more often. A workspace is
  watched from a reply that shows a running process, a held wait or a background command
  until a notice step whose processes have all ended. A node that restarts forgets which
  remote workspaces to ask until the workspace's next command.
- **Streamed output** is optional on the wire and implemented: the module calls
  `Deps.Output` with each line of a foreground command, redacted, and the server sends it
  as `event: output`. The node does not ask for it (no consumer yet: a tool's progress is a
  later program); the client and the suite do.
- **Secrets cross the wire to a provider** only as the values of the references the policy
  names, with the open and the operations that may run a command or reach the remote
  (`shell`, `process`, `write`, `edit`, `patch`, `push`), over the provider's transport; a
  provider keeps them in memory only. The provider's bearer is the record's credential, a
  reference.
- **`coding.workspace.provider`** is `local` or the name of a record; the record
  (`catalog.WorkspaceProvider`: name, kind `docker|cloudflare`, endpoint, credential by
  reference, note; `catalog_workspace_provider` on the three stores, in the catalog's suite
  and its faults; a plain `http://` endpoint only on loopback, since the references' values
  cross this wire) is put by an admin (`/v1/admin/workspace-providers`, `arbor admin
  workspace-provider set|get|list|rm`). A remote workspace's row has the provider's name
  and no mirror and no clone; the browser is refused for it (`unavailable.workspace_provider`).
- **`docker`** is the reference server in a container: `arbor workspace-server --root
  --listen --token-env --sandbox --max-notice-wait` (the same binary as the node; its
  rows in `<root>/workspace-server.db` since 2026-11-11, so a restart keeps its
  workspaces and reads the processes that ran when it went as `lost`, the reason `the
  workspace provider restarted while it ran`, their waits answered and the notice due;
  refused off loopback without a token) and `deploy/workspace-relay/Dockerfile` (not
  built in CI).
- **`cloudflare`** speaks the same protocol to a Worker in front of the Sandbox SDK. No
  Worker ships here and no Cloudflare call is made in a test; the protocol document's §9
  says how a Worker serves it (the reference server in the sandbox's container, every
  operation then mapping, or the SDK's own calls for the subset that map), and the node
  refuses, whatever such a provider's hello says, the browser.
- **The fleet refusal is at the open, not a boot check.** The provider is an app's
  environment setting read live, so a node cannot know at boot which apps will open a
  workspace; a local workspace's open is refused (`conflict.coding_fleet`) on a node that
  shares the fleet hash with another live node, and a remote provider's opens anywhere.
- **The SDK** knows `patch` and `outline` and emits `facts`; the quality app is 0.3.12.

Left out of W3, with the reason:

- **Tree-sitter** (above): no network, and cgo.
- **The node's own local path on the contract.** The node's local workspaces still run on
  the module's W1 and W2 code (the node's proxy endpoints, the
  browser, the watcher's process table); the provider is that same module over a directory,
  so the contract has one implementation, not two, but the node does not reach its own
  workspaces through `workspace.Provider`.
- **A Cloudflare Worker**, preview URLs, and the Sandbox SDK's browser: Loa Edge
  Services' (the protocol document's §10 is what it needs).
- **The replay answering `ws_` calls from the record** (W1's gap) stays.
- **A workspace its provider lost** (the sandbox's disk went with it): the provider
  answers `not_found.workspace`, the node stops asking its notices and logs it once, and
  the agents' calls held on it are not answered (the waits were the provider's rows). The
  node does not open such a workspace again.

**A workspace operation's cost** (built 2026-11-11, after W3; retired with the protocol on
2026-11-12, since only a provider's reply carried one). A provider's reply may
carry `cost: {micros, duration_ms}`, what the operation cost the tenant, and a background
process's cost rides on its entry in the reply that first shows it ended
(`docs/workspace-protocol.md` §5 "Cost", §7 "A process's cost"). The module reports each
on the call that asked through `module.CallInfo.Cost`, which the script host commits
with the workspace actor's recorded call (the step holding the call's result), a priced
cost of source `provider` on the tool counters, named `coding.<op>` or
`coding.process:<id>`; a malformed cost is logged and ignored. The local module, the
reference server and the docker relay send none. Not reported: a remote workspace's close
when the session closes (no step carries it), which waits for the cost recorded against
the session at its close (`docs/tasks.md`, "What an app costs, in one place").

**The push approval's prompt** (decided and built 2026-11-14). An approval that shows
nothing approves nothing: `ws_push`'s prompt names the branch, the repository, the
commits and the paths, the protected ones first and never cut, and the approval's reach
(§4 "What the push's approval shows"). When a person is asked is unchanged (once a
session, per workspace); the key was already the workspace's one branch, so it was not
narrowed. A path refused by path at the push is not this change: the workspace engine's
next tag brings that guard. Open, the owner's: whether a push under a remembered
approval, which nobody sees, stays.

### The browser holds no secret (2026-11-14, branch `browser-no-secrets`)

A security defect closed. The browser was started from the engine's `Prepared` command
as it was, so its process held every `coding.env` variable, the resolved secrets among
them; its stderr was written raw to `browser.log` under the workspace's run directory and
never removed; and a failed start put the log's tail, unredacted, in the operation's
reason, which the ledger records. Decided (the coordinator's ruling, built the same day):

- **The browser's environment is an allow-list** (`browserEnv`, `module/coding/browser.go`):
  of the prepared command's variables only those `engine.EnvReserved` names (the engine's
  own `PATH`, `HOME`, `TMPDIR` and proxy variables, which a policy's env may never set, so
  their values never come from `coding.env`), then `LANG`, `TERM=dumb`, `NO_COLOR=1` as
  the module's literals, then `Browser.Env()` (the runtime's; it may not replace a reserved
  name). A variable the engine or a policy adds later reaches the browser only if it is
  named here.
- **Its stderr is the null device**, never a file and never a log line: a log line goes
  through the OTEL bridge to whatever exporter the node has, and nothing a session produced
  travels through telemetry (a browser's stderr can hold a page's URL or what a page printed).
  A first build kept a 2000-byte tail in memory for a redacted log line; the coordinator's
  review removed it the same day.
- **A failed start's reason is fixed words and the failure's kind**: how the process ended
  (`exit status 3`, `signal: killed`), that its program was not found or may not be run, the
  call ending first, else that it did not complete the MCP handshake; the error's code in
  brackets. One `WarnContext` line carries the workspace, the kind and the code, nothing else.
- **Browsers not installed are their own kind**, found before the start and never from the
  process's words: the root's runtime (`mcpBrowser.Connect`, `coding_module.go`) reads its
  `PLAYWRIGHT_BROWSERS_PATH` (the operator's, else Playwright's default cache under the
  node user's home) and answers `unavailable.browser_missing` when it is missing or holds no
  `chromium*` directory; the reason names the next step, `npx playwright install chromium`
  with that variable. A runtime whose directory is unknown is not checked.
- Tested: `TestTheBrowsersProcessHoldsNoExposedSecret`, `TestTheBrowsersWordsAreNotKeptOnDisk`,
  `TestABrowserThatDoesNotStartSaysNothingOfItsOutput`, `TestBrowsersNotInstalledSayWhatToRun`
  (the module), `TestCodingAFailedBrowserStartKeepsNoSecret` (the root: the tool output, the
  ledger, the node's logs) and `TestTheBrowserRuntimeChecksItsBrowsersBeforeTheStart`.

### The proxy's credential, removed (2026-11-14)

`coding.network.connections` is gone, in one change with no alias. The owner ruled that a
secret is attached to a destination over HTTPS only. The proxy sees inside no HTTPS tunnel,
so it could attach a connection's bearer only to a plain-HTTP request, and in the proxy
loopback reaches only the ports the workspace's own processes bound: the one use left would
have handed a holder's bearer to code running inside the sandbox. Nothing shipped set the
key. The module no longer takes the credential seam (`Deps.Credentials`, `Deps.CallerOf`),
hands the engine no credential hook and builds an engine policy with no credentialed hosts;
a settings document that carries the key is refused as any unknown member is (`coding`,
`format`; a draft's flat key `unknown`). A service a connection authorizes is called from actor code through `arbor:http`
with `auth: {connection}`. Decided by the coordinator on 2026-11-14, following the owner's
rule.

### The runtime directory (2026-11-14, branches `coding-runtime-dir` and `coding-runtime-sweep`)

**Where it is, and why there.** Each workspace has a short directory of its own,
`/tmp/arbor-cw-<8 hex of sha256(coding home)>/<12 hex of sha256(actor)>/` (the root is
`arbor.CodingRuntime`, `coding_module.go`; the key `runtimeKey`, `module/coding/policy.go`;
made by `runtimeOf`, `module/coding/live.go`). It is under `/tmp` and not the coding home
because a Unix socket's path is at most 104 bytes on macOS. It holds the proxy's socket
(`proxy.sock`), the published ports (`ports/`), the commands' HOME and TMPDIR (`t/`) and their
spill files (`out/cmd-*.log`, the raw output of a command while it runs). The first thing in it
is the actor file, `actor` (mode 0600), holding only the workspace actor's id (`writeActorFile`,
written by `runtimeOf` before the engine puts anything there).

**`runtime-dir`.** At its start (`Module.Run`) the node writes one file in the coding home,
`<coding home>/runtime-dir`, holding the runtime root's path and a newline, and logs it once:
`coding: the workspaces' runtime directories` with `root` and `file`. An operator finds the
directories from the coding home without computing a hash. A failure to write it is a
warning and never stops the node.

**The guard.** A key is removed only when all of these hold (`keyGuard`,
`module/coding/runtimedir.go`). The key is a plain directory, not a symbolic link. It is owned
by this process's user. Its mode is 0700. Its proxy socket does not answer: a connect to
`proxy.sock` fails, or the file is absent. Nothing in it changed within `RuntimeMargin`, ten
minutes, of the node's clock: the newest modification time of the directory and its entries,
walked without following links (the file times are the filesystem's). The root itself must be
a plain directory. Nothing is followed anywhere: the key is read with `Lstat`, walked with
`filepath.WalkDir`, and removed with `os.RemoveAll`, which removes a link inside and never its
target.

**Removed at a session's archive and its purge.** `SessionDeleted` (the kernel calls it at a
session's archive as well as at its purge, and the trees are removed at both) removes each of
its workspaces' keys under the guard, after the trees, before the rows (`removeRuntimeOf`). A key the guard holds
back is left, the removal completes, and one line says so:
`coding: a workspace's runtime directory was left for the next start's sweep` with
`session`, `key` and `why`. A removal never fails and never waits on `/tmp`. In practice a
workspace whose engine was live in this process is left: the engine's close has just removed
`t/` and `ports/`, which changes the key's own time.

**Removed at a workspace's close, a session's close and the prune.** The engine's `Close` (v0.10) waits for what it
reached, to `CloseBound`, and answers `*engine.Unfinished` naming what did not end. `closeEngine` (`module/coding/live.go`)
with `ended` removes the whole key on a nil answer (`removeEndedRuntime`, no guard: the engine vouches), from the
workspace's own close and a session's close (both through `closeWorkspace`) and from a session's removal (`dropLive`). On
`Unfinished` it keeps the key and logs one line per unended thing. The prune (`Module.Prune`) then removes a key a close
left, under the guard (`removeRuntimeOf`). A node's stop never removes it: the workspace comes back at the next start.
Tests: `TestACloseRemovesTheWorkspacesRuntimeDirectory`, `TestASessionsCloseRemovesTheWorkspacesRuntimeDirectory`,
`TestThePruneRemovesARuntimeDirectoryACloseLeft`.

**The sweep at the start** (`sweepRuntime`, run first in `Module.Run`, before the engines are
brought back). It reads this node's runtime root only. A key, a 12-hex directory, is removed
only when it has no row and the guard lets it go. It has a row when its actor file names a
workspace that the store's `Get` says is open or forked. No file, a file that is not a plain one
or cannot be read, and an actor the store does not know all count as rowless. Every row is read
before anything is removed, so a store error keeps everything: it is logged and the start goes on.
So is a filesystem error. The actor file is trusted for that question alone. A command in the
sandbox can change it only toward keeping the directory: a forged id that names a live workspace
keeps it, and a file removed or garbled makes the key rowless, which still needs a silent socket
and the age margin before it goes. The log lines:
`coding: swept workspaces' runtime directories no workspace needs` with `count` and `keys` (the
hashes) when something was removed, and no line when nothing was;
`coding: a runtime directory was skipped by the sweep` with `key` and `why`, once for each key
the guard keeps and for each entry that is not a key;
`coding: the workspaces could not be read: the sweep keeps every runtime directory` on a store
error.

**The worktree has no guard, on purpose.** At the prune and at a session's removal the work tree
is removed at once (`removeTree`, `module/coding/module.go`), unlike the runtime directory. A
purge is explicit and final and must leave no tree behind. A tree held back there has nothing
that comes for it later. And an age walk over a tree of thousands of files on every removal is
not worth it. What a detached writer does after the tree is gone is recreate a few files under a
path an open already treats as an orphan: `place` (`module/coding/open.go`) meets the placement's
`conflict.tree_exists` (anything at the path, `engine/gitws/place.go`), removes the path
(`gitws.Remove`, whose `RemoveWorktree` falls back to `os.RemoveAll` for a directory that is no
worktree) and places it again, never adopting it. The detached process itself is the engine's to
cure, in its sweep by marker (its next version), not Arbor's. The runtime directory keeps its
guard where no engine vouches (the prune, the sweep).

**Two nodes, one coding home.** Since "A node owns its coding home" below, they cannot run at
once on one machine: the second is refused at its start. Before that lock, an explicit
`--coding-home` given to two nodes on two databases let both run, and the open's refusal,
`conflict.coding_fleet` (`module/coding/open.go`, `Open`, when `Deps.Fleet` answers more than
zero), which counts the other live nodes in the fleet hash of the ephemeral store
(`codingHost.fleet`, `coding_module.go`), was read at an open only, and on a node whose
ephemeral store is in process that hash holds only itself. The proxy socket and the age guard
still keep a key whose actor this node's store does not know (a node on another machine sharing
a coding home over a network filesystem whose locks do not reach across is the case left).

**Tests' nodes leave nothing.** `arbortest.New` registers its node's runtime root and
removes it at the test's cleanup, after the node has stopped. The root package's `TestMain`, in
both builds (`main_test.go`, and `e2e_integration_test.go` for the integration build), fails the run
when `arbortest.RuntimeRootsLeft` names a root this run's harness made that still exists. The
CLI's `TestRunSetsTheLocalWorkspace`, which boots its node outside the harness, removes its own
root at its cleanup. Only
those roots are looked at, never a listing of `/tmp`. The module's own tests make their roots
with `shortTemp`, removed at each test's end.

Tested: `TestThePurgeRemovesAWorkspacesRuntimeDirectory`, `TestAPurgeLeavesAFreshRuntimeDirectory`,
`TestAPurgeLeavesARuntimeDirectoryWhoseSocketAnswers`, `TestADeadSocketDoesNotHoldAKey`,
`TestTheRuntimeAgeGuard`, `TestTheRuntimeGuardKeepsWhatIsNotItsOwn` (a link, mode 0755, a purge
with a linked key; another user's key is skipped: it needs privileges), `TestAPurgeWithNoRuntimeDirectorySaysNothing`,
`TestTheNodeWritesWhereItsRuntimeRootIs`, `TestTheSweepRemovesADeadNodesKey`, `TestTheSweepsAgeGuard`,
`TestTheSweepKeepsALiveWorkspacesKey` (a forged file among them), `TestTheSweepRemovesAKeyWithNoActorFile`,
`TestTheSweepKeepsAnotherNodesLiveKeys`, `TestTheSweepSkipsWhatIsNotItsOwn`,
`TestTheSweepKeepsEverythingWhenTheStoreFails`, `TestTheSweepSaysNothingWhenNothingIsRemoved`,
`TestTheActorFileIsFirstInANewKey` (the module); `TestAHarnessNodeLeavesNoRuntimeRoot`,
`TestTheRuntimeRootCheckCatchesALeak` (arbortest).

### A node owns its coding home (2026-11-14, branch `coding-home-owned`)

**The lock.** A node takes an exclusive advisory lock, `flock(LOCK_EX|LOCK_NB)`, on
`<coding home>/lock` (mode 0600, made if absent, never written: no pid, and nothing reads one)
when it is about to run, and holds it until it stops (`Module.Hold` and `Release`,
`module/coding/homelock.go`, the call in `homelock_unix.go`, the platform split of
`store/sqlite/lock_unix.go`). The operating system drops it with the last descriptor, so a
crashed node leaves nothing behind. It is taken by `App.HoldCodingHome` (`coding_module.go`) at the
top of `App.Run` (before the boot's builds and the listener: `arbor serve`, `arbor node`,
`arbor dev watch`), by `arbor run` before its node runs, and by the test harness's node
(`arbortest.New`, let go at its stop, so a restart test's next node starts). A module's node
service cannot fail the start, so the lock is not taken in `Module.Run`: it is taken before the
node runs, and the start fails whole. Another running node holding it refuses the start with
`conflict.coding_home`: "the coding home <path> is held by another running node: give each node a
--coding-home of its own, or stop the other node first", a detail `{field: coding_home, code:
held, value: <path>}`, not retryable; the CLI prints the envelope and exits 5 (conflict). A node
with no coding home holds nothing. A platform with no `flock` (`homelock_other.go`) or a
filesystem that refuses one (`ENOTSUP`, `EOPNOTSUPP`, `ENOLCK`) holds nothing: one warning says
so (`coding: the coding home cannot be locked here: another node could share it, and its work
trees are not swept at the start`), the node starts, and the trees are not swept.

**One database too.** The lock refuses a second node on the same coding home whatever database
it is on, two nodes of one fleet on one database included. The lock is local to the machine's
filesystem, and on one machine one coding home is one node's. `conflict.coding_fleet` is kept
for what it does: refusing a workspace's open on a node whose fleet has other nodes, each with
its own coding home, wherever they are. The lock is earlier (at the start, not at a workspace's
open), does not depend on the ephemeral store (with an in-process one, the fleet hash holds only
the node itself, so two nodes on one database and one coding home were refused nothing), and is
what makes the tree sweep below true.

**The tree sweep at the start** (`sweepTrees`, `module/coding/treesweep.go`, in `Module.Run` after
the runtime directories' sweep, and only while the lock is held: then this node is the only one
placing trees in this coding home, and its own store is the whole truth). A work tree is
`<coding home>/clones/<app>/<short session>-<name>-<digest of the actor>` (`treePath`), with no
directory of its own above it, so its actor file is beside it, `<tree>.actor` (mode 0600, the
actor's id), written before the tree is placed (at the open and at a fork's first operation) and
removed after it (`removeTree`); nothing of Arbor's goes in the person's tree. **Only a tree whose
actor file names an actor the store says has no row that keeps a tree is removed**: the tree of a
node that died between placing it and recording its row (the row known absent), and a purged
actor's tree whose file outlived the purge. Everything else is kept: a tree with no actor file
that is a registered worktree of this home's mirrors (one placed before the file existed, an open
workspace's among them), or one whose file is empty or cannot be read, is logged once a start,
by its path, with why. A tree with no actor file that is no registered worktree is what a detached
process recreated after a purge, and is swept (one line by path each; `registeredWorktree`: its
`.git` a plain file naming `<home>/mirrors/<n>.git/worktrees/<entry>`, a real directory on every
step, whose `gitdir` file names this tree's `.git` back; under a confined sandbox a process in a
tree cannot write in the mirror, so it cannot forge the back-pointer; under `none` it could, and
the rule proves nothing there). A rule that deletes work fails toward keeping it; the no-compatibility rule
is about not carrying old shapes in code, not about new code destroying a tree on its first start.
A row keeps a tree when it is open, forked or closed (not pruned); a tree that is the `Clone` of a
row the store lists as closed and not pruned (`Closed`) or held by this node's id (`Held`) is kept
too. Those reads alone could not decide, which is why the file exists: `Held` is keyed by the node
id, `hostname-pid` by default and so new at every start, and no read lists the open rows of every
session. Every row is read before anything is removed, so a store error keeps every tree. A
removable tree still goes only when its guard lets it: a plain directory (never a link), owned by
this process's user (no mode is required: a tree's mode is git's, 0755 under the usual umask),
nothing in it changed within `RuntimeMargin` of the node's clock. The walk follows no link and
stops at the first entry newer than the margin, and only removable trees are walked. It is removed
by git as a work tree of the repository its `.git` file names (read as a plain file, no git run to
read it) when that is a mirror of this coding home or a clone under the node's roots
(`gitws.Remove`, which falls back to a plain removal for a directory that is no work tree), else as
a plain directory; its actor file and its engine's state go with it. An actor file whose tree is
gone (an open that failed after writing it) goes once past the margin, silently. The log lines:
`coding: swept work trees no workspace's row names` with `count` and `keys` (`<app>/<tree>`) when
something was removed, none when nothing was; `coding: a work tree was skipped by the sweep` with
`key`, `path` and `why` (`it has no actor file`, `its actor file is empty or cannot be read`, the
guard's reason, a link, not a directory), once for each entry kept; `coding: the workspaces could
not be read: the sweep keeps every work tree` on a store error. It never fails the start. What it
catches is the tree left between placing and recording. What a detached process recreates under a
purged workspace's tree path is swept by the registered-worktree rule above; the process itself is
the workspace engine's to cure (its sweep by marker). The prune and a session's removal still remove a tree at once with no guard ("The
worktree has no guard" above).

**Stopping.** At a clean stop the node removes its runtime root when no key is left in it
(`dropEmptyRuntimeRoot`, at the end of `Module.Run`: rmdir, so a key made meanwhile keeps it).
`arbor run` with no data directory makes a temporary coding home (removed with the run), whose
runtime root no later node would sweep, since no later node has that coding home: once its node
has stopped it removes that root whole, keys and all (`Module.RemoveRuntimeRoot`: a plain
directory of this user's, nothing in it followed), and then lets go of the lock.

The new code is not served: a node's start refused is the operator's terminal, and nothing the
console reads changed.

Tested: `TestASecondNodeOnACodingHomeIsRefused`, `TestADeadNodesLockHoldsNothing`,
`TestTwoCodingHomesDoNotInterfere`, `TestTheLockFileIsNoPidFile`, `TestANodeWithNoCodingHomeHoldsNothing`,
`TestATreesActorFileIsBesideIt`, `TestTheTreeSweepRemovesATreeNoRowNames`, `TestTheTreeSweepsAgeGuard`,
`TestTheTreeSweepKeepsWhatARowNames`, `TestTheTreeSweepSkipsALink`,
`TestTheTreeSweepKeepsEverythingWhenTheStoreFails`, `TestTheTreeSweepNeedsTheLock`,
`TestTheTreeSweepRemovesAnOldActorFileWithNoTree`, `TestTheTreeSweepKeepsATreeWithNoActorFile`, `TestACleanStopRemovesAnEmptyRuntimeRoot`,
`TestRemoveRuntimeRootTakesEveryKey` (the module); `TestANodeIsRefusedACodingHomeAnotherHolds`
(the root, through `App.Run`; with the lock made a no-op through the unsupported platform's seam it
fails: "the second node started on a coding home the first holds"); `TestTwoHarnessNodesHoldTheirOwnCodingHomes`
(arbortest); `TestRunLeavesNoRuntimeRoot`, `TestRunsDoNotRefuseEachOther` (the CLI).

### A purge erases a workspace's own refs (2026-12-18, branch `coding-mirror-purge`)

**What it was.** `SessionDeleted` (an archive and a purge) removes the tree, the state and the rows and leaves the
workspace's branch on purpose, so an archived session can be forked or read. Nothing took the branch, its snapshot refs or
the objects only they reached out of the mirror (or the refs out of the person's clone) at the purge.

**What it is, and what it is not.** The purge erases what the workspace made and never published: its own branch
(`arbor/<session>/<name>`), the heads a checkout saved of it, its snapshot refs, and the objects only they reached. For
**work never pushed** that is the whole of it. For **work pushed** it erases the workspace's own refs and nothing else: a
pushed branch is also in the mirror as a remote-tracking ref (`refs/remotes/origin/arbor/...`) and on the remote, the
purge removes neither, so the pushed commits stay on the node's mirror too, and a fetch would bring them back even if the
tracking ref were deleted. Deleting the pushed branch on the remote is not done here.

**The record.** At an archive `SessionDeleted` writes, before it removes the rows, one file under the coding home,
`<coding home>/purge/<digest of the session>.json`, atomically (a temporary file, synced, renamed over, the directory
synced): a failed write fails the hook and the archive does not go on. It holds ids, the repository's path, the branch
and the head the row recorded, and nothing else: `session`, and per workspace `actor`, `mirror`, `branch`, `head` (a purge
adds `purged_at`, and `removed_at` on a ref). Only a branch the module named itself (`BranchOf`) is recorded: a branch the
person gave a spawn is theirs. A fork never opened has no branch on its row, but `SessionForkedAs` made one, so the record
names `BranchOf` for a forked row with a head. A file, not a row, because `gitws` lists no refs, a prefix of the session's
short id could meet another session's branch, and the node cannot enumerate the person's clones; a node that shares a fleet
refuses a workspace, so the record is as local as the mirror it names.

**The purge.** `SessionPurged` (`module.SessionPurger`, owed and retried) notes the record from the session's rows when it
finds none and rows still exist, marks it `purged_at`, then asks the engine's `RemoveWorkspaceRefs` for each branch: in a
mirror `git gc --prune` drops the objects no ref reaches that are older than the grace (`coding.Deps.PurgeGrace`, default
`gitws.DefaultPruneGrace`, an hour). Younger objects stay: a writer of the same mirror makes objects before it points a ref
at them. So the record stays owed with `removed_at`, and the module's sweep (`SweepPurges`, at the module's start and on
its prune tick, by the injected clock) asks again once the grace has passed: the engine finds no ref and prunes. Only then
is the record deleted. The sweep also completes a purge whose first attempt failed (a branch a tree still held, a
repository briefly unavailable); an archived session whose purge has not begun is left alone. The second
`RemoveWorkspaceRefs` deletes a branch of the same name recreated under the same session id before the sweep (a re-import
of the session): the purge names branches by session id and cannot tell the new one from the old.

**A purge of a coding session is complete only when its record is gone.** The consistency checker's coding face reports a
record older than `PurgeRecordBound` (the grace and `PurgeRecordTicks` prune ticks, counted from the removal) as residue
of the purged session (`coding.residue`).

**What a purge does not erase.**
- Pushed work: the remote-tracking ref, the commits it reaches in the mirror, and the branch on the remote (above).
- A local workspace's person's clone (`--coding-roots`): its refs are removed, and no prune is run, by the engine's design,
  since it cannot tell the person's unreferenced objects from the workspace's; git's own gc collects them.
- A remote host's workspace: its branch lives in the host's repository and on the remote it was pushed to, which Arbor
  neither owns nor deletes from; the node holds no mirror for it and records nothing.
- A branch the person named for a workspace (`spawn { branch }`).

**Locks.** `purgeMu` orders the record files' reads and writes and is never held across git, so an archive waits only
for a record's I/O; `purgeRun` serializes the purgers, which may prune for long, and no archive takes it.

**The fork's branch** is made when the fork is: `SessionForkedAs` creates the fork's own branch at the origin's recorded
head (`CreateBranch`), so a purge of the origin leaves the fork's commits reachable by the fork's ref.

Tested: `TestAPurgeErasesTheWorkspacesBranchAndObjectsFromTheMirror`,
`TestAForksBranchIsMadeAtTheForkAndSurvivesAPurgeOfTheOrigin`, `TestAPurgeLeavesABranchThePersonNamed`,
`TestThePurgeRecordHoldsOnlyIdsPathsBranchAndHead`, `TestAnArchiveWhoseRecordCannotBeWrittenFails`,
`TestAnOwedPurgeIsCompletedAtTheModulesStart`, `TestAnOwedPurgeIsCompletedByTheModulesTick`,
`TestThePurgeIsCompleteOnlyAfterAPruneBeyondTheGrace`, `TestTheCheckerReportsAnOwedPurgeRecordPastItsBound`,
`TestAForkNeverOpenedLeavesNoBranchAfterItsPurge`, `TestAPurgeWithNoRecordNotesTheBranchesFromTheRows`,
`TestAnArchiveIsNotBlockedByAPruneInFlight` (the module).
