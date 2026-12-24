package remote

import (
	"encoding/json"
	"sort"

	"github.com/loaapp/workspace/engine"
)

// entry decides one operation: the tools of the daemon that make it, with the
// function that translates it, or the reason it is refused (and its code).
type entry struct {
	tools   []string
	run     func(*run) (engine.Reply, error)
	refused string
	why     string
	// changes marks an operation that can change the workspace: it is sent
	// only with a call id, the key a repeat of it is told by.
	changes bool
	// dedupe says how the daemon answers a repeat of a changing call's id (workspace/1 §3.7, read from the
	// workspace module's code at the version the node links): Receipt (write, edit, patch: the id is on
	// the change's receipt, which survives the daemon's restart but is pruned past the last 100 receipts),
	// Process (shell: the id is on the process's row in the daemon's state files, which survives it too),
	// Memory (git_commit, process_kill: the daemon remembers the answer in its own memory, which a restart
	// loses), Idempotent (git_push: the daemon does not rely on remembering it; a push sent again to the
	// same branch changes nothing more), or none.
	dedupe string
	// effects says where a changing call's effects land: EffectsHost (a file, a commit, the host's processes: they die with
	// the host) or EffectsOutside (a command runs what the user wrote and may have called a service or sent something before
	// the host died). Every changing operation declares one; a test holds it to that.
	effects string
	// standing says its answer is followed by a read of the standing; processes
	// that read includes the process table.
	standing, processes bool
}

// The operations of the module (coding.Operations(): the engine's, and the
// browser the module adds), each mapped or refused. A test holds this to the
// module's own list, so an operation added there is decided here or the build
// fails.
var table = map[string]entry{
	engine.OpRead:     {tools: []string{"read", "list", "process_output"}, run: (*run).read},
	engine.OpWrite:    {tools: []string{"write"}, run: (*run).write, changes: true, dedupe: DedupeReceipt, effects: EffectsHost, standing: true},
	engine.OpEdit:     {tools: []string{"edit"}, run: (*run).edit, changes: true, dedupe: DedupeReceipt, effects: EffectsHost, standing: true},
	engine.OpPatch:    {tools: []string{"patch"}, run: (*run).patch, changes: true, dedupe: DedupeReceipt, effects: EffectsHost, standing: true},
	engine.OpList:     {tools: []string{"list"}, run: (*run).list},
	engine.OpOutline:  {tools: []string{"outline"}, run: (*run).outline},
	engine.OpGlob:     {tools: []string{"glob"}, run: (*run).glob},
	engine.OpGrep:     {tools: []string{"grep"}, run: (*run).grep},
	engine.OpShell:    {tools: []string{"shell"}, run: (*run).shell, changes: true, dedupe: DedupeProcess, effects: EffectsOutside, standing: true, processes: true},
	engine.OpProcess:  {tools: []string{"process_list", "process_output", "process_kill"}, run: (*run).process},
	engine.OpStatus:   {tools: []string{"git_status"}, run: (*run).status},
	engine.OpDiff:     {tools: []string{"git_diff"}, run: (*run).diff},
	engine.OpLog:      {tools: []string{"git_log"}, run: (*run).log},
	engine.OpCommit:   {tools: []string{"git_commit"}, run: (*run).commit, changes: true, dedupe: DedupeMemory, effects: EffectsHost, standing: true},
	engine.OpPush:     {tools: []string{"git_push"}, run: (*run).push, changes: true, dedupe: DedupeIdempotent, effects: EffectsHost},
	engine.OpCheckout: {tools: []string{"git_reset"}, run: (*run).checkout, changes: true, dedupe: DedupeMemory, effects: EffectsHost, standing: true},
	"browser": {refused: CodeBrowser, why: "a remote workspace has no browser: the browser runs beside a tree on this node, and this workspace's tree is on a workspace host. " +
		"Use ws_shell to fetch or test a page from the workspace."},
}

// processEntry decides one action of the process operation.
type processAction struct {
	tool string
	// changes marks an action that changes the workspace (a process killed): a call of it is
	// recorded and never sent again to a host that replaced the one it went to.
	changes bool
	// dedupe: see entry.
	dedupe string
	// effects: see entry.
	effects string
	// polled marks an action the daemon has no tool for and the module
	// answers by asking again (CheckOutput), not by a call of the host's.
	polled  bool
	run     func(*run, processArgs) (engine.Reply, error)
	refused string
	why     string
}

var processTable = map[string]processAction{
	engine.ActionList:   {tool: "process_list", run: (*run).processList},
	engine.ActionOutput: {tool: "process_output", run: (*run).processOutput},
	engine.ActionKill:   {tool: "process_kill", run: (*run).processKill, changes: true, dedupe: DedupeMemory, effects: EffectsHost},
	// wait answers at once from the process as it is (process_list; for a
	// pattern, process_output from a byte cursor): the daemon's process_wait
	// blocks up to its call bound and is never called.
	engine.ActionWait: {tool: "process_list", run: (*run).processWait},
	// a watch on a running process is polled by the module (CheckOutput): the
	// daemon installs watches only at a command's start
	engine.ActionWatch: {polled: true, run: (*run).processWatch},
}

