// Package relaymod is arbor:relay, the host module a parent's code answers
// its child's held call through (docs/2026-12-19-design-child-holds.md):
//
//	import { relay } from 'arbor:relay';
//	await relay.hold({ child, callId });                                  // the call it is asked about
//	await relay.answer({ child, callId, approved, note?, decision? });    // decision: the id of the message that carried it
//
// The answerer is never an argument: it is the actor whose activation makes
// the call, and the session is that activation's own. The person a decision
// is attributed to is never an argument either: the code names the message
// that carried it (`decision`, the id of a message in its batch), and the use
// case reads its speaker from the message. The use case
// (usecase.AnswerChildHold) refuses unless that actor is the child's parent
// and the call is an approval addressed to it. Every call is a recorded host
// call (script.HostCalls): a resumed turn gets the recorded answer back
// without answering again.
//
// It is its own module, apart from arbor:node: answering a child's hold is
// a different authority from reading and tuning the node's API, and an app
// that relays holds needs no node policy. It imports domain, script and
// usecase only (internal/boundaries: TestTheRelayModuleImportsOnlyWhatItIsListed).
package relaymod

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/usecase"
)

// Name is the module's specifier.
const Name = domain.RelayModule

// Answerer is what the module calls: the use case.
type Answerer interface {
	Do(ctx context.Context, in usecase.ChildHoldAnswer) error
	Hold(ctx context.Context, ref usecase.ChildHoldRef) (usecase.ChildHoldView, error)
}

// Config is what the root hands the module.
type Config struct {
	Answer Answerer
}

// Module is arbor:relay.
type Module struct{ cfg Config }

// New makes the module.
func New(cfg Config) *Module { return &Module{cfg: cfg} }

