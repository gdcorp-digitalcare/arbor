package loop

import (
	"bytes"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// present is how the loop reads a delivered message (docs/2026-10-04-design-agent.md
// 3d: the kernel hands every behavior the entry itself; the loop interprets
// it): a session fact as the client_event it was before bindings (its
// payload's "type" the fact's type); a spawn binding's report and notices
// as they are (child_report, child_event, from the child); a delivery of a
// binding the definition declared (a .wiretap()) as a wiretap message, its
// payload the tap (source, source_urn, depth, direction, kind, pos,
// payload), a heard entry as what the source heard (direction in, its kind
// and body); a behavior's own subscription as it is. A message no binding
// delivered, or one presented already, is returned as it is. The SDK's
// agent() presents its hooks the same shapes (sdk/src/present.ts), so a
// batch the hooks hand back reads the same.
func present(m domain.Message) domain.Message {
	if m.Via == nil {
		return m
	}
	switch {
	case m.FromAgent == "":
		m.Payload = withStringField(m.Payload, "type", string(m.Kind))
		m.Kind = domain.KindClientEvent
	case m.Via.Made == domain.MadeBySpawn, m.Via.Made == domain.MadeByBehavior:
	default:
		dir, kind, body := domain.TapOut, string(m.Kind), m.Payload
		switch {
		case m.Kind == domain.TypeHeard:
			var h domain.HeardBody
			if json.Unmarshal(m.Payload, &h) == nil && h.Type != "" {
				dir, kind, body = domain.TapIn, h.Type, h.Body
			}
		case m.Via.Entry == domain.BoundEvent:
			dir = domain.TapEvent
		}
		if len(body) == 0 {
			body = json.RawMessage(`null`)
		}
		raw, err := json.Marshal(struct {
			Source    string              `json:"source"`
			SourceURN string              `json:"source_urn"`
			Depth     int                 `json:"depth"`
			Direction domain.TapDirection `json:"direction"`
			Kind      string              `json:"kind"`
			Pos       int64               `json:"pos"`
			Payload   json.RawMessage     `json:"payload"`
		}{m.FromAgent, m.Via.SourceURN, m.Via.Depth, dir, kind, m.Via.Pos, body})
		if err != nil {
			raw, _ = json.Marshal(map[string]any{"source": m.FromAgent, "pos": m.Via.Pos, "error": err.Error()})
		}
		m.Kind, m.Payload = domain.KindWiretap, raw
	}
	m.Via = nil // presented: a second pass leaves it as it is
	return m
}

// presentAll is present over ms (nil stays nil).
func presentAll(ms []domain.Message) []domain.Message {
	if ms == nil {
		return nil
	}
	out := make([]domain.Message, len(ms))
	for i, m := range ms {
		out[i] = present(m)
	}
	return out
}

// withStringField sets key to a string value in a JSON object; anything that is
// not an object is returned as it is.
func withStringField(raw json.RawMessage, key, value string) json.RawMessage {
	s := bytes.TrimSpace(raw)
	obj := map[string]json.RawMessage{}
	if len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		if s[0] != '{' || json.Unmarshal(s, &obj) != nil {
			return raw
		}
	}
	v, _ := json.Marshal(value)
	obj[key] = v
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}
