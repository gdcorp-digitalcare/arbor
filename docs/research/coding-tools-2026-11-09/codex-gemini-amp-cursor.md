# Coding-agent tool design: Codex, Gemini CLI, Amp, Cursor

Research date 2026-11-09. Evidence grading: **[code]** = read from the project's own source at the default branch (via the GitHub API); **[docs]** = the vendor's current docs or blog; **[3rd]** = unofficial, unverified. Where docs and code disagree, code is reported and the stale doc is flagged.

## Summary

1. Codex gives the model almost no file tools: a PTY shell (`exec_command` + `write_stdin`), a freeform `apply_patch` (Lark grammar, no line numbers, no JSON), `update_plan`, `view_image`, hosted web search and MCP. Reading and searching go through the shell (`rg`, `sed -n`).
2. Gemini CLI and Cursor go the other way: dedicated `read_file`, `replace`/edit, `grep`, `glob`, `list_directory`. Gemini's `replace` is exact-match with `allow_multiple` (the docs still describe the older `expected_replacements`), falling through exact, whitespace-flexible and regex matching, with an LLM "fixer" that is off by default.
3. Read mechanics: Gemini caps at 2000 lines and 2000 chars per line and 20 MB per file, with an explicit "truncated, use start_line=N" notice. Codex has no read tool, so its limits live on command output (default 10k tokens per call, middle-truncated).
4. Shell: Codex uses yield-based sessions (default 10 s yield, max 30 s, poll up to 300 s, 64 processes, 1 MiB buffer) rather than a hard kill timeout. Gemini uses a 5-minute inactivity timeout, an `is_background` flag and a 100k-char live buffer. Neither has a per-call timeout parameter in the current schema.
5. Sandbox: Codex is OS-enforced (Seatbelt on macOS, bubblewrap + seccomp on Linux, Windows MXC). Network is off by default, `.git`/`.codex`/`.agents`/`.aws` are read-only inside writable roots, and a denial is returned to the model, which may re-request with `sandbox_permissions: require_escalated` plus a justification. Gemini has Seatbelt profiles and Docker/Podman and a TOML policy engine. Cursor shipped Seatbelt and Landlock+seccomp in Feb 2026 and says its allowlist is "best-effort".
6. Approval/allowlist logic has repeatedly been bypassed (Cursor CVE-2025-54131 and CVE-2025-62354, and the denylist). Codex's and Gemini's docs both split chained commands (`&&`, `||`, `;`, `|`) and check each part, and Codex deliberately declines to rule-match anything with redirection, substitution, env vars or globs.
7. Amp deliberately has no approval prompts by default. Control is a plugin `tool.call` hook (allow, reject-and-continue, modify, synthesize). Its stated philosophy is small focused threads, handoff instead of compaction, and read-only subagents (Task, oracle, librarian, finder). The exact built-in tool schemas are not published; `amp tools list` is the only authoritative list.
8. Cursor says semantic search (a custom embedding model trained from agent traces) gives +12.5% answer accuracy and +2.6% code retention on large repos, but its current docs lead with "Instant Grep" (a local index) and an Explore subagent, and say they store no embeddings for search. Treat the semantic index as in flux.
9. Context discipline converges: spill big tool output to a file the agent reads with `tail`/`grep` (Cursor), mask old tool outputs (Gemini), truncate in the middle with a count (Codex), cap greps at about 100 matches (Gemini).
10. Edit format: Codex and OpenAI claim the V4A patch format is "extensively trained" on. Cursor found models bad at diffs and line numbers and trained a separate apply model. Edit tool choice should follow the model the runtime serves.

---

## 1. OpenAI Codex CLI (and cloud agent)

Sources: repo openai/codex, default branch, read 2026-11-09 [code]. Docs: https://developers.openai.com/codex/agent-approvals-security (redirects to https://learn.chatgpt.com/docs/agent-approvals-security) [docs]. The cloud agent is not described at tool level in anything I found; everything below is the open-source CLI. The repo moves fast; file paths below may change.

### 1.1 Tool inventory the model sees [code]
Specs live in `codex-rs/core/src/tools/handlers/*_spec.rs`.

