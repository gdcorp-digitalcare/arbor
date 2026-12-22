//go:build measure

package runtime

// ObserveClaimSections is the measure's seam (K-56): f is told, before each
// section of the node's claim lock is entered (section "next", a resident's
// re-claim; "claim", a linger's; "poll"), and returns what to call once the
// lock is held and once it is let go. Call it before the node takes load: the
// hook is read without a lock. Built only under the measure tag; nothing in
// a production binary sets the hook.
func (n *Node) ObserveClaimSections(f func(section string) (acquired, released func())) {
	n.hooks.claimSection = f
}
