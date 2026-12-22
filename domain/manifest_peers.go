package domain

import "fmt"

// PeerEdge is one declared edge between two roots of a bundle (model.md
// §2.1 "Peer edges"): every row of From may send to every row of To
// (RootAddress), singleton or instance. It is a grant of an address and
// nothing more: sending only, never spawning or closing across roots. The
// recipient wakes under its own wake policy, as for any inbox message.
type PeerEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// PeersOf is the roots the bundle's edges let root send to, in declaration
// order.
func (m Manifest) PeersOf(root string) []string {
	var out []string
	for _, e := range m.Peers {
		if e.From == root {
			out = append(out, e.To)
		}
	}
	return out
}

// PeerGrants is the addresses every row of root holds by the bundle's
// edges: the definition address (RootAddress) of each root it may send
// to, which reaches that root's singleton row or each of its open
// instances. The open writes it on a singleton's row, Roots.instance on
// each instance's as it is made.
func (m Manifest) PeerGrants(root string) []Address {
	var out []Address
	for _, to := range m.PeersOf(root) {
		out = append(out, RootAddress(to))
	}
	return out
}

// peerDetails validates the peers section: each end named and a root of
// the bundle (singleton or instanced); no edge to itself; no edge twice.
func peerDetails(m Manifest) []Detail {
	var details []Detail
	seen := map[PeerEdge]bool{}
	for i, e := range m.Peers {
		ok := true
		for _, end := range []struct{ field, name string }{{"from", e.From}, {"to", e.To}} {
			field := fmt.Sprintf("peers[%d].%s", i, end.field)
			switch {
			case end.name == "":
				details = append(details, FieldDetail(field, "required", "an edge names a root at each end"))
				ok = false
			case !contains(m.Roots, end.name):
				details = append(details, FieldDetail(field, "not_root", fmt.Sprintf("%q is not a root of the bundle; an edge joins two roots", end.name)))
				ok = false
			}
		}
		if !ok {
			continue
		}
		if e.From == e.To {
			details = append(details, FieldDetail(fmt.Sprintf("peers[%d].to", i), "self", fmt.Sprintf("root %q already holds its own address", e.From)))
			continue
		}
		if seen[e] {
			details = append(details, FieldDetail(fmt.Sprintf("peers[%d]", i), "duplicate", fmt.Sprintf("the edge from %q to %q is declared twice", e.From, e.To)))
			continue
		}
		seen[e] = true
	}
	return details
}