| Tool | Type | Parameters |
|---|---|---|
| `exec_command` | function | `cmd` (required), `workdir` (default turn cwd), `tty` (bool, PTY or plain pipes), `yield_time_ms` (default 10000, effective 250-30000), `max_output_tokens` (default 10000, may be capped by policy), `shell`, `login` (default true), plus approval params (`sandbox_permissions`, `justification`, `prefix_rule`) when enabled. Description: "Runs a command in a PTY, returning output or a session ID for ongoing interaction." Output schema declared (chunk_id, wall_time_seconds, ...). |
| `write_stdin` | function | `session_id` (required), `chars` (empty = poll), `yield_time_ms` (writes default 250, cap 30000; empty polls 5000-300000), `max_output_tokens`. |
| `apply_patch` | **freeform/custom** (`type: grammar`, `syntax: lark`) | A single string matching `apply_patch.lark`. Description: "This is a FREEFORM tool, so do not wrap the patch in JSON." |
| `update_plan` | function | `plan` (array of `{step, status: pending|in_progress|completed}`), optional `explanation`. "At most one step can be in_progress at a time." |
| `view_image` | function | local path; optional `detail` (`high` default or `original`). |
| `request_permissions` | function | `permissions` profile, `reason`; client grants a subset, per turn or per session. |
| `request_user_input`, MCP tools and MCP resource tools, `tool_search`, multi-agent tools (spawn/send/wait/close), `new_context_window`, `get_context_remaining` | function | exist in the tree; not examined in detail. |
| web search | hosted tool | modes `cached` (default, OpenAI-maintained index "reduces exposure to prompt injection"), `live`, `indexed`, `disabled` [docs]. |

Older/other configurations use a legacy `shell` tool taking a `command` array (the base prompt in `codex-rs/protocol/src/prompts/base_instructions/default.md` still shows `{"command":["apply_patch","*** Begin Patch..."]}`) [code]. I did not verify which model families get which form.

There is **no read-file, grep or glob tool**. The base prompt tells the model: "prefer using `rg` or `rg --files` ... Do not use python scripts to attempt to output larger chunks of a file" and "Use the `apply_patch` tool to edit files (NEVER try `applypatch`...)" [code]. Cursor's post confirms this design: "the Codex model receives a limited set of tools during training and learns instead to use the shell to search, read files, and make edits" [docs: https://cursor.com/blog/codex-model-harness].