// Decision is what the table says of an operation: the daemon's tools that
// make it, or the code it is refused with (and then no tools).
type Decision struct {
	Tools   []string
	Refused string
	// Changes says a call of it can change the workspace on its host.
	Changes bool
	// Dedupe is how the daemon answers a repeat of the call's id (one of the Dedupe constants), "" for a read.
	Dedupe string
	// Effects is where a changing call's effects land (EffectsHost or EffectsOutside), "" for a read.
	Effects string
	// Polled is an action with no tool of the host that the module polls for.
	Polled bool
}

// Decisions are the table's decisions by operation: every operation of the
// module is here, mapped or refused.
func Decisions() map[string]Decision {
	out := make(map[string]Decision, len(table))
	for op, e := range table {
		out[op] = Decision{Tools: sorted(e.tools), Refused: e.refused, Changes: e.changes, Dedupe: e.dedupe, Effects: e.effects}
	}
	return out
}

// ProcessDecisions are the same for the actions of the process operation.
func ProcessDecisions() map[string]Decision {
	out := make(map[string]Decision, len(processTable))
	for a, e := range processTable {
		d := Decision{Refused: e.refused, Polled: e.polled, Changes: e.changes, Dedupe: e.dedupe, Effects: e.effects}
		if e.tool != "" {
			d.Tools = []string{e.tool}
		}
		out[a] = d
	}
	return out
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// Where a changing call's effects land.
const (
	// EffectsHost: on the host only (a file written or edited, a commit, a process killed, a push of the host's branch, which is
	// safe to send again): they are gone with a host that is replaced, so a call that met a replaced host may be run again.
	EffectsHost = "host"
	// EffectsOutside: a command the user wrote runs, and may have done what lives outside the host (called a service, sent
	// something) before the host died: it is not run again on account of a replaced host, and the agent decides.
	EffectsOutside = "outside"
)

// How the daemon answers a repeat of a changing call's id.
const (
	DedupeReceipt = "receipt"
	DedupeProcess = "process"
	DedupeMemory  = "memory"
	// DedupeIdempotent: the call is safe to send again by its nature (a push of a branch already there changes nothing).
	DedupeIdempotent = "idempotent"
	DedupeNone       = "none"
)

// What the node does with a repeat of a changing call that it sent to a host and has no answer for.
type Repeat int

const (
	// RepeatRefuse: the daemon may have forgotten the call (its memory, or none): the repeat is not sent, and the
	// agent is told the call may or may not have run.
	RepeatRefuse Repeat = iota
	// RepeatSendWithin: the daemon answers the repeat from what it keeps on disk, for a while (a receipt is kept
	// while it is among the last 100, a process row while the process is kept): sent again if the first send is
	// not older than the node's window (module/coding: resendWindow), else refused.
	RepeatSendWithin
	// RepeatSend: the call is safe to send again whenever.
	RepeatSend
)

// RepeatOf says what to do with a repeat of the changing call op with args.
func RepeatOf(op string, args json.RawMessage) Repeat {
	switch dedupeOf(op, args) {
	case DedupeReceipt, DedupeProcess:
		return RepeatSendWithin
	case DedupeIdempotent:
		return RepeatSend
	}
	return RepeatRefuse
}

func dedupeOf(op string, args json.RawMessage) string {
	if op == engine.OpProcess {
		var a struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(args, &a) != nil {
			return DedupeNone
		}
		if e, ok := processTable[a.Action]; ok && e.changes {
			return e.dedupe
		}
		return ""
	}
	if e, ok := table[op]; ok && e.changes {
		return e.dedupe
	}
	return ""
}

// Changes says the operation can change the workspace on its host (a write, an edit, a shell command, a
// commit, a push): a call of it that may have run is never sent again to a host that has no record of it.
// A read of any kind is not one, and may be sent again whenever it is asked.
func Changes(op string) bool {
	e, ok := table[op]
	return ok && e.changes && e.refused == ""
}

// ChangesCall is Changes for one call: an operation that has actions (process) is judged by the
// action its arguments name (a kill changes the workspace's processes; a list, an output, a wait and a
// watch read them).
func ChangesCall(op string, args json.RawMessage) bool {
	if op == engine.OpProcess {
		var a struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(args, &a) != nil {
			return false
		}
		e, ok := processTable[a.Action]
		return ok && e.changes && e.refused == ""
	}
	return Changes(op)
}

// EffectsOutsideHost says the changing call op with args may have had effects that outlive the host it ran on: a command
// the user wrote (a shell command). A call that only changes the host's own files, commits and processes is not one.
func EffectsOutsideHost(op string, args json.RawMessage) bool {
	if op == engine.OpProcess {
		var a struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(args, &a) != nil {
			return false
		}
		return processTable[a.Action].effects == EffectsOutside
	}
	return table[op].effects == EffectsOutside
}
