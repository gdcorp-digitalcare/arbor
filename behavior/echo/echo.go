// Package echo is a Go stand-in for the sandbox: an agent that greets on
// boot, echoes every user message, and journals what it observes through a
// wiretap without answering. It exists so the whole runtime can be exercised
// end to end before the Sobek layer exists.
package echo

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// Behavior implements domain.Behavior.
type Behavior struct{}

var _ domain.Behavior = Behavior{}

// Receive returns a one-step turn.
func (Behavior) Receive(_ context.Context, tc domain.Activation) (domain.Turn, error) {
	return &turn{tc: tc}, nil
}

type turn struct {
	tc domain.Activation
}

type entry struct {
	Role      string `json:"role"`
	Kind      string `json:"kind,omitempty"`
	Source    string `json:"source,omitempty"`    // observer entries: the tapped agent
	Direction string `json:"direction,omitempty"` // observer entries: in or out
	Text      string `json:"text,omitempty"`
}

func (t *turn) Step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	var out domain.Step
	var entries []entry
	msgs := append(append([]domain.Message(nil), t.tc.Batch...), merged...)
	exposed := domain.IsExposed(t.tc.Agent)
	reply := func(text string) {
		if t.tc.Deltas != nil {
			t.tc.Deltas.Delta(ctx, text)
		}
		entries = append(entries, entry{Role: "assistant", Text: text})
		if exposed {
			payload, _ := json.Marshal(map[string]string{"text": text})
			out.Send = append(out.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: payload})
		} else if t.tc.Agent.ParentID != "" {
			payload, _ := json.Marshal(map[string]string{"text": text})
			out.Send = append(out.Send, domain.ReportSend(payload))
		}
	}
	for _, m := range msgs {
		if m.Via != nil && m.Via.Made == domain.MadeByDefinition && m.FromAgent != "" {
			// A listener's delivery (a .wiretap() binding): an observer
			// never echoes; what it sees is journaled, not answered.
			entries = append(entries, observation(m))
			continue
		}
		entries = append(entries, entry{Role: "user", Kind: string(m.Kind), Text: textOf(m)})
		switch m.Kind {
		case domain.KindBoot:
			if t.tc.Agent.Status == domain.AgentInitializing {
				out.Status = domain.AgentRunning
			}
			if exposed {
				reply("hello from " + t.tc.Agent.DefinitionURN)
			}
		case domain.KindTerminate:
			out.Status = domain.AgentClosed
		case domain.KindUserMsg, domain.KindChildReport, domain.KindNote:
			reply(fmt.Sprintf("echo: %s", textOf(m)))
		}
	}
	out.Recorded, _ = json.Marshal(entries)
	out.Done = true
	return out, nil
}

// observation renders a listener's delivery (the entry itself: what the
// source emitted to its outbox, a fact it published, or what it heard) as
// an observer entry.
func observation(m domain.Message) entry {
	dir, kind, body := string(domain.TapOut), string(m.Kind), m.Payload
	switch {
	case m.Kind == domain.TypeHeard:
		var h domain.HeardBody
		if json.Unmarshal(m.Payload, &h) == nil && h.Type != "" {
			dir, kind, body = string(domain.TapIn), h.Type, h.Body
		}
	case m.Via.Entry == domain.BoundEvent:
		dir = string(domain.TapEvent)
	}
	return entry{Role: "observer", Source: m.FromAgent, Direction: dir, Kind: kind,
		Text: textOf(domain.Message{Payload: body})}
}

func textOf(m domain.Message) string {
	var p struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(m.Payload, &p)
	return p.Text
}
