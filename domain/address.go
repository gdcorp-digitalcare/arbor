package domain

import (
	"fmt"
	"slices"
)

// Addresses an actor holds (docs/2026-10-04-design-kernel.md §4, model.md §7.3b): its
// own, its parent's, each child's (structural: none of them is stored), and
// the addresses granted to it (Agent.Granted): at spawn, by its parent, or
// later by anyone who holds them, with a Send's Grant. A send to an address
// the sender does not hold is refused at commit, the whole commit with it
// (CodeNotAddressable): a bundle sending to strangers is a bug, not a retry.
//
// Today's cases, as held addresses:
//
//   - itself (wakes, timers), its parent (reports), its children (tasks,
//     follow-ups, terminates): structural;
//   - a declared peer group (§7.3b): the parent grants PeersAddress(group)
//     to each child it spawns into the group; holders with the same parent
//     reach each other, whenever each was spawned;
//   - a declared peer edge between roots (model.md §2.1, Manifest.Peers):
//     every row of the sending definition holds the recipient's definition
//     address (RootAddress), which reaches every root row of that
//     definition, singleton or instance; the open writes it on a
//     singleton's row, Roots.instance on an instance's; sending only (a
//     spawn names the sender as parent, and a terminate closes only from a
//     parent or a holder of AddressSession);
//   - the supervisor (§7.8): its session's definition grants it AddressSession,
//     which reaches every actor of the session (and lets it write a root's
//     outbox, OutsideOf);
//   - a client's message (no sender) is judged by grants at the edge, not
//     here.

// Holds says from may send to to: they share a session, and to is from
// itself, its parent or a child, or from holds its address by a grant (its
// id, or its root definition's RootAddress when to is a root), a shared
// peer group, or AddressSession.
func Holds(from, to Agent) bool {
	if to.SessionID != from.SessionID || to.ID == "" {
		return false
	}
	if to.ID == from.ID || to.ID == from.ParentID || to.ParentID == from.ID {
		return true
	}
	for _, g := range from.Granted {
		if g == AddressSession || string(g) == to.ID {
			return true
		}
		if def, ok := g.RootDefinition(); ok && to.ParentID == "" && to.Template() == def {
			return true
		}
		if _, ok := g.PeersGroup(); ok && to.ParentID == from.ParentID && slices.Contains(to.Granted, g) {
			return true
		}
	}
	return false
}

// PeerGroups is the peer groups an agent belongs to: the PeersAddress
// grants it holds, by name.
func (a Agent) PeerGroups() []string {
	var out []string
	for _, g := range a.Granted {
		if name, ok := g.PeersGroup(); ok {
			out = append(out, name)
		}
	}
	return out
}

// InPeerGroup says a holds the group's address.
func (a Agent) InPeerGroup(group string) bool {
	return group != "" && slices.Contains(a.Granted, PeersAddress(group))
}

// NotAddressable is the refusal of a send to an address the sender does not
// hold.
func NotAddressable(from string, to Address) error {
	return Conflict(CodeNotAddressable, fmt.Sprintf("agent %s may not address %s: it holds no such address (its own, its parent's, a child's, or one granted to it)", from, to)).WithRetryable(false)
}

// CheckSends applies the address rule to a step's sends, as every store
// does before it writes anything: each send's shape (CheckSendShape); each
// actor addressee held (Holds), a child this commit spawns included; an
// outbox the sender's own, or a root's of its session when it holds
// AddressSession (the supervisor); each granted address held by the sender (a
// peer group also when the recipient is the sender's child: a parent founds
// its children's groups). lookup is the store's row of an id, nil when
// there is none.
func CheckSends(from Agent, sends []Send, lookup func(id string) (*Agent, error)) error {
	spawned := map[string]*Agent{}
	for _, s := range sends {
		if err := CheckSendShape(s); err != nil {
			return err
		}
		if s.Spawn != nil {
			child := s.Spawn.Agent
			child.ID, child.SessionID, child.ParentID, child.Granted = string(s.To), from.SessionID, from.ID, s.Grant
			spawned[child.ID] = &child
		}
	}
	find := func(id string) (*Agent, error) {
		if a, ok := spawned[id]; ok {
			return a, nil
		}
		return lookup(id)
	}
	for _, s := range sends {
		switch {
		case s.To == ToNoOne || s.To == ToOutside:
			continue
		case s.To.IsOutside():
			id := s.To.OutsideActor(from.ID)
			if id == from.ID {
				continue
			}
			to, err := lookup(id)
			if err != nil {
				return err
			}
			if to == nil || !slices.Contains(from.Granted, AddressSession) || to.SessionID != from.SessionID || to.ParentID != "" {
				return NotOutboxWritable(from.ID, id)
			}
			continue
		}
		var to *Agent
		if s.Spawn == nil {
			var err error
			if to, err = lookup(string(s.To)); err != nil {
				return err
			}
			if to == nil {
				to = spawned[string(s.To)]
			}
			if to == nil || !(Holds(from, *to) || endsTo(from, *to, s)) {
				return NotAddressable(from.ID, s.To)
			}
		} else {
			to = spawned[string(s.To)]
		}
		for _, g := range s.Grant {
			if err := mayGrant(from, g, *to, find); err != nil {
				return err
			}
		}
	}
	return nil
}

// mayGrant says from may hand g to recipient.
func mayGrant(from Agent, g Address, recipient Agent, find func(string) (*Agent, error)) error {
	switch {
	case g == AddressSession:
		if slices.Contains(from.Granted, AddressSession) {
			return nil
		}
	case g.IsActor():
		a, err := find(string(g))
		if err != nil {
			return err
		}
		if a != nil && Holds(from, *a) {
			return nil
		}
	default:
		if _, ok := g.PeersGroup(); ok && (recipient.ParentID == from.ID || slices.Contains(from.Granted, g)) {
			return nil
		}
	}
	return Conflict(CodeNotAddressable, fmt.Sprintf("agent %s may not grant %s to %s: it does not hold it", from.ID, g, recipient.ID)).WithRetryable(false)
}

// endsTo says s is a terminate from a root that ends its session to an
// actor of that session (AddressEndSession): held for that kind alone.
func endsTo(from, to Agent, s Send) bool {
	return s.Type == string(KindTerminate) && s.Spawn == nil && from.EndsSession() && to.SessionID == from.SessionID
}

// EndsSession says the agent is a root that may end its own session
// (AgentDef.EndsSession, model.md §7.5): it holds AddressEndSession.
func (a Agent) EndsSession() bool {
	return a.ParentID == "" && slices.Contains(a.Granted, AddressEndSession)
}

// RootGrants is what a root's definition grants it at creation: the supervisor
// (model.md §7.8) holds AddressSession, a root that ends its own session
// (def.EndsSession) AddressEndSession; every other root holds nothing
// beyond its own children, and the root definitions the bundle's peer
// edges name (Manifest.PeerGrants, added by the open and by
// Roots.instance).
func RootGrants(a Agent, def AgentDef) []Address {
	var out []Address
	if a.IsSupervisor() {
		out = append(out, AddressSession)
	}
	if def.EndsSession && a.ParentID == "" {
		out = append(out, AddressEndSession)
	}
	return out
}
