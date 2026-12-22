package arbor

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/httpapi/a2a"
	outmod "github.com/loaapp/arbor/module/outbound"
)

// The Agent2Agent push (docs/2026-11-07-design-a2a.md §5a), wired: the outbound module
// knows no protocol, so the root hands it the a2a kind's formatter (an
// entry of the task's stream as the protocol's StreamResponse), as the
// schedules module is handed its poster, and hands the edge an adapter that
// registers a client's config as the module's run-time target.

// outboundFormats are the formatters the outbound module is handed, by name.
func outboundFormats() map[string]outmod.Formatter {
	return map[string]outmod.Formatter{"a2a": a2aPushBody}
}

// a2aPushBody is a task actor's stream entry as a push's body: its status
// or artifact update as a StreamResponse (a2a.EventOf); final at a
// terminal state; any other entry is not pushed.
func a2aPushBody(c outmod.Cursor, e domain.Entry) ([]byte, bool, bool) {
	at, _ := time.Parse(time.RFC3339Nano, e.Fields[domain.StreamFieldAt])
	ev, final, ok := a2a.EventOf(e.Fields[domain.StreamFieldKind], json.RawMessage(e.Fields[domain.StreamFieldPayload]), c.Actor, c.Session, at)
	if !ok {
		return nil, false, false
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, false, false
	}
	return body, true, final
}

// pushTargets is httpapi.PushTargets over the outbound module.
type pushTargets struct{ m *outmod.Module }

func (p pushTargets) Add(ctx context.Context, t httpapi.PushTarget) error {
	return p.m.AddTarget(ctx, outmod.Cursor{Session: t.Session, Ingress: t.Key, App: t.App, Agent: t.Root, Actor: t.Actor,
		Target: domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: t.URL, Headers: t.Headers}, Position: t.From, Runtime: true, Format: t.Format})
}

func (p pushTargets) Remove(ctx context.Context, session, key string) (bool, error) {
	return p.m.RemoveTarget(ctx, session, key)
}

func (p pushTargets) List(ctx context.Context, session string) ([]httpapi.PushTarget, error) {
	cs, err := p.m.Targets(ctx, session)
	if err != nil {
		return nil, err
	}
	out := make([]httpapi.PushTarget, 0, len(cs))
	for _, c := range cs {
		out = append(out, httpapi.PushTarget{Session: c.Session, Key: c.Ingress, App: c.App, Root: c.Agent, Actor: c.Actor, URL: c.Target.URL,
			Headers: c.Target.Headers, From: c.Position, Format: c.Format, Done: c.Done})
	}
	return out, nil
}
