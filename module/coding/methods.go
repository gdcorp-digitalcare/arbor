package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
)

// The lifecycle methods the workspace calls beside the operations.
const (
	MethodOpen       = "open"
	MethodClose      = "close"
	MethodCheckpoint = "checkpoint"
	MethodAnswer     = "answer"
)

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// methods are the workspace's methods: the operations and the lifecycle.
func (m *Module) methods() map[string]module.Method {
	out := map[string]module.Method{
		MethodOpen:       m.openMethod,
		MethodClose:      m.closeMethod,
		MethodCheckpoint: m.checkpointMethod,
		MethodAnswer:     m.answerMethod,
	}
	for _, op := range Operations() {
		op := op
		out[op] = func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			var a struct {
				At string `json:"at,omitempty"`
			}
			if len(args) > 0 && string(args) != "null" {
				if err := json.Unmarshal(args, &a); err != nil {
					return engine.Encode(engine.Refusal(domain.Invalid("the operation's args are an object: " + err.Error())))
				}
			}
			w, e, err := m.readyEngine(ctx, call.Actor, a.At)
			if err != nil {
				return engine.Encode(engine.Refusal(err))
			}
			raw, err := m.local(ctx, call, w, e, op, args)
			raw = pathNote(op, args, hideHiddenNames(raw))
			if err != nil {
				return nil, err
			}
			return raw, m.followHead(ctx, w, raw)
		}
	}
	return out
}

// readyEngine is the actor's workspace ready for an operation (Ready) and
// its engine, constructed when none is live.
func (m *Module) readyEngine(ctx context.Context, actor, at string) (Workspace, *engine.Engine, error) {
	w, err := m.Ready(ctx, actor, at)
	if err != nil {
		return Workspace{}, nil, err
	}
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return Workspace{}, nil, err
	}
	return w, e, nil
}

// followHead records the head a reply's state carries as the row's, when
// it moved (a commit, a checkout, a checkpoint): the engine keeps no row.
// A row that closed meanwhile keeps its head.
func (m *Module) followHead(ctx context.Context, w Workspace, raw json.RawMessage) error {
	var r struct {
		State struct {
			Head string `json:"head"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &r) != nil || r.State.Head == "" || r.State.Head == w.Head {
		return nil
	}
	if err := m.d.Store.SetHead(ctx, w.Actor, r.State.Head); err != nil && !domain.HasCode(err, CodeWorkspaceState) {
		return err
	}
	return nil
}

// followLeftOut records what a checkpoint's reply says it left out as the
// row's fact, when it moved. A reply that is a refusal says nothing.
func (m *Module) followLeftOut(ctx context.Context, w Workspace, raw json.RawMessage) error {
	var r struct {
		Error *struct{} `json:"error"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Error != nil {
		return nil
	}
	return m.recordLeftOut(ctx, w, leftOutOf(raw))
}

// local performs op of a workspace on this node with its engine e: a
// process wait or notice through the module's waits, a shell command under
// the approval its asker carries (host.ShellAsk), anything else the
// engine's as it is; the call that reads what the engine kept named in its
// text (host.Guide).
func (m *Module) local(ctx context.Context, call module.CallInfo, w Workspace, e *engine.Engine, op string, args json.RawMessage) (json.RawMessage, error) {
	c := callOf(call)
	switch op {
	case engine.OpProcess:
		r, handled, err := m.w.Process(ctx, c, e, w.Actor, hostRef(w), args)
		if !handled {
			break
		}
		if err != nil {
			return host.GuidedRefusal(op, err)
		}
		return host.Encode(r, nil)
	case engine.OpShell:
		ask, plain := host.AskedShell(args)
		key, err := ask.Approved(func(key string) (bool, error) {
			_, ok, err := m.d.Store.Approval(ctx, call.Session.ID, key)
			return ok, err
		})
		if err != nil {
			return engine.Encode(engine.Refusal(err))
		}
		c.Approved = key
		r, err := e.Do(ctx, c, op, plain)
		if err != nil {
			if r, err = engine.Refusal(err); err != nil {
				return nil, err
			}
		}
		return engine.Encode(ask.Confirmation(host.Guide(op, r)), nil)
	case engine.OpPush:
		// the open refused this policy; a push never carries a token past
		// commands under no sandbox whatever the row says
		if err := unconfined(PolicyOf(w)); err != nil {
			return host.GuidedRefusal(op, err)
		}
		if err := nodeUnconfined(m.d.Sandbox, PolicyOf(w)); err != nil {
			return host.GuidedRefusal(op, err)
		}
	}
	r, err := e.Do(ctx, c, op, args)
	if err != nil {
		return host.GuidedRefusal(op, err)
	}
	r = host.Guide(op, r)
	if op == engine.OpStatus {
		r = w.LeftOut.onStatus(r)
	}
	return engine.Encode(r, nil)
}

// ---- the lifecycle ----------------------------------------------------------------------------

func (m *Module) openMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in OpenInput
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	w, err := m.Open(ctx, call.Session, call.Actor, in)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	r, err := m.opened(ctx, w)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	return engine.Encode(r, nil)
}

// opened is the reply of an open (or a re-open): where the workspace
// stands, its engine's word (engine.Standing) beside its row's.
func (m *Module) opened(ctx context.Context, w Workspace) (engine.Reply, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.Reply{}, err
	}
	st, err := e.Standing(ctx)
	if err != nil {
		return engine.Reply{}, err
	}
	p := PolicyOf(w)
	result := map[string]any{"repo": w.Alias, "local": w.Local != "", "branch": w.Branch, "base": w.Base, "head": st.Head, "dirty": st.Dirty,
		"text": fmt.Sprintf("workspace open on %s at %s", w.Branch, short(st.Head))}
	if p.Checkpoint != "" {
		result["checkpoint"] = p.Checkpoint
	}
	m.forkLeftOut(w, result)
	// the sandbox its commands will run under, or why none will run
	if st.SandboxError != "" {
		result["sandbox_error"] = st.SandboxError
	} else {
		result["sandbox"] = st.Sandbox
	}
	body := map[string]any{"repo": w.Alias, "local": w.Local != "", "remote": w.Remote, "branch": w.Branch, "base": w.Base, "head": st.Head}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: engine.FactOpen, Body: mustJSON(body)},
		State: engine.StateDelta{Repo: w.Alias, Local: w.Local != "", Branch: w.Branch, Head: st.Head, Dirty: engine.Yes(st.Dirty), Checkpoint: p.Checkpoint}}, nil
}

