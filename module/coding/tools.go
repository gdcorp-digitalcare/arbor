package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
)

// The agent's side (docs/2026-11-09-design-coding-tools.md §1 "A tool is a message to
// the workspace"): an agent whose definition lists the workspace among its
// subagents gets one typed tool per operation, ws_<op>, each with a
// workspace argument (the child's name; default the one open). A call
// stages a send of the operation to the workspace carrying the call's id
// and the agent (never a completion token: the message lands on the
// workspace's ledger, where a reader would see it), and holds itself
// (Pending, correlated by the workspace actor's id): the step commits the
// held call and the send together. The workspace's turn performs the
// operation and answers the call through the module, which answers only
// for the workspace the call names as its correlation, as the coding
// service; the agent's loop resumes it with the answer. The model composes
// no message.

// ToolPrefix is the tools' prefix: the artifacts module owns read and
// search.
const ToolPrefix = "ws_"

// OpTimeout is how long a held operation waits for the workspace's answer.
const OpTimeout = 10 * time.Minute

// Actors is the kernel's read of a session's actors: the agent's tools find
// its workspaces among them.
type Actors interface {
	ListAgents(ctx context.Context, session string) ([]domain.Agent, error)
}

// CallKey is the field of an operation message that carries the asking
// call: {id, agent}.
const CallKey = "call"

// listsWorkspace says the agent's definition lists the workspace among its
// subagents (domain.SubagentsConfig).
func listsWorkspace(mods map[string]json.RawMessage) bool {
	raw, ok := mods[domain.ModuleSubagents]
	if !ok {
		return false
	}
	var cfg domain.SubagentsConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	for _, t := range cfg.Templates {
		if t.Template == Definition {
			return true
		}
	}
	return false
}

// toolSpec is one operation's tool as the model sees it.
type toolSpec struct {
	op string
	// tool is a browser tool's name (op browser): the tool is
	// ws_browser_<tool>, its message {tool, ...}.
	tool        string
	description string
	params      map[string]any
	required    []string
	readOnly    bool
}

func prop(typ, desc string) map[string]any { return map[string]any{"type": typ, "description": desc} }

var workspaceParam = prop("string", "the workspace's name (the name you spawned it with); omit it when one workspace is open")