### 1.2 apply_patch format and mechanics
Grammar, verbatim from `codex-rs/core/assets/tools/apply_patch.lark` [code]:
```
start: begin_patch hunk+ end_patch
begin_patch: "*** Begin Patch" LF
end_patch: "*** End Patch" LF?
hunk: add_hunk | delete_hunk | update_hunk
add_hunk: "*** Add File: " filename LF add_line+
delete_hunk: "*** Delete File: " filename LF
update_hunk: "*** Update File: " filename LF change_move? change?
change_move: "*** Move to: " filename LF
change: (change_context | change_line)+ eof_line?
change_context: ("@@" | "@@ " /(.+)/) LF
change_line: ("+" | "-" | " ") /(.*)/ LF
eof_line: "*** End of File" LF
```
- No line numbers; context lines (space prefix) and an optional `@@ <anchor line>` locate the hunk. Matching in `seek_sequence.rs` tries decreasing strictness: exact, then ignoring trailing whitespace, then ignoring leading and trailing whitespace (I saw these three; there may be more) [code].
- Success result text: `Success. Updated the following files:` followed by `A path` / `M path` / `D path` lines [code]. Parse or context failures are returned to the model as tool errors prefixed `apply_patch verification failed:` or `Invalid patch hunk on line N:` [code]. The patch is verified against the filesystem (and the sandbox) before the approval step; the approval policy then decides whether the user is asked.
- The prompt tells the model: "Do not waste tokens by re-reading files after calling apply_patch on them. The tool call will fail if it didn't work." [code]
- No prior-read requirement is enforced by the tool; the context lines must match current content or it fails.
- Atomicity across hunks: a third-party Rust port states hunks apply in order and not atomically [3rd]; not checked in the official crate.
- Why this format: OpenAI's GPT-4.1 prompting guide gives the V4A diff and says "we do not use line numbers in this diff format, as the context is enough to uniquely identify code" and that it is the format "on which the model has been extensively trained", with a reference implementation "that we used as part of model training" [docs: https://developers.openai.com/cookbook/examples/gpt4-1_prompting_guide]. The API guide says only that the integrator's harness must interpret V4A, and to return `status: failed` with "a clear `output` message to help the model recover" [docs: https://developers.openai.com/api/docs/guides/tools-apply-patch]. I found no OpenAI statement explicitly comparing it with str_replace; the "why" is inferred (training distribution, multi-file, add/delete/move in one call).
- Operations in the API variant: `create_file`, `update_file`, `delete_file` (each `apply_patch_call` with a `path` and V4A `diff`) [docs].

### 1.3 Command execution [code]
- Unified exec constants (`core/src/unified_exec/mod.rs`): yield min 250 ms, max 30 s; empty-poll min 5 s; background terminal max 300 s; `DEFAULT_MAX_OUTPUT_TOKENS` 10,000; buffer `UNIFIED_EXEC_OUTPUT_MAX_BYTES` 1 MiB; `MAX_UNIFIED_EXEC_PROCESSES` 64. There is no kill-timeout parameter on `exec_command`: a long command returns a session id after the yield window and the model polls with `write_stdin`. The older exec path uses `DEFAULT_EXEC_COMMAND_TIMEOUT_MS = 10_000` (`core/src/exec.rs`).
- Output truncation (`utils/output-truncation`): middle truncation; when over budget the text is prefixed `Warning: truncated output (original token count: N)\nTotal output lines: M`. Budgets are bytes or tokens (about 4 bytes/token); history budgets get a 20% serialization allowance.
- `workdir` defaults to the turn cwd; `login` shell defaults true; `tty` is opt-in. MCP results are also size-capped (`truncate_mcp_tool_result`).
- Interactive commands are not refused: a PTY lets the model drive them through `write_stdin`.
- Network in commands: off by default under `workspace-write` and `read-only` [docs]. Enabled via `[sandbox_workspace_write] network_access = true`; an optional network proxy feature applies domain allow/deny rules (deny wins; local/private destinations blocked unless `allow_local_binding`) [docs].

### 1.4 Sandbox and approvals
- Sandbox modes [code: `protocol/src/protocol.rs` `SandboxPolicy`; docs]: `read-only`; `workspace-write` (cwd + `writable_roots` + `$TMPDIR` and `/tmp` unless excluded by `exclude_tmpdir_env_var`, `exclude_slash_tmp`; `network_access` bool); `danger-full-access`; plus an internal `external-sandbox` for already-isolated environments. Defaults: workspace-write for version-controlled folders [docs].
- Protected paths inside writable roots: `.git` (dir or pointer file, including the resolved gitdir), `.agents`, `.codex`, `.aws`, "recursive, so everything under those paths is read-only" [docs]. The code comment explains why: files "that could be modified to escalate the privileges of the agent (e.g. `.codex`, `.git`, notably `.git/hooks`)" [code]. The Seatbelt generator also blocks creating or renaming-over these names, e.g. `mkdir .codex`.
- Implementations: macOS Seatbelt via `sandbox-exec` with generated `.sbpl` profiles (`sandboxing/src/seatbelt*.rs`); Linux bubblewrap + seccomp by default (`PR_SET_NO_NEW_PRIVS`, syscall filters), Landlock kept as legacy, bundled `bwrap` fallback, WSL1 unsupported; Windows prefers "MXC" with `elevated`/`unelevated` legacy fallbacks [code; docs]. Containers may need `danger-full-access` when the container blocks namespaces [docs].
- Approval policies [code `AskForApproval`; docs]: `untrusted` (every non-trusted command asks; docs now call it retired), `on-request` (default; the model decides when to ask), `granular` (per-category flags; a false category is auto-rejected), `never` (failures go straight back to the model). `on-failure` is a serde alias for `on-request`. An `approvals_reviewer = "auto_review"` option routes requests to a reviewer agent [docs].
- Escalation flow [code `tools/orchestrator.rs`; prompt templates under `prompts/templates/permissions/`]: first attempt runs in the sandbox. If it fails with `SandboxErr::Denied`, then under `never` or `on-request` it does **not** silently retry unsandboxed; the denial output goes back to the model. The `on-request` prompt instructs the model: if a command fails "because of sandboxing or with a likely sandbox-related network error (DNS/host resolution, registry/index access, dependency download failure), rerun the command with `require_escalated`", always with a `justification` question and optionally a `prefix_rule` (banned broad prefixes such as `["python3"]`, never for `rm`, never for heredocs). The user then approves, or an existing rule allows it.
- Rules (`~/.codex/rules/*.rules`, Starlark `prefix_rule(pattern, decision, justification, match, not_match)`) with decisions allow/prompt/forbidden; most restrictive wins; `match`/`not_match` examples are validated at load [docs: https://learn.chatgpt.com/docs/agent-configuration/rules]. Chained shell scripts are split only for "a simple linear chain of plain words joined by `&&`, `||`, `;`, or `|`" and each part checked; anything with redirection, substitution, env vars, wildcards or control flow is evaluated as one opaque `bash -lc <script>` command [docs; same text in the `on_request.md` prompt template].
- Flags: `--sandbox`, `--ask-for-approval`, `--dangerously-bypass-approvals-and-sandbox` (`--yolo`), `codex sandbox macos|linux|windows <cmd>` to test a command under the sandbox [docs].

### 1.5 Context
- Compaction prompt (`prompts/templates/compact/prompt.md`): "CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task", asking for progress and decisions, constraints, remaining steps, critical data [code].
- AGENTS.md contents are injected so the model does not re-read them [code: base prompt].
- I could not fetch OpenAI's "Unrolling the Codex agent loop" post (HTTP 403), so I make no claims from it.

---

## 2. Google Gemini CLI

Sources: google-gemini/gemini-cli default branch [code] and `docs/` [docs]. **The docs are partly stale versus the code**; the code is reported.

### 2.1 Tool inventory [code `packages/core/src/tools/definitions/model-family-sets/default-legacy.ts`; docs/reference/tools.md]
| Tool | Parameters |
|---|---|
| `read_file` | `file_path`, `start_line` (1-based), `end_line` (inclusive). (`docs/tools/file-system.md` still says `offset`/`limit`: stale.) Text, images, audio, PDF. |
| `write_file` | `file_path`, `content`. Description forbids omission placeholders ("rest of methods ..."); a detector rejects content containing them. Creates or overwrites; no prior-read requirement found. |
| `replace` | `file_path`, `instruction`, `old_string`, `new_string`, `allow_multiple` (bool, default false). Description: exactly ONE occurrence unless `allow_multiple`; "Include at least 3 lines of context BEFORE and AFTER"; "Always use read_file ... before attempting a text replacement"; prefer several smaller atomic calls. (The older `expected_replacements` count is gone; the error type `EDIT_EXPECTED_OCCURRENCE_MISMATCH` remains.) |
| `grep_search` (legacy alias `search_file_content`); ripgrep variant | `pattern`, `dir_path`, `include_pattern`, `exclude_pattern`, `names_only`, `case_sensitive`, `fixed_strings`, `context`/`after`/`before`, `no_ignore`, `max_matches_per_file`, `total_max_matches` (default 100; description says "Max 100 matches"). |
| `glob` | `pattern`, `dir_path`, `case_sensitive`, `respect_git_ignore`, `respect_gemini_ignore`. Sorted by mtime, newest first. |
| `list_directory` | `dir_path`, `ignore` (globs), `file_filtering_options`. |
| `read_many_files` | `include`, `exclude`, `recursive`, `useDefaultExcludes`; concatenates text; often triggered by `@path` in the prompt. |
| `run_shell_command` | `command`, `description`, `dir_path`, `is_background`. |
| `web_fetch` (`prompt` containing URLs), `google_web_search` (`query`) | |
| `write_todos` | `todos` array of `{description, status}`. |
| `ask_user`, `activate_skill`, `get_internal_docs`, `enter_plan_mode`/`exit_plan_mode`, experimental `tracker_*`, `update_topic`, MCP resource tools, `complete_task` (subagents) | |
| `save_memory` | exists as a memory tool (`memoryTool.ts`, `docs/tools/memory.md`); not examined. |

### 2.2 Read/edit mechanics [code]
- Read limits: `DEFAULT_MAX_LINES_TEXT_FILE = 2000`, `MAX_LINE_LENGTH_TEXT_FILE = 2000` (longer lines end with `... [truncated]`), `MAX_FILE_SIZE_MB = 20` (larger: error). Truncated result is framed: "IMPORTANT: The file content has been truncated. Status: Showing lines X-Y of N total lines. Action: ... use the 'start_line' and 'end_line' parameters ... start_line: Y+1".
- `replace` strategy chain in `edit.ts`: exact match, then "flexible" (line-by-line whitespace-insensitive, re-indents), then "regex" (tokens joined by `\s*`), each recording an `EditStrategyEvent`. On failure, an optional LLM self-correction (`FixLLMEditWithInstruction`, using the `instruction` parameter and the current file content, with a SHA-256 check that the file changed on disk) runs; **`disableLLMCorrection` defaults to true** (`config.ts`), and correction is skipped for JSON/ipynb. Without it the model gets typed errors: `EDIT_NO_OCCURRENCE_FOUND` ("Could not find an exact match for 'old_string' ... use ReadFile to inspect the target lines before retrying"), `EDIT_EXPECTED_OCCURRENCE_MISMATCH`, `EDIT_NO_CHANGE`, `ATTEMPT_TO_CREATE_EXISTING_FILE`, `FILE_NOT_FOUND`, `PATH_NOT_IN_WORKSPACE`. An empty `old_string` creates a new file.
- The `instruction` parameter exists mainly to feed the correction model, but is required even when correction is off (my inference).

### 2.3 Shell [code `shell.ts`; docs/tools/shell.md]
- Runs `bash -c` (PowerShell on Windows). Returns `Command`, `Directory`, `Stdout`, `Stderr`, `Exit Code`, `Background PIDs`.
- No per-call timeout parameter. `tools.shell.inactivityTimeout` default 300 s: the process is killed if no output arrives for that long; message "Command was automatically cancelled because it exceeded the timeout". Live output buffer capped at `LIVE_OUTPUT_MAX_BUFFER_CHARS = 100_000`. Output given to the model is subject to the global tool-output threshold (below).
- `is_background: true` returns "Command is running in background. PID: ..." with initial output; a foreground command can also be moved to the background by the user (Ctrl+B).
- Interactive: `enableInteractiveShell` (node-pty) lets the user type into it; without it, child_process, no interactivity. `GEMINI_CLI=1` is set in the subprocess env.
- `tools.core` allowlist uses prefix matching, `run_shell_command(git)`; chains split on `&&`, `||`, `;` and every part checked; blocklist checked first [docs].

### 2.4 Sandboxing and approvals
- Enable with `-s`, `GEMINI_SANDBOX=true|docker|podman|sandbox-exec|runsc|lxc`, or `tools.sandbox` [docs/cli/sandbox.md].
- macOS Seatbelt profiles via `SEATBELT_PROFILE`: `permissive-open` (default; deny default, reads everywhere, writes confined to project, network allowed), `permissive-proxied`, `restrictive-open`/`-proxied`, `strict-open`/`-proxied` (reads also restricted) [docs; the six `.sb` files exist in `packages/cli/src/utils/`]. The `.sb` header says: "deny default ... do not switch to (allow default)" [code].
- Container: Docker/Podman image `ghcr.io/google/gemini-cli`, workspace mounted at the same absolute path. Newer code also has sandbox managers for Linux (bubblewrap args builder), macOS and Windows (`packages/core/src/sandbox/*`) and denial-recovery plumbing (`sandboxDenialUtils.ts`, `evals/sandbox_recovery.eval.ts`); I did not read them in depth.
- Approval modes (policy-engine doc): `plan` (read-only), `default`, `autoEdit`, `yolo`. A persistent "allow always" granted in `default` mode applies to `default`, `autoEdit`, `yolo`; one in `plan` mode applies to all [docs/reference/policy-engine.md].
- Policy engine: TOML rules `[[rule]] toolName, commandPrefix | argsPattern (regex over stable JSON of args), decision = allow|deny|ask_user, priority, modes`. Highest priority wins. Tiers: default, user (`~/.gemini/policies/*.toml`), workspace (marked disabled), admin (`/etc/gemini-cli/policies`, `/Library/Application Support/GeminiCli/policies`, etc.). Supplemental admin policies are ignored if the standard admin dir has files [docs]. `tools.exclude` deprecated in favour of it.

### 2.5 Context [code]
- `DEFAULT_TRUNCATE_TOOL_OUTPUT_THRESHOLD = 40_000` characters, further bounded by 4 x remaining context window tokens (`getTruncateToolOutputThreshold`).
- Tool output masking service (`context/toolOutputMaskingService.ts`): protects the newest 50k tokens of tool output, then masks older outputs once more than 30k prunable tokens exist (`<tool_output_masked>` indicator; masked content stored under a `tool-outputs` dir); some high-signal tools exempt.
- Chat compression: default trigger at 0.5 of the context window, preserving the latest 30% of history (`DEFAULT_COMPRESSION_TOKEN_THRESHOLD = 0.5`, `COMPRESSION_PRESERVE_THRESHOLD = 0.3`).
- Tool definitions are swapped per model family (`default-legacy.ts` vs `gemini-3.ts`), echoing Cursor's per-model harness.

---

## 3. Sourcegraph / Amp

Sources: ampcode.com docs (raw Markdown at `https://ampcode.com/docs/markdown/<page>`, index at https://ampcode.com/llms.txt) [docs]; news posts [docs]; third-party summaries [3rd]. Amp is closed source. The tool schemas are not published; docs say "You can see Amp's builtin tools by running `amp tools list`" (https://ampcode.com/docs/markdown/tools). I could not run it. Sourcegraph/Amp pages move quickly: the older "manual" content (amp.permissions with allow/reject/ask/delegate) described in https://ampcode.com/news/tool-level-permissions (Aug 2025) has been **replaced** in current docs by plugins.

### 3.1 Tool inventory
- Documented first-party: **Task** (subagent; same model and reasoning effort as the thread, own context window, read-only skills for search, researching another repo, reviewing, planning; can also edit and run commands; subagents cannot talk to each other and the parent gets only the final summary), **Read Thread**, **Painter** (image generation) [docs: models-and-subagents, tools].
- **oracle** (read-only reviewer, never edits), **librarian** (clones outside repos into `/tmp`), **finder** (searches workspace, returns files and line ranges) are by default roles of Task and can be installed as plugins with their own `MODEL` setting [docs: models-and-subagents]. The original oracle post (Jul 2025): read-only subagent on o3, kept out of the default system prompt for cost and latency, so the user must ask for it [docs: https://ampcode.com/news/oracle].
- Edit and file tools: not documented. Third-party prompt dumps list `Read`, `edit_file`, `create_file`, `Bash`, `Grep`, `glob`, `web_search`, `read_web_page`, `codebase_search_agent`, `undo_edit`, `todo_write` [3rd: https://www.mintlify.com/x1xhlol/system-prompts-and-models-of-ai-tools/reference/tool-comparison, partly confirmed by search, `undo_edit` and `Bash` unconfirmed]. Do not treat their parameters as fact. MCP tools are loaded lazily ("Efficient MCP Tool Loading", Jan 2026) [docs: news index].

### 3.2 Permissions and sandboxing
- Current docs: "By default, Amp does not ask for approval before running tools" and recommend "a custom policy plugin, or using an isolated development environment" for untrusted repos [docs: tools].
- Plugin API [docs: https://ampcode.com/docs/markdown/customize/plugins]: `amp.on('tool.call', ...)` fires before each tool and returns `allow`, `reject-and-continue` (with a message the agent sees), `modify` (change input) or `synthesize` (supply a result without running). `tool.result` can observe or replace the result. `amp.ai.ask/decide` can classify a command (the example plugin allows a regex list of safe git commands and asks an LLM about the rest). Plugins layer: project, system, personal, workspace.
- Older rule model (Aug 2025): `amp.permissions` entries `{tool, matches, action: allow|reject|ask|delegate, to}` with `*` globs, built-in defaults when nothing matches [docs: tool-level-permissions]; `amp.mcpPermissions` allow/reject by url or command still documented in settings. `amp.tools.disable` takes globs and `builtin:` prefix.
- No built-in OS sandbox found; isolation is offered via "orbs" (hosted environments) [docs index]; not examined.

### 3.3 Published philosophy
- Modes are fixed per thread ("The Dial": low, medium, high, ultra); a mode fixes the model, system prompt and **tool definitions**; changing mid-thread would "invalidate the prompt cache" and models get confused continuing another model's conversation [docs: https://ampcode.com/docs/markdown/the-dial].
- Handoff replaces compaction (Oct 2025): compaction "is lossy" and "encourages long, meandering threads, in which you just compact once you run out of context window, stacking summary on top of summary"; Handoff extracts what a stated goal needs into a new thread, shown as an editable draft [docs: https://ampcode.com/news/handoff].
- "200k Tokens Is Plenty" (Dec 2025): team prefers short threads even with bigger windows (teaser only; full essay not fetched) [docs: https://ampcode.com/news/200k-tokens-is-plenty]. Thorsten Ball's May 2025 note (marked archived): quality degrades beyond about 100k tokens, no checkpoints or apply/reject, git is the safety net, start new threads often [docs: https://ampcode.com/how-i-use-amp].
- I did not find an Amp post on "not using a repo map"; a search turned up none. Their search design is a search subagent (faster models: "50% Faster Search Agent", "Gemini 3 Flash in the Search Subagent") rather than an index, per news titles only; details not read.

---

## 4. Cursor (agent and CLI)

Sources: cursor.com docs and blog [docs]; known-vulnerability reports [3rd]. Closed source; tool schemas are not officially published.

### 4.1 Tool inventory
- Docs (https://cursor.com/docs/agent/overview, tools section): search files and folders (by name, directory structure, exact keywords and patterns), web search, fetch rules, read files (also images), edit files ("suggest edits and apply them automatically"), run shell commands, browser control, image generation, ask questions, checkpoints (local, separate from git). "There is no limit on the number of tool calls Agent can make."
- Names visible in Cursor's own posts: `read_file`, `rg`-like search naming, `read_lints` [docs: https://cursor.com/blog/codex-model-harness]. Full lists (`codebase_search`, `grep_search`, `file_search`, `list_dir`, `edit_file`, `search_replace`, `run_terminal_cmd`, `delete_file`, `web_search`) come from leaked prompts [3rd; not verified].
- Search: current docs describe **Instant Grep** (a custom local index outperforming ripgrep; full regex; "Cursor does not upload file paths or code to build a search index, and it does not store embeddings of your codebase for search") and an **Explore subagent** (own context, faster model, parallel searches, returns findings only) [docs: https://cursor.com/docs/context/semantic-search]. The Nov 2025 post still describes semantic search with a custom embedding model [docs: https://cursor.com/blog/semsearch]. The two statements together suggest semantic search was changed or removed since; I could not confirm which.
- Semantic search results (Nov 2025 blog): 12.5% average higher accuracy on Cursor Context Bench (6.5% to 23.5% by model); online A/B: +0.3% code retention overall, +2.6% on repos of 1000+ files; +2.2% dissatisfied follow-ups without it. Embedding model trained on agent traces: an LLM ranks what content would have helped at each step, and similarity is trained to match. "Our agent makes heavy use of grep as well as semantic search, and the combination ... leads to the best outcomes."

### 4.2 Edit mechanics
- Cursor's 2024 "fast apply" post: the planning model sketches the change; a **separate trained apply model rewrites the whole file** (speculative edits, about 1000 tokens/s on a 70b model). They chose full rewrite over diffs because models "struggle with diff-formatted edits": fewer tokens to think in, diffs are out of distribution, models are "notoriously bad at counting line numbers"; most models fail to produce accurate diffs "with the exception of Claude Opus"; their own diff variant used search/replace blocks without line numbers [docs: https://cursor.com/blog/instant-apply]. This is a 2024 design; the current agent edit tool is not documented.
- Read-before-write rules, replacement counts and failure messages: not published.
- Cursor's Codex-harness post: made tool names closer to shell equivalents, and added "If a tool exists for an action, prefer to use the tool instead of shell commands (e.g. read_file over `cat`)"; Codex needed literal instructions to call `read_lints` ("After substantive edits, use the read_lints tool ..."); dropping reasoning traces cost GPT-5-Codex 30% on Cursor Bench; a "preserve tokens" instruction made the model refuse large tasks ("I'm not supposed to waste tokens") [docs: codex-model-harness].

### 4.3 Terminal, sandbox, approvals
- Default: terminal commands need approval; reading and searching do not; workspace file edits do not, except configuration files; `.cursorignore` blocks agent access; network requests limited to GitHub, direct link retrieval and web-search providers [docs: https://cursor.com/docs/agent/security]. The security page calls run modes (allowlist through an "Auto-review" classifier) "best-effort guardrails rather than a hard security boundary".
- Sandbox (Feb 2026 post): uniform API; macOS Seatbelt generated at runtime from workspace/admin settings and `.cursorignore`, denying writes to `.vscode`, most of `.cursor`, `*.code-workspace`, `.cursorignore`, `.git/config`, `.git/hooks`; Linux Landlock + seccomp with an overlay filesystem to hide ignored files; Windows via WSL2. Agents with the sandbox "stop 40% less often". The harness change that mattered: shell tool descriptions explain the sandbox state, and **tool results state which sandbox constraint caused a failure and recommend escalation**, because agents otherwise "repeatedly retry the same terminal command without changing permissions" [docs: https://cursor.com/blog/agent-sandboxing]. Cursor Bench was used to evaluate it.
- CLI permissions (`~/.cursor/cli-config.json` or `<project>/.cursor/cli.json`): `Shell(commandBase)` (first token, optional `cmd:args` globs), `Read(glob)`, `Write(glob)`, `WebFetch(domain)`, `Mcp(server:tool)`; deny beats allow [docs: https://cursor.com/docs/cli/reference/permissions]. Note matching on the first token is exactly the shape that has been bypassed.
- Known weaknesses [3rd, widely reported]: CVE-2025-54131 (allowlist bypass with backtick or `$()` substitution, fixed in 1.3); the earlier denylist was dropped after bypasses via Base64, shell scripts and quoting (The Hacker News, 2025-08); CVE-2025-62354 (HiddenLayer, disclosed 2025-11-26, "Follow Allowlist" autorun logic bypass; vendor reportedly called the allowlist best-effort). Sources: https://www.sentinelone.com/vulnerability-database/cve-2025-54131/, https://hiddenlayer.com/sai_security_advisor/2025-11-cursor/, https://thehackernews.com/2025/08/cursor-ai-code-editor-fixed-flaw.html. I did not verify the CVSS scores (sources disagree).

### 4.4 Context [docs: https://cursor.com/blog/dynamic-context-discovery]
- Long shell/MCP output is **written to a file** and the agent reads it with `tail`/grep, instead of truncating (which "can lead to data loss"); result: fewer unnecessary summarizations.
- Chat history is kept as a file the agent can search after summarization.
- MCP tool descriptions synced to a folder per server so the agent loads only what it needs: 46.9% fewer total tokens in runs that called an MCP tool.
- Terminal sessions synced to files. Stated principle: "files have been a simple and powerful primitive."
- Explore subagent keeps broad-search output out of the main context.

---

## 5. Lessons for a runtime offering a coding toolset

1. **Give the model both a patch-style and an exact-replace path, or pick by model family; do not hard-wire one.** Codex ships only freeform `apply_patch` because its models are trained on that grammar ("extensively trained", reference implementation used in training: OpenAI cookbook). Gemini ships exact `replace`; Cursor found general models fail at diffs and line numbers. Anthropic-style models do well on exact-string edits. Evidence: sections 1.2, 2.2, 4.2.
2. **Make edits exact by default and fail loudly with the next step.** Single occurrence required unless `allow_multiple`; require 3 lines of context; error text names the cause and the remedy ("could not find an exact match ... use ReadFile to inspect lines X before retrying"; OpenAI: "a clear `output` message to help the model recover"). A fuzzy match ladder (exact, trailing-whitespace, trim; Gemini adds whitespace-insensitive and regex) is cheap and safe if the match must still be unique. Gemini's LLM-assisted correction ships **off** by default and Codex has none: skip it.
3. **Paginate reads and tell the model how to continue.** Gemini: 2000 lines, 2000 chars per line, 20 MB; the truncation notice states the range shown, the total and the exact next `start_line`. Codex avoids a read tool entirely, which costs it tool-level control over output size; if the runtime has a read tool, it can enforce this centrally.
4. **Prefer yield-and-poll sessions to a single blocking command with a kill timeout.** Codex's `exec_command` returns after `yield_time_ms` with a session id and the model uses `write_stdin` to poll (caps: 30 s yield, 300 s poll, 64 processes, 1 MiB buffer). Gemini kills on 5 minutes of inactivity instead and has `is_background`. For Arbor, where nothing runs between steps, this maps naturally to one step per yield window (inference).
5. **Cap and shape every tool result, with the truncation visible.** Codex: 10k tokens default per exec call, middle-truncated with a header carrying the original token count and line total. Gemini: 40k chars and a 100-match grep cap; old outputs masked after about 80k tokens of tool output. Cursor: spill to a file and let the agent `tail`/grep it rather than losing data. A runtime with an artifact store can do the spill natively.
6. **Sandbox first, approvals second, and tell the model which wall it hit.** Cursor measured 40% fewer stops with a sandbox and found that agents retry the same denied command unless the result names the violated constraint and suggests escalation; Codex's flow returns the denial to the model, which re-requests with `sandbox_permissions: require_escalated` and a human-readable justification. Keep sandbox state in the tool description (Cursor) or system prompt (Codex).
7. **Protect the agent's own control files even inside the writable root.** Codex keeps `.git`, `.codex`, `.agents`, `.aws` read-only recursively and blocks creating them; Cursor denies `.git/config`, `.git/hooks`, `.cursor/*`, `.vscode`, `*.code-workspace`. `.git/hooks` is the reason both give. An Arbor coding toolset should do the same for the app's own definition and settings files (inference).
8. **Do not trust string matching on commands as a security boundary.** Cursor: allowlist and denylist bypassed by `$()`, backticks, Base64, quoting; vendor now says "best-effort guardrails". Codex's design response is to split only simple chains and refuse to rule-match anything with redirection, substitution, env vars or globs (treat the whole script as one opaque command that falls to a prompt); Gemini splits on `&&`/`||`/`;` and checks every part. Use allow rules to skip prompts, never to grant safety; enforce with the sandbox and network-off default.
9. **Network off by default for commands, opt-in per environment.** Codex and Cursor both default to no network for sandboxed commands (Codex proxies with domain deny-wins rules; Cursor's own tools reach only GitHub, direct links, search providers). Gemini's default Seatbelt profile allows network: the weaker choice.
10. **Few, shell-shaped tools with explicit "prefer the tool" guidance.** Cursor renamed tools close to their shell equivalents and told models to prefer `read_file` over `cat`, because Codex otherwise falls back to Python scripts for edits. Codex's own prompt bans Python for reading files and tells the model to prefer `rg`. Whatever the set, state in the prompt which tool replaces which shell habit, and say when to call secondary tools such as lint (Codex needed literal instructions).
11. **Per-model tool definitions are normal.** Gemini has `default-legacy` vs `gemini-3` sets; Cursor tunes instructions and tools per frontier model; Amp fixes the tool set per mode and refuses mid-thread switches because the cache would be invalidated. Make the toolset a versioned, per-model-family declaration, and pin it for the life of a conversation.
12. **Subagents are for search and review, kept read-only, and return summaries.** Amp (Task, oracle, librarian, finder) and Cursor (Explore on a faster model) isolate broad-search context and return only findings; the oracle is explicit and read-only. Amp prefers handoff or short threads to compaction because compaction is "lossy", and Cursor keeps the history as a searchable file after summarization. Arbor's session trees already model this; a coding toolset should expose a read-only search child rather than a bigger search tool.

## Gaps and caveats
- Codex cloud agent tool specifics and OpenAI's "Unrolling the Codex agent loop" post were not retrievable (403).
- Amp's built-in tool parameters, limits and edit semantics are undocumented; only the plugin permission model and subagent docs were read directly. Amp's "no repo map" claim was not found.
- Cursor's current agent edit tool, read limits and shell limits are undocumented; its semantic search status is contradictory between the Nov 2025 blog and current docs.
- Gemini's Linux/Windows sandbox managers and its summarizer for shell output (`distillation` config) were seen in the tree but not read.
- Codex's repo layout shifts often; the numbers above are from the default branch on 2026-11-09 and could change.