// forkLeftOut says in a fork's open reply what its origin's last checkpoint
// left out when it was forked: those protected paths stayed in the origin's
// tree and the fork's tree never had them (docs/2026-11-09-design-coding-tools.md §4).
// The fork's own row keeps the set (SessionForkedAs), fixed at the fork;
// its own checkpoint replaces it.
func (m *Module) forkLeftOut(w Workspace, result map[string]any) {
	if w.Origin == "" || !w.LeftOut.Any() || !w.LeftOut.Inherited {
		return
	}
	l := w.LeftOut
	result["left_out"] = l.Names
	result["left_out_total"] = l.Total
	text, _ := result["text"].(string)
	result["text"] = text + "\n" + "this workspace is a fork: " + l.forkNote()
}

// closeArgs reads a close's reason from its args ("": the workspace
// ended).
func closeArgs(args json.RawMessage) string {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = engine.DecodeArgs(args, &in)
	if in.Reason == "" {
		in.Reason = "the workspace ended"
	}
	return in.Reason
}

// neverOpenedReply is the reply of a close of a workspace with no row.
func neverOpenedReply() engine.Reply {
	return engine.Reply{Result: mustJSON(map[string]any{"text": "the workspace was never opened"})}
}

// closedReply is the reply of a close: its reason and, when the tree was
// dirty, the final checkpoint's commit, and what that checkpoint left out
// (the fact recorded on coding.close and on the row).
func closedReply(reason, checkpoint string, left LeftOut) engine.Reply {
	body := map[string]any{"reason": reason}
	if checkpoint != "" {
		body["checkpoint"] = checkpoint
	}
	left.into(body)
	st := engine.StateDelta{}
	if checkpoint != "" {
		st.Head, st.Dirty = checkpoint, engine.Yes(false)
	}
	return engine.Reply{Result: mustJSON(body), Fact: &engine.Fact{Kind: engine.FactClose, Body: mustJSON(body)}, State: st}
}

func (m *Module) closeMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	reason := closeArgs(args)
	if _, err := m.rowOf(ctx, call.Actor); domain.HasCode(err, CodeWorkspaceNotFound) {
		return engine.Encode(neverOpenedReply(), nil)
	}
	h, err := m.Close(ctx, call.Actor, reason)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	var left LeftOut
	if row, err := m.rowOf(ctx, call.Actor); err == nil {
		left = row.LeftOut
	}
	return engine.Encode(closedReply(reason, h, left), nil)
}

// checkpointArgs reads a checkpoint's reason ("": the end of a turn) and
// the head a fork opens at from its args.
func checkpointArgs(args json.RawMessage) (reason, at string) {
	var in struct {
		Reason string `json:"reason"`
		At     string `json:"at"`
	}
	_ = engine.DecodeArgs(args, &in)
	if in.Reason == "" {
		in.Reason = "the end of a turn"
	}
	return in.Reason, in.At
}

