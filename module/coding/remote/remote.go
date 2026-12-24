// Package remote is the translation between the workspace actor's operations
// (module/coding: read, write, edit, shell, ...) and a Workspace daemon's
// workspace/1 tools, over a caller of the daemon the module is handed.
//
// Do runs one operation: its arguments are the operation's own (the words the
// engine takes, shown as the actor sends them), the daemon's tools are called
// with theirs, and what comes back is the engine's own reply (engine.Reply:
// the result the agent reads, the fact the workspace emits, the state delta)
// or the refusal as an error, so that the module above treats a remote
// workspace's answer as it treats a local one's. One table (table.go) drives
// the mapping: an operation is mapped to the tools that make it or refused
// with a stable code, and a test fails when the module gains an operation the
// table does not decide.
//
// The daemon's shapes are read as plain JSON, written against workspace/1 as
// the Workspace module's v0.12.0 defines it (its contract package, its tool
// layer); this package imports none of that module but the engine's reply
// types, which the node already shares with the local place. Sizes, offsets
// and counts are integers all the way: nothing passes through a float.
//
// It decides nothing of the node's: whether a command may run (the caller has
// judged it), what a workspace is allowed (the policy is refused at open), the
// row (the caller writes it), the polling of processes. It never blocks past
// its context: a daemon call lasts as long as the context allows.
//
// A git credential is an argument of the call (Request.Credential) and rides
// only in the daemon call's _meta; it is in no error, no reply and no
// argument of any call.
package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// The keys of a daemon call's and result's _meta (workspace-1 §3.7).
const (
	// MetaCall is where the caller puts the id of its own call, so that a
	// call sent again after a lost reply is answered, not done twice.
	MetaCall = "run.loa.workspace/call"
	// MetaCredential is where a git credential rides, for git_push alone.
	MetaCredential = "run.loa.workspace/credential"
	// MetaEnv is where environment values ride, for shell alone: variables
	// the host that calls resolved on its own side, for that command or
	// process (workspace-1 §3.7; the daemon takes them where its
	// shell.caller_env is set).
	MetaEnv = "run.loa.workspace/env"
	// MetaRepeated marks the answer to a call whose id was seen before.
	MetaRepeated = "run.loa.workspace/repeated"
)

// Where an operation's answer is standing (the state it carries), the
// translation makes one more read after a call that can change the tree: the
// head and whether the tree is dirty (git_status), and, after a command or a
// kill, the process table (process_list). If that read fails the operation's
// own result is still returned, and its reply says standing: "unknown" in its
// result: it never says clean for what it could not read.

// Daemon is a Workspace daemon's caller as this package takes it: one tool
// called with its arguments and _meta, the answer with its structured part
// and its text. It is the shape of module/coding.Daemon (which this package
// cannot import: the module will import this package), so the module's
// caller fits it through a few lines. A failure before an answer is an error
// (domain.Error: unavailable for a host that is down or not ready, retryable;
// auth for a token the host refused); a daemon's refusal is an answer, a
// result with IsError. Safe for concurrent use.
type Daemon interface {
	Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (Result, error)
}

// Result is a tool's answer. A text-form tool (read, shell, git_diff, grep in
// its content mode) answers Text and no Structured; the others answer both,
// the same JSON.
type Result struct {
	Structured json.RawMessage
	Text       string
	IsError    bool
	Meta       map[string]json.RawMessage
}

// Client runs operations on one daemon.
type Client struct{ d Daemon }

// New is a client of d.
func New(d Daemon) *Client { return &Client{d: d} }

// Command approval is judged on the node, before a command is sent: the
// daemon is to run what it is sent (held_commands: run), and a command it holds
// anyway is its needs.approval refusal, which nothing here answers. For that
// reason Request.Call.Approved is not sent.
//
// Request is one operation.
type Request struct {
	// Call is the actor's recorded call: its id is the daemon's call id, the
	// key a repeat after a lost reply is known by. Approved is not read: the
	// caller has judged the command.
	Call engine.Call
	// Op is one of the module's operations (coding.Operations()).
	Op string
	// Args are the operation's arguments as the actor sends them.
	Args json.RawMessage
	// Credential is the git credential for a push, resolved by the caller;
	// nil sends none (the daemon then asks for one, needs.credential).
	Credential *Credential
	// Env is the environment values of a shell call, resolved by the caller
	// (coding.env: literals, and the values of secret references): sent in
	// the call's _meta under MetaEnv for shell and for no other tool, never
	// in an argument, and scrubbed from every error. The map prints and logs
	// without its values (engine.CallEnv).
	Env engine.CallEnv
}

// Do performs the operation on the daemon. A refusal (the daemon's, or this
// package's for an operation a daemon cannot do) is the error, as the local
// engine's is: engine.Refusal turns it into the reply the agent reads. An
// error that is a transport failure (the host down, not ready, or its token
// refused) keeps the code of the caller that made it.
func (c *Client) Do(ctx context.Context, req Request) (engine.Reply, error) {
	e, ok := table[req.Op]
	if !ok {
		return engine.Reply{}, domain.Invalid(fmt.Sprintf("the workspace has no operation %q", req.Op), domain.FieldDetail("op", "enum", "an operation of the coding module"))
	}
	r := &run{c: c, ctx: ctx, req: req}
	if e.refused != "" {
		return engine.Reply{}, refused(e.refused, e.why)
	}
	if e.changes {
		if _, err := wireCallID(req.Call.ID); err != nil {
			return engine.Reply{}, err
		}
	}
	rep, err := e.run(r)
	if err == nil && e.standing {
		r.stand(&rep, e.processes)
	}
	return rep, err
}

// How a failure comes back, by where it happened:
//
//   - A transport failure (the host down, not ready, its token refused, an
//     answer out of its contract) is the caller's own error and keeps its
//     code; only unavailable.workspace_host is retryable, a retry of the step.
//   - A refusal of the host is never a retryable error, whatever its retry
//     says: engine.Refusal would make a retryable unavailable or internal one
//     a retry of the whole step without bound. It is a refusal the agent
//     reads: the code (the actor's tools' own for the few they word another
//     way, ArborCode), the host's reason with its now and next folded in as a
//     sentence each, and the host's own retry hint, now, next and details
//     as details.
//   - What the host has no tool for is refused here, with a code of one
//     family (unavailable.workspace_remote.*), and never sent.
//
// Codes of the refusals this package makes itself, for an operation the
// daemon has no tool for. One family: unavailable.workspace_remote.<what>,
// not retryable: the operation does not exist on a remote workspace.
const (
	CodeBrowser = "unavailable.workspace_remote.browser"
	// CodeHostFault is a daemon's answer that is not in the shape its
	// contract gives: a host at fault, not retryable.
	CodeHostFault = "internal.workspace_host"
)

func refused(code, why string) error {
	return domain.New(code, why).WithRetryable(false)
}

// run is one operation in progress.
type run struct {
	c   *Client
	ctx context.Context
	req Request
}

// decode reads the operation's arguments into v.
func (r *run) decode(v any) error {
	if len(r.req.Args) == 0 || string(r.req.Args) == "null" {
		return nil
	}
	if err := json.Unmarshal(r.req.Args, v); err != nil {
		return domain.Invalid("the operation's args do not fit it: " + err.Error())
	}
	return nil
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func yes(b bool) *bool { return &b }

// short is a hash as the engine's words show it.
func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func jsonInto(raw json.RawMessage, v any) error { return json.Unmarshal(raw, v) }