func toolSpecs() []toolSpec {
	return []toolSpec{
		{op: engine.OpRead, readOnly: true, description: "Read a file of the workspace as numbered lines (`N: text`), in place of cat, head, tail or sed -n. " +
			"At most 2000 lines or 50 KiB per call from offset (1-based); a longer file ends with a notice giving the next offset. " +
			"A directory lists its entries. A missing path answers the nearest paths. Binary and very large files are refused. " +
			"Reading a file is what lets you write or edit it.",
			params: map[string]any{"path": prop("string", "the file's path, relative to the workspace's root"),
				"offset": prop("integer", "the first line to show, 1-based (default 1)"), "limit": prop("integer", "how many lines (default 2000)")},
			required: []string{"path"}},
		{op: engine.OpWrite, description: "Create a file (with its parent directories) or overwrite one, in place of echo or cat with a redirect. " +
			"Overwriting a file you have not read (or that changed since you read it) is refused: read it first. " +
			"Give the whole content: a placeholder such as `...` or `// rest unchanged` is refused. Prefer ws_edit to change part of a file.",
			params:   map[string]any{"path": prop("string", "the file's path, relative to the workspace's root"), "content": prop("string", "the file's whole new content")},
			required: []string{"path", "content"}},
		{op: engine.OpEdit, description: "Replace an exact string in a file, in place of sed -i: the primary way to change code. " +
			"old_string must occur exactly once (include enough surrounding lines to make it unique) or set replace_all. " +
			"Whitespace at line ends and typographic quotes are forgiven, nothing else. A miss answers the closest lines of the file; " +
			"several matches answer their line numbers. The result shows the edited region. Read the file first. " +
			"To make several changes to one file, give edits instead of old_string and new_string: each is found in the file as you read it " +
			"(their order does not matter), each that matches is applied, and the result says which did not and why (no_match, ambiguous, " +
			"or overlap: two edits touching the same text are both refused); the file is written once.",
			params: map[string]any{"path": prop("string", "the file's path, relative to the workspace's root"),
				"old_string": prop("string", "the exact text to replace, as it is in the file"), "new_string": prop("string", "the text to put in its place"),
				"replace_all": prop("boolean", "replace every occurrence (default false)"),
				"edits": map[string]any{"type": "array", "description": "several replacements in this file, instead of old_string and new_string",
					"items": map[string]any{"type": "object", "properties": map[string]any{
						"old_string": prop("string", "the exact text to replace"), "new_string": prop("string", "the text to put in its place"),
						"replace_all": prop("boolean", "replace every occurrence (default false)")},
						"required": []string{"old_string", "new_string"}}}},
			required: []string{"path"}},
		{op: engine.OpPatch, description: "Edit files with a patch: the way to change code here. The patch is plain text in this grammar (no JSON inside it, no line numbers):\n" +
			"*** Begin Patch\n" +
			"*** Add File: <path>        then the new file's lines, each starting with +\n" +
			"*** Delete File: <path>\n" +
			"*** Update File: <path>     optionally followed by *** Move to: <new path>\n" +
			"@@ <a line above the change, e.g. the function's signature>   (or a bare @@)\n" +
			" <context line, unchanged>\n-<line removed>\n+<line added>\n" +
			"*** End of File             (after a chunk that must match at the end of the file)\n" +
			"*** End Patch\n" +
			"Give three lines of context above and below each change, and an @@ line when that context is not unique in the file. " +
			"Paths are relative to the workspace's root. One patch may change several files, each named by one hunk, and it applies whole or not at all: " +
			"every hunk is checked against the files first, and on any refusal nothing is changed. The result lists each file A (added), M (updated), D (deleted) " +
			"or R (moved); do not re-read files after a successful patch. A refusal says why and what to do: " +
			"req.invalid.patch is the grammar, or one file named by two hunks (give each file one hunk); " +
			"req.invalid.patch_verification is a hunk that did not match (the error shows the closest lines: fix the hunk and send it again), " +
			"or a patch that looks applied already (ws_read the files; if they hold what you wanted, send no patch); " +
			"conflict.exists is an Add File or a Move to onto a path that exists (choose another path, or delete it in its own patch first); " +
			"conflict.stale_read is a file something else wrote since the patch was checked (ws_read it, then patch it again).",
			params:   map[string]any{"patch": prop("string", "the whole patch, from *** Begin Patch to *** End Patch")},
			required: []string{"patch"}},
		{op: engine.OpList, readOnly: true, description: "List the workspace's files as a tree with sizes, in place of ls or find, ignored files left out. " +
			"From the root or path, depth levels deep (default 2), at most 500 entries.",
			params: map[string]any{"path": prop("string", "the directory to list (default the root)"), "depth": prop("integer", "how many levels (default 2)")}},
		{op: engine.OpOutline, readOnly: true, description: "The definitions of a file or a directory with their line numbers (functions, methods, types, classes, exported names), " +
			"to choose what to read instead of reading whole files: Go is parsed exactly; TypeScript, JavaScript, Python and Rust are scanned by their declarations; " +
			"other files show their top-level func, class, def and type lines. A directory covers its code files, ignored ones left out, at most 500 definitions: narrow it with path. " +
			"Then ws_read the file at the line you need with offset.",
			params: map[string]any{"path": prop("string", "a file or a directory, relative to the workspace's root (default the root)")}},
		{op: engine.OpGlob, readOnly: true, description: "Find files by name pattern, in place of find -name: `**` spans directories, `{a,b}` alternatives; " +
			"a pattern without `/` matches at any depth. Newest first, at most 100 (limit up to 500), ignored files left out.",
			params: map[string]any{"pattern": prop("string", "the glob, e.g. **/*_test.go or src/{a,b}/*.ts"), "path": prop("string", "the directory to search (default the root)"),
				"limit": prop("integer", "at most this many (default 100, at most 500)")},
			required: []string{"pattern"}},
		{op: engine.OpGrep, readOnly: true, description: "Search file contents with a regular expression (RE2 syntax, as Go's regexp: no lookarounds or backreferences), " +
			"in place of grep or rg; ignored files left out. mode files (default) lists the files with their counts, content shows `path:line: text`, " +
			"count the counts. At most 100 items per call; page with offset, narrow with path or include.",
			params: map[string]any{"pattern": prop("string", "the regular expression"), "path": prop("string", "the directory or file to search (default the root)"),
				"include": prop("string", "only files matching this glob, e.g. *.go"), "mode": map[string]any{"type": "string", "enum": []string{"files", "content", "count"}, "description": "what to show (default files)"},
				"limit": prop("integer", "at most this many items (default 100)"), "offset": prop("integer", "skip this many items (paging)")},
			required: []string{"pattern"}},
		{op: engine.OpShell, description: "Run one command with bash -c in the workspace, inside its OS sandbox: tests, builds, installs, scripts. " +
			"The shell is stateless: a cd or an export means nothing to the next call (give cwd instead), and nothing is interactive: " +
			"no prompt, no TTY, no pager (PAGER=cat, CI=1), so pass the non-interactive flags (--yes, -y, --no-input, git --no-pager, npm ci, apt-get -y). " +
			"stdout and stderr come back merged with the exit code, at most about 30,000 characters as the head and the tail; the whole output is stored " +
			"and its handle given, to read with ws_read path=\"artifact:<handle>\". timeout is in seconds (default 120, at most 600); a command that outruns it " +
			"keeps running as a background process you can wait on with ws_process. background: true starts a long-running process (a dev server, a watcher) " +
			"and answers at once with its id and its first output: wait for it with ws_process until listening. The network is reached only through the " +
			"workspace's proxy, to the hosts the environment allows (plain ssh and most database drivers do not connect). A server another command " +
			"of this workspace started is reached at http://127.0.0.1:<port>/, and a port one running command holds is taken: a second bind of it fails with \"address in use\". Writes outside the workspace, " +
			"to .git and to the protected files are refused, so git in the shell only reads (status, log, diff, show): a git commit or " +
			"git switch there fails on a lock file with \"Operation not permitted\". A protected or hidden path (.github/workflows, .husky, .npmrc and the like, or one the owner hides from reading) a command creates where the workspace has none (on Linux, and with no sandbox, a command can) is never committed or pushed: ws_commit of everything and ws_checkout refuse while it is in the tree, and it stays until a person removes it. " +
			"To read another repository, run cd \"$TMPDIR\" && git clone <url> <name>, never inside the workspace. Commit with ws_commit, move with ws_checkout, push with ws_push. Prefer ws_read, ws_grep, ws_glob and ws_edit to cat, grep, find and sed.",
			params: map[string]any{"command": prop("string", "the command line, run with bash -c"),
				"cwd":        prop("string", "the directory to run in, relative to the workspace's root (default the root)"),
				"timeout":    prop("number", "seconds before the command is stopped (default 120, at most 600)"),
				"background": prop("boolean", "start it as a background process and answer at once (default false)")},
			required: []string{"command"}},
		{op: engine.OpProcess, description: "The workspace's background processes (started with ws_shell background: true, or a command that outran its timeout). " +
			"action list shows each (id, state, the ports it listens on); output reads one's output (the last 100 lines, or page with offset and limit); " +
			"kill ends one and everything it started; wait holds until the condition: until exit (answers the exit code), until listening " +
			"(answers the loopback port it bound: a dev server is ready, open http://localhost:<port>), or until output with pattern (answers the first line matching " +
			"the regular expression). A wait answers a timeout result after timeout seconds (default 120, at most 600), never an error: then read the output, wait again or kill it.",
			params: map[string]any{"action": map[string]any{"type": "string", "enum": []string{engine.ActionList, engine.ActionOutput, engine.ActionKill, engine.ActionWait}, "description": "what to do"},
				"id":      prop("string", "the process's id (p1, from list); every action but list"),
				"until":   map[string]any{"type": "string", "enum": []string{engine.UntilExit, engine.UntilListen, engine.UntilOutput}, "description": "wait: the condition"},
				"pattern": prop("string", "wait until output: a regular expression (RE2) a line must match"),
				"timeout": prop("number", "wait: seconds before it answers with a timeout (default 120, at most 600)"),
				"offset":  prop("integer", "output: the first line to show, 1-based (default: the last lines)"),
				"limit":   prop("integer", "output: how many lines (default 100)")},
			required: []string{"action"}},
		{op: engine.OpStatus, readOnly: true, description: "The workspace's git status: its branch, its head and the changed files.", params: map[string]any{}},
		{op: engine.OpDiff, readOnly: true, description: "The workspace's changes as a unified diff: the tree against the head, against a ref, or between two refs (`a..b`), " +
			"for one path or the whole tree. Capped at 64 KiB: narrow it with path.",
			params: map[string]any{"ref": prop("string", "a commit, or a..b (default: the tree against the head)"), "path": prop("string", "only this path: a path, not a pattern")}},
		{op: engine.OpLog, readOnly: true, description: "The newest commits of the workspace's branch.", params: map[string]any{"limit": prop("integer", "how many (default 20)")}},
		{op: engine.OpCommit, description: "Commit the workspace's changes on its branch with a message saying what changed and why: the work is commits, " +
			"and a commit is how you can come back to a point. Stages the paths you name, or everything; a protected or hidden path (.github/workflows, .husky, .npmrc and the like, or one the owner hides from reading) in the tree is never committed: a commit of everything is refused (naming a protected path, never a hidden one), and the paths you name are committed without it.",
			params:   map[string]any{"message": prop("string", "the commit message"), "paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "only these paths, each a path and not a pattern (default everything)"}},
			required: []string{"message"}},
		{op: engine.OpCheckout, description: "Restore the workspace's tree to a commit of its branch (or a checkpoint, or a tag): a dirty tree is committed as a checkpoint first, and the commits the branch moves off are kept. " +
			"A tree holding a protected or hidden path (.github/workflows, .husky, .npmrc and the like, or one the owner hides from reading) is never committed, so the checkout is refused (naming a protected path, never a hidden one): a person removes it. " +
			"Read the files again after it.",
			params: map[string]any{"ref": prop("string", "the commit, checkpoint or tag")}, required: []string{"ref"}},
		{op: engine.OpPush, description: "Push the workspace's branch to its repository, for a person to review: the delivery. A person approves the session's first push; it is sent only if the branch is still at the commit the person was shown, otherwise it is refused and you call ws_push again. A push that carries a change to a protected or hidden path (.github/workflows, .husky, .npmrc and the like, or one the owner hides from reading) is refused, naming the protected paths.", params: map[string]any{}},
	}
}

// browserOn says the agent's workspaces may run a browser: the node has a
// runtime and the environment turns coding.browser on.
func (m *Module) browserOn(a module.ActorScope) bool {
	if m.d.Browser == nil {
		return false
	}
	set, err := m.config(context.Background(), a.Session.App, a.Definition)
	return err == nil && set.Browser == "on"
}

// gptFamily is a model id Codex's patch grammar is trained into: a GPT,
// an o-series or a codex model, with or without a gateway's vendor prefix.
var gptFamily = regexp.MustCompile(`(?i)(^|[/:])(gpt-|o[1-9]([-.]|$)|codex)`)

// patchOn says the agent is offered ws_patch in place of ws_edit and
// ws_write: coding.tool.patch.enabled as the environment and the agent's
// override set it, else its model's family (OpenAI's responses or chat API
// with a GPT model id; docs/2026-11-09-design-coding-tools.md §2.10).
func (m *Module) patchOn(a module.ActorScope) bool {
	ctx := context.Background()
	if set, err := m.config(ctx, a.Session.App, a.Definition); err == nil {
		if on := set.PatchEnabled(); on != nil {
			return *on
		}
	}
	if m.d.Model == nil {
		return false
	}
	cfg, ok, err := m.d.Model(ctx, a.Session, a.Definition)
	if err != nil || !ok {
		return false
	}
	return (cfg.API == "responses" || cfg.API == "chat") && gptFamily.MatchString(cfg.Model)
}

// hostedNote is what a tool's description adds on a node that may place a
// workspace on a host (docs/2026-12-15-design-remote-workspaces.md §3): what
// the host's daemon bounds or refuses that this node's own engines do not.
var hostedNote = map[string]string{
	engine.OpRead: " On a workspace on a host a binary file and an image are refused, not shown (look at one with a command through ws_shell: file, xxd, head -c).",
	engine.OpWrite: " On a workspace on a host one call carries at most 64 KiB of text (a larger file is refused): make a large file in parts with ws_edit, " +
		"or build it with a command through ws_shell.",
	engine.OpPatch: " On a workspace on a host one patch carries at most 64 KiB of text.",
}

// tools are the agent's ws_ tools.
func (m *Module) tools(a module.ActorScope) []module.Tool {
	var out []module.Tool
	var specs []toolSpec
	patch := m.patchOn(a)
	for _, s := range toolSpecs() {
		switch {
		case s.op == engine.OpPatch && !patch, (s.op == engine.OpEdit || s.op == engine.OpWrite) && patch:
			continue
		}
		specs = append(specs, s)
	}
	if m.browserOn(a) {
		for _, b := range browserTools() {
			specs = append(specs, toolSpec{op: OpBrowser, tool: b.name, description: b.description, params: b.params, required: b.required, readOnly: b.readOnly})
		}
	}
	for _, s := range specs {
		s := s
		if len(m.d.Provisioners) > 0 {
			// this node may place a workspace on a host: what differs there is said where the agent reads the tool
			s.description += hostedNote[s.op]
		}
		props := map[string]any{"workspace": workspaceParam}
		for k, v := range s.params {
			props[k] = v
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(s.required) > 0 {
			schema["required"] = s.required
		}
		name := ToolPrefix + s.op
		if s.tool != "" {
			name = BrowserToolPrefix + s.tool
		}
		out = append(out, module.Tool{
			Name: name, Description: s.description, Parameters: mustJSON(schema),
			// a push reaches the outside world (a remote): destructive, so a
			// live fork refuses it unless an intercept row names it
			Annotations: domain.ToolAnnotations{ReadOnly: s.readOnly, Idempotent: s.readOnly, Destructive: s.op == engine.OpPush},
			// a workspace's effects are outside the session: a fork answers
			// from the origin's record, never sends to a fresh workspace
			Recorded: true,
			Call: func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				if s.tool != "" {
					args = withTool(args, s.tool)
				}
				return m.callTool(ctx, a, s.op, call, args)
			},
		})
	}
	return out
}

// callTool stages the operation's send to the named workspace and holds
// the call until the workspace answers.
func (m *Module) callTool(ctx context.Context, a module.ActorScope, op string, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	if call.Handle == nil {
		return nil, domain.Internal("coding: a workspace tool runs in the agent's loop", nil)
	}
	sc, ok := call.Handle.(domain.SendingCall)
	if !ok {
		return nil, domain.Internal("coding: this call cannot send to the workspace", nil)
	}
	var body map[string]json.RawMessage
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &body); err != nil {
			return nil, fmt.Errorf("the arguments are an object: %w", err)
		}
	}
	if body == nil {
		body = map[string]json.RawMessage{}
	}
	var name string
	if raw, ok := body["workspace"]; ok {
		_ = json.Unmarshal(raw, &name)
		delete(body, "workspace")
	}
	delete(body, CallKey)
	ws, err := m.findWorkspace(ctx, call.Session.ID, call.Actor, name)
	if err != nil {
		return nil, err
	}
	if err := m.approval(ctx, call, ws, op, body); err != nil {
		if _, held := domain.AsHold(err); held {
			// a call held for a person's approval is in flight until it times out
			if len(m.d.Provisioners) > 0 { // a node with none has no workspace on a host: nothing is read
				if row, rerr := m.rowOf(ctx, ws.ID); rerr == nil {
					m.busyFor(ctx, row, OpTimeout)
				}
			}
		}
		return nil, err
	}
	body[CallKey] = mustJSON(host.AskingCall{ID: call.CallID, Agent: call.Actor})
	sc.StageSend(domain.Send{To: domain.ActorAddress(ws.ID), Type: op, Body: mustJSON(body)})
	// the correlation names the workspace asked: only it may answer
	return nil, call.Handle.Pending(ws.ID, OpTimeout)
}