func (m *Module) checkpointMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	reason, at := checkpointArgs(args)
	w, e, err := m.readyEngine(ctx, call.Actor, at)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	raw, err := e.Checkpoint(ctx, reason)
	if err != nil {
		return nil, err
	}
	if err := m.followHead(ctx, w, raw); err != nil {
		return raw, err
	}
	return hideHiddenNames(raw), m.followLeftOut(ctx, w, raw)
}

// Answerer answers a held call of an agent of the session as the coding
// service (the root's hook over the node's post): no token, the service's
// privilege is the right to answer an external hold
// (domain.Caller.MayAnswer).
type Answerer interface {
	Answer(ctx context.Context, s module.SessionRef, agent string, in domain.AnswerInput) error
}

// CodeNotAsked is an answer from a workspace the held call does not name.
const CodeNotAsked = "auth.forbidden"

// asked says the agent's held call callID is an external hold correlated
// to the workspace actor ws: the call the agent's tool sent to it.
func (m *Module) asked(ctx context.Context, session, agent, callID, ws string) (bool, error) {
	if m.d.Actors == nil {
		return false, nil
	}
	all, err := m.d.Actors.ListAgents(ctx, session)
	if err != nil {
		return false, err
	}
	for _, a := range all {
		if a.ID != agent {
			continue
		}
		held, ok := domain.HeldOf(a.State)
		if !ok {
			return false, nil
		}
		c, ok := held.Find(callID)
		return ok && c.Reason == domain.HoldExternal && c.Correlation == ws, nil
	}
	return false, nil
}

func (m *Module) answerMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Agent  string          `json:"agent"`
		CallID string          `json:"call_id"`
		Result json.RawMessage `json:"result"`
		Error  *string         `json:"error"`
	}
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	if in.Agent == "" || in.CallID == "" {
		return engine.Encode(engine.Refusal(domain.Invalid("an answer names the agent and the call", domain.FieldDetail("call_id", "required", "the asking call"))))
	}
	if m.d.Answer == nil {
		return engine.Encode(engine.Refusal(domain.New("unavailable.coding_answer", "this node cannot answer a held call from a workspace").WithRetryable(false)))
	}
	ok, err := m.asked(ctx, call.Session.ID, in.Agent, in.CallID, call.Actor)
	if err != nil {
		return nil, err
	}
	if !ok {
		// another workspace's call, or none waiting: nothing is posted
		return engine.Encode(engine.Refusal(domain.New(CodeNotAsked, "this workspace was not asked: the agent holds no call "+in.CallID+" sent to it").WithRetryable(false)))
	}
	ans := domain.AnswerInput{CallID: in.CallID, Error: in.Error}
	if in.Error == nil {
		ans.Result = in.Result
		if len(ans.Result) == 0 {
			ans.Result = json.RawMessage(`{}`)
		}
	}
	err = m.d.Answer.Answer(ctx, call.Session, in.Agent, ans)
	switch {
	case domain.HasCode(err, domain.CodeNoPendingCall):
		// answered in the meantime, or the call timed out: nobody waits
		return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"answered": false, "reason": domain.As(err).Reason})}, nil)
	case err != nil:
		return nil, err
	}
	return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"answered": true})}, nil)
}

// Operations are the operations in the order the tools are offered: the
// engine's, and the browser after the processes.
func Operations() []string {
	var out []string
	for _, op := range engine.Operations() {
		out = append(out, op)
		if op == engine.OpProcess {
			out = append(out, OpBrowser)
		}
	}
	return out
}

// globHint is what a reply says when a path the agent gave has glob
// characters: the engine takes a path literally (a pattern matches nothing),
// so a diff of it is "no changes" and a commit of it a pathspec refusal.
const globHint = "a path is literal here, not a pattern: * ? [ in it match nothing"

// pathNote adds globHint to the reply of a diff of a path with glob
// characters that found no changes, and to the refusal of a commit of paths
// of which one has them; every other reply is as it was.
func pathNote(op string, args, raw json.RawMessage) json.RawMessage {
	var in struct {
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
	}
	if (op != engine.OpDiff && op != engine.OpCommit) || json.Unmarshal(args, &in) != nil {
		return raw
	}
	globby := func(p string) bool { return strings.ContainsAny(p, "*?[") }
	var r engine.Reply
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	switch {
	case op == engine.OpDiff && globby(in.Path) && r.Error == nil:
		var res map[string]json.RawMessage
		var text string
		if json.Unmarshal(r.Result, &res) != nil || json.Unmarshal(res["text"], &text) != nil || text != "no changes" {
			return raw
		}
		res["text"] = mustJSON(text + " (" + globHint + ")")
		r.Result = mustJSON(res)
	case op == engine.OpCommit && r.Error != nil && slices.ContainsFunc(in.Paths, globby):
		r.Error.Reason += " (" + globHint + ")"
	default:
		return raw
	}
	out, err := engine.Encode(r, nil)
	if err != nil {
		return raw
	}
	return out
}
