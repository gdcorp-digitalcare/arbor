package script

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ctx.needConnection and ctx.connections.status (docs/2026-11-10-design-connections.md
// §6): the credential seam asked for the actor's holder of a declared
// connection, by the caller of record (the actor's row, its session, and
// the tool call when the code runs in a handler). Never a token crosses:
// the answer is the status.
//
//   - connection.need {name}: the status when the holder has a live
//     token. Without one, in a tool handler the call holds (the scope's
//     hold, a connection's: the loop's client hold addressed to the holder,
//     answered by the callback, the handler run again), and the promise
//     rejects so the handler stops; in a receive or a hook, which have no
//     call to hold, it rejects with the connection and its authorize URL
//     (domain.CodeConnectionNeeded).
//   - connection.status {name}: the status (domain.ConnectionStatus).

// connectionError is a refusal as the script reads it: its code, reason
// and retryable, and a hold's connection and URL.
type connectionError struct {
	e     *domain.Error
	props map[string]any
}

func (c connectionError) Error() string { return c.e.Error() }
func (c connectionError) Unwrap() error { return c.e }

// ScriptProps implements ScriptError.
func (c connectionError) ScriptProps() map[string]any {
	out := map[string]any{"name": "ConnectionError", "code": c.e.Code, "reason": c.e.Reason, "retryable": c.e.Retryable}
	for k, v := range c.props {
		out[k] = v
	}
	return out
}

func asConnectionError(err error) error {
	if de := domain.As(err); de != nil {
		return connectionError{e: de}
	}
	return connectionError{e: domain.Internal("connections", err)}
}

// connectionOp runs connection.need or connection.status for the actor,
// scope the tool call the code runs in (nil in a receive or a hook).
func (a *activation) connectionOp(ctx context.Context, op string, args json.RawMessage, scope *callScope) (json.RawMessage, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	creds := a.app.loader.opts.Credentials
	if creds == nil {
		return nil, asConnectionError(domain.Unavailable("this node has no connections module", nil).WithRetryable(false))
	}
	decls, err := a.app.Manifest.Connections()
	if err != nil {
		return nil, asConnectionError(err)
	}
	decl, ok := decls[in.Name]
	if !ok {
		return nil, asConnectionError(domain.New("not_found.connection", fmt.Sprintf("the bundle declares no connection %q (uses.connections)", in.Name)).WithRetryable(false))
	}
	callID := ""
	if scope != nil {
		callID = scope.call.ID()
	}
	who := domain.CallerOfRecordOf(a.tc.Session, a.tc.Agent, callID)
	if op == "connection.status" {
		st, err := creds.Status(ctx, who, in.Name, decl)
		if err != nil {
			return nil, asConnectionError(err)
		}
		return json.Marshal(st)
	}
	cred, hold, err := creds.For(ctx, who, in.Name, decl)
	if err != nil {
		return nil, asConnectionError(err)
	}
	if hold == nil {
		st := domain.ConnectionStatus{Name: in.Name, Holder: cred.Holder, Connected: true}
		return json.Marshal(st)
	}
	if scope != nil {
		// the tool call holds, whatever the handler makes of the rejection
		h := domain.ConnectionNeeded(*hold)
		a.withFX(func() { scope.hold = h })
	}
	return nil, connectionError{e: domain.New(domain.CodeConnectionNeeded, hold.Error()).WithRetryable(false),
		props: map[string]any{"connection": hold.Connection, "url": hold.URL}}
}
