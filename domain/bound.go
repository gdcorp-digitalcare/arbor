package domain

import (
	"encoding/json"
	"slices"
)

// NoteBound is the note the runtime keeps with every step that writes
// bindings (BoundNote): the bindings a commit writes are all the step's
// own (a spawn's binding to its parent and the child's declared bindings,
// the step's subscriptions, Step.Subscribe), so what the step bound is
// computed once at the commit and read off the step, never by reading the
// session's bindings.
const NoteBound = "arbor.bound"

// The ops of a bound fact: a spawn's binding (the child's outbox to its
// parent), a binding the child's definition declares, a subscription the
// step made.
const (
	BoundSpawn     = "spawn"
	BoundDeclared  = "bind"
	BoundSubscribe = "subscribe"
)

// Bound is one binding a step wrote: its id, the address it watches
// (BoundAddress), the actor it delivers to, the types it matches (none:
// every type) and how it was made.
type Bound struct {
	Binding string   `json:"binding,omitempty"`
	Address string   `json:"address"`
	Actor   string   `json:"actor"`
	Types   []string `json:"types,omitempty"`
	Op      string   `json:"op"`
}

// BoundAddress is the address a binding source watches, as a bound fact
// says it: the actor's id (with "/*" when its descendants too),
// @root:<definition>, @forest, or @session.
func BoundAddress(src BindingSource) string {
	var out string
	switch src.Kind {
	case BindActor:
		out = src.Actor
	case BindDefinition:
		out = string(RootAddress(src.Definition))
	case BindForest:
		out = "@forest"
	case BindSession:
		return string(AddressSession)
	default:
		out = string(src.Kind)
	}
	if src.Descendants {
		out += "/*"
	}
	return out
}

// BoundBy is the bindings a's step out writes, in the order the commit
// writes them: each spawn's binding to a and the child's own, then the
// step's subscriptions (nil when it writes none).
func BoundBy(a Agent, out Step) []Bound {
	var bs []Bound
	for _, s := range out.Send {
		if s.Spawn == nil {
			continue
		}
		child := Agent{ID: string(s.To)}
		sb := SpawnBinding(child, a, s.Spawn)
		bs = append(bs, Bound{Binding: sb.ID, Address: BoundAddress(sb.Source), Actor: a.ID, Types: slices.Clone(sb.Types), Op: BoundSpawn})
		for _, b := range s.Spawn.Bindings {
			bs = append(bs, Bound{Binding: b.ID, Address: BoundAddress(b.Source), Actor: child.ID, Types: slices.Clone(b.Types), Op: BoundDeclared})
		}
	}
	for _, b := range out.Subscribe {
		target := b.Target.Actor
		if target == "" {
			target = a.ID // a subscription targets the actor itself (CheckSubscribe)
		}
		bs = append(bs, Bound{Binding: b.ID, Address: BoundAddress(b.Source), Actor: target, Types: slices.Clone(b.Types), Op: BoundSubscribe})
	}
	return bs
}

// BoundNote is the NoteBound note of bindings bs.
func BoundNote(bs []Bound) Note {
	body, _ := json.Marshal(bs)
	return Note{Type: NoteBound, Body: body}
}

// BoundOf is the bindings a step's notes record it wrote (nil when none).
func BoundOf(notes []Note) []Bound {
	for _, n := range notes {
		if n.Type != NoteBound {
			continue
		}
		var bs []Bound
		if json.Unmarshal(n.Body, &bs) == nil && len(bs) > 0 {
			return bs
		}
	}
	return nil
}
