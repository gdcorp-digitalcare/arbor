package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/loaapp/arbor/domain"
)

// Resources is what ctx.use('<module>').call('<method>', args) reaches: the
// node's resource modules (docs/2026-10-04-design-resource.md §1 "To behaviors"),
// adapted by the composition root. Script imports no module, so the
// interface is defined here, by its consumer. Call refuses a module the
// session's app did not declare (req.invalid) and a method the module's
// capability does not have; CallID is what every write the method makes
// is idempotent on.
type Resources interface {
	Call(ctx context.Context, c ResourceCall) (json.RawMessage, error)
}

// ResourceCall is one method call from a bundle's code. Emit puts an
// entry on the calling actor's outbox, For none, with the step the call is
// made in (module.CallInfo.Emit).
type ResourceCall struct {
	Session  domain.Session
	Agent    domain.Agent
	Identity domain.Identity
	Module   string
	Method   string
	CallID   string
	Args     json.RawMessage
	Emit     func(typ string, body json.RawMessage) error
	// Cost reports what the call cost (module.CallInfo.Cost): on the tool
	// call's handle in a tool handler, with the record of the recorded
	// call (ctx.call) whose fn made it, else with the step.
	Cost func(c domain.CostCall)
}

// CodeModuleUnavailable is a module method's call a fault row of the
// session's table failed (model.md §2.12 "Intercepts"): the module's
// unavailable, as the bundle's code would see an outage.
const CodeModuleUnavailable = "unavailable.module"

// errNoResources is every ctx.use call on a node built without the seam.
var errNoResources = errors.New("resource modules are not available on this node (script.Options.Resources is unset)")

// moduleCallArgs is the SDK's module.call payload: the module, the method,
// its args, and where the call sits for its id: the id the caller gave, or
// the enclosing recorded call's label ("<name>#<occurrence>", "" outside
// one) and the call's number under it.
type moduleCallArgs struct {
	Module string          `json:"module"`
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
	ID     string          `json:"id"`
	Label  string          `json:"label"`
	N      int             `json:"n"`
}

// moduleCall runs module.call. scope is the tool call whose handler made
// it, nil outside one: inside, the id is the tool call's and the call's
// number in it (n, counted on the VM); outside, the turn's (the agent and
// the first message of its batch, which a retried turn sees again) with
// the SDK's label and number. answer, when not nil, is the session's
// intercept for the call (intercept.go): a stub's value or a fault's
// failure, and the module is not reached.
func (a *activation) moduleCall(ctx context.Context, args json.RawMessage, scope *callScope, n int, answer *Intercepted) (json.RawMessage, error) {
	if answer != nil {
		if answer.Row.Mode == domain.InterceptStub {
			return append(json.RawMessage(nil), answer.Value()...), nil
		}
		f := answer.Fault()
		msg := f.Message
		if msg == "" {
			msg = "the module is unavailable"
		}
		return nil, domain.New(CodeModuleUnavailable, msg).WithRetryable(f.Retryable)
	}
	res := a.app.loader.opts.Resources
	if res == nil {
		return nil, fmt.Errorf("module.call: %w", errNoResources)
	}
	var in moduleCallArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("module.call: %w", err)
	}
	if in.Module == "" || in.Method == "" {
		return nil, errors.New("module.call: name the module and the method: ctx.use('<module>').call('<method>', args)")
	}
	id := in.ID
	if id == "" {
		if scope != nil {
			id = "tool:" + scope.call.ID() + "/" + strconv.Itoa(n)
		} else {
			id = a.turnCallKey(in.Label) + "/" + strconv.Itoa(in.N)
		}
	}
	if len(in.Args) == 0 {
		in.Args = json.RawMessage(`null`)
	}
	emit := func(typ string, body json.RawMessage) error {
		ev := domain.LedgerEventInput{Kind: typ, Payload: append(json.RawMessage(nil), body...)}
		// with the step, as a tool's events (from a tool handler too, taken
		// back out with its attempt when the loop drops it)
		a.withFX(func() { _ = a.fx.staged(scope, func() error { a.fx.publish(ev); return nil }) })
		return nil
	}
	label := in.Label
	cost := func(c domain.CostCall) {
		if scope != nil {
			scope.call.ReportCost(c.Cost) // the tool call is the record
			return
		}
		if !a.fx.holdCallCost(label, c) {
			a.fx.addExtCostCall(c)
		}
	}
	return res.Call(ctx, ResourceCall{Session: a.tc.Session, Agent: a.tc.Agent, Identity: a.tc.Identity,
		Module: in.Module, Method: in.Method, CallID: id, Args: in.Args, Emit: emit, Cost: cost})
}

// turnCallKey is the key of what an actor's turn does under label (a
// recorded call's "<name>#<occurrence>", ctx.call): built from the actor
// and the batch's first message, so a resumed turn over the same batch
// has the same, and a fork's actor another. A module call inside a
// recorded call is idempotent on it followed by its number; the recorded
// call's fn gets it as its idempotencyKey.
func (a *activation) turnCallKey(label string) string {
	first := ""
	if len(a.tc.Batch) > 0 {
		first = a.tc.Batch[0].ID
	}
	return "turn:" + a.tc.Agent.ID + ":" + first + "/" + label
}