// options is the answer's argument. The answerer and the session are not
// in it, nor is the person a decision is attributed to: an option naming
// any is refused (DisallowUnknownFields).
type options struct {
	Child    string `json:"child"`
	CallID   string `json:"callId"`
	Approved *bool  `json:"approved"`
	Note     string `json:"note,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// ref is the read's argument: which call.
type ref struct {
	Child  string `json:"child"`
	CallID string `json:"callId"`
}

// entry is a call's record: what it asked and what it came to.
type entry struct {
	Method string                `json:"method"`
	Args   json.RawMessage       `json:"args"`
	Result json.RawMessage       `json:"result,omitempty"`
	Error  *domain.ExchangeError `json:"error,omitempty"`
}

// Build is the module's script.HostModule: its exports for one VM.
func (m *Module) Build(h *script.ModuleHost) (map[string]any, error) {
	vm := h.VM
	r := vm.NewObject()
	_ = r.Set("answer", func(c sobek.FunctionCall) sobek.Value {
		var o options
		if err := readArgs(h, c.Arguments, &o); err != nil {
			return vm.ToValue(script.Rejected(vm, err))
		}
		switch {
		case o.Child == "":
			return vm.ToValue(script.Rejected(vm, invalid("child", "child is required")))
		case o.CallID == "":
			return vm.ToValue(script.Rejected(vm, invalid("callId", "callId is required")))
		case o.Approved == nil:
			return vm.ToValue(script.Rejected(vm, invalid("approved", "approved is required: true to run the call, false to refuse it")))
		}
		return vm.ToValue(m.call(h, "answer", o, func(ctx context.Context, session, parent string, batch []string) (any, error) {
			err := m.cfg.Answer.Do(ctx, usecase.ChildHoldAnswer{Session: session, Parent: parent, Child: o.Child, CallID: o.CallID,
				Approved: *o.Approved, Note: o.Note, Decision: o.Decision, Batch: batch})
			return map[string]any{"answered": true}, err
		}))
	})
	_ = r.Set("hold", func(c sobek.FunctionCall) sobek.Value {
		var o ref
		if err := readArgs(h, c.Arguments, &o); err != nil {
			return vm.ToValue(script.Rejected(vm, err))
		}
		if o.Child == "" || o.CallID == "" {
			return vm.ToValue(script.Rejected(vm, invalid("options", "hold takes { child, callId }")))
		}
		return vm.ToValue(m.call(h, "hold", o, func(ctx context.Context, session, parent string, _ []string) (any, error) {
			return m.cfg.Answer.Hold(ctx, usecase.ChildHoldRef{Session: session, Parent: parent, Child: o.Child, CallID: o.CallID})
		}))
	})
	return map[string]any{"relay": r}, nil
}

func readArgs(h *script.ModuleHost, a []sobek.Value, out any) error {
	if len(a) == 0 || sobek.IsUndefined(a[0]) || sobek.IsNull(a[0]) {
		return invalid("options", "the call takes an options object")
	}
	vm := h.VM
	jsonObj := vm.Get("JSON").ToObject(vm)
	stringify, _ := sobek.AssertFunction(jsonObj.Get("stringify"))
	s, err := stringify(jsonObj, a[0])
	if err != nil || sobek.IsUndefined(s) {
		return invalid("options", "options do not serialize")
	}
	dec := json.NewDecoder(strings.NewReader(s.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return invalid("options", "options are not what the call takes: "+err.Error())
	}
	return nil
}

// call runs one recorded call: the answerer and the session are the
// activation's, read here and nowhere else. A resumed turn gets the record
// back and the use case is not called again.
func (m *Module) call(h *script.ModuleHost, method string, args any, run func(ctx context.Context, session, parent string, batch []string) (any, error)) *sobek.Promise {
	vm, calls := h.VM, h.Calls
	if calls == nil || h.Session == nil || m.cfg.Answer == nil {
		return script.Rejected(vm, relayError{domain.Unavailable("arbor:relay calls run inside a hook or a tool handler of a session, not while the bundle loads", nil)})
	}
	rawArgs, _ := json.Marshal(args)
	sum := sha256.Sum256(append([]byte(method+" "), rawArgs...))
	site := calls.Site(Name, method+" "+hex.EncodeToString(sum[:]))
	parent, session := calls.Agent().ID, h.Session.ID
	var batch []string // the messages of this activation, read here, never from the code
	for _, b := range calls.Batch() {
		batch = append(batch, b.ID)
	}
	return h.Async(func(ctx context.Context) (any, error) {
		if site.Recorded != nil {
			var e entry
			if err := json.Unmarshal(site.Recorded, &e); err != nil {
				return nil, relayError{domain.Internal("arbor:relay", err)}
			}
			if e.Error != nil {
				return nil, relayError{domain.New(e.Error.Code, e.Error.Reason).WithRetryable(e.Error.Retryable)}
			}
			return script.JSONResult(e.Result), nil
		}
		if err := calls.Allows(domain.CounterRelayCalls); err != nil {
			return nil, relayError{asDomain(err)}
		}
		calls.Active()
		out, err := run(ctx, session, parent, batch)
		calls.Active()
		if err != nil && ctx.Err() != nil {
			return nil, relayError{asDomain(err)} // the turn was cut: nothing to record
		}
		e := entry{Method: method, Args: rawArgs}
		if err != nil {
			de := asDomain(err)
			e.Error = &domain.ExchangeError{Code: de.Code, Reason: de.Reason, Retryable: de.Retryable}
		} else if e.Result, err = json.Marshal(out); err != nil {
			return nil, relayError{domain.Internal("arbor:relay", err)}
		}
		rec, merr := json.Marshal(e)
		if merr != nil {
			return nil, relayError{domain.Internal("arbor:relay", merr)}
		}
		if rerr := calls.Record(ctx, site, rec, domain.RelayMeter()); rerr != nil {
			return nil, rerr // conflict.turn_final among them: the bridge cuts the handler
		}
		if e.Error != nil {
			return nil, relayError{asDomain(domainErr(e.Error))}
		}
		return script.JSONResult(e.Result), nil
	})
}

func domainErr(x *domain.ExchangeError) error {
	return domain.New(x.Code, x.Reason).WithRetryable(x.Retryable)
}

// relayError is a call's failure as the script sees it: an Error carrying
// code, reason and retryable. Unwrapped it is the domain.Error.
type relayError struct{ e *domain.Error }

func (r relayError) Error() string { return r.e.Error() }
func (r relayError) Unwrap() error { return r.e }

// ScriptProps implements script.ScriptError.
func (r relayError) ScriptProps() map[string]any {
	return map[string]any{"name": "RelayError", "code": r.e.Code, "reason": r.e.Reason, "retryable": r.e.Retryable}
}

func asDomain(err error) *domain.Error {
	var r relayError
	if errors.As(err, &r) {
		return r.e
	}
	if de := domain.As(err); de != nil {
		return de
	}
	return domain.Internal("arbor:relay", err)
}

func invalid(field, msg string) error {
	return relayError{domain.Invalid(msg, domain.FieldDetail(field, "invalid", msg))}
}
