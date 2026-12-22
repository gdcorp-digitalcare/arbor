package host

import (
	"encoding/json"

	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
)

// The engine judges every command it runs and refuses one its approval rule
// holds unless the call carries that command's approval (engine.Call.Approved).
// Who approved a command is the embedder's to say: a participant confirms
// their own (confirm: true, or `$! <command>`), an agent's held call was
// approved by a person before its tool sent it, and a plain actor's or an
// outside post was never asked.

// CodeConfirm is a participant's command the approval rules hold: they are
// the one asked, and confirm it by posting it again with confirm.
const CodeConfirm = "conflict.confirm_required"

// ShellAsk is who asked for a shell command, as its arguments say.
type ShellAsk struct {
	Command string
	// Participant says a participant posted it to an exposed workspace (the
	// SDK sets asker: participant); Confirm is their confirmation.
	Participant bool
	Confirm     bool
	// Call is the agent's call the operation message carried, nil for
	// none.
	Call *AskingCall
}

// AskedShell reads who asked for a shell command from its arguments, and
// answers the arguments without asker and confirm, which are the
// embedder's and never the engine's.
func AskedShell(args json.RawMessage) (ShellAsk, json.RawMessage) {
	var a struct {
		Command string      `json:"command"`
		Asker   string      `json:"asker"`
		Confirm bool        `json:"confirm"`
		Call    *AskingCall `json:"call"`
	}
	_ = json.Unmarshal(args, &a)
	ask := ShellAsk{Command: a.Command, Participant: a.Asker == "participant", Confirm: a.Confirm, Call: a.Call}
	return ask, without(args, "asker", "confirm")
}

// Approved is the key the engine is to run the command under
// (engine.Call.Approved): a participant's command when they confirmed it,
// an agent's call when agentApproved says a person approved its key, and
// anyone else's always, since such a command was never asked about. ""
// approves nothing.
func (a ShellAsk) Approved(agentApproved func(key string) (bool, error)) (string, error) {
	key := engine.ApprovalKey(a.Command)
	switch {
	case a.Participant:
		if a.Confirm {
			return key, nil
		}
		return "", nil
	case a.Call != nil && a.Call.Agent != "":
		ok, err := agentApproved(key)
		if err != nil || !ok {
			return "", err
		}
		return key, nil
	}
	return key, nil
}

// Confirmation is the engine's refusal of a participant's held command as
// the participant reads it: the confirmation they are asked for. Any other
// reply, or another asker's, is unchanged.
func (a ShellAsk) Confirmation(r engine.Reply) engine.Reply {
	if !a.Participant || r.Error == nil || r.Error.Code != engine.CodeNeedsApproval {
		return r
	}
	why := ""
	for _, d := range r.Error.Details {
		if d.Code == engine.DetailApprovalReason {
			why = d.Message
		}
	}
	e := fault.Conflict(CodeConfirm, "this command needs your confirmation: "+why+
		"; post it again with confirm: true (or as `$! <command>`)").WithRetryable(false)
	r.Error = &engine.ReplyError{Code: e.Code, Reason: e.Reason}
	return r
}

// without is an object's arguments with the keys left out (args as they
// are when they are not an object).
func without(args json.RawMessage, keys ...string) json.RawMessage {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(args, &body); err != nil || body == nil {
		return args
	}
	changed := false
	for _, k := range keys {
		if _, ok := body[k]; ok {
			delete(body, k)
			changed = true
		}
	}
	if !changed {
		return args
	}
	raw, _ := json.Marshal(body)
	return raw
}