// findWorkspace is the agent's workspace child of that name, or its one
// open workspace when name is "".
func (m *Module) findWorkspace(ctx context.Context, session, agent, name string) (domain.Agent, error) {
	if m.d.Actors == nil {
		return domain.Agent{}, domain.Internal("coding: this node lists no actors for the workspace tools", nil)
	}
	all, err := m.d.Actors.ListAgents(ctx, session)
	if err != nil {
		return domain.Agent{}, err
	}
	var open []domain.Agent
	for _, x := range all {
		if x.ParentID != agent || x.Status == domain.AgentClosed {
			continue
		}
		if _, def, _, _ := domain.ParseDefinitionURN(x.DefinitionURN); def != Definition {
			continue
		}
		open = append(open, x)
	}
	if name != "" {
		for _, x := range open {
			if x.Name == name || x.ID == name {
				return x, nil
			}
		}
	}
	names := make([]string, 0, len(open))
	for _, x := range open {
		names = append(names, x.Name)
	}
	sort.Strings(names)
	switch {
	case name != "":
		return domain.Agent{}, fmt.Errorf("no open workspace is named %q; open ones: %s", name, listOrNone(names))
	case len(open) == 1:
		return open[0], nil
	case len(open) == 0:
		return domain.Agent{}, fmt.Errorf("no workspace is open: spawn one first with template %s and the repository's alias as its task (or local for the local clone), and a name", Definition)
	}
	return domain.Agent{}, fmt.Errorf("several workspaces are open (%s): name one in the workspace argument", strings.Join(names, ", "))
}

func listOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

// context is the agent's window text: the repositories it may open.
func (m *Module) context(ctx context.Context, a module.ActorScope) (string, error) {
	set, err := m.config(ctx, a.Session.App, a.Definition)
	if err != nil {
		return "", err
	}
	var aliases []string
	for n, r := range set.Repos {
		if r.URL != "" {
			aliases = append(aliases, n)
		}
	}
	sort.Strings(aliases)
	var b strings.Builder
	b.WriteString("Workspaces: to work on a repository's files, spawn a workspace (template " + Definition + ", the repository's alias as its task, " +
		"a short name), then use the ws_ tools on it by that name. The work is commits on the workspace's own branch; ws_push delivers the branch.")
	if len(aliases) > 0 {
		b.WriteString("\nRepositories: " + strings.Join(aliases, ", ") + ".")
	}
	if set.LocalPath() != "" {
		b.WriteString("\nThe local clone: spawn with the task local.")
	}
	return b.String(), nil
}

// approvePatterns are the coding.approve patterns the workspace actor runs
// under: its row's policy, which the open wrote. An agent's first call can
// reach the workspace before the row exists (not_found); the patterns are
// then the settings' as the open would write them (config, resolved for the
// workspace's owner). Any other failure of the read is the call's: the
// patterns are never guessed at.
func (m *Module) approvePatterns(ctx context.Context, session module.SessionRef, actor string) ([]string, error) {
	w, err := m.rowOf(ctx, actor)
	if err == nil {
		return PolicyOf(w).Approve, nil
	}
	if !domain.HasCode(err, "not_found") {
		return nil, err
	}
	owner, err := m.ownerOf(ctx, session.ID, actor)
	if err != nil {
		return nil, err
	}
	set, err := m.config(ctx, session.App, owner)
	if err != nil {
		return nil, err
	}
	return set.Approve, nil
}

