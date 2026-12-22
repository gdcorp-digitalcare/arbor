package artifacts

import (
	"fmt"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// Who may do what (docs/2026-10-04-design-resource.md §4): one rule per kind of
// caller, applied by every operation.
//
//   - An actor (an agent's tool, a behavior's method from a step) uses the
//     kinds its definition lists (Config: `.artifacts([...], { write })`),
//     where the kind's agents axis admits it (self: its own cell; subtree:
//     its spawn group's; all; or its definition among those listed), in
//     the cell of its own session.
//   - A participant (the edge's resolved caller: a present participant of the
//     session, or a participant by their standing in the partition) is
//     judged by its role's grants of three actions, each the plain action
//     (every kind), the action narrowed to a kind ("artifacts.create:sheet")
//     or "artifacts.*", and by what it owns. On an instance of kind K it
//       reads it with artifacts.read or artifacts.write on K, or as its
//       owner (its own, whatever its role is granted, nothing included);
//       creates it (no latest version, or the latest is a delete) with
//       artifacts.write or artifacts.create on K;
//       writes, patches or deletes an existing one with artifacts.write on
//       K, or as its owner holding artifacts.create on K.
//     A write admitted only because it creates the instance or because its
//     caller owns it is conditional on the version it was judged against
//     (a writer creating, or deleting and creating, the name in between
//     makes it conflict.artifact_version); a caller who sees an instance
//     only as its owner is shown that instance's versions, those after the
//     last delete before it, never an earlier instance's of the name.
//     So every participant write traces to a grant in
//     participants.<role>.may: an owner whose role holds neither write nor
//     create on K (an actor made it the owner) reads its own and writes
//     nothing, and a role holding only artifacts.read creates nothing.
//   - The owner (the owner's decision, 2026-11-05: creating takes a grant;
//     the creator owns): every kind's instances may carry one, set when an
//     instance is created (or created again after a delete) and never
//     moved by a later write. It is the participant who creates it through
//     the edge (signed in, its subject not empty; a service writing for a
//     participant counts as that participant), or the present participant
//     an actor's write names (Write.Owner), or nobody (an actor's write
//     naming none, an operator's write). An owner sharing its instance is
//     not built.
//   - The routes: the read routes open to any signed-in participant of an
//     app that declares a kind (OwnerAdmits: it is shown what it owns or is
//     granted); the write routes need some grant of the module
//     (GrantAdmits); the operation decides the rest.
//   - An operator (or the service audience) reads and writes everything in
//     the scope.

// Caller is who asks: an actor (Actor set) or the edge's caller (Edge: an
// operator, or a participant with its role's grants, or nobody). A service
// writing for a participant (a delegated identity, Identity.Actor: an
// application's backend acting for a player) is recorded on the version as
// posted_by.
type Caller struct {
	Actor *ActorCaller
	Edge  domain.Caller
}

// ActorCaller is an actor asking: its id, its session, its definition's
// name, its parent ("" for a root) and its configuration of the module.
type ActorCaller struct {
	ID         string
	Session    string
	Definition string
	Parent     string
	Config     Config
}

// group is the actor's spawn group: its parent's id, or its own for a root.
func (a ActorCaller) group() string {
	if a.Parent != "" {
		return a.Parent
	}
	return a.ID
}

// EdgeCaller is the edge's caller as the module's.
func EdgeCaller(c domain.Caller) Caller { return Caller{Edge: c} }

// Access is one call: where it lands, who asks, and the declaration the
// app pinned for the module.
type Access struct {
	Scope  domain.ModuleScope
	Caller Caller
	Decl   Decl
}

// operator reports a caller who may do everything in the scope.
func (c Caller) operator() bool { return c.Actor == nil && c.Edge.Privileged() }

// subject is a participant's identity subject ("" for an actor or anonymous).
func (c Caller) subject() string {
	if c.Actor != nil || c.Edge.Identity.IsAnonymous() {
		return ""
	}
	return c.Edge.Identity.Subject
}

// actorAdmitted is the agents axis for an actor on kind k (its config is
// checked by the caller).
func actorAdmitted(k Kind, a ActorCaller) bool {
	if len(k.Agents.Definitions) > 0 {
		return slices.Contains(k.Agents.Definitions, a.Definition)
	}
	return true
}

// granted reports whether a participant caller's role is granted action on
// kind (the plain action, its narrowing to the kind, or artifacts.*).
func (c Caller) granted(action, kind string) bool {
	return c.Actor == nil && c.Edge.Participant != nil && c.Edge.May(domain.Action(domain.QualifiedAction(action, kind)))
}

// mayReadKind reports whether the caller may read every instance of kind
// (an owner reads its own without: visible).
func (c Caller) mayReadKind(kind string, k Kind) bool {
	switch {
	case c.Actor != nil:
		return c.Actor.Config.Reads(kind) && actorAdmitted(k, *c.Actor)
	case c.operator():
		return true
	}
	return c.granted(ActionRead, kind) || c.granted(ActionWrite, kind)
}

// mayOwn reports whether the caller may own an instance: a signed-in
// participant (an operator owns nothing).
func (c Caller) mayOwn() bool {
	return c.Actor == nil && !c.operator() && c.Edge.Participant != nil && c.subject() != ""
}

// owns reports whether the caller owns version v's instance.
func (c Caller) owns(v Version) bool {
	sub := c.subject()
	return c.Actor == nil && sub != "" && v.Owner == sub
}

// visible reports whether the caller sees version v of kind k.
func (c Caller) visible(v Version, k Kind) bool {
	return c.mayReadKind(v.Kind, k) || c.owns(v)
}

// writesAny reports a caller whose write of kind does not depend on the
// instance it lands on: an actor, an operator, or a participant granted
// artifacts.write on it. Any other admitted write (one that creates the
// instance, or one its owner makes) is conditional on the version it was
// judged against (Module.writeOnce).
func (c Caller) writesAny(kind string) bool {
	return c.Actor != nil || c.operator() || c.granted(ActionWrite, kind)
}

// writable reports whether the caller may write instance kind k (cur its
// latest live version; nil when the name has none or its latest is a
// delete, so the write creates it).
func (c Caller) writable(kind string, k Kind, cur *Version) bool {
	switch {
	case c.Actor != nil:
		return c.Actor.Config.Writes(kind) && actorAdmitted(k, *c.Actor)
	case c.operator():
		return true
	case c.granted(ActionWrite, kind):
		return true
	case cur == nil || cur.Deleted:
		return c.granted(ActionCreate, kind)
	}
	return c.owns(*cur) && c.granted(ActionCreate, kind)
}

// where is a call's scope with what the module read of it: the session
// row when the call names one.
type where struct {
	app       string
	partition string
	session   *domain.Session
}

// readKeys is the scope keys the caller reads instances of kind k under.
// An actor reads its cell's (subtree: its own spawn group's and its
// children's); a participant or an operator in a session reads the session's
// whole tree (tree true), its partition's or the app's; at a partition,
// the partition's or the app's; at the app, the app's.
func readKeys(k Kind, w where, c Caller) (keys []string, tree string) {
	switch k.Reach() {
	case AcrossApp:
		return []string{ScopeApp}, ""
	case AcrossPartition:
		if w.partition == "" {
			return nil, ""
		}
		return []string{PartitionScope(w.partition)}, ""
	}
	if w.session == nil {
		return nil, ""
	}
	base := SessionScope(w.session.ID)
	if c.Actor == nil {
		return nil, w.session.ID
	}
	switch k.Among() {
	case AmongSelf:
		return []string{base + scopeAgentSegment + c.Actor.ID}, ""
	case AmongSubtree:
		keys := []string{base + scopeSubtreeSegment + c.Actor.group()}
		if c.Actor.group() != c.Actor.ID {
			keys = append(keys, base+scopeSubtreeSegment+c.Actor.ID)
		}
		return keys, ""
	}
	return []string{base}, ""
}

// writeKey is the scope key the caller names an instance of kind under
// when it writes (and reads by name): given, when a participant or an operator
// named one in the call's reach; else the kind's in the caller's cell.
func writeKey(kind string, k Kind, w where, c Caller, given string) (string, error) {
	if given != "" && c.Actor == nil {
		if !inReach(given, k, w) {
			return "", domain.Invalid(fmt.Sprintf("scope %q is not one this call reaches for %s", given, kind), domain.FieldDetail("scope", "scope", "a key of the session, its partition or the app"))
		}
		return given, nil
	}
	switch k.Reach() {
	case AcrossApp:
		return ScopeApp, nil
	case AcrossPartition:
		if w.partition == "" {
			return "", &domain.Error{Code: CodeInvalidPartition, Reason: fmt.Sprintf("%s artifacts are shared across a partition, and this call is in none", kind),
				Details: []domain.Detail{domain.FieldDetail("partition", "required", "name the partition")}}
		}
		return PartitionScope(w.partition), nil
	}
	if w.session == nil {
		return "", domain.Invalid(fmt.Sprintf("%s artifacts live in a session: reach them through one", kind),
			domain.FieldDetail("session", "required", "a session-wide kind is reached with ?session="))
	}
	base := SessionScope(w.session.ID)
	switch {
	case k.Among() == AmongSelf && c.Actor != nil:
		return base + scopeAgentSegment + c.Actor.ID, nil
	case k.Among() == AmongSubtree && c.Actor != nil:
		return base + scopeSubtreeSegment + c.Actor.group(), nil
	case k.Among() == AmongSelf || k.Among() == AmongSubtree:
		return "", domain.Forbidden(fmt.Sprintf("a %s artifact is an agent's own: name its scope to reach it", kind))
	}
	return base, nil
}

// inReach reports whether scope is a key a call in w reaches for kind k.
func inReach(scope string, k Kind, w where) bool {
	if ScopeAcross(scope) != k.Reach() {
		return false
	}
	switch k.Reach() {
	case AcrossApp:
		return scope == ScopeApp
	case AcrossPartition:
		return w.partition != "" && scope == PartitionScope(w.partition)
	}
	return w.session != nil && InSessionTree(scope, w.session.ID)
}