// approval holds the call for a person when its operation needs one: a
// push (once a session: the approval is remembered for the workspace, whose
// push always sends its own one branch, engine.Config.Branch), a shell
// command the rules hold (remembered by its whole invocation). An approved
// call's approval is remembered before it is sent. A push's prompt says
// what the engine's plan says the push sends (pushPrompt), read only when a person is asked; a push the plan says the engine will refuse is that refusal, never asked.
func (m *Module) approval(ctx context.Context, call module.CallInfo, ws domain.Agent, op string, body map[string]json.RawMessage) error {
	var key, reason string
	var prompt func() (string, error)
	var approved func() error
	switch op {
	case engine.OpPush:
		key = "push:" + ws.ID
		prompt = func() (string, error) {
			p, head, err := m.pushPrompt(ctx, ws)
			if err != nil {
				return "", err
			}
			return p, m.pushAsked(ctx, call, head)
		}
		approved = func() error { return m.pushStill(ctx, call, ws) }
	case engine.OpShell:
		var command string
		_ = json.Unmarshal(body["command"], &command)
		patterns, err := m.approvePatterns(ctx, call.Session, ws.ID)
		if err != nil {
			return err
		}
		why := engine.Judge(command, patterns)
		if why == "" {
			return nil
		}
		key, reason = engine.ApprovalKey(command), fmt.Sprintf("run in workspace %s: %s (%s)", ws.Name, command, why)
	default:
		return nil
	}
	if ok, by, _ := call.Handle.Approved(); ok {
		// a push approved at a head that is no longer the branch's is not
		// sent nor remembered: the agent asks again (pushStill)
		if approved != nil {
			if err := approved(); err != nil {
				return err
			}
		}
		return m.d.Store.RememberApproval(ctx, call.Session.ID, key, by, m.d.Clock.Now())
	}
	if _, ok, err := m.d.Store.Approval(ctx, call.Session.ID, key); err != nil {
		return err
	} else if ok {
		return nil
	}
	if prompt != nil {
		var err error
		if reason, err = prompt(); err != nil {
			return err
		}
	}
	return call.Handle.NeedsApproval(reason)
}

// withTool is a browser tool's arguments with its name as tool.
func withTool(args json.RawMessage, tool string) json.RawMessage {
	var body map[string]json.RawMessage
	_ = json.Unmarshal(args, &body)
	if body == nil {
		body = map[string]json.RawMessage{}
	}
	body["tool"] = mustJSON(tool)
	return mustJSON(body)
}
